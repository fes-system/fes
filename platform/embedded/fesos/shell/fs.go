// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/fes-system/fes/platform/embedded/fesos/fat"
)

// DefaultMaxWriteBytes bounds single-file uploads and writes to protect the
// single-core bare-metal Go heap.
const DefaultMaxWriteBytes = 16 << 20

// ErrReadOnly is returned by mutating shell/transfer operations on read-only storage.
var ErrReadOnly = errors.New("shell: read-only filesystem")

// ErrTooLarge is returned when a write or upload exceeds MaxWriteBytes.
var ErrTooLarge = errors.New("shell: file exceeds maximum write size")

// StatFSInfo describes space usage for a mounted filesystem shown by df.
type StatFSInfo struct {
	Mount      string
	FSType     string
	Label      string
	TotalBytes uint64
	FreeBytes  uint64
	UsedBytes  uint64
	Dirty      bool
	Writable   bool
}

// FS is the minimal storage contract required by the shell and file transfer handlers.
// All path arguments are fs.ValidPath-compatible relative paths ("." for root).
type FS interface {
	Open(name string) (fs.File, error)
	Stat(name string) (fs.FileInfo, error)
	ReadDir(name string) ([]fs.DirEntry, error)
	ReadFile(name string) ([]byte, error)
	Writable() bool
	ReplaceFile(ctx context.Context, name string, data []byte) error
	RemoveFile(ctx context.Context, name string) error
	MkdirAll(ctx context.Context, name string) error
	RemoveDir(ctx context.Context, name string) error
	Rename(ctx context.Context, oldName, newName string) error
	Flush() error
	StatFS(ctx context.Context) ([]StatFSInfo, error)
}

// VolumeFSOptions configures NewVolumeFS around a TamaGo fs.FS volume
// (*fat.Volume, *storagepolicy.Volume, or any read-only fs.FS).
type VolumeFSOptions struct {
	// RootMount labels the root entry in df (defaults to "/").
	RootMount string
	// RootFSType labels the root filesystem type in df (defaults to "fat32").
	RootFSType string
	// ReadOnly forces read-only mode even when the underlying volume supports writes.
	ReadOnly bool
	// RunWithStorage wraps read operations under an SD/storage lease when set.
	RunWithStorage func(ctx context.Context, fn func(context.Context) error) error
	// RunWithStorageIfMediaIdle wraps mutating operations targeting fsPaths so
	// currently active core media (including rename destinations) cannot be
	// overwritten, moved, or removed.
	RunWithStorageIfMediaIdle func(ctx context.Context, fsPaths []string, fn func(context.Context) error) error
	// ExtraStatFS appends additional mount stats (for example FESDATA3 ext4) to df.
	ExtraStatFS func(ctx context.Context) []StatFSInfo
	// ProtectedRoots lists top-level directory names that rm -r refuses to delete
	// (for example "fesdata3"). Matched case-insensitively.
	ProtectedRoots []string
}

type writableVolume interface {
	ReplaceFile(ctx context.Context, name string, data []byte) error
	RemoveFile(ctx context.Context, name string) error
	MkdirAll(ctx context.Context, name string) error
	RemoveDir(ctx context.Context, name string) error
	Rename(ctx context.Context, oldName, newName string) error
}

type fatStatFSVolume interface {
	StatFS(ctx context.Context) (fat.FSStats, error)
}

type flusher interface {
	Flush() error
}

type volumeFS struct {
	vol       fs.FS
	writer    writableVolume
	flushFn   flusher
	statFSFn  fatStatFSVolume
	opts      VolumeFSOptions
	protected map[string]bool
}

