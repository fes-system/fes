package amigatracks

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

// stBlock is one sector as an ST writes it: gap, ID, gap, data and its tail.
func stBlock(cylinder, side, sector int, data []byte) block {
	part := func(body ...byte) []byte { return binary.BigEndian.AppendUint16(body, stCRC(body)) }
	syncs := sync(0x4489, 0x4489, 0x4489)
	elements := [][]byte{syncs, plain(part(markID, byte(cylinder), byte(side), byte(sector), 2)...), plain(bytes.Repeat([]byte{0x4e}, 22)...), syncs}
	for body := part(append([]byte{markData}, data...)...); len(body) > 0; {
		n := min(200, len(body))
		elements, body = append(elements, plain(body[:n]...)), body[n:]
	}
	return block{cells: 2 * 8 * (3 + 7 + 22 + 3 + 1 + len(data) + 2), gap: 2 * 8 * 40, gapDefault: 0x4e, data: stream(elements...)}
}

func stTrack(cylinder, side, sectors int, fill func(sector int) []byte) testTrack {
	t := testTrack{cylinder: uint32(cylinder), side: uint32(side), density: 2, start: 20000}
	for n := 1; n <= sectors; n++ {
		t.blocks = append(t.blocks, stBlock(cylinder, side, n, fill(n)))
	}
	return t
}

func TestAtariSTDiskBecomesItsSectors(t *testing.T) {
	sector := func(track, n int) []byte { return bytes.Repeat([]byte{byte(track), byte(n)}, stSector/2) }
	disk := func(cylinders, heads, sectors int, boot []byte) (tracks []testTrack) {
		for c := range cylinders {
			for h := range heads {
				tracks = append(tracks, stTrack(c, h, sectors, func(n int) []byte {
					if c+h == 0 && n == 1 && boot != nil {
						return boot
					}
					return sector(2*c+h, n)
				}))
			}
		}
		return tracks
	}
	boot := make([]byte, stSector)
	binary.LittleEndian.PutUint16(boot[11:], stSector)
	binary.LittleEndian.PutUint16(boot[19:], 81*10)
	binary.LittleEndian.PutUint16(boot[24:], 10)
	binary.LittleEndian.PutUint16(boot[26:], 1)
	for name, c := range map[string]struct {
		tracks []testTrack
		want   corepackage.AtariStGeometry
	}{
		"double-sided":                        {disk(80, 2, 9, nil), corepackage.AtariStGeometry{Tracks: 80, Heads: 2, Sectors: 9}},
		"one side, last cylinder empty":       {disk(79, 1, 9, nil), corepackage.AtariStGeometry{Tracks: 80, Heads: 2, Sectors: 9}},
		"ten sectors, as its boot sector has": {disk(80, 1, 10, boot), corepackage.AtariStGeometry{Tracks: 81, Heads: 1, Sectors: 10}},
		"ten sectors, no boot sector":         {disk(82, 1, 10, nil), corepackage.AtariStGeometry{Tracks: 82, Heads: 2, Sectors: 10}},
	} {
		image, err := AtariSTFromIPF(ipfFile(encoderCAPS, platformAtariST, c.tracks...), false)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, _ := corepackage.AtariStGeometryForSize(int64(len(image))); got != c.want {
			t.Fatalf("%s: %d bytes, %+v", name, len(image), got)
		}
		for _, track := range c.tracks {
			cyl, side := int(track.cylinder), int(track.side)
			for n := 1; n <= len(track.blocks); n++ {
				want := sector(2*cyl+side, n)
				if cyl+side == 0 && n == 1 && name == "ten sectors, as its boot sector has" {
					want = boot
				}
				at := ((cyl*c.want.Heads+side)*c.want.Sectors + n - 1) * stSector
				if !bytes.Equal(image[at:at+stSector], want) {
					t.Fatalf("%s: cylinder %d side %d sector %d differs", name, cyl, side, n)
				}
			}
		}
	}
}

