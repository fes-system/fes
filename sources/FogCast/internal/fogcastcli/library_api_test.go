package fogcastcli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestRunHostAPIScanSyncAsyncAndError(t *testing.T) {
	prev := libraryScanPollInterval
	libraryScanPollInterval = time.Millisecond
	t.Cleanup(func() { libraryScanPollInterval = prev })

	t.Run("sync 200 JSON and human", func(t *testing.T) {
		var posts atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/api/v1/library/scan" {
				t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
				return
			}
			posts.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(fogcast.LibraryScanStatus{
				Generation: 1,
				Running:    false,
				Roots: []fogcast.LibraryScanRoot{
					{RootID: "genesis-main", System: protocol.SystemMegaDrive, Added: 1, Updated: 2, Unchanged: 3, Invalid: 4, Missing: 5},
					{RootID: "snes-main", System: protocol.SystemSNES, Offline: true, Reason: "/secret/path"},
				},
			})
		}))
		defer server.Close()

		var stdout, stderr bytes.Buffer
		exit := Run(context.Background(), []string{"--api", server.URL, "--json", "scan"}, &stdout, &stderr, failOpen(t))
		if exit != 0 || stderr.Len() != 0 || posts.Load() != 1 {
			t.Fatalf("exit=%d posts=%d stdout=%s stderr=%s", exit, posts.Load(), stdout.String(), stderr.String())
		}
		var got scanResult
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || len(got.Roots) != 2 || got.Roots[0].Added != 1 || !got.Roots[1].Offline {
			t.Fatalf("unexpected scan JSON: %s err=%v", stdout.String(), err)
		}
		if strings.Contains(stdout.String(), "/secret/path") {
			t.Fatalf("leaked private reason: %s", stdout.String())
		}

		stdout.Reset()
		stderr.Reset()
		exit = Run(context.Background(), []string{"--api", server.URL, "scan"}, &stdout, &stderr, failOpen(t))
		if exit != 0 || stderr.Len() != 0 || !strings.Contains(stdout.String(), "genesis-main") || !strings.Contains(stdout.String(), "offline") {
			t.Fatalf("human exit=%d stdout=%q stderr=%q", exit, stdout.String(), stderr.String())
		}
	})

	t.Run("async 202 polls until complete", func(t *testing.T) {
		var gets atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/api/v1/library/scan":
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(fogcast.LibraryScanStatus{Generation: 2, Running: true})
			case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/scan":
				n := gets.Add(1)
				if n == 1 {
					_ = json.NewEncoder(w).Encode(fogcast.LibraryScanStatus{Generation: 2, Running: true})
					return
				}
				_ = json.NewEncoder(w).Encode(fogcast.LibraryScanStatus{
					Generation: 2,
					Running:    false,
					Roots:      []fogcast.LibraryScanRoot{{RootID: "psx-main", System: protocol.System("psx"), Added: 3}},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		var stdout, stderr bytes.Buffer
		exit := Run(context.Background(), []string{"--api", server.URL, "--json", "scan"}, &stdout, &stderr, failOpen(t))
		if exit != 0 || stderr.Len() != 0 || gets.Load() != 2 || !strings.Contains(stdout.String(), `"root_id":"psx-main"`) {
			t.Fatalf("exit=%d gets=%d stdout=%s stderr=%s", exit, gets.Load(), stdout.String(), stderr.String())
		}
	})

	t.Run("async error fails scan phase", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(fogcast.LibraryScanStatus{Generation: 3, Running: true})
				return
			}
			_ = json.NewEncoder(w).Encode(fogcast.LibraryScanStatus{Generation: 3, Running: false, Error: "private failure"})
		}))
		defer server.Close()

		var stdout, stderr bytes.Buffer
		exit := Run(context.Background(), []string{"--api", server.URL, "--json", "scan"}, &stdout, &stderr, failOpen(t))
		if exit != 1 || !strings.Contains(stdout.String(), `"phase":"scan"`) || strings.Contains(stdout.String(), "private failure") {
			t.Fatalf("exit=%d stdout=%s stderr=%s", exit, stdout.String(), stderr.String())
		}
	})
}

