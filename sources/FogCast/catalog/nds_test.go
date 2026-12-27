// SPDX-License-Identifier: GPL-3.0-or-later
package catalog

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestNDSCardSHA256(t *testing.T) {
	root := Root{ID: "cards", System: protocol.NDSPlatform, Path: t.TempDir()}
	g := Game{LibraryID: root.ID, System: root.System, RelativePath: "Trial.NDS", Kind: SourceKindRaw, RootOnline: true, State: SourceStateAvailable}
	p := filepath.Join(root.Path, g.RelativePath)
	data := make([]byte, 513)
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	g.Fingerprint = Fingerprint{SourceSize: st.Size(), ModifiedNS: st.ModTime().UnixNano()}
	want := fmt.Sprintf("%x", sha256.Sum256(data))
	g.Content = &Content{SHA256: want, Size: st.Size()}
	if digest, err := NDSCardSHA256(t.Context(), root, g); err != nil || digest != want {
		t.Fatal("prepared card", digest, err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if digest, err := NDSCardSHA256(cancelled, root, g); !errors.Is(err, context.Canceled) || digest != "" {
		t.Fatal("cancelled hash", digest, err)
	}
	if image, err := OpenNDSCard(t.Context(), root, g, ""); err == nil || image != nil {
		t.Fatal("launched without digest")
	}
	for name, edit := range map[string]func(*Game){
		"wrong system":      func(x *Game) { x.System = "snes" },
		"wrong root":        func(x *Game) { x.LibraryID = "other" },
		"archived":          func(x *Game) { x.Kind = SourceKindZIP },
		"offline":           func(x *Game) { x.RootOnline = false },
		"wrong extension":   func(x *Game) { x.RelativePath = "Trial.bin" },
		"wrong fingerprint": func(x *Game) { x.Fingerprint.ModifiedNS++ },
		"wrong digest":      func(x *Game) { x.Content = &Content{SHA256: strings.Repeat("a", 64), Size: st.Size()} },
		"wrong size":        func(x *Game) { x.Content = &Content{SHA256: want, Size: st.Size() - 1} },
	} {
		bad := g
		edit(&bad)
		if digest, err := NDSCardSHA256(t.Context(), root, bad); err == nil || digest != "" {
			t.Error(name, digest, err)
		}
	}
}
