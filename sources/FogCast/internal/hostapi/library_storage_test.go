package hostapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
)

type stubDataPartitionExpander struct {
	status    hostclient.DataPartitionStatus
	expandErr error
	calls     int
}

func (s *stubDataPartitionExpander) InspectDataPartition(context.Context) (hostclient.DataPartitionStatus, error) {
	return s.status, nil
}

func (s *stubDataPartitionExpander) ExpandDataPartition(context.Context) (hostclient.DataPartitionExpandResult, error) {
	s.calls++
	if s.expandErr != nil {
		return hostclient.DataPartitionExpandResult{}, s.expandErr
	}
	action := s.status.Action
	s.status.Action = "none"
	s.status.CanExpand = false
	s.status.CurrentBytes = s.status.TargetBytes
	s.status.ExpandableBytes = 0
	return hostclient.DataPartitionExpandResult{
		Action: action,
		Storage: hostclient.LibraryStorage{
			DataPartition: &s.status,
		},
	}, nil
}

// The storage routes run against the real catalog and are not served by the
// paired-kit or library-source listeners.
func TestLibraryStorageAPI(t *testing.T) {
	ctx := context.Background()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer target.Close()
	root := t.TempDir()
	config := filepath.Join(root, "config.toml")
	if err := os.WriteFile(config, []byte("base_url = "+strconv.Quote(target.URL)+"\ntoken = \"test-token\"\nrequest_timeout_seconds = 5\nupload_timeout_seconds = 2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(root, "index.sqlite3")
	service, err := fogcast.Open(ctx, fogcast.Paths{Config: config, Index: index, Staging: filepath.Join(root, "staging")}, target.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	store, err := catalog.Open(index)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	fresh, _, err := store.ImportCoreMedia(ctx, []byte("freshly picked"))
	if err != nil {
		t.Fatal(err)
	}
	handler := hostapi.New(service)
	call := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, "http://127.0.0.1"+path, nil))
		return w
	}
	w := call(http.MethodGet, "/api/v1/library/storage")
	var usage fogcast.LibraryStorage
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &usage) != nil {
		t.Fatalf("GET: %d %s", w.Code, w.Body.String())
	}
	// The fresh import is in its grace period; the catalog's own seed is not.
	if usage.MediaObjects != 2 || usage.UnusedObjects != 1 || usage.DiskTotalBytes <= 0 || usage.DiskFreeBytes <= 0 || usage.CatalogBytes <= 0 {
		t.Fatalf("usage: %+v", usage)
	}
	if w := call(http.MethodDelete, "/api/v1/library/storage/unused-media/"+fresh.MediaID); w.Code != http.StatusConflict {
		t.Fatalf("DELETE in grace period: %d %s", w.Code, w.Body.String())
	}
	if w := call(http.MethodDelete, "/api/v1/library/storage/unused-media/"+strings.Repeat("f", 64)); w.Code != http.StatusNotFound {
		t.Fatalf("DELETE unknown: %d %s", w.Code, w.Body.String())
	}
	w = call(http.MethodPost, "/api/v1/library/storage/unused-media/cleanup")
	var result fogcast.UnusedMediaCleanup
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil {
		t.Fatalf("POST: %d %s", w.Code, w.Body.String())
	}
	if result.DeletedObjects != 1 || result.Storage.MediaObjects != 1 || result.Storage.UnusedObjects != 0 {
		t.Fatalf("cleanup: %+v", result)
	}
	// Without a DataPartitionExpander attached, POST expand returns 400 UNSUPPORTED_OPERATION.
	if w := call(http.MethodPost, "/api/v1/library/storage/expand"); w.Code != http.StatusBadRequest {
		t.Fatalf("POST expand without expander: %d %s", w.Code, w.Body.String())
	}
	service.SetDataPartitionExpander(&stubDataPartitionExpander{
		status: hostclient.DataPartitionStatus{
			Available:       true,
			Action:          "expand",
			CanExpand:       true,
			PartitionIndex:  3,
			CurrentBytes:    8 << 30,
			TargetBytes:     64 << 30,
			DiskBytes:       64 << 30,
			ExpandableBytes: 56 << 30,
		},
	})
	w = call(http.MethodGet, "/api/v1/library/storage")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &usage) != nil {
		t.Fatalf("GET with expander: %d %s", w.Code, w.Body.String())
	}
	if usage.DataPartition == nil || !usage.DataPartition.CanExpand || usage.DataPartition.Action != "expand" {
		t.Fatalf("expected expandable DataPartition in GET, got %+v", usage.DataPartition)
	}
	w = call(http.MethodPost, "/api/v1/library/storage/expand")
	var expandRes hostclient.DataPartitionExpandResult
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &expandRes) != nil {
		t.Fatalf("POST expand: %d %s", w.Code, w.Body.String())
	}
	if expandRes.Action != "expand" || expandRes.Storage.DataPartition == nil || expandRes.Storage.DataPartition.CanExpand {
		t.Fatalf("unexpected expand response: %+v", expandRes)
	}
	service.SetDataPartitionExpander(&stubDataPartitionExpander{
		expandErr: fogcast.ErrDataPartitionExpandBlocked,
	})
	if w := call(http.MethodPost, "/api/v1/library/storage/expand"); w.Code != http.StatusConflict {
		t.Fatalf("POST expand when blocked: %d %s", w.Code, w.Body.String())
	}
	restrictedService := &librarySourceConfigService{fakeService: fakeService{connection: fogcast.TargetConnection{TargetID: launcherID}}}
	paired, err := hostapi.NewLauncherHandler(hostapi.New(restrictedService), hostapi.LauncherConfig{Token: launcherToken, TargetID: launcherID})
	if err != nil {
		t.Fatal(err)
	}
	source := hostapi.NewLibrarySourceHandler(&cassetteSource{}, launcherToken)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/library/storage"},
		{http.MethodPost, "/api/v1/library/storage/unused-media/cleanup"},
		{http.MethodDelete, "/api/v1/library/storage/unused-media/" + fresh.MediaID},
		{http.MethodPost, "/api/v1/library/storage/expand"},
	} {
		for name, handler := range map[string]http.Handler{"paired": paired, "source": source} {
			w := kitCall(handler, tc.method, tc.path, launcherToken, launcherID, "")
			if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s route exposed: %d %s", name, w.Code, w.Body.String())
			}
		}
	}
}
