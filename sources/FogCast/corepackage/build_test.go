package corepackage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func sampleFormat2Descriptor(payload []byte) Descriptor {
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])
	recipeSum := sha256.Sum256([]byte("recipe-v1"))
	return Descriptor{
		Format: 2,
		Core: Core{
			ID:          "mister.gameboy",
			Name:        "MiSTer Game Boy",
			Description: "DE10-Nano upstream cartridge trial \"quoted\" \\backslash",
			Version:     "2026.6.3",
			System:      "gb",
		},
		Target: Target{
			Platform:           "de10_nano",
			Device:             "5CSEBA6U23I7",
			ProgrammingProfile: "mister-gameboy-v1",
		},
		Payload: Payload{
			File:   "core.rbf",
			Size:   int64(len(payload)),
			SHA256: hexSum,
		},
		ABI: Contract{
			ID:    "fes.application",
			Major: 1,
			Minor: 0,
		},
		Interfaces: []Interface{
			{ID: "fes.audio.pcm-s16-stereo-48k", Major: 1, Minor: 0, Required: true},
			{ID: "fes.gamepad", Major: 1, Minor: 0, Required: true},
			{ID: "fes.media.blob", Major: 1, Minor: 0, Required: true},
		},
		Build: Build{
			ID:           hexSum[:32],
			Repository:   "https://github.com/MiSTer-devel/Gameboy_MiSTer",
			Revision:     "fcc79c8772bb5d29996f6ebf6947b1809acd4732",
			RecipeSHA256: hex.EncodeToString(recipeSum[:]),
			Toolchain:    "upstream published RBF 2026.6.3",
		},
	}
}

func TestBuildFormat2ArchiveRoundTripAndDeterminism(t *testing.T) {
	payload := bytes.Repeat([]byte{0x5a, 0xa5, 0x12, 0x34}, 512)
	desc := sampleFormat2Descriptor(payload)

	archive1, ins1, err := BuildFormat2Archive(desc, payload)
	if err != nil {
		t.Fatalf("BuildFormat2Archive: %v", err)
	}

	// Auto-populated Payload fields must produce identical output.
	autoDesc := desc
	autoDesc.Payload = Payload{}
	archive2, ins2, err := BuildFormat2Archive(autoDesc, payload)
	if err != nil {
		t.Fatalf("BuildFormat2Archive(auto): %v", err)
	}
	if !bytes.Equal(archive1, archive2) {
		t.Fatal("BuildFormat2Archive was not deterministic")
	}
	if !reflect.DeepEqual(ins1, ins2) {
		t.Fatalf("inspections differ: %#v vs %#v", ins1, ins2)
	}

	retained, err := RetainArchive(context.Background(), int64(len(archive1)), bytes.NewReader(archive1))
	if err != nil {
		t.Fatalf("RetainArchive: %v", err)
	}
	if !reflect.DeepEqual(retained.Inspection(), ins1) {
		t.Fatalf("RetainArchive inspection mismatch: %#v vs %#v", retained.Inspection(), ins1)
	}

	store, err := NewStore(filepath.Join(t.TempDir(), "store"))
	if err != nil {
		t.Fatal(err)
	}
	imported, created, err := store.Import(context.Background(), int64(len(archive1)), bytes.NewReader(archive1))
	if err != nil || !created {
		t.Fatalf("Store.Import = %v, %v", created, err)
	}
	if !reflect.DeepEqual(imported, ins1) {
		t.Fatalf("imported inspection mismatch: %#v vs %#v", imported, ins1)
	}
}

func TestBuildFormat2ArchiveEmptyInterfaces(t *testing.T) {
	payload := []byte("rbf-bytes")
	desc := sampleFormat2Descriptor(payload)
	desc.Interfaces = nil
	manifest, err := EncodeFormat2Manifest(desc)
	if err != nil {
		t.Fatalf("EncodeFormat2Manifest: %v", err)
	}
	if !strings.Contains(string(manifest), "interfaces = []\n") {
		t.Fatalf("expected empty interfaces line in:\n%s", manifest)
	}
	if _, _, err := BuildFormat2Archive(desc, payload); err != nil {
		t.Fatalf("BuildFormat2Archive(empty interfaces): %v", err)
	}
}

func TestBuildFormat2ArchiveRejectsInvalidInputs(t *testing.T) {
	payload := []byte("rbf-bytes")
	cases := []struct {
		name    string
		payload []byte
		mutate  func(*Descriptor)
	}{
		{
			name:    "empty-payload",
			payload: nil,
			mutate:  func(*Descriptor) {},
		},
		{
			name:    "wrong-format",
			payload: payload,
			mutate:  func(d *Descriptor) { d.Format = 3 },
		},
		{
			name:    "mismatched-size",
			payload: payload,
			mutate:  func(d *Descriptor) { d.Payload.Size = 999 },
		},
		{
			name:    "mismatched-sha256",
			payload: payload,
			mutate:  func(d *Descriptor) { d.Payload.SHA256 = strings.Repeat("0", 64) },
		},
		{
			name:    "bad-repository",
			payload: payload,
			mutate:  func(d *Descriptor) { d.Build.Repository = "http://insecure.example/repo" },
		},
		{
			name:    "bad-revision",
			payload: payload,
			mutate:  func(d *Descriptor) { d.Build.Revision = "not-a-git-sha" },
		},
		{
			name:    "bad-semver",
			payload: payload,
			mutate:  func(d *Descriptor) { d.Core.Version = "2026.06.03" },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := sampleFormat2Descriptor(payload)
			tc.mutate(&d)
			if _, _, err := BuildFormat2Archive(d, tc.payload); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}
