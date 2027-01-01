package amigatracks

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"strings"
	"testing"
)

// block is a block of a test disk, in the words of the format.
type block struct {
	cells, gap  int
	data        []byte // the stream
	flags       uint32 // SPS
	gapDefault  byte
	gapStream   []byte
	rawDataBits bool
}

type testTrack struct {
	cylinder, side, density, start uint32
	blocks                         []block
}

func be(values ...uint32) (out []byte) {
	for _, v := range values {
		out = binary.BigEndian.AppendUint32(out, v)
	}
	return out
}

func record(kind string, body []byte) []byte {
	head := append([]byte(kind), be(uint32(12+len(body)), 0)...)
	sum := crc32.ChecksumIEEE(append(head[:12:12], body...))
	binary.BigEndian.PutUint32(head[8:], sum)
	return append(head, body...)
}

func ipfFile(encoder, platform uint32, tracks ...testTrack) []byte {
	file := record("CAPS", nil)
	info := make([]uint32, 21)
	info[0], info[1], info[7], info[9], info[12] = 1, encoder, 83, 1, platform
	file = append(file, record("INFO", be(info...))...)
	var data []byte
	for i, t := range tracks {
		key := uint32(i + 1)
		var descriptors, gaps, streams []byte
		var total int
		base := 32 * len(t.blocks)
		for _, b := range t.blocks {
			gaps = append(gaps, b.gapStream...)
		}
		gapAt := base
		dataAt := base + len(gaps)
		for _, b := range t.blocks {
			total += b.cells + b.gap
			flags := b.flags
			if b.rawDataBits {
				flags |= flagBits
			}
			descriptors = append(descriptors, be(uint32(b.cells), uint32(b.gap), uint32(gapAt), 1, 2, flags,
				uint32(b.gapDefault), uint32(dataAt))...)
			gapAt += len(b.gapStream)
			dataAt += len(b.data)
			streams = append(streams, b.data...)
		}
		extra := append(append(descriptors, gaps...), streams...)
		image := make([]uint32, 17)
		image[0], image[1], image[2], image[6] = t.cylinder, t.side, t.density, t.start
		image[9], image[10], image[13] = uint32(total), uint32(len(t.blocks)), key
		file = append(file, record("IMGE", be(image...))...)
		data = append(data, record("DATA", be(uint32(len(extra)), uint32(8*len(extra)), crc32.ChecksumIEEE(extra), key))...)
		data = append(data, extra...)
	}
	return append(file, data...)
}

// The stream elements, with sizes in bytes.
func sync(words ...uint16) []byte {
	out := []byte{1<<5 | elementSync, byte(2 * len(words))}
	for _, w := range words {
		out = binary.BigEndian.AppendUint16(out, w)
	}
	return out
}
func plain(data ...byte) []byte { return append([]byte{1<<5 | elementData, byte(len(data))}, data...) }
func stream(elements ...[]byte) []byte {
	return append(bytes.Join(elements, nil), 0)
}

// slotOf unpacks a track of an image.
func slotOf(t *testing.T, image []byte, n int) (cells []byte, noise []bool, clocks []int) {
	t.Helper()
	if len(image) != ImageBytes {
		t.Fatalf("image has %d bytes", len(image))
	}
	slot := image[n*slotBytes : (n+1)*slotBytes]
	if string(slot[:4]) != "FATR" {
		t.Fatalf("track %d has no header", n)
	}
	beats, last, sum := int(binary.BigEndian.Uint16(slot[4:])), int(binary.BigEndian.Uint16(slot[6:])), 0
	for b := range beats {
		beat, count := slot[16*(b+1):], beatCells
		if b == beats-1 {
			count = last
		}
		word := binary.BigEndian.Uint16(beat[14:])
		clocks = append(clocks, int(word&maxClocks))
		noise = append(noise, word&noiseBit != 0)
		sum += int(word & maxClocks)
		for i := range count {
			cells = append(cells, bitOf(beat, i))
		}
	}
	if sum != Revolution {
		t.Fatalf("track %d lasts %d clocks", n, sum)
	}
	return cells, noise, clocks
}

func words(cells []byte) (out []uint16) {
	for i := 0; i+16 <= len(cells); i += 16 {
		var w uint16
		for _, c := range cells[i : i+16] {
			w = w<<1 | uint16(c)
		}
		out = append(out, w)
	}
	return out
}