func TestRunHostAPIGamesSearchAndRecents(t *testing.T) {
	var queries []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/games" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		queries = append(queries, r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		q := r.URL.Query()
		if q.Get("collection") == "recents" {
			_ = json.NewEncoder(w).Encode(hostGamesResponse{
				Games: []hostGameEntry{{ID: "recent-1", Title: "Recent Game", System: protocol.SystemSNES, State: catalog.SourceStateAvailable, RootOnline: true, ContentPrepared: true}},
			})
			return
		}
		switch q.Get("cursor") {
		case "":
			_ = json.NewEncoder(w).Encode(hostGamesResponse{
				Games:      []hostGameEntry{{ID: "g-z", Title: "Zulu", System: protocol.SystemSNES, State: catalog.SourceStateAvailable, RootOnline: true}},
				NextCursor: "cur-1",
			})
		case "cur-1":
			_ = json.NewEncoder(w).Encode(hostGamesResponse{
				Games: []hostGameEntry{{ID: "g-a", Title: "Alpha", System: protocol.SystemMegaDrive, State: catalog.SourceStateAvailable, RootOnline: true, ContentPrepared: true}},
			})
		default:
			http.Error(w, "bad cursor", http.StatusBadRequest)
		}
	}))
	defer server.Close()

	// games: paginated, sorted Alpha before Zulu, content_prepared -> content_cached.
	var stdout, stderr bytes.Buffer
	exit := Run(context.Background(), []string{"--api", server.URL, "--json", "games"}, &stdout, &stderr, failOpen(t))
	if exit != 0 || stderr.Len() != 0 {
		t.Fatalf("games exit=%d stdout=%s stderr=%s", exit, stdout.String(), stderr.String())
	}
	var got gamesResult
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Games) != 2 || got.Games[0].ID != "g-a" || !got.Games[0].ContentCached || got.Games[1].ID != "g-z" || got.Games[1].ContentCached {
		t.Fatalf("unexpected games result: %+v", got.Games)
	}
	if len(queries) != 2 || !strings.Contains(queries[0], "grouped=0") || !strings.Contains(queries[0], "limit=200") || !strings.Contains(queries[1], "cursor=cur-1") {
		t.Fatalf("unexpected queries: %v", queries)
	}

	// search: forwards q and paginates.
	queries = nil
	stdout.Reset()
	stderr.Reset()
	exit = Run(context.Background(), []string{"--api", server.URL, "--json", "search", "mario bros"}, &stdout, &stderr, failOpen(t))
	if exit != 0 || stderr.Len() != 0 || len(queries) != 2 || !strings.Contains(queries[0], "q=mario+bros") {
		t.Fatalf("search exit=%d queries=%v stdout=%s stderr=%s", exit, queries, stdout.String(), stderr.String())
	}

	// recents: single page with collection=recents&grouped=0&limit=50.
	queries = nil
	stdout.Reset()
	stderr.Reset()
	exit = Run(context.Background(), []string{"--api", server.URL, "--json", "recents"}, &stdout, &stderr, failOpen(t))
	if exit != 0 || stderr.Len() != 0 || len(queries) != 1 ||
		!strings.Contains(queries[0], "collection=recents") || !strings.Contains(queries[0], "grouped=0") || !strings.Contains(queries[0], "limit=50") {
		t.Fatalf("recents exit=%d queries=%v stdout=%s stderr=%s", exit, queries, stdout.String(), stderr.String())
	}
}

func TestRunHostAPIGamesRejectsRepeatedCursor(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(hostGamesResponse{NextCursor: "loop"})
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	exit := Run(context.Background(), []string{"--api", server.URL, "--json", "games"}, &stdout, &stderr, failOpen(t))
	if exit != 1 || !strings.Contains(stdout.String(), `"phase":"games"`) {
		t.Fatalf("exit=%d stdout=%s stderr=%s", exit, stdout.String(), stderr.String())
	}
}