// NewVolumeFS adapts vol to FS, wiring optional lease coordination and df reporting.
func NewVolumeFS(vol fs.FS, opts VolumeFSOptions) FS {
	if vol == nil {
		return nil
	}
	if opts.RootMount == "" {
		opts.RootMount = "/"
	}
	if opts.RootFSType == "" {
		opts.RootFSType = "fat32"
	}
	v := &volumeFS{vol: vol, opts: opts}
	if !opts.ReadOnly {
		if w, ok := vol.(writableVolume); ok {
			v.writer = w
		}
		if fl, ok := vol.(flusher); ok {
			v.flushFn = fl
		}
	}
	if sf, ok := vol.(fatStatFSVolume); ok {
		v.statFSFn = sf
	}
	if len(opts.ProtectedRoots) > 0 {
		v.protected = make(map[string]bool, len(opts.ProtectedRoots))
		for _, r := range opts.ProtectedRoots {
			if r != "" {
				v.protected[strings.ToLower(strings.Trim(r, "/"))] = true
			}
		}
	}
	return v
}

func (v *volumeFS) runRead(ctx context.Context, fn func(context.Context) error) error {
	if v.opts.RunWithStorage != nil {
		return v.opts.RunWithStorage(ctx, fn)
	}
	return fn(ctx)
}

func (v *volumeFS) runWrite(ctx context.Context, fsPaths []string, fn func(context.Context) error) error {
	if v.opts.RunWithStorageIfMediaIdle != nil {
		return v.opts.RunWithStorageIfMediaIdle(ctx, fsPaths, fn)
	}
	if v.opts.RunWithStorage != nil {
		return v.opts.RunWithStorage(ctx, fn)
	}
	return fn(ctx)
}

func (v *volumeFS) IsProtectedRoot(fsPath string) bool {
	return v.isProtectedRoot(fsPath)
}

func (v *volumeFS) IsCaseInsensitivePath(fsPath string) bool {
	if ci, ok := v.vol.(interface{ IsCaseInsensitivePath(string) bool }); ok {
		return ci.IsCaseInsensitivePath(fsPath)
	}
	fsType := strings.ToLower(v.opts.RootFSType)
	return fsType == "" || strings.HasPrefix(fsType, "fat") || fsType == "exfat" || fsType == "vfat"
}

func (v *volumeFS) isProtectedRoot(fsPath string) bool {
	if fsPath == "." || fsPath == "" {
		return true
	}
	if len(v.protected) == 0 {
		return false
	}
	return v.protected[strings.ToLower(fsPath)]
}

func (v *volumeFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if v.opts.RunWithStorage == nil {
		return v.vol.Open(name)
	}
	// Probe existence/type inside the storage lease, then return a handle that
	// re-acquires RunWithStorage for every subsequent Read/ReadAt/Seek/Stat/ReadDir
	// so streamed reads never touch quiesced or unlocked storage.
	var info fs.FileInfo
	err := v.runRead(context.Background(), func(context.Context) error {
		f, openErr := v.vol.Open(name)
		if openErr != nil {
			return openErr
		}
		var statErr error
		info, statErr = f.Stat()
		_ = f.Close()
		return statErr
	})
	if err != nil {
		return nil, err
	}
	return &coordinatedFile{
		v:     v,
		name:  name,
		isDir: info.IsDir(),
		size:  info.Size(),
	}, nil
}

type coordinatedFile struct {
	v       *volumeFS
	name    string
	isDir   bool
	size    int64
	off     int64
	dirOff  int
	closed  bool
}

func (f *coordinatedFile) Stat() (fs.FileInfo, error) {
	if f.closed {
		return nil, &fs.PathError{Op: "stat", Path: f.name, Err: fs.ErrClosed}
	}
	var info fs.FileInfo
	err := f.v.runRead(context.Background(), func(context.Context) error {
		var statErr error
		info, statErr = fs.Stat(f.v.vol, f.name)
		return statErr
	})
	if err == nil {
		f.size = info.Size()
		f.isDir = info.IsDir()
	}
	return info, err
}

