// SPDX-License-Identifier: GPL-3.0-or-later

package ext4_test

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/ext4"
)

type countingBlockDevice struct {
	block.Device
	writes atomic.Int64
}

func (d *countingBlockDevice) WriteSectors(lba uint64, data []byte) error {
	d.writes.Add(1)
	return d.Device.WriteSectors(lba, data)
}

func TestOpenWriteStreamBuffersSmallChunksAndPassesFsck(t *testing.T) {
	imgPath := filepath.Join(t.TempDir(), "stream.ext4")
	if err := os.WriteFile(imgPath, makeExt4Image(t, "FESDATA3", 16, 4096, ""), 0o600); err != nil {
		t.Fatal(err)
	}
	base, err := block.OpenFile(imgPath, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	dev := &countingBlockDevice{Device: base}
	vol, err := ext4.Mount(dev, ext4.Options{Writable: true})
	if err != nil {
		t.Fatal(err)
	}

	// Stream 1 MiB + 777 bytes in 2 KiB chunks (513 Write calls).
	const chunkSize = 2 << 10
	const payloadSize = (1 << 20) + 777
	payload := make([]byte, payloadSize)
	for i := range payload {
		payload[i] = byte(i*31 + 17)
	}
	wantSum := sha256.Sum256(payload)

	w, err := vol.OpenWriteStream("streamed.bin")
	if err != nil {
		t.Fatalf("OpenWriteStream: %v", err)
	}
	dev.writes.Store(0)
	for off := 0; off < len(payload); off += chunkSize {
		end := min(off+chunkSize, len(payload))
		n, err := w.Write(payload[off:end])
		if err != nil || n != end-off {
			t.Fatalf("Write(%d:%d) = (%d, %v)", off, end, n, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("double Close: %v", err)
	}
	if _, err := w.Write([]byte("x")); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("Write after Close = %v, want fs.ErrClosed", err)
	}

	// Buffering 256 KiB should coalesce 513 2-KiB writes into far fewer than 200 block writes.
	if writes := dev.writes.Load(); writes >= 200 {
		t.Fatalf("expected coalesced writes (<200), got %d WriteBlocks calls", writes)
	}

	got, err := vol.ReadFile("streamed.bin")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if sha256.Sum256(got) != wantSum {
		t.Fatalf("streamed.bin SHA-256 mismatch (len=%d want=%d)", len(got), len(payload))
	}

	// Test direct large write (>= 256 KiB) followed by WriteAt and Sync.
	large := bytes.Repeat([]byte{0x42}, 300<<10)
	w2, err := vol.OpenWriteStream("large.bin")
	if err != nil {
		t.Fatalf("OpenWriteStream(large): %v", err)
	}
	if n, err := w2.Write(large); err != nil || n != len(large) {
		t.Fatalf("Write(large) = (%d, %v)", n, err)
	}
	// Trailing buffered bytes must be flushed before WriteAt overwrites offset 0.
	if _, err := w2.Write([]byte("tail")); err != nil {
		t.Fatalf("Write(tail): %v", err)
	}
	wa, ok := w2.(io.WriterAt)
	if !ok {
		t.Fatal("OpenWriteStream handle does not implement io.WriterAt")
	}
	if _, err := wa.WriteAt([]byte("HEAD"), 0); err != nil {
		t.Fatalf("WriteAt: %v", err)
	}
	syncer, ok := w2.(interface{ Sync() error })
	if !ok {
		t.Fatal("OpenWriteStream handle does not implement Sync")
	}
	if err := syncer.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if err := w2.Close(); err != nil {
		t.Fatalf("Close(large): %v", err)
	}
	gotLarge, err := vol.ReadFile("large.bin")
	if err != nil {
		t.Fatalf("ReadFile(large): %v", err)
	}
	if len(gotLarge) != len(large)+4 || string(gotLarge[:4]) != "HEAD" || string(gotLarge[len(large):]) != "tail" {
		t.Fatalf("large.bin mismatch: len=%d head=%q tail=%q", len(gotLarge), string(gotLarge[:4]), string(gotLarge[len(gotLarge)-4:]))
	}

	if e2fsck := findTool("e2fsck"); e2fsck != "" {
		if out, err := exec.Command(e2fsck, "-fn", imgPath).CombinedOutput(); err != nil {
			t.Fatalf("e2fsck -fn failed: %v\n%s", err, out)
		}
	}
}
