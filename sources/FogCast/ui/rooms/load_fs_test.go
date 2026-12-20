package rooms

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"testing/fstest"
)

func TestLoadFS(t *testing.T) {
	if packs, err := LoadFS(nil, ""); err != nil || len(packs) != 0 {
		t.Fatalf("LoadFS(nil) = %#v, %v", packs, err)
	}

	rev := strings.Repeat("a", sha256.Size*2)
	if hex.DecodedLen(len(rev)) != sha256.Size {
		t.Fatal("invalid rev hex length")
	}

	fsys := fstest.MapFS{
		".hidden/room.toml":                  {Data: []byte("id = 'hidden'\ntitle = 'Hidden'\n")},
		".hidden/main.lua":                   {Data: []byte("function draw() end\n")},
		"custom/room.toml":                   {Data: []byte("id = 'custom-room'\ntitle = 'Loose Custom'\n")},
		"custom/main.lua":                    {Data: []byte("function draw() end\n")},
		".installed/selected.json":           {Data: []byte(`{"custom-room":{"current":"` + rev + `"}}`)},
		".installed/" + rev + "/room.toml":   {Data: []byte("id = 'custom-room'\ntitle = 'Installed Custom'\n")},
		".installed/" + rev + "/main.lua":    {Data: []byte("function draw() end\n")},
		"second/room.toml":                   {Data: []byte("id = 'second-room'\ntitle = 'Second Room'\n")},
		"second/main.lua":                    {Data: []byte("function draw() end\n")},
	}

	packs, err := LoadFS(fsys, "mem")
	if err != nil {
		t.Fatalf("LoadFS: %v", err)
	}
	idx := NewIndex(packs)
	if p, ok := idx.Find("custom-room"); !ok || p.Title != "Installed Custom" || p.Revision != rev || p.Err != nil {
		t.Fatalf("custom-room pack = %+v (ok=%v)", p, ok)
	}
	if p, ok := idx.Find("second-room"); !ok || p.Title != "Second Room" || p.Err != nil {
		t.Fatalf("second-room pack = %+v (ok=%v)", p, ok)
	}
	if _, ok := idx.Find("hidden"); ok {
		t.Fatal("hidden dot-directory room should not be loaded")
	}
}
