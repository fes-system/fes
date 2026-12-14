// SPDX-License-Identifier: GPL-3.0-or-later

package ext4

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
)

const (
	mbrLinuxType  = byte(0x83)
	mbrSignature  = uint16(0xAA55)
	mbrTableStart = 446
)

// Partition describes a discovered Linux ext4 primary MBR partition.
type Partition struct {
	Index       int
	Type        byte
	StartLBA    uint64
	SectorCount uint64
	Info        Info
}

type partitionDevice struct {
	dev      block.Device
	start    uint64
	count    uint64
	writable bool
}

func (p *partitionDevice) SectorCount() uint64 { return p.count }

func (p *partitionDevice) ReadSectors(lba uint64, dst []byte) error {
	if err := block.CheckRange(p.count, lba, len(dst)); err != nil {
		return err
	}
	if len(dst) == 0 {
		return nil
	}
	return p.dev.ReadSectors(p.start+lba, dst)
}

func (p *partitionDevice) WriteSectors(lba uint64, src []byte) error {
	if !p.writable {
		return block.ErrReadOnly
	}
	if err := block.CheckRange(p.count, lba, len(src)); err != nil {
		return err
	}
	if len(src) == 0 {
		return nil
	}
	return p.dev.WriteSectors(p.start+lba, src)
}

func (p *partitionDevice) Flush() error {
	if !p.writable {
		return nil
	}
	return p.dev.Flush()
}

// FindPartitionByLabel scans a valid MBR partition table on dev for a Linux (0x83)
// ext4 partition whose volume label matches label.
func FindPartitionByLabel(dev block.Device, label string, opts Options) (Partition, error) {
	opts.Writable = false
	part, _, err := findPartitionAndMount(dev, label, opts)
	return part, err
}

// MountPartitionByLabel finds a Linux (0x83) ext4 partition with volume label
// matching label in dev's MBR and mounts it (read-only unless opts.Writable is set).
func MountPartitionByLabel(dev block.Device, label string, opts Options) (*Volume, error) {
	_, vol, err := findPartitionAndMount(dev, label, opts)
	return vol, err
}

func findPartitionAndMount(dev block.Device, label string, opts Options) (Partition, *Volume, error) {
	if dev == nil || dev.SectorCount() < 4 || label == "" {
		return Partition{}, nil, ErrPartitionNotFound
	}
	mbr := make([]byte, block.SectorSize)
	if err := dev.ReadSectors(0, mbr); err != nil {
		return Partition{}, nil, err
	}
	if binary.LittleEndian.Uint16(mbr[510:512]) != mbrSignature {
		return Partition{}, nil, fmt.Errorf("%w: invalid MBR signature", ErrCorrupt)
	}

	type rawPart struct {
		index int
		typ   byte
		start uint64
		count uint64
	}
	var all []rawPart
	sectors := dev.SectorCount()
	for i := 0; i < 4; i++ {
		off := mbrTableStart + i*16
		typ := mbr[off+4]
		start := uint64(binary.LittleEndian.Uint32(mbr[off+8 : off+12]))
		count := uint64(binary.LittleEndian.Uint32(mbr[off+12 : off+16]))
		if typ == 0 && start == 0 && count == 0 {
			continue
		}
		if typ == 0 || start == 0 || count == 0 || start > sectors || count > sectors-start {
			return Partition{}, nil, fmt.Errorf("%w: invalid MBR partition %d", ErrCorrupt, i+1)
		}
		for _, prev := range all {
			if start < prev.start+prev.count && prev.start < start+count {
				return Partition{}, nil, fmt.Errorf("%w: overlapping MBR partitions", ErrCorrupt)
			}
		}
		all = append(all, rawPart{index: i + 1, typ: typ, start: start, count: count})
	}

	for _, part := range all {
		if part.typ != mbrLinuxType || part.count < 4 {
			continue
		}
		pdev := &partitionDevice{dev: dev, start: part.start, count: part.count, writable: opts.Writable}
		vol, err := mountAt(pdev, part.start, opts)
		if err != nil {
			if errors.Is(err, ErrNeedsRecovery) || errors.Is(err, ErrUnsupportedFeature) || errors.Is(err, ErrCorrupt) {
				// Keep peeking superblock label so caller gets the specific error only when
				// this partition actually carries the target label.
				if matchesLabel(pdev, label) {
					return Partition{}, nil, err
				}
			}
			continue
		}
		if vol.info.Label == label {
			return Partition{
				Index:       part.index,
				Type:        part.typ,
				StartLBA:    part.start,
				SectorCount: part.count,
				Info:        vol.info,
			}, vol, nil
		}
	}
	return Partition{}, nil, ErrPartitionNotFound
}

func matchesLabel(dev block.Device, label string) bool {
	sb := make([]byte, superblockSize)
	if err := dev.ReadSectors(superblockOffset/block.SectorSize, sb); err != nil {
		return false
	}
	if binary.LittleEndian.Uint16(sb[0x38:0x3A]) != ext4SuperMagic {
		return false
	}
	raw := sb[0x78:0x88]
	if nul := bytes.IndexByte(raw, 0); nul >= 0 {
		raw = raw[:nul]
	}
	return string(raw) == label
}
