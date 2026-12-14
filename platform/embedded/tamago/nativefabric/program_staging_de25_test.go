// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"
	"testing/fstest"

	cg "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
	"github.com/fes-system/fes/platform/embedded/tamago/packagestore"
	"github.com/fes-system/fes/platform/embedded/tamago/runtimeadmission"
)

func TestDE25StagedCatalogSupportsDualMediaAndSkipsATARawUpload(t *testing.T) {
	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}

	// Entry 1: fes.pcxt-dos with both a floppy image (Tape) and a secondary floppy Disk.
	pcxtSpec, ok := runtimeadmission.FindDE25StandardCore("fes.pcxt-dos")
	if !ok {
		t.Fatal("missing fes.pcxt-dos spec")
	}
	floppyA := bytes.Repeat([]byte{0xeb, 0x3c}, int(cg.FesComputerPcxtFloppyBytes)/2)
	floppyReq := packagestore.TapeRequest{
		Path:   "FES/PCXT_A.IMG",
		Format: packagestore.PcxtFloppyFormat,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(floppyA)),
		Size:   int64(len(floppyA)),
	}
	floppyB := bytes.Repeat([]byte{0x90, 0xeb}, int(cg.FesComputerPcxtFloppyBytes)/2)
	diskFloppyReq := packagestore.TapeRequest{
		Path:   "FES/PCXT_B.IMG",
		Format: packagestore.PcxtFloppyFormat,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(floppyB)),
		Size:   int64(len(floppyB)),
	}
	pcxtReq, pcxtFiles, _, _ := standardPackageFixture(t, loader, pcxtSpec, int(pcxtSpec.FirmwareBytes[0]), floppyReq, diskFloppyReq)
	pcxtFiles[floppyReq.Path] = floppyA
	pcxtFiles[diskFloppyReq.Path] = floppyB
	first := programExport(t, "pcxt-dual", pcxtReq, pcxtFiles)

	// Entry 2: fes.pc386 with a large SD-resident ATA HDD image (Disk metadata only in staged catalog).
	pc386Spec, ok := runtimeadmission.FindDE25StandardCore("fes.pc386")
	if !ok {
		t.Fatal("missing fes.pc386 spec")
	}
	ataDisk := make([]byte, int(cg.FesDe25AtaPagedMinBytes))
	ataDisk[0] = 0x55
	ataReq := packagestore.TapeRequest{
		Path:   "FES/PC386_HD.IMG",
		Format: packagestore.AtaDiskFormat,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(ataDisk)),
		Size:   int64(len(ataDisk)),
	}
	pc386Req, pc386Files, _, _ := standardPackageFixture(t, loader, pc386Spec, int(pc386Spec.FirmwareBytes[0]), packagestore.TapeRequest{}, ataReq)
	for _, pair := range [][2]string{
		{pc386Req.Path, "FES/PC386.FCP"},
		{pc386Req.MetadataPath, "FES/PC386.JSN"},
	} {
		pc386Files[pair[1]] = pc386Files[pair[0]]
		delete(pc386Files, pair[0])
	}
	pc386Req.Path, pc386Req.MetadataPath = "FES/PC386.FCP", "FES/PC386.JSN"
	pc386Files[ataReq.Path] = ataDisk
	second := programExport(t, "pc386-hdd", pc386Req, pc386Files)

	var a, b programChoices
	if err := json.Unmarshal(first["FES/CORESEL.JSN"], &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(second["FES/CORESEL.JSN"], &b); err != nil {
		t.Fatal(err)
	}
	a.Programs = append(a.Programs, b.Programs...)
	first["FES/CORESEL.JSN"] = programJSON(t, a)
	first["FES/UI.JSON"] = []byte(`{"entries":[{"id":"pcxt-dual","program":0,"title":"PC/XT Dual"},{"id":"pc386-hdd","program":1,"title":"PC/386 HDD"}],"format":1,"scope":"nano-tenfoot-catalog-v1"}` + "\n")
	for name, data := range second {
		if name != "FES/CORESEL.JSN" && name != "FES/UI.JSON" {
			first[name] = data
		}
	}

	export := fstest.MapFS{}
	for name, data := range first {
		export[name] = &fstest.MapFile{Data: data}
	}

	// Verify ReadProgramSelections round-trips Disk metadata cleanly.
	parsed, err := ReadProgramSelections(context.Background(), export, "FES/CORESEL.JSN")
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 2 {
		t.Fatalf("parsed selections = %d, want 2", len(parsed))
	}
	if parsed[0].Disk.Path != diskFloppyReq.Path || parsed[0].Disk.Format != packagestore.PcxtFloppyFormat {
		t.Fatalf("unexpected pcxt Disk selection: %+v", parsed[0].Disk)
	}
	if parsed[1].Disk.Path != ataReq.Path || parsed[1].Disk.Format != packagestore.AtaDiskFormat {
		t.Fatalf("unexpected pc386 ATA Disk selection: %+v", parsed[1].Disk)
	}

	// Verify BuildStagedCatalog includes floppy Disk bytes, and preserves ATA metadata without staging the raw HDD image.
	staged, err := BuildStagedCatalog(context.Background(), export, []string{"pcxt-dual", "pc386-hdd"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := staged[floppyReq.Path]; !ok {
		t.Fatalf("expected pcxt Tape path %q in staged payload", floppyReq.Path)
	}
	if _, ok := staged[diskFloppyReq.Path]; !ok {
		t.Fatalf("expected pcxt floppy Disk path %q in staged payload", diskFloppyReq.Path)
	}
	if _, ok := staged[ataReq.Path]; ok {
		t.Fatalf("expected ATA HDD image %q to stay SD-resident (not uploaded in staged payload)", ataReq.Path)
	}

	var catalog stagedProgramCatalog
	if err := json.Unmarshal(staged["FES/INSTALL.JSN"], &catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog.Programs) != 2 {
		t.Fatalf("staged catalog count = %d, want 2", len(catalog.Programs))
	}
	if catalog.Programs[1].Program.Disk == nil || catalog.Programs[1].Program.Disk.Path != ataReq.Path {
		t.Fatalf("expected pc386 ATA Disk metadata preserved in staged catalog: %+v", catalog.Programs[1].Program.Disk)
	}
}
