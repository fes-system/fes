package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The committed notice must match what the current go.mod and native
// third_party tree produce, or a bundle would ship stale licence text.
func TestCommittedNoticeIsCurrent(t *testing.T) {
	root := filepath.Join("..", "..")
	want, err := build(root, kitArches, kitPackages, nativeComponents)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, noticePath))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is stale; run `go run ./cmd/kit-software-notices` from sources/FogCast", noticePath)
	}
}

func TestNoticeNamesEveryLinkedModuleAndNativeComponent(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("..", "..", noticePath))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Go standard library and runtime", "modernc.org/sqlite ", "golang.org/x/sys ", "toml11 (compiled into mister-runtime)"} {
		if !strings.Contains(string(text), "\n"+name) {
			t.Errorf("notice does not name %q", name)
		}
	}
}

func TestLicenceFilesFailsClosedForThirdPartyModule(t *testing.T) {
	dir := t.TempDir()
	if _, err := licenceFiles(dir, false); err == nil {
		t.Fatal("module with no licence file was accepted")
	}
	parent := t.TempDir()
	if err := os.WriteFile(filepath.Join(parent, "LICENSE"), []byte("text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(parent, "module")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := licenceFiles(child, false); err == nil {
		t.Fatal("third-party module borrowed a parent directory's licence")
	}
	files, err := licenceFiles(child, true)
	if err != nil || len(files) != 1 || filepath.Base(files[0]) != "LICENSE" {
		t.Fatalf("local module licence = %v, %v", files, err)
	}
}
