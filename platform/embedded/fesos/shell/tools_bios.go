// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
)

const (
	biosScanMaxDepth   = 4
	biosScanMaxEntries = 2048
)

// BIOSSpec describes one known system BIOS or firmware image used by FES cores.
type BIOSSpec struct {
	ID            string
	CoreID        string
	Label         string
	Required      bool
	DestPath      string
	AltPaths      []string
	AcceptedSizes []int64
	Candidates    []string
}

var knownBIOSSpecs = []BIOSSpec{
	{
		ID:            "dc-bios",
		CoreID:        "fes.dreamcast",
		Label:         "Dreamcast BIOS",
		Required:      true,
		DestPath:      "/fesdata3/firmware/dc/dc_boot.bin",
		AcceptedSizes: []int64{2 << 20},
		Candidates:    []string{"dc_boot.bin", "dc_bios.bin"},
	},
	{
		ID:            "dc-flash",
		CoreID:        "fes.dreamcast",
		Label:         "Dreamcast Flash",
		Required:      false,
		DestPath:      "/fesdata3/firmware/dc/dc_flash.bin",
		AcceptedSizes: []int64{128 << 10},
		Candidates:    []string{"dc_flash.bin"},
	},
	{
		ID:            "zx81",
		CoreID:        "fes.zx81",
		Label:         "ZX81 BASIC ROM",
		Required:      true,
		DestPath:      "/fesdata3/firmware/zx81/zx81.rom",
		AltPaths:      []string{"/FES/ZX81.ROM"},
		AcceptedSizes: []int64{8 << 10},
		Candidates:    []string{"zx81.rom"},
	},
	{
		ID:            "spectrum",
		CoreID:        "fes.spectrum",
		Label:         "ZX Spectrum ROM",
		Required:      true,
		DestPath:      "/fesdata3/firmware/spectrum/spectrum-family.rom",
		AltPaths:      []string{"/fesdata3/firmware/amstrad-spectrum/spectrum-family.rom", "/FES/SPEC48.ROM"},
		AcceptedSizes: []int64{16 << 10, 32 << 10, 48 << 10, 64 << 10, 160 << 10},
		Candidates:    []string{"spectrum-family.rom", "spec48.rom", "48.rom", "128.rom", "plus3.rom", "pentagon.rom"},
	},
	{
		ID:            "atari-st",
		CoreID:        "fes.atari-st",
		Label:         "Atari ST TOS",
		Required:      true,
		DestPath:      "/fesdata3/firmware/atari-st/tos.img",
		AltPaths:      []string{"/fesdata3/firmware/emutos-192us/etos192us.img"},
		AcceptedSizes: []int64{192 << 10},
		Candidates:    []string{"tos.img", "etos192us.img", "tos104.img", "tos102.img", "tos.rom"},
	},
	{
		ID:            "c64",
		CoreID:        "fes.c64",
		Label:         "Commodore 64 ROM",
		Required:      true,
		DestPath:      "/fesdata3/firmware/c64/c64.rom",
		AltPaths:      []string{"/FES/C64.ROM"},
		AcceptedSizes: []int64{36 << 10},
		Candidates:    []string{"c64.rom"},
	},
	{
		ID:            "gba",
		CoreID:        "mister.gba",
		Label:         "Game Boy Advance BIOS",
		Required:      false,
		DestPath:      "/fesdata3/firmware/gba/gba_bios.bin",
		AcceptedSizes: []int64{16 << 10},
		Candidates:    []string{"gba_bios.bin"},
	},
	{
		ID:            "nes-fds",
		CoreID:        "mister.nes",
		Label:         "NES FDS BIOS",
		Required:      false,
		DestPath:      "/fesdata3/firmware/nes/disksys.rom",
		AcceptedSizes: []int64{8 << 10},
		Candidates:    []string{"disksys.rom", "nes_fds_bios.rom", "fds_bios.bin"},
	},
}

