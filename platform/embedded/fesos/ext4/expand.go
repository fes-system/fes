// SPDX-License-Identifier: GPL-3.0-or-later

package ext4

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/sources/software/ext4part"
)

// ErrNothingToExpand indicates the disk has no usable trailing space to expand
// or create the requested data partition.
var ErrNothingToExpand = errors.New("ext4: data partition already fills disk")

// ExpandPartitionByLabel expands an existing MBR data partition (or creates and
// formats one when absent) to fill the remaining capacity of dev, returning the
// newly mounted writable Volume and the executed MBR plan.
func ExpandPartitionByLabel(dev block.Device, label string) (*Volume, ext4part.Plan, error) {
	if dev == nil {
		return nil, ext4part.Plan{}, errors.New("ext4: block device required")
	}
	if label == "" {
		label = ext4part.DefaultLabel
	}
	plan, err := ext4part.PlanDataPartition(dev, label)
	if err != nil {
		return nil, ext4part.Plan{}, err
	}
	if plan.Action == ext4part.ActionNone {
		return nil, plan, fmt.Errorf("%w: %s", ErrNothingToExpand, plan.Reason)
	}

	if plan.Action == ext4part.ActionCreate {
		return createPartition(dev, plan, label)
	}

	// Validate the existing filesystem read-write before mutating the MBR.
	vol, err := MountPartitionByLabel(dev, label, Options{Writable: true})
	if err != nil {
		return nil, plan, err
	}

	newBlocks := (plan.TargetSectors * ext4part.SectorSize) / uint64(vol.info.BlockSize)
	newBlocks, err = vol.trimmedExpandBlocks(newBlocks)
	if err != nil {
		return nil, plan, err
	}

	if err := ext4part.ApplyMBRPlan(dev, plan); err != nil {
		return nil, plan, err
	}

	pdev := &partitionDevice{
		dev:      dev,
		start:    plan.StartLBA,
		count:    plan.TargetSectors,
		writable: true,
	}
	vol.mu.Lock()
	vol.dev = pdev
	err = vol.expandVolumeLocked(newBlocks)
	vol.mu.Unlock()
	if err != nil {
		return nil, plan, err
	}
	return vol, plan, nil
}

// CreatePartitionByLabel creates and formats a missing MBR data partition to
// fill the remaining capacity of dev and mounts it writable. Unlike
// ExpandPartitionByLabel, it never resizes an existing partition, matching
// Linux first-boot provisioning.
func CreatePartitionByLabel(dev block.Device, label string) (*Volume, ext4part.Plan, error) {
	if dev == nil {
		return nil, ext4part.Plan{}, errors.New("ext4: block device required")
	}
	if label == "" {
		label = ext4part.DefaultLabel
	}
	plan, err := ext4part.PlanDataPartition(dev, label)
	if err != nil {
		return nil, ext4part.Plan{}, err
	}
	switch plan.Action {
	case ext4part.ActionCreate:
		return createPartition(dev, plan, label)
	case ext4part.ActionNone:
		return nil, plan, fmt.Errorf("%w: %s", ErrNothingToExpand, plan.Reason)
	default:
		return nil, plan, fmt.Errorf("%w: data partition already exists", ErrNothingToExpand)
	}
}

func createPartition(dev block.Device, plan ext4part.Plan, label string) (*Volume, ext4part.Plan, error) {
	slice := ext4part.SliceDevice(dev, plan.StartLBA, plan.TargetSectors)
	if err := ext4part.FormatExt4(slice, ext4part.FormatOptions{Label: label}); err != nil {
		return nil, plan, fmt.Errorf("ext4: format new partition: %w", err)
	}
	if err := ext4part.ApplyMBRPlan(dev, plan); err != nil {
		return nil, plan, err
	}
	vol, err := MountPartitionByLabel(dev, label, Options{Writable: true})
	if err != nil {
		return nil, plan, err
	}
	return vol, plan, nil
}

