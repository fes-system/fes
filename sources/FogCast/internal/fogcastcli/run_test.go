package fogcastcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeService struct {
	scanReport   catalog.ScanReport
	games        []catalog.Game
	health       protocol.Health
	err          error
	closeErr     error
	searchQuery  string
	closeCalls   int
	operationCtx context.Context
	operation    func(context.Context)
}

func (f *fakeService) Scan(ctx context.Context) (catalog.ScanReport, error) {
	f.operationCtx = ctx
	return f.scanReport, f.err
}

func (f *fakeService) Games(ctx context.Context) ([]catalog.Game, error) {
	f.operationCtx = ctx
	if f.operation != nil {
		f.operation(ctx)
	}
	return f.games, f.err
}

func (f *fakeService) Search(ctx context.Context, query string) ([]catalog.Game, error) {
	f.operationCtx = ctx
	f.searchQuery = query
	return f.games, f.err
}

func (f *fakeService) Health(ctx context.Context) (protocol.Health, error) {
	f.operationCtx = ctx
	return f.health, f.err
}

func (f *fakeService) Close() error {
	f.closeCalls++
	return f.closeErr
}

func (f *fakeService) SyncFacets(ctx context.Context) (int, error) {
	f.operationCtx = ctx
	return 0, f.err
}

func TestRunAcceptsEveryCommandAndRejectsEveryWrongArityBeforeOpen(t *testing.T) {
	valid := [][]string{
		{"scan"}, {"games"}, {"search", "literal"},
		{"health"}, {"facets-sync"},
	}
	for _, args := range valid {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			service := &fakeService{health: protocol.Health{Ready: true}}
			exit := Run(context.Background(), args, io.Discard, io.Discard, func(context.Context, fogcast.Paths) (Service, error) {
				return service, nil
			})
			if exit != 0 || service.closeCalls != 1 {
				t.Fatalf("args=%q exit=%d close calls=%d", args, exit, service.closeCalls)
			}
		})
	}

	invalid := [][]string{
		nil, {"unknown"}, {"scan", "extra"}, {"games", "extra"}, {"search"}, {"search", "one", "two"},
		{"launch"}, {"launch", "one", "two"}, {"health", "extra"}, {"status", "extra"}, {"stop", "extra"},
	}
	for index, args := range invalid {
		t.Run(string(rune('a'+index)), func(t *testing.T) {
			opened := false
			var stderr bytes.Buffer
			exit := Run(context.Background(), args, io.Discard, &stderr, func(context.Context, fogcast.Paths) (Service, error) {
				opened = true
				return &fakeService{}, nil
			})
			if exit != 2 || opened || stderr.String() != usageText {
				t.Fatalf("args=%q exit=%d opened=%v stderr=%q", args, exit, opened, stderr.String())
			}
		})
	}
}

func TestCoreInspectIsLocalAndReportsClosedIdentity(t *testing.T) {
	path := writeCLIPackage(t, false)
	opened := false
	var stdout, stderr bytes.Buffer
	exit := Run(context.Background(), []string{"--json", "core-inspect", path}, &stdout, &stderr, func(context.Context, fogcast.Paths) (Service, error) {
		opened = true
		return &fakeService{}, nil
	})
	if exit != 0 || opened || stderr.Len() != 0 ||
		!strings.Contains(stdout.String(), `"package_id":"`) ||
		!strings.Contains(stdout.String(), `"id":"fes.simple-game"`) ||
		!strings.Contains(stdout.String(), `"repository":"https://example.invalid/fes-pong"`) {
		t.Fatalf("exit=%d opened=%v stdout=%s stderr=%s", exit, opened, stdout.String(), stderr.String())
	}
}

