package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/agent"
	"github.com/fes-system/fes/sources/software/internal/agentconfig"
	"github.com/fes-system/fes/sources/software/internal/appliancedata"
	"github.com/fes-system/fes/sources/software/internal/applianceupdate"
	"github.com/fes-system/fes/sources/software/internal/discovery"
	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/internal/input"
	"github.com/fes-system/fes/sources/software/internal/kitpackages"
	"github.com/fes-system/fes/sources/software/internal/misterruntime"
	"github.com/fes-system/fes/sources/software/internal/rebootguard"
	"github.com/fes-system/fes/sources/software/internal/targetcache"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestRunDoesNotExposeMalformedConfigurationContents(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "agent.toml")
	content := "token = \"real-secret-token\"\nthis is not valid TOML\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	err := run(context.Background(), path, slog.New(slog.NewJSONHandler(io.Discard, nil)), "")
	if err == nil {
		t.Fatal("malformed configuration was accepted")
	}
	if strings.Contains(err.Error(), "real-secret-token") {
		t.Fatalf("configuration content leaked in error: %v", err)
	}
}

func TestLoadOrCreateTargetIDPersistsAndReusesIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fogcast", "target-id")
	first, err := loadOrCreateTargetID(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if !discovery.ValidID(first) {
		t.Fatalf("ID = %q", first)
	}
	second, err := loadOrCreateTargetID(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if second != first {
		t.Fatalf("second ID = %q, want %q", second, first)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
}

func TestLoadOrCreateTargetIDRejectsMalformedPersistedIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "target-id")
	if err := os.WriteFile(path, []byte("not-an-id\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateTargetID(path, ""); err == nil {
		t.Fatal("malformed persisted ID accepted")
	}
}

func TestLoadOrCreateTargetIDReplacesEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "target-id")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	id, err := loadOrCreateTargetID(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if !discovery.ValidID(id) {
		t.Fatalf("ID = %q", id)
	}
	if again, err := loadOrCreateTargetID(path, ""); err != nil || again != id {
		t.Fatalf("second ID = %q, %v, want %q", again, err, id)
	}
}

func TestLoadOrCreateTargetIDKeepsOtherContent(t *testing.T) {
	for name, content := range map[string]string{"newline": "\n", "one byte": "x", "zeros": strings.Repeat("\x00", 37), "cut short": "01234567-89ab"} {
		path := filepath.Join(t.TempDir(), "target-id")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadOrCreateTargetID(path, ""); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != content {
			t.Errorf("%s: file changed to %q, %v", name, got, err)
		}
	}
}

func TestLoadOrCreateTargetIDDoesNotFollowLinkToEmptyFile(t *testing.T) {
	dir := t.TempDir()
	path, other := filepath.Join(dir, "target-id"), filepath.Join(dir, "other")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, path); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateTargetID(path, ""); err == nil {
		t.Fatal("link to an empty file accepted")
	}
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link replaced: %v, %v", info, err)
	}
}

type compositionRuntime struct {
	reconciled      bool
	developmentSize int64
	developmentBody []byte
}

func (*compositionRuntime) Health(string) protocol.Health {
	return protocol.Health{Ready: true}
}

func (r *compositionRuntime) Reconcile(context.Context) protocol.Status {
	r.reconciled = true
	return protocol.Status{State: protocol.StateIdle}
}

func (r *compositionRuntime) LoadDevelopmentRBF(_ context.Context, size int64, content io.Reader) (string, bool, *protocol.APIError) {
	body, err := io.ReadAll(content)
	if err != nil {
		return "", false, &protocol.APIError{Code: protocol.CodeInternal, Message: "test reader failed"}
	}
	r.developmentSize = size
	r.developmentBody = append([]byte(nil), body...)
	return "DEVCORE", true, nil
}

func (r *compositionRuntime) RecoverDevelopment(context.Context) (string, *protocol.APIError) {
	return "MENU", nil
}

func (*compositionRuntime) Stop(context.Context) (string, *protocol.APIError) {
	return "MENU", nil
}

type compositionStore struct {
}

type compositionInput struct {
	closed int
}

func (*compositionInput) ReleaseAll(context.Context) error         { return nil }
func (*compositionInput) Attach(context.Context, input.Spec) error { return nil }
func (*compositionInput) Detach(context.Context, uint64) error     { return nil }
func (*compositionInput) OpenStream(context.Context, uint64) (net.Conn, error) {
	return nil, errors.New("unused")
}
func (*compositionInput) BeginSessionDisplay(context.Context, bool) (func(bool), error) {
	return func(bool) {}, nil
}

