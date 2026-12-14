package kitpackages

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/corepackage"
)

func buildTestArchive(t *testing.T, coreID, version string, payload []byte) ([]byte, corepackage.Inspection) {
	t.Helper()
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])
	recipeSum := sha256.Sum256([]byte(coreID + ":" + version))
	desc := corepackage.Descriptor{
		Format: 2,
		Core: corepackage.Core{
			ID:          coreID,
			Name:        coreID,
			Description: "test package",
			Version:     version,
		},
		Target: corepackage.Target{
			Platform:           "de10_nano",
			Device:             "5CSEBA6U23I7",
			ProgrammingProfile: "fes-gp-v1",
		},
		Payload: corepackage.Payload{
			File:   "core.rbf",
			Size:   int64(len(payload)),
			SHA256: hexSum,
		},
		ABI: corepackage.Contract{ID: "fes.application", Major: 1, Minor: 0},
		Interfaces: []corepackage.Interface{
			{ID: "fes.gamepad", Major: 1, Minor: 0, Required: true},
		},
		Build: corepackage.Build{
			ID:           hexSum[:32],
			Repository:   "https://github.com/DeanoC/fes",
			Revision:     "0123456789abcdef0123456789abcdef01234567",
			RecipeSHA256: hex.EncodeToString(recipeSum[:]),
			Toolchain:    "test-toolchain",
		},
	}
	archive, ins, err := corepackage.BuildFormat2Archive(desc, payload)
	if err != nil {
		t.Fatalf("BuildFormat2Archive: %v", err)
	}
	return archive, ins
}

func TestDeselectAndRemoveLifecycle(t *testing.T) {
	store := newStore(t)
	root := store.root
	ctx := context.Background()

	archive1, ins1 := buildTestArchive(t, "fes.pong", "1.0.0", []byte("pong-v1"))
	if _, created, err := store.Install(ctx, int64(len(archive1)), bytes.NewReader(archive1)); err != nil || !created {
		t.Fatalf("Install: %v, %v", created, err)
	}

	// Idempotent Deselect when nothing is selected.
	removed, err := store.Deselect(ctx, "fes.pong", "")
	if err != nil || removed {
		t.Fatalf("Deselect(unselected) = %v, %v", removed, err)
	}
	if _, err := store.Deselect(ctx, "fes.pong", ins1.PackageID); !errors.Is(err, ErrSelectionConflict) {
		t.Fatalf("Deselect(unselected with expected) = %v", err)
	}

	if _, err := store.Select(ctx, "fes.pong", "", ins1.PackageID); err != nil {
		t.Fatalf("Select: %v", err)
	}

	// Remove must refuse selected or protected packages.
	if err := store.Remove(ctx, ins1.PackageID, nil); !errors.Is(err, ErrPackageSelected) {
		t.Fatalf("Remove(selected) = %v", err)
	}
	if err := store.Remove(ctx, ins1.PackageID, map[string]struct{}{ins1.PackageID: {}}); !errors.Is(err, ErrPackageInUse) {
		t.Fatalf("Remove(protected) = %v", err)
	}

	// Wrong expected ID on Deselect fails CAS.
	if _, err := store.Deselect(ctx, "fes.pong", strings.Repeat("0", 64)); !errors.Is(err, ErrSelectionConflict) {
		t.Fatalf("Deselect(wrong expected) = %v", err)
	}

	// Correct Deselect removes selection while retaining package bytes.
	removed, err = store.Deselect(ctx, "fes.pong", ins1.PackageID)
	if err != nil || !removed {
		t.Fatalf("Deselect = %v, %v", removed, err)
	}
	sels, err := store.Selections(ctx)
	if err != nil || len(sels) != 0 {
		t.Fatalf("Selections after Deselect = %#v, %v", sels, err)
	}
	listed, err := store.List(ctx)
	if err != nil || len(listed) != 1 || listed[0].PackageID != ins1.PackageID {
		t.Fatalf("List after Deselect = %#v, %v", listed, err)
	}

	// Re-selecting retained bytes works, then deselect + remove succeeds.
	if _, err := store.Select(ctx, "fes.pong", "", ins1.PackageID); err != nil {
		t.Fatalf("re-Select: %v", err)
	}
	if _, err := store.Deselect(ctx, "fes.pong", ins1.PackageID); err != nil {
		t.Fatalf("second Deselect: %v", err)
	}
	if err := store.Remove(ctx, ins1.PackageID, nil); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if err := store.Remove(ctx, ins1.PackageID, nil); !errors.Is(err, ErrPackageNotFound) {
		t.Fatalf("Remove(missing) = %v", err)
	}

	reopened, err := New(root)
	if err != nil {
		t.Fatalf("New(reopen): %v", err)
	}
	listed, err = reopened.List(ctx)
	if err != nil || len(listed) != 0 {
		t.Fatalf("List after reopen = %#v, %v", listed, err)
	}
}

