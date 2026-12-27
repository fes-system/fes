// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strings"
	"time"
)

// DynamicMount attaches a hotpluggable child filesystem under a top-level
// directory name (for example "usb0" mounted at /usb0). Resolve returns nil
// when the device is detached or unmounted.
type DynamicMount struct {
	Name    string
	Resolve func() FS
}

type mountFS struct {
	root   FS
	mounts []DynamicMount
}

// NewMountFS overlays dynamic child mounts onto root. When root is nil, returns nil.
func NewMountFS(root FS, mounts ...DynamicMount) FS {
	if root == nil {
		return nil
	}
	clean := make([]DynamicMount, 0, len(mounts))
	for _, m := range mounts {
		name := strings.Trim(m.Name, "/")
		if name == "" || strings.Contains(name, "/") || m.Resolve == nil {
			continue
		}
		clean = append(clean, DynamicMount{Name: name, Resolve: m.Resolve})
	}
	if len(clean) == 0 {
		return root
	}
	return &mountFS{root: root, mounts: clean}
}

func (m *mountFS) match(fsPath string) (mount DynamicMount, subPath string, sub FS, matched bool) {
	if fsPath == "." || fsPath == "" {
		return DynamicMount{}, "", nil, false
	}
	first, rest, hasRest := strings.Cut(fsPath, "/")
	for _, dm := range m.mounts {
		if strings.EqualFold(first, dm.Name) {
			if !hasRest {
				return dm, ".", dm.Resolve(), true
			}
			return dm, rest, dm.Resolve(), true
		}
	}
	return DynamicMount{}, "", nil, false
}

func (m *mountFS) IsProtectedRoot(fsPath string) bool {
	if fsPath == "." || fsPath == "" {
		return true
	}
	for _, dm := range m.mounts {
		if strings.EqualFold(fsPath, dm.Name) {
			return true
		}
	}
	if pr, ok := m.root.(interface{ IsProtectedRoot(string) bool }); ok {
		return pr.IsProtectedRoot(fsPath)
	}
	return false
}

func (m *mountFS) IsCaseInsensitivePath(fsPath string) bool {
	if _, subPath, sub, ok := m.match(fsPath); ok {
		if sub == nil {
			return false
		}
		if ci, ok := sub.(interface{ IsCaseInsensitivePath(string) bool }); ok {
			return ci.IsCaseInsensitivePath(subPath)
		}
		return false
	}
	if ci, ok := m.root.(interface{ IsCaseInsensitivePath(string) bool }); ok {
		return ci.IsCaseInsensitivePath(fsPath)
	}
	return false
}

type synthDirInfo struct {
	name string
}

func (d synthDirInfo) Name() string       { return d.name }
func (d synthDirInfo) Size() int64        { return 0 }
func (d synthDirInfo) Mode() fs.FileMode  { return fs.ModeDir | 0o755 }
func (d synthDirInfo) ModTime() time.Time { return time.Time{} }
func (d synthDirInfo) IsDir() bool        { return true }
func (d synthDirInfo) Sys() any           { return nil }

type synthDirEntry struct {
	info synthDirInfo
}

func (e synthDirEntry) Name() string               { return e.info.name }
func (e synthDirEntry) IsDir() bool                { return true }
func (e synthDirEntry) Type() fs.FileMode          { return fs.ModeDir }
func (e synthDirEntry) Info() (fs.FileInfo, error) { return e.info, nil }

func (m *mountFS) Open(name string) (fs.File, error) {
	if dm, subPath, sub, ok := m.match(name); ok {
		if sub == nil {
			return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
		}
		_ = dm
		return sub.Open(subPath)
	}
	return m.root.Open(name)
}

func (m *mountFS) Stat(name string) (fs.FileInfo, error) {
	if dm, subPath, sub, ok := m.match(name); ok {
		if sub == nil {
			return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
		}
		if subPath == "." {
			return synthDirInfo{name: dm.Name}, nil
		}
		return sub.Stat(subPath)
	}
	return m.root.Stat(name)
}

func (m *mountFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if dm, subPath, sub, ok := m.match(name); ok {
		if sub == nil {
			return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
		}
		_ = dm
		return sub.ReadDir(subPath)
	}
	entries, err := m.root.ReadDir(name)
	if err != nil {
		return nil, err
	}
	if name == "." {
		present := make(map[string]bool, len(entries))
		for _, e := range entries {
			present[strings.ToLower(e.Name())] = true
		}
		for _, dm := range m.mounts {
			if dm.Resolve() != nil && !present[strings.ToLower(dm.Name)] {
				entries = append(entries, synthDirEntry{info: synthDirInfo{name: dm.Name}})
			}
		}
	}
	return entries, nil
}

