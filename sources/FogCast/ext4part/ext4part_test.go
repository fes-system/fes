package ext4part

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

type fileDevice struct {
	f       *os.File
	sectors uint64
}

func openSparseDevice(t *testing.T, totalBytes int64) *fileDevice {
	t.Helper()
	p := filepath.Join(t.TempDir(), "disk.img")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(totalBytes); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return &fileDevice{f: f, sectors: uint64(totalBytes) / SectorSize}
}

func (d *fileDevice) SectorCount() uint64 { return d.sectors }

func (d *fileDevice) ReadSectors(lba uint64, dst []byte) error {
	_, err := d.f.ReadAt(dst, int64(lba*SectorSize))
	return err
}

func (d *fileDevice) WriteSectors(lba uint64, src []byte) error {
	_, err := d.f.WriteAt(src, int64(lba*SectorSize))
	return err
}

func (d *fileDevice) Flush() error {
	return d.f.Sync()
}

func writeMBRPartition(mbr []byte, slot int, boot byte, typ byte, start, count uint32) {
	off := 446 + (slot-1)*16
	mbr[off] = boot
	copy(mbr[off+1:off+4], []byte{0xFE, 0xFF, 0xFF})
	mbr[off+4] = typ
	copy(mbr[off+5:off+8], []byte{0xFE, 0xFF, 0xFF})
	binary.LittleEndian.PutUint32(mbr[off+8:off+12], start)
	binary.LittleEndian.PutUint32(mbr[off+12:off+16], count)
	mbr[510] = 0x55
	mbr[511] = 0xAA
}

func findE2fsck(t *testing.T) string {
	t.Helper()
	for _, candidate := range []string{"/sbin/e2fsck", "/usr/sbin/e2fsck"} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if p, err := exec.LookPath("e2fsck"); err == nil {
		return p
	}
	t.Skip("e2fsck not installed")
	return ""
}

func runE2fsck(t *testing.T, imgPath string) {
	t.Helper()
	e2fsck := findE2fsck(t)
	out, err := exec.Command(e2fsck, "-fn", imgPath).CombinedOutput()
	if err != nil {
		t.Fatalf("e2fsck -fn %s failed: %v\n%s", imgPath, err, string(out))
	}
}

func TestFormatExt4PassesE2fsck(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int64
	}{
		{name: "64MiB", size: 64 << 20},
		{name: "200MiB", size: 200 << 20},
		{name: "512MiB", size: 512 << 20},
		{name: "64GiB", size: 64 << 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dev := openSparseDevice(t, tc.size)
			err := FormatExt4(dev, FormatOptions{
				Label: DefaultLabel,
				Now:   time.Unix(1700000000, 0).UTC(),
			})
			if err != nil {
				t.Fatalf("FormatExt4(%s): %v", tc.name, err)
			}
			runE2fsck(t, dev.f.Name())
		})
	}
}

func TestPlanAndApplyCreateDE10AndDE25(t *testing.T) {
	for _, tc := range []struct {
		name    string
		p1Start uint32
		p1Count uint32
		p2Type  byte
		p2Count uint32
	}{
		{name: "DE10", p1Start: 2048, p1Count: 2097152, p2Type: 0xA2, p2Count: 2048},
		{name: "DE25", p1Start: 2048, p1Count: 4194304, p2Type: 0x83, p2Count: 65536},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const diskBytes = int64(64) << 30
			dev := openSparseDevice(t, diskBytes)
			mbr := make([]byte, SectorSize)
			binary.LittleEndian.PutUint32(mbr[440:444], 0x46455331)
			writeMBRPartition(mbr, 1, 0x80, 0x0C, tc.p1Start, tc.p1Count)
			writeMBRPartition(mbr, 2, 0x00, tc.p2Type, tc.p1Start+tc.p1Count, tc.p2Count)
			if err := dev.WriteSectors(0, mbr); err != nil {
				t.Fatal(err)
			}

			plan, err := PlanDataPartition(dev, DefaultLabel)
			if err != nil {
				t.Fatalf("PlanDataPartition: %v", err)
			}
			if plan.Action != ActionCreate || plan.PartitionIndex != 3 {
				t.Fatalf("got plan %+v, want create in slot 3", plan)
			}
			wantStart := alignUp(uint64(tc.p1Start+tc.p1Count+tc.p2Count), AlignSectors)
			if plan.StartLBA != wantStart {
				t.Fatalf("start LBA = %d, want %d", plan.StartLBA, wantStart)
			}
			if err := FormatExt4(SliceDevice(dev, plan.StartLBA, plan.TargetSectors), FormatOptions{Label: DefaultLabel}); err != nil {
				t.Fatalf("FormatExt4: %v", err)
			}
			if err := ApplyMBRPlan(dev, plan); err != nil {
				t.Fatalf("ApplyMBRPlan: %v", err)
			}

			gotMBR := make([]byte, SectorSize)
			if err := dev.ReadSectors(0, gotMBR); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(gotMBR[:478], mbr[:478]) {
				t.Fatal("ApplyMBRPlan modified bytes outside slot 3")
			}
			if !bytes.Equal(gotMBR[494:510], mbr[494:510]) {
				t.Fatal("ApplyMBRPlan modified slot 4")
			}

			nextPlan, err := PlanDataPartition(dev, DefaultLabel)
			if err != nil {
				t.Fatalf("second PlanDataPartition: %v", err)
			}
			if nextPlan.Action != ActionNone {
				t.Fatalf("expected ActionNone after full create, got %+v", nextPlan)
			}
		})
	}
}

