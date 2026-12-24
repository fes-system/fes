// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"
)

const (
	backupManifestName   = "BACKUP.JSON"
	backupFormatVersion  = 1
	maxBackupTotalBytes  = 16 << 20
	maxBackupFileBytes   = 4 << 20
	maxBackupFiles       = 512
	maxBackupArchiveSize = 20 << 20
	maxBackupManifestCap = 256 << 10
	backupWalkMaxDepth   = 16
	defaultExt4BackupDir = "/fesdata3/fesos/backups"
	defaultFATBackupDir  = "/FES/BACKUPS"
)

var backupAllowlistedFiles = []string{
	"FES/PREFS.JSON",
	"FES/BTBONDS.JSON",
	"FES/NET.CFG",
	"FES/SSH.JSON",
	"FES/UI.JSON",
	"FES/CORESEL.JSN",
	"fesdata3/fesos/prefs.json",
}

var backupAllowlistedDirs = []string{
	"FES/SAVES",
	"fesdata3/saves",
	"fesdata3/rooms",
}

var backupProtectedPrefixes = []string{
	"fogcast/",
	"fes/upload",
	"fes/linux",
	"fes/recovery.json",
	"fes/bootchain.json",
	"fes/trial.cfg",
	"fes/boot.cfg",
	"fes/fsck.req",
	"u-boot.itb",
	"boot.scr.uimg",
	"splash.rbf",
	"image",
	"socfpga_agilex5_de25_nano.dtb",
	"idle.rbf",
}

type backupManifestEntry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type backupManifest struct {
	Version int                   `json:"version"`
	Created string                `json:"created,omitempty"`
	Files   []backupManifestEntry `json:"files"`
}

func backupPathKey(rel string) string {
	if strings.HasPrefix(rel, "fesdata3/") {
		return rel
	}
	return strings.ToLower(rel)
}

