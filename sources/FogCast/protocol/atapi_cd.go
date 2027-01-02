package protocol

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol/internal/generated"
)

// fes.media.atapi-cd 1.0: secondary-IDE ATAPI CD-ROM (unit 3) serviced over
// HPS DDR [0x02000000, 0x02500000) while execution runs. Read-only, no save
// record.
const (
	// CDRole is the library media role of an ISO or canonical FESCD01 CUE/BIN disc image.
	CDRole             = "cd"
	AtapiCdUnit        = uint8(generated.FesComputerAtapiCdUnit)
	AtapiCdMinBytes    = int64(generated.FesComputerAtapiCdMinBytes)
	AtapiCdMaxBytes    = int64(generated.FesComputerAtapiCdMaxBytes)
	AtapiCdSectorBytes = uint32(generated.FesComputerAtapiCdSectorBytes)
	// FESCD01 container header constants matching runtime OpenFesCd.
	FesCdMagic       = "FESCD01\x00"
	FesCdVersion     = 1
	FesCdHeaderBytes = 4096
	FesCdTrackBytes  = 40
	FesCdMaxSectors  = 450000
	maxCueSheetBytes = 1 << 20
	// CDImageHeader carries the optional staged CD digest on launch as "3:<sha256>".
	CDImageHeader          = "X-FogCast-CD-Image"
	StagedCdCorruptMessage = "the staged CD image was corrupt and has been removed; launch again to stage it again"
	CDTrayLockedMessage    = "the ATAPI CD tray is locked by the guest OS"
)

func AtapiCdInterface() RuntimeContract {
	return RuntimeContract{
		ID:    generated.FesComputerInterfaceMediaAtapiCdID,
		Major: generated.FesComputerInterfaceMediaAtapiCdMajor,
		Minor: generated.FesComputerInterfaceMediaAtapiCdMinor,
	}
}

// DeclaresAtapiCd reports a fes.computer 1.1 descriptor with fes.media.atapi-cd 1.0.
func DeclaresAtapiCd(descriptor corepackage.Descriptor) bool {
	return descriptor.ABI.ID == ComputerABIID && descriptor.ABI.Major == 1 && descriptor.ABI.Minor == 1 &&
		declaresRequired(descriptor, AtapiCdInterface())
}

// StartsFromCD reports a console whose games are CDs: a CD drive, and no
// hard disk that it would start from instead.
func StartsFromCD(descriptor corepackage.Descriptor) bool {
	return DeclaresAtapiCd(descriptor) && !DeclaresAtaDisk(descriptor)
}

// SaveMemoryInterfaceID is a core's save memory, kept per game and disc
// (sources/mister-packages/docs/computer-io.md). A manifest declares it; it has no capability bit.
const SaveMemoryInterfaceID = "fes.fabric.de25-save-memory"

// DeclaresSaveMemory reports a CD core whose save memory outlives its launch.
func DeclaresSaveMemory(descriptor corepackage.Descriptor) bool {
	return DeclaresAtapiCd(descriptor) &&
		declaresRequired(descriptor, RuntimeContract{ID: SaveMemoryInterfaceID, Major: 1})
}

// AdmitAtapiCdSize reports a byte size within the ATAPI CD bounds (2048 B to 900 MiB).
func AdmitAtapiCdSize(size int64) bool {
	return size >= AtapiCdMinBytes && size <= AtapiCdMaxBytes
}

// AdmitAtapiCdName accepts .iso and .cue image basenames.
func AdmitAtapiCdName(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".iso" || ext == ".cue"
}

// StagedCD names an immutable CD-ROM image staged on the kit by digest.
type StagedCD struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

func (c StagedCD) Valid() bool {
	return ValidateDigest(c.SHA256) == nil && (c.Size == 0 || AdmitAtapiCdSize(c.Size))
}

func (c StagedCD) header() string {
	return strconv.Itoa(int(AtapiCdUnit)) + ":" + c.SHA256
}

func parseCDHeader(value string) (StagedCD, bool) {
	unitPart, rest, ok := strings.Cut(value, ":")
	if !ok || unitPart != strconv.Itoa(int(AtapiCdUnit)) || ValidateDigest(rest) != nil {
		return StagedCD{}, false
	}
	return StagedCD{SHA256: rest}, true
}

