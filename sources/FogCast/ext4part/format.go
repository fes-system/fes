package ext4part

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"time"
)

const (
	ext4BlockSize       uint32 = 4096
	ext4LogBlockSize    uint32 = 2
	ext4BlocksPerGroup  uint32 = 32768
	ext4InodeSize       uint32 = 256
	ext4ExtraIsize      uint16 = 32
	ext4DescSize        uint32 = 64
	ext4FirstIno        uint32 = 11
	ext4RootIno         uint32 = 2
	ext4LostFoundIno    uint32 = 11
	ext4JournalIno      uint32 = 8
	jbd2Magic           uint32 = 0xC03B3998
	jbd2SuperblockV2    uint32 = 4
	maxJournalBlocks    uint64 = 16384 // 64 MiB
	journalZeroBlocks   uint64 = 32    // blocks per write while zeroing the journal
	ext4ExtentMagic     uint16 = 0xF30A
	ext4DirTailSize            = 12
	ext4DirFTDir               = byte(2)
	ext4DirFTDirCsum           = byte(0xDE)
	ext4FlagSignedHash  uint32 = 0x0001
	ext4ValidFS         uint16 = 0x0001
	ext4ErrorsContinue  uint16 = 0x0001
	ext4InodeExtents    uint32 = 0x00080000
	ext4BGInodeUninit   uint16 = 0x0001
	ext4BGBlockUninit   uint16 = 0x0002
	ext4BGInodeZeroed   uint16 = 0x0004
	ext4CompatJournal   uint32 = 0x0004
	ext4CompatExtAttr   uint32 = 0x0008
	ext4CompatDirIndex  uint32 = 0x0020
	ext4IncompatFileTyp uint32 = 0x0002
	ext4IncompatExtents uint32 = 0x0040
	ext4Incompat64Bit   uint32 = 0x0080
	ext4RoSparseSuper   uint32 = 0x0001
	ext4RoLargeFile     uint32 = 0x0002
	ext4RoHugeFile      uint32 = 0x0008
	ext4RoDirNlink      uint32 = 0x0020
	ext4RoExtraIsize    uint32 = 0x0040
	ext4RoMetadataCsum  uint32 = 0x0400
)

var castagnoliTable = crc32.MakeTable(crc32.Castagnoli)

func crc32cRaw(crc uint32, p []byte) uint32 {
	return ^crc32.Update(^crc, castagnoliTable, p)
}

func crc32cWithInoGen(seed, ino, gen uint32, data []byte) uint32 {
	var hdr [8]byte
	binary.LittleEndian.PutUint32(hdr[0:4], ino)
	binary.LittleEndian.PutUint32(hdr[4:8], gen)
	c := crc32cRaw(seed, hdr[:])
	return crc32cRaw(c, data)
}

