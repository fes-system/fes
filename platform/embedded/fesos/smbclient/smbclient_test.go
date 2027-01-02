// SPDX-License-Identifier: GPL-3.0-or-later

package smbclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/shell"
	"github.com/hirochachacha/go-smb2"
)

func TestParseShareURLAndConfig(t *testing.T) {
	cases := []struct {
		raw       string
		host      string
		port      uint16
		share     string
		canonical string
		wantErr   bool
	}{
		{raw: "//nas/roms", host: "nas", port: 445, share: "roms", canonical: "//nas/roms"},
		{raw: "smb://192.168.10.50:1445/Games/", host: "192.168.10.50", port: 1445, share: "Games", canonical: "//192.168.10.50:1445/Games"},
		{raw: `\\server\share`, host: "server", port: 445, share: "share", canonical: "//server/share"},
		{raw: "nas/roms", wantErr: true},
		{raw: "//nas/roms/sub", wantErr: true},
		{raw: "//nas:0/roms", wantErr: true},
		{raw: "//nas/..", wantErr: true},
		{raw: "//nas/\x00bad", wantErr: true},
	}
	for _, tc := range cases {
		h, p, sh, canon, err := ParseShareURL(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseShareURL(%q) succeeded, want error", tc.raw)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseShareURL(%q) unexpected error: %v", tc.raw, err)
			continue
		}
		if h != tc.host || p != tc.port || sh != tc.share || canon != tc.canonical {
			t.Errorf("ParseShareURL(%q) = (%q,%d,%q,%q), want (%q,%d,%q,%q)",
				tc.raw, h, p, sh, canon, tc.host, tc.port, tc.share, tc.canonical)
		}
	}

	rawJSON, err := EncodeConfig(ShareConfig{
		Share:     "smb://nas.local/roms",
		Username:  "player",
		Password:  "secret",
		Domain:    "WORKGROUP",
		ReadOnly:  true,
		AutoMount: true,
	})
	if err != nil {
		t.Fatalf("EncodeConfig: %v", err)
	}
	mem := fstest.MapFS{ConfigPath: &fstest.MapFile{Data: rawJSON}}
	loaded, ok, err := LoadConfig(mem)
	if err != nil || !ok {
		t.Fatalf("LoadConfig: ok=%t err=%v", ok, err)
	}
	if loaded.Share != "//nas.local/roms" || loaded.Username != "player" || loaded.Password != "secret" || !loaded.ReadOnly || !loaded.AutoMount {
		t.Fatalf("unexpected loaded config: %+v", loaded)
	}
	if _, ok, err := LoadConfig(fstest.MapFS{}); err != nil || ok {
		t.Fatalf("missing config should return (false, nil), got (%t, %v)", ok, err)
	}
}

func TestLoopbackSMB2MountReadAndStatFS(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hello from nas\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "games"), 0o755); err != nil {
		t.Fatal(err)
	}
	demoData := []byte("cassette-demo-payload-1234567890")
	if err := os.WriteFile(filepath.Join(dir, "games", "demo.p"), demoData, 0o644); err != nil {
		t.Fatal(err)
	}

	srv, err := startMiniSMBServer("roms", dir)
	if err != nil {
		t.Fatalf("startMiniSMBServer: %v", err)
	}
	defer srv.Close()

	var bulkCalls atomic.Int32
	mgr := NewManager(Config{
		DialTCP: func(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", addr.String())
		},
		BeginBulkTransfer: func() func() {
			bulkCalls.Add(1)
			return func() {}
		},
	})
	defer func() { _ = mgr.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	st, err := mgr.Mount(ctx, ShareConfig{
		Share:    "//" + srv.Addr() + "/roms",
		Username: "guest",
		ReadOnly: true,
	})
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	if !st.Mounted || st.ShareName != "roms" || !st.ReadOnly || st.HasPassword {
		t.Fatalf("unexpected status: %+v", st)
	}

	fsys := mgr.MountedFS()
	if fsys == nil {
		t.Fatal("MountedFS returned nil")
	}
	if fsys.Writable() {
		t.Fatal("expected read-only mounted FS")
	}
	if err := fsys.ReplaceFile(ctx, "blocked.txt", []byte("nope")); !errors.Is(err, shell.ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on ReplaceFile, got %v", err)
	}

	entries, err := fsys.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir root: %v", err)
	}
	if len(entries) != 2 || entries[0].Name() != "games" || !entries[0].IsDir() || entries[1].Name() != "hello.txt" {
		t.Fatalf("unexpected root entries: %+v", entries)
	}

	gotHello, err := fsys.ReadFile("hello.txt")
	if err != nil || string(gotHello) != "hello from nas\n" {
		t.Fatalf("ReadFile hello.txt: data=%q err=%v", gotHello, err)
	}

	f, err := fsys.Open("games/demo.p")
	if err != nil {
		t.Fatalf("Open games/demo.p: %v", err)
	}
	gotDemo, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil || !bytes.Equal(gotDemo, demoData) {
		t.Fatalf("Open/Read demo.p: data=%q err=%v", gotDemo, err)
	}

	df, err := fsys.StatFS(ctx)
	if err != nil || len(df) != 1 || df[0].Mount != "/smb0" || df[0].FSType != "smb" || df[0].TotalBytes == 0 {
		t.Fatalf("StatFS: %+v err=%v", df, err)
	}

	if err := mgr.Unmount(); err != nil {
		t.Fatalf("Unmount: %v", err)
	}
	if mgr.MountedFS() != nil || mgr.Status().Mounted {
		t.Fatal("expected unmounted state after Unmount")
	}
	if bulkCalls.Load() < 2 {
		t.Fatalf("expected BeginBulkTransfer called on Mount and ReadFile, got %d", bulkCalls.Load())
	}
}

