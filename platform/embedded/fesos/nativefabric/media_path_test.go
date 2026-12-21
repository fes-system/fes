// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import "testing"

func TestMediaPathMatches(t *testing.T) {
	cases := []struct {
		active, candidate string
		want              bool
	}{
		// FAT32 is case-insensitive.
		{"FES/GAME.P", "FES/GAME.P", true},
		{"FES/GAME.P", "fes/game.p", true},
		{"FES/GAME.P", "/Fes/Game.p", true},
		{"FES/GAME.P", "fes", true},
		{"FES/GAME.P", "fes/other.p", false},
		{"FES/GAME.P", "fe", false},

		// fesdata3 (ext4) is case-sensitive.
		{"fesdata3/games/Manic.p", "fesdata3/games/Manic.p", true},
		{"fesdata3/games/Manic.p", "/fesdata3/games/Manic.p", true},
		{"fesdata3/games/Manic.p", "fesdata3/games", true},
		{"fesdata3/games/Manic.p", "fesdata3/games/manic.p", false},
		{"fesdata3/games/Manic.p", "FESDATA3/games/Manic.p", false},
		{"fesdata3/games/Manic.p", "fesdata3/game", false},
	}
	for _, tc := range cases {
		if got := mediaPathMatches(tc.active, tc.candidate); got != tc.want {
			t.Errorf("mediaPathMatches(%q, %q) = %t, want %t", tc.active, tc.candidate, got, tc.want)
		}
	}
}
