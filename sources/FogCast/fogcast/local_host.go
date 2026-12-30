package fogcast

import (
	"context"

	"github.com/fes-system/fes/sources/software/catalog"
)

const (
	// ShelfEmpty is the unfiltered library notice when configured roots
	// are online and contain no games.
	ShelfEmpty = "No games in this library yet."
	// ShelfMissing is the notice when every configured content root is
	// missing and the catalog has no saved rows.
	ShelfMissing = "The game files for this library can't be found."
	// ShelfOffline is the notice when saved rows remain but their files
	// are not on this machine. The kit footer uses the same sentence.
	ShelfOffline = "Offline, showing your saved list"
)

// LocalShelfNotice explains an empty or offline local shelf from the last
// successful scan and the saved catalog rows. It returns an empty string
// when the shelf has playable local files, or when no scan has completed.
func (s *Service) LocalShelfNotice(ctx context.Context) string {
	if s == nil || ctx.Err() != nil {
		return ""
	}
	s.libraryMu.RLock()
	ok := s.lastScanOK
	report := s.lastScan
	s.libraryMu.RUnlock()
	if !ok {
		return ""
	}
	counts, err := s.catalog.ShelfCounts(ctx)
	if err != nil {
		return ""
	}
	return shelfNotice(report, counts)
}

func shelfNotice(report catalog.ScanReport, counts catalog.ShelfCounts) string {
	roots := 0
	offlineRoots := 0
	for _, root := range report.Roots {
		roots++
		if root.Offline {
			offlineRoots++
		}
	}
	allRootsOffline := roots > 0 && offlineRoots == roots
	if counts.User > 0 && (allRootsOffline || counts.Online == 0) {
		return ShelfOffline
	}
	// Built-in rows are a shelf. The empty and missing sentences are only
	// for a catalog that has no rows at all.
	if counts.Total == 0 && allRootsOffline {
		return ShelfMissing
	}
	if counts.Total == 0 {
		return ShelfEmpty
	}
	return ""
}