func findBIOSSpec(id string) (BIOSSpec, bool) {
	want := strings.ToLower(strings.TrimSpace(id))
	for _, sp := range knownBIOSSpecs {
		if sp.ID == want {
			return sp, true
		}
	}
	return BIOSSpec{}, false
}

func matchBIOSSpecByFile(name string, size int64) (BIOSSpec, bool) {
	for _, sp := range knownBIOSSpecs {
		if !slices.Contains(sp.AcceptedSizes, size) {
			continue
		}
		for _, cand := range sp.Candidates {
			if strings.EqualFold(name, cand) {
				return sp, true
			}
		}
	}
	return BIOSSpec{}, false
}

func (s *Session) biosFSRel(absPath string) (string, error) {
	_, rel, err := ResolvePath("/", absPath)
	return rel, err
}

func (s *Session) inspectBIOS(sp BIOSSpec) (status string, foundPath string, size int64) {
	paths := make([]string, 0, 1+len(sp.AltPaths))
	paths = append(paths, sp.DestPath)
	paths = append(paths, sp.AltPaths...)
	var badPath string
	var badSize int64
	for _, abs := range paths {
		rel, err := s.biosFSRel(abs)
		if err != nil {
			continue
		}
		info, statErr := s.cfg.FS.Stat(rel)
		if statErr != nil || info.IsDir() {
			continue
		}
		if slices.Contains(sp.AcceptedSizes, info.Size()) {
			return "OK", abs, info.Size()
		}
		if badPath == "" {
			badPath = abs
			badSize = info.Size()
		}
	}
	if badPath != "" {
		return "BAD_SIZE", badPath, badSize
	}
	return "MISSING", sp.DestPath, 0
}

type biosMatch struct {
	spec    BIOSSpec
	srcDisp string
	srcRel  string
	size    int64
}

func (s *Session) defaultBIOSScanRoots() []string {
	var roots []string
	for _, cand := range []string{"/usb0", "/smb0"} {
		rel, err := s.biosFSRel(cand)
		if err != nil {
			continue
		}
		if info, statErr := s.cfg.FS.Stat(rel); statErr == nil && info.IsDir() {
			roots = append(roots, cand)
		}
	}
	return roots
}

func (s *Session) scanBIOSDir(ctx context.Context, rootDisp string) ([]biosMatch, error) {
	rootDisp, rootRel, err := ResolvePath(s.cwd, rootDisp)
	if err != nil {
		return nil, err
	}
	info, err := s.cfg.FS.Stat(rootRel)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("not a directory")
	}
	var matches []biosMatch
	seen := 0
	var walk func(disp, rel string, depth int) error
	walk = func(disp, rel string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if depth > biosScanMaxDepth {
			return nil
		}
		entries, err := s.cfg.FS.ReadDir(rel)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if seen >= biosScanMaxEntries {
				return nil
			}
			seen++
			if entry.Type()&fs.ModeSymlink != 0 {
				continue
			}
			name := entry.Name()
			if name == "." || name == ".." || name == "" {
				continue
			}
			childDisp := path.Join(disp, name)
			if !strings.HasPrefix(childDisp, "/") {
				childDisp = "/" + childDisp
			}
			childRel := name
			if rel != "." {
				childRel = path.Join(rel, name)
			}
			if entry.IsDir() {
				if err := walk(childDisp, childRel, depth+1); err != nil {
					return err
				}
				continue
			}
			fi, fiErr := entry.Info()
			if fiErr != nil || !fi.Mode().IsRegular() {
				continue
			}
			if sp, ok := matchBIOSSpecByFile(name, fi.Size()); ok {
				matches = append(matches, biosMatch{
					spec:    sp,
					srcDisp: childDisp,
					srcRel:  childRel,
					size:    fi.Size(),
				})
			}
		}
		return nil
	}
	if err := walk(rootDisp, rootRel, 0); err != nil {
		return nil, err
	}
	return matches, nil
}

