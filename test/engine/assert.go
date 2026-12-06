package engine

import (
	"fmt"
	"strings"
)

// doAssert 执行一次性断言。
func (r *Runner) doAssert(st Step) (string, string) {
	events := r.sb.Events()
	cmd := findCmd(r.sb.Adapter.Commands(), st.Cmd)
	var code uint32
	name := st.Cmd
	if cmd != nil {
		code = cmd.Code
	}

	var in, out, errs int
	for _, e := range events {
		if cmd != nil && e.Cmd != code {
			continue
		}
		switch e.Dir {
		case "in":
			in++
		case "out":
			out++
		}
		if e.Outcome != "ok" {
			errs++
		}
	}

	min := func(def float64) float64 {
		if st.Min != nil {
			return *st.Min
		}
		return def
	}

	switch strings.ToLower(st.What) {
	case "in", "received":
		if float64(in) < min(1) {
			return "fail", fmt.Sprintf("%s 期望至少 %v 次入站，实际 %d", name, min(1), in)
		}
		return "pass", fmt.Sprintf("%s 入站 %d 次", name, in)
	case "out", "sent":
		if float64(out) < min(1) {
			return "fail", fmt.Sprintf("%s 期望至少 %v 次出站，实际 %d", name, min(1), out)
		}
		return "pass", fmt.Sprintf("%s 出站 %d 次", name, out)
	case "no_error":
		if errs > 0 {
			return "fail", fmt.Sprintf("出现 %d 条错误帧", errs)
		}
		return "pass", "无错误帧"
	case "count":
		total := in + out
		if float64(total) < min(1) {
			return "fail", fmt.Sprintf("总帧数 %d 小于期望 %v", total, min(1))
		}
		if st.Max != nil && float64(total) > *st.Max {
			return "fail", fmt.Sprintf("总帧数 %d 超过上限 %v", total, *st.Max)
		}
		return "pass", fmt.Sprintf("总帧数 %d", total)
	default:
		return "fail", "未知断言 " + st.What
	}
}
