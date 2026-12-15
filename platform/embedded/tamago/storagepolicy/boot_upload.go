// SPDX-License-Identifier: GPL-3.0-or-later

package storagepolicy

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
)

const (
	// DualBootUploadPath is the dual-boot selector payload path updated by hot-deploy.
	DualBootUploadPath = "FES/UPLOAD.BIN"

	// DualBootBackupPath stores the previous known-good FIT payload for A/B rollback.
	DualBootBackupPath = "FES/UPLOAD.BAK"

	// DualBootUploadStagePath holds the newly written FIT before zero-copy FAT rename into DualBootUploadPath.
	DualBootUploadStagePath = "FES/UPLOAD.NEW"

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

	// ErrBootBackupMissing indicates no valid FES/UPLOAD.BAK backup image exists.
	ErrBootBackupMissing = errors.New("storage policy: dual-boot backup image unavailable")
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

func parseAndCheckFDTHeader(hdr [fdtHeaderBytes]byte, total int64) (uint32, uint32, error) {
	magic := binary.BigEndian.Uint32(hdr[0:4])
	if magic != fdtMagic {
		return 0, 0, fmt.Errorf("%w: bad FIT magic %#x", ErrInvalidBootUpload, magic)
	}
	totalsize := binary.BigEndian.Uint32(hdr[4:8])
	offStruct := binary.BigEndian.Uint32(hdr[8:12])
	offStrings := binary.BigEndian.Uint32(hdr[12:16])
	version := binary.BigEndian.Uint32(hdr[20:24])
	lastComp := binary.BigEndian.Uint32(hdr[24:28])
	sizeStrings := binary.BigEndian.Uint32(hdr[32:36])
	sizeStruct := binary.BigEndian.Uint32(hdr[36:40])

	if totalsize < fdtHeaderBytes || uint64(totalsize) > uint64(total) {
		return 0, 0, fmt.Errorf("%w: totalsize %d invalid for %d-byte image", ErrInvalidBootUpload, totalsize, total)
	}
	if version < fdtMinVersion || lastComp > version {
		return 0, 0, fmt.Errorf("%w: unsupported FDT version %d (last_comp %d)", ErrInvalidBootUpload, version, lastComp)
	}
	if offStruct < fdtHeaderBytes || offStruct >= totalsize || offStruct%4 != 0 {
		return 0, 0, fmt.Errorf("%w: invalid struct offset %d", ErrInvalidBootUpload, offStruct)
	}
	if offStrings < fdtHeaderBytes || offStrings > totalsize {
		return 0, 0, fmt.Errorf("%w: invalid strings offset %d", ErrInvalidBootUpload, offStrings)
	}
	if uint64(offStruct)+uint64(sizeStruct) > uint64(totalsize) {
		return 0, 0, fmt.Errorf("%w: struct block exceeds totalsize", ErrInvalidBootUpload)
	}
	if uint64(offStrings)+uint64(sizeStrings) > uint64(totalsize) {
		return 0, 0, fmt.Errorf("%w: strings block exceeds totalsize", ErrInvalidBootUpload)
	}
	if uint64(offStruct)+4 > uint64(totalsize) {
		return 0, 0, fmt.Errorf("%w: struct block too small for root node", ErrInvalidBootUpload)
	}
	return totalsize, offStruct, nil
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
	_, offStruct, err := parseAndCheckFDTHeader(hdr, total)
	if err != nil {
		return err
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

func hashVolumeFile(v *Volume, name string) ([32]byte, int64, error) {
	f, err := v.Open(name)
	if err != nil {
		return [32]byte{}, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return [32]byte{}, 0, err
	}
	if info.IsDir() {
		return [32]byte{}, 0, fmt.Errorf("storage policy: %s is a directory", name)
	}
	hasher := sha256.New()
	n, err := io.Copy(hasher, io.LimitReader(f, MaxDualBootUploadBytes+1))
	if err != nil {
		return [32]byte{}, 0, err
	}
	if n > MaxDualBootUploadBytes {
		return [32]byte{}, n, fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalidBootUpload, name, MaxDualBootUploadBytes)
	}
	var digest [32]byte
	copy(digest[:], hasher.Sum(nil))
	return digest, n, nil
}

func removeVolumeFileIfPresent(ctx context.Context, v *Volume, name string) error {
	err := v.Volume.RemoveFile(ctx, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func writeAndVerifyFIT(ctx context.Context, v *Volume, path string, data []byte, want [32]byte) error {
	f, openErr := v.Open(path)
	if openErr == nil {
		_ = f.Close()
		if err := v.Volume.ReplaceFile(ctx, path, data); err != nil {
			return err
		}
	} else if errors.Is(openErr, fs.ErrNotExist) {
		if err := v.Volume.MkdirAll(ctx, "FES"); err != nil {
			return err
		}
		if err := v.Volume.CreateFile(ctx, path, data); err != nil {
			return err
		}
	} else {
		return openErr
	}
	if err := v.Flush(); err != nil {
		return err
	}
	got, n, err := hashVolumeFile(v, path)
	if err != nil {
		return fmt.Errorf("%w: readback %s failed: %v", ErrBootUploadVerify, path, err)
	}
	if n != int64(len(data)) {
		return fmt.Errorf("%w: %s readback size %d != %d", ErrBootUploadVerify, path, n, len(data))
	}
	if got != want {
		return fmt.Errorf("%w: %s digest %x != %x", ErrBootUploadVerify, path, got, want)
	}
	return nil
}

func (v *Volume) isDualBootVolume() bool {
	return v != nil && v.Volume != nil && v.mode == ModeAppliance &&
		slices.Contains(v.appliance.ProtectedFiles, DualBootUploadPath)
}

func (v *Volume) isValidFITFile(name string) bool {
	if !v.isDualBootVolume() {
		return false
	}
	f, err := v.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return false
	}
	total := info.Size()
	if total < int64(fdtHeaderBytes) || total > MaxDualBootUploadBytes {
		return false
	}
	var hdr [fdtHeaderBytes]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return false
	}
	_, offStruct, err := parseAndCheckFDTHeader(hdr, total)
	if err != nil {
		return false
	}
	if skip := int64(offStruct) - int64(fdtHeaderBytes); skip > 0 {
		if _, err := io.CopyN(io.Discard, f, skip); err != nil {
			return false
		}
	}
	var tokBuf [4]byte
	if _, err := io.ReadFull(f, tokBuf[:]); err != nil {
		return false
	}
	return binary.BigEndian.Uint32(tokBuf[:]) == fdtBeginNodeTok
}

// HasValidDualBootBackup reports whether FES/UPLOAD.BAK exists and begins with a
// bounded valid FIT header on this dual-boot volume.
func (v *Volume) HasValidDualBootBackup() bool {
	return v.isValidFITFile(DualBootBackupPath)
}

// DualBootUploadSHA256 returns the SHA-256 digest of FES/UPLOAD.BIN on disk.
func (v *Volume) DualBootUploadSHA256() ([32]byte, error) {
	if !v.isDualBootVolume() {
		return [32]byte{}, ErrBootUploadUnsupported
	}
	digest, n, err := hashVolumeFile(v, DualBootUploadPath)
	if err != nil {
		return [32]byte{}, err
	}
	if n < int64(fdtHeaderBytes) {
		return [32]byte{}, fmt.Errorf("%w: %s size %d too small", ErrInvalidBootUpload, DualBootUploadPath, n)
	}
	return digest, nil
}

// StageDualBootUpload validates data as a dual-boot FIT image, writes and
// SHA-256-verifies it into FES/UPLOAD.NEW, and flushes writes without mutating
// FES/UPLOAD.BIN or FES/UPLOAD.BAK.
func (v *Volume) StageDualBootUpload(ctx context.Context, data []byte) ([32]byte, error) {
	if !v.isDualBootVolume() {
		return [32]byte{}, ErrBootUploadUnsupported
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ValidateDualBootFIT(data); err != nil {
		return [32]byte{}, err
	}
	want := sha256.Sum256(data)
	if err := writeAndVerifyFIT(ctx, v, DualBootUploadStagePath, data, want); err != nil {
		return [32]byte{}, err
	}
	if err := v.Flush(); err != nil {
		return [32]byte{}, err
	}
	return want, nil
}

// CleanupStagedDualBootUpload removes any uncommitted FES/UPLOAD.NEW staging file.
func (v *Volume) CleanupStagedDualBootUpload(ctx context.Context) error {
	if !v.isDualBootVolume() {
		return ErrBootUploadUnsupported
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := removeVolumeFileIfPresent(ctx, v, DualBootUploadStagePath); err != nil {
		return err
	}
	return v.Flush()
}

// PublishStagedDualBootUpload rotates the previous valid FES/UPLOAD.BIN to
// FES/UPLOAD.BAK (unless preserveExistingBackup keeps an existing valid backup),
// renames FES/UPLOAD.NEW onto FES/UPLOAD.BIN via zero-copy FAT rename, and
// flushes writes before returning.
func (v *Volume) PublishStagedDualBootUpload(ctx context.Context, preserveExistingBackup bool) (bool, error) {
	if !v.isDualBootVolume() {
		return false, ErrBootUploadUnsupported
	}
	if ctx == nil {
		ctx = context.Background()
	}
	backupAvailable := false
	if preserveExistingBackup && v.HasValidDualBootBackup() {
		if err := removeVolumeFileIfPresent(ctx, v, DualBootUploadPath); err != nil {
			return true, err
		}
		backupAvailable = true
	} else if v.isValidFITFile(DualBootUploadPath) {
		if err := removeVolumeFileIfPresent(ctx, v, DualBootBackupPath); err != nil {
			return false, err
		}
		if err := v.Volume.Rename(ctx, DualBootUploadPath, DualBootBackupPath); err != nil {
			return false, err
		}
		backupAvailable = true
	} else {
		if err := removeVolumeFileIfPresent(ctx, v, DualBootUploadPath); err != nil {
			return v.HasValidDualBootBackup(), err
		}
		backupAvailable = v.HasValidDualBootBackup()
	}

	if err := v.Volume.Rename(ctx, DualBootUploadStagePath, DualBootUploadPath); err != nil {
		return backupAvailable, err
	}
	if err := v.Flush(); err != nil {
		return backupAvailable, err
	}
	return backupAvailable, nil
}

// ReplaceDualBootUploadWithBackup writes and verifies the new FIT image once into
// FES/UPLOAD.NEW, rotates the previous valid FES/UPLOAD.BIN to FES/UPLOAD.BAK via
// zero-copy FAT rename (unless preserveExistingBackup keeps a pre-existing valid
// backup while staging over an unconfirmed trial), renames FES/UPLOAD.NEW onto
// FES/UPLOAD.BIN, and flushes writes before returning.
func (v *Volume) ReplaceDualBootUploadWithBackup(ctx context.Context, data []byte, preserveExistingBackup bool) ([32]byte, bool, error) {
	want, err := v.StageDualBootUpload(ctx, data)
	if err != nil {
		return [32]byte{}, v.HasValidDualBootBackup(), err
	}
	backupAvailable, err := v.PublishStagedDualBootUpload(ctx, preserveExistingBackup)
	if err != nil {
		return [32]byte{}, backupAvailable, err
	}
	return want, backupAvailable, nil
}

// ReplaceDualBootUpload validates data as a dual-boot FIT image, rotates any valid
// existing FES/UPLOAD.BIN to FES/UPLOAD.BAK, stages and renames the new payload onto
// FES/UPLOAD.BIN, flushes writes, and verifies a streaming SHA-256 readback.
func (v *Volume) ReplaceDualBootUpload(ctx context.Context, data []byte) ([32]byte, error) {
	digest, _, err := v.ReplaceDualBootUploadWithBackup(ctx, data, false)
	return digest, err
}

// RestoreDualBootBackup hashes and validates FES/UPLOAD.BAK before promoting it
// onto FES/UPLOAD.BIN via zero-copy FAT rename and flushing writes.
func (v *Volume) RestoreDualBootBackup(ctx context.Context) ([32]byte, error) {
	if !v.isDualBootVolume() {
		return [32]byte{}, ErrBootUploadUnsupported
	}
	if ctx == nil {
		ctx = context.Background()
	}
	f, err := v.Open(DualBootBackupPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return [32]byte{}, ErrBootBackupMissing
		}
		return [32]byte{}, err
	}
	_ = f.Close()
	if !v.isValidFITFile(DualBootBackupPath) {
		return [32]byte{}, fmt.Errorf("%w: %s is not a valid FIT", ErrInvalidBootUpload, DualBootBackupPath)
	}
	digest, n, err := hashVolumeFile(v, DualBootBackupPath)
	if err != nil {
		return [32]byte{}, err
	}
	if n < int64(fdtHeaderBytes) {
		return [32]byte{}, fmt.Errorf("%w: %s size %d too small", ErrInvalidBootUpload, DualBootBackupPath, n)
	}
	if err := removeVolumeFileIfPresent(ctx, v, DualBootUploadPath); err != nil {
		return [32]byte{}, err
	}
	if err := v.Volume.Rename(ctx, DualBootBackupPath, DualBootUploadPath); err != nil {
		return [32]byte{}, err
	}
	if err := v.Flush(); err != nil {
		return [32]byte{}, err
	}
	return digest, nil
}
