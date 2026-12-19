// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/fat"
	"github.com/fes-system/fes/platform/embedded/tamago/serial"
)

type memNode struct {
	isDir   bool
	data    []byte
	modTime time.Time
}

type memFS struct {
	mu       sync.Mutex
	writable bool
	nodes    map[string]*memNode
}

func newMemFS(writable bool) *memFS {
	return &memFS{
		writable: writable,
		nodes: map[string]*memNode{
			".": {isDir: true, modTime: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)},
		},
	}
}

func (m *memFS) Writable() bool { return m.writable }

func (m *memFS) Open(name string) (fs.File, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	n, ok := m.nodes[name]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return &memFile{name: name, isDir: n.isDir, modTime: n.modTime, data: append([]byte(nil), n.data...)}, nil
}

func (m *memFS) Stat(name string) (fs.FileInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrInvalid}
	}
	n, ok := m.nodes[name]
	if !ok {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
	}
	return memInfo{name: path.Base(name), isDir: n.isDir, size: int64(len(n.data)), modTime: n.modTime}, nil
}

func (m *memFS) ReadDir(name string) ([]fs.DirEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	n, ok := m.nodes[name]
	if !ok {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	if !n.isDir {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	var out []fs.DirEntry
	for k, v := range m.nodes {
		if k == "." || k == name {
			continue
		}
		parent := path.Dir(k)
		if name == "." && !strings.Contains(k, "/") {
			out = append(out, fs.FileInfoToDirEntry(memInfo{name: k, isDir: v.isDir, size: int64(len(v.data)), modTime: v.modTime}))
		} else if name != "." && parent == name {
			out = append(out, fs.FileInfoToDirEntry(memInfo{name: path.Base(k), isDir: v.isDir, size: int64(len(v.data)), modTime: v.modTime}))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out, nil
}

func (m *memFS) ReadFile(name string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.nodes[name]
	if !ok {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: fs.ErrNotExist}
	}
	if n.isDir {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: fs.ErrInvalid}
	}
	return append([]byte(nil), n.data...), nil
}

func (m *memFS) ReplaceFile(_ context.Context, name string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.writable {
		return ErrReadOnly
	}
	if parent := path.Dir(name); parent != "." {
		pn, ok := m.nodes[parent]
		if !ok || !pn.isDir {
			return &fs.PathError{Op: "write", Path: name, Err: fs.ErrNotExist}
		}
	}
	m.nodes[name] = &memNode{data: append([]byte(nil), data...), modTime: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)}
	return nil
}

func (m *memFS) RemoveFile(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.writable {
		return ErrReadOnly
	}
	n, ok := m.nodes[name]
	if !ok {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrNotExist}
	}
	if n.isDir {
		return errors.New("is a directory")
	}
	delete(m.nodes, name)
	return nil
}

func (m *memFS) MkdirAll(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.writable {
		return ErrReadOnly
	}
	parts := strings.Split(name, "/")
	cur := ""
	for _, p := range parts {
		if cur == "" {
			cur = p
		} else {
			cur += "/" + p
		}
		if existing, ok := m.nodes[cur]; ok {
			if !existing.isDir {
				return errors.New("not a directory")
			}
			continue
		}
		m.nodes[cur] = &memNode{isDir: true, modTime: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)}
	}
	return nil
}

func (m *memFS) RemoveDir(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.writable {
		return ErrReadOnly
	}
	n, ok := m.nodes[name]
	if !ok || !n.isDir {
		return fs.ErrNotExist
	}
	prefix := name + "/"
	for k := range m.nodes {
		if strings.HasPrefix(k, prefix) {
			return errors.New("directory not empty")
		}
	}
	delete(m.nodes, name)
	return nil
}

func (m *memFS) Rename(_ context.Context, oldName, newName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.writable {
		return ErrReadOnly
	}
	n, ok := m.nodes[oldName]
	if !ok {
		return fs.ErrNotExist
	}
	delete(m.nodes, oldName)
	m.nodes[newName] = n
	return nil
}