func (m *mountFS) ReadFile(name string) ([]byte, error) {
	if _, subPath, sub, ok := m.match(name); ok {
		if sub == nil {
			return nil, &fs.PathError{Op: "readfile", Path: name, Err: fs.ErrNotExist}
		}
		return sub.ReadFile(subPath)
	}
	return m.root.ReadFile(name)
}

func (m *mountFS) Writable() bool {
	if m.root.Writable() {
		return true
	}
	for _, dm := range m.mounts {
		if sub := dm.Resolve(); sub != nil && sub.Writable() {
			return true
		}
	}
	return false
}

func (m *mountFS) ReplaceFile(ctx context.Context, name string, data []byte) error {
	if _, subPath, sub, ok := m.match(name); ok {
		if sub == nil {
			return &fs.PathError{Op: "write", Path: name, Err: fs.ErrNotExist}
		}
		if subPath == "." {
			return &fs.PathError{Op: "write", Path: name, Err: fs.ErrInvalid}
		}
		return sub.ReplaceFile(ctx, subPath, data)
	}
	return m.root.ReplaceFile(ctx, name, data)
}

func (m *mountFS) RemoveFile(ctx context.Context, name string) error {
	if _, subPath, sub, ok := m.match(name); ok {
		if sub == nil {
			return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrNotExist}
		}
		if subPath == "." {
			return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrInvalid}
		}
		return sub.RemoveFile(ctx, subPath)
	}
	return m.root.RemoveFile(ctx, name)
}

func (m *mountFS) MkdirAll(ctx context.Context, name string) error {
	if _, subPath, sub, ok := m.match(name); ok {
		if sub == nil {
			return &fs.PathError{Op: "mkdir", Path: name, Err: fs.ErrNotExist}
		}
		if subPath == "." {
			return nil
		}
		return sub.MkdirAll(ctx, subPath)
	}
	return m.root.MkdirAll(ctx, name)
}

func (m *mountFS) RemoveDir(ctx context.Context, name string) error {
	if dm, subPath, sub, ok := m.match(name); ok {
		if subPath == "." {
			return &fs.PathError{Op: "rmdir", Path: name, Err: errors.New("protected mount " + path.Clean("/"+dm.Name))}
		}
		if sub == nil {
			return &fs.PathError{Op: "rmdir", Path: name, Err: fs.ErrNotExist}
		}
		return sub.RemoveDir(ctx, subPath)
	}
	return m.root.RemoveDir(ctx, name)
}

func (m *mountFS) Rename(ctx context.Context, oldName, newName string) error {
	oldDM, oldSub, oldFS, oldOK := m.match(oldName)
	newDM, newSub, newFS, newOK := m.match(newName)
	if oldOK && oldSub == "." {
		return &fs.PathError{Op: "rename", Path: oldName, Err: errors.New("protected mount " + path.Clean("/"+oldDM.Name))}
	}
	if newOK && newSub == "." {
		return &fs.PathError{Op: "rename", Path: newName, Err: errors.New("protected mount " + path.Clean("/"+newDM.Name))}
	}
	if oldOK != newOK || (oldOK && !strings.EqualFold(oldDM.Name, newDM.Name)) {
		return errors.New("cross-mount rename unsupported (use cp then rm)")
	}
	if oldOK {
		if oldFS == nil || newFS == nil {
			return &fs.PathError{Op: "rename", Path: oldName, Err: fs.ErrNotExist}
		}
		return oldFS.Rename(ctx, oldSub, newSub)
	}
	return m.root.Rename(ctx, oldName, newName)
}

func (m *mountFS) Flush() error {
	var firstErr error
	if err := m.root.Flush(); err != nil {
		firstErr = err
	}
	for _, dm := range m.mounts {
		if sub := dm.Resolve(); sub != nil {
			if err := sub.Flush(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (m *mountFS) StatFS(ctx context.Context) ([]StatFSInfo, error) {
	out, err := m.root.StatFS(ctx)
	if err != nil {
		return nil, err
	}
	for _, dm := range m.mounts {
		sub := dm.Resolve()
		if sub == nil {
			continue
		}
		subStats, sErr := sub.StatFS(ctx)
		if sErr == nil {
			out = append(out, subStats...)
		}
	}
	return out, nil
}
