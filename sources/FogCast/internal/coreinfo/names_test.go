package coreinfo

import (
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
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

func TestFamilyListsRecordedMembersByLabel(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	for _, c := range []corecatalog.CoreV2{
		{CoreID: "fes.zx81", FamilyID: "zx81", Label: "Sinclair ZX81", Standing: corecatalog.StandingSupported},
		{CoreID: "fes.ts1000", FamilyID: "zx81", Label: "Timex Sinclair 1000", Standing: corecatalog.StandingExperimental},
		{CoreID: "fes.spectrum", FamilyID: "spectrum", Label: "ZX Spectrum 48K"},
	} {
		if err := s.Put(Entry{SourceID: corecatalog.OfficialSourceID, Core: c}); err != nil {
			t.Fatal(err)
		}
	}
	// A second store reads the same directory back.
	reread := New(dir)
	for _, store := range []*Store{s, reread} {
		got := store.Family("zx81")
		if len(got) != 2 || got[0].Core.CoreID != "fes.zx81" || got[1].Core.CoreID != "fes.ts1000" {
			t.Fatalf("Family(zx81) = %+v", got)
		}
	}
	if err := reread.Put(Entry{Core: corecatalog.CoreV2{CoreID: "fes.zx80", FamilyID: "zx81", Label: "Sinclair ZX80", Standing: corecatalog.StandingExperimental}}); err != nil {
		t.Fatal(err)
	}
	if got := reread.Family("zx81"); len(got) != 3 || got[0].Core.CoreID != "fes.zx81" || got[1].Core.CoreID != "fes.zx80" {
		t.Fatalf("Family after Put = %+v", got)
	}
	if !reread.InFamily("fes.ts1000", "zx81") || reread.InFamily("fes.spectrum", "zx81") {
		t.Fatal("InFamily disagrees with recorded family_id")
	}
	var none *Store
	if none.Family("zx81") != nil || New(filepath.Join(dir, "missing")).Family("zx81") != nil {
		t.Fatal("empty stores listed family members")
	}
}

func TestFirmwareFileComesFromRecordedEntry(t *testing.T) {
	s := New(t.TempDir())
	if err := s.Put(Entry{Core: corecatalog.CoreV2{CoreID: "fes.atari-st", MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "a 192 KiB TOS image"}}}); err != nil {
		t.Fatal(err)
	}
	var none *Store
	if s.FirmwareFile("fes.atari-st") != "a 192 KiB TOS image" || s.FirmwareFile("fes.pong") != "" || none.FirmwareFile("fes.atari-st") != "" {
		t.Fatal("firmware file did not follow the recorded entry")
	}
}

func TestPresentedListsEntriesWithPresentationInOrder(t *testing.T) {
	s := New(t.TempDir())
	for _, c := range []corecatalog.CoreV2{
		{CoreID: "fes.spectrum", Presentation: &corecatalog.PresentationV2{Order: 110}},
		{CoreID: "fes.zx81", Presentation: &corecatalog.PresentationV2{Order: 10}},
		{CoreID: "fes.pong"},
	} {
		if err := s.Put(Entry{Core: c}); err != nil {
			t.Fatal(err)
		}
	}
	got := s.Presented()
	if len(got) != 2 || got[0].CoreID != "fes.zx81" || got[1].CoreID != "fes.spectrum" {
		t.Fatalf("Presented = %+v", got)
	}
	var none *Store
	if none.Presented() != nil {
		t.Fatal("nil store presented cores")
	}
}
