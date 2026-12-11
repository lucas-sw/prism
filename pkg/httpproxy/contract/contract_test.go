package contract

import "testing"

func TestStateString(t *testing.T) {
	if StateReady.String() != "ready" {
		t.Fatal(StateReady.String())
	}
}
