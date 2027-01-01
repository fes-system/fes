// Package whdload turns a WHDLoad package, an Amiga game made to start from a
// hard disk, into a hard disk image that boots straight into it.
//
// A package holds the game's files, its "slave" (the program that adapts it)
// and an icon with the options WHDLoad takes. The image adds WHDLoad itself
// and the Kickstarts that some slaves run on. Those are the person's own
// files; none of them comes with FES. Kickstart 2.0 and newer have in ROM all
// else that is needed, so there is no Workbench on the image.
package whdload

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	// saveSpace is left free on the image for saved games and high scores.
	saveSpace = 4 << 20
	// nestedMax bounds an archive packed in a zip, which is held in memory.
	nestedMax = 64 << 20
	// fileMax bounds one file of a game, which is unpacked in memory, and
	// gameMax all of them. An Amiga that plays from its RAM has no use for more.
	fileMax = 64 << 20
	gameMax = 512 << 20
	// slaveMax is far above any slave, a program of some KiB.
	slaveMax = 1 << 20
	// iconMax is far above any icon.
	iconMax = 1 << 20
	// lineMax is the longest command line of a Kickstart 2.0 shell.
	lineMax = 255
)

var (
	// ErrNotPackage reports a file that holds no WHDLoad game.
	ErrNotPackage = errors.New("there is no WHDLoad game in the file")
	errEncrypted  = errors.New("the zip is encrypted")
)

// SystemFile is a file for the image that is not the game's: "C/WHDLoad",
// GuardRAM, or a Kickstart or its relocation table in "Devs/Kickstarts".
type SystemFile struct {
	Path string
	Data []byte
}

// Game is a WHDLoad game ready to be put on an image.
type Game struct {
	slave   string
	options []string
	files   []diskFile
}

// Open finds the game in a package of size bytes: an LhA archive, a zip of
// the game's files, or a zip that holds one LhA archive.
func Open(source io.ReaderAt, size int64) (*Game, error) {
	files, err := archiveFiles(source, size, true)
	if err != nil {
		return nil, err
	}
	return findGame(files)
}

func archiveFiles(source io.ReaderAt, size int64, nested bool) ([]diskFile, error) {
	start := make([]byte, 21)
	if n, _ := source.ReadAt(start, 0); n == len(start) && isLHA(start) {
		members, err := lhaMembers(source, size)
		if err != nil {
			return nil, err
		}
		files := make([]diskFile, len(members))
		for i, m := range members {
			files[i] = diskFile{path: m.name, size: m.size, read: m.unpack}
		}
		return files, nil
	}
	reader, err := zip.NewReader(source, size)
	if err != nil {
		return nil, ErrNotPackage
	}
	var files, archives []diskFile
	for _, member := range reader.File {
		if member.Flags&1 != 0 {
			return nil, errEncrypted
		}
		if strings.HasSuffix(member.Name, "/") || member.UncompressedSize64 > maxCylinders*cylinderBlocks*blockSize {
			continue
		}
		file := diskFile{
			path: cleanPath(latin1(member.Name)), size: int64(member.UncompressedSize64),
			read: func() ([]byte, error) { return readMember(member) },
		}
		files = append(files, file)
		if IsArchive(file.path) {
			archives = append(archives, file)
		}
	}
	if !nested || len(archives) != 1 || slices.ContainsFunc(files, func(f diskFile) bool { return isSlave(f.path) }) {
		return files, nil
	}
	if archives[0].size > nestedMax {
		return nil, errTooLarge
	}
	data, err := archives[0].read()
	if err != nil {
		return nil, err
	}
	return archiveFiles(bytes.NewReader(data), int64(len(data)), false)
}

func readMember(member *zip.File) ([]byte, error) {
	reader, err := member.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(io.LimitReader(reader, int64(member.UncompressedSize64)+1))
}

// IsArchive reports whether name is that of an LhA archive.
func IsArchive(name string) bool {
	return slices.Contains(ArchiveExtensions, strings.ToLower(strings.TrimPrefix(path.Ext(name), ".")))
}