func (f *coordinatedFile) readRange(dst []byte, off int64) (int, error) {
	if f.closed {
		return 0, &fs.PathError{Op: "read", Path: f.name, Err: fs.ErrClosed}
	}
	if off < 0 {
		return 0, &fs.PathError{Op: "read", Path: f.name, Err: fs.ErrInvalid}
	}
	var n int
	var readErr error
	err := f.v.runRead(context.Background(), func(context.Context) error {
		inner, openErr := f.v.vol.Open(f.name)
		if openErr != nil {
			return openErr
		}
		defer inner.Close()
		if ra, ok := inner.(io.ReaderAt); ok {
			n, readErr = ra.ReadAt(dst, off)
			return nil
		}
		if seeker, ok := inner.(io.Seeker); ok {
			if off > 0 {
				if _, seekErr := seeker.Seek(off, io.SeekStart); seekErr != nil {
					return seekErr
				}
			}
			n, readErr = inner.Read(dst)
			return nil
		}
		if off > 0 {
			if _, skipErr := io.CopyN(io.Discard, inner, off); skipErr != nil {
				if skipErr == io.EOF {
					readErr = io.EOF
					return nil
				}
				return skipErr
			}
		}
		n, readErr = inner.Read(dst)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, readErr
}

func (f *coordinatedFile) Read(dst []byte) (int, error) {
	n, err := f.readRange(dst, f.off)
	f.off += int64(n)
	return n, err
}

func (f *coordinatedFile) ReadAt(dst []byte, off int64) (int, error) {
	return f.readRange(dst, off)
}

func (f *coordinatedFile) Seek(offset int64, whence int) (int64, error) {
	if f.closed {
		return 0, &fs.PathError{Op: "seek", Path: f.name, Err: fs.ErrClosed}
	}
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = f.off + offset
	case io.SeekEnd:
		info, err := f.Stat()
		if err != nil {
			return 0, err
		}
		next = info.Size() + offset
	default:
		return 0, &fs.PathError{Op: "seek", Path: f.name, Err: fs.ErrInvalid}
	}
	if next < 0 {
		return 0, &fs.PathError{Op: "seek", Path: f.name, Err: fs.ErrInvalid}
	}
	f.off = next
	return next, nil
}

func (f *coordinatedFile) ReadDir(n int) ([]fs.DirEntry, error) {
	if f.closed {
		return nil, &fs.PathError{Op: "readdir", Path: f.name, Err: fs.ErrClosed}
	}
	if !f.isDir {
		return nil, &fs.PathError{Op: "readdir", Path: f.name, Err: fs.ErrInvalid}
	}
	var entries []fs.DirEntry
	err := f.v.runRead(context.Background(), func(context.Context) error {
		var readErr error
		entries, readErr = fs.ReadDir(f.v.vol, f.name)
		return readErr
	})
	if err != nil {
		return nil, err
	}
	if f.dirOff >= len(entries) {
		if n > 0 {
			return nil, io.EOF
		}
		return nil, nil
	}
	rem := entries[f.dirOff:]
	if n <= 0 || n >= len(rem) {
		f.dirOff = len(entries)
		return rem, nil
	}
	f.dirOff += n
	return rem[:n], nil
}

func (f *coordinatedFile) Close() error {
	f.closed = true
	return nil
}

func (v *volumeFS) Stat(name string) (fs.FileInfo, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrInvalid}
	}
	var info fs.FileInfo
	err := v.runRead(context.Background(), func(context.Context) error {
		var statErr error
		info, statErr = fs.Stat(v.vol, name)
		return statErr
	})
	return info, err
}

func (v *volumeFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	var entries []fs.DirEntry
	err := v.runRead(context.Background(), func(context.Context) error {
		var readErr error
		entries, readErr = fs.ReadDir(v.vol, name)
		return readErr
	})
	return entries, err
}

func (v *volumeFS) ReadFile(name string) ([]byte, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: fs.ErrInvalid}
	}
	var data []byte
	err := v.runRead(context.Background(), func(context.Context) error {
		var readErr error
		data, readErr = fs.ReadFile(v.vol, name)
		return readErr
	})
	return data, err
}

func (v *volumeFS) Writable() bool { return v.writer != nil }

func (v *volumeFS) ReplaceFile(ctx context.Context, name string, data []byte) error {
	if v.writer == nil {
		return ErrReadOnly
	}
	if !fs.ValidPath(name) || name == "." {
		return &fs.PathError{Op: "write", Path: name, Err: fs.ErrInvalid}
	}
	return v.runWrite(ctx, []string{name}, func(runCtx context.Context) error {
		return v.writer.ReplaceFile(runCtx, name, data)
	})
}