func CdImageRequestError() *APIError {
	return &APIError{
		Code:    CodeBadRequest,
		Phase:   "request",
		Message: fmt.Sprintf("CD media requires an .iso or .cue/.bin image from %d bytes to %d MiB", AtapiCdMinBytes, AtapiCdMaxBytes>>20),
	}
}

// CueTrack describes one parsed track in a canonical cue sheet table.
type CueTrack struct {
	Number     uint8
	Type       string // MODE1/2048, MODE1/2352, MODE2/2352, CDI/2352, AUDIO
	StartLBA   uint32
	EndLBA     uint32
	PregapLBA  uint32
	File       string
	FileOffset int64
	SectorSize int64
	IsAudio    bool
	Control    uint8 // Red Book Q-subchannel control flags (PRE=0x01, DCP=0x02, 4CH=0x08)
}

// CueSheetError reports a CUE parse failure with its 1-based line number.
type CueSheetError struct {
	Line    int
	Message string
}

func (e *CueSheetError) Error() string {
	return fmt.Sprintf("cue line %d: %s", e.Line, e.Message)
}

func parseCueMSF(s string) (uint32, bool) {
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return 0, false
	}
	m, err1 := strconv.Atoi(parts[0])
	sec, err2 := strconv.Atoi(parts[1])
	f, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || m < 0 || sec < 0 || sec >= 60 || f < 0 || f >= 75 {
		return 0, false
	}
	return uint32((m*60+sec)*75 + f), true
}

func cueSectorSize(trackType string) (int64, bool, bool) {
	switch strings.ToUpper(trackType) {
	case "MODE1/2048":
		return 2048, false, true
	// CDI/2352 is a CD-i disc's track: raw Mode 2 sectors, as MODE2/2352.
	case "MODE1/2352", "MODE2/2352", "CDI/2352":
		return 2352, false, true
	case "AUDIO":
		return 2352, true, true
	default:
		return 0, false, false
	}
}