// ArchiveExtensions are the file types of an LHA archive.
var ArchiveExtensions = []string{"lha", "lzh"}

func isSlave(name string) bool { return strings.EqualFold(path.Ext(name), ".slave") }

func cleanPath(name string) string {
	return strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(name, "\\", "/")), "/")
}

// latin1 is a zip's name in the Amiga's characters: a name that is not UTF-8
// is taken to be in them already.
func latin1(name string) string {
	if !utf8.ValidString(name) {
		return name
	}
	var out []byte
	for _, r := range name {
		if r > 0xff {
			r = '_'
		}
		out = append(out, byte(r))
	}
	return string(out)
}

// findGame picks the slave to start. The game's own icon names it, together
// with its options. Without one the only slave is started plainly.
func findGame(files []diskFile) (*Game, error) {
	var slaves []string
	for _, f := range files {
		if isSlave(f.path) {
			slaves = append(slaves, f.path)
		}
	}
	if len(slaves) == 0 {
		return nil, ErrNotPackage
	}
	slices.SortFunc(slaves, func(a, b string) int {
		if d := strings.Count(a, "/") - strings.Count(b, "/"); d != 0 {
			return d
		}
		return strings.Compare(upperName(a), upperName(b))
	})
	folder := path.Dir(slaves[0])
	game := &Game{slave: path.Base(slaves[0])}
	best := -1
	for _, f := range files {
		if path.Dir(f.path) != folder || !strings.EqualFold(path.Ext(f.path), ".info") || f.size > iconMax {
			continue
		}
		icon, err := f.read()
		if err != nil {
			return nil, err
		}
		slave, options := slaveOptions(iconToolTypes(icon))
		at := slices.IndexFunc(slaves, func(s string) bool {
			return path.Dir(s) == folder && upperName(path.Base(s)) == upperName(slave)
		})
		if slave == "" || at < 0 || (best >= 0 && at >= best) {
			continue
		}
		best = at
		game.slave, game.options = path.Base(slaves[at]), options
	}
	var total int64
	for _, f := range files {
		inside := f.path
		if folder != "." {
			var ok bool
			if inside, ok = strings.CutPrefix(f.path, folder+"/"); !ok {
				continue
			}
		}
		// Sizes are the archive's own claims, so they are checked before
		// anything is unpacked.
		if total += f.size; f.size > fileMax || total > gameMax || (inside == game.slave && f.size > slaveMax) {
			return nil, errTooLarge
		}
		f.path = "Game/" + inside
		game.files = append(game.files, f)
	}
	return game, nil
}

// slaveOptions splits an icon's tool types into the slave and the options
// that WHDLoad takes on its command line as well.
func slaveOptions(toolTypes []string) (slave string, options []string) {
	for _, line := range toolTypes {
		key, value, valued := strings.Cut(strings.TrimSpace(line), "=")
		key, value = strings.ToUpper(strings.TrimSpace(key)), strings.TrimSpace(value)
		switch {
		case key == "SLAVE":
			slave = strings.Trim(value, `"`)
		case !valued && slices.Contains(switches, key):
			options = append(options, key)
		case valued && value != "" && (slices.Contains(values, key) || (len(key) == 7 && key[:6] == "CUSTOM" && key[6] >= '1' && key[6] <= '5')):
			value = strings.NewReplacer("*", "**", `"`, `*"`).Replace(strings.Trim(value, `"`))
			options = append(options, key+`="`+value+`"`)
		}
	}
	return slave, options
}

// The options a package may set. Those left out are about the machine, the
// save folder or debugging, and are not the game's to choose here.
var (
	switches = []string{
		"PRELOAD", "PAL", "NTSC", "NOAUTOVEC", "NOCACHE", "NOVBRMOVE", "NOFILTER", "NOMMU",
		"NOFLUSHMEM", "NOTRAPHANDLER", "EXPCHIP", "CACHE", "NOMEMREVERSE", "WRITEDELAY",
	}
	values = []string{"CUSTOM", "DATA", "EXECUTESTARTUP", "EXECUTECLEANUP"}
)

