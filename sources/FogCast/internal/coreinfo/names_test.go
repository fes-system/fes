package coreinfo

import (
	"testing"

	"github.com/DeanoC/FogCast/corecatalog"
)

func labelledStore(t *testing.T, labels map[string]string) *Store {
	t.Helper()
	s := New(t.TempDir())
	for id, label := range labels {
		if err := s.Put(Entry{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{CoreID: id, Label: label}}); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestNameUsesRecordedLabelThenPackageName(t *testing.T) {
	s := labelledStore(t, map[string]string{"fes.zx81": "Sinclair ZX81", "mister.megadrive": "Sega Mega Drive"})
	for _, tc := range []struct{ id, fallback, want string }{
		{"fes.zx81", "Diagnostic package HIL790", "Sinclair ZX81"},
		{"mister.megadrive", "", "Sega Mega Drive"},
		{"fes.future", "My custom core HIL790", "My custom core HIL790"},
		{"fes.future", "", "fes.future"},
		{"fes.Pong", "", "fes.Pong"},
	} {
		if got := s.Name(tc.id, tc.fallback); got != tc.want {
			t.Errorf("Name(%s, %q) = %q, want %q", tc.id, tc.fallback, got, tc.want)
		}
	}
	var none *Store
	if got := none.Name("fes.zx81", "ZX81 package"); got != "ZX81 package" {
		t.Errorf("nil store Name = %q", got)
	}
}