func TestPlanAndApplyExpand8GiBTo64GiB(t *testing.T) {
	const diskBytes = int64(64) << 30
	dev := openSparseDevice(t, diskBytes)
	mbr := make([]byte, SectorSize)
	binary.LittleEndian.PutUint32(mbr[440:444], 0x11223344)
	writeMBRPartition(mbr, 1, 0x00, 0x0C, 2048, 4194304)       // 2 GiB FAT
	writeMBRPartition(mbr, 2, 0x00, 0x83, 4196352, 65536)      // 32 MiB bootstrap
	p3Start := uint64(4261888)                                 // aligned to 2048
	p3Sectors := uint64(8<<30) / SectorSize                    // 8 GiB
	writeMBRPartition(mbr, 3, 0x00, 0x83, uint32(p3Start), uint32(p3Sectors))
	if err := dev.WriteSectors(0, mbr); err != nil {
		t.Fatal(err)
	}
	if err := FormatExt4(SliceDevice(dev, p3Start, p3Sectors), FormatOptions{Label: DefaultLabel}); err != nil {
		t.Fatal(err)
	}

	plan, err := PlanDataPartition(dev, DefaultLabel)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Action != ActionExpand || plan.PartitionIndex != 3 || plan.StartLBA != p3Start || plan.CurrentSectors != p3Sectors {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	wantTarget := (uint64(diskBytes)/SectorSize) - p3Start
	if plan.TargetSectors != wantTarget {
		t.Fatalf("target sectors = %d, want %d", plan.TargetSectors, wantTarget)
	}
	if err := ApplyMBRPlan(dev, plan); err != nil {
		t.Fatal(err)
	}

	gotMBR := make([]byte, SectorSize)
	if err := dev.ReadSectors(0, gotMBR); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotMBR[:478], mbr[:478]) {
		t.Fatal("ApplyMBRPlan modified p1/p2/disk-id")
	}
}