func (g *Game) startup(guard bool) string {
	command := `C:WHDLoad "` + strings.ReplaceAll(g.slave, "*", "**") + `"`
	// Files are written as the game writes them: the machine may be stopped
	// at any time, not only after leaving the game.
	for _, option := range append([]string{"NOWRITECACHE", "SPLASHDELAY=0"}, g.options...) {
		if len(command)+1+len(option) <= lineMax {
			command += " " + option
		}
	}
	// WHDLoad goes through all the files first, with nothing on the screen.
	wait := ""
	if largestFolder(g.files) > largeFolder {
		wait = "Echo \"Loading. This game has many files and takes some minutes.\"\n"
	}
	before := ""
	if guard {
		before = "C:GuardRAM\n"
	}
	return "FailAt 21\nStack 16384\nCD SYS:Game\n" + before + wait + command + "\n"
}

// Image is the hard disk image of a game.
type Image struct{ disk *diskImage }

// Image lays out the game with the system's files.
func (g *Game) Image(system []SystemFile) (*Image, error) {
	guard := slices.ContainsFunc(system, func(s SystemFile) bool { return s.Path == GuardRAM.Path })
	files := []diskFile{textFile("S/Startup-Sequence", g.startup(guard))}
	for _, s := range system {
		files = append(files, diskFile{path: s.Path, size: int64(len(s.Data)), read: func() ([]byte, error) { return s.Data, nil }})
	}
	disk, err := newDiskImage(append(files, g.files...), saveSpace)
	if err != nil {
		return nil, err
	}
	return &Image{disk}, nil
}

func textFile(name, text string) diskFile {
	return diskFile{path: name, size: int64(len(text)), read: func() ([]byte, error) { return []byte(text), nil }}
}

// Size is the length of the image in bytes.
func (i *Image) Size() int64 { return i.disk.size() }

// Write writes the image to w, which must read as zeros where nothing is
// written. The same game and files always give the same image.
func (i *Image) Write(w io.WriterAt) error { return i.disk.write(w) }

// iconToolTypes returns the tool types in a Workbench icon, or nil.
func iconToolTypes(icon []byte) []string {
	const header = 78
	if len(icon) < header || binary.BigEndian.Uint16(icon) != 0xe310 {
		return nil
	}
	set := func(at int) bool { return binary.BigEndian.Uint32(icon[at:]) != 0 }
	at := header
	if set(66) { // drawer data
		at += 56
	}
	for _, image := range []int{22, 26} {
		if !set(image) {
			continue
		}
		if at+20 > len(icon) {
			return nil
		}
		width := int(binary.BigEndian.Uint16(icon[at+4:]))
		height := int(binary.BigEndian.Uint16(icon[at+6:]))
		depth := int(binary.BigEndian.Uint16(icon[at+8:]))
		hasData := set(at + 10)
		at += 20
		if hasData {
			at += (width + 15) / 16 * 2 * height * depth
		}
	}
	text := func() (string, bool) {
		if at < 0 || at+4 > len(icon) {
			return "", false
		}
		size := int(binary.BigEndian.Uint32(icon[at:]))
		at += 4
		if size > len(icon)-at {
			return "", false
		}
		s, _, _ := bytes.Cut(icon[at:at+size], []byte{0})
		at += size
		return string(s), true
	}
	if set(50) { // default tool
		if _, ok := text(); !ok {
			return nil
		}
	}
	if !set(54) || at+4 > len(icon) {
		return nil
	}
	count := int(binary.BigEndian.Uint32(icon[at:]))/4 - 1
	at += 4
	var out []string
	for range count {
		line, ok := text()
		if !ok {
			break
		}
		out = append(out, line)
	}
	return out
}
