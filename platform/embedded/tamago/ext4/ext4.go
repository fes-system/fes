// SPDX-License-Identifier: GPL-3.0-or-later

// Package ext4 implements a read-only ext4 filesystem reader over fixed-sector
// block.Device storage. It performs no journal replay and never writes to storage;
// dirty filesystems (INCOMPAT_RECOVER) fail closed unless AllowDirtyJournal is set.
package ext4

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
)

var (
	// ErrCorrupt indicates malformed or out-of-bounds ext4 on-disk metadata.
	ErrCorrupt = errors.New("ext4: corrupt filesystem")
	// ErrNeedsRecovery indicates the ext4 journal is dirty (INCOMPAT_RECOVER).
	ErrNeedsRecovery = errors.New("ext4: journal recovery required")
	// ErrUnsupportedFeature indicates an unsupported incompatible feature flag.
	ErrUnsupportedFeature = errors.New("ext4: unsupported filesystem feature")
	// ErrPartitionNotFound indicates no Linux partition matched the requested label.
	ErrPartitionNotFound = errors.New("ext4: partition not found")
	// ErrSparseExtent indicates an unwritten or hole extent in a physical extent query.
	ErrSparseExtent = errors.New("ext4: sparse or unwritten extent")
)

const (
	superblockOffset = 1024
	superblockSize   = 1024
	ext4SuperMagic   = 0xEF53
	extentHeaderMagic = 0xF30A

	rootInode = uint32(2)

	incompatFileType = uint32(0x0002)
	incompatRecover  = uint32(0x0004)
	incompatExtents  = uint32(0x0040)
	incompat64Bit    = uint32(0x0080)
	incompatFlexBG   = uint32(0x0200)
	incompatCsumSeed = uint32(0x2000)
	incompatLargeDir = uint32(0x4000)

	supportedIncompatMask = incompatFileType |
		incompatRecover |
		incompatExtents |
		incompat64Bit |
		incompatFlexBG |
		incompatCsumSeed |
		incompatLargeDir

	inodeFlagExtents = uint32(0x00080000)
	inodeFlagInline  = uint32(0x10000000)

	modeTypeMask = uint16(0xF000)
	modeDir      = uint16(0x4000)
	modeReg      = uint16(0x8000)
	modeLnk      = uint16(0xA000)

	dirFTUnknown = uint8(0)
	dirFTReg     = uint8(1)
	dirFTDir     = uint8(2)
	dirFTChr     = uint8(3)
	dirFTBlk     = uint8(4)
	dirFTFIFO    = uint8(5)
	dirFTSock    = uint8(6)
	dirFTSymlink = uint8(7)
	dirFTDirCsum = uint8(0xDE)

	maxTransferSectors = 256 // 128 KiB coalesced read limit
	maxExtentDepth     = 5
	maxSymlinkDepth    = 8
	maxSymlinkBytes    = 4096
)

// Options configures read-only ext4 mounting behavior.
type Options struct {
	AllowDirtyJournal bool
}

// Info describes mounted superblock identity and geometry.
type Info struct {
	Label      string
	UUID       [16]byte
	BlockSize  uint32
	BlockCount uint64
	InodeCount uint32
	Incompat   uint32
	RoCompat   uint32
}

// Extent describes one contiguous initialized physical extent backing a regular file.
// StartLBA is relative to the underlying disk when opened via MountPartitionByLabel,
// or relative to dev when opened directly via Mount.
type Extent struct {
	LogicalBlock  uint64
	PhysicalBlock uint64
	BlockCount    uint32
	StartLBA      uint64
	SectorCount   uint64
}

// Volume is a mounted read-only ext4 filesystem implementing fs.FS, fs.StatFS,
// fs.ReadDirFS, and fs.ReadFileFS.
type Volume struct {
	dev            block.Device
	partStartLBA   uint64
	info           Info
	sectorsPerBlk  uint64
	firstDataBlock uint32
	blocksPerGroup uint32
	inodesPerGroup uint32
	inodeSize      uint32
	descSize       uint32
	groupCount     uint32
	gdtBlock       uint64
	revLevel       uint32

	readMu sync.Mutex
}

func mountAt(dev block.Device, partStartLBA uint64, opts Options) (*Volume, error) {
	if dev == nil || dev.SectorCount() < 4 {
		return nil, fmt.Errorf("%w: device too small for ext4 superblock", ErrCorrupt)
	}
	sb := make([]byte, superblockSize)
	if err := dev.ReadSectors(superblockOffset/block.SectorSize, sb); err != nil {
		return nil, err
	}
	return parseAndInitVolume(dev, partStartLBA, sb, opts)
}

