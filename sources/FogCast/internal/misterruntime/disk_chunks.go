package misterruntime

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"os"
	"path/filepath"

	"github.com/fes-system/fes/sources/software/protocol"
)

// A staged hard-disk image's chunk list (mister-packages docs/media-data.md)
// names the SHA-256 of each 64 KiB chunk. The runtime checks the chunks it
// reads against it, so a launch does not hash gigabytes from the SD card.
const (
	chunkListMagic  = "FESCHNK1"
	chunkListSuffix = ".chunks"
)

func chunkListPath(image string) string { return image + chunkListSuffix }

// chunkHasher hashes each 64 KiB chunk of the bytes written to it.
type chunkHasher struct {
	hash    hash.Hash
	pending int
	done    []byte
}

func (c *chunkHasher) Write(p []byte) (int, error) {
	if c.hash == nil {
		c.hash = sha256.New()
	}
	written := len(p)
	for len(p) > 0 {
		n := min(len(p), int(protocol.AtaDiskChunkBytes)-c.pending)
		c.hash.Write(p[:n])
		p = p[n:]
		if c.pending += n; c.pending == int(protocol.AtaDiskChunkBytes) {
			c.finish()
		}
	}
	return written, nil
}

func (c *chunkHasher) finish() {
	c.done = c.hash.Sum(c.done)
	c.hash.Reset()
	c.pending = 0
}

// sums returns the chunk hashes, the last of which may cover a short chunk.
func (c *chunkHasher) sums() []byte {
	if c.pending > 0 {
		c.finish()
	}
	return c.done
}

func encodeChunkList(sha string, size int64, sums []byte) ([]byte, error) {
	digest, err := hex.DecodeString(sha)
	if err != nil {
		return nil, err
	}
	list := append([]byte(chunkListMagic), digest...)
	list = binary.LittleEndian.AppendUint64(list, uint64(size))
	list = binary.LittleEndian.AppendUint32(list, protocol.AtaDiskChunkBytes)
	list = binary.LittleEndian.AppendUint32(list, uint32(len(sums)/sha256.Size))
	list = append(list, sums...)
	sum := sha256.Sum256(list)
	return append(list, sum[:]...), nil
}

func writeChunkList(image, sha string, size int64, sums []byte) error {
	list, err := encodeChunkList(sha, size, sums)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(image), ".stage-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(list)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), chunkListPath(image))
}
