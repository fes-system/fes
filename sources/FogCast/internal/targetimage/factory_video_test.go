package targetimage

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/corepackage"
)

// Python's catalog and core-dev admission tests consume these same cases.
func TestFactoryVideoShellSharedVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/factory-video-shells.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name       string                 `json:"name"`
		Descriptor corepackage.Descriptor `json:"descriptor"`
		Expect     string                 `json:"expect"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("empty shared profile vector")
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			got, err := factoryVideoShellProfile(tc.Descriptor)
			if tc.Expect == "error" {
				if err == nil {
					t.Fatalf("accepted unsupported profile %q", got)
				}
				return
			}
			if err != nil || got != tc.Expect {
				t.Fatalf("profile = %q, %v; want %q", got, err, tc.Expect)
			}
		})
	}
}

func TestFactoryVideoRejectsUnsupportedMarkedPackage(t *testing.T) {
	base, _, _ := packageSelectionFixtureForCore(t, "fes.atari-st")
	manifestPath := filepath.Join(base, "manifest.toml")
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	// This is a valid package descriptor with an unsupported video version.
	manifest = append(manifest, []byte("\n[[interfaces]]\nid = 'fes.fabric.video.raster-rgb888'\nmajor = 2\nminor = 0\nrequired = false\n")...)
	if err := os.Chmod(manifestPath, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, manifest, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(manifestPath, 0o444); err != nil {
		t.Fatal(err)
	}
	inspection, err := corepackage.InspectPackage(base)
	if err != nil {
		t.Fatal(err)
	}
	packages := filepath.Join(t.TempDir(), "core-packages")
	if err := os.Mkdir(packages, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}
	selected := filepath.Join(packages, inspection.PackageID)
	if err := os.Rename(base, selected); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(selected, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = removePath(packages) })
	_, err = InspectFactoryVideoParts(context.Background(), "", packages)
	if err == nil || !strings.Contains(err.Error(), "unsupported factory video shell profile") {
		t.Fatalf("unsupported marked package returned %v", err)
	}
}

func factoryVideoSelectionFixture(t *testing.T) (string, string) {
	t.Helper()
	base, _, _ := packageSelectionFixtureForCore(t, "fes.atari-st")
	read := func(name string) []byte {
		t.Helper()
		packed, err := os.Open("../../../misteross/expansion/testdata/rom/" + name + ".gz")
		if err != nil {
			t.Fatal(err)
		}
		defer packed.Close()
		reader, err := gzip.NewReader(packed)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		data, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	payload, mapping, firmware := read("blank.rbf"), read("map.json"), read("ramp.rom")
	digest := fmt.Sprintf("%x", sha256.Sum256(payload))
	manifest, err := os.ReadFile(filepath.Join(base, "manifest.toml"))
	if err != nil {
		t.Fatal(err)
	}
	old, err := corepackage.InspectPackage(base)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer("fes.simple-game", "fes.computer",
		fmt.Sprintf("source_size = %d", old.Descriptor.ROM.SourceSize), fmt.Sprintf("source_size = %d", len(firmware)),
		fmt.Sprintf("\nsize = %d", old.Descriptor.Payload.Size), fmt.Sprintf("\nsize = %d", len(payload)), old.Descriptor.Payload.SHA256, digest,
		fmt.Sprintf("\nsize = %d", old.Descriptor.ROM.Size), fmt.Sprintf("\nsize = %d", len(mapping)), old.Descriptor.ROM.SHA256, fmt.Sprintf("%x", sha256.Sum256(mapping)),
	).Replace(string(manifest))
	text += "\n[[interfaces]]\nid = 'fes.expansion.atari-st-bus'\nmajor = 1\nminor = 0\nrequired = false\n\n[[interfaces]]\nid = 'fes.fabric.video.raster-rgb888'\nmajor = 1\nminor = 0\nrequired = false\n"
	for name, data := range map[string][]byte{"manifest.toml": []byte(text), "core.rbf": payload, "rom-map.json": mapping} {
		_ = os.Chmod(filepath.Join(base, name), 0o644)
		if err := os.WriteFile(filepath.Join(base, name), data, 0o444); err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(filepath.Join(base, name), 0o444)
	}
	inspection, err := corepackage.InspectPackage(base)
	if err != nil {
		t.Fatal(err)
	}
	packages := filepath.Join(t.TempDir(), "core-packages")
	if err := os.Mkdir(packages, 0o755); err != nil {
		t.Fatal(err)
	}
	selected := filepath.Join(packages, inspection.PackageID)
	_ = os.Chmod(base, 0o755)
	if err := os.Rename(base, selected); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(selected, 0o555)
	root := filepath.Join(t.TempDir(), "core-video-parts")
	if err := os.MkdirAll(filepath.Join(root, inspection.PackageID), 0o755); err != nil {
		t.Fatal(err)
	}
	index := corepackage.FactoryVideoIndex{Version: 1, Packages: []corepackage.FactoryVideoPackage{{PackageID: inspection.PackageID}}}
	for i, profile := range []string{"direct", "scanlines"} {
		asset, err := expansion.NewAsset(expansion.Manifest{CartSHA256: digest, CartSize: int64(len(payload)), Device: expansion.Device, Format: 1, Map: expansion.AtariStVideoMap, RecipeSHA256: strings.Repeat(fmt.Sprintf("%x", i+1), 64), Revision: strings.Repeat("c", 40), ShellBuildID: inspection.Descriptor.Build.ID, ShellPackageID: inspection.PackageID, ShellSHA256: digest, Slot: expansion.VideoSlot, SlotMajor: 1}, payload)
		if err != nil {
			t.Fatal(err)
		}
		var archive bytes.Buffer
		if err := asset.Write(&archive); err != nil {
			t.Fatal(err)
		}
		ref := corepackage.FactoryVideoReference{Profile: profile, PartID: asset.ID, ArchivePath: inspection.PackageID + "/" + asset.ID + ".tar", ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(archive.Bytes())), ArchiveSize: int64(archive.Len())}
		index.Packages[0].Parts = append(index.Packages[0].Parts, ref)
		if err := os.WriteFile(filepath.Join(root, ref.ArchivePath), archive.Bytes(), 0o444); err != nil {
			t.Fatal(err)
		}
	}
	encoded, _ := json.Marshal(index)
	if err := os.WriteFile(filepath.Join(root, "index.json"), append(encoded, '\n'), 0o444); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(filepath.Join(root, inspection.PackageID), 0o555)
	_ = os.Chmod(root, 0o555)
	t.Cleanup(func() { _ = removePath(root); _ = removePath(packages) })
	return root, packages
}

func TestFactoryVideoSelectionCoverageAndCachePair(t *testing.T) {
	ctx := context.Background()
	root, packages := factoryVideoSelectionFixture(t)
	if _, err := InspectFactoryVideoParts(ctx, "", packages); err == nil {
		t.Fatal("marked shell admitted without video parts")
	}
	cache := t.TempDir()
	if err := PrepareFactoryVideoParts(ctx, root, packages, cache); err != nil {
		t.Fatal(err)
	}
	set, err := InspectFactoryVideoParts(ctx, filepath.Join(cache, "core-video-parts"), packages)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyFactoryVideoSelection(set, filepath.Join(cache, FactoryVideoSelectionName)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(FactoryVideoBuildInputs(set), "factory_video_1_profile=scanlines\n") {
		t.Fatal("missing part receipt")
	}
	t.Cleanup(func() { _ = removePath(filepath.Join(cache, "core-video-parts")) })
	// An invalid replacement cannot destroy either current cache component.
	_ = os.Chmod(filepath.Join(root, "index.json"), 0o644)
	if err := PrepareFactoryVideoParts(ctx, root, packages, cache); err == nil {
		t.Fatal("invalid source replaced cache")
	}
	if err := VerifyFactoryVideoSelection(set, filepath.Join(cache, FactoryVideoSelectionName)); err != nil {
		t.Fatal("cache changed after rejection", err)
	}
}

func TestFactoryVideoSelectionPublicationFailureRestoresPair(t *testing.T) {
	ctx := context.Background()
	root, packages := factoryVideoSelectionFixture(t)
	cache := t.TempDir()
	if err := PrepareFactoryVideoParts(ctx, root, packages, cache); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(cache, FactoryVideoSelectionName))
	if err != nil {
		t.Fatal(err)
	}
	if err := prepareFactoryVideoParts(ctx, root, packages, cache, func(from, to string) error {
		if filepath.Base(from) == "record" {
			return errors.New("injected record publication failure")
		}
		return os.Rename(from, to)
	}); err == nil {
		t.Fatal("injected publication succeeded")
	}
	set, err := InspectFactoryVideoParts(ctx, filepath.Join(cache, "core-video-parts"), packages)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, set.IndexBytes) {
		t.Fatal("old tree was not retained")
	}
	if err := VerifyFactoryVideoSelection(set, filepath.Join(cache, FactoryVideoSelectionName)); err != nil {
		t.Fatal("old record was not restored", err)
	}
	t.Cleanup(func() { _ = removePath(filepath.Join(cache, "core-video-parts")) })
}

func TestFactoryVideoUnmarkedPackagesPermitAbsentTree(t *testing.T) {
	directory, record, selection := packageSelectionFixture(t)
	cache := t.TempDir()
	if _, err := PrepareCorePackageSelection(directory, record, cache, filepath.Join(cache, corePackageSelectionName)); err != nil {
		t.Fatal(err)
	}
	set, err := InspectFactoryVideoParts(context.Background(), "", filepath.Join(cache, "core-packages"))
	if err != nil || set != nil {
		t.Fatalf("legacy package-only fixture: %v", err)
	}
	t.Cleanup(func() { _ = removePath(filepath.Join(cache, "core-packages", selection.PackageID)) })
}