func convert(t *testing.T, file []byte) []byte {
	t.Helper()
	image, err := FromIPF(file)
	if err != nil {
		t.Fatal(err)
	}
	return image
}

func equal(t *testing.T, what string, got, want []uint16) {
	t.Helper()
	if len(got) < len(want) {
		t.Fatalf("%s: %d words, not %d", what, len(got), len(want))
	}
	for i, w := range want {
		if got[i] != w {
			t.Fatalf("%s: word %d is %04x, not %04x (%04x)", what, i, got[i], w, got[:len(want)])
		}
	}
}

// long fills a block to a track of usual length.
func long(first ...[]byte) block {
	used := 0
	for _, e := range first {
		n := 8 * int(e[1])
		if e[0]&31 == elementData {
			n *= 2
		}
		used += n
	}
	size := (100000 - used) / 16
	size -= size % 255
	elements := first
	for range size / 255 {
		elements = append(elements, plain(make([]byte, 255)...))
	}
	return block{cells: used + 16*size, data: stream(elements...)}
}

func TestDataIsEncodedAndSyncIsNot(t *testing.T) {
	b := long(plain(0, 0), sync(0x4489, 0x4489), plain(0xff, 0x01))
	b.gap, b.gapDefault = 48, 0
	image := convert(t, ipfFile(encoderCAPS, platformAmiga, testTrack{cylinder: 3, side: 1, density: 2, blocks: []block{b}}))
	cells, noise, _ := slotOf(t, image, 7)
	if len(cells) != b.cells+48 || noise[0] {
		t.Fatalf("%d cells, noise %v", len(cells), noise[0])
	}
	equal(t, "data", words(cells), []uint16{0xaaaa, 0xaaaa, 0x4489, 0x4489, 0x5555, 0x2aa9, 0x2aaa})
	equal(t, "gap", words(cells[b.cells:]), []uint16{0xaaaa, 0xaaaa, 0xaaaa})
	// What the file doesn't have is noise.
	cells, noise, _ = slotOf(t, image, 6)
	if len(cells) != Revolution/56 || !noise[0] || bytes.Contains(cells, []byte{1}) {
		t.Fatal("a missing track should be noise")
	}
}

func TestTheTrackStartsAfterTheIndex(t *testing.T) {
	b := long(sync(0x4489, 0x4489))
	b.gap = 32
	image := convert(t, ipfFile(encoderCAPS, platformAmiga, testTrack{density: 2, start: 1600, blocks: []block{b}}))
	cells, _, _ := slotOf(t, image, 0)
	equal(t, "start", words(cells[1600:]), []uint16{0x4489, 0x4489, 0x2aaa})
	equal(t, "before", words(cells[1600-32:]), []uint16{0xaaaa, 0xaaaa, 0x4489})
}

func TestFuzzyBitsAreNoise(t *testing.T) {
	b := long(sync(0x4489), []byte{1<<5 | elementFuzzy, 42}, plain(0xff))
	b.cells += 8 * 42 // long counts the fuzzy bytes as cells, but they are data
	image := convert(t, ipfFile(encoderSPS, platformAmiga, testTrack{density: 2, blocks: []block{b}}))
	cells, noise, _ := slotOf(t, image, 0)
	if bytes.Contains(cells[16:16+42*16], []byte{1}) || !noise[2] || noise[20] {
		t.Fatal("fuzzy bits should be empty cells in beats of noise")
	}
	equal(t, "after", words(cells[16+42*16:]), []uint16{0x5555})
}

func TestGapStreams(t *testing.T) {
	length := func(n byte) []byte { return []byte{1<<5 | gapLength, n} }
	sample := func(v ...byte) []byte { return append([]byte{1<<5 | gapSample, byte(8 * len(v))}, v...) }
	first := long(sync(0x4489))
	first.gap = 16 * 8
	for _, c := range []struct {
		name  string
		flags uint32
		data  []byte
		want  []uint16
	}{
		{"forward", flagForward, stream(length(16), sample(0xff), sample(0)),
			[]uint16{0x5555, 0x5555, 0x2aaa, 0xaaaa, 0xaaaa, 0xaaaa, 0xaaaa, 0xaaaa}},
		{"backward", flagBackward, stream(sample(0), length(16), sample(0xff)),
			[]uint16{0xaaaa, 0xaaaa, 0xaaaa, 0xaaaa, 0xaaaa, 0xaaaa, 0x5555, 0x5555}},
		{"both", flagForward | flagBackward, append(stream(length(8), sample(0xff)), stream(length(8), sample(0x0f))...),
			[]uint16{0x5555, 0x5555, 0x5555, 0x5555, 0x2a55, 0x2a55, 0x2a55, 0x2a55}},
	} {
		b := first
		b.flags, b.gapStream = c.flags, c.data
		cells, _, _ := slotOf(t, convert(t, ipfFile(encoderSPS, platformAmiga, testTrack{density: 2, blocks: []block{b}})), 0)
		equal(t, c.name, words(cells[b.cells:]), c.want)
	}
}

