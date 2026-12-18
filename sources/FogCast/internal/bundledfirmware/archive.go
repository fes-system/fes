package bundledfirmware

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
)

// An object travels through the catalog as one archive: a plain tar of its
// directory (manifest.json, the image and any licence text), so a kit
// unpacks it into the same layout a bundle ships and reads it with the same
// checks.

// MaxArchiveBytes bounds an object's archive: the largest manifest, image
// and licence text plus tar headers.
const MaxArchiveBytes = maxManifestBytes + maxImageBytes + maxLicenceBytes + 8<<10

// LoadDir reads one object directory, named by its id.
func LoadDir(dir string) (Firmware, error) {
	return loadOne(dir, filepath.Base(dir))
}

// Archive packs fw as a deterministic tar: the manifest, then the image,
// then the licence text when it has one.
func Archive(fw Firmware) ([]byte, error) {
	if err := fw.Validate(); err != nil {
		return nil, err
	}
	manifest, err := json.MarshalIndent(fw.Manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	files := []struct {
		name string
		data []byte
	}{{ManifestName, append(manifest, '\n')}, {fw.File, fw.Image}}
	if fw.LicenceFile != "" {
		files = append(files, struct {
			name string
			data []byte
		}{fw.LicenceFile, []byte(fw.LicenceText)})
	}
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, f := range files {
		hdr := &tar.Header{Typeflag: tar.TypeReg, Name: f.name, Mode: 0o644, Size: int64(len(f.data)), ModTime: time.Unix(0, 0), Format: tar.FormatUSTAR}
		if err := w.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if _, err := w.Write(f.data); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Extract unpacks an archive into dir, which must not exist yet, and reads
// it back as an object whose id is dir's name. The archive may hold only
// plain files with simple names: the manifest, the image and the licence
// text. On any error dir is removed.
func Extract(data []byte, dir string) (fw Firmware, err error) {
	if int64(len(data)) > MaxArchiveBytes {
		return Firmware{}, errors.New("archive is too large")
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return Firmware{}, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
		}
	}()
	r := tar.NewReader(bytes.NewReader(data))
	seen := map[string]bool{}
	for {
		hdr, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Firmware{}, fmt.Errorf("read archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg || !fileRE.MatchString(hdr.Name) || seen[hdr.Name] || len(seen) == 3 {
			return Firmware{}, fmt.Errorf("archive member %q is not allowed", hdr.Name)
		}
		limit := int64(maxImageBytes)
		if hdr.Name == ManifestName {
			limit = maxManifestBytes
		}
		if hdr.Size < 0 || hdr.Size > limit {
			return Firmware{}, fmt.Errorf("archive member %q is too large", hdr.Name)
		}
		seen[hdr.Name] = true
		body, err := io.ReadAll(io.LimitReader(r, hdr.Size+1))
		if err != nil || int64(len(body)) != hdr.Size {
			return Firmware{}, fmt.Errorf("read archive member %q: %v", hdr.Name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, hdr.Name), body, 0o644); err != nil {
			return Firmware{}, err
		}
	}
	fw, err = LoadDir(dir)
	if err != nil {
		return Firmware{}, err
	}
	// Every file the archive held is one the manifest names.
	if len(seen) != 2+boolInt(fw.LicenceFile != "") {
		return Firmware{}, errors.New("archive holds files its manifest does not name")
	}
	return fw, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Entry is the catalog entry for fw, whose archive is at url.
func Entry(fw Firmware, url, sha256 string, size int64) corecatalog.FirmwareV2 {
	return corecatalog.FirmwareV2{
		ID: fw.ID, Kind: fw.Kind, Name: fw.Name, Version: fw.Version, CoreID: fw.CoreID, ROMID: fw.ROMID,
		Licence: fw.Licence, LicenceName: fw.LicenceName, URL: url, SHA256: sha256, Size: size,
	}
}

// MatchesEntry says whether m is the object entry describes: everything
// the entry repeats from the manifest must agree.
func (m Manifest) MatchesEntry(entry corecatalog.FirmwareV2) error {
	got := Entry(Firmware{Manifest: m}, entry.URL, entry.SHA256, entry.Size)
	if got != entry {
		return fmt.Errorf("archive manifest for %s does not match its catalog entry", entry.ID)
	}
	return nil
}
