package catalog

import (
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
	"path/filepath"
	"strings"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/third_party/mameneogeo"
)

// The Neo Geo BIOS files a user keeps in their firmware folder, as
// Main_MiSTer names them: the MVS or AES system ROM, LO and SFIX.
const (
	neoGeoMVSSystem  = "sp-s2.sp1"
	neoGeoAESSystem  = "neo-epo.sp1"
	neoGeoLO         = "000-lo.lo"
	neoGeoSFIX       = "sfix.sfix"
	neoGeoOldSFIX    = "sfix.sfx" // older MAME sets' name for the same ROM
	neoGeoHeaderSize = 4096
)

// neoGeoSDRAMBytes is the SDRAM the mister.neogeo runtime loads P and the
// sprites into: both chips of a shell 1.7 image whose port table drives the
// second one (libmister-runtime mister_neogeo.cpp, MisterNeoGeoPlan). An
// older image still refuses a cartridge past its one 64 MiB chip at launch.
const neoGeoSDRAMBytes = 128 << 20

// NeoGeoCartridgeFits mirrors the runtime's SDRAM rule: P from 2 MiB, padded
// to whole MiB, then the sprites from at least 3 MiB, all within
// neoGeoSDRAMBytes.
func NeoGeoCartridgeFits(p, c int64) bool {
	padded := (p + 1<<20 - 1) &^ (1<<20 - 1)
	return max(3<<20, 2<<20+padded)+c <= neoGeoSDRAMBytes
}

// IsNeoGeoCartridge identifies the cartridge formats the Neo Geo launch path
// accepts: a .neo file, or a zip named after a MAME Neo Geo set.
func IsNeoGeoCartridge(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".neo":
		return true
	case ".zip":
		return neoGeoSet(name) != nil
	}
	return false
}

// neoGeoSet is the MAME set a zip's file name names, or nil.
func neoGeoSet(name string) *mameneogeo.Set {
	base := path.Base(name)
	return mameneogeo.Lookup(strings.ToLower(strings.TrimSuffix(base, path.Ext(base))))
}

// OpenNeoGeo joins a Neo Geo cartridge with the BIOS in biosDir into one
// FESNEO1 stream for the mister.neogeo runtime (libmister-runtime
// mister_neogeo.hpp): an 8-byte magic, then little-endian u32 flags (bit 0
// MVS), the system ROM, LO, SFIX and .neo sizes and a zero word, then those
// files in that order. The cartridge is a .neo file, or a MAME set zip that
// openNeoGeoSet turns into the same .neo bytes in memory. The MVS system ROM
// is used when the folder has it, otherwise the AES one. The BIOS is the
// user's own and never leaves this stream.
// OpenNeoGeoWithSlot packs a Neo Geo cartridge with the BIOS files described by
// a format-6 firmware slot (candidates in priority order and accepted sizes),
// avoiding hardcoded filenames and sizes (#724).
func OpenNeoGeoWithSlot(ctx context.Context, libraryRoot, cartPath, biosDir string, slot corepackage.FirmwareSlotDescriptor) (_ *PceCDImage, resultErr error) {
	byRole := make(map[string]corepackage.FirmwareFileDescriptor, len(slot.Files))
	for _, f := range slot.Files {
		byRole[f.Role] = f
	}
	sysFile, okSys := byRole["system"]
	loFile, okLO := byRole["lo"]
	sfixFile, okSfix := byRole["sfix"]
	if !okSys || !okLO || !okSfix {
		return nil, errors.New("Neo Geo firmware slot requires system, lo, and sfix files")
	}
	return openNeoGeoWithSpec(ctx, libraryRoot, cartPath, biosDir, sysFile, loFile, sfixFile)
}

func OpenNeoGeo(ctx context.Context, libraryRoot, cartPath, biosDir string) (_ *PceCDImage, resultErr error) {
	return openNeoGeoWithSpec(ctx, libraryRoot, cartPath, biosDir,
		corepackage.FirmwareFileDescriptor{Role: "system", Candidates: []string{neoGeoMVSSystem, neoGeoAESSystem}, Sizes: []int64{128 << 10}},
		corepackage.FirmwareFileDescriptor{Role: "lo", Candidates: []string{neoGeoLO}, Sizes: []int64{64 << 10, 128 << 10}},
		corepackage.FirmwareFileDescriptor{Role: "sfix", Candidates: []string{neoGeoSFIX, neoGeoOldSFIX}, Sizes: []int64{128 << 10}},
	)
}

