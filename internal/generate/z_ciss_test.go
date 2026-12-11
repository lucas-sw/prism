package generate_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 验收用例 B：CISS —— UDP + 动态 AES 密钥。
//
// 帧格式（来自真实协议）：
//
//	[0xFE][len(2,LE)][enc(1)][cmd+payload][RGKA(4)]
//
//   - len 是 cmd+payload 的长度（加密后）；
//   - 0xFA（密钥交换）始终明文；其余命令在 aesKey 就绪后 AES-ECB 加密且 enc=1；
//   - 密钥是**每条连接**协商出来的，必须由 CodecFactory 每连接创建实例持有。
//
// 这个用例验证的正是重构目标：L2 有状态编解码 + L1 的 UDP 单包读写。

// cissCodecSource 是写进生成工程的 CISS 线格式实现。
const cissCodecSource = `package echo

import (
	"bytes"
	"crypto/aes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/lucas-sw/prism/pkg/wire"
)

const (
	cissHead       = 0xFE
	cissCmdKeyExch = 0xFA
	cissTailLen    = 4
)

var cissTail = []byte{0x52, 0x47, 0x4B, 0x41} // "RGKA"

// WireCodec 返回本协议的线格式工厂：每次调用创建独立实例，
// 因此每条连接各自持有协商出来的 aesKey。
func WireCodec() wire.CodecFactory {
	return func() wire.Codec { return &codec{} }
}

type codec struct {
	aesKey []byte
}

// SetKey 由 L4 在密钥协商完成后调用（L2 不解析 protobuf，拿不到密钥语义）。
func (c *codec) SetKey(k []byte) {
	c.aesKey = append([]byte(nil), k...)
}

// ReadFrame 实现 wire.Codec。
func (c *codec) ReadFrame(r io.Reader) (wire.Frame, error) {
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return wire.Frame{}, err
	}
	if hdr[0] != cissHead {
		return wire.Frame{}, wire.BadFrame(errors.New("ciss: invalid header"))
	}
	n := int(binary.LittleEndian.Uint16(hdr[1:3]))
	enc := hdr[3]

	rest := make([]byte, n+cissTailLen)
	if _, err := io.ReadFull(r, rest); err != nil {
		return wire.Frame{}, err
	}
	if !bytes.Equal(rest[n:], cissTail) {
		return wire.Frame{}, wire.BadFrame(errors.New("ciss: invalid tail"))
	}

	body := rest[:n]
	if enc == 1 {
		if len(c.aesKey) == 0 {
			return wire.Frame{}, wire.BadFrame(errors.New("ciss: encrypted frame without key"))
		}
		plain, err := ecbDecrypt(body, c.aesKey)
		if err != nil {
			return wire.Frame{}, wire.BadFrame(err)
		}
		body = plain
	}
	if len(body) == 0 {
		return wire.Frame{}, wire.BadFrame(errors.New("ciss: empty body"))
	}

	cmd := uint32(body[0])
	payload := body[1:]
	return wire.Frame{Cmd: cmd, Payload: payload}, nil
}

// WriteFrame 实现 wire.Codec。
func (c *codec) WriteFrame(w io.Writer, f wire.Frame) error {
	body := make([]byte, 0, 1+len(f.Payload))
	body = append(body, byte(f.Cmd))
	body = append(body, f.Payload...)

	var enc byte
	if f.Cmd == cissCmdKeyExch {
		// 密钥交换始终明文；密钥由 L4 在业务层设置（见 SetKey）。
	} else if len(c.aesKey) > 0 {
		sealed, err := ecbEncrypt(body, c.aesKey)
		if err != nil {
			return err
		}
		body, enc = sealed, 1
	}

	out := make([]byte, 0, 4+len(body)+cissTailLen)
	out = append(out, cissHead)
	var l [2]byte
	binary.LittleEndian.PutUint16(l[:], uint16(len(body)))
	out = append(out, l[:]...)
	out = append(out, enc)
	out = append(out, body...)
	out = append(out, cissTail...)
	_, err := w.Write(out)
	return err
}

// ecbEncrypt 做 AES-ECB + PKCS#7（ECB 无 IV，逐块独立）。
func ecbEncrypt(plain, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	buf := append(append([]byte(nil), plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	out := make([]byte, len(buf))
	for i := 0; i < len(buf); i += aes.BlockSize {
		block.Encrypt(out[i:i+aes.BlockSize], buf[i:i+aes.BlockSize])
	}
	return out, nil
}

// ecbDecrypt 是 ecbEncrypt 的逆运算。
func ecbDecrypt(sealed, key []byte) ([]byte, error) {
	if len(sealed)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("ciss: ciphertext not block aligned: %d", len(sealed))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(sealed))
	for i := 0; i < len(sealed); i += aes.BlockSize {
		block.Decrypt(out[i:i+aes.BlockSize], sealed[i:i+aes.BlockSize])
	}
	pad := int(out[len(out)-1])
	if pad == 0 || pad > aes.BlockSize || pad > len(out) {
		return nil, errors.New("ciss: bad padding")
	}
	return out[:len(out)-pad], nil
}
`

