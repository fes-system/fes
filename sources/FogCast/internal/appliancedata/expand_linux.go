//go:build linux

package appliancedata

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/fes-system/fes/sources/software/appliance/blockprobe"
	"github.com/fes-system/fes/sources/software/ext4part"
	"golang.org/x/sys/unix"
)

const (
	ioctlBLKPG             = 0x1269
	blkpgAddPartition      = 1
	blkpgResizePartition   = 3
	ioctlExt4ResizeFS      = 0x40086610 // _IOW('f', 16, __u64)
	partitionWaitTimeout   = 5 * time.Second
	ext4SuperMagic         = 0xEF53
)

type blkpgIoctlArg struct {
	Op      int32
	Flags   int32
	DataLen int32
	Data    uintptr
}

type blkpgPartition struct {
	Start   int64
	Length  int64
	Pno     int32
	Devname [64]byte
	Volname [64]byte
}

// KernelOps abstracts the Linux kernel partition-table and online-ext4 resize
// ioctls so unit tests can verify exact arguments without loop/root setup.
type KernelOps interface {
	AddPartition(diskFD uintptr, pno int32, startBytes, lengthBytes int64) error
	ResizePartition(diskFD uintptr, pno int32, startBytes, lengthBytes int64) error
	ResizeExt4(mountPoint string, newBlocks uint64) error
}

type linuxKernelOps struct{}

func (linuxKernelOps) blkpg(diskFD uintptr, op, pno int32, startBytes, lengthBytes int64) error {
	part := blkpgPartition{
		Start:  startBytes,
		Length: lengthBytes,
		Pno:    pno,
	}
	arg := blkpgIoctlArg{
		Op:      op,
		Flags:   0,
		DataLen: int32(unsafe.Sizeof(part)),
		Data:    uintptr(unsafe.Pointer(&part)),
	}
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, diskFD, uintptr(ioctlBLKPG), uintptr(unsafe.Pointer(&arg)))
	if errno != 0 {
		return errno
	}
	return nil
}

func (o linuxKernelOps) AddPartition(diskFD uintptr, pno int32, startBytes, lengthBytes int64) error {
	return o.blkpg(diskFD, blkpgAddPartition, pno, startBytes, lengthBytes)
}

func (o linuxKernelOps) ResizePartition(diskFD uintptr, pno int32, startBytes, lengthBytes int64) error {
	return o.blkpg(diskFD, blkpgResizePartition, pno, startBytes, lengthBytes)
}

func (linuxKernelOps) ResizeExt4(mountPoint string, newBlocks uint64) error {
	f, err := os.OpenFile(mountPoint, os.O_RDONLY, 0)
	if err != nil {
		return fmt.Errorf("open mount point %s for ext4 resize: %w", mountPoint, err)
	}
	defer f.Close()
	val := newBlocks
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), uintptr(ioctlExt4ResizeFS), uintptr(unsafe.Pointer(&val)))
	if errno != 0 {
		return fmt.Errorf("EXT4_IOC_RESIZE_FS(%d blocks): %w", newBlocks, errno)
	}
	return nil
}

// ExpandConfig configures InspectDataPartition and ExpandDataPartition.
type ExpandConfig struct {
	DiskPath          string
	Label             string
	SysfsRoot         string
	MountConfig       Config
	EvaluateGate      func() (Gate, error)
	KernelOps         KernelOps
	SkipPartitionWait bool
}

func applyExpandDefaults(cfg ExpandConfig) ExpandConfig {
	if cfg.DiskPath == "" {
		cfg.DiskPath = DefaultDiskDevice
	}
	if cfg.Label == "" {
		cfg.Label = DefaultLabel
	}
	if cfg.SysfsRoot == "" {
		cfg.SysfsRoot = "/sys"
	}
	if cfg.EvaluateGate == nil {
		cfg.EvaluateGate = ReadProductionUpdateGate
	}
	if cfg.KernelOps == nil {
		cfg.KernelOps = linuxKernelOps{}
	}
	if len(cfg.MountConfig.Devices) == 0 && cfg.MountConfig.Label == "" && cfg.MountConfig.MountPoint == "" {
		cfg.MountConfig = ProductionConfig()
	}
	cfg.MountConfig = applyDefaults(cfg.MountConfig)
	if cfg.MountConfig.EvaluateGate == nil {
		cfg.MountConfig.EvaluateGate = cfg.EvaluateGate
	}
	return cfg
}

type fileSectorDevice struct {
	f       *os.File
	sectors uint64
}

func openFileSectorDevice(path string, writable bool, sysfsRoot string) (*fileSectorDevice, error) {
	if err := blockprobe.RejectsDevice(sysfsRoot, path); err != nil {
		return nil, err
	}
	flag := os.O_RDONLY
	if writable {
		flag = os.O_RDWR
	}
	f, err := os.OpenFile(path, flag, 0)
	if err != nil {
		return nil, err
	}
	sizeBytes, err := deviceSizeBytes(f)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &fileSectorDevice{f: f, sectors: sizeBytes / ext4part.SectorSize}, nil
}

