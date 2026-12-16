package session

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	stdnet "net"

	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/wire"
)

var (
	// ErrOffline 表示对端不在线：连接已断开或从未建立。
	ErrOffline = errors.New("prism/session: peer offline")
	// ErrInFlight 表示同一配对键已有在途请求；本层不排队，立即拒绝。
	ErrInFlight = errors.New("prism/session: duplicate in-flight request")
	// ErrReplyPending 表示无关联号的旧应答尚未收到。同一配对键要等它被丢弃，或换连接。
	// errors.Is(err, ErrInFlight) 对此错误也为真。
	ErrReplyPending = fmt.Errorf("%w: previous unsequenced reply pending", ErrInFlight)
	// ErrNoReply 表示该命令没有声明的应答。
	ErrNoReply = errors.New("prism/session: command has no reply")
	// ErrCmdOutOfRange 表示命令号超出该线格式的头部宽度（如 cmd16 的 1 字节）。
	ErrCmdOutOfRange = errors.New("prism/session: command number out of range")
	// ErrUnsupportedFraming 表示该 Framer 没有配套的 WireCodec。
	ErrUnsupportedFraming = errors.New("prism/session: unsupported framing")
	// ErrFatal 表示处理器判定该连接不可继续：回包（若有）之后立即关闭。
	//
	// 用于「登录被拒」这类场景：拒绝之后连接不能留着，
	// 否则对端会一直等到超时，而不是立刻知道失败。
	ErrFatal = errors.New("prism/session: fatal handler error")
)

// Fatal 把错误标记为致命：handler 返回它时，会话层回包后关闭连接。
func Fatal(err error) error {
	if err == nil {
		return ErrFatal
	}
	return fmt.Errorf("%w: %w", ErrFatal, err)
}

// Frame 是 L3 交给 L4 的入站帧：命令号、关联号、设备身份与载荷一次性透传。
type Frame struct {
	Cmd uint32
	// Seq 是帧头自带的关联号；空串表示该线格式没有关联号槽位。
	Seq string
	// IsResp 非 nil 表示帧头自带方向标志（L2 已判定），nil 表示由 Matcher 判断。
	IsResp   *bool
	ClientID string
	Payload  []byte
	// Meta 是不透明的协议头上下文，回包时原样交回 L2。
	Meta any
}

// HandlerFunc 是入站处理函数。返回 (nil, err) 表示不回包。
type HandlerFunc func(ctx context.Context, f Frame) (reply []byte, err error)

// waitKey 是应答配对键。
//
// seq 为空串表示「该线格式没有关联号」——与「关联号为 0」是两种不同语义，
// 不能折叠：前者同一命令单在途，后者仍可并发。
type waitKey struct {
	cmd uint32
	seq string
}

// keyOf 由命令号与关联号构造配对键。
func keyOf(cmd uint32, seq string) waitKey { return waitKey{cmd: cmd, seq: seq} }

// Peer 是一条已建立的连接。
//
// 出站与入站共用同一个 wire.Codec 实例：协议头布局、校验、加解密
// 以及「按连接协商出来的密钥」都在 L2，本层不感知。
type Peer struct {
	lastSeen atomic.Int64
	reason   atomic.Value // string
	closeErr error        // 首个 I/O 错误（mu 保护）
	conn     stdnet.Conn
	// fio 提供「一帧」的读写作用域（TCP 流 / UDP 单包）。
	fio   *pnet.FrameIO
	codec wire.Codec
	m     Matcher

	writing          chan struct{} // 同一条连接一次只能写一帧，等待时允许取消
	writeInterrupted chan struct{} // 截止时间设置完毕后，才允许下一帧开始写

	mu       sync.Mutex
	observer func(Frame)
	// errResponder 是可选错误应答钩子（默认 nil）。
	errResponder ErrorResponder
	// serveObserver 是入站处理结果回调（默认 nil）。
	serveObserver func(ServeResult)
	// encoder 是应答编码器，由装配层注入。
	encoder  ReplyEncoder
	waiting  map[waitKey]chan []byte // nil 保留已取消但仍可能收到应答的无序号配对键
	handlers map[uint32]HandlerFunc
	key      string

	inboundStopped bool          // 仍处理应答，mu 保护
	inflight       int           // mu 保护
	idle           chan struct{} // 当前这批在途工作结束时关闭，mu 保护
	done           chan struct{}
	closed         sync.Once
	// onClose 在连接真正关闭后同步执行一次（服务端用它把 Peer 从注册表摘掉）。
	onClose func()

	// seqNo 是本连接的关联号分配器：seq 由会话层分配，业务不可见。
	seqNo atomic.Uint64
}

// SetCodec 覆盖本连接的线格式编解码器。
//
// 用于协议头布局随对端而异的场景，必须在 start 之前调用。
// L4 也可在运行期通过 Codec() 取回并更新连接级状态（如密钥交换后的 AES key）。
func (p *Peer) SetCodec(c wire.Codec) {
	p.codec = c
}

// LocalAddr 返回这条连接的本机地址，供对端通过同一网卡访问其他服务。
func (p *Peer) LocalAddr() stdnet.Addr {
	if p == nil || p.conn == nil {
		return nil
	}
	return p.conn.LocalAddr()
}

// Codec 返回本连接的线格式编解码器。
//
// 业务在密钥协商完成后可通过类型断言取回自己的实现并设置新密钥——
// 密钥逻辑属于协议与业务，会话层只负责把它交出去。
func (p *Peer) Codec() wire.Codec { return p.codec }

func newPeer(conn stdnet.Conn, fio *pnet.FrameIO, codec wire.Codec, m Matcher) *Peer {
	return &Peer{
		conn:             conn,
		fio:              fio,
		codec:            codec,
		m:                m,
		writing:          make(chan struct{}, 1),
		writeInterrupted: make(chan struct{}),
		waiting:          make(map[waitKey]chan []byte),
		done:             make(chan struct{}),
	}
}

func (p *Peer) start(handlers map[uint32]HandlerFunc) {
	p.handlers = handlers
	p.Touch() // 连接建立即开始计时，避免「从未发包」的连接永不判定空闲
	go p.readLoop()
}
