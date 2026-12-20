package catalog

import (
	"archive/zip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/third_party/mameneogeo"
)

const (
	reasonNeoGeoSetUnsupported = "neogeo_set_unsupported"
	reasonNeoGeoSetTooLarge    = "neogeo_set_too_large"
)

// neoGeoSetCandidate is the MAME set a zip in a Neo Geo library holds, if
// its name is one. Such a zip is the game's raw medium, as a .neo is, rather
// than an archive around one ROM.
func neoGeoSetCandidate(system protocol.System, name string) *mameneogeo.Set {
	if system != protocol.NeoGeoPlatform || !strings.EqualFold(path.Ext(name), ".zip") {
		return nil
	}
	return neoGeoSet(name)
}

// classifyNeoGeoSet flags at scan a set the launch would refuse from the
// set table alone: an unsupported cartridge or one too large for the SDRAM.
// Missing ROMs are found at launch, since a split set's parent zip can
// change without this one changing.
func classifyNeoGeoSet(source io.ReaderAt, sourceSize int64, set *mameneogeo.Set, candidate *Candidate) {
	if _, err := zip.NewReader(source, sourceSize); err != nil {
		invalidateZIP(candidate, reasonZIPCorrupt)
		return
	}
	if set.Unsupported() != "" {
		invalidateZIP(candidate, reasonNeoGeoSetUnsupported)
		return
	}
	if !neoGeoSetFamilyFits(set) {
		invalidateZIP(candidate, reasonNeoGeoSetTooLarge)
	}
}

// openNeoGeoSet builds, in memory, the .neo a MAME Neo Geo set zip in dir
// stands for: its 4096-byte header, then P, S, M, V1, V2 and C. The set is
// the one the zip's name names, or a clone of it whose ROMs the zip holds.
// Each ROM is found by CRC, then by name, in the zip and then in its
// parent's zip beside it (a split set).
func openNeoGeoSet(ctx context.Context, dir *os.Root, name string) ([][]byte, error) {
	var opened []*os.File
	defer func() {
		for _, f := range opened {
			f.Close()
		}
	}()
	named := neoGeoSet(name)
	if named == nil {
		return nil, errors.New("the zip is not named after a MAME Neo Geo set")
	}
	if why := named.Unsupported(); why != "" {
		return nil, fmt.Errorf("MAME set %s cannot run: %s", named.Name, why)
	}
	if !neoGeoSetFamilyFits(named) {
		return nil, neoGeoSetTooLarge(named)
	}
	open := func(file string) (*zip.Reader, error) {
		f, err := dir.Open(file)
		if err != nil {
			return nil, err
		}
		info, err := f.Stat()
		if err == nil && !info.Mode().IsRegular() {
			err = fmt.Errorf("%s is not a regular file", file)
		}
		var archive *zip.Reader
		if err == nil {
			archive, err = zip.NewReader(f, info.Size())
			if err != nil {
				err = fmt.Errorf("%s: %w", file, err)
			}
		}
		if err != nil {
			f.Close()
			return nil, err
		}
		opened = append(opened, f)
		return archive, nil
	}
	own, err := open(name)
	if err != nil {
		return nil, err
	}
	archives := []*zip.Reader{own}
	set, members, missing := resolveNeoGeoSet(named, archives)
	// The parent's zip is read only for ROMs this one lacks (a split set), so
	// a damaged parent never blocks a self-contained clone.
	if set == nil && named.Parent != "" {
		parent, err := open(named.Parent + ".zip")
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if parent != nil {
			archives = append(archives, parent)
			set, members, missing = resolveNeoGeoSet(named, archives)
		}
	}
	if set == nil {
		more := ""
		if len(missing) > 3 {
			more = fmt.Sprintf(" and %d more", len(missing)-3)
			missing = missing[:3]
		}
		return nil, fmt.Errorf("MAME set %s is missing %s%s", named.Name, strings.Join(missing, ", "), more)
	}
	if why := set.Unsupported(); why != "" {
		return nil, fmt.Errorf("MAME set %s cannot run: %s", set.Name, why)
	}
	if !neoGeoSetFits(set) {
		return nil, neoGeoSetTooLarge(set)
	}
	read := func(i int) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		member := members[i]
		if member.UncompressedSize64 > 64<<20 {
			return nil, fmt.Errorf("%s is larger than any Neo Geo ROM", member.Name)
		}
		r, err := member.Open()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		data, err := io.ReadAll(io.LimitReader(r, int64(member.UncompressedSize64)))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", member.Name, err)
		}
		return data, nil
	}
	sections, err := set.Build(read)
	if err != nil {
		return nil, err
	}
	return [][]byte{neoGeoHeader(set.Name, sections), sections.P, sections.S, sections.M,
		sections.V1, sections.V2, sections.C}, nil
}

