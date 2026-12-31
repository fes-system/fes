// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strconv"
	"strings"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// UploadedSelection holds an in-memory validated core package and any linked
// source ROM or initial unit-0 media decoded from an HTTP development upload.
type UploadedSelection struct {
	Archive            *corepackage.Archive
	Linked             *corepackage.LinkedArchive
	Tape               []byte
	TapeFormat         string
	Disk               []byte
	DiskFormat         string
	InitialGameID      string
	InitialBaseMediaID string
}

// ParseUploadedCore reads an exact-sized development upload stream and decodes
// either a canonical format-2 .fcore archive, a canonical ROMInput container
// (format-3 firmware upload + optional Atari ST or C64 initial disk), or a
// canonical PcxtInitialInput container (format-2 PC/XT package + initial floppy).
func ParseUploadedCore(ctx context.Context, size int64, r io.Reader) (UploadedSelection, error) {
	return parseUploadedCore(ctx, size, r, false)
}

// ParseInspectedCore is ParseUploadedCore for requests that only ask about a package or its saved data. The host
// sends the bare archive then, also for a package that needs a ROM. RetainUploaded refuses such a selection, so it can't
// be launched.
func ParseInspectedCore(ctx context.Context, size int64, r io.Reader) (UploadedSelection, error) {
	return parseUploadedCore(ctx, size, r, true)
}

func parseUploadedCore(ctx context.Context, size int64, r io.Reader, withoutROM bool) (UploadedSelection, error) {
	if ctx == nil || r == nil {
		return UploadedSelection{}, errors.New("package store: missing upload input")
	}
	if size < 1 || size > corepackage.MaxROMInputSize {
		return UploadedSelection{}, fmt.Errorf("package store: upload size %d outside [1, %d]", size, corepackage.MaxROMInputSize)
	}
	data, err := readExactBounded(ctx, size, r)
	if err != nil {
		return UploadedSelection{}, err
	}
	switch {
	case corepackage.IsROMInput(data):
		return parseUploadedROMInput(ctx, data)
	case corepackage.IsPcxtInitialInput(data):
		return parseUploadedPcxtInitial(ctx, data)
	default:
		if size > corepackage.MaxArchiveSize {
			return UploadedSelection{}, fmt.Errorf("package store: archive size %d exceeds %d", size, corepackage.MaxArchiveSize)
		}
		archive, err := corepackage.RetainArchive(ctx, size, bytes.NewReader(data))
		if err != nil {
			return UploadedSelection{}, err
		}
		if !withoutROM && archive.Inspection().Descriptor.Format != 2 && archive.Inspection().Descriptor.Format != 6 {
			return UploadedSelection{}, errors.New("package store: format-3/4/5 uploaded package requires ROM input transport")
		}
		return UploadedSelection{Archive: archive}, nil
	}
}

