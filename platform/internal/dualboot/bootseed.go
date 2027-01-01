// SPDX-License-Identifier: GPL-3.0-or-later

package dualboot

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	// BootSeedRelPath and bootSeedBytes match packagestore.BootSeedPath and
	// packagestore.BootSeedBytes in platform/embedded/fesos.
	BootSeedRelPath = "FES/BOOTSEED.BIN"
	bootSeedBytes   = 32
)

// EnsureBootSeed gives this card its own FesOS boot seed if it has none that
// FesOS accepts. FesOS takes its boot ID from it and has no network without
// one. A downloaded image never carries it, because every card would share it.
// A usable seed is left alone, as is a card without FesOS.
func EnsureBootSeed(bootDir string) (bool, error) {
	return ensureBootSeed(bootDir, rand.Reader)
}

func ensureBootSeed(bootDir string, random io.Reader) (bool, error) {
	fesDir := filepath.Join(bootDir, "FES")
	if info, err := os.Stat(filepath.Join(fesDir, "UPLOAD.BIN")); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	} else if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%w: FES/UPLOAD.BIN is not a regular file", ErrPayloadUnavailable)
	}
	path := filepath.Join(fesDir, "BOOTSEED.BIN")
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return false, fmt.Errorf("dualboot: %s is not a regular file", BootSeedRelPath)
		}
		if info.Size() == bootSeedBytes {
			seed, err := os.ReadFile(path)
			if err != nil {
				return false, err
			}
			if usableBootSeed(seed) {
				return false, nil
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	seed := make([]byte, bootSeedBytes)
	if _, err := io.ReadFull(random, seed); err != nil {
		return false, fmt.Errorf("dualboot: generate boot seed: %w", err)
	}
	if !usableBootSeed(seed) {
		return false, errors.New("dualboot: generated boot seed is all zero")
	}
	if err := writeBootFileAtomic(fesDir, "BOOTSEED.BIN", seed, 0o600); err != nil {
		return false, fmt.Errorf("dualboot: write boot seed: %w", err)
	}
	return true, nil
}

func usableBootSeed(seed []byte) bool {
	if len(seed) != bootSeedBytes {
		return false
	}
	for _, b := range seed {
		if b != 0 {
			return true
		}
	}
	return false
}