func (*compositionInput) BeginCoreReplacement(context.Context) (func(context.Context, bool) error, error) {
	return func(context.Context, bool) error { return nil }, nil
}
func (c *compositionInput) Close() error { c.closed++; return nil }

func (*compositionStore) Probe(context.Context, protocol.System, protocol.ContentKey) (protocol.CacheProbeResponse, *protocol.APIError) {
	return protocol.CacheProbeResponse{Present: false}, nil
}

func (*compositionStore) Put(context.Context, protocol.System, protocol.ContentIdentity, io.Reader) (protocol.CacheUploadResponse, *protocol.APIError) {
	return protocol.CacheUploadResponse{}, &protocol.APIError{Code: protocol.CodeInternal, Message: "unused"}
}

func TestRunComposesFixedCacheContentHandlerAndUploadTimeouts(t *testing.T) {
	const targetID = "01234567-89ab-cdef-0123-456789abcdef"
	configPath := writeCompositionConfig(t, "cache_max_bytes = 67108864\ntarget_id = \""+targetID+"\"\n")
	configBytes, configErr := os.ReadFile(configPath)
	if configErr != nil {
		t.Fatal(configErr)
	}
	configBytes = []byte(strings.Replace(string(configBytes), "127.0.0.1:8182", "0.0.0.0:8182", 1))
	if err := os.WriteFile(configPath, configBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	runtime := &compositionRuntime{}
	store := &compositionStore{}
	var opened targetcache.Config
	listened := false
	advertised := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	meshRoot := t.TempDir()
	deps := runDependencies{
		meshContentRoot: meshRoot,
		openCache: func(config targetcache.Config, options ...targetcache.Option) (agent.ContentStore, error) {
			opened = config
			if len(options) != 1 {
				t.Fatalf("cache options = %d, want logger only", len(options))
			}
			return store, nil
		},
		newRuntime: func(agentconfig.Config) agent.Runtime { return runtime },
		advertise: func(ctx context.Context, id string, port int) error {
			if id != targetID || port != 8182 {
				t.Errorf("advertisement = %q:%d", id, port)
			}
			close(advertised)
			return errors.New("multicast unavailable")
		},
		serve: func(server *http.Server) error {
			listened = true
			select {
			case <-advertised:
			case <-time.After(time.Second):
				t.Fatal("advertisement did not start")
			}
			if server.ReadHeaderTimeout != 2*time.Second || server.ReadTimeout != 6*time.Minute || server.WriteTimeout != 6*time.Minute {
				t.Fatalf("server timeouts = header %s read %s write %s", server.ReadHeaderTimeout, server.ReadTimeout, server.WriteTimeout)
			}
			healthRequest := httptest.NewRequest(http.MethodGet, "/v1/health", nil)
			healthRequest.Header.Set("Authorization", "Bearer test-token")
			healthResponse := httptest.NewRecorder()
			server.Handler.ServeHTTP(healthResponse, healthRequest)
			if !strings.Contains(healthResponse.Body.String(), `"target_id":"`+targetID+`"`) {
				t.Fatalf("authenticated health = %s", healthResponse.Body.String())
			}
			digest := strings.Repeat("a", 64)
			request := httptest.NewRequest(http.MethodGet, "/v2/cache/snes/"+digest+"?extension=sfc", nil)
			request.Header.Set("Authorization", "Bearer test-token")
			response := httptest.NewRecorder()
			server.Handler.ServeHTTP(response, request)
			if response.Code != http.StatusOK || response.Body.String() != "{\"present\":false}\n" {
				t.Fatalf("content route = HTTP %d %q", response.Code, response.Body.String())
			}
			var kitToken string
			claimDeadline := time.Now().Add(time.Second)
			for kitToken == "" {
				claim := httptest.NewRequest(http.MethodPost, "/v1/kit/claim", strings.NewReader(`{"request_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","owner":"test","purpose":"development"}`))
				claim.Header.Set("Authorization", "Bearer test-token")
				result := httptest.NewRecorder()
				server.Handler.ServeHTTP(result, claim)
				var grant struct {
					Token string `json:"token"`
				}
				_ = json.Unmarshal(result.Body.Bytes(), &grant)
				kitToken = grant.Token
				if kitToken == "" && time.Now().After(claimDeadline) {
					t.Fatalf("claim: %d %s", result.Code, result.Body.String())
				}
				if kitToken == "" {
					time.Sleep(time.Millisecond)
				}
			}
			payload := []byte("development-rbf")
			request = httptest.NewRequest(http.MethodPost, "/v1/development/rbf", strings.NewReader(string(payload)))
			request.ContentLength = int64(len(payload))
			request.Header.Set("Authorization", "Bearer test-token")
			request.Header.Set("Content-Type", "application/octet-stream")
			request.Header.Set(httpapi.KitLeaseHeader, kitToken)
			response = httptest.NewRecorder()
			server.Handler.ServeHTTP(response, request)
			if response.Code != http.StatusOK || rbfStatus(response.Body.Bytes()).State != protocol.StateActive {
				t.Fatalf("development route = HTTP %d %q", response.Code, response.Body.String())
			}
			nodeRequest := httptest.NewRequest(http.MethodGet, "/v1/mesh/content/node", nil)
			nodeRequest.Header.Set("Authorization", "Bearer test-token")
			nodeResponse := httptest.NewRecorder()
			server.Handler.ServeHTTP(nodeResponse, nodeRequest)
			if nodeResponse.Code != http.StatusOK || !strings.Contains(nodeResponse.Body.String(), `"node_id":"`+targetID+`"`) {
				t.Fatalf("mesh node = HTTP %d %s", nodeResponse.Code, nodeResponse.Body.String())
			}
			unleasedPull := httptest.NewRequest(http.MethodPost, "/v1/mesh/content/pull?id=sha256:"+strings.Repeat("ab", 32), nil)
			unleasedPull.Header.Set("Authorization", "Bearer test-token")
			unleasedResponse := httptest.NewRecorder()
			server.Handler.ServeHTTP(unleasedResponse, unleasedPull)
			if unleasedResponse.Code != http.StatusForbidden || !strings.Contains(unleasedResponse.Body.String(), "KIT_LEASE_REQUIRED") {
				t.Fatalf("unleased mesh pull = HTTP %d %s", unleasedResponse.Code, unleasedResponse.Body.String())
			}
			pullRequest := httptest.NewRequest(http.MethodPost, "/v1/mesh/content/pull?id=sha256:"+strings.Repeat("ab", 32), nil)
			pullRequest.Header.Set("Authorization", "Bearer test-token")
			pullRequest.Header.Set(httpapi.KitLeaseHeader, kitToken)
			pullResponse := httptest.NewRecorder()
			server.Handler.ServeHTTP(pullResponse, pullRequest)
			if pullResponse.Code != http.StatusUnprocessableEntity || !strings.Contains(pullResponse.Body.String(), "CONTENT_PULL_FAILED") {
				t.Fatalf("mesh pull = HTTP %d %s", pullResponse.Code, pullResponse.Body.String())
			}
			if _, err := os.Stat(meshRoot); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(meshRoot, "objects")); !os.IsNotExist(err) {
				t.Fatalf("agent boot created mesh objects: %v", err)
			}
			cancel()
			return http.ErrServerClosed
		},
	}
	if err := runWithDependencies(ctx, configPath, slog.New(slog.NewJSONHandler(io.Discard, nil)), deps); err != nil {
		t.Fatal(err)
	}
	if opened.Root != "/media/fat/fogcast/cache" || opened.ActiveRecord != "/run/fogcast-active.json" || opened.MaxBytes != 67108864 {
		t.Fatalf("cache config = %#v", opened)
	}
	if !runtime.reconciled || !listened {
		t.Fatalf("startup runtime=%v listened=%v", runtime.reconciled, listened)
	}
	if runtime.developmentSize != int64(len("development-rbf")) || string(runtime.developmentBody) != "development-rbf" {
		t.Fatalf("development runtime = size %d body %q", runtime.developmentSize, runtime.developmentBody)
	}
}

