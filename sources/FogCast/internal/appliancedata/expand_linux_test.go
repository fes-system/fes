//go:build linux

package appliancedata

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/ext4part"
)

type stubKernelOps struct {
	added         []blkpgPartition
	resized       []blkpgPartition
	ext4Blocks    []uint64
	ext4Targets   []string
	err           error
	resizeExt4Err error
	diskPath      string
	p3Start       uint64
}

func (s *stubKernelOps) AddPartition(_ uintptr, pno int32, startBytes, lengthBytes int64) error {
	s.added = append(s.added, blkpgPartition{Start: startBytes, Length: lengthBytes, Pno: pno})
	return s.err
}

func (s *stubKernelOps) ResizePartition(_ uintptr, pno int32, startBytes, lengthBytes int64) error {
	s.resized = append(s.resized, blkpgPartition{Start: startBytes, Length: lengthBytes, Pno: pno})
	return s.err
}

func (s *stubKernelOps) ResizeExt4(mountPoint string, newBlocks uint64) error {
	s.ext4Targets = append(s.ext4Targets, mountPoint)
	s.ext4Blocks = append(s.ext4Blocks, newBlocks)
	if s.resizeExt4Err != nil {
		return s.resizeExt4Err
	}
	if s.err != nil {
		return s.err
	}
	if s.diskPath != "" {
		f, err := os.OpenFile(s.diskPath, os.O_RDWR, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		var lo, hi [4]byte
		binary.LittleEndian.PutUint32(lo[:], uint32(newBlocks))
		binary.LittleEndian.PutUint32(hi[:], uint32(newBlocks>>32))
		sbOff := int64(s.p3Start*ext4part.SectorSize) + 1024
		if _, err := f.WriteAt(lo[:], sbOff+0x04); err != nil {
			return err
		}
		if _, err := f.WriteAt(hi[:], sbOff+0x150); err != nil {
			return err
		}
		_ = f.Sync()
	}
	return nil
}

type noopMounter struct{}

func (noopMounter) MountVolume(string, string) error { return nil }
func (noopMounter) Bind(string, string) error        { return nil }
func (noopMounter) Unbind(string, string) error      { return nil }
func (noopMounter) UnmountVolume(string) error       { return nil }

func makeSparseTestDisk(t *testing.T, totalBytes int64, p3Start, p3Sectors uint64, formatP3 bool) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "mmcblk0.img")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(totalBytes); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	mbr := make([]byte, 512)
	mbr[446+4] = 0x0C
	binary.LittleEndian.PutUint32(mbr[446+8:446+12], 2048)
	binary.LittleEndian.PutUint32(mbr[446+12:446+16], 4096)
	mbr[462+4] = 0x83
	binary.LittleEndian.PutUint32(mbr[462+8:462+12], 6144)
	binary.LittleEndian.PutUint32(mbr[462+12:462+16], 4096)
	if p3Sectors > 0 {
		mbr[478+4] = 0x83
		binary.LittleEndian.PutUint32(mbr[478+8:478+12], uint32(p3Start))
		binary.LittleEndian.PutUint32(mbr[478+12:478+16], uint32(p3Sectors))
	}
	mbr[510] = 0x55
	mbr[511] = 0xAA
	if _, err := f.WriteAt(mbr, 0); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if formatP3 && p3Sectors > 0 {
		dev := &fileSectorDevice{f: f, sectors: uint64(totalBytes) / ext4part.SectorSize}
		if err := ext4part.FormatExt4(ext4part.SliceDevice(dev, p3Start, p3Sectors), ext4part.FormatOptions{Label: DefaultLabel}); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
	}
	_ = f.Close()
	return p
}

func testMountConfig(t *testing.T, disk string) Config {
	t.Helper()
	root := t.TempDir()
	mountPt := filepath.Join(root, "mnt")
	fatRoot := filepath.Join(root, "fat", "fogcast")
	libFat := filepath.Join(root, "fat", "games")
	return Config{
		Devices:         []string{disk + "p3"},
		Label:           DefaultLabel,
		MountPoint:      mountPt,
		FATRoot:         fatRoot,
		LibraryFATRoot:  libFat,
		LibraryDataRoot: filepath.Join(mountPt, "games"),
		DevicePresent:   func(string) bool { return true },
		Probe:           func(string) error { return nil },
		ReadLabel:       func(string) (string, error) { return DefaultLabel, nil },
		Mounted:         func(string) bool { return false },
		VerifyMounted:   func(string, string) error { return nil },
		BindMatches:     func(string, string) (bool, error) { return true, nil },
		Mounter:         noopMounter{},
	}
}