func (v *Volume) trimmedExpandBlocks(newBlocks uint64) (uint64, error) {
	if newBlocks <= v.info.BlockCount {
		return 0, fmt.Errorf("%w: target block count %d <= current %d", ErrNothingToExpand, newBlocks, v.info.BlockCount)
	}
	itableBlocks := (uint64(v.inodesPerGroup)*uint64(v.inodeSize) + uint64(v.info.BlockSize) - 1) / uint64(v.info.BlockSize)
	dpb := uint64(v.descPerBlock())
	maxGroups := uint64(math.MaxUint32) / uint64(v.inodesPerGroup)
	if maxGroups > 1<<31 {
		maxGroups = 1 << 31
	}

	for {
		usable := newBlocks - uint64(v.firstDataBlock)
		gc64 := (usable + uint64(v.blocksPerGroup) - 1) / uint64(v.blocksPerGroup)
		if gc64 > maxGroups {
			newBlocks = uint64(v.firstDataBlock) + maxGroups*uint64(v.blocksPerGroup)
			continue
		}
		last := uint32(gc64 - 1)
		if last < v.groupCount {
			break
		}
		lastFirst := uint64(v.firstDataBlock) + uint64(last)*uint64(v.blocksPerGroup)
		lastLen := newBlocks - lastFirst
		overhead := uint64(2) + itableBlocks
		if v.groupHasSuper(last) {
			overhead++
		}
		useMetaBG := v.info.Incompat&incompatMetaBG != 0
		if !useMetaBG {
			oldGDTBlocks := (uint64(v.groupCount)*uint64(v.descSize) + uint64(v.info.BlockSize) - 1) / uint64(v.info.BlockSize)
			newGDTBlocks := (gc64*uint64(v.descSize) + uint64(v.info.BlockSize) - 1) / uint64(v.info.BlockSize)
			rsvGDT := uint64(binary.LittleEndian.Uint16(v.sb[0xCE:0xD0]))
			if newGDTBlocks > oldGDTBlocks && (v.compat&compatResizeInode == 0 || newGDTBlocks-oldGDTBlocks > rsvGDT) {
				useMetaBG = true
			} else if v.groupHasSuper(last) {
				overhead += newGDTBlocks
				if v.compat&compatResizeInode != 0 && rsvGDT > newGDTBlocks-oldGDTBlocks {
					overhead += rsvGDT - (newGDTBlocks - oldGDTBlocks)
				}
			}
		}
		if useMetaBG {
			pos := uint64(last) % dpb
			if pos == 0 || pos == 1 || pos == dpb-1 {
				overhead++
			}
		}
		if lastLen >= overhead+16 {
			break
		}
		newBlocks = lastFirst
	}

	if newBlocks <= v.info.BlockCount {
		return 0, fmt.Errorf("%w: target capacity leaves no room for filesystem growth", ErrNothingToExpand)
	}
	return newBlocks, nil
}

