// SPDX-License-Identifier: GPL-3.0-or-later

package contentpage

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type stubFolderBIOSProvider struct {
	fsys fs.FS
	desc []corepackage.Descriptor
}

func (p *stubFolderBIOSProvider) InstalledDescriptors(context.Context) ([]corepackage.Descriptor, error) {
	return p.desc, nil
}

func (p *stubFolderBIOSProvider) WithDataFS(_ context.Context, fn func(fs.FS) error) error {
	return fn(p.fsys)
}

func (p *stubFolderBIOSProvider) OnBIOSUpdated(context.Context) {}

func TestBIOSStoreScansExtraPickedFolderForAllSystems(t *testing.T) {
	ctx := context.Background()
	fsys := fstest.MapFS{
		"custom/bios/scph5501.bin": &fstest.MapFile{Data: make([]byte, 512<<10)},
	}
	prov := &stubFolderBIOSProvider{
		fsys: fsys,
		desc: []corepackage.Descriptor{{Core: corepackage.Core{ID: protocol.MisterPsxCore, System: "psx"}}},
	}
	store := NewBIOSStore(nil, prov)

	before, err := store.BIOSFiles(ctx)
	if err != nil {
		t.Fatalf("BIOSFiles before: %v", err)
	}
	if len(before.Files) == 0 || len(before.Files[0].Files) != 0 {
		t.Fatalf("expected missing BIOS before picking folder, got %+v", before.Files)
	}

	store.SetExtraBIOSRoots([]string{"/custom/bios/"})
	after, err := store.BIOSFiles(ctx)
	if err != nil {
		t.Fatalf("BIOSFiles after: %v", err)
	}
	if len(after.Files) == 0 || len(after.Files[0].Files) != 1 || after.Files[0].Files[0] != "scph5501.bin" {
		t.Fatalf("expected scph5501.bin discovered from picked folder, got %+v", after.Files)
	}

	store.SetExtraBIOSRoots(nil)
	cleared, err := store.BIOSFiles(ctx)
	if err != nil {
		t.Fatalf("BIOSFiles cleared: %v", err)
	}
	if len(cleared.Files) == 0 || len(cleared.Files[0].Files) != 0 {
		t.Fatalf("expected BIOS cleared after forgetting folder, got %+v", cleared.Files)
	}
}
