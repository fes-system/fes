package fogcast

import (
	"archive/zip"
	"bytes"
	"crypto/sha1" // The public Kickstart lists name images by SHA-1.
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

// One Amiga BIOS folder holds the Kickstarts of several models, and most are
// 512 KiB: a file's size does not say which machine it starts. These are the
// known images each model starts with, in the order the host takes them.
var amigaKickstarts = map[string][]string{
	"fes.amiga":           {kickstart13, kickstart12},
	"fes.amiga-500plus":   {kickstart204, kickstart31A600},
	"fes.amiga-600":       {kickstart205, kickstart31A600},
	"fes.amiga-1200":      {kickstart31A1200, kickstart30A1200},
	"fes.amiga-1200-030":  {kickstart31A1200, kickstart30A1200},
	"fes.amiga-4000":      {kickstart31A4000, kickstart30A4000},
	"fes.amiga-4000-fast": {kickstart31A4000, kickstart30A4000},
	"fes.amiga-cd32":      {firmwareCD32},
}

const (
	kickstart12      = "11f9e62cf299f72184835b7b2a70a16333fc0d88" // 33.180, A500
	kickstart13      = "891e9a547772fe0c6c19b610baf8bc4ea7fcb785" // 34.5, A500
	kickstart204     = "c5839f5cb98a7a8947065c3ed2f14f5f42e334a1" // 37.175, A500+
	kickstart205     = "02843c4253bbd29aba535b0aa3bd9a85034ecde4" // 37.350, A600
	kickstart31A600  = "3b7f1493b27e212830f989f26ca76c02049f09ca" // 40.63, A500, A500+, A600
	kickstart30A1200 = "70033828182fffc7ed106e5373a8b89dda76faa5" // 39.106, A1200
	kickstart31A1200 = "e21545723fe8374e91342617604f1b3d703094f1" // 40.68, A1200
	kickstart30A4000 = "f0b4e9e29e12218c2d5bd7020e4e785297d91fd7" // 39.106, A4000
	kickstart31A4000 = "5fe04842d04a489720f0f4bb0e46948199406f49" // 40.68, A4000
	kickstart31CD32  = "3525be8887f79b5929e017b42380a79edfee542d" // 40.60, CD32
	firmwareCD32     = "06807db3181637455f4d46582d9972afec8956d9" // the CD32's two ROMs, joined
	extendedROMCD32  = "5bef3d628ce59cc02a66e6e4ae0da48f60e78f7f" // CD32 extended ROM
)

// cd32ROMs are the two that make up firmwareCD32, in their order.
var cd32ROMs = [2]string{kickstart31CD32, extendedROMCD32}

const (
	amigaCD32FirmwareBytes = 1 << 20
	amigaSystem            = protocol.System("amiga")
	// amigaROMFileMax is well above the largest Kickstart, 1 MiB, zipped or
	// not. Larger files in the folder are not read.
	amigaROMFileMax = 4 << 20
)

// amigaKickstartsFor is the known Kickstarts of coreID's machine, or false
// for a core that is not an Amiga.
func amigaKickstartsFor(coreID string) ([]string, bool) {
	own, ok := amigaKickstarts[strings.TrimSuffix(strings.TrimSuffix(coreID, "-ntsc"), "-fpu")]
	return own, ok
}

// amigaROM is one ROM image that a file in a BIOS folder holds.
type amigaROM struct {
	path  string
	index int       // among amigaROMImages of the file
	next  *amigaROM // a second ROM that follows this one
	size  int64
	sum   string
	plain bool // the image is the file as it is
}

// amigaFirmware lists the images of size bytes in dirs that may start a
// machine whose known Kickstarts are own: those come first, in their order,
// then plain files that hold nothing known. An image known to be for another
// model is left out.
func amigaFirmware(own, dirs []string, size int64) []amigaROM {
	fits := make([][]amigaROM, len(own))
	var kickstarts, extended []amigaROM // the CD32's, in files of their own
	var unknown []amigaROM
	for _, dir := range dirs {
		roms := amigaROMs(dir)
		for _, rom := range roms {
			switch rom.sum {
			case cd32ROMs[0]:
				kickstarts = append(kickstarts, rom)
			case cd32ROMs[1]:
				extended = append(extended, rom)
			}
			if rom.size != size {
				continue
			}
			if i := slices.Index(own, rom.sum); i >= 0 {
				fits[i] = append(fits[i], rom)
			} else if rom.plain && !slices.ContainsFunc(roms, func(r amigaROM) bool {
				return r.path == rom.path && knownAmigaROM(r.sum)
			}) {
				unknown = append(unknown, rom)
			}
		}
	}
	if i := slices.Index(own, firmwareCD32); i >= 0 && len(kickstarts) > 0 && len(extended) > 0 {
		joined := kickstarts[0]
		joined.next = &extended[0]
		if joined.size += joined.next.size; joined.size == size {
			fits[i] = append(fits[i], joined)
		}
	}
	return append(slices.Concat(fits...), unknown...)
}

// AmigaFirmwareFiles names the files in system's BIOS folders that coreID can
// start with, the one a launch takes first; false for a core that is not an
// Amiga, where every file of the right size fits.
func (s *Service) AmigaFirmwareFiles(coreID string, system protocol.System, size int64) ([]string, bool) {
	own, ok := amigaKickstartsFor(coreID)
	if !ok {
		return nil, false
	}
	names := []string{}
	for _, rom := range amigaFirmware(own, s.SystemBIOSFolders(system), size) {
		if name := filepath.Base(rom.path); !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names, true
}

// ForAnotherAmiga reports whether data is a known Kickstart that coreID, an
// Amiga, does not start with.
func (s *Service) ForAnotherAmiga(coreID string, data []byte) bool {
	own, ok := amigaKickstartsFor(coreID)
	if !ok {
		return false
	}
	known := false
	for _, image := range withHalf(data) {
		digest := sha1.Sum(image)
		sum := hex.EncodeToString(digest[:])
		if slices.Contains(own, sum) {
			return false
		}
		known = known || knownAmigaROM(sum)
	}
	return known
}

func knownAmigaROM(sum string) bool {
	if slices.Contains(cd32ROMs[:], sum) {
		return true
	}
	for _, images := range amigaKickstarts {
		if slices.Contains(images, sum) {
			return true
		}
	}
	return false
}

// amigaROMs lists the images in dir's files, by file name. A file is read
// again only when its size or time changes: the folder may be on a slow share
// and the menu asks often.
func amigaROMs(dir string) []amigaROM {
	var out []amigaROM
	for _, file := range listBIOSDir(dir) { // sorted by name
		if file.size > amigaROMFileMax {
			continue
		}
		path := file.path
		amigaROMCache.Lock()
		read, ok := amigaROMCache.files[path]
		amigaROMCache.Unlock()
		if !ok || read.size != file.size || !read.modified.Equal(file.modified) {
			images, plain, err := amigaROMImages(path)
			if err != nil {
				continue
			}
			read = amigaROMFile{size: file.size, modified: file.modified}
			for i, image := range images {
				sum := sha1.Sum(image)
				read.roms = append(read.roms, amigaROM{
					path: path, index: i, size: int64(len(image)), sum: hex.EncodeToString(sum[:]), plain: plain && i == 0,
				})
			}
			amigaROMCache.Lock()
			amigaROMCache.files[path] = read
			amigaROMCache.Unlock()
		}
		out = append(out, read.roms...)
	}
	return out
}

type amigaROMFile struct {
	size     int64
	modified time.Time
	roms     []amigaROM
}

var amigaROMCache = struct {
	sync.Mutex
	files map[string]amigaROMFile
}{files: map[string]amigaROMFile{}}

// data reads the image, or fails if the file has changed.
func (r amigaROM) data() ([]byte, error) {
	images, _, err := amigaROMImages(r.path)
	if err != nil {
		return nil, err
	}
	if r.index < len(images) {
		if sum := sha1.Sum(images[r.index]); hex.EncodeToString(sum[:]) == r.sum {
			if r.next == nil {
				return images[r.index], nil
			}
			rest, err := r.next.data()
			return append(images[r.index], rest...), err
		}
	}
	return nil, os.ErrNotExist
}

// amigaROMImages returns the ROM images that a file may hold, in the forms
// that ROM collections keep them: the plain image, a 256 KiB image stored
// twice, and a zip of either or of the two chips of a 32-bit Amiga. The
// chips' order can't be told from their names, so both are given; only the
// right one has a known SHA-1. plain says that the first is the file itself.
func amigaROMImages(path string) (images [][]byte, plain bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return withHalf(data), true, nil
	}
	var members [][]byte
	total := 0
	for _, member := range archive.File {
		if member.FileInfo().IsDir() {
			continue
		}
		reader, err := member.Open()
		if err != nil {
			continue
		}
		content, err := io.ReadAll(io.LimitReader(reader, int64(amigaROMFileMax-total)))
		reader.Close()
		if err != nil {
			continue
		}
		total += len(content)
		members = append(members, content)
		images = append(images, withHalf(content)...)
	}
	if len(members) == 2 && len(members[0]) == len(members[1]) && len(members[0])%2 == 0 {
		images = append(images, joinROMChips(members[0], members[1]), joinROMChips(members[1], members[0]))
	}
	return images, false, nil
}

// withHalf is image, and its first half if the second is the same.
func withHalf(image []byte) [][]byte {
	half := len(image) / 2
	if half > 0 && bytes.Equal(image[:half], image[half:]) {
		return [][]byte{image, image[:half]}
	}
	return [][]byte{image}
}

// joinROMChips joins the dumps of two 16-bit chips, which hold the high and
// the low words of a 32-bit ROM with their bytes swapped.
func joinROMChips(high, low []byte) []byte {
	out := make([]byte, 0, 2*len(high))
	for i := 0; i < len(high); i += 2 {
		out = append(out, high[i+1], high[i], low[i+1], low[i])
	}
	return out
}
