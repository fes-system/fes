// SPDX-License-Identifier: GPL-3.0-or-later

package ext4

import (
	"encoding/binary"
	"fmt"
	"sort"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
)

const (
	bgFlagInodeUninit = uint16(0x0001)
	bgFlagBlockUninit = uint16(0x0002)
	bgFlagInodeZeroed = uint16(0x0004)
)

func (v *Volume) writeDeviceBytes(byteOffset uint64, src []byte) error {
	if !v.writable {
		return block.ErrReadOnly
	}
	if len(src) == 0 {
		return nil
	}
	startSector := byteOffset / block.SectorSize
	sectorOffset := int(byteOffset % block.SectorSize)
	totalSpan := sectorOffset + len(src)
	totalSectors := (totalSpan + block.SectorSize - 1) / block.SectorSize

	if sectorOffset == 0 && len(src)%block.SectorSize == 0 && totalSectors <= maxTransferSectors {
		v.devMu.Lock()
		err := v.dev.WriteSectors(startSector, src)
		v.devMu.Unlock()
		return err
	}

	tmp := make([]byte, min(totalSectors, maxTransferSectors)*block.SectorSize)
	written := 0
	curSector := startSector
	curOff := sectorOffset
	remaining := len(src)

	for remaining > 0 {
		chunkSectors := (curOff + remaining + block.SectorSize - 1) / block.SectorSize
		if chunkSectors > maxTransferSectors {
			chunkSectors = maxTransferSectors
		}
		buf := tmp[:chunkSectors*block.SectorSize]
		avail := len(buf) - curOff
		if avail > remaining {
			avail = remaining
		}
		needRMW := curOff != 0 || avail < len(buf)
		if needRMW {
			v.devMu.Lock()
			err := v.dev.ReadSectors(curSector, buf)
			v.devMu.Unlock()
			if err != nil {
				return err
			}
		}
		copy(buf[curOff:curOff+avail], src[written:written+avail])
		v.devMu.Lock()
		err := v.dev.WriteSectors(curSector, buf)
		v.devMu.Unlock()
		if err != nil {
			return err
		}
		written += avail
		remaining -= avail
		curSector += uint64(chunkSectors)
		curOff = 0
	}
	return nil
}

func (v *Volume) writeBlock(blk uint64, src []byte) error {
	if blk >= v.info.BlockCount {
		return fmt.Errorf("%w: block %d out of range [0, %d)", ErrCorrupt, blk, v.info.BlockCount)
	}
	if uint32(len(src)) != v.info.BlockSize {
		return fmt.Errorf("%w: bad block write buffer size", ErrCorrupt)
	}
	return v.writeDeviceBytes(blk*uint64(v.info.BlockSize), src)
}

func (v *Volume) descPerBlock() uint32 {
	return v.info.BlockSize / v.descSize
}

func (v *Volume) isMetaBGGroup(group uint32) bool {
	if v.info.Incompat&incompatMetaBG == 0 {
		return false
	}
	return group >= v.firstMetaBG*v.descPerBlock()
}

func (v *Volume) metaBGDescBlocks(metaBG uint32) []uint64 {
	dpb := v.descPerBlock()
	firstGroup := metaBG * dpb
	candidates := []uint32{firstGroup, firstGroup + 1, firstGroup + dpb - 1}
	blocks := make([]uint64, 0, 3)
	seen := make(map[uint32]struct{}, 3)
	for _, g := range candidates {
		if g >= v.groupCount {
			continue
		}
		if _, dup := seen[g]; dup {
			continue
		}
		seen[g] = struct{}{}
		blk := uint64(v.firstDataBlock) + uint64(g)*uint64(v.blocksPerGroup)
		if v.groupHasSuper(g) {
			blk++
		}
		blocks = append(blocks, blk)
	}
	return blocks
}

func (v *Volume) groupDescOffset(group uint32) uint64 {
	if v.isMetaBGGroup(group) {
		dpb := v.descPerBlock()
		metaBG := group / dpb
		blocks := v.metaBGDescBlocks(metaBG)
		if len(blocks) > 0 {
			return blocks[0]*uint64(v.info.BlockSize) + uint64(group%dpb)*uint64(v.descSize)
		}
	}
	return v.gdtBlock*uint64(v.info.BlockSize) + uint64(group)*uint64(v.descSize)
}

