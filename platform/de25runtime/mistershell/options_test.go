// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	"github.com/fes-system/fes/sources/software/coreoptions"
)

func (d *Driver) Options(ctx context.Context) (coreoptions.Schema, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	visible, err := d.visibleOptions(ctx, false)
	return optionSchema(visible), err
}

func (d *Driver) ApplyOptions(ctx context.Context, values map[string]uint16) error {
	return d.ConfigureOptions(ctx, func(coreoptions.Schema) map[string]uint16 { return values })
}

func openOptionDriver(t *testing.T, config string) (*Driver, *fakeShellIO) {
	t.Helper()
	clock := newFakeClock()
	io := newFakeShellIO(config, true)
	driver, err := Open(t.Context(), io, computer.Limits{Timeout: time.Second, MaxPolls: 64, Now: clock.Now, Yield: clock.Yield}, 3)
	if err != nil {
		t.Fatal(err)
	}
	return driver, io
}

func TestOptionStatusAcrossLaunch(t *testing.T) {
	// NES uses the new decimal and legacy syntax in the same menu.
	const config = "NES;;FS,NESFDSNSF;O[72:70],System Type,Auto,NTSC,PAL,Dendy,Vs.;" +
		"P1,Audio & Video;P1oFH,Palette,Kitrinx,Smooth,Wavebeam,Sony CXA,PC-10 Better,Custom;" +
		"P1OUV,Audio Enable,Both,Internal,Cart Expansion,None;" +
		"H8P5,Vs. DIPs;H8P5O[73],Switch 0,Off,On;H8P5O[80],Switch 7,Off,On;R0,Reset;"
	ctx := t.Context()
	driver, io := openOptionDriver(t, config)
	pre, err := driver.Options(ctx)
	if err != nil || pre.Validate() != nil || pre.Layout != "fes.mister-shell" || len(pre.Options) != 3 {
		t.Fatalf("prelaunch: %+v, %v", pre, err)
	}
	if pre.Options[1].Group != "Audio & Video" || pre.Options[0].Choices[4].Label != "Vs." {
		t.Fatalf("metadata: %+v", pre.Options)
	}
	choices := map[string]uint16{pre.Options[0].Key: 4, pre.Options[1].Key: 3, pre.Options[2].Key: 2}
	want := []uint16{0x1e, 1, 1 << 15, 1 << 15, 1, 1 << 8, 0, 0, 0}
	checkStatus := func() {
		t.Helper()
		if got := io.userCmds[len(io.userCmds)-1]; !slices.Equal(got, want) {
			t.Fatalf("status: %x want %x", got, want)
		}
	}
	if err := driver.ApplyOptions(ctx, choices); err != nil {
		t.Fatal(err)
	}
	checkStatus()
	if err := driver.Start(ctx); err != nil {
		t.Fatal(err)
	}
	want[1] = 0
	checkStatus()
	if err := driver.LoadMedia(ctx, []byte{1, 2}); err != nil {
		t.Fatal(err)
	}
	post, err := driver.Options(ctx)
	if err != nil || len(post.Options) != 5 || post.Options[4].Group != "Vs. DIPs" {
		t.Fatalf("after load: %+v, %v", post, err)
	}
	choices[post.Options[3].Key] = 1
	choices[post.Options[4].Key] = 1
	if err := driver.ApplyOptions(ctx, choices); err != nil {
		t.Fatal(err)
	}
	want[5] |= 1 << 9
	want[6] = 1
	checkStatus()
	io.mask = 1 << 8
	if err := driver.ApplyOptions(ctx, choices); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("hidden DIP accepted: %v", err)
	}
	if io.userCmds[len(io.userCmds)-1][0] != 0x2e {
		t.Fatal("hidden DIP selection changed status")
	}
	post, err = driver.Options(ctx)
	if err != nil || len(post.Options) != 3 {
		t.Fatalf("hidden DIP page: %+v, %v", post, err)
	}
	if err := driver.ApplyOptions(ctx, nil); err != nil {
		t.Fatal(err)
	}
	clear(want[1:])
	want[5] = 1 << 8 // The region must remain unchanged after FileIO.
	checkStatus()
}

