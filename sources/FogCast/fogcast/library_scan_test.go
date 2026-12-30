package fogcast

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

type blockingProgressScanner struct {
	mu          sync.Mutex
	started     chan struct{}
	release     chan struct{}
	calls       int
	report      catalog.ScanReport
	progresses  []catalog.ScanProgress
	returnError error
}

func (b *blockingProgressScanner) SetAdmissionGate(func(context.Context) (func(), error)) {}

func (b *blockingProgressScanner) Scan(ctx context.Context, roots []catalog.Root) (catalog.ScanReport, error) {
	return b.ScanWithProgress(ctx, roots, nil)
}

func (b *blockingProgressScanner) ScanWithProgress(ctx context.Context, roots []catalog.Root, onProgress func(catalog.ScanProgress)) (catalog.ScanReport, error) {
	b.mu.Lock()
	b.calls++
	started := b.started
	release := b.release
	progresses := append([]catalog.ScanProgress(nil), b.progresses...)
	report := b.report
	err := b.returnError
	b.mu.Unlock()

	if onProgress != nil {
		for _, p := range progresses {
			onProgress(p)
		}
	}
	if started != nil {
		close(started)
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return catalog.ScanReport{}, ctx.Err()
		}
	}
	return report, err
}

func TestAsyncLibraryScanLifecycleAndIdempotency(t *testing.T) {
	ctx := context.Background()
	spectrumDir := t.TempDir()
	scanner := &blockingProgressScanner{
		started: make(chan struct{}),
		release: make(chan struct{}),
		progresses: []catalog.ScanProgress{
			{RootID: "lib-spectrum", System: "spectrum", State: "scanning", Checked: 2, Games: 1, Saved: true},
			{RootID: "lib-spectrum", System: "spectrum", State: "scanning", Checked: 4, Unrecognised: 1},
		},
		report: catalog.ScanReport{Roots: []catalog.RootReport{
			{RootID: "lib-spectrum", System: "spectrum", Added: 3, Unrecognised: 1},
			{RootID: "lib-c64-missing", System: "c64", Offline: true, Reason: "root_offline"},
		}},
	}
	service := newService(
		Config{
			Libraries: []catalog.Root{
				{ID: "lib-spectrum", System: "spectrum", Path: spectrumDir},
				{ID: "lib-c64-missing", System: "c64", Path: filepath.Join(t.TempDir(), "missing")},
			},
			RequestTimeout: time.Second,
			UploadTimeout:  2 * time.Second,
		},
		Paths{Staging: t.TempDir()},
		&fakeServiceCatalog{},
		scanner,
		&fakeServicePreparer{},
		&fakeServiceClient{},
	)
	defer service.Close()

	started, err := service.StartLibraryScan(ctx)
	if err != nil {
		t.Fatalf("StartLibraryScan: %v", err)
	}
	if !started.Running || started.Generation != 1 || len(started.Roots) != 2 {
		t.Fatalf("unexpected initial status: %+v", started)
	}

	<-scanner.started

	second, err := service.StartLibraryScan(ctx)
	if err != nil {
		t.Fatalf("second StartLibraryScan: %v", err)
	}
	if second.Generation != 1 || !second.Running {
		t.Fatalf("second StartLibraryScan did not reuse active generation: %+v", second)
	}

	mid := service.LibraryScanStatus()
	if mid.LibraryRevision != 1 || mid.Roots[0].Games != 1 {
		t.Fatalf("a save during the scan left revision %d and %d games, want 1 and 1", mid.LibraryRevision, mid.Roots[0].Games)
	}
	if !mid.Running || mid.Roots[0].State != "scanning" || mid.Roots[0].Checked != 4 || mid.Roots[0].Unrecognised != 1 {
		t.Fatalf("unexpected mid-scan progress: %+v", mid)
	}

	close(scanner.release)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		status := service.LibraryScanStatus()
		if !status.Running {
			if status.Error != "" || status.CompletedAt == "" {
				t.Fatalf("unexpected completed status: %+v", status)
			}
			if status.Roots[0].State != "done" || status.Roots[0].Games != 3 || status.Roots[0].Unrecognised != 1 {
				t.Fatalf("spectrum root = %+v", status.Roots[0])
			}
			if status.Roots[1].State != "offline" || !status.Roots[1].Offline {
				t.Fatalf("c64 root = %+v", status.Roots[1])
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for async scan completion")
}

func TestAsyncLibraryScanFallsBackToLastSyncReportAndCancelsOnClose(t *testing.T) {
	service := newService(
		Config{RequestTimeout: time.Second, UploadTimeout: 2 * time.Second},
		Paths{Staging: t.TempDir()},
		&fakeServiceCatalog{},
		&blockingProgressScanner{
			report: catalog.ScanReport{Roots: []catalog.RootReport{{RootID: "lib-zx81", System: "zx81", Added: 2, Unrecognised: 1}}},
		},
		&fakeServicePreparer{},
		&fakeServiceClient{},
	)
	if _, err := service.Scan(context.Background()); err != nil {
		t.Fatalf("sync Scan: %v", err)
	}
	fallback := service.LibraryScanStatus()
	if fallback.Running || len(fallback.Roots) != 1 || fallback.Roots[0].Games != 2 || fallback.Roots[0].Unrecognised != 1 {
		t.Fatalf("unexpected fallback status: %+v", fallback)
	}
	_ = service.Close()

	blocked := &blockingProgressScanner{
		started:     make(chan struct{}),
		release:     make(chan struct{}),
		returnError: errors.New("canceled"),
	}
	closingService := newService(
		Config{
			Libraries:      []catalog.Root{{ID: "lib-zx81", System: "zx81", Path: t.TempDir()}},
			RequestTimeout: time.Second,
			UploadTimeout:  2 * time.Second,
		},
		Paths{Staging: t.TempDir()},
		&fakeServiceCatalog{},
		blocked,
		&fakeServicePreparer{},
		&fakeServiceClient{},
	)
	if _, err := closingService.StartLibraryScan(context.Background()); err != nil {
		t.Fatalf("StartLibraryScan: %v", err)
	}
	<-blocked.started
	if err := closingService.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	after := closingService.LibraryScanStatus()
	if after.Running {
		t.Fatalf("scan still marked running after Close: %+v", after)
	}
}

// Suggestions cover every system that reads game files, computer families
// first, so a kit's consoles get a suggested folder in setup too.
func TestSuggestLibraryFoldersComputerFamiliesFirst(t *testing.T) {
	searchRoot := t.TempDir()
	snesDir := filepath.Join(searchRoot, "games", "SNES")
	spectrumDir := filepath.Join(searchRoot, "games", "Spectrum")
	stDir := filepath.Join(searchRoot, "games", "AtariST")
	emptyC64Dir := filepath.Join(searchRoot, "games", "C64")
	for _, dir := range []string{snesDir, spectrumDir, stDir, emptyC64Dir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(spectrumDir, "manic.tzx"), []byte("tzx"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stDir, "elite.st"), []byte("st"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(emptyC64Dir, "readme.txt"), []byte("doc"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(snesDir, "mario.sfc"), []byte("sfc"), 0o644); err != nil {
		t.Fatal(err)
	}

	service := newService(
		Config{
			Libraries:      []catalog.Root{{ID: "lib-spectrum", System: "spectrum", Path: spectrumDir}},
			RequestTimeout: time.Second,
			UploadTimeout:  2 * time.Second,
		},
		Paths{Staging: t.TempDir()},
		&fakeServiceCatalog{},
		&blockingProgressScanner{},
		&fakeServicePreparer{},
		&fakeServiceClient{},
		WithSuggestionRoots(searchRoot),
	)
	defer service.Close()

	all, err := service.SuggestLibraryFolders(context.Background(), "", nil)
	if err != nil {
		t.Fatalf("SuggestLibraryFolders(all): %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("got %d suggestions, want 3: %+v", len(all), all)
	}
	if all[2].System != "snes" || all[2].GameCount != 1 || all[2].Path != filepath.Clean(snesDir) {
		t.Fatalf("unexpected snes suggestion after the computer families: %+v", all[2])
	}
	if all[0].System != "spectrum" || !all[0].AlreadyAdded || all[0].GameCount != 1 || all[0].Path != filepath.Clean(spectrumDir) {
		t.Fatalf("unexpected spectrum suggestion: %+v", all[0])
	}
	if all[1].System != "atari-st" || all[1].AlreadyAdded || all[1].GameCount != 1 || all[1].Path != filepath.Clean(stDir) {
		t.Fatalf("unexpected atari-st suggestion: %+v", all[1])
	}

	filtered, err := service.SuggestLibraryFolders(context.Background(), "atari-st", nil)
	if err != nil {
		t.Fatalf("SuggestLibraryFolders(atari-st): %v", err)
	}
	if len(filtered) != 1 || filtered[0].System != "atari-st" {
		t.Fatalf("unexpected filtered suggestions: %+v", filtered)
	}

	if _, err := service.SuggestLibraryFolders(context.Background(), "unknown", nil); err == nil {
		t.Fatal("expected error for unknown system")
	} else {
		var apiErr *protocol.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != protocol.CodeBadRequest {
			t.Fatalf("unknown system err = %v, want BAD_REQUEST", err)
		}
	}
}

func TestSyncScanUpdatesLibraryScanStatusAfterAsyncScan(t *testing.T) {
	scanner := &blockingProgressScanner{
		report: catalog.ScanReport{Roots: []catalog.RootReport{{RootID: "lib-zx81", System: "zx81", Added: 2, Unrecognised: 1}}},
	}
	service := newService(
		Config{
			Libraries:      []catalog.Root{{ID: "lib-zx81", System: "zx81", Path: t.TempDir()}},
			RequestTimeout: time.Second,
			UploadTimeout:  2 * time.Second,
		},
		Paths{Staging: t.TempDir()},
		&fakeServiceCatalog{},
		scanner,
		&fakeServicePreparer{},
		&fakeServiceClient{},
	)
	defer service.Close()

	if _, err := service.StartLibraryScan(context.Background()); err != nil {
		t.Fatalf("StartLibraryScan: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st := service.LibraryScanStatus(); !st.Running && st.Generation == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	first := service.LibraryScanStatus()
	if first.Generation != 1 || len(first.Roots) != 1 || first.Roots[0].Games != 2 || first.Roots[0].Unrecognised != 1 {
		t.Fatalf("first async status = %+v", first)
	}

	scanner.mu.Lock()
	scanner.report = catalog.ScanReport{Roots: []catalog.RootReport{{RootID: "lib-zx81", System: "zx81", Added: 1, Unchanged: 4, Unrecognised: 3}}}
	scanner.mu.Unlock()

	if _, err := service.Scan(context.Background()); err != nil {
		t.Fatalf("sync Scan: %v", err)
	}
	second := service.LibraryScanStatus()
	if second.Running || second.Generation <= first.Generation || len(second.Roots) != 1 || second.Roots[0].Games != 5 || second.Roots[0].Unrecognised != 3 {
		t.Fatalf("status after sync Scan = %+v", second)
	}
}

func TestAsyncScanCleanupDoesNotClearNewerGeneration(t *testing.T) {
	scanner := &blockingProgressScanner{
		started: make(chan struct{}),
		release: make(chan struct{}),
		report:  catalog.ScanReport{Roots: []catalog.RootReport{{RootID: "lib-zx81", System: "zx81", Added: 1}}},
	}
	service := newService(
		Config{
			Libraries:      []catalog.Root{{ID: "lib-zx81", System: "zx81", Path: t.TempDir()}},
			RequestTimeout: time.Second,
			UploadTimeout:  2 * time.Second,
		},
		Paths{Staging: t.TempDir()},
		&fakeServiceCatalog{},
		scanner,
		&fakeServicePreparer{},
		&fakeServiceClient{},
	)
	defer service.Close()

	st, err := service.StartLibraryScan(context.Background())
	if err != nil {
		t.Fatalf("StartLibraryScan: %v", err)
	}
	<-scanner.started

	// Simulate an older generation's deferred cleanup running while generation 1 owns the scan.
	service.scanMu.Lock()
	if st.Generation != service.scanGeneration || !service.scanActive || service.scanCancel == nil {
		service.scanMu.Unlock()
		t.Fatalf("unexpected active scan state: gen=%d active=%v cancelNil=%v", service.scanGeneration, service.scanActive, service.scanCancel == nil)
	}
	if service.scanGeneration == st.Generation-1 {
		service.scanActive = false
		service.scanCancel = nil
	}
	stillActive := service.scanActive && service.scanCancel != nil
	service.scanMu.Unlock()
	if !stillActive {
		t.Fatal("stale generation mismatch cleared active scan")
	}
	service.finishAsyncLibraryScanSuccess(st.Generation-1, catalog.ScanReport{})
	service.scanMu.Lock()
	afterStaleFinish := service.scanActive && service.scanCancel != nil && service.scanStatus.Running
	service.scanMu.Unlock()
	if !afterStaleFinish {
		t.Fatal("stale finishAsyncLibraryScanSuccess mutated active generation")
	}
	close(scanner.release)
}

// One games folder sorts into its systems' folders and loose files, and
// marks a system's folder that is already a games folder.
func TestPlanGamesFolderSortsOneFolder(t *testing.T) {
	root := t.TempDir()
	spectrumDir := filepath.Join(root, "Spectrum")
	for rel, data := range map[string]string{"Spectrum/manic.tzx": "tzx", "SNES/mario.sfc": "sfc", "zelda.nes": "nes", "other.7z": "7z", "disk.unknown": "?"} {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	service := newService(
		Config{Libraries: []catalog.Root{{ID: "lib-spectrum", System: "spectrum", Path: spectrumDir}}, RequestTimeout: time.Second, UploadTimeout: 2 * time.Second},
		Paths{Staging: t.TempDir()}, &fakeServiceCatalog{}, &blockingProgressScanner{}, &fakeServicePreparer{}, &fakeServiceClient{},
	)
	defer service.Close()
	plan, err := service.PlanGamesFolder(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	got := map[protocol.System]GamesFolderPlanned{}
	for _, p := range plan.Systems {
		got[p.System] = p
	}
	if p := got["spectrum"]; p.Path != spectrumDir || !p.AlreadyAdded || p.Loose {
		t.Fatalf("spectrum = %+v (plan %+v)", p, plan)
	}
	if p := got["snes"]; p.Path != filepath.Join(root, "SNES") || p.AlreadyAdded {
		t.Fatalf("snes = %+v", p)
	}
	if p := got["nes"]; p.Path != root || !p.Loose || p.GameCount != 1 {
		t.Fatalf("nes = %+v", p)
	}
	if plan.Unplaced != 1 {
		t.Fatalf("unplaced = %d", plan.Unplaced)
	}
	if plan.Unknown != 1 || !slices.Equal(plan.LeftTypes, []string{".7z", ".unknown"}) {
		t.Fatalf("unknown = %d, left types %v", plan.Unknown, plan.LeftTypes)
	}
	for _, bad := range []string{"", "relative", "/"} {
		if _, err := service.PlanGamesFolder(context.Background(), bad); err == nil {
			t.Fatalf("root %q planned", bad)
		}
	}
	if _, err := service.PlanGamesFolder(context.Background(), filepath.Join(root, "gone")); err == nil {
		t.Fatal("missing folder planned")
	}
}

// The library revision moves for a scan that adds, updates or newly loses
// games, and stays for one that finds the library as it was. A root that
// still lacks the same games is no change.
func TestLibraryRevisionMovesOnlyWhenTheGamesChange(t *testing.T) {
	scanner := &blockingProgressScanner{}
	service := newService(
		Config{
			Libraries:      []catalog.Root{{ID: "lib-nes", System: "nes", Path: t.TempDir()}},
			RequestTimeout: time.Second,
			UploadTimeout:  2 * time.Second,
		},
		Paths{Staging: t.TempDir()},
		&fakeServiceCatalog{},
		scanner,
		&fakeServicePreparer{},
		&fakeServiceClient{},
	)
	defer service.Close()

	revision := service.LibraryScanStatus().LibraryRevision
	for _, step := range []struct {
		name   string
		report catalog.RootReport
		moves  bool
	}{
		{"added", catalog.RootReport{Added: 2}, true},
		{"unchanged", catalog.RootReport{Unchanged: 2}, false},
		{"updated", catalog.RootReport{Updated: 1, Unchanged: 1}, true},
		{"one lost", catalog.RootReport{Unchanged: 1, Missing: 1}, true},
		{"still lost", catalog.RootReport{Unchanged: 1, Missing: 1}, false},
		{"back", catalog.RootReport{Updated: 1, Unchanged: 1}, true},
		{"unrecognised only", catalog.RootReport{Unchanged: 2, Unrecognised: 3}, false},
	} {
		step.report.RootID, step.report.System = "lib-nes", "nes"
		scanner.mu.Lock()
		scanner.report = catalog.ScanReport{Roots: []catalog.RootReport{step.report}}
		scanner.mu.Unlock()
		if _, err := service.Scan(context.Background()); err != nil {
			t.Fatalf("%s: Scan: %v", step.name, err)
		}
		got := service.LibraryScanStatus().LibraryRevision
		if moved := got != revision; moved != step.moves {
			t.Fatalf("%s: revision %d -> %d, want moved=%v", step.name, revision, got, step.moves)
		}
		revision = got
	}
}
