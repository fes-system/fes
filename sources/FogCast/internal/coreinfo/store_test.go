package coreinfo

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
)

func TestPutGetRoundTrip(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "core-info"))
	if _, ok, err := s.Get("fes.zx81"); ok || err != nil {
		t.Fatalf("Get before Put = %v, %v", ok, err)
	}
	want := Entry{SourceID: "org.fes.official", PackageID: "abc", Core: corecatalog.CoreV2{CoreID: "fes.zx81", Label: "Sinclair ZX81", FamilyID: "zx81"}}
	if err := s.Put(want); err != nil {
		t.Fatal(err)
	}
	want.Core.Label = "Sinclair ZX81 (rev 2)"
	if err := s.Put(want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Get("fes.zx81")
	if err != nil || !ok {
		t.Fatalf("Get = %v, %v", ok, err)
	}
	if got.SourceID != want.SourceID || got.PackageID != want.PackageID || got.Core.Label != want.Core.Label || got.Core.FamilyID != "zx81" {
		t.Fatalf("Get = %+v, want %+v", got, want)
	}
	files, _ := os.ReadDir(s.dir)
	if len(files) != 1 {
		t.Fatalf("store holds %d files, want 1", len(files))
	}
}

func TestRejectsUnsafeCoreID(t *testing.T) {
	s := New(t.TempDir())
	for _, id := range []string{"", "../x", "fes/../../etc", "other.core"} {
		if err := s.Put(Entry{Core: corecatalog.CoreV2{CoreID: id}}); err == nil {
			t.Fatalf("Put(%q) succeeded", id)
		}
		if _, _, err := s.Get(id); err == nil {
			t.Fatalf("Get(%q) succeeded", id)
		}
	}
}

func TestGetToleratesNewerFieldsAndRejectsMismatch(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	if err := os.WriteFile(filepath.Join(dir, "fes.c64.json"), []byte(`{"source_id":"s","core":{"core_id":"fes.c64","label":"Commodore 64","future":1},"later":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := s.Get("fes.c64"); err != nil || !ok || got.Core.Label != "Commodore 64" {
		t.Fatalf("Get = %+v, %v, %v", got, ok, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fes.sms.json"), []byte(`{"core":{"core_id":"fes.c64"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get("fes.sms"); err == nil {
		t.Fatal("Get accepted an entry for another core")
	}
}

func TestReleasedFollowsRecordedScope(t *testing.T) {
	s := New(t.TempDir())
	for id, scope := range map[string]corecatalog.ReleaseScope{
		"fes.zx81": corecatalog.ReleaseV1, "fes.pc386": corecatalog.ReleaseV2,
		"fes.sms": corecatalog.ReleaseHeldBack, "fes.pong": "",
	} {
		if err := s.Put(Entry{Core: corecatalog.CoreV2{CoreID: id, ReleaseScope: scope}}); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]bool{"fes.zx81": true, "fes.pc386": true, "fes.sms": false, "fes.pong": false, "fes.c64": false} {
		if got := s.Released(id); got != want {
			t.Errorf("Released(%s) = %v, want %v", id, got, want)
		}
	}
	var none *Store
	if none.Released("fes.zx81") {
		t.Error("nil store released a core")
	}
	// A later install changes the answer without a restart.
	if err := s.Put(Entry{Core: corecatalog.CoreV2{CoreID: "fes.sms", ReleaseScope: corecatalog.ReleaseV1}}); err != nil {
		t.Fatal(err)
	}
	if !s.Released("fes.sms") {
		t.Error("Released did not see the newer entry")
	}
}

func TestFromRecordsIsReadOnlyAndAnswersFromRecords(t *testing.T) {
	s := FromRecords([]corecatalog.CoreRecord{
		{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{CoreID: "fes.zx81", Label: "Sinclair ZX81", FamilyID: "zx81", ReleaseScope: corecatalog.ReleaseV1}},
		{Core: corecatalog.CoreV2{CoreID: "not a core id"}},
	})
	if got, ok, err := s.Get("fes.zx81"); err != nil || !ok || got.Core.Label != "Sinclair ZX81" {
		t.Fatalf("Get = %+v, %v, %v", got, ok, err)
	}
	if _, ok, err := s.Get("fes.pong"); ok || err != nil {
		t.Fatalf("Get missing = %v, %v", ok, err)
	}
	if !s.Released("fes.zx81") || s.Released("fes.pong") || s.Name("fes.zx81", "") != "Sinclair ZX81" || len(s.Family("zx81")) != 1 {
		t.Fatal("records store does not answer like a recorded store")
	}
	if err := s.Put(Entry{Core: corecatalog.CoreV2{CoreID: "fes.pong"}}); err == nil {
		t.Fatal("Put on a records store succeeded")
	}
}

func TestListedFollowsReleaseScopeAndInstallation(t *testing.T) {
	s := New(t.TempDir())
	for id, scope := range map[string]corecatalog.ReleaseScope{"fes.zx81": corecatalog.ReleaseV1, "fes.pong": corecatalog.ReleaseHeldBack, "fes.amiga-1200": corecatalog.ReleaseHeldBack} {
		if err := s.Put(Entry{Installed: id == "fes.amiga-1200", Core: corecatalog.CoreV2{CoreID: id, ReleaseScope: scope}}); err != nil {
			t.Fatal(err)
		}
	}
	// A restart reads the mark back from disk.
	s = New(s.dir)
	if !s.Listed("fes.zx81") || s.Listed("fes.pong") || !s.Listed("fes.amiga-1200") || s.Listed("fes.unrecorded") {
		t.Fatal("listed cores do not follow scope and installation")
	}
	if s.Released("fes.amiga-1200") {
		t.Fatal("installing a core changed its release scope")
	}
	if err := s.Uninstalled("fes.amiga-1200"); err != nil {
		t.Fatal(err)
	}
	if err := s.Uninstalled("fes.unrecorded"); err != nil {
		t.Fatal(err)
	}
	if New(s.dir).Listed("fes.amiga-1200") || !s.Listed("fes.zx81") {
		t.Fatal("removal did not clear the mark")
	}
	var none *Store
	if none.Listed("fes.zx81") {
		t.Fatal("a nil store listed a core")
	}
}

func TestUpdateIsOneStep(t *testing.T) {
	s := New(t.TempDir())
	const id = "fes.c64"
	if err := s.Put(Entry{Core: corecatalog.CoreV2{CoreID: id}}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.Update(id, func(e Entry, _ bool, _ error) (Entry, bool) {
				e.PackageID += "x"
				return e, true
			}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if e, _, err := s.Get(id); err != nil || len(e.PackageID) != 20 {
		t.Fatalf("after 20 updates: %q, %v", e.PackageID, err)
	}
	if err := s.Update(id, func(e Entry, _ bool, _ error) (Entry, bool) {
		e.Core.CoreID = "fes.sms"
		return e, true
	}); err == nil {
		t.Fatal("an update renamed its core")
	}
}