func isAllowedBackupRelPath(rel string) bool {
	if rel == "" || rel == "." {
		return false
	}
	norm := strings.ReplaceAll(rel, "\\", "/")
	if strings.HasPrefix(norm, "/") || strings.ContainsRune(norm, 0) {
		return false
	}
	for _, part := range strings.Split(norm, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	clean := path.Clean(norm)
	if clean != norm || !fs.ValidPath(clean) {
		return false
	}
	lower := strings.ToLower(clean)
	for _, part := range strings.Split(lower, "/") {
		if part == "backups" {
			return false
		}
	}
	for _, p := range backupProtectedPrefixes {
		if strings.HasSuffix(p, "/") {
			if strings.HasPrefix(lower, p) {
				return false
			}
		} else if lower == p || strings.HasPrefix(lower, p+".") {
			return false
		}
	}
	for _, allowed := range backupAllowlistedFiles {
		if strings.HasPrefix(allowed, "fesdata3/") {
			if clean == allowed {
				return true
			}
			continue
		}
		if lower == strings.ToLower(allowed) {
			return true
		}
	}
	for _, dir := range backupAllowlistedDirs {
		if strings.HasPrefix(dir, "fesdata3/") {
			if strings.HasPrefix(clean, dir+"/") {
				return true
			}
			continue
		}
		prefix := strings.ToLower(dir) + "/"
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func (s *Session) defaultBackupDir(ctx context.Context) string {
	if s.cfg.FS == nil {
		return defaultFATBackupDir
	}
	if _, err := s.cfg.FS.Stat("fesdata3"); err == nil {
		if mounts, err := s.cfg.FS.StatFS(ctx); err == nil {
			for _, m := range mounts {
				if strings.EqualFold(strings.TrimSuffix(m.Mount, "/"), "/fesdata3") && m.Writable {
					return defaultExt4BackupDir
				}
			}
		}
	}
	return defaultFATBackupDir
}

func (s *Session) backupTimestamp() string {
	var now time.Time
	if s.cfg.Tools.Now != nil {
		now = s.cfg.Tools.Now()
	} else {
		now = time.Now().UTC()
	}
	if now.IsZero() {
		return "BACKUP.ZIP"
	}
	return fmt.Sprintf("BACKUP-%s.ZIP", now.UTC().Format("20060102-150405"))
}

func (s *Session) syncStorageAfterWrite(ctx context.Context) error {
	if err := s.cfg.FS.Flush(); err != nil {
		return err
	}
	if s.cfg.Tools.FSCheck != nil && s.cfg.Tools.FSCheck.Sync != nil {
		return s.cfg.Tools.FSCheck.Sync(ctx)
	}
	return nil
}

func (s *Session) cmdBackup(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if !s.requireFS(stderr) {
		return 1
	}
	if len(args) > 0 && args[0] == "list" {
		if len(args) != 1 {
			fmt.Fprintln(stderr, "usage: backup list")
			return 1
		}
		return s.cmdBackupList(ctx, stdout, stderr)
	}
	if len(args) > 1 {
		fmt.Fprintln(stderr, "usage: backup [list|<dest.zip>]")
		return 1
	}
	if !s.requireWritable(stderr) {
		return 1
	}

	dest := ""
	if len(args) == 1 {
		if strings.HasPrefix(args[0], "-") {
			fmt.Fprintln(stderr, "usage: backup [list|<dest.zip>]")
			return 1
		}
		dest = args[0]
	} else {
		dest = path.Join(s.defaultBackupDir(ctx), s.backupTimestamp())
	}
	destDisp, destRel, err := ResolvePath(s.cwd, dest)
	if err != nil {
		fmt.Fprintf(stderr, "backup: %s: %v\n", dest, err)
		return 1
	}
	if destRel == "." {
		fmt.Fprintln(stderr, "backup: destination must be a file path")
		return 1
	}
	if info, statErr := s.cfg.FS.Stat(destRel); statErr == nil && info.IsDir() {
		fmt.Fprintf(stderr, "backup: %s: is a directory\n", destDisp)
		return 1
	}

	var collected []string
	seen := make(map[string]struct{})
	addCandidate := func(rel string) error {
		if !isAllowedBackupRelPath(rel) {
			return nil
		}
		key := backupPathKey(rel)
		if _, dup := seen[key]; dup {
			return nil
		}
		if len(collected) >= maxBackupFiles {
			return fmt.Errorf("file limit reached (%d)", maxBackupFiles)
		}
		seen[key] = struct{}{}
		collected = append(collected, rel)
		return nil
	}

	for _, rel := range backupAllowlistedFiles {
		info, statErr := s.cfg.FS.Stat(rel)
		if statErr != nil {
			if errors.Is(statErr, fs.ErrNotExist) {
				continue
			}
			fmt.Fprintf(stderr, "backup: stat %s: %v\n", rel, statErr)
			return 1
		}
		if info.IsDir() {
			continue
		}
		if err := addCandidate(rel); err != nil {
			fmt.Fprintf(stderr, "backup: %v\n", err)
			return 1
		}
	}

	var walkDir func(rel string, depth int) error
	walkDir = func(rel string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if depth > backupWalkMaxDepth {
			return nil
		}
		entries, err := s.cfg.FS.ReadDir(rel)
		if err != nil {
			return fmt.Errorf("readdir %s: %w", rel, err)
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			name := e.Name()
			if strings.EqualFold(name, "backups") {
				continue
			}
			child := path.Join(rel, name)
			if e.IsDir() {
				if err := walkDir(child, depth+1); err != nil {
					return err
				}
				continue
			}
			if err := addCandidate(child); err != nil {
				return err
			}
		}
		return nil
	}

	for _, dir := range backupAllowlistedDirs {
		info, statErr := s.cfg.FS.Stat(dir)
		if statErr != nil {
			if errors.Is(statErr, fs.ErrNotExist) {
				continue
			}
			fmt.Fprintf(stderr, "backup: stat %s: %v\n", dir, statErr)
			return 1
		}
		if !info.IsDir() {
			continue
		}
		if err := walkDir(dir, 0); err != nil {
			fmt.Fprintf(stderr, "backup: %v\n", err)
			return 1
		}
	}

	sort.Strings(collected)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	manifest := backupManifest{
		Version: backupFormatVersion,
		Files:   make([]backupManifestEntry, 0, len(collected)),
	}
	if s.cfg.Tools.Now != nil {
		if t := s.cfg.Tools.Now(); !t.IsZero() {
			manifest.Created = t.UTC().Format(time.RFC3339)
		}
	} else {
		manifest.Created = time.Now().UTC().Format(time.RFC3339)
	}

	var totalBytes int64
	for _, rel := range collected {
		if err := ctx.Err(); err != nil {
			fmt.Fprintf(stderr, "backup: %v\n", err)
			return 1
		}
		info, err := s.cfg.FS.Stat(rel)
		if err != nil {
			fmt.Fprintf(stderr, "backup: stat %s: %v\n", rel, err)
			return 1
		}
		if info.IsDir() {
			continue
		}
		if info.Size() > maxBackupFileBytes {
			fmt.Fprintf(stderr, "backup: %s exceeds %d-byte per-file limit\n", rel, maxBackupFileBytes)
			return 1
		}
		if totalBytes+info.Size() > maxBackupTotalBytes {
			fmt.Fprintf(stderr, "backup: exceeds %d-byte total backup limit\n", maxBackupTotalBytes)
			return 1
		}
		data, err := s.cfg.FS.ReadFile(rel)
		if err != nil {
			fmt.Fprintf(stderr, "backup: read %s: %v\n", rel, err)
			return 1
		}
		if int64(len(data)) > maxBackupFileBytes {
			fmt.Fprintf(stderr, "backup: %s exceeds %d-byte per-file limit\n", rel, maxBackupFileBytes)
			return 1
		}
		totalBytes += int64(len(data))
		if totalBytes > maxBackupTotalBytes {
			fmt.Fprintf(stderr, "backup: exceeds %d-byte total backup limit\n", maxBackupTotalBytes)
			return 1
		}
		sum := sha256.Sum256(data)
		manifest.Files = append(manifest.Files, backupManifestEntry{
			Path:   rel,
			Size:   int64(len(data)),
			SHA256: hex.EncodeToString(sum[:]),
		})
		w, err := zw.Create(rel)
		if err != nil {
			fmt.Fprintf(stderr, "backup: zip create %s: %v\n", rel, err)
			return 1
		}
		if _, err := w.Write(data); err != nil {
			fmt.Fprintf(stderr, "backup: zip write %s: %v\n", rel, err)
			return 1
		}
	}

	mRaw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "backup: encode manifest: %v\n", err)
		return 1
	}
	mRaw = append(mRaw, '\n')
	mw, err := zw.Create(backupManifestName)
	if err != nil {
		fmt.Fprintf(stderr, "backup: zip create %s: %v\n", backupManifestName, err)
		return 1
	}
	if _, err := mw.Write(mRaw); err != nil {
		fmt.Fprintf(stderr, "backup: zip write %s: %v\n", backupManifestName, err)
		return 1
	}
	if err := zw.Close(); err != nil {
		fmt.Fprintf(stderr, "backup: close zip: %v\n", err)
		return 1
	}
	if int64(buf.Len()) > maxBackupArchiveSize {
		fmt.Fprintf(stderr, "backup: archive exceeds %d-byte limit\n", maxBackupArchiveSize)
		return 1
	}

	if dir := path.Dir(destRel); dir != "." && dir != "" {
		if err := s.cfg.FS.MkdirAll(ctx, dir); err != nil {
			fmt.Fprintf(stderr, "backup: mkdir %s: %v\n", dir, err)
			return 1
		}
	}
	if err := s.cfg.FS.ReplaceFile(ctx, destRel, buf.Bytes()); err != nil {
		fmt.Fprintf(stderr, "backup: write %s: %v\n", destDisp, err)
		return 1
	}
	if err := s.syncStorageAfterWrite(ctx); err != nil {
		fmt.Fprintf(stderr, "backup: sync: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "saved %s (%d file(s), %s data, %s zip)\n",
		destDisp, len(manifest.Files), formatBytes(uint64(totalBytes)), formatBytes(uint64(buf.Len())))
	return 0
}

func (s *Session) cmdBackupList(ctx context.Context, stdout, stderr io.Writer) int {
	dirs := []string{defaultExt4BackupDir, defaultFATBackupDir}
	found := 0
	for _, d := range dirs {
		if err := ctx.Err(); err != nil {
			fmt.Fprintf(stderr, "backup list: %v\n", err)
			return 1
		}
		_, rel, err := ResolvePath("/", d)
		if err != nil {
			continue
		}
		entries, err := s.cfg.FS.ReadDir(rel)
		if err != nil {
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name()) })
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".zip") {
				continue
			}
			sz := int64(0)
			if fi, err := e.Info(); err == nil {
				sz = fi.Size()
			}
			fmt.Fprintf(stdout, "%10d  %s/%s\n", sz, d, e.Name())
			found++
		}
	}
	if found == 0 {
		fmt.Fprintln(stdout, "(no backups found)")
	}
	return 0
}

