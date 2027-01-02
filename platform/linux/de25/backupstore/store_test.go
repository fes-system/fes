// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

package backupstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

// Compile-time check matching de25engine.Config.SaveBackup.
var _ func(context.Context, string, string, uint64, uint8, []byte) (protocol.MediaUnitStatus, error) = (*Store)(nil).SaveBackup

func testPkgHex(ch string) string {
	return strings.Repeat(ch, 64)
}

func TestStoreRoundTripAndAtomicity(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "backups")
	st, err := New(root)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	coreID := "fes.snes"
	pkgID := testPkgHex("a")

	// Absent initially.
	info, err := st.Inspect(coreID, pkgID, 0)
	if err != nil || info.Exists {
		t.Fatalf("initial Inspect: info=%+v err=%v", info, err)
	}
	if _, err := st.Load(coreID, pkgID, 0); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("initial Load err=%v, want ErrNotExist", err)
	}

	// Save v1.
	v1 := []byte("sram-v1-payload")
	status, err := st.SaveBackup(ctx, coreID, pkgID, 1, 0, v1)
	if err != nil {
		t.Fatalf("SaveBackup v1: %v", err)
	}
	if status.Unit != 0 || status.State != protocol.MediaUnitReady || !status.CanSave() {
		t.Fatalf("status=%+v", status)
	}

	// Inspect & Load v1.
	sum := sha256.Sum256(v1)
	info, err = st.Inspect(coreID, pkgID, 0)
	if err != nil || !info.Exists || info.Size != int64(len(v1)) || info.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("Inspect v1: info=%+v err=%v", info, err)
	}
	got, err := st.Load(coreID, pkgID, 0)
	if err != nil || !bytes.Equal(got, v1) {
		t.Fatalf("Load v1: got=%q err=%v", got, err)
	}

	// Overwrite with v2; no temp files left behind.
	v2 := []byte("sram-v2-longer-payload")
	if _, err := st.SaveBackup(ctx, coreID, pkgID, 2, 0, v2); err != nil {
		t.Fatalf("SaveBackup v2: %v", err)
	}
	got, err = st.Load(coreID, pkgID, 0)
	if err != nil || !bytes.Equal(got, v2) {
		t.Fatalf("Load v2: got=%q err=%v", got, err)
	}
	entries, err := os.ReadDir(filepath.Join(root, coreID, pkgID))
	if err != nil || len(entries) != 1 || entries[0].Name() != "unit-0.bin" {
		t.Fatalf("dir entries=%v err=%v, want only unit-0.bin", entries, err)
	}

	// Discard and verify idempotent second discard.
	if err := st.Discard(coreID, pkgID, 0); err != nil {
		t.Fatalf("Discard: %v", err)
	}
	if err := st.Discard(coreID, pkgID, 0); err != nil {
		t.Fatalf("second Discard: %v", err)
	}
	info, err = st.Inspect(coreID, pkgID, 0)
	if err != nil || info.Exists {
		t.Fatalf("Inspect after Discard: info=%+v err=%v", info, err)
	}
}

func TestStoreValidationAndCancelledContext(t *testing.T) {
	if _, err := New("relative/path"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("relative root err=%v, want ErrInvalidArgument", err)
	}
	st, err := New(filepath.Join(t.TempDir(), "backups"))
	if err != nil {
		t.Fatal(err)
	}
	pkgID := testPkgHex("b")
	ctx := context.Background()

	for _, badCore := range []string{"", ".", "..", "../escape", "a/b", "a\\b", "foo..bar", strings.Repeat("x", 129)} {
		if _, err := st.SaveBackup(ctx, badCore, pkgID, 1, 0, []byte{1}); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("bad coreID %q: err=%v, want ErrInvalidArgument", badCore, err)
		}
	}
	for _, badPkg := range []string{"", "short", strings.Repeat("A", 64), strings.Repeat("g", 64)} {
		if _, err := st.SaveBackup(ctx, "fes.snes", badPkg, 1, 0, []byte{1}); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("bad pkgID %q: err=%v, want ErrInvalidArgument", badPkg, err)
		}
	}
	if _, err := st.SaveBackup(ctx, "fes.snes", pkgID, 0, 0, []byte{1}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("zero gen err=%v, want ErrInvalidArgument", err)
	}
	if _, err := st.SaveBackup(ctx, "fes.snes", pkgID, 1, 0, nil); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty data err=%v, want ErrInvalidArgument", err)
	}
	oversized := make([]byte, MaxBackupBytes+1)
	if _, err := st.SaveBackup(ctx, "fes.snes", pkgID, 1, 0, oversized); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("oversized err=%v, want ErrInvalidArgument", err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := st.SaveBackup(canceled, "fes.snes", pkgID, 1, 0, []byte{1}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled err=%v, want context.Canceled", err)
	}
}

func TestStoreConcurrentSaves(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "backups"))
	if err != nil {
		t.Fatal(err)
	}
	pkgID := testPkgHex("c")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			payload := []byte(fmt.Sprintf("writer-%d-data", id))
			if _, err := st.SaveBackup(context.Background(), "fes.snes", pkgID, uint64(id+1), 0, payload); err != nil {
				t.Errorf("SaveBackup(%d): %v", id, err)
			}
		}(i)
	}
	wg.Wait()
	if _, err := st.Load("fes.snes", pkgID, 0); err != nil {
		t.Fatalf("Load after concurrent saves: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(st.root, "fes.snes", pkgID))
	if err != nil || len(entries) != 1 || entries[0].Name() != "unit-0.bin" {
		t.Fatalf("dir entries=%v err=%v", entries, err)
	}
}
