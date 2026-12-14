// Package ext4part plans MBR data-partition creation/expansion and formats
// ext4 partitions over any sector-addressed device, shared across Linux and
// bare-metal TamaGo.
package ext4part

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

const (
	SectorSize         uint64 = 512
	AlignSectors       uint64 = 2048 // 1 MiB alignment
	MinExpandBytes     uint64 = 64 << 20
	MinCreateBytes     uint64 = 64 << 20
	DefaultLabel              = "FESDATA3"
	LinuxPartitionType byte   = 0x83

	mbrSignature  uint16 = 0xAA55
	mbrTableStart        = 446
	maxLBA32      uint64 = 0xFFFFFFFF

	ext4SuperOffsetBytes = 1024
	ext4SuperMagic       = uint16(0xEF53)
	ext4MagicOffset      = 0x38
	ext4LabelOffset      = 0x78
	ext4LabelLength      = 16
)

// SectorDevice is the minimal sector-addressed block storage interface
// shared by Linux file/block devices and TamaGo's block.Device.
type SectorDevice interface {
	SectorCount() uint64
	ReadSectors(lba uint64, dst []byte) error
	WriteSectors(lba uint64, src []byte) error
	Flush() error
}

// Action describes what PlanDataPartition proposes to do on the disk.
type Action string

const (
	ActionNone   Action = "none"
	ActionExpand Action = "expand"
	ActionCreate Action = "create"
)

// Plan describes a safe MBR layout change for the appliance data partition.
type Plan struct {
	Action          Action `json:"action"`
	Reason          string `json:"reason,omitempty"`
	PartitionIndex  int    `json:"partition_index,omitempty"`
	StartLBA        uint64 `json:"start_lba,omitempty"`
	CurrentSectors  uint64 `json:"current_sectors,omitempty"`
	TargetSectors   uint64 `json:"target_sectors,omitempty"`
	DiskSectors     uint64 `json:"disk_sectors"`
	CurrentBytes    uint64 `json:"current_bytes"`
	TargetBytes     uint64 `json:"target_bytes"`
	DiskBytes       uint64 `json:"disk_bytes"`
	ExpandableBytes uint64 `json:"expandable_bytes"`
}

type mbrEntry struct {
	index int
	boot  byte
	typ   byte
	start uint64
	count uint64
}

func alignUp(v, align uint64) uint64 {
	return ((v + align - 1) / align) * align
}

func alignDown(v, align uint64) uint64 {
	return (v / align) * align
}

func parseMBR(mbr []byte, diskSectors uint64) ([]mbrEntry, error) {
	if len(mbr) != int(SectorSize) {
		return nil, errors.New("ext4part: invalid MBR sector length")
	}
	if binary.LittleEndian.Uint16(mbr[510:512]) != mbrSignature {
		return nil, errors.New("ext4part: missing MBR signature")
	}
	var populated []mbrEntry
	for i := 0; i < 4; i++ {
		off := mbrTableStart + i*16
		row := mbr[off : off+16]
		typ := row[4]
		start := uint64(binary.LittleEndian.Uint32(row[8:12]))
		count := uint64(binary.LittleEndian.Uint32(row[12:16]))
		if typ == 0 && start == 0 && count == 0 {
			continue
		}
		if row[0] != 0x00 && row[0] != 0x80 {
			return nil, fmt.Errorf("ext4part: invalid MBR boot flag 0x%02x in partition %d", row[0], i+1)
		}
		if typ == 0 || start == 0 || count == 0 || start > diskSectors || count > diskSectors-start {
			return nil, fmt.Errorf("ext4part: invalid MBR partition %d bounds", i+1)
		}
		for _, prev := range populated {
			if start < prev.start+prev.count && prev.start < start+count {
				return nil, errors.New("ext4part: overlapping MBR partitions")
			}
		}
		populated = append(populated, mbrEntry{
			index: i + 1,
			boot:  row[0],
			typ:   typ,
			start: start,
			count: count,
		})
	}
	return populated, nil
}

