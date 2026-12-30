package fogcast

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

// brokenScanner gives each scan's folders to scan, which says how it ends.
type brokenScanner struct {
	mu    sync.Mutex
	scans [][]string
	scan  func(n int, roots []catalog.Root) (catalog.ScanReport, error)
}

func (s *brokenScanner) SetAdmissionGate(func(context.Context) (func(), error)) {}

func (s *brokenScanner) Scan(_ context.Context, roots []catalog.Root) (catalog.ScanReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for _, root := range roots {
		ids = append(ids, root.ID)
	}
	s.scans = append(s.scans, ids)
	return s.scan(len(s.scans), roots)
}

func (s *brokenScanner) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.scans)
}

func (s *brokenScanner) waitFor(t *testing.T, scans int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); s.count() < scans; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d scans, want %d", s.count(), scans)
		}
	}
}

// stays checks that no scan follows by itself.
func (s *brokenScanner) stays(t *testing.T, scans int) {
	t.Helper()
	time.Sleep(100 * time.Millisecond)
	if n := s.count(); n != scans {
		t.Fatalf("%d scans, want %d", n, scans)
	}
}

// reads waits until the folder id was read by a scan that came after the first ones.
func (s *brokenScanner) reads(t *testing.T, id string, after int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		s.mu.Lock()
		read := slices.ContainsFunc(s.scans[after:], func(ids []string) bool { return slices.Contains(ids, id) })
		s.mu.Unlock()
		if read {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s was not read again: %v", id, s.scans)
		}
	}
}

func newBrokenScan(t *testing.T, scan func(int, []catalog.Root) (catalog.ScanReport, error)) (*Service, *brokenScanner, []catalog.Root) {
	t.Helper()
	first, longest, look := scanRetryFirst, scanRetryLongest, scanLookLongest
	scanRetryFirst, scanRetryLongest, scanLookLongest = time.Millisecond, 2*time.Millisecond, 2*time.Millisecond
	scanner := &brokenScanner{scan: scan}
	roots := []catalog.Root{{ID: "a", System: protocol.SystemNES, Path: t.TempDir()}, {ID: "b", System: protocol.SystemSNES, Path: t.TempDir()}}
	service := newService(Config{Libraries: roots, RequestTimeout: time.Second, UploadTimeout: 2 * time.Second},
		Paths{Staging: t.TempDir()}, &fakeServiceCatalog{}, scanner, &fakeServicePreparer{}, &fakeServiceClient{})
	t.Cleanup(func() {
		_ = service.Close()
		scanRetryFirst, scanRetryLongest, scanLookLongest = first, longest, look
	})
	return service, scanner, roots
}

func wholeReport(roots []catalog.Root) catalog.ScanReport {
	var report catalog.ScanReport
	for _, root := range roots {
		report.Roots = append(report.Roots, catalog.RootReport{RootID: root.ID, System: root.System, Added: 1})
	}
	return report
}

func start(t *testing.T, service *Service) {
	t.Helper()
	if _, err := service.StartLibraryScan(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestAFolderThatWentAwayIsReadOnceItIsBack(t *testing.T) {
	service, scanner, roots := newBrokenScan(t, func(n int, roots []catalog.Root) (catalog.ScanReport, error) {
		report := wholeReport(roots)
		if n == 1 {
			report.Roots[1] = catalog.RootReport{RootID: "b", System: roots[1].System, Offline: true}
		}
		return report, nil
	})
	if err := os.Remove(roots[1].Path); err != nil {
		t.Fatal(err)
	}
	start(t, service)
	scanner.waitFor(t, 1)
	scanner.stays(t, 1) // it is only looked at while it is away
	if err := os.Mkdir(roots[1].Path, 0o755); err != nil {
		t.Fatal(err)
	}
	scanner.waitFor(t, 2)
	scanner.stays(t, 2)
	if got := scanner.scans[1]; len(got) != 1 || got[0] != "b" {
		t.Fatalf("read again: %v, want b alone", got)
	}
}

func TestAScanThatFailedGoesOn(t *testing.T) {
	service, scanner, _ := newBrokenScan(t, func(n int, roots []catalog.Root) (catalog.ScanReport, error) {
		if n == 1 {
			return catalog.ScanReport{}, errors.New("input/output error")
		}
		return wholeReport(roots), nil
	})
	start(t, service)
	scanner.waitFor(t, 2)
	time.Sleep(50 * time.Millisecond)
	if status := service.LibraryScanStatus(); status.Running || status.Error != "" || len(status.Roots) != 2 || status.Roots[0].State != "done" || status.Roots[1].State != "done" {
		t.Fatalf("status = %+v", status)
	}
	scanner.stays(t, scanner.count())
}

func TestADamagedFileIsNotReadForever(t *testing.T) {
	service, scanner, _ := newBrokenScan(t, func(_ int, roots []catalog.Root) (catalog.ScanReport, error) {
		report := wholeReport(roots)
		report.Roots[0].Unread = 1
		return report, nil
	})
	start(t, service)
	scanner.waitFor(t, 1+scanRetryLimit)
	scanner.stays(t, 1+scanRetryLimit)
}

func TestAFolderFESMayNotReadIsNotReadAgain(t *testing.T) {
	service, scanner, _ := newBrokenScan(t, func(int, []catalog.Root) (catalog.ScanReport, error) {
		return catalog.ScanReport{}, os.ErrPermission
	})
	start(t, service)
	scanner.waitFor(t, 1)
	scanner.stays(t, 1)
}

func TestAFolderThatIsAwayOutlastsAnotherFoldersFailure(t *testing.T) {
	for _, failure := range []error{errors.New("input/output error"), os.ErrPermission} {
		service, scanner, roots := newBrokenScan(t, func(n int, roots []catalog.Root) (catalog.ScanReport, error) {
			report := wholeReport(roots)
			switch n {
			case 1:
				report.Roots[0].Offline = true
			case 2:
				return catalog.ScanReport{}, failure
			}
			return report, nil
		})
		away := roots[0].Path
		if err := os.Remove(away); err != nil {
			t.Fatal(err)
		}
		if _, err := service.Scan(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := service.StartLibraryRootScan(t.Context(), "b"); err != nil {
			t.Fatal(err)
		}
		scanner.waitFor(t, 2)
		if err := os.Mkdir(away, 0o755); err != nil {
			t.Fatal(err)
		}
		scanner.reads(t, "a", 2)
	}
}

func TestAScanThatIsWaitedForIsFollowedUpToo(t *testing.T) {
	service, scanner, _ := newBrokenScan(t, func(n int, roots []catalog.Root) (catalog.ScanReport, error) {
		report := wholeReport(roots)
		switch n {
		case 1:
			return catalog.ScanReport{}, errors.New("input/output error")
		case 2:
			report.Roots[0].Unread = 1
		}
		return report, nil
	})
	if _, err := service.Scan(t.Context()); err == nil {
		t.Fatal("the first scan did not fail")
	}
	scanner.waitFor(t, 3)
	scanner.stays(t, 3)
}
