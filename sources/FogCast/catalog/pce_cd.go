package catalog

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/fes-system/fes/sources/software/protocol"
)

const pceSectorBytes = 2352
const PceSystemCardBytes = 256 << 10

type pceCueTrack struct {
	file           int
	mode           uint32
	index0, index1 int64
	pregap         int64
	emphasis       bool
	indexes        []int64 // source sectors for INDEX 02 onwards
}

// PceCDImage owns the opened files for a direct media launch. Reader streams
// the admitted sections in the order required by the selected core.
type PceCDImage struct {
	io.Reader
	Size      int64
	Digest    string
	open      func() io.Reader // Another reader of the same stream.
	headBytes int64            // The track table and firmware that start the stream.
	files     []*os.File
	closeOnce sync.Once
	closeErr  error
}

// The HTTP request and the launch owner can both close the stream.
func (d *PceCDImage) Close() error {
	d.closeOnce.Do(func() {
		for _, f := range d.files {
			d.closeErr = errors.Join(d.closeErr, f.Close())
		}
	})
	return d.closeErr
}

func cueSector(value string) (int64, error) {
	fields := strings.Split(value, ":")
	if len(fields) != 3 {
		return 0, errors.New("expected MM:SS:FF")
	}
	var msf [3]int64
	for i, field := range fields {
		n, err := strconv.ParseUint(field, 10, 8)
		if len(field) != 2 || err != nil {
			return 0, errors.New("expected MM:SS:FF")
		}
		msf[i] = int64(n)
	}
	if msf[1] >= 60 || msf[2] >= 75 {
		return 0, errors.New("invalid seconds or frames")
	}
	return (msf[0]*60+msf[1])*75 + msf[2], nil
}

// rawCDKind is the stream one CD core takes: its signature, BIOS size and
// whether its data tracks may be Mode 2 (the PlayStation's).
type rawCDKind struct {
	magic     string
	biosBytes int64
	mode2     bool
	positions bool
}

var (
	pceRawCD  = rawCDKind{"FESPCD2\x00", PceSystemCardBytes, false, false}
	megaRawCD = rawCDKind{"FESMCD1\x00", 128 << 10, false, false}
	psxRawCD  = rawCDKind{"FESPSX1\x00", 512 << 10, true, false}
)

func parsePceCue(data []byte) ([]string, []pceCueTrack, error) {
	return parseRawCue(data, pceRawCD)
}

