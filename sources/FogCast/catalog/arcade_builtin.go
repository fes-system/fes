package catalog

import (
	"embed"
	"path"
	"slices"
	"strings"
	"sync"
)

// The MRAs of the FES arcade ports (arcademra/README.md). With them a MAME
// zip in an arcade library is a game of its own, launched by its zip's path.
//
//go:embed arcademra/*.mra
var arcadeMRAFiles embed.FS

type builtinArcadeGame struct {
	title string // the MRA's file name, as for an .mra in the library
	mra   []byte
	zips  []string // the zips it reads, in its order, without folders
}

// builtinArcadeGames is every built-in game by each zip it reads.
var builtinArcadeGames = sync.OnceValue(func() map[string]*builtinArcadeGame {
	games := map[string]*builtinArcadeGame{}
	entries, err := arcadeMRAFiles.ReadDir("arcademra")
	if err != nil {
		panic(err)
	}
	for _, entry := range entries {
		data, err := arcadeMRAFiles.ReadFile("arcademra/" + entry.Name())
		if err != nil {
			panic(err)
		}
		game := &builtinArcadeGame{title: strings.TrimSuffix(entry.Name(), path.Ext(entry.Name())), mra: data}
		for _, match := range mraZIPs.FindAllSubmatch(mraComment.ReplaceAll(data, nil), -1) {
			for _, name := range strings.Split(string(match[1]), "|") {
				name = strings.ToLower(path.Base(strings.TrimSpace(name)))
				if games[name] == nil {
					games[name] = game
					game.zips = append(game.zips, name)
				}
			}
		}
	}
	return games
})

// builtinArcade is the built-in game a MAME zip holds, or nil.
func builtinArcade(name string) *builtinArcadeGame {
	return builtinArcadeGames()[strings.ToLower(path.Base(name))]
}

// ArcadeSet is a built-in game and the MAME zip that is enough to play it.
type ArcadeSet struct {
	Title string `json:"title"`
	File  string `json:"file"`
}

var arcadeSetsByCore = sync.OnceValue(func() map[string][]ArcadeSet {
	sets, seen := map[string][]ArcadeSet{}, map[*builtinArcadeGame]bool{}
	for _, game := range builtinArcadeGames() {
		if seen[game] {
			continue
		}
		seen[game] = true
		if id, err := mraCoreID(decodeMRA(game.mra)); err == nil {
			sets[id] = append(sets[id], ArcadeSet{Title: game.title, File: game.zips[0]})
		}
	}
	for _, list := range sets {
		slices.SortFunc(list, func(a, b ArcadeSet) int { return strings.Compare(a.Title, b.Title) })
	}
	return sets
})

// ArcadeSets lists the built-in games a core plays, by title.
func ArcadeSets(coreID string) []ArcadeSet { return arcadeSetsByCore()[coreID] }

// dropRepeatedArcadeGames keeps one candidate per built-in game. A readable
// file wins over a broken one, then an .mra in the library with the same name,
// then the zip its MRA names first, so a split set's parent and clone zips are
// one game.
func dropRepeatedArcadeGames(candidates []Candidate) []Candidate {
	rank := func(candidate Candidate) int {
		r := 0 // An .mra.
		if game := builtinArcade(candidate.RelativePath); game != nil {
			r = 1 + slices.Index(game.zips, strings.ToLower(path.Base(candidate.RelativePath)))
		}
		if candidate.State != SourceStateAvailable {
			r += 1 << 16
		}
		return r
	}
	best := map[string]int{}
	for i, candidate := range candidates {
		title := strings.ToLower(candidate.Title)
		if current, ok := best[title]; !ok || rank(candidate) < rank(candidates[current]) {
			best[title] = i
		}
	}
	kept := make([]Candidate, 0, len(candidates))
	for i, candidate := range candidates {
		if builtinArcade(candidate.RelativePath) == nil || best[strings.ToLower(candidate.Title)] == i {
			kept = append(kept, candidate)
		}
	}
	return kept
}
