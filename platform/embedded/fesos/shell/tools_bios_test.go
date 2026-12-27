// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestBIOSStatusVerifyScanAndImport(t *testing.T) {
	ctx := context.Background()
	fsys := newMemFS(true)
	zx81Data := bytes.Repeat([]byte{0x5A}, 8<<10)
	dcData := bytes.Repeat([]byte{0xD0}, 2<<20)
	dcFlash := bytes.Repeat([]byte{0xF5}, 128<<10)
	badC64 := bytes.Repeat([]byte{0xC6}, 1024)

	// Pre-install valid ZX81 and invalid C64 at their /FES/*.ROM receipt-linked paths.
	if err := fsys.MkdirAll(ctx, "FES"); err != nil {
		t.Fatal(err)
	}
	if err := fsys.ReplaceFile(ctx, "FES/ZX81.ROM", zx81Data); err != nil {
		t.Fatal(err)
	}
	if err := fsys.ReplaceFile(ctx, "FES/C64.ROM", badC64); err != nil {
		t.Fatal(err)
	}
	// Populate /usb0 and /smb0 with Dreamcast candidates plus wrong-size decoy.
	if err := fsys.MkdirAll(ctx, "usb0/bios"); err != nil {
		t.Fatal(err)
	}
	if err := fsys.ReplaceFile(ctx, "usb0/bios/DC_BOOT.BIN", dcData); err != nil {
		t.Fatal(err)
	}
	if err := fsys.ReplaceFile(ctx, "usb0/bios/dc_flash.bin", []byte("wrong size")); err != nil {
		t.Fatal(err)
	}
	if err := fsys.ReplaceFile(ctx, "usb0/bios/random.txt", []byte("ignore")); err != nil {
		t.Fatal(err)
	}
	if err := fsys.MkdirAll(ctx, "smb0"); err != nil {
		t.Fatal(err)
	}
	if err := fsys.ReplaceFile(ctx, "smb0/custom_flash.bin", dcFlash); err != nil {
		t.Fatal(err)
	}

	s := NewSession(Config{FS: fsys})
	run := func(cmd string) (string, string, int) {
		var out, errBuf bytes.Buffer
		rc := s.Exec(ctx, cmd, nil, &out, &errBuf)
		return out.String(), errBuf.String(), rc
	}

	// Status reports receipt-linked ROMs accurately plus missing Dreamcast BIOS/flash.
	out, errOut, rc := run("bios status")
	if rc != 0 || errOut != "" {
		t.Fatalf("bios status: rc=%d err=%q", rc, errOut)
	}
	if !strings.Contains(out, "zx81      OK") || !strings.Contains(out, "/FES/ZX81.ROM") || !strings.Contains(out, "receipt-linked") {
		t.Fatalf("expected zx81 OK (receipt-linked), got:\n%s", out)
	}
	if !strings.Contains(out, "c64       BAD_SIZE") {
		t.Fatalf("expected c64 BAD_SIZE, got:\n%s", out)
	}
	if !strings.Contains(out, "dc-bios   MISSING") {
		t.Fatalf("expected dc-bios MISSING, got:\n%s", out)
	}

	// Verify prints exact SHA-256 for ZX81.
	zxSum := sha256.Sum256(zx81Data)
	out, errOut, rc = run("bios verify zx81")
	if rc != 0 || errOut != "" || !strings.Contains(out, hex.EncodeToString(zxSum[:])) {
		t.Fatalf("bios verify zx81: rc=%d out=%q err=%q", rc, out, errOut)
	}

	// Scan /usb0 matches DC_BOOT.BIN case-insensitively and ignores wrong-size dc_flash.bin.
	out, errOut, rc = run("bios scan /usb0")
	if rc != 0 || errOut != "" || !strings.Contains(out, "dc-bios") || strings.Contains(out, "dc-flash") || !strings.Contains(out, "Found 1 importable BIOS candidate(s)") {
		t.Fatalf("bios scan /usb0: rc=%d out=%q err=%q", rc, out, errOut)
	}

	// Auto-import from /usb0 installs dc_boot.bin and skips on second run without --force.
	out, errOut, rc = run("bios import /usb0")
	if rc != 0 || errOut != "" || !strings.Contains(out, "imported dc-bios") {
		t.Fatalf("bios import /usb0: rc=%d out=%q err=%q", rc, out, errOut)
	}
	if got, err := fsys.ReadFile("fesdata3/firmware/dc/dc_boot.bin"); err != nil || !bytes.Equal(got, dcData) {
		t.Fatalf("imported dc_boot.bin mismatch: len=%d err=%v", len(got), err)
	}
	out, _, rc = run("bios import /usb0")
	if rc != 0 || !strings.Contains(out, "skipped dc-bios") {
		t.Fatalf("expected skip without --force, got rc=%d out=%q", rc, out)
	}
	out, _, rc = run("bios import --force /usb0")
	if rc != 0 || !strings.Contains(out, "imported dc-bios") {
		t.Fatalf("expected overwrite with --force, got rc=%d out=%q", rc, out)
	}

	// Explicit single-file import with custom filename for dc-flash.
	out, errOut, rc = run("bios import /smb0/custom_flash.bin dc-flash")
	if rc != 0 || errOut != "" || !strings.Contains(out, "imported dc-flash") {
		t.Fatalf("bios import explicit dc-flash: rc=%d out=%q err=%q", rc, out, errOut)
	}
	// Wrong size rejected for explicit ID.
	if _, errOut, rc := run("bios import /usb0/bios/dc_flash.bin dc-flash"); rc == 0 || !strings.Contains(errOut, "expected") {
		t.Fatalf("expected size rejection, got rc=%d err=%q", rc, errOut)
	}
	// Receipt-linked ROMs refuse import cleanly so users aren't misled.
	if _, errOut, rc := run("bios import --force /FES/ZX81.ROM zx81"); rc == 0 || !strings.Contains(errOut, "receipt-linked") {
		t.Fatalf("expected receipt-linked refusal, got rc=%d err=%q", rc, errOut)
	}

	// Read-only FS rejected cleanly.
	ro := NewSession(Config{FS: newMemFS(false)})
	var roOut, roErr bytes.Buffer
	if rc := ro.Exec(ctx, "bios import /usb0", nil, &roOut, &roErr); rc == 0 || !strings.Contains(strings.ToLower(roErr.String()), "read-only") {
		t.Fatalf("expected read-only error, got rc=%d err=%q", rc, roErr.String())
	}
}