// TestCISSCodecEndToEnd 走 UDP + 动态密钥的完整链路。
func TestCISSCodecEndToEnd(t *testing.T) {
	skipIfNoTools(t)
	root := newProject(t, "example.com/ciss", withPort(t, map[string]string{
		"proto/echo/echo.proto": `syntax = "proto3";
package echo;

message KeyExchangeReq { bytes key = 1; }
message KeyExchangeAns { bool ok = 1; }
message LoginReq { string device_mac = 1; }
message LoginAns { bool ok = 1; }
`,
		"proto/echo/echo.server.toml": `
name   = "ciss_server"
listen = "udp://127.0.0.1:PORT_19805"
proto  = "echo.proto"

[codec]
type = "custom"
file = "ciss.go"

[[route]]
from     = "client"
req      = "KeyExchangeReq"
resp     = "KeyExchangeAns"
req_cmd  = 0xFA
resp_cmd = 0xFF

[[route]]
from     = "client"
req      = "LoginReq"
resp     = "LoginAns"
req_cmd  = 0x0A
resp_cmd = 0x1A
`,
		"proto/echo/echo.client.toml": `
name   = "ciss_client"
dial   = "udp://127.0.0.1:PORT_19805"
proto  = "echo.proto"

[codec]
type = "custom"
file = "ciss.go"

[[route]]
from     = "client"
req      = "KeyExchangeReq"
resp     = "KeyExchangeAns"
req_cmd  = 0xFA
resp_cmd = 0xFF
kind     = "once"

[[route]]
from     = "client"
req      = "LoginReq"
resp     = "LoginAns"
req_cmd  = 0x0A
resp_cmd = 0x1A
kind     = "once"
`,
		"proto/echo/ciss.go": cissCodecSource,
	}))

	prepare(t, root, "example.com/ciss")

	// 直接覆盖生成骨架对应的两个文件（writeMethods 只清理 login/ping/kick/notify）。
	writeFile(t, filepath.Join(root, "services/ciss_server/handler/key_exchange.go"), `package handler

import (
	"context"

	pb "example.com/ciss/internal/pb/echo"
)

// KeyExchange 处理密钥交换：把协商结果写回本连接的 L2 codec。
func (h *Handler) KeyExchange(ctx context.Context, req *pb.KeyExchangeReq) (*pb.KeyExchangeAns, error) {
	if wc := h.Session.WireCodec(ctx); wc != nil {
		if ks, ok := wc.(interface{ SetKey([]byte) }); ok {
			ks.SetKey(req.GetKey())
		}
	}
	return &pb.KeyExchangeAns{Ok: true}, nil
}
`)
	writeFile(t, filepath.Join(root, "services/ciss_server/handler/login.go"), `package handler

import (
	"context"

	pb "example.com/ciss/internal/pb/echo"
)

// Login 处理加密后的登录帧。
func (h *Handler) Login(ctx context.Context, req *pb.LoginReq) (*pb.LoginAns, error) {
	return &pb.LoginAns{Ok: true}, nil
}
`)
	writeFile(t, filepath.Join(root, "services/ciss_client/handler/key_exchange.go"), `package handler

import (
	"context"

	pb "example.com/ciss/internal/pb/echo"
)

// KeyExchange 先协商密钥（明文），之后所有帧都加密。
func (h *Handler) KeyExchange(ctx context.Context) error {
	key := []byte("0123456789abcdef")
	// L4 把协商结果写回 L2：之后除 0xFA 外都加密。
	if wc := h.Session.WireCodec(ctx); wc != nil {
		if ks, ok := wc.(interface{ SetKey([]byte) }); ok {
			ks.SetKey(key)
		}
	}
	var ans pb.KeyExchangeAns
	return h.Session.Send(ctx, pb.CmdKeyExchange, &pb.KeyExchangeReq{Key: key}, &ans)
}
`)
	writeFile(t, filepath.Join(root, "services/ciss_client/handler/login.go"), `package handler

import (
	"context"

	pb "example.com/ciss/internal/pb/echo"
)

// Login 发送加密登录帧。
func (h *Handler) Login(ctx context.Context) error {
	var ans pb.LoginAns
	return h.Session.Send(ctx, pb.CmdLogin, &pb.LoginReq{DeviceMac: "AA:BB:CC:DD:EE:FF"}, &ans)
}
`)

	out := runUntil(t, root, 15*time.Second, "UDP + 动态加密跑通登录", func(s string) bool {
		// 服务端收到并回复了加密后的登录帧。
		return strings.Contains(s, "LoginReq") && strings.Contains(s, "LoginAns")
	})

	// 密钥交换必须先于登录（否则登录帧无法解密）。
	if !strings.Contains(out, "KeyExchangeReq") {
		t.Fatalf("应先发生密钥交换：\n%s", out)
	}
}
