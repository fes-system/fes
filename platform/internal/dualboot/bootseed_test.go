// SPDX-License-Identifier: GPL-3.0-or-later

package dualboot

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"
)

func TestEnsureBootSeed(t *testing.T) {
	dir := t.TempDir()
	fesDir := filepath.Join(dir, "FES")
	seedPath := filepath.Join(fesDir, "BOOTSEED.BIN")
	fresh := bytes.Repeat([]byte{7}, 32)
	if err := os.MkdirAll(fesDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// A Linux-only card gets no seed.
	if made, err := EnsureBootSeed(dir); err != nil || made {
		t.Fatalf("card without FesOS: made=%v err=%v", made, err)
	}
	if err := os.WriteFile(filepath.Join(fesDir, "UPLOAD.BIN"), []byte("fesos"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Without randomness nothing is written.
	if made, err := ensureBootSeed(dir, iotest.ErrReader(errors.New("no randomness"))); err == nil || made {
		t.Fatalf("made=%v err=%v without randomness", made, err)
	}
	if made, err := ensureBootSeed(dir, bytes.NewReader(make([]byte, 32))); err == nil || made {
		t.Fatalf("made=%v err=%v from zeros", made, err)
	}
	if entries, err := os.ReadDir(fesDir); err != nil || len(entries) != 1 {
		t.Fatalf("failed attempts left files: %v err=%v", entries, err)
	}

	// Missing, and every seed that FesOS refuses, is replaced.
	for _, tc := range []struct {
		name string
		old  []byte
	}{{"missing", nil}, {"empty", []byte{}}, {"short", fresh[:31]}, {"long", append(bytes.Clone(fresh), 1)}, {"zero", make([]byte, 32)}} {
		if tc.old != nil {
			if err := os.WriteFile(seedPath, tc.old, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if made, err := ensureBootSeed(dir, bytes.NewReader(fresh)); err != nil || !made {
			t.Fatalf("%s: made=%v err=%v", tc.name, made, err)
		}
		if got, err := os.ReadFile(seedPath); err != nil || !bytes.Equal(got, fresh) {
			t.Fatalf("%s: seed=%x err=%v", tc.name, got, err)
		}
	}

	// A usable seed stays: FesOS moves it on at every start.
	if made, err := EnsureBootSeed(dir); err != nil || made {
		t.Fatalf("usable seed: made=%v err=%v", made, err)
	}
	if got, _ := os.ReadFile(seedPath); !bytes.Equal(got, fresh) {
		t.Fatalf("usable seed changed to %x", got)
	}

	// Two cards get different seeds.
	if err := os.Remove(seedPath); err != nil {
		t.Fatal(err)
	}
	if made, err := EnsureBootSeed(dir); err != nil || !made {
		t.Fatalf("random seed: made=%v err=%v", made, err)
	}
	first, _ := os.ReadFile(seedPath)
	if err := os.Remove(seedPath); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureBootSeed(dir); err != nil {
		t.Fatal(err)
	}
	if second, _ := os.ReadFile(seedPath); !usableBootSeed(second) || bytes.Equal(first, second) {
		t.Fatal("two seeds are equal or unusable")
	}
}
