package corepackage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"

	"github.com/fes-system/fes/sources/fpga/expansion"
)

type PartDirectory struct {
	Role      string `json:"role"`
	Directory string `json:"directory"`
}
type PartsBundle struct {
	Package     []byte
	Assets      []expansion.Asset
	Composition expansion.PartsComposition
	Payload     []byte
}

// PartsShell admits the video shell a package declares: an ST firmware package
// with the ST cartridge bus and the raster video socket. The declared
// interfaces decide, not the core ID.
func PartsShell(inspection Inspection, payload []byte) (expansion.PartsShell, error) {
	d := inspection.Descriptor
	if d.Format != 3 || d.ROM == nil || d.ROM.Role != "firmware" || !SupportedComputerABI(d.ABI) {
		return expansion.PartsShell{}, errors.New("parts require a closed ST firmware shell")
	}
	video, cpu := false, false
	for _, i := range d.Interfaces {
		var seen *bool
		switch i.ID {
		case expansion.VideoSlot:
			seen = &video
		case expansion.AtariStSlot:
			seen = &cpu
		default:
			continue
		}
		if *seen || i.Required || i.Major != 1 || i.Minor != 0 {
			return expansion.PartsShell{}, errors.New("parts require one optional 1.0 socket of each kind")
		}
		*seen = true
	}
	if !video || !cpu {
		return expansion.PartsShell{}, errors.New("parts require explicitly declared video and CPU sockets")
	}
	return expansion.PartsShell{PackageID: inspection.PackageID, BuildID: d.Build.ID, Payload: payload, Layout: expansion.AtariStVideoLayout}, nil
}

func partRole(asset expansion.Asset) string {
	if asset.Manifest.Slot == expansion.VideoSlot {
		return expansion.PartRoleVideo
	}
	return expansion.PartRoleExpansion
}

func ComposePartsArchive(ctx context.Context, pkg []byte, assets []expansion.Asset) (PartsBundle, error) {
	manifest, payload, mapping, err := readArchive(pkg)
	if err != nil {
		return PartsBundle{}, err
	}
	d, err := decode(manifest, payload, mapping)
	if err != nil {
		return PartsBundle{}, err
	}
	shell, err := PartsShell(Inspection{PackageID: packageIdentity(manifest, payload, mapping), Descriptor: d}, payload)
	if err != nil {
		return PartsBundle{}, err
	}
	ordered := append([]expansion.Asset(nil), assets...)
	sort.Slice(ordered, func(i, j int) bool { return partRole(ordered[i]) < partRole(ordered[j]) })
	identity, linked, err := expansion.ComposePartsContext(ctx, shell, ordered)
	if err != nil {
		return PartsBundle{}, err
	}
	return PartsBundle{Package: bytes.Clone(pkg), Assets: ordered, Composition: identity, Payload: linked}, nil
}

// stagePartsBundle publishes the bundle. verified is the base package's
// inspection when the caller already decoded bundle.Package.
func stagePartsBundle(ctx context.Context, root string, bundle PartsBundle, verified *Inspection) (Staged, error) {
	staged, err := stageArchive(ctx, root, bundle.Package, verified)
	if err != nil {
		return Staged{}, err
	}
	success := false
	defer func() {
		if !success {
			_ = staged.Cleanup()
		}
	}()
	handle, err := os.OpenRoot(root)
	if err != nil {
		return Staged{}, err
	}
	defer handle.Close()
	info, err := handle.Stat(".")
	if err != nil || !os.SameFile(info, staged.rootInfo) {
		return Staged{}, errors.New("parts staging root changed")
	}
	publish := func(name string, files map[string][]byte) error {
		if err := handle.Mkdir(name, 0700); err != nil {
			return err
		}
		retained, err := handle.Lstat(name)
		if err != nil {
			return err
		}
		staged.companions = append(staged.companions, Staged{root: root, rootInfo: info, publication: name, publicationInfo: retained})
		for file, content := range files {
			if err := writePrivate(handle, filepath.Join(name, file), content); err != nil {
				return err
			}
		}
		return handle.Chmod(name, 0500)
	}
	for _, asset := range bundle.Assets {
		role := partRole(asset)
		name := "part-" + role + "-" + staged.publication
		if err := publish(name, map[string][]byte{"manifest.json": asset.ManifestBytes, "cart.rbf": asset.Cart}); err != nil {
			return Staged{}, err
		}
		staged.PartDirectories = append(staged.PartDirectories, PartDirectory{Role: role, Directory: filepath.Join(root, name)})
	}
	name := "parts-composition-" + staged.publication
	if err := publish(name, map[string][]byte{"linked.rbf": bundle.Payload}); err != nil {
		return Staged{}, err
	}
	staged.PayloadPath = filepath.Join(root, name, "linked.rbf")
	staged.PartsComposition = &bundle.Composition
	if err := ctx.Err(); err != nil {
		return Staged{}, err
	}
	success = true
	return staged, nil
}