func (v *Volume) readGroupDescLocked(group uint32) ([]byte, error) {
	if group >= v.groupCount {
		return nil, fmt.Errorf("%w: group %d out of range", ErrCorrupt, group)
	}
	desc := make([]byte, v.descSize)
	off := v.groupDescOffset(group)
	if err := v.readDeviceBytes(off, desc); err != nil {
		return nil, err
	}
	return desc, nil
}

func (v *Volume) writeGroupDescLocked(group uint32, desc []byte) error {
	if group >= v.groupCount || uint32(len(desc)) != v.descSize {
		return fmt.Errorf("%w: invalid group descriptor write", ErrCorrupt)
	}
	v.updateGroupDescChecksums(group, desc)
	if v.isMetaBGGroup(group) {
		dpb := v.descPerBlock()
		metaBG := group / dpb
		slotOff := uint64(group%dpb) * uint64(v.descSize)
		for _, blk := range v.metaBGDescBlocks(metaBG) {
			if err := v.writeDeviceBytes(blk*uint64(v.info.BlockSize)+slotOff, desc); err != nil {
				return err
			}
		}
		return nil
	}
	off := v.gdtBlock*uint64(v.info.BlockSize) + uint64(group)*uint64(v.descSize)
	return v.writeDeviceBytes(off, desc)
}

func (v *Volume) gdBlockBitmap(desc []byte) uint64 {
	blk := uint64(binary.LittleEndian.Uint32(desc[0x00:0x04]))
	if v.info.Incompat&incompat64Bit != 0 && v.descSize >= 64 {
		blk |= uint64(binary.LittleEndian.Uint32(desc[0x20:0x24])) << 32
	}
	return blk
}

func (v *Volume) gdInodeBitmap(desc []byte) uint64 {
	blk := uint64(binary.LittleEndian.Uint32(desc[0x04:0x08]))
	if v.info.Incompat&incompat64Bit != 0 && v.descSize >= 64 {
		blk |= uint64(binary.LittleEndian.Uint32(desc[0x24:0x28])) << 32
	}
	return blk
}

func (v *Volume) gdInodeTable(desc []byte) uint64 {
	blk := uint64(binary.LittleEndian.Uint32(desc[0x08:0x0C]))
	if v.info.Incompat&incompat64Bit != 0 && v.descSize >= 64 {
		blk |= uint64(binary.LittleEndian.Uint32(desc[0x28:0x2C])) << 32
	}
	return blk
}

func (v *Volume) gdFreeBlocks(desc []byte) uint32 {
	cnt := uint32(binary.LittleEndian.Uint16(desc[0x0C:0x0E]))
	if v.info.Incompat&incompat64Bit != 0 && v.descSize >= 64 {
		cnt |= uint32(binary.LittleEndian.Uint16(desc[0x2C:0x2E])) << 16
	}
	return cnt
}

func (v *Volume) gdSetFreeBlocks(desc []byte, cnt uint32) {
	binary.LittleEndian.PutUint16(desc[0x0C:0x0E], uint16(cnt))
	if v.info.Incompat&incompat64Bit != 0 && v.descSize >= 64 {
		binary.LittleEndian.PutUint16(desc[0x2C:0x2E], uint16(cnt>>16))
	}
}

func (v *Volume) gdFreeInodes(desc []byte) uint32 {
	cnt := uint32(binary.LittleEndian.Uint16(desc[0x0E:0x10]))
	if v.info.Incompat&incompat64Bit != 0 && v.descSize >= 64 {
		cnt |= uint32(binary.LittleEndian.Uint16(desc[0x2E:0x30])) << 16
	}
	return cnt
}

func (v *Volume) gdSetFreeInodes(desc []byte, cnt uint32) {
	binary.LittleEndian.PutUint16(desc[0x0E:0x10], uint16(cnt))
	if v.info.Incompat&incompat64Bit != 0 && v.descSize >= 64 {
		binary.LittleEndian.PutUint16(desc[0x2E:0x30], uint16(cnt>>16))
	}
}

func (v *Volume) gdUsedDirs(desc []byte) uint32 {
	cnt := uint32(binary.LittleEndian.Uint16(desc[0x10:0x12]))
	if v.info.Incompat&incompat64Bit != 0 && v.descSize >= 64 {
		cnt |= uint32(binary.LittleEndian.Uint16(desc[0x30:0x32])) << 16
	}
	return cnt
}

