package misterruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func corepackageDescriptor(id string, minor int64) corepackage.Descriptor {
	return corepackage.Descriptor{ABI: corepackage.Contract{ID: id, Major: 1, Minor: minor}}
}

const machineCoreData = `,"core_data":{"package_id":"PKG","core_id":"fes.pc386","layout":{"id":"fes.pc386.machine","major":1,"minor":0},"mode":"persistent","revision":"absent","game_id":"ultima-vi","machine":{"preset":3,"frequency":0,"code_profile":1,"turbo":0,"sb_base":576,"sb_irq":5,"sb_dma":1}}}`

func machineDataResponse(t *testing.T) string {
	t.Helper()
	base := fixtureLines(t, "protocol-v2.jsonl")[1]
	return strings.TrimSuffix(base, "}") + strings.Replace(machineCoreData, "PKG", fixturePackageID, 1)
}

// The runtime's pc386 record names its game and settings and has no Pong fields.
func TestMachineCoreDataDecodes(t *testing.T) {
	response, err := decodeProtocol2Response([]byte(machineDataResponse(t)))
	if err != nil {
		t.Fatal(err)
	}
	d := response.CoreData
	if d == nil || d.GameID != "ultima-vi" || d.Machine == nil || *d.Machine != (protocol.MachineSettings{Preset: 3, CodeProfile: 1, SBBase: 0x240, SBIRQ: 5, SBDMA: 1}) {
		t.Fatalf("decoded %+v", d)
	}
	for _, pair := range [][2]string{
		{`"sb_irq":5`, `"sb_irq":9`},
		{`"preset":3`, `"preset":8`},
		{`"frequency":0`, `"frequency":250,"extra":1`},
		{`"game_id":"ultima-vi"`, `"game_id":"Ultima VI"`},
		{`"id":"fes.pc386.machine"`, `"id":"fes.pong.progress"`},
		{`"mode":"persistent"`, `"mode":"volatile"`},
		{`"game_id":"ultima-vi",`, `"game_id":"ultima-vi","paddle_speed":1,`},
	} {
		if _, err := decodeProtocol2Response([]byte(strings.Replace(machineDataResponse(t), pair[0], pair[1], 1))); err == nil {
			t.Errorf("accepted %s", pair[1])
		}
	}
}

// The runtime's own pc386 response bytes (COMPONENT_FIXTURES copy) decode:
// a missing record's defaults, a stored record, and a running disk unit. The
// fourth line, an empty fixed disk, is TestPc386GoldenDiskStatuses's.
func TestRuntimePc386ResponsesDecode(t *testing.T) {
	lines := fixtureLines(t, "protocol-v2-pc386-responses.jsonl")
	if len(lines) != 4 {
		t.Fatalf("fixture has %d lines", len(lines))
	}
	layout := protocol.Pc386MachineInterface()
	for i, want := range []struct {
		revision string
		machine  protocol.MachineSettings
	}{
		{"absent", protocol.DefaultMachineSettings()},
		{strings.Repeat("b", 64), protocol.MachineSettings{Preset: 3, Frequency: 250, CodeProfile: 1, SBBase: 0x240, SBIRQ: 5, SBDMA: 1}},
	} {
		response, err := decodeProtocol2Response([]byte(lines[i]))
		if err != nil {
			t.Fatalf("line %d: %v", i+1, err)
		}
		d := response.CoreData
		if d == nil || d.CoreID != "fes.pc386" || d.Mode != "persistent" || d.Revision != want.revision || d.GameID != "ultima-vi" ||
			d.Layout == nil || *d.Layout != layout || d.Machine == nil || *d.Machine != want.machine || d.PaddleSpeed != 0 || d.BestRally != 0 || !d.Valid() {
			t.Fatalf("line %d core_data %+v", i+1, d)
		}
	}
	response, err := decodeProtocol2Response([]byte(lines[2]))
	if err != nil {
		t.Fatalf("line 3: %v", err)
	}
	if response.State != "running_development" || response.ActivePackage == nil || response.ActivePackage.PersistenceMode != "persistent" {
		t.Fatalf("line 3 active %+v", response.ActivePackage)
	}
	units := response.Capabilities.MediaUnits
	if len(units) != 1 {
		t.Fatalf("units %+v", units)
	}
	u := units[0]
	if u.Unit != 0 || u.Interface != protocol.AtaDiskInterface() || u.MinBytes != 1<<20 || u.MaxBytes != 128<<20 || u.ChunkBytes != 65536 ||
		u.State != protocol.MediaUnitReady || u.Persistence == nil || u.Persistence.GameID != "ultima-vi" || u.Persistence.BaseMediaID != strings.Repeat("c", 64) {
		t.Fatalf("ata unit %+v", u)
	}
	status := computerMediaStatus(response).CorePackage
	if got, ok := protocol.MediaUnit(status, 0); !ok || got.Interface != protocol.AtaDiskInterface() || got.CanSave() ||
		!protocol.PersistentMediaBound(status) || protocol.MediaDataBound(status) {
		t.Fatalf("status unit %+v %v", got, ok)
	}
}

