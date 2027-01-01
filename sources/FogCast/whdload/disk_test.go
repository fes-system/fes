package whdload

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
)

// memoryImage is an image in memory that starts as zeros.
type memoryImage []byte

func (m memoryImage) WriteAt(data []byte, at int64) (int, error) {
	return copy(m[at:], data), nil
}

func bytesFile(path string, data []byte) diskFile {
	return diskFile{path: path, size: int64(len(data)), read: func() ([]byte, error) { return data, nil }}
}

func buildDisk(t *testing.T, files []diskFile, spare int64) (*diskImage, memoryImage) {
	t.Helper()
	d, err := newDiskImage(files, spare)
	if err != nil {
		t.Fatal(err)
	}
	image := make(memoryImage, d.size())
	if err := d.write(image); err != nil {
		t.Fatal(err)
	}
	return d, image
}

// checker reads an image the way AmigaDOS does, and notes each block it uses.
type checker struct {
	t     *testing.T
	data  []byte // the partition
	used  map[int]bool
	files map[string][]byte
}

func readDisk(t *testing.T, image []byte) *checker {
	t.Helper()
	sum := func(block []byte) (sum uint32) {
		for i := 0; i < len(block); i += 4 {
			sum += binary.BigEndian.Uint32(block[i:])
		}
		return sum
	}
	part := image[blockSize:]
	if string(image[:4]) != "RDSK" || sum(image[:256]) != 0 || string(part[:4]) != "PART" || sum(part[:256]) != 0 {
		t.Fatal("bad rigid disk block or partition block")
	}
	c := &checker{t: t, data: image[cylinderBlocks*blockSize:], used: map[int]bool{}, files: map[string][]byte{}}
	blocks := len(c.data) / blockSize
	root := c.block(blocks / 2)
	if c.long(root, 508) != kindRoot || c.long(root, 312) != -1 {
		t.Fatal("bad root block")
	}
	c.folder(root, blocks/2, "")
	var bitmaps []int
	for at := 316; at < 416; at += 4 {
		bitmaps = append(bitmaps, c.long(root, at))
	}
	for next := c.long(root, 416); next != 0; {
		c.use(next)
		extension := c.data[next*blockSize:]
		for at := 0; at < 508; at += 4 {
			bitmaps = append(bitmaps, c.long(extension, at))
		}
		next = c.long(extension, 508)
	}
	bitmaps = slices.DeleteFunc(bitmaps, func(b int) bool { return b == 0 })
	free := map[int]bool{}
	for i, at := range bitmaps {
		block := c.block(at)
		for j := range bitmapBlocks {
			if uint32(c.long(block, 4+j/32*4))>>(j%32)&1 != 0 {
				free[reserved+i*bitmapBlocks+j] = true
			}
		}
	}
	for n := reserved; n < blocks; n++ {
		if free[n] == c.used[n] {
			t.Fatalf("block %d: free %v, used %v", n, free[n], c.used[n])
		}
	}
	return c
}

func (c *checker) long(block []byte, at int) int {
	return int(int32(binary.BigEndian.Uint32(block[at:])))
}

func (c *checker) use(n int) {
	if c.used[n] {
		c.t.Fatalf("block %d is used twice", n)
	}
	c.used[n] = true
}

func (c *checker) block(n int) []byte {
	c.use(n)
	block := c.data[n*blockSize : (n+1)*blockSize]
	var sum uint32
	for i := 0; i < blockSize; i += 4 {
		sum += binary.BigEndian.Uint32(block[i:])
	}
	if sum != 0 {
		c.t.Fatalf("block %d has a bad checksum", n)
	}
	return block
}

func (c *checker) folder(folder []byte, own int, path string) {
	for slot := range hashSlots {
		for at, last := c.long(folder, 24+4*slot), 0; at != 0; {
			if at <= last {
				c.t.Fatalf("hash chain goes from %d to %d", last, at)
			}
			last = at
			block := c.block(at)
			name := string(block[433 : 433+int(block[432])])
			if hashName(name) != slot || c.long(block, 4) != at || c.long(block, 500) != own {
				c.t.Fatalf("%s%s is in the wrong place", path, name)
			}
			if c.long(block, 508) == kindDirectory {
				c.folder(block, at, path+name+"/")
			} else {
				c.files[path+name] = c.file(block, at)
			}
			at = c.long(block, 496)
		}
	}
}

func (c *checker) file(header []byte, own int) []byte {
	var data []byte
	left := c.long(header, 324)
	for list := header; ; {
		count := c.long(list, 8)
		for i := range count {
			n := c.long(list, 24+4*(hashSlots-1-i))
			c.use(n)
			size := min(left, blockSize)
			data = append(data, c.data[n*blockSize:n*blockSize+size]...)
			left -= size
		}
		next := c.long(list, 504)
		if next == 0 {
			break
		}
		list = c.block(next)
		if c.long(list, 0) != typeList || c.long(list, 500) != own {
			c.t.Fatalf("bad list block %d", next)
		}
	}
	if left != 0 {
		c.t.Fatalf("%d bytes are missing", left)
	}
	return data
}

