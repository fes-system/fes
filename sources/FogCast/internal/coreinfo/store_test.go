package coreinfo

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/DeanoC/FogCast/corecatalog"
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
