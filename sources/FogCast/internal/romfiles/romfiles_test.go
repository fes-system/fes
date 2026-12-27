package romfiles

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func zipOf(t *testing.T, files map[string]int) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, size := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(bytes.Repeat([]byte{7}, size)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFindListsFilesAndZipsThatFit(t *testing.T) {
	root := t.TempDir()
	for name, data := range map[string][]byte{
		"tos.img":         make([]byte, 4096),
		"game.st":         make([]byte, 5000),
		"bios/TOS 1.zip":  zipOf(t, map[string]int{"tos.img": 4096, "readme.txt": 10}),
		"two.zip":         zipOf(t, map[string]int{"a.img": 4096, "b.img": 4096}),
		"game.zip":        zipOf(t, map[string]int{"game.st": 5000}),
		"broken.zip":      []byte("not a zip"),
		"rom-sized.zip":   make([]byte, 4096),
		".hidden/tos.img": make([]byte, 4096),
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	found := Find(context.Background(), root, []int64{4096})
	if len(found) != 2 || filepath.Base(found[0].Path) != "TOS 1.zip" || filepath.Base(found[1].Path) != "tos.img" || found[1].Size != 4096 {
		t.Fatalf("found %+v", found)
	}
	if found := Find(context.Background(), filepath.Join(root, "absent"), []int64{4096}); len(found) != 0 {
		t.Fatalf("absent folder: %+v", found)
	}
}

func TestFromZIPReadsTheOneFileThatFits(t *testing.T) {
	good := zipOf(t, map[string]int{"tos.img": 4096, "readme.txt": 10})
	data, err := FromZIP(bytes.NewReader(good), int64(len(good)), []int64{8192, 4096})
	if err != nil || !bytes.Equal(data, bytes.Repeat([]byte{7}, 4096)) {
		t.Fatalf("%d bytes, %v", len(data), err)
	}
	for name, raw := range map[string][]byte{
		"two that fit": zipOf(t, map[string]int{"a": 4096, "b": 4096}),
		"none fits":    zipOf(t, map[string]int{"a": 5}),
		"not a zip":    []byte("nope"),
	} {
		if _, err := FromZIP(bytes.NewReader(raw), int64(len(raw)), []int64{4096}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
