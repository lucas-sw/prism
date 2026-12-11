package log

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// ColorMode 控制彩色输出。
type ColorMode int

const (
	// ColorAuto 在终端上着色、重定向到文件时关闭。
	ColorAuto ColorMode = iota
	// ColorAlways 总是着色。
	ColorAlways
	// ColorNever 从不着色。
	ColorNever
)

// ParseColorMode 解析配置值：auto / always / never。
func ParseColorMode(s string) (ColorMode, error) {
	switch s {
	case "", "auto":
		return ColorAuto, nil
	case "always", "on", "true":
		return ColorAlways, nil
	case "never", "off", "false":
		return ColorNever, nil
	}
	return ColorAuto, fmt.Errorf("log: 未知 color=%q -> 可用 auto/always/never", s)
}

// TextOptions 调整文本 Sink。
type TextOptions struct {
	// Color 控制 ANSI 着色。
	Color ColorMode
	// TimeFormat 默认 "2006-01-02 15:04:05.000"；DEBUG 用更短的时分秒。
	TimeFormat string
	// NoCaller 关闭调用点输出。
	NoCaller bool
	// Compact 为真时所有级别都压成单行（适合日志量大、只看流的场景）。
	Compact bool
}

// TextSink 面向人的分层输出：不同级别用不同版式。
//
//	DEBUG  单行、短时间戳、灰暗色        —— 开发期细节
//	INFO   单行、对齐列                 —— 正常事件
//	WARN   单行 + 感叹标记              —— 值得注意
//	ERROR  标题行 + 缩进字段 + err/堆栈  —— 需要排查
//	FATAL  方框包裹                     —— 进程终止
type TextSink struct {
	mu         sync.Mutex
	w          io.Writer
	color      bool
	timeFormat string
	noCaller   bool
	compact    bool
}

// NewTextSink 创建文本 Sink。
func NewTextSink(w io.Writer, opt TextOptions) *TextSink {
	tf := opt.TimeFormat
	if tf == "" {
		tf = "2006-01-02 15:04:05.000"
	}
	color := opt.Color == ColorAlways
	if opt.Color == ColorAuto {
		color = isTerminal(w)
	}
	return &TextSink{w: w, color: color, timeFormat: tf, noCaller: opt.NoCaller, compact: opt.Compact}
}

// isTerminal 判断是否是字符设备（终端）。
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

const (
	ansiReset    = "\x1b[0m"
	ansiDim      = "\x1b[2m"
	ansiDebug    = "\x1b[90m"
	ansiInfo     = "\x1b[32m"
	ansiWarn     = "\x1b[33m"
	ansiError    = "\x1b[31m"
	ansiFatal    = "\x1b[35;1m"
	ansiFieldKey = "\x1b[36m"
	ansiTraceCol = "\x1b[35m"
	ansiBold     = "\x1b[1m"
)

// levelColor 返回级别对应的 ANSI 前缀。
func levelColor(lv Level) string {
	switch lv {
	case Debug:
		return ansiDebug
	case Info:
		return ansiInfo
	case Warn:
		return ansiWarn
	case Error:
		return ansiError
	case Fatal:
		return ansiFatal
	}
	return ""
}