func adoptParts(handle *os.Root, staged *Staged) error {
	contents := map[string]map[string][]byte{}
	for _, prefix := range []string{"part-expansion-", "part-video-", "parts-composition-"} {
		name := prefix + staged.publication
		info, err := handle.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0500 {
			return errors.New("invalid parts publication")
		}
		child, err := handle.OpenRoot(name)
		if err != nil {
			return err
		}
		opened, err := child.Stat(".")
		if err != nil || !os.SameFile(info, opened) {
			child.Close()
			return errors.New("parts publication changed")
		}
		expected := map[string]int64{"manifest.json": expansion.MaxManifestBytes, "cart.rbf": MaxPayloadSize}
		if prefix == "parts-composition-" {
			expected = map[string]int64{"linked.rbf": MaxPayloadSize}
		}
		dir, err := child.Open(".")
		if err != nil {
			child.Close()
			return err
		}
		entries, err := dir.ReadDir(-1)
		dir.Close()
		if err != nil || len(entries) != len(expected) {
			child.Close()
			return errors.New("invalid parts directory members")
		}
		files := map[string][]byte{}
		for _, entry := range entries {
			limit, ok := expected[entry.Name()]
			if !ok {
				child.Close()
				return errors.New("unexpected parts member")
			}
			files[entry.Name()], err = readRootMember(child, entry.Name(), limit)
			if err != nil {
				child.Close()
				return err
			}
		}
		child.Close()
		contents[prefix] = files
		staged.companions = append(staged.companions, Staged{root: staged.root, rootInfo: staged.rootInfo, publication: name, publicationInfo: info})
	}
	if len(contents) == 0 {
		return nil
	}
	if contents["part-video-"] == nil || contents["parts-composition-"] == nil || staged.Composition != nil || staged.SlotComposition != nil {
		return errors.New("incomplete or mixed parts publication")
	}
	var assets []expansion.Asset
	for _, role := range []string{"expansion", "video"} {
		files := contents["part-"+role+"-"]
		if files == nil {
			continue
		}
		var m expansion.Manifest
		if err := json.Unmarshal(files["manifest.json"], &m); err != nil {
			return err
		}
		asset, err := expansion.NewAsset(m, files["cart.rbf"])
		if err != nil {
			return err
		}
		if !bytes.Equal(asset.ManifestBytes, files["manifest.json"]) || partRole(asset) != role {
			return errors.New("invalid adopted part manifest")
		}
		assets = append(assets, asset)
		staged.PartDirectories = append(staged.PartDirectories, PartDirectory{Role: role, Directory: filepath.Join(staged.root, "part-"+role+"-"+staged.publication)})
	}
	base, err := handle.OpenRoot(staged.publication)
	if err != nil {
		return err
	}
	defer base.Close()
	payload, err := readRootMember(base, "core.rbf", MaxPayloadSize)
	if err != nil {
		return err
	}
	shell, err := PartsShell(Inspection{PackageID: staged.PackageID, Descriptor: staged.Descriptor}, payload)
	if err != nil {
		return err
	}
	identity, linked, err := expansion.ComposePartsContext(context.Background(), shell, assets)
	if err != nil {
		return err
	}
	if !bytes.Equal(linked, contents["parts-composition-"]["linked.rbf"]) {
		return errors.New("adopted parts differ from independently linked bytes")
	}
	staged.PartsComposition = &identity
	staged.PayloadPath = filepath.Join(staged.root, "parts-composition-"+staged.publication, "linked.rbf")
	return nil
}