func TestSizesInBits(t *testing.T) {
	size := 3*16 + 7
	b := block{cells: 100000, rawDataBits: true}
	b.data = append(b.data, 1<<5|elementRaw, byte(size))
	b.data = append(b.data, 0x44, 0x89, 0x44, 0x89, 0x44, 0x89, 0xfe)
	b.data = append(b.data, 3<<5|elementFuzzy, 0, 0, 0)
	rest := b.cells - size - 1
	b.data[len(b.data)-3], b.data[len(b.data)-2], b.data[len(b.data)-1] = byte(rest/2>>16), byte(rest/2>>8), byte(rest/2)
	b.data = append(b.data, 1<<5|elementRaw, 1, 0x80, 0)
	cells, _, _ := slotOf(t, convert(t, ipfFile(encoderSPS, platformAmiga, testTrack{density: 2, blocks: []block{b}})), 0)
	equal(t, "raw", words(cells), []uint16{0x4489, 0x4489, 0x4489, 0xfe00})
	if cells[len(cells)-1] != 1 {
		t.Fatal("the last cell is not the last element")
	}
}

func TestProtectedTracksHaveUnevenCells(t *testing.T) {
	// Most Copylock sectors start with three bytes before the sync, the older
	// ones with the sync.
	sector := func(lead []byte, word uint16) block {
		body := [][]byte{plain(lead...), sync(word)}
		for range 4 {
			body = append(body, plain(make([]byte, 128)...))
		}
		return block{cells: 16*len(lead) + 16 + 4*128*16, gap: 1000, data: stream(body...)}
	}
	for _, c := range []struct {
		density uint32
		lead    []byte
		syncs   []uint16
		want    []float64 // of each block
	}{
		{densityCopylock, []byte{0xa0, 0, 0}, []uint16{0x8a91, 0x8a44, 0x8a45, 0x8a51, 0x8912, 0x8911, 0x8914, 0x8915, 0x8944, 0x8945, 0x8951},
			[]float64{1, 1, 1, 1, 0.95, 1, 1.05, 1, 1, 1, 1}},
		{densityCopylock, nil, []uint16{0x64aa, 0x64a9, 0x64a4, 0x64a5, 0x6492, 0x6491, 0x6494, 0x6495, 0x644a, 0x6449, 0x6444},
			[]float64{1, 1, 1, 1, 0.95, 1, 1.05, 1, 1, 1, 1}},
		{densityCopylockNew, []byte{0xa0, 0, 0}, []uint16{0x8912, 0x8911, 0x8914, 0x8915, 0x8944, 0x8945, 0x8951, 0x8a91, 0x8a44, 0x8a45, 0x8a51},
			[]float64{0.95, 1, 1.05, 1, 1, 1, 1, 1, 1, 1, 1}},
		{densitySpeedlock, nil, make([]uint16, 11), []float64{1, 1.1, 0.9, 1, 1, 1, 1, 1, 1, 1, 1}},
		{densitySpeedlockOld, nil, make([]uint16, 11), []float64{1, 1.05, 1, 1, 1, 1, 1, 1, 1, 1, 1}},
		{2, nil, []uint16{0x8912, 0x8912, 0x8912, 0x8912, 0x8912, 0x8912, 0x8912, 0x8912, 0x8912, 0x8912, 0x8912},
			[]float64{1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1}},
	} {
		tr := testTrack{density: c.density}
		sum := 0.0
		for i, s := range c.syncs {
			tr.blocks = append(tr.blocks, sector(c.lead, s))
			sum += c.want[i]
		}
		cells, _, clocks := slotOf(t, convert(t, ipfFile(encoderCAPS, platformAmiga, tr)), 0)
		size := len(cells) / 11
		for i, want := range c.want {
			middle := clocks[(i*size+size/2)/beatCells]
			expect := want / sum * Revolution / float64(size) * beatCells
			if d := float64(middle) - expect; d > 2 || d < -2 {
				t.Errorf("density %d, block %d: a beat lasts %d clocks, not %.0f", c.density, i, middle, expect)
			}
		}
	}
}