func (v *Volume) expandVolumeLocked(newBlocks uint64) error {
	oldBlocks := v.info.BlockCount
	oldGroupCount := v.groupCount
	oldInodeCount := v.info.InodeCount

	newGroupCount64 := (newBlocks - uint64(v.firstDataBlock) + uint64(v.blocksPerGroup) - 1) / uint64(v.blocksPerGroup)
	newGroupCount := uint32(newGroupCount64)
	dpb := v.descPerBlock()
	itableBlocks := (uint64(v.inodesPerGroup)*uint64(v.inodeSize) + uint64(v.info.BlockSize) - 1) / uint64(v.info.BlockSize)

	oldGDTBlocks := (uint64(oldGroupCount)*uint64(v.descSize) + uint64(v.info.BlockSize) - 1) / uint64(v.info.BlockSize)
	newGDTBlocks := (newGroupCount64*uint64(v.descSize) + uint64(v.info.BlockSize) - 1) / uint64(v.info.BlockSize)

	rsvGDT := uint64(0)
	if v.compat&compatResizeInode != 0 {
		rsvGDT = uint64(binary.LittleEndian.Uint16(v.sb[0xCE:0xD0]))
	}

	// Determine whether new groups trigger GDT growth via resize_inode or META_BG.
	needLegacyGDTMirror := false
	consumedRsvGDT := uint64(0)
	convertResizeToMetaBG := false

	if v.info.Incompat&incompatMetaBG == 0 && newGDTBlocks > oldGDTBlocks {
		needed := newGDTBlocks - oldGDTBlocks
		if v.compat&compatResizeInode != 0 && needed <= rsvGDT {
			consumedRsvGDT = needed
			needLegacyGDTMirror = true
		} else {
			if v.compat&compatResizeInode != 0 {
				convertResizeToMetaBG = true
			}
			v.info.Incompat |= incompatMetaBG
			v.firstMetaBG = uint32(oldGDTBlocks)
			binary.LittleEndian.PutUint32(v.sb[0x60:0x64], v.info.Incompat)
			binary.LittleEndian.PutUint32(v.sb[0x104:0x108], v.firstMetaBG)
		}
	}

	if convertResizeToMetaBG {
		if err := v.retireResizeInodeLocked(oldGroupCount); err != nil {
			return err
		}
		rsvGDT = 0
	}

	// Capture old last group's extent before bumping v.info.BlockCount.
	oldLastGroup := oldGroupCount - 1
	oldLastFirst, oldLastLen := v.groupBlockRange(oldLastGroup)

	// Update Volume capacity & group counts so groupBlockRange/writeBlock accept new blocks.
	v.info.BlockCount = newBlocks
	v.groupCount = newGroupCount
	v.info.InodeCount = newGroupCount * v.inodesPerGroup

	binary.LittleEndian.PutUint32(v.sb[0x00:0x04], v.info.InodeCount)
	binary.LittleEndian.PutUint32(v.sb[0x04:0x08], uint32(newBlocks))
	if v.info.Incompat&incompat64Bit != 0 {
		binary.LittleEndian.PutUint32(v.sb[0x150:0x154], uint32(newBlocks>>32))
	}

	addedInodes := v.info.InodeCount - oldInodeCount
	v.sbSetFreeInodesLocked(v.sbFreeInodesLocked() + addedInodes)

	// 1. If resize_inode is active, update inode 7 for consumed GDT blocks and/or new backup groups.
	remainingRsv := rsvGDT - consumedRsvGDT
	if v.compat&compatResizeInode != 0 && !convertResizeToMetaBG && rsvGDT > 0 {
		hasNewBackup := false
		for g := oldGroupCount; g < newGroupCount; g++ {
			if v.groupHasSuper(g) {
				hasNewBackup = true
				break
			}
		}
		if consumedRsvGDT > 0 || hasNewBackup {
			if err := v.updateResizeInodeLocked(oldGroupCount, newGroupCount, oldGDTBlocks, newGDTBlocks, remainingRsv); err != nil {
				return err
			}
			binary.LittleEndian.PutUint16(v.sb[0xCE:0xD0], uint16(remainingRsv))
		}
	}

	// 2. Initialize any new groups [oldGroupCount .. newGroupCount-1].
	// First zero any newly exposed meta-BG GDT blocks before writing descriptors.
	if v.info.Incompat&incompatMetaBG != 0 {
		firstMetaGroup := v.firstMetaBG * dpb
		startMBG := firstMetaGroup / dpb
		if oldGroupCount > firstMetaGroup {
			startMBG = (oldGroupCount + dpb - 1) / dpb
		}
		endMBG := (newGroupCount + dpb - 1) / dpb
		zeroBlk := make([]byte, v.info.BlockSize)
		for mbg := startMBG; mbg < endMBG; mbg++ {
			for _, blk := range v.metaBGDescBlocks(mbg) {
				if err := v.writeBlock(blk, zeroBlk); err != nil {
					return err
				}
			}
		}
	}

	var addedFreeBlocks uint64
	for g := oldGroupCount; g < newGroupCount; g++ {
		groupFirst, groupLen := v.groupBlockRange(g)
		overhead := uint64(0)
		if v.isMetaBGGroup(g) {
			if v.groupHasSuper(g) {
				overhead++
			}
			pos := g % dpb
			if pos == 0 || pos == 1 || pos == dpb-1 {
				overhead++
			}
		} else if v.groupHasSuper(g) {
			gdtLen := newGDTBlocks
			if v.info.Incompat&incompatMetaBG != 0 && uint64(v.firstMetaBG) < gdtLen {
				gdtLen = uint64(v.firstMetaBG)
			}
			overhead = 1 + gdtLen + remainingRsv
		}
		blkBmp := groupFirst + overhead
		inoBmp := groupFirst + overhead + 1
		inoTbl := groupFirst + overhead + 2
		used := overhead + 2 + itableBlocks
		if used > groupLen {
			return fmt.Errorf("%w: group %d metadata exceeds group length", ErrCorrupt, g)
		}
		freeBlks := uint32(groupLen - used)
		addedFreeBlocks += uint64(freeBlks)

		desc := make([]byte, v.descSize)
		v.gdSetBlockBitmap(desc, blkBmp)
		v.gdSetInodeBitmap(desc, inoBmp)
		v.gdSetInodeTable(desc, inoTbl)
		v.gdSetFreeBlocks(desc, freeBlks)
		v.gdSetFreeInodes(desc, v.inodesPerGroup)
		v.gdSetUsedDirs(desc, 0)
		flags := bgFlagInodeUninit | bgFlagBlockUninit
		if g == newGroupCount-1 && groupLen < uint64(v.blocksPerGroup) {
			// A partial last group must have an initialized block bitmap with trailing
			// padding bits marked used so e2fsck passes without warnings.
			flags &^= bgFlagBlockUninit
			bmp := make([]byte, v.info.BlockSize)
			for i := range bmp {
				bmp[i] = 0xFF
			}
			for b := used; b < groupLen; b++ {
				clearBitmapBit(bmp, uint32(b))
			}
			v.setBlockBitmapChecksum(desc, bmp)
			if err := v.writeBlock(blkBmp, bmp); err != nil {
				return err
			}
		}
		binary.LittleEndian.PutUint16(desc[0x12:0x14], flags)
		v.gdSetItableUnused(desc, v.inodesPerGroup)
		if err := v.writeGroupDescLocked(g, desc); err != nil {
			return err
		}
	}
	v.sbSetFreeBlocksLocked(v.sbFreeBlocksLocked() + addedFreeBlocks)

	// 3. If the previous last group was partial, extend its block bitmap and free blocks.
	newLastEnd := oldLastFirst + uint64(v.blocksPerGroup)
	if newBlocks < newLastEnd {
		newLastEnd = newBlocks
	}
	newLastLen := newLastEnd - oldLastFirst
	if newLastLen > oldLastLen {
		desc, err := v.readGroupDescLocked(oldLastGroup)
		if err != nil {
			return err
		}
		flags := binary.LittleEndian.Uint16(desc[0x12:0x14])
		delta := uint32(newLastLen - oldLastLen)
		if flags&bgFlagBlockUninit != 0 {
			// Load initializes the bitmap with all newLastLen bits free, then clears UNINIT.
			if _, err := v.loadBlockBitmapLocked(oldLastGroup, desc); err != nil {
				return err
			}
			desc, err = v.readGroupDescLocked(oldLastGroup)
			if err != nil {
				return err
			}
		} else {
			bmp := make([]byte, v.info.BlockSize)
			bmpBlk := v.gdBlockBitmap(desc)
			if err := v.readBlock(bmpBlk, bmp); err != nil {
				return err
			}
			for bit := uint32(oldLastLen); bit < uint32(newLastLen); bit++ {
				clearBitmapBit(bmp, bit)
			}
			v.setBlockBitmapChecksum(desc, bmp)
			if err := v.writeBlock(bmpBlk, bmp); err != nil {
				return err
			}
		}
		v.gdSetFreeBlocks(desc, v.gdFreeBlocks(desc)+delta)
		if err := v.writeGroupDescLocked(oldLastGroup, desc); err != nil {
			return err
		}
		v.sbSetFreeBlocksLocked(v.sbFreeBlocksLocked() + uint64(delta))
	}

	// 4. Mirror legacy GDT blocks to existing & new backup-superblock groups if needed.
	legacyGDTBlocks := newGDTBlocks
	if v.info.Incompat&incompatMetaBG != 0 && uint64(v.firstMetaBG) < legacyGDTBlocks {
		legacyGDTBlocks = uint64(v.firstMetaBG)
	}
	if legacyGDTBlocks > 0 {
		// Copy primary GDT into every new groupHasSuper(g) (or all if needLegacyGDTMirror).
		gdtRaw := make([]byte, legacyGDTBlocks*uint64(v.info.BlockSize))
		if err := v.readDeviceBytes(v.gdtBlock*uint64(v.info.BlockSize), gdtRaw); err != nil {
			return err
		}
		for g := uint32(1); g < newGroupCount; g++ {
			if v.isMetaBGGroup(g) || !v.groupHasSuper(g) {
				continue
			}
			if !needLegacyGDTMirror && g < oldGroupCount {
				continue
			}
			groupFirst, _ := v.groupBlockRange(g)
			for gb := uint64(0); gb < legacyGDTBlocks; gb++ {
				chunk := gdtRaw[gb*uint64(v.info.BlockSize) : (gb+1)*uint64(v.info.BlockSize)]
				if err := v.writeBlock(groupFirst+1+gb, chunk); err != nil {
					return err
				}
			}
		}
	}

	// 5. Write primary superblock and update all sparse backup superblocks.
	_ = oldBlocks
	if err := v.writeSuperblockLocked(); err != nil {
		return err
	}
	if err := v.syncBackupSuperblocksLocked(); err != nil {
		return err
	}
	return v.devFlush()
}

