//go:build linux

package sharemount

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// memTree is a share held in memory: files by path, folders implied.
type memTree struct{ files map[string][]byte }

type memInfo struct {
	name string
	size int64
	dir  bool
}

func (i memInfo) Name() string       { return i.name }
func (i memInfo) Size() int64        { return i.size }
func (i memInfo) ModTime() time.Time { return time.Unix(1_800_000_000, 0) }
func (i memInfo) IsDir() bool        { return i.dir }
func (i memInfo) Sys() any           { return nil }
func (i memInfo) Mode() fs.FileMode {
	if i.dir {
		return fs.ModeDir | 0o755
	}
	return 0o644
}

func (t *memTree) Stat(_ context.Context, p string) (fs.FileInfo, error) {
	if data, ok := t.files[p]; ok {
		return memInfo{name: path.Base(p), size: int64(len(data))}, nil
	}
	for name := range t.files {
		if p == "" || strings.HasPrefix(name, p+"/") {
			return memInfo{name: path.Base(p), dir: true}, nil
		}
	}
	return nil, fs.ErrNotExist
}

func (t *memTree) ReadDir(_ context.Context, p string) ([]fs.FileInfo, error) {
	seen := map[string]fs.FileInfo{}
	prefix := p + "/"
	if p == "" {
		prefix = ""
	}
	for name, data := range t.files {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		rest := strings.TrimPrefix(name, prefix)
		if first, _, more := strings.Cut(rest, "/"); more {
			seen[first] = memInfo{name: first, dir: true}
		} else {
			seen[rest] = memInfo{name: rest, size: int64(len(data))}
		}
	}
	if len(seen) == 0 {
		return nil, fs.ErrNotExist
	}
	out := []fs.FileInfo{}
	for _, info := range seen {
		out = append(out, info)
	}
	return out, nil
}

type memFile struct{ *bytes.Reader }

func (memFile) Close() error { return nil }

func (t *memTree) Open(_ context.Context, p string) (remoteFile, error) {
	data, ok := t.files[p]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return memFile{bytes.NewReader(data)}, nil
}

func (t *memTree) Close() error { return nil }

func TestMountServesTheShareReadOnly(t *testing.T) {
	if !Supported() || os.Geteuid() != 0 {
		t.Skip("needs /dev/fuse and root")
	}
	remote := &memTree{files: map[string][]byte{
		"NES/Thwaite.nes":  bytes.Repeat([]byte{0x4e}, 300_000),
		"NES/.hidden.nes":  []byte("x"),
		"ST/Disks/game.st": []byte("disk"),
		"readme.txt":       []byte("hello"),
	}}
	dir := t.TempDir()
	m, err := mountTree(context.Background(), remote, "//test/games", dir)
	if err != nil {
		if strings.Contains(err.Error(), "operation not permitted") {
			t.Skip("mount(2) not allowed here: ", err)
		}
		t.Fatal(err)
	}
	defer m.Close()

	var names []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(dir, p)
		names = append(names, rel)
		return nil
	})
	sort.Strings(names)
	want := []string{".", "NES", "NES/Thwaite.nes", "ST", "ST/Disks", "ST/Disks/game.st", "readme.txt"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("walk = %v", names)
	}
	f, err := os.Open(filepath.Join(dir, "NES/Thwaite.nes"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(f)
	f.Close()
	if err != nil || !bytes.Equal(data, remote.files["NES/Thwaite.nes"]) {
		t.Fatalf("read %d bytes, %v", len(data), err)
	}
	if _, err := os.Stat(filepath.Join(dir, "NES/.hidden.nes")); !os.IsNotExist(err) {
		t.Fatalf("hidden file stat = %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.nes"), []byte("x"), 0o644); err == nil {
		t.Fatal("wrote to the share")
	}
	if _, err := os.OpenFile(filepath.Join(dir, "readme.txt"), os.O_WRONLY, 0); err == nil {
		t.Fatal("opened a share file for writing")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("folder still shows the share: %v", entries)
	}
}

// stuckTree stops answering: listings wait until the test ends.
type stuckTree struct {
	memTree
	asked chan struct{}
	end   chan struct{}
}

func (t *stuckTree) ReadDir(context.Context, string) ([]fs.FileInfo, error) {
	close(t.asked)
	<-t.end
	return nil, fs.ErrNotExist
}

// A reader left waiting for the share when the process ends would keep the
// process from ending, so Close fails its read even with a dead server.
func TestCloseFailsAReadOfADeadShare(t *testing.T) {
	if !Supported() || os.Geteuid() != 0 {
		t.Skip("needs /dev/fuse and root")
	}
	remote := &stuckTree{memTree: memTree{files: map[string][]byte{"NES/a.nes": nil}}, asked: make(chan struct{}), end: make(chan struct{})}
	defer close(remote.end)
	dir := t.TempDir()
	m, err := mountTree(context.Background(), remote, "//test/games", dir)
	if err != nil {
		if strings.Contains(err.Error(), "operation not permitted") {
			t.Skip("mount(2) not allowed here: ", err)
		}
		t.Fatal(err)
	}
	read := make(chan error, 1)
	go func() { _, err := os.ReadDir(dir); read <- err }()
	<-remote.asked
	start := time.Now()
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > closeWait+time.Second {
		t.Fatalf("Close took %v", took)
	}
	select {
	case err := <-read:
		if err == nil {
			t.Fatal("the listing of a dead share succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a reader still waits for the share")
	}
}

func TestMountRefusesASilentServer(t *testing.T) {
	if !Supported() {
		t.Skip("needs /dev/fuse")
	}
	_, err := mountTree(context.Background(), &memTree{files: map[string][]byte{}}, "//x/y", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "not answering") {
		t.Fatalf("err = %v", err)
	}
}