func parseRawCue(data []byte, kind rawCDKind) ([]string, []pceCueTrack, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	references, err := ParseReferencedMedia("disc.cue", bytes.NewReader(data))
	if err != nil {
		return nil, nil, err
	}
	var files []string
	var tracks []pceCueTrack
	s := bufio.NewScanner(bytes.NewReader(data))
	lineNumber := 0
	fail := func() ([]string, []pceCueTrack, error) {
		return nil, nil, fmt.Errorf("invalid PC Engine CD CUE at line %d", lineNumber)
	}
	for s.Scan() {
		lineNumber++
		line := strings.TrimSpace(s.Text())
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch strings.ToUpper(fields[0]) {
		case "FILE":
			name, valid := confinedMediaName(cueFileName(line))
			index := len(files)
			ext := strings.ToLower(path.Ext(name))
			rawTrack := ext == ".bin" || (kind.magic == pceRawCD.magic && ext == ".img")
			if index >= len(references) || !valid || references[index] != name ||
				!rawTrack || !strings.EqualFold(fields[len(fields)-1], "BINARY") ||
				(index > 0 && (len(tracks) == 0 || tracks[len(tracks)-1].file != index-1)) {
				return fail()
			}
			files = append(files, name)
		case "TRACK":
			if len(fields) != 3 || len(files) == 0 {
				return fail()
			}
			n, err := strconv.Atoi(fields[1])
			if err != nil || n != len(tracks)+1 || n > 99 {
				return fail()
			}
			track := pceCueTrack{file: len(files) - 1, index0: -1, index1: -1}
			switch strings.ToUpper(fields[2]) {
			case "AUDIO":
			case "MODE1/2352":
				track.mode = 1
			case "MODE2/2352":
				if !kind.mode2 {
					return nil, nil, fmt.Errorf("unsupported PC Engine CD track mode %q", fields[2])
				}
				track.mode = 1
			default:
				return nil, nil, fmt.Errorf("unsupported PC Engine CD track mode %q", fields[2])
			}
			tracks = append(tracks, track)
		case "FLAGS":
			if !kind.positions || len(fields) != 2 || !strings.EqualFold(fields[1], "PRE") ||
				len(tracks) == 0 || tracks[len(tracks)-1].file != len(files)-1 {
				return fail()
			}
			track := &tracks[len(tracks)-1]
			if track.mode != 0 || track.emphasis || track.index0 >= 0 || track.index1 >= 0 {
				return fail()
			}
			track.emphasis = true
		case "INDEX", "PREGAP":
			if len(tracks) == 0 || tracks[len(tracks)-1].file != len(files)-1 {
				return fail()
			}
			track := &tracks[len(tracks)-1]
			if strings.EqualFold(fields[0], "PREGAP") {
				if len(fields) != 2 || track.pregap != 0 || track.index0 >= 0 || track.index1 >= 0 {
					return fail()
				}
				track.pregap, err = cueSector(fields[1])
			} else {
				if len(fields) != 3 {
					return fail()
				}
				switch fields[1] {
				case "00":
					if track.index0 >= 0 || track.index1 >= 0 || track.pregap != 0 {
						return fail()
					}
					track.index0, err = cueSector(fields[2])
				case "01":
					if track.index1 >= 0 {
						return fail()
					}
					track.index1, err = cueSector(fields[2])
				default:
					next := len(track.indexes) + 2
					if !kind.positions || next > 99 || track.index1 < 0 || fields[1] != fmt.Sprintf("%02d", next) {
						return fail()
					}
					at, parseErr := cueSector(fields[2])
					prev := track.index1
					if next > 2 {
						prev = track.indexes[next-3]
					}
					if parseErr != nil || at <= prev {
						return fail()
					}
					track.indexes = append(track.indexes, at)
				}
			}
			if err != nil {
				return fail()
			}
		case "REM", "TITLE", "PERFORMER", "CATALOG", "ISRC", "SONGWRITER":
			// Descriptive metadata does not change sector addressing.
		default:
			return fail()
		}
	}
	if s.Err() != nil || len(tracks) == 0 || tracks[len(tracks)-1].file != len(files)-1 {
		return fail()
	}
	return files, tracks, nil
}

type pceSilence struct{}

func (pceSilence) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// IsPceCDImage identifies the raw disc formats shared by the DE10 PC Engine,
// Sega CD and PlayStation launch paths. DE25 PC Engine uses a data ISO.
func IsPceCDImage(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".cue", ".chd":
		return true
	default:
		return false
	}
}

func OpenPceCD(ctx context.Context, libraryRoot, discPath, systemCard string) (*PceCDImage, error) {
	return openRawCD(ctx, libraryRoot, discPath, systemCard, pceRawCD)
}

// OpenPceCDPositions preserves the additional Q transitions understood by
// the DE25 PCD bridge. CHD and ordinary track tables keep their original layout.
func OpenPceCDPositions(ctx context.Context, libraryRoot, discPath, systemCard string) (*PceCDImage, error) {
	kind := pceRawCD
	kind.positions = strings.EqualFold(path.Ext(discPath), ".cue")
	return openRawCD(ctx, libraryRoot, discPath, systemCard, kind)
}

// OpenPceISO opens one read-only data track. The shell binds the ISO alone
// to the game, so the caller reserves space for the System Card separately.
func OpenPceISO(ctx context.Context, libraryRoot, discPath string, limit int64) (_ *PceCDImage, resultErr error) {
	root, err := os.OpenRoot(libraryRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := openPceRegular(root, discPath)
	if err != nil {
		return nil, err
	}
	image := &PceCDImage{files: []*os.File{f}}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, image.Close())
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	image.Size = info.Size()
	if image.Size == 0 || image.Size%2048 != 0 || image.Size > limit {
		return nil, errors.New("PC Engine ISO requires one nonempty track of 2048-byte sectors within the disc stream limit")
	}
	return hashDisc(ctx, image, func() io.Reader { return io.NewSectionReader(f, 0, image.Size) })
}

func OpenMegaCD(ctx context.Context, libraryRoot, discPath, bios string) (*PceCDImage, error) {
	return openRawCD(ctx, libraryRoot, discPath, bios, megaRawCD)
}

