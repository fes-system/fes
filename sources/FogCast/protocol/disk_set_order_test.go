package protocol

import (
	"math/rand"
	"slices"
	"testing"
)

func TestDiskNamesPutTheStartingDiskFirst(t *testing.T) {
	for _, want := range [][]string{
		{"Game (Europe) (Disk 1).ipf", "Game (Europe) (Disk 2).ipf", "Game (Europe) (Disk 10).ipf"},
		{"Game (Disk 1 of 2).adf", "Game (Disk 2 of 2).adf"},
		{"Game (Germany) (AGA) (Disk A).ipf", "Game (Germany) (AGA) (Disk B).ipf"},
		{"Game (Europe) (Program Disk).ipf", "Game (Europe) (Data Disk).ipf"},
		{"Game (Program Disk).ipf", "Game (Data Disk 1).ipf", "Game (Data Disk 2).ipf"},
		{"Game (Boot Disk).ipf", "Game (Disk 00).ipf", "Game (Disk 01).ipf"},
		{"Game (Main Disk).ipf", "Game (Disk 1).ipf", "Game (Disk 2).ipf"},
		{"Game (Startup, Dual Play).ipf", "Game (Disk 2).ipf", "Game (Save Disk).ipf"},
		{"Game (Start-Up Disk).ipf", "Game (Animations Disk).ipf"},
		// "Game" in a title says nothing about the disk.
		{"Board Game 2.adf", "Board Game 10.adf"},
	} {
		got := slices.Clone(want)
		for range 5 {
			rand.Shuffle(len(got), func(i, j int) { got[i], got[j] = got[j], got[i] })
			slices.SortStableFunc(got, CompareDiskNames)
			if !slices.Equal(got, want) {
				t.Fatalf("got %q, want %q", got, want)
			}
		}
	}
}
