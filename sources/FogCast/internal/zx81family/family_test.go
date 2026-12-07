package zx81family

import "testing"

func TestKnownCoversTheZX81Shell(t *testing.T) {
	for _, id := range []string{"fes.zx81", "fes.zx80", "fes.ts1000", "fes.ts1500"} {
		if !Known(id) {
			t.Fatalf("%s is a ZX81-family machine", id)
		}
	}
	if Known("fes.pong") {
		t.Fatal("pong is not a ZX81-family machine")
	}
}
