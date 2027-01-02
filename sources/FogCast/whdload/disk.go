package whdload

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
)

// The hard disk image: a rigid disk block and one bootable partition, DH0:,
// with the Fast File System that every Kickstart from 2.0 has in ROM.

const (
	blockSize = 512
	// One cylinder of 16 heads and 63 sectors is what an IDE disk of this
	// size reports, so the image always ends on a whole one.
	diskHeads      = 16
	diskSectors    = 63
	cylinderBlocks = diskHeads * diskSectors
	maxCylinders   = 4161 // 2 GiB

	hashSlots     = 72 // also the data block pointers in one file header
	reserved      = 2
	bitmapBlocks  = 127 * 32 // blocks that one bitmap block covers
	rootBitmaps   = 25       // bitmap pointers in the root block
	extraBitmaps  = 127      // and in each extension of them
	dosType       = 0x444f5303
	maxNameLength = 30

	typeHeader    = 2
	typeList      = 16
	kindRoot      = 1
	kindDirectory = 2
	kindFile      = -3
)

var (
	errTooLarge = errors.New("the game is too large for a hard disk image")
	errName     = errors.New("a file name does not fit the Amiga's file system")
)

// diskFile is a file for the image. Its path is in Latin-1, with slashes.
type diskFile struct {
	path string
	size int64
	read func() ([]byte, error)
}

type diskNode struct {
	name     string
	file     *diskFile
	children []*diskNode
	block    int
	next     int // the next header in the parent's hash chain
}

// diskImage lays files out in one partition.
type diskImage struct {
	root    diskNode
	blocks  int // in the partition
	buffers int
	bitmaps []int
	extras  []int // extension blocks of the bitmap pointers
	free    int   // the next block to give out
	skip    [2]int
}

// newDiskImage plans an image with files and spare bytes of free space.
func newDiskImage(files []diskFile, spare int64) (*diskImage, error) {
	d := &diskImage{buffers: diskBuffers(files)}
	needed := int64(0)
	for i := range files {
		file := &files[i]
		if file.size < 0 || file.size > maxCylinders*cylinderBlocks*blockSize {
			return nil, errTooLarge
		}
		added, err := d.root.add(strings.Split(file.path, "/"), file)
		if err != nil {
			return nil, err
		}
		data := (file.size + blockSize - 1) / blockSize
		needed += int64(added) + data + data/hashSlots
	}
	needed += spare / blockSize
	needed += needed/bitmapBlocks + 8
	cylinders := needed/cylinderBlocks + 1
	if cylinders >= maxCylinders {
		return nil, errTooLarge
	}
	d.blocks = int(cylinders) * cylinderBlocks
	// The root is in the middle, and the bitmap follows it.
	root := d.blocks / 2
	at := root + 1
	count := (d.blocks - reserved + bitmapBlocks - 1) / bitmapBlocks
	for range count {
		d.bitmaps = append(d.bitmaps, at)
		at++
	}
	for left := count - rootBitmaps; left > 0; left -= extraBitmaps {
		d.extras = append(d.extras, at)
		at++
	}
	d.root.block, d.skip, d.free = root, [2]int{root, at}, reserved
	return d, nil
}

// add puts file at path under n and returns how many headers that took.
func (n *diskNode) add(path []string, file *diskFile) (int, error) {
	name := path[0]
	if name == "" || len(name) > maxNameLength || strings.ContainsAny(name, ":\x00") {
		return 0, fmt.Errorf("%w: %q", errName, name)
	}
	i := slices.IndexFunc(n.children, func(c *diskNode) bool { return upperName(c.name) == upperName(name) })
	if len(path) == 1 {
		if i >= 0 {
			return 0, fmt.Errorf("%w: %q is there twice", errName, name)
		}
		n.children = append(n.children, &diskNode{name: name, file: file})
		return 1, nil
	}
	added := 0
	if i < 0 {
		i, added = len(n.children), 1
		n.children = append(n.children, &diskNode{name: name})
	}
	if n.children[i].file != nil {
		return 0, fmt.Errorf("%w: %q is a file and a folder", errName, name)
	}
	more, err := n.children[i].add(path[1:], file)
	return added + more, err
}

// largeFolder is how many files in one folder make a game slow to start.
const largeFolder = 1000

// largestFolder is how many files the fullest folder holds.
func largestFolder(files []diskFile) int {
	folders, largest := map[string]int{}, 0
	for _, file := range files {
		folder := upperName(path.Dir(file.path))
		folders[folder]++
		largest = max(largest, folders[folder])
	}
	return largest
}

