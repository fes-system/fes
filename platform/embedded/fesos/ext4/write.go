// SPDX-License-Identifier: GPL-3.0-or-later

package ext4

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
)

const xattrMagic = uint32(0xEA020000)

func (v *Volume) dirUsableEnd() uint32 {
	if v.csumEnabled {
		return v.info.BlockSize - dirEntryTailSize
	}
	return v.info.BlockSize
}

func (v *Volume) maxExtentBlockEntries() int {
	if v.csumEnabled {
		return (int(v.info.BlockSize) - 12 - 4) / 12
	}
	return (int(v.info.BlockSize) - 12) / 12
}

func (v *Volume) devFlush() error {
	if !v.writable {
		return nil
	}
	v.devMu.Lock()
	err := v.dev.Flush()
	v.devMu.Unlock()
	return err
}

// Flush flushes pending writes to the underlying block device.
func (v *Volume) Flush() error {
	if v == nil {
		return fs.ErrClosed
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.writable {
		return nil
	}
	return v.devFlush()
}

// Sync flushes pending writes to the underlying block device.
func (v *Volume) Sync() error {
	return v.Flush()
}

func validateEntryName(name string) error {
	if len(name) == 0 || len(name) > 255 || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return fs.ErrInvalid
	}
	return nil
}

func fileTypeForMeta(m inodeMeta) uint8 {
	switch m.mode & modeTypeMask {
	case modeReg:
		return dirFTReg
	case modeDir:
		return dirFTDir
	case modeLnk:
		return dirFTSymlink
	default:
		return dirFTUnknown
	}
}

func encodeInodeTime(raw []byte, off, extraOff int, t time.Time, inodeSize uint32) {
	if t.IsZero() {
		binary.LittleEndian.PutUint32(raw[off:off+4], 0)
		if inodeSize >= uint32(extraOff+4) {
			binary.LittleEndian.PutUint32(raw[extraOff:extraOff+4], 0)
		}
		return
	}
	sec := t.Unix()
	nsec := uint32(t.Nanosecond())
	binary.LittleEndian.PutUint32(raw[off:off+4], uint32(sec))
	if inodeSize >= uint32(extraOff+4) {
		epochHi := uint32(uint64(sec>>32) & 0x3)
		binary.LittleEndian.PutUint32(raw[extraOff:extraOff+4], (nsec<<2)|epochHi)
	}
}

func (v *Volume) inodeLocationLocked(ino uint32) (uint64, error) {
	if ino == 0 || ino > v.info.InodeCount {
		return 0, fs.ErrNotExist
	}
	group := (ino - 1) / v.inodesPerGroup
	index := (ino - 1) % v.inodesPerGroup
	desc, err := v.readGroupDescLocked(group)
	if err != nil {
		return 0, err
	}
	inodeTableBlock := v.gdInodeTable(desc)
	if inodeTableBlock >= v.info.BlockCount {
		return 0, fmt.Errorf("%w: group %d inode table block %d invalid", ErrCorrupt, group, inodeTableBlock)
	}
	return inodeTableBlock*uint64(v.info.BlockSize) + uint64(index)*uint64(v.inodeSize), nil
}

func (v *Volume) writeInodeLocked(meta inodeMeta, updateMtime, updateCtime bool) error {
	if !v.writable {
		return block.ErrReadOnly
	}
	off, err := v.inodeLocationLocked(meta.ino)
	if err != nil {
		return err
	}
	raw := meta.raw
	if len(raw) != int(v.inodeSize) {
		raw = make([]byte, v.inodeSize)
	} else {
		raw = append([]byte(nil), raw...)
	}

	binary.LittleEndian.PutUint16(raw[0x00:0x02], meta.mode)
	binary.LittleEndian.PutUint32(raw[0x04:0x08], uint32(meta.size))
	if meta.isReg() || (meta.isDir() && v.info.Incompat&incompatLargeDir != 0) {
		binary.LittleEndian.PutUint32(raw[0x6C:0x70], uint32(meta.size>>32))
	} else {
		binary.LittleEndian.PutUint32(raw[0x6C:0x70], 0)
	}
	binary.LittleEndian.PutUint16(raw[0x1A:0x1C], meta.links)
	binary.LittleEndian.PutUint32(raw[0x1C:0x20], uint32(meta.blocks))
	if v.info.RoCompat&roCompatHugeFile != 0 {
		binary.LittleEndian.PutUint16(raw[0x74:0x76], uint16(meta.blocks>>32))
	}
	binary.LittleEndian.PutUint32(raw[0x20:0x24], meta.flags)
	copy(raw[0x28:0x64], meta.iblock[:])
	binary.LittleEndian.PutUint32(raw[0x64:0x68], meta.generation)

	now := v.currentTimeLocked()
	if updateCtime {
		encodeInodeTime(raw, 0x0C, 0x84, now, v.inodeSize)
	}
	if updateMtime {
		encodeInodeTime(raw, 0x10, 0x88, now, v.inodeSize)
		meta.mtime = now
	}
	if v.inodeSize > 128 && binary.LittleEndian.Uint16(raw[0x80:0x82]) == 0 && v.wantExtraIsize > 0 {
		binary.LittleEndian.PutUint16(raw[0x80:0x82], v.wantExtraIsize)
	}

	v.updateInodeChecksum(meta.ino, raw)
	return v.writeDeviceBytes(off, raw)
}

func (v *Volume) initNewInodeLocked(ino uint32, mode uint16, links uint16) (inodeMeta, error) {
	off, err := v.inodeLocationLocked(ino)
	if err != nil {
		return inodeMeta{}, err
	}
	oldRaw := make([]byte, v.inodeSize)
	if err := v.readDeviceBytes(off, oldRaw); err != nil {
		return inodeMeta{}, err
	}
	gen := binary.LittleEndian.Uint32(oldRaw[0x64:0x68]) + 1
	if gen == 0 {
		gen = 1
	}

	raw := make([]byte, v.inodeSize)
	now := v.currentTimeLocked()
	if v.inodeSize > 128 && v.wantExtraIsize > 0 {
		binary.LittleEndian.PutUint16(raw[0x80:0x82], v.wantExtraIsize)
	}
	encodeInodeTime(raw, 0x08, 0x8C, now, v.inodeSize) // atime
	encodeInodeTime(raw, 0x0C, 0x84, now, v.inodeSize) // ctime
	encodeInodeTime(raw, 0x10, 0x88, now, v.inodeSize) // mtime
	if v.inodeSize >= 0x98 && v.wantExtraIsize >= 0x18 {
		encodeInodeTime(raw, 0x90, 0x94, now, v.inodeSize) // crtime
	}

	var iblock [60]byte
	binary.LittleEndian.PutUint16(iblock[0:2], extentHeaderMagic)
	binary.LittleEndian.PutUint16(iblock[2:4], 0)
	binary.LittleEndian.PutUint16(iblock[4:6], 4)
	binary.LittleEndian.PutUint16(iblock[6:8], 0)
	binary.LittleEndian.PutUint32(iblock[8:12], 0)

	meta := inodeMeta{
		ino:        ino,
		mode:       mode,
		links:      links,
		size:       0,
		mtime:      now,
		flags:      inodeFlagExtents,
		blocks:     0,
		generation: gen,
		iblock:     iblock,
		raw:        raw,
	}
	if err := v.writeInodeLocked(meta, true, true); err != nil {
		return inodeMeta{}, err
	}
	return v.readInode(ino)
}

func (v *Volume) destroyInodeLocked(meta inodeMeta) error {
	var dataBlocks []uint64
	var treeBlocks []uint64
	if meta.flags&inodeFlagExtents != 0 {
		runs, tBlks, err := v.collectExtentTreeLocked(meta)
		if err != nil {
			return err
		}
		for _, r := range runs {
			for i := uint16(0); i < r.length; i++ {
				dataBlocks = append(dataBlocks, r.phys+uint64(i))
			}
		}
		treeBlocks = tBlks
	} else if meta.blocks > 0 {
		blks, err := v.collectIndirectBlocksLocked(meta.iblock[:])
		if err != nil {
			return err
		}
		dataBlocks = blks
	}

	if meta.fileACL != 0 && meta.fileACL < v.info.BlockCount {
		xbuf := make([]byte, v.info.BlockSize)
		if err := v.readBlock(meta.fileACL, xbuf); err != nil {
			return err
		}
		if binary.LittleEndian.Uint32(xbuf[0:4]) == xattrMagic {
			ref := binary.LittleEndian.Uint32(xbuf[4:8])
			if ref <= 1 {
				dataBlocks = append(dataBlocks, meta.fileACL)
			} else {
				binary.LittleEndian.PutUint32(xbuf[4:8], ref-1)
				if v.csumEnabled {
					binary.LittleEndian.PutUint32(xbuf[0x0C:0x10], 0)
					var blkLE [8]byte
					binary.LittleEndian.PutUint64(blkLE[:], meta.fileACL)
					c := crc32cRaw(v.csumSeed, blkLE[:])
					c = crc32cRaw(c, xbuf)
					binary.LittleEndian.PutUint32(xbuf[0x0C:0x10], c)
				}
				if err := v.writeBlock(meta.fileACL, xbuf); err != nil {
					return err
				}
			}
		}
	}

	allBlocks := append(dataBlocks, treeBlocks...)
	if err := v.freeBlocksLocked(allBlocks); err != nil {
		return err
	}

	off, err := v.inodeLocationLocked(meta.ino)
	if err != nil {
		return err
	}
	raw := meta.raw
	if len(raw) != int(v.inodeSize) {
		raw = make([]byte, v.inodeSize)
	} else {
		raw = append([]byte(nil), raw...)
	}
	binary.LittleEndian.PutUint16(raw[0x1A:0x1C], 0) // i_links_count = 0
	binary.LittleEndian.PutUint32(raw[0x04:0x08], 0) // i_size_lo = 0
	binary.LittleEndian.PutUint32(raw[0x6C:0x70], 0) // i_size_hi = 0
	binary.LittleEndian.PutUint32(raw[0x1C:0x20], 0) // i_blocks_lo = 0
	binary.LittleEndian.PutUint16(raw[0x74:0x76], 0) // i_blocks_high = 0
	binary.LittleEndian.PutUint32(raw[0x68:0x6C], 0) // i_file_acl_lo = 0
	binary.LittleEndian.PutUint16(raw[0x76:0x78], 0) // i_file_acl_high = 0
	dtime := uint32(1)
	if now := v.currentTimeLocked(); !now.IsZero() && now.Unix() > 0 {
		dtime = uint32(now.Unix())
	}
	binary.LittleEndian.PutUint32(raw[0x14:0x18], dtime)
	clear(raw[0x28:0x64])
	if binary.LittleEndian.Uint32(raw[0x20:0x24])&inodeFlagExtents != 0 {
		// Leave an empty extent root, as the kernel does on delete. A freed
		// inode with EXTENTS_FL and no header counts as insane in e2fsck's
		// inode-table block check, which then flags live neighbours as garbage.
		binary.LittleEndian.PutUint16(raw[0x28:0x2A], extentHeaderMagic)
		binary.LittleEndian.PutUint16(raw[0x2C:0x2E], 4) // eh_max for the 60-byte i_block root
	}
	v.updateInodeChecksum(meta.ino, raw)
	if err := v.writeDeviceBytes(off, raw); err != nil {
		return err
	}
	if v.inodeEpoch == nil {
		v.inodeEpoch = make(map[uint32]uint64)
	}
	v.inodeEpoch[meta.ino]++
	return v.freeInodeLocked(meta.ino, meta.isDir())
}