func TestMeshNodeDocumentFollowsStagedPackages(t *testing.T) {
	const targetID = "01234567-89ab-cdef-0123-456789abcdef"
	configPath := writeCompositionConfig(t, "target_id = \""+targetID+"\"\n")
	root := t.TempDir()
	pkg := strings.Repeat("ab", 32)
	stage := filepath.Join(root, pkg+"-"+strings.Repeat("01", 16))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	deps := runDependencies{
		meshContentRoot: t.TempDir(),
		packageRoots:    []string{root},
		openCache: func(targetcache.Config, ...targetcache.Option) (agent.ContentStore, error) {
			return &compositionStore{}, nil
		},
		newRuntime: func(agentconfig.Config) agent.Runtime { return &compositionRuntime{} },
		advertise:  func(context.Context, string, int) error { return errors.New("multicast unavailable") },
		serve: func(server *http.Server) error {
			readNode := func() string {
				t.Helper()
				request := httptest.NewRequest(http.MethodGet, "/v1/mesh/content/node", nil)
				request.Header.Set("Authorization", "Bearer test-token")
				response := httptest.NewRecorder()
				server.Handler.ServeHTTP(response, request)
				if response.Code != http.StatusOK {
					t.Fatalf("mesh node = HTTP %d %s", response.Code, response.Body.String())
				}
				return response.Body.String()
			}
			if body := readNode(); strings.Contains(body, pkg) || !strings.Contains(body, `"node_id":"`+targetID+`"`) {
				t.Fatalf("empty root node = %s", body)
			}
			if err := os.Mkdir(stage, 0o700); err != nil {
				t.Fatal(err)
			}
			manifest := "[abi]\nid = \"fes.simple-game\"\nmajor = 1\n"
			if err := os.WriteFile(filepath.Join(stage, "manifest.toml"), []byte(manifest), 0o600); err != nil {
				t.Fatal(err)
			}
			body := readNode()
			if !strings.Contains(body, pkg) || !strings.Contains(body, "fes.simple-game") {
				t.Fatalf("staged package missing: %s", body)
			}
			if err := os.RemoveAll(stage); err != nil {
				t.Fatal(err)
			}
			if body = readNode(); strings.Contains(body, pkg) {
				t.Fatalf("removed stage still advertised: %s", body)
			}
			cancel()
			return http.ErrServerClosed
		},
	}
	if err := runWithDependencies(ctx, configPath, slog.New(slog.NewJSONHandler(io.Discard, nil)), deps); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoveryListenerUsesConfiguredPortAndSkipsLoopback(t *testing.T) {
	for _, tc := range []struct {
		address   string
		port      int
		advertise bool
	}{{"0.0.0.0:9191", 9191, true}, {"[::]:8282", 8282, true}, {"127.0.0.1:8182", 8182, false}, {"[::1]:8182", 8182, false}} {
		port, advertise := discoveryListener(tc.address)
		if port != tc.port || advertise != tc.advertise {
			t.Errorf("discoveryListener(%q) = (%d, %t), want (%d, %t)", tc.address, port, advertise, tc.port, tc.advertise)
		}
	}
}

func TestAdvertisementCleanupCancelsAndJoinsWorker(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{})
	cleanup := startAdvertisement(context.Background(), "01234567-89ab-cdef-0123-456789abcdef", 9191, slog.New(slog.NewTextHandler(io.Discard, nil)), func(ctx context.Context, _ string, _ int) error {
		close(started)
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	})
	<-started
	cleanup()
	select {
	case <-stopped:
	default:
		t.Fatal("cleanup returned before advertisement worker stopped")
	}
}