func (m *memFS) Flush() error { return nil }

func (m *memFS) StatFS(_ context.Context) ([]StatFSInfo, error) {
	return []StatFSInfo{
		{Mount: "/", FSType: "memfs", Label: "TEST", TotalBytes: 64 << 20, UsedBytes: 1 << 20, FreeBytes: 63 << 20, Writable: m.writable},
	}, nil
}

type memFile struct {
	name    string
	isDir   bool
	data    []byte
	modTime time.Time
	off     int
}

func (f *memFile) Stat() (fs.FileInfo, error) {
	return memInfo{name: path.Base(f.name), isDir: f.isDir, size: int64(len(f.data)), modTime: f.modTime}, nil
}

func (f *memFile) Read(p []byte) (int, error) {
	if f.off >= len(f.data) {
		return 0, io.EOF
	}
	n := copy(p, f.data[f.off:])
	f.off += n
	return n, nil
}

func (f *memFile) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(f.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (f *memFile) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = int64(f.off) + offset
	case io.SeekEnd:
		next = int64(len(f.data)) + offset
	default:
		return 0, errors.New("invalid whence")
	}
	if next < 0 {
		return 0, errors.New("negative offset")
	}
	f.off = int(next)
	return next, nil
}

func (f *memFile) Close() error { return nil }

type memInfo struct {
	name    string
	isDir   bool
	size    int64
	modTime time.Time
}

func (i memInfo) Name() string       { return i.name }
func (i memInfo) Size() int64        { return i.size }
func (i memInfo) Mode() fs.FileMode  { if i.isDir { return fs.ModeDir | 0o755 }; return 0o644 }
func (i memInfo) ModTime() time.Time { return i.modTime }
func (i memInfo) IsDir() bool        { return i.isDir }
func (i memInfo) Sys() any           { return nil }

func execCmd(s *Session, cmd string, stdin string) (int, string, string) {
	var out, errBuf bytes.Buffer
	code := s.Exec(context.Background(), cmd, strings.NewReader(stdin), &out, &errBuf)
	return code, out.String(), errBuf.String()
}

func TestParseCommand(t *testing.T) {
	args, err := parseCommand(`ls -l "/FES/my game.p" 'a b' c\ d "x\"y\\z"`)
	if err != nil {
		t.Fatalf("parseCommand: %v", err)
	}
	want := []string{"ls", "-l", "/FES/my game.p", "a b", "c d", `x"y\z`}
	if len(args) != len(want) {
		t.Fatalf("got %q want %q", args, want)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("arg[%d] = %q, want %q", i, args[i], want[i])
		}
	}
	if _, err := parseCommand(`echo "unterminated`); err == nil {
		t.Fatal("expected error for unterminated quote")
	}
}

func TestResolvePath(t *testing.T) {
	cases := []struct {
		cwd, target string
		disp, rel   string
	}{
		{"/", "", "/", "."},
		{"/", "FES", "/FES", "FES"},
		{"/FES", "../games/zx81", "/games/zx81", "games/zx81"},
		{"/FES", "/a//b/../c", "/a/c", "a/c"},
		{"/FES", "../../../../", "/", "."},
		{"/", `FES\BOOT.JSON`, "/FES/BOOT.JSON", "FES/BOOT.JSON"},
	}
	for _, tc := range cases {
		disp, rel, err := ResolvePath(tc.cwd, tc.target)
		if err != nil {
			t.Fatalf("ResolvePath(%q,%q): %v", tc.cwd, tc.target, err)
		}
		if disp != tc.disp || rel != tc.rel {
			t.Fatalf("ResolvePath(%q,%q) = (%q,%q), want (%q,%q)", tc.cwd, tc.target, disp, rel, tc.disp, tc.rel)
		}
	}
	if _, _, err := ResolvePath("/", "bad\x00name"); err == nil {
		t.Fatal("expected error for NUL byte in path")
	}
}

