// SPDX-License-Identifier: GPL-3.0-or-later

package hiddengames

import "testing"

func TestWHDLoadAndKnownFailures(t *testing.T) {
	if !WHDLoadFailsOn("fes.amiga") || !WHDLoadFailsOn("fes.amiga-ntsc") {
		t.Fatal("expected plain Amiga PAL/NTSC to reject WHDLoad")
	}
	if WHDLoadFailsOn("fes.amiga-1200") || WHDLoadFailsOn("fes.amiga-600") {
		t.Fatal("expected A1200/A600 to allow WHDLoad")
	}
	if !IsWHDLoadFile("amiga", "games/Turrican.lha") || !IsWHDLoadFile("amiga", "Pkg.ZIP") {
		t.Fatal("expected .lha and .zip on amiga to match WHDLoad")
	}
	if IsWHDLoadFile("amiga", "disk.adf") || IsWHDLoadFile("zx81", "game.zip") {
		t.Fatal("unexpected WHDLoad match for non-WHDLoad file")
	}

	h := ForCore("fes.amiga-ntsc", nil)
	if why := h.Why(Candidate{ID: "w1", System: "amiga", FileName: "Game.lha"}); why == "" {
		t.Fatal("expected WHDLoad game hidden on fes.amiga-ntsc")
	}

	// Lazy CRC-32 resolver only called when name+size match a KnownFailure.
	var calls int
	fail := KnownFailures[0] // ikplus.adf
	if why := h.Why(Candidate{
		ID:       "other",
		System:   "amiga",
		FileName: "other.adf",
		Size:     fail.Size,
		ResolveCRC32: func() (uint32, bool) {
			calls++
			return fail.CRC32, true
		},
	}); why != "" || calls != 0 {
		t.Fatalf("expected non-matching filename to skip CRC32 resolver: why=%q calls=%d", why, calls)
	}
	if why := h.Why(Candidate{
		ID:       "ik",
		System:   "amiga",
		FileName: "dir/" + fail.Name,
		Size:     fail.Size,
		ResolveCRC32: func() (uint32, bool) {
			calls++
			return fail.CRC32, true
		},
	}); why != fail.Why || calls != 1 {
		t.Fatalf("expected known failure match with 1 lazy call: why=%q calls=%d", why, calls)
	}

	// Player overrides win over built-in rules.
	over := ForCore("fes.amiga-ntsc", map[string]bool{"ik": false, "fine": true})
	if why := over.Why(Candidate{ID: "ik", System: "amiga", FileName: fail.Name, Size: fail.Size, CRC32: fail.CRC32}); why != "" {
		t.Fatalf("expected player unhide to win, got %q", why)
	}
	if why := over.Why(Candidate{ID: "fine", System: "amiga", FileName: "fine.adf", Size: 901120}); why != "You hid this game here." {
		t.Fatalf("expected player hide reason, got %q", why)
	}
}