// ParseCueSheet parses a .cue sheet into a canonical track table using fileSize
// to resolve and validate referenced files. For a WAVE file, fileSize gives the size
// of its samples, and offsets in the track table count from the first sample.
func ParseCueSheet(cueText string, fileSize func(name string, wave bool) (int64, error)) ([]CueTrack, error) {
	lines := strings.Split(strings.ReplaceAll(cueText, "\r\n", "\n"), "\n")
	type parsedTrack struct {
		number     uint8
		trackType  string
		sectorSize int64
		isAudio    bool
		control    uint8
		file       string
		fileSize   int64
		pregapLBA  uint32
		hasIndex00 bool
		index00    uint32
		hasIndex01 bool
		index01    uint32
		line       int
	}
	var currentFile string
	var currentFileSize int64
	var currentWave bool
	var rawTracks []parsedTrack
	curIdx := -1

	for i, raw := range lines {
		lineNo := i + 1
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, ";") {
			continue
		}
		fields := splitCueFields(trimmed)
		if len(fields) == 0 {
			continue
		}
		kw := strings.ToUpper(fields[0])
		switch kw {
		case "REM", "CATALOG", "CDTEXTFILE", "ISRC", "PERFORMER", "SONGWRITER", "TITLE":
			continue // names and numbers, which don't change what is where on the disc
		case "POSTGAP":
			return nil, &CueSheetError{Line: lineNo, Message: fmt.Sprintf("unsupported directive %q", kw)}
		case "FLAGS":
			if curIdx < 0 || len(fields) < 2 {
				return nil, &CueSheetError{Line: lineNo, Message: "FLAGS requires a preceding TRACK and at least one flag"}
			}
			for _, f := range fields[1:] {
				switch strings.ToUpper(f) {
				case "PRE":
					rawTracks[curIdx].control |= 0x01
				case "DCP":
					rawTracks[curIdx].control |= 0x02
				case "4CH":
					rawTracks[curIdx].control |= 0x08
				default:
					return nil, &CueSheetError{Line: lineNo, Message: fmt.Sprintf("unsupported track flag %q", f)}
				}
			}
		case "FILE":
			var format string
			if len(fields) >= 3 {
				format = strings.ToUpper(fields[len(fields)-1])
			}
			// The standard name is WAVE. Some tools write WAV.
			wave := format == "WAVE" || format == "WAV"
			if !wave && format != "BINARY" {
				return nil, &CueSheetError{Line: lineNo, Message: "FILE requires a filename and BINARY or WAVE format"}
			}
			name := fields[1]
			if name == "" {
				return nil, &CueSheetError{Line: lineNo, Message: "empty FILE name"}
			}
			if fileSize == nil {
				return nil, &CueSheetError{Line: lineNo, Message: fmt.Sprintf("missing file size lookup for %q", name)}
			}
			sz, err := fileSize(name, wave)
			if errors.Is(err, errWaveFormat) {
				return nil, &CueSheetError{Line: lineNo, Message: fmt.Sprintf("%q: %v", name, err)}
			}
			if err != nil || sz <= 0 {
				return nil, &CueSheetError{Line: lineNo, Message: fmt.Sprintf("referenced file %q is missing or empty", name)}
			}
			currentFile = name
			currentFileSize = sz
			currentWave = wave
		case "TRACK":
			if currentFile == "" {
				return nil, &CueSheetError{Line: lineNo, Message: "TRACK appears before FILE"}
			}
			if len(fields) != 3 {
				return nil, &CueSheetError{Line: lineNo, Message: "TRACK requires number and type"}
			}
			num, err := strconv.Atoi(fields[1])
			if err != nil || num < 1 || num > 99 {
				return nil, &CueSheetError{Line: lineNo, Message: fmt.Sprintf("invalid track number %q", fields[1])}
			}
			ss, isAudio, ok := cueSectorSize(fields[2])
			if !ok {
				return nil, &CueSheetError{Line: lineNo, Message: fmt.Sprintf("unsupported track type %q", fields[2])}
			}
			if currentWave && !isAudio {
				return nil, &CueSheetError{Line: lineNo, Message: fmt.Sprintf("data track in WAVE file %q", currentFile)}
			}
			if isAudio && currentFileSize%2352 != 0 {
				return nil, &CueSheetError{Line: lineNo, Message: fmt.Sprintf("audio track file %q size %d is not a whole number of 2352-byte sectors", currentFile, currentFileSize)}
			}
			rawTracks = append(rawTracks, parsedTrack{
				number:     uint8(num),
				trackType:  strings.ToUpper(fields[2]),
				sectorSize: ss,
				isAudio:    isAudio,
				file:       currentFile,
				fileSize:   currentFileSize,
				line:       lineNo,
			})
			curIdx = len(rawTracks) - 1
		case "PREGAP":
			if curIdx < 0 || len(fields) != 2 {
				return nil, &CueSheetError{Line: lineNo, Message: "PREGAP requires a preceding TRACK and MM:SS:FF"}
			}
			lba, ok := parseCueMSF(fields[1])
			if !ok {
				return nil, &CueSheetError{Line: lineNo, Message: fmt.Sprintf("invalid PREGAP timestamp %q", fields[1])}
			}
			rawTracks[curIdx].pregapLBA += lba
		case "INDEX":
			if curIdx < 0 || len(fields) != 3 {
				return nil, &CueSheetError{Line: lineNo, Message: "INDEX requires a preceding TRACK, number, and MM:SS:FF"}
			}
			idxNum, err := strconv.Atoi(fields[1])
			if err != nil || idxNum < 0 || idxNum > 99 {
				return nil, &CueSheetError{Line: lineNo, Message: fmt.Sprintf("invalid INDEX number %q", fields[1])}
			}
			lba, ok := parseCueMSF(fields[2])
			if !ok {
				return nil, &CueSheetError{Line: lineNo, Message: fmt.Sprintf("invalid INDEX timestamp %q", fields[2])}
			}
			if idxNum == 0 {
				rawTracks[curIdx].hasIndex00 = true
				rawTracks[curIdx].index00 = lba
			} else if idxNum == 1 {
				rawTracks[curIdx].hasIndex01 = true
				rawTracks[curIdx].index01 = lba
			}
		default:
			return nil, &CueSheetError{Line: lineNo, Message: fmt.Sprintf("unknown CUE directive %q", kw)}
		}
	}
	if len(rawTracks) == 0 {
		return nil, &CueSheetError{Line: len(lines), Message: "cue sheet defines no tracks"}
	}
	out := make([]CueTrack, 0, len(rawTracks))
	var discLBA uint32
	for i, tr := range rawTracks {
		if !tr.hasIndex01 {
			return nil, &CueSheetError{Line: tr.line, Message: fmt.Sprintf("track %d missing INDEX 01", tr.number)}
		}
		if tr.fileSize%tr.sectorSize != 0 {
			return nil, &CueSheetError{Line: tr.line, Message: fmt.Sprintf("file %q size %d is not a multiple of %d-byte sectors", tr.file, tr.fileSize, tr.sectorSize)}
		}
		fileOffset := int64(tr.index01) * tr.sectorSize
		if fileOffset > tr.fileSize {
			return nil, &CueSheetError{Line: tr.line, Message: fmt.Sprintf("track %d INDEX 01 past end of file %q", tr.number, tr.file)}
		}
		pregap := discLBA
		startLBA := discLBA + tr.pregapLBA
		if tr.hasIndex00 && tr.index01 >= tr.index00 {
			startLBA += tr.index01 - tr.index00
		}
		var nextFileSectors int64
		if i+1 < len(rawTracks) && rawTracks[i+1].file == tr.file {
			nextStart := rawTracks[i+1].index01
			if rawTracks[i+1].hasIndex00 {
				nextStart = rawTracks[i+1].index00
			}
			nextFileSectors = int64(nextStart) - int64(tr.index01)
			if nextFileSectors < 0 {
				return nil, &CueSheetError{Line: rawTracks[i+1].line, Message: fmt.Sprintf("track %d goes backwards inside %q", rawTracks[i+1].number, tr.file)}
			}
		} else {
			nextFileSectors = (tr.fileSize - fileOffset) / tr.sectorSize
		}
		if uint64(nextFileSectors) > uint64(FesCdMaxSectors)-uint64(startLBA) {
			return nil, &CueSheetError{Line: tr.line, Message: fmt.Sprintf("track %d exceeds maximum CD sector count", tr.number)}
		}
		endLBA := startLBA + uint32(nextFileSectors)
		out = append(out, CueTrack{
			Number:     tr.number,
			Type:       tr.trackType,
			StartLBA:   startLBA,
			EndLBA:     endLBA,
			PregapLBA:  pregap,
			File:       tr.file,
			FileOffset: fileOffset,
			SectorSize: tr.sectorSize,
			IsAudio:    tr.isAudio,
			Control:    tr.control,
		})
		discLBA = endLBA
	}
	return out, nil
}

