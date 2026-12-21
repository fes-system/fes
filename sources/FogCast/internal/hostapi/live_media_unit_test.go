package hostapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestLiveMediaRoutesRequireExplicitUnitAndKeepPerUnitNames(t *testing.T) {
	packageID := strings.Repeat("a", 64)
	tape := protocol.SpectrumTapeInterface()
	disk := protocol.SpectrumDiskInterface()
	status := protocol.Status{
		State: protocol.StateActive, Development: true,
		CorePackage: &protocol.CorePackageStatus{
			PackageID: packageID, Generation: 5,
			ABI: protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1},
			ActiveInterfaces: []protocol.RuntimeInterface{
				{ID: tape.ID, Major: tape.Major, Minor: tape.Minor},
				{ID: disk.ID, Major: disk.Major, Minor: disk.Minor},
			},
			MediaUnits: []protocol.MediaUnitStatus{
				{Unit: protocol.SpectrumTapeUnit, Interface: tape, MinBytes: uint32(protocol.SpectrumTapeMinBytes), MaxBytes: uint32(protocol.SpectrumTapeMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitReady},
				{Unit: protocol.SpectrumDiskUnit, Interface: disk, MinBytes: uint32(protocol.SpectrumDiskMinBytes), MaxBytes: uint32(protocol.SpectrumDiskMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitReady},
			},
		},
	}
	service := &liveMediaService{fakeService: fakeService{status: status, sessionTarget: "dev"}}
	handler := hostapi.New(service)
	var session struct{ ID string }
	if err := json.Unmarshal(serve(t, handler, http.MethodGet, "/api/v1/session").Body.Bytes(), &session); err != nil || session.ID == "" {
		t.Fatalf("session: %v", err)
	}

	post := func(path, body, contentType string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.Host = "127.0.0.1"
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		r.Header.Set(protocol.HostSessionIDHeader, session.ID)
		protocol.DevelopmentMediaBinding{PackageID: packageID, Generation: 5, Target: "dev"}.SetHeaders(r.Header)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	// Missing unit on insert and empty/{} on clear must return 400 BAD_REQUEST with no_change:true.
	for _, tc := range []struct {
		path        string
		body        string
		contentType string
	}{
		{"/api/v1/session/live-media", `{"media_id":"` + strings.Repeat("b", 64) + `","name":"game.tzx"}`, "application/json"},
		{"/api/v1/session/live-media/clear", "", ""},
		{"/api/v1/session/live-media/clear", "{}", "application/json"},
		{"/api/v1/session/live-media/clear", `{"unit":0,"extra":1}`, "application/json"},
	} {
		w := post(tc.path, tc.body, tc.contentType)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"no_change":true`) {
			t.Fatalf("%s %s: status=%d body=%s", tc.path, tc.body, w.Code, w.Body)
		}
	}
	if service.replaceCalls != 0 || service.clearCalls != 0 {
		t.Fatalf("invalid requests reached service: replace=%d clear=%d", service.replaceCalls, service.clearCalls)
	}

	// Insert unit 0 (tape), then insert and eject unit 1 (disk); unit 0's name must remain intact
	// and media_names must reflect every ready unit independently.
	if w := post("/api/v1/session/live-media", `{"unit":0,"media_id":"`+strings.Repeat("b", 64)+`","name":"game.tzx"}`, "application/json"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"media_name":"game.tzx"`) || !strings.Contains(w.Body.String(), `"media_names":{"0":"game.tzx"}`) {
		t.Fatalf("insert unit 0: %d %s", w.Code, w.Body)
	}
	if w := post("/api/v1/session/live-media", `{"unit":1,"media_id":"`+strings.Repeat("c", 64)+`","name":"disc.dsk"}`, "application/json"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"media_name":"game.tzx"`) || !strings.Contains(w.Body.String(), `"media_names":{"0":"game.tzx","1":"disc.dsk"}`) {
		t.Fatalf("insert unit 1 clobbered unit 0 name: %d %s", w.Code, w.Body)
	}
	if w := post("/api/v1/session/live-media/clear", `{"unit":1}`, "application/json"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"media_name":"game.tzx"`) || !strings.Contains(w.Body.String(), `"media_names":{"0":"game.tzx"}`) || strings.Contains(w.Body.String(), `"media_ejected"`) {
		t.Fatalf("eject unit 1 clobbered unit 0 name: %d %s", w.Code, w.Body)
	}
}
