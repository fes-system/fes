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
	want, err := build(root, kitArches, kitPackages, nestedNotices, extraComponents)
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
	for _, name := range []string{"Go standard library and runtime", "modernc.org/sqlite ", "golang.org/x/sys ", "toml11 (compiled into mister-runtime)",
		"SDL_GameControllerDB (embedded in fogcast-tenfoot)",
		"aritm ZX81 tape by Mikael O. Bonnier (embedded in fogcast-kit)",
		"character-display ZX81 tape by maziac (embedded in fogcast-kit)"} {
		if !strings.Contains(string(text), "\n"+name) {
			t.Errorf("notice does not name %q", name)
		}
	}
	if strings.Contains(string(text), "statically linked into pc386-native-capture-reader") {
		t.Error("notice still claims pc386-native-capture-reader links glibc statically")
	}
	// The Go fonts' licence lives beside the TTF sources, not at x/image's root.
	if !strings.Contains(string(text), "Copyright (c) 2016 Bigelow & Holmes Inc.") {
		t.Error("notice lacks the Go fonts' Bigelow & Holmes licence")
	}
	// miekg/dns keeps CloudFlare's copyright in COPYRIGHT, beside its LICENSE.
	if !strings.Contains(string(text), "Copyright 2014 CloudFlare") {
		t.Error("notice lacks github.com/miekg/dns's COPYRIGHT file")
	}
}

// GPL-3.0 section 6(a): the aritm tape ships with its complete source.
func TestNoticeCarriesAritmCorrespondingSource(t *testing.T) {
	root := filepath.Join("..", "..")
	text, err := os.ReadFile(filepath.Join(root, noticePath))
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(filepath.Join(root, "zx81tapes/source/aritm-zx81.bas"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(text), "\n--- aritm-zx81.bas ---\n\n"+string(source)) {
		t.Error("notice does not carry aritm-zx81.bas verbatim")
	}
	if !strings.Contains(string(text), "863e12a32830722acc041359a611cf364f97ea04") {
		t.Error("notice does not name the aritm upstream commit")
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