type verifiedBackupFile struct {
	rel  string
	data []byte
	sum  string
}

func (s *Session) cmdRestore(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if !s.requireFS(stderr) {
		return 1
	}
	listOnly := false
	archivePath := ""
	for _, a := range args {
		switch {
		case a == "-l":
			listOnly = true
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "restore: unknown flag %q\n", a)
			return 1
		default:
			if archivePath != "" {
				fmt.Fprintln(stderr, "usage: restore [-l] <archive.zip>")
				return 1
			}
			archivePath = a
		}
	}
	if archivePath == "" {
		fmt.Fprintln(stderr, "usage: restore [-l] <archive.zip>")
		return 1
	}
	if !listOnly && !s.requireWritable(stderr) {
		return 1
	}

	archDisp, archRel, err := ResolvePath(s.cwd, archivePath)
	if err != nil {
		fmt.Fprintf(stderr, "restore: %s: %v\n", archivePath, err)
		return 1
	}
	info, err := s.cfg.FS.Stat(archRel)
	if err != nil {
		fmt.Fprintf(stderr, "restore: %s: %v\n", archDisp, err)
		return 1
	}
	if info.IsDir() {
		fmt.Fprintf(stderr, "restore: %s: is a directory\n", archDisp)
		return 1
	}
	if info.Size() > maxBackupArchiveSize {
		fmt.Fprintf(stderr, "restore: %s: archive exceeds %d-byte limit\n", archDisp, maxBackupArchiveSize)
		return 1
	}
	raw, err := s.cfg.FS.ReadFile(archRel)
	if err != nil {
		fmt.Fprintf(stderr, "restore: read %s: %v\n", archDisp, err)
		return 1
	}
	if int64(len(raw)) > maxBackupArchiveSize {
		fmt.Fprintf(stderr, "restore: %s: archive exceeds %d-byte limit\n", archDisp, maxBackupArchiveSize)
		return 1
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		fmt.Fprintf(stderr, "restore: open zip %s: %v\n", archDisp, err)
		return 1
	}
	if len(zr.File) > maxUnzipEntries {
		fmt.Fprintf(stderr, "restore: too many entries (%d > %d)\n", len(zr.File), maxUnzipEntries)
		return 1
	}

	var manifestZF *zip.File
	fileEntries := make(map[string]*zip.File, min(len(zr.File), maxBackupFiles))
	for _, zf := range zr.File {
		if zf.Mode()&fs.ModeSymlink != 0 {
			fmt.Fprintf(stderr, "restore: refusing symlink entry %q\n", zf.Name)
			return 1
		}
		if zf.FileInfo().IsDir() {
			continue
		}
		clean, err := sanitizeZipEntryName(zf.Name)
		if err != nil || clean == "" {
			fmt.Fprintf(stderr, "restore: unsafe zip entry %q\n", zf.Name)
			return 1
		}
		if strings.EqualFold(clean, backupManifestName) {
			if manifestZF != nil {
				fmt.Fprintf(stderr, "restore: duplicate %s in archive\n", backupManifestName)
				return 1
			}
			manifestZF = zf
			continue
		}
		if !isAllowedBackupRelPath(clean) {
			fmt.Fprintf(stderr, "restore: disallowed path %q in archive\n", zf.Name)
			return 1
		}
		if len(fileEntries) >= maxBackupFiles {
			fmt.Fprintf(stderr, "restore: too many files (%d max)\n", maxBackupFiles)
			return 1
		}
		key := backupPathKey(clean)
		if _, dup := fileEntries[key]; dup {
			fmt.Fprintf(stderr, "restore: duplicate entry %q in archive\n", zf.Name)
			return 1
		}
		fileEntries[key] = zf
	}
	if manifestZF == nil {
		fmt.Fprintf(stderr, "restore: missing %s manifest\n", backupManifestName)
		return 1
	}

	mRC, err := manifestZF.Open()
	if err != nil {
		fmt.Fprintf(stderr, "restore: open %s: %v\n", backupManifestName, err)
		return 1
	}
	mRaw, err := io.ReadAll(io.LimitReader(mRC, maxBackupManifestCap+1))
	_ = mRC.Close()
	if err != nil || int64(len(mRaw)) > maxBackupManifestCap {
		fmt.Fprintf(stderr, "restore: invalid or oversized %s\n", backupManifestName)
		return 1
	}
	var manifest backupManifest
	if err := json.Unmarshal(mRaw, &manifest); err != nil {
		fmt.Fprintf(stderr, "restore: parse %s: %v\n", backupManifestName, err)
		return 1
	}
	if manifest.Version != backupFormatVersion {
		fmt.Fprintf(stderr, "restore: unsupported backup manifest version %d\n", manifest.Version)
		return 1
	}
	if len(manifest.Files) > maxBackupFiles {
		fmt.Fprintf(stderr, "restore: manifest exceeds %d files\n", maxBackupFiles)
		return 1
	}

	// Verify every manifest entry, path, size, and SHA-256 BEFORE writing anything.
	verified := make([]verifiedBackupFile, 0, len(manifest.Files))
	manifestSeen := make(map[string]struct{}, len(manifest.Files))
	var totalBytes int64
	for _, entry := range manifest.Files {
		if err := ctx.Err(); err != nil {
			fmt.Fprintf(stderr, "restore: %v\n", err)
			return 1
		}
		if !isAllowedBackupRelPath(entry.Path) {
			fmt.Fprintf(stderr, "restore: disallowed manifest path %q\n", entry.Path)
			return 1
		}
		if entry.Size < 0 || entry.Size > maxBackupFileBytes {
			fmt.Fprintf(stderr, "restore: invalid size %d for %q\n", entry.Size, entry.Path)
			return 1
		}
		key := backupPathKey(entry.Path)
		if _, dup := manifestSeen[key]; dup {
			fmt.Fprintf(stderr, "restore: duplicate manifest entry %q\n", entry.Path)
			return 1
		}
		manifestSeen[key] = struct{}{}
		zf, ok := fileEntries[key]
		if !ok {
			fmt.Fprintf(stderr, "restore: manifest entry %q missing from zip\n", entry.Path)
			return 1
		}
		rc, err := zf.Open()
		if err != nil {
			fmt.Fprintf(stderr, "restore: open %s: %v\n", entry.Path, err)
			return 1
		}
		data, readErr := io.ReadAll(io.LimitReader(rc, maxBackupFileBytes+1))
		_ = rc.Close()
		if readErr != nil {
			fmt.Fprintf(stderr, "restore: read %s: %v\n", entry.Path, readErr)
			return 1
		}
		if int64(len(data)) > maxBackupFileBytes || int64(len(data)) != entry.Size {
			fmt.Fprintf(stderr, "restore: size mismatch for %s (got %d, manifest %d)\n", entry.Path, len(data), entry.Size)
			return 1
		}
		totalBytes += int64(len(data))
		if totalBytes > maxBackupTotalBytes {
			fmt.Fprintf(stderr, "restore: exceeds %d-byte total limit\n", maxBackupTotalBytes)
			return 1
		}
		sum := sha256.Sum256(data)
		gotHex := hex.EncodeToString(sum[:])
		if !strings.EqualFold(gotHex, entry.SHA256) {
			fmt.Fprintf(stderr, "restore: sha256 mismatch for %s (got %s, manifest %s)\n", entry.Path, gotHex, entry.SHA256)
			return 1
		}
		verified = append(verified, verifiedBackupFile{
			rel:  entry.Path,
			data: data,
			sum:  gotHex,
		})
	}
	if len(manifestSeen) != len(fileEntries) {
		fmt.Fprintln(stderr, "restore: archive contains unlisted file(s) missing from manifest")
		return 1
	}

	if listOnly {
		if manifest.Created != "" {
			fmt.Fprintf(stdout, "Backup created: %s\n", manifest.Created)
		}
		fmt.Fprintf(stdout, "%10s  %-12s  %s\n", "Size", "SHA256", "Path")
		for _, f := range verified {
			short := f.sum
			if len(short) > 12 {
				short = short[:12]
			}
			fmt.Fprintf(stdout, "%10d  %-12s  /%s\n", len(f.data), short, f.rel)
		}
		fmt.Fprintf(stdout, "%d file(s), %s verified\n", len(verified), formatBytes(uint64(totalBytes)))
		return 0
	}

	for _, f := range verified {
		if err := ctx.Err(); err != nil {
			fmt.Fprintf(stderr, "restore: %v\n", err)
			return 1
		}
		if dir := path.Dir(f.rel); dir != "." && dir != "" {
			if err := s.cfg.FS.MkdirAll(ctx, dir); err != nil {
				fmt.Fprintf(stderr, "restore: mkdir %s: %v\n", dir, err)
				return 1
			}
		}
		if err := s.cfg.FS.ReplaceFile(ctx, f.rel, f.data); err != nil {
			fmt.Fprintf(stderr, "restore: write %s: %v\n", f.rel, err)
			return 1
		}
	}
	if err := s.syncStorageAfterWrite(ctx); err != nil {
		fmt.Fprintf(stderr, "restore: sync: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "restored %d file(s) (%s) from %s\n", len(verified), formatBytes(uint64(totalBytes)), archDisp)
	return 0
}
