package fogcast

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
)

// A share or drive can go away while it is read. The scan ends then, and its
// folders are read again by themselves once they answer.
var (
	scanRetryFirst   = 5 * time.Second
	scanRetryLongest = 10 * time.Minute
	// A folder that is away is only looked at, which costs next to nothing.
	scanLookLongest = time.Minute
)

// scanRetryLimit is how often a folder that is there, but can't be read
// whole, is read again: a damaged file stays unreadable.
const scanRetryLimit = 8

type scanRetry struct {
	due   time.Time
	wait  time.Duration // until the next reading, doubled after each
	look  time.Duration // until the next look at a folder that is away
	tried bool          // read again since the last plan
	reads int
	away  bool // the last scan could not reach it
}

// planScanRetriesLocked follows a scan that ended: unfinished are the folders
// it could not read whole, true for those it could not reach. The caller
// holds scanMu.
func (s *Service) planScanRetriesLocked(unfinished map[string]bool) {
	for id := range s.scanRetries {
		if _, ok := unfinished[id]; !ok {
			delete(s.scanRetries, id)
		}
	}
	for id, away := range unfinished {
		retry := s.scanRetries[id]
		if retry == nil {
			if s.scanRetries == nil {
				s.scanRetries = map[string]*scanRetry{}
			}
			retry = &scanRetry{due: time.Now().Add(scanRetryFirst), wait: scanRetryFirst, look: scanRetryFirst}
			s.scanRetries[id] = retry
		}
		if retry.tried {
			retry.tried = false
			retry.wait = min(2*retry.wait, scanRetryLongest)
			retry.look = scanRetryFirst
			retry.due = time.Now().Add(retry.wait)
		}
		retry.away = away
	}
	s.armScanRetryLocked()
}

// unfinishedRoots are the folders of report to read again.
func unfinishedRoots(report catalog.ScanReport) map[string]bool {
	unfinished := map[string]bool{}
	for _, root := range report.Roots {
		if root.Offline || root.Unread > 0 {
			unfinished[root.RootID] = root.Offline
		}
	}
	return unfinished
}

// owedRootsLocked are the folders to read again after a scan that failed
// with err: those it had to read, and those that waited for it already. The
// caller holds scanMu.
func (s *Service) owedRootsLocked(err error) map[string]bool {
	owed := map[string]bool{}
	for id, retry := range s.scanRetries {
		owed[id] = retry.away && !s.scanQueue.reads(id)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, fs.ErrPermission) {
		return owed
	}
	for _, root := range s.libraryRootsSnapshot() {
		if s.scanQueue.reads(root.ID) {
			owed[root.ID] = false
		}
	}
	return owed
}

// planScanRetriesAfter follows a scan that its caller waited for. A
// background scan that waits behind it plans when it ends.
func (s *Service) planScanRetriesAfter(report catalog.ScanReport, err error) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if s.scanActive {
		return
	}
	if err != nil {
		s.planScanRetriesLocked(s.owedRootsLocked(err))
	} else {
		s.planScanRetriesLocked(unfinishedRoots(report))
	}
}

func (s *Service) armScanRetryLocked() {
	if s.scanRetryTimer != nil {
		s.scanRetryTimer.Stop()
		s.scanRetryTimer = nil
	}
	var next time.Time
	for _, retry := range s.scanRetries {
		if !retry.tried && (retry.away || retry.reads < scanRetryLimit) && (next.IsZero() || retry.due.Before(next)) {
			next = retry.due
		}
	}
	if !next.IsZero() && !s.closing {
		s.scanRetryTimer = time.AfterFunc(max(0, time.Until(next)), s.retryUnfinishedRoots)
	}
}

// retryUnfinishedRoots reads the folders that are due and answer again. The
// scan plans what comes after it.
func (s *Service) retryUnfinishedRoots() {
	if !s.beginCatalogScan() {
		return
	}
	defer s.endCatalogScan()
	var due []catalog.Root
	configured := s.libraryRootsSnapshot()
	s.scanMu.Lock()
	now := time.Now()
	for id, retry := range s.scanRetries {
		i := slices.IndexFunc(configured, func(root catalog.Root) bool { return root.ID == id })
		if i < 0 {
			delete(s.scanRetries, id)
		} else if !retry.tried && !retry.due.After(now) && (retry.away || retry.reads < scanRetryLimit) {
			due = append(due, configured[i])
		}
	}
	s.scanMu.Unlock()

	// A server that is silent holds each look up for a while.
	answers := make([]bool, len(due))
	var looks sync.WaitGroup
	for i, root := range due {
		looks.Go(func() { answers[i] = folderAnswers(root.Path) })
	}
	looks.Wait()

	var ready libraryScanScope
	back := false
	s.scanMu.Lock()
	for i, root := range due {
		retry := s.scanRetries[root.ID]
		if retry == nil {
			continue
		}
		if !answers[i] {
			retry.away = true
			retry.look = min(2*retry.look, scanLookLongest)
			retry.due = time.Now().Add(retry.look)
			continue
		}
		back = back || retry.away
		retry.tried = true
		retry.reads++
		ready.rootIDs = append(ready.rootIDs, root.ID)
	}
	// The scan under way reads them after what it has to read already, and
	// plans again when it ends.
	active := s.scanActive
	if active && !ready.empty() {
		s.scanQueue.rest = s.scanQueue.rest.plus(ready)
		rows := s.scanRootsStatusLocked(libraryScanScope{})
		s.scanStatusMu.Lock()
		s.showQueuedLibraryScanLocked(rows)
		s.scanStatusMu.Unlock()
	}
	s.armScanRetryLocked()
	s.scanMu.Unlock()
	if ready.empty() {
		return
	}
	if back && s.gamesPlaces != nil {
		s.gamesPlaces.retryOffline()
	}
	if !active {
		_, _ = s.startLibraryScan(context.Background(), ready)
	}
}

// folderAnswers reports whether path is a folder that can be listed now.
func folderAnswers(path string) bool {
	folder, err := os.Open(path)
	if err != nil {
		return false
	}
	defer folder.Close()
	_, err = folder.Readdirnames(1)
	return err == nil || errors.Is(err, io.EOF)
}