func parseAndInitVolume(dev block.Device, partStartLBA uint64, sb []byte, opts Options) (*Volume, error) {
	if len(sb) != superblockSize {
		return nil, fmt.Errorf("%w: invalid superblock size", ErrCorrupt)
	}
	magic := binary.LittleEndian.Uint16(sb[0x38:0x3A])
	if magic != ext4SuperMagic {
		return nil, fmt.Errorf("%w: bad magic %#04x", ErrCorrupt, magic)
	}

	logBlockSize := binary.LittleEndian.Uint32(sb[0x18:0x1C])
	if logBlockSize > 6 {
		return nil, fmt.Errorf("%w: unsupported block size shift %d", ErrCorrupt, logBlockSize)
	}
	blockSize := uint32(1024) << logBlockSize
	sectorsPerBlk := uint64(blockSize / block.SectorSize)

	incompat := binary.LittleEndian.Uint32(sb[0x60:0x64])
	if incompat&incompatRecover != 0 && !opts.AllowDirtyJournal {
		return nil, ErrNeedsRecovery
	}
	if unsupported := incompat &^ supportedIncompatMask; unsupported != 0 {
		return nil, fmt.Errorf("%w: incompat bits %#x", ErrUnsupportedFeature, unsupported)
	}
	roCompat := binary.LittleEndian.Uint32(sb[0x64:0x68])

	inodeCount := binary.LittleEndian.Uint32(sb[0x00:0x04])
	blocksCount := uint64(binary.LittleEndian.Uint32(sb[0x04:0x08]))
	if incompat&incompat64Bit != 0 {
		blocksCount |= uint64(binary.LittleEndian.Uint32(sb[0x150:0x154])) << 32
	}
	firstDataBlock := binary.LittleEndian.Uint32(sb[0x14:0x18])
	blocksPerGroup := binary.LittleEndian.Uint32(sb[0x20:0x24])
	inodesPerGroup := binary.LittleEndian.Uint32(sb[0x28:0x2C])
	revLevel := binary.LittleEndian.Uint32(sb[0x4C:0x50])

	if inodeCount < rootInode || blocksCount == 0 || blocksPerGroup == 0 || inodesPerGroup == 0 {
		return nil, fmt.Errorf("%w: invalid counts", ErrCorrupt)
	}
	if blocksCount > dev.SectorCount()/sectorsPerBlk {
		return nil, fmt.Errorf("%w: block count %d exceeds device capacity", ErrCorrupt, blocksCount)
	}
	if uint64(firstDataBlock) >= blocksCount {
		return nil, fmt.Errorf("%w: invalid first data block", ErrCorrupt)
	}

	inodeSize := uint32(128)
	if revLevel >= 1 {
		inodeSize = uint32(binary.LittleEndian.Uint16(sb[0x58:0x5A]))
	}
	if inodeSize < 128 || inodeSize > blockSize || inodeSize&(inodeSize-1) != 0 {
		return nil, fmt.Errorf("%w: invalid inode size %d", ErrCorrupt, inodeSize)
	}

	descSize := uint32(32)
	if incompat&incompat64Bit != 0 {
		rawDesc := uint32(binary.LittleEndian.Uint16(sb[0xFE:0x100]))
		if rawDesc >= 64 {
			descSize = rawDesc
		}
	}
	if descSize < 32 || descSize > blockSize || descSize&(descSize-1) != 0 {
		return nil, fmt.Errorf("%w: invalid group descriptor size %d", ErrCorrupt, descSize)
	}

	usableBlocks := blocksCount - uint64(firstDataBlock)
	groupCount64 := (usableBlocks + uint64(blocksPerGroup) - 1) / uint64(blocksPerGroup)
	if groupCount64 == 0 || groupCount64 > 1<<31 {
		return nil, fmt.Errorf("%w: invalid group count %d", ErrCorrupt, groupCount64)
	}
	if uint64(inodeCount) > groupCount64*uint64(inodesPerGroup) {
		return nil, fmt.Errorf("%w: inode count exceeds group table", ErrCorrupt)
	}
	gdtBlock := uint64(firstDataBlock) + 1
	gdtBlocks := (groupCount64*uint64(descSize) + uint64(blockSize) - 1) / uint64(blockSize)
	if gdtBlock+gdtBlocks > blocksCount {
		return nil, fmt.Errorf("%w: group descriptor table exceeds filesystem", ErrCorrupt)
	}

	var uuid [16]byte
	copy(uuid[:], sb[0x68:0x78])
	labelBytes := sb[0x78:0x88]
	if nul := bytes.IndexByte(labelBytes, 0); nul >= 0 {
		labelBytes = labelBytes[:nul]
	}

	return &Volume{
		dev:            dev,
		partStartLBA:   partStartLBA,
		sectorsPerBlk:  sectorsPerBlk,
		firstDataBlock: firstDataBlock,
		blocksPerGroup: blocksPerGroup,
		inodesPerGroup: inodesPerGroup,
		inodeSize:      inodeSize,
		descSize:       descSize,
		groupCount:     uint32(groupCount64),
		gdtBlock:       gdtBlock,
		revLevel:       revLevel,
		info: Info{
			Label:      string(labelBytes),
			UUID:       uuid,
			BlockSize:  blockSize,
			BlockCount: blocksCount,
			InodeCount: inodeCount,
			Incompat:   incompat,
			RoCompat:   roCompat,
		},
	}, nil
}

// Info returns the parsed superblock metadata for this volume.
func (v *Volume) Info() Info {
	if v == nil {
		return Info{}
	}
	return v.info
}

