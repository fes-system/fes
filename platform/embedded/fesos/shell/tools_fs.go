// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
)

const (
	findMaxDepth          = 32
	findMaxEntries        = 10000
	maxGrepFileBytes      = 4 << 20
	maxUnzipArchiveBytes  = 32 << 20
	maxUnzipTotalBytes    = 128 << 20
	maxUnzipEntries       = 4096
	maxUnzipSingleFileCap = 32 << 20
)

func (s *Session) cmdFind(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if !s.requireFS(stderr) {
		return 1
	}
	target := "."
	targetSet := false
	nameGlob := ""
	typeFilter := ""

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-name":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "usage: find [path] [-name glob] [-type f|d]")
				return 1
			}
			i++
			nameGlob = args[i]
			if _, err := path.Match(nameGlob, ""); err != nil {
				fmt.Fprintf(stderr, "find: invalid glob %q: %v\n", nameGlob, err)
				return 1
			}
		case "-type":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "usage: find [path] [-name glob] [-type f|d]")
				return 1
			}
			i++
			if args[i] != "f" && args[i] != "d" {
				fmt.Fprintf(stderr, "find: invalid type %q (expected f or d)\n", args[i])
				return 1
			}
			typeFilter = args[i]
		default:
			if strings.HasPrefix(args[i], "-") {
				fmt.Fprintf(stderr, "find: unknown flag %q\n", args[i])
				return 1
			}
			if targetSet {
				fmt.Fprintln(stderr, "usage: find [path] [-name glob] [-type f|d]")
				return 1
			}
			target = args[i]
			targetSet = true
		}
	}

	rootDisp, rootRel, err := ResolvePath(s.cwd, target)
	if err != nil {
		fmt.Fprintf(stderr, "find: %s: %v\n", target, err)
		return 1
	}
	rootInfo, err := s.cfg.FS.Stat(rootRel)
	if err != nil {
		fmt.Fprintf(stderr, "find: %s: %v\n", target, err)
		return 1
	}

	type walkItem struct {
		rel   string
		disp  string
		isDir bool
		depth int
	}
	stack := []walkItem{{rel: rootRel, disp: rootDisp, isDir: rootInfo.IsDir(), depth: 0}}
	seen := 0
	for len(stack) > 0 {
		if err := ctx.Err(); err != nil {
			fmt.Fprintf(stderr, "find: %v\n", err)
			return 1
		}
		item := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		seen++
		if seen > findMaxEntries {
			fmt.Fprintf(stderr, "find: entry limit reached (%d)\n", findMaxEntries)
			return 1
		}

		matchesType := typeFilter == "" || (typeFilter == "d" && item.isDir) || (typeFilter == "f" && !item.isDir)
		base := path.Base(item.disp)
		if item.disp == "/" {
			base = "/"
		}
		matchesName := nameGlob == ""
		if !matchesName {
			if ok, _ := path.Match(nameGlob, base); ok {
				matchesName = true
			} else if ok, _ := path.Match(strings.ToLower(nameGlob), strings.ToLower(base)); ok {
				matchesName = true
			}
		}
		if matchesType && matchesName {
			fmt.Fprintln(stdout, item.disp)
		}

		if !item.isDir || item.depth >= findMaxDepth {
			continue
		}
		entries, err := s.cfg.FS.ReadDir(item.rel)
		if err != nil {
			fmt.Fprintf(stderr, "find: %s: %v\n", item.disp, err)
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for i := len(entries) - 1; i >= 0; i-- {
			e := entries[i]
			childRel := e.Name()
			if item.rel != "." {
				childRel = path.Join(item.rel, e.Name())
			}
			childDisp := "/" + e.Name()
			if item.disp != "/" {
				childDisp = item.disp + "/" + e.Name()
			}
			stack = append(stack, walkItem{rel: childRel, disp: childDisp, isDir: e.IsDir(), depth: item.depth + 1})
		}
	}
	return 0
}

