// SPDX-License-Identifier: GPL-3.0-or-later

package storagepolicy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
)

// StreamWriteFile is a writable streaming file handle returned by OpenWriteStream.
type StreamWriteFile interface {
	io.Writer
	io.WriterAt
	Sync() error
	Close() error
}

type streamWriteWrapper struct {
	file   io.WriteCloser
	mount  WritableMount
	closed bool
}

func (w *streamWriteWrapper) Write(p []byte) (int, error) {
	return w.file.Write(p)
}

func (w *streamWriteWrapper) WriteAt(p []byte, off int64) (int, error) {
	if wa, ok := w.file.(io.WriterAt); ok {
		return wa.WriteAt(p, off)
	}
	return 0, errors.ErrUnsupported
}

func (w *streamWriteWrapper) Sync() error {
	if s, ok := w.file.(interface{ Sync() error }); ok {
		return s.Sync()
	}
	if w.mount != nil {
		return w.mount.Flush()
	}
	return nil
}

func (w *streamWriteWrapper) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	return w.file.Close()
}

// WritableMount is a secondary writable filesystem attached under a top-level
// directory name (for example a writable ext4 partition mounted at "fesdata3").
type WritableMount interface {
	fs.FS
	WriteFile(name string, data []byte) error
	CreateFile(ctx context.Context, name string, data []byte) error
	ReplaceFile(ctx context.Context, name string, data []byte) error
	RemoveFile(ctx context.Context, name string) error
	Mkdir(ctx context.Context, name string) error
	MkdirAll(ctx context.Context, name string) error
	RemoveDir(ctx context.Context, name string) error
	Rename(ctx context.Context, oldName, newName string) error
	Flush() error
}

func validateMountPrefix(prefix string) error {
	if prefix == "" || prefix == "." || prefix == ".." || !fs.ValidPath(prefix) ||
		strings.ContainsAny(prefix, "/\\") || prefix != strings.ToLower(prefix) {
		return fmt.Errorf("storage policy: invalid mount prefix %q", prefix)
	}
	return nil
}

// AttachReadOnlyMount mounts sub read-only under a single top-level directory
// name (for example "fesdata3"). All writes targeting prefix return ErrWriteProtected.
func (v *Volume) AttachReadOnlyMount(prefix string, sub fs.FS) error {
	if v == nil || v.Volume == nil {
		return fmt.Errorf("storage policy: missing checked volume")
	}
	if sub == nil || validateMountPrefix(prefix) != nil {
		return fmt.Errorf("storage policy: invalid read-only mount %q", prefix)
	}
	v.mountMu.Lock()
	defer v.mountMu.Unlock()
	if _, exists := v.readOnlyMounts[prefix]; exists {
		return fmt.Errorf("storage policy: mount %q already attached", prefix)
	}
	if _, exists := v.writableMounts[prefix]; exists {
		return fmt.Errorf("storage policy: mount %q already attached", prefix)
	}
	if v.readOnlyMounts == nil {
		v.readOnlyMounts = make(map[string]fs.FS)
	}
	v.readOnlyMounts[prefix] = sub
	return nil
}

// AttachWritableMount mounts sub read-write under a single top-level directory
// name (for example "fesdata3"). Writes targeting prefix route to sub instead of FAT32.
func (v *Volume) AttachWritableMount(prefix string, sub WritableMount) error {
	if v == nil || v.Volume == nil {
		return fmt.Errorf("storage policy: missing checked volume")
	}
	if sub == nil || validateMountPrefix(prefix) != nil {
		return fmt.Errorf("storage policy: invalid writable mount %q", prefix)
	}
	if ro, ok := sub.(interface{ Writable() bool }); ok && !ro.Writable() {
		return fmt.Errorf("%w: %s", block.ErrReadOnly, prefix)
	}
	v.mountMu.Lock()
	defer v.mountMu.Unlock()
	if _, exists := v.readOnlyMounts[prefix]; exists {
		return fmt.Errorf("storage policy: mount %q already attached", prefix)
	}
	if _, exists := v.writableMounts[prefix]; exists {
		return fmt.Errorf("storage policy: mount %q already attached", prefix)
	}
	if v.writableMounts == nil {
		v.writableMounts = make(map[string]WritableMount)
	}
	v.writableMounts[prefix] = sub
	return nil
}

// ReplaceWritableMount attaches or replaces a writable secondary mount under
// prefix (for example after expanding or creating FESDATA3 in place).
func (v *Volume) ReplaceWritableMount(prefix string, sub WritableMount) error {
	if v == nil || v.Volume == nil {
		return fmt.Errorf("storage policy: missing checked volume")
	}
	if sub == nil || validateMountPrefix(prefix) != nil {
		return fmt.Errorf("storage policy: invalid writable mount %q", prefix)
	}
	if ro, ok := sub.(interface{ Writable() bool }); ok && !ro.Writable() {
		return fmt.Errorf("%w: %s", block.ErrReadOnly, prefix)
	}
	v.mountMu.Lock()
	defer v.mountMu.Unlock()
	if _, exists := v.readOnlyMounts[prefix]; exists {
		return fmt.Errorf("storage policy: mount %q is read-only", prefix)
	}
	if v.writableMounts == nil {
		v.writableMounts = make(map[string]WritableMount)
	}
	v.writableMounts[prefix] = sub
	return nil
}