func TestCoreLoadUsesPersistentHostSessionAPIAndLeavesOwnershipActive(t *testing.T) {
	path := writeCLIPackage(t, true)
	inspection, err := corepackage.InspectPackage(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var active, inputAttached bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/session/development-core":
			body, _ := io.ReadAll(r.Body)
			if !bytes.Equal(body, data) {
				t.Errorf("uploaded body differs from inspected archive")
			}
			active, inputAttached = true, true
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"state":"active","execution":"fpga_development","input":{"state":"attached","ready":true},"core_package":{"package_id":%q,"generation":4,"abi":{"id":"fes.simple-game","major":1,"minor":0},"build_id":"0123456789abcdef0123456789abcdef","active_interfaces":[{"id":"fes.gamepad","major":1,"minor":0},{"id":"fes.video.fixed-720p60","major":1,"minor":0}],"gamepad":true}}`, inspection.PackageID)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/session":
			fmt.Fprintf(w, `{"active":%t,"input_attached":%t}`, active, inputAttached)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	opened := false
	var stdout, stderr bytes.Buffer
	exit := Run(context.Background(), []string{"--json", "--api", server.URL, "core-load", path}, &stdout, &stderr, func(context.Context, fogcast.Paths) (Service, error) {
		opened = true
		return &fakeService{}, nil
	})
	if exit != 0 || stderr.Len() != 0 || opened || !active || !inputAttached ||
		!strings.Contains(stdout.String(), `"package_id":"`+inspection.PackageID+`"`) ||
		!strings.Contains(stdout.String(), `"build_id":"0123456789abcdef0123456789abcdef"`) {
		t.Fatalf("exit=%d opened=%v active=%v input=%v stdout=%s stderr=%s", exit, opened, active, inputAttached, stdout.String(), stderr.String())
	}
}

func TestCoreLoadRejectsContradictoryHostPackageStatus(t *testing.T) {
	path := writeCLIPackage(t, true)
	inspection, err := corepackage.InspectPackage(path)
	if err != nil {
		t.Fatal(err)
	}
	valid := fmt.Sprintf(`{"state":"active","execution":"fpga_development","core_package":{"package_id":%q,"generation":4,"abi":{"id":"fes.simple-game","major":1,"minor":0},"build_id":"0123456789abcdef0123456789abcdef","active_interfaces":[{"id":"fes.gamepad","major":1,"minor":0},{"id":"fes.video.fixed-720p60","major":1,"minor":0}],"gamepad":true}}`, inspection.PackageID)
	for name, body := range map[string]string{
		"abi":          strings.Replace(valid, `"id":"fes.simple-game"`, `"id":"other.abi"`, 1),
		"build":        strings.Replace(valid, `"build_id":"0123456789abcdef0123456789abcdef"`, `"build_id":"ffffffffffffffffffffffffffffffff"`, 1),
		"generation":   strings.Replace(valid, `"generation":4`, `"generation":0`, 1),
		"capabilities": strings.Replace(valid, `[{"id":"fes.gamepad","major":1,"minor":0},{"id":"fes.video.fixed-720p60","major":1,"minor":0}]`, `[]`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, body)
			}))
			defer server.Close()
			var stdout, stderr bytes.Buffer
			if exit := Run(context.Background(), []string{"--json", "--api", server.URL, "core-load", path}, &stdout, &stderr, nil); exit != 1 ||
				!strings.Contains(stdout.String(), `"phase":"recovery"`) {
				t.Fatalf("exit=%d stdout=%s stderr=%s", exit, stdout.String(), stderr.String())
			}
		})
	}
}

func TestCoreLoadReportsFailurePhaseInJSONAndHumanOutput(t *testing.T) {
	path := writeCLIPackage(t, true)
	for _, jsonOutput := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"code":"CORE_TIMEOUT","message":"private","phase":"programming"}}`)
		}))
		args := []string{"--api", server.URL, "core-load", path}
		if jsonOutput {
			args = append([]string{"--json"}, args...)
		}
		var stdout, stderr bytes.Buffer
		if exit := Run(context.Background(), args, &stdout, &stderr, nil); exit != 1 {
			t.Fatalf("json=%v exit=%d", jsonOutput, exit)
		}
		server.Close()
		output := stdout.String() + stderr.String()
		if !strings.Contains(output, "programming") || strings.Contains(output, "private") {
			t.Fatalf("json=%v output=%q", jsonOutput, output)
		}
	}
}

func TestCoreLoadPreservesUnsupportedCompatibilityError(t *testing.T) {
	path := writeCLIPackage(t, true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/session/development-core" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"error":{"code":"UNSUPPORTED_OPERATION","message":"private target path and credential","phase":"compatibility"}}`)
	}))
	defer server.Close()
	for _, jsonOutput := range []bool{false, true} {
		args := []string{"--api", server.URL, "core-load", path}
		if jsonOutput {
			args = append([]string{"--json"}, args...)
		}
		var stdout, stderr bytes.Buffer
		if exit := Run(context.Background(), args, &stdout, &stderr, nil); exit != 1 {
			t.Fatalf("json=%v exit=%d", jsonOutput, exit)
		}
		output := stdout.String() + stderr.String()
		if !strings.Contains(output, "UNSUPPORTED_OPERATION") || !strings.Contains(output, "compatibility") || strings.Contains(output, "private") || strings.Contains(output, "credential") {
			t.Fatalf("json=%v output=%q", jsonOutput, output)
		}
	}
}