// Open implements fs.FS.
func (v *Volume) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if v == nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrClosed}
	}
	ino, meta, err := v.resolvePath(name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	baseName := path.Base(name)
	if name == "." {
		baseName = "."
	}
	fi := meta.fileInfo(baseName)
	if meta.isDir() {
		entries, err := v.readDirEntries(ino, meta)
		if err != nil {
			return nil, &fs.PathError{Op: "open", Path: name, Err: err}
		}
		return &dirFile{info: fi, entries: entries}, nil
	}
	if !meta.isReg() {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	return &regFile{
		vol:  v,
		path: name,
		info: fi,
		ino:  meta,
	}, nil
}

// Stat implements fs.StatFS.
func (v *Volume) Stat(name string) (fs.FileInfo, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrInvalid}
	}
	if v == nil {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrClosed}
	}
	_, meta, err := v.resolvePath(name)
	if err != nil {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: err}
	}
	baseName := path.Base(name)
	if name == "." {
		baseName = "."
	}
	return meta.fileInfo(baseName), nil
}

// ReadDir implements fs.ReadDirFS.
func (v *Volume) ReadDir(name string) ([]fs.DirEntry, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	if v == nil {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrClosed}
	}
	ino, meta, err := v.resolvePath(name)
	if err != nil {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: err}
	}
	if !meta.isDir() {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	entries, err := v.readDirEntries(ino, meta)
	if err != nil {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: err}
	}
	return entries, nil
}

// ReadFile implements fs.ReadFileFS.
func (v *Volume) ReadFile(name string) ([]byte, error) {
	f, err := v.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: err}
	}
	if info.IsDir() {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: fs.ErrInvalid}
	}
	data := make([]byte, info.Size())
	if len(data) == 0 {
		return data, nil
	}
	if _, err := io.ReadFull(f, data); err != nil {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: err}
	}
	return data, nil
}

// Extents returns the ordered initialized physical extents backing a regular file.
// Unwritten/sparse files or non-regular paths return an error.
func (v *Volume) Extents(name string) ([]Extent, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "extents", Path: name, Err: fs.ErrInvalid}
	}
	if v == nil {
		return nil, &fs.PathError{Op: "extents", Path: name, Err: fs.ErrClosed}
	}
	_, meta, err := v.resolvePath(name)
	if err != nil {
		return nil, &fs.PathError{Op: "extents", Path: name, Err: err}
	}
	if !meta.isReg() {
		return nil, &fs.PathError{Op: "extents", Path: name, Err: fs.ErrInvalid}
	}
	if meta.size == 0 {
		return nil, nil
	}
	neededBlocks := (meta.size + uint64(v.info.BlockSize) - 1) / uint64(v.info.BlockSize)
	extents, err := v.collectRegularExtents(meta, neededBlocks)
	if err != nil {
		return nil, &fs.PathError{Op: "extents", Path: name, Err: err}
	}
	return extents, nil
}

func (v *Volume) readDeviceBytes(byteOffset uint64, dst []byte) error {
	if len(dst) == 0 {
		return nil
	}
	startSector := byteOffset / block.SectorSize
	sectorOffset := int(byteOffset % block.SectorSize)
	totalSpan := sectorOffset + len(dst)
	totalSectors := (totalSpan + block.SectorSize - 1) / block.SectorSize

	if sectorOffset == 0 && len(dst)%block.SectorSize == 0 && totalSectors <= maxTransferSectors {
		v.readMu.Lock()
		err := v.dev.ReadSectors(startSector, dst)
		v.readMu.Unlock()
		return err
	}

	tmp := make([]byte, maxTransferSectors*block.SectorSize)
	copied := 0
	curSector := startSector
	curOff := sectorOffset
	remaining := len(dst)

	for remaining > 0 {
		chunkSectors := (curOff + remaining + block.SectorSize - 1) / block.SectorSize
		if chunkSectors > maxTransferSectors {
			chunkSectors = maxTransferSectors
		}
		buf := tmp[:chunkSectors*block.SectorSize]
		v.readMu.Lock()
		err := v.dev.ReadSectors(curSector, buf)
		v.readMu.Unlock()
		if err != nil {
			return err
		}
		avail := len(buf) - curOff
		if avail > remaining {
			avail = remaining
		}
		copy(dst[copied:copied+avail], buf[curOff:curOff+avail])
		copied += avail
		remaining -= avail
		curSector += uint64(chunkSectors)
		curOff = 0
	}
	return nil
}

func (v *Volume) readBlock(blk uint64, dst []byte) error {
	if blk >= v.info.BlockCount {
		return fmt.Errorf("%w: block %d out of range [0, %d)", ErrCorrupt, blk, v.info.BlockCount)
	}
	if uint32(len(dst)) != v.info.BlockSize {
		return fmt.Errorf("%w: bad block read buffer size", ErrCorrupt)
	}
	return v.readDeviceBytes(blk*uint64(v.info.BlockSize), dst)
}

type inodeMeta struct {
	ino    uint32
	mode   uint16
	size   uint64
	mtime  time.Time
	flags  uint32
	blocks uint64
	iblock [60]byte
}

func (m inodeMeta) isDir() bool     { return m.mode&modeTypeMask == modeDir }
func (m inodeMeta) isReg() bool     { return m.mode&modeTypeMask == modeReg }
func (m inodeMeta) isSymlink() bool { return m.mode&modeTypeMask == modeLnk }

func (m inodeMeta) fileInfo(name string) fs.FileInfo {
	var fsMode fs.FileMode = 0o444
	switch m.mode & modeTypeMask {
	case modeDir:
		fsMode = fs.ModeDir | 0o555
	case modeLnk:
		fsMode = fs.ModeSymlink | 0o777
	}
	return &ext4FileInfo{
		name:    name,
		size:    int64(m.size),
		mode:    fsMode,
		modTime: m.mtime,
	}
}