func TestShellFilesystemAndTools(t *testing.T) {
	m := newMemFS(true)
	_ = m.MkdirAll(context.Background(), "FES")
	_ = m.ReplaceFile(context.Background(), "FES/HELLO.TXT", []byte("line1\nline2\nline3\nline4\n"))
	_ = m.ReplaceFile(context.Background(), "FES/.HIDDEN", []byte("secret"))

	var logRing serial.LogRing
	logRing.Append([]byte("boot line 1\nboot line 2\nboot line 3\n"))

	rebooted := false
	poweredOff := false
	fixedTime := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	s := NewSession(Config{
		FS:       m,
		Hostname: "de25",
		Username: "fes",
		Tools: Tools{
			ConsoleLog: &logRing,
			Now:        func() time.Time { return fixedTime },
			NetworkInfo: func() (NetworkStatus, bool) {
				return NetworkStatus{Address: "192.168.1.50/24", Gateway: "192.168.1.1", MAC: "02:12:34:56:78:90", DHCP: true, DHCPServer: "192.168.1.1", LeaseRemain: 3600 * time.Second, RXPackets: 12, TXPackets: 8, RXBytes: 4096, TXBytes: 2048}, true
			},
			SystemInfo: func() []InfoRow {
				return []InfoRow{{Key: "Board", Value: "de25-nano"}, {Key: "Entropy", Value: "smccc-trng64"}}
			},
			ListPackages: func(context.Context) ([]PackageSummary, error) {
				return []PackageSummary{{CoreID: "fes.zx81", Version: "1.0.0", PackageID: "pkg-1", Selected: true}}, nil
			},
			Reboot:   func() error { rebooted = true; return nil },
			PowerOff: func() error { poweredOff = true; return nil },
		},
	})

	if code, out, _ := execCmd(s, "pwd", ""); code != 0 || strings.TrimSpace(out) != "/" {
		t.Fatalf("pwd: %d %q", code, out)
	}
	if code, _, errS := execCmd(s, "cd /FES", ""); code != 0 {
		t.Fatalf("cd: %d %q", code, errS)
	}
	if code, out, _ := execCmd(s, "ls", ""); code != 0 || strings.Contains(out, ".HIDDEN") || !strings.Contains(out, "HELLO.TXT") {
		t.Fatalf("ls: %d %q", code, out)
	}
	if code, out, _ := execCmd(s, "ls -la", ""); code != 0 || !strings.Contains(out, ".HIDDEN") || !strings.Contains(out, "-rw-r--r--") {
		t.Fatalf("ls -la: %d %q", code, out)
	}
	if code, out, _ := execCmd(s, "head -n 2 HELLO.TXT", ""); code != 0 || out != "line1\nline2\n" {
		t.Fatalf("head: %d %q", code, out)
	}
	if code, out, _ := execCmd(s, "tail -n 2 HELLO.TXT", ""); code != 0 || out != "line3\nline4\n" {
		t.Fatalf("tail: %d %q", code, out)
	}
	if code, out, _ := execCmd(s, "hexdump -n 5 -s 6 HELLO.TXT", ""); code != 0 || !strings.Contains(out, "|line2|") {
		t.Fatalf("hexdump: %d %q", code, out)
	}
	sum := sha256.Sum256([]byte("line1\nline2\nline3\nline4\n"))
	if code, out, _ := execCmd(s, "sha256 HELLO.TXT", ""); code != 0 || !strings.HasPrefix(out, hex.EncodeToString(sum[:])) {
		t.Fatalf("sha256: %d %q", code, out)
	}
	if code, out, _ := execCmd(s, "stat HELLO.TXT", ""); code != 0 || !strings.Contains(out, "Size: 24") {
		t.Fatalf("stat: %d %q", code, out)
	}
	if code, out, _ := execCmd(s, "df", ""); code != 0 || !strings.Contains(out, "memfs") || !strings.Contains(out, "63.0M") {
		t.Fatalf("df: %d %q", code, out)
	}

	// Writable ops
	if code, _, errS := execCmd(s, "mkdir -p /sub/dir", ""); code != 0 {
		t.Fatalf("mkdir: %d %q", code, errS)
	}
	if code, out, errS := execCmd(s, "write /sub/dir/note.txt", "hello world"); code != 0 || !strings.Contains(out, "11 bytes") {
		t.Fatalf("write: %d %q %q", code, out, errS)
	}
	if code, _, errS := execCmd(s, "cp /sub/dir/note.txt /sub/copy.txt", ""); code != 0 {
		t.Fatalf("cp: %d %q", code, errS)
	}
	if code, _, errS := execCmd(s, "mv /sub/copy.txt /sub/moved.txt", ""); code != 0 {
		t.Fatalf("mv: %d %q", code, errS)
	}
	if code, out, _ := execCmd(s, "cat /sub/moved.txt", ""); code != 0 || out != "hello world" {
		t.Fatalf("cat moved: %d %q", code, out)
	}
	if code, _, _ := execCmd(s, "rm /sub", ""); code == 0 {
		t.Fatal("expected rm without -r on dir to fail")
	}
	if code, _, errS := execCmd(s, "rm -r /sub", ""); code != 0 {
		t.Fatalf("rm -r: %d %q", code, errS)
	}
	if code, _, _ := execCmd(s, "rm -r /", ""); code == 0 {
		t.Fatal("expected rm -r / to fail")
	}

	// Tools
	if code, out, _ := execCmd(s, "dmesg -n 2", ""); code != 0 || out != "boot line 2\nboot line 3\n" {
		t.Fatalf("dmesg: %d %q", code, out)
	}
	if code, out, _ := execCmd(s, "status", ""); code != 0 || !strings.Contains(out, "smccc-trng64") {
		t.Fatalf("status: %d %q", code, out)
	}
	if code, out, _ := execCmd(s, "net", ""); code != 0 || !strings.Contains(out, "192.168.1.50/24") {
		t.Fatalf("net: %d %q", code, out)
	}
	if code, out, _ := execCmd(s, "date", ""); code != 0 || strings.TrimSpace(out) != "2026-12-18T20:00:00Z" {
		t.Fatalf("date: %d %q", code, out)
	}
	if code, out, _ := execCmd(s, "packages", ""); code != 0 || !strings.Contains(out, "* fes.zx81") {
		t.Fatalf("packages: %d %q", code, out)
	}
	if code, _, _ := execCmd(s, "reboot", ""); code != 0 || !rebooted {
		t.Fatalf("reboot failed: %d %t", code, rebooted)
	}
	if code, _, _ := execCmd(s, "poweroff", ""); code != 0 || !poweredOff {
		t.Fatalf("poweroff failed: %d %t", code, poweredOff)
	}
	if code, _, _ := execCmd(s, "nonexistent", ""); code != 127 {
		t.Fatalf("unknown cmd code = %d, want 127", code)
	}
}

