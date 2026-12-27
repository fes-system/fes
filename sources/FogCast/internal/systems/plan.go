package systems

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

// A FolderPlan is what one games folder holding many systems holds: the
// folder each system's games are in, and how many files FES could not place.
type FolderPlan struct {
	Systems []PlannedFolder
	// Unplaced counts game files whose type more than one system reads,
	// outside every folder a system's name matched (a .bin or .zip at the
	// top, say). Capped like the counts.
	Unplaced int
}

// A PlannedFolder is one system's games in a folder plan. Path is the
// folder whose name matched the system (Loose false), or the plan's root
// when the system's games sit there by a file type no other system reads.
type PlannedFolder struct {
	System    protocol.System
	Path      string
	RelPath   string
	GameCount int
	Loose     bool
}

// archiveExt are file types that hold another file; the type says nothing
// about the system.
var archiveExt = map[string]bool{".zip": true, ".7z": true}

// planWalkLimit bounds the entries PlanFolder reads outside the matched
// folders, so a huge share answers quickly; counts stop at maxCount.
const planWalkLimit = 20000

// PlanFolder sorts one games folder into systems, first by folder name (a
// system's folder aliases, as games-folder suggestions match them), then
// by file type: a file only one system reads belongs to that system (an
// archive never does). extensions
// lists each system's file types; systems are tried in order and the first
// folder that matches a system wins. A folder named BIOS, hidden entries and
// links are skipped.
func PlanFolder(root string, order []protocol.System, extensions map[protocol.System][]string, maxCount int) FolderPlan {
	var plan FolderPlan
	root = filepath.Clean(strings.TrimSpace(root))
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return plan
	}
	if maxCount <= 0 {
		maxCount = defaultMaxSuggestedGameCount
	}
	owners := map[string][]protocol.System{}
	for _, sys := range order {
		for ext := range normalizeExtensions(extensions[sys]) {
			owners[ext] = append(owners[ext], sys)
		}
	}
	matched := map[string]struct{}{}
	byFolder := map[protocol.System]bool{}
	for _, sys := range order {
		for _, m := range MatchSuggestedFolders(root, sys, nil, extensions[sys], maxCount) {
			if m.GameCount <= 0 {
				continue
			}
			if _, taken := matched[m.Path]; taken {
				continue
			}
			matched[m.Path] = struct{}{}
			byFolder[sys] = true
			plan.Systems = append(plan.Systems, PlannedFolder{System: sys, Path: m.Path, RelPath: m.RelPath, GameCount: m.GameCount})
			break
		}
	}
	loose := map[protocol.System]int{}
	seen := 0
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if seen >= planWalkLimit {
				return
			}
			seen++
			name := e.Name()
			if name == "" || strings.HasPrefix(name, ".") || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			path := filepath.Join(dir, name)
			if e.IsDir() {
				if _, taken := matched[path]; taken || strings.EqualFold(name, "BIOS") || depth >= 4 {
					continue
				}
				walk(path, depth+1)
				continue
			}
			if !e.Type().IsRegular() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(name))
			systems := owners[ext]
			if archiveExt[ext] && len(systems) > 0 {
				// A zip may hold any system's game: only a folder name
				// places it.
				if plan.Unplaced < maxCount {
					plan.Unplaced++
				}
				continue
			}
			switch {
			case len(systems) == 1:
				if !byFolder[systems[0]] && loose[systems[0]] < maxCount {
					loose[systems[0]]++
				}
			case len(systems) > 1 && plan.Unplaced < maxCount:
				plan.Unplaced++
			}
		}
	}
	walk(root, 0)
	for _, sys := range order {
		if n := loose[sys]; n > 0 {
			plan.Systems = append(plan.Systems, PlannedFolder{System: sys, Path: root, GameCount: n, Loose: true})
		}
	}
	sort.SliceStable(plan.Systems, func(i, j int) bool { return plan.Systems[i].GameCount > plan.Systems[j].GameCount })
	return plan
}