func deviceSizeBytes(f *os.File) (uint64, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if info.Mode().IsRegular() {
		return uint64(info.Size()), nil
	}
	var sz uint64
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), uintptr(unix.BLKGETSIZE64), uintptr(unsafe.Pointer(&sz)))
	if errno != 0 {
		return 0, fmt.Errorf("BLKGETSIZE64: %w", errno)
	}
	// Discard clean whole-disk page cache so InspectDataPartition sees ext4
	// superblock updates written through a mounted partition device node.
	_ = unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED)
	return sz, nil
}

func (d *fileSectorDevice) SectorCount() uint64 { return d.sectors }

func (d *fileSectorDevice) ReadSectors(lba uint64, dst []byte) error {
	_, err := d.f.ReadAt(dst, int64(lba*ext4part.SectorSize))
	return err
}

func (d *fileSectorDevice) WriteSectors(lba uint64, src []byte) error {
	_, err := d.f.WriteAt(src, int64(lba*ext4part.SectorSize))
	return err
}

func (d *fileSectorDevice) Flush() error {
	return d.f.Sync()
}

func readExt4BlockSize(dev ext4part.SectorDevice, startLBA uint64) (uint32, error) {
	buf := make([]byte, 2*ext4part.SectorSize)
	if err := dev.ReadSectors(startLBA+2, buf); err != nil {
		return 0, err
	}
	if binary.LittleEndian.Uint16(buf[0x38:0x3A]) != ext4SuperMagic {
		return 0, errors.New("partition does not contain an ext4 superblock")
	}
	shift := binary.LittleEndian.Uint32(buf[0x18:0x1C])
	if shift > 6 {
		return 0, fmt.Errorf("unsupported ext4 block size shift %d", shift)
	}
	return uint32(1024) << shift, nil
}

func partitionNodePath(diskPath string, partIndex int) string {
	base := filepath.Base(diskPath)
	if len(base) > 0 && base[len(base)-1] >= '0' && base[len(base)-1] <= '9' {
		return fmt.Sprintf("%sp%d", diskPath, partIndex)
	}
	return fmt.Sprintf("%s%d", diskPath, partIndex)
}

func waitForPartitionNode(path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for partition device %s", path)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func gateBlockedReason(evaluate func() (Gate, error)) (string, error) {
	gate, err := evaluate()
	if err != nil {
		return SkipUpdate, err
	}
	if reason, blocked := gate.Blocked(); blocked {
		return reason, nil
	}
	return "", nil
}

func mountVolumeStats(mountPoint string) (freeBytes, totalBytes uint64) {
	var st unix.Statfs_t
	if err := unix.Statfs(mountPoint, &st); err != nil {
		return 0, 0
	}
	bsize := uint64(st.Bsize)
	return uint64(st.Bavail) * bsize, uint64(st.Blocks) * bsize
}

// InspectDataPartition inspects the target disk MBR and update gate without
// mutating storage.
func InspectDataPartition(cfg ExpandConfig) (DataPartitionStatus, error) {
	cfg = applyExpandDefaults(cfg)
	dev, err := openFileSectorDevice(cfg.DiskPath, false, cfg.SysfsRoot)
	if err != nil {
		if errors.Is(err, blockprobe.ErrSkip) || errors.Is(err, os.ErrNotExist) {
			return DataPartitionStatus{Available: false, Action: string(ext4part.ActionNone)}, nil
		}
		return DataPartitionStatus{}, err
	}
	defer dev.f.Close()

	plan, err := ext4part.PlanDataPartition(dev, cfg.Label)
	if err != nil {
		return DataPartitionStatus{}, err
	}
	canExpand := plan.Action == ext4part.ActionExpand || plan.Action == ext4part.ActionCreate
	blockedReason := ""
	if canExpand {
		reason, gateErr := gateBlockedReason(cfg.EvaluateGate)
		if gateErr != nil {
			blockedReason = SkipUpdate
			canExpand = false
		} else if reason != "" {
			blockedReason = reason
			canExpand = false
		}
	}
	var freeBytes, totalBytes uint64
	if cfg.MountConfig.Mounted(cfg.MountConfig.MountPoint) {
		freeBytes, totalBytes = mountVolumeStats(cfg.MountConfig.MountPoint)
	}
	return DataPartitionStatus{
		Available:       true,
		Action:          string(plan.Action),
		CanExpand:       canExpand,
		BlockedReason:   blockedReason,
		Reason:          plan.Reason,
		PartitionIndex:  plan.PartitionIndex,
		CurrentBytes:    plan.CurrentBytes,
		TargetBytes:     plan.TargetBytes,
		DiskBytes:       plan.DiskBytes,
		ExpandableBytes: plan.ExpandableBytes,
		DiskFreeBytes:   freeBytes,
		DiskTotalBytes:  totalBytes,
	}, nil
}