func TestShellReadOnlyAndWriteLimit(t *testing.T) {
	ro := NewSession(Config{FS: newMemFS(false)})
	if code, _, errS := execCmd(ro, "mkdir /x", ""); code == 0 || !strings.Contains(errS, "read-only") {
		t.Fatalf("mkdir ro: %d %q", code, errS)
	}
	if code, _, errS := execCmd(ro, "write /x", "data"); code == 0 || !strings.Contains(errS, "read-only") {
		t.Fatalf("write ro: %d %q", code, errS)
	}
	if code, _, errS := execCmd(ro, "rm /x", ""); code == 0 || !strings.Contains(errS, "read-only") {
		t.Fatalf("rm ro: %d %q", code, errS)
	}

	limited := NewSession(Config{FS: newMemFS(true), MaxWriteBytes: 8})
	if code, _, errS := execCmd(limited, "write /big", "123456789"); code == 0 || !strings.Contains(errS, "maximum write size") {
		t.Fatalf("expected size limit error, got %d %q", code, errS)
	}

	// Protected mount root guard on rm -r
	prot := NewVolumeFS(newMemFS(true), VolumeFSOptions{ProtectedRoots: []string{"fesdata3"}})
	_ = prot.MkdirAll(context.Background(), "fesdata3/games")
	_ = prot.ReplaceFile(context.Background(), "fesdata3/games/keep.p", []byte("keep"))
	ps := NewSession(Config{FS: prot})
	if code, _, errS := execCmd(ps, "rm -r /fesdata3", ""); code == 0 || !strings.Contains(errS, "protected mount") {
		t.Fatalf("expected protected mount refusal, got %d %q", code, errS)
	}
	if _, err := prot.ReadFile("fesdata3/games/keep.p"); err != nil {
		t.Fatalf("protected mount child was deleted: %v", err)
	}
}