func (v *Volume) readInode(ino uint32) (inodeMeta, error) {
	if ino == 0 || ino > v.info.InodeCount {
		return inodeMeta{}, fs.ErrNotExist
	}
	group := (ino - 1) / v.inodesPerGroup
	index := (ino - 1) % v.inodesPerGroup
	if group >= v.groupCount {
		return inodeMeta{}, fmt.Errorf("%w: inode group %d out of range", ErrCorrupt, group)
	}
	descOffset := v.gdtBlock*uint64(v.info.BlockSize) + uint64(group)*uint64(v.descSize)
	desc := make([]byte, v.descSize)
	if err := v.readDeviceBytes(descOffset, desc); err != nil {
		return inodeMeta{}, err
	}
	inodeTableBlock := uint64(binary.LittleEndian.Uint32(desc[0x08:0x0C]))
	if v.info.Incompat&incompat64Bit != 0 && v.descSize >= 64 {
		inodeTableBlock |= uint64(binary.LittleEndian.Uint32(desc[0x28:0x2C])) << 32
	}
	if inodeTableBlock >= v.info.BlockCount {
		return inodeMeta{}, fmt.Errorf("%w: group %d inode table block %d invalid", ErrCorrupt, group, inodeTableBlock)
	}
	raw := make([]byte, v.inodeSize)
	inodeOffset := inodeTableBlock*uint64(v.info.BlockSize) + uint64(index)*uint64(v.inodeSize)
	if err := v.readDeviceBytes(inodeOffset, raw); err != nil {
		return inodeMeta{}, err
	}

	mode := binary.LittleEndian.Uint16(raw[0x00:0x02])
	sizeLo := uint64(binary.LittleEndian.Uint32(raw[0x04:0x08]))
	sizeHi := uint64(binary.LittleEndian.Uint32(raw[0x6C:0x70]))
	size := sizeLo
	fileType := mode & modeTypeMask
	if fileType == modeReg || (fileType == modeDir && v.info.Incompat&incompatLargeDir != 0) {
		size |= sizeHi << 32
	}
	if size > 1<<62 {
		return inodeMeta{}, fmt.Errorf("%w: file size %d exceeds int64 range", ErrCorrupt, size)
	}
	mtimeSec := int64(int32(binary.LittleEndian.Uint32(raw[0x10:0x14])))
	blocks := uint64(binary.LittleEndian.Uint32(raw[0x1C:0x20]))
	flags := binary.LittleEndian.Uint32(raw[0x20:0x24])
	if flags&inodeFlagInline != 0 {
		return inodeMeta{}, fmt.Errorf("%w: inline data flag unsupported", ErrUnsupportedFeature)
	}

	meta := inodeMeta{
		ino:    ino,
		mode:   mode,
		size:   size,
		mtime:  time.Unix(mtimeSec, 0).UTC(),
		flags:  flags,
		blocks: blocks,
	}
	copy(meta.iblock[:], raw[0x28:0x64])
	return meta, nil
}

func (v *Volume) mapFileBlock(ino inodeMeta, logicalBlk uint64) (physBlk uint64, zeroed bool, err error) {
	if ino.flags&inodeFlagExtents != 0 {
		return v.mapExtentBlock(ino.iblock[:], logicalBlk, maxExtentDepth)
	}
	return v.mapIndirectBlock(ino.iblock[:], logicalBlk)
}

