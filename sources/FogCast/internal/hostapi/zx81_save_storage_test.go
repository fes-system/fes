package hostapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
)

type zx81SaveStorageAPIService struct {
	fakeService
	saves   []catalog.ZX81SaveEntry
	deleted []string
}

func (s *zx81SaveStorageAPIService) ListAllZX81Saves(context.Context) ([]catalog.ZX81SaveEntry, error) {
	return s.saves, nil
}

func (s *zx81SaveStorageAPIService) DeleteZX81Save(_ context.Context, gameID, mediaID string) (fogcast.UnusedMediaCleanup, error) {
	s.deleted = append(s.deleted, gameID+"/"+mediaID)
	return fogcast.UnusedMediaCleanup{DeletedObjects: 1, DeletedBytes: 3}, nil
}

// Settings › Storage lists every saved program with its machine and deletes
// one by its machine and digest.
func TestZX81SaveStorageRoutes(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	service := &zx81SaveStorageAPIService{saves: []catalog.ZX81SaveEntry{{
		ZX81Save:  catalog.ZX81Save{GameID: "g1", MediaID: digest, Name: "Saved program 2026-12-30 10:00", Size: 3, CreatedAt: 7},
		GameTitle: "ZX81",
	}}}
	handler := hostapi.New(service)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/library/storage/zx81-saves", nil))
	var listed struct {
		Programs []map[string]any `json:"programs"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil || w.Code != http.StatusOK || len(listed.Programs) != 1 ||
		listed.Programs[0]["machine"] != "ZX81" || listed.Programs[0]["media_id"] != digest || listed.Programs[0]["game_id"] != "g1" {
		t.Fatalf("list = %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "http://127.0.0.1/api/v1/library/storage/zx81-saves/g1/"+digest, nil))
	if w.Code != http.StatusOK || len(service.deleted) != 1 || service.deleted[0] != "g1/"+digest {
		t.Fatalf("delete = %d %s %v", w.Code, w.Body, service.deleted)
	}
	w = httptest.NewRecorder()
	hostapi.New(&fakeService{}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/library/storage/zx81-saves", nil))
	if w.Code != http.StatusNotImplemented {
		t.Fatalf("host without saves = %d", w.Code)
	}
}

// The real host service serves both routes.
var _ interface {
	ListAllZX81Saves(context.Context) ([]catalog.ZX81SaveEntry, error)
	DeleteZX81Save(context.Context, string, string) (fogcast.UnusedMediaCleanup, error)
} = (*fogcast.Service)(nil)
