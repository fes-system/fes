package fogcast

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/bundledfirmware"
	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeSoundFontClient struct {
	staged  map[string][]byte
	probes  int
	uploads int
}

func (c *fakeSoundFontClient) SoundFont(_ context.Context, sha string) (protocol.SoundFontStatus, error) {
	c.probes++
	data, ok := c.staged[sha]
	if !ok {
		return protocol.SoundFontStatus{SHA256: sha}, nil
	}
	return protocol.SoundFontStatus{SHA256: sha, Size: int64(len(data)), Staged: true}, nil
}

func (c *fakeSoundFontClient) StageSoundFont(_ context.Context, sha string, _ int64, r io.Reader) (protocol.SoundFontStatus, error) {
	c.uploads++
	data, err := io.ReadAll(r)
	if err != nil {
		return protocol.SoundFontStatus{}, err
	}
	c.staged[sha] = data
	return protocol.SoundFontStatus{SHA256: sha, Size: int64(len(data)), Staged: true}, nil
}

func TestNormalizeMidiConfig(t *testing.T) {
	t.Parallel()
	cfg, err := normalizeMidi(nil)
	if err != nil || !cfg.Enabled || cfg.SoundFont != "" {
		t.Fatalf("nil = %+v %v", cfg, err)
	}
	off := false
	cfg, err = normalizeMidi(&fileMidi{SoundFont: "/opt/gm.sf2", Enabled: &off})
	if err != nil || cfg.Enabled || cfg.SoundFont != "/opt/gm.sf2" {
		t.Fatalf("explicit = %+v %v", cfg, err)
	}
	if _, err := normalizeMidi(&fileMidi{SoundFont: "relative.sf2"}); err == nil {
		t.Fatal("relative path accepted")
	}
}

func TestPrepareLaunchMidiStagesOnceAndCachesDigest(t *testing.T) {
	t.Parallel()
	sfData := append([]byte("RIFF\x10\x00\x00\x00sfbk"), bytes.Repeat([]byte{0x42}, 16)...)
	sum := sha256.Sum256(sfData)
	sha := hex.EncodeToString(sum[:])
	sfPath := filepath.Join(t.TempDir(), "gm.sf2")
	if err := os.WriteFile(sfPath, sfData, 0o600); err != nil {
		t.Fatal(err)
	}
	svc := &Service{midiEnabled: true, midiSoundFont: sfPath}
	client := &fakeSoundFontClient{staged: map[string][]byte{}}

	var b protocol.LibraryMachineBinding
	if err := svc.prepareLaunchMidi(context.Background(), client, "fes.pc386", &b); err != nil {
		t.Fatal(err)
	}
	if b.MidiEnabled == nil || !*b.MidiEnabled || b.SoundFont == nil || b.SoundFont.SHA256 != sha || client.uploads != 1 {
		t.Fatalf("first launch = %+v uploads=%d", b, client.uploads)
	}
	// Second launch sees staged copy on kit and does not re-upload.
	if err := svc.prepareLaunchMidi(context.Background(), client, "fes.pc386", &b); err != nil {
		t.Fatal(err)
	}
	if client.uploads != 1 || client.probes != 2 {
		t.Fatalf("second launch probes=%d uploads=%d", client.probes, client.uploads)
	}
	// Toggling off suppresses staging and sends MidiEnabled=false.
	svc.SetMidiEnabled(false)
	if err := svc.prepareLaunchMidi(context.Background(), client, "fes.pc386", &b); err != nil {
		t.Fatal(err)
	}
	if b.MidiEnabled == nil || *b.MidiEnabled || b.SoundFont != nil || client.uploads != 1 {
		t.Fatalf("disabled launch = %+v uploads=%d", b, client.uploads)
	}
}

type fakeCoreMediaStore struct {
	serviceCatalog
	items map[string][]byte
}

func (f *fakeCoreMediaStore) ImportCoreMediaStream(_ context.Context, size int64, r io.Reader) (catalog.CoreMedia, bool, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return catalog.CoreMedia{}, false, err
	}
	sum := sha256.Sum256(data)
	id := hex.EncodeToString(sum[:])
	f.items[id] = data
	return catalog.CoreMedia{MediaID: id, Size: size}, true, nil
}

func (f *fakeCoreMediaStore) CoreMediaInfo(_ context.Context, id string) (catalog.CoreMedia, error) {
	data, ok := f.items[id]
	if !ok {
		return catalog.CoreMedia{}, os.ErrNotExist
	}
	return catalog.CoreMedia{MediaID: id, Size: int64(len(data))}, nil
}

func (f *fakeCoreMediaStore) OpenCoreMedia(_ context.Context, id string) (catalog.CoreMedia, io.ReadCloser, error) {
	data, ok := f.items[id]
	if !ok {
		return catalog.CoreMedia{}, nil, os.ErrNotExist
	}
	return catalog.CoreMedia{MediaID: id, Size: int64(len(data))}, io.NopCloser(bytes.NewReader(data)), nil
}

func (f *fakeCoreMediaStore) CreateCoreMediaEntry(context.Context, string, string, string, []catalog.SlotMedia) (catalog.CoreEntry, error) {
	return catalog.CoreEntry{}, nil
}

