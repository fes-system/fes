// Package startergame reads the free games the catalog offers as a
// system's starter games. Each is an object directory, as bundled firmware
// is: manifest.json, the game file and its licence text. The catalog serves
// it as one archive (internal/objectarchive); a kit unpacks it, puts the game
// in the system's games folder and keeps the manifest and licence beside it.
package startergame

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/objectarchive"
)

// Format is the only manifest format this package reads.
const Format = 1

// ManifestName is the manifest file in each object directory.
const ManifestName = "manifest.json"

const (
	maxManifestBytes = 64 << 10
	// MaxGameBytes bounds a game file.
	MaxGameBytes    = 8 << 20
	maxLicenceBytes = 128 << 10
)

// MaxArchiveBytes bounds an object's archive.
const MaxArchiveBytes = corecatalog.MaxStarterGameArchive

var (
	idRE     = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,63}$`)
	systemRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	digestRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Location is a pinned download: where the game or its source came from.
type Location struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

// Manifest describes one starter game.
type Manifest struct {
	Format  int    `json:"format"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version"`
	// System is the FES system id the game is for, such as "nes".
	System string `json:"system"`
	Author string `json:"author"`
	File   string `json:"file"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	// Licence is an SPDX expression; it must allow selling the game with
	// the kit, so no NonCommercial terms.
	Licence     string `json:"licence"`
	LicenceName string `json:"licence_name"`
	// LicenceFile is the licence text shipped beside the game. Every
	// starter game has one.
	LicenceFile string `json:"licence_file"`
	// Notice is the copyright lines, shown with the game.
	Notice  string     `json:"notice"`
	Origins []Location `json:"origins"`
	// Sources are the game's source archives. GPL-family games need them.
	Sources []Location `json:"sources,omitempty"`
}

// Game is a validated object: its manifest, game file and licence text.
type Game struct {
	Manifest
	Data        []byte
	LicenceText string
}

// Validate checks every field a kit needs to install and credit the game.
func (m Manifest) Validate() error {
	var missing []string
	for _, field := range []struct{ name, value string }{
		{"name", m.Name}, {"version", m.Version}, {"system", m.System}, {"author", m.Author},
		{"licence", m.Licence}, {"licence_name", m.LicenceName}, {"licence_file", m.LicenceFile}, {"notice", m.Notice},
	} {
		if strings.TrimSpace(field.value) == "" {
			missing = append(missing, field.name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("manifest is missing %s", strings.Join(missing, ", "))
	}
	switch {
	case m.Format != Format:
		return fmt.Errorf("manifest format %d is not %d", m.Format, Format)
	case !idRE.MatchString(m.ID):
		return fmt.Errorf("manifest id %q is invalid", m.ID)
	case !systemRE.MatchString(m.System):
		return fmt.Errorf("system %q is invalid", m.System)
	case !objectarchive.NameRE.MatchString(m.File) || m.File == ManifestName:
		return fmt.Errorf("game file %q is invalid", m.File)
	case !objectarchive.NameRE.MatchString(m.LicenceFile) || m.LicenceFile == ManifestName || m.LicenceFile == m.File:
		return fmt.Errorf("licence file %q is invalid", m.LicenceFile)
	case m.Size < 1 || m.Size > MaxGameBytes:
		return fmt.Errorf("game size %d is out of range", m.Size)
	case !digestRE.MatchString(m.SHA256):
		return errors.New("game sha256 is invalid")
	case len(m.Origins) == 0:
		return errors.New("manifest is missing origins")
	case strings.Contains(strings.ToUpper(m.Licence), "-NC"):
		return fmt.Errorf("licence %s does not allow selling the game with a kit", m.Licence)
	case strings.Contains(m.Licence, "GPL") && len(m.Sources) == 0:
		return fmt.Errorf("a %s game needs its source archives", m.Licence)
	}
	for _, list := range []struct {
		name string
		locs []Location
	}{{"origin", m.Origins}, {"source", m.Sources}} {
		for _, l := range list.locs {
			if !strings.HasPrefix(l.URL, "https://") || strings.ContainsAny(l.URL, " \r\n") {
				return fmt.Errorf("%s url must be https", list.name)
			}
			if !digestRE.MatchString(l.SHA256) {
				return fmt.Errorf("%s sha256 is invalid", list.name)
			}
		}
	}
	return nil
}

// LoadDir reads one object directory, named by its id.
func LoadDir(dir string) (Game, error) {
	raw, err := readRegular(filepath.Join(dir, ManifestName), maxManifestBytes)
	if err != nil {
		return Game{}, err
	}
	var m Manifest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&m); err != nil {
		return Game{}, fmt.Errorf("decode manifest: %w", err)
	}
	if decoder.More() {
		return Game{}, errors.New("manifest has trailing data")
	}
	if m.ID != filepath.Base(dir) {
		return Game{}, fmt.Errorf("manifest id %q differs from its directory", m.ID)
	}
	if err := m.Validate(); err != nil {
		return Game{}, err
	}
	data, err := readRegular(filepath.Join(dir, m.File), MaxGameBytes)
	if err != nil {
		return Game{}, err
	}
	if int64(len(data)) != m.Size {
		return Game{}, fmt.Errorf("%s is %d bytes, manifest says %d", m.File, len(data), m.Size)
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != m.SHA256 {
		return Game{}, fmt.Errorf("%s failed its SHA-256 check", m.File)
	}
	text, err := readRegular(filepath.Join(dir, m.LicenceFile), maxLicenceBytes)
	if err != nil {
		return Game{}, err
	}
	return Game{Manifest: m, Data: data, LicenceText: string(text)}, nil
}

// Archive packs g as a deterministic tar: the manifest, the game file, then
// the licence text.
func Archive(g Game) ([]byte, error) {
	if err := g.Validate(); err != nil {
		return nil, err
	}
	manifest, err := json.MarshalIndent(g.Manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	return objectarchive.Pack([]objectarchive.File{
		{Name: ManifestName, Data: append(manifest, '\n')},
		{Name: g.File, Data: g.Data},
		{Name: g.LicenceFile, Data: []byte(g.LicenceText)},
	})
}

// Extract unpacks an archive into dir, which must not exist yet, and reads
// it back as the object whose id is dir's name. On any error dir is removed.
func Extract(data []byte, dir string) (g Game, err error) {
	names, err := objectarchive.Extract(data, dir, objectarchive.Limits{
		Total: MaxArchiveBytes, Members: 3,
		Member: func(name string) int64 {
			if name == ManifestName {
				return maxManifestBytes
			}
			return MaxGameBytes
		},
	})
	if err != nil {
		return Game{}, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
		}
	}()
	if g, err = LoadDir(dir); err != nil {
		return Game{}, err
	}
	if len(names) != 3 {
		return Game{}, errors.New("archive holds files its manifest does not name")
	}
	return g, nil
}

// Entry is the catalog entry for g, whose archive is at url.
func Entry(g Game, url, sha256 string, size int64) corecatalog.StarterGameV2 {
	return corecatalog.StarterGameV2{
		ID: g.ID, Name: g.Name, Version: g.Version, System: g.System, Author: g.Author,
		Licence: g.Licence, LicenceName: g.LicenceName, URL: url, SHA256: sha256, Size: size,
	}
}

// MatchesEntry says whether m is the game entry describes.
func (m Manifest) MatchesEntry(entry corecatalog.StarterGameV2) error {
	if Entry(Game{Manifest: m}, entry.URL, entry.SHA256, entry.Size) != entry {
		return fmt.Errorf("archive manifest for %s does not match its catalog entry", entry.ID)
	}
	return nil
}

func readRegular(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", filepath.Base(path), limit)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", filepath.Base(path), limit)
	}
	return data, nil
}

// ValidID says whether id can name a starter game.
func ValidID(id string) bool { return idRE.MatchString(id) }
