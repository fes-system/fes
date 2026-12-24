// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path"
	"strings"
	"testing"
	"time"
)

func putMemFile(t *testing.T, fsys *memFS, rel string, data []byte) {
	t.Helper()
	ctx := context.Background()
	if dir := path.Dir(rel); dir != "." && dir != "" {
		if err := fsys.MkdirAll(ctx, dir); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := fsys.ReplaceFile(ctx, rel, data); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func readMemFileStr(t *testing.T, fsys *memFS, rel string) string {
	t.Helper()
	b, err := fsys.ReadFile(rel)
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

func TestDevModeAndSSHStatus(t *testing.T) {
	ctx := context.Background()
	st := DevModeStatus{Enabled: false, Hold: false}
	sshRunning := false

	sess := NewSession(Config{
		Tools: Tools{
			DevMode: &DevModeOps{
				Get: func(context.Context) (DevModeStatus, error) {
					return st, nil
				},
				Set: func(_ context.Context, enabled, hold bool) (DevModeStatus, error) {
					if hold && !enabled {
						return DevModeStatus{}, errors.New("dev mode off")
					}
					if !enabled {
						hold = false
					}
					st = DevModeStatus{Enabled: enabled, Hold: hold}
					sshRunning = enabled
					return st, nil
				},
			},
			SSH: &SSHOps{
				Status: func(context.Context) (SSHConfigSummary, error) {
					return SSHConfigSummary{
						Configured:   true,
						Running:      sshRunning,
						Port:         22,
						Username:     "fes",
						HasPassword:  true,
						DevMode:      st.Enabled,
						DevModeKnown: true,
					}, nil
				},
			},
		},
	})

	// hold on refused while disabled.
	var out, errBuf bytes.Buffer
	if rc := sess.Exec(ctx, "devmode hold on", nil, &out, &errBuf); rc == 0 {
		t.Fatalf("expected hold on to fail while disabled, stdout=%q stderr=%q", out.String(), errBuf.String())
	}

	// enable devmode, verify ssh status shows DevMode: true.
	out.Reset()
	errBuf.Reset()
	if rc := sess.Exec(ctx, "devmode on", nil, &out, &errBuf); rc != 0 {
		t.Fatalf("devmode on failed rc=%d stderr=%q", rc, errBuf.String())
	}
	if !strings.Contains(out.String(), "Enabled:       true") {
		t.Fatalf("unexpected devmode on output: %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if rc := sess.Exec(ctx, "ssh status", nil, &out, &errBuf); rc != 0 {
		t.Fatalf("ssh status failed rc=%d stderr=%q", rc, errBuf.String())
	}
	if !strings.Contains(out.String(), "DevMode:       true") {
		t.Fatalf("expected DevMode: true in ssh status, got %q", out.String())
	}

	// hold on / hold off / off.
	out.Reset()
	errBuf.Reset()
	if rc := sess.Exec(ctx, "devmode hold on", nil, &out, &errBuf); rc != 0 || !st.Hold {
		t.Fatalf("devmode hold on failed rc=%d st=%+v stderr=%q", rc, st, errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if rc := sess.Exec(ctx, "devmode hold off", nil, &out, &errBuf); rc != 0 || st.Hold {
		t.Fatalf("devmode hold off failed rc=%d st=%+v stderr=%q", rc, st, errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if rc := sess.Exec(ctx, "devmode off", nil, &out, &errBuf); rc != 0 || st.Enabled {
		t.Fatalf("devmode off failed rc=%d st=%+v stderr=%q", rc, st, errBuf.String())
	}
}

func TestBootRollback(t *testing.T) {
	ctx := context.Background()
	var gotReboot bool
	missing := false

	sess := NewSession(Config{
		Tools: Tools{
			Boot: &BootOps{
				Rollback: func(_ context.Context, rebootNow bool) (BootRollbackResult, error) {
					if missing {
						return BootRollbackResult{}, errors.New("FES/UPLOAD.BAK missing")
					}
					gotReboot = rebootNow
					return BootRollbackResult{
						SHA256:       strings.Repeat("a", 64),
						TrialCleared: true,
						Rebooting:    rebootNow,
					}, nil
				},
			},
		},
	})

	var out, errBuf bytes.Buffer
	if rc := sess.Exec(ctx, "boot rollback", nil, &out, &errBuf); rc != 0 {
		t.Fatalf("boot rollback failed rc=%d stderr=%q", rc, errBuf.String())
	}
	if gotReboot {
		t.Fatal("expected rebootNow=false")
	}
	if !strings.Contains(out.String(), "trial_cleared=true") || !strings.Contains(out.String(), "run 'reboot'") {
		t.Fatalf("unexpected rollback output: %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if rc := sess.Exec(ctx, "boot rollback --reboot", nil, &out, &errBuf); rc != 0 {
		t.Fatalf("boot rollback --reboot failed rc=%d stderr=%q", rc, errBuf.String())
	}
	if !gotReboot || !strings.Contains(out.String(), "Rebooting into restored image") {
		t.Fatalf("unexpected rollback --reboot output: %q (reboot=%t)", out.String(), gotReboot)
	}

	missing = true
	out.Reset()
	errBuf.Reset()
	if rc := sess.Exec(ctx, "boot rollback", nil, &out, &errBuf); rc == 0 {
		t.Fatalf("expected error when backup missing, got stdout=%q", out.String())
	}
}

func TestBackupRestoreRoundTripAndRejections(t *testing.T) {
	ctx := context.Background()
	fsys := newMemFS(true)
	putMemFile(t, fsys, "FES/PREFS.JSON", []byte(`{"theme":"retro"}`))
	putMemFile(t, fsys, "FES/NET.CFG", []byte(`{"mode":"dhcp"}`))
	putMemFile(t, fsys, "FES/SAVES/nes/game.sav", []byte("save-data-1234"))
	putMemFile(t, fsys, "FES/SAVES/backups/skip.zip", []byte("must-skip"))
	putMemFile(t, fsys, "FES/UPLOAD.BIN", []byte("protected-fit"))

	syncCalls := 0
	sess := NewSession(Config{
		FS: fsys,
		Tools: Tools{
			Now: func() time.Time { return time.Date(2026, 12, 24, 5, 30, 0, 0, time.UTC) },
			FSCheck: &FSCheckOps{
				Sync: func(context.Context) error {
					syncCalls++
					return nil
				},
			},
		},
	})

	// 1. Default backup (no /fesdata3 -> /FES/BACKUPS/BACKUP-20261224-053000.ZIP).
	var out, errBuf bytes.Buffer
	if rc := sess.Exec(ctx, "backup", nil, &out, &errBuf); rc != 0 {
		t.Fatalf("backup failed rc=%d stderr=%q", rc, errBuf.String())
	}
	wantPath := "FES/BACKUPS/BACKUP-20261224-053000.ZIP"
	if _, err := fsys.Stat(wantPath); err != nil {
		t.Fatalf("expected backup archive at %s: %v (stdout=%q)", wantPath, err, out.String())
	}
	if syncCalls != 1 {
		t.Fatalf("expected Sync to be called once, got %d", syncCalls)
	}

	// 2. backup list shows the archive.
	out.Reset()
	errBuf.Reset()
	if rc := sess.Exec(ctx, "backup list", nil, &out, &errBuf); rc != 0 {
		t.Fatalf("backup list failed rc=%d stderr=%q", rc, errBuf.String())
	}
	if !strings.Contains(out.String(), "/FES/BACKUPS/BACKUP-20261224-053000.ZIP") {
		t.Fatalf("unexpected backup list output: %q", out.String())
	}

	// 3. restore -l lists allowlisted files and excludes backups/ + UPLOAD.BIN.
	out.Reset()
	errBuf.Reset()
	if rc := sess.Exec(ctx, "restore -l /"+wantPath, nil, &out, &errBuf); rc != 0 {
		t.Fatalf("restore -l failed rc=%d stderr=%q", rc, errBuf.String())
	}
	for _, want := range []string{"/FES/PREFS.JSON", "/FES/NET.CFG", "/FES/SAVES/nes/game.sav"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("restore -l missing %s: %q", want, out.String())
		}
	}
	for _, forbid := range []string{"skip.zip", "UPLOAD.BIN"} {
		if strings.Contains(out.String(), forbid) {
			t.Fatalf("restore -l unexpectedly contained %s: %q", forbid, out.String())
		}
	}

	// 4. Mutate & delete, then restore round-trip.
	putMemFile(t, fsys, "FES/PREFS.JSON", []byte(`{"theme":"broken"}`))
	if err := fsys.RemoveFile(ctx, "FES/SAVES/nes/game.sav"); err != nil {
		t.Fatalf("remove game.sav: %v", err)
	}
	out.Reset()
	errBuf.Reset()
	if rc := sess.Exec(ctx, "restore /"+wantPath, nil, &out, &errBuf); rc != 0 {
		t.Fatalf("restore failed rc=%d stderr=%q", rc, errBuf.String())
	}
	if got := readMemFileStr(t, fsys, "FES/PREFS.JSON"); got != `{"theme":"retro"}` {
		t.Fatalf("PREFS.JSON not restored: %q", got)
	}
	if got := readMemFileStr(t, fsys, "FES/SAVES/nes/game.sav"); got != "save-data-1234" {
		t.Fatalf("game.sav not restored: %q", got)
	}
	if syncCalls != 2 {
		t.Fatalf("expected Sync to be called after restore, got %d", syncCalls)
	}

	// 5. Reject tampered SHA-256 without modifying existing files.
	putMemFile(t, fsys, "FES/PREFS.JSON", []byte(`{"theme":"keep-me"}`))
	makeZip := func(files map[string][]byte, m backupManifest) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for k, v := range files {
			w, _ := zw.Create(k)
			_, _ = w.Write(v)
		}
		mb, _ := json.Marshal(m)
		mw, _ := zw.Create(backupManifestName)
		_, _ = mw.Write(mb)
		_ = zw.Close()
		return buf.Bytes()
	}
	tamperedSum := sha256.Sum256([]byte("other"))
	putMemFile(t, fsys, "FES/BACKUPS/TAMPER.ZIP", makeZip(
		map[string][]byte{"FES/PREFS.JSON": []byte(`{"theme":"evil"}`)},
		backupManifest{
			Version: backupFormatVersion,
			Files:   []backupManifestEntry{{Path: "FES/PREFS.JSON", Size: int64(len(`{"theme":"evil"}`)), SHA256: hex.EncodeToString(tamperedSum[:])}},
		},
	))
	out.Reset()
	errBuf.Reset()
	if rc := sess.Exec(ctx, "restore /FES/BACKUPS/TAMPER.ZIP", nil, &out, &errBuf); rc == 0 {
		t.Fatal("expected tampered SHA-256 archive to fail")
	}
	if got := readMemFileStr(t, fsys, "FES/PREFS.JSON"); got != `{"theme":"keep-me"}` {
		t.Fatalf("tampered archive mutated PREFS.JSON: %q", got)
	}

	// 6. Reject zip-slip, absolute, and protected paths.
	badCases := []struct {
		name string
		path string
	}{
		{"zipslip", "../FES/PREFS.JSON"},
		{"absolute", "/FES/PREFS.JSON"},
		{"protected", "FES/UPLOAD.BIN"},
		{"fogcast", "fogcast/agent.json"},
		{"backups", "FES/SAVES/backups/x.zip"},
		{"ext4_badcase", "FESDATA3/fesos/prefs.json"},
	}
	for _, tc := range badCases {
		payload := []byte("x")
		sum := sha256.Sum256(payload)
		arch := "FES/BACKUPS/BAD_" + strings.ToUpper(tc.name) + ".ZIP"
		putMemFile(t, fsys, arch, makeZip(
			map[string][]byte{tc.path: payload},
			backupManifest{
				Version: backupFormatVersion,
				Files:   []backupManifestEntry{{Path: tc.path, Size: 1, SHA256: hex.EncodeToString(sum[:])}},
			},
		))
		out.Reset()
		errBuf.Reset()
		if rc := sess.Exec(ctx, "restore /"+arch, nil, &out, &errBuf); rc == 0 {
			t.Fatalf("case %s (%q): expected restore to reject", tc.name, tc.path)
		}
	}
	if got := readMemFileStr(t, fsys, "FES/UPLOAD.BIN"); got != "protected-fit" {
		t.Fatalf("protected file was modified: %q", got)
	}
}
