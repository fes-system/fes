package bundledfirmware

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestArchiveRoundTripsAnObject(t *testing.T) {
	root := t.TempDir()
	image := bytes.Repeat([]byte{0x5a}, 256)
	fw, err := LoadDir(writeObject(t, root, testManifest("test-rom", image), image))
	if err != nil {
		t.Fatal(err)
	}
	data, err := Archive(fw)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Archive(fw)
	if err != nil || !bytes.Equal(data, again) {
		t.Fatal("archive is not deterministic")
	}
	got, err := Extract(data, filepath.Join(t.TempDir(), "test-rom"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, fw) {
		t.Fatalf("round trip changed the object:\n%+v\n%+v", got.Manifest, fw.Manifest)
	}
}

func tarOf(t *testing.T, files ...[2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, f := range files {
		hdr := &tar.Header{Typeflag: tar.TypeReg, Name: f[0], Mode: 0o644, Size: int64(len(f[1])), ModTime: time.Unix(0, 0)}
		if f[1] == "<link>" {
			hdr = &tar.Header{Typeflag: tar.TypeSymlink, Name: f[0], Linkname: "/etc/passwd", ModTime: time.Unix(0, 0)}
		}
		if err := w.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := w.Write([]byte(f[1])); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractRefusesBadArchivesAndLeavesNothing(t *testing.T) {
	root := t.TempDir()
	image := bytes.Repeat([]byte{0x5a}, 256)
	fw, err := LoadDir(writeObject(t, root, testManifest("test-rom", image), image))
	if err != nil {
		t.Fatal(err)
	}
	good, err := Archive(fw)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile(filepath.Join(root, "test-rom", ManifestName))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string][]byte{
		"path":        tarOf(t, [2]string{"../manifest.json", string(manifest)}),
		"symlink":     tarOf(t, [2]string{"test.rom", "<link>"}),
		"duplicate":   tarOf(t, [2]string{ManifestName, string(manifest)}, [2]string{ManifestName, string(manifest)}),
		"extra file":  tarOf(t, [2]string{ManifestName, string(manifest)}, [2]string{"test.rom", string(image)}, [2]string{"LICENSE.txt", "x"}, [2]string{"extra.bin", "x"}),
		"bad digest":  tarOf(t, [2]string{ManifestName, string(manifest)}, [2]string{"test.rom", string(bytes.Repeat([]byte{1}, 256))}, [2]string{"LICENSE.txt", "x"}),
		"truncated":   good[:len(good)/2],
		"other id":    good, // extracted under another name
		"unnamed one": tarOf(t, [2]string{ManifestName, string(manifest)}, [2]string{"test.rom", string(image)}, [2]string{"notes.txt", "x"}),
	}
	for name, data := range cases {
		id := "test-rom"
		if name == "other id" {
			id = "other-rom"
		}
		dir := filepath.Join(t.TempDir(), id)
		if _, err := Extract(data, dir); err == nil {
			t.Errorf("%s: extract accepted it", name)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%s: left %s behind", name, dir)
		}
	}
	// An existing directory is never written into.
	dir := filepath.Join(t.TempDir(), "test-rom")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Extract(good, dir); err == nil {
		t.Error("extract wrote into an existing directory")
	}
}