func (s *Session) cmdGrep(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if !s.requireFS(stderr) {
		return 2
	}
	ignoreCase := false
	showLineNo := false
	listFiles := false
	var rest []string
	parsingFlags := true
	for _, a := range args {
		if parsingFlags && a == "--" {
			parsingFlags = false
			continue
		}
		if parsingFlags && strings.HasPrefix(a, "-") && len(a) > 1 {
			for _, ch := range a[1:] {
				switch ch {
				case 'i':
					ignoreCase = true
				case 'n':
					showLineNo = true
				case 'l':
					listFiles = true
				default:
					fmt.Fprintf(stderr, "grep: unknown flag -%c\n", ch)
					return 2
				}
			}
			continue
		}
		rest = append(rest, a)
	}
	if len(rest) < 2 {
		fmt.Fprintln(stderr, "usage: grep [-i] [-n] [-l] <pattern> <path...>")
		return 2
	}
	pattern := rest[0]
	needle := pattern
	if ignoreCase {
		needle = strings.ToLower(pattern)
	}
	paths := rest[1:]
	multi := len(paths) > 1
	matchedAny := false
	hadErr := false

	for _, rawPath := range paths {
		if err := ctx.Err(); err != nil {
			fmt.Fprintf(stderr, "grep: %v\n", err)
			return 2
		}
		disp, rel, err := ResolvePath(s.cwd, rawPath)
		if err != nil {
			fmt.Fprintf(stderr, "grep: %s: %v\n", rawPath, err)
			hadErr = true
			continue
		}
		info, err := s.cfg.FS.Stat(rel)
		if err != nil {
			fmt.Fprintf(stderr, "grep: %s: %v\n", rawPath, err)
			hadErr = true
			continue
		}
		if info.IsDir() {
			fmt.Fprintf(stderr, "grep: %s: is a directory\n", rawPath)
			hadErr = true
			continue
		}
		if info.Size() > maxGrepFileBytes {
			fmt.Fprintf(stderr, "grep: %s: file too large (%d bytes > %d)\n", rawPath, info.Size(), maxGrepFileBytes)
			hadErr = true
			continue
		}
		data, err := s.cfg.FS.ReadFile(rel)
		if err != nil {
			fmt.Fprintf(stderr, "grep: %s: %v\n", rawPath, err)
			hadErr = true
			continue
		}
		lines := strings.Split(string(data), "\n")
		for idx, line := range lines {
			if idx == len(lines)-1 && line == "" {
				continue
			}
			lineClean := strings.TrimSuffix(line, "\r")
			hay := lineClean
			if ignoreCase {
				hay = strings.ToLower(lineClean)
			}
			if !strings.Contains(hay, needle) {
				continue
			}
			matchedAny = true
			if listFiles {
				fmt.Fprintln(stdout, disp)
				break
			}
			if multi {
				fmt.Fprintf(stdout, "%s:", disp)
			}
			if showLineNo {
				fmt.Fprintf(stdout, "%d:", idx+1)
			}
			fmt.Fprintln(stdout, lineClean)
		}
	}
	if hadErr && !matchedAny {
		return 2
	}
	if matchedAny {
		return 0
	}
	return 1
}

func (s *Session) cmdDU(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if !s.requireFS(stderr) {
		return 1
	}
	summaryOnly := false
	var targets []string
	for _, a := range args {
		if a == "-s" {
			summaryOnly = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			fmt.Fprintf(stderr, "du: unknown flag %q\n", a)
			return 1
		}
		targets = append(targets, a)
	}
	if len(targets) == 0 {
		targets = []string{"."}
	}

	var walkSize func(rel, disp string, depth int) (uint64, error)
	seen := 0
	walkSize = func(rel, disp string, depth int) (uint64, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		seen++
		if seen > findMaxEntries {
			return 0, fmt.Errorf("entry limit reached (%d)", findMaxEntries)
		}
		info, err := s.cfg.FS.Stat(rel)
		if err != nil {
			return 0, err
		}
		if !info.IsDir() {
			return uint64(max(info.Size(), 0)), nil
		}
		var total uint64
		if depth < findMaxDepth {
			entries, err := s.cfg.FS.ReadDir(rel)
			if err != nil {
				return 0, err
			}
			for _, e := range entries {
				childRel := e.Name()
				if rel != "." {
					childRel = path.Join(rel, e.Name())
				}
				childDisp := "/" + e.Name()
				if disp != "/" {
					childDisp = disp + "/" + e.Name()
				}
				if e.IsDir() {
					sz, err := walkSize(childRel, childDisp, depth+1)
					if err != nil {
						return 0, err
					}
					total += sz
				} else {
					fi, err := e.Info()
					if err == nil {
						total += uint64(max(fi.Size(), 0))
					}
				}
			}
		}
		if !summaryOnly {
			fmt.Fprintf(stdout, "%8s  %s\n", formatBytes(total), disp)
		}
		return total, nil
	}

	exitCode := 0
	for _, t := range targets {
		disp, rel, err := ResolvePath(s.cwd, t)
		if err != nil {
			fmt.Fprintf(stderr, "du: %s: %v\n", t, err)
			exitCode = 1
			continue
		}
		total, err := walkSize(rel, disp, 0)
		if err != nil {
			fmt.Fprintf(stderr, "du: %s: %v\n", t, err)
			exitCode = 1
			continue
		}
		if summaryOnly {
			fmt.Fprintf(stdout, "%8s  %s\n", formatBytes(total), disp)
		}
	}
	return exitCode
}