func TestPruneUnselectedAndMiSTerRBFWrapIntegration(t *testing.T) {
	store := newStore(t)
	root := store.root
	ctx := context.Background()

	// Wrap a synthetic MiSTer Game Boy RBF via corecatalog.WrapMiSTerRBF.
	rbf := bytes.Repeat([]byte{0x47, 0x42, 0x01, 0x02}, 128)
	rbfSum := sha256.Sum256(rbf)
	entry := corecatalog.CoreV2{
		CoreID:      "mister.gameboy",
		System:      "gb",
		FamilyID:    "gb",
		Label:       "MiSTer Game Boy",
		Description: "Upstream binary wrapped on kit",
		CoreClass:   corecatalog.ClassHandheld,
		Origin:      corecatalog.OriginMiSTerRBF,
		Standing:    corecatalog.StandingSupported,
		Version:     "2026.6.3",
		License:     "GPL-2.0-or-later",
		Compatibility: corecatalog.CompatibilityV2{
			Platform:           "de10_nano",
			ProgrammingProfile: "mister-gameboy-v1",
			ABI:                corecatalog.ABIContract{ID: "fes.application", Major: 1, Minor: 0},
			RequiredInterfaces: []corecatalog.InterfaceContract{
				{ID: "fes.gamepad", Major: 1, Minor: 0},
				{ID: "fes.media.blob", Major: 1, Minor: 0},
			},
		},
		Artifact: corecatalog.ArtifactV2{
			Kind:            corecatalog.ArtifactMiSTerRBFRecipe,
			UpstreamURL:     "https://raw.githubusercontent.com/MiSTer-devel/Distribution_MiSTer/main/Gameboy.rbf",
			RBFSHA256:       hex.EncodeToString(rbfSum[:]),
			RBFSize:         int64(len(rbf)),
			TargetDevice:    "5CSEBA6U23I7",
			BuildRepository: "https://github.com/MiSTer-devel/Gameboy_MiSTer",
			BuildRevision:   "fcc79c8772bb5d29996f6ebf6947b1809acd4732",
			Toolchain:       "upstream published RBF 2026.6.3",
		},
	}
	gbArchive, gbIns, err := corecatalog.WrapMiSTerRBF(entry, rbf)
	if err != nil {
		t.Fatalf("WrapMiSTerRBF: %v", err)
	}

	pongV1, pongIns1 := buildTestArchive(t, "fes.pong", "1.0.0", []byte("pong-v1"))
	pongV2, pongIns2 := buildTestArchive(t, "fes.pong", "2.0.0", []byte("pong-v2"))

	for _, item := range []struct {
		raw []byte
		id  string
	}{
		{gbArchive, gbIns.PackageID},
		{pongV1, pongIns1.PackageID},
		{pongV2, pongIns2.PackageID},
	} {
		ins, _, err := store.Install(ctx, int64(len(item.raw)), bytes.NewReader(item.raw))
		if err != nil || ins.PackageID != item.id {
			t.Fatalf("Install = %v, %v", ins.PackageID, err)
		}
	}

	// Select pongV2 and gbIns; protect pongV1 as in-use (e.g. currently running).
	if _, err := store.Select(ctx, "mister.gameboy", "", gbIns.PackageID); err != nil {
		t.Fatalf("Select(gb): %v", err)
	}
	if _, err := store.Select(ctx, "fes.pong", "", pongIns2.PackageID); err != nil {
		t.Fatalf("Select(pong v2): %v", err)
	}

	pruned, err := store.PruneUnselected(ctx, map[string]struct{}{pongIns1.PackageID: {}})
	if err != nil || len(pruned) != 0 {
		t.Fatalf("PruneUnselected(all selected or protected) = %#v, %v", pruned, err)
	}

	// Deselect gbIns and stop protecting pongV1; pongV2 stays selected.
	if _, err := store.Deselect(ctx, "mister.gameboy", gbIns.PackageID); err != nil {
		t.Fatalf("Deselect(gb): %v", err)
	}
	pruned, err = store.PruneUnselected(ctx, nil)
	if err != nil {
		t.Fatalf("PruneUnselected: %v", err)
	}
	wantPruned := []string{gbIns.PackageID, pongIns1.PackageID}
	if wantPruned[0] > wantPruned[1] {
		wantPruned[0], wantPruned[1] = wantPruned[1], wantPruned[0]
	}
	if !reflect.DeepEqual(pruned, wantPruned) {
		t.Fatalf("pruned = %#v, want %#v", pruned, wantPruned)
	}

	reopened, err := New(root)
	if err != nil {
		t.Fatalf("New(reopen): %v", err)
	}
	listed, err := reopened.List(ctx)
	if err != nil || len(listed) != 1 || listed[0].PackageID != pongIns2.PackageID {
		t.Fatalf("List after prune+reopen = %#v, %v", listed, err)
	}
	sels, err := reopened.SelectedPackages(ctx)
	if err != nil || len(sels) != 1 || sels[0].PackageID != pongIns2.PackageID {
		t.Fatalf("SelectedPackages after prune+reopen = %#v, %v", sels, err)
	}
}