func rbfStatus(body []byte) protocol.Status {
	var status protocol.Status
	_ = json.Unmarshal(body, &status)
	return status
}

func TestRunComposesTargetInputController(t *testing.T) {
	configPath := writeCompositionConfig(t, "")
	runtime := &compositionRuntime{}
	store := &compositionStore{}
	inputController := &compositionInput{}
	seenInput := false
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	deps := runDependencies{
		openCache: func(targetcache.Config, ...targetcache.Option) (agent.ContentStore, error) {
			return store, nil
		},
		newRuntime: func(agentconfig.Config) agent.Runtime { return runtime },
		newInput: func(agentconfig.Config) (httpapi.InputController, error) {
			if !runtime.reconciled {
				t.Fatal("Main input controller was constructed before runtime initialization")
			}
			seenInput = true
			return inputController, nil
		},
		serve: func(*http.Server) error { cancel(); return http.ErrServerClosed },
	}
	if err := runWithDependencies(ctx, configPath, slog.New(slog.NewJSONHandler(io.Discard, nil)), deps); err != nil {
		t.Fatal(err)
	}
	if !seenInput {
		t.Fatal("target input controller was not composed")
	}
	if inputController.closed != 1 {
		t.Fatalf("target input close calls = %d, want 1", inputController.closed)
	}
}