func TestCoreAPIOriginPrecedenceAndValidation(t *testing.T) {
	t.Setenv("FOGCAST_API", "https://env.example:8443")
	for _, test := range []struct {
		flag string
		want string
	}{
		{"https://flag.example:9443", "https://flag.example:9443"},
		{"", "https://env.example:8443"},
	} {
		got, err := coreAPIOrigin(test.flag)
		if err != nil || got != test.want {
			t.Fatalf("flag=%q got=%q err=%v", test.flag, got, err)
		}
	}
	for _, invalid := range []string{"ftp://example.test", "https://", "https://user@example.test", "https://example.test/path", "https://example.test?q=1", "https://example.test#fragment"} {
		if _, err := validateCoreAPIOrigin(invalid); err == nil {
			t.Errorf("accepted invalid API origin %q", invalid)
		}
	}
}

func TestOpenedCoreArchiveSnapshotSurvivesPathReplacement(t *testing.T) {
	path := writeCLIPackage(t, true)
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := os.WriteFile(path+".replacement", []byte("different"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".replacement", path); err != nil {
		t.Fatal(err)
	}
	snapshot, err := snapshotOpenedCoreArchive(file, before)
	if err != nil || !bytes.Equal(snapshot.data, want) || snapshot.inspection.PackageID == "" {
		t.Fatalf("snapshot err=%v bytes=%d want=%d inspection=%+v", err, len(snapshot.data), len(want), snapshot.inspection)
	}
}

func writeCLIPackage(t *testing.T, archive bool) string {
	t.Helper()
	manifest, err := os.ReadFile(filepath.Join("..", "..", "corepackage", "testdata", "core-bundle-v2", "manifests", "valid-basic.toml"))
	if err != nil {
		t.Fatal(err)
	}
	payload, err := os.ReadFile(filepath.Join("..", "..", "corepackage", "testdata", "core-bundle-v2", "payloads", "fes-fixture.rbf"))
	if err != nil {
		t.Fatal(err)
	}
	if !archive {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "manifest.toml"), manifest, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "core.rbf"), payload, 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	path := filepath.Join(t.TempDir(), "fixture.fcore")
	var archiveBytes bytes.Buffer
	for _, entry := range []struct {
		name string
		data []byte
	}{{"manifest.toml", manifest}, {"core.rbf", payload}} {
		archiveBytes.Write(cliCanonicalHeader(entry.name, int64(len(entry.data))))
		archiveBytes.Write(entry.data)
		archiveBytes.Write(make([]byte, (512-len(entry.data)%512)%512))
	}
	archiveBytes.Write(make([]byte, 1024))
	if err := os.WriteFile(path, archiveBytes.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func cliCanonicalHeader(name string, size int64) []byte {
	header := make([]byte, 512)
	copy(header[0:100], name)
	copy(header[100:108], []byte("0000644\x00"))
	copy(header[108:116], []byte("0000000\x00"))
	copy(header[116:124], []byte("0000000\x00"))
	copy(header[124:136], []byte(fmt.Sprintf("%011o\x00", size)))
	copy(header[136:148], []byte("00000000000\x00"))
	for i := 148; i < 156; i++ {
		header[i] = ' '
	}
	header[156] = '0'
	copy(header[257:263], []byte("ustar\x00"))
	copy(header[263:265], []byte("00"))
	var sum int
	for _, value := range header {
		sum += int(value)
	}
	copy(header[148:156], []byte(fmt.Sprintf("%06o\x00 ", sum)))
	return header
}

func TestPublicCoreRecognizesSharedSMSCore(t *testing.T) {
	value := "SMS"
	got := publicCore(&value)
	if got == nil || *got != value {
		t.Fatalf("publicCore(SMS) = %v, want SMS", got)
	}
}

func TestRunUsesDefaultOrResolvedConfigPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	wantDefault, err := fogcast.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	configDir := t.TempDir()
	privateConfig := filepath.Join(configDir, "private.toml")
	if err := os.WriteFile(privateConfig, []byte("token = \"test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	customConfig := filepath.Join(configDir, "custom.toml")
	customState := filepath.Join(configDir, "custom-state")
	customStaging := filepath.Join(configDir, "custom-staging")
	customBody := "state = " + quoteCLIConfigPath(customState) + "\nstaging = " + quoteCLIConfigPath(customStaging) + "\ntoken = \"test\"\n"
	if err := os.WriteFile(customConfig, []byte(customBody), 0o600); err != nil {
		t.Fatal(err)
	}
	wantPrivate := configScopedPaths(privateConfig, filepath.Join(configDir, "state"), filepath.Join(configDir, "staging"))
	wantCustom := configScopedPaths(customConfig, customState, customStaging)

	for _, test := range []struct {
		name string
		args []string
		want fogcast.Paths
	}{
		{name: "default", args: []string{"games"}, want: wantDefault},
		{name: "explicit config", args: []string{"--config", privateConfig, "games"}, want: wantPrivate},
		{name: "explicit storage", args: []string{"--config", customConfig, "games"}, want: wantCustom},
		{name: "explicit empty config", args: []string{"--config", "", "games"}, want: fogcast.Paths{CorePackages: wantDefault.CorePackages, Config: "", Index: wantDefault.Index, Staging: wantDefault.Staging, MetadataRoot: wantDefault.MetadataRoot, UserLibrary: wantDefault.UserLibrary, LibrarySettings: wantDefault.LibrarySettings, MediaIndex: wantDefault.MediaIndex, MediaCache: wantDefault.MediaCache}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var opened fogcast.Paths
			exit := Run(context.Background(), test.args, io.Discard, io.Discard, func(_ context.Context, paths fogcast.Paths) (Service, error) {
				opened = paths
				return &fakeService{}, nil
			})
			if exit != 0 || opened != test.want {
				t.Fatalf("exit=%d paths=%+v want=%+v", exit, opened, test.want)
			}
		})
	}
}

func configScopedPaths(configPath, state, staging string) fogcast.Paths {
	root := filepath.Dir(state)
	return fogcast.Paths{
		Config:          configPath,
		Index:           filepath.Join(state, "library.sqlite3"),
		Staging:         staging,
		MetadataRoot:    filepath.Join(root, "metadata"),
		UserLibrary:     filepath.Join(state, "library-user.sqlite3"),
		LibrarySettings: filepath.Join(state, "library-settings.json"),
		MediaIndex:      filepath.Join(state, "library-media.sqlite3"),
		MediaCache:      filepath.Join(root, "media-cache"),
		CorePackages:    filepath.Join(state, "core-packages"),
	}
}

func quoteCLIConfigPath(path string) string {
	return "\"" + filepath.ToSlash(path) + "\""
}

func TestRunScanHumanAndJSONOutputExposeCountersNotPrivatePaths(t *testing.T) {
	report := catalog.ScanReport{Roots: []catalog.RootReport{
		{RootID: "genesis-main", System: protocol.SystemMegaDrive, Added: 1, Updated: 2, Unchanged: 3, Invalid: 4, Missing: 5},
		{RootID: "snes-main", System: protocol.SystemSNES, Added: 6, Updated: 7, Unchanged: 8, Invalid: 9, Missing: 10, Offline: true, Reason: "/Volumes/private/token-secret"},
	}}

	var humanOut, humanErr bytes.Buffer
	humanService := &fakeService{scanReport: report}
	if exit := Run(context.Background(), []string{"scan"}, &humanOut, &humanErr, openFake(humanService)); exit != 0 {
		t.Fatalf("human exit=%d stderr=%q", exit, humanErr.String())
	}
	wantHuman := "genesis-main  Mega Drive  added=1  updated=2  unchanged=3  invalid=4  missing=5   online\n" +
		"snes-main     SNES        added=6  updated=7  unchanged=8  invalid=9  missing=10  offline\n"
	if humanOut.String() != wantHuman || humanErr.Len() != 0 {
		t.Fatalf("human stdout=%q stderr=%q", humanOut.String(), humanErr.String())
	}

	var jsonOut, jsonErr bytes.Buffer
	jsonService := &fakeService{scanReport: report}
	if exit := Run(context.Background(), []string{"--json", "scan"}, &jsonOut, &jsonErr, openFake(jsonService)); exit != 0 {
		t.Fatalf("JSON exit=%d stderr=%q", exit, jsonErr.String())
	}
	wantJSON := "{\"roots\":[{\"root_id\":\"genesis-main\",\"system\":\"megadrive\",\"added\":1,\"updated\":2,\"unchanged\":3,\"invalid\":4,\"missing\":5,\"offline\":false},{\"root_id\":\"snes-main\",\"system\":\"snes\",\"added\":6,\"updated\":7,\"unchanged\":8,\"invalid\":9,\"missing\":10,\"offline\":true}]}\n"
	if jsonOut.String() != wantJSON || jsonErr.Len() != 0 {
		t.Fatalf("JSON stdout=%q stderr=%q", jsonOut.String(), jsonErr.String())
	}
	assertOneJSONValue(t, jsonOut.Bytes())
	assertPrivateAbsent(t, jsonOut.String()+jsonErr.String()+humanOut.String()+humanErr.String())
}

func TestRunGamesAndSearchUseDeterministicCuratedResults(t *testing.T) {
	digest := strings.Repeat("a", 64)
	privateGame := catalog.Game{
		ID: "snes-zulu-123456789abc", Title: "Zulu", LibraryID: "private-library", RelativePath: "private/token.sfc",
		System: protocol.SystemSNES, Kind: catalog.SourceKindRaw, State: catalog.SourceStateMissing, RootOnline: false,
		Reason: "/Volumes/private/token-secret", Fingerprint: catalog.Fingerprint{SourceSize: 987654},
		Content: &catalog.Content{SHA256: digest, Size: 1234, Extension: "sfc"},
	}
	alpha := catalog.Game{ID: "megadrive-alpha-123456789abc", Title: "Alpha", LibraryID: "genesis-main", System: protocol.SystemMegaDrive, State: catalog.SourceStateAvailable, RootOnline: true}
	zuluTie := catalog.Game{ID: "snes-zulu-000000000000", Title: "Zulu", LibraryID: "snes-main", System: protocol.SystemSNES, State: catalog.SourceStateAvailable, RootOnline: true}
	unsorted := []catalog.Game{privateGame, zuluTie, alpha}

	for _, command := range []struct {
		name  string
		args  []string
		query string
	}{
		{name: "games", args: []string{"games"}},
		{name: "search literal", args: []string{"search", `_%\\Literal[query]`}, query: `_%\\Literal[query]`},
	} {
		t.Run(command.name+" human", func(t *testing.T) {
			service := &fakeService{games: unsorted}
			var stdout, stderr bytes.Buffer
			exit := Run(context.Background(), command.args, &stdout, &stderr, openFake(service))
			want := "megadrive-alpha-123456789abc  Mega Drive  available  Alpha\n" +
				"snes-zulu-000000000000        SNES        available  Zulu\n" +
				"snes-zulu-123456789abc        SNES        missing    Zulu\n"
			if exit != 0 || stdout.String() != want || stderr.Len() != 0 || service.searchQuery != command.query {
				t.Fatalf("exit=%d stdout=%q stderr=%q query=%q", exit, stdout.String(), stderr.String(), service.searchQuery)
			}
			assertPrivateAbsent(t, stdout.String()+stderr.String())
		})
		t.Run(command.name+" JSON", func(t *testing.T) {
			service := &fakeService{games: unsorted}
			var stdout, stderr bytes.Buffer
			args := append([]string{"--json"}, command.args...)
			exit := Run(context.Background(), args, &stdout, &stderr, openFake(service))
			want := "{\"games\":[{\"id\":\"megadrive-alpha-123456789abc\",\"title\":\"Alpha\",\"system\":\"megadrive\",\"library_id\":\"genesis-main\",\"state\":\"available\",\"root_online\":true,\"content_cached\":false},{\"id\":\"snes-zulu-000000000000\",\"title\":\"Zulu\",\"system\":\"snes\",\"library_id\":\"snes-main\",\"state\":\"available\",\"root_online\":true,\"content_cached\":false},{\"id\":\"snes-zulu-123456789abc\",\"title\":\"Zulu\",\"system\":\"snes\",\"library_id\":\"private-library\",\"state\":\"missing\",\"root_online\":false,\"content_cached\":true}]}\n"
			if exit != 0 || stdout.String() != want || stderr.Len() != 0 || service.searchQuery != command.query {
				t.Fatalf("exit=%d stdout=%q stderr=%q query=%q", exit, stdout.String(), stderr.String(), service.searchQuery)
			}
			assertOneJSONValue(t, stdout.Bytes())
			assertPrivateAbsent(t, stdout.String()+stderr.String())
		})
	}
}

func TestRunControlCommandsAndHealthExitStatus(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		service   *fakeService
		wantExit  int
		wantHuman string
		wantJSON  string
	}{
		{name: "health ready", args: []string{"health"}, service: &fakeService{health: protocol.Health{APIVersion: "v2", AgentVersion: "test", Ready: true}}, wantHuman: "ready\n", wantJSON: "{\"api_version\":\"v2\",\"agent_version\":\"test\",\"ready\":true}\n"},
		{name: "health not ready", args: []string{"health"}, service: &fakeService{health: protocol.Health{Ready: false}}, wantExit: 1, wantHuman: "not ready\n", wantJSON: "{\"api_version\":\"\",\"agent_version\":\"\",\"ready\":false}\n"},
	}
	for _, test := range tests {
		t.Run(test.name+" human", func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			exit := Run(context.Background(), test.args, &stdout, &stderr, openFake(test.service))
			if exit != test.wantExit || stdout.String() != test.wantHuman || stderr.Len() != 0 || test.service.closeCalls != 1 {
				t.Fatalf("exit=%d stdout=%q stderr=%q close=%d", exit, stdout.String(), stderr.String(), test.service.closeCalls)
			}
		})
		t.Run(test.name+" JSON", func(t *testing.T) {
			copyService := *test.service
			copyService.closeCalls = 0
			var stdout, stderr bytes.Buffer
			exit := Run(context.Background(), append([]string{"--json"}, test.args...), &stdout, &stderr, openFake(&copyService))
			if exit != test.wantExit || stdout.String() != test.wantJSON || stderr.Len() != 0 || copyService.closeCalls != 1 {
				t.Fatalf("exit=%d stdout=%q stderr=%q close=%d", exit, stdout.String(), stderr.String(), copyService.closeCalls)
			}
			assertOneJSONValue(t, stdout.Bytes())
		})
	}
}