func (v *Volume) gdSetUsedDirs(desc []byte, cnt uint32) {
	binary.LittleEndian.PutUint16(desc[0x10:0x12], uint16(cnt))
	if v.info.Incompat&incompat64Bit != 0 && v.descSize >= 64 {
		binary.LittleEndian.PutUint16(desc[0x30:0x32], uint16(cnt>>16))
	}
}

func (v *Volume) gdSetItableUnused(desc []byte, cnt uint32) {
	binary.LittleEndian.PutUint16(desc[0x1C:0x1E], uint16(cnt))
	if v.info.Incompat&incompat64Bit != 0 && v.descSize >= 64 {
		binary.LittleEndian.PutUint16(desc[0x3C:0x3E], uint16(cnt>>16))
	}
}

func (v *Volume) sbFreeBlocksLocked() uint64 {
	cnt := uint64(binary.LittleEndian.Uint32(v.sb[0x0C:0x10]))
	if v.info.Incompat&incompat64Bit != 0 {
		cnt |= uint64(binary.LittleEndian.Uint32(v.sb[0x158:0x15C])) << 32
	}
	return cnt
}

func (v *Volume) sbSetFreeBlocksLocked(cnt uint64) {
	binary.LittleEndian.PutUint32(v.sb[0x0C:0x10], uint32(cnt))
	if v.info.Incompat&incompat64Bit != 0 {
		binary.LittleEndian.PutUint32(v.sb[0x158:0x15C], uint32(cnt>>32))
	}
}

func (v *Volume) sbFreeInodesLocked() uint32 {
	return binary.LittleEndian.Uint32(v.sb[0x10:0x14])
}

func (v *Volume) sbSetFreeInodesLocked(cnt uint32) {
	binary.LittleEndian.PutUint32(v.sb[0x10:0x14], cnt)
}

func (v *Volume) writeSuperblockLocked() error {
	if !v.writable {
		return block.ErrReadOnly
	}
	now := v.currentTimeLocked()
	if !now.IsZero() {
		sec := now.Unix()
		if sec >= 0 {
			binary.LittleEndian.PutUint32(v.sb[0x30:0x34], uint32(sec))
			if v.revLevel >= 1 {
				v.sb[0x188] = byte(uint64(sec) >> 32)
			}
		}
	}
	if v.csumEnabled {
		binary.LittleEndian.PutUint32(v.sb[0x3FC:0x400], superblockChecksum(v.sb))
	}
	return v.writeDeviceBytes(superblockOffset, v.sb)
}

func (v *Volume) groupBlockRange(group uint32) (firstBlk, count uint64) {
	firstBlk = uint64(v.firstDataBlock) + uint64(group)*uint64(v.blocksPerGroup)
	rem := v.info.BlockCount - firstBlk
	count = uint64(v.blocksPerGroup)
	if rem < count {
		count = rem
	}
	return firstBlk, count
}

func isPowerOf(n, base uint32) bool {
	if n == 0 {
		return false
	}
	for n%base == 0 {
		n /= base
	}
	return n == 1
}

func (v *Volume) groupHasSuper(group uint32) bool {
	if group == 0 {
		return true
	}
	if v.compat&compatSparseSuper2 != 0 {
		b0 := binary.LittleEndian.Uint32(v.sb[0x1A0:0x1A4])
		b1 := binary.LittleEndian.Uint32(v.sb[0x1A4:0x1A8])
		return group == b0 || group == b1
	}
	if v.info.RoCompat&roCompatSparseSuper != 0 {
		return group == 1 || isPowerOf(group, 3) || isPowerOf(group, 5) || isPowerOf(group, 7)
	}
	return true
}

func setBitmapBit(bmp []byte, bit uint32) {
	bmp[bit/8] |= 1 << (bit % 8)
}

func clearBitmapBit(bmp []byte, bit uint32) {
	bmp[bit/8] &^= 1 << (bit % 8)
}

func testBitmapBit(bmp []byte, bit uint32) bool {
	return bmp[bit/8]&(1<<(bit%8)) != 0
}