func (v *Volume) syncBackupSuperblocksLocked() error {
	for g := uint32(1); g < v.groupCount; g++ {
		if !v.groupHasSuper(g) {
			continue
		}
		groupFirst, _ := v.groupBlockRange(g)
		sbCopy := append([]byte(nil), v.sb...)
		binary.LittleEndian.PutUint16(sbCopy[0x5A:0x5C], uint16(g))
		if v.csumEnabled {
			binary.LittleEndian.PutUint32(sbCopy[0x3FC:0x400], superblockChecksum(sbCopy))
		}
		off := groupFirst * uint64(v.info.BlockSize)
		if err := v.writeDeviceBytes(off, sbCopy); err != nil {
			return err
		}
	}
	return nil
}

func (v *Volume) gdSetBlockBitmap(desc []byte, blk uint64) {
	binary.LittleEndian.PutUint32(desc[0x00:0x04], uint32(blk))
	if v.info.Incompat&incompat64Bit != 0 && v.descSize >= 64 {
		binary.LittleEndian.PutUint32(desc[0x20:0x24], uint32(blk>>32))
	}
}

func (v *Volume) gdSetInodeBitmap(desc []byte, blk uint64) {
	binary.LittleEndian.PutUint32(desc[0x04:0x08], uint32(blk))
	if v.info.Incompat&incompat64Bit != 0 && v.descSize >= 64 {
		binary.LittleEndian.PutUint32(desc[0x24:0x28], uint32(blk>>32))
	}
}