func (s *Session) cmdBIOS(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "status", "check":
		if len(args) > 1 {
			fmt.Fprintln(stderr, "usage: bios [status|verify [id]|scan [dir]|import [--force] [src] [id]]")
			return 1
		}
		return s.cmdBIOSStatus(stdout)
	case "verify":
		if len(args) > 2 {
			fmt.Fprintln(stderr, "usage: bios verify [id]")
			return 1
		}
		filterID := ""
		if len(args) == 2 {
			filterID = args[1]
		}
		return s.cmdBIOSVerify(filterID, stdout, stderr)
	case "scan":
		if len(args) > 2 {
			fmt.Fprintln(stderr, "usage: bios scan [dir]")
			return 1
		}
		dir := ""
		if len(args) == 2 {
			dir = args[1]
		}
		return s.cmdBIOSScan(ctx, dir, stdout, stderr)
	case "import":
		return s.cmdBIOSImport(ctx, args[1:], stdout, stderr)
	default:
		fmt.Fprintln(stderr, "usage: bios [status|verify [id]|scan [dir]|import [--force] [src] [id]]")
		return 1
	}
}

func (s *Session) cmdBIOSStatus(stdout io.Writer) int {
	okCount, badCount, missCount := 0, 0, 0
	for _, sp := range knownBIOSSpecs {
		st, loc, sz := s.inspectBIOS(sp)
		reqTag := "opt"
		if sp.Required {
			reqTag = "req"
		}
		switch st {
		case "OK":
			okCount++
			fmt.Fprintf(stdout, "%-8s  %-8s  %-3s  %s  (%s)\n", sp.ID, "OK", reqTag, loc, formatBytes(uint64(sz)))
		case "BAD_SIZE":
			badCount++
			fmt.Fprintf(stdout, "%-8s  %-8s  %-3s  %s  (%s, expected %s)\n", sp.ID, "BAD_SIZE", reqTag, loc, formatBytes(uint64(sz)), formatBIOSSizes(sp.AcceptedSizes))
		default:
			missCount++
			fmt.Fprintf(stdout, "%-8s  %-8s  %-3s  %s  (expected %s)\n", sp.ID, "MISSING", reqTag, sp.DestPath, formatBIOSSizes(sp.AcceptedSizes))
		}
	}
	fmt.Fprintf(stdout, "Summary: %d/%d installed, %d invalid, %d missing\n", okCount, len(knownBIOSSpecs), badCount, missCount)
	return 0
}

func (s *Session) cmdBIOSVerify(filterID string, stdout, stderr io.Writer) int {
	specs := knownBIOSSpecs
	if filterID != "" {
		sp, ok := findBIOSSpec(filterID)
		if !ok {
			fmt.Fprintf(stderr, "bios verify: unknown id %q\n", filterID)
			return 1
		}
		specs = []BIOSSpec{sp}
	}
	exitCode := 0
	for _, sp := range specs {
		st, loc, sz := s.inspectBIOS(sp)
		if st == "MISSING" {
			fmt.Fprintf(stdout, "%-8s  MISSING   %s\n", sp.ID, sp.DestPath)
			if filterID != "" {
				exitCode = 1
			}
			continue
		}
		rel, err := s.biosFSRel(loc)
		if err != nil {
			fmt.Fprintf(stdout, "%-8s  ERROR     %s: %v\n", sp.ID, loc, err)
			exitCode = 1
			continue
		}
		if sz > s.maxWriteBytes() && sz > maxBIOSSize(sp.AcceptedSizes) {
			fmt.Fprintf(stdout, "%-8s  BAD_SIZE  %s (%s)\n", sp.ID, loc, formatBytes(uint64(sz)))
			exitCode = 1
			continue
		}
		data, err := s.cfg.FS.ReadFile(rel)
		if err != nil {
			fmt.Fprintf(stdout, "%-8s  ERROR     %s: %v\n", sp.ID, loc, err)
			exitCode = 1
			continue
		}
		sum := sha256.Sum256(data)
		fmt.Fprintf(stdout, "%-8s  %-8s  %s  (%s)  sha256=%s\n", sp.ID, st, loc, formatBytes(uint64(len(data))), hex.EncodeToString(sum[:]))
		if st != "OK" {
			exitCode = 1
		}
	}
	return exitCode
}