// RetainUploaded binds an in-memory UploadedSelection to this Store's active SD
// lease generation so Launch/Contain transitions share the existing handoff rules.
func (s *Store) RetainUploaded(ctx context.Context, up UploadedSelection) (*Selection, error) {
	if s == nil || ctx == nil || up.Archive == nil {
		return nil, ErrState
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	insp := up.Archive.Inspection()
	switch insp.Descriptor.Format {
	case 2, 6:
		if up.Linked != nil {
			return nil, ErrState
		}
	case 3, 4:
		if up.Linked == nil || up.Linked.Inspection().PackageID != insp.PackageID {
			return nil, ErrState
		}
	default:
		return nil, ErrState
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.observe(); err != nil {
		return nil, err
	}
	if !s.last.Active || !s.last.Prepared {
		return nil, ErrState
	}
	return &Selection{
		store:              s,
		generation:         s.last.Generation,
		archive:            up.Archive,
		linked:             up.Linked,
		tape:               bytes.Clone(up.Tape),
		tapeFormat:         up.TapeFormat,
		disk:               bytes.Clone(up.Disk),
		diskFormat:         up.DiskFormat,
		initialGameID:      up.InitialGameID,
		initialBaseMediaID: up.InitialBaseMediaID,
	}, nil
}

func readExactBounded(ctx context.Context, size int64, r io.Reader) ([]byte, error) {
	data := make([]byte, int(size)+1)
	offset, stalled := 0, 0
	for offset < len(data) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		chunk := data[offset:min(offset+(64<<10), len(data))]
		n, err := r.Read(chunk)
		if n < 0 || n > len(chunk) {
			return nil, errors.New("package store: invalid reader count")
		}
		offset += n
		if runtime.GOOS == "tamago" {
			runtime.Gosched()
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if n == 0 {
			stalled++
			if stalled >= 100 {
				return nil, io.ErrNoProgress
			}
		} else {
			stalled = 0
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if int64(offset) != size {
		return nil, errors.New("package store: upload length differs from declared size")
	}
	return data[:offset], nil
}

type uploadInitialMediaReceipt struct {
	GameID      string `json:"game_id"`
	BaseMediaID string `json:"base_media_id"`
	Unit        uint8  `json:"unit"`
	Size        int64  `json:"size"`
}

type uploadROMInputReceipt struct {
	InitialMedia     *uploadInitialMediaReceipt  `json:"initial_media,omitempty"`
	Format           int                         `json:"format"`
	PackageID        string                      `json:"package_id"`
	ROMID            string                      `json:"rom_id"`
	MapSHA256        string                      `json:"map_sha256"`
	SourceSHA256     string                      `json:"source_sha256"`
	SourceSize       int64                       `json:"source_size"`
	ExpansionID      string                      `json:"expansion_id,omitempty"`
	SlotExpansions   []expansion.SlotExpansion   `json:"slot_expansions,omitempty"`
	Composition      *expansion.SlotComposition  `json:"composition,omitempty"`
	Parts            []expansion.PartSelection   `json:"parts,omitempty"`
	PartsComposition *expansion.PartsComposition `json:"parts_composition,omitempty"`
	ProgrammedSHA256 string                      `json:"programmed_sha256,omitempty"`
	ProgrammedSize   int64                       `json:"programmed_size,omitempty"`
}

type uploadPcxtInitialReceipt struct {
	PackageID string                    `json:"package_id"`
	Media     uploadInitialMediaReceipt `json:"media"`
}

func parseUploadedROMInput(ctx context.Context, data []byte) (UploadedSelection, error) {
	tr := &canonicalTarReader{data: data}
	receiptBytes, err := tr.read("rom-link.json", 4096)
	if err != nil {
		return UploadedSelection{}, err
	}
	pkgBytes, err := tr.read("package.tar", corepackage.MaxArchiveSize)
	if err != nil {
		return UploadedSelection{}, err
	}
	romBytes, err := tr.read("rom.bin", corepackage.MaxUploadROMSize)
	if err != nil {
		return UploadedSelection{}, err
	}
	var sent uploadROMInputReceipt
	dec := json.NewDecoder(bytes.NewReader(receiptBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sent); err != nil {
		return UploadedSelection{}, errors.New("package store: invalid rom-link.json receipt")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return UploadedSelection{}, errors.New("package store: trailing rom-link.json data")
	}
	if sent.Format != 1 || sent.ExpansionID != "" || len(sent.SlotExpansions) != 0 ||
		sent.Composition != nil || len(sent.Parts) != 0 || sent.PartsComposition != nil ||
		sent.ProgrammedSHA256 != "" || sent.ProgrammedSize != 0 {
		return UploadedSelection{}, errors.New("package store: unsupported ROM input composition on DE25")
	}
	var initialDisk []byte
	// This canonical member name is fixed by the ROMInput transport.
	// The admitted package determines which disk format to validate.
	if tr.peek() == "initial-media.st" {
		initialDisk, err = tr.read("initial-media.st", corepackage.AtariStGeometryMaxBytes)
		if err != nil {
			return UploadedSelection{}, err
		}
		if sent.InitialMedia == nil || sent.InitialMedia.Unit != 0 ||
			sent.InitialMedia.Size != int64(len(initialDisk)) ||
			sent.InitialMedia.BaseMediaID != blobHash(initialDisk) {
			return UploadedSelection{}, errors.New("package store: initial disk differs from receipt")
		}
	} else if sent.InitialMedia != nil {
		return UploadedSelection{}, errors.New("package store: initial disk missing")
	}
	if err := tr.finish(); err != nil {
		return UploadedSelection{}, err
	}

	archive, err := corepackage.RetainArchive(ctx, int64(len(pkgBytes)), bytes.NewReader(pkgBytes))
	if err != nil {
		return UploadedSelection{}, err
	}
	insp := archive.Inspection()
	d := insp.Descriptor
	if d.Format != 3 || d.ROM == nil || !corepackage.FirmwareUpload(d) {
		return UploadedSelection{}, errors.New("package store: uploaded ROM input requires format-3 firmware upload package")
	}
	if insp.PackageID != sent.PackageID ||
		d.ROM.ID != sent.ROMID ||
		d.ROM.SHA256 != sent.MapSHA256 ||
		d.ROM.SourceSize != sent.SourceSize ||
		int64(len(romBytes)) != sent.SourceSize ||
		blobHash(romBytes) != sent.SourceSHA256 {
		return UploadedSelection{}, errors.New("package store: uploaded ROM receipt differs from package or ROM bytes")
	}
	linked, err := archive.LinkROMs(ctx, []corepackage.ROMSource{{
		ID:   d.ROM.ID,
		Role: d.ROM.Role,
		Data: romBytes,
	}})
	if err != nil {
		return UploadedSelection{}, err
	}
	up := UploadedSelection{Archive: archive, Linked: linked}
	if len(initialDisk) > 0 {
		switch {
		case corepackage.DeclaresWritableC64Disk(d):
			if int64(len(initialDisk)) != protocol.C64DiskBytes {
				return UploadedSelection{}, errors.New("package store: initial C64 disk requires an exact 35-track D64")
			}
			up.Tape, up.TapeFormat = initialDisk, C64DiskFormat
		case corepackage.DeclaresWritablePcxtFloppy(d):
			if len(initialDisk) != 368640 {
				return UploadedSelection{}, errors.New("package store: initial PC/XT disk requires exact 360 KiB size")
			}
			up.Tape = initialDisk
			up.TapeFormat = PcxtFloppyFormat
		case corepackage.DeclaresAtariStFloppy(d):
			up.Tape = initialDisk
			up.TapeFormat = AtariStFloppyFormat
		default:
			return UploadedSelection{}, errors.New("package store: initial disk uploaded for unsupported package")
		}
		if sent.InitialMedia != nil {
			up.InitialGameID = sent.InitialMedia.GameID
			up.InitialBaseMediaID = sent.InitialMedia.BaseMediaID
		}
	}
	return up, nil
}

func parseUploadedPcxtInitial(ctx context.Context, data []byte) (UploadedSelection, error) {
	tr := &canonicalTarReader{data: data}
	receiptBytes, err := tr.read("pcxt-initial.json", 4096)
	if err != nil {
		return UploadedSelection{}, err
	}
	pkgBytes, err := tr.read("package.tar", corepackage.MaxArchiveSize)
	if err != nil {
		return UploadedSelection{}, err
	}
	imgBytes, err := tr.read("initial-media.img", 368640)
	if err != nil {
		return UploadedSelection{}, err
	}
	if err := tr.finish(); err != nil {
		return UploadedSelection{}, err
	}
	var sent uploadPcxtInitialReceipt
	dec := json.NewDecoder(bytes.NewReader(receiptBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sent); err != nil {
		return UploadedSelection{}, errors.New("package store: invalid pcxt-initial.json receipt")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return UploadedSelection{}, errors.New("package store: trailing pcxt-initial.json data")
	}
	archive, err := corepackage.RetainArchive(ctx, int64(len(pkgBytes)), bytes.NewReader(pkgBytes))
	if err != nil {
		return UploadedSelection{}, err
	}
	insp := archive.Inspection()
	d := insp.Descriptor
	if d.Format != 2 || !corepackage.DeclaresWritablePcxtFloppy(d) {
		return UploadedSelection{}, errors.New("package store: uploaded PC/XT initial input requires writable format-2 package")
	}
	if insp.PackageID != sent.PackageID ||
		sent.Media.Unit != 0 ||
		sent.Media.Size != int64(len(imgBytes)) ||
		len(imgBytes) != 368640 ||
		sha256Hex(imgBytes) != sent.Media.BaseMediaID {
		return UploadedSelection{}, errors.New("package store: PC/XT initial media receipt differs from payload")
	}
	return UploadedSelection{
		Archive:            archive,
		Tape:               imgBytes,
		TapeFormat:         PcxtFloppyFormat,
		InitialGameID:      sent.Media.GameID,
		InitialBaseMediaID: sent.Media.BaseMediaID,
	}, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type canonicalTarReader struct {
	data   []byte
	offset int
}

func (r *canonicalTarReader) peek() string {
	if len(r.data)-r.offset < 512 {
		return ""
	}
	name := r.data[r.offset : r.offset+100]
	if end := bytes.IndexByte(name, 0); end >= 0 {
		name = name[:end]
	}
	return string(name)
}

func (r *canonicalTarReader) read(name string, limit int64) ([]byte, error) {
	if len(r.data)-r.offset < 512 {
		return nil, errors.New("package store: truncated canonical upload archive")
	}
	header := r.data[r.offset : r.offset+512]
	rawSize := header[124:136]
	if rawSize[11] != 0 {
		return nil, fmt.Errorf("package store: invalid transport member %s", name)
	}
	size, err := strconv.ParseInt(strings.TrimSpace(string(rawSize[:11])), 8, 64)
	if err != nil || size < 1 || size > limit || !bytes.Equal(header, canonicalTarHeader(name, size)) {
		return nil, fmt.Errorf("package store: invalid transport member %s", name)
	}
	r.offset += 512
	padded := int((size + 511) &^ 511)
	if padded > len(r.data)-r.offset || !tarAllZero(r.data[r.offset+int(size):r.offset+padded]) {
		return nil, errors.New("package store: invalid transport padding or length")
	}
	value := r.data[r.offset : r.offset+int(size)]
	r.offset += padded
	return value, nil
}

func (r *canonicalTarReader) finish() error {
	if len(r.data)-r.offset != 1024 || !tarAllZero(r.data[r.offset:]) {
		return errors.New("package store: upload archive must end with exactly two zero blocks")
	}
	return nil
}

func canonicalTarHeader(name string, size int64) []byte {
	header := make([]byte, 512)
	copy(header[0:100], name)
	copy(header[100:108], "0000644\x00")
	copy(header[108:116], "0000000\x00")
	copy(header[116:124], "0000000\x00")
	copy(header[124:136], fmt.Sprintf("%011o\x00", size))
	copy(header[136:148], "00000000000\x00")
	for i := 148; i < 156; i++ {
		header[i] = ' '
	}
	header[156] = '0'
	copy(header[257:263], "ustar\x00")
	copy(header[263:265], "00")
	var sum int
	for _, b := range header {
		sum += int(b)
	}
	copy(header[148:156], fmt.Sprintf("%06o\x00 ", sum))
	return header
}

func tarAllZero(data []byte) bool {
	for _, b := range data {
		if b != 0 {
			return false
		}
	}
	return true
}