func readExt4SuperInfoAt(dev SectorDevice, startLBA, sectorCount uint64) (label string, fsBytes uint64, isExt4 bool, err error) {
	if sectorCount < 4 {
		return "", 0, false, nil
	}
	buf := make([]byte, 2*SectorSize)
	if err := dev.ReadSectors(startLBA+(ext4SuperOffsetBytes/SectorSize), buf); err != nil {
		return "", 0, false, err
	}
	if binary.LittleEndian.Uint16(buf[ext4MagicOffset:ext4MagicOffset+2]) != ext4SuperMagic {
		return "", 0, false, nil
	}
	if shift := binary.LittleEndian.Uint32(buf[0x18:0x1C]); shift <= 6 {
		blockSize := uint64(1024) << shift
		blocks := uint64(binary.LittleEndian.Uint32(buf[0x04:0x08]))
		if incompat := binary.LittleEndian.Uint32(buf[0x60:0x64]); incompat&0x80 != 0 {
			blocks |= uint64(binary.LittleEndian.Uint32(buf[0x150:0x154])) << 32
		}
		if blocks <= math.MaxUint64/blockSize {
			fsBytes = blocks * blockSize
		}
	}
	raw := buf[ext4LabelOffset : ext4LabelOffset+ext4LabelLength]
	if nul := bytes.IndexByte(raw, 0); nul >= 0 {
		raw = raw[:nul]
	}
	return string(raw), fsBytes, true, nil
}

// PlanDataPartition inspects dev's MBR and reports whether label ("FESDATA3"
// when empty) can be expanded in place or created in trailing unallocated space.
func PlanDataPartition(dev SectorDevice, label string) (Plan, error) {
	if dev == nil {
		return Plan{}, errors.New("ext4part: device required")
	}
	if label == "" {
		label = DefaultLabel
	}
	diskSectors := dev.SectorCount()
	if diskSectors < 4 {
		return Plan{}, errors.New("ext4part: device too small")
	}
	mbr := make([]byte, SectorSize)
	if err := dev.ReadSectors(0, mbr); err != nil {
		return Plan{}, fmt.Errorf("ext4part: read MBR: %w", err)
	}
	entries, err := parseMBR(mbr, diskSectors)
	if err != nil {
		return Plan{}, err
	}
	if len(entries) == 0 {
		return Plan{
			Action:      ActionNone,
			Reason:      "no existing partitions on disk",
			DiskSectors: diskSectors,
			DiskBytes:   diskSectors * SectorSize,
		}, nil
	}

	var dataPart *mbrEntry
	var dataFSBytes uint64
	for i := range entries {
		e := &entries[i]
		if e.typ != LinuxPartitionType {
			continue
		}
		foundLabel, fsBytes, isExt4, err := readExt4SuperInfoAt(dev, e.start, e.count)
		if err != nil {
			return Plan{}, fmt.Errorf("ext4part: inspect partition %d: %w", e.index, err)
		}
		if isExt4 && foundLabel == label {
			if dataPart != nil {
				return Plan{}, fmt.Errorf("ext4part: multiple %s partitions on disk", label)
			}
			dataPart = e
			dataFSBytes = fsBytes
		}
	}

	if dataPart != nil {
		curEnd := dataPart.start + dataPart.count
		partBytes := dataPart.count * SectorSize
		currentBytes := partBytes
		if dataFSBytes > 0 && dataFSBytes < currentBytes {
			currentBytes = dataFSBytes
		}
		base := Plan{
			Action:         ActionNone,
			PartitionIndex: dataPart.index,
			StartLBA:       dataPart.start,
			CurrentSectors: dataPart.count,
			TargetSectors:  dataPart.count,
			DiskSectors:    diskSectors,
			CurrentBytes:   currentBytes,
			TargetBytes:    partBytes,
			DiskBytes:      diskSectors * SectorSize,
		}
		followed := false
		for _, other := range entries {
			if other.index != dataPart.index && other.start >= curEnd {
				followed = true
				break
			}
		}
		maxEnd := diskSectors
		if limit := dataPart.start + maxLBA32; limit < maxEnd {
			maxEnd = limit
		}
		alignedEnd := alignDown(maxEnd, AlignSectors)
		if followed || alignedEnd < curEnd {
			alignedEnd = curEnd
		}
		targetSectors := alignedEnd - dataPart.start
		targetBytes := targetSectors * SectorSize
		deltaPartBytes := (targetSectors - dataPart.count) * SectorSize
		var deltaFSBytes uint64
		if dataFSBytes > 0 && targetBytes > dataFSBytes {
			deltaFSBytes = targetBytes - dataFSBytes
		}
		if deltaPartBytes < MinExpandBytes && deltaFSBytes < MinExpandBytes {
			switch {
			case followed:
				base.Reason = "another partition follows data partition"
			case alignedEnd <= curEnd:
				base.Reason = "data partition already fills disk"
			default:
				base.Reason = "unused space below minimum expand threshold"
			}
			return base, nil
		}
		return Plan{
			Action:          ActionExpand,
			PartitionIndex:  dataPart.index,
			StartLBA:        dataPart.start,
			CurrentSectors:  dataPart.count,
			TargetSectors:   targetSectors,
			DiskSectors:     diskSectors,
			CurrentBytes:    currentBytes,
			TargetBytes:     targetBytes,
			DiskBytes:       diskSectors * SectorSize,
			ExpandableBytes: targetBytes - currentBytes,
		}, nil
	}

	// No existing data partition found; find an empty MBR slot (prefer slot 3).
	usedSlot := [5]bool{}
	var maxEnd uint64
	for _, e := range entries {
		usedSlot[e.index] = true
		if end := e.start + e.count; end > maxEnd {
			maxEnd = end
		}
	}
	slot := 0
	if !usedSlot[3] {
		slot = 3
	} else {
		for s := 1; s <= 4; s++ {
			if !usedSlot[s] {
				slot = s
				break
			}
		}
	}
	base := Plan{
		Action:      ActionNone,
		DiskSectors: diskSectors,
		DiskBytes:   diskSectors * SectorSize,
	}
	if slot == 0 {
		base.Reason = "no empty MBR slot"
		return base, nil
	}
	start := alignUp(maxEnd, AlignSectors)
	if start > maxLBA32 || start >= diskSectors {
		base.Reason = "start sector exceeds disk or MBR limit"
		return base, nil
	}
	maxEndLBA := diskSectors
	if limit := start + maxLBA32; limit < maxEndLBA {
		maxEndLBA = limit
	}
	end := alignDown(maxEndLBA, AlignSectors)
	if end <= start || (end-start)*SectorSize < MinCreateBytes {
		base.Reason = "insufficient unused space for data partition"
		return base, nil
	}
	targetSectors := end - start
	return Plan{
		Action:          ActionCreate,
		PartitionIndex:  slot,
		StartLBA:        start,
		CurrentSectors:  0,
		TargetSectors:   targetSectors,
		DiskSectors:     diskSectors,
		CurrentBytes:    0,
		TargetBytes:     targetSectors * SectorSize,
		DiskBytes:       diskSectors * SectorSize,
		ExpandableBytes: targetSectors * SectorSize,
	}, nil
}