func (v *Volume) loadBlockBitmapLocked(group uint32, desc []byte) ([]byte, error) {
	bmpBlk := v.gdBlockBitmap(desc)
	if bmpBlk >= v.info.BlockCount {
		return nil, fmt.Errorf("%w: group %d block bitmap %d out of range", ErrCorrupt, group, bmpBlk)
	}
	flags := binary.LittleEndian.Uint16(desc[0x12:0x14])
	if flags&bgFlagBlockUninit == 0 {
		bmp := make([]byte, v.info.BlockSize)
		if err := v.readBlock(bmpBlk, bmp); err != nil {
			return nil, err
		}
		return bmp, nil
	}

	// Initialize an uninitialized block bitmap in memory before clearing UNINIT.
	bmp := make([]byte, v.info.BlockSize)
	for i := range bmp {
		bmp[i] = 0xFF
	}
	groupFirst, groupCount := v.groupBlockRange(group)
	for bit := uint32(0); uint64(bit) < groupCount; bit++ {
		clearBitmapBit(bmp, bit)
	}
	markIfInGroup := func(blk uint64) {
		if blk >= groupFirst && blk < groupFirst+groupCount {
			setBitmapBit(bmp, uint32(blk-groupFirst))
		}
	}
	if v.isMetaBGGroup(group) {
		if v.groupHasSuper(group) {
			markIfInGroup(groupFirst)
		}
		dpb := v.descPerBlock()
		if pos := group % dpb; pos == 0 || pos == 1 || pos == dpb-1 {
			gdtOff := uint64(0)
			if v.groupHasSuper(group) {
				gdtOff = 1
			}
			markIfInGroup(groupFirst + gdtOff)
		}
	} else if v.groupHasSuper(group) {
		gdtBlocks := (uint64(v.groupCount)*uint64(v.descSize) + uint64(v.info.BlockSize) - 1) / uint64(v.info.BlockSize)
		if v.info.Incompat&incompatMetaBG != 0 && uint64(v.firstMetaBG) < gdtBlocks {
			gdtBlocks = uint64(v.firstMetaBG)
		}
		rsvGDT := uint64(binary.LittleEndian.Uint16(v.sb[0xCE:0xD0]))
		metaLen := 1 + gdtBlocks + rsvGDT
		for off := uint64(0); off < metaLen; off++ {
			markIfInGroup(groupFirst + off)
		}
	}
	inodeTblBlocks := (uint64(v.inodesPerGroup)*uint64(v.inodeSize) + uint64(v.info.BlockSize) - 1) / uint64(v.info.BlockSize)
	for g := uint32(0); g < v.groupCount; g++ {
		gDesc := desc
		if g != group {
			var err error
			gDesc, err = v.readGroupDescLocked(g)
			if err != nil {
				return nil, err
			}
		}
		markIfInGroup(v.gdBlockBitmap(gDesc))
		markIfInGroup(v.gdInodeBitmap(gDesc))
		itStart := v.gdInodeTable(gDesc)
		for off := uint64(0); off < inodeTblBlocks; off++ {
			markIfInGroup(itStart + off)
		}
	}

	flags &^= bgFlagBlockUninit
	binary.LittleEndian.PutUint16(desc[0x12:0x14], flags)
	v.setBlockBitmapChecksum(desc, bmp)
	if err := v.writeBlock(bmpBlk, bmp); err != nil {
		return nil, err
	}
	if err := v.writeGroupDescLocked(group, desc); err != nil {
		return nil, err
	}
	return bmp, nil
}

func (v *Volume) loadInodeBitmapLocked(group uint32, desc []byte) ([]byte, error) {
	bmpBlk := v.gdInodeBitmap(desc)
	if bmpBlk >= v.info.BlockCount {
		return nil, fmt.Errorf("%w: group %d inode bitmap %d out of range", ErrCorrupt, group, bmpBlk)
	}
	flags := binary.LittleEndian.Uint16(desc[0x12:0x14])
	if flags&bgFlagInodeUninit == 0 {
		bmp := make([]byte, v.info.BlockSize)
		if err := v.readBlock(bmpBlk, bmp); err != nil {
			return nil, err
		}
		return bmp, nil
	}

	if flags&bgFlagInodeZeroed == 0 {
		itStart := v.gdInodeTable(desc)
		itBlocks := (uint64(v.inodesPerGroup)*uint64(v.inodeSize) + uint64(v.info.BlockSize) - 1) / uint64(v.info.BlockSize)
		if itStart+itBlocks > v.info.BlockCount {
			return nil, fmt.Errorf("%w: group %d inode table out of range", ErrCorrupt, group)
		}
		zeroBlk := make([]byte, v.info.BlockSize)
		for off := uint64(0); off < itBlocks; off++ {
			if err := v.writeBlock(itStart+off, zeroBlk); err != nil {
				return nil, err
			}
		}
		flags |= bgFlagInodeZeroed
	}

	bmp := make([]byte, v.info.BlockSize)
	for i := range bmp {
		bmp[i] = 0xFF
	}
	for bit := uint32(0); bit < v.inodesPerGroup; bit++ {
		clearBitmapBit(bmp, bit)
	}
	flags &^= bgFlagInodeUninit
	binary.LittleEndian.PutUint16(desc[0x12:0x14], flags)
	v.gdSetItableUnused(desc, v.inodesPerGroup)
	v.setInodeBitmapChecksum(desc, bmp)
	if err := v.writeBlock(bmpBlk, bmp); err != nil {
		return nil, err
	}
	if err := v.writeGroupDescLocked(group, desc); err != nil {
		return nil, err
	}
	return bmp, nil
}

