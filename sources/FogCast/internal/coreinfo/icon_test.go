package coreinfo

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
)

func TestIconMatchesRecordedDigest(t *testing.T) {
	s := New(t.TempDir())
	png := []byte("\x89PNG fake icon")
	sum := sha256.Sum256(png)
	entry := Entry{SourceID: "official", Core: corecatalog.CoreV2{CoreID: "fes.zx81",
		Icon: &corecatalog.BlobRef{URL: "blobs/icon", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(png))}}}
	if err := s.Put(entry); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Icon("fes.zx81"); ok {
		t.Fatal("icon reported before download")
	}
	p, err := s.IconPath("fes.zx81")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, png, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok := s.Icon("fes.zx81"); !ok || string(got) != string(png) {
		t.Fatalf("icon = %q, %v", got, ok)
	}
	if err := os.WriteFile(p, []byte("\x89PNG other icon"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Icon("fes.zx81"); ok {
		t.Fatal("stale icon accepted")
	}
	if ids, err := s.coreIDs(); err != nil || len(ids) != 1 {
		t.Fatalf("icon file listed as a core: %v %v", ids, err)
	}
	if _, ok := (*Store)(nil).Icon("fes.zx81"); ok {
		t.Fatal("nil store has an icon")
	}
}
