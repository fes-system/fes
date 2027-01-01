package romfiles

import (
	"archive/zip"
	"bytes"
	"context"
	"testing"
	"testing/fstest"
)

func makeTestZIP(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFindFSAndReadFS(t *testing.T) {
	plain := bytes.Repeat([]byte{0x42}, 16)
	goodZip := makeTestZIP(t, map[string][]byte{"bios.rom": plain})
	multiZip := makeTestZIP(t, map[string][]byte{"a.rom": plain, "b.rom": plain})
	wrongZip := makeTestZIP(t, map[string][]byte{"wrong.rom": []byte("small")})
	fsys := fstest.MapFS{
		"BIOS/b_plain.rom":      {Data: plain},
		"BIOS/a_single.zip":     {Data: goodZip},
		"BIOS/multi.zip":        {Data: multiZip},
		"BIOS/wrong.zip":        {Data: wrongZip},
		"BIOS/wrong.bin":        {Data: []byte("123")},
		"BIOS/.hidden/ok.rom":   {Data: plain},
	}

	found := FindFS(context.Background(), fsys, "BIOS", []int64{16})
	if len(found) != 2 {
		t.Fatalf("FindFS got %+v, want 2 files", found)
	}
	if found[0].Path != "BIOS/a_single.zip" || found[1].Path != "BIOS/b_plain.rom" {
		t.Fatalf("unexpected FindFS order/paths: %+v", found)
	}

	gotPlain, err := ReadFS(fsys, "BIOS/b_plain.rom", []int64{16})
	if err != nil || !bytes.Equal(gotPlain, plain) {
		t.Fatalf("ReadFS plain: err=%v len=%d", err, len(gotPlain))
	}
	gotZip, err := ReadFS(fsys, "BIOS/a_single.zip", []int64{16})
	if err != nil || !bytes.Equal(gotZip, plain) {
		t.Fatalf("ReadFS zip: err=%v len=%d", err, len(gotZip))
	}
	if _, err := ReadFS(fsys, "BIOS/multi.zip", []int64{16}); err == nil {
		t.Fatalf("expected error for multi-match zip")
	}
	if _, err := ReadFS(fsys, "BIOS/wrong.bin", []int64{16}); err == nil {
		t.Fatalf("expected error for wrong-size plain file")
	}
}
