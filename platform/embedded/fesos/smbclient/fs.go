// SPDX-License-Identifier: GPL-3.0-or-later

package smbclient

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/shell"
	"github.com/hirochachacha/go-smb2"
)

type smbFS struct {
	mgr       *Manager
	shareName string
	readOnly  bool
}

func normalizeSMBPath(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == "/" {
		return "", nil
	}
	name = strings.ReplaceAll(name, `\`, "/")
	name = strings.TrimPrefix(name, "/")
	cleaned := path.Clean(name)
	if cleaned == "." {
		return "", nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return "", &fs.PathError{Op: "path", Path: name, Err: fs.ErrInvalid}
	}
	return strings.ReplaceAll(cleaned, "/", `\`), nil
}

func isTransportErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	var smbCtxErr *smb2.ContextError
	if errors.As(err, &smbCtxErr) && errors.Is(smbCtxErr.Err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || (smbCtxErr != nil && errors.Is(smbCtxErr.Err, context.DeadlineExceeded)) {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "use of closed network connection") ||
		strings.Contains(msg, "connection error")
}

func (s *smbFS) opTimeout() time.Duration {
	if s.mgr != nil && s.mgr.cfg.OpTimeout > 0 {
		return s.mgr.cfg.OpTimeout
	}
	return defaultOpTimeout
}

func (s *smbFS) withSession(ctx context.Context, fn func(ShareSession) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sess, err := s.mgr.currentSession()
	if err != nil {
		return err
	}
	opCtx, cancel := context.WithTimeout(ctx, s.opTimeout())
	err = fn(sess.WithContext(opCtx))
	cancel()
	if ctx.Err() != nil || !isTransportErr(err) {
		return err
	}
	fresh, recErr := s.mgr.reconnect(ctx, sess)
	if recErr != nil {
		return err
	}
	opCtx2, cancel2 := context.WithTimeout(ctx, s.opTimeout())
	defer cancel2()
	return fn(fresh.WithContext(opCtx2))
}

func (s *smbFS) Writable() bool {
	return !s.readOnly
}

func (s *smbFS) Open(name string) (fs.File, error) {
	p, err := normalizeSMBPath(name)
	if err != nil {
		return nil, err
	}
	sess, err := s.mgr.currentSession()
	if err != nil {
		return nil, err
	}
	openOnce := func(target ShareSession) (fs.File, error) {
		opCtx, cancel := context.WithCancel(context.Background())
		bounded := target.WithContext(opCtx)
		timeout := s.opTimeout()
		tf := &smbTimedFile{cancel: cancel, timeout: timeout}
		var info fs.FileInfo
		if sErr := tf.runOp(func() error {
			var err error
			info, err = bounded.Stat(p)
			return err
		}); sErr != nil {
			cancel()
			return nil, sErr
		}
		if info.IsDir() {
			var entries []fs.DirEntry
			if rErr := tf.runOp(func() error {
				var err error
				entries, err = s.readDirOn(bounded, p)
				return err
			}); rErr != nil {
				cancel()
				return nil, rErr
			}
			cancel()
			return &smbDirHandle{info: info, entries: entries}, nil
		}
		var f ShareFile
		if oErr := tf.runOp(func() error {
			var err error
			f, err = bounded.OpenFile(p, os.O_RDONLY, 0)
			return err
		}); oErr != nil {
			cancel()
			return nil, oErr
		}
		tf.inner = f
		return tf, nil
	}
	out, err := openOnce(sess)
	if !isTransportErr(err) {
		return out, err
	}
	fresh, recErr := s.mgr.reconnect(context.Background(), sess)
	if recErr != nil {
		return nil, err
	}
	return openOnce(fresh)
}

type smbTimedFile struct {
	inner   fs.File
	ioMu    sync.Mutex
	cancel  context.CancelFunc
	timeout time.Duration
	once    sync.Once
}

var _ io.ReaderAt = (*smbTimedFile)(nil)

func (f *smbTimedFile) runOp(fn func() error) error {
	var opMu sync.Mutex
	finished := false
	t := time.AfterFunc(f.timeout, func() {
		opMu.Lock()
		if !finished {
			f.cancel()
		}
		opMu.Unlock()
	})
	err := fn()
	opMu.Lock()
	finished = true
	t.Stop()
	opMu.Unlock()
	return err
}

func (f *smbTimedFile) Stat() (fs.FileInfo, error) {
	var info fs.FileInfo
	err := f.runOp(func() error {
		var sErr error
		info, sErr = f.inner.Stat()
		return sErr
	})
	return info, err
}

func (f *smbTimedFile) Read(p []byte) (int, error) {
	var n int
	err := f.runOp(func() error {
		var rErr error
		n, rErr = f.inner.Read(p)
		return rErr
	})
	return n, err
}

func (f *smbTimedFile) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, &fs.PathError{Op: "readat", Err: fs.ErrInvalid}
	}
	if len(p) == 0 {
		return 0, nil
	}
	var n int
	if ra, ok := f.inner.(io.ReaderAt); ok {
		err := f.runOp(func() error {
			var rErr error
			n, rErr = ra.ReadAt(p, off)
			return rErr
		})
		return n, err
	}
	rs, ok := f.inner.(io.ReadSeeker)
	if !ok {
		return 0, &fs.PathError{Op: "readat", Err: fs.ErrInvalid}
	}
	f.ioMu.Lock()
	defer f.ioMu.Unlock()
	err := f.runOp(func() error {
		if _, sErr := rs.Seek(off, io.SeekStart); sErr != nil {
			return sErr
		}
		for n < len(p) {
			readN, rErr := rs.Read(p[n:])
			n += readN
			if rErr != nil {
				return rErr
			}
			if readN == 0 {
				return io.ErrNoProgress
			}
		}
		return nil
	})
	return n, err
}

func (f *smbTimedFile) Close() error {
	err := f.runOp(func() error {
		return f.inner.Close()
	})
	f.once.Do(f.cancel)
	return err
}

func (s *smbFS) Stat(name string) (fs.FileInfo, error) {
	p, err := normalizeSMBPath(name)
	if err != nil {
		return nil, err
	}
	var info fs.FileInfo
	err = s.withSession(context.Background(), func(sess ShareSession) error {
		var sErr error
		info, sErr = sess.Stat(p)
		return sErr
	})
	return info, err
}

func (s *smbFS) readDirOn(sess ShareSession, p string) ([]fs.DirEntry, error) {
	infos, err := sess.ReadDir(p)
	if err != nil {
		return nil, err
	}
	out := make([]fs.DirEntry, 0, len(infos))
	for _, info := range infos {
		name := info.Name()
		if name == "." || name == ".." || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		out = append(out, smbDirEntry{info: info})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name() < out[j].Name()
	})
	return out, nil
}

func (s *smbFS) ReadDir(name string) ([]fs.DirEntry, error) {
	return s.ReadDirContext(context.Background(), name)
}

func (s *smbFS) ReadDirContext(ctx context.Context, name string) ([]fs.DirEntry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	p, err := normalizeSMBPath(name)
	if err != nil {
		return nil, err
	}
	var out []fs.DirEntry
	err = s.withSession(ctx, func(sess ShareSession) error {
		var rErr error
		out, rErr = s.readDirOn(sess, p)
		return rErr
	})
	return out, err
}

func (s *smbFS) ReadFile(name string) ([]byte, error) {
	p, err := normalizeSMBPath(name)
	if err != nil {
		return nil, err
	}
	release := s.mgr.beginBulk()
	defer release()

	maxBytes := s.mgr.cfg.MaxReadBytes
	var data []byte
	err = s.withSession(context.Background(), func(sess ShareSession) error {
		info, sErr := sess.Stat(p)
		if sErr != nil {
			return sErr
		}
		if info.IsDir() {
			return &fs.PathError{Op: "readfile", Path: name, Err: errors.New("is a directory")}
		}
		if maxBytes > 0 && info.Size() > maxBytes {
			return shell.ErrTooLarge
		}
		f, oErr := sess.OpenFile(p, os.O_RDONLY, 0)
		if oErr != nil {
			return oErr
		}
		defer func() { _ = f.Close() }()
		if maxBytes > 0 {
			buf, rErr := io.ReadAll(io.LimitReader(f, maxBytes+1))
			if rErr != nil {
				return rErr
			}
			if int64(len(buf)) > maxBytes {
				return shell.ErrTooLarge
			}
			data = buf
			return nil
		}
		buf, rErr := io.ReadAll(f)
		if rErr != nil {
			return rErr
		}
		data = buf
		return nil
	})
	return data, err
}

func (s *smbFS) ReplaceFile(ctx context.Context, name string, data []byte) error {
	if s.readOnly {
		return shell.ErrReadOnly
	}
	if s.mgr.cfg.MaxWriteBytes > 0 && int64(len(data)) > s.mgr.cfg.MaxWriteBytes {
		return shell.ErrTooLarge
	}
	p, err := normalizeSMBPath(name)
	if err != nil {
		return err
	}
	if p == "" {
		return &fs.PathError{Op: "write", Path: name, Err: fs.ErrInvalid}
	}
	release := s.mgr.beginBulk()
	defer release()

	return s.withSession(ctx, func(sess ShareSession) error {
		return sess.WriteFile(p, data, 0o644)
	})
}

func (s *smbFS) RemoveFile(ctx context.Context, name string) error {
	if s.readOnly {
		return shell.ErrReadOnly
	}
	p, err := normalizeSMBPath(name)
	if err != nil {
		return err
	}
	if p == "" {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrInvalid}
	}
	return s.withSession(ctx, func(sess ShareSession) error {
		return sess.Remove(p)
	})
}

func (s *smbFS) MkdirAll(ctx context.Context, name string) error {
	if s.readOnly {
		return shell.ErrReadOnly
	}
	p, err := normalizeSMBPath(name)
	if err != nil {
		return err
	}
	if p == "" {
		return nil
	}
	return s.withSession(ctx, func(sess ShareSession) error {
		return sess.MkdirAll(p, 0o755)
	})
}

func (s *smbFS) RemoveDir(ctx context.Context, name string) error {
	if s.readOnly {
		return shell.ErrReadOnly
	}
	p, err := normalizeSMBPath(name)
	if err != nil {
		return err
	}
	if p == "" {
		return &fs.PathError{Op: "rmdir", Path: name, Err: fs.ErrPermission}
	}
	return s.withSession(ctx, func(sess ShareSession) error {
		return sess.Remove(p)
	})
}

func (s *smbFS) Rename(ctx context.Context, oldName, newName string) error {
	if s.readOnly {
		return shell.ErrReadOnly
	}
	op, err := normalizeSMBPath(oldName)
	if err != nil {
		return err
	}
	np, err := normalizeSMBPath(newName)
	if err != nil {
		return err
	}
	if op == "" || np == "" {
		return &fs.PathError{Op: "rename", Path: oldName, Err: fs.ErrInvalid}
	}
	return s.withSession(ctx, func(sess ShareSession) error {
		return sess.Rename(op, np)
	})
}

func (s *smbFS) Flush() error {
	return nil
}

func (s *smbFS) StatFS(ctx context.Context) ([]shell.StatFSInfo, error) {
	var stats ShareFSStats
	err := s.withSession(ctx, func(sess ShareSession) error {
		var sErr error
		stats, sErr = sess.StatFS()
		return sErr
	})
	if err != nil {
		return nil, err
	}
	used := uint64(0)
	if stats.TotalBytes >= stats.FreeBytes {
		used = stats.TotalBytes - stats.FreeBytes
	}
	return []shell.StatFSInfo{{
		Mount:      "/smb0",
		FSType:     "smb",
		Label:      s.shareName,
		TotalBytes: stats.TotalBytes,
		UsedBytes:  used,
		FreeBytes:  stats.FreeBytes,
		Writable:   !s.readOnly,
	}}, nil
}

type smbDirEntry struct {
	info fs.FileInfo
}

func (e smbDirEntry) Name() string               { return e.info.Name() }
func (e smbDirEntry) IsDir() bool                { return e.info.IsDir() }
func (e smbDirEntry) Type() fs.FileMode          { return e.info.Mode().Type() }
func (e smbDirEntry) Info() (fs.FileInfo, error) { return e.info, nil }

type smbDirHandle struct {
	info    fs.FileInfo
	entries []fs.DirEntry
	off     int
}

func (d *smbDirHandle) Stat() (fs.FileInfo, error) { return d.info, nil }
func (d *smbDirHandle) Read([]byte) (int, error)   { return 0, errors.New("is a directory") }
func (d *smbDirHandle) Close() error               { return nil }
func (d *smbDirHandle) ReadDir(n int) ([]fs.DirEntry, error) {
	if d.off >= len(d.entries) {
		if n <= 0 {
			return nil, nil
		}
		return nil, io.EOF
	}
	if n <= 0 || d.off+n > len(d.entries) {
		out := d.entries[d.off:]
		d.off = len(d.entries)
		return out, nil
	}
	out := d.entries[d.off : d.off+n]
	d.off += n
	return out, nil
}

var _ shell.FS = (*smbFS)(nil)