func TestInspectAndExpandExistingPartitionLinux(t *testing.T) {
	const diskBytes = int64(64) << 30
	const p3Start = uint64(4261888)
	const p3Sectors = uint64(8<<30) / 512
	disk := makeSparseTestDisk(t, diskBytes, p3Start, p3Sectors, true)

	ops := &stubKernelOps{diskPath: disk, p3Start: p3Start}
	cfg := ExpandConfig{
		DiskPath:          disk,
		MountConfig:       testMountConfig(t, disk),
		EvaluateGate:      func() (Gate, error) { return Gate{}, nil },
		KernelOps:         ops,
		SkipPartitionWait: true,
	}

	st, err := InspectDataPartition(cfg)
	if err != nil {
		t.Fatalf("InspectDataPartition: %v", err)
	}
	if !st.Available || !st.CanExpand || st.Action != "expand" || st.PartitionIndex != 3 {
		t.Fatalf("unexpected inspect status: %+v", st)
	}

	res, err := ExpandDataPartition(cfg)
	if err != nil {
		t.Fatalf("ExpandDataPartition: %v", err)
	}
	if res.Action != "expand" || res.Status.CanExpand {
		t.Fatalf("unexpected expand result: %+v", res)
	}
	if len(ops.resized) != 1 || ops.resized[0].Pno != 3 || ops.resized[0].Start != int64(p3Start*512) {
		t.Fatalf("unexpected ResizePartition calls: %+v", ops.resized)
	}
	wantLen := int64(diskBytes) - int64(p3Start*512)
	if ops.resized[0].Length != wantLen {
		t.Fatalf("ResizePartition length = %d, want %d", ops.resized[0].Length, wantLen)
	}
	if len(ops.ext4Blocks) != 1 || ops.ext4Blocks[0] != uint64(wantLen)/4096 {
		t.Fatalf("unexpected ResizeExt4 blocks: %+v", ops.ext4Blocks)
	}
}