func TestSCPSinkAndSource(t *testing.T) {
	m := newMemFS(true)
	s := NewSession(Config{FS: m, MaxWriteBytes: 1024})

	// Upload a recursive directory containing a file via scp -t
	var sinkIn bytes.Buffer
	sinkIn.WriteString("D0755 0 updir\n")
	sinkIn.WriteString("T1700000000 0 1700000000 0\n")
	sinkIn.WriteString("C0644 11 hello.txt\n")
	sinkIn.WriteString("hello, scp!")
	sinkIn.WriteByte(0)
	sinkIn.WriteString("E\n")

	var sinkOut, sinkErr bytes.Buffer
	if code := s.Exec(context.Background(), "scp -t -r /dest", &sinkIn, &sinkOut, &sinkErr); code != 0 {
		t.Fatalf("scp -t failed: %d stderr=%q", code, sinkErr.String())
	}
	got, err := m.ReadFile("dest/hello.txt")
	if err != nil || string(got) != "hello, scp!" {
		t.Fatalf("uploaded file mismatch: %q err=%v", got, err)
	}

	// Download via scp -f -r -p
	var srcIn bytes.Buffer
	srcIn.Write(bytes.Repeat([]byte{0}, 10))
	var srcOut, srcErr bytes.Buffer
	if code := s.Exec(context.Background(), "scp -f -r -p /dest", &srcIn, &srcOut, &srcErr); code != 0 {
		t.Fatalf("scp -f failed: %d stderr=%q", code, srcErr.String())
	}
	wire := srcOut.String()
	if !strings.Contains(wire, "D0755 0 dest\n") || !strings.Contains(wire, "C0644 11 hello.txt\nhello, scp!\x00") || !strings.Contains(wire, "E\n") {
		t.Fatalf("unexpected scp -f stream: %q", wire)
	}
	if !strings.Contains(wire, "T") {
		t.Fatalf("expected timestamp record with -p: %q", wire)
	}

	// Reject upload over MaxWriteBytes
	var bigIn bytes.Buffer
	bigIn.WriteString("C0644 2048 big.bin\n")
	var bigOut, bigErr bytes.Buffer
	if code := s.Exec(context.Background(), "scp -t /big.bin", &bigIn, &bigOut, &bigErr); code == 0 {
		t.Fatal("expected oversized scp upload to fail")
	}
}

