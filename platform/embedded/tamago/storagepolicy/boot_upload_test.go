// SPDX-License-Identifier: GPL-3.0-or-later

package storagepolicy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io/fs"
	"testing"
)

func makeSyntheticFIT(t *testing.T, externalTail []byte) []byte {
	t.Helper()
	// Minimal FDT header (40 bytes) + root FDT_BEGIN_NODE(1), "", align4, FDT_END_NODE(2), FDT_END(9).
	// Total FDT struct = 16 bytes -> totalsize = 56 bytes, plus optional external data.
	totalsize := uint32(56)
	buf := make([]byte, int(totalsize)+len(externalTail))
	binary.BigEndian.PutUint32(buf[0:4], fdtMagic)
	binary.BigEndian.PutUint32(buf[4:8], totalsize)
	binary.BigEndian.PutUint32(buf[8:12], 40)  // off_dt_struct
	binary.BigEndian.PutUint32(buf[12:16], 56) // off_dt_strings
	binary.BigEndian.PutUint32(buf[16:20], 40) // off_mem_rsvmap
	binary.BigEndian.PutUint32(buf[20:24], 17) // version
	binary.BigEndian.PutUint32(buf[24:28], 16) // last_comp_version
	binary.BigEndian.PutUint32(buf[32:36], 0)  // size_dt_strings
	binary.BigEndian.PutUint32(buf[36:40], 16) // size_dt_struct
	binary.BigEndian.PutUint32(buf[40:44], fdtBeginNodeTok)
	binary.BigEndian.PutUint32(buf[44:48], 0) // empty root node name + pad
	binary.BigEndian.PutUint32(buf[48:52], 2) // FDT_END_NODE
	binary.BigEndian.PutUint32(buf[52:56], 9) // FDT_END
	copy(buf[totalsize:], externalTail)
	return buf
}

func TestValidateDualBootFIT(t *testing.T) {
	valid := makeSyntheticFIT(t, []byte("fit-external-payload-bytes"))
	if err := ValidateDualBootFIT(valid); err != nil {
		t.Fatalf("ValidateDualBootFIT valid failed: %v", err)
	}

	cases := []struct {
		name string
		mut  func([]byte) []byte
	}{
		{
			name: "too_small",
			mut:  func([]byte) []byte { return []byte("short") },
		},
		{
			name: "oversized",
			mut:  func([]byte) []byte { return make([]byte, MaxDualBootUploadBytes+1) },
		},
		{
			name: "bad_magic",
			mut: func(b []byte) []byte {
				cp := bytes.Clone(b)
				binary.BigEndian.PutUint32(cp[0:4], 0xdeadbeef)
				return cp
			},
		},
		{
			name: "truncated_totalsize",
			mut: func(b []byte) []byte {
				cp := bytes.Clone(b)
				binary.BigEndian.PutUint32(cp[4:8], uint32(len(cp)+4))
				return cp
			},
		},
		{
			name: "unaligned_off_struct",
			mut: func(b []byte) []byte {
				cp := bytes.Clone(b)
				binary.BigEndian.PutUint32(cp[8:12], 41)
				return cp
			},
		},
		{
			name: "bad_root_token",
			mut: func(b []byte) []byte {
				cp := bytes.Clone(b)
				binary.BigEndian.PutUint32(cp[40:44], 9)
				return cp
			},
		},
		{
			name: "bad_version",
			mut: func(b []byte) []byte {
				cp := bytes.Clone(b)
				binary.BigEndian.PutUint32(cp[20:24], 15)
				return cp
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateDualBootFIT(tc.mut(valid))
			if !errors.Is(err, ErrInvalidBootUpload) {
				t.Fatalf("ValidateDualBootFIT(%s) = %v, want ErrInvalidBootUpload", tc.name, err)
			}
		})
	}
}

func TestValidateDualBootFITChunks(t *testing.T) {
	valid := makeSyntheticFIT(t, []byte("chunked-fit-tail-0123456789abcdef"))

	// Split right across the 40-byte header and the 4-byte FDT_BEGIN_NODE token at [40:44].
	split := [][]byte{
		valid[0:3],
		{},
		valid[3:39],
		valid[39:42],
		valid[42:50],
		valid[50:],
	}
	if err := ValidateDualBootFITChunks(split, int64(len(valid))); err != nil {
		t.Fatalf("ValidateDualBootFITChunks(valid split) = %v", err)
	}
	if err := ValidateDualBootFITChunks(split, int64(len(valid)-1)); !errors.Is(err, ErrInvalidBootUpload) {
		t.Fatalf("ValidateDualBootFITChunks(wrong total) = %v, want ErrInvalidBootUpload", err)
	}
	badToken := [][]byte{
		bytes.Clone(valid[0:41]),
		{0, 0, 0, 9},
		bytes.Clone(valid[45:]),
	}
	if err := ValidateDualBootFITChunks(badToken, int64(len(valid))); !errors.Is(err, ErrInvalidBootUpload) {
		t.Fatalf("ValidateDualBootFITChunks(bad split token) = %v, want ErrInvalidBootUpload", err)
	}
}