func TestRunBindsDataPartitionBeforeOpeningCache(t *testing.T) {
	configPath := writeCompositionConfig(t, "")
	var order []string
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	deps := runDependencies{
		prepareDataPartition: func() error {
			order = append(order, "data")
			return errors.New("trial blocks bind")
		},
		openCorePackages: func() (*kitpackages.Store, error) {
			t.Fatal("opened core library after blocked preparation")
			return nil, nil
		},
		openCache: func(targetcache.Config, ...targetcache.Option) (agent.ContentStore, error) {
			order = append(order, "cache")
			return &compositionStore{}, nil
		},
		newRuntime: func(agentconfig.Config) agent.Runtime {
			order = append(order, "runtime")
			return &compositionRuntime{}
		},
		serve: func(*http.Server) error {
			order = append(order, "serve")
			cancel()
			return http.ErrServerClosed
		},
	}
	if err := runWithDependencies(ctx, configPath, slog.New(slog.NewJSONHandler(io.Discard, nil)), deps); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(order, ","); got != "data,cache,runtime,serve" {
		t.Fatalf("startup order = %q", got)
	}
}

func TestBindApplianceDataReportsAbsentPartition(t *testing.T) {
	t.Parallel()
	if err := bindApplianceData(slog.New(slog.NewJSONHandler(io.Discard, nil))); err == nil {
		t.Fatal("absent data partition must not enable a durable core store")
	}
	cfg := appliancedata.ProductionConfig()
	if got := strings.Join(cfg.BindNames, ","); got != "cache,saves,core-data,launcher-cache,evidence,disk-images,soundfonts" {
		t.Fatalf("production bind names = %s", got)
	}
}

func TestNativeRunCreatesGamepadBeforeRuntimeAndClosesItAfterServing(t *testing.T) {
	configPath := writeCompositionConfig(t, "")
	inputController := &compositionInput{}
	store := &compositionStore{}
	var order []string
	ctx, cancel := context.WithCancel(context.Background())
	deps := runDependencies{
		openCache: func(targetcache.Config, ...targetcache.Option) (agent.ContentStore, error) {
			order = append(order, "cache")
			return store, nil
		},
		newInput: func(agentconfig.Config) (httpapi.InputController, error) {
			order = append(order, "input")
			return inputController, nil
		},
		inputBeforeInitialize: true,
		newRuntime: func(agentconfig.Config) agent.Runtime {
			order = append(order, "runtime")
			return &compositionRuntime{}
		},
		configureRuntime: func(runtime agent.Runtime, controller httpapi.InputController) error {
			if runtime == nil || controller != inputController {
				t.Fatal("native replacement barrier received the wrong composition")
			}
			order = append(order, "barrier")
			return nil
		},
		serve: func(*http.Server) error {
			order = append(order, "serve")
			if inputController.closed != 0 {
				t.Fatal("native gamepad was closed before agent shutdown")
			}
			cancel()
			return http.ErrServerClosed
		},
	}
	if err := runWithDependencies(ctx, configPath, slog.New(slog.NewJSONHandler(io.Discard, nil)), deps); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(order, ","); got != "cache,input,runtime,barrier,serve" {
		t.Fatalf("native startup order = %q", got)
	}
	if inputController.closed != 1 {
		t.Fatalf("native gamepad close calls = %d, want 1", inputController.closed)
	}
}

func TestRunCacheInventoryFailureAbortsBeforeListening(t *testing.T) {
	configPath := writeCompositionConfig(t, "")
	privateDetail := filepath.Join(t.TempDir(), "private-cache-entry")
	listened := false
	deps := runDependencies{
		openCache: func(config targetcache.Config, _ ...targetcache.Option) (agent.ContentStore, error) {
			if config.Root != "/media/fat/fogcast/cache" || config.ActiveRecord != "/run/fogcast-active.json" || config.MaxBytes != 2<<30 {
				t.Fatalf("cache config = %#v", config)
			}
			return nil, errors.New(privateDetail)
		},
		newRuntime: func(agentconfig.Config) agent.Runtime {
			t.Fatal("runtime constructed after cache inventory failure")
			return nil
		},
		serve: func(*http.Server) error {
			listened = true
			return nil
		},
	}
	err := runWithDependencies(context.Background(), configPath, slog.New(slog.NewJSONHandler(io.Discard, nil)), deps)
	if err == nil || listened {
		t.Fatalf("inventory failure err=%v listened=%v", err, listened)
	}
	if strings.Contains(err.Error(), privateDetail) {
		t.Fatalf("cache inventory detail leaked: %v", err)
	}
}

