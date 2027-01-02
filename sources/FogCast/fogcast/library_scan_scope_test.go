package fogcast

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

// stepScanner reads one root per step, as the catalog scanner does, and
// stops between roots when its context ends.
type stepScanner struct {
	reading chan string   // gets each root as its reading starts
	step    chan struct{} // lets the root be finished
}

func (s *stepScanner) SetAdmissionGate(func(context.Context) (func(), error)) {}

func (s *stepScanner) Scan(ctx context.Context, roots []catalog.Root) (catalog.ScanReport, error) {
	var report catalog.ScanReport
	for _, root := range roots {
		select {
		case s.reading <- root.ID + "=" + root.Path:
		case <-ctx.Done():
			return report, ctx.Err()
		}
		select {
		case <-s.step:
		case <-ctx.Done():
			return report, ctx.Err()
		}
		report.Roots = append(report.Roots, catalog.RootReport{RootID: root.ID, System: root.System, Added: 2})
	}
	return report, nil
}

type stepScan struct {
	t       *testing.T
	service *Service
	scanner *stepScanner
	a, b, c catalog.Root
}

func newStepScan(t *testing.T) stepScan {
	t.Helper()
	scan := stepScan{t: t, scanner: &stepScanner{reading: make(chan string), step: make(chan struct{})},
		a: catalog.Root{ID: "a", System: protocol.SystemNES, Path: t.TempDir()},
		b: catalog.Root{ID: "b", System: protocol.ArcadePlatform, Path: t.TempDir()},
		c: catalog.Root{ID: "c", System: protocol.SystemSNES, Path: t.TempDir()},
	}
	scan.service = newService(
		Config{Libraries: []catalog.Root{scan.a, scan.b, scan.c}, RequestTimeout: time.Second, UploadTimeout: 2 * time.Second},
		Paths{Staging: t.TempDir()}, &fakeServiceCatalog{}, scan.scanner, &fakeServicePreparer{}, &fakeServiceClient{},
	)
	t.Cleanup(func() { _ = scan.service.Close() })
	return scan
}

// reads waits for the scanner to start on root, and lets it finish.
func (s stepScan) starts(root catalog.Root) {
	s.t.Helper()
	select {
	case got := <-s.scanner.reading:
		if want := root.ID + "=" + root.Path; got != want {
			s.t.Fatalf("scanner reads %s, want %s", got, want)
		}
	case <-time.After(3 * time.Second):
		s.t.Fatalf("scanner never read %s", root.ID)
	}
}

func (s stepScan) reads(root catalog.Root) {
	s.t.Helper()
	s.starts(root)
	s.scanner.step <- struct{}{}
}

func (s stepScan) ends() LibraryScanStatus {
	s.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case got := <-s.scanner.reading:
			s.t.Fatalf("scanner read %s too", got)
		case <-time.After(5 * time.Millisecond):
		}
		if status := s.service.LibraryScanStatus(); !status.Running {
			return status
		}
	}
	s.t.Fatal("scan never ended")
	return LibraryScanStatus{}
}

func (s stepScan) all() {
	s.t.Helper()
	if _, err := s.service.StartLibraryScan(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
	s.reads(s.a)
	s.reads(s.b)
	s.reads(s.c)
	s.ends()
}

func (s stepScan) save(roots ...catalog.Root) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), 2*time.Second)
	defer cancel()
	if err := s.service.PatchLibrarySettings(ctx, LibraryConfigPatch{Libraries: &roots, ScanInBackground: true}); err != nil {
		s.t.Fatalf("save: %v", err)
	}
}

func scanRow(status LibraryScanStatus, id string) LibraryScanRoot {
	if i := slices.IndexFunc(status.Roots, func(r LibraryScanRoot) bool { return r.RootID == id }); i >= 0 {
		return status.Roots[i]
	}
	return LibraryScanRoot{}
}

// Changing one folder scans that folder; the others keep their counts.
func TestChangedFolderIsScannedAlone(t *testing.T) {
	scan := newStepScan(t)
	scan.all()
	before := scan.service.LibraryScanStatus().LibraryRevision
	moved := scan.a
	moved.Path = t.TempDir()
	scan.save(moved, scan.b, scan.c)
	scan.starts(moved)
	mid := scan.service.LibraryScanStatus()
	if !mid.Running || scanRow(mid, "a").State != "waiting" || scanRow(mid, "b").State != "done" || scanRow(mid, "b").Games != 2 {
		t.Fatalf("status during the scan = %+v", mid)
	}
	scan.scanner.step <- struct{}{}
	after := scan.ends()
	if len(after.Roots) != 3 || scanRow(after, "a").Games != 2 || scanRow(after, "c").Games != 2 || after.LibraryRevision == before {
		t.Fatalf("status after the scan = %+v", after)
	}
}

