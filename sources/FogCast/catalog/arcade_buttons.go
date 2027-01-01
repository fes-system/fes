package catalog

import (
	"slices"
	"strings"
)

// jtButtonOrder is how a JT MRA with no layout of its own lists the pad: the
// first button on A, the second on B, and so on.
var jtButtonOrder = []string{"A", "B", "X", "Y", "L", "R"}

// jtPadDefaults turns a JT MRA's default pad buttons into FES's, which go by
// place: A bottom, B right, X left, Y top.
//
// The standard order stays as it is, except in a fighting game with three
// punches and three kicks. Those get the Super Nintendo layout, punches above
// kicks: left, top, L and bottom, right, R. Any other order was chosen by the
// MRA's author for the places of a Super Nintendo pad, where A is right, B
// bottom, X top and Y left.
func jtPadDefaults(names, defaults string) string {
	pad := strings.Split(defaults, ",")
	for i := range pad {
		pad[i] = strings.TrimSpace(pad[i])
	}
	count := slices.Index(pad, "Start")
	if count < 1 {
		return defaults
	}
	game := pad[:count] // the rest are Start, Coin and the service buttons
	if count <= len(jtButtonOrder) && slices.Equal(game, jtButtonOrder[:count]) {
		if count != 6 || !punchesAndKicks(names) {
			return defaults
		}
		copy(game, []string{"X", "Y", "L", "A", "B", "R"})
		return strings.Join(pad, ",")
	}
	places := map[string]string{"A": "B", "B": "A", "X": "Y", "Y": "X"}
	for i, button := range game {
		if place := places[button]; place != "" {
			game[i] = place
		}
	}
	return strings.Join(pad, ",")
}

// punchesAndKicks reports whether a game's first six buttons are three punches
// and then three kicks, written out or as LP, MP, HP, LK, MK, HK.
func punchesAndKicks(names string) bool {
	list := strings.Split(strings.ToLower(names), ",")
	if len(list) < 6 {
		return false
	}
	for i, name := range list[:6] {
		name = strings.TrimSpace(name)
		word, letter := "punch", "p"
		if i >= 3 {
			word, letter = "kick", "k"
		}
		if !strings.HasSuffix(name, word) && !(len(name) == 2 && strings.HasSuffix(name, letter)) {
			return false
		}
	}
	return true
}
