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
)

// The console boot ROMs (PIF) the mister.n64 core reads, by the names MiSTer
// gives them and by the names other emulators use, and the core's download
// index for each.
var (
	n64NTSCBoot = n64Boot{names: []string{"boot.rom", "pif.ntsc.rom"}, index: 0x00}
	n64PALBoot  = n64Boot{names: []string{"boot1.rom", "pif.pal.rom"}, index: 0x40}
)

type n64Boot struct {
	names []string
	index uint32
}

const (
	// The PIF maps 2 KiB, whose last 64 bytes are its RAM; dumps come with
	// and without them.
	n64BootBytes     = 2 << 10
	n64BootROMBytes  = n64BootBytes - 64
	n64HeaderBytes   = 64
	n64MaximumBytes  = 64 << 20
	n64CountryOffset = 0x3e
)

// IsN64Cartridge identifies the cartridge dumps the N64 launch path accepts.
func IsN64Cartridge(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".z64", ".n64", ".v64":
		return true
	}
	return false
}

// OpenN64 puts the user's own console boot ROMs, from the folder biosDir,
// ahead of a cartridge as one FESBOOT1 stream (libmister-runtime
// MisterBootPlan). The runtime puts the dump in cartridge byte order. The
// boot ROM of the cartridge's region is required; the other one is sent when
// the folder has it.
func OpenN64(ctx context.Context, libraryRoot, cartPath, biosDir string) (_ *PceCDImage, resultErr error) {
	root, err := os.OpenRoot(libraryRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	image := &PceCDImage{}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, image.Close())
		}
	}()
	file, err := openPceRegular(root, cartPath)
	if err != nil {
		return nil, err
	}
	image.files = append(image.files, file)
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	header := make([]byte, n64HeaderBytes)
	if _, err := file.ReadAt(header, 0); err != nil {
		return nil, errors.New("the N64 cartridge ends in its header")
	}
	if info.Size() > n64MaximumBytes || info.Size()%4 != 0 {
		return nil, fmt.Errorf("an N64 cartridge is whole 32-bit words, %d MiB at most", n64MaximumBytes>>20)
	}
	country, err := n64Country(header)
	if err != nil {
		return nil, err
	}
	pal := strings.ContainsRune("DFHILPSUWXYZ", rune(country)) // as the runtime's PalCountry

	var entries, roms []byte
	count := uint32(0)
	for _, boot := range []n64Boot{n64NTSCBoot, n64PALBoot} {
		data, err := readN64Boot(biosDir, boot)
		if errors.Is(err, os.ErrNotExist) && pal != (boot.index == n64PALBoot.index) {
			continue
		}
		if err != nil {
			return nil, err
		}
		entries = binary.LittleEndian.AppendUint32(entries, boot.index)
		entries = binary.LittleEndian.AppendUint32(entries, uint32(len(data)))
		roms = append(roms, data...)
		count++
	}
	prefix := binary.LittleEndian.AppendUint32([]byte("FESBOOT1"), count)
	prefix = append(append(prefix, entries...), roms...)
	image.Size = int64(len(prefix)) + info.Size()
	// The digest is the cartridge's own: the runtime keeps a game's save under
	// it, so other boot ROMs find the same save.
	hash := sha256.New()
	read, err := io.Copy(hash, contextReader{ctx, io.NewSectionReader(file, 0, info.Size())})
	if err != nil {
		return nil, err
	}
	if read != info.Size() {
		return nil, io.ErrUnexpectedEOF
	}
	image.Digest = hex.EncodeToString(hash.Sum(nil))
	image.Reader = io.MultiReader(bytes.NewReader(prefix), io.NewSectionReader(file, 0, info.Size()))
	return image, nil
}

// n64Country is the header's country letter in a dump of any byte order.
func n64Country(header []byte) (byte, error) {
	switch binary.BigEndian.Uint32(header) {
	case 0x80371240: // .z64, as on the cartridge
		return header[n64CountryOffset], nil
	case 0x37804012: // .v64, 16-bit words swapped
		return header[n64CountryOffset^1], nil
	case 0x40123780: // .n64, 32-bit words swapped
		return header[n64CountryOffset^3], nil
	}
	return 0, errors.New("not an N64 cartridge dump (.z64, .v64 or .n64)")
}

func readN64Boot(dir string, boot n64Boot) ([]byte, error) {
	for _, name := range boot.names {
		file, err := os.Open(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(file, n64BootBytes+1))
		if err = errors.Join(err, file.Close()); err != nil {
			return nil, err
		}
		if len(data) != n64BootBytes && len(data) != n64BootROMBytes {
			return nil, fmt.Errorf("N64 boot ROM %s must be %d or %d bytes", name, n64BootROMBytes, n64BootBytes)
		}
		return data[:n64BootROMBytes], nil
	}
	return nil, fmt.Errorf("the N64 firmware folder needs %s: %w", strings.Join(boot.names, " or "), os.ErrNotExist)
}