func TestAtariSTDiskThatSectorsCannotHoldIsRefused(t *testing.T) {
	zeros := func(int) []byte { return make([]byte, stSector) }
	damaged := stTrack(1, 0, 9, zeros)
	damaged.blocks[3].data[60] ^= 1 // in the data, so its checksum is wrong
	other := stTrack(1, 0, 9, zeros)
	other.blocks[8] = stBlock(1, 0, 11, zeros(0))
	for name, c := range map[string]struct {
		track testTrack
		want  error
	}{
		"bad checksum":   {damaged, ErrSTProtected},
		"odd number":     {other, ErrSTProtected},
		"wrong cylinder": {stTrack(2, 0, 9, zeros), ErrSTProtected},
		"past the end":   {stTrack(83, 0, 9, zeros), ErrSTProtected},
		"few sectors":    {stTrack(1, 0, 5, zeros), ErrSTProtected},
		"eleven sectors": {stTrack(1, 0, 11, zeros), ErrSTFull},
	} {
		if name != "past the end" {
			c.track.cylinder = 1
		}
		if _, err := AtariSTFromIPF(ipfFile(encoderCAPS, platformAtariST, stTrack(0, 0, 9, zeros), c.track), false); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A drive that takes raw tracks gets them for a disk that a .st can't hold, and
// the .st, which a game can write to, for any other.
func TestAtariSTDiskBecomesRawTracksWhenItNeedsThem(t *testing.T) {
	zeros := func(int) []byte { return make([]byte, stSector) }
	full := func(track testTrack) testTrack { // as long as a drive writes it
		track.blocks[len(track.blocks)-1].gap += 16 * (6250 - 590*len(track.blocks))
		return track
	}
	damaged := full(stTrack(1, 0, 9, zeros))
	damaged.blocks[3].data[60] ^= 1
	for name, c := range map[string]struct {
		track testTrack
		raw   bool
	}{
		"plain":          {full(stTrack(1, 0, 9, zeros)), false},
		"bad checksum":   {damaged, true},
		"eleven sectors": {stTrack(1, 0, 11, zeros), true},
		"short track":    {stTrack(1, 0, 9, zeros), true},
	} {
		file := ipfFile(encoderCAPS, platformAtariST, full(stTrack(0, 0, 9, zeros)), c.track)
		image, err := AtariSTFromIPF(file, true)
		if err != nil || (len(image) == ImageBytes) != c.raw || ImageBytes != corepackage.AtariStTrackImageBytes {
			t.Errorf("%s: %d bytes, %v", name, len(image), err)
		}
		if c.raw && string(image[:4]) != "FATR" {
			t.Errorf("%s: no track at the start", name)
		}
	}
}

// A drive reads noise where a protection left a stretch of the track without
// transitions, and nowhere else.
func TestAtariSTSilenceIsNoise(t *testing.T) {
	blank := stTrack(0, 0, 9, func(int) []byte { return make([]byte, stSector) })
	elements := [][]byte{plain(bytes.Repeat([]byte{0x4e}, 20)...), sync(make([]uint16, 64)...), plain(bytes.Repeat([]byte{0x4e}, 20)...)}
	blank.blocks[8] = block{cells: 2*8*20 + 1024 + 2*8*20, gap: 2 * 8 * 40, gapDefault: 0x4e, data: stream(elements...)}
	image, err := AtariSTFromIPF(ipfFile(encoderCAPS, platformAtariST, blank), true)
	if err != nil || len(image) != ImageBytes {
		t.Fatalf("%d bytes, %v", len(image), err)
	}
	noisy := 0
	for beat := range int(binary.BigEndian.Uint16(image[4:])) {
		if image[16*(beat+1)+14]&0x80 != 0 {
			noisy++
		}
	}
	if noisy < 1024/beatCells || noisy > 1024/beatCells+2 {
		t.Fatalf("%d beats with noise", noisy)
	}
}

// Some disks start on both computers.
func TestIPFOfAnotherComputerIsRefused(t *testing.T) {
	boot := stTrack(0, 0, 9, func(int) []byte { return make([]byte, stSector) })
	if _, err := AtariSTFromIPF(ipfFile(encoderCAPS, platformAmiga, boot), true); !errors.Is(err, ErrNotAtariST) {
		t.Fatal(err)
	}
	if _, err := AtariSTFromIPF(ipfFile(encoderCAPS, 0, boot), false); err != nil {
		t.Fatal(err)
	}
}

// The made-up disks in testdata are for the tests of other packages:
// UPDATE_TESTDATA=1 writes them again.
func TestAtariSTTestdata(t *testing.T) {
	for n := 1; n <= 2; n++ {
		file := ipfFile(encoderCAPS, platformAtariST, stTrack(0, 0, 9, func(int) []byte { return bytes.Repeat([]byte{byte(n)}, stSector) }))
		name := filepath.Join("testdata", fmt.Sprintf("atari-st-%d.ipf", n))
		if os.Getenv("UPDATE_TESTDATA") != "" {
			if err := os.WriteFile(name, file, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if have, err := os.ReadFile(name); err != nil || !bytes.Equal(have, file) {
			t.Fatalf("%s differs: %v", name, err)
		}
	}
}