// The runtime advertises fes.computer at 1.0 and 1.1; each package matches
// the entry of its own minor exactly.
func TestComputerAdvertisedAtTwoMinors(t *testing.T) {
	base := fixtureLines(t, "protocol-v2.jsonl")[1]
	computer := func(minor int) string {
		return `{"id":"fes.computer","major":1,"minor":` + string(rune('0'+minor)) + `,"interfaces":[{"id":"fes.video.fixed-720p60","major":1,"minor":0}]}`
	}
	with := func(abis ...string) string {
		return strings.Replace(base, `"abis":[`, `"abis":[`+strings.Join(abis, ",")+",", 1)
	}
	response, err := decodeProtocol2Response([]byte(with(computer(0), computer(1))))
	if err != nil {
		t.Fatal(err)
	}
	for minor := int64(0); minor <= 1; minor++ {
		abi := matchingABI(response.Capabilities, corepackageDescriptor("fes.computer", minor))
		if abi == nil || int64(abi.Minor) != minor {
			t.Fatalf("minor %d matched %+v", minor, abi)
		}
	}
	for name, line := range map[string]string{"duplicate": with(computer(1), computer(1)), "unsorted": with(computer(1), computer(0))} {
		if _, err := decodeProtocol2Response([]byte(line)); err == nil {
			t.Errorf("%s ABI list accepted", name)
		}
	}
}