func (v *Volume) allocBlocksLocked(count uint64) ([]uint64, error) {
	if !v.writable {
		return nil, block.ErrReadOnly
	}
	if count == 0 {
		return nil, nil
	}
	if count > v.sbFreeBlocksLocked() {
		return nil, ErrNoSpace
	}

	allocated := make([]uint64, 0, count)
	for g := uint32(0); g < v.groupCount && uint64(len(allocated)) < count; g++ {
		desc, err := v.readGroupDescLocked(g)
		if err != nil {
			_ = v.freeBlocksLocked(allocated)
			return nil, err
		}
		groupFree := v.gdFreeBlocks(desc)
		if groupFree == 0 {
			continue
		}
		bmp, err := v.loadBlockBitmapLocked(g, desc)
		if err != nil {
			_ = v.freeBlocksLocked(allocated)
			return nil, err
		}
		groupFirst, groupCount := v.groupBlockRange(g)
		taken := uint32(0)
		for bit := uint32(0); uint64(bit) < groupCount && uint64(len(allocated)) < count; bit++ {
			if !testBitmapBit(bmp, bit) {
				setBitmapBit(bmp, bit)
				allocated = append(allocated, groupFirst+uint64(bit))
				taken++
			}
		}
		if taken > 0 {
			if taken > groupFree {
				groupFree = 0
			} else {
				groupFree -= taken
			}
			v.gdSetFreeBlocks(desc, groupFree)
			v.setBlockBitmapChecksum(desc, bmp)
			if err := v.writeBlock(v.gdBlockBitmap(desc), bmp); err != nil {
				_ = v.freeBlocksLocked(allocated)
				return nil, err
			}
			if err := v.writeGroupDescLocked(g, desc); err != nil {
				_ = v.freeBlocksLocked(allocated)
				return nil, err
			}
			curSBFree := v.sbFreeBlocksLocked()
			if uint64(taken) <= curSBFree {
				v.sbSetFreeBlocksLocked(curSBFree - uint64(taken))
			} else {
				v.sbSetFreeBlocksLocked(0)
			}
		}
	}

	if uint64(len(allocated)) < count {
		_ = v.freeBlocksLocked(allocated)
		return nil, ErrNoSpace
	}
	return allocated, nil
}

func (v *Volume) freeBlocksLocked(blocks []uint64) error {
	if !v.writable {
		return block.ErrReadOnly
	}
	if len(blocks) == 0 {
		return nil
	}
	sorted := append([]uint64(nil), blocks...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })

	var curGroup uint32 = ^uint32(0)
	var desc, bmp []byte
	dirty := false
	freedInGroup := uint32(0)

	flushGroup := func() error {
		if !dirty || curGroup == ^uint32(0) {
			return nil
		}
		v.gdSetFreeBlocks(desc, v.gdFreeBlocks(desc)+freedInGroup)
		v.setBlockBitmapChecksum(desc, bmp)
		if err := v.writeBlock(v.gdBlockBitmap(desc), bmp); err != nil {
			return err
		}
		if err := v.writeGroupDescLocked(curGroup, desc); err != nil {
			return err
		}
		v.sbSetFreeBlocksLocked(v.sbFreeBlocksLocked() + uint64(freedInGroup))
		dirty = false
		freedInGroup = 0
		return nil
	}

	for _, blk := range sorted {
		if blk < uint64(v.firstDataBlock) || blk >= v.info.BlockCount {
			return fmt.Errorf("%w: free block %d out of range", ErrCorrupt, blk)
		}
		rel := blk - uint64(v.firstDataBlock)
		g := uint32(rel / uint64(v.blocksPerGroup))
		bit := uint32(rel % uint64(v.blocksPerGroup))
		if g != curGroup {
			if err := flushGroup(); err != nil {
				return err
			}
			var err error
			desc, err = v.readGroupDescLocked(g)
			if err != nil {
				return err
			}
			bmp, err = v.loadBlockBitmapLocked(g, desc)
			if err != nil {
				return err
			}
			curGroup = g
		}
		if testBitmapBit(bmp, bit) {
			clearBitmapBit(bmp, bit)
			freedInGroup++
			dirty = true
		}
	}
	return flushGroup()
}

