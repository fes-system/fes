// SPDX-License-Identifier: GPL-3.0-or-later

package fat

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
)

func TestCheckCleanVolume(t *testing.T) {
	_, v := newRecordingDisk(t, 4)
	ctx := context.Background()
	if err := v.CreateFile(ctx, "HELLO.TXT", bytes.Repeat([]byte("abc"), 200)); err != nil {
		t.Fatal(err)
	}
	// CreateFile invalidates FSInfo; verify Check detects FSInfo hint state cleanly.
	rep, err := v.Check(ctx, CheckOptions{})
	if err != nil {
		t.Fatalf("Check clean: %v", err)
	}
	if !rep.Clean {
		t.Fatalf("expected clean volume, got issues=%v report=%+v", rep.Issues, rep)
	}
	if rep.FilesChecked != 1 || rep.DirsChecked != 1 {
		t.Fatalf("unexpected counts files=%d dirs=%d", rep.FilesChecked, rep.DirsChecked)
	}
}

func TestCheckDirtyBitAndOrphanRepair(t *testing.T) {
	d, v := newRecordingDisk(t, 4)
	ctx := context.Background()
	if err := v.CreateFile(ctx, "GOOD.BIN", []byte("payload")); err != nil {
		t.Fatal(err)
	}
	// Mark volume dirty and allocate an orphan cluster (cluster 50).
	setFATEntry(d.sparseFATDisk, 1, 0x0ffffff8&^fat32CleanShutdownMask)
	setFATEntry(d.sparseFATDisk, 50, 0x0fffffff)
	// Seed wrong FSInfo free hint.
	fsInfo := d.data[1]
	binary.LittleEndian.PutUint32(fsInfo[488:], 12345)
	d.data[1] = fsInfo

	rep, err := v.Check(ctx, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Clean || !rep.DirtyBefore || rep.OrphanClusters != 1 || !rep.FSInfoMismatch {
		t.Fatalf("unexpected dry-run report: %+v", rep)
	}

	repaired, err := v.Check(ctx, CheckOptions{Fix: true})
	if err != nil {
		t.Fatalf("Check Fix: %v", err)
	}
	if !repaired.Clean || repaired.DirtyAfter || !repaired.FSInfoRepaired {
		t.Fatalf("expected clean repaired volume, got %+v", repaired)
	}
	if len(repaired.Repairs) == 0 {
		t.Fatalf("expected repair log entries")
	}

	after, err := v.Check(ctx, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !after.Clean || after.DirtyBefore || after.OrphanClusters != 0 || after.FSInfoMismatch {
		t.Fatalf("expected clean after repair, got %+v", after)
	}
}

func TestCheckFATCopyMismatchAndRepair(t *testing.T) {
	d, v := newRecordingDisk(t, 4)
	if len(v.fatCopies) < 2 {
		t.Skip("test fixture has only 1 FAT copy")
	}
	ctx := context.Background()
	// Corrupt one sector in FAT copy 2.
	fat2Sec := v.fatCopies[1]
	sec := d.data[fat2Sec]
	sec[16] ^= 0xff
	d.data[fat2Sec] = sec

	rep, err := v.Check(ctx, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Clean || rep.FATCopyMismatches == 0 {
		t.Fatalf("expected FAT copy mismatch, got %+v", rep)
	}
	fixed, err := v.Check(ctx, CheckOptions{Fix: true})
	if err != nil {
		t.Fatal(err)
	}
	if !fixed.Clean {
		t.Fatalf("expected clean after FAT mirror sync, got %+v", fixed)
	}
	after, err := v.Check(ctx, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if after.FATCopyMismatches != 0 || !after.Clean {
		t.Fatalf("expected zero FAT mismatches after sync, got %+v", after)
	}
}

func TestCheckCrossLinkRefusesOrphanReclaim(t *testing.T) {
	d, v := newRecordingDisk(t, 4)
	ctx := context.Background()
	if err := v.CreateFile(ctx, "A.BIN", bytes.Repeat([]byte{1}, 3000)); err != nil {
		t.Fatal(err)
	}
	if err := v.CreateFile(ctx, "B.BIN", bytes.Repeat([]byte{2}, 3000)); err != nil {
		t.Fatal(err)
	}
	ea, err := v.lookup("A.BIN")
	if err != nil {
		t.Fatal(err)
	}
	eb, err := v.lookup("B.BIN")
	if err != nil {
		t.Fatal(err)
	}
	// Point B.BIN's first cluster to A.BIN's first cluster and add an orphan cluster.
	setFATEntry(d.sparseFATDisk, eb.cluster, ea.cluster)
	setFATEntry(d.sparseFATDisk, 60, 0x0fffffff)

	rep, err := v.Check(ctx, CheckOptions{Fix: true})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Clean || rep.CrossLinkedClusters == 0 || rep.OrphanClusters == 0 {
		t.Fatalf("expected cross-link and orphan refusal, got %+v", rep)
	}
	// Verify orphan cluster 60 was NOT cleared.
	entry60, err := v.readFATEntryLocked(60)
	if err != nil {
		t.Fatal(err)
	}
	if entry60 == 0 {
		t.Fatalf("expected orphan cluster 60 to remain allocated when cross-link exists")
	}
}

type roFATDevice struct{ block.Device }

func (roFATDevice) WriteSectors(uint64, []byte) error { return block.ErrReadOnly }
func (roFATDevice) Flush() error                      { return block.ErrReadOnly }

func TestCheckReadOnlyFixFails(t *testing.T) {
	d, _ := newRecordingDisk(t, 4)
	setFATEntry(d.sparseFATDisk, 1, 0x0ffffff8&^fat32CleanShutdownMask)
	roVol, err := Mount(roFATDevice{d.sparseFATDisk})
	if err != nil {
		t.Fatal(err)
	}
	_, err = roVol.Check(context.Background(), CheckOptions{Fix: true})
	if !errors.Is(err, block.ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on Fix against RO device, got %v", err)
	}
}

func TestCheckMaxDepthRefusesOrphanReclaim(t *testing.T) {
	_, v := newRecordingDisk(t, 4)
	ctx := context.Background()
	dir := ""
	for i := 0; i <= fatCheckMaxDepth; i++ {
		if dir == "" {
			dir = "D"
		} else {
			dir += "/D"
		}
		if err := v.Mkdir(ctx, dir); err != nil {
			t.Fatalf("mkdir depth %d: %v", i, err)
		}
	}
	filePath := dir + "/DATA.TXT"
	want := []byte("keep-deep-file")
	if err := v.CreateFile(ctx, filePath, want); err != nil {
		t.Fatalf("create deep file: %v", err)
	}

	rep, err := v.Check(ctx, CheckOptions{Fix: true})
	if err != nil {
		t.Fatalf("Check Fix: %v", err)
	}
	if rep.Clean || rep.InvalidEntries == 0 || rep.OrphanClusters == 0 {
		t.Fatalf("expected incomplete traversal refusal, got %+v", rep)
	}
	got, err := v.ReadFile(filePath)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("deep file damaged after Check Fix: err=%v got=%q", err, got)
	}
}
