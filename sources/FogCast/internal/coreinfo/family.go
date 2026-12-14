package coreinfo

import (
	"errors"
	"io/fs"
	"os"
	"sort"
	"strings"

	"github.com/fes-system/fes/sources/software/corecatalog"
)

// Family returns the recorded entries whose catalog family_id is familyID
// (for example the ZX81 family: ZX81, ZX80, TS1000 and TS1500), the
// best-supported first (tier1, supported, experimental, diagnostic), then by
// label. Only installed cores have entries, so this lists the installed
// members. A nil store, or one that cannot be read, lists none.
func (s *Store) Family(familyID string) []Entry {
	if s == nil || familyID == "" {
		return nil
	}
	ids, err := s.coreIDs()
	if err != nil {
		return nil
	}
	var out []Entry
	for _, id := range ids {
		if e, ok, err := s.Get(id); err == nil && ok && e.Core.FamilyID == familyID {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := standingRank(out[i].Core.Standing), standingRank(out[j].Core.Standing); a != b {
			return a < b
		}
		return out[i].Core.Label < out[j].Core.Label
	})
	return out
}

func standingRank(s corecatalog.CoreStanding) int {
	switch s {
	case corecatalog.StandingTier1:
		return 0
	case corecatalog.StandingSupported:
		return 1
	case corecatalog.StandingExperimental:
		return 2
	case corecatalog.StandingDiagnostic:
		return 3
	default:
		return 4
	}
}

// InFamily reports whether coreID's recorded entry belongs to familyID.
func (s *Store) InFamily(coreID, familyID string) bool {
	if s == nil || familyID == "" {
		return false
	}
	e, ok, err := s.Get(coreID)
	return err == nil && ok && e.Core.FamilyID == familyID
}

// coreIDs lists the core ids with entries. The directory is read once, under
// the same lock as Put, so no write falls between the scan and the list.
func (s *Store) coreIDs() ([]string, error) {
	s.mu.Lock()
	if s.ids != nil {
		ids := sortedIDs(s.ids)
		s.mu.Unlock()
		return ids, nil
	}
	s.mu.Unlock()
	s.io.Lock()
	defer s.io.Unlock()
	names, err := os.ReadDir(s.dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ids == nil {
		s.ids = map[string]bool{}
		for _, n := range names {
			if id, ok := strings.CutSuffix(n.Name(), ".json"); ok && !n.IsDir() && coreIDRE.MatchString(id) {
				s.ids[id] = true
			}
		}
	}
	return sortedIDs(s.ids), nil
}

func sortedIDs(set map[string]bool) []string {
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Presented returns the recorded entries that carry a presentation block,
// ordered by presentation order, then core id. Rooms build their machine
// rows from it. A nil store, or one that cannot be read, returns none.
func (s *Store) Presented() []corecatalog.CoreV2 {
	if s == nil {
		return nil
	}
	ids, err := s.coreIDs()
	if err != nil {
		return nil
	}
	var out []corecatalog.CoreV2
	for _, id := range ids {
		if e, ok, err := s.Get(id); err == nil && ok && e.Core.Presentation != nil {
			out = append(out, e.Core)
		}
	}
	SortPresented(out)
	return out
}

// SortPresented orders cores by presentation order, then core id.
func SortPresented(cores []corecatalog.CoreV2) {
	sort.SliceStable(cores, func(i, j int) bool {
		a, b := cores[i], cores[j]
		ao, bo := 0, 0
		if a.Presentation != nil {
			ao = a.Presentation.Order
		}
		if b.Presentation != nil {
			bo = b.Presentation.Order
		}
		if ao != bo {
			return ao < bo
		}
		return a.CoreID < b.CoreID
	})
}