func (v *Volume) gdSetInodeTable(desc []byte, blk uint64) {
	binary.LittleEndian.PutUint32(desc[0x08:0x0C], uint32(blk))
	if v.info.Incompat&incompat64Bit != 0 && v.descSize >= 64 {
		binary.LittleEndian.PutUint32(desc[0x28:0x2C], uint32(blk>>32))
	}
}

func (v *Volume) readInodeRawLocked(ino uint32) ([]byte, uint64, error) {
	group := (ino - 1) / v.inodesPerGroup
	index := (ino - 1) % v.inodesPerGroup
	desc, err := v.readGroupDescLocked(group)
	if err != nil {
		return nil, 0, err
	}
	itStart := v.gdInodeTable(desc)
	off := itStart*uint64(v.info.BlockSize) + uint64(index)*uint64(v.inodeSize)
	raw := make([]byte, v.inodeSize)
	if err := v.readDeviceBytes(off, raw); err != nil {
		return nil, 0, err
	}
	return raw, off, nil
}

func (v *Volume) writeInodeRawLocked(ino uint32, off uint64, raw []byte) error {
	v.updateInodeChecksum(ino, raw)
	return v.writeDeviceBytes(off, raw)
}

func (v *Volume) updateResizeInodeLocked(oldGroupCount, newGroupCount uint32, oldGDTBlocks, newGDTBlocks, remainingRsv uint64) error {
	const resizeIno = uint32(7)
	raw, inoOff, err := v.readInodeRawLocked(resizeIno)
	if err != nil {
		return err
	}
	dindBlk := uint64(binary.LittleEndian.Uint32(raw[0x28+13*4 : 0x28+14*4]))
	if dindBlk == 0 || dindBlk >= v.info.BlockCount {
		return fmt.Errorf("%w: invalid resize inode dind block %d", ErrCorrupt, dindBlk)
	}
	dind := make([]byte, v.info.BlockSize)
	if err := v.readBlock(dindBlk, dind); err != nil {
		return err
	}

	// Clear consumed entries from dind.
	for idx := oldGDTBlocks; idx < newGDTBlocks; idx++ {
		if idx*4+4 <= uint64(len(dind)) {
			binary.LittleEndian.PutUint32(dind[idx*4:idx*4+4], 0)
		}
	}
	if err := v.writeBlock(dindBlk, dind); err != nil {
		return err
	}

	// Find all backup superblock groups for old and new counts.
	var newBackupGroups []uint32
	for g := oldGroupCount; g < newGroupCount; g++ {
		if v.groupHasSuper(g) {
			newBackupGroups = append(newBackupGroups, g)
		}
	}
	existingBackups := 0
	for g := uint32(1); g < oldGroupCount; g++ {
		if v.groupHasSuper(g) {
			existingBackups++
		}
	}
	totalBackupGroups := existingBackups + len(newBackupGroups)

	// Append new backup-superblock group reserved GDT blocks to each remaining IND block.
	if len(newBackupGroups) > 0 && remainingRsv > 0 {
		ind := make([]byte, v.info.BlockSize)
		for k := uint64(0); k < remainingRsv; k++ {
			idx := newGDTBlocks + k
			if idx*4+4 > uint64(len(dind)) {
				break
			}
			indBlk := uint64(binary.LittleEndian.Uint32(dind[idx*4 : idx*4+4]))
			if indBlk == 0 || indBlk >= v.info.BlockCount {
				return fmt.Errorf("%w: invalid resize inode ind block %d", ErrCorrupt, indBlk)
			}
			if err := v.readBlock(indBlk, ind); err != nil {
				return err
			}
			for j, g := range newBackupGroups {
				slot := existingBackups + j
				if slot*4+4 > len(ind) {
					return fmt.Errorf("%w: resize inode ind block overflow", ErrCorrupt)
				}
				groupFirst := uint64(v.firstDataBlock) + uint64(g)*uint64(v.blocksPerGroup)
				rsvBlk := groupFirst + 1 + idx
				binary.LittleEndian.PutUint32(ind[slot*4:slot*4+4], uint32(rsvBlk))
			}
			if err := v.writeBlock(indBlk, ind); err != nil {
				return err
			}
		}
	}

	// i_blocks counts 512-byte sectors: 1 (dind) + remainingRsv * (1 in group 0 + totalBackupGroups).
	totalBlks := 1 + remainingRsv*(1+uint64(totalBackupGroups))
	sectors := totalBlks * v.sectorsPerBlk
	binary.LittleEndian.PutUint32(raw[0x1C:0x20], uint32(sectors))
	if v.info.RoCompat&roCompatHugeFile != 0 {
		binary.LittleEndian.PutUint16(raw[0x74:0x76], uint16(sectors>>32))
	}
	return v.writeInodeRawLocked(resizeIno, inoOff, raw)
}

