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

// IsNeoGeoCartridge identifies the cartridge format the Neo Geo launch path accepts.
func IsNeoGeoCartridge(name string) bool {
	return strings.EqualFold(path.Ext(name), ".neo")
}

// OpenNeoGeo joins a .neo cartridge with the BIOS in biosDir into one
// FESNEO1 stream for the mister.neogeo runtime (libmister-runtime
// mister_neogeo.hpp): an 8-byte magic, then little-endian u32 flags (bit 0
// MVS), the system ROM, LO, SFIX and .neo sizes and a zero word, then those
// files in that order. The MVS system ROM is used when the folder has it,
// otherwise the AES one. The BIOS is the user's own and never leaves this
// stream.
func OpenNeoGeo(ctx context.Context, libraryRoot, neoPath, biosDir string) (_ *PceCDImage, resultErr error) {
	root, err := os.OpenRoot(libraryRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.OpenRoot(path.Dir(neoPath))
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
	neo, err := openPceRegular(dir, path.Base(neoPath))
	if err != nil {
		return nil, err
	}
	image.files = append(image.files, neo)
	info, err := neo.Stat()
	if err != nil {
		return nil, err
	}
	header := make([]byte, 28)
	if _, err := neo.ReadAt(header, 0); err != nil || !bytes.Equal(header[:4], []byte("NEO\x01")) {
		return nil, errors.New("not a .neo cartridge (version 1)")
	}
	need := int64(neoGeoHeaderSize)
	for i := 4; i < 28; i += 4 {
		need += int64(binary.LittleEndian.Uint32(header[i:]))
	}
	if info.Size() < need {
		return nil, errors.New(".neo cartridge is shorter than its header says")
	}

	mvs := true
	system, err := openNeoGeoBIOS(biosDir, neoGeoMVSSystem, 128<<10)
	if errors.Is(err, os.ErrNotExist) {
		mvs = false
		system, err = openNeoGeoBIOS(biosDir, neoGeoAESSystem, 128<<10)
	}
	if err != nil {
		return nil, err
	}
	image.files = append(image.files, system)
	// Newer MAME sets carry a 128 KiB LO whose first 64 KiB is the ROM;
	// Main_MiSTer reads only those.
	lo, err := openNeoGeoBIOS(biosDir, neoGeoLO, 64<<10, 128<<10)
	if err != nil {
		return nil, err
	}
	image.files = append(image.files, lo)
	sfix, err := openNeoGeoBIOS(biosDir, neoGeoSFIX, 128<<10)
	if errors.Is(err, os.ErrNotExist) {
		sfix, err = openNeoGeoBIOS(biosDir, neoGeoOldSFIX, 128<<10)
	}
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
	binary.LittleEndian.PutUint32(head[24:], uint32(need))
	image.Size = int64(len(head)) + (128+64+128)<<10 + need
	reader := func() io.Reader {
		return io.MultiReader(bytes.NewReader(head), io.NewSectionReader(system, 0, 128<<10),
			io.NewSectionReader(lo, 0, 64<<10), io.NewSectionReader(sfix, 0, 128<<10), io.NewSectionReader(neo, 0, need))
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

// openNeoGeoBIOS opens one BIOS file of a size Main_MiSTer accepts; the
// first size bytes are the ROM. A missing file keeps os.ErrNotExist, so the
// caller can fall back to another name.
func openNeoGeoBIOS(dir, name string, size int64, larger ...int64) (*os.File, error) {
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	ok := err == nil && info.Mode().IsRegular() && info.Size() == size
	for _, other := range larger {
		ok = ok || (err == nil && info.Mode().IsRegular() && info.Size() == other)
	}
	if !ok {
		return nil, errors.Join(fmt.Errorf("Neo Geo BIOS %s must be a %d KiB file", name, size>>10), f.Close())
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