func (v *Volume) validateOpenInodeLocked(ino, gen uint32, epoch uint64) (inodeMeta, error) {
	if v.inodeEpoch[ino] != epoch {
		return inodeMeta{}, fs.ErrClosed
	}
	meta, err := v.readInode(ino)
	if err != nil {
		return inodeMeta{}, err
	}
	if meta.links == 0 || meta.generation != gen || !meta.isReg() {
		return inodeMeta{}, fs.ErrClosed
	}
	return meta, nil
}

func (v *Volume) collectIndirectBlocksLocked(iblock []byte) ([]uint64, error) {
	var out []uint64
	for i := 0; i < 12; i++ {
		p := uint64(binary.LittleEndian.Uint32(iblock[i*4 : i*4+4]))
		if p != 0 && p < v.info.BlockCount {
			out = append(out, p)
		}
	}
	ptrsPerBlk := int(v.info.BlockSize / 4)
	var walkInd func(blk uint64, level int) error
	walkInd = func(blk uint64, level int) error {
		if blk == 0 {
			return nil
		}
		if blk >= v.info.BlockCount {
			return fmt.Errorf("%w: indirect block %d out of range", ErrCorrupt, blk)
		}
		out = append(out, blk)
		if level == 0 {
			return nil
		}
		buf := make([]byte, v.info.BlockSize)
		if err := v.readBlock(blk, buf); err != nil {
			return err
		}
		for i := 0; i < ptrsPerBlk; i++ {
			child := uint64(binary.LittleEndian.Uint32(buf[i*4 : i*4+4]))
			if child != 0 {
				if err := walkInd(child, level-1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for lvl := 0; lvl < 3; lvl++ {
		ptr := uint64(binary.LittleEndian.Uint32(iblock[(12+lvl)*4 : (13+lvl)*4]))
		if ptr != 0 {
			if err := walkInd(ptr, lvl+1); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

type extentRun struct {
	logical   uint64
	phys      uint64
	length    uint16
	unwritten bool
}

func (v *Volume) collectExtentTreeLocked(meta inodeMeta) ([]extentRun, []uint64, error) {
	if meta.flags&inodeFlagExtents == 0 {
		return nil, nil, fmt.Errorf("%w: inode %d missing extents flag", ErrUnsupportedFeature, meta.ino)
	}
	var runs []extentRun
	var treeBlocks []uint64
	var walk func(node []byte, depthLimit int) error
	walk = func(node []byte, depthLimit int) error {
		if len(node) < 12 {
			return fmt.Errorf("%w: short extent header", ErrCorrupt)
		}
		magic := binary.LittleEndian.Uint16(node[0:2])
		entries := int(binary.LittleEndian.Uint16(node[2:4]))
		maxEntries := int(binary.LittleEndian.Uint16(node[4:6]))
		depth := int(binary.LittleEndian.Uint16(node[6:8]))
		if magic != extentHeaderMagic || depth > depthLimit || entries > maxEntries || 12+maxEntries*12 > len(node) {
			return fmt.Errorf("%w: invalid extent header", ErrCorrupt)
		}
		if depth == 0 {
			for i := 0; i < entries; i++ {
				off := 12 + i*12
				eeBlock := uint64(binary.LittleEndian.Uint32(node[off : off+4]))
				rawLen := binary.LittleEndian.Uint16(node[off+4 : off+6])
				unwritten := rawLen > 32768
				length := rawLen
				if unwritten {
					length -= 32768
				}
				if length == 0 {
					return fmt.Errorf("%w: zero-length extent", ErrCorrupt)
				}
				startHi := uint64(binary.LittleEndian.Uint16(node[off+6 : off+8]))
				startLo := uint64(binary.LittleEndian.Uint32(node[off+8 : off+12]))
				phys := (startHi << 32) | startLo
				if phys == 0 || phys+uint64(length) > v.info.BlockCount {
					return fmt.Errorf("%w: extent physical block out of range", ErrCorrupt)
				}
				runs = append(runs, extentRun{
					logical:   eeBlock,
					phys:      phys,
					length:    length,
					unwritten: unwritten,
				})
			}
			return nil
		}
		for i := 0; i < entries; i++ {
			off := 12 + i*12
			leafLo := uint64(binary.LittleEndian.Uint32(node[off+4 : off+8]))
			leafHi := uint64(binary.LittleEndian.Uint16(node[off+8 : off+10]))
			childBlk := (leafHi << 32) | leafLo
			treeBlocks = append(treeBlocks, childBlk)
			childBuf := make([]byte, v.info.BlockSize)
			if err := v.readBlock(childBlk, childBuf); err != nil {
				return err
			}
			if int(binary.LittleEndian.Uint16(childBuf[6:8])) != depth-1 {
				return fmt.Errorf("%w: unexpected extent child depth", ErrCorrupt)
			}
			if err := walk(childBuf, depth-1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(meta.iblock[:], maxExtentDepth); err != nil {
		return nil, nil, err
	}
	return runs, treeBlocks, nil
}

func mergeExtentRuns(runs []extentRun) []extentRun {
	if len(runs) == 0 {
		return nil
	}
	sort.Slice(runs, func(i, j int) bool {
		return runs[i].logical < runs[j].logical
	})
	merged := make([]extentRun, 0, len(runs))
	for _, r := range runs {
		if r.length == 0 {
			continue
		}
		if n := len(merged); n > 0 {
			prev := &merged[n-1]
			if !prev.unwritten && !r.unwritten &&
				prev.logical+uint64(prev.length) == r.logical &&
				prev.phys+uint64(prev.length) == r.phys &&
				uint32(prev.length)+uint32(r.length) <= 32768 {
				prev.length += r.length
				continue
			}
		}
		merged = append(merged, r)
	}
	return merged
}

func writeLeafExtent(buf []byte, off int, r extentRun) {
	rawLen := r.length
	if r.unwritten {
		rawLen += 32768
	}
	binary.LittleEndian.PutUint32(buf[off:off+4], uint32(r.logical))
	binary.LittleEndian.PutUint16(buf[off+4:off+6], rawLen)
	binary.LittleEndian.PutUint16(buf[off+6:off+8], uint16(r.phys>>32))
	binary.LittleEndian.PutUint32(buf[off+8:off+12], uint32(r.phys))
}

type extentIdx struct {
	logical uint64
	child   uint64
}

func writeIndexExtent(buf []byte, off int, idx extentIdx) {
	binary.LittleEndian.PutUint32(buf[off:off+4], uint32(idx.logical))
	binary.LittleEndian.PutUint32(buf[off+4:off+8], uint32(idx.child))
	binary.LittleEndian.PutUint16(buf[off+8:off+10], uint16(idx.child>>32))
	binary.LittleEndian.PutUint16(buf[off+10:off+12], 0)
}

func (v *Volume) applyExtentTreeLocked(meta *inodeMeta, runs []extentRun, oldTreeBlocks []uint64) error {
	runs = mergeExtentRuns(runs)

	var totalData uint64
	for _, r := range runs {
		totalData += uint64(r.length)
	}

	if len(runs) <= 4 {
		clear(meta.iblock[:])
		binary.LittleEndian.PutUint16(meta.iblock[0:2], extentHeaderMagic)
		binary.LittleEndian.PutUint16(meta.iblock[2:4], uint16(len(runs)))
		binary.LittleEndian.PutUint16(meta.iblock[4:6], 4)
		binary.LittleEndian.PutUint16(meta.iblock[6:8], 0)
		for i, r := range runs {
			writeLeafExtent(meta.iblock[:], 12+i*12, r)
		}
		meta.flags = (meta.flags | inodeFlagExtents) &^ inodeFlagHugeFile
		meta.blocks = totalData * v.sectorsPerBlk
		return v.freeBlocksLocked(oldTreeBlocks)
	}

	maxPerBlk := v.maxExtentBlockEntries()
	if maxPerBlk < 2 {
		return fmt.Errorf("%w: block size too small for extent tree", ErrUnsupportedFeature)
	}

	// Plan how many internal blocks are needed bottom-up.
	type plannedNode struct {
		depth   uint16
		first   uint64
		leaves  []extentRun
		indices []extentIdx
	}
	var levels [][]plannedNode

	// Depth 0 leaf blocks.
	var leafNodes []plannedNode
	for i := 0; i < len(runs); i += maxPerBlk {
		end := i + maxPerBlk
		if end > len(runs) {
			end = len(runs)
		}
		leafNodes = append(leafNodes, plannedNode{
			depth:  0,
			first:  runs[i].logical,
			leaves: runs[i:end],
		})
	}
	levels = append(levels, leafNodes)

	neededBlocks := len(leafNodes)
	for len(levels[len(levels)-1]) > 4 {
		if len(levels) >= maxExtentDepth {
			return fmt.Errorf("%w: extent tree exceeds max depth", ErrNoSpace)
		}
		prevCount := len(levels[len(levels)-1])
		nextCount := (prevCount + maxPerBlk - 1) / maxPerBlk
		nextLevel := make([]plannedNode, nextCount)
		for i := range nextLevel {
			nextLevel[i].depth = uint16(len(levels))
		}
		levels = append(levels, nextLevel)
		neededBlocks += nextCount
	}

	// Acquire blocks: reuse oldTreeBlocks first, allocate shortfall if needed.
	usedTree := make([]uint64, 0, neededBlocks)
	var extraAlloc []uint64
	reuseCount := neededBlocks
	if reuseCount > len(oldTreeBlocks) {
		reuseCount = len(oldTreeBlocks)
	}
	usedTree = append(usedTree, oldTreeBlocks[:reuseCount]...)
	if neededBlocks > reuseCount {
		var err error
		extraAlloc, err = v.allocBlocksLocked(uint64(neededBlocks - reuseCount))
		if err != nil {
			return err
		}
		usedTree = append(usedTree, extraAlloc...)
	}

	// Assign physical blocks and write bottom-up.
	blkCursor := 0
	levelPhys := make([][]uint64, len(levels))
	for lvl := 0; lvl < len(levels); lvl++ {
		nodes := levels[lvl]
		physList := make([]uint64, len(nodes))
		for i := range nodes {
			physBlk := usedTree[blkCursor]
			blkCursor++
			physList[i] = physBlk
			if lvl > 0 {
				start := i * maxPerBlk
				end := start + maxPerBlk
				if end > len(levels[lvl-1]) {
					end = len(levels[lvl-1])
				}
				nodes[i].first = levels[lvl-1][start].first
				nodes[i].indices = make([]extentIdx, 0, end-start)
				for j := start; j < end; j++ {
					nodes[i].indices = append(nodes[i].indices, extentIdx{
						logical: levels[lvl-1][j].first,
						child:   levelPhys[lvl-1][j],
					})
				}
			}

			buf := make([]byte, v.info.BlockSize)
			binary.LittleEndian.PutUint16(buf[0:2], extentHeaderMagic)
			var count int
			if lvl == 0 {
				count = len(nodes[i].leaves)
				for j, r := range nodes[i].leaves {
					writeLeafExtent(buf, 12+j*12, r)
				}
			} else {
				count = len(nodes[i].indices)
				for j, idx := range nodes[i].indices {
					writeIndexExtent(buf, 12+j*12, idx)
				}
			}
			binary.LittleEndian.PutUint16(buf[2:4], uint16(count))
			binary.LittleEndian.PutUint16(buf[4:6], uint16(maxPerBlk))
			binary.LittleEndian.PutUint16(buf[6:8], nodes[i].depth)
			v.updateExtentTailChecksum(meta.ino, meta.generation, buf)
			if err := v.writeBlock(physBlk, buf); err != nil {
				_ = v.freeBlocksLocked(extraAlloc)
				return err
			}
		}
		levelPhys[lvl] = physList
	}

	topLvl := len(levels) - 1
	clear(meta.iblock[:])
	binary.LittleEndian.PutUint16(meta.iblock[0:2], extentHeaderMagic)
	binary.LittleEndian.PutUint16(meta.iblock[2:4], uint16(len(levels[topLvl])))
	binary.LittleEndian.PutUint16(meta.iblock[4:6], 4)
	binary.LittleEndian.PutUint16(meta.iblock[6:8], uint16(topLvl+1))
	for i := range levels[topLvl] {
		writeIndexExtent(meta.iblock[:], 12+i*12, extentIdx{
			logical: levels[topLvl][i].first,
			child:   levelPhys[topLvl][i],
		})
	}
	meta.flags = (meta.flags | inodeFlagExtents) &^ inodeFlagHugeFile
	meta.blocks = (totalData + uint64(neededBlocks)) * v.sectorsPerBlk

	if len(oldTreeBlocks) > neededBlocks {
		if err := v.freeBlocksLocked(oldTreeBlocks[neededBlocks:]); err != nil {
			return err
		}
	}
	return nil
}

func insertOrReplaceBlockExtent(runs []extentRun, lblk, phys uint64) ([]extentRun, []uint64) {
	var updated []extentRun
	var replaced []uint64
	inserted := false
	for _, r := range runs {
		end := r.logical + uint64(r.length)
		if lblk < r.logical || lblk >= end {
			if !inserted && lblk < r.logical {
				updated = append(updated, extentRun{logical: lblk, phys: phys, length: 1})
				inserted = true
			}
			updated = append(updated, r)
			continue
		}
		// Split r around lblk.
		if lblk > r.logical {
			updated = append(updated, extentRun{
				logical:   r.logical,
				phys:      r.phys,
				length:    uint16(lblk - r.logical),
				unwritten: r.unwritten,
			})
		}
		if !r.unwritten {
			replaced = append(replaced, r.phys+(lblk-r.logical))
		}
		updated = append(updated, extentRun{logical: lblk, phys: phys, length: 1})
		inserted = true
		if lblk+1 < end {
			delta := lblk + 1 - r.logical
			updated = append(updated, extentRun{
				logical:   lblk + 1,
				phys:      r.phys + delta,
				length:    uint16(end - (lblk + 1)),
				unwritten: r.unwritten,
			})
		}
	}
	if !inserted {
		updated = append(updated, extentRun{logical: lblk, phys: phys, length: 1})
	}
	return mergeExtentRuns(updated), replaced
}

func (v *Volume) ensureFileBlocksLocked(meta *inodeMeta, startLblk, count uint64) ([]uint64, error) {
	if count == 0 {
		return nil, nil
	}
	if meta.flags&inodeFlagExtents == 0 {
		return nil, fmt.Errorf("%w: non-extent file writes unsupported", ErrUnsupportedFeature)
	}
	physMap := make([]uint64, count)
	var missingIdx []uint64
	var extentUpdateIdx []uint64
	for i := uint64(0); i < count; i++ {
		phys, zeroed, unwritten, err := v.mapFileBlockDetail(*meta, startLblk+i)
		if err != nil {
			return nil, err
		}
		if !zeroed {
			physMap[i] = phys
		} else if unwritten {
			physMap[i] = phys
			extentUpdateIdx = append(extentUpdateIdx, i)
		} else {
			missingIdx = append(missingIdx, i)
			extentUpdateIdx = append(extentUpdateIdx, i)
		}
	}
	if len(extentUpdateIdx) == 0 {
		return physMap, nil
	}

	var newBlks []uint64
	if len(missingIdx) > 0 {
		var err error
		newBlks, err = v.allocBlocksLocked(uint64(len(missingIdx)))
		if err != nil {
			return nil, err
		}
		for k, idx := range missingIdx {
			physMap[idx] = newBlks[k]
		}
	}
	runs, oldTree, err := v.collectExtentTreeLocked(*meta)
	if err != nil {
		_ = v.freeBlocksLocked(newBlks)
		return nil, err
	}
	for _, idx := range extentUpdateIdx {
		runs, _ = insertOrReplaceBlockExtent(runs, startLblk+idx, physMap[idx])
	}
	if err := v.applyExtentTreeLocked(meta, runs, oldTree); err != nil {
		_ = v.freeBlocksLocked(newBlks)
		return nil, err
	}
	return physMap, nil
}

func (v *Volume) truncateInodeLocked(meta *inodeMeta, newSize uint64) error {
	if !v.writable {
		return block.ErrReadOnly
	}
	if meta.flags&inodeFlagExtents == 0 {
		return fmt.Errorf("%w: non-extent file truncate unsupported", ErrUnsupportedFeature)
	}
	blkSize := uint64(v.info.BlockSize)
	if newSize < meta.size {
		if rem := newSize % blkSize; rem != 0 {
			lastLblk := newSize / blkSize
			phys, zeroed, err := v.mapFileBlock(*meta, lastLblk)
			if err != nil {
				return err
			}
			if !zeroed {
				buf := make([]byte, blkSize)
				if err := v.readBlock(phys, buf); err != nil {
					return err
				}
				clear(buf[rem:])
				if err := v.writeBlock(phys, buf); err != nil {
					return err
				}
			}
		}
		keepBlocks := (newSize + blkSize - 1) / blkSize
		runs, oldTree, err := v.collectExtentTreeLocked(*meta)
		if err != nil {
			return err
		}
		var kept []extentRun
		var toFree []uint64
		for _, r := range runs {
			if r.logical >= keepBlocks {
				for i := uint16(0); i < r.length; i++ {
					toFree = append(toFree, r.phys+uint64(i))
				}
				continue
			}
			end := r.logical + uint64(r.length)
			if end > keepBlocks {
				keepLen := uint16(keepBlocks - r.logical)
				for i := keepLen; i < r.length; i++ {
					toFree = append(toFree, r.phys+uint64(i))
				}
				r.length = keepLen
			}
			kept = append(kept, r)
		}
		if err := v.applyExtentTreeLocked(meta, kept, oldTree); err != nil {
			return err
		}
		if err := v.freeBlocksLocked(toFree); err != nil {
			return err
		}
	}
	meta.size = newSize
	if err := v.writeInodeLocked(*meta, true, true); err != nil {
		return err
	}
	return v.writeSuperblockLocked()
}

func (v *Volume) writeInodeBytesLocked(meta *inodeMeta, offset uint64, src []byte) error {
	if !v.writable {
		return block.ErrReadOnly
	}
	if !meta.isReg() {
		return fs.ErrInvalid
	}
	if len(src) == 0 {
		if offset > meta.size {
			meta.size = offset
		}
		if err := v.writeInodeLocked(*meta, true, true); err != nil {
			return err
		}
		return v.writeSuperblockLocked()
	}

	blkSize := uint64(v.info.BlockSize)
	startLblk := offset / blkSize
	endPos := offset + uint64(len(src))
	endLblk := (endPos + blkSize - 1) / blkSize
	numBlks := endLblk - startLblk

	wasMapped := make([]bool, numBlks)
	for i := uint64(0); i < numBlks; i++ {
		_, zeroed, err := v.mapFileBlock(*meta, startLblk+i)
		if err != nil {
			return err
		}
		wasMapped[i] = !zeroed
	}

	physList, err := v.ensureFileBlocksLocked(meta, startLblk, numBlks)
	if err != nil {
		return err
	}

	// Write data, coalescing contiguous aligned full-block runs.
	written := 0
	for i := uint64(0); i < numBlks; {
		lblk := startLblk + i
		blkStart := lblk * blkSize
		inBlkStart := uint64(0)
		if offset > blkStart {
			inBlkStart = offset - blkStart
		}
		inBlkEnd := blkSize
		if endPos < blkStart+blkSize {
			inBlkEnd = endPos - blkStart
		}
		if inBlkStart == 0 && inBlkEnd == blkSize {
			maxRun := uint64(maxTransferSectors) / v.sectorsPerBlk
			if maxRun == 0 {
				maxRun = 1
			}
			run := uint64(1)
			for run < maxRun && i+run < numBlks {
				nextStart := (startLblk + i + run) * blkSize
				if endPos < nextStart+blkSize {
					break
				}
				if physList[i+run] != physList[i]+run {
					break
				}
				run++
			}
			nBytes := int(run * blkSize)
			if err := v.writeDeviceBytes(physList[i]*blkSize, src[written:written+nBytes]); err != nil {
				return err
			}
			written += nBytes
			i += run
			continue
		}

		blkBuf := make([]byte, blkSize)
		if wasMapped[i] {
			if err := v.readBlock(physList[i], blkBuf); err != nil {
				return err
			}
		}
		copyLen := int(inBlkEnd - inBlkStart)
		copy(blkBuf[inBlkStart:inBlkEnd], src[written:written+copyLen])
		if err := v.writeBlock(physList[i], blkBuf); err != nil {
			return err
		}
		written += copyLen
		i++
	}

	if endPos > meta.size {
		meta.size = endPos
	}
	if err := v.writeInodeLocked(*meta, true, true); err != nil {
		return err
	}
	return v.writeSuperblockLocked()
}

func (v *Volume) ensureLinearDirLocked(meta *inodeMeta) error {
	if meta.flags&inodeFlagIndex == 0 {
		return nil
	}
	if meta.flags&inodeFlagExtents == 0 {
		return fmt.Errorf("%w: non-extent indexed dir unsupported", ErrUnsupportedFeature)
	}
	blkSize := uint64(v.info.BlockSize)
	usableEnd := v.dirUsableEnd()
	numBlks := meta.size / blkSize
	for lblk := uint64(0); lblk < numBlks; lblk++ {
		phys, zeroed, err := v.mapFileBlock(*meta, lblk)
		if err != nil {
			return err
		}
		if zeroed {
			continue
		}
		blkBuf := make([]byte, blkSize)
		if err := v.readBlock(phys, blkBuf); err != nil {
			return err
		}
		modified := false
		if lblk == 0 {
			dotdotIno := binary.LittleEndian.Uint32(blkBuf[12:16])
			binary.LittleEndian.PutUint32(blkBuf[0:4], meta.ino)
			binary.LittleEndian.PutUint16(blkBuf[4:6], 12)
			blkBuf[6] = 1
			blkBuf[7] = dirFTDir
			blkBuf[8] = '.'
			clear(blkBuf[9:12])
			binary.LittleEndian.PutUint32(blkBuf[12:16], dotdotIno)
			binary.LittleEndian.PutUint16(blkBuf[16:18], uint16(usableEnd-12))
			blkBuf[18] = 2
			blkBuf[19] = dirFTDir
			blkBuf[20] = '.'
			blkBuf[21] = '.'
			clear(blkBuf[22:usableEnd])
			modified = true
		} else {
			eIno := binary.LittleEndian.Uint32(blkBuf[0:4])
			eRec := recLenFromDisk(binary.LittleEndian.Uint16(blkBuf[4:6]), v.info.BlockSize)
			if eIno == 0 && eRec == uint32(blkSize) {
				binary.LittleEndian.PutUint32(blkBuf[0:4], 0)
				binary.LittleEndian.PutUint16(blkBuf[4:6], uint16(usableEnd))
				blkBuf[6] = 0
				blkBuf[7] = 0
				clear(blkBuf[8:usableEnd])
				modified = true
			}
		}
		if modified {
			v.updateDirTailChecksum(meta.ino, meta.generation, blkBuf)
			if err := v.writeBlock(phys, blkBuf); err != nil {
				return err
			}
		}
	}
	meta.flags &^= inodeFlagIndex
	return v.writeInodeLocked(*meta, false, true)
}

func writeDirEntryAt(blk []byte, pos uint32, ino uint32, recLen uint32, fileType uint8, name string) {
	binary.LittleEndian.PutUint32(blk[pos:pos+4], ino)
	binary.LittleEndian.PutUint16(blk[pos+4:pos+6], uint16(recLen))
	blk[pos+6] = uint8(len(name))
	blk[pos+7] = fileType
	copy(blk[pos+8:pos+8+uint32(len(name))], name)
	clear(blk[pos+8+uint32(len(name)) : pos+recLen])
}

func (v *Volume) addDirEntryLocked(dirMeta *inodeMeta, name string, childIno uint32, fileType uint8) error {
	if err := validateEntryName(name); err != nil {
		return err
	}
	if !dirMeta.isDir() {
		return fs.ErrInvalid
	}
	if dirMeta.flags&inodeFlagExtents == 0 {
		return fmt.Errorf("%w: non-extent directory mutation unsupported", ErrUnsupportedFeature)
	}
	if err := v.ensureLinearDirLocked(dirMeta); err != nil {
		return err
	}
	blkSize := uint64(v.info.BlockSize)
	usableEnd := v.dirUsableEnd()
	neededLen := (8 + uint32(len(name)) + 3) &^ 3

	numBlks := dirMeta.size / blkSize
	for lblk := uint64(0); lblk < numBlks; lblk++ {
		phys, zeroed, err := v.mapFileBlock(*dirMeta, lblk)
		if err != nil {
			return err
		}
		if zeroed {
			continue
		}
		blkBuf := make([]byte, blkSize)
		if err := v.readBlock(phys, blkBuf); err != nil {
			return err
		}
		pos := uint32(0)
		for pos < usableEnd {
			eIno := binary.LittleEndian.Uint32(blkBuf[pos : pos+4])
			recLen := recLenFromDisk(binary.LittleEndian.Uint16(blkBuf[pos+4:pos+6]), v.info.BlockSize)
			nameLen := uint32(blkBuf[pos+6])
			ft := blkBuf[pos+7]
			if recLen < 8 || recLen%4 != 0 || pos+recLen > uint32(blkSize) {
				return fmt.Errorf("%w: invalid dir rec_len %d", ErrCorrupt, recLen)
			}
			if ft == dirFTDirCsum {
				break
			}
			if eIno == 0 && recLen >= neededLen {
				if recLen-neededLen >= 8 {
					writeDirEntryAt(blkBuf, pos, childIno, neededLen, fileType, name)
					writeDirEntryAt(blkBuf, pos+neededLen, 0, recLen-neededLen, 0, "")
				} else {
					writeDirEntryAt(blkBuf, pos, childIno, recLen, fileType, name)
				}
				v.updateDirTailChecksum(dirMeta.ino, dirMeta.generation, blkBuf)
				if err := v.writeBlock(phys, blkBuf); err != nil {
					return err
				}
				return v.writeInodeLocked(*dirMeta, true, true)
			}
			if eIno != 0 {
				actualLen := (8 + nameLen + 3) &^ 3
				if recLen >= actualLen+neededLen {
					binary.LittleEndian.PutUint16(blkBuf[pos+4:pos+6], uint16(actualLen))
					writeDirEntryAt(blkBuf, pos+actualLen, childIno, recLen-actualLen, fileType, name)
					v.updateDirTailChecksum(dirMeta.ino, dirMeta.generation, blkBuf)
					if err := v.writeBlock(phys, blkBuf); err != nil {
						return err
					}
					return v.writeInodeLocked(*dirMeta, true, true)
				}
			}
			pos += recLen
		}
	}

	// Allocate a new directory block.
	physList, err := v.ensureFileBlocksLocked(dirMeta, numBlks, 1)
	if err != nil {
		return err
	}
	blkBuf := make([]byte, blkSize)
	writeDirEntryAt(blkBuf, 0, childIno, usableEnd, fileType, name)
	v.updateDirTailChecksum(dirMeta.ino, dirMeta.generation, blkBuf)
	if err := v.writeBlock(physList[0], blkBuf); err != nil {
		return err
	}
	dirMeta.size += blkSize
	return v.writeInodeLocked(*dirMeta, true, true)
}

func (v *Volume) removeDirEntryLocked(dirMeta *inodeMeta, name string) (uint32, error) {
	if !dirMeta.isDir() {
		return 0, fs.ErrInvalid
	}
	if dirMeta.flags&inodeFlagExtents == 0 {
		return 0, fmt.Errorf("%w: non-extent directory mutation unsupported", ErrUnsupportedFeature)
	}
	if err := v.ensureLinearDirLocked(dirMeta); err != nil {
		return 0, err
	}
	blkSize := uint64(v.info.BlockSize)
	usableEnd := v.dirUsableEnd()
	numBlks := dirMeta.size / blkSize
	for lblk := uint64(0); lblk < numBlks; lblk++ {
		phys, zeroed, err := v.mapFileBlock(*dirMeta, lblk)
		if err != nil {
			return 0, err
		}
		if zeroed {
			continue
		}
		blkBuf := make([]byte, blkSize)
		if err := v.readBlock(phys, blkBuf); err != nil {
			return 0, err
		}
		pos := uint32(0)
		prevPos := int32(-1)
		for pos < usableEnd {
			eIno := binary.LittleEndian.Uint32(blkBuf[pos : pos+4])
			recLen := recLenFromDisk(binary.LittleEndian.Uint16(blkBuf[pos+4:pos+6]), v.info.BlockSize)
			nameLen := uint32(blkBuf[pos+6])
			ft := blkBuf[pos+7]
			if recLen < 8 || recLen%4 != 0 || pos+recLen > uint32(blkSize) {
				return 0, fmt.Errorf("%w: invalid dir rec_len %d", ErrCorrupt, recLen)
			}
			if ft == dirFTDirCsum {
				break
			}
			if eIno != 0 && 8+nameLen <= recLen && string(blkBuf[pos+8:pos+8+nameLen]) == name {
				if prevPos >= 0 {
					prevRec := recLenFromDisk(binary.LittleEndian.Uint16(blkBuf[prevPos+4:prevPos+6]), v.info.BlockSize)
					binary.LittleEndian.PutUint16(blkBuf[prevPos+4:prevPos+6], uint16(prevRec+recLen))
					clear(blkBuf[pos : pos+recLen])
				} else {
					binary.LittleEndian.PutUint32(blkBuf[pos:pos+4], 0)
					blkBuf[pos+6] = 0
					blkBuf[pos+7] = 0
					clear(blkBuf[pos+8 : pos+recLen])
				}
				v.updateDirTailChecksum(dirMeta.ino, dirMeta.generation, blkBuf)
				if err := v.writeBlock(phys, blkBuf); err != nil {
					return 0, err
				}
				if err := v.writeInodeLocked(*dirMeta, true, true); err != nil {
					return 0, err
				}
				return eIno, nil
			}
			prevPos = int32(pos)
			pos += recLen
		}
	}
	return 0, fs.ErrNotExist
}

func (v *Volume) replaceDirEntryInoLocked(dirMeta *inodeMeta, name string, newIno uint32, newFT uint8) error {
	if err := v.ensureLinearDirLocked(dirMeta); err != nil {
		return err
	}
	blkSize := uint64(v.info.BlockSize)
	usableEnd := v.dirUsableEnd()
	numBlks := dirMeta.size / blkSize
	for lblk := uint64(0); lblk < numBlks; lblk++ {
		phys, zeroed, err := v.mapFileBlock(*dirMeta, lblk)
		if err != nil {
			return err
		}
		if zeroed {
			continue
		}
		blkBuf := make([]byte, blkSize)
		if err := v.readBlock(phys, blkBuf); err != nil {
			return err
		}
		pos := uint32(0)
		for pos < usableEnd {
			eIno := binary.LittleEndian.Uint32(blkBuf[pos : pos+4])
			recLen := recLenFromDisk(binary.LittleEndian.Uint16(blkBuf[pos+4:pos+6]), v.info.BlockSize)
			nameLen := uint32(blkBuf[pos+6])
			ft := blkBuf[pos+7]
			if recLen < 8 || recLen%4 != 0 || pos+recLen > uint32(blkSize) {
				return fmt.Errorf("%w: invalid dir rec_len %d", ErrCorrupt, recLen)
			}
			if ft == dirFTDirCsum {
				break
			}
			if eIno != 0 && 8+nameLen <= recLen && string(blkBuf[pos+8:pos+8+nameLen]) == name {
				binary.LittleEndian.PutUint32(blkBuf[pos:pos+4], newIno)
				blkBuf[pos+7] = newFT
				v.updateDirTailChecksum(dirMeta.ino, dirMeta.generation, blkBuf)
				if err := v.writeBlock(phys, blkBuf); err != nil {
					return err
				}
				return v.writeInodeLocked(*dirMeta, true, true)
			}
			pos += recLen
		}
	}
	return fs.ErrNotExist
}

func (v *Volume) setDirDotDotLocked(dirMeta *inodeMeta, newParentIno uint32) error {
	if err := v.ensureLinearDirLocked(dirMeta); err != nil {
		return err
	}
	phys, zeroed, err := v.mapFileBlock(*dirMeta, 0)
	if err != nil {
		return err
	}
	if zeroed {
		return fmt.Errorf("%w: directory %d missing block 0", ErrCorrupt, dirMeta.ino)
	}
	blkBuf := make([]byte, v.info.BlockSize)
	if err := v.readBlock(phys, blkBuf); err != nil {
		return err
	}
	rec0 := recLenFromDisk(binary.LittleEndian.Uint16(blkBuf[4:6]), v.info.BlockSize)
	if rec0 < 12 || rec0+8 > v.dirUsableEnd() || blkBuf[rec0+6] != 2 || string(blkBuf[rec0+8:rec0+10]) != ".." {
		return fmt.Errorf("%w: directory %d missing .. entry", ErrCorrupt, dirMeta.ino)
	}
	binary.LittleEndian.PutUint32(blkBuf[rec0:rec0+4], newParentIno)
	v.updateDirTailChecksum(dirMeta.ino, dirMeta.generation, blkBuf)
	if err := v.writeBlock(phys, blkBuf); err != nil {
		return err
	}
	return v.writeInodeLocked(*dirMeta, true, true)
}

func (v *Volume) resolveParentLocked(name string) (uint32, inodeMeta, string, error) {
	if name == "." {
		return 0, inodeMeta{}, "", fs.ErrInvalid
	}
	base := path.Base(name)
	if err := validateEntryName(base); err != nil {
		return 0, inodeMeta{}, "", err
	}
	dirPath := path.Dir(name)
	parentIno := rootInode
	var parentMeta inodeMeta
	var err error
	if dirPath == "." {
		parentMeta, err = v.readInode(rootInode)
	} else {
		parentIno, parentMeta, err = v.resolvePath(dirPath)
	}
	if err != nil {
		return 0, inodeMeta{}, "", err
	}
	if !parentMeta.isDir() {
		return 0, inodeMeta{}, "", fs.ErrInvalid
	}
	return parentIno, parentMeta, base, nil
}

func (v *Volume) createSingleDirLocked(parentMeta *inodeMeta, base string) (uint32, inodeMeta, error) {
	if err := validateEntryName(base); err != nil {
		return 0, inodeMeta{}, err
	}
	newIno, err := v.allocInodeLocked(true)
	if err != nil {
		return 0, inodeMeta{}, err
	}
	blks, err := v.allocBlocksLocked(1)
	if err != nil {
		_ = v.freeInodeLocked(newIno, true)
		return 0, inodeMeta{}, err
	}
	dirMeta, err := v.initNewInodeLocked(newIno, modeDir|0o755, 2)
	if err != nil {
		_ = v.freeBlocksLocked(blks)
		_ = v.freeInodeLocked(newIno, true)
		return 0, inodeMeta{}, err
	}
	blkBuf := make([]byte, v.info.BlockSize)
	usableEnd := v.dirUsableEnd()
	writeDirEntryAt(blkBuf, 0, newIno, 12, dirFTDir, ".")
	writeDirEntryAt(blkBuf, 12, parentMeta.ino, usableEnd-12, dirFTDir, "..")
	v.updateDirTailChecksum(newIno, dirMeta.generation, blkBuf)
	if err := v.writeBlock(blks[0], blkBuf); err != nil {
		_ = v.freeBlocksLocked(blks)
		_ = v.freeInodeLocked(newIno, true)
		return 0, inodeMeta{}, err
	}
	runs := []extentRun{{logical: 0, phys: blks[0], length: 1}}
	if err := v.applyExtentTreeLocked(&dirMeta, runs, nil); err != nil {
		_ = v.freeBlocksLocked(blks)
		_ = v.freeInodeLocked(newIno, true)
		return 0, inodeMeta{}, err
	}
	dirMeta.size = uint64(v.info.BlockSize)
	if err := v.writeInodeLocked(dirMeta, true, true); err != nil {
		_ = v.freeBlocksLocked(blks)
		_ = v.freeInodeLocked(newIno, true)
		return 0, inodeMeta{}, err
	}
	if err := v.addDirEntryLocked(parentMeta, base, newIno, dirFTDir); err != nil {
		_ = v.destroyInodeLocked(dirMeta)
		return 0, inodeMeta{}, err
	}
	incrementDirLinks(parentMeta)
	if err := v.writeInodeLocked(*parentMeta, true, true); err != nil {
		return 0, inodeMeta{}, err
	}
	return newIno, dirMeta, nil
}

func incrementDirLinks(meta *inodeMeta) {
	if meta.links == 1 {
		return // DIR_NLINK overflow sentinel
	}
	if meta.links >= 65000 {
		meta.links = 1
		return
	}
	meta.links++
}

func decrementDirLinks(meta *inodeMeta) {
	if meta.links > 2 {
		meta.links--
	}
}

// Mkdir creates a single directory; its parent must already exist.
func (v *Volume) Mkdir(ctx context.Context, name string) error {
	if ctx == nil || !fs.ValidPath(name) || name == "." {
		return &fs.PathError{Op: "mkdir", Path: name, Err: fs.ErrInvalid}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if v == nil {
		return &fs.PathError{Op: "mkdir", Path: name, Err: fs.ErrClosed}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.writable {
		return &fs.PathError{Op: "mkdir", Path: name, Err: block.ErrReadOnly}
	}
	_, parentMeta, base, err := v.resolveParentLocked(name)
	if err != nil {
		return &fs.PathError{Op: "mkdir", Path: name, Err: err}
	}
	if _, found, err := v.lookupDirEntry(parentMeta, base); err != nil {
		return &fs.PathError{Op: "mkdir", Path: name, Err: err}
	} else if found {
		return &fs.PathError{Op: "mkdir", Path: name, Err: fs.ErrExist}
	}
	if _, _, err := v.createSingleDirLocked(&parentMeta, base); err != nil {
		return &fs.PathError{Op: "mkdir", Path: name, Err: err}
	}
	if err := v.writeSuperblockLocked(); err != nil {
		return &fs.PathError{Op: "mkdir", Path: name, Err: err}
	}
	return v.devFlush()
}

// MkdirAll creates name along with any missing parent directories.
func (v *Volume) MkdirAll(ctx context.Context, name string) error {
	if ctx == nil || !fs.ValidPath(name) {
		return &fs.PathError{Op: "mkdir", Path: name, Err: fs.ErrInvalid}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if v == nil {
		return &fs.PathError{Op: "mkdir", Path: name, Err: fs.ErrClosed}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.writable {
		return &fs.PathError{Op: "mkdir", Path: name, Err: block.ErrReadOnly}
	}
	if name == "." {
		return nil
	}
	parts := strings.Split(name, "/")
	curIno := rootInode
	curMeta, err := v.readInode(curIno)
	if err != nil {
		return &fs.PathError{Op: "mkdir", Path: name, Err: err}
	}
	created := false
	for _, seg := range parts {
		if err := ctx.Err(); err != nil {
			return err
		}
		nextIno, found, err := v.lookupDirEntry(curMeta, seg)
		if err != nil {
			return &fs.PathError{Op: "mkdir", Path: name, Err: err}
		}
		if found {
			nextMeta, err := v.readInode(nextIno)
			if err != nil {
				return &fs.PathError{Op: "mkdir", Path: name, Err: err}
			}
			if nextMeta.isSymlink() {
				// Follow root-confined symlink when traversing existing components.
				subIno, subMeta, err := v.resolveRelativeFromStack([]uint32{curIno}, []string{seg}, 0)
				if err != nil {
					return &fs.PathError{Op: "mkdir", Path: name, Err: err}
				}
				nextIno, nextMeta = subIno, subMeta
			}
			if !nextMeta.isDir() {
				return &fs.PathError{Op: "mkdir", Path: name, Err: fs.ErrExist}
			}
			curIno = nextIno
			curMeta = nextMeta
			continue
		}
		newIno, newMeta, err := v.createSingleDirLocked(&curMeta, seg)
		if err != nil {
			if created {
				_ = v.writeSuperblockLocked()
				_ = v.devFlush()
			}
			return &fs.PathError{Op: "mkdir", Path: name, Err: err}
		}
		curIno = newIno
		curMeta = newMeta
		created = true
	}
	if !created {
		return nil
	}
	if err := v.writeSuperblockLocked(); err != nil {
		return &fs.PathError{Op: "mkdir", Path: name, Err: err}
	}
	return v.devFlush()
}

func (v *Volume) createRegularInodeWithDataLocked(parentMeta *inodeMeta, base string, perm fs.FileMode, data []byte) (inodeMeta, error) {
	newIno, err := v.allocInodeLocked(false)
	if err != nil {
		return inodeMeta{}, err
	}
	mode := modeReg | uint16(perm.Perm())
	if perm.Perm() == 0 {
		mode = modeReg | 0o644
	}
	meta, err := v.initNewInodeLocked(newIno, mode, 1)
	if err != nil {
		_ = v.freeInodeLocked(newIno, false)
		return inodeMeta{}, err
	}
	if len(data) > 0 {
		if err := v.writeInodeBytesLocked(&meta, 0, data); err != nil {
			_ = v.destroyInodeLocked(meta)
			return inodeMeta{}, err
		}
	}
	if err := v.addDirEntryLocked(parentMeta, base, newIno, dirFTReg); err != nil {
		_ = v.destroyInodeLocked(meta)
		return inodeMeta{}, err
	}
	return meta, nil
}

// CreateFile creates a new regular file in an existing directory, failing with
// fs.ErrExist if the target already exists.
func (v *Volume) CreateFile(ctx context.Context, name string, data []byte) error {
	if ctx == nil || !fs.ValidPath(name) || name == "." {
		return &fs.PathError{Op: "create", Path: name, Err: fs.ErrInvalid}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if v == nil {
		return &fs.PathError{Op: "create", Path: name, Err: fs.ErrClosed}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.writable {
		return &fs.PathError{Op: "create", Path: name, Err: block.ErrReadOnly}
	}
	_, parentMeta, base, err := v.resolveParentLocked(name)
	if err != nil {
		return &fs.PathError{Op: "create", Path: name, Err: err}
	}
	if _, found, err := v.lookupDirEntry(parentMeta, base); err != nil {
		return &fs.PathError{Op: "create", Path: name, Err: err}
	} else if found {
		return &fs.PathError{Op: "create", Path: name, Err: fs.ErrExist}
	}
	if _, err := v.createRegularInodeWithDataLocked(&parentMeta, base, 0o644, data); err != nil {
		return &fs.PathError{Op: "create", Path: name, Err: err}
	}
	if err := v.writeSuperblockLocked(); err != nil {
		return &fs.PathError{Op: "create", Path: name, Err: err}
	}
	return v.devFlush()
}

// ReplaceFile replaces an existing regular file via copy-on-write inode
// allocation and atomic directory-entry pointer swap, or creates it if absent.
func (v *Volume) ReplaceFile(ctx context.Context, name string, data []byte) error {
	if ctx == nil || !fs.ValidPath(name) || name == "." {
		return &fs.PathError{Op: "replace", Path: name, Err: fs.ErrInvalid}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if v == nil {
		return &fs.PathError{Op: "replace", Path: name, Err: fs.ErrClosed}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.writable {
		return &fs.PathError{Op: "replace", Path: name, Err: block.ErrReadOnly}
	}
	_, parentMeta, base, err := v.resolveParentLocked(name)
	if err != nil {
		return &fs.PathError{Op: "replace", Path: name, Err: err}
	}
	oldIno, found, err := v.lookupDirEntry(parentMeta, base)
	if err != nil {
		return &fs.PathError{Op: "replace", Path: name, Err: err}
	}
	if !found {
		if _, err := v.createRegularInodeWithDataLocked(&parentMeta, base, 0o644, data); err != nil {
			return &fs.PathError{Op: "replace", Path: name, Err: err}
		}
		if err := v.writeSuperblockLocked(); err != nil {
			return &fs.PathError{Op: "replace", Path: name, Err: err}
		}
		return v.devFlush()
	}

	oldMeta, err := v.readInode(oldIno)
	if err != nil {
		return &fs.PathError{Op: "replace", Path: name, Err: err}
	}
	if !oldMeta.isReg() {
		return &fs.PathError{Op: "replace", Path: name, Err: fs.ErrInvalid}
	}

	// Allocate and populate replacement inode before swapping directory entry.
	newIno, err := v.allocInodeLocked(false)
	if err != nil {
		return &fs.PathError{Op: "replace", Path: name, Err: err}
	}
	newMeta, err := v.initNewInodeLocked(newIno, oldMeta.mode, 1)
	if err != nil {
		_ = v.freeInodeLocked(newIno, false)
		return &fs.PathError{Op: "replace", Path: name, Err: err}
	}
	if len(data) > 0 {
		if err := v.writeInodeBytesLocked(&newMeta, 0, data); err != nil {
			_ = v.destroyInodeLocked(newMeta)
			return &fs.PathError{Op: "replace", Path: name, Err: err}
		}
	}
	if err := v.replaceDirEntryInoLocked(&parentMeta, base, newIno, dirFTReg); err != nil {
		_ = v.destroyInodeLocked(newMeta)
		return &fs.PathError{Op: "replace", Path: name, Err: err}
	}

	if oldMeta.links > 1 {
		oldMeta.links--
		if err := v.writeInodeLocked(oldMeta, false, true); err != nil {
			return &fs.PathError{Op: "replace", Path: name, Err: err}
		}
	} else {
		if err := v.destroyInodeLocked(oldMeta); err != nil {
			return &fs.PathError{Op: "replace", Path: name, Err: err}
		}
	}
	if err := v.writeSuperblockLocked(); err != nil {
		return &fs.PathError{Op: "replace", Path: name, Err: err}
	}
	return v.devFlush()
}

// WriteFile writes data to the named file, creating it if it does not exist or
// truncating and overwriting it if it does.
func (v *Volume) WriteFile(name string, data []byte) error {
	if !fs.ValidPath(name) || name == "." {
		return &fs.PathError{Op: "write", Path: name, Err: fs.ErrInvalid}
	}
	if v == nil {
		return &fs.PathError{Op: "write", Path: name, Err: fs.ErrClosed}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.writable {
		return &fs.PathError{Op: "write", Path: name, Err: block.ErrReadOnly}
	}
	_, parentMeta, base, err := v.resolveParentLocked(name)
	if err != nil {
		return &fs.PathError{Op: "write", Path: name, Err: err}
	}
	ino, found, err := v.lookupDirEntry(parentMeta, base)
	if err != nil {
		return &fs.PathError{Op: "write", Path: name, Err: err}
	}
	if !found {
		if _, err := v.createRegularInodeWithDataLocked(&parentMeta, base, 0o644, data); err != nil {
			return &fs.PathError{Op: "write", Path: name, Err: err}
		}
		if err := v.writeSuperblockLocked(); err != nil {
			return &fs.PathError{Op: "write", Path: name, Err: err}
		}
		return v.devFlush()
	}
	meta, err := v.readInode(ino)
	if err != nil {
		return &fs.PathError{Op: "write", Path: name, Err: err}
	}
	if !meta.isReg() {
		return &fs.PathError{Op: "write", Path: name, Err: fs.ErrInvalid}
	}
	if err := v.truncateInodeLocked(&meta, 0); err != nil {
		return &fs.PathError{Op: "write", Path: name, Err: err}
	}
	if len(data) > 0 {
		if err := v.writeInodeBytesLocked(&meta, 0, data); err != nil {
			return &fs.PathError{Op: "write", Path: name, Err: err}
		}
	}
	if err := v.writeSuperblockLocked(); err != nil {
		return &fs.PathError{Op: "write", Path: name, Err: err}
	}
	return v.devFlush()
}

func (v *Volume) unlinkEntryLocked(name string, allowFile, allowDir bool) error {
	_, parentMeta, base, err := v.resolveParentLocked(name)
	if err != nil {
		return err
	}
	targetIno, found, err := v.lookupDirEntry(parentMeta, base)
	if err != nil {
		return err
	}
	if !found {
		return fs.ErrNotExist
	}
	targetMeta, err := v.readInode(targetIno)
	if err != nil {
		return err
	}
	if targetMeta.isDir() {
		if !allowDir {
			return fs.ErrPermission
		}
		hasChildren := false
		if err := v.walkDirEntries(targetMeta, func(uint32, string, uint8) (bool, error) {
			hasChildren = true
			return true, nil
		}); err != nil {
			return err
		}
		if hasChildren {
			return ErrNotEmpty
		}
	} else if !allowFile {
		return fs.ErrInvalid
	}

	if _, err := v.removeDirEntryLocked(&parentMeta, base); err != nil {
		return err
	}
	if targetMeta.isDir() {
		decrementDirLinks(&parentMeta)
		if err := v.writeInodeLocked(parentMeta, true, true); err != nil {
			return err
		}
		if err := v.destroyInodeLocked(targetMeta); err != nil {
			return err
		}
	} else if targetMeta.links > 1 {
		targetMeta.links--
		if err := v.writeInodeLocked(targetMeta, false, true); err != nil {
			return err
		}
	} else {
		if err := v.destroyInodeLocked(targetMeta); err != nil {
			return err
		}
	}
	if err := v.writeSuperblockLocked(); err != nil {
		return err
	}
	return v.devFlush()
}

// RemoveFile removes an existing non-directory entry (regular file or symlink).
func (v *Volume) RemoveFile(ctx context.Context, name string) error {
	if ctx == nil || !fs.ValidPath(name) || name == "." {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrInvalid}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if v == nil {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrClosed}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.writable {
		return &fs.PathError{Op: "remove", Path: name, Err: block.ErrReadOnly}
	}
	if err := v.unlinkEntryLocked(name, true, false); err != nil {
		return &fs.PathError{Op: "remove", Path: name, Err: err}
	}
	return nil
}

// RemoveDir removes an existing empty directory.
func (v *Volume) RemoveDir(ctx context.Context, name string) error {
	if ctx == nil || !fs.ValidPath(name) || name == "." {
		return &fs.PathError{Op: "rmdir", Path: name, Err: fs.ErrInvalid}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if v == nil {
		return &fs.PathError{Op: "rmdir", Path: name, Err: fs.ErrClosed}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.writable {
		return &fs.PathError{Op: "rmdir", Path: name, Err: block.ErrReadOnly}
	}
	if err := v.unlinkEntryLocked(name, false, true); err != nil {
		return &fs.PathError{Op: "rmdir", Path: name, Err: err}
	}
	return nil
}

// Remove removes the named file or empty directory.
func (v *Volume) Remove(name string) error {
	if !fs.ValidPath(name) || name == "." {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrInvalid}
	}
	if v == nil {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrClosed}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.writable {
		return &fs.PathError{Op: "remove", Path: name, Err: block.ErrReadOnly}
	}
	if err := v.unlinkEntryLocked(name, true, true); err != nil {
		return &fs.PathError{Op: "remove", Path: name, Err: err}
	}
	return nil
}

func (v *Volume) isAncestorLocked(candidateIno, dirIno uint32) (bool, error) {
	cur := dirIno
	for depth := 0; depth < 4096; depth++ {
		if cur == candidateIno {
			return true, nil
		}
		if cur == rootInode {
			return false, nil
		}
		meta, err := v.readInode(cur)
		if err != nil {
			return false, err
		}
		parent, found, err := v.lookupDirEntryIncludeDots(meta, "..")
		if err != nil {
			return false, err
		}
		if !found || parent == cur {
			return false, fmt.Errorf("%w: broken .. link in dir %d", ErrCorrupt, cur)
		}
		cur = parent
	}
	return false, fmt.Errorf("%w: directory cycle", ErrCorrupt)
}

func (v *Volume) lookupDirEntryIncludeDots(meta inodeMeta, target string) (uint32, bool, error) {
	blkSize := uint64(v.info.BlockSize)
	blkBuf := make([]byte, blkSize)
	for offset := uint64(0); offset < meta.size; offset += blkSize {
		n, err := v.readInodeBytes(meta, offset, blkBuf)
		if err != nil || uint64(n) != blkSize {
			return 0, false, err
		}
		pos := uint32(0)
		for pos < uint32(blkSize) {
			eIno := binary.LittleEndian.Uint32(blkBuf[pos : pos+4])
			recLen := recLenFromDisk(binary.LittleEndian.Uint16(blkBuf[pos+4:pos+6]), v.info.BlockSize)
			nameLen := uint32(blkBuf[pos+6])
			ft := blkBuf[pos+7]
			if recLen < 8 || recLen%4 != 0 || pos+recLen > uint32(blkSize) {
				return 0, false, fmt.Errorf("%w: invalid dir rec_len", ErrCorrupt)
			}
			if eIno != 0 && ft != dirFTDirCsum && 8+nameLen <= recLen {
				if string(blkBuf[pos+8:pos+8+nameLen]) == target {
					return eIno, true, nil
				}
			}
			pos += recLen
		}
	}
	return 0, false, nil
}

// Rename renames or moves an existing file, symlink, or directory within the volume.
func (v *Volume) Rename(ctx context.Context, oldName, newName string) error {
	if ctx == nil || !fs.ValidPath(oldName) || !fs.ValidPath(newName) || oldName == "." || newName == "." {
		return &fs.PathError{Op: "rename", Path: oldName, Err: fs.ErrInvalid}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if v == nil {
		return &fs.PathError{Op: "rename", Path: oldName, Err: fs.ErrClosed}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.writable {
		return &fs.PathError{Op: "rename", Path: oldName, Err: block.ErrReadOnly}
	}

	oldParentIno, oldParentMeta, oldBase, err := v.resolveParentLocked(oldName)
	if err != nil {
		return &fs.PathError{Op: "rename", Path: oldName, Err: err}
	}
	oldIno, found, err := v.lookupDirEntry(oldParentMeta, oldBase)
	if err != nil {
		return &fs.PathError{Op: "rename", Path: oldName, Err: err}
	}
	if !found {
		return &fs.PathError{Op: "rename", Path: oldName, Err: fs.ErrNotExist}
	}
	oldMeta, err := v.readInode(oldIno)
	if err != nil {
		return &fs.PathError{Op: "rename", Path: oldName, Err: err}
	}

	newParentIno, newParentMeta, newBase, err := v.resolveParentLocked(newName)
	if err != nil {
		return &fs.PathError{Op: "rename", Path: newName, Err: err}
	}
	if oldParentIno == newParentIno && oldBase == newBase {
		return nil
	}
	if oldMeta.isDir() {
		anc, err := v.isAncestorLocked(oldIno, newParentIno)
		if err != nil {
			return &fs.PathError{Op: "rename", Path: newName, Err: err}
		}
		if anc {
			return &fs.PathError{Op: "rename", Path: newName, Err: fs.ErrInvalid}
		}
	}

	dstIno, dstFound, err := v.lookupDirEntry(newParentMeta, newBase)
	if err != nil {
		return &fs.PathError{Op: "rename", Path: newName, Err: err}
	}
	if dstFound {
		if dstIno == oldIno {
			if _, err := v.removeDirEntryLocked(&oldParentMeta, oldBase); err != nil {
				return &fs.PathError{Op: "rename", Path: oldName, Err: err}
			}
			if oldMeta.links > 1 {
				oldMeta.links--
				if err := v.writeInodeLocked(oldMeta, false, true); err != nil {
					return &fs.PathError{Op: "rename", Path: oldName, Err: err}
				}
			}
			if err := v.writeSuperblockLocked(); err != nil {
				return &fs.PathError{Op: "rename", Path: oldName, Err: err}
			}
			return v.devFlush()
		}

		dstMeta, err := v.readInode(dstIno)
		if err != nil {
			return &fs.PathError{Op: "rename", Path: newName, Err: err}
		}
		if oldMeta.isDir() != dstMeta.isDir() {
			return &fs.PathError{Op: "rename", Path: newName, Err: fs.ErrInvalid}
		}
		if dstMeta.isDir() {
			hasChildren := false
			if err := v.walkDirEntries(dstMeta, func(uint32, string, uint8) (bool, error) {
				hasChildren = true
				return true, nil
			}); err != nil {
				return &fs.PathError{Op: "rename", Path: newName, Err: err}
			}
			if hasChildren {
				return &fs.PathError{Op: "rename", Path: newName, Err: ErrNotEmpty}
			}
		}

		if err := v.replaceDirEntryInoLocked(&newParentMeta, newBase, oldIno, fileTypeForMeta(oldMeta)); err != nil {
			return &fs.PathError{Op: "rename", Path: newName, Err: err}
		}
		// Refresh oldParentMeta if same directory since replaceDirEntryInoLocked updated it.
		if oldParentIno == newParentIno {
			oldParentMeta = newParentMeta
		}
		if _, err := v.removeDirEntryLocked(&oldParentMeta, oldBase); err != nil {
			return &fs.PathError{Op: "rename", Path: oldName, Err: err}
		}
		if oldParentIno == newParentIno {
			newParentMeta = oldParentMeta
		}
		if oldMeta.isDir() {
			if oldParentIno != newParentIno {
				if err := v.setDirDotDotLocked(&oldMeta, newParentIno); err != nil {
					return &fs.PathError{Op: "rename", Path: newName, Err: err}
				}
				decrementDirLinks(&oldParentMeta)
				if err := v.writeInodeLocked(oldParentMeta, true, true); err != nil {
					return &fs.PathError{Op: "rename", Path: oldName, Err: err}
				}
				// newParentMeta gained oldMeta (+1) and lost dstMeta (-1), net 0.
			} else {
				decrementDirLinks(&newParentMeta)
				if err := v.writeInodeLocked(newParentMeta, true, true); err != nil {
					return &fs.PathError{Op: "rename", Path: newName, Err: err}
				}
			}
		}
		if dstMeta.links > 1 && !dstMeta.isDir() {
			dstMeta.links--
			if err := v.writeInodeLocked(dstMeta, false, true); err != nil {
				return &fs.PathError{Op: "rename", Path: newName, Err: err}
			}
		} else {
			if err := v.destroyInodeLocked(dstMeta); err != nil {
				return &fs.PathError{Op: "rename", Path: newName, Err: err}
			}
		}
	} else {
		if err := v.addDirEntryLocked(&newParentMeta, newBase, oldIno, fileTypeForMeta(oldMeta)); err != nil {
			return &fs.PathError{Op: "rename", Path: newName, Err: err}
		}
		if oldParentIno == newParentIno {
			oldParentMeta = newParentMeta
		}
		if _, err := v.removeDirEntryLocked(&oldParentMeta, oldBase); err != nil {
			return &fs.PathError{Op: "rename", Path: oldName, Err: err}
		}
		if oldParentIno == newParentIno {
			newParentMeta = oldParentMeta
		}
		if oldMeta.isDir() && oldParentIno != newParentIno {
			if err := v.setDirDotDotLocked(&oldMeta, newParentIno); err != nil {
				return &fs.PathError{Op: "rename", Path: newName, Err: err}
			}
			decrementDirLinks(&oldParentMeta)
			if err := v.writeInodeLocked(oldParentMeta, true, true); err != nil {
				return &fs.PathError{Op: "rename", Path: oldName, Err: err}
			}
			incrementDirLinks(&newParentMeta)
			if err := v.writeInodeLocked(newParentMeta, true, true); err != nil {
				return &fs.PathError{Op: "rename", Path: newName, Err: err}
			}
		}
	}

	if err := v.writeInodeLocked(oldMeta, false, true); err != nil {
		return &fs.PathError{Op: "rename", Path: newName, Err: err}
	}
	if err := v.writeSuperblockLocked(); err != nil {
		return &fs.PathError{Op: "rename", Path: newName, Err: err}
	}
	return v.devFlush()
}

// File is an open regular file (or read-only directory) on an ext4 Volume.
type File struct {
	vol      *Volume
	path     string
	ino      inodeMeta
	epoch    uint64
	offset   int64
	readable bool
	writable bool
	append   bool
	closed   bool
	dir      *dirFile
}

// Create opens or truncates the named file for read-write access.
func (v *Volume) Create(name string) (*File, error) {
	return v.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
}

// streamWriteBufferBytes coalesces small sequential streaming writes into
// 256 KiB (64 x 4 KiB ext4 block) chunks so OpenWriteStream does not rewrite
// inode metadata and the superblock on every small network packet (#1914).
const streamWriteBufferBytes = 256 << 10

type bufferedWriteStream struct {
	f      *File
	buf    []byte
	n      int
	closed bool
	err    error
}

func (s *bufferedWriteStream) flushBuffered() error {
	if s.n == 0 {
		return nil
	}
	if _, err := s.f.Write(s.buf[:s.n]); err != nil {
		s.err = err
		return err
	}
	s.n = 0
	return nil
}

func (s *bufferedWriteStream) Write(p []byte) (int, error) {
	if s == nil || s.closed {
		return 0, fs.ErrClosed
	}
	if s.err != nil {
		return 0, s.err
	}
	total := 0
	for len(p) > 0 {
		if s.n == 0 && len(p) >= len(s.buf) {
			n, err := s.f.Write(p)
			total += n
			if err != nil {
				s.err = err
			}
			return total, err
		}
		copied := copy(s.buf[s.n:], p)
		s.n += copied
		total += copied
		p = p[copied:]
		if s.n == len(s.buf) {
			if err := s.flushBuffered(); err != nil {
				return total - copied, err
			}
		}
	}
	return total, nil
}

func (s *bufferedWriteStream) WriteAt(p []byte, off int64) (int, error) {
	if s == nil || s.closed {
		return 0, fs.ErrClosed
	}
	if s.err != nil {
		return 0, s.err
	}
	if err := s.flushBuffered(); err != nil {
		return 0, err
	}
	n, err := s.f.WriteAt(p, off)
	if err != nil {
		s.err = err
	}
	return n, err
}

func (s *bufferedWriteStream) Sync() error {
	if s == nil || s.closed {
		return fs.ErrClosed
	}
	if err := s.flushBuffered(); err != nil {
		return err
	}
	return s.f.Sync()
}

func (s *bufferedWriteStream) Close() error {
	if s == nil || s.closed {
		return nil
	}
	s.closed = true
	flushErr := s.flushBuffered()
	closeErr := s.f.Close()
	return errors.Join(flushErr, closeErr)
}

// OpenWriteStream opens or creates the named regular file truncated to zero
// bytes for buffered sequential or offset-addressed streaming writes.
func (v *Volume) OpenWriteStream(name string) (io.WriteCloser, error) {
	f, err := v.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	return &bufferedWriteStream{f: f, buf: make([]byte, streamWriteBufferBytes)}, nil
}

// OpenFile opens the named file with POSIX-style flags and mode bits.
func (v *Volume) OpenFile(name string, flag int, perm fs.FileMode) (*File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if v == nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrClosed}
	}

	accessMode := flag & (os.O_RDONLY | os.O_WRONLY | os.O_RDWR)
	readable := accessMode == os.O_RDONLY || accessMode == os.O_RDWR
	writable := accessMode == os.O_WRONLY || accessMode == os.O_RDWR
	wantsWrite := writable || flag&(os.O_CREATE|os.O_TRUNC|os.O_APPEND) != 0

	if wantsWrite {
		v.mu.Lock()
		defer v.mu.Unlock()
		if !v.writable {
			return nil, &fs.PathError{Op: "open", Path: name, Err: block.ErrReadOnly}
		}
		if name == "." {
			return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
		}
		ino, meta, err := v.resolvePath(name)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) || flag&os.O_CREATE == 0 {
				return nil, &fs.PathError{Op: "open", Path: name, Err: err}
			}
			_, parentMeta, base, perr := v.resolveParentLocked(name)
			if perr != nil {
				return nil, &fs.PathError{Op: "open", Path: name, Err: perr}
			}
			meta, err = v.createRegularInodeWithDataLocked(&parentMeta, base, perm, nil)
			if err != nil {
				return nil, &fs.PathError{Op: "open", Path: name, Err: err}
			}
			if err := v.writeSuperblockLocked(); err != nil {
				return nil, &fs.PathError{Op: "open", Path: name, Err: err}
			}
		} else {
			if flag&os.O_CREATE != 0 && flag&os.O_EXCL != 0 {
				return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrExist}
			}
			if meta.isDir() || !meta.isReg() {
				return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
			}
			_ = ino
			if flag&os.O_TRUNC != 0 && writable {
				if err := v.truncateInodeLocked(&meta, 0); err != nil {
					return nil, &fs.PathError{Op: "open", Path: name, Err: err}
				}
			}
		}
		return &File{
			vol:      v,
			path:     name,
			ino:      meta,
			epoch:    v.inodeEpoch[meta.ino],
			readable: readable,
			writable: writable,
			append:   flag&os.O_APPEND != 0,
		}, nil
	}

	v.mu.RLock()
	defer v.mu.RUnlock()
	ino, meta, err := v.resolvePath(name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	baseName := path.Base(name)
	if name == "." {
		baseName = "."
	}
	if meta.isDir() {
		entries, err := v.readDirEntries(ino, meta)
		if err != nil {
			return nil, &fs.PathError{Op: "open", Path: name, Err: err}
		}
		return &File{
			vol:      v,
			path:     name,
			ino:      meta,
			epoch:    v.inodeEpoch[meta.ino],
			readable: true,
			dir:      &dirFile{info: meta.fileInfo(baseName), entries: entries},
		}, nil
	}
	if !meta.isReg() {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	return &File{
		vol:      v,
		path:     name,
		ino:      meta,
		epoch:    v.inodeEpoch[meta.ino],
		readable: true,
	}, nil
}

func (f *File) Stat() (fs.FileInfo, error) {
	if f == nil || f.closed {
		return nil, fs.ErrClosed
	}
	if f.dir != nil {
		return f.dir.Stat()
	}
	f.vol.mu.RLock()
	meta, err := f.vol.validateOpenInodeLocked(f.ino.ino, f.ino.generation, f.epoch)
	f.vol.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	baseName := path.Base(f.path)
	if f.path == "." {
		baseName = "."
	}
	return meta.fileInfo(baseName), nil
}

func (f *File) ReadDir(n int) ([]fs.DirEntry, error) {
	if f == nil || f.closed {
		return nil, fs.ErrClosed
	}
	if f.dir == nil {
		return nil, fs.ErrInvalid
	}
	return f.dir.ReadDir(n)
}

func (f *File) Read(p []byte) (int, error) {
	if f == nil || f.closed {
		return 0, fs.ErrClosed
	}
	if f.dir != nil || !f.readable {
		return 0, &fs.PathError{Op: "read", Path: f.path, Err: fs.ErrInvalid}
	}
	f.vol.mu.RLock()
	meta, err := f.vol.validateOpenInodeLocked(f.ino.ino, f.ino.generation, f.epoch)
	if err != nil {
		f.vol.mu.RUnlock()
		return 0, &fs.PathError{Op: "read", Path: f.path, Err: err}
	}
	f.ino = meta
	if len(p) == 0 {
		f.vol.mu.RUnlock()
		if uint64(f.offset) >= meta.size {
			return 0, io.EOF
		}
		return 0, nil
	}
	n, err := f.vol.readInodeBytes(meta, uint64(f.offset), p)
	f.vol.mu.RUnlock()
	f.offset += int64(n)
	if err == nil && uint64(f.offset) >= meta.size && n == 0 {
		return 0, io.EOF
	}
	return n, err
}

func (f *File) ReadAt(p []byte, off int64) (int, error) {
	if f == nil || f.closed {
		return 0, fs.ErrClosed
	}
	if f.dir != nil || !f.readable || off < 0 {
		return 0, &fs.PathError{Op: "readat", Path: f.path, Err: fs.ErrInvalid}
	}
	f.vol.mu.RLock()
	meta, err := f.vol.validateOpenInodeLocked(f.ino.ino, f.ino.generation, f.epoch)
	if err != nil {
		f.vol.mu.RUnlock()
		return 0, &fs.PathError{Op: "readat", Path: f.path, Err: err}
	}
	f.ino = meta
	if len(p) == 0 {
		f.vol.mu.RUnlock()
		if uint64(off) >= meta.size {
			return 0, io.EOF
		}
		return 0, nil
	}
	if uint64(off) >= meta.size {
		f.vol.mu.RUnlock()
		return 0, io.EOF
	}
	n, err := f.vol.readInodeBytes(meta, uint64(off), p)
	f.vol.mu.RUnlock()
	if err == nil && n < len(p) {
		return n, io.EOF
	}
	return n, err
}

func (f *File) Write(p []byte) (int, error) {
	if f == nil || f.closed {
		return 0, fs.ErrClosed
	}
	if f.dir != nil || !f.writable {
		return 0, &fs.PathError{Op: "write", Path: f.path, Err: fs.ErrPermission}
	}
	f.vol.mu.Lock()
	defer f.vol.mu.Unlock()
	if !f.vol.writable {
		return 0, &fs.PathError{Op: "write", Path: f.path, Err: block.ErrReadOnly}
	}
	meta, err := f.vol.validateOpenInodeLocked(f.ino.ino, f.ino.generation, f.epoch)
	if err != nil {
		return 0, &fs.PathError{Op: "write", Path: f.path, Err: err}
	}
	if f.append {
		f.offset = int64(meta.size)
	}
	if err := f.vol.writeInodeBytesLocked(&meta, uint64(f.offset), p); err != nil {
		return 0, &fs.PathError{Op: "write", Path: f.path, Err: err}
	}
	f.ino = meta
	f.offset += int64(len(p))
	return len(p), nil
}

func (f *File) WriteAt(p []byte, off int64) (int, error) {
	if f == nil || f.closed {
		return 0, fs.ErrClosed
	}
	if f.dir != nil || !f.writable {
		return 0, &fs.PathError{Op: "writeat", Path: f.path, Err: fs.ErrPermission}
	}
	if off < 0 {
		return 0, &fs.PathError{Op: "writeat", Path: f.path, Err: fs.ErrInvalid}
	}
	f.vol.mu.Lock()
	defer f.vol.mu.Unlock()
	if !f.vol.writable {
		return 0, &fs.PathError{Op: "writeat", Path: f.path, Err: block.ErrReadOnly}
	}
	meta, err := f.vol.validateOpenInodeLocked(f.ino.ino, f.ino.generation, f.epoch)
	if err != nil {
		return 0, &fs.PathError{Op: "writeat", Path: f.path, Err: err}
	}
	if err := f.vol.writeInodeBytesLocked(&meta, uint64(off), p); err != nil {
		return 0, &fs.PathError{Op: "writeat", Path: f.path, Err: err}
	}
	f.ino = meta
	return len(p), nil
}

func (f *File) Seek(offset int64, whence int) (int64, error) {
	if f == nil || f.closed {
		return 0, fs.ErrClosed
	}
	if f.dir != nil {
		return 0, fs.ErrInvalid
	}
	var base int64
	switch whence {
	case io.SeekStart:
		base = 0
	case io.SeekCurrent:
		base = f.offset
	case io.SeekEnd:
		f.vol.mu.RLock()
		meta, err := f.vol.validateOpenInodeLocked(f.ino.ino, f.ino.generation, f.epoch)
		f.vol.mu.RUnlock()
		if err != nil {
			return 0, err
		}
		f.ino = meta
		base = int64(meta.size)
	default:
		return 0, fs.ErrInvalid
	}
	next := base + offset
	if next < 0 {
		return 0, fs.ErrInvalid
	}
	f.offset = next
	return next, nil
}

func (f *File) Truncate(size int64) error {
	if f == nil || f.closed {
		return fs.ErrClosed
	}
	if f.dir != nil || !f.writable {
		return &fs.PathError{Op: "truncate", Path: f.path, Err: fs.ErrPermission}
	}
	if size < 0 {
		return &fs.PathError{Op: "truncate", Path: f.path, Err: fs.ErrInvalid}
	}
	f.vol.mu.Lock()
	defer f.vol.mu.Unlock()
	if !f.vol.writable {
		return &fs.PathError{Op: "truncate", Path: f.path, Err: block.ErrReadOnly}
	}
	meta, err := f.vol.validateOpenInodeLocked(f.ino.ino, f.ino.generation, f.epoch)
	if err != nil {
		return &fs.PathError{Op: "truncate", Path: f.path, Err: err}
	}
	if err := f.vol.truncateInodeLocked(&meta, uint64(size)); err != nil {
		return &fs.PathError{Op: "truncate", Path: f.path, Err: err}
	}
	f.ino = meta
	return nil
}

func (f *File) Sync() error {
	if f == nil || f.closed {
		return fs.ErrClosed
	}
	if !f.writable {
		return nil
	}
	return f.vol.Flush()
}

func (f *File) Close() error {
	if f == nil || f.closed {
		return nil
	}
	f.closed = true
	if f.dir != nil {
		return f.dir.Close()
	}
	if f.writable {
		return f.vol.Flush()
	}
	return nil
}