func (s *Session) cmdBIOSScan(ctx context.Context, dir string, stdout, stderr io.Writer) int {
	var roots []string
	if dir != "" {
		roots = []string{dir}
	} else {
		roots = s.defaultBIOSScanRoots()
		if len(roots) == 0 {
			fmt.Fprintln(stdout, "No /usb0 or /smb0 mounted; mount a USB/SMB drive or pass a directory: bios scan <dir>")
			return 0
		}
	}
	total := 0
	for _, root := range roots {
		matches, err := s.scanBIOSDir(ctx, root)
		if err != nil {
			fmt.Fprintf(stderr, "bios scan: %s: %v\n", root, err)
			return 1
		}
		for _, m := range matches {
			st, _, _ := s.inspectBIOS(m.spec)
			tag := "new"
			if st == "OK" {
				tag = "installed"
			}
			fmt.Fprintf(stdout, "%-8s  %s  (%s) -> %s  [%s]\n", m.spec.ID, m.srcDisp, formatBytes(uint64(m.size)), m.spec.DestPath, tag)
			total++
		}
	}
	fmt.Fprintf(stdout, "Found %d BIOS candidate(s)\n", total)
	return 0
}

func (s *Session) cmdBIOSImport(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if !s.requireWritable(stderr) {
		return 1
	}
	force := false
	var pos []string
	for _, arg := range args {
		switch arg {
		case "--force", "-f":
			force = true
		default:
			if strings.HasPrefix(arg, "-") {
				fmt.Fprintln(stderr, "usage: bios import [--force] [src-file-or-dir] [id]")
				return 1
			}
			pos = append(pos, arg)
		}
	}
	if len(pos) > 2 {
		fmt.Fprintln(stderr, "usage: bios import [--force] [src-file-or-dir] [id]")
		return 1
	}
	var srcArg, filterID string
	if len(pos) >= 1 {
		srcArg = pos[0]
	}
	if len(pos) == 2 {
		filterID = pos[1]
		if _, ok := findBIOSSpec(filterID); !ok {
			fmt.Fprintf(stderr, "bios import: unknown id %q\n", filterID)
			return 1
		}
	}

	var candidates []biosMatch
	if srcArg == "" {
		roots := s.defaultBIOSScanRoots()
		if len(roots) == 0 {
			fmt.Fprintln(stderr, "bios import: no /usb0 or /smb0 mounted; specify a path: bios import <src> [id]")
			return 1
		}
		for _, root := range roots {
			ms, err := s.scanBIOSDir(ctx, root)
			if err != nil {
				fmt.Fprintf(stderr, "bios import: scan %s: %v\n", root, err)
				return 1
			}
			candidates = append(candidates, ms...)
		}
	} else {
		disp, rel, err := ResolvePath(s.cwd, srcArg)
		if err != nil {
			fmt.Fprintf(stderr, "bios import: %v\n", err)
			return 1
		}
		info, err := s.cfg.FS.Stat(rel)
		if err != nil {
			fmt.Fprintf(stderr, "bios import: %s: %v\n", disp, err)
			return 1
		}
		if info.IsDir() {
			ms, err := s.scanBIOSDir(ctx, disp)
			if err != nil {
				fmt.Fprintf(stderr, "bios import: %s: %v\n", disp, err)
				return 1
			}
			candidates = ms
		} else {
			var sp BIOSSpec
			var ok bool
			if filterID != "" {
				sp, ok = findBIOSSpec(filterID)
				if !ok {
					fmt.Fprintf(stderr, "bios import: unknown id %q\n", filterID)
					return 1
				}
				if !slices.Contains(sp.AcceptedSizes, info.Size()) {
					fmt.Fprintf(stderr, "bios import: %s size is %s, expected %s for %s\n", disp, formatBytes(uint64(info.Size())), formatBIOSSizes(sp.AcceptedSizes), sp.ID)
					return 1
				}
			} else {
				sp, ok = matchBIOSSpecByFile(path.Base(disp), info.Size())
				if !ok {
					fmt.Fprintf(stderr, "bios import: unrecognized BIOS file %s (%s); pass explicit id\n", disp, formatBytes(uint64(info.Size())))
					return 1
				}
			}
			candidates = []biosMatch{{spec: sp, srcDisp: disp, srcRel: rel, size: info.Size()}}
		}
	}

	imported, skipped, errCount := 0, 0, 0
	seenID := make(map[string]bool)
	matchedFilter := false
	for _, m := range candidates {
		if filterID != "" && !strings.EqualFold(m.spec.ID, filterID) {
			continue
		}
		matchedFilter = true
		if seenID[m.spec.ID] {
			continue
		}
		seenID[m.spec.ID] = true

		st, loc, _ := s.inspectBIOS(m.spec)
		if st == "OK" && !force {
			fmt.Fprintf(stdout, "skipped %s: already installed at %s (use --force to overwrite)\n", m.spec.ID, loc)
			skipped++
			continue
		}
		if m.size > s.maxWriteBytes() {
			fmt.Fprintf(stderr, "bios import: %s: %v\n", m.srcDisp, ErrTooLarge)
			errCount++
			continue
		}
		data, err := s.cfg.FS.ReadFile(m.srcRel)
		if err != nil {
			fmt.Fprintf(stderr, "bios import: read %s: %v\n", m.srcDisp, err)
			errCount++
			continue
		}
		if !slices.Contains(m.spec.AcceptedSizes, int64(len(data))) {
			fmt.Fprintf(stderr, "bios import: %s size %s not valid for %s (expected %s)\n", m.srcDisp, formatBytes(uint64(len(data))), m.spec.ID, formatBIOSSizes(m.spec.AcceptedSizes))
			errCount++
			continue
		}
		dstRel, err := s.biosFSRel(m.spec.DestPath)
		if err != nil {
			fmt.Fprintf(stderr, "bios import: dest %s: %v\n", m.spec.DestPath, err)
			errCount++
			continue
		}
		if dir := path.Dir(dstRel); dir != "." && dir != "" {
			if err := s.cfg.FS.MkdirAll(ctx, dir); err != nil {
				fmt.Fprintf(stderr, "bios import: mkdir %s: %v\n", dir, err)
				errCount++
				continue
			}
		}
		if err := s.cfg.FS.ReplaceFile(ctx, dstRel, data); err != nil {
			fmt.Fprintf(stderr, "bios import: write %s: %v\n", m.spec.DestPath, err)
			errCount++
			continue
		}
		sum := sha256.Sum256(data)
		fmt.Fprintf(stdout, "imported %s: %s -> %s (%s, sha256=%s)\n", m.spec.ID, m.srcDisp, m.spec.DestPath, formatBytes(uint64(len(data))), hex.EncodeToString(sum[:])[:12])
		imported++
	}
	if imported > 0 {
		if err := s.cfg.FS.Flush(); err != nil {
			fmt.Fprintf(stderr, "bios import: flush: %v\n", err)
			return 1
		}
	}
	if filterID != "" && !matchedFilter {
		fmt.Fprintf(stderr, "bios import: no matching candidate found for %q\n", filterID)
		return 1
	}
	fmt.Fprintf(stdout, "imported %d, skipped %d, errors %d\n", imported, skipped, errCount)
	if errCount > 0 {
		return 1
	}
	return 0
}

func formatBIOSSizes(sizes []int64) string {
	parts := make([]string, len(sizes))
	for i, sz := range sizes {
		parts[i] = formatBytes(uint64(sz))
	}
	return strings.Join(parts, "/")
}

func maxBIOSSize(sizes []int64) int64 {
	var m int64
	for _, sz := range sizes {
		if sz > m {
			m = sz
		}
	}
	return m
}
