// SPDX-License-Identifier: GPL-3.0-or-later

package storagepolicy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
)

const (
	// DualBootUploadPath is the dual-boot selector payload path updated by hot-deploy.
	DualBootUploadPath = "FES/UPLOAD.BIN"

	// MaxDualBootUploadBytes bounds dual-boot FIT uploads to U-Boot's 16 MiB selector load limit (FES_DUALBOOT_FIT_MAX_BYTES).
	MaxDualBootUploadBytes = 16 << 20

	fdtMagic        uint32 = 0xd00dfeed
	fdtHeaderBytes  uint32 = 40
	fdtMinVersion   uint32 = 16
	fdtBeginNodeTok uint32 = 1
)

var (
	// ErrInvalidBootUpload indicates a malformed or out-of-bounds FIT image payload.
	ErrInvalidBootUpload = errors.New("storage policy: invalid dual-boot FIT upload")

	// ErrBootUploadUnsupported indicates dual-boot hot-deploy is unavailable on this volume.
	ErrBootUploadUnsupported = errors.New("storage policy: dual-boot upload requires dual-boot appliance policy")

	// ErrBootUploadVerify indicates post-write readback size or SHA-256 mismatch on FES/UPLOAD.BIN.
	ErrBootUploadVerify = errors.New("storage policy: dual-boot upload readback digest mismatch")
)

func readChunksAt(chunks [][]byte, off uint64, dst []byte) bool {
	if len(dst) == 0 {
		return true
	}
	var cur uint64
	copied := 0
	for _, chunk := range chunks {
		end := cur + uint64(len(chunk))
		if end < cur {
			return false
		}
		target := off + uint64(copied)
		if target < end {
			pos := target - cur
			n := copy(dst[copied:], chunk[pos:])
			copied += n
			if copied == len(dst) {
				return true
			}
		}
		cur = end
	}
	return false
}

// ValidateDualBootFIT validates that data begins with a well-formed big-endian
// Flattened Image Tree (FDT) header bounded by len(data) and MaxDualBootUploadBytes.
func ValidateDualBootFIT(data []byte) error {
	return ValidateDualBootFITChunks([][]byte{data}, int64(len(data)))
}

// ValidateDualBootFITChunks validates a chunked dual-boot FIT payload without
// flattening the chunks into one contiguous buffer first.
func ValidateDualBootFITChunks(chunks [][]byte, total int64) error {
	if total < int64(fdtHeaderBytes) || total > MaxDualBootUploadBytes {
		return fmt.Errorf("%w: size %d out of range [%d, %d]", ErrInvalidBootUpload, total, fdtHeaderBytes, MaxDualBootUploadBytes)
	}
	var actual int64
	for _, chunk := range chunks {
		actual += int64(len(chunk))
		if actual > total {
			return fmt.Errorf("%w: chunked size exceeds declared %d", ErrInvalidBootUpload, total)
		}
	}
	if actual != total {
		return fmt.Errorf("%w: chunked size %d != %d", ErrInvalidBootUpload, actual, total)
	}
	var hdr [fdtHeaderBytes]byte
	if !readChunksAt(chunks, 0, hdr[:]) {
		return fmt.Errorf("%w: truncated FDT header", ErrInvalidBootUpload)
	}
	magic := binary.BigEndian.Uint32(hdr[0:4])
	if magic != fdtMagic {
		return fmt.Errorf("%w: bad FIT magic %#x", ErrInvalidBootUpload, magic)
	}
	totalsize := binary.BigEndian.Uint32(hdr[4:8])
	offStruct := binary.BigEndian.Uint32(hdr[8:12])
	offStrings := binary.BigEndian.Uint32(hdr[12:16])
	version := binary.BigEndian.Uint32(hdr[20:24])
	lastComp := binary.BigEndian.Uint32(hdr[24:28])
	sizeStrings := binary.BigEndian.Uint32(hdr[32:36])
	sizeStruct := binary.BigEndian.Uint32(hdr[36:40])

	if totalsize < fdtHeaderBytes || uint64(totalsize) > uint64(total) {
		return fmt.Errorf("%w: totalsize %d invalid for %d-byte image", ErrInvalidBootUpload, totalsize, total)
	}
	if version < fdtMinVersion || lastComp > version {
		return fmt.Errorf("%w: unsupported FDT version %d (last_comp %d)", ErrInvalidBootUpload, version, lastComp)
	}
	if offStruct < fdtHeaderBytes || offStruct >= totalsize || offStruct%4 != 0 {
		return fmt.Errorf("%w: invalid struct offset %d", ErrInvalidBootUpload, offStruct)
	}
	if offStrings < fdtHeaderBytes || offStrings > totalsize {
		return fmt.Errorf("%w: invalid strings offset %d", ErrInvalidBootUpload, offStrings)
	}
	if uint64(offStruct)+uint64(sizeStruct) > uint64(totalsize) {
		return fmt.Errorf("%w: struct block exceeds totalsize", ErrInvalidBootUpload)
	}
	if uint64(offStrings)+uint64(sizeStrings) > uint64(totalsize) {
		return fmt.Errorf("%w: strings block exceeds totalsize", ErrInvalidBootUpload)
	}
	if uint64(offStruct)+4 > uint64(totalsize) {
		return fmt.Errorf("%w: struct block too small for root node", ErrInvalidBootUpload)
	}
	var tokBuf [4]byte
	if !readChunksAt(chunks, uint64(offStruct), tokBuf[:]) {
		return fmt.Errorf("%w: truncated root node", ErrInvalidBootUpload)
	}
	if tok := binary.BigEndian.Uint32(tokBuf[:]); tok != fdtBeginNodeTok {
		return fmt.Errorf("%w: expected FDT_BEGIN_NODE (%d), got %d", ErrInvalidBootUpload, fdtBeginNodeTok, tok)
	}
	return nil
}

// ReplaceDualBootUpload validates data as a dual-boot FIT image, atomically replaces
// FES/UPLOAD.BIN via copy-on-write cluster allocation on the underlying FAT32 volume,
// flushes writes, and verifies a streaming SHA-256 readback before returning.
func (v *Volume) ReplaceDualBootUpload(ctx context.Context, data []byte) ([32]byte, error) {
	if v == nil || v.Volume == nil || v.mode != ModeAppliance ||
		!slices.Contains(v.appliance.ProtectedFiles, DualBootUploadPath) {
		return [32]byte{}, ErrBootUploadUnsupported
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ValidateDualBootFIT(data); err != nil {
		return [32]byte{}, err
	}
	want := sha256.Sum256(data)
	if err := v.Volume.ReplaceFile(ctx, DualBootUploadPath, data); err != nil {
		return [32]byte{}, err
	}
	if err := v.Flush(); err != nil {
		return [32]byte{}, err
	}

	f, err := v.Open(DualBootUploadPath)
	if err != nil {
		return [32]byte{}, fmt.Errorf("%w: reopen failed: %v", ErrBootUploadVerify, err)
	}
	defer f.Close()

	hasher := sha256.New()
	n, err := io.Copy(hasher, f)
	if err != nil {
		return [32]byte{}, fmt.Errorf("%w: readback failed: %v", ErrBootUploadVerify, err)
	}
	if n != int64(len(data)) {
		return [32]byte{}, fmt.Errorf("%w: readback size %d != %d", ErrBootUploadVerify, n, len(data))
	}
	got := hasher.Sum(nil)
	if !bytes.Equal(got, want[:]) {
		return [32]byte{}, fmt.Errorf("%w: digest %x != %x", ErrBootUploadVerify, got, want[:])
	}
	return want, nil
}
