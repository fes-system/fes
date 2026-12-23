// SPDX-License-Identifier: GPL-3.0-or-later
package dualboot

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFSCheckRequestAndScheduleLifecycle(t *testing.T) {
	dir := t.TempDir()
	fesDir := filepath.Join(dir, "FES")
	if err := os.MkdirAll(fesDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Missing request/log is clean.
	st, err := ReadFSCheckStatus(dir)
	if err != nil || st.Pending || st.HasLastLog {
		t.Fatalf("unexpected initial status: st=%+v err=%v", st, err)
	}

	// Refuse scheduling without a valid FesOS payload.
	if _, err := ScheduleFSCheck(dir, FSCheckTargetFAT, OSLinux); !errors.Is(err, ErrPayloadUnavailable) {
		t.Fatalf("expected ErrPayloadUnavailable without UPLOAD.BIN, got %v", err)
	}

	// Write valid FesOS FIT and schedule offline repair returning to Linux.
	if err := os.WriteFile(filepath.Join(fesDir, "UPLOAD.BIN"), validFesOSFITBytes(t), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := ScheduleFSCheck(dir, FSCheckTargetAll, OSLinux)
	if err != nil {
		t.Fatalf("ScheduleFSCheck: %v", err)
	}
	if res.Target != FSCheckTargetAll || res.Return != OSLinux || res.Next != OSFesOS {
		t.Fatalf("unexpected schedule result: %+v", res)
	}

	// Verify BOOT.CFG still parses strictly with format=1 and next=fesos.
	cfg, src, err := ReadFile(dir)
	if err != nil || src != "file" || cfg.Next != OSFesOS {
		t.Fatalf("unexpected boot config: cfg=%+v src=%s err=%v", cfg, src, err)
	}

	// Empty (0-byte) FSCK.LOG must be returned without io.EOF error.
	if err := os.WriteFile(filepath.Join(fesDir, "FSCK.LOG"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, hasLog, err := ReadFSCheckLogFile(dir); err != nil || !hasLog || got != "" {
		t.Fatalf("empty FSCK.LOG: got=%q hasLog=%t err=%v", got, hasLog, err)
	}

	// Write a mock FSCK.LOG and read status back.
	if err := os.WriteFile(filepath.Join(fesDir, "FSCK.LOG"), []byte("result=CLEAN\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err = ReadFSCheckStatus(dir)
	if err != nil || !st.Pending || st.PendingTarget != FSCheckTargetAll || st.PendingReturn != OSLinux || !st.HasLastLog || !strings.Contains(st.LastLog, "result=CLEAN") {
		t.Fatalf("unexpected status after schedule: st=%+v err=%v", st, err)
	}

	// Cancel removes FES/FSCK.REQ cleanly.
	cleared, err := ClearFSCheckRequestFile(dir)
	if err != nil || !cleared {
		t.Fatalf("ClearFSCheckRequestFile: cleared=%t err=%v", cleared, err)
	}
	if cleared, err := ClearFSCheckRequestFile(dir); err != nil || cleared {
		t.Fatalf("second ClearFSCheckRequestFile: cleared=%t err=%v", cleared, err)
	}

	// Reject malformed request contents and symlinked FES dir.
	bad := []string{
		"",
		"format=2\ntarget=fat\nreturn=linux\n",
		"format=1\ntarget=ext4\nreturn=linux\n",
		"format=1\ntarget=fat\nreturn=dos\n",
		"format=1\ntarget=fat\nreturn=linux\nextra=1\n",
		strings.Repeat("x", FSCheckReqMaxBytes+1),
	}
	for _, tc := range bad {
		if _, err := ParseFSCheckRequest([]byte(tc)); !errors.Is(err, ErrInvalidFSCheckReq) {
			t.Fatalf("expected ErrInvalidFSCheckReq for %q, got %v", tc, err)
		}
	}

	linkRoot := t.TempDir()
	if err := os.Symlink(fesDir, filepath.Join(linkRoot, "FES")); err != nil {
		t.Fatal(err)
	}
	if err := WriteFSCheckRequestFile(linkRoot, FSCheckRequest{Target: FSCheckTargetFAT, Return: OSLinux}); !errors.Is(err, ErrInvalidFSCheckReq) {
		t.Fatalf("expected symlink FES dir rejection, got %v", err)
	}
}