func computeItableUnused(bmp []byte, inodesPerGroup uint32) uint32 {
	for i := int(inodesPerGroup) - 1; i >= 0; i-- {
		if testBitmapBit(bmp, uint32(i)) {
			return inodesPerGroup - uint32(i+1)
		}
	}
	return inodesPerGroup
}

func (v *Volume) allocInodeLocked(isDir bool) (uint32, error) {
	if !v.writable {
		return 0, block.ErrReadOnly
	}
	if v.sbFreeInodesLocked() == 0 {
		return 0, ErrNoSpace
	}
	for g := uint32(0); g < v.groupCount; g++ {
		desc, err := v.readGroupDescLocked(g)
		if err != nil {
			return 0, err
		}
		freeInodes := v.gdFreeInodes(desc)
		if freeInodes == 0 {
			continue
		}
		bmp, err := v.loadInodeBitmapLocked(g, desc)
		if err != nil {
			return 0, err
		}
		startBit := uint32(0)
		if g == 0 && v.sFirstIno > 1 {
			startBit = v.sFirstIno - 1
		}
		for bit := startBit; bit < v.inodesPerGroup; bit++ {
			if testBitmapBit(bmp, bit) {
				continue
			}
			setBitmapBit(bmp, bit)
			v.gdSetFreeInodes(desc, freeInodes-1)
			if isDir {
				v.gdSetUsedDirs(desc, v.gdUsedDirs(desc)+1)
			}
			v.gdSetItableUnused(desc, computeItableUnused(bmp, v.inodesPerGroup))
			v.setInodeBitmapChecksum(desc, bmp)
			if err := v.writeBlock(v.gdInodeBitmap(desc), bmp); err != nil {
				return 0, err
			}
			if err := v.writeGroupDescLocked(g, desc); err != nil {
				return 0, err
			}
			v.sbSetFreeInodesLocked(v.sbFreeInodesLocked() - 1)
			return g*v.inodesPerGroup + bit + 1, nil
		}
	}
	return 0, ErrNoSpace
}

func (v *Volume) freeInodeLocked(ino uint32, wasDir bool) error {
	if !v.writable {
		return block.ErrReadOnly
	}
	if ino < v.sFirstIno || ino > v.info.InodeCount {
		return fmt.Errorf("%w: cannot free reserved or invalid inode %d", ErrCorrupt, ino)
	}
	g := (ino - 1) / v.inodesPerGroup
	bit := (ino - 1) % v.inodesPerGroup
	desc, err := v.readGroupDescLocked(g)
	if err != nil {
		return err
	}
	bmp, err := v.loadInodeBitmapLocked(g, desc)
	if err != nil {
		return err
	}
	if testBitmapBit(bmp, bit) {
		clearBitmapBit(bmp, bit)
		v.gdSetFreeInodes(desc, v.gdFreeInodes(desc)+1)
		if wasDir {
			if dirs := v.gdUsedDirs(desc); dirs > 0 {
				v.gdSetUsedDirs(desc, dirs-1)
			}
		}
		v.gdSetItableUnused(desc, computeItableUnused(bmp, v.inodesPerGroup))
		v.setInodeBitmapChecksum(desc, bmp)
		if err := v.writeBlock(v.gdInodeBitmap(desc), bmp); err != nil {
			return err
		}
		if err := v.writeGroupDescLocked(g, desc); err != nil {
			return err
		}
		v.sbSetFreeInodesLocked(v.sbFreeInodesLocked() + 1)
	}
	return nil
}