func TestInteractiveLineEditor(t *testing.T) {
	m := newMemFS(true)
	s := NewSession(Config{FS: m, Hostname: "box", Username: "fes"})

	// Type "echo helo", move left 1, insert 'l', Enter -> "echo hello"
	// Then Up arrow, Backspace x5, type "world", Enter -> "echo world"
	// Then Ctrl-D to exit.
	input := "echo helo\x1b[Dl\r" + "\x1b[A\x7f\x7f\x7f\x7f\x7fworld\r" + "\x04"
	var out bytes.Buffer
	rw := struct {
		io.Reader
		io.Writer
	}{strings.NewReader(input), &out}

	code := s.RunInteractive(context.Background(), rw, true)
	if code != 0 {
		t.Fatalf("RunInteractive exit=%d out=%q", code, out.String())
	}
	if !strings.Contains(out.String(), "hello\r\n") || !strings.Contains(out.String(), "world\r\n") {
		t.Fatalf("unexpected interactive output: %q", out.String())
	}
}

func TestShellWithRealFATVolume(t *testing.T) {
	for _, tool := range []string{"mformat", "mmd"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("mtools not installed")
		}
	}
	dir := t.TempDir()
	img := filepath.Join(dir, "test.img")
	f, err := os.Create(img)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(64 << 20); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if out, err := exec.Command("mformat", "-i", img, "-F", "::").CombinedOutput(); err != nil {
		t.Fatalf("mformat: %v %s", err, out)
	}
	dev, err := block.OpenFile(img, true)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	vol, err := fat.Mount(dev)
	if err != nil {
		t.Fatal(err)
	}
	s := NewSession(Config{FS: NewVolumeFS(vol, VolumeFSOptions{})})
	if code, _, errS := execCmd(s, "mkdir -p /FES/TEST", ""); code != 0 {
		t.Fatalf("mkdir FAT: %d %q", code, errS)
	}
	if code, _, errS := execCmd(s, "write /FES/TEST/NOTE.TXT", "fat32-ok"); code != 0 {
		t.Fatalf("write FAT: %d %q", code, errS)
	}
	if code, out, errS := execCmd(s, "cat /FES/TEST/NOTE.TXT", ""); code != 0 || out != "fat32-ok" {
		t.Fatalf("cat FAT: %d %q %q", code, out, errS)
	}
	if code, out, errS := execCmd(s, "df", ""); code != 0 || !strings.Contains(out, "fat32") {
		t.Fatalf("df FAT: %d %q %q", code, out, errS)
	}
	if code, _, errS := execCmd(s, "rm -r /FES", ""); code != 0 {
		t.Fatalf("rm -r FAT: %d %q", code, errS)
	}
}

func TestVolumeFSCoordinatedReadsAndRenamePaths(t *testing.T) {
	m := newMemFS(true)
	_ = m.MkdirAll(context.Background(), "FES")
	payload := bytes.Repeat([]byte("abcdef01"), 64)
	_ = m.ReplaceFile(context.Background(), "FES/DATA.BIN", payload)

	var inLease bool
	var readCalls int
	var checkedPaths []string
	guarded := &leaseCheckFS{memFS: m, inLease: &inLease}

	vfs := NewVolumeFS(guarded, VolumeFSOptions{
		RunWithStorage: func(ctx context.Context, fn func(context.Context) error) error {
			readCalls++
			inLease = true
			defer func() { inLease = false }()
			return fn(ctx)
		},
		RunWithStorageIfMediaIdle: func(ctx context.Context, fsPaths []string, fn func(context.Context) error) error {
			checkedPaths = append([]string(nil), fsPaths...)
			inLease = true
			defer func() { inLease = false }()
			return fn(ctx)
		},
	})

	f, err := vfs.Open("FES/DATA.BIN")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer f.Close()
	beforeReads := readCalls
	got, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("ReadAll mismatch: len %d want %d", len(got), len(payload))
	}
	if readCalls <= beforeReads {
		t.Fatalf("expected Read to run inside RunWithStorage (before=%d after=%d)", beforeReads, readCalls)
	}
	if ra, ok := f.(io.ReaderAt); ok {
		var buf [8]byte
		n, err := ra.ReadAt(buf[:], 8)
		if err != nil || n != 8 || string(buf[:]) != "abcdef01" {
			t.Fatalf("ReadAt: n=%d buf=%q err=%v", n, buf, err)
		}
	}

	if err := vfs.Rename(context.Background(), "FES/DATA.BIN", "FES/OTHER.BIN"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if len(checkedPaths) != 2 || checkedPaths[0] != "FES/DATA.BIN" || checkedPaths[1] != "FES/OTHER.BIN" {
		t.Fatalf("expected Rename to check both src and dst, got %q", checkedPaths)
	}
}

