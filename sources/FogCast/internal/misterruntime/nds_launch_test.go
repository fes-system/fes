// SPDX-License-Identifier: GPL-3.0-or-later
package misterruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/pelletier/go-toml/v2"
)

type ndsLaunchControl struct {
	machineLoadControl
	next   Protocol2Response
	files  NDSLaunchFiles
	lost   bool
	onLoad func(string)
}

func (c *ndsLaunchControl) LoadNDSCore(_ context.Context, _, id string, files NDSLaunchFiles) (Protocol2Response, error) {
	c.loads++
	c.files = files
	if c.onLoad != nil {
		c.onLoad(files.ImagePath)
	}
	c.next.ActivePackage.PackageID = id
	c.response = c.next
	if c.lost {
		return Protocol2Response{}, io.ErrUnexpectedEOF
	}
	return c.next, nil
}

func TestNDSLibraryLaunch(t *testing.T) {
	ctx := context.Background()
	active := ndsResponse(t)
	active.ActivePackage.PersistenceMode = "persistent"
	manifest, err := toml.Marshal(active.ActivePackage.Descriptor)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := os.ReadFile("../../corepackage/testdata/core-bundle-v2/payloads/fes-fixture.rbf")
	if err != nil {
		t.Fatal(err)
	}
	archive := pc386TarArchive(manifest, payload)
	ctl := &ndsLaunchControl{machineLoadControl: machineLoadControl{t: t, diskOnly: true}, next: active}
	ctl.response = Protocol2Response{OK: true, State: "idle", Execution: "none", RuntimeInstance: active.RuntimeInstance}
	r := NewRuntime(ctl, "", time.Millisecond, time.Second, WithCorePackageRoot(t.TempDir()), WithDiskImageRoot(t.TempDir()))
	defer r.cleanupCorePackages()
	pkg, apiErr := r.InspectCore(ctx, int64(len(archive)), bytes.NewReader(archive))
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	data := bytes.Repeat([]byte{0x73}, 513)
	sha := fmt.Sprintf("%x", sha256.Sum256(data))
	card := protocol.NDSCard{SHA256: sha, SaveBytes: 262144}
	machine := protocol.LibraryMachineBinding{GameID: "touch-1", NDSCard: &card}
	load := func(id string) (CoreActivation, bool, *protocol.APIError) {
		return r.LoadLibraryMachineCoreOwned(ctx, ctx, ctx, int64(len(archive)), bytes.NewReader(archive), id, machine)
	}
	for _, id := range []string{pkg.PackageID, strings.Repeat("3", 64)} {
		if _, sent, e := load(id); e == nil || sent || ctl.loads != 0 {
			t.Fatal("missing card or wrong package dispatched")
		}
	}
	stage := func() {
		if _, e := r.StageDiskImage(ctx, sha, int64(len(data)), bytes.NewReader(data)); e != nil {
			t.Fatal(e)
		}
	}
	stage()
	path := r.diskImagePath(sha)
	if err := os.WriteFile(path, bytes.Repeat([]byte{0}, len(data)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, sent, e := load(pkg.PackageID); e == nil || e.Code != protocol.CodeDigestMismatch || sent || ctl.loads != 0 {
		t.Fatalf("corrupt card dispatched: %v", e)
	}
	stage()
	if _, sent, e := r.LoadLibraryCoreOwned(ctx, ctx, ctx, int64(len(archive)), bytes.NewReader(archive), pkg.PackageID); e == nil || sent {
		t.Fatal("unbound activation")
	}
	ctl.response.RuntimeInstance = nil
	if _, sent, e := load(pkg.PackageID); e == nil || sent {
		t.Fatal("missing prior runtime admitted")
	}
	ctl.response.RuntimeInstance = active.RuntimeInstance
	ctl.onLoad = func(snapshot string) {
		// Changing the staged bytes after validation must not retarget the launch.
		if err := os.WriteFile(path, []byte("replaced"), 0600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(snapshot)
		if err != nil || info.Mode().Perm()&0222 != 0 {
			t.Fatal("snapshot not read-only", err)
		}
		got, err := os.ReadFile(snapshot)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatal("snapshot drift", err)
		}
	}
	got, sent, e := load(pkg.PackageID)
	if e != nil || !sent || got.RuntimeInstance != *active.RuntimeInstance || got.Generation != *active.Generation || ctl.loads != 1 ||
		ctl.files != (NDSLaunchFiles{ImagePath: ctl.files.ImagePath, DataRoot: CoreDataRoot, GameID: machine.GameID, SaveBytes: card.SaveBytes}) {
		t.Fatalf("launch files %+v sent=%t error=%v loads=%d", ctl.files, sent, e, ctl.loads)
	}
	if _, err := os.Stat(ctl.files.ImagePath); !os.IsNotExist(err) {
		t.Fatal("DS card snapshot retained")
	}
	ctl.onLoad = nil
	stage()
	if _, sent, e := load(pkg.PackageID); e == nil || sent || ctl.loads != 2 {
		t.Fatal("unchanged generation accepted")
	}
	ctl.lost = true
	generation := *active.Generation + 1
	ctl.next.Generation = &generation
	if _, sent, e := load(pkg.PackageID); e == nil || !sent || ctl.loads != 3 || e.Phase != "recovery" {
		t.Fatalf("lost load inferred or replayed: %v", e)
	}
}

func TestNDSSystemSnapshots(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	r := NewRuntime(&ndsLaunchControl{}, "", time.Millisecond, time.Second, WithDiskImageRoot(root))
	stage := func(size int) string {
		data := bytes.Repeat([]byte{byte(size >> 10)}, size)
		id := fmt.Sprintf("%x", sha256.Sum256(data))
		if _, e := r.StageDiskImage(ctx, id, int64(size), bytes.NewReader(data)); e != nil {
			t.Fatal(e)
		}
		return id
	}
	b7, b9, fw := stage(16384), stage(4096), stage(262144)
	card := protocol.NDSCard{SHA256: stage(513), SaveBytes: 8192, System: protocol.NDSSystem{BIOS7: b7, BIOS9: b9, Firmware: fw}}
	binding := protocol.LibraryMachineBinding{GameID: "touch-1", NDSCard: &card}
	checkRemoved := func() {
		if matches, e := filepath.Glob(filepath.Join(root, ".nds-*")); e != nil || len(matches) != 0 {
			t.Fatal("DS snapshots retained", e, matches)
		}
	}
	card.System.Firmware = b9
	if _, e := r.ndsFiles(ctx, binding); e == nil {
		t.Fatal("wrong size")
	}
	checkRemoved()
	card.System.Firmware = fw
	if err := os.WriteFile(r.diskImagePath(fw), bytes.Repeat([]byte{0xfa}, 262144), 0600); err != nil {
		t.Fatal(err)
	}
	if _, e := r.ndsFiles(ctx, binding); e == nil || e.Code != protocol.CodeDigestMismatch {
		t.Fatal("wrong firmware bytes", e)
	}
	checkRemoved()
	stage(262144)
	files, e := r.ndsFiles(ctx, binding)
	if e != nil || !files.valid() {
		t.Fatal("system media", e)
	}
	for path, id := range map[string]string{files.BIOS7Path: b7, files.BIOS9Path: b9, files.FirmwarePath: fw, files.ImagePath: card.SHA256} {
		data, err := os.ReadFile(path)
		st, se := os.Stat(path)
		if err != nil || se != nil || st.Mode().Perm() != 0400 || fmt.Sprintf("%x", sha256.Sum256(data)) != id {
			t.Fatal("invalid snapshot", path, err, se)
		}
	}
	files.removeSnapshots()
	checkRemoved()
}

func TestNDSReadOnlySnapshots(t *testing.T) {
	for _, mode := range []os.FileMode{0600, 0700} {
		f, err := os.CreateTemp(t.TempDir(), "private-*")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Chmod(mode); err != nil {
			t.Fatal(err)
		}
		if err := protectNDSSnapshot(f); err != nil {
			t.Fatal(err)
		}
		st, err := f.Stat()
		if err != nil || st.Mode().Perm() != mode&^0200 {
			t.Fatal("snapshot permissions", st, err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNDSSnapshotSpaceAndTiedImageAges(t *testing.T) {
	root := t.TempDir()
	r := NewRuntime(nil, "", time.Millisecond, time.Second, WithDiskImageRoot(root))
	stage := func(size int) string {
		data := bytes.Repeat([]byte{byte(size)}, size)
		id := fmt.Sprintf("%x", sha256.Sum256(data))
		if _, e := r.StageDiskImage(t.Context(), id, int64(size), bytes.NewReader(data)); e != nil {
			t.Fatal(e)
		}
		return id
	}
	// The card and two firmware files have the same timestamp as a
	// previous launch. The new upload must evict the previous image.
	old := stage(4097)
	card := protocol.NDSCard{SHA256: stage(513), SaveBytes: 8192}
	card.System.BIOS7 = stage(16384)
	card.System.BIOS9 = stage(4096)
	stamp := time.Unix(1000000000, 0)
	for _, id := range []string{old, card.SHA256, card.System.BIOS7, card.System.BIOS9} {
		if err := os.Chtimes(r.diskImagePath(id), stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	card.System.Firmware = stage(262144)
	if _, ok := r.stagedDiskImage(old); ok {
		t.Fatal("tied timestamp evicted an active DS slot")
	}
	measure := diskImageSpace
	defer func() { diskImageSpace = measure }()
	need := int64(513+16384+4096+262144) + diskImageHeadroom
	diskImageSpace = func(string) (int64, bool) { return need - 1, true }
	binding := protocol.LibraryMachineBinding{GameID: "touch-1", NDSCard: &card}
	if _, e := r.ndsFiles(t.Context(), binding); e == nil || e.Code != protocol.CodeCacheFull {
		t.Fatal("backup headroom consumed", e)
	}
	for _, id := range []string{card.SHA256, card.System.BIOS7, card.System.BIOS9, card.System.Firmware} {
		if _, ok := r.stagedDiskImage(id); !ok {
			t.Fatal("active DS image removed", id)
		}
	}
	// With system media disabled, the unused 4 KiB file can make room.
	card.System = protocol.NDSSystem{}
	diskImageSpace = func(string) (int64, bool) {
		if len(r.otherDiskImages(card.SHA256)) < 3 {
			return diskImageHeadroom + 513, true
		}
		return diskImageHeadroom, true
	}
	files, e := r.ndsFiles(t.Context(), binding)
	if e != nil {
		t.Fatal(e)
	}
	files.removeSnapshots()
	if len(r.otherDiskImages(card.SHA256)) != 2 {
		t.Fatal("did not preserve the other recent images")
	}
}