// ExpandDataPartition expands an existing FESDATA3 partition online or creates
// and formats a missing FESDATA3 partition in trailing unallocated space.
func ExpandDataPartition(cfg ExpandConfig) (ExpandResult, error) {
	cfg = applyExpandDefaults(cfg)

	reason, gateErr := gateBlockedReason(cfg.EvaluateGate)
	if gateErr != nil {
		return ExpandResult{}, fmt.Errorf("%w: %v", ErrExpandBlocked, gateErr)
	}
	if reason != "" {
		return ExpandResult{}, fmt.Errorf("%w: %s", ErrExpandBlocked, reason)
	}
	if detached(cfg.MountConfig.DamagedMarker) {
		return ExpandResult{}, fmt.Errorf("%w: %s", ErrExpandBlocked, SkipDamaged)
	}

	dev, err := openFileSectorDevice(cfg.DiskPath, true, cfg.SysfsRoot)
	if err != nil {
		return ExpandResult{}, err
	}
	defer dev.f.Close()

	if err := unix.Flock(int(dev.f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return ExpandResult{}, fmt.Errorf("lock disk %s: %w", cfg.DiskPath, err)
	}
	defer func() { _ = unix.Flock(int(dev.f.Fd()), unix.LOCK_UN) }()

	plan, err := ext4part.PlanDataPartition(dev, cfg.Label)
	if err != nil {
		return ExpandResult{}, err
	}
	if plan.Action == ext4part.ActionNone {
		return ExpandResult{}, fmt.Errorf("%w: %s", ErrNothingToExpand, plan.Reason)
	}

	switch plan.Action {
	case ext4part.ActionCreate:
		slice := ext4part.SliceDevice(dev, plan.StartLBA, plan.TargetSectors)
		if err := ext4part.FormatExt4(slice, ext4part.FormatOptions{Label: cfg.Label}); err != nil {
			return ExpandResult{}, fmt.Errorf("format %s: %w", cfg.Label, err)
		}
		if err := ext4part.ApplyMBRPlan(dev, plan); err != nil {
			return ExpandResult{}, err
		}
		if err := cfg.KernelOps.AddPartition(
			dev.f.Fd(),
			int32(plan.PartitionIndex),
			int64(plan.StartLBA*ext4part.SectorSize),
			int64(plan.TargetSectors*ext4part.SectorSize),
		); err != nil {
			return ExpandResult{}, fmt.Errorf("BLKPG_ADD_PARTITION: %w", err)
		}
		if !cfg.SkipPartitionWait {
			partNode := partitionNodePath(cfg.DiskPath, plan.PartitionIndex)
			if err := waitForPartitionNode(partNode, partitionWaitTimeout); err != nil {
				return ExpandResult{}, err
			}
		}
		res, prepErr := Prepare(cfg.MountConfig)
		if prepErr != nil {
			return ExpandResult{}, prepErr
		}
		if res.Skipped != "" {
			return ExpandResult{}, fmt.Errorf("prepare created data partition failed: %s", res.Skipped)
		}

	case ext4part.ActionExpand:
		blockSize, err := readExt4BlockSize(dev, plan.StartLBA)
		if err != nil {
			return ExpandResult{}, err
		}
		if err := ext4part.ApplyMBRPlan(dev, plan); err != nil {
			return ExpandResult{}, err
		}
		if err := cfg.KernelOps.ResizePartition(
			dev.f.Fd(),
			int32(plan.PartitionIndex),
			int64(plan.StartLBA*ext4part.SectorSize),
			int64(plan.TargetSectors*ext4part.SectorSize),
		); err != nil {
			return ExpandResult{}, fmt.Errorf("BLKPG_RESIZE_PARTITION: %w", err)
		}
		mntRes, mntErr := Mount(cfg.MountConfig)
		if mntErr != nil {
			return ExpandResult{}, mntErr
		}
		if mntRes.Skipped != "" {
			return ExpandResult{}, fmt.Errorf("mount data partition failed: %s", mntRes.Skipped)
		}
		newBlocks := (plan.TargetSectors * ext4part.SectorSize) / uint64(blockSize)
		if err := cfg.KernelOps.ResizeExt4(cfg.MountConfig.MountPoint, newBlocks); err != nil {
			return ExpandResult{}, err
		}
	}

	unix.Sync()
	status, err := InspectDataPartition(cfg)
	if err != nil {
		return ExpandResult{}, err
	}
	if strings.TrimSpace(status.Action) == "" {
		status.Action = string(ext4part.ActionNone)
	}
	return ExpandResult{
		Action: string(plan.Action),
		Status: status,
	}, nil
}