type leaseCheckFS struct {
	*memFS
	inLease *bool
}

func (l *leaseCheckFS) Open(name string) (fs.File, error) {
	if !*l.inLease {
		return nil, errors.New("Open outside storage lease")
	}
	f, err := l.memFS.Open(name)
	if err != nil {
		return nil, err
	}
	return &leaseCheckFile{File: f, inLease: l.inLease}, nil
}

type leaseCheckFile struct {
	fs.File
	inLease *bool
}

func (f *leaseCheckFile) Read(p []byte) (int, error) {
	if !*f.inLease {
		return 0, errors.New("Read outside storage lease")
	}
	return f.File.Read(p)
}

func (f *leaseCheckFile) ReadAt(p []byte, off int64) (int, error) {
	if !*f.inLease {
		return 0, errors.New("ReadAt outside storage lease")
	}
	return f.File.(io.ReaderAt).ReadAt(p, off)
}

func TestClearAndCtrlL(t *testing.T) {
	s := NewSession(Config{Hostname: "test", Username: "local"})
	var out, errBuf bytes.Buffer
	if code := s.Exec(context.Background(), "clear", nil, &out, &errBuf); code != 0 {
		t.Fatalf("clear code=%d stderr=%q", code, errBuf.String())
	}
	if out.String() != "\x1b[2J\x1b[H" {
		t.Fatalf("clear output=%q", out.String())
	}

	var termOut bytes.Buffer
	ed := newLineEditor(strings.NewReader("echo\x0c hi\r"), &termOut, true)
	line, err := ed.readLine("$ ")
	if err != nil || line != "echo hi" {
		t.Fatalf("readLine after Ctrl-L got line=%q err=%v", line, err)
	}
	if !strings.Contains(termOut.String(), "\x1b[2J\x1b[H") {
		t.Fatalf("expected clear sequence on Ctrl-L, got %q", termOut.String())
	}
}