// OpenPsxCD builds the FESPSX1 stream the MiSTer shell's PSX core takes: the
// raw-CD track table, the user's 512 KiB BIOS, then the disc's sectors.
//
// It leaves Digest empty, as that takes reading the whole disc. The caller
// hashes the stream while it copies it to the kit, and finds that copy again
// by SourceKey.
func OpenPsxCD(libraryRoot, discPath, bios string) (*PceCDImage, error) {
	image, err := openRawCDStream(libraryRoot, discPath, bios, psxRawCD)
	if err != nil {
		return nil, err
	}
	image.headBytes = 16 + 99*12 + psxRawCD.biosBytes
	return image, nil
}

func openRawCD(ctx context.Context, libraryRoot, discPath, systemCard string, kind rawCDKind) (*PceCDImage, error) {
	image, err := openRawCDStream(libraryRoot, discPath, systemCard, kind)
	if err != nil {
		return nil, err
	}
	hashed, err := hashDisc(ctx, image, image.open)
	if err != nil {
		return nil, errors.Join(err, image.Close())
	}
	return hashed, nil
}

func openRawCDStream(libraryRoot, discPath, systemCard string, kind rawCDKind) (*PceCDImage, error) {
	if strings.EqualFold(path.Ext(discPath), ".chd") {
		return openPceCHD(libraryRoot, discPath, systemCard, kind)
	}
	return openPceCue(libraryRoot, discPath, systemCard, kind)
}

// discSourceHeadBytes covers a CHD's header with its own SHA-1 of the disc,
// and a cooked file's first sectors.
const discSourceHeadBytes = 64 << 10

