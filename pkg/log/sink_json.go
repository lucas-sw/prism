package log

import (
	"encoding/json"
	"io"
	"sync"
	"time"
)

// JSONSink 输出单行 JSON，适合被采集端（filebeat / promtail / OTel）解析。
type JSONSink struct {
	mu  sync.Mutex
	w   io.Writer
	enc *json.Encoder
}

// NewJSONSink 创建 JSON Sink。
func NewJSONSink(w io.Writer) *JSONSink {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return &JSONSink{w: w, enc: enc}
}

// Write 实现 Sink。
func (s *JSONSink) Write(r Record) {
	m := make(map[string]any, 12+len(r.Fields))
	m["time"] = r.Time.Format(time.RFC3339Nano)
	m["level"] = r.Level.String()
	m["service"] = r.Service
	if r.Group != "" && r.Group != r.Service {
		m["group"] = r.Group
	}
	if r.Module != "" {
		m["module"] = r.Module
	}
	if r.TraceID != "" {
		m["trace_id"] = r.TraceID
	}
	if r.Caller != "" {
		m["caller"] = r.Caller
	}
	if r.Message != "" {
		m["msg"] = r.Message
	}
	for _, f := range r.Fields {
		key := f.Key
		if _, ok := m[key]; ok {
			key = "f_" + key
		}
		m[key] = jsonValue(f.Value)
	}
	if r.Duration > 0 {
		m["dur_ms"] = float64(r.Duration) / float64(time.Millisecond)
	}
	if r.Err != nil {
		m["err"] = r.Err.Error()
	}
	if r.Stack != "" {
		m["stack"] = r.Stack
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.enc.Encode(m)
}

// jsonValue 保证错误值能被 JSON 编码。
func jsonValue(v any) any {
	if err, ok := v.(error); ok {
		return err.Error()
	}
	if d, ok := v.(time.Duration); ok {
		return d.String()
	}
	return v
}