func TestPlanRefusals(t *testing.T) {
	t.Run("trailing-partition", func(t *testing.T) {
		dev := openSparseDevice(t, 16<<30)
		mbr := make([]byte, SectorSize)
		writeMBRPartition(mbr, 1, 0x00, 0x0C, 2048, 2097152)
		writeMBRPartition(mbr, 2, 0x00, 0x83, 2099200, 2048)
		writeMBRPartition(mbr, 3, 0x00, 0x83, 2101248, 16777216)
		writeMBRPartition(mbr, 4, 0x00, 0x83, 20000768, 2048)
		if err := dev.WriteSectors(0, mbr); err != nil {
			t.Fatal(err)
		}
		if err := FormatExt4(SliceDevice(dev, 2101248, 16777216), FormatOptions{Label: DefaultLabel}); err != nil {
			t.Fatal(err)
		}
		plan, err := PlanDataPartition(dev, DefaultLabel)
		if err != nil {
			t.Fatal(err)
		}
		if plan.Action != ActionNone || plan.Reason != "another partition follows data partition" {
			t.Fatalf("got %+v, want refusal due to following partition", plan)
		}
	})

	t.Run("all-slots-full", func(t *testing.T) {
		dev := openSparseDevice(t, 16<<30)
		mbr := make([]byte, SectorSize)
		writeMBRPartition(mbr, 1, 0x00, 0x0C, 2048, 2048)
		writeMBRPartition(mbr, 2, 0x00, 0x83, 4096, 2048)
		writeMBRPartition(mbr, 3, 0x00, 0x83, 6144, 2048)
		writeMBRPartition(mbr, 4, 0x00, 0x83, 8192, 2048)
		if err := dev.WriteSectors(0, mbr); err != nil {
			t.Fatal(err)
		}
		plan, err := PlanDataPartition(dev, DefaultLabel)
		if err != nil {
			t.Fatal(err)
		}
		if plan.Action != ActionNone || plan.Reason != "no empty MBR slot" {
			t.Fatalf("got %+v, want no empty MBR slot", plan)
		}
	})

	t.Run("2TiB-clamp", func(t *testing.T) {
		// Virtual sector device reporting > 2 TiB capacity without allocating a huge file.
		mbr := make([]byte, SectorSize)
		writeMBRPartition(mbr, 1, 0x00, 0x0C, 2048, 4194304)
		writeMBRPartition(mbr, 2, 0x00, 0x83, 4196352, 65536)
		vdev := &memMBRDevice{sectors: 6 << 39, mbr: mbr} // 3 TiB in 512B sectors
		plan, err := PlanDataPartition(vdev, DefaultLabel)
		if err != nil {
			t.Fatal(err)
		}
		if plan.Action != ActionCreate || plan.TargetSectors > maxLBA32 || plan.TargetSectors == 0 {
			t.Fatalf("unexpected 3TiB plan: %+v", plan)
		}
	})
}

type memMBRDevice struct {
	sectors uint64
	mbr     []byte
}

func (m *memMBRDevice) SectorCount() uint64 { return m.sectors }
func (m *memMBRDevice) ReadSectors(lba uint64, dst []byte) error {
	if lba == 0 && len(dst) == int(SectorSize) {
		copy(dst, m.mbr)
		return nil
	}
	for i := range dst {
		dst[i] = 0
	}
	return nil
}
func (m *memMBRDevice) WriteSectors(uint64, []byte) error { return nil }
func (m *memMBRDevice) Flush() error                    { return nil }

func TestPlanAndApplyRetryAfterIncompleteMBRGrow(t *testing.T) {
	dev := openSparseDevice(t, 64<<30)
	const p3Start = uint64(4200448)
	const oldSectors = uint64(8 << 30 / SectorSize)
	const newSectors = uint64((64<<30)/SectorSize) - p3Start

	// Simulate an interrupted expansion where MBR slot 3 already grew to 64 GiB
	// while the ext4 superblock inside slot 3 still describes an 8 GiB filesystem.
	mbr := make([]byte, SectorSize)
	writeMBRPartition(mbr, 1, 0x00, 0x0C, 2048, 2097152)
	writeMBRPartition(mbr, 2, 0x00, 0x83, 2099200, 2097152)
	writeMBRPartition(mbr, 3, 0x00, 0x83, uint32(p3Start), uint32(newSectors))
	if err := dev.WriteSectors(0, mbr); err != nil {
		t.Fatal(err)
	}
	if err := FormatExt4(SliceDevice(dev, p3Start, oldSectors), FormatOptions{Label: DefaultLabel}); err != nil {
		t.Fatal(err)
	}

	plan, err := PlanDataPartition(dev, DefaultLabel)
	if err != nil {
		t.Fatalf("PlanDataPartition: %v", err)
	}
	if plan.Action != ActionExpand {
		t.Fatalf("Action = %q, want %q (%+v)", plan.Action, ActionExpand, plan)
	}
	if plan.CurrentSectors != newSectors || plan.TargetSectors != newSectors {
		t.Fatalf("sectors = %d->%d, want %d->%d", plan.CurrentSectors, plan.TargetSectors, newSectors, newSectors)
	}
	if plan.CurrentBytes != oldSectors*SectorSize || plan.TargetBytes != newSectors*SectorSize {
		t.Fatalf("bytes = %d->%d, want %d->%d", plan.CurrentBytes, plan.TargetBytes, oldSectors*SectorSize, newSectors*SectorSize)
	}
	if err := ApplyMBRPlan(dev, plan); err != nil {
		t.Fatalf("ApplyMBRPlan no-op retry failed: %v", err)
	}
}
