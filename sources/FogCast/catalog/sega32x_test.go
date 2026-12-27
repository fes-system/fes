// SPDX-License-Identifier: GPL-3.0-or-later
package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestSega32XCartridgeSnapshot(t *testing.T) {
	dir := t.TempDir()
	const name = "test.32x"
	path := filepath.Join(dir, name)
	write := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, size := range []int{1024, 4 << 20} {
		data := make([]byte, size)
		copy(data[0x100:], "SEGA 32X")
		data[size-1] = 0xfe
		write(data)
		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		if m, err := OpenSega32X(canceled, dir, name); m != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("read a canceled launch: %v", err)
		}
		image, err := OpenSega32X(context.Background(), dir, name)
		if err != nil {
			t.Fatal(err)
		}
		write(nil)
		got, err := io.ReadAll(image)
		if closeErr := image.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		sum := sha256.Sum256(data)
		if err != nil || !bytes.Equal(data, got) || image.Size != int64(size) || image.Digest != hex.EncodeToString(sum[:]) {
			t.Fatalf("cartridge snapshot changed for %d bytes: %v", size, err)
		}
	}
}
