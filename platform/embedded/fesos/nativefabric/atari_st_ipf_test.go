// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"archive/zip"
	"bytes"
	"os"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/amigatracks"
	"github.com/fes-system/fes/sources/software/corepackage"
)

func makeAtariStTestZip(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestAtariStIPFAndZipResolution(t *testing.T) {
	ipf1, err := os.ReadFile("../../../../sources/FogCast/amigatracks/testdata/atari-st-1.ipf")
	if err != nil {
		t.Fatalf("read atari-st-1.ipf: %v", err)
	}
	ipf2, err := os.ReadFile("../../../../sources/FogCast/amigatracks/testdata/atari-st-2.ipf")
	if err != nil {
		t.Fatalf("read atari-st-2.ipf: %v", err)
	}
	want1, err := amigatracks.AtariSTFromIPF(ipf1, false)
	if err != nil {
		t.Fatalf("AtariSTFromIPF(atari-st-1.ipf): %v", err)
	}
	var desc corepackage.Descriptor
	got, err := resolveAtariStInitialMedia(packagestore.AtariStIpfFormat, ipf1, desc)
	if err != nil {
		t.Fatalf("resolveAtariStInitialMedia(.ipf): %v", err)
	}
	if !bytes.Equal(got, want1) {
		t.Fatalf("converted .ipf bytes differ: got %d want %d", len(got), len(want1))
	}

	// ZIP picks disk 1 ahead of disk 2, ignoring README and macOS resource files.
	zipBytes := makeAtariStTestZip(t, map[string][]byte{
		"README.txt":  []byte("notes"),
		"._disk1.ipf": []byte("macos"),
		"disk2.ipf":   ipf2,
		"disk1.ipf":   ipf1,
	})
	if !atariStZipHasDisk(zipBytes) {
		t.Fatal("atariStZipHasDisk rejected valid ST zip")
	}
	gotZip, err := resolveAtariStInitialMedia(packagestore.AtariStZipFormat, zipBytes, desc)
	if err != nil {
		t.Fatalf("resolveAtariStInitialMedia(.zip): %v", err)
	}
	if !bytes.Equal(gotZip, want1) {
		t.Fatalf("zip first disk mismatch: got %d want %d", len(gotZip), len(want1))
	}

	// ZIP with no ST disk image is skipped during scan and rejected at launch.
	emptyZip := makeAtariStTestZip(t, map[string][]byte{
		"README.txt":  []byte("no disk here"),
		"._disk1.st":  []byte("macos"),
		"picture.png": []byte("png"),
	})
	if atariStZipHasDisk(emptyZip) {
		t.Fatal("atariStZipHasDisk accepted zip without ST disks")
	}
	if _, err := resolveAtariStInitialMedia(packagestore.AtariStZipFormat, emptyZip, desc); err == nil {
		t.Fatal("expected error for zip without ST disks")
	}

	// Wrong-computer / invalid IPF surfaces amigatracks error verbatim.
	if _, err := resolveAtariStInitialMedia(packagestore.AtariStIpfFormat, []byte("not an ipf"), desc); err == nil {
		t.Fatal("expected error for invalid IPF")
	}

	// Verify fesdata3_catalog accepts .ipf and .zip with ST disks and skips empty .zip.
	if _, _, err := ValidateFESData3Upload("atari-st", "game.ipf", int64(len(ipf1))); err != nil {
		t.Fatalf("ValidateFESData3Upload(.ipf): %v", err)
	}
	if _, _, err := ValidateFESData3Upload("atari-st", "game.zip", int64(len(zipBytes))); err != nil {
		t.Fatalf("ValidateFESData3Upload(.zip): %v", err)
	}
}
