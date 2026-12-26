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
	MaxBackupArchiveSize = 20 << 20
	maxBackupManifestCap = 256 << 10
	backupWalkMaxDepth   = 16
	defaultExt4BackupDir = "/fesdata3/fesos/backups"
	defaultFATBackupDir  = "/FES/BACKUPS"
)

// ErrInvalidBackup reports archive, manifest, path, size, or SHA-256 validation errors.
var ErrInvalidBackup = errors.New("invalid backup archive")

// BackupFileInfo describes one verified file inside a backup archive.
type BackupFileInfo struct {
	Path   string
	Size   int64
	SHA256 string
}

// BackupBuildResult holds an encoded backup zip and its manifest summary.
type BackupBuildResult struct {
	ZipBytes   []byte
	Files      []BackupFileInfo
	TotalBytes int64
	Created    string
}

// BackupRestoreResult summarizes an inspected or applied backup restore.
type BackupRestoreResult struct {
	Files      []BackupFileInfo
	TotalBytes int64
	Created    string
	DryRun     bool
}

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

// BuildBackupArchive collects allowlisted user settings and saves from fsys
// into an in-memory SHA-256-manifested zip archive.
func BuildBackupArchive(ctx context.Context, fsys FS, now time.Time) (BackupBuildResult, error) {
	if fsys == nil {
		return BackupBuildResult{}, errors.New("no filesystem mounted")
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
		info, statErr := fsys.Stat(rel)
		if statErr != nil {
			if errors.Is(statErr, fs.ErrNotExist) {
				continue
			}
			return BackupBuildResult{}, fmt.Errorf("stat %s: %w", rel, statErr)
		}
		if info.IsDir() {
			continue
		}
		if err := addCandidate(rel); err != nil {
			return BackupBuildResult{}, err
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
		entries, err := fsys.ReadDir(rel)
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
		info, statErr := fsys.Stat(dir)
		if statErr != nil {
			if errors.Is(statErr, fs.ErrNotExist) {
				continue
			}
			return BackupBuildResult{}, fmt.Errorf("stat %s: %w", dir, statErr)
		}
		if !info.IsDir() {
			continue
		}
		if err := walkDir(dir, 0); err != nil {
			return BackupBuildResult{}, err
		}
	}

	sort.Strings(collected)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	manifest := backupManifest{
		Version: backupFormatVersion,
		Files:   make([]backupManifestEntry, 0, len(collected)),
	}
	if !now.IsZero() {
		manifest.Created = now.UTC().Format(time.RFC3339)
	}

	files := make([]BackupFileInfo, 0, len(collected))
	var totalBytes int64
	for _, rel := range collected {
		if err := ctx.Err(); err != nil {
			return BackupBuildResult{}, err
		}
		info, err := fsys.Stat(rel)
		if err != nil {
			return BackupBuildResult{}, fmt.Errorf("stat %s: %w", rel, err)
		}
		if info.IsDir() {
			continue
		}
		if info.Size() > maxBackupFileBytes {
			return BackupBuildResult{}, fmt.Errorf("%s exceeds %d-byte per-file limit", rel, maxBackupFileBytes)
		}
		if totalBytes+info.Size() > maxBackupTotalBytes {
			return BackupBuildResult{}, fmt.Errorf("exceeds %d-byte total backup limit", maxBackupTotalBytes)
		}
		data, err := fsys.ReadFile(rel)
		if err != nil {
			return BackupBuildResult{}, fmt.Errorf("read %s: %w", rel, err)
		}
		if int64(len(data)) > maxBackupFileBytes {
			return BackupBuildResult{}, fmt.Errorf("%s exceeds %d-byte per-file limit", rel, maxBackupFileBytes)
		}
		totalBytes += int64(len(data))
		if totalBytes > maxBackupTotalBytes {
			return BackupBuildResult{}, fmt.Errorf("exceeds %d-byte total backup limit", maxBackupTotalBytes)
		}
		sum := sha256.Sum256(data)
		sumHex := hex.EncodeToString(sum[:])
		manifest.Files = append(manifest.Files, backupManifestEntry{
			Path:   rel,
			Size:   int64(len(data)),
			SHA256: sumHex,
		})
		files = append(files, BackupFileInfo{
			Path:   rel,
			Size:   int64(len(data)),
			SHA256: sumHex,
		})
		w, err := zw.Create(rel)
		if err != nil {
			return BackupBuildResult{}, fmt.Errorf("zip create %s: %w", rel, err)
		}
		if _, err := w.Write(data); err != nil {
			return BackupBuildResult{}, fmt.Errorf("zip write %s: %w", rel, err)
		}
	}

	mRaw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return BackupBuildResult{}, fmt.Errorf("encode manifest: %w", err)
	}
	mRaw = append(mRaw, '\n')
	mw, err := zw.Create(backupManifestName)
	if err != nil {
		return BackupBuildResult{}, fmt.Errorf("zip create %s: %w", backupManifestName, err)
	}
	if _, err := mw.Write(mRaw); err != nil {
		return BackupBuildResult{}, fmt.Errorf("zip write %s: %w", backupManifestName, err)
	}
	if err := zw.Close(); err != nil {
		return BackupBuildResult{}, fmt.Errorf("close zip: %w", err)
	}
	if int64(buf.Len()) > MaxBackupArchiveSize {
		return BackupBuildResult{}, fmt.Errorf("archive exceeds %d-byte limit", MaxBackupArchiveSize)
	}
	return BackupBuildResult{
		ZipBytes:   buf.Bytes(),
		Files:      files,
		TotalBytes: totalBytes,
		Created:    manifest.Created,
	}, nil
}

