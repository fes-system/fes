package hostapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

type discService struct {
	Service
	prepared string
	err      error
}

func (s *discService) PrepareDisc(_ context.Context, gameID string) error {
	s.prepared = gameID
	return s.err
}

func (s *discService) DiscProgress() fogcast.DiscProgress {
	return fogcast.DiscProgress{GameID: "psx-disc", DoneBytes: 42, TotalBytes: 100}
}

func TestDiscRoutesPrepareAndReportProgress(t *testing.T) {
	service := &discService{}
	mux := http.NewServeMux()
	registerDiscRoutes(mux, service)
	send := func(method, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/v1/session/disc", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	if w := send(http.MethodGet, ""); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"game_id":"psx-disc","done_bytes":42,"total_bytes":100}` {
		t.Fatalf("progress %d %s", w.Code, w.Body)
	}
	if w := send(http.MethodPost, `{"game_id":"../x"}`); w.Code != http.StatusBadRequest || service.prepared != "" {
		t.Fatalf("invalid game: %d, prepared %q", w.Code, service.prepared)
	}
	if w := send(http.MethodPost, `{"game_id":"psx-disc"}`); w.Code != http.StatusNoContent || service.prepared != "psx-disc" {
		t.Fatalf("prepare: %d, prepared %q", w.Code, service.prepared)
	}
	service.err = &protocol.APIError{Code: protocol.CodeCacheFull, Message: "target cache has insufficient safe capacity"}
	if w := send(http.MethodPost, `{"game_id":"psx-disc"}`); w.Code < 400 || !strings.Contains(w.Body.String(), "FES has no room left on its SD card") {
		t.Fatalf("full card: %d %s", w.Code, w.Body)
	}
}