func (v *Volume) copyMountsTo(dst *Volume) {
	if v == nil || dst == nil {
		return
	}
	v.mountMu.RLock()
	defer v.mountMu.RUnlock()
	if len(v.readOnlyMounts) == 0 && len(v.writableMounts) == 0 {
		return
	}
	dst.mountMu.Lock()
	if len(v.readOnlyMounts) > 0 {
		dst.readOnlyMounts = make(map[string]fs.FS, len(v.readOnlyMounts))
		for k, m := range v.readOnlyMounts {
			dst.readOnlyMounts[k] = m
		}
	}
	if len(v.writableMounts) > 0 {
		dst.writableMounts = make(map[string]WritableMount, len(v.writableMounts))
		for k, m := range v.writableMounts {
			dst.writableMounts[k] = m
		}
	}
	dst.mountMu.Unlock()
}

func (v *Volume) readOnlyMountPrefixes() []string {
	if v == nil {
		return nil
	}
	v.mountMu.RLock()
	defer v.mountMu.RUnlock()
	if len(v.readOnlyMounts) == 0 {
		return nil
	}
	out := make([]string, 0, len(v.readOnlyMounts))
	for k := range v.readOnlyMounts {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (v *Volume) allMountPrefixes() []string {
	if v == nil {
		return nil
	}
	v.mountMu.RLock()
	defer v.mountMu.RUnlock()
	total := len(v.readOnlyMounts) + len(v.writableMounts)
	if total == 0 {
		return nil
	}
	out := make([]string, 0, total)
	for k := range v.readOnlyMounts {
		out = append(out, k)
	}
	for k := range v.writableMounts {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (v *Volume) routeMount(name string) (fs.FS, string, string, bool) {
	if v == nil {
		return nil, "", "", false
	}
	v.mountMu.RLock()
	defer v.mountMu.RUnlock()
	if len(v.readOnlyMounts) == 0 && len(v.writableMounts) == 0 {
		return nil, "", "", false
	}
	if sub, ok := v.readOnlyMounts[name]; ok {
		return sub, ".", name, true
	}
	if sub, ok := v.writableMounts[name]; ok {
		return sub, ".", name, true
	}
	prefix, rest, ok := strings.Cut(name, "/")
	if !ok {
		return nil, "", "", false
	}
	if sub, found := v.readOnlyMounts[prefix]; found {
		return sub, rest, prefix, true
	}
	if sub, found := v.writableMounts[prefix]; found {
		return sub, rest, prefix, true
	}
	return nil, "", "", false
}

func (v *Volume) routeWritableMount(name string) (WritableMount, string, string, bool) {
	if v == nil {
		return nil, "", "", false
	}
	v.mountMu.RLock()
	defer v.mountMu.RUnlock()
	if len(v.writableMounts) == 0 {
		return nil, "", "", false
	}
	if sub, ok := v.writableMounts[name]; ok {
		return sub, ".", name, true
	}
	prefix, rest, ok := strings.Cut(name, "/")
	if !ok {
		return nil, "", "", false
	}
	if sub, found := v.writableMounts[prefix]; found {
		return sub, rest, prefix, true
	}
	return nil, "", "", false
}

func (v *Volume) hasWritableMountCollision(cleanLower, rawName string) bool {
	v.mountMu.RLock()
	defer v.mountMu.RUnlock()
	if len(v.writableMounts) == 0 {
		return false
	}
	for prefix := range v.writableMounts {
		if cleanLower == prefix || strings.HasPrefix(cleanLower, prefix+"/") {
			// Exact lowercase prefix matches route to the writable mount, unless
			// caller used different casing (e.g. "FESDATA3/...") or targeted the mount point itself.
			if rawName == prefix {
				return true
			}
			if !strings.HasPrefix(rawName, prefix+"/") {
				return true
			}
		}
	}
	return false
}

// IsCaseInsensitivePath reports whether the backing filesystem for name
// resolves path components case-insensitively (true for root FAT32, false
// for attached mounts such as FESDATA3 ext4 unless the mount declares otherwise).
func (v *Volume) IsCaseInsensitivePath(name string) bool {
	clean := path.Clean(strings.TrimPrefix(name, "/"))
	if clean == "" || clean == "." {
		return true
	}
	if sub, subPath, _, ok := v.routeMount(clean); ok {
		if ci, ok := sub.(interface{ IsCaseInsensitivePath(string) bool }); ok {
			return ci.IsCaseInsensitivePath(subPath)
		}
		return false
	}
	return true
}

// Open implements fs.FS, routing attached mounts before FAT32.
func (v *Volume) Open(name string) (fs.File, error) {
	if v == nil || v.Volume == nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrClosed}
	}
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if sub, subPath, prefix, ok := v.routeMount(name); ok {
		f, err := sub.Open(subPath)
		if err != nil {
			return nil, err
		}
		if subPath == "." {
			return &mountedRootFile{File: f, mountName: prefix}, nil
		}
		return f, nil
	}
	if name == "." {
		entries, err := v.ReadDir(".")
		if err != nil {
			return nil, err
		}
		info, err := fs.Stat(v.Volume, ".")
		if err != nil {
			return nil, err
		}
		return &mergedRootDir{info: info, entries: entries}, nil
	}
	return v.Volume.Open(name)
}

// Stat implements fs.StatFS across FAT32 and attached mounts.
func (v *Volume) Stat(name string) (fs.FileInfo, error) {
	if v == nil || v.Volume == nil {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrClosed}
	}
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrInvalid}
	}
	if sub, subPath, prefix, ok := v.routeMount(name); ok {
		info, err := fs.Stat(sub, subPath)
		if err != nil {
			return nil, err
		}
		if subPath == "." {
			return renamedFileInfo{FileInfo: info, name: prefix}, nil
		}
		return info, nil
	}
	return fs.Stat(v.Volume, name)
}