func neoGeoSetFits(set *mameneogeo.Set) bool {
	p, c := set.SectionSizes()
	return NeoGeoCartridgeFits(int64(p), int64(c))
}

// neoGeoSetFamilyFits says whether the set, or a supported clone a zip
// named after it may hold instead, fits the SDRAM.
func neoGeoSetFamilyFits(set *mameneogeo.Set) bool {
	if neoGeoSetFits(set) {
		return true
	}
	for _, clone := range set.Clones() {
		if clone.Unsupported() == "" && neoGeoSetFits(clone) {
			return true
		}
	}
	return false
}

func neoGeoSetTooLarge(set *mameneogeo.Set) error {
	return fmt.Errorf("MAME set %s does not fit: its P and sprite ROMs need more than the %d MiB SDRAM the Neo Geo core loads them into",
		set.Name, neoGeoSDRAMBytes>>20)
}

// resolveNeoGeoSet finds every ROM of named, or else of the first of its
// clones the archives hold completely. It returns the set and its ROMs'
// zip members, or nil and the ROMs named is missing.
func resolveNeoGeoSet(named *mameneogeo.Set, archives []*zip.Reader) (*mameneogeo.Set, []*zip.File, []string) {
	byCRC := map[uint32]*zip.File{}
	byName := map[string]*zip.File{}
	for _, archive := range archives {
		for _, f := range archive.File {
			if f.FileInfo().IsDir() {
				continue
			}
			if _, ok := byCRC[f.CRC32]; !ok {
				byCRC[f.CRC32] = f
			}
			base := strings.ToLower(path.Base(f.Name))
			if _, ok := byName[base]; !ok {
				byName[base] = f
			}
		}
	}
	find := func(set *mameneogeo.Set) ([]*zip.File, []string) {
		members := make([]*zip.File, len(set.ROMs))
		var missing []string
		for i, rom := range set.ROMs {
			f := byCRC[rom.CRC]
			if f == nil || f.UncompressedSize64 < uint64(rom.Size) {
				f = byName[strings.ToLower(rom.Name)]
			}
			if f == nil || f.UncompressedSize64 < uint64(rom.Size) {
				missing = append(missing, rom.Name)
			}
			members[i] = f
		}
		return members, missing
	}
	members, missing := find(named)
	if len(missing) == 0 {
		return named, members, nil
	}
	for _, clone := range named.Clones() {
		if m, miss := find(clone); len(miss) == 0 {
			return clone, m, nil
		}
	}
	return nil, nil, missing
}

// neoGeoHeader is the 4096-byte .neo version 1 header: the P, S, M, V1, V2
// and C sizes as little-endian u32 from offset 4, the NGH number from the
// cartridge header word at P 0x108 at offset 40, and the set name at 44.
func neoGeoHeader(name string, s mameneogeo.Sections) []byte {
	head := make([]byte, neoGeoHeaderSize)
	copy(head, "NEO\x01")
	for i, section := range [][]byte{s.P, s.S, s.M, s.V1, s.V2, s.C} {
		binary.LittleEndian.PutUint32(head[4+4*i:], uint32(len(section)))
	}
	if len(s.P) > 0x109 {
		binary.LittleEndian.PutUint32(head[40:], uint32(s.P[0x108])|uint32(s.P[0x109])<<8)
	}
	copy(head[44:44+32], name)
	return head
}