func openNeoGeoWithSpec(ctx context.Context, libraryRoot, cartPath, biosDir string, sysSpec, loSpec, sfixSpec corepackage.FirmwareFileDescriptor) (_ *PceCDImage, resultErr error) {
	root, err := os.OpenRoot(libraryRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.OpenRoot(path.Dir(cartPath))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	image := &PceCDImage{}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, image.Close())
		}
	}()
	var neo func() io.Reader
	var size int64
	var header []byte
	if strings.EqualFold(path.Ext(cartPath), ".zip") {
		parts, err := openNeoGeoSet(ctx, dir, path.Base(cartPath))
		if err != nil {
			return nil, err
		}
		for _, part := range parts {
			size += int64(len(part))
		}
		header = parts[0]
		neo = func() io.Reader {
			readers := make([]io.Reader, len(parts))
			for i, part := range parts {
				readers[i] = bytes.NewReader(part)
			}
			return io.MultiReader(readers...)
		}
	} else {
		file, err := openPceRegular(dir, path.Base(cartPath))
		if err != nil {
			return nil, err
		}
		image.files = append(image.files, file)
		info, err := file.Stat()
		if err != nil {
			return nil, err
		}
		header = make([]byte, 28)
		if _, err := file.ReadAt(header, 0); err != nil || !bytes.Equal(header[:4], []byte("NEO\x01")) {
			return nil, errors.New("not a .neo cartridge (version 1)")
		}
		size = neoGeoHeaderSize
		for i := 4; i < 28; i += 4 {
			size += int64(binary.LittleEndian.Uint32(header[i:]))
		}
		if info.Size() < size {
			return nil, errors.New(".neo cartridge is shorter than its header says")
		}
		neo = func() io.Reader { return io.NewSectionReader(file, 0, size) }
	}
	if !NeoGeoCartridgeFits(int64(binary.LittleEndian.Uint32(header[4:])), int64(binary.LittleEndian.Uint32(header[24:]))) {
		return nil, fmt.Errorf("the cartridge's P and sprite ROMs do not fit the %d MiB SDRAM the Neo Geo core loads them into", neoGeoSDRAMBytes>>20)
	}

	system, sysName, err := openNeoGeoCandidate(biosDir, sysSpec)
	if err != nil {
		return nil, err
	}
	mvs := sysName == neoGeoMVSSystem
	image.files = append(image.files, system)
	// Newer MAME sets carry a 128 KiB LO whose first 64 KiB is the ROM;
	// Main_MiSTer reads only those.
	lo, _, err := openNeoGeoCandidate(biosDir, loSpec)
	if err != nil {
		return nil, err
	}
	image.files = append(image.files, lo)
	sfix, _, err := openNeoGeoCandidate(biosDir, sfixSpec)
	if err != nil {
		return nil, err
	}
	image.files = append(image.files, sfix)

	head := make([]byte, 32)
	copy(head, "FESNEO1\x00")
	if mvs {
		binary.LittleEndian.PutUint32(head[8:], 1)
	}
	binary.LittleEndian.PutUint32(head[12:], 128<<10)
	binary.LittleEndian.PutUint32(head[16:], 64<<10)
	binary.LittleEndian.PutUint32(head[20:], 128<<10)
	binary.LittleEndian.PutUint32(head[24:], uint32(size))
	image.Size = int64(len(head)) + (128+64+128)<<10 + size
	reader := func() io.Reader {
		return io.MultiReader(bytes.NewReader(head), io.NewSectionReader(system, 0, 128<<10),
			io.NewSectionReader(lo, 0, 64<<10), io.NewSectionReader(sfix, 0, 128<<10), neo())
	}
	hash := sha256.New()
	read, err := io.Copy(hash, contextReader{ctx, reader()})
	if err != nil {
		return nil, err
	}
	if read != image.Size {
		return nil, io.ErrUnexpectedEOF
	}
	image.Digest = hex.EncodeToString(hash.Sum(nil))
	image.Reader = reader()
	return image, nil
}

// openNeoGeoCandidate tries each candidate filename in order and accepts any
// regular file whose size is in spec.Sizes.
func openNeoGeoCandidate(dir string, spec corepackage.FirmwareFileDescriptor) (*os.File, string, error) {
	if len(spec.Candidates) == 0 {
		return nil, "", fmt.Errorf("Neo Geo BIOS %s declares no candidate filenames", spec.Role)
	}
	var lastErr error
	for _, name := range spec.Candidates {
		f, err := openNeoGeoBIOS(dir, name, spec.Sizes...)
		if errors.Is(err, os.ErrNotExist) {
			lastErr = err
			continue
		}
		if err != nil {
			return nil, "", err
		}
		return f, name, nil
	}
	if lastErr == nil {
		lastErr = os.ErrNotExist
	}
	return nil, "", fmt.Errorf("Neo Geo BIOS %s (%s): %w", spec.Role, strings.Join(spec.Candidates, " or "), lastErr)
}

// openNeoGeoBIOS opens one BIOS file of a size Main_MiSTer accepts. A missing
// file keeps os.ErrNotExist, so the caller can fall back to another name.
func openNeoGeoBIOS(dir, name string, sizes ...int64) (*os.File, error) {
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	ok := false
	if err == nil && info.Mode().IsRegular() {
		for _, sz := range sizes {
			if info.Size() == sz {
				ok = true
				break
			}
		}
	}
	if !ok {
		if len(sizes) > 0 && sizes[0]%1024 == 0 {
			return nil, errors.Join(fmt.Errorf("Neo Geo BIOS %s must be a %d KiB file (accepted: %v)", name, sizes[0]>>10, sizes), f.Close())
		}
		return nil, errors.Join(fmt.Errorf("Neo Geo BIOS %s must be one of %v bytes", name, sizes), f.Close())
	}
	return f, nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
