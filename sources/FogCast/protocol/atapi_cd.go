package protocol

import (
	"fmt"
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
	// CDRole is the library media role of a CD-ROM image (.iso or .cue/.bin).
	CDRole            = "cd"
	AtapiCdUnit       = uint8(generated.FesComputerAtapiCdUnit)
	AtapiCdMinBytes   = int64(generated.FesComputerAtapiCdMinBytes)
	AtapiCdMaxBytes   = int64(generated.FesComputerAtapiCdMaxBytes)
	AtapiCdSectorBytes = uint32(generated.FesComputerAtapiCdSectorBytes)
	// CDImageHeader carries the optional staged CD digest on launch as "3:<sha256>".
	CDImageHeader        = "X-FogCast-CD-Image"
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

// AdmitAtapiCdSize reports a byte size within the ATAPI CD bounds (2048 B to 900 MiB).
func AdmitAtapiCdSize(size int64) bool {
	return size >= AtapiCdMinBytes && size <= AtapiCdMaxBytes
}

// AdmitAtapiCdName accepts .iso, .cue, or .bin image basenames.
func AdmitAtapiCdName(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".iso" || ext == ".cue" || ext == ".bin"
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
	Type       string // MODE1/2048, MODE1/2352, MODE2/2352, AUDIO
	StartLBA   uint32
	PregapLBA  uint32
	File       string
	FileOffset int64
	SectorSize int64
	IsAudio    bool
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
	case "MODE1/2352", "MODE2/2352":
		return 2352, false, true
	case "AUDIO":
		return 2352, true, true
	default:
		return 0, false, false
	}
}

// ParseCueSheet parses a .cue sheet into a canonical track table using fileSize
// to resolve and validate referenced .bin files.
func ParseCueSheet(cueText string, fileSize func(name string) (int64, error)) ([]CueTrack, error) {
	lines := strings.Split(strings.ReplaceAll(cueText, "\r\n", "\n"), "\n")
	type parsedTrack struct {
		number     uint8
		trackType  string
		sectorSize int64
		isAudio    bool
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
		case "REM":
			continue
		case "CATALOG", "CDTEXTFILE", "ISRC", "PERFORMER", "SONGWRITER", "TITLE", "FLAGS", "POSTGAP":
			return nil, &CueSheetError{Line: lineNo, Message: fmt.Sprintf("unsupported directive %q", kw)}
		case "FILE":
			if len(fields) < 3 || strings.ToUpper(fields[len(fields)-1]) != "BINARY" {
				return nil, &CueSheetError{Line: lineNo, Message: "FILE requires a filename and BINARY format"}
			}
			name := fields[1]
			if name == "" {
				return nil, &CueSheetError{Line: lineNo, Message: "empty FILE name"}
			}
			if fileSize == nil {
				return nil, &CueSheetError{Line: lineNo, Message: fmt.Sprintf("missing file size lookup for %q", name)}
			}
			sz, err := fileSize(name)
			if err != nil || sz <= 0 {
				return nil, &CueSheetError{Line: lineNo, Message: fmt.Sprintf("referenced file %q is missing or empty", name)}
			}
			currentFile = name
			currentFileSize = sz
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
		out = append(out, CueTrack{
			Number:     tr.number,
			Type:       tr.trackType,
			StartLBA:   startLBA,
			PregapLBA:  pregap,
			File:       tr.file,
			FileOffset: fileOffset,
			SectorSize: tr.sectorSize,
			IsAudio:    tr.isAudio,
		})
		discLBA = startLBA + uint32(nextFileSectors)
	}
	return out, nil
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