func TestRunHostAPIFavoriteAndUnfavorite(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/library/favorites/missing-game" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"GAME_NOT_FOUND","message":"game was not found"}}`))
			return
		}
		if r.URL.Path != "/api/v1/library/favorites/game-1" {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodPut:
			_, _ = w.Write([]byte(`{"id":"game-1","favorite":true}`))
		case http.MethodDelete:
			_, _ = w.Write([]byte(`{"id":"game-1","favorite":false}`))
		default:
			http.Error(w, "method", http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()

	for _, tc := range []struct {
		args []string
		want string
		exit int
	}{
		{[]string{"--api", server.URL, "--json", "favorite", "game-1"}, `"favorite":true`, 0},
		{[]string{"--api", server.URL, "--json", "unfavorite", "game-1"}, `"favorite":false`, 0},
		{[]string{"--api", server.URL, "--json", "favorite", "missing-game"}, `"code":"ROM_NOT_FOUND"`, 1},
		{[]string{"--api", server.URL, "--json", "favorite", "bad/id"}, `"code":"BAD_REQUEST"`, 1},
	} {
		var stdout, stderr bytes.Buffer
		exit := Run(context.Background(), tc.args, &stdout, &stderr, failOpen(t))
		if exit != tc.exit || !strings.Contains(stdout.String(), tc.want) {
			t.Fatalf("args=%v exit=%d want=%d stdout=%s stderr=%s", tc.args, exit, tc.exit, stdout.String(), stderr.String())
		}
	}
}

func TestRunHostAPIHealth(t *testing.T) {
	for _, tc := range []struct {
		name      string
		body      string
		wantExit  int
		wantMatch string
	}{
		{
			name:      "ready",
			body:      `{"ready":true,"target":{"reachable":true,"ready":true,"api_version":"1.0"}}`,
			wantExit:  0,
			wantMatch: `"ready":true`,
		},
		{
			name:      "reachable not ready",
			body:      `{"ready":true,"target":{"reachable":true,"ready":false,"api_version":"1.0"}}`,
			wantExit:  1,
			wantMatch: `"ready":false`,
		},
		{
			name:      "unreachable",
			body:      `{"ready":true,"target":{"reachable":false,"ready":false}}`,
			wantExit:  1,
			wantMatch: `"code":"MISTER_UNAVAILABLE"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/health" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			var stdout, stderr bytes.Buffer
			exit := Run(context.Background(), []string{"--api", server.URL, "--json", "health"}, &stdout, &stderr, failOpen(t))
			if exit != tc.wantExit || !strings.Contains(stdout.String(), tc.wantMatch) {
				t.Fatalf("exit=%d want=%d stdout=%s stderr=%s", exit, tc.wantExit, stdout.String(), stderr.String())
			}
		})
	}
}

func TestRunAPIFlagRefusalsAndPrecedence(t *testing.T) {
	inspectPath := writeCLIPackage(t, false)
	t.Setenv("FOGCAST_API", "")

	for _, tc := range []struct {
		name string
		args []string
		code string
	}{
		{"media-scan with api", []string{"--api", "http://127.0.0.1:9999", "--json", "media-scan"}, `"code":"UNSUPPORTED_OPERATION"`},
		{"facets-sync with api", []string{"--api", "http://127.0.0.1:9999", "--json", "facets-sync"}, `"code":"UNSUPPORTED_OPERATION"`},
		{"core-inspect with api", []string{"--api", "http://127.0.0.1:9999", "--json", "core-inspect", inspectPath}, `"code":"UNSUPPORTED_OPERATION"`},
		{"api and config combined", []string{"--api", "http://127.0.0.1:9999", "--config", filepath.Join(t.TempDir(), "c.toml"), "--json", "games"}, `"code":"BAD_REQUEST"`},
		{"empty api flag", []string{"--api", "", "--json", "games"}, `"code":"BAD_REQUEST"`},
		{"invalid api flag", []string{"--api", "ftp://example.invalid", "--json", "games"}, `"code":"BAD_REQUEST"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			exit := Run(context.Background(), tc.args, &stdout, &stderr, failOpen(t))
			if exit != 1 || !strings.Contains(stdout.String(), tc.code) {
				t.Fatalf("exit=%d stdout=%s stderr=%s", exit, stdout.String(), stderr.String())
			}
		})
	}

	// FOGCAST_API routes library commands when --config is absent.
	var apiHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"games":[]}`))
	}))
	defer server.Close()
	t.Setenv("FOGCAST_API", server.URL)

	var stdout, stderr bytes.Buffer
	if exit := Run(context.Background(), []string{"--json", "games"}, &stdout, &stderr, failOpen(t)); exit != 0 || apiHits.Load() != 1 {
		t.Fatalf("env games exit=%d hits=%d stdout=%s stderr=%s", exit, apiHits.Load(), stdout.String(), stderr.String())
	}

	// --config takes precedence over FOGCAST_API and opens the local service.
	cfgPath := filepath.Join(t.TempDir(), "local.toml")
	if err := os.WriteFile(cfgPath, []byte("token = \"test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var openedLocal bool
	stdout.Reset()
	stderr.Reset()
	if exit := Run(context.Background(), []string{"--config", cfgPath, "--json", "games"}, &stdout, &stderr, func(context.Context, fogcast.Paths) (Service, error) {
		openedLocal = true
		return &fakeService{}, nil
	}); exit != 0 || !openedLocal || apiHits.Load() != 1 {
		t.Fatalf("config precedence exit=%d opened=%v hits=%d", exit, openedLocal, apiHits.Load())
	}

	// FOGCAST_API does not break local core-inspect.
	stdout.Reset()
	stderr.Reset()
	if exit := Run(context.Background(), []string{"--json", "core-inspect", inspectPath}, &stdout, &stderr, failOpen(t)); exit != 0 || !strings.Contains(stdout.String(), `"package_id":"`) {
		t.Fatalf("core-inspect with env exit=%d stdout=%s stderr=%s", exit, stdout.String(), stderr.String())
	}
}
