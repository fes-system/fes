package zx81family

import "testing"

func TestKnownAndSavesCoverTheZX81Shell(t *testing.T) {
	for _, id := range []string{"fes.zx81", "fes.zx80", "fes.ts1000", "fes.ts1500"} {
		if !Known(id) {
			t.Fatalf("%s is a ZX81-family machine", id)
		}
	}
	if Known("fes.pong") {
		t.Fatal("pong is not a ZX81-family machine")
	}
	if !Saves("fes.zx81") || !Saves("fes.ts1000") || !Saves("fes.ts1500") {
		t.Fatal("ZX81 ROM models save")
	}
	if Saves("fes.zx80") || Saves("fes.pong") {
		t.Fatal("ZX80 and other cores have no ZX81 SAVE")
	}
}