func (v *Volume) mapExtentBlock(node []byte, logicalBlk uint64, depthLimit int) (uint64, bool, error) {
	if len(node) < 12 {
		return 0, false, fmt.Errorf("%w: short extent header", ErrCorrupt)
	}
	magic := binary.LittleEndian.Uint16(node[0:2])
	entries := int(binary.LittleEndian.Uint16(node[2:4]))
	maxEntries := int(binary.LittleEndian.Uint16(node[4:6]))
	depth := int(binary.LittleEndian.Uint16(node[6:8]))
	if magic != extentHeaderMagic || depth > depthLimit || entries > maxEntries || 12+maxEntries*12 > len(node) {
		return 0, false, fmt.Errorf("%w: invalid extent header magic=%#x entries=%d max=%d depth=%d", ErrCorrupt, magic, entries, maxEntries, depth)
	}
	if entries == 0 {
		return 0, true, nil
	}

	if depth == 0 {
		// Binary search rightmost leaf with ee_block <= logicalBlk.
		lo, hi := 0, entries
		for lo < hi {
			mid := (lo + hi) / 2
			off := 12 + mid*12
			eeBlock := uint64(binary.LittleEndian.Uint32(node[off : off+4]))
			if eeBlock <= logicalBlk {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		if lo == 0 {
			return 0, true, nil
		}
		off := 12 + (lo-1)*12
		eeBlock := uint64(binary.LittleEndian.Uint32(node[off : off+4]))
		rawLen := binary.LittleEndian.Uint16(node[off+4 : off+6])
		unwritten := rawLen > 32768
		length := uint64(rawLen)
		if unwritten {
			length -= 32768
		}
		if length == 0 {
			return 0, false, fmt.Errorf("%w: zero-length extent", ErrCorrupt)
		}
		if logicalBlk >= eeBlock+length {
			return 0, true, nil
		}
		if unwritten {
			return 0, true, nil
		}
		startHi := uint64(binary.LittleEndian.Uint16(node[off+6 : off+8]))
		startLo := uint64(binary.LittleEndian.Uint32(node[off+8 : off+12]))
		phys := (startHi << 32) | startLo
		if phys == 0 || phys+length > v.info.BlockCount {
			return 0, false, fmt.Errorf("%w: extent physical block %d+%d out of range", ErrCorrupt, phys, length)
		}
		return phys + (logicalBlk - eeBlock), false, nil
	}

	// Index node: binary search rightmost ei_block <= logicalBlk.
	lo, hi := 0, entries
	for lo < hi {
		mid := (lo + hi) / 2
		off := 12 + mid*12
		eiBlock := uint64(binary.LittleEndian.Uint32(node[off : off+4]))
		if eiBlock <= logicalBlk {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo == 0 {
		return 0, true, nil
	}
	off := 12 + (lo-1)*12
	leafLo := uint64(binary.LittleEndian.Uint32(node[off+4 : off+8]))
	leafHi := uint64(binary.LittleEndian.Uint16(node[off+8 : off+10]))
	childBlk := (leafHi << 32) | leafLo
	childBuf := make([]byte, v.info.BlockSize)
	if err := v.readBlock(childBlk, childBuf); err != nil {
		return 0, false, err
	}
	if int(binary.LittleEndian.Uint16(childBuf[6:8])) != depth-1 {
		return 0, false, fmt.Errorf("%w: unexpected extent child depth", ErrCorrupt)
	}
	return v.mapExtentBlock(childBuf, logicalBlk, depth-1)
}

func (v *Volume) mapIndirectBlock(iblock []byte, logicalBlk uint64) (uint64, bool, error) {
	if logicalBlk < 12 {
		phys := uint64(binary.LittleEndian.Uint32(iblock[logicalBlk*4 : logicalBlk*4+4]))
		if phys == 0 {
			return 0, true, nil
		}
		if phys >= v.info.BlockCount {
			return 0, false, fmt.Errorf("%w: direct block %d out of range", ErrCorrupt, phys)
		}
		return phys, false, nil
	}
	ptrsPerBlk := uint64(v.info.BlockSize / 4)
	idx := logicalBlk - 12

	readPtr := func(tblBlk, slot uint64) (uint64, error) {
		if tblBlk == 0 {
			return 0, nil
		}
		buf := make([]byte, v.info.BlockSize)
		if err := v.readBlock(tblBlk, buf); err != nil {
			return 0, err
		}
		p := uint64(binary.LittleEndian.Uint32(buf[slot*4 : slot*4+4]))
		if p != 0 && p >= v.info.BlockCount {
			return 0, fmt.Errorf("%w: indirect block %d out of range", ErrCorrupt, p)
		}
		return p, nil
	}

	if idx < ptrsPerBlk {
		indBlk := uint64(binary.LittleEndian.Uint32(iblock[12*4 : 13*4]))
		p, err := readPtr(indBlk, idx)
		return p, p == 0, err
	}
	idx -= ptrsPerBlk
	if idx < ptrsPerBlk*ptrsPerBlk {
		dindBlk := uint64(binary.LittleEndian.Uint32(iblock[13*4 : 14*4]))
		l1, err := readPtr(dindBlk, idx/ptrsPerBlk)
		if err != nil || l1 == 0 {
			return 0, true, err
		}
		p, err := readPtr(l1, idx%ptrsPerBlk)
		return p, p == 0, err
	}
	idx -= ptrsPerBlk * ptrsPerBlk
	if idx < ptrsPerBlk*ptrsPerBlk*ptrsPerBlk {
		tindBlk := uint64(binary.LittleEndian.Uint32(iblock[14*4 : 15*4]))
		l1, err := readPtr(tindBlk, idx/(ptrsPerBlk*ptrsPerBlk))
		if err != nil || l1 == 0 {
			return 0, true, err
		}
		rem := idx % (ptrsPerBlk * ptrsPerBlk)
		l2, err := readPtr(l1, rem/ptrsPerBlk)
		if err != nil || l2 == 0 {
			return 0, true, err
		}
		p, err := readPtr(l2, rem%ptrsPerBlk)
		return p, p == 0, err
	}
	return 0, false, fmt.Errorf("%w: logical block %d out of range", ErrCorrupt, logicalBlk)
}

func (v *Volume) collectRegularExtents(ino inodeMeta, neededBlocks uint64) ([]Extent, error) {
	var extents []Extent
	var expectedLogical uint64

	appendRun := func(logical, phys uint64, count uint32) error {
		if logical != expectedLogical {
			return ErrSparseExtent
		}
		if phys == 0 || phys+uint64(count) > v.info.BlockCount {
			return fmt.Errorf("%w: extent block range [%d, %d) invalid", ErrCorrupt, phys, phys+uint64(count))
		}
		startLBA := v.partStartLBA + phys*v.sectorsPerBlk
		sectorCount := uint64(count) * v.sectorsPerBlk
		if n := len(extents); n > 0 {
			prev := &extents[n-1]
			if prev.PhysicalBlock+uint64(prev.BlockCount) == phys && prev.LogicalBlock+uint64(prev.BlockCount) == logical {
				prev.BlockCount += count
				prev.SectorCount += sectorCount
				expectedLogical += uint64(count)
				return nil
			}
		}
		extents = append(extents, Extent{
			LogicalBlock:  logical,
			PhysicalBlock: phys,
			BlockCount:    count,
			StartLBA:      startLBA,
			SectorCount:   sectorCount,
		})
		expectedLogical += uint64(count)
		return nil
	}

	if ino.flags&inodeFlagExtents != 0 {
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
					if eeBlock >= neededBlocks {
						return nil
					}
					rawLen := binary.LittleEndian.Uint16(node[off+4 : off+6])
					if rawLen > 32768 || rawLen == 0 {
						return ErrSparseExtent
					}
					startHi := uint64(binary.LittleEndian.Uint16(node[off+6 : off+8]))
					startLo := uint64(binary.LittleEndian.Uint32(node[off+8 : off+12]))
					phys := (startHi << 32) | startLo
					count := uint64(rawLen)
					if eeBlock+count > neededBlocks {
						count = neededBlocks - eeBlock
					}
					if err := appendRun(eeBlock, phys, uint32(count)); err != nil {
						return err
					}
				}
				return nil
			}
			for i := 0; i < entries; i++ {
				off := 12 + i*12
				leafLo := uint64(binary.LittleEndian.Uint32(node[off+4 : off+8]))
				leafHi := uint64(binary.LittleEndian.Uint16(node[off+8 : off+10]))
				childBlk := (leafHi << 32) | leafLo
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
		if err := walk(ino.iblock[:], maxExtentDepth); err != nil {
			return nil, err
		}
	} else {
		for lblk := uint64(0); lblk < neededBlocks; lblk++ {
			phys, zeroed, err := v.mapIndirectBlock(ino.iblock[:], lblk)
			if err != nil {
				return nil, err
			}
			if zeroed {
				return nil, ErrSparseExtent
			}
			if err := appendRun(lblk, phys, 1); err != nil {
				return nil, err
			}
		}
	}
	if expectedLogical < neededBlocks {
		return nil, ErrSparseExtent
	}
	return extents, nil
}

func (v *Volume) readInodeBytes(ino inodeMeta, offset uint64, dst []byte) (int, error) {
	if offset >= ino.size || len(dst) == 0 {
		return 0, io.EOF
	}
	remaining := ino.size - offset
	if uint64(len(dst)) > remaining {
		dst = dst[:remaining]
	}

	blkSize := uint64(v.info.BlockSize)
	done := 0
	for done < len(dst) {
		curPos := offset + uint64(done)
		lblk := curPos / blkSize
		inBlkOff := int(curPos % blkSize)

		// Coalesce contiguous initialized physical blocks when aligned or scanning spans.
		phys, zeroed, err := v.mapFileBlock(ino, lblk)
		if err != nil {
			return done, err
		}
		if zeroed {
			chunk := int(blkSize) - inBlkOff
			if chunk > len(dst)-done {
				chunk = len(dst) - done
			}
			clear(dst[done : done+chunk])
			done += chunk
			continue
		}

		maxBlks := uint64(maxTransferSectors) / v.sectorsPerBlk
		if maxBlks == 0 {
			maxBlks = 1
		}
		runBlks := uint64(1)
		for runBlks < maxBlks {
			nextBytes := int(runBlks*blkSize) - inBlkOff
			if nextBytes >= len(dst)-done {
				break
			}
			nextPhys, nextZero, err := v.mapFileBlock(ino, lblk+runBlks)
			if err != nil || nextZero || nextPhys != phys+runBlks {
				break
			}
			runBlks++
		}

		if inBlkOff == 0 && len(dst)-done >= int(runBlks*blkSize) {
			readBytes := int(runBlks * blkSize)
			if err := v.readDeviceBytes(phys*blkSize, dst[done:done+readBytes]); err != nil {
				return done, err
			}
			done += readBytes
			continue
		}

		buf := make([]byte, runBlks*blkSize)
		if err := v.readDeviceBytes(phys*blkSize, buf); err != nil {
			return done, err
		}
		chunk := len(buf) - inBlkOff
		if chunk > len(dst)-done {
			chunk = len(dst) - done
		}
		copy(dst[done:done+chunk], buf[inBlkOff:inBlkOff+chunk])
		done += chunk
	}
	return done, nil
}

func (v *Volume) readSymlinkTarget(ino inodeMeta) (string, error) {
	if !ino.isSymlink() {
		return "", fmt.Errorf("%w: not a symlink", ErrCorrupt)
	}
	if ino.size == 0 || ino.size > maxSymlinkBytes {
		return "", fmt.Errorf("%w: invalid symlink size %d", ErrCorrupt, ino.size)
	}
	if ino.blocks == 0 && ino.flags&inodeFlagExtents == 0 && ino.size <= uint64(len(ino.iblock)) {
		return string(ino.iblock[:ino.size]), nil
	}
	buf := make([]byte, ino.size)
	n, err := v.readInodeBytes(ino, 0, buf)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if uint64(n) != ino.size {
		return "", fmt.Errorf("%w: short symlink target", ErrCorrupt)
	}
	return string(buf), nil
}

func recLenFromDisk(raw uint16, blockSize uint32) uint32 {
	if blockSize >= 65536 && (raw == 0xFFFF || (raw&3) != 0) {
		if raw == 0xFFFF {
			return blockSize
		}
		return uint32(raw&^uint16(3)) | (uint32(raw&3) << 16)
	}
	return uint32(raw)
}

func (v *Volume) walkDirEntries(meta inodeMeta, fn func(ino uint32, name string, fileType uint8) (bool, error)) error {
	if !meta.isDir() {
		return fs.ErrInvalid
	}
	blkSize := uint64(v.info.BlockSize)
	if meta.size%blkSize != 0 {
		return fmt.Errorf("%w: directory size %d not block aligned", ErrCorrupt, meta.size)
	}
	blkBuf := make([]byte, blkSize)
	for offset := uint64(0); offset < meta.size; offset += blkSize {
		n, err := v.readInodeBytes(meta, offset, blkBuf)
		if err != nil {
			return err
		}
		if uint64(n) != blkSize {
			return fmt.Errorf("%w: short directory block", ErrCorrupt)
		}
		pos := uint32(0)
		for pos < uint32(blkSize) {
			if pos+8 > uint32(blkSize) {
				return fmt.Errorf("%w: truncated directory entry header", ErrCorrupt)
			}
			entryIno := binary.LittleEndian.Uint32(blkBuf[pos : pos+4])
			recLen := recLenFromDisk(binary.LittleEndian.Uint16(blkBuf[pos+4:pos+6]), v.info.BlockSize)
			nameLen := uint32(blkBuf[pos+6])
			fileType := blkBuf[pos+7]
			if recLen < 8 || recLen%4 != 0 || pos+recLen > uint32(blkSize) {
				return fmt.Errorf("%w: invalid dir rec_len %d at pos %d", ErrCorrupt, recLen, pos)
			}
			if entryIno != 0 && fileType != dirFTDirCsum {
				if nameLen == 0 || 8+nameLen > recLen {
					return fmt.Errorf("%w: invalid dir name_len %d", ErrCorrupt, nameLen)
				}
				entryName := string(blkBuf[pos+8 : pos+8+nameLen])
				if entryName != "." && entryName != ".." {
					stop, err := fn(entryIno, entryName, fileType)
					if err != nil || stop {
						return err
					}
				}
			}
			pos += recLen
		}
	}
	return nil
}

func (v *Volume) readDirEntries(dirIno uint32, meta inodeMeta) ([]fs.DirEntry, error) {
	var entries []fs.DirEntry
	seen := make(map[string]struct{})
	if err := v.walkDirEntries(meta, func(entryIno uint32, entryName string, fileType uint8) (bool, error) {
		if _, dup := seen[entryName]; dup {
			return false, fmt.Errorf("%w: duplicate dir entry %q in dir %d", ErrCorrupt, entryName, dirIno)
		}
		seen[entryName] = struct{}{}
		entries = append(entries, &ext4DirEntry{
			vol:      v,
			ino:      entryIno,
			name:     entryName,
			fileType: fileType,
		})
		return false, nil
	}); err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})
	return entries, nil
}

func (v *Volume) lookupDirEntry(meta inodeMeta, target string) (uint32, bool, error) {
	if !meta.isDir() {
		return 0, false, fs.ErrNotExist
	}
	var foundIno uint32
	var found bool
	if err := v.walkDirEntries(meta, func(entryIno uint32, entryName string, _ uint8) (bool, error) {
		if entryName == target {
			foundIno = entryIno
			found = true
			return true, nil
		}
		return false, nil
	}); err != nil {
		return 0, false, err
	}
	return foundIno, found, nil
}

func (v *Volume) resolvePath(name string) (uint32, inodeMeta, error) {
	if name == "." {
		meta, err := v.readInode(rootInode)
		return rootInode, meta, err
	}
	return v.resolveRelativeFromStack([]uint32{rootInode}, strings.Split(name, "/"), 0)
}

func (v *Volume) resolveRelativeFromStack(stack []uint32, parts []string, depth int) (uint32, inodeMeta, error) {
	if depth > maxSymlinkDepth {
		return 0, inodeMeta{}, fmt.Errorf("%w: symlink loop", ErrCorrupt)
	}
	curIno := stack[len(stack)-1]
	curMeta, err := v.readInode(curIno)
	if err != nil {
		return 0, inodeMeta{}, err
	}
	curStack := append([]uint32(nil), stack...)
	for i := 0; i < len(parts); i++ {
		seg := parts[i]
		switch seg {
		case "", ".":
			continue
		case "..":
			if len(curStack) <= 1 {
				return 0, inodeMeta{}, fs.ErrInvalid
			}
			curStack = curStack[:len(curStack)-1]
			curIno = curStack[len(curStack)-1]
			curMeta, err = v.readInode(curIno)
			if err != nil {
				return 0, inodeMeta{}, err
			}
			continue
		}
		if !curMeta.isDir() {
			return 0, inodeMeta{}, fs.ErrNotExist
		}
		nextIno, found, err := v.lookupDirEntry(curMeta, seg)
		if err != nil {
			return 0, inodeMeta{}, err
		}
		if !found {
			return 0, inodeMeta{}, fs.ErrNotExist
		}
		nextMeta, err := v.readInode(nextIno)
		if err != nil {
			return 0, inodeMeta{}, err
		}
		if nextMeta.isSymlink() {
			target, err := v.readSymlinkTarget(nextMeta)
			if err != nil {
				return 0, inodeMeta{}, err
			}
			if strings.HasPrefix(target, "/") {
				return 0, inodeMeta{}, fs.ErrInvalid
			}
			nextParts := append(strings.Split(target, "/"), parts[i+1:]...)
			return v.resolveRelativeFromStack(curStack, nextParts, depth+1)
		}
		curIno = nextIno
		curMeta = nextMeta
		curStack = append(curStack, curIno)
	}
	return curIno, curMeta, nil
}

type ext4FileInfo struct {
	name    string
	size    int64
	mode    fs.FileMode
	modTime time.Time
}

func (i *ext4FileInfo) Name() string       { return i.name }
func (i *ext4FileInfo) Size() int64        { return i.size }
func (i *ext4FileInfo) Mode() fs.FileMode  { return i.mode }
func (i *ext4FileInfo) ModTime() time.Time { return i.modTime }
func (i *ext4FileInfo) IsDir() bool        { return i.mode.IsDir() }
func (i *ext4FileInfo) Sys() any           { return nil }

type ext4DirEntry struct {
	vol      *Volume
	ino      uint32
	name     string
	fileType uint8
}

func (e *ext4DirEntry) Name() string { return e.name }
func (e *ext4DirEntry) IsDir() bool  { return e.Type().IsDir() }
func (e *ext4DirEntry) Type() fs.FileMode {
	switch e.fileType {
	case dirFTDir:
		return fs.ModeDir
	case dirFTReg:
		return 0
	case dirFTSymlink:
		return fs.ModeSymlink
	case dirFTChr:
		return fs.ModeDevice | fs.ModeCharDevice
	case dirFTBlk:
		return fs.ModeDevice
	case dirFTFIFO:
		return fs.ModeNamedPipe
	case dirFTSock:
		return fs.ModeSocket
	default:
		info, err := e.Info()
		if err != nil {
			return 0
		}
		return info.Mode().Type()
	}
}
func (e *ext4DirEntry) Info() (fs.FileInfo, error) {
	meta, err := e.vol.readInode(e.ino)
	if err != nil {
		return nil, err
	}
	return meta.fileInfo(e.name), nil
}

type regFile struct {
	vol    *Volume
	path   string
	info   fs.FileInfo
	ino    inodeMeta
	offset int64
	closed bool
}

func (f *regFile) Stat() (fs.FileInfo, error) {
	if f.closed {
		return nil, fs.ErrClosed
	}
	return f.info, nil
}

func (f *regFile) Close() error {
	f.closed = true
	return nil
}

func (f *regFile) Read(p []byte) (int, error) {
	if f.closed {
		return 0, fs.ErrClosed
	}
	if len(p) == 0 {
		if uint64(f.offset) >= f.ino.size {
			return 0, io.EOF
		}
		return 0, nil
	}
	n, err := f.vol.readInodeBytes(f.ino, uint64(f.offset), p)
	f.offset += int64(n)
	if err == nil && uint64(f.offset) >= f.ino.size && n == 0 {
		return 0, io.EOF
	}
	return n, err
}

func (f *regFile) ReadAt(p []byte, off int64) (int, error) {
	if f.closed {
		return 0, fs.ErrClosed
	}
	if off < 0 {
		return 0, &fs.PathError{Op: "readat", Path: f.path, Err: fs.ErrInvalid}
	}
	if len(p) == 0 {
		if uint64(off) >= f.ino.size {
			return 0, io.EOF
		}
		return 0, nil
	}
	if uint64(off) >= f.ino.size {
		return 0, io.EOF
	}
	n, err := f.vol.readInodeBytes(f.ino, uint64(off), p)
	if err == nil && n < len(p) {
		return n, io.EOF
	}
	return n, err
}

func (f *regFile) Seek(offset int64, whence int) (int64, error) {
	if f.closed {
		return 0, fs.ErrClosed
	}
	var base int64
	switch whence {
	case io.SeekStart:
		base = 0
	case io.SeekCurrent:
		base = f.offset
	case io.SeekEnd:
		base = int64(f.ino.size)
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

type dirFile struct {
	info    fs.FileInfo
	entries []fs.DirEntry
	pos     int
	closed  bool
}

func (d *dirFile) Stat() (fs.FileInfo, error) {
	if d.closed {
		return nil, fs.ErrClosed
	}
	return d.info, nil
}

func (d *dirFile) Read([]byte) (int, error) {
	return 0, fs.ErrInvalid
}

func (d *dirFile) Close() error {
	d.closed = true
	return nil
}

func (d *dirFile) ReadDir(n int) ([]fs.DirEntry, error) {
	if d.closed {
		return nil, fs.ErrClosed
	}
	rem := d.entries[d.pos:]
	if n <= 0 {
		d.pos = len(d.entries)
		out := make([]fs.DirEntry, len(rem))
		copy(out, rem)
		return out, nil
	}
	if len(rem) == 0 {
		return nil, io.EOF
	}
	if n > len(rem) {
		n = len(rem)
	}
	out := make([]fs.DirEntry, n)
	copy(out, rem[:n])
	d.pos += n
	return out, nil
}
