package protocol

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"strings"

	"github.com/fes-system/fes/sources/software/dreamcast"
)

// DiscSourceHeader names a staged game disc by the key its host derived from
// the disc's files. The kit finds a disc it already holds by that key, before
// anyone has read the whole disc for its digest.
const DiscSourceHeader = "X-FogCast-Disc-Source"

// StagedMediaHeader replaces a media stream's body with the size of the image
// the kit already holds under the stream's base media digest.
const StagedMediaHeader = "X-FogCast-Staged-Media"

// AdmitDiscImageSize reports a size a staged game disc may have. A Dreamcast
// disc is the largest.
func AdmitDiscImageSize(size int64) bool {
	return size > 0 && size <= dreamcast.MaxImageBytes
}

// bootPrefixMagic starts the boot ROMs that can precede a disc: a count, an
// index and a length for each ROM, then the ROMs.
const (
	bootPrefixMagic    = "FESBOOT1"
	bootPrefixMaxFiles = 4
)

// DiscHash is the digest that names a staged disc and its saves. Boot ROMs in
// front of the disc do not count, so a disc keeps its saves when they change.
type DiscHash struct {
	hash    hash.Hash
	head    []byte // What came so far, until it is clear where the disc starts.
	skip    int64  // Boot ROM bytes still to come.
	decided bool
}

func NewDiscHash() *DiscHash { return &DiscHash{hash: sha256.New()} }

func (d *DiscHash) Write(p []byte) (int, error) {
	n := len(p)
	if !d.decided {
		d.head = append(d.head, p...)
		if !d.decide() {
			return n, nil
		}
		p, d.head = d.head, nil
	}
	skipped := min(d.skip, int64(len(p)))
	d.skip -= skipped
	d.hash.Write(p[skipped:])
	return n, nil
}

// decide finds where the disc starts, once enough of the stream has come.
func (d *DiscHash) decide() bool {
	const fixed = len(bootPrefixMagic) + 4
	if !strings.HasPrefix(bootPrefixMagic, string(d.head[:min(len(d.head), len(bootPrefixMagic))])) {
		d.decided = true
		return true
	}
	if len(d.head) < fixed {
		return false
	}
	files := binary.LittleEndian.Uint32(d.head[len(bootPrefixMagic):])
	if files == 0 || files > bootPrefixMaxFiles {
		d.decided = true
		return true
	}
	table := fixed + int(files)*8
	if len(d.head) < table {
		return false
	}
	d.skip = int64(table)
	for entry := fixed; entry < table; entry += 8 {
		d.skip += int64(binary.LittleEndian.Uint32(d.head[entry+4:]))
	}
	d.decided = true
	return true
}

// Digest is the disc's digest, after all of it was written.
func (d *DiscHash) Digest() string {
	d.hash.Write(d.head)
	d.head, d.decided = nil, true
	return hex.EncodeToString(d.hash.Sum(nil))
}