func (v *Volume) retireResizeInodeLocked(oldGroupCount uint32) error {
	const resizeIno = uint32(7)
	raw, inoOff, err := v.readInodeRawLocked(resizeIno)
	if err != nil {
		return err
	}
	dindBlk := uint64(binary.LittleEndian.Uint32(raw[0x28+13*4 : 0x28+14*4]))
	var toFree []uint64
	if dindBlk != 0 && dindBlk < v.info.BlockCount {
		toFree = append(toFree, dindBlk)
		dind := make([]byte, v.info.BlockSize)
		if err := v.readBlock(dindBlk, dind); err != nil {
			return err
		}
		ind := make([]byte, v.info.BlockSize)
		addrPerBlk := int(v.info.BlockSize) / 4
		for i := 0; i < addrPerBlk; i++ {
			indBlk := uint64(binary.LittleEndian.Uint32(dind[i*4 : i*4+4]))
			if indBlk == 0 || indBlk >= v.info.BlockCount {
				continue
			}
			toFree = append(toFree, indBlk)
			if err := v.readBlock(indBlk, ind); err != nil {
				return err
			}
			for j := 0; j < addrPerBlk; j++ {
				b := uint64(binary.LittleEndian.Uint32(ind[j*4 : j*4+4]))
				if b != 0 && b < v.info.BlockCount {
					toFree = append(toFree, b)
				}
			}
		}
	}

	// Clear reserved GDT count & feature BEFORE freeing blocks so loadBlockBitmapLocked
	// doesn't re-mark retired reserved GDT blocks as used.
	v.compat &^= compatResizeInode
	binary.LittleEndian.PutUint32(v.sb[0x5C:0x60], v.compat)
	binary.LittleEndian.PutUint16(v.sb[0xCE:0xD0], 0)
	_ = oldGroupCount

	if len(toFree) > 0 {
		if err := v.freeBlocksLocked(toFree); err != nil {
			return err
		}
	}

	// Clear inode 7 payload.
	for i := range raw {
		raw[i] = 0
	}
	return v.writeInodeRawLocked(resizeIno, inoOff, raw)
}