func chsBytes(lba uint64) [3]byte {
	const heads = 255
	const sectorsPerTrack = 63
	cyl := lba / (heads * sectorsPerTrack)
	rem := lba % (heads * sectorsPerTrack)
	head := rem / sectorsPerTrack
	sec := (rem % sectorsPerTrack) + 1
	if cyl > 1023 {
		return [3]byte{0xFE, 0xFF, 0xFF}
	}
	return [3]byte{
		byte(head),
		byte(((cyl >> 2) & 0xC0) | sec),
		byte(cyl & 0xFF),
	}
}

// ApplyMBRPlan validates plan against the live MBR on dev, updates only the
// planned 16-byte partition entry, flushes dev, and reads sector 0 back to verify.
func ApplyMBRPlan(dev SectorDevice, plan Plan) error {
	if dev == nil {
		return errors.New("ext4part: device required")
	}
	if plan.Action != ActionExpand && plan.Action != ActionCreate {
		return fmt.Errorf("ext4part: plan action %q is not actionable", plan.Action)
	}
	if plan.PartitionIndex < 1 || plan.PartitionIndex > 4 {
		return fmt.Errorf("ext4part: invalid partition index %d", plan.PartitionIndex)
	}
	if plan.StartLBA == 0 || plan.TargetSectors == 0 || plan.StartLBA > maxLBA32 || plan.TargetSectors > maxLBA32 {
		return errors.New("ext4part: partition bounds exceed MBR 32-bit LBA range")
	}
	diskSectors := dev.SectorCount()
	if plan.StartLBA > diskSectors || plan.TargetSectors > diskSectors-plan.StartLBA {
		return errors.New("ext4part: partition exceeds device capacity")
	}

	mbr := make([]byte, SectorSize)
	if err := dev.ReadSectors(0, mbr); err != nil {
		return fmt.Errorf("ext4part: read MBR: %w", err)
	}
	entries, err := parseMBR(mbr, diskSectors)
	if err != nil {
		return err
	}

	var existing *mbrEntry
	for i := range entries {
		e := &entries[i]
		if e.index == plan.PartitionIndex {
			existing = e
			continue
		}
		if plan.StartLBA < e.start+e.count && e.start < plan.StartLBA+plan.TargetSectors {
			return fmt.Errorf("ext4part: planned partition overlaps partition %d", e.index)
		}
	}

	switch plan.Action {
	case ActionCreate:
		if existing != nil {
			return fmt.Errorf("ext4part: MBR slot %d is no longer empty", plan.PartitionIndex)
		}
	case ActionExpand:
		if existing == nil || existing.typ != LinuxPartitionType ||
			existing.start != plan.StartLBA || existing.count != plan.CurrentSectors ||
			plan.TargetSectors < existing.count {
			return errors.New("ext4part: existing MBR entry changed before expand")
		}
		if plan.TargetSectors == existing.count {
			return nil
		}
	}

	off := mbrTableStart + (plan.PartitionIndex-1)*16
	entry := make([]byte, 16)
	if existing != nil {
		entry[0] = existing.boot
	}
	chsStart := chsBytes(plan.StartLBA)
	chsEnd := chsBytes(plan.StartLBA + plan.TargetSectors - 1)
	copy(entry[1:4], chsStart[:])
	entry[4] = LinuxPartitionType
	copy(entry[5:8], chsEnd[:])
	binary.LittleEndian.PutUint32(entry[8:12], uint32(plan.StartLBA))
	binary.LittleEndian.PutUint32(entry[12:16], uint32(plan.TargetSectors))
	copy(mbr[off:off+16], entry)

	if err := dev.WriteSectors(0, mbr); err != nil {
		return fmt.Errorf("ext4part: write MBR: %w", err)
	}
	if err := dev.Flush(); err != nil {
		return fmt.Errorf("ext4part: flush MBR: %w", err)
	}
	verify := make([]byte, SectorSize)
	if err := dev.ReadSectors(0, verify); err != nil {
		return fmt.Errorf("ext4part: verify MBR readback: %w", err)
	}
	if !bytes.Equal(verify, mbr) {
		return errors.New("ext4part: MBR readback differs after write")
	}
	return nil
}