func TestReplaceDualBootUpload(t *testing.T) {
	ctx := context.Background()
	card := newSyntheticFATCard(0x5b, 131072, 2048, 66600, 0x0c, false)

	prep, err := MountAppliance(ctx, card, AppliancePolicy{AllowAdditionalPartitions: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := prep.MkdirAll(ctx, "FES"); err != nil {
		t.Fatal(err)
	}
	origSelector := []byte("selector-uboot")
	origLinux := []byte("linux-itb")
	origUpload := makeSyntheticFIT(t, []byte("initial-upload-fit"))
	for name, data := range map[string][]byte{
		"u-boot.itb":     origSelector,
		"FES/LINUX.ITB":  origLinux,
		"FES/UPLOAD.BIN": origUpload,
	} {
		if err := prep.CreateFile(ctx, name, data); err != nil {
			t.Fatal(err)
		}
	}

	// Non-dual-boot / raw policy volume must reject ReplaceDualBootUpload.
	if _, err := prep.ReplaceDualBootUpload(ctx, makeSyntheticFIT(t, []byte("next"))); !errors.Is(err, ErrBootUploadUnsupported) {
		t.Fatalf("non-dual-boot ReplaceDualBootUpload = %v, want ErrBootUploadUnsupported", err)
	}

	vol, err := MountAppliance(ctx, card, DualBootAppliancePolicy())
	if err != nil {
		t.Fatal(err)
	}

	// Ordinary ReplaceFile on FES/UPLOAD.BIN must stay blocked by policy.
	if err := vol.ReplaceFile(ctx, DualBootUploadPath, []byte("bad")); !errors.Is(err, ErrWriteProtected) {
		t.Fatalf("ReplaceFile(UPLOAD.BIN) = %v, want ErrWriteProtected", err)
	}

	nextFIT := makeSyntheticFIT(t, bytes.Repeat([]byte("hot-deploy-fit-"), 4096))
	wantDigest := sha256.Sum256(nextFIT)
	gotDigest, err := vol.ReplaceDualBootUpload(ctx, nextFIT)
	if err != nil {
		t.Fatalf("ReplaceDualBootUpload failed: %v", err)
	}
	if gotDigest != wantDigest {
		t.Fatalf("digest mismatch: got %x want %x", gotDigest, wantDigest)
	}

	readback, err := vol.ReadFile(DualBootUploadPath)
	if err != nil || !bytes.Equal(readback, nextFIT) {
		t.Fatalf("readback mismatch: err=%v len=%d want=%d", err, len(readback), len(nextFIT))
	}
	bakReadback, err := vol.ReadFile(DualBootBackupPath)
	if err != nil || !bytes.Equal(bakReadback, origUpload) {
		t.Fatalf("backup mismatch: err=%v len=%d want=%d", err, len(bakReadback), len(origUpload))
	}
	if !vol.HasValidDualBootBackup() {
		t.Fatal("HasValidDualBootBackup = false, want true")
	}

	// Ordinary writes and removals on FES/UPLOAD.BAK and FES/UPLOAD.NEW must stay blocked by policy.
	if err := vol.ReplaceFile(ctx, DualBootBackupPath, []byte("bad")); !errors.Is(err, ErrWriteProtected) {
		t.Fatalf("ReplaceFile(UPLOAD.BAK) = %v, want ErrWriteProtected", err)
	}
	if err := vol.RemoveFile(ctx, DualBootBackupPath); !errors.Is(err, ErrWriteProtected) {
		t.Fatalf("RemoveFile(UPLOAD.BAK) = %v, want ErrWriteProtected", err)
	}
	if err := vol.ReplaceFile(ctx, DualBootUploadStagePath, []byte("bad")); !errors.Is(err, ErrWriteProtected) {
		t.Fatalf("ReplaceFile(UPLOAD.NEW) = %v, want ErrWriteProtected", err)
	}
	if err := vol.RemoveFile(ctx, DualBootUploadStagePath); !errors.Is(err, ErrWriteProtected) {
		t.Fatalf("RemoveFile(UPLOAD.NEW) = %v, want ErrWriteProtected", err)
	}
	if _, err := vol.Open(DualBootUploadStagePath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stage file %s still exists after ReplaceDualBootUpload: err=%v", DualBootUploadStagePath, err)
	}

	// Double-staging with preserveExistingBackup=true keeps origUpload in UPLOAD.BAK.
	secondTrialFIT := makeSyntheticFIT(t, []byte("second-unconfirmed-trial"))
	if _, backupAvail, err := vol.ReplaceDualBootUploadWithBackup(ctx, secondTrialFIT, true); err != nil || !backupAvail {
		t.Fatalf("ReplaceDualBootUploadWithBackup(preserve=true) = (%v, %v)", backupAvail, err)
	}
	bakStillOrig, err := vol.ReadFile(DualBootBackupPath)
	if err != nil || !bytes.Equal(bakStillOrig, origUpload) {
		t.Fatalf("preserved backup overwritten: err=%v len=%d want=%d", err, len(bakStillOrig), len(origUpload))
	}

	// RestoreDualBootBackup promotes UPLOAD.BAK back over UPLOAD.BIN via zero-copy rename.
	restoredDigest, err := vol.RestoreDualBootBackup(ctx)
	if err != nil {
		t.Fatalf("RestoreDualBootBackup failed: %v", err)
	}
	if restoredDigest != sha256.Sum256(origUpload) {
		t.Fatalf("restored digest mismatch: %x", restoredDigest)
	}
	if vol.HasValidDualBootBackup() {
		t.Fatal("HasValidDualBootBackup = true after promote, want false")
	}
	restoredBytes, err := vol.ReadFile(DualBootUploadPath)
	if err != nil || !bytes.Equal(restoredBytes, origUpload) {
		t.Fatalf("restored UPLOAD.BIN mismatch: err=%v len=%d", err, len(restoredBytes))
	}
	gotUploadDigest, err := vol.DualBootUploadSHA256()
	if err != nil || gotUploadDigest != restoredDigest {
		t.Fatalf("DualBootUploadSHA256 = (%x, %v)", gotUploadDigest, err)
	}

	// Shared selector and Linux ITB remain untouched.
	for name, want := range map[string][]byte{
		"u-boot.itb":    origSelector,
		"FES/LINUX.ITB": origLinux,
	} {
		got, err := vol.ReadFile(name)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s modified: err=%v got=%q want=%q", name, err, got, want)
		}
	}

	// Volume stays healthy under full FAT verification.
	if err := vol.Check(ctx); err != nil {
		t.Fatalf("vol.Check failed after ReplaceDualBootUpload: %v", err)
	}
}

func TestStageAndPublishDualBootUpload(t *testing.T) {
	ctx := context.Background()
	card := newSyntheticFATCard(0x5c, 131072, 2048, 66600, 0x0c, false)

	prep, err := MountAppliance(ctx, card, AppliancePolicy{AllowAdditionalPartitions: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := prep.MkdirAll(ctx, "FES"); err != nil {
		t.Fatal(err)
	}
	origUpload := makeSyntheticFIT(t, []byte("initial-fit"))
	for name, data := range map[string][]byte{
		"u-boot.itb":       []byte("selector-uboot"),
		"FES/LINUX.ITB":    []byte("linux-itb"),
		DualBootUploadPath: origUpload,
	} {
		if err := prep.CreateFile(ctx, name, data); err != nil {
			t.Fatal(err)
		}
	}

	vol, err := MountAppliance(ctx, card, DualBootAppliancePolicy())
	if err != nil {
		t.Fatal(err)
	}

	abortedFIT := makeSyntheticFIT(t, []byte("aborted-trial-fit"))
	if _, err := vol.StageDualBootUpload(ctx, abortedFIT); err != nil {
		t.Fatalf("StageDualBootUpload failed: %v", err)
	}
	if err := vol.CleanupStagedDualBootUpload(ctx); err != nil {
		t.Fatalf("CleanupStagedDualBootUpload failed: %v", err)
	}
	if _, err := vol.Open(DualBootUploadStagePath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stage file still present after cleanup: err=%v", err)
	}
	gotOrig, err := vol.ReadFile(DualBootUploadPath)
	if err != nil || !bytes.Equal(gotOrig, origUpload) {
		t.Fatalf("UPLOAD.BIN mutated during aborted stage: err=%v", err)
	}

	nextFIT := makeSyntheticFIT(t, []byte("staged-then-published-fit"))
	wantDigest := sha256.Sum256(nextFIT)
	gotDigest, err := vol.StageDualBootUpload(ctx, nextFIT)
	if err != nil {
		t.Fatalf("StageDualBootUpload(nextFIT) failed: %v", err)
	}
	if gotDigest != wantDigest {
		t.Fatalf("staged digest mismatch: got %x want %x", gotDigest, wantDigest)
	}
	backupAvail, err := vol.PublishStagedDualBootUpload(ctx, false)
	if err != nil || !backupAvail {
		t.Fatalf("PublishStagedDualBootUpload = (%v, %v), want (true, nil)", backupAvail, err)
	}
	gotPublished, err := vol.ReadFile(DualBootUploadPath)
	if err != nil || !bytes.Equal(gotPublished, nextFIT) {
		t.Fatalf("published UPLOAD.BIN mismatch: err=%v", err)
	}
	gotBak, err := vol.ReadFile(DualBootBackupPath)
	if err != nil || !bytes.Equal(gotBak, origUpload) {
		t.Fatalf("rotated UPLOAD.BAK mismatch: err=%v", err)
	}
	if err := vol.Check(ctx); err != nil {
		t.Fatalf("vol.Check failed: %v", err)
	}
}