func TestRefusedFiles(t *testing.T) {
	good := ipfFile(encoderCAPS, platformAmiga, testTrack{density: 2, blocks: []block{long(sync(0x4489))}})
	if !IsIPF(good) || IsIPF(good[:7]) || IsIPF(make([]byte, 100)) {
		t.Fatal("IsIPF is wrong")
	}
	if _, err := FromIPF(ipfFile(encoderCAPS, 3, testTrack{density: 2, blocks: []block{long()}})); !errors.Is(err, ErrUnknownComputer) {
		t.Fatalf("a disk of another computer: %v", err)
	}
	refuse := func(name string, file []byte, want string) {
		t.Helper()
		if _, err := FromIPF(file); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, at := range []int{40, 130, 160, 250, len(good) - 5} {
		bad := bytes.Clone(good)
		bad[at] ^= 1
		refuse("a changed byte", bad, "IPF")
	}
	for _, n := range []int{20, 200, len(good) - 1} {
		refuse("a short file", good[:n], "short")
	}
	refuse("no tracks", ipfFile(encoderCAPS, platformAmiga), "no tracks")
	refuse("an unknown encoder", ipfFile(3, platformAmiga), "encoder")
	refuse("something else", make([]byte, 901120), "not an IPF")
	one := testTrack{density: 2, blocks: []block{long()}}
	refuse("a track twice", ipfFile(encoderCAPS, platformAmiga, one, one), "twice")
	b := long()
	b.cells += 16
	refuse("a wrong length", ipfFile(encoderCAPS, platformAmiga, testTrack{density: 2, blocks: []block{b}}), "cells of")
	b = long()
	b.data = b.data[:len(b.data)-1]
	refuse("a stream without an end", ipfFile(encoderCAPS, platformAmiga, testTrack{density: 2, blocks: []block{b}}), "runs past")
	refuse("a very short track", ipfFile(encoderCAPS, platformAmiga,
		testTrack{density: 2, blocks: []block{{cells: 16, data: stream(sync(0x4489))}}}), "range")
	refuse("a very long gap", ipfFile(encoderCAPS, platformAmiga,
		testTrack{density: 2, blocks: []block{{cells: 16, gap: 20000 * 8, data: stream(sync(0x4489))}}}), "range")
}

// Nothing in a file may crash the reader.
func FuzzFromIPF(f *testing.F) {
	b := long(sync(0x4489), []byte{1<<5 | elementFuzzy, 42})
	b.cells += 8 * 42
	b.gap, b.flags = 300, flagForward|flagBackward
	b.gapStream = append(stream([]byte{1<<5 | gapLength, 9, 1<<5 | gapSample, 8, 1}), stream([]byte{1<<5 | gapSample, 3, 1})...)
	f.Add(ipfFile(encoderSPS, platformAmiga, testTrack{density: 2, start: 7, blocks: []block{b}})[96+12:])
	f.Fuzz(func(t *testing.T, tail []byte) {
		// The records' checksums are made right, or nearly nothing would be read.
		file := append(record("CAPS", nil), record("INFO", be(1, encoderSPS, 1, 1, 0, 0, 0, 83, 0, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0))...)
		rest := bytes.Clone(tail)
		for at := 0; len(rest)-at >= 12; {
			size := int(binary.BigEndian.Uint32(rest[at+4:]))
			if size < 12 || size > len(rest)-at {
				break
			}
			r := rest[at : at+size]
			next := at + size
			if string(r[:4]) == "DATA" && size >= 28 {
				if n := int(binary.BigEndian.Uint32(r[12:])); n <= len(rest)-next {
					binary.BigEndian.PutUint32(r[20:], crc32.ChecksumIEEE(rest[next:next+n]))
					next += n
				}
			}
			copy(r, record(string(r[:4]), r[12:]))
			at = next
		}
		if image, err := FromIPF(append(file, rest...)); err == nil && len(image) != ImageBytes {
			t.Fatal("wrong image size")
		}
	})
}