// FormatOptions configures ext4 filesystem creation in FormatExt4.
type FormatOptions struct {
	Label string
	UUID  [16]byte
	Now   time.Time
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

func groupHasSuper(group uint32) bool {
	return group == 0 || group == 1 || isPowerOf(group, 3) || isPowerOf(group, 5) || isPowerOf(group, 7)
}

// journalBlocks is the journal size for a filesystem of blocks 4 KiB blocks. It
// follows mke2fs up to 64 MiB and stops there: the whole journal is zeroed
// while a new card starts for the first time, and mke2fs would take 256 MiB on
// a 64 GB card.
func journalBlocks(blocks uint64) uint64 {
	switch {
	case blocks < 2048:
		return 0
	case blocks < 32768:
		return 1024
	case blocks < 256*1024:
		return 4096
	case blocks < 512*1024:
		return 8192
	default:
		return maxJournalBlocks
	}
}

// FormatExt4 writes a clean 4 KiB-block ext4 filesystem across dev (a partition slice).
// The filesystem has an internal journal, so that a power cut while Linux
// writes cannot leave half-written directories behind; only a filesystem below
// 8 MiB has none. Every journal block is written: what the card held before
// must never look like a transaction to replay.
func FormatExt4(dev SectorDevice, opts FormatOptions) error {
	if dev == nil {
		return errors.New("ext4part: device required")
	}
	sectorsPerBlk := uint64(ext4BlockSize) / SectorSize
	blocksCount := dev.SectorCount() / sectorsPerBlk
	if blocksCount < 1024 {
		return errors.New("ext4part: partition too small for ext4 format")
	}

	label := opts.Label
	if label == "" {
		label = DefaultLabel
	}
	if len(label) > ext4LabelLength {
		return fmt.Errorf("ext4part: label %q exceeds %d bytes", label, ext4LabelLength)
	}

	uuid := opts.UUID
	if uuid == ([16]byte{}) {
		if _, err := rand.Read(uuid[:]); err != nil {
			return fmt.Errorf("ext4part: generate UUID: %w", err)
		}
		uuid[6] = (uuid[6] & 0x0F) | 0x40
		uuid[8] = (uuid[8] & 0x3F) | 0x80
	}
	csumSeed := crc32cRaw(^uint32(0), uuid[:])

	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowUnix := uint32(0)
	if sec := now.Unix(); sec > 0 {
		nowUnix = uint32(sec)
	}

	inodesPerGroup := uint32(8192)
	if blocksCount < uint64(ext4BlocksPerGroup) {
		scaled := uint32((blocksCount / 4 / 32) * 32)
		if scaled < 128 {
			scaled = 128
		}
		if scaled < inodesPerGroup {
			inodesPerGroup = scaled
		}
	}
	inodesPerBlk := ext4BlockSize / ext4InodeSize
	itableBlocks := uint64((inodesPerGroup + inodesPerBlk - 1) / inodesPerBlk)

	var groupCount uint32
	var gdtBlocks uint64
	for {
		gc64 := (blocksCount + uint64(ext4BlocksPerGroup) - 1) / uint64(ext4BlocksPerGroup)
		if gc64 == 0 || gc64 > 1<<31 {
			return errors.New("ext4part: unsupported group count")
		}
		groupCount = uint32(gc64)
		gdtBlocks = (uint64(groupCount)*uint64(ext4DescSize) + uint64(ext4BlockSize) - 1) / uint64(ext4BlockSize)
		last := groupCount - 1
		lastStart := uint64(last) * uint64(ext4BlocksPerGroup)
		lastLen := blocksCount - lastStart
		lastOverhead := uint64(2) + itableBlocks
		if groupHasSuper(last) {
			lastOverhead += 1 + gdtBlocks
		}
		if lastLen >= lastOverhead+16 {
			break
		}
		if groupCount <= 1 {
			return errors.New("ext4part: partition too small for group 0 metadata")
		}
		blocksCount = lastStart
	}

	// Verify group 0 can hold GDT + bitmaps + inode table + 2 initial directory blocks.
	if uint64(ext4BlocksPerGroup) <= 1+gdtBlocks+2+itableBlocks+16 {
		return errors.New("ext4part: GDT exceeds group 0 capacity")
	}

	// The journal is one extent in group 0, after the two initial directories.
	journalLen := journalBlocks(blocksCount)
	journalStart := 1 + gdtBlocks + 2 + itableBlocks + 2
	if room := min(blocksCount, uint64(ext4BlocksPerGroup)); journalStart+journalLen+16 > room {
		return errors.New("ext4part: journal does not fit in group 0")
	}

	writeBlock := func(blk uint64, data []byte) error {
		if len(data) != int(ext4BlockSize) {
			return errors.New("ext4part: invalid block buffer size")
		}
		return dev.WriteSectors(blk*sectorsPerBlk, data)
	}

	// Build group descriptors and count total free blocks.
	gdt := make([]byte, gdtBlocks*uint64(ext4BlockSize))
	var totalFreeBlocks uint64
	var rootDirBlk, lostFoundBlk uint64
	var lastPartialBmp []byte
	var lastPartialBmpBlk uint64

	for g := uint32(0); g < groupCount; g++ {
		groupFirst := uint64(g) * uint64(ext4BlocksPerGroup)
		groupLen := uint64(ext4BlocksPerGroup)
		if rem := blocksCount - groupFirst; rem < groupLen {
			groupLen = rem
		}
		overhead := uint64(0)
		if groupHasSuper(g) {
			overhead = 1 + gdtBlocks
		}
		blkBmp := groupFirst + overhead
		inoBmp := groupFirst + overhead + 1
		inoTbl := groupFirst + overhead + 2
		usedBlocks := overhead + 2 + itableBlocks
		freeInodes := inodesPerGroup
		usedDirs := uint32(0)
		flags := ext4BGInodeUninit | ext4BGBlockUninit
		itableUnused := inodesPerGroup
		if g == 0 {
			rootDirBlk = groupFirst + usedBlocks
			lostFoundBlk = groupFirst + usedBlocks + 1
			usedBlocks += 2 + journalLen
			freeInodes -= ext4LostFoundIno
			usedDirs = 2
			flags = ext4BGInodeZeroed
			itableUnused = inodesPerGroup - ext4LostFoundIno
		} else if g == groupCount-1 && groupLen < uint64(ext4BlocksPerGroup) {
			flags &^= ext4BGBlockUninit
			lastPartialBmpBlk = blkBmp
			lastPartialBmp = make([]byte, ext4BlockSize)
			for i := range lastPartialBmp {
				lastPartialBmp[i] = 0xFF
			}
			for b := usedBlocks; b < groupLen; b++ {
				lastPartialBmp[b/8] &^= 1 << (b % 8)
			}
		}
		if usedBlocks > groupLen {
			return fmt.Errorf("ext4part: group %d metadata exceeds group length", g)
		}
		freeBlks := uint32(groupLen - usedBlocks)
		totalFreeBlocks += uint64(freeBlks)

		desc := gdt[uint64(g)*uint64(ext4DescSize) : uint64(g+1)*uint64(ext4DescSize)]
		binary.LittleEndian.PutUint32(desc[0x00:0x04], uint32(blkBmp))
		binary.LittleEndian.PutUint32(desc[0x20:0x24], uint32(blkBmp>>32))
		binary.LittleEndian.PutUint32(desc[0x04:0x08], uint32(inoBmp))
		binary.LittleEndian.PutUint32(desc[0x24:0x28], uint32(inoBmp>>32))
		binary.LittleEndian.PutUint32(desc[0x08:0x0C], uint32(inoTbl))
		binary.LittleEndian.PutUint32(desc[0x28:0x2C], uint32(inoTbl>>32))
		binary.LittleEndian.PutUint16(desc[0x0C:0x0E], uint16(freeBlks))
		binary.LittleEndian.PutUint16(desc[0x2C:0x2E], uint16(freeBlks>>16))
		binary.LittleEndian.PutUint16(desc[0x0E:0x10], uint16(freeInodes))
		binary.LittleEndian.PutUint16(desc[0x2E:0x30], uint16(freeInodes>>16))
		binary.LittleEndian.PutUint16(desc[0x10:0x12], uint16(usedDirs))
		binary.LittleEndian.PutUint16(desc[0x30:0x32], uint16(usedDirs>>16))
		binary.LittleEndian.PutUint16(desc[0x12:0x14], flags)
		binary.LittleEndian.PutUint16(desc[0x1C:0x1E], uint16(itableUnused))
		binary.LittleEndian.PutUint16(desc[0x3C:0x3E], uint16(itableUnused>>16))
		if g == groupCount-1 && lastPartialBmp != nil {
			cs := crc32cRaw(csumSeed, lastPartialBmp[:(ext4BlocksPerGroup+7)/8])
			binary.LittleEndian.PutUint16(desc[0x18:0x1A], uint16(cs))
			binary.LittleEndian.PutUint16(desc[0x38:0x3A], uint16(cs>>16))
		}
	}

	totalInodes := uint64(groupCount) * uint64(inodesPerGroup)
	if totalInodes > 0xFFFFFFFF {
		return errors.New("ext4part: inode count exceeds 32-bit superblock limit")
	}

	// Build primary superblock.
	sb := make([]byte, 1024)
	binary.LittleEndian.PutUint32(sb[0x00:0x04], uint32(totalInodes))
	binary.LittleEndian.PutUint32(sb[0x04:0x08], uint32(blocksCount))
	binary.LittleEndian.PutUint32(sb[0x0C:0x10], uint32(totalFreeBlocks))
	binary.LittleEndian.PutUint32(sb[0x10:0x14], uint32(totalInodes)-ext4LostFoundIno)
	binary.LittleEndian.PutUint32(sb[0x14:0x18], 0) // s_first_data_block
	binary.LittleEndian.PutUint32(sb[0x18:0x1C], ext4LogBlockSize)
	binary.LittleEndian.PutUint32(sb[0x1C:0x20], ext4LogBlockSize)
	binary.LittleEndian.PutUint32(sb[0x20:0x24], ext4BlocksPerGroup)
	binary.LittleEndian.PutUint32(sb[0x24:0x28], ext4BlocksPerGroup)
	binary.LittleEndian.PutUint32(sb[0x28:0x2C], inodesPerGroup)
	binary.LittleEndian.PutUint32(sb[0x30:0x34], nowUnix)
	binary.LittleEndian.PutUint16(sb[0x36:0x38], 0xFFFF)
	binary.LittleEndian.PutUint16(sb[0x38:0x3A], ext4SuperMagic)
	binary.LittleEndian.PutUint16(sb[0x3A:0x3C], ext4ValidFS)
	binary.LittleEndian.PutUint16(sb[0x3C:0x3E], ext4ErrorsContinue)
	binary.LittleEndian.PutUint32(sb[0x40:0x44], nowUnix)
	binary.LittleEndian.PutUint32(sb[0x4C:0x50], 1)
	binary.LittleEndian.PutUint32(sb[0x54:0x58], ext4FirstIno)
	binary.LittleEndian.PutUint16(sb[0x58:0x5A], uint16(ext4InodeSize))
	binary.LittleEndian.PutUint32(sb[0x5C:0x60], ext4CompatExtAttr|ext4CompatDirIndex)
	binary.LittleEndian.PutUint32(sb[0x60:0x64], ext4IncompatFileTyp|ext4IncompatExtents|ext4Incompat64Bit)
	binary.LittleEndian.PutUint32(sb[0x64:0x68], ext4RoSparseSuper|ext4RoLargeFile|ext4RoHugeFile|ext4RoDirNlink|ext4RoExtraIsize|ext4RoMetadataCsum)
	copy(sb[0x68:0x78], uuid[:])
	copy(sb[0x78:0x88], label)
	binary.LittleEndian.PutUint16(sb[0xFE:0x100], uint16(ext4DescSize))
	binary.LittleEndian.PutUint32(sb[0x108:0x10C], nowUnix)
	binary.LittleEndian.PutUint32(sb[0x150:0x154], uint32(blocksCount>>32))
	binary.LittleEndian.PutUint32(sb[0x158:0x15C], uint32(totalFreeBlocks>>32))
	binary.LittleEndian.PutUint16(sb[0x15C:0x15E], ext4ExtraIsize)
	binary.LittleEndian.PutUint16(sb[0x15E:0x160], ext4ExtraIsize)
	binary.LittleEndian.PutUint32(sb[0x160:0x164], ext4FlagSignedHash)
	sb[0x175] = 1 // CRC32C

	// Build group 0 block & inode bitmaps and record their checksums in GDT[0].
	g0Len := uint64(ext4BlocksPerGroup)
	if blocksCount < g0Len {
		g0Len = blocksCount
	}
	g0Used := journalStart + journalLen
	blkBmp0 := make([]byte, ext4BlockSize)
	for i := range blkBmp0 {
		blkBmp0[i] = 0xFF
	}
	for b := uint64(0); b < g0Len; b++ {
		if b >= g0Used {
			blkBmp0[b/8] &^= 1 << (b % 8)
		}
	}
	blkBmpCsum := crc32cRaw(csumSeed, blkBmp0[:(ext4BlocksPerGroup+7)/8])

	inoBmp0 := make([]byte, ext4BlockSize)
	for i := range inoBmp0 {
		inoBmp0[i] = 0xFF
	}
	for idx := uint32(0); idx < inodesPerGroup; idx++ {
		if idx >= ext4LostFoundIno {
			inoBmp0[idx/8] &^= 1 << (idx % 8)
		}
	}
	inoBmpCsum := crc32cRaw(csumSeed, inoBmp0[:(inodesPerGroup+7)/8])

	desc0 := gdt[:ext4DescSize]
	binary.LittleEndian.PutUint16(desc0[0x18:0x1A], uint16(blkBmpCsum))
	binary.LittleEndian.PutUint16(desc0[0x38:0x3A], uint16(blkBmpCsum>>16))
	binary.LittleEndian.PutUint16(desc0[0x1A:0x1C], uint16(inoBmpCsum))
	binary.LittleEndian.PutUint16(desc0[0x3A:0x3C], uint16(inoBmpCsum>>16))

	// Finalize all group descriptor CRC32C checksums.
	for g := uint32(0); g < groupCount; g++ {
		desc := gdt[uint64(g)*uint64(ext4DescSize) : uint64(g+1)*uint64(ext4DescSize)]
		binary.LittleEndian.PutUint16(desc[0x1E:0x20], 0)
		var gbuf [4]byte
		binary.LittleEndian.PutUint32(gbuf[:], g)
		c := crc32cRaw(csumSeed, gbuf[:])
		c = crc32cRaw(c, desc)
		binary.LittleEndian.PutUint16(desc[0x1E:0x20], uint16(c))
	}

	// Write group 0 block bitmap and inode bitmap, and any partial last group's block bitmap.
	if err := writeBlock(1+gdtBlocks, blkBmp0); err != nil {
		return err
	}
	if err := writeBlock(1+gdtBlocks+1, inoBmp0); err != nil {
		return err
	}
	if lastPartialBmp != nil {
		if err := writeBlock(lastPartialBmpBlk, lastPartialBmp); err != nil {
			return err
		}
	}

	// Zero group 0 inode table and populate inode 2 (/) and inode 11 (lost+found).
	itableStart := 1 + gdtBlocks + 2
	zeroBlk := make([]byte, ext4BlockSize)
	firstITBlock := make([]byte, ext4BlockSize)
	writeInode := func(dst []byte, ino uint32, mode uint16, links uint16, dataBlk, blocks uint64) {
		binary.LittleEndian.PutUint16(dst[0x00:0x02], mode)
		binary.LittleEndian.PutUint32(dst[0x04:0x08], uint32(blocks)*ext4BlockSize)
		binary.LittleEndian.PutUint32(dst[0x08:0x0C], nowUnix)
		binary.LittleEndian.PutUint32(dst[0x0C:0x10], nowUnix)
		binary.LittleEndian.PutUint32(dst[0x10:0x14], nowUnix)
		binary.LittleEndian.PutUint16(dst[0x1A:0x1C], links)
		binary.LittleEndian.PutUint32(dst[0x1C:0x20], uint32(blocks*sectorsPerBlk))
		binary.LittleEndian.PutUint32(dst[0x20:0x24], ext4InodeExtents)
		// Extent header + 1 extent covering logical blocks 0.. -> dataBlk..
		binary.LittleEndian.PutUint16(dst[0x28:0x2A], ext4ExtentMagic)
		binary.LittleEndian.PutUint16(dst[0x2A:0x2C], 1)
		binary.LittleEndian.PutUint16(dst[0x2C:0x2E], 4)
		binary.LittleEndian.PutUint16(dst[0x2E:0x30], 0)
		binary.LittleEndian.PutUint32(dst[0x34:0x38], 0)
		binary.LittleEndian.PutUint16(dst[0x38:0x3A], uint16(blocks))
		binary.LittleEndian.PutUint16(dst[0x3A:0x3C], uint16(dataBlk>>32))
		binary.LittleEndian.PutUint32(dst[0x3C:0x40], uint32(dataBlk))
		binary.LittleEndian.PutUint16(dst[0x80:0x82], ext4ExtraIsize)
		binary.LittleEndian.PutUint32(dst[0x90:0x94], nowUnix)
		c := crc32cWithInoGen(csumSeed, ino, 0, dst)
		binary.LittleEndian.PutUint16(dst[0x7C:0x7E], uint16(c))
		binary.LittleEndian.PutUint16(dst[0x82:0x84], uint16(c>>16))
	}
	writeInode(firstITBlock[(ext4RootIno-1)*ext4InodeSize:ext4RootIno*ext4InodeSize], ext4RootIno, 0x41ED, 3, rootDirBlk, 1)
	writeInode(firstITBlock[(ext4LostFoundIno-1)*ext4InodeSize:ext4LostFoundIno*ext4InodeSize], ext4LostFoundIno, 0x41C0, 2, lostFoundBlk, 1)
	if journalLen > 0 {
		inode := firstITBlock[(ext4JournalIno-1)*ext4InodeSize : ext4JournalIno*ext4InodeSize]
		writeInode(inode, ext4JournalIno, 0x8180, 1, journalStart, journalLen)
		binary.LittleEndian.PutUint32(sb[0x5C:0x60], binary.LittleEndian.Uint32(sb[0x5C:0x60])|ext4CompatJournal)
		binary.LittleEndian.PutUint32(sb[0xE0:0xE4], ext4JournalIno)
		// Copy of the journal inode's block map and size, for e2fsck.
		sb[0xFD] = 1
		copy(sb[0x10C:0x148], inode[0x28:0x64])
		copy(sb[0x14C:0x150], inode[0x04:0x08])
	}
	if err := writeBlock(itableStart, firstITBlock); err != nil {
		return err
	}
	for off := uint64(1); off < itableBlocks; off++ {
		if err := writeBlock(itableStart+off, zeroBlk); err != nil {
			return err
		}
	}

	// Write an empty journal: a clean version 2 superblock, then zeros.
	if journalLen > 0 {
		zeros := make([]byte, journalZeroBlocks*uint64(ext4BlockSize))
		for off := uint64(0); off < journalLen; off += journalZeroBlocks {
			n := min(journalZeroBlocks, journalLen-off)
			if err := dev.WriteSectors((journalStart+off)*sectorsPerBlk, zeros[:n*uint64(ext4BlockSize)]); err != nil {
				return err
			}
		}
		jsb := make([]byte, ext4BlockSize)
		binary.BigEndian.PutUint32(jsb[0x00:0x04], jbd2Magic)
		binary.BigEndian.PutUint32(jsb[0x04:0x08], jbd2SuperblockV2)
		binary.BigEndian.PutUint32(jsb[0x0C:0x10], ext4BlockSize)
		binary.BigEndian.PutUint32(jsb[0x10:0x14], uint32(journalLen))
		binary.BigEndian.PutUint32(jsb[0x14:0x18], 1) // first block of the log
		binary.BigEndian.PutUint32(jsb[0x18:0x1C], 1) // first sequence number; s_start stays 0: clean
		binary.BigEndian.PutUint32(jsb[0x40:0x44], 1) // one filesystem uses it
		if err := writeBlock(journalStart, jsb); err != nil {
			return err
		}
	}

	// Write root and lost+found directory blocks with CRC32C tails.
	putDirEntry := func(blk []byte, pos int, ino uint32, recLen uint16, name string) int {
		binary.LittleEndian.PutUint32(blk[pos:pos+4], ino)
		binary.LittleEndian.PutUint16(blk[pos+4:pos+6], recLen)
		blk[pos+6] = byte(len(name))
		blk[pos+7] = ext4DirFTDir
		copy(blk[pos+8:pos+8+len(name)], name)
		return pos + int(recLen)
	}
	finalizeDirTail := func(dirIno uint32, blk []byte) {
		tailOff := len(blk) - ext4DirTailSize
		binary.LittleEndian.PutUint32(blk[tailOff:tailOff+4], 0)
		binary.LittleEndian.PutUint16(blk[tailOff+4:tailOff+6], ext4DirTailSize)
		blk[tailOff+6] = 0
		blk[tailOff+7] = ext4DirFTDirCsum
		c := crc32cWithInoGen(csumSeed, dirIno, 0, blk[:tailOff])
		binary.LittleEndian.PutUint32(blk[tailOff+8:tailOff+12], c)
	}

	usableDirBytes := int(ext4BlockSize) - ext4DirTailSize
	rootBlk := make([]byte, ext4BlockSize)
	p := putDirEntry(rootBlk, 0, ext4RootIno, 12, ".")
	p = putDirEntry(rootBlk, p, ext4RootIno, 12, "..")
	putDirEntry(rootBlk, p, ext4LostFoundIno, uint16(usableDirBytes-p), "lost+found")
	finalizeDirTail(ext4RootIno, rootBlk)
	if err := writeBlock(rootDirBlk, rootBlk); err != nil {
		return err
	}

	lfBlk := make([]byte, ext4BlockSize)
	p = putDirEntry(lfBlk, 0, ext4LostFoundIno, 12, ".")
	putDirEntry(lfBlk, p, ext4RootIno, uint16(usableDirBytes-p), "..")
	finalizeDirTail(ext4LostFoundIno, lfBlk)
	if err := writeBlock(lostFoundBlk, lfBlk); err != nil {
		return err
	}

	// Write primary and sparse backup superblocks + GDT copies.
	for g := uint32(0); g < groupCount; g++ {
		if !groupHasSuper(g) {
			continue
		}
		groupFirst := uint64(g) * uint64(ext4BlocksPerGroup)
		sbBlk := make([]byte, ext4BlockSize)
		sbCopy := append([]byte(nil), sb...)
		binary.LittleEndian.PutUint16(sbCopy[0x5A:0x5C], uint16(g))
		binary.LittleEndian.PutUint32(sbCopy[0x3FC:0x400], crc32cRaw(^uint32(0), sbCopy[:0x3FC]))
		if g == 0 {
			copy(sbBlk[1024:2048], sbCopy)
		} else {
			copy(sbBlk[:1024], sbCopy)
		}
		if err := writeBlock(groupFirst, sbBlk); err != nil {
			return err
		}
		for gb := uint64(0); gb < gdtBlocks; gb++ {
			chunk := gdt[gb*uint64(ext4BlockSize) : (gb+1)*uint64(ext4BlockSize)]
			if err := writeBlock(groupFirst+1+gb, chunk); err != nil {
				return err
			}
		}
	}

	return dev.Flush()
}
