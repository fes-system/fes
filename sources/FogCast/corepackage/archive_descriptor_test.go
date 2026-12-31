// SPDX-License-Identifier: GPL-3.0-or-later

package corepackage

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadArchiveDescriptor(t *testing.T) {
	bundle := filepath.Join("testdata", "core-bundle-v2")
	manifest, err := os.ReadFile(filepath.Join(bundle, "manifests", "valid-basic.toml"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for dst, src := range map[string]string{
		"manifest.toml": "manifests/valid-basic.toml",
		"core.rbf":      "payloads/fes-fixture.rbf",
	} {
		data, err := os.ReadFile(filepath.Join(bundle, src))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, dst), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := CanonicalArchive(dir)
	if err != nil {
		t.Fatal(err)
	}
	d, err := ReadArchiveDescriptor(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("ReadArchiveDescriptor valid: %v", err)
	}
	want, err := decodeManifest(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if d.Core.ID != want.Core.ID || d.Format != want.Format {
		t.Fatalf("got (%q, %d), want (%q, %d)", d.Core.ID, d.Format, want.Core.ID, want.Format)
	}

	// Prefix containing only manifest.toml header + body + padding succeeds without payload.
	if _, err := ReadArchiveDescriptor(bytes.NewReader(raw[:min(len(raw), 512+len(manifest)+1024)])); err != nil {
		t.Fatalf("ReadArchiveDescriptor prefix failed: %v", err)
	}

	// Missing manifest.toml.
	var noManifest bytes.Buffer
	tw := tar.NewWriter(&noManifest)
	_ = tw.WriteHeader(&tar.Header{Name: "core.rbf", Mode: 0o644, Size: 4, Typeflag: tar.TypeReg})
	_, _ = tw.Write([]byte("abcd"))
	_ = tw.Close()
	if _, err := ReadArchiveDescriptor(bytes.NewReader(noManifest.Bytes())); err == nil || !strings.Contains(err.Error(), "missing manifest.toml") {
		t.Fatalf("missing manifest err = %v", err)
	}

	// Oversized manifest.toml.
	var oversized bytes.Buffer
	tw = tar.NewWriter(&oversized)
	_ = tw.WriteHeader(&tar.Header{Name: "manifest.toml", Mode: 0o644, Size: MaxManifestSize + 1, Typeflag: tar.TypeReg})
	_, _ = tw.Write(bytes.Repeat([]byte{'a'}, MaxManifestSize+1))
	_ = tw.Close()
	if _, err := ReadArchiveDescriptor(bytes.NewReader(oversized.Bytes())); err == nil {
		t.Fatal("oversized manifest accepted")
	}

	// Nil reader.
	if _, err := ReadArchiveDescriptor(nil); err == nil {
		t.Fatal("nil reader accepted")
	}
}