func TestProductionCacheDependencyCreatesPrivateInventory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "cache")
	dependencies, err := productionRunDependencies()
	if err != nil {
		t.Fatal(err)
	}
	store, err := dependencies.openCache(targetcache.Config{
		Root:         root,
		ActiveRecord: filepath.Join(t.TempDir(), "run", "fogcast-active.json"),
		MaxBytes:     64 << 20,
	}, targetcache.WithLogger(slog.New(slog.NewJSONHandler(io.Discard, nil))))
	if err != nil {
		t.Fatal(err)
	}
	if store == nil {
		t.Fatal("production cache opener returned a nil store")
	}
	for _, directory := range []string{root, filepath.Join(root, "megadrive"), filepath.Join(root, "snes")} {
		info, err := os.Stat(directory)
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Fatalf("cache directory %q = %v, err=%v, want requested directory mode 0700 on regular filesystem", filepath.Base(directory), info, err)
		}
	}
}

func TestProductionRuntimeUsesNativeWithInputBarrier(t *testing.T) {
	dependencies, err := productionRunDependencies()
	if err != nil {
		t.Fatal(err)
	}
	runtime := dependencies.newRuntime(agentconfig.Config{})
	if _, ok := runtime.(*misterruntime.Runtime); !ok {
		t.Fatalf("runtime = %T", runtime)
	}
	if !dependencies.inputBeforeInitialize {
		t.Fatal("input must precede initialization")
	}
	if dependencies.configureRuntime == nil {
		t.Fatal("replacement barrier missing")
	}
	if err := dependencies.configureRuntime(runtime, &compositionInput{}); err != nil {
		t.Fatal(err)
	}
}

func TestNativeCompositionWiresExplicitRecoveryCommand(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "started")
	reboot := filepath.Join(dir, "reboot")
	if err := os.WriteFile(reboot, []byte("#!/bin/sh\n: > '"+marker+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	oldArm, oldCancel := armReboot, cancelReboot
	t.Cleanup(func() { armReboot, cancelReboot = oldArm, oldCancel })
	armed := false
	armReboot = func(context.Context, rebootguard.Config) (rebootguard.Result, error) {
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatal("recovery command started before its backstop")
		}
		armed = true
		return rebootguard.Result{Armed: &rebootguard.Armed{}, Reason: "test backstop"}, nil
	}
	cancelReboot = func(*rebootguard.Armed) error { t.Error("successful reboot was canceled"); return nil }

	runtime := newNativeRuntime(&idleCompositionControl{}, reboot)
	if _, apiErr := runtime.RecoverDevelopment(context.Background()); apiErr != nil {
		t.Fatalf("recovery error = %#v", apiErr)
	}
	if !armed {
		t.Fatal("recovery reboot command bypassed its backstop")
	}
	deadline := time.Now().Add(250 * time.Millisecond)
	for {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("explicit recovery command was not started")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type idleCompositionControl struct {
	statusCalls      int
	stopCalls        int
	developmentCalls int
	developmentPath  string
}

func (c *idleCompositionControl) Protocol2Status(context.Context) (misterruntime.Protocol2Response, error) {
	c.statusCalls++
	return misterruntime.Protocol2Response{Protocol: 2, OK: true, State: "idle", Execution: "none", Version: "test"}, nil
}

func (c *idleCompositionControl) Protocol2Stop(context.Context) (misterruntime.Protocol2Response, error) {
	c.stopCalls++
	return misterruntime.Protocol2Response{Protocol: 2, OK: true, State: "idle", Execution: "none", Version: "test"}, nil
}

func (c *idleCompositionControl) Protocol2LoadDevelopmentRBF(_ context.Context, path string) (misterruntime.Protocol2Response, error) {
	c.developmentCalls++
	c.developmentPath = path
	generation := uint64(1)
	return misterruntime.Protocol2Response{Protocol: 2, OK: true, State: "running_development", Execution: "development", Generation: &generation, Version: "test"}, nil
}

func TestNativeCompositionReportsIdleAndLoadsDevelopmentAtTheVolatilePath(t *testing.T) {
	if err := os.Remove(developmentRBFPath); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Remove(developmentRBFPath + ".new"); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Remove(developmentRBFPath)
		_ = os.Remove(developmentRBFPath + ".new")
	})
	control := &idleCompositionControl{}
	dependencies, err := runtimeDependencies(control)
	if err != nil {
		t.Fatal(err)
	}
	runtime := dependencies.newRuntime(agentconfig.Config{})
	status := runtime.Reconcile(context.Background())
	if status.State != protocol.StateIdle || status.LastError != nil {
		t.Fatalf("status = %#v", status)
	}
	body := strings.NewReader("rbf")
	observed, attempted, apiErr := runtime.LoadDevelopmentRBF(context.Background(), 3, body)
	if observed != "" || !attempted || apiErr != nil {
		t.Fatalf("development = observed:%q attempted:%t error:%#v", observed, attempted, apiErr)
	}
	staged, err := os.ReadFile(developmentRBFPath)
	if err != nil || string(staged) != "rbf" {
		t.Fatalf("staged bytes = %q, error %v", staged, err)
	}
	if control.statusCalls != 2 || control.developmentCalls != 1 || control.developmentPath != developmentRBFPath || control.stopCalls != 0 {
		t.Fatalf("control calls = status:%d development:%d path:%q stop:%d", control.statusCalls, control.developmentCalls, control.developmentPath, control.stopCalls)
	}
}

