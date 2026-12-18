package startergame

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/objectarchive"
)

func testManifest(id string, data []byte) Manifest {
	pin := Location{URL: "https://example.org/thwaite-0.04.zip", SHA256: strings.Repeat("c", 64)}
	return Manifest{
		Format: Format, ID: id, Name: "Thwaite", Version: "0.04", System: "nes", Author: "Damian Yerrick",
		File: "thwaite.nes", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data)),
		Licence: "GPL-3.0-or-later", LicenceName: "GNU General Public License v3 or later", LicenceFile: "COPYING",
		Notice: "Copyright 2011 Damian Yerrick", Origins: []Location{pin}, Sources: []Location{pin},
	}
}

func writeObject(t *testing.T, root string, m Manifest, data []byte) string {
	t.Helper()
	dir := filepath.Join(root, m.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(m)
	for name, body := range map[string][]byte{ManifestName: raw, m.File: data, m.LicenceFile: []byte("GPL text")} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestArchiveRoundTripsAGame(t *testing.T) {
	data := bytes.Repeat([]byte{0x4e}, 512)
	g, err := LoadDir(writeObject(t, t.TempDir(), testManifest("thwaite", data), data))
	if err != nil {
		t.Fatal(err)
	}
	packed, err := Archive(g)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := Archive(g); !bytes.Equal(packed, again) {
		t.Fatal("archive is not deterministic")
	}
	got, err := Extract(packed, filepath.Join(t.TempDir(), "thwaite"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, g) {
		t.Fatalf("round trip changed the game: %+v", got.Manifest)
	}
	entry := Entry(g, "blobs/x.tar", strings.Repeat("a", 64), int64(len(packed)))
	if err := got.MatchesEntry(entry); err != nil {
		t.Fatal(err)
	}
	entry.System = "sms"
	if got.MatchesEntry(entry) == nil {
		t.Fatal("a mismatched entry matched")
	}
}

func TestManifestRefusesUnsellableOrSourcelessGames(t *testing.T) {
	data := []byte("game")
	cases := map[string]func(*Manifest){
		"non-commercial":  func(m *Manifest) { m.Licence = "CC-BY-NC-SA-4.0"; m.Sources = nil },
		"gpl no source":   func(m *Manifest) { m.Sources = nil },
		"no licence file": func(m *Manifest) { m.LicenceFile = "" },
		"no author":       func(m *Manifest) { m.Author = "" },
		"bad system":      func(m *Manifest) { m.System = "NES" },
		"http origin":     func(m *Manifest) { m.Origins[0].URL = "http://example.org/x" },
	}
	for name, edit := range cases {
		m := testManifest("thwaite", data)
		m.Origins = append([]Location(nil), m.Origins...)
		edit(&m)
		if m.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	m := testManifest("cheman", data)
	m.Licence, m.Sources = "CC0-1.0", nil
	if err := m.Validate(); err != nil {
		t.Fatalf("CC0 game without sources refused: %v", err)
	}
}

func TestExtractRefusesExtraOrMissingMembers(t *testing.T) {
	data := []byte("game")
	m := testManifest("thwaite", data)
	raw, _ := json.Marshal(m)
	cases := map[string][]objectarchive.File{
		"extra file":   {{Name: ManifestName, Data: raw}, {Name: m.File, Data: data}, {Name: "notes.txt", Data: []byte("x")}},
		"no licence":   {{Name: ManifestName, Data: raw}, {Name: m.File, Data: data}},
		"wrong digest": {{Name: ManifestName, Data: raw}, {Name: m.File, Data: []byte("gamf")}, {Name: m.LicenceFile, Data: []byte("x")}},
	}
	for name, files := range cases {
		packed, err := objectarchive.Pack(files)
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(t.TempDir(), "thwaite")
		if _, err := Extract(packed, dir); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%s: left %s behind", name, dir)
		}
	}
}