// CueBackingFile is one deduplicated backing file in a FESCD01 image. Size is what
// it takes there: Skip bytes at its start are left out, and zeros fill up the last
// sector of a WAVE file, whose samples need not end with one.
type CueBackingFile struct {
	Path   string
	Offset int64
	Size   int64
	Skip   int64
	Pad    int64
}

var errWaveFormat = errors.New("not a WAVE file of 44.1 kHz stereo with 16 bits")

// waveSubformatPCM is KSDATAFORMAT_SUBTYPE_PCM as it lies in a file.
const waveSubformatPCM = "\x01\x00\x00\x00\x00\x00\x10\x00\x80\x00\x00\xaa\x00\x38\x9b\x71"

// waveSamples finds the samples of a WAVE file that can be a CD's audio track.
func waveSamples(path string) (offset, size int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, 0, err
	}
	var head [12]byte
	if _, err := io.ReadFull(f, head[:]); err != nil || string(head[:4]) != "RIFF" || string(head[8:]) != "WAVE" {
		return 0, 0, errWaveFormat
	}
	formatOK := false
	for at := int64(len(head)); ; {
		var chunk [8]byte
		if _, err := f.ReadAt(chunk[:], at); err != nil {
			return 0, 0, errWaveFormat
		}
		at += int64(len(chunk))
		length := int64(binary.LittleEndian.Uint32(chunk[4:]))
		switch string(chunk[:4]) {
		case "fmt ":
			format := make([]byte, min(length, 40))
			if _, err := f.ReadAt(format, at); err != nil || len(format) < 16 {
				return 0, 0, errWaveFormat
			}
			// PCM, or the extensible form whose subformat says the same.
			tag := binary.LittleEndian.Uint16(format[0:])
			pcm := tag == 1 || tag == 0xfffe && len(format) == 40 && string(format[24:]) == waveSubformatPCM
			formatOK = pcm && binary.LittleEndian.Uint16(format[2:]) == 2 &&
				binary.LittleEndian.Uint32(format[4:]) == 44100 && binary.LittleEndian.Uint16(format[14:]) == 16
		case "data":
			// A program that wrote to a pipe leaves a length that is too large.
			length = min(length, st.Size()-at) &^ 3
			if !formatOK || length <= 0 {
				return 0, 0, errWaveFormat
			}
			return at, length, nil
		}
		at += length + length&1
	}
}

