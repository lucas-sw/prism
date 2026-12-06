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
