package bundledfirmware

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/objectarchive"
)

// An object travels through the catalog as one archive: a plain tar of its
// directory (manifest.json, the image and any licence text), so a kit
// unpacks it into the same layout a bundle ships and reads it with the same
// checks.

// MaxArchiveBytes bounds an object's archive: the largest manifest, image
// (or SoundFont bank) and licence text plus tar headers.
const MaxArchiveBytes = maxManifestBytes + maxSoundFontBytes + maxLicenceBytes + 8<<10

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
	files := []objectarchive.File{{Name: ManifestName, Data: append(manifest, '\n')}, {Name: fw.File, Data: fw.Image}}
	if fw.LicenceFile != "" {
		files = append(files, objectarchive.File{Name: fw.LicenceFile, Data: []byte(fw.LicenceText)})
	}
	return objectarchive.Pack(files)
}

// Extract unpacks an archive into dir, which must not exist yet, and reads
// it back as an object whose id is dir's name. The archive may hold only
// plain files with simple names: the manifest, the image and the licence
// text. On any error dir is removed.
func Extract(data []byte, dir string) (fw Firmware, err error) {
	names, err := objectarchive.Extract(data, dir, objectarchive.Limits{
		Total: MaxArchiveBytes, Members: 3,
		Member: func(name string) int64 {
			if name == ManifestName {
				return maxManifestBytes
			}
			return maxSoundFontBytes
		},
	})
	if err != nil {
		return Firmware{}, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
		}
	}()
	fw, err = LoadDir(dir)
	if err != nil {
		return Firmware{}, err
	}
	// Every file the archive held is one the manifest names.
	want := 2
	if fw.LicenceFile != "" {
		want = 3
	}
	if len(names) != want {
		return Firmware{}, errors.New("archive holds files its manifest does not name")
	}
	return fw, nil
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