func TestRunEveryCommandFailureIsTypedPrivateAndClosed(t *testing.T) {
	private := "/Volumes/private/token-secret"
	operationErr := errors.Join(&protocol.APIError{Code: protocol.CodeSourceUnavailable, Message: private}, errors.New(private))
	commands := []struct {
		name string
		args []string
	}{
		{name: "scan", args: []string{"scan"}},
		{name: "games", args: []string{"games"}},
		{name: "search", args: []string{"search", "literal"}},
		{name: "health", args: []string{"health"}},
	}
	for _, command := range commands {
		t.Run(command.name+" human", func(t *testing.T) {
			service := &fakeService{err: operationErr}
			var stdout, stderr bytes.Buffer
			exit := Run(context.Background(), command.args, &stdout, &stderr, openFake(service))
			if exit != 1 || stdout.Len() != 0 || stderr.String() != "SOURCE_UNAVAILABLE: game source is unavailable\n" || service.closeCalls != 1 {
				t.Fatalf("exit=%d stdout=%q stderr=%q close=%d", exit, stdout.String(), stderr.String(), service.closeCalls)
			}
			assertPrivateAbsent(t, stdout.String()+stderr.String())
		})
		t.Run(command.name+" JSON", func(t *testing.T) {
			service := &fakeService{err: operationErr}
			var stdout, stderr bytes.Buffer
			exit := Run(context.Background(), append([]string{"--json"}, command.args...), &stdout, &stderr, openFake(service))
			wantStdout := "{\"error\":{\"code\":\"SOURCE_UNAVAILABLE\",\"message\":\"game source is unavailable\"}}\n"
			if exit != 1 || stdout.String() != wantStdout || stderr.Len() != 0 || service.closeCalls != 1 {
				t.Fatalf("exit=%d stdout=%q stderr=%q close=%d", exit, stdout.String(), stderr.String(), service.closeCalls)
			}
			assertOneJSONValue(t, stdout.Bytes())
			assertPrivateAbsent(t, stdout.String()+stderr.String())
		})
	}
}