// CueDiscPlan describes a validated .cue sheet plus its backing files ready for FESCD01 streaming.
type CueDiscPlan struct {
	Header     [FesCdHeaderBytes]byte
	Files      []CueBackingFile
	Tracks     []CueTrack
	TotalBytes int64
}

func confinedCueReference(raw string) (string, bool) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	if cleaned == "" || strings.HasPrefix(cleaned, "/") {
		return "", false
	}
	if len(cleaned) >= 2 && cleaned[1] == ':' && ((cleaned[0] >= 'a' && cleaned[0] <= 'z') || (cleaned[0] >= 'A' && cleaned[0] <= 'Z')) {
		return "", false
	}
	parts := strings.Split(cleaned, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return "", false
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return "", false
	}
	return filepath.Join(out...), true
}

// PlanCueDisc parses and validates a .cue sheet and its companion .bin files on disk
// and prepares a canonical FESCD01 container header without loading the payloads into RAM.
func PlanCueDisc(cuePath string) (*CueDiscPlan, error) {
	info, err := os.Lstat(cuePath)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxCueSheetBytes {
		return nil, &APIError{Code: CodeBadRequest, Phase: "request", Message: "CUE sheet must be a regular non-empty file up to 1 MiB"}
	}
	raw, err := os.ReadFile(cuePath)
	if err != nil {
		return nil, &APIError{Code: CodeBadRequest, Phase: "request", Message: fmt.Sprintf("cannot read CUE sheet: %v", err)}
	}
	baseDir := filepath.Dir(cuePath)
	var files []CueBackingFile
	fileIndex := map[string]int{}
	var payloadBytes int64

	tracks, err := ParseCueSheet(string(raw), func(name string, wave bool) (int64, error) {
		rel, ok := confinedCueReference(name)
		if !ok {
			return 0, fmt.Errorf("disallowed relative path %q", name)
		}
		if idx, exists := fileIndex[rel]; exists {
			return files[idx].Size, nil
		}
		full := filepath.Join(baseDir, rel)
		st, statErr := os.Lstat(full)
		if statErr != nil || !st.Mode().IsRegular() || st.Size() <= 0 {
			return 0, errors.New("missing or non-regular file")
		}
		file := CueBackingFile{Path: full, Offset: FesCdHeaderBytes + payloadBytes, Size: st.Size()}
		if wave {
			skip, size, waveErr := waveSamples(full)
			if waveErr != nil {
				return 0, waveErr
			}
			file.Skip, file.Pad = skip, (2352-size%2352)%2352
			file.Size = size + file.Pad
		}
		if payloadBytes > AtapiCdMaxBytes-FesCdHeaderBytes-file.Size {
			return 0, fmt.Errorf("CUE disc exceeds %d MiB limit", AtapiCdMaxBytes>>20)
		}
		idx := len(files)
		files = append(files, file)
		fileIndex[rel] = idx
		payloadBytes += file.Size
		return file.Size, nil
	})
	if err != nil {
		return nil, &APIError{Code: CodeBadRequest, Phase: "request", Message: err.Error()}
	}
	if len(tracks) == 0 || payloadBytes <= 0 {
		return nil, &APIError{Code: CodeBadRequest, Phase: "request", Message: "CUE sheet contains no disc tracks"}
	}
	totalSectors := tracks[len(tracks)-1].EndLBA
	if totalSectors == 0 || totalSectors > FesCdMaxSectors {
		return nil, &APIError{Code: CodeBadRequest, Phase: "request", Message: "CUE disc sector count is outside the unit limits"}
	}
	for i := 1; i < len(tracks); i++ {
		if tracks[i].Number <= tracks[i-1].Number {
			return nil, &APIError{Code: CodeBadRequest, Phase: "request", Message: fmt.Sprintf("track %d is out of order", tracks[i].Number)}
		}
	}

	var plan CueDiscPlan
	plan.Files = files
	plan.Tracks = tracks
	plan.TotalBytes = FesCdHeaderBytes + payloadBytes
	copy(plan.Header[0:8], []byte(FesCdMagic))
	binary.LittleEndian.PutUint32(plan.Header[8:12], FesCdVersion)
	binary.LittleEndian.PutUint32(plan.Header[12:16], uint32(len(tracks)))
	binary.LittleEndian.PutUint32(plan.Header[16:20], totalSectors)
	binary.LittleEndian.PutUint32(plan.Header[20:24], FesCdHeaderBytes)
	binary.LittleEndian.PutUint64(plan.Header[24:32], uint64(payloadBytes))

	for i, tr := range tracks {
		rel, _ := confinedCueReference(tr.File)
		bf := files[fileIndex[rel]]
		e := plan.Header[32+i*FesCdTrackBytes:]
		e[0] = tr.Number
		if tr.IsAudio {
			e[1] = 0x10 | (tr.Control & 0x0b)
			e[2] = 0x01
		} else {
			e[1] = 0x14 | (tr.Control & 0x0b)
			e[2] = 0x00
		}
		var userOffset uint16
		switch strings.ToUpper(tr.Type) {
		case "MODE1/2352":
			userOffset = 16
		case "MODE2/2352", "CDI/2352":
			userOffset = 24
		}
		binary.LittleEndian.PutUint16(e[4:6], uint16(tr.SectorSize))
		binary.LittleEndian.PutUint16(e[6:8], userOffset)
		binary.LittleEndian.PutUint32(e[8:12], tr.PregapLBA)
		binary.LittleEndian.PutUint32(e[12:16], tr.StartLBA)
		binary.LittleEndian.PutUint32(e[16:20], tr.EndLBA)
		binary.LittleEndian.PutUint64(e[24:32], uint64(bf.Offset+tr.FileOffset))
	}
	if err := ValidateFesCdHeader(plan.Header[:], plan.TotalBytes); err != nil {
		return nil, &APIError{Code: CodeBadRequest, Phase: "request", Message: err.Error()}
	}
	return &plan, nil
}

