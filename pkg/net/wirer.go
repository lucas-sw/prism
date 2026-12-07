// Package net 是 L1 传输层：字节流 ↔ 完整帧体。
//
// 本层只保证「交出去的这堆字节是一条完整的帧」，不解释帧里是什么。
package net

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

var (
	// ErrFrameTooLarge 表示帧长超过上限。
	ErrFrameTooLarge = errors.New("prism/net: frame exceeds limit")
	// ErrEmptyFrame 表示非法空帧。
	ErrEmptyFrame = errors.New("prism/net: empty frame")
)

// Wirer 在字节流与帧体之间转换。
//
// Split 返回的 body 已剥离长度前缀等全部封装，后续层只看到裸帧体。
type Wirer interface {
	Split(r io.Reader) (body []byte, err error)
	Wrap(w io.Writer, body []byte) error
}

// LengthPrefixWirer 是长度前缀分帧：
//
//	线上：[2 字节大端长度][帧体]
//	帧体：交给 L2 的裸字节（不做任何解释）
//
// 与协议无关：命令号位置由 L2 决定，L1 不碰 body[0]。
type LengthPrefixWirer struct {
	MaxFrame int // 0 表示默认 64KiB
}

func (w LengthPrefixWirer) limit() int {
	if w.MaxFrame <= 0 {
		return 64 * 1024
	}
	return w.MaxFrame
}

// Split 实现 Wirer。
func (w LengthPrefixWirer) Split(r io.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint16(hdr[:]))
	if n == 0 {
		return nil, ErrEmptyFrame
	}
	if n > w.limit() {
		return nil, fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, n, w.limit())
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

// Wrap 实现 Wirer。
func (w LengthPrefixWirer) Wrap(out io.Writer, body []byte) error {
	if len(body) == 0 {
		return ErrEmptyFrame
	}
	if len(body) > w.limit() || len(body) > 0xFFFF {
		return fmt.Errorf("%w: %d", ErrFrameTooLarge, len(body))
	}
	var hdr [2]byte
	binary.BigEndian.PutUint16(hdr[:], uint16(len(body)))
	if _, err := out.Write(hdr[:]); err != nil {
		return err
	}
	_, err := out.Write(body)
	return err
}

// LengthPrefix32Wirer 是 4 字节长度前缀分帧，供 cmd32 使用：
//
//	线上：[4 字节大端长度][帧体]
//	帧体：[2 字节 cmd][4 字节 seq][载荷]
//
// 与 LengthPrefixWirer 语义一致：长度只表示帧体自身，不含前缀。
type LengthPrefix32Wirer struct {
	MaxFrame int // 0 表示默认 16MiB
}

func (w LengthPrefix32Wirer) limit() int {
	if w.MaxFrame <= 0 {
		return 16 * 1024 * 1024
	}
	return w.MaxFrame
}

// Split 实现 Wirer。
func (w LengthPrefix32Wirer) Split(r io.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint32(hdr[:]))
	if n == 0 {
		return nil, ErrEmptyFrame
	}
	if n < 0 || n > w.limit() {
		return nil, fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, n, w.limit())
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

// Wrap 实现 Wirer。
func (w LengthPrefix32Wirer) Wrap(out io.Writer, body []byte) error {
	if len(body) == 0 {
		return ErrEmptyFrame
	}
	if len(body) > w.limit() {
		return fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, len(body), w.limit())
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(body)))
	if _, err := out.Write(hdr[:]); err != nil {
		return err
	}
	_, err := out.Write(body)
	return err
}

// UnsizedDatagramWirer 用于「一报文一帧」的传输（UDP）。
//
// 数据报本身自带边界，无需长度前缀；Tcp 下不要使用它。
// 供 cmd16 / cmd32 在 UDP 上复用：Split 不剥离任何字节，Wrap 直接写报文。
type UnsizedDatagramWirer struct {
	// MaxFrame 是单个报文上限，0 表示 64KiB（UDP 理论最大载荷）。
	MaxFrame int
}

func (w UnsizedDatagramWirer) limit() int {
	if w.MaxFrame <= 0 {
		return 64 * 1024
	}
	return w.MaxFrame
}

// Split 实现 Wirer：读一次即一帧。
func (w UnsizedDatagramWirer) Split(r io.Reader) ([]byte, error) {
	buf := make([]byte, w.limit())
	n, err := r.Read(buf)
	if n > 0 {
		// 即使读取中途出错，已读到的完整报文仍交给上层。
		return buf[:n], nil
	}
	if err != nil {
		return nil, err
	}
	return nil, ErrEmptyFrame
}

// Wrap 实现 Wirer：一次写即一报文。
func (w UnsizedDatagramWirer) Wrap(out io.Writer, body []byte) error {
	if len(body) == 0 {
		return ErrEmptyFrame
	}
	if len(body) > w.limit() {
		return fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, len(body), w.limit())
	}
	_, err := out.Write(body)
	return err
}
