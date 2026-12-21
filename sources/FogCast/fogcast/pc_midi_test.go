package fogcast

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"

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
	if err := svc.prepareLaunchMidi(context.Background(), client, &b); err != nil {
		t.Fatal(err)
	}
	if b.MidiEnabled == nil || !*b.MidiEnabled || b.SoundFont == nil || b.SoundFont.SHA256 != sha || client.uploads != 1 {
		t.Fatalf("first launch = %+v uploads=%d", b, client.uploads)
	}
	// Second launch sees staged copy on kit and does not re-upload.
	if err := svc.prepareLaunchMidi(context.Background(), client, &b); err != nil {
		t.Fatal(err)
	}
	if client.uploads != 1 || client.probes != 2 {
		t.Fatalf("second launch probes=%d uploads=%d", client.probes, client.uploads)
	}
	// Toggling off suppresses staging and sends MidiEnabled=false.
	svc.SetMidiEnabled(false)
	if err := svc.prepareLaunchMidi(context.Background(), client, &b); err != nil {
		t.Fatal(err)
	}
	if b.MidiEnabled == nil || *b.MidiEnabled || b.SoundFont != nil || client.uploads != 1 {
		t.Fatalf("disabled launch = %+v uploads=%d", b, client.uploads)
	}
}
