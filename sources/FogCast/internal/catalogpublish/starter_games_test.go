package catalogpublish

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/startergame"
)

func writeStarterGameObject(t *testing.T, root, id string) startergame.Manifest {
	t.Helper()
	data := bytes.Repeat([]byte(id[:1]), 4096)
	sum := sha256.Sum256(data)
	pin := startergame.Location{URL: "https://example.invalid/game.zip", SHA256: strings.Repeat("d", 64)}
	m := startergame.Manifest{
		Format: startergame.Format, ID: id, Name: "Test game", Version: "1.0", System: "nes", Author: "Someone",
		File: id + ".nes", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:]),
		Licence: "GPL-3.0-or-later", LicenceName: "GNU General Public License v3 or later", LicenceFile: "COPYING",
		Notice: "Copyright Someone", Origins: []startergame.Location{pin}, Sources: []startergame.Location{pin},
	}
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(m)
	for name, body := range map[string][]byte{startergame.ManifestName: raw, m.File: data, "COPYING": []byte("licence")} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func TestPublishStarterGamesAsArchives(t *testing.T) {
	dir := t.TempDir()
	writeStarterGameObject(t, filepath.Join(dir, "staged"), "thwaite")
	writeStarterGameObject(t, filepath.Join(dir, "staged"), "concentration-room")
	res, pub, err := publishOSImages(t, dir, "[[starter_games]]\ndir = \"staged/thwaite\"\n\n[[starter_games]]\ndir = \"staged/concentration-room\"\n")
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	got := res.Index.StarterGames
	if len(got) != 2 || got[0].ID != "concentration-room" || got[1].System != "nes" {
		t.Fatalf("starter games = %+v", got)
	}
	feed := filepath.Join(dir, "feed")
	raw, err := os.ReadFile(filepath.Join(feed, filepath.FromSlash(got[1].URL)))
	if err != nil {
		t.Fatal(err)
	}
	if g, err := startergame.Extract(raw, filepath.Join(t.TempDir(), "thwaite")); err != nil || g.MatchesEntry(got[1]) != nil {
		t.Fatalf("archive: %v", err)
	}
	if _, err := Verify(context.Background(), VerifyOptions{Dir: feed, PublicKey: pub, Channel: "nightly", CheckBlobs: true}); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestPublishRefusesANonCommercialStarterGame(t *testing.T) {
	dir := t.TempDir()
	m := writeStarterGameObject(t, filepath.Join(dir, "staged"), "nova")
	m.Licence = "CC-BY-NC-SA-4.0"
	raw, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(dir, "staged", "nova", startergame.ManifestName), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := publishOSImages(t, dir, "[[starter_games]]\ndir = \"staged/nova\"\n"); err == nil {
		t.Fatal("Publish accepted a NonCommercial game")
	}
}
