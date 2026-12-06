package hostclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLibraryScanAndSuggestionsClient(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/library/scan":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"generation":2,"running":true,"roots":[{"root_id":"lib-spectrum","system":"spectrum","state":"scanning","checked":12,"unrecognised":1}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/scan":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"generation":2,"running":false,"roots":[{"root_id":"lib-spectrum","system":"spectrum","state":"done","checked":40,"games":38,"added":38,"unrecognised":2}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/suggestions":
			if got := r.URL.Query().Get("system"); got != "spectrum" {
				t.Fatalf("system query = %q, want spectrum", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"suggestions":[{"system":"spectrum","label":"media/games/Spectrum","path":"/media/games/Spectrum","rel_path":"games/Spectrum","game_count":38,"already_added":false}]}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	client := NewClient(server.URL, nil)
	ctx := context.Background()

	started, err := client.StartLibraryScan(ctx)
	if err != nil || !started.Running || started.Generation != 2 || len(started.Roots) != 1 || started.Roots[0].Checked != 12 {
		t.Fatalf("StartLibraryScan = %+v, err=%v", started, err)
	}
	status, err := client.LibraryScanStatus(ctx)
	if err != nil || status.Running || status.Roots[0].Games != 38 || status.Roots[0].Unrecognised != 2 {
		t.Fatalf("LibraryScanStatus = %+v, err=%v", status, err)
	}
	suggestions, err := client.LibrarySuggestions(ctx, "spectrum")
	if err != nil || len(suggestions) != 1 || suggestions[0].GameCount != 38 || suggestions[0].RelPath != "games/Spectrum" {
		t.Fatalf("LibrarySuggestions = %+v, err=%v", suggestions, err)
	}
}