type sliceDevice struct {
	dev   SectorDevice
	start uint64
	count uint64
}

// SliceDevice returns a bounds-checked SectorDevice covering [startLBA, startLBA+sectorCount).
func SliceDevice(dev SectorDevice, startLBA, sectorCount uint64) SectorDevice {
	return &sliceDevice{dev: dev, start: startLBA, count: sectorCount}
}

func (s *sliceDevice) SectorCount() uint64 { return s.count }

func (s *sliceDevice) check(lba uint64, byteLen int) error {
	if s.dev == nil {
		return errors.New("ext4part: nil underlying device")
	}
	if byteLen < 0 || uint64(byteLen)%SectorSize != 0 {
		return errors.New("ext4part: unaligned sector I/O")
	}
	sectors := uint64(byteLen) / SectorSize
	if lba > s.count || sectors > s.count-lba {
		return errors.New("ext4part: sector access out of partition bounds")
	}
	return nil
}

func (s *sliceDevice) ReadSectors(lba uint64, dst []byte) error {
	if err := s.check(lba, len(dst)); err != nil {
		return err
	}
	if len(dst) == 0 {
		return nil
	}
	return s.dev.ReadSectors(s.start+lba, dst)
}

func (s *sliceDevice) WriteSectors(lba uint64, src []byte) error {
	if err := s.check(lba, len(src)); err != nil {
		return err
	}
	if len(src) == 0 {
		return nil
	}
	return s.dev.WriteSectors(s.start+lba, src)
}

func (s *sliceDevice) Flush() error {
	if s.dev == nil {
		return errors.New("ext4part: nil underlying device")
	}
	return s.dev.Flush()
}