// SourceKey identifies the stream without reading all of it: its track table
// and BIOS, and the name, size, change time and first bytes of each file it
// is made from. A disc whose files were replaced gets another key.
func (d *PceCDImage) SourceKey(ctx context.Context) (string, error) {
	hash := sha256.New()
	fmt.Fprintf(hash, "fes-disc-source-v1 %d\n", d.Size)
	if _, err := io.CopyN(hash, d.open(), min(d.Size, d.headBytes)); err != nil {
		return "", err
	}
	for _, f := range d.files {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		info, err := f.Stat()
		if err != nil {
			return "", err
		}
		fmt.Fprintf(hash, "\n%q %d %d\n", info.Name(), info.Size(), info.ModTime().UnixNano())
		if _, err := io.Copy(hash, io.NewSectionReader(f, 0, discSourceHeadBytes)); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func openPceCue(libraryRoot, cuePath, systemCard string, kind rawCDKind) (_ *PceCDImage, resultErr error) {
	root, err := os.OpenRoot(libraryRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.OpenRoot(path.Dir(cuePath))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	cue, err := openPceRegular(dir, path.Base(cuePath))
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(cue, maxMediaSetBytes+1))
	if err := errors.Join(readErr, cue.Close()); err != nil {
		return nil, err
	}
	names, tracks, err := parseRawCue(data, kind)
	if err != nil {
		return nil, err
	}
	bios, err := os.Open(systemCard)
	if err != nil {
		return nil, err
	}
	image := &PceCDImage{files: []*os.File{bios}}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, image.Close())
		}
	}()
	magic, biosBytes := kind.magic, kind.biosBytes
	info, err := bios.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != biosBytes {
		return nil, fmt.Errorf("CD launch requires a %d KiB BIOS", biosBytes>>10)
	}
	fileSectors := make([]int64, len(names))
	for i, name := range names {
		f, err := openPceRegular(dir, name)
		if err != nil {
			return nil, err
		}
		image.files = append(image.files, f)
		info, err := f.Stat()
		if err != nil || info.Size() == 0 || info.Size() > protocol.PceCDMaxBytes || info.Size()%pceSectorBytes != 0 {
			return nil, errors.New("track file size is not a supported number of raw CD sectors")
		}
		fileSectors[i] = info.Size() / pceSectorBytes
	}
	// The verified DE25 directory reserves words 100..127 for index
	// transitions. Gap starts are implicit in the stock track table.
	var positions []byte
	transitions := 0
	header := make([]byte, 16+len(tracks)*12)
	copy(header, magic)
	binary.LittleEndian.PutUint32(header[8:12], uint32(len(tracks)))
	var sectors int64
	var dataTrack bool
	firstSector := func(i int) int64 {
		t := tracks[i]
		if t.index0 >= 0 {
			return t.index0
		}
		if i == 0 || tracks[i-1].file != t.file {
			return 0
		}
		return t.index1
	}
	// Readers for hash and transfer refer to the same open files. The kit
	// verifies the digest again before releasing the stock System Card.
	type section struct {
		file         *os.File
		offset, size int64
	}
	var spans []section
	for i, track := range tracks {
		start := firstSector(i)
		end := fileSectors[track.file]
		if i+1 < len(tracks) && tracks[i+1].file == track.file {
			end = firstSector(i + 1)
		}
		if start < 0 || track.index1 < start || track.index1 >= end || end > fileSectors[track.file] {
			return nil, fmt.Errorf("invalid index bounds for CD track %d", i+1)
		}
		entry := header[16+i*12:]
		binary.LittleEndian.PutUint32(entry, uint32(sectors))
		binary.LittleEndian.PutUint32(entry[4:], uint32(sectors+track.pregap+track.index1-start))
		binary.LittleEndian.PutUint32(entry[8:], track.mode)
		if kind.positions {
			if track.pregap+track.index1 > start {
				transitions++
			}
			add := func(index int, fileSector int64) {
				flags := uint32((i+1)<<8 | index)
				if track.emphasis {
					flags |= 1 << 16
				}
				positions = binary.LittleEndian.AppendUint32(positions, flags)
				positions = binary.LittleEndian.AppendUint32(positions, uint32(sectors+track.pregap+fileSector-start))
				transitions++
			}
			if track.emphasis {
				add(1, track.index1)
			}
			for n, at := range track.indexes {
				if at >= end {
					return nil, fmt.Errorf("CD index outside track %d", i+1)
				}
				add(n+2, at)
			}
		}
		dataTrack = dataTrack || track.mode == 1
		if track.pregap != 0 {
			spans = append(spans, section{size: track.pregap * pceSectorBytes})
		}
		spans = append(spans, section{image.files[1+track.file], start * pceSectorBytes, (end - start) * pceSectorBytes})
		sectors += track.pregap + end - start
	}
	if len(positions) != 0 {
		if transitions > 28 {
			return nil, errors.New("too many PC Engine CD subchannel transitions")
		}
		// Older readers reject a track count larger than 99 before mounting.
		header[9] = byte(len(positions) / 8)
		header = append(header, positions...)
	}
	image.Size = int64(len(header)) + biosBytes + sectors*pceSectorBytes
	if !dataTrack || sectors+150 >= 100*60*75 || image.Size > protocol.PceCDMaxBytes {
		return nil, errors.New("PC Engine CD disc geometry is unsupported")
	}
	binary.LittleEndian.PutUint32(header[12:16], uint32(sectors))
	reader := func() io.Reader {
		sections := []io.Reader{bytes.NewReader(header), io.NewSectionReader(bios, 0, biosBytes)}
		for _, span := range spans {
			if span.file == nil {
				sections = append(sections, io.LimitReader(pceSilence{}, span.size))
			} else {
				sections = append(sections, io.NewSectionReader(span.file, span.offset, span.size))
			}
		}
		return io.MultiReader(sections...)
	}
	image.Reader, image.open = reader(), reader
	return image, nil
}

func hashDisc(ctx context.Context, image *PceCDImage, reader func() io.Reader) (*PceCDImage, error) {
	hash := sha256.New()
	r := reader()
	buf := make([]byte, 128<<10)
	var read int64
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := r.Read(buf)
		hash.Write(buf[:n])
		read += int64(n)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if read != image.Size {
		return nil, io.ErrUnexpectedEOF
	}
	image.Digest = hex.EncodeToString(hash.Sum(nil))
	image.Reader = reader()
	return image, nil
}

func openPceRegular(root *os.Root, name string) (*os.File, error) {
	info, err := root.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("PC Engine CD source is not a regular file")
	}
	f, err := root.OpenFile(name, os.O_RDONLY|pceOpenNonblock, 0)
	if err != nil {
		return nil, err
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || !actual.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("PC Engine CD source changed while opening")
	}
	return f, nil
}
