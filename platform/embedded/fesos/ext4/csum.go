// SPDX-License-Identifier: GPL-3.0-or-later

package ext4

import (
	"encoding/binary"
	"hash/crc32"
)

var castagnoliTable = crc32.MakeTable(crc32.Castagnoli)

// crc32cRaw computes ext4's uninverted CRC32C (Castagnoli) starting from crc.
// Go's crc32.Update inverts on entry and exit, so ^crc32.Update(^crc, ...)
// yields the exact uninverted CRC32C used by Linux ext4 and e2fsprogs.
func crc32cRaw(crc uint32, p []byte) uint32 {
	return ^crc32.Update(^crc, castagnoliTable, p)
}

func crc32cWithInoGen(seed, ino uint32, gen uint32, data []byte) uint32 {
	var hdr [8]byte
	binary.LittleEndian.PutUint32(hdr[0:4], ino)
	binary.LittleEndian.PutUint32(hdr[4:8], gen)
	c := crc32cRaw(seed, hdr[:])
	return crc32cRaw(c, data)
}

func superblockChecksum(sb []byte) uint32 {
	return crc32cRaw(^uint32(0), sb[:0x3FC])
}

func (v *Volume) updateGroupDescChecksums(group uint32, desc []byte) {
	if !v.csumEnabled {
		return
	}
	binary.LittleEndian.PutUint16(desc[0x1E:0x20], 0)
	var gbuf [4]byte
	binary.LittleEndian.PutUint32(gbuf[:], group)
	c := crc32cRaw(v.csumSeed, gbuf[:])
	c = crc32cRaw(c, desc[:v.descSize])
	binary.LittleEndian.PutUint16(desc[0x1E:0x20], uint16(c))
}

func (v *Volume) setBlockBitmapChecksum(desc, bitmap []byte) {
	if !v.csumEnabled {
		return
	}
	byteLen := (int(v.blocksPerGroup) + 7) / 8
	if byteLen > len(bitmap) {
		byteLen = len(bitmap)
	}
	c := crc32cRaw(v.csumSeed, bitmap[:byteLen])
	binary.LittleEndian.PutUint16(desc[0x18:0x1A], uint16(c))
	if v.descSize >= 64 {
		binary.LittleEndian.PutUint16(desc[0x38:0x3A], uint16(c>>16))
	}
}

func (v *Volume) setInodeBitmapChecksum(desc, bitmap []byte) {
	if !v.csumEnabled {
		return
	}
	byteLen := (int(v.inodesPerGroup) + 7) / 8
	if byteLen > len(bitmap) {
		byteLen = len(bitmap)
	}
	c := crc32cRaw(v.csumSeed, bitmap[:byteLen])
	binary.LittleEndian.PutUint16(desc[0x1A:0x1C], uint16(c))
	if v.descSize >= 64 {
		binary.LittleEndian.PutUint16(desc[0x3A:0x3C], uint16(c>>16))
	}
}

func (v *Volume) updateInodeChecksum(ino uint32, raw []byte) {
	if !v.csumEnabled {
		return
	}
	binary.LittleEndian.PutUint16(raw[0x7C:0x7E], 0)
	hasHi := false
	if len(raw) >= 132 {
		extraIsize := binary.LittleEndian.Uint16(raw[0x80:0x82])
		if extraIsize >= 4 && 128+int(extraIsize) <= len(raw) {
			hasHi = true
			binary.LittleEndian.PutUint16(raw[0x82:0x84], 0)
		}
	}
	gen := binary.LittleEndian.Uint32(raw[0x64:0x68])
	c := crc32cWithInoGen(v.csumSeed, ino, gen, raw)
	binary.LittleEndian.PutUint16(raw[0x7C:0x7E], uint16(c))
	if hasHi {
		binary.LittleEndian.PutUint16(raw[0x82:0x84], uint16(c>>16))
	}
}

func (v *Volume) updateDirTailChecksum(dirIno, dirGen uint32, blk []byte) {
	if !v.csumEnabled {
		return
	}
	tailOff := len(blk) - dirEntryTailSize
	binary.LittleEndian.PutUint32(blk[tailOff:tailOff+4], 0)
	binary.LittleEndian.PutUint16(blk[tailOff+4:tailOff+6], dirEntryTailSize)
	blk[tailOff+6] = 0
	blk[tailOff+7] = dirFTDirCsum
	c := crc32cWithInoGen(v.csumSeed, dirIno, dirGen, blk[:tailOff])
	binary.LittleEndian.PutUint32(blk[tailOff+8:tailOff+12], c)
}

func (v *Volume) updateExtentTailChecksum(ino, gen uint32, blk []byte) {
	if !v.csumEnabled {
		return
	}
	maxEntries := int(binary.LittleEndian.Uint16(blk[4:6]))
	tailOff := 12 + maxEntries*12
	if tailOff+4 > len(blk) {
		return
	}
	c := crc32cWithInoGen(v.csumSeed, ino, gen, blk[:tailOff])
	binary.LittleEndian.PutUint32(blk[tailOff:tailOff+4], c)
}