func TestExpandCreatePartitionAndVerifyE2fsckLinux(t *testing.T) {
	const diskBytes = int64(256) << 20
	disk := makeSparseTestDisk(t, diskBytes, 0, 0, false)

	ops := &stubKernelOps{}
	cfg := ExpandConfig{
		DiskPath:          disk,
		MountConfig:       testMountConfig(t, disk),
		EvaluateGate:      func() (Gate, error) { return Gate{}, nil },
		KernelOps:         ops,
		SkipPartitionWait: true,
	}

	st, err := InspectDataPartition(cfg)
	if err != nil {
		t.Fatalf("InspectDataPartition: %v", err)
	}
	if !st.Available || !st.CanExpand || st.Action != "create" || st.PartitionIndex != 3 {
		t.Fatalf("unexpected inspect status: %+v", st)
	}

	res, err := ExpandDataPartition(cfg)
	if err != nil {
		t.Fatalf("ExpandDataPartition(create): %v", err)
	}
	if res.Action != "create" || res.Status.CanExpand || len(ops.added) != 1 {
		t.Fatalf("unexpected create result: %+v added=%+v", res, ops.added)
	}

	// Verify the formatted p3 slice passes e2fsck -fn.
	e2fsck := ""
	for _, c := range []string{"/sbin/e2fsck", "/usr/sbin/e2fsck"} {
		if _, err := os.Stat(c); err == nil {
			e2fsck = c
			break
		}
	}
	if e2fsck != "" {
		partPath := filepath.Join(t.TempDir(), "p3.ext4")
		src, err := os.Open(disk)
		if err != nil {
			t.Fatal(err)
		}
		defer src.Close()
		partImg := make([]byte, ops.added[0].Length)
		if _, err := src.ReadAt(partImg, ops.added[0].Start); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(partPath, partImg, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(e2fsck, "-fn", partPath).CombinedOutput(); err != nil {
			t.Fatalf("e2fsck -fn failed: %v\n%s", err, string(out))
		}
	}
}

func TestExpandRefusesADetachedVolumeLinux(t *testing.T) {
	disk := makeSparseTestDisk(t, 256<<20, 0, 0, false)
	cfg := ExpandConfig{
		DiskPath:          disk,
		MountConfig:       testMountConfig(t, disk),
		EvaluateGate:      func() (Gate, error) { return Gate{}, nil },
		KernelOps:         &stubKernelOps{},
		SkipPartitionWait: true,
	}
	cfg.MountConfig.DamagedMarker = filepath.Join(t.TempDir(), "damaged")
	if err := os.WriteFile(cfg.MountConfig.DamagedMarker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ExpandDataPartition(cfg); !errors.Is(err, ErrExpandBlocked) {
		t.Fatalf("got err=%v, want ErrExpandBlocked", err)
	}
}

func TestExpandBlockedByUpdateGateLinux(t *testing.T) {
	disk := makeSparseTestDisk(t, 256<<20, 0, 0, false)
	var mbrBefore [512]byte
	f, err := os.Open(disk)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.ReadAt(mbrBefore[:], 0)
	_ = f.Close()

	cfg := ExpandConfig{
		DiskPath:          disk,
		MountConfig:       testMountConfig(t, disk),
		EvaluateGate:      func() (Gate, error) { return Gate{Trial: true}, nil },
		KernelOps:         &stubKernelOps{},
		SkipPartitionWait: true,
	}

	st, err := InspectDataPartition(cfg)
	if err != nil {
		t.Fatalf("InspectDataPartition: %v", err)
	}
	if st.CanExpand || st.BlockedReason != SkipTrial {
		t.Fatalf("expected trial block, got %+v", st)
	}

	if _, err := ExpandDataPartition(cfg); !errors.Is(err, ErrExpandBlocked) {
		t.Fatalf("got err=%v, want ErrExpandBlocked", err)
	}

	var mbrAfter [512]byte
	f, _ = os.Open(disk)
	_, _ = f.ReadAt(mbrAfter[:], 0)
	_ = f.Close()
	if !bytes.Equal(mbrBefore[:], mbrAfter[:]) {
		t.Fatal("blocked expand modified MBR")
	}
}

func TestInspectWithDefaultMountConfigDoesNotPanicLinux(t *testing.T) {
	const diskBytes = int64(512) << 20
	const p3Start = uint64(12288)
	const p3Sectors = uint64(128<<20) / 512
	disk := makeSparseTestDisk(t, diskBytes, p3Start, p3Sectors, true)

	// Zero MountConfig takes the ProductionConfig()+applyDefaults() branch.
	st, err := InspectDataPartition(ExpandConfig{
		DiskPath:     disk,
		EvaluateGate: func() (Gate, error) { return Gate{}, nil },
	})
	if err != nil {
		t.Fatalf("InspectDataPartition(default MountConfig): %v", err)
	}
	if !st.Available || !st.CanExpand || st.Action != "expand" {
		t.Fatalf("unexpected inspect status: %+v", st)
	}
}

func TestExpandRetryAfterIncompleteResizeExt4Linux(t *testing.T) {
	const diskBytes = int64(512) << 20
	const p3Start = uint64(12288)
	const p3Sectors = uint64(128<<20) / 512
	disk := makeSparseTestDisk(t, diskBytes, p3Start, p3Sectors, true)

	ops := &stubKernelOps{
		resizeExt4Err: errors.New("simulated ext4 resize failure"),
		diskPath:      disk,
		p3Start:       p3Start,
	}
	cfg := ExpandConfig{
		DiskPath:          disk,
		MountConfig:       testMountConfig(t, disk),
		EvaluateGate:      func() (Gate, error) { return Gate{}, nil },
		KernelOps:         ops,
		SkipPartitionWait: true,
	}

	if _, err := ExpandDataPartition(cfg); err == nil {
		t.Fatal("expected initial ExpandDataPartition to fail on ResizeExt4")
	}

	// MBR slot 3 now fills the disk while ext4 inside p3 is still 128 MiB:
	// InspectDataPartition must keep reporting ActionExpand and allow retry.
	st, err := InspectDataPartition(cfg)
	if err != nil {
		t.Fatalf("InspectDataPartition after failed ResizeExt4: %v", err)
	}
	if !st.CanExpand || st.Action != "expand" || st.CurrentBytes != p3Sectors*512 {
		t.Fatalf("expected retryable expand status, got %+v", st)
	}

	ops.resizeExt4Err = nil
	res, err := ExpandDataPartition(cfg)
	if err != nil {
		t.Fatalf("ExpandDataPartition retry failed: %v", err)
	}
	if res.Action != "expand" || res.Status.CanExpand || res.Status.Action != "none" {
		t.Fatalf("expected completed expand retry, got %+v", res)
	}
	if len(ops.ext4Blocks) != 2 {
		t.Fatalf("expected 2 ResizeExt4 calls (initial + retry), got %+v", ops.ext4Blocks)
	}
}