func writeCompositionConfig(t *testing.T, extra string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.toml")
	content := `listen_address = "127.0.0.1:8182"
token = "test-token"
` + extra
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAgentCLIReportsRetiredSettingsWithoutPrivateDetails(t *testing.T) {
	for _, key := range []string{"mister_process_comm", "command_pipe", "core_name_file", "menu_rbf", "mgl_directory", "private_unknown_setting"} {
		t.Run(key, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "private-agent-config.toml")
			content := "listen_address = \"127.0.0.1:8182\"\ntoken = \"private-secret-token\"\n" + key + " = \"/private/setting-value\"\n"
			if err := os.WriteFile(path, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			command := exec.Command(os.Args[0], "-test.run=^TestAgentStartupCLIProcess$")
			command.Env = append(os.Environ(), "FOGCAST_STARTUP_TEST_CONFIG="+path)
			output, err := command.CombinedOutput()
			if err == nil {
				t.Fatal("CLI accepted retired or unknown setting")
			}
			message := string(output)
			if key == "private_unknown_setting" {
				if message != "mister-agent: startup failed\n" {
					t.Fatalf("unexpected private error: %q", message)
				}
			} else if !strings.Contains(message, "remove retired Main settings") || !strings.Contains(message, key) || !strings.Contains(message, "FES packages") {
				t.Fatalf("missing actionable error: %q", message)
			}
			for _, private := range []string{path, "private-secret-token", "/private/setting-value"} {
				if strings.Contains(message, private) {
					t.Fatal("CLI leaked private configuration")
				}
			}
		})
	}
}

func TestAgentStartupCLIProcess(t *testing.T) {
	path := os.Getenv("FOGCAST_STARTUP_TEST_CONFIG")
	if path == "" {
		return
	}
	flag.CommandLine = flag.NewFlagSet("mister-agent", flag.ExitOnError)
	os.Args = []string{"mister-agent", "--config", path}
	main()
}

func TestRunDurableLibraryAvailability(t *testing.T) {
	for _, scenario := range []struct {
		name                    string
		prepareErr, errorOnOpen bool
		wantStatus, opens       int
	}{
		{"blocked preparation", true, false, 503, 0}, {"broken library", false, true, 503, 1}, {"available", false, false, 200, 1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			opened := 0
			deps := runDependencies{
				prepareDataPartition: func() error {
					if scenario.prepareErr {
						return errors.New("trial")
					}
					return nil
				},
				openCorePackages: func() (*kitpackages.Store, error) {
					opened++
					if scenario.errorOnOpen {
						return nil, errors.New("broken library")
					}
					return kitpackages.New(filepath.Join(t.TempDir(), "library"))
				},
				openCache: func(targetcache.Config, ...targetcache.Option) (agent.ContentStore, error) {
					return &compositionStore{}, nil
				},
				newRuntime: func(agentconfig.Config) agent.Runtime { return &compositionRuntime{} },
				serve: func(server *http.Server) error {
					request := httptest.NewRequest("GET", "/v1/core-packages", nil)
					request.Header.Set("Authorization", "Bearer test-token")
					result := httptest.NewRecorder()
					server.Handler.ServeHTTP(result, request)
					if result.Code != scenario.wantStatus {
						t.Fatalf("inventory status %d: %s", result.Code, result.Body.String())
					}
					cancel()
					return http.ErrServerClosed
				},
			}
			if err := runWithDependencies(ctx, writeCompositionConfig(t, ""), slog.New(slog.NewJSONHandler(io.Discard, nil)), deps); err != nil {
				t.Fatal(err)
			}
			if opened != scenario.opens {
				t.Fatalf("opened %d", opened)
			}
		})
	}
}