func TestRunReturnsConciseTypedErrorsWithoutPrivateDetailsAndStillCloses(t *testing.T) {
	private := "/Volumes/private/token-secret"
	typed := errors.Join(&protocol.APIError{Code: protocol.CodeSourceUnavailable, Message: private}, errors.New(private))
	for _, test := range []struct {
		name      string
		err       error
		wantHuman string
		wantJSON  string
	}{
		{name: "typed", err: typed, wantHuman: "SOURCE_UNAVAILABLE: game source is unavailable\n", wantJSON: "{\"error\":{\"code\":\"SOURCE_UNAVAILABLE\",\"message\":\"game source is unavailable\"}}\n"},
		{name: "save failed", err: &protocol.APIError{Code: protocol.CodeSaveFailed, Message: private, Phase: "save"}, wantHuman: "SAVE_FAILED[save]: core data could not be durably written; inspect status before retrying\n", wantJSON: "{\"error\":{\"code\":\"SAVE_FAILED\",\"message\":\"core data could not be durably written; inspect status before retrying\",\"phase\":\"save\"}}\n"},
		{name: "kit lease denied", err: &protocol.APIError{Code: protocol.CodeKitLeaseDenied, Message: private}, wantHuman: "KIT_LEASE_DENIED: Another session owns the target; release it from that session before retrying.\n", wantJSON: "{\"error\":{\"code\":\"KIT_LEASE_DENIED\",\"message\":\"Another session owns the target; release it from that session before retrying.\"}}\n"},
		{name: "hostile code", err: &protocol.APIError{Code: protocol.ErrorCode(private), Message: private}, wantHuman: "INTERNAL: FogCast operation failed internally\n", wantJSON: "{\"error\":{\"code\":\"INTERNAL\",\"message\":\"FogCast operation failed internally\"}}\n"},
		{name: "unknown", err: errors.New(private), wantHuman: "INTERNAL: FogCast operation failed internally\n", wantJSON: "{\"error\":{\"code\":\"INTERNAL\",\"message\":\"FogCast operation failed internally\"}}\n"},
		{name: "canceled", err: context.Canceled, wantHuman: "CANCELED: FogCast operation was canceled\n", wantJSON: "{\"error\":{\"code\":\"CANCELED\",\"message\":\"FogCast operation was canceled\"}}\n"},
	} {
		t.Run(test.name+" human", func(t *testing.T) {
			service := &fakeService{err: test.err}
			var stdout, stderr bytes.Buffer
			exit := Run(context.Background(), []string{"games"}, &stdout, &stderr, openFake(service))
			if exit != 1 || stdout.Len() != 0 || stderr.String() != test.wantHuman || service.closeCalls != 1 {
				t.Fatalf("exit=%d stdout=%q stderr=%q close=%d", exit, stdout.String(), stderr.String(), service.closeCalls)
			}
			assertPrivateAbsent(t, stdout.String()+stderr.String())
		})
		t.Run(test.name+" JSON", func(t *testing.T) {
			service := &fakeService{err: test.err}
			var stdout, stderr bytes.Buffer
			exit := Run(context.Background(), []string{"--json", "games"}, &stdout, &stderr, openFake(service))
			if exit != 1 || stdout.String() != test.wantJSON || stderr.Len() != 0 || service.closeCalls != 1 {
				t.Fatalf("exit=%d stdout=%q stderr=%q close=%d", exit, stdout.String(), stderr.String(), service.closeCalls)
			}
			assertOneJSONValue(t, stdout.Bytes())
			assertPrivateAbsent(t, stdout.String()+stderr.String())
		})
	}
}

