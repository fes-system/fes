package appliance

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestKeepProtectsImageAcrossUpdatesRollbacksAndLowSpacePrune(t *testing.T) {
	s, _, raw := fixture(t)
	baselinePrev := stageDistinctUnpruned(t, s, raw, 1)
	confirmRelease(t, s, baselinePrev.ImageSHA256, "boot-a")
	baselineGood := stageDistinctUnpruned(t, s, raw, 2)
	confirmRelease(t, s, baselineGood.ImageSHA256, "boot-b")

	prevImage, prevManifest := releasePaths(t, s, baselinePrev.ImageSHA256)
	stateBeforeKeep, err := os.ReadFile(filepath.Join(s.root, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.KeepImageContext(context.Background(), baselinePrev.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	// Keep/unkeep must leave state.json untouched for legacy fes-boot readers.
	stateAfterKeep, err := os.ReadFile(filepath.Join(s.root, "state.json"))
	if err != nil || !bytes.Equal(stateBeforeKeep, stateAfterKeep) {
		t.Fatalf("KeepImageContext modified state.json: err=%v", err)
	}
	// Idempotent keep.
	if err := s.KeepImageContext(context.Background(), baselinePrev.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	st, err := s.Status()
	if err != nil || !slices.Equal(st.KeptImages, []string{baselinePrev.ImageSHA256}) || st.KeptImagesCorrupt {
		t.Fatalf("status after keep = %+v, err=%v", st, err)
	}

	// Simulate two HIL test releases: previous baseline image loses Previous ref.
	testA := stageDistinctUnpruned(t, s, raw, 3)
	confirmRelease(t, s, testA.ImageSHA256, "boot-c")
	stale := stageDistinctUnpruned(t, s, raw, 4)
	staleImage, _ := releasePaths(t, s, stale.ImageSHA256)
	setAge(t, prevImage, -5*time.Hour)
	setAge(t, staleImage, -1*time.Hour)

	s.availableBytes = func(string) (uint64, error) {
		if _, err := os.Lstat(staleImage); err == nil {
			return 0, nil
		}
		return 1 << 30, nil
	}
	s.loopBackings = func() ([]string, error) { return nil, nil }
	s.spillRoot = t.TempDir()

	testB := bytes.Clone(raw)
	testB[0] = 5
	testBM := manifest(testB)
	if err := s.Stage(context.Background(), testBM, testBM.ImageSize, bytes.NewReader(testB)); err != nil {
		t.Fatal(err)
	}
	// Unreferenced stale image was pruned, but pinned baselinePrev survived.
	mustAbsent(t, staleImage)
	mustExist(t, prevImage)
	mustExist(t, prevManifest)

	// Without any unreferenced unpinned images, low space fails without deleting pinned.
	s.availableBytes = func(string) (uint64, error) { return 0, nil }
	other := append(bytes.Clone(testB[:len(testB)-1]), 9)
	if err := s.Stage(context.Background(), manifest(other), testBM.ImageSize, bytes.NewReader(other)); !errors.Is(err, ErrInsufficientStorage) {
		t.Fatalf("expected ErrInsufficientStorage when only kept/protected remain, got %v", err)
	}
	mustExist(t, prevImage)

	// Unkeep drops the pin without deleting the image file immediately.
	if err := s.UnkeepImageContext(context.Background(), baselinePrev.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	mustExist(t, prevImage)
	st, err = s.Status()
	if err != nil || len(st.KeptImages) != 0 || st.KeptImagesCorrupt {
		t.Fatalf("status after unkeep = %+v, err=%v", st, err)
	}
	// Once unkept, delete succeeds and removes image, manifest, and staged splash.
	prevSplash, prevDigest := writeReleaseSplash(t, s, baselinePrev.ImageSHA256)
	if err := s.DeleteImageContext(context.Background(), baselinePrev.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	mustAbsent(t, prevImage)
	mustAbsent(t, prevManifest)
	mustAbsent(t, prevSplash)
	mustAbsent(t, prevDigest)
}

func TestCapacityExcludesKeptImages(t *testing.T) {
	s, _, raw := fixture(t)
	unpinned := stageDistinctUnpruned(t, s, raw, 1)
	if err := s.KeepImageContext(context.Background(), unpinned.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	other := bytes.Clone(raw)
	other[0] = 7
	incoming := manifest(other)
	s.availableBytes = func(string) (uint64, error) { return 0, nil }
	s.loopBackings = func() ([]string, error) { return nil, nil }
	s.spillRoot = t.TempDir()

	got, err := s.CapacityContext(context.Background(), incoming.ImageSHA256, incoming.ImageSize)
	if err != nil {
		t.Fatal(err)
	}
	if got.Possible || got.Reclaimable != 0 {
		t.Fatalf("kept image counted as reclaimable: %+v", got)
	}
	if err := s.UnkeepImageContext(context.Background(), unpinned.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	got, err = s.CapacityContext(context.Background(), incoming.ImageSHA256, incoming.ImageSize)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Possible || got.Reclaimable == 0 {
		t.Fatalf("unkept image should be reclaimable: %+v", got)
	}
}

func TestDeleteImageRefusesEveryProtectedCategoryAndListsReasons(t *testing.T) {
	s, factory, raw := fixture(t)
	s.loopBackings = func() ([]string, error) { return nil, nil }

	previous := stageDistinctUnpruned(t, s, raw, 1)
	confirmRelease(t, s, previous.ImageSHA256, "boot-a")
	good := stageDistinctUnpruned(t, s, raw, 2)
	confirmRelease(t, s, good.ImageSHA256, "boot-b")
	trial := stageDistinctUnpruned(t, s, raw, 3)
	if err := s.Activate(trial.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	// While pending, trial cannot be deleted.
	if err := s.DeleteImageContext(context.Background(), trial.ImageSHA256); !errors.Is(err, ErrImageProtected) {
		t.Fatalf("pending delete = %v", err)
	}
	if _, err := s.BeginBoot("boot-c"); err != nil {
		t.Fatal(err)
	}
	mounted := stageDistinctUnpruned(t, s, raw, 4)
	mountedPath, _ := releasePaths(t, s, mounted.ImageSHA256)
	s.loopBackings = func() ([]string, error) { return []string{mountedPath}, nil }

	booted := stageDistinctUnpruned(t, s, raw, 5)
	bootFallback := stageDistinctUnpruned(t, s, raw, 6)
	if err := WriteBootTicket(filepath.Join(s.root, "boot.json"), "boot-c", booted.ImageSHA256, false, bootFallback.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	kept := stageDistinctUnpruned(t, s, raw, 7)
	if err := s.KeepImageContext(context.Background(), kept.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	unused := stageDistinctUnpruned(t, s, raw, 8)

	for _, tc := range []struct {
		hash   string
		reason string
	}{
		{factory.ImageSHA256, "factory"},
		{good.ImageSHA256, "good"},
		{previous.ImageSHA256, "previous"},
		{trial.ImageSHA256, "trial"},
		{mounted.ImageSHA256, "mounted"},
		{booted.ImageSHA256, "boot"},
		{bootFallback.ImageSHA256, "boot_fallback"},
		{kept.ImageSHA256, "kept"},
	} {
		err := s.DeleteImageContext(context.Background(), tc.hash)
		if !errors.Is(err, ErrImageProtected) || !strings.Contains(err.Error(), tc.reason) {
			t.Fatalf("delete %s (%s): got %v", tc.reason, tc.hash, err)
		}
		path, _ := s.ImagePath(tc.hash)
		mustExist(t, path)
	}

	listed, err := s.ImagesContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byHash := map[string]struct {
		protected bool
		kept      bool
		reasons   []string
		version   string
	}{}
	for _, img := range listed {
		byHash[img.ImageSHA256] = struct {
			protected bool
			kept      bool
			reasons   []string
			version   string
		}{img.Protected, img.Kept, img.ProtectionReasons, img.Version}
	}
	if !byHash[kept.ImageSHA256].kept || !byHash[kept.ImageSHA256].protected {
		t.Fatalf("kept image listing wrong: %+v", byHash[kept.ImageSHA256])
	}
	if !slices.Contains(byHash[kept.ImageSHA256].reasons, "kept") {
		t.Fatalf("kept reasons = %v", byHash[kept.ImageSHA256].reasons)
	}
	if byHash[unused.ImageSHA256].protected || byHash[unused.ImageSHA256].kept || len(byHash[unused.ImageSHA256].reasons) != 0 {
		t.Fatalf("unused image listing wrong: %+v", byHash[unused.ImageSHA256])
	}
	if byHash[factory.ImageSHA256].version != factory.Version {
		t.Fatalf("factory version = %q, want %q", byHash[factory.ImageSHA256].version, factory.Version)
	}

	// Delete unused succeeds and removes from ImagesContext.
	if err := s.DeleteImageContext(context.Background(), unused.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteImageContext(context.Background(), unused.ImageSHA256); !errors.Is(err, ErrImageNotFound) {
		t.Fatalf("second delete got %v, want ErrImageNotFound", err)
	}
}

func TestKeepAndDeleteFailClosedAndValidateInputs(t *testing.T) {
	s, _, raw := fixture(t)
	missing := strings.Repeat("f", 64)
	if err := s.KeepImageContext(context.Background(), missing); !errors.Is(err, ErrImageNotFound) {
		t.Fatalf("keep missing got %v", err)
	}
	if err := s.UnkeepImageContext(context.Background(), missing); err != nil {
		t.Fatalf("unkeep absent should be idempotent, got %v", err)
	}
	if err := s.KeepImageContext(context.Background(), "not-a-hash"); err == nil {
		t.Fatal("accepted bad hash")
	}
	if err := s.DeleteImageContext(context.Background(), "not-a-hash"); err == nil {
		t.Fatal("accepted bad hash")
	}
	unused := stageDistinctUnpruned(t, s, raw, 5)
	symlinkTarget := filepath.Join(t.TempDir(), "target.img")
	if err := os.WriteFile(symlinkTarget, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkHash := strings.Repeat("1", 64)
	linkPath, _ := s.ImagePath(linkHash)
	if err := os.Symlink(symlinkTarget, linkPath); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepImageContext(context.Background(), linkHash); err == nil {
		t.Fatal("keep accepted symlink")
	}
	if err := s.DeleteImageContext(context.Background(), linkHash); err == nil {
		t.Fatal("delete accepted symlink")
	}
	mustExist(t, symlinkTarget)

	// Corrupt kept.json: Status succeeds with KeptImagesCorrupt, mutators/prune/delete/images fail closed.
	if err := s.KeepImageContext(context.Background(), unused.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.root, KeptImagesFilename), []byte(`{"bad":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := s.Status()
	if err != nil {
		t.Fatalf("Status should tolerate corrupt kept.json, got %v", err)
	}
	if st.Corrupt || !st.KeptImagesCorrupt || len(st.KeptImages) != 0 {
		t.Fatalf("unexpected status on corrupt kept.json: %+v", st)
	}
	if err := s.KeepImageContext(context.Background(), unused.ImageSHA256); !errors.Is(err, ErrCorruptKeptImages) {
		t.Fatalf("keep corrupt = %v", err)
	}
	if err := s.UnkeepImageContext(context.Background(), unused.ImageSHA256); !errors.Is(err, ErrCorruptKeptImages) {
		t.Fatalf("unkeep corrupt = %v", err)
	}
	if err := s.DeleteImageContext(context.Background(), unused.ImageSHA256); !errors.Is(err, ErrCorruptKeptImages) {
		t.Fatalf("delete corrupt = %v", err)
	}
	if _, err := s.ImagesContext(context.Background()); !errors.Is(err, ErrCorruptKeptImages) {
		t.Fatalf("images corrupt = %v", err)
	}
	unusedPath, _ := s.ImagePath(unused.ImageSHA256)
	mustExist(t, unusedPath)

	// Unreadable kept.json (e.g. directory) also surfaces KeptImagesCorrupt and fails closed.
	_ = os.Remove(filepath.Join(s.root, KeptImagesFilename))
	if err := os.Mkdir(filepath.Join(s.root, KeptImagesFilename), 0o700); err != nil {
		t.Fatal(err)
	}
	st, err = s.Status()
	if err != nil || !st.KeptImagesCorrupt || !reflect.DeepEqual(st.KeptImages, []string(nil)) {
		t.Fatalf("status on directory kept.json: %+v %v", st, err)
	}
	if err := s.DeleteImageContext(context.Background(), unused.ImageSHA256); err == nil {
		t.Fatal("delete succeeded when kept.json was unreadable")
	}
}