func (s *Session) cmdUnzip(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if !s.requireFS(stderr) {
		return 1
	}
	listOnly := false
	destDir := s.cwd
	archivePath := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-l":
			listOnly = true
		case "-d":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "usage: unzip [-l] <archive.zip> [-d dest]")
				return 1
			}
			i++
			destDir = args[i]
		default:
			if strings.HasPrefix(args[i], "-") {
				fmt.Fprintf(stderr, "unzip: unknown flag %q\n", args[i])
				return 1
			}
			if archivePath != "" {
				fmt.Fprintln(stderr, "usage: unzip [-l] <archive.zip> [-d dest]")
				return 1
			}
			archivePath = args[i]
		}
	}
	if archivePath == "" {
		fmt.Fprintln(stderr, "usage: unzip [-l] <archive.zip> [-d dest]")
		return 1
	}
	if !listOnly && !s.requireWritable(stderr) {
		return 1
	}

	archDisp, archRel, err := ResolvePath(s.cwd, archivePath)
	if err != nil {
		fmt.Fprintf(stderr, "unzip: %s: %v\n", archivePath, err)
		return 1
	}
	info, err := s.cfg.FS.Stat(archRel)
	if err != nil {
		fmt.Fprintf(stderr, "unzip: %s: %v\n", archivePath, err)
		return 1
	}
	if info.IsDir() {
		fmt.Fprintf(stderr, "unzip: %s: is a directory\n", archivePath)
		return 1
	}
	f, err := s.cfg.FS.Open(archRel)
	if err != nil {
		fmt.Fprintf(stderr, "unzip: %s: %v\n", archivePath, err)
		return 1
	}
	defer f.Close()

	var zr *zip.Reader
	if ra, ok := f.(io.ReaderAt); ok {
		zr, err = zip.NewReader(ra, info.Size())
	} else {
		if info.Size() > maxUnzipArchiveBytes {
			fmt.Fprintf(stderr, "unzip: %s: archive too large for buffered read (%d bytes > %d)\n", archDisp, info.Size(), maxUnzipArchiveBytes)
			return 1
		}
		raw, readErr := io.ReadAll(io.LimitReader(f, maxUnzipArchiveBytes+1))
		if readErr != nil {
			fmt.Fprintf(stderr, "unzip: %s: %v\n", archDisp, readErr)
			return 1
		}
		if int64(len(raw)) > maxUnzipArchiveBytes {
			fmt.Fprintf(stderr, "unzip: %s: archive exceeds %d bytes\n", archDisp, maxUnzipArchiveBytes)
			return 1
		}
		zr, err = zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	}
	if err != nil {
		fmt.Fprintf(stderr, "unzip: %s: %v\n", archDisp, err)
		return 1
	}
	if len(zr.File) > maxUnzipEntries {
		fmt.Fprintf(stderr, "unzip: too many entries (%d > %d)\n", len(zr.File), maxUnzipEntries)
		return 1
	}

	if listOnly {
		var total uint64
		fmt.Fprintf(stdout, "%10s  %s\n", "Size", "Name")
		for _, zf := range zr.File {
			fmt.Fprintf(stdout, "%10d  %s\n", zf.UncompressedSize64, zf.Name)
			total += zf.UncompressedSize64
		}
		fmt.Fprintf(stdout, "%d file(s), %s uncompressed\n", len(zr.File), formatBytes(total))
		return 0
	}

	destDisp, destRel, err := ResolvePath(s.cwd, destDir)
	if err != nil {
		fmt.Fprintf(stderr, "unzip: %s: %v\n", destDir, err)
		return 1
	}
	if destRel != "." {
		if err := s.cfg.FS.MkdirAll(ctx, destRel); err != nil {
			fmt.Fprintf(stderr, "unzip: mkdir %s: %v\n", destDisp, err)
			return 1
		}
	}

	var totalWritten uint64
	extracted := 0
	for _, zf := range zr.File {
		if err := ctx.Err(); err != nil {
			fmt.Fprintf(stderr, "unzip: %v\n", err)
			return 1
		}
		// Reject symlinks.
		if zf.Mode()&fs.ModeSymlink != 0 {
			fmt.Fprintf(stderr, "unzip: skipping symlink %q\n", zf.Name)
			continue
		}
		cleanEntry, err := sanitizeZipEntryName(zf.Name)
		if err != nil {
			fmt.Fprintf(stderr, "unzip: %v\n", err)
			return 1
		}
		if cleanEntry == "" {
			continue
		}
		outRel := cleanEntry
		if destRel != "." {
			outRel = path.Join(destRel, cleanEntry)
		}
		if zf.FileInfo().IsDir() {
			if err := s.cfg.FS.MkdirAll(ctx, outRel); err != nil {
				fmt.Fprintf(stderr, "unzip: mkdir %s: %v\n", outRel, err)
				return 1
			}
			continue
		}
		limit := min(int64(s.maxWriteBytes()), int64(maxUnzipSingleFileCap))
		if int64(zf.UncompressedSize64) > limit {
			fmt.Fprintf(stderr, "unzip: %s: exceeds single-file cap (%d bytes)\n", zf.Name, limit)
			return 1
		}
		if totalWritten+zf.UncompressedSize64 > maxUnzipTotalBytes {
			fmt.Fprintf(stderr, "unzip: archive exceeds %d total extracted bytes\n", maxUnzipTotalBytes)
			return 1
		}
		if dir := path.Dir(outRel); dir != "." && dir != "" {
			if err := s.cfg.FS.MkdirAll(ctx, dir); err != nil {
				fmt.Fprintf(stderr, "unzip: mkdir %s: %v\n", dir, err)
				return 1
			}
		}
		rc, err := zf.Open()
		if err != nil {
			fmt.Fprintf(stderr, "unzip: open %s: %v\n", zf.Name, err)
			return 1
		}
		data, readErr := io.ReadAll(io.LimitReader(rc, limit+1))
		_ = rc.Close()
		if readErr != nil {
			fmt.Fprintf(stderr, "unzip: read %s: %v\n", zf.Name, readErr)
			return 1
		}
		if int64(len(data)) > limit {
			fmt.Fprintf(stderr, "unzip: %s: decompressed size exceeds cap\n", zf.Name)
			return 1
		}
		totalWritten += uint64(len(data))
		if totalWritten > maxUnzipTotalBytes {
			fmt.Fprintf(stderr, "unzip: archive exceeds %d total extracted bytes\n", maxUnzipTotalBytes)
			return 1
		}
		if err := s.cfg.FS.ReplaceFile(ctx, outRel, data); err != nil {
			fmt.Fprintf(stderr, "unzip: write %s: %v\n", outRel, err)
			return 1
		}
		extracted++
	}
	if err := s.cfg.FS.Flush(); err != nil {
		fmt.Fprintf(stderr, "unzip: flush: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "extracted %d file(s) (%s) to %s\n", extracted, formatBytes(totalWritten), destDisp)
	return 0
}

func sanitizeZipEntryName(raw string) (string, error) {
	norm := strings.ReplaceAll(raw, "\\", "/")
	if norm == "" || norm == "." || norm == "./" {
		return "", nil
	}
	if strings.HasPrefix(norm, "/") {
		return "", fmt.Errorf("unsafe absolute zip entry %q", raw)
	}
	if strings.ContainsRune(norm, 0) {
		return "", fmt.Errorf("invalid NUL in zip entry %q", raw)
	}
	parts := strings.Split(norm, "/")
	for _, p := range parts {
		if p == ".." {
			return "", fmt.Errorf("unsafe path traversal in zip entry %q", raw)
		}
	}
	cleaned := path.Clean(norm)
	if cleaned == "." || cleaned == "" {
		return "", nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") || !fs.ValidPath(cleaned) {
		return "", fmt.Errorf("unsafe zip entry %q", raw)
	}
	return cleaned, nil
}