func TestRunContextCausesWinOverJoinedAPIErrors(t *testing.T) {
	private := "/Volumes/private/token-secret"
	commands := [][]string{
		{"health"},
		{"games"},
		{"scan"},
	}
	causes := []struct {
		name string
		err  error
		want string
	}{
		{name: "canceled", err: context.Canceled, want: "CANCELED: FogCast operation was canceled\n"},
		{name: "deadline", err: context.DeadlineExceeded, want: "DEADLINE_EXCEEDED: FogCast operation timed out\n"},
	}
	for _, args := range commands {
		for _, cause := range causes {
			t.Run(args[0]+"_"+cause.name, func(t *testing.T) {
				joined := errors.Join(&protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: private}, cause.err)
				service := &fakeService{err: joined}
				var stdout, stderr bytes.Buffer
				exit := Run(context.Background(), args, &stdout, &stderr, openFake(service))
				if exit != 1 || stdout.Len() != 0 || stderr.String() != cause.want || service.closeCalls != 1 {
					t.Fatalf("exit=%d stdout=%q stderr=%q close=%d", exit, stdout.String(), stderr.String(), service.closeCalls)
				}
				assertPrivateAbsent(t, stdout.String()+stderr.String())
			})
		}
	}
}

func TestRunReportsOpenAndCloseFailuresSafely(t *testing.T) {
	private := "/Volumes/private/token-secret"
	t.Run("open", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		exit := Run(context.Background(), []string{"games"}, &stdout, &stderr, func(context.Context, fogcast.Paths) (Service, error) {
			return nil, errors.New(private)
		})
		if exit != 1 || stdout.Len() != 0 || stderr.String() != "INTERNAL: FogCast operation failed internally\n" {
			t.Fatalf("exit=%d stdout=%q stderr=%q", exit, stdout.String(), stderr.String())
		}
		assertPrivateAbsent(t, stderr.String())
	})
	t.Run("close replaces success", func(t *testing.T) {
		service := &fakeService{closeErr: errors.New(private)}
		var stdout, stderr bytes.Buffer
		exit := Run(context.Background(), []string{"games"}, &stdout, &stderr, openFake(service))
		if exit != 1 || stdout.Len() != 0 || stderr.String() != "INTERNAL: FogCast operation failed internally\n" || service.closeCalls != 1 {
			t.Fatalf("exit=%d stdout=%q stderr=%q close=%d", exit, stdout.String(), stderr.String(), service.closeCalls)
		}
		assertPrivateAbsent(t, stderr.String())
	})
}