func TestStartupOverlapsPackageRecoveryWithBootVerification(t *testing.T) {
	verificationStarted := make(chan struct{})
	overlapped := make(chan bool, 1)
	deps := runDependencies{
		prepareDataPartition: func() error { return nil },
		openCorePackages: func() (*kitpackages.Store, error) {
			select {
			case <-verificationStarted:
				overlapped <- true
			case <-time.After(time.Second):
				overlapped <- false
			}
			return nil, errors.New("test unavailable package store")
		},
		openCache: func(targetcache.Config, ...targetcache.Option) (agent.ContentStore, error) {
			return &compositionStore{}, nil
		},
		newRuntime: func(agentconfig.Config) agent.Runtime { return &compositionRuntime{} },
		newUpdate: func(*agent.Coordinator, func(context.Context) error) (*applianceupdate.Service, error) {
			close(verificationStarted)
			return nil, errors.New("test boot verification failed")
		},
		serve: func(*http.Server) error { t.Fatal("served before boot verification passed"); return nil },
	}
	err := runWithDependencies(context.Background(), writeCompositionConfig(t, ""), slog.New(slog.NewJSONHandler(io.Discard, nil)), deps)
	if err == nil || !strings.Contains(err.Error(), "boot identity") {
		t.Fatalf("boot verification failure: %v", err)
	}
	if !<-overlapped {
		t.Fatal("package recovery serialized before independent boot verification")
	}
}

func TestStartupJoinsPackageRecoveryOnCacheFailure(t *testing.T) {
	release := make(chan struct{})
	finished := make(chan struct{})
	deps := runDependencies{
		prepareDataPartition: func() error { return nil },
		openCorePackages: func() (*kitpackages.Store, error) {
			<-release
			defer close(finished)
			return nil, errors.New("test package open finished")
		},
		openCache: func(targetcache.Config, ...targetcache.Option) (agent.ContentStore, error) {
			close(release)
			return nil, errors.New("test cache failed")
		},
	}
	err := runWithDependencies(context.Background(), writeCompositionConfig(t, ""), slog.New(slog.NewJSONHandler(io.Discard, nil)), deps)
	if err == nil || !strings.Contains(err.Error(), "target cache") {
		t.Fatalf("cache failure: %v", err)
	}
	select {
	case <-finished:
	default:
		t.Fatal("startup returned while package recovery remained active")
	}
}

func TestOpenHdmiPrShellStoreConfiguresTrustPolicyAndFallbackRoot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shells")
	factoryDir := filepath.Join(t.TempDir(), "factory")
	keyHex := strings.Repeat("11", 32)
	opts, store, err := openHdmiPrShellStore(agentconfig.Config{
		HdmiPrShellTrustKeys:        []string{keyHex},
		HdmiPrShellRequireSignature: false,
	}, false, dir, factoryDir)
	if err != nil {
		t.Fatalf("openHdmiPrShellStore: %v", err)
	}
	if !opts.RequireSignature || len(opts.TrustedKeys) != 1 || !store.PolicyRequired() {
		t.Fatalf("expected PolicyRequired when trust keys are configured (opts=%+v)", opts)
	}
	inv, err := store.List(context.Background())
	if err != nil || !inv.RequireSignature || len(inv.TrustedKeyIDs) != 1 {
		t.Fatalf("inventory = %+v err=%v", inv, err)
	}

	badOpts, _, err := openHdmiPrShellStore(agentconfig.Config{
		HdmiPrShellTrustKeys: []string{"bad-key"},
	}, false, filepath.Join(t.TempDir(), "bad"), factoryDir)
	if err == nil || !badOpts.RequireSignature {
		t.Fatalf("expected invalid trust key to fail closed with RequireSignature=true, got err=%v opts=%+v", err, badOpts)
	}
}