func TestBootAndNetCommands(t *testing.T) {
	bootState := BootStatus{Default: "linux", Next: "", Source: "file", TrialState: "confirmed", BackupAvail: true}
	var switchedTarget string
	var switchedPersist bool
	netState := NetConfigSummary{Mode: "dhcp", Source: "default"}

	s := NewSession(Config{
		Hostname: "de25",
		Username: "local",
		Tools: Tools{
			Boot: &BootOps{
				Status: func(context.Context) (BootStatus, error) { return bootState, nil },
				Set: func(_ context.Context, target string, persist bool) (BootStatus, error) {
					if persist {
						bootState.Default = target
						bootState.Next = ""
					} else {
						bootState.Next = target
					}
					return bootState, nil
				},
				ClearNext: func(context.Context) (BootStatus, error) {
					bootState.Next = ""
					return bootState, nil
				},
				Switch: func(_ context.Context, target string, persist bool) error {
					switchedTarget = target
					switchedPersist = persist
					return nil
				},
			},
			NetConfig: &NetConfigOps{
				Get: func(context.Context) (NetConfigSummary, error) { return netState, nil },
				SetDHCP: func(context.Context) error {
					netState = NetConfigSummary{Mode: "dhcp", Source: "FES/NET.JSON"}
					return nil
				},
				SetStatic: func(_ context.Context, addr, gw string, dns []string) (NetConfigSummary, error) {
					netState = NetConfigSummary{Mode: "static", Address: addr + "/24", Gateway: gw, DNS: dns, Source: "FES/NET.JSON"}
					return netState, nil
				},
			},
		},
	})

	run := func(cmd string) (int, string, string) {
		var out, errBuf bytes.Buffer
		code := s.Exec(context.Background(), cmd, nil, &out, &errBuf)
		return code, out.String(), errBuf.String()
	}

	if code, out, errStr := run("boot status"); code != 0 || !strings.Contains(out, "Default:       linux") || !strings.Contains(out, "Trial:         confirmed") {
		t.Fatalf("boot status: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := run("boot next tamago"); code != 0 || !strings.Contains(out, "Next:          tamago") {
		t.Fatalf("boot next: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := run("boot next clear"); code != 0 || !strings.Contains(out, "Next:          (none)") {
		t.Fatalf("boot next clear: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := run("boot default tamago"); code != 0 || !strings.Contains(out, "Default:       tamago") {
		t.Fatalf("boot default: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, _, _ := run("boot default windows"); code == 0 {
		t.Fatal("expected invalid boot target to fail")
	}
	if code, _, errStr := run("boot switch linux --persist"); code != 0 || switchedTarget != "linux" || !switchedPersist {
		t.Fatalf("boot switch: code=%d target=%q persist=%v err=%q", code, switchedTarget, switchedPersist, errStr)
	}

	if code, out, errStr := run("net"); code != 0 || !strings.Contains(out, "Saved Mode:    dhcp") {
		t.Fatalf("net status: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := run("net static 192.168.1.50 192.168.1.1 1.1.1.1"); code != 0 || !strings.Contains(out, "address=192.168.1.50/24") {
		t.Fatalf("net static: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := run("net status"); code != 0 || !strings.Contains(out, "Saved Addr:    192.168.1.50/24") {
		t.Fatalf("net status after static: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := run("net dhcp"); code != 0 || !strings.Contains(out, "Saved DHCP network config") {
		t.Fatalf("net dhcp: code=%d out=%q err=%q", code, out, errStr)
	}
}

func TestUARTConsoleRWAndWaitForEscape(t *testing.T) {
	var mu sync.Mutex
	queue := []byte{'h', 'i'}
	ready := make(chan struct{}, 1)
	readFn := func() (byte, bool) {
		mu.Lock()
		defer mu.Unlock()
		if len(queue) == 0 {
			return 0, false
		}
		b := queue[0]
		queue = queue[1:]
		return b, true
	}
	var written bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rw := NewUARTConsoleRW(ctx, readFn, ready, func(p []byte) error {
		_, err := written.Write(p)
		return err
	})
	var buf [8]byte
	n, err := rw.Read(buf[:])
	if err != nil || string(buf[:n]) != "hi" {
		t.Fatalf("Read got n=%d data=%q err=%v", n, buf[:n], err)
	}
	if _, err := rw.Write([]byte("ok")); err != nil || written.String() != "ok" {
		t.Fatalf("Write got %q err=%v", written.String(), err)
	}
	cancel()
	if _, err := rw.Read(buf[:]); err != io.EOF {
		t.Fatalf("cancelled Read got err=%v, want io.EOF", err)
	}

	// WaitForEscape returns false on timeout.
	if WaitForEscape(context.Background(), 20*time.Millisecond, 0x1d, func() (byte, bool) { return 0, false }, nil) {
		t.Fatal("expected WaitForEscape timeout to return false")
	}
	// WaitForEscape returns true immediately when escape arrives.
	escReady := make(chan struct{}, 1)
	go func() {
		time.Sleep(10 * time.Millisecond)
		mu.Lock()
		queue = []byte{'x', 0x1d}
		mu.Unlock()
		escReady <- struct{}{}
	}()
	if !WaitForEscape(context.Background(), 200*time.Millisecond, 0x1d, readFn, escReady) {
		t.Fatal("expected WaitForEscape to detect 0x1d")
	}
}
