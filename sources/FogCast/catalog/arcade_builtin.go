package catalog

import (
	"embed"
	"path"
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

// dropRepeatedArcadeGames keeps one candidate per built-in game. An .mra in
// the library with the same name wins, then the zip its MRA names first, so a
// split set's parent and clone zips are one game.
func dropRepeatedArcadeGames(candidates []Candidate) []Candidate {
	const mraRank = -1
	best := map[string]int{}
	rank := func(candidate Candidate) int {
		if game := builtinArcade(candidate.RelativePath); game != nil {
			name := strings.ToLower(path.Base(candidate.RelativePath))
			for i, zip := range game.zips {
				if zip == name {
					return i
				}
			}
		}
		return mraRank
	}
	for _, candidate := range candidates {
		title, r := strings.ToLower(candidate.Title), rank(candidate)
		if current, ok := best[title]; !ok || r < current {
			best[title] = r
		}
	}
	kept := candidates[:0]
	for _, candidate := range candidates {
		title, r := strings.ToLower(candidate.Title), rank(candidate)
		if r != mraRank {
			if best[title] != r {
				continue
			}
			best[title] = mraRank // The same zip in a second folder.
		}
		kept = append(kept, candidate)
	}
	return kept
}