// A folder changed again while its first change is scanned, and another one
// added meanwhile: both show at once, and the last change is what is read.
func TestFolderChangedAgainDuringItsScan(t *testing.T) {
	scan := newStepScan(t)
	scan.all()
	moved := scan.a
	moved.Path = t.TempDir()
	scan.save(moved, scan.b)
	scan.starts(moved)
	again, added := moved, scan.c
	again.Path, added.ID, added.Path = t.TempDir(), "d", t.TempDir()
	scan.save(again, scan.b, added)
	if row := scanRow(scan.service.LibraryScanStatus(), "d"); row.State != "waiting" {
		t.Fatalf("added folder during the scan = %+v", row)
	}
	scan.reads(again)
	scan.reads(added)
	if after := scan.ends(); len(after.Roots) != 3 || scanRow(after, "a").Games != 2 {
		t.Fatalf("status = %+v", after)
	}
}

// Removing a folder reads nothing, and still tells Home the games changed.
func TestRemovedFolderScansNothing(t *testing.T) {
	scan := newStepScan(t)
	scan.all()
	before := scan.service.LibraryScanStatus().LibraryRevision
	scan.save(scan.a, scan.c)
	after := scan.ends()
	if len(after.Roots) != 2 || scanRow(after, "c").Games != 2 || after.LibraryRevision == before {
		t.Fatalf("status = %+v (revision before %d)", after, before)
	}
}

// A save during a long scan returns at once. The changed folder is read
// next, and then the folders the long scan had not finished.
func TestSaveDuringAScanGoesFirst(t *testing.T) {
	scan := newStepScan(t)
	scan.all()
	if _, err := scan.service.StartLibraryScan(t.Context()); err != nil {
		t.Fatal(err)
	}
	scan.reads(scan.a)
	scan.starts(scan.b)
	moved := scan.c
	moved.Path = t.TempDir()
	scan.save(scan.a, scan.b, moved)
	scan.starts(moved)
	mid := scan.service.LibraryScanStatus()
	if !mid.Running || scanRow(mid, "a").State != "done" || scanRow(mid, "b").State != "waiting" {
		t.Fatalf("status = %+v", mid)
	}
	scan.scanner.step <- struct{}{}
	scan.reads(scan.b)
	if after := scan.ends(); after.Error != "" || len(after.Roots) != 3 {
		// c is in the unfinished rest too, but was read already.
		t.Fatalf("status = %+v", after)
	}
}

// The scan at start-up is not the background scan, and gives way as well.
func TestSaveDuringTheFirstScanGoesFirst(t *testing.T) {
	scan := newStepScan(t)
	done := make(chan error, 1)
	go func() {
		_, err := scan.service.Scan(context.Background())
		done <- err
	}()
	scan.reads(scan.a)
	scan.starts(scan.b)
	moved := scan.c
	moved.Path = t.TempDir()
	scan.save(scan.a, scan.b, moved)
	scan.reads(moved)
	if err := <-done; err != nil {
		t.Fatalf("first scan: %v", err)
	}
	scan.reads(scan.b)
	scan.ends()
}

// The first games folder of a library is read once, and one added before any
// scan leaves the others for after it.
func TestFirstScanReadsEachFolderOnce(t *testing.T) {
	scan := newStepScan(t)
	added := catalog.Root{ID: "d", System: protocol.SystemNES, Path: t.TempDir()}
	scan.save(scan.a, scan.b, scan.c, added)
	scan.reads(added)
	scan.reads(scan.a)
	scan.reads(scan.b)
	scan.reads(scan.c)
	scan.ends()
}

func TestScanOneFolder(t *testing.T) {
	scan := newStepScan(t)
	scan.all()
	if _, err := scan.service.StartLibraryRootScan(t.Context(), "gone"); err == nil {
		t.Fatal("scanned a folder that is not configured")
	}
	status, err := scan.service.StartLibraryRootScan(t.Context(), "b")
	if err != nil || !status.Running {
		t.Fatalf("status = %+v, %v", status, err)
	}
	scan.starts(scan.b)
	// Asked again while it is read: once is enough.
	if _, err := scan.service.StartLibraryRootScan(t.Context(), "b"); err != nil {
		t.Fatal(err)
	}
	// Rescan all meanwhile reads every folder after it.
	if _, err := scan.service.StartLibraryScan(t.Context()); err != nil {
		t.Fatal(err)
	}
	scan.scanner.step <- struct{}{}
	scan.reads(scan.a)
	scan.reads(scan.b)
	scan.reads(scan.c)
	scan.ends()
}