// diskBuffers is how many blocks the Amiga keeps of the partition. AmigaDOS
// finds a name by reading the headers before it in its hash chain, so a folder
// with thousands of files needs them all kept, or each name reads dozens again.
// The buffers take the game's memory, about 550 bytes each.
func diskBuffers(files []diskFile) int {
	const usual, most = 30, 4000
	if n := largestFolder(files); n > largeFolder {
		return min(n+usual, most)
	}
	return usual
}

func (d *diskImage) size() int64 { return int64(d.blocks+cylinderBlocks) * blockSize }

func (d *diskImage) take() int {
	if d.free == d.skip[0] {
		d.free = d.skip[1]
	}
	d.free++
	return d.free - 1
}

// write writes the image. w must read as zeros where nothing is written.
func (d *diskImage) write(w io.WriterAt) error {
	if err := d.writeRigidDisk(w); err != nil {
		return err
	}
	if err := d.put(w, 0, binary.BigEndian.AppendUint32(nil, dosType)); err != nil {
		return err
	}
	if err := d.writeChildren(w, &d.root); err != nil {
		return err
	}
	root := newBlock(typeHeader)
	root.long(12, hashSlots)
	root.hashTable(&d.root)
	root.long(312, -1) // the bitmap is valid
	pointers := d.bitmaps
	for i := 0; i < rootBitmaps && i < len(pointers); i++ {
		root.long(316+4*i, pointers[i])
	}
	if len(d.extras) > 0 {
		root.long(416, d.extras[0])
	}
	root.name("Game")
	root.long(508, kindRoot)
	if err := d.put(w, d.root.block, root.sum(20)); err != nil {
		return err
	}
	for i, at := range d.extras {
		block := make(diskBlock, blockSize)
		for j, pointer := range pointers[rootBitmaps+i*extraBitmaps:] {
			if j == extraBitmaps {
				break
			}
			block.long(4*j, pointer)
		}
		if i+1 < len(d.extras) {
			block.long(508, d.extras[i+1])
		}
		if err := d.put(w, at, block); err != nil {
			return err
		}
	}
	for i, at := range d.bitmaps {
		block := make(diskBlock, blockSize)
		for j := range bitmapBlocks {
			n := reserved + i*bitmapBlocks + j
			used := n >= d.blocks || n < d.free || (n >= d.skip[0] && n < d.skip[1])
			if !used {
				// Longs are big-endian, with the first block in bit 0.
				block[4+j/32*4+3-j%32/8] |= 1 << (j % 8)
			}
		}
		if err := d.put(w, at, block.sum(0)); err != nil {
			return err
		}
	}
	// The image is as long as the disk, whatever its last block holds.
	return d.put(w, d.blocks-1, make([]byte, blockSize))
}

func (d *diskImage) writeChildren(w io.WriterAt, parent *diskNode) error {
	// Each hash chain's headers lie together, in ascending block order. The
	// Amiga reads a chain to find a name, and the kit reads the image in
	// pieces of 64 KiB and keeps only a few: with a chain spread over a folder
	// of thousands of files, every name took many reads.
	chains := slices.Clone(parent.children)
	slices.SortStableFunc(chains, func(a, b *diskNode) int { return hashName(a.name) - hashName(b.name) })
	last := map[int]*diskNode{}
	for _, n := range chains {
		n.block = d.take()
		slot := hashName(n.name)
		if previous := last[slot]; previous != nil {
			previous.next = n.block
		}
		last[slot] = n
	}
	for _, n := range parent.children {
		block := newBlock(typeHeader)
		block.long(4, n.block)
		block.name(n.name)
		block.long(496, n.next)
		block.long(500, parent.block)
		if n.file == nil {
			if err := d.writeChildren(w, n); err != nil {
				return err
			}
			block.hashTable(n)
			block.long(508, kindDirectory)
		} else if err := d.writeFile(w, n, block); err != nil {
			return err
		}
		if err := d.put(w, n.block, block.sum(20)); err != nil {
			return err
		}
	}
	return nil
}