func (v *volumeFS) RemoveFile(ctx context.Context, name string) error {
	if v.writer == nil {
		return ErrReadOnly
	}
	if !fs.ValidPath(name) || name == "." {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrInvalid}
	}
	return v.runWrite(ctx, []string{name}, func(runCtx context.Context) error {
		return v.writer.RemoveFile(runCtx, name)
	})
}

func (v *volumeFS) MkdirAll(ctx context.Context, name string) error {
	if v.writer == nil {
		return ErrReadOnly
	}
	if !fs.ValidPath(name) || name == "." {
		return &fs.PathError{Op: "mkdir", Path: name, Err: fs.ErrInvalid}
	}
	return v.runWrite(ctx, []string{name}, func(runCtx context.Context) error {
		return v.writer.MkdirAll(runCtx, name)
	})
}

func (v *volumeFS) RemoveDir(ctx context.Context, name string) error {
	if v.writer == nil {
		return ErrReadOnly
	}
	if !fs.ValidPath(name) || v.isProtectedRoot(name) {
		return &fs.PathError{Op: "rmdir", Path: name, Err: fs.ErrInvalid}
	}
	return v.runWrite(ctx, []string{name}, func(runCtx context.Context) error {
		return v.writer.RemoveDir(runCtx, name)
	})
}

func (v *volumeFS) Rename(ctx context.Context, oldName, newName string) error {
	if v.writer == nil {
		return ErrReadOnly
	}
	if !fs.ValidPath(oldName) || !fs.ValidPath(newName) || v.isProtectedRoot(oldName) || newName == "." {
		return &fs.PathError{Op: "rename", Path: oldName, Err: fs.ErrInvalid}
	}
	return v.runWrite(ctx, []string{oldName, newName}, func(runCtx context.Context) error {
		return v.writer.Rename(runCtx, oldName, newName)
	})
}

func (v *volumeFS) Flush() error {
	if v.writer == nil || v.flushFn == nil {
		return nil
	}
	return v.runRead(context.Background(), func(context.Context) error {
		return v.flushFn.Flush()
	})
}

func (v *volumeFS) StatFS(ctx context.Context) ([]StatFSInfo, error) {
	var out []StatFSInfo
	if v.statFSFn != nil {
		err := v.runRead(ctx, func(runCtx context.Context) error {
			st, statErr := v.statFSFn.StatFS(runCtx)
			if statErr != nil {
				return statErr
			}
			out = append(out, StatFSInfo{
				Mount:      v.opts.RootMount,
				FSType:     v.opts.RootFSType,
				Label:      st.Label,
				TotalBytes: st.TotalBytes,
				FreeBytes:  st.FreeBytes,
				UsedBytes:  st.UsedBytes,
				Dirty:      st.Dirty,
				Writable:   v.Writable(),
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if v.opts.ExtraStatFS != nil {
		out = append(out, v.opts.ExtraStatFS(ctx)...)
	}
	return out, nil
}

// ResolvePath resolves target against cwd (both Unix-style display paths rooted at "/").
// It returns the canonical display path (e.g. "/" or "/FES/BOOT.JSON") and the
// corresponding io/fs relative path (e.g. "." or "FES/BOOT.JSON").
func ResolvePath(cwd, target string) (displayPath, fsPath string, err error) {
	if strings.ContainsRune(target, '\x00') || strings.ContainsRune(cwd, '\x00') {
		return "", "", fmt.Errorf("invalid path containing NUL")
	}
	cwd = strings.ReplaceAll(cwd, "\\", "/")
	if cwd == "" || !strings.HasPrefix(cwd, "/") {
		cwd = "/"
	}
	target = strings.ReplaceAll(target, "\\", "/")
	var combined string
	if target == "" || target == "." {
		combined = cwd
	} else if strings.HasPrefix(target, "/") {
		combined = target
	} else {
		combined = cwd + "/" + target
	}
	cleaned := path.Clean("/" + combined)
	if cleaned == "/" {
		return "/", ".", nil
	}
	rel := strings.TrimPrefix(cleaned, "/")
	if !fs.ValidPath(rel) {
		return "", "", fmt.Errorf("invalid path %q", target)
	}
	return cleaned, rel, nil
}