// ReadDir implements fs.ReadDirFS, merging attached mount roots into ".".
func (v *Volume) ReadDir(name string) ([]fs.DirEntry, error) {
	if v == nil || v.Volume == nil {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrClosed}
	}
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	if sub, subPath, _, ok := v.routeMount(name); ok {
		return fs.ReadDir(sub, subPath)
	}
	entries, err := fs.ReadDir(v.Volume, name)
	if err != nil {
		return nil, err
	}
	if name != "." {
		return entries, nil
	}
	prefixes := v.allMountPrefixes()
	if len(prefixes) == 0 {
		return entries, nil
	}
	present := make(map[string]bool, len(entries))
	for _, e := range entries {
		present[strings.ToLower(e.Name())] = true
	}
	merged := append([]fs.DirEntry(nil), entries...)
	for _, p := range prefixes {
		if !present[p] {
			merged = append(merged, fs.FileInfoToDirEntry(virtualMountDirInfo{name: p}))
		}
	}
	sort.Slice(merged, func(i, j int) bool {
		return merged[i].Name() < merged[j].Name()
	})
	return merged, nil
}

// ReadFile implements fs.ReadFileFS across FAT32 and attached mounts.
func (v *Volume) ReadFile(name string) ([]byte, error) {
	if v == nil || v.Volume == nil {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: fs.ErrClosed}
	}
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: fs.ErrInvalid}
	}
	if sub, subPath, _, ok := v.routeMount(name); ok {
		return fs.ReadFile(sub, subPath)
	}
	return fs.ReadFile(v.Volume, name)
}

type renamedFileInfo struct {
	fs.FileInfo
	name string
}

func (r renamedFileInfo) Name() string { return r.name }

type mountedRootFile struct {
	fs.File
	mountName string
}

func (m *mountedRootFile) Stat() (fs.FileInfo, error) {
	info, err := m.File.Stat()
	if err != nil {
		return nil, err
	}
	return renamedFileInfo{FileInfo: info, name: m.mountName}, nil
}

func (m *mountedRootFile) ReadDir(n int) ([]fs.DirEntry, error) {
	if d, ok := m.File.(fs.ReadDirFile); ok {
		return d.ReadDir(n)
	}
	return nil, fs.ErrInvalid
}

type virtualMountDirInfo struct{ name string }

func (i virtualMountDirInfo) Name() string       { return i.name }
func (i virtualMountDirInfo) Size() int64        { return 0 }
func (i virtualMountDirInfo) Mode() fs.FileMode  { return fs.ModeDir | 0o555 }
func (i virtualMountDirInfo) ModTime() time.Time { return time.Time{} }
func (i virtualMountDirInfo) IsDir() bool        { return true }
func (i virtualMountDirInfo) Sys() any           { return nil }

type mergedRootDir struct {
	info    fs.FileInfo
	entries []fs.DirEntry
	pos     int
	closed  bool
}

func (d *mergedRootDir) Stat() (fs.FileInfo, error) {
	if d.closed {
		return nil, fs.ErrClosed
	}
	return d.info, nil
}
func (d *mergedRootDir) Read([]byte) (int, error) { return 0, fs.ErrInvalid }
func (d *mergedRootDir) Close() error {
	d.closed = true
	return nil
}
func (d *mergedRootDir) ReadDir(n int) ([]fs.DirEntry, error) {
	if d.closed {
		return nil, fs.ErrClosed
	}
	rem := d.entries[d.pos:]
	if n <= 0 {
		d.pos = len(d.entries)
		out := make([]fs.DirEntry, len(rem))
		copy(out, rem)
		return out, nil
	}
	if len(rem) == 0 {
		return nil, io.EOF
	}
	if n > len(rem) {
		n = len(rem)
	}
	out := make([]fs.DirEntry, n)
	copy(out, rem[:n])
	d.pos += n
	return out, nil
}