// OpenCueDiscStream returns an io.ReadCloser streaming the 4 KiB FESCD01 header
// followed by each deduplicated backing file with O(1) memory overhead.
func OpenCueDiscStream(plan *CueDiscPlan) (io.ReadCloser, error) {
	if plan == nil {
		return nil, errors.New("nil cue disc plan")
	}
	readers := make([]io.Reader, 0, 1+len(plan.Files))
	closers := make([]io.Closer, 0, len(plan.Files))
	readers = append(readers, bytes.NewReader(plan.Header[:]))
	for _, bf := range plan.Files {
		f, err := os.Open(bf.Path)
		if err != nil {
			for _, c := range closers {
				_ = c.Close()
			}
			return nil, err
		}
		closers = append(closers, f)
		readers = append(readers, io.NewSectionReader(f, bf.Skip, bf.Size-bf.Pad), bytes.NewReader(make([]byte, bf.Pad)))
	}
	return &multiReadCloser{
		reader:  io.MultiReader(readers...),
		closers: closers,
	}, nil
}

// SourceKey identifies the disc without reading all of it: its track table, and
// the name, size, change time and first bytes of each file.
func (p *CueDiscPlan) SourceKey() (string, error) {
	hash := sha256.New()
	hash.Write(p.Header[:])
	for _, f := range p.Files {
		if err := addDiscSource(hash, f.Path); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// ISOSourceKey is the SourceKey of a disc that is one plain image.
func ISOSourceKey(path string) (string, error) {
	hash := sha256.New()
	if err := addDiscSource(hash, path); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// discSourceHeadBytes reaches past an ISO's volume descriptors, which hold its
// name and date.
const discSourceHeadBytes = 64 << 10

func addDiscSource(hash io.Writer, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	fmt.Fprintf(hash, "\n%q %d %d\n", info.Name(), info.Size(), info.ModTime().UnixNano())
	_, err = io.Copy(hash, io.LimitReader(file, discSourceHeadBytes))
	return err
}

type multiReadCloser struct {
	reader  io.Reader
	closers []io.Closer
}

func (m *multiReadCloser) Read(p []byte) (int, error) {
	return m.reader.Read(p)
}

func (m *multiReadCloser) Close() error {
	var first error
	for _, c := range m.closers {
		if err := c.Close(); err != nil && first == nil {
			first = err
		}
	}
	m.closers = nil
	return first
}

// ValidateFesCdHeader checks a 4 KiB FESCD01 header against totalSize.
func ValidateFesCdHeader(hdr []byte, totalSize int64) error {
	if len(hdr) < FesCdHeaderBytes || totalSize <= FesCdHeaderBytes || totalSize > AtapiCdMaxBytes {
		return errors.New("invalid FESCD01 header or container size")
	}
	if string(hdr[0:8]) != FesCdMagic {
		return errors.New("invalid FESCD01 magic")
	}
	version := binary.LittleEndian.Uint32(hdr[8:12])
	trackCount := binary.LittleEndian.Uint32(hdr[12:16])
	totalSectors := binary.LittleEndian.Uint32(hdr[16:20])
	headerBytes := binary.LittleEndian.Uint32(hdr[20:24])
	payloadBytes := binary.LittleEndian.Uint64(hdr[24:32])
	if version != FesCdVersion || headerBytes != FesCdHeaderBytes ||
		trackCount < 1 || trackCount > 99 ||
		totalSectors < 1 || totalSectors > FesCdMaxSectors ||
		payloadBytes == 0 || payloadBytes > uint64(totalSize)-FesCdHeaderBytes ||
		uint64(headerBytes)+payloadBytes != uint64(totalSize) {
		return errors.New("invalid FESCD01 metadata")
	}
	var expectedPrevEnd uint32
	var prevNum uint8
	for i := 0; i < int(trackCount); i++ {
		e := hdr[32+i*FesCdTrackBytes:]
		num := e[0]
		isAudio := (e[2] & 0x01) != 0
		sectorSize := binary.LittleEndian.Uint16(e[4:6])
		userOffset := binary.LittleEndian.Uint16(e[6:8])
		pregap := binary.LittleEndian.Uint32(e[8:12])
		start := binary.LittleEndian.Uint32(e[12:16])
		end := binary.LittleEndian.Uint32(e[16:20])
		dataOffset := binary.LittleEndian.Uint64(e[24:32])
		validMode := (!isAudio && sectorSize == 2048 && userOffset == 0) ||
			(!isAudio && sectorSize == 2352 && (userOffset == 16 || userOffset == 24)) ||
			(isAudio && sectorSize == 2352 && userOffset == 0)
		if num < 1 || num > 99 || num <= prevNum || !validMode ||
			pregap != expectedPrevEnd || pregap > start || start > end || end > totalSectors ||
			dataOffset < FesCdHeaderBytes || dataOffset > uint64(totalSize) {
			return fmt.Errorf("invalid FESCD01 track %d", i+1)
		}
		trackBytes := uint64(end-start) * uint64(sectorSize)
		if trackBytes > uint64(totalSize)-dataOffset {
			return fmt.Errorf("FESCD01 track %d extends past EOF", i+1)
		}
		prevNum = num
		expectedPrevEnd = end
	}
	if expectedPrevEnd != totalSectors {
		return errors.New("FESCD01 total_sectors mismatch")
	}
	return nil
}

func splitCueFields(line string) []string {
	var fields []string
	var cur strings.Builder
	inQuotes := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == '"' {
			inQuotes = !inQuotes
			continue
		}
		if !inQuotes && (c == ' ' || c == '\t') {
			if cur.Len() > 0 {
				fields = append(fields, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		fields = append(fields, cur.String())
	}
	return fields
}