func (f *fakeCoreMediaStore) SelectCoreEntryMedia(context.Context, string, string, uint8, string, string, string) (catalog.CoreEntry, error) {
	return catalog.CoreEntry{}, nil
}

func writeTestSoundFont(t *testing.T, root, id string, data []byte) string {
	t.Helper()
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	manifest := fmt.Sprintf(`{"format":2,"kind":"soundfont","id":%q,"name":"TimGM6mb","version":"1.3","core_id":"fes.pc386","file":"TimGM6mb.sf2","size":%d,"sha256":%q,"licence":"GPL-2.0-only","licence_name":"GNU General Public License v2","notice":"Free.","origins":[{"url":"https://example.invalid/sf.tar.gz","sha256":%q}]}`,
		id, len(data), sum, strings.Repeat("a", 64))
	if err := os.WriteFile(filepath.Join(dir, bundledfirmware.ManifestName), []byte(manifest), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "TimGM6mb.sf2"), data, 0o444); err != nil {
		t.Fatal(err)
	}
	return sum
}

func TestPrepareLaunchMidiFallsBackToBundledAndCatalogSoundFont(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	bundledDir := t.TempDir()
	catalogDir := t.TempDir()
	bundledData := append([]byte("RIFF\x10\x00\x00\x00sfbk"), bytes.Repeat([]byte{0x11}, 16)...)
	catalogData := append([]byte("RIFF\x10\x00\x00\x00sfbk"), bytes.Repeat([]byte{0x22}, 16)...)
	bundledSHA := writeTestSoundFont(t, bundledDir, "timgm6mb", bundledData)
	catalogSHA := writeTestSoundFont(t, catalogDir, "timgm6mb", catalogData)

	store := &fakeCoreMediaStore{items: map[string][]byte{}}
	svc := &Service{catalog: store, midiEnabled: true}
	svc.LoadFirmware(ctx, bundledDir, "")
	client := &fakeSoundFontClient{staged: map[string][]byte{}}

	var b protocol.LibraryMachineBinding
	if err := svc.prepareLaunchMidi(ctx, client, "fes.pc386", &b); err != nil {
		t.Fatal(err)
	}
	if b.SoundFont == nil || b.SoundFont.SHA256 != bundledSHA || client.uploads != 1 {
		t.Fatalf("bundled launch = %+v uploads=%d", b.SoundFont, client.uploads)
	}
	// Non-fes.pc386 core falls back to the sole host bundled SoundFont.
	var altB protocol.LibraryMachineBinding
	if err := svc.prepareLaunchMidi(ctx, client, "org.pc-compat", &altB); err != nil {
		t.Fatal(err)
	}
	if altB.SoundFont == nil || altB.SoundFont.SHA256 != bundledSHA {
		t.Fatalf("fallback launch for alt core = %+v, want %s", altB.SoundFont, bundledSHA)
	}
	// Catalog SoundFont overrides bundled SoundFont.
	svc.LoadFirmware(ctx, bundledDir, catalogDir)
	if err := svc.prepareLaunchMidi(ctx, client, "fes.pc386", &b); err != nil {
		t.Fatal(err)
	}
	if b.SoundFont == nil || b.SoundFont.SHA256 != catalogSHA || client.uploads != 2 {
		t.Fatalf("catalog launch = %+v uploads=%d", b.SoundFont, client.uploads)
	}
	// Explicit [midi].soundfont overrides both bundled and catalog SoundFonts.
	explicitData := append([]byte("RIFF\x10\x00\x00\x00sfbk"), bytes.Repeat([]byte{0x33}, 16)...)
	explicitSum := sha256.Sum256(explicitData)
	explicitSHA := hex.EncodeToString(explicitSum[:])
	explicitPath := filepath.Join(t.TempDir(), "custom.sf2")
	if err := os.WriteFile(explicitPath, explicitData, 0o600); err != nil {
		t.Fatal(err)
	}
	svc.midiSoundFont = explicitPath
	if err := svc.prepareLaunchMidi(ctx, client, "fes.pc386", &b); err != nil {
		t.Fatal(err)
	}
	if b.SoundFont == nil || b.SoundFont.SHA256 != explicitSHA || client.uploads != 3 {
		t.Fatalf("explicit launch = %+v uploads=%d", b.SoundFont, client.uploads)
	}
	// Disabling MIDI suppresses staging.
	svc.midiSoundFont = ""
	svc.SetMidiEnabled(false)
	if err := svc.prepareLaunchMidi(ctx, client, "fes.pc386", &b); err != nil {
		t.Fatal(err)
	}
	if b.MidiEnabled == nil || *b.MidiEnabled || b.SoundFont != nil || client.uploads != 3 {
		t.Fatalf("disabled launch = %+v uploads=%d", b, client.uploads)
	}
	// Listed in BundledFirmware with Catalog=true for the overriding catalog copy.
	list, err := svc.BundledFirmware(ctx)
	if err != nil || len(list.SoundFonts) != 1 || !list.SoundFonts[0].Catalog || list.SoundFonts[0].MediaID != catalogSHA {
		t.Fatalf("BundledFirmware soundfonts = %+v err=%v", list.SoundFonts, err)
	}
}
