package fogcastcli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestChangeTapeAndEjectTapeCommands(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	mediaID := strings.Repeat("b", 64)
	var posts []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/session":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "host-one", "target": "dev", "target_id": "", "state": "active", "execution": "fpga_development",
				"core_package": map[string]any{
					"package_id": pkg, "generation": 9,
					"abi":               map[string]any{"id": "fes.simple-computer", "major": 1, "minor": 0},
					"active_interfaces": []map[string]any{{"id": "fes.media.blob", "major": 1, "minor": 0}},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/session/live-media":
			posts = append(posts, "change")
			if r.Header.Get("X-FogCast-Session-ID") != "host-one" || r.Header.Get("X-FogCast-Package-ID") != pkg ||
				r.Header.Get("X-FogCast-Core-Generation") != "9" || r.Header.Get("Content-Type") != "application/json" {
				t.Fatalf("headers=%v", r.Header)
			}
			var body protocol.LiveMediaRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Unit == nil || *body.Unit != 0 || body.MediaID != mediaID || body.Name != "tape.p" {
				t.Fatalf("body=%+v err=%v", body, err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "host-one", "target": "dev", "state": "active", "execution": "fpga_development",
				"core_package": map[string]any{
					"package_id": pkg, "generation": 9,
					"abi":               map[string]any{"id": "fes.simple-computer", "major": 1, "minor": 0},
					"active_interfaces": []map[string]any{{"id": "fes.media.blob", "major": 1, "minor": 0}},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/session/live-media/clear":
			posts = append(posts, "clear")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "host-one", "target": "dev", "state": "active", "execution": "fpga_development",
				"core_package": map[string]any{
					"package_id": pkg, "generation": 9,
					"abi":               map[string]any{"id": "fes.simple-computer", "major": 1, "minor": 0},
					"active_interfaces": []map[string]any{{"id": "fes.media.blob", "major": 1, "minor": 0}},
				},
			})
		default:
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	result := runLiveMediaCommand(context.Background(), server.URL, []string{"change-tape", mediaID})
	if result.err != nil || result.exit != 0 {
		t.Fatalf("change-tape: %+v", result.err)
	}
	result = runLiveMediaCommand(context.Background(), server.URL, []string{"eject-tape"})
	if result.err != nil || result.exit != 0 {
		t.Fatalf("eject-tape: %+v", result.err)
	}
	if len(posts) != 2 || posts[0] != "change" || posts[1] != "clear" {
		t.Fatalf("posts=%v", posts)
	}
}

func TestChangeTapeAdmitsNativeComputerZx81Tape(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	mediaID := strings.Repeat("b", 64)
	posts := 0
	session := map[string]any{
		"id": "host-one", "target": "dev", "state": "active", "execution": "fpga_native",
		"core_package": map[string]any{
			"package_id": pkg, "generation": 4,
			"abi":               map[string]any{"id": "fes.computer", "major": 1, "minor": 0},
			"active_interfaces": []map[string]any{{"id": "fes.media.zx81-tape", "major": 1, "minor": 0}},
			"media_units": []map[string]any{{"unit": 0, "interface": map[string]any{"id": "fes.media.zx81-tape", "major": 1, "minor": 0},
				"min_bytes": 1, "max_bytes": 16384, "chunk_bytes": 512, "state": "empty"}},
		},
	}
	prev := mutationHTTPClient
	t.Cleanup(func() { mutationHTTPClient = prev })
	mutationHTTPClient = func() *http.Client {
		return &http.Client{CheckRedirect: refuseRedirect, Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			req.Header.Set("X-Test-Mutation", "1")
			return http.DefaultTransport.RoundTrip(req)
		})}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/session":
			if r.Header.Get("X-Test-Mutation") != "" {
				t.Error("session read used the mutation client")
			}
			_ = json.NewEncoder(w).Encode(session)
		case r.Method == http.MethodPost && (r.URL.Path == "/api/v1/session/live-media" || r.URL.Path == "/api/v1/session/live-media/clear"):
			posts++
			if r.Header.Get("X-Test-Mutation") != "1" {
				t.Error("tape mutation used the 30s session client")
			}
			if r.Header.Get("X-FogCast-Package-ID") != pkg || r.Header.Get("X-FogCast-Core-Generation") != "4" {
				t.Fatalf("headers=%v", r.Header)
			}
			_ = json.NewEncoder(w).Encode(session)
		default:
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	result := runLiveMediaCommand(context.Background(), server.URL, []string{"change-tape", mediaID})
	if result.err != nil || result.exit != 0 || posts != 1 {
		t.Fatalf("change-tape posts=%d err=%v", posts, result.err)
	}
	result = runLiveMediaCommand(context.Background(), server.URL, []string{"eject-tape"})
	if result.err != nil || result.exit != 0 || posts != 2 {
		t.Fatalf("eject-tape posts=%d err=%v", posts, result.err)
	}
	if hostJSONClient().Timeout != 30*time.Second || prev().Timeout != 0 {
		t.Fatal("tape session reads stay on the 30s client; mutations match the host insertion budget")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestChangeTapePathRequiresPExtension(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "game.tzx")
	if err := os.WriteFile(bad, []byte{1, 2, 3}, 0600); err != nil {
		t.Fatal(err)
	}
	result := runLiveMediaCommand(context.Background(), "http://127.0.0.1:9", []string{"change-tape", bad})
	if result.err == nil {
		t.Fatal("non-.p path accepted")
	}
}

// Library launches of fes.computer run as native play; development loads
// stay accepted.
func TestChangeDiskImportsExactImageAndEjectDiskClears(t *testing.T) {
	for _, execution := range []string{"fpga_native", "fpga_development"} {
		for _, disk := range []struct {
			iface, name string
			size        int64
		}{{protocol.Apple2FloppyInterface().ID, "dos33.dsk", protocol.Apple2FloppyBytes},
			{protocol.C64DiskInterface().ID, "work.d64", protocol.C64DiskBytes},
			{protocol.AtariStFloppyInterface().ID, "desktop.st", protocol.AtariStFloppyBytes},
			{protocol.PcxtFloppyInterface().ID, "dos.img", protocol.PcxtFloppyBytes}} {
			t.Run(execution+"/"+disk.name, func(t *testing.T) { testChangeAndEjectDisk(t, execution, disk.iface, disk.size, disk.name) })
		}
	}
	if hostMutationClient().Timeout != 0 {
		t.Fatal("disk mutations must not use the short host client timeout")
	}
}

func testChangeAndEjectDisk(t *testing.T, execution, iface string, size int64, name string) {
	t.Helper()
	pkg := strings.Repeat("a", 64)
	mediaID := strings.Repeat("c", 64)
	session := func() map[string]any {
		minor := 0
		if iface == protocol.PcxtFloppyInterface().ID {
			minor = 1
		}
		return map[string]any{
			"id": "host-one", "target": "dev", "state": "active", "execution": execution,
			"core_package": map[string]any{
				"package_id": pkg, "generation": 3,
				"abi":               map[string]any{"id": "fes.computer", "major": 1, "minor": minor},
				"active_interfaces": []map[string]any{{"id": "fes.keyboard.hid", "major": 1, "minor": 0}, {"id": iface, "major": 1, "minor": 0}},
				"media_units": []map[string]any{{"unit": 0, "interface": map[string]any{"id": iface, "major": 1, "minor": 0},
					"min_bytes": size, "max_bytes": size, "chunk_bytes": 512, "state": "empty"}},
			},
		}
	}
	var posts []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/core-media":
			if r.ContentLength != size {
				t.Fatalf("import size %d", r.ContentLength)
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"media_id": mediaID, "size": size})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/session":
			_ = json.NewEncoder(w).Encode(session())
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/session/live-media":
			posts = append(posts, "change")
			var body protocol.LiveMediaRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Unit == nil || *body.Unit != 0 || body.MediaID != mediaID || body.Name != name ||
				r.Header.Get("X-FogCast-Core-Generation") != "3" {
				t.Fatalf("body=%+v err=%v headers=%v", body, err, r.Header)
			}
			_ = json.NewEncoder(w).Encode(session())
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/session/live-media/clear":
			posts = append(posts, "clear")
			_ = json.NewEncoder(w).Encode(session())
		default:
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	disk := filepath.Join(dir, name)
	if err := os.WriteFile(disk, make([]byte, int(size)), 0600); err != nil {
		t.Fatal(err)
	}
	if result := runLiveMediaCommand(context.Background(), server.URL, []string{"change-disk", disk}); result.err != nil {
		t.Fatalf("change-disk: %v", result.err)
	}
	if result := runLiveMediaCommand(context.Background(), server.URL, []string{"eject-disk"}); result.err != nil {
		t.Fatalf("eject-disk: %v", result.err)
	}
	if len(posts) != 2 || posts[0] != "change" || posts[1] != "clear" {
		t.Fatalf("posts=%v", posts)
	}
	short := filepath.Join(dir, "short"+filepath.Ext(name))
	if err := os.WriteFile(short, make([]byte, 1024), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{short, filepath.Join(dir, "prodos.po")} {
		if result := runLiveMediaCommand(context.Background(), server.URL, []string{"change-disk", path}); result.err == nil {
			t.Fatalf("%s accepted", path)
		}
	}
	// A tape command refuses a disk-only session before posting.
	if result := runLiveMediaCommand(context.Background(), server.URL, []string{"eject-tape"}); result.err == nil || len(posts) != 2 {
		t.Fatalf("tape eject posted to a disk session: %v", result.err)
	}
}

func TestC64CassetteUsesUnitOneAlongsideDriveEight(t *testing.T) {
	pkg, media := strings.Repeat("a", 64), strings.Repeat("b", 64)
	tap := []byte("C64-TAPE-RAW\001\000\000\000\001\000\000\000\056")
	p := &protocol.CorePackageStatus{CoreID: "fes.c64", PackageID: pkg, Generation: 7,
		ABI:              protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1, Minor: 1},
		ActiveInterfaces: []protocol.RuntimeInterface{{ID: protocol.C64DiskInterface().ID, Major: 1}, {ID: protocol.C64TapeInterface().ID, Major: 1}},
		MediaUnits: []protocol.MediaUnitStatus{
			{Unit: 0, Interface: protocol.C64DiskInterface(), MinBytes: uint32(protocol.C64DiskBytes), MaxBytes: uint32(protocol.C64DiskBytes), ChunkBytes: 512, State: protocol.MediaUnitReady},
			{Unit: 1, Interface: protocol.C64TapeInterface(), MinBytes: uint32(protocol.C64TapeMinBytes), MaxBytes: uint32(protocol.C64TapeMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitEmpty},
		}}
	session := map[string]any{"id": "host-one", "target": "dev", "state": "active", "execution": "fpga_native", "core_package": p}
	var operations []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/session":
		case "/api/v1/core-media":
			operations = append(operations, "import")
			if r.ContentLength != int64(len(tap)) {
				t.Errorf("upload size %d", r.ContentLength)
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"media_id": media, "size": len(tap)})
			return
		case "/api/v1/session/live-media", "/api/v1/session/live-media/clear":
			var body protocol.LiveMediaRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Unit == nil || *body.Unit != 1 || r.Header.Get("X-FogCast-Core-Generation") != "7" {
				t.Errorf("cassette body=%+v err=%v", body, err)
			}
			if strings.HasSuffix(r.URL.Path, "/clear") {
				operations = append(operations, "eject")
				p.MediaUnits[1].State = protocol.MediaUnitEmpty
			} else {
				operations = append(operations, "play")
				if body.MediaID != media || body.Name != "test.TAP" {
					t.Errorf("name or identity lost: %v", body)
				}
				p.MediaUnits[1].State = protocol.MediaUnitReady
			}
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(session)
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "test.TAP")
	for _, bad := range []bool{true, false} {
		data := append([]byte(nil), tap...)
		if bad {
			data[len(data)-1] = 0
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		res := runLiveMediaCommand(context.Background(), server.URL, []string{"change-cassette", path})
		if (res.err != nil) != bad {
			t.Fatalf("truncated=%v error=%v", bad, res.err)
		}
	}
	if res := runLiveMediaCommand(context.Background(), server.URL, []string{"eject-cassette"}); res.err != nil {
		t.Fatal(res.err)
	}
	if strings.Join(operations, ",") != "import,play,eject" {
		t.Fatal(operations)
	}
}

func TestChangeDiskDigestUsesTheActiveDisk(t *testing.T) {
	for _, tc := range []struct {
		iface, name string
		size        int64
	}{
		{"fes.media.apple2-floppy", "disk.dsk", protocol.Apple2FloppyBytes},
		{"fes.media.c64-disk", "disk.d64", protocol.C64DiskBytes},
		{"fes.media.atari-st-floppy", "disk.st", protocol.AtariStFloppyBytes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mediaID := strings.Repeat("d", 64)
			var got string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				session := map[string]any{
					"id": "host-one", "target": "dev", "state": "active", "execution": "fpga_native",
					"core_package": map[string]any{
						"package_id": strings.Repeat("a", 64), "generation": 3,
						"abi":               map[string]any{"id": "fes.computer", "major": 1, "minor": 0},
						"active_interfaces": []map[string]any{{"id": tc.iface, "major": 1, "minor": 0}},
						"media_units": []map[string]any{{"unit": 0, "interface": map[string]any{"id": tc.iface, "major": 1, "minor": 0},
							"min_bytes": tc.size, "max_bytes": tc.size, "chunk_bytes": 512, "state": "empty"}},
					},
				}
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/session":
					_ = json.NewEncoder(w).Encode(session)
				case r.Method == http.MethodPost && r.URL.Path == "/api/v1/session/live-media":
					var body protocol.LiveMediaRequest
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Fatal(err)
					}
					got = body.Name
					if body.Unit == nil || *body.Unit != 0 || body.MediaID != mediaID {
						t.Fatalf("body %+v", body)
					}
					_ = json.NewEncoder(w).Encode(session)
				default:
					t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
				}
			}))
			defer server.Close()
			if result := runLiveMediaCommand(context.Background(), server.URL, []string{"change-disk", mediaID}); result.err != nil {
				t.Fatal(result.err)
			}
			if got != tc.name {
				t.Fatalf("name %q", got)
			}
		})
	}
}