// RestoreBackupArchive verifies every entry in raw against BACKUP.JSON (allowlist,
// size, and SHA-256) before optionally applying the files to fsys. Validation
// failures wrap ErrInvalidBackup.
func RestoreBackupArchive(ctx context.Context, fsys FS, raw []byte, dryRun bool, syncFn func(context.Context) error) (BackupRestoreResult, error) {
	if !dryRun {
		if fsys == nil {
			return BackupRestoreResult{}, errors.New("no filesystem mounted")
		}
		if !fsys.Writable() {
			return BackupRestoreResult{}, errors.New("read-only filesystem")
		}
	}
	if len(raw) == 0 {
		return BackupRestoreResult{}, fmt.Errorf("%w: empty archive", ErrInvalidBackup)
	}
	if int64(len(raw)) > MaxBackupArchiveSize {
		return BackupRestoreResult{}, fmt.Errorf("%w: archive exceeds %d-byte limit", ErrInvalidBackup, MaxBackupArchiveSize)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return BackupRestoreResult{}, fmt.Errorf("%w: open zip: %v", ErrInvalidBackup, err)
	}
	if len(zr.File) > maxUnzipEntries {
		return BackupRestoreResult{}, fmt.Errorf("%w: too many entries (%d > %d)", ErrInvalidBackup, len(zr.File), maxUnzipEntries)
	}

	var manifestZF *zip.File
	fileEntries := make(map[string]*zip.File, min(len(zr.File), maxBackupFiles))
	for _, zf := range zr.File {
		if zf.Mode()&fs.ModeSymlink != 0 {
			return BackupRestoreResult{}, fmt.Errorf("%w: refusing symlink entry %q", ErrInvalidBackup, zf.Name)
		}
		if zf.FileInfo().IsDir() {
			continue
		}
		clean, err := sanitizeZipEntryName(zf.Name)
		if err != nil || clean == "" {
			return BackupRestoreResult{}, fmt.Errorf("%w: unsafe zip entry %q", ErrInvalidBackup, zf.Name)
		}
		if strings.EqualFold(clean, backupManifestName) {
			if manifestZF != nil {
				return BackupRestoreResult{}, fmt.Errorf("%w: duplicate %s in archive", ErrInvalidBackup, backupManifestName)
			}
			manifestZF = zf
			continue
		}
		if !isAllowedBackupRelPath(clean) {
			return BackupRestoreResult{}, fmt.Errorf("%w: disallowed path %q in archive", ErrInvalidBackup, zf.Name)
		}
		if len(fileEntries) >= maxBackupFiles {
			return BackupRestoreResult{}, fmt.Errorf("%w: too many files (%d max)", ErrInvalidBackup, maxBackupFiles)
		}
		key := backupPathKey(clean)
		if _, dup := fileEntries[key]; dup {
			return BackupRestoreResult{}, fmt.Errorf("%w: duplicate entry %q in archive", ErrInvalidBackup, zf.Name)
		}
		fileEntries[key] = zf
	}
	if manifestZF == nil {
		return BackupRestoreResult{}, fmt.Errorf("%w: missing %s manifest", ErrInvalidBackup, backupManifestName)
	}

	mRC, err := manifestZF.Open()
	if err != nil {
		return BackupRestoreResult{}, fmt.Errorf("%w: open %s: %v", ErrInvalidBackup, backupManifestName, err)
	}
	mRaw, err := io.ReadAll(io.LimitReader(mRC, maxBackupManifestCap+1))
	_ = mRC.Close()
	if err != nil || int64(len(mRaw)) > maxBackupManifestCap {
		return BackupRestoreResult{}, fmt.Errorf("%w: invalid or oversized %s", ErrInvalidBackup, backupManifestName)
	}
	var manifest backupManifest
	if err := json.Unmarshal(mRaw, &manifest); err != nil {
		return BackupRestoreResult{}, fmt.Errorf("%w: parse %s: %v", ErrInvalidBackup, backupManifestName, err)
	}
	if manifest.Version != backupFormatVersion {
		return BackupRestoreResult{}, fmt.Errorf("%w: unsupported backup manifest version %d", ErrInvalidBackup, manifest.Version)
	}
	if len(manifest.Files) > maxBackupFiles {
		return BackupRestoreResult{}, fmt.Errorf("%w: manifest exceeds %d files", ErrInvalidBackup, maxBackupFiles)
	}

	verified := make([]verifiedBackupFile, 0, len(manifest.Files))
	infos := make([]BackupFileInfo, 0, len(manifest.Files))
	manifestSeen := make(map[string]struct{}, len(manifest.Files))
	var totalBytes int64
	for _, entry := range manifest.Files {
		if err := ctx.Err(); err != nil {
			return BackupRestoreResult{}, err
		}
		if !isAllowedBackupRelPath(entry.Path) {
			return BackupRestoreResult{}, fmt.Errorf("%w: disallowed manifest path %q", ErrInvalidBackup, entry.Path)
		}
		if entry.Size < 0 || entry.Size > maxBackupFileBytes {
			return BackupRestoreResult{}, fmt.Errorf("%w: invalid size %d for %q", ErrInvalidBackup, entry.Size, entry.Path)
		}
		key := backupPathKey(entry.Path)
		if _, dup := manifestSeen[key]; dup {
			return BackupRestoreResult{}, fmt.Errorf("%w: duplicate manifest entry %q", ErrInvalidBackup, entry.Path)
		}
		manifestSeen[key] = struct{}{}
		zf, ok := fileEntries[key]
		if !ok {
			return BackupRestoreResult{}, fmt.Errorf("%w: manifest entry %q missing from zip", ErrInvalidBackup, entry.Path)
		}
		rc, err := zf.Open()
		if err != nil {
			return BackupRestoreResult{}, fmt.Errorf("%w: open %s: %v", ErrInvalidBackup, entry.Path, err)
		}
		data, readErr := io.ReadAll(io.LimitReader(rc, maxBackupFileBytes+1))
		_ = rc.Close()
		if readErr != nil {
			return BackupRestoreResult{}, fmt.Errorf("%w: read %s: %v", ErrInvalidBackup, entry.Path, readErr)
		}
		if int64(len(data)) > maxBackupFileBytes || int64(len(data)) != entry.Size {
			return BackupRestoreResult{}, fmt.Errorf("%w: size mismatch for %s (got %d, manifest %d)", ErrInvalidBackup, entry.Path, len(data), entry.Size)
		}
		totalBytes += int64(len(data))
		if totalBytes > maxBackupTotalBytes {
			return BackupRestoreResult{}, fmt.Errorf("%w: exceeds %d-byte total limit", ErrInvalidBackup, maxBackupTotalBytes)
		}
		sum := sha256.Sum256(data)
		gotHex := hex.EncodeToString(sum[:])
		if !strings.EqualFold(gotHex, entry.SHA256) {
			return BackupRestoreResult{}, fmt.Errorf("%w: sha256 mismatch for %s (got %s, manifest %s)", ErrInvalidBackup, entry.Path, gotHex, entry.SHA256)
		}
		verified = append(verified, verifiedBackupFile{rel: entry.Path, data: data, sum: gotHex})
		infos = append(infos, BackupFileInfo{Path: entry.Path, Size: int64(len(data)), SHA256: gotHex})
	}
	if len(manifestSeen) != len(fileEntries) {
		return BackupRestoreResult{}, fmt.Errorf("%w: archive contains unlisted file(s) missing from manifest", ErrInvalidBackup)
	}

	res := BackupRestoreResult{
		Files:      infos,
		TotalBytes: totalBytes,
		Created:    manifest.Created,
		DryRun:     dryRun,
	}
	if dryRun {
		return res, nil
	}

	for _, f := range verified {
		if err := ctx.Err(); err != nil {
			return BackupRestoreResult{}, err
		}
		if dir := path.Dir(f.rel); dir != "." && dir != "" {
			if err := fsys.MkdirAll(ctx, dir); err != nil {
				return BackupRestoreResult{}, fmt.Errorf("mkdir %s: %w", dir, err)
			}
		}
		if err := fsys.ReplaceFile(ctx, f.rel, f.data); err != nil {
			return BackupRestoreResult{}, fmt.Errorf("write %s: %w", f.rel, err)
		}
	}
	if syncFn != nil {
		if err := syncFn(ctx); err != nil {
			return BackupRestoreResult{}, fmt.Errorf("sync: %w", err)
		}
	} else if err := fsys.Flush(); err != nil {
		return BackupRestoreResult{}, fmt.Errorf("sync: %w", err)
	}
	return res, nil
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

	var now time.Time
	if s.cfg.Tools.Now != nil {
		now = s.cfg.Tools.Now()
	} else {
		now = time.Now().UTC()
	}
	res, err := BuildBackupArchive(ctx, s.cfg.FS, now)
	if err != nil {
		fmt.Fprintf(stderr, "backup: %v\n", err)
		return 1
	}

	if dir := path.Dir(destRel); dir != "." && dir != "" {
		if err := s.cfg.FS.MkdirAll(ctx, dir); err != nil {
			fmt.Fprintf(stderr, "backup: mkdir %s: %v\n", dir, err)
			return 1
		}
	}
	if err := s.cfg.FS.ReplaceFile(ctx, destRel, res.ZipBytes); err != nil {
		fmt.Fprintf(stderr, "backup: write %s: %v\n", destDisp, err)
		return 1
	}
	if err := s.syncStorageAfterWrite(ctx); err != nil {
		fmt.Fprintf(stderr, "backup: sync: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "saved %s (%d file(s), %s data, %s zip)\n",
		destDisp, len(res.Files), formatBytes(uint64(res.TotalBytes)), formatBytes(uint64(len(res.ZipBytes))))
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
	if info.Size() > MaxBackupArchiveSize {
		fmt.Fprintf(stderr, "restore: %s: archive exceeds %d-byte limit\n", archDisp, MaxBackupArchiveSize)
		return 1
	}
	raw, err := s.cfg.FS.ReadFile(archRel)
	if err != nil {
		fmt.Fprintf(stderr, "restore: read %s: %v\n", archDisp, err)
		return 1
	}
	res, err := RestoreBackupArchive(ctx, s.cfg.FS, raw, listOnly, s.syncStorageAfterWrite)
	if err != nil {
		fmt.Fprintf(stderr, "restore: %v\n", err)
		return 1
	}
	if listOnly {
		if res.Created != "" {
			fmt.Fprintf(stdout, "Backup created: %s\n", res.Created)
		}
		fmt.Fprintf(stdout, "%10s  %-12s  %s\n", "Size", "SHA256", "Path")
		for _, f := range res.Files {
			short := f.SHA256
			if len(short) > 12 {
				short = short[:12]
			}
			fmt.Fprintf(stdout, "%10d  %-12s  /%s\n", f.Size, short, f.Path)
		}
		fmt.Fprintf(stdout, "%d file(s), %s verified\n", len(res.Files), formatBytes(uint64(res.TotalBytes)))
		return 0
	}
	fmt.Fprintf(stdout, "restored %d file(s) (%s) from %s\n", len(res.Files), formatBytes(uint64(res.TotalBytes)), archDisp)
	return 0
}