func TestRunHandlesCanceledContextBeforeAndAfterOpen(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	opened := false
	var stderr bytes.Buffer
	exit := Run(ctx, []string{"games"}, io.Discard, &stderr, func(context.Context, fogcast.Paths) (Service, error) {
		opened = true
		return &fakeService{}, nil
	})
	if exit != 1 || opened || stderr.String() != "CANCELED: FogCast operation was canceled\n" {
		t.Fatalf("exit=%d opened=%v stderr=%q", exit, opened, stderr.String())
	}

	service := &fakeService{err: context.Canceled}
	stderr.Reset()
	exit = Run(context.Background(), []string{"scan"}, io.Discard, &stderr, openFake(service))
	if exit != 1 || service.operationCtx == nil || service.closeCalls != 1 || stderr.String() != "CANCELED: FogCast operation was canceled\n" {
		t.Fatalf("exit=%d context=%v close=%d stderr=%q", exit, service.operationCtx, service.closeCalls, stderr.String())
	}

	ctx, cancel = context.WithCancel(context.Background())
	service = &fakeService{operation: func(context.Context) { cancel() }}
	stderr.Reset()
	exit = Run(ctx, []string{"games"}, io.Discard, &stderr, openFake(service))
	if exit != 1 || service.closeCalls != 1 || stderr.String() != "CANCELED: FogCast operation was canceled\n" {
		t.Fatalf("success after cancellation: exit=%d close=%d stderr=%q", exit, service.closeCalls, stderr.String())
	}
}

