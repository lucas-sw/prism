package server

import "testing"

func TestParseRange(t *testing.T) {
	const size = int64(1000)
	cases := []struct {
		in      string
		wantS   int64
		wantE   int64
		wantErr bool
	}{
		{"bytes=0-99", 0, 99, false},
		{"bytes=100-", 100, 999, false},
		{"bytes=-100", 900, 999, false},
		{"bytes=0-5000", 0, 999, false},
		{"bytes=1000-", 0, 0, true},
		{"bytes=bad", 0, 0, true},
		{"items=0-1", 0, 0, true},
	}
	for _, c := range cases {
		s, e, err := ParseRange(c.in, size)
		if (err != nil) != c.wantErr {
			t.Fatalf("%q err=%v", c.in, err)
		}
		if !c.wantErr && (s != c.wantS || e != c.wantE) {
			t.Fatalf("%q = %d-%d, want %d-%d", c.in, s, e, c.wantS, c.wantE)
		}
	}
}