type fakeShareSession struct {
	failOnce  atomic.Bool
	failErr   atomic.Value
	files     map[string][]byte
	closed    atomic.Bool
	removeErr error
	parent    *fakeShareSession
	ctx       context.Context
	sawDL     atomic.Bool
	removed   []string
	deadlines atomic.Int32
}

func (f *fakeShareSession) root() *fakeShareSession {
	if f.parent != nil {
		return f.parent
	}
	return f
}

func (f *fakeShareSession) recordCtx() {
	if f.ctx != nil {
		if _, ok := f.ctx.Deadline(); ok {
			f.root().sawDL.Store(true)
			f.root().deadlines.Add(1)
		}
	}
}

func (f *fakeShareSession) Stat(name string) (fs.FileInfo, error) {
	f.recordCtx()
	if f.root().failOnce.Swap(false) {
		if v := f.root().failErr.Load(); v != nil {
			if err, ok := v.(error); ok && err != nil {
				return nil, err
			}
		}
		return nil, net.ErrClosed
	}
	if name == "" {
		return fakeFileInfo{name: "", dir: true}, nil
	}
	if b, ok := f.files[name]; ok {
		return fakeFileInfo{name: filepath.Base(name), size: int64(len(b))}, nil
	}
	return nil, fs.ErrNotExist
}
func (f *fakeShareSession) ReadDir(string) ([]fs.FileInfo, error) {
	f.recordCtx()
	return nil, nil
}
func (f *fakeShareSession) OpenFile(name string, _ int, _ os.FileMode) (ShareFile, error) {
	f.recordCtx()
	b, ok := f.files[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return &fakeShareFile{info: fakeFileInfo{name: filepath.Base(name), size: int64(len(b))}, r: bytes.NewReader(b), ctx: f.ctx}, nil
}
func (f *fakeShareSession) ReadFile(name string) ([]byte, error) {
	f.recordCtx()
	b, ok := f.files[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return append([]byte(nil), b...), nil
}
func (f *fakeShareSession) WriteFile(name string, data []byte, _ os.FileMode) error {
	f.recordCtx()
	f.files[name] = append([]byte(nil), data...)
	return nil
}
func (f *fakeShareSession) Remove(name string) error {
	f.recordCtx()
	r := f.root()
	if r.removeErr != nil {
		return r.removeErr
	}
	r.removed = append(r.removed, name)
	delete(r.files, name)
	return nil
}
func (f *fakeShareSession) MkdirAll(string, os.FileMode) error {
	f.recordCtx()
	return nil
}
func (f *fakeShareSession) Rename(o, n string) error {
	f.recordCtx()
	f.files[n] = f.files[o]
	delete(f.files, o)
	return nil
}
func (f *fakeShareSession) StatFS() (ShareFSStats, error) {
	f.recordCtx()
	if f.ctx != nil && f.ctx.Err() != nil {
		return ShareFSStats{}, f.ctx.Err()
	}
	if f.root().failOnce.Swap(false) {
		return ShareFSStats{}, net.ErrClosed
	}
	return ShareFSStats{TotalBytes: 1000, FreeBytes: 500}, nil
}
func (f *fakeShareSession) WithContext(ctx context.Context) ShareSession {
	return &fakeShareSession{
		files:  f.files,
		parent: f.root(),
		ctx:    ctx,
	}
}
func (f *fakeShareSession) Close() error { f.closed.Store(true); return nil }

type fakeFileInfo struct {
	name string
	size int64
	dir  bool
}

func (i fakeFileInfo) Name() string       { return i.name }
func (i fakeFileInfo) Size() int64        { return i.size }
func (i fakeFileInfo) Mode() fs.FileMode  { if i.dir { return fs.ModeDir | 0o755 }; return 0o644 }
func (i fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (i fakeFileInfo) IsDir() bool        { return i.dir }
func (i fakeFileInfo) Sys() any           { return nil }

type fakeShareFile struct {
	info fs.FileInfo
	r    *bytes.Reader
	ctx  context.Context
}

func (f *fakeShareFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *fakeShareFile) Read(p []byte) (int, error) {
	if f.ctx != nil && f.ctx.Err() != nil {
		return 0, f.ctx.Err()
	}
	return f.r.Read(p)
}
func (f *fakeShareFile) Write([]byte) (int, error)  { return 0, errors.New("ro") }
func (f *fakeShareFile) Close() error               { return nil }

func TestManagerReconnectsAfterTransportDrop(t *testing.T) {
	first := &fakeShareSession{files: map[string][]byte{"a.txt": []byte("ok")}}
	second := &fakeShareSession{files: map[string][]byte{"a.txt": []byte("ok-after-reconnect")}}
	var opens atomic.Int32
	mgr := NewManager(Config{
		OpenShare: func(context.Context, ShareConfig, string, uint16, string) (ShareSession, error) {
			if opens.Add(1) == 1 {
				return first, nil
			}
			return second, nil
		},
	})
	defer func() { _ = mgr.Close() }()

	if _, err := mgr.Mount(context.Background(), ShareConfig{Share: "//nas/roms"}); err != nil {
		t.Fatalf("Mount: %v", err)
	}
	first.failOnce.Store(true)
	got, err := mgr.MountedFS().ReadFile("a.txt")
	if err != nil || string(got) != "ok-after-reconnect" {
		t.Fatalf("expected reconnect read, got %q err=%v", got, err)
	}
	if !first.closed.Load() || opens.Load() != 2 {
		t.Fatalf("expected stale session closed and reopened (closed=%t opens=%d)", first.closed.Load(), opens.Load())
	}
	if _, err := mgr.MountedFS().Stat("../escape"); err == nil {
		t.Fatal("expected path traversal rejection")
	}
}

func TestRemoveDirNonRecursiveAndOpTimeouts(t *testing.T) {
	nonEmptyErr := errors.New("directory not empty")
	sess := &fakeShareSession{
		files:     map[string][]byte{"a.txt": []byte("hello")},
		removeErr: nonEmptyErr,
	}
	var opens atomic.Int32
	mgr := NewManager(Config{
		OpTimeout: 100 * time.Millisecond,
		OpenShare: func(context.Context, ShareConfig, string, uint16, string) (ShareSession, error) {
			opens.Add(1)
			return sess, nil
		},
	})
	defer func() { _ = mgr.Close() }()
	if _, err := mgr.Mount(context.Background(), ShareConfig{Share: "//nas/roms"}); err != nil {
		t.Fatalf("Mount: %v", err)
	}
	fsys := mgr.MountedFS()

	if err := fsys.RemoveDir(context.Background(), "nonempty"); !errors.Is(err, nonEmptyErr) {
		t.Fatalf("expected non-recursive Remove error, got %v", err)
	}
	if !sess.sawDL.Load() {
		t.Fatal("expected OpTimeout deadline attached to SMB operations")
	}

	// Open handle uses per-operation timeout (not lifetime timeout), so idle gaps > OpTimeout succeed.
	f, err := fsys.Open("a.txt")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	buf1 := make([]byte, 2)
	if n, err := f.Read(buf1); err != nil || n != 2 || string(buf1) != "he" {
		t.Fatalf("first Read: n=%d buf=%q err=%v", n, buf1, err)
	}
	time.Sleep(130 * time.Millisecond)
	rest, err := io.ReadAll(f)
	if err != nil || string(rest) != "llo" {
		t.Fatalf("second Read after idle gap > OpTimeout: rest=%q err=%v", rest, err)
	}
	_ = f.Close()

	// Caller cancellation must not trigger reconnect.
	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	sess.failOnce.Store(true)
	if _, err := fsys.StatFS(cCtx); err == nil {
		t.Fatal("expected error with canceled caller ctx")
	}
	if opens.Load() != 1 {
		t.Fatalf("expected no reconnect on canceled caller ctx, got opens=%d", opens.Load())
	}

	// Per-op SMB2 ContextError timeout must trigger reconnect when caller ctx is live.
	sess.failErr.Store(error(&smb2.ContextError{Err: context.DeadlineExceeded}))
	sess.failOnce.Store(true)
	if _, err := fsys.Stat("a.txt"); err != nil {
		t.Fatalf("expected reconnect after smb2.ContextError deadline exceeded, got %v", err)
	}
	if opens.Load() != 2 {
		t.Fatalf("expected reconnect on smb2.ContextError deadline exceeded, got opens=%d", opens.Load())
	}
}

type fakeReaderAtShareFile struct {
	fakeShareFile
	readAtCalls atomic.Int32
}

func (f *fakeReaderAtShareFile) ReadAt(p []byte, off int64) (int, error) {
	f.readAtCalls.Add(1)
	if f.ctx != nil && f.ctx.Err() != nil {
		return 0, f.ctx.Err()
	}
	return f.r.ReadAt(p, off)
}

type fakeReadSeekerShareFile struct {
	fakeShareFile
	seekCalls atomic.Int32
}

func (f *fakeReadSeekerShareFile) Seek(offset int64, whence int) (int64, error) {
	f.seekCalls.Add(1)
	return f.r.Seek(offset, whence)
}

func TestSMBTimedFileReadAt(t *testing.T) {
	payload := []byte("0123456789abcdef")

	for _, tc := range []struct {
		name string
		make func(context.CancelFunc) (*smbTimedFile, func() int32)
	}{
		{
			name: "readerat",
			make: func(cancel context.CancelFunc) (*smbTimedFile, func() int32) {
				inner := &fakeReaderAtShareFile{
					fakeShareFile: fakeShareFile{
						info: fakeFileInfo{name: "disk.img", size: int64(len(payload))},
						r:    bytes.NewReader(payload),
					},
				}
				return &smbTimedFile{inner: inner, cancel: cancel, timeout: time.Second}, inner.readAtCalls.Load
			},
		},
		{
			name: "readseeker",
			make: func(cancel context.CancelFunc) (*smbTimedFile, func() int32) {
				inner := &fakeReadSeekerShareFile{
					fakeShareFile: fakeShareFile{
						info: fakeFileInfo{name: "disk.img", size: int64(len(payload))},
						r:    bytes.NewReader(payload),
					},
				}
				return &smbTimedFile{inner: inner, cancel: cancel, timeout: time.Second}, inner.seekCalls.Load
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, cancel := context.WithCancel(context.Background())
			tf, calls := tc.make(cancel)
			defer func() { _ = tf.Close() }()

			if n, err := tf.ReadAt(nil, 4); err != nil || n != 0 {
				t.Fatalf("zero-length ReadAt = (%d, %v), want (0, nil)", n, err)
			}
			if _, err := tf.ReadAt(make([]byte, 2), -1); !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("negative offset ReadAt err = %v, want fs.ErrInvalid", err)
			}
			buf := make([]byte, 4)
			if n, err := tf.ReadAt(buf, 10); err != nil || n != 4 || string(buf) != "abcd" {
				t.Fatalf("ReadAt(10) = (%d, %q, %v), want (4, abcd, nil)", n, buf, err)
			}
			tail := make([]byte, 5)
			if n, err := tf.ReadAt(tail, 13); !errors.Is(err, io.EOF) || n != 3 || string(tail[:n]) != "def" {
				t.Fatalf("tail ReadAt(13) = (%d, %q, %v), want (3, def, EOF)", n, tail[:n], err)
			}
			if n, err := tf.ReadAt(buf, 0); err != nil || n != 4 || string(buf) != "0123" {
				t.Fatalf("backward ReadAt(0) = (%d, %q, %v), want (4, 0123, nil)", n, buf, err)
			}
			if calls() != 3 {
				t.Fatalf("expected 3 underlying random-access calls, got %d", calls())
			}
		})
	}

	_, cancel := context.WithCancel(context.Background())
	streamOnly := &smbTimedFile{
		inner: &fakeShareFile{
			info: fakeFileInfo{name: "stream.bin", size: int64(len(payload))},
			r:    bytes.NewReader(payload),
		},
		cancel:  cancel,
		timeout: time.Second,
	}
	defer func() { _ = streamOnly.Close() }()
	if _, err := streamOnly.ReadAt(make([]byte, 4), 0); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("stream-only ReadAt err = %v, want fs.ErrInvalid", err)
	}
}