func TestOptionGates(t *testing.T) {
	driver, io := openOptionDriver(t, "SNES;;OEF,Video Region,Auto,NTSC,PAL;D0O1,First,A,B;d0O2,Second,A,B;H0P1,Page;P1O3,Third,A,B;h0H1O4,Fourth,A,B;")
	ctx := t.Context()
	if err := driver.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mask   uint16
		labels []string
	}{
		{0, []string{"Video Region", "First", "Third"}},
		{1, []string{"Video Region", "Second", "Fourth"}},
		{3, []string{"Video Region", "Second"}},
	} {
		io.mask = tc.mask
		s, err := driver.Options(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, o := range s.Options {
			got = append(got, o.Label)
		}
		if !slices.Equal(got, tc.labels) {
			t.Fatalf("mask %x: %v want %v", tc.mask, got, tc.labels)
		}
	}
}

func TestUnsupportedAndAliasedOptions(t *testing.T) {
	cfg := "TEST;;DIP;J1,A,B;R0,Reset;O0,Reset,No,Yes;O[128],Outside,A,B;O[6:7],Reversed,A,B;" +
		"O[+8],Invalid,A,B;O9,Too many,A,B,C;OA,,A,B;OB,Missing,A,;OC,Control\n,A,B;" +
		"O12,One,A,B;O23,Two,A,B;T4,Pulse;O4,Alias,A,B;H5O5,Hidden,A,B;O5,Alias,A,B;" +
		"HGOD,Unknown condition,A,B;P1OE,Unknown page,A,B;O[127],Last,No,Yes;OF,Truncated,A,B"
	driver, io := openOptionDriver(t, cfg)
	ctx := t.Context()
	s, err := driver.Options(ctx)
	if err != nil || len(s.Options) != 1 || s.Options[0].Label != "Last" {
		t.Fatalf("unexpected options %+v, %v", s, err)
	}
	key := s.Options[0].Key
	s.Options[0].Choices[0].Label = "changed"
	again, _ := driver.Options(ctx)
	if again.Options[0].Choices[0].Label != "No" {
		t.Fatal("Options returned mutable driver state")
	}
	changed := parseOptions(strings.Replace(cfg, "No,Yes;OF", "Yes,No;OF", 1))
	if len(changed) != 1 || key == changed[0].option.Key {
		t.Fatal("stale choice survived changed encoding")
	}
	before := len(io.userCmds)
	for _, values := range []map[string]uint16{{key: 2}, {key: 1, "unknown": 0}} {
		if err := driver.ApplyOptions(ctx, values); !errors.Is(err, computer.ErrArgument) {
			t.Fatalf("accepted invalid values: %v", err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := driver.ApplyOptions(cancelled, map[string]uint16{key: 1}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	if err := driver.ApplyOptions(ctx, map[string]uint16{key: 0}); err != nil {
		t.Fatal(err)
	}
	if before != len(io.userCmds) {
		t.Fatal("invalid or unchanged values caused a status write")
	}
	if err := driver.ApplyOptions(ctx, map[string]uint16{key: 1}); err != nil {
		t.Fatal(err)
	}
	if got := io.userCmds[before]; !slices.Equal(got, []uint16{0x1e, 1, 0, 0, 0, 0, 0, 0, 1 << 15}) {
		t.Fatalf("last status bit: %x", got)
	}
}

func TestShellServiceOptionsExcluded(t *testing.T) {
	cfg := "NEOGEO;;O1,BIOS,A,B;O2,System Type,A,B;O3,AutoSave,No,Yes;O4,Save to SDCard,No,Yes;" +
		"O5,Automount Memory Card 1,A,B;O6,Savestates to SDCard,A,B;O7,Savestate Slot,A,B;" +
		"O8,Autoincrement Slot,A,B;O9,SNAC,A,B;OA,SNAC MemCard,A,B;OB,Pause when OSD is open,A,B;" +
		"OC,Pause when OSD open,A,B;OD,Cheats Enabled,A,B;OE,Aspect ratio,A,B;OF,Video Mode,A,B,,C;"
	got := parseOptions(cfg)
	if len(got) != 1 || !got[0].retunes || len(got[0].option.Choices) != 2 {
		t.Fatalf("unexpected Neo Geo options: %+v", got)
	}
}

func TestProtectedClockAcrossFileIO(t *testing.T) {
	for _, tc := range []struct{ core, option string }{
		{"NES", "System Type"}, {"SNES", "Video Region"}, {"NEOGEO", "Video Mode"},
		{"MegaDrive", "Region"}, {"MegaDrive", "Auto Region"}, {"MegaDrive", "Priority"},
	} {
		t.Run(tc.core+" "+tc.option, func(t *testing.T) {
			ctx := t.Context()
			driver, io := openOptionDriver(t, tc.core+";;F,ROM;O[16:15],"+tc.option+",Auto,NTSC,PAL;O[17],Sound,Off,On;")
			if err := driver.Start(ctx); err != nil {
				t.Fatal(err)
			}
			resolve := func(s coreoptions.Schema) map[string]uint16 {
				return map[string]uint16{s.Options[0].Key: 2}
			}
			if err := driver.LoadCartridge(ctx, Cartridge{game: []byte{1, 2}}, "rom", resolve); err != nil {
				t.Fatal(err)
			}
			if err := driver.ConfigureOptions(ctx, func(s coreoptions.Schema) map[string]uint16 {
				return map[string]uint16{s.Options[0].Key: 1, s.Options[1].Key: 1}
			}); err != nil {
				t.Fatal(err)
			}
			if got := io.userCmds[len(io.userCmds)-1]; !slices.Equal(got, []uint16{0x1e, 0, 3, 0, 0, 0, 0, 0, 0}) {
				t.Fatalf("post-transfer setting retuned the memory PLL: %x", got)
			}
			io.fileCmds = nil
			reset := func(coreoptions.Schema) map[string]uint16 { return nil }
			if err := driver.LoadCartridge(ctx, Cartridge{game: []byte{3}}, "rom", reset); !errors.Is(err, computer.ErrArgument) || len(io.fileCmds) != 0 {
				t.Fatalf("accepted unsafe cartridge replacement: %v", err)
			}
		})
	}
}

func TestCartridgeRejectsInvalidBootEnvelopeBeforeFileIO(t *testing.T) {
	driver, io := openOptionDriver(t, "NES;;F,NESFDSNSF;")
	header := "FESBOOT1"
	for _, data := range []string{
		header,
		header + "\x00\x00\x00\x00",
		header + "\x05\x00\x00\x00",
		header + "\x01\x00\x00\x00",
		header + "\x01\x00\x00\x00\x00\x01\x00\x00\x01\x00\x00\x00xy",
		header + "\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00xy",
		header + "\x01\x00\x00\x00\x00\x00\x00\x00\xff\xff\xff\xffxy",
		header + "\x01\x00\x00\x00\x00\x00\x00\x00\x02\x00\x00\x00xy",
	} {
		if err := driver.LoadMedia(t.Context(), []byte(data)); !errors.Is(err, computer.ErrArgument) || len(io.fileCmds) != 0 {
			t.Fatalf("invalid envelope %q reached FileIO: %v", data, err)
		}
	}
}

func TestDriverCoreOptionsAndSetCoreOption(t *testing.T) {
	driver, _ := openOptionDriver(t, "NES;;O1,Aspect,4:3,16:9;O23,Region,Auto,NTSC,PAL;")
	opts, err := driver.CoreOptions(t.Context())
	if err != nil {
		t.Fatalf("CoreOptions: %v", err)
	}
	if len(opts) != 2 || opts[0].ID != 1 || opts[0].Label != "Aspect" || opts[0].Value != 0 || opts[1].ID != 2 || opts[1].Label != "Region" || len(opts[1].Values) != 3 {
		t.Fatalf("unexpected CoreOptions: %+v", opts)
	}
	// Update option 2 to PAL (2) and verify option 1 stays untouched.
	updated, err := driver.SetCoreOption(t.Context(), 2, 2)
	if err != nil {
		t.Fatalf("SetCoreOption(2, 2): %v", err)
	}
	if updated[0].Value != 0 || updated[1].Value != 2 {
		t.Fatalf("unexpected updated options: %+v", updated)
	}
	// Update option 1 to 16:9 (1) and verify option 2 stays 2.
	updated, err = driver.SetCoreOption(t.Context(), 1, 1)
	if err != nil {
		t.Fatalf("SetCoreOption(1, 1): %v", err)
	}
	if updated[0].Value != 1 || updated[1].Value != 2 {
		t.Fatalf("option 2 clobbered: %+v", updated)
	}
	// Reject out-of-range value and unknown ID.
	if _, err := driver.SetCoreOption(t.Context(), 1, 5); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected ErrArgument for out-of-range value, got %v", err)
	}
	if _, err := driver.SetCoreOption(t.Context(), 99, 0); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected ErrArgument for unknown option ID, got %v", err)
	}
}