// Write 按级别选择版式输出。
func (s *TextSink) Write(r Record) {
	var b strings.Builder
	b.Grow(200)

	if s.compact {
		s.writeCompact(&b, r)
	} else {
		switch r.Level {
		case Debug:
			s.writeDebug(&b, r)
		case Info:
			s.writeInfo(&b, r)
		case Warn:
			s.writeWarn(&b, r)
		case Error:
			s.writeBlock(&b, r, "ERROR")
		case Fatal:
			s.writeFatal(&b, r)
		default:
			s.writeInfo(&b, r)
		}
	}
	if r.Stack != "" {
		b.WriteString(indentLines(r.Stack, "    "))
		if !strings.HasSuffix(r.Stack, "\n") {
			b.WriteByte('\n')
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = io.WriteString(s.w, b.String())
}

// writeCompact 把所有级别压成单行。
func (s *TextSink) writeCompact(b *strings.Builder, r Record) {
	b.WriteString(r.Time.Format(s.timeFormat))
	b.WriteByte(' ')
	b.WriteString(s.paint(levelColor(r.Level), padLevel(r.Level)))
	b.WriteString(" " + s.tag(r))
	s.headTail(b, r, true)
	b.WriteByte('\n')
}

// writeDebug 输出紧凑单行：时间只到秒、无对齐填充。
func (s *TextSink) writeDebug(b *strings.Builder, r Record) {
	if s.compact {
		s.writeInfo(b, r)
		return
	}
	b.WriteString(s.paint(ansiDim, r.Time.Format("15:04:05")))
	b.WriteByte(' ')
	b.WriteString(s.paint(ansiDebug, "DEBUG"))
	b.WriteString(" " + s.tag(r))
	s.headTail(b, r, true)
	b.WriteByte('\n')
}

// writeInfo 输出标准单行。
func (s *TextSink) writeInfo(b *strings.Builder, r Record) {
	b.WriteString(r.Time.Format(s.timeFormat))
	b.WriteByte(' ')
	b.WriteString(s.paint(levelColor(Info), padLevel(Info)))
	b.WriteString(" " + s.tag(r))
	s.headTail(b, r, false)
	b.WriteByte('\n')
}

// writeWarn 在标准单行上加强调标记。
func (s *TextSink) writeWarn(b *strings.Builder, r Record) {
	b.WriteString(r.Time.Format(s.timeFormat))
	b.WriteByte(' ')
	b.WriteString(s.paint(levelColor(Warn), padLevel(Warn)))
	b.WriteString(" " + s.paint(ansiWarn, "!") + " " + s.tag(r))
	s.headTail(b, r, false)
	b.WriteByte('\n')
}

// writeBlock 输出「标题行 + 缩进明细」，用于 ERROR。
func (s *TextSink) writeBlock(b *strings.Builder, r Record, label string) {
	b.WriteString(r.Time.Format(s.timeFormat))
	b.WriteByte(' ')
	b.WriteString(s.paint(levelColor(r.Level), padLevel(r.Level)))
	b.WriteString(" " + s.tag(r))
	s.head(b, r, false)
	b.WriteByte('\n')
	if detail := s.details(r); detail != "" {
		b.WriteString(detail)
	}
}

// writeFatal 用方框包裹，保证在滚屏里一眼可见。
func (s *TextSink) writeFatal(b *strings.Builder, r Record) {
	const width = 74
	line := strings.Repeat("═", width)
	top := "╔" + line + "\n"
	bottom := "╚" + line + "\n"

	b.WriteString(s.paint(ansiFatal, top))
	b.WriteString(s.paint(ansiFatal, "║ "))
	b.WriteString(r.Time.Format(s.timeFormat))
	b.WriteByte(' ')
	b.WriteString(s.paint(ansiFatal, "FATAL"))
	b.WriteString(" " + s.tag(r))
	s.head(b, r, false)
	b.WriteByte('\n')
	if detail := s.details(r); detail != "" {
		for _, ln := range strings.Split(strings.TrimRight(detail, "\n"), "\n") {
			b.WriteString(s.paint(ansiFatal, "║"))
			b.WriteString(ln + "\n")
		}
	}
	b.WriteString(s.paint(ansiFatal, bottom))
}

// headTail 写「trace + caller + msg + fields + dur + err」的单行版本。
func (s *TextSink) headTail(b *strings.Builder, r Record, compact bool) {
	s.head(b, r, compact)
	for _, f := range r.Fields {
		b.WriteByte(' ')
		b.WriteString(s.field(f))
	}
	if r.Duration > 0 {
		b.WriteString(" dur=" + r.Duration.String())
	}
	if r.Err != nil {
		b.WriteString(" " + s.paint(ansiError, "err="+formatValue(r.Err)))
	}
}

// head 写 trace + caller + msg（不含字段）。
func (s *TextSink) head(b *strings.Builder, r Record, compact bool) {
	if r.TraceID != "" {
		b.WriteString(" trace=")
		b.WriteString(s.paint(ansiTraceCol, r.TraceID))
	}
	if r.Caller != "" && !s.noCaller {
		b.WriteString(" ")
		b.WriteString(s.paint(ansiDim, r.Caller))
	}
	if r.Message != "" {
		if compact {
			b.WriteString(" ")
		} else if r.Level >= Error {
			b.WriteString(" ")
			b.WriteString(s.paint(ansiBold, r.Message))
			return
		} else {
			b.WriteString(" ")
		}
		b.WriteString(r.Message)
	}
}

// details 输出缩进明细：字段、耗时、错误。
func (s *TextSink) details(r Record) string {
	var b strings.Builder
	if len(r.Fields) > 0 {
		b.WriteString("    ")
		for i, f := range r.Fields {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(s.field(f))
		}
		b.WriteByte('\n')
	}
	if r.Duration > 0 {
		b.WriteString("    dur=" + r.Duration.String() + "\n")
	}
	if r.Err != nil {
		b.WriteString("    " + s.paint(ansiError, "err: "+formatValue(r.Err)) + "\n")
	}
	return b.String()
}

// field 渲染单个字段。
func (s *TextSink) field(f Field) string {
	return s.paint(ansiFieldKey, f.Key) + "=" + formatValue(f.Value)
}

// tag 返回 [service] 或 [service/module]。
func (s *TextSink) tag(r Record) string {
	tag := r.Service
	if r.Module != "" {
		tag += "/" + r.Module
	}
	return "[" + tag + "]"
}

// paint 按需着色。
func (s *TextSink) paint(color, text string) string {
	if !s.color || color == "" {
		return text
	}
	return color + text + ansiReset
}

// padLevel 把级别补齐到 5 个字符，保证列对齐。
func padLevel(lv Level) string {
	s := lv.String()
	for len(s) < 5 {
		s += " "
	}
	return s
}

// indentLines 给多行文本加缩进。
func indentLines(text, prefix string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i, ln := range lines {
		lines[i] = prefix + ln
	}
	return strings.Join(lines, "\n") + "\n"
}

// formatValue 把字段值转成可读文本。
func formatValue(v any) string {
	switch x := v.(type) {
	case nil:
		return "<nil>"
	case string:
		if x == "" {
			return `""`
		}
		if strings.ContainsAny(x, " \t\n\"") {
			return fmt.Sprintf("%q", x)
		}
		return x
	case error:
		return x.Error()
	case time.Duration:
		return x.String()
	case time.Time:
		return x.Format("2006-01-02 15:04:05")
	default:
		return fmt.Sprintf("%v", x)
	}
}