type failWriter struct {
	err error
}

func (w failWriter) Write([]byte) (int, error) { return 0, w.err }

func TestRunTreatsFinalAndProgressWriterFailuresAsOperationsAndCloses(t *testing.T) {
	privateErr := errors.New("write /Volumes/private/token-secret")
	t.Run("human final", func(t *testing.T) {
		service := &fakeService{}
		var stderr bytes.Buffer
		exit := Run(context.Background(), []string{"games"}, failWriter{privateErr}, &stderr, openFake(service))
		if exit != 1 || stderr.String() != "INTERNAL: FogCast operation failed internally\n" || service.closeCalls != 1 {
			t.Fatalf("exit=%d stderr=%q close=%d", exit, stderr.String(), service.closeCalls)
		}
		assertPrivateAbsent(t, stderr.String())
	})
	t.Run("JSON final", func(t *testing.T) {
		service := &fakeService{}
		var stderr bytes.Buffer
		exit := Run(context.Background(), []string{"--json", "games"}, failWriter{privateErr}, &stderr, openFake(service))
		if exit != 1 || stderr.String() != "INTERNAL: FogCast operation failed internally\n" || service.closeCalls != 1 {
			t.Fatalf("exit=%d stderr=%q close=%d", exit, stderr.String(), service.closeCalls)
		}
		assertPrivateAbsent(t, stderr.String())
	})
}

func TestRunHelpIsSuccessfulAndDoesNotOpenService(t *testing.T) {
	for _, arg := range []string{"--help", "-h"} {
		var stdout, stderr bytes.Buffer
		opened := false
		exit := Run(context.Background(), []string{arg}, &stdout, &stderr, func(context.Context, fogcast.Paths) (Service, error) {
			opened = true
			return &fakeService{}, nil
		})
		if exit != 0 || opened || stdout.String() != usageText || stderr.Len() != 0 {
			t.Fatalf("arg=%q exit=%d opened=%v stdout=%q stderr=%q", arg, exit, opened, stdout.String(), stderr.String())
		}
	}
}

func TestRunVersionIsObservableWithoutOpeningService(t *testing.T) {
	for _, test := range []struct {
		name       string
		args       []string
		wantStdout string
	}{
		{name: "human", args: []string{"--version"}, wantStdout: "fogcast version=dev revision=unknown\n"},
		{name: "JSON", args: []string{"--json", "--version"}, wantStdout: "{\"version\":\"dev\",\"revision\":\"unknown\"}\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			opened := false
			var stdout, stderr bytes.Buffer
			exit := Run(context.Background(), test.args, &stdout, &stderr, func(context.Context, fogcast.Paths) (Service, error) {
				opened = true
				return &fakeService{}, nil
			})
			if exit != 0 || opened || stdout.String() != test.wantStdout || stderr.Len() != 0 {
				t.Fatalf("exit=%d opened=%v stdout=%q stderr=%q", exit, opened, stdout.String(), stderr.String())
			}
			if test.name == "JSON" {
				assertOneJSONValue(t, stdout.Bytes())
			}
		})
	}

	var stdout, stderr bytes.Buffer
	exit := Run(context.Background(), []string{"--version", "games"}, &stdout, &stderr, func(context.Context, fogcast.Paths) (Service, error) {
		return &fakeService{}, nil
	})
	if exit != 2 || stdout.Len() != 0 || stderr.String() != usageText {
		t.Fatalf("version with command: exit=%d stdout=%q stderr=%q", exit, stdout.String(), stderr.String())
	}
	if !strings.Contains(usageText, "fogcast --version") {
		t.Fatalf("help does not advertise version: %q", usageText)
	}
}

func openFake(service *fakeService) OpenService {
	return func(context.Context, fogcast.Paths) (Service, error) { return service, nil }
}

func assertOneJSONValue(t *testing.T, data []byte) {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(data))
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("decode JSON %q: %v", data, err)
	}
	if err := decoder.Decode(&value); !errors.Is(err, io.EOF) {
		t.Fatalf("JSON contains another value: %q error=%v", data, err)
	}
	if bytes.Count(data, []byte{'\n'}) != 1 || len(data) == 0 || data[len(data)-1] != '\n' {
		t.Fatalf("JSON is not exactly one newline-terminated value: %q", data)
	}
}

func assertPrivateAbsent(t *testing.T, output string) {
	t.Helper()
	for _, private := range []string{"/Volumes/private", "token-secret", "private/token.sfc", strings.Repeat("a", 64), "987654"} {
		if strings.Contains(output, private) {
			t.Fatalf("output leaked private/internal value %q: %q", private, output)
		}
	}
}
