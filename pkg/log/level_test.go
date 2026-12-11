package log

import "testing"

func TestParseLevel(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Level
	}{
		{"", Info}, {"info", Info}, {"DEBUG", Debug}, {"warn", Warn},
		{"warning", Warn}, {"error", Error}, {"Fatal", Fatal},
	} {
		got, err := ParseLevel(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ParseLevel(%q) = %v, %v", tc.in, got, err)
		}
	}
	if _, err := ParseLevel("verbose"); err == nil {
		t.Fatal("未知级别应报错")
	}
}

func TestLevelString(t *testing.T) {
	for l, want := range map[Level]string{
		Debug: "DEBUG", Info: "INFO", Warn: "WARN", Error: "ERROR", Fatal: "FATAL",
	} {
		if got := l.String(); got != want {
			t.Fatalf("%d => %q, want %q", l, got, want)
		}
	}
}