func pattern(size, seed int) []byte {
	out := make([]byte, size)
	for i := range out {
		out[i] = byte(i*7 + i>>8 + seed)
	}
	return out
}

func TestDiskHoldsItsFiles(t *testing.T) {
	want := map[string][]byte{"Empty": {}, "S/Startup-Sequence": []byte("CD SYS:Game\n"), "Game/Spiel\xfc": pattern(5, 1)}
	for i, size := range []int{1, 512, 513, 72 * 512, 72*512 + 1, 144 * 512, 3_000_000} {
		want[fmt.Sprintf("Game/data/size%d", size)] = pattern(size, i)
	}
	// Enough names to make long hash chains.
	for i := range 300 {
		want[fmt.Sprintf("Game/many/file.%03d", i)] = pattern(i, i)
	}
	var files []diskFile
	for _, name := range slices.Sorted(maps.Keys(want)) {
		files = append(files, bytesFile(name, want[name]))
	}
	d, image := buildDisk(t, files, 1<<20)
	if d.size()%(cylinderBlocks*blockSize) != 0 {
		t.Errorf("size %d is not a whole number of cylinders", d.size())
	}
	got := readDisk(t, image).files
	if !maps.EqualFunc(got, want, bytes.Equal) {
		t.Errorf("read %d files, want %d, or their data differs", len(got), len(want))
	}
	if _, again := buildDisk(t, files, 1<<20); !bytes.Equal(again, image) {
		t.Error("the same files give another image")
	}
}

// Finding a name in a folder of thousands of files takes few reads of the
// image: the kit reads it in pieces of 64 KiB and keeps 16 of them.
func TestLargeFolderIsFoundInFewReads(t *testing.T) {
	const piece, kept = 64 << 10, 16
	var files []diskFile
	for i := range 3600 {
		files = append(files, bytesFile(fmt.Sprintf("Game/data/%d.vmd", i*7), nil))
	}
	d, image := buildDisk(t, files, 0)
	var cache []int
	reads := 0
	header := func(block int) diskBlock {
		at := (block + cylinderBlocks) * blockSize
		i := slices.Index(cache, at/piece)
		if i >= 0 {
			cache = slices.Delete(cache, i, i+1)
		} else {
			reads++
		}
		cache = append(cache, at/piece)
		cache = cache[max(0, len(cache)-kept):]
		return diskBlock(image[at : at+blockSize])
	}
	folder := d.root.children[0].children[0]
	for _, file := range folder.children {
		at := int(binary.BigEndian.Uint32(header(folder.block)[24+4*hashName(file.name):]))
		for at != 0 && at != file.block {
			at = int(binary.BigEndian.Uint32(header(at)[496:]))
		}
		if at == 0 {
			t.Fatalf("%s is not in its chain", file.name)
		}
		header(at)
	}
	if reads > 2*len(files) {
		t.Errorf("%d reads to find %d files", reads, len(files))
	}
	t.Logf("%d reads to find %d files", reads, len(files))
}

// A partition above 50 MB needs more bitmap blocks than the root points to,
// and files on both sides of the root.
func TestOnlyALargeFolderGetsBuffersAndANote(t *testing.T) {
	for files, want := range map[int]int{3: 30, 1000: 30, 3600: 3630, 5000: 4000} {
		var list []diskFile
		for i := range files {
			list = append(list, bytesFile(fmt.Sprintf("Game/data/%d", i), nil))
		}
		_, image := buildDisk(t, list, 0)
		if got := int(binary.BigEndian.Uint32(image[blockSize+128+4*11:])); got != want {
			t.Errorf("%d files: %d buffers, want %d", files, got, want)
		}
		if note := strings.Contains((&Game{files: list}).startup(false), "Echo"); note != (files > largeFolder) {
			t.Errorf("%d files: note %v", files, note)
		}
	}
}

func TestLargeDisk(t *testing.T) {
	want := map[string][]byte{"a": pattern(40_000_000, 1), "b": pattern(30_000_000, 2)}
	_, image := buildDisk(t, []diskFile{bytesFile("a", want["a"]), bytesFile("b", want["b"])}, 0)
	if got := readDisk(t, image).files; !maps.EqualFunc(got, want, bytes.Equal) {
		t.Error("the data differs")
	}
}

func TestDiskRefusesNames(t *testing.T) {
	for _, names := range [][]string{
		{"Game/a name of more than thirty characters"}, {"Game/a:b"}, {"Game//x"}, {"a", "A"}, {"a", "a/b"},
	} {
		var files []diskFile
		for _, name := range names {
			files = append(files, bytesFile(name, nil))
		}
		if _, err := newDiskImage(files, 0); !errors.Is(err, errName) {
			t.Errorf("%q: %v", names, err)
		}
	}
}