// writeFile writes n's data and list blocks, and fills in its header.
func (d *diskImage) writeFile(w io.WriterAt, n *diskNode, header diskBlock) error {
	data, err := n.file.read()
	if err != nil {
		return err
	}
	if int64(len(data)) != n.file.size {
		return errArchive
	}
	header.long(324, len(data))
	header.long(508, kindFile)
	list, at := header, n.block
	for count := 0; len(data) > 0; count++ {
		if count == hashSlots {
			next := d.take()
			list.long(504, next)
			if at != n.block {
				if err := d.put(w, at, list.sum(20)); err != nil {
					return err
				}
			}
			list, at, count = newBlock(typeList), next, 0
			list.long(4, at)
			list.long(500, n.block)
			list.long(508, kindFile)
		}
		block := d.take()
		size := min(blockSize, len(data))
		if err := d.put(w, block, data[:size]); err != nil {
			return err
		}
		data = data[size:]
		list.long(8, count+1)
		list.long(24+4*(hashSlots-1-count), block)
		if at == n.block && count == 0 {
			list.long(16, block)
		}
	}
	if at == n.block {
		return nil
	}
	return d.put(w, at, list.sum(20))
}

func (d *diskImage) put(w io.WriterAt, block int, data []byte) error {
	if block >= d.blocks {
		return errTooLarge
	}
	_, err := w.WriteAt(data, int64(block+cylinderBlocks)*blockSize)
	return err
}

func (d *diskImage) writeRigidDisk(w io.WriterAt) error {
	cylinders := d.blocks/cylinderBlocks + 1
	disk := make(diskBlock, blockSize)
	copy(disk, "RDSK")
	disk.long(4, 64)
	disk.long(12, 7)
	disk.long(16, blockSize)
	disk.long(20, 7) // the only disk
	for at := 24; at < 64; at += 4 {
		disk.long(at, -1)
	}
	disk.long(28, 1) // the partition's block
	disk.long(64, cylinders)
	disk.long(68, diskSectors)
	disk.long(72, diskHeads)
	disk.long(76, 1)
	disk.long(80, cylinders)
	disk.long(96, cylinders)
	disk.long(100, cylinders)
	disk.long(104, 3)
	disk.long(132, cylinderBlocks-1)
	disk.long(136, 1)
	disk.long(140, cylinders-1)
	disk.long(144, cylinderBlocks)
	disk.long(152, 1)
	copy(disk[160:], "FES     Amiga game      1.0 ")

	part := make(diskBlock, blockSize)
	copy(part, "PART")
	part.long(4, 64)
	part.long(12, 7)
	part.long(16, -1)
	part.long(20, 1) // bootable
	copy(part[36:], "\x03DH0")
	for i, v := range []int{
		16, blockSize / 4, 0, diskHeads, 1, diskSectors, reserved, 0, 0,
		1, cylinders - 1, d.buffers, 0, 0x1fe00, 0x7ffffffe, 0, dosType,
	} {
		part.long(128+4*i, v)
	}
	if _, err := w.WriteAt(disk.sumOf(8, 256), 0); err != nil {
		return err
	}
	_, err := w.WriteAt(part.sumOf(8, 256), blockSize)
	return err
}

type diskBlock []byte

func newBlock(kind int) diskBlock {
	b := make(diskBlock, blockSize)
	b.long(0, kind)
	return b
}

func (b diskBlock) long(at, value int) { binary.BigEndian.PutUint32(b[at:], uint32(value)) }

func (b diskBlock) name(name string) {
	b[432] = byte(len(name))
	copy(b[433:], name)
}

func (b diskBlock) hashTable(n *diskNode) {
	for _, child := range slices.Backward(n.children) {
		b.long(24+4*hashName(child.name), child.block)
	}
}

func (b diskBlock) sum(at int) diskBlock { return b.sumOf(at, blockSize) }

// sumOf sets the long at so that the first size bytes add up to zero.
func (b diskBlock) sumOf(at, size int) diskBlock {
	b.long(at, 0)
	var sum uint32
	for i := 0; i < size; i += 4 {
		sum += binary.BigEndian.Uint32(b[i:])
	}
	b.long(at, int(-int32(sum)))
	return b
}

// hashName is the slot of a name in its folder's hash table.
func hashName(name string) int {
	hash := len(name)
	for _, c := range []byte(upperName(name)) {
		hash = (hash*13 + int(c)) & 0x7ff
	}
	return hash % hashSlots
}

// upperName is a name in the capitals of the international file system.
func upperName(name string) string {
	upper := []byte(name)
	for i, c := range upper {
		if (c >= 'a' && c <= 'z') || (c >= 0xe0 && c <= 0xfe && c != 0xf7) {
			upper[i] = c - 0x20
		}
	}
	return string(upper)
}