func TestMachineRequestsCarryGameAndDisk(t *testing.T) {
	status := fixtureLines(t, "protocol-v2.jsonl")[1] + "\n"
	fixture := newSequenceSocketFixture(t, []string{machineDataResponse(t) + "\n", machineDataResponse(t) + "\n", status, ""})
	client := NewClient(fixture.path)
	ctx := context.Background()
	settings := protocol.MachineSettings{Preset: 3, CodeProfile: 1, SBBase: 0x240, SBIRQ: 5, SBDMA: 1}
	if _, err := client.InspectMachineCoreData(ctx, "/tmp/package", fixturePackageID, CoreDataRoot, "ultima-vi"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.UpdateMachineSettings(ctx, "/tmp/package", fixturePackageID, CoreDataRoot, "ultima-vi", "absent", settings); err != nil {
		t.Fatal(err)
	}
	disk := &ataDiskRequest{Path: DiskImageRoot + "/" + strings.Repeat("c", 64) + ".img", Size: 64 << 20, BaseMediaID: strings.Repeat("c", 64),
		DataRoot: MediaDataRoot, Cylinders: 130, Heads: 16, SectorsPerTrack: 63}
	ctxShort, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	floppies := []floppyRequest{
		{Unit: 1, Path: DiskImageRoot + "/" + strings.Repeat("d", 64) + ".img", Size: 1474560, DataRoot: MediaDataRoot, BaseMediaID: strings.Repeat("d", 64)},
		{Unit: 2, Path: DiskImageRoot + "/" + strings.Repeat("e", 64) + ".img", Size: 1228800, DataRoot: MediaDataRoot, BaseMediaID: strings.Repeat("e", 64), WriteProtected: true}}
	_, _ = client.LoadLibraryMachineCore(ctxShort, "/tmp/package", fixturePackageID, CoreDataRoot, "ultima-vi", disk, nil, floppies, nil, nil, nil, nil)
	requests := fixture.wait(t)
	if len(requests) < 4 {
		t.Fatalf("requests %v", requests)
	}
	var inspect, update, load map[string]any
	for i, target := range []*map[string]any{&inspect, &update, nil, &load} {
		if target != nil && json.Unmarshal([]byte(requests[i]), target) != nil {
			t.Fatal(requests[i])
		}
	}
	if inspect["operation"] != "inspect_core_data" || inspect["game_id"] != "ultima-vi" || inspect["data_root"] != CoreDataRoot {
		t.Fatalf("inspect %v", inspect)
	}
	machine, _ := update["machine"].(map[string]any)
	if update["operation"] != "update_core_settings" || update["game_id"] != "ultima-vi" || update["expected_revision"] != "absent" ||
		update["paddle_speed"] != nil || machine["sb_base"] != float64(0x240) || machine["sb_irq"] != float64(5) || len(machine) != 7 {
		t.Fatalf("update %v", update)
	}
	ata, _ := load["ata_disk"].(map[string]any)
	if load["operation"] != "load_library_core" || load["game_id"] != "ultima-vi" || ata["path"] != disk.Path || ata["size"] != float64(64<<20) ||
		ata["base_media_id"] != disk.BaseMediaID || ata["data_root"] != MediaDataRoot || ata["cylinders"] != float64(130) ||
		ata["heads"] != float64(16) || ata["sectors_per_track"] != float64(63) || len(ata) != 7 {
		t.Fatalf("load %v", load)
	}
	sent, _ := load["floppies"].([]any)
	a, _ := sent[0].(map[string]any)
	b, _ := sent[1].(map[string]any)
	if len(sent) != 2 || a["unit"] != float64(1) || a["size"] != float64(1474560) || a["base_media_id"] != floppies[0].BaseMediaID ||
		a["write_protected"] != nil || len(a) != 5 || b["unit"] != float64(2) || b["write_protected"] != true || len(b) != 6 {
		t.Fatalf("floppies %v", sent)
	}
	// A request the runtime would refuse is never sent.
	for _, bad := range []*ataDiskRequest{
		{Path: disk.Path, Size: 64<<20 + 1, BaseMediaID: disk.BaseMediaID, DataRoot: MediaDataRoot, Cylinders: 130, Heads: 16, SectorsPerTrack: 63},
		{Path: disk.Path, Size: 64 << 20, BaseMediaID: disk.BaseMediaID, DataRoot: MediaDataRoot, Cylinders: 131, Heads: 16, SectorsPerTrack: 63},
	} {
		if _, err := client.LoadLibraryMachineCore(ctx, "/tmp/package", fixturePackageID, CoreDataRoot, "ultima-vi", bad, nil, nil, nil, nil, nil, nil); err != errInvalidRuntimeRequest {
			t.Errorf("sent %+v: %v", bad, err)
		}
	}
	wrongDrive := floppies[:1:1]
	wrongDrive = append(wrongDrive, floppies[0])
	wrongDrive[1].Unit = 2
	for _, bad := range [][]floppyRequest{{floppies[0], floppies[0]}, wrongDrive, {floppies[0], floppies[1], floppies[1]}} {
		if _, err := client.LoadLibraryMachineCore(ctx, "/tmp/package", fixturePackageID, CoreDataRoot, "ultima-vi", nil, nil, bad, nil, nil, nil, nil); err != errInvalidRuntimeRequest {
			t.Errorf("sent %+v: %v", bad, err)
		}
	}
	for _, bad := range []*serialRequest{
		{Mode: "bogus"},
		{Mode: "off", TurboBaud: true},
		{Mode: "tcp_client", Remote: "127.0.0.1"},
		{Mode: "tcp_listen", ListenPort: 0},
	} {
		if _, err := client.LoadLibraryMachineCore(ctx, "/tmp/package", fixturePackageID, CoreDataRoot, "ultima-vi", nil, nil, nil, nil, nil, bad, nil); err != errInvalidRuntimeRequest {
			t.Errorf("sent %+v: %v", bad, err)
		}
	}
	for _, bad := range []*netRequest{
		{Mode: "bogus"},
		{Mode: "off", Mac: "02:00:00:00:00:01"},
		{Mode: "nat", Remote: "127.0.0.1:213"},
		{Mode: "ipx_client"},
		{Mode: "udp_l2", ListenPort: 3000},
	} {
		if _, err := client.LoadLibraryMachineCore(ctx, "/tmp/package", fixturePackageID, CoreDataRoot, "ultima-vi", nil, nil, nil, nil, nil, nil, bad); err != errInvalidRuntimeRequest {
			t.Errorf("sent %+v: %v", bad, err)
		}
	}
	if _, err := client.InspectMachineCoreData(ctx, "/tmp/package", fixturePackageID, CoreDataRoot, ""); err != errInvalidRuntimeRequest {
		t.Error("inspected without a game")
	}
}

func TestPcxtMachineClientAndResponseShape(t *testing.T) {
	if err := validateCoreDataShape([]byte(`{"package_id":"` + strings.Repeat("a", 64) + `","core_id":"fes.pcxt-dos","layout":{"id":"fes.pcxt.machine","major":1,"minor":0},"mode":"persistent","revision":"absent","game_id":"beast-1984","pcxt_machine":{"video_card":2,"mono_tint":1}}`)); err != nil {
		t.Fatalf("validateCoreDataShape(pcxt) = %v", err)
	}
	if err := validateCoreDataShape([]byte(`{"package_id":"` + strings.Repeat("a", 64) + `","core_id":"fes.pcxt-dos","layout":{"id":"fes.pcxt.machine","major":1,"minor":0},"mode":"persistent","revision":"absent","game_id":"beast-1984","pcxt_machine":{"video_card":2}}`)); err == nil {
		t.Fatal("accepted incomplete pcxt_machine object")
	}
	base := fixtureLines(t, "protocol-v2.jsonl")[1]
	updateLine := strings.TrimSuffix(base, "}") + `,"core_data":{"package_id":"` +
		fixturePackageID + `","core_id":"fes.pcxt-dos","layout":{"id":"fes.pcxt.machine","major":1,"minor":0},"mode":"persistent","revision":"` +
		strings.Repeat("d", 64) + `","game_id":"beast-1984","pcxt_machine":{"video_card":2,"mono_tint":2}}}`
	fixture := newSequenceSocketFixture(t, []string{updateLine + "\n"})
	client := NewClient(fixture.path)
	ctx := context.Background()
	resp, err := client.UpdatePcxtMachineSettings(ctx, "/tmp/package", fixturePackageID, CoreDataRoot, "beast-1984", "absent", protocol.PcxtMachineSettings{VideoCard: 2, MonoTint: 2})
	if err != nil || resp.CoreData == nil || resp.CoreData.PcxtMachine == nil || resp.CoreData.PcxtMachine.VideoCard != 2 || resp.CoreData.PcxtMachine.MonoTint != 2 {
		t.Fatalf("UpdatePcxtMachineSettings = %+v, %v", resp, err)
	}
	reqs := fixture.wait(t)
	var sent map[string]any
	if len(reqs) != 1 || json.Unmarshal([]byte(reqs[0]), &sent) != nil {
		t.Fatalf("requests = %v", reqs)
	}
	pcxt, _ := sent["pcxt_machine"].(map[string]any)
	if sent["operation"] != "update_core_settings" || sent["game_id"] != "beast-1984" || len(pcxt) != 2 || pcxt["video_card"] != float64(2) || pcxt["mono_tint"] != float64(2) {
		t.Fatalf("unexpected request: %s", reqs[0])
	}
	if _, err := client.UpdatePcxtMachineSettings(ctx, "/tmp/package", fixturePackageID, CoreDataRoot, "beast-1984", "absent", protocol.PcxtMachineSettings{VideoCard: 3}); err != errInvalidRuntimeRequest {
		t.Fatalf("accepted invalid pcxt settings: %v", err)
	}
}

func TestDiskImageStoreVerifiesReusesAndEvicts(t *testing.T) {
	root := filepath.Join(t.TempDir(), "disk-images")
	r := NewRuntime(nil, "", time.Millisecond, time.Second, WithDiskImageRoot(root))
	ctx := context.Background()
	image := func(fill byte) ([]byte, string) {
		data := bytes.Repeat([]byte{fill}, 1<<20)
		sum := sha256.Sum256(data)
		return data, hex.EncodeToString(sum[:])
	}
	data, sha := image(1)
	if status, err := r.DiskImage(ctx, sha); err != nil || status.Staged || status.SHA256 != sha {
		t.Fatalf("absent probe %+v %v", status, err)
	}
	if _, err := r.StageDiskImage(ctx, strings.Repeat("0", 64), int64(len(data)), bytes.NewReader(data)); err == nil || err.Code != protocol.CodeDigestMismatch {
		t.Fatalf("wrong digest staged: %v", err)
	}
	if _, err := r.StageDiskImage(ctx, sha, int64(len(data))-1, bytes.NewReader(data)); err == nil {
		t.Fatal("partial sector staged")
	}
	if status, err := r.StageDiskImage(ctx, sha, int64(len(data)), bytes.NewReader(data)); err != nil || !status.Staged || status.Size != 1<<20 {
		t.Fatalf("stage %+v %v", status, err)
	}
	if status, err := r.DiskImage(ctx, sha); err != nil || !status.Staged || status.Size != 1<<20 {
		t.Fatalf("staged probe %+v %v", status, err)
	}
	binding := &protocol.LibraryMachineBinding{GameID: "ultima-vi", Disk: &protocol.StagedDisk{SHA256: sha, Geometry: protocol.DiskGeometry{Cylinders: 2, Heads: 16, SectorsPerTrack: 63}}}
	request, apiErr := r.resolveStagedDisk(binding, protocol.AtaDiskMaxBytes)
	if apiErr != nil || request.Path != filepath.Join(root, sha+".img") || request.Size != 1<<20 || binding.Disk.Size != 1<<20 || request.DataRoot != MediaDataRoot {
		t.Fatalf("resolve %+v %v", request, apiErr)
	}
	binding.Disk.Geometry.Cylinders = 3 // 3 x 16 x 63 sectors exceed 1 MiB
	if _, apiErr := r.resolveStagedDisk(binding, protocol.AtaDiskMaxBytes); apiErr == nil {
		t.Fatal("geometry larger than the staged image admitted")
	}
	// Staging more images keeps the most recently used ones.
	hourAgo := time.Now().Add(-time.Hour)
	_ = os.Chtimes(filepath.Join(root, sha+".img"), hourAgo, hourAgo)
	var names []string
	for fill := byte(2); fill <= 6; fill++ {
		data, sha := image(fill)
		names = append(names, sha)
		if _, err := r.StageDiskImage(ctx, sha, int64(len(data)), bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Duration(10-fill) * time.Minute)
		_ = os.Chtimes(filepath.Join(root, sha+".img"), old, old)
	}
	for _, suffix := range []string{".img", ".img.chunks"} {
		if kept, _ := filepath.Glob(filepath.Join(root, "*"+suffix)); len(kept) != diskImagesKept {
			t.Fatalf("kept %d files *%s", len(kept), suffix)
		}
	}
	if _, ok := r.stagedDiskImage(names[len(names)-1]); !ok {
		t.Fatal("the image just staged was evicted")
	}
	if _, ok := r.stagedDiskImage(sha); ok {
		t.Fatal("the least recently used image was kept")
	}
}

// The runtime's de25_ata_paged_test has the same image and list.
func TestDiskImageStoreWritesTheChunkList(t *testing.T) {
	root := t.TempDir()
	r := NewRuntime(nil, "", time.Millisecond, time.Second, WithDiskImageRoot(root))
	data := make([]byte, 1<<20+512)
	for i := range data {
		data[i] = byte(i*7 + i>>9)
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	orphan := filepath.Join(root, strings.Repeat("a", 64)+".img.chunks")
	if err := os.WriteFile(orphan, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.StageDiskImage(t.Context(), sha, int64(len(data)), iotest.OneByteReader(bytes.NewReader(data))); err != nil {
		t.Fatal(err)
	}
	list, err := os.ReadFile(chunkListPath(r.diskImagePath(sha)))
	if err != nil {
		t.Fatal(err)
	}
	if got := sha256.Sum256(list); hex.EncodeToString(got[:]) != "d933af04a1a100803f134dfa9f37504b4961bbd7ad60fb3e8554c14739a980c8" {
		t.Fatalf("chunk list %x", got)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatal("a chunk list without its image was kept")
	}
	r.removeCorruptStagedDisk(&ataDiskRequest{Path: r.diskImagePath(sha), BaseMediaID: sha})
	if left, _ := os.ReadDir(root); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
}

func TestLargeStagedDiskReachesTheRuntimeRequest(t *testing.T) {
	root := t.TempDir()
	r := NewRuntime(nil, "", time.Millisecond, time.Second, WithDiskImageRoot(root))
	sha := strings.Repeat("a", 64)
	const size = 19914 * 16 * 63 * 512
	image, err := os.Create(r.diskImagePath(sha))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(image.Truncate(size), image.Close()); err != nil {
		t.Fatal(err)
	}
	machine := &protocol.LibraryMachineBinding{GameID: "game", Disk: &protocol.StagedDisk{SHA256: sha,
		Geometry: protocol.DiskGeometry{Cylinders: 19914, Heads: 16, SectorsPerTrack: 63}}}
	disk, apiErr := r.resolveStagedDisk(machine, protocol.AtaDiskLargeMaxBytes)
	if apiErr != nil || disk.Size != size || !disk.valid() {
		t.Fatalf("disk %+v %v", disk, apiErr)
	}
	if _, apiErr := r.resolveStagedDisk(machine, protocol.AtaDiskPagedMaxBytes); apiErr == nil {
		t.Fatal("a core without the large interface took the image")
	}
}

func TestDiskImagesMakeRoomByAge(t *testing.T) {
	images := []stagedImage{{size: 10}, {size: 20}, {size: 40}}
	for _, tc := range []struct {
		free, need int64
		want       int
	}{{50, 50, 3}, {50, 51, 2}, {50, 90, 2}, {50, 91, 1}, {50, 120, 0}, {50, 121, -1}} {
		if got := imagesThatFit(images, tc.free, tc.need); got != tc.want {
			t.Fatalf("free %d need %d keeps %d, want %d", tc.free, tc.need, got, tc.want)
		}
	}
}

// The running core keeps its image open, so removing it frees nothing: the
// upload is refused before it starts, not when the card is full.
func TestDiskImageStagingMeasuresTheSpaceItMade(t *testing.T) {
	r := NewRuntime(nil, "", time.Millisecond, time.Second, WithDiskImageRoot(t.TempDir()))
	stage := func(fill byte) *protocol.APIError {
		data := bytes.Repeat([]byte{fill}, 1<<20)
		sum := sha256.Sum256(data)
		_, err := r.StageDiskImage(context.Background(), hex.EncodeToString(sum[:]), int64(len(data)), bytes.NewReader(data))
		return err
	}
	if err := stage(1); err != nil {
		t.Fatal(err)
	}
	measure := diskImageSpace
	defer func() { diskImageSpace = measure }()
	diskImageSpace = func(string) (int64, bool) { return diskImageHeadroom, true }
	if err := stage(2); err == nil || err.Code != protocol.CodeCacheFull {
		t.Fatalf("staged on a full card: %v", err)
	}
}

func TestStagedFloppiesResolveFromTheKitStore(t *testing.T) {
	root := filepath.Join(t.TempDir(), "disk-images")
	r := NewRuntime(nil, "", time.Millisecond, time.Second, WithDiskImageRoot(root))
	ctx := context.Background()
	stage := func(size int, fill byte) string {
		data := bytes.Repeat([]byte{fill}, size)
		sum := sha256.Sum256(data)
		sha := hex.EncodeToString(sum[:])
		if _, err := r.StageDiskImage(ctx, sha, int64(size), bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
		return sha
	}
	a, b := stage(1474560, 1), stage(1228800, 2)
	machine := &protocol.LibraryMachineBinding{GameID: "msdos-622", Floppies: []protocol.StagedFloppy{
		{Unit: protocol.PcFloppyUnitA, SHA256: a}, {Unit: protocol.PcFloppyUnitB, SHA256: b, WriteProtected: true}}}
	requests, err := r.resolveStagedFloppies(machine, protocol.PcDisks)
	if err != nil || len(requests) != 2 || requests[0].Path != r.diskImagePath(a) || requests[0].Size != 1474560 ||
		requests[0].DataRoot != MediaDataRoot || requests[1].Unit != 2 || !requests[1].WriteProtected || !requests[1].valid() {
		t.Fatal(requests, err)
	}
	// Formats under the hard disk's 1 MiB minimum stage and resolve too.
	small := &protocol.LibraryMachineBinding{GameID: "msdos-622", Floppies: []protocol.StagedFloppy{
		{Unit: protocol.PcFloppyUnitA, SHA256: stage(737280, 3)}, {Unit: protocol.PcFloppyUnitB, SHA256: stage(368640, 4)}}}
	if requests, err := r.resolveStagedFloppies(small, protocol.PcDisks); err != nil || len(requests) != 2 ||
		requests[0].Size != 737280 || requests[1].Size != 368640 {
		t.Fatal(requests, err)
	}
	// A floppy-sized image is still no hard disk.
	if _, err := r.resolveStagedDisk(&protocol.LibraryMachineBinding{GameID: "msdos-622",
		Disk: &protocol.StagedDisk{SHA256: a}}, protocol.AtaDiskMaxBytes); err == nil {
		t.Fatal("floppy-sized hard disk resolved")
	}
	// A: cannot read the 1.2M disk, and an unstaged disk is refused.
	wrong := &protocol.LibraryMachineBinding{GameID: "msdos-622", Floppies: []protocol.StagedFloppy{{Unit: protocol.PcFloppyUnitA, SHA256: b}}}
	if _, err := r.resolveStagedFloppies(wrong, protocol.PcDisks); err == nil || !strings.Contains(err.Message, "put it in B:") {
		t.Fatal(err)
	}
	absent := &protocol.LibraryMachineBinding{GameID: "msdos-622", Floppies: []protocol.StagedFloppy{{Unit: protocol.PcFloppyUnitA, SHA256: strings.Repeat("9", 64)}}}
	if _, err := r.resolveStagedFloppies(absent, protocol.PcDisks); err == nil {
		t.Fatal("unstaged floppy resolved")
	}
	// An Amiga's drives both read an ADF and no PC disk, and a PC's read no ADF.
	adf := stage(int(protocol.AdfBytes), 5)
	amiga := &protocol.LibraryMachineBinding{GameID: "workbench", Floppies: []protocol.StagedFloppy{{Unit: protocol.PcFloppyUnitB, SHA256: adf}}}
	if requests, err := r.resolveStagedFloppies(amiga, protocol.AdfDisks); err != nil || len(requests) != 1 || !requests[0].valid() {
		t.Fatal(requests, err)
	}
	if _, err := r.resolveStagedFloppies(amiga, protocol.PcDisks); err == nil {
		t.Fatal("ADF resolved for a PC drive")
	}
	if _, err := r.resolveStagedFloppies(small, protocol.AdfDisks); err == nil {
		t.Fatal("PC disk resolved for an Amiga drive")
	}
	// A staged copy that no longer matches its digest is removed.
	if err := os.WriteFile(r.diskImagePath(a), bytes.Repeat([]byte{9}, 1474560), 0o600); err != nil {
		t.Fatal(err)
	}
	corrupt := &protocol.LibraryMachineBinding{GameID: "msdos-622", Floppies: []protocol.StagedFloppy{{Unit: protocol.PcFloppyUnitA, SHA256: a}}}
	if _, err := r.resolveStagedFloppies(corrupt, protocol.PcDisks); err == nil || err.Message != protocol.StagedFloppyCorruptMessage {
		t.Fatal(err)
	}
	if _, staged := r.stagedDiskImage(a); staged {
		t.Fatal("corrupt floppy kept")
	}
}

func TestStageWriterFlushesPeriodicallyAndRecordsSyncErrors(t *testing.T) {
	var buf bytes.Buffer
	syncs := 0
	w := &stageWriter{
		Writer:    &buf,
		syncEvery: 1024,
		sync: func() error {
			syncs++
			return nil
		},
	}
	chunk := bytes.Repeat([]byte("a"), 600)
	for i := 0; i < 4; i++ {
		if _, err := w.Write(chunk); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	if syncs != 2 || buf.Len() != 2400 || w.err != nil {
		t.Fatalf("syncs=%d len=%d err=%v, want syncs=2 len=2400 err=nil", syncs, buf.Len(), w.err)
	}
	wantErr := errors.New("sd sync failed")
	failing := &stageWriter{
		Writer:    &buf,
		syncEvery: 512,
		sync:      func() error { return wantErr },
	}
	if _, err := failing.Write(chunk); !errors.Is(err, wantErr) || !errors.Is(failing.err, wantErr) {
		t.Fatalf("failing sync returned %v / recorded %v, want %v", err, failing.err, wantErr)
	}
}