// A running Spectrum's disk is unit 1, beside the cassette on unit 0. #2367:
// change-disk refused every such session as BUSY before posting.
func TestChangeDiskInsertsASpectrumDisk(t *testing.T) {
	for _, drive := range []struct {
		system, file, digestName string
		size                     int64
	}{{protocol.SpectrumDiskPlus3InterfaceID, "blank.dsk", "disk.dsk", 92416},
		{protocol.SpectrumDiskTrdosInterfaceID, "blank.trd", "disk.trd", 655360},
		{protocol.SpectrumDiskTrdosInterfaceID, "game.scl", "disk.trd", 2304}} {
		t.Run(drive.file, func(t *testing.T) { testChangeSpectrumDisk(t, drive.system, drive.file, drive.digestName, drive.size) })
	}
}

func testChangeSpectrumDisk(t *testing.T, system, file, digestName string, size int64) {
	t.Helper()
	pkg := strings.Repeat("a", 64)
	mediaID := strings.Repeat("c", 64)
	tape, disk := protocol.SpectrumTapeInterface(), protocol.SpectrumDiskInterface()
	session := map[string]any{
		"id": "host-one", "target": "dev", "state": "active", "execution": "fpga_native",
		"core_package": map[string]any{
			"package_id": pkg, "generation": 3,
			"abi": map[string]any{"id": "fes.computer", "major": 1, "minor": 0},
			"active_interfaces": []map[string]any{{"id": "fes.keyboard.hid", "major": 1, "minor": 0},
				{"id": tape.ID, "major": tape.Major, "minor": tape.Minor}, {"id": disk.ID, "major": disk.Major, "minor": disk.Minor},
				{"id": system, "major": 1, "minor": 0}},
			"media_units": []map[string]any{
				{"unit": protocol.SpectrumTapeUnit, "interface": map[string]any{"id": tape.ID, "major": tape.Major, "minor": tape.Minor},
					"min_bytes": 1, "max_bytes": protocol.SpectrumTapeMaxBytes, "chunk_bytes": 512, "state": "empty"},
				{"unit": protocol.SpectrumDiskUnit, "interface": map[string]any{"id": disk.ID, "major": disk.Major, "minor": disk.Minor},
					"min_bytes": protocol.SpectrumDiskMinBytes, "max_bytes": protocol.SpectrumDiskMaxBytes, "chunk_bytes": 512, "state": "empty"}},
		},
	}
	var names []string
	var clears int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/core-media":
			if r.ContentLength != size {
				t.Fatalf("import size %d", r.ContentLength)
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"media_id": mediaID, "size": size})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/session":
			_ = json.NewEncoder(w).Encode(session)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/session/live-media":
			var body protocol.LiveMediaRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Unit == nil || *body.Unit != protocol.SpectrumDiskUnit || body.MediaID != mediaID {
				t.Fatalf("body=%+v err=%v", body, err)
			}
			names = append(names, body.Name)
			_ = json.NewEncoder(w).Encode(session)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/session/live-media/clear":
			var body protocol.LiveMediaClearRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Unit == nil || *body.Unit != protocol.SpectrumDiskUnit {
				t.Fatalf("clear body=%+v err=%v", body, err)
			}
			clears++
			_ = json.NewEncoder(w).Encode(session)
		default:
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, file)
	if err := os.WriteFile(path, make([]byte, int(size)), 0600); err != nil {
		t.Fatal(err)
	}
	if result := runLiveMediaCommand(context.Background(), server.URL, []string{"change-disk", path}); result.err != nil {
		t.Fatalf("change-disk %s: %v", file, result.err)
	}
	if result := runLiveMediaCommand(context.Background(), server.URL, []string{"change-disk", mediaID}); result.err != nil {
		t.Fatalf("change-disk digest: %v", result.err)
	}
	if len(names) != 2 || names[0] != file || names[1] != digestName {
		t.Fatalf("names=%v", names)
	}
	// Images over the host's conversion limit are refused before import.
	huge := filepath.Join(dir, "huge"+filepath.Ext(file))
	if err := os.WriteFile(huge, make([]byte, int(protocol.SpectrumDiskImageMaxBytes)+1), 0600); err != nil {
		t.Fatal(err)
	}
	if result := runLiveMediaCommand(context.Background(), server.URL, []string{"change-disk", huge}); result.err == nil || len(names) != 2 {
		t.Fatalf("oversized image posted: %v", result.err)
	}
	// Clear now targets unit 1 explicitly, so eject-disk succeeds on Spectrum disk units.
	if result := runLiveMediaCommand(context.Background(), server.URL, []string{"eject-disk"}); result.err != nil || clears != 1 {
		t.Fatalf("eject-disk on Spectrum session failed: err=%v clears=%d", result.err, clears)
	}
}
