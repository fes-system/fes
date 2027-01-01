package fogcast

import (
	"crypto/md5" // The public System Card lists name images by MD5.
	"encoding/hex"
	"hash/crc32"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/dreamcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

// A collection's BIOS folder holds a console's BIOS of every region and
// version, all of one size. A PlayStation or Mega CD BIOS starts only its own
// region's discs, and most PC Engine CD games need version 3 of the System
// Card, so the host looks inside the files.

// biosImage is what a BIOS file's contents say about it.
type biosImage struct {
	known   bool
	region  string // "usa", "europe" or "japan"
	version int    // a System Card's
}

var systemCardVersions = map[string]int{
	"2b7ccb3d86baa18f6402c176f3065082": 1,
	"3cdd6614a918616bfc41c862e889dd79": 2,
	"94279f315e8b52904f65ab3108542afe": 2, // American
	"38179df8f4ac870017db21ebcbf53114": 3,
	"0754f903b52e3b3342202bdafb13efa5": 3, // American
}

// readBIOSImage recognises system's BIOS in r.
func readBIOSImage(system protocol.System, r io.ReaderAt) biosImage {
	text := func(at int64, size int) string {
		buf := make([]byte, size)
		n, _ := r.ReadAt(buf, at)
		return string(buf[:n])
	}
	switch system {
	case protocol.PsxPlatform:
		if !strings.HasPrefix(text(0x108, 32), "Sony Computer Entertainment Inc.") {
			return biosImage{}
		}
		// "System ROM Version 2.2 12/04/95 A": America, Europe or Japan. The
		// first two versions, both Japanese, have no letter.
		version, _, _ := strings.Cut(text(0x7ff32, 48), "\x00")
		switch {
		case strings.HasSuffix(version, " A"):
			return biosImage{known: true, region: "usa"}
		case strings.HasSuffix(version, " E"):
			return biosImage{known: true, region: "europe"}
		}
		return biosImage{known: true, region: "japan"}
	case protocol.MegaCDPlatform:
		header := text(0x100, 0x100)
		if len(header) < 0x100 || !strings.HasPrefix(header, "SEGA") || !strings.Contains(header, "BOOT ROM") {
			return biosImage{}
		}
		switch header[0xf0] {
		case 'U':
			return biosImage{known: true, region: "usa"}
		case 'E':
			return biosImage{known: true, region: "europe"}
		case 'J':
			return biosImage{known: true, region: "japan"}
		}
	case protocol.PceCDPlatform:
		sum := md5.New()
		if _, err := io.Copy(sum, io.NewSectionReader(r, 0, catalog.PceSystemCardBytes)); err != nil {
			return biosImage{}
		}
		version, ok := systemCardVersions[hex.EncodeToString(sum.Sum(nil))]
		return biosImage{known: ok, version: version}
	}
	return biosImage{}
}

// dreamcastBIOSImage recognises a Dreamcast BIOS or flash, also in a ZIP. A
// BIOS that starts Japanese discs only is "japan", and the American one the
// core is tested with "usa".
func dreamcastBIOSImage(name string) biosImage {
	if data, err := catalog.ReadDreamcastFirmware(name, dreamcast.BIOSSize); err == nil {
		version := dreamcast.BIOSVersion(data[dreamcast.BIOSTitleOffset:][:dreamcast.BIOSTitleSize])
		image := biosImage{known: version != ""}
		if dreamcast.JapanOnly(version) {
			image.region = "japan"
		} else if crc32.ChecksumIEEE(data) == 0x89f2b1a1 {
			image.region = "usa"
		}
		return image
	}
	data, err := catalog.ReadDreamcastFirmware(name, dreamcast.FlashSize)
	return biosImage{known: err == nil && dreamcast.IsFlash(data)}
}

type biosImageKey struct {
	system protocol.System
	path   string
}

type biosImageRead struct {
	size     int64
	modified time.Time
	image    biosImage
}

// biosImages keeps what files hold, as they may be on a slow share.
var biosImages sync.Map // biosImageKey to biosImageRead

func biosImageOf(system protocol.System, name string) biosImage {
	info, ok := statBIOSFile(name)
	if !ok {
		return biosImage{}
	}
	key := biosImageKey{system, info.path}
	if kept, ok := biosImages.Load(key); ok {
		if read := kept.(biosImageRead); read.size == info.size && read.modified.Equal(info.modified) {
			return read.image
		}
	}
	var image biosImage
	if system == protocol.DreamcastPlatform {
		image = dreamcastBIOSImage(info.path)
	} else {
		file, err := os.Open(info.path)
		if err != nil {
			return biosImage{}
		}
		defer file.Close()
		image = readBIOSImage(system, file)
	}
	biosImages.Store(key, biosImageRead{info.size, info.modified, image})
	return image
}

// SystemBIOSFiles are the files that fit want, a part of system's BIOS:
// those in its BIOS folders, in their order, then those directly in a shared
// BIOS folder that are recognised as its BIOS.
func (s *Service) SystemBIOSFiles(system protocol.System, want protocol.SystemBIOSPart) []string {
	return s.biosLookup().files(system, want)
}

func (l biosLookup) files(system protocol.System, want protocol.SystemBIOSPart) []string {
	var out []string
	for _, dir := range l.folders(system) {
		if len(want.Names) == 0 {
			out = append(out, systemSizedBIOSFiles(system, dir, want.Sizes)...)
		} else if file := FindSystemBIOSPart(dir, want); file != "" {
			out = append(out, file)
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, dir := range l.shared() {
		if len(want.Names) > 0 {
			if file := FindSystemBIOSPart(dir, want); file != "" {
				out = append(out, file)
			}
			continue
		}
		for _, file := range systemSizedBIOSFiles(system, dir, want.Sizes) {
			if biosImageOf(system, file).known {
				out = append(out, file)
			}
		}
	}
	return out
}

// chooseSystemBIOS picks from files, which are in the order to prefer, the
// one for region ("" when it is not known): the first of that region or, from
// a games folder's own BIOS folder, the first the host does not recognise,
// as the player put it there for this system; else any it does not
// recognise, which may start every region; else the first. Of System Cards
// it picks the newest.
func chooseSystemBIOS(system protocol.System, files []string, region string) string {
	if len(files) == 0 {
		return ""
	}
	if len(files) == 1 {
		return files[0]
	}
	images := make([]biosImage, len(files))
	for i, file := range files {
		images[i] = biosImageOf(system, file)
	}
	own := func(i int) bool {
		return !images[i].known && filepath.Base(filepath.Dir(files[i])) == catalog.BIOSFolder
	}
	unknown := func(i int) bool { return !images[i].known }
	var tries []func(int) bool
	switch system {
	case protocol.PsxPlatform, protocol.MegaCDPlatform:
		if region == "" {
			region = "usa"
		}
		tries = append(tries, func(i int) bool { return images[i].region == region || own(i) }, unknown)
	case protocol.DreamcastPlatform:
		// All but the Japan-only BIOS start a disc of any region, as the host
		// gives the flash the disc's (catalog.OpenDreamcast).
		tries = append(tries, func(i int) bool { return images[i].region == "usa" || own(i) }, func(i int) bool { return images[i].region != "japan" })
	case protocol.PceCDPlatform:
		tries = append(tries, func(i int) bool { return images[i].version == 3 || own(i) }, unknown, func(i int) bool { return images[i].version == 2 })
	}
	for _, fits := range tries {
		for i, file := range files {
			if fits(i) {
				return file
			}
		}
	}
	return files[0]
}

// discBIOSFile is configured, else the BIOS for a disc's region. The disc
// says its region itself; where it doesn't, its name may.
func (s *Service) discBIOSFile(system protocol.System, configured, root, disc string) string {
	if configured != "" {
		return configured
	}
	spec, _ := protocol.SystemBIOSFor(system)
	if len(spec.Parts) == 0 {
		return ""
	}
	files := s.SystemBIOSFiles(system, spec.Parts[0])
	if len(files) < 2 {
		return chooseSystemBIOS(system, files, "")
	}
	region := catalog.DiscRegion(root, disc, files[0], system)
	if region == "" {
		name := path.Base(disc)
		region = catalog.ConsoleRegion(catalog.ParseDump(strings.TrimSuffix(name, path.Ext(name))).Region)
	}
	return chooseSystemBIOS(system, files, region)
}
