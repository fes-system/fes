package hostapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type coreMediaAPIService struct {
	coreLibraryAPIService
	calls   int
	created bool
	err     error
	args    []string
}

func (s *coreMediaAPIService) ImportCoreMedia(_ context.Context, size int64, body io.Reader) (catalog.CoreMedia, bool, error) {
	s.calls++
	hash := sha256.New()
	n, err := io.CopyBuffer(hash, io.LimitReader(body, catalog.MaxCoreMediaBytes+1), make([]byte, 64<<10))
	if err != nil || n != size || n < 1 || n > catalog.MaxCoreMediaBytes {
		return catalog.CoreMedia{}, false, &protocol.APIError{Code: protocol.CodeBadRequest}
	}
	return catalog.CoreMedia{MediaID: hex.EncodeToString(hash.Sum(nil)), Size: size}, s.created, s.err
}
func (s *coreMediaAPIService) CoreMedia(_ context.Context, id string) (catalog.CoreMedia, error) {
	s.calls++
	return catalog.CoreMedia{MediaID: id, Size: 3}, s.err
}
func (s *coreMediaAPIService) CreateCoreMediaEntry(_ context.Context, title, pkg string, media []catalog.SlotMedia) (catalog.CoreEntry, error) {
	s.calls++
	s.args = []string{title, pkg}
	for _, m := range media {
		s.args = append(s.args, strconv.Itoa(int(m.Unit))+":"+m.Role+":"+m.MediaID)
	}
	return catalog.CoreEntry{Title: title, PackageID: pkg, Media: media}, s.err
}
func (s *coreMediaAPIService) CreateCoreCartridgeEntry(_ context.Context, title, pkg, id string, fw bool) (catalog.CoreEntry, error) {
	s.calls++
	s.args = []string{title, pkg, "cartridge", id}
	if fw {
		s.args = append(s.args, "firmware")
	}
	return catalog.CoreEntry{Title: title, PackageID: pkg, Media: []catalog.SlotMedia{{Unit: 0, Role: "blob", MediaID: id}}, FirmwareRequired: fw}, s.err
}
func (s *coreMediaAPIService) SelectCoreEntryMedia(_ context.Context, game, pkg string, unit uint8, expected, role, id string) (catalog.CoreEntry, error) {
	s.calls++
	s.args = []string{game, pkg, strconv.Itoa(int(unit)), expected, role, id}
	var media []catalog.SlotMedia
	if id != "" {
		media = []catalog.SlotMedia{{Unit: unit, Role: role, MediaID: id}}
	}
	return catalog.CoreEntry{GameID: game, PackageID: pkg, Media: media}, s.err
}
func (s *coreMediaAPIService) SetCoreEntryMediaName(_ context.Context, game, pkg string, unit uint8, id, name string) (catalog.CoreEntry, error) {
	s.calls++
	s.args = []string{game, pkg, strconv.Itoa(int(unit)), id, name}
	return catalog.CoreEntry{GameID: game, PackageID: pkg, Media: []catalog.SlotMedia{{Unit: unit, Role: "cassette", MediaID: id, Name: name}}}, s.err
}
func (s *coreMediaAPIService) SetCoreEntryMediaSet(_ context.Context, game, pkg string, unit uint8, first string, expectedMore []string, more []catalog.SetMedia) (catalog.CoreEntry, error) {
	s.calls++
	s.args = []string{game, pkg, strconv.Itoa(int(unit)), first, strings.Join(expectedMore, ",")}
	for _, m := range more {
		s.args = append(s.args, m.MediaID+"="+m.MediaName)
	}
	return catalog.CoreEntry{GameID: game, PackageID: pkg, Media: []catalog.SlotMedia{{Unit: unit, Role: "disk", MediaID: first, More: more}}}, s.err
}
func (s *coreMediaAPIService) TargetConnection() fogcast.TargetConnection {
	return fogcast.TargetConnection{TargetID: launcherID, State: "ready"}
}
func mediaRequest(handler http.Handler, method, path, body, content string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "127.0.0.1"
	if content != "" {
		req.Header.Set("Content-Type", content)
	}
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, req)
	return out
}

func TestCoreMediaImportHeadersAndBounds(t *testing.T) {
	for _, tc := range []struct {
		name     string
		size     int64
		content  []string
		transfer []string
		body     string
		want     int
		calls    int
	}{
		{"one", 1, []string{"application/octet-stream"}, nil, "x", 201, 1},
		{"above development limit", 16385, []string{"application/octet-stream"}, nil, strings.Repeat("x", 16385), 201, 1},
		{"maximum", catalog.MaxCoreMediaBytes, []string{"application/octet-stream"}, nil, strings.Repeat("x", int(catalog.MaxCoreMediaBytes)), 201, 1},
		{"empty", 0, []string{"application/octet-stream"}, nil, "", 400, 0},
		{"oversize", catalog.MaxCoreMediaBytes + 1, []string{"application/octet-stream"}, nil, "x", 400, 0},
		{"unknown", -1, []string{"application/octet-stream"}, nil, "x", 400, 0},
		{"missing type", 1, nil, nil, "x", 400, 0},
		{"wrong type", 1, []string{"text/plain"}, nil, "x", 400, 0},
		{"parameter", 1, []string{"application/octet-stream; charset=utf-8"}, nil, "x", 400, 0},
		{"duplicate", 1, []string{"application/octet-stream", "application/octet-stream"}, nil, "x", 400, 0},
		{"chunked", 1, []string{"application/octet-stream"}, []string{"chunked"}, "x", 400, 0},
		{"short", 2, []string{"application/octet-stream"}, nil, "x", 400, 1},
		{"long", 1, []string{"application/octet-stream"}, nil, "xx", 400, 1},
		{"bounded reader", 1, []string{"application/octet-stream"}, nil, strings.Repeat("x", int(catalog.MaxCoreMediaBytes)+1), 400, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &coreMediaAPIService{created: true}
			req := httptest.NewRequest("POST", "/api/v1/core-media", strings.NewReader(tc.body))
			req.Host = "127.0.0.1"
			req.ContentLength = tc.size
			req.TransferEncoding = tc.transfer
			req.Header["Content-Type"] = tc.content
			out := httptest.NewRecorder()
			hostapi.New(s).ServeHTTP(out, req)
			if out.Code != tc.want || s.calls != tc.calls {
				t.Fatalf("status=%d calls=%d body=%s", out.Code, s.calls, out.Body)
			}
			if out.Code == 201 {
				var got catalog.CoreMedia
				if err := json.Unmarshal(out.Body.Bytes(), &got); err != nil || got.Size != tc.size || len(got.MediaID) != 64 {
					t.Fatalf("metadata=%+v err=%v", got, err)
				}
			}
		})
	}
	s := &coreMediaAPIService{}
	out := mediaRequest(hostapi.New(s), "POST", "/api/v1/core-media", "abc", "application/octet-stream")
	if out.Code != 200 || s.calls != 1 {
		t.Fatalf("deduplicated=%d calls=%d", out.Code, s.calls)
	}
}

func TestCoreMediaMetadata(t *testing.T) {
	id := strings.Repeat("a", 64)
	for _, tc := range []struct {
		path, body  string
		want, calls int
	}{
		{id, "", 200, 1}, {id, "{}", 400, 0}, {"bad", "", 400, 0}, {strings.ToUpper(id), "", 400, 0},
	} {
		s := &coreMediaAPIService{}
		out := mediaRequest(hostapi.New(s), "GET", "/api/v1/core-media/"+tc.path, tc.body, "")
		if out.Code != tc.want || s.calls != tc.calls {
			t.Fatalf("status=%d calls=%d %s", out.Code, s.calls, out.Body)
		}
		if out.Code == 200 && out.Body.String() != "{\"media_id\":\""+id+"\",\"size\":3}\n" {
			t.Fatalf("metadata=%s", out.Body)
		}
	}
}

func TestCoreMediaEntryCreateAndSelectShapes(t *testing.T) {
	pkg, id := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, tc := range []struct {
		name, method, path, body string
		want                     int
		args                     []string
	}{
		{"legacy", "POST", "", `{"title":"Core","package_id":"` + pkg + `"}`, 201, nil},
		{"create", "POST", "", `{"title":"Core","package_id":"` + pkg + `","media":[{"unit":0,"role":"blob","media_id":"` + id + `"}]}`, 201, []string{"Core", pkg, "0:blob:" + id}},
		{"create cartridge", "POST", "", `{"title":"Core","package_id":"` + pkg + `","cartridge_media_id":"` + id + `"}`, 201, []string{"Core", pkg, "cartridge", id}},
		{"set", "PUT", "/core-test/media", `{"unit":0,"expected_package_id":"` + pkg + `","expected_media_id":"","media_role":"blob","media_id":"` + id + `"}`, 200, []string{"core-test", pkg, "0", "", "blob", id}},
		{"clear", "PUT", "/core-test/media", `{"unit":0,"expected_package_id":"` + pkg + `","expected_media_id":"` + id + `","media_role":"","media_id":""}`, 200, []string{"core-test", pkg, "0", id, "", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &coreMediaAPIService{}
			out := mediaRequest(hostapi.New(s), tc.method, "/api/v1/library/core-entries"+tc.path, tc.body, "application/json")
			if out.Code != tc.want || !reflect.DeepEqual(s.args, tc.args) {
				t.Fatalf("status=%d args=%v body=%s", out.Code, s.args, out.Body)
			}
			if tc.args != nil {
				var got catalog.CoreEntry
				if err := json.Unmarshal(out.Body.Bytes(), &got); err != nil {
					t.Fatalf("entry=%+v err=%v", got, err)
				}
				wantID := ""
				if tc.name == "create" || tc.name == "create cartridge" || tc.name == "set" {
					wantID = id
				}
				slot, _ := got.Slot(0)
				if slot.MediaID != wantID {
					t.Fatalf("entry=%+v want media=%q", got, wantID)
				}
			}
		})
	}
	// The old service interface remains sufficient for media-free creation.
	out := mediaRequest(hostapi.New(&coreLibraryAPIService{}), "POST", "/api/v1/library/core-entries", `{"title":"Core","package_id":"`+pkg+`"}`, "application/json")
	if out.Code != 201 {
		t.Fatal(out.Body)
	}
}

func TestCoreMediaSelectionRejectsIncompleteOrMalformedCAS(t *testing.T) {
	pkg, id := strings.Repeat("a", 64), strings.Repeat("b", 64)
	base := map[string]any{"unit": 0, "expected_package_id": pkg, "expected_media_id": "", "media_role": "blob", "media_id": id}
	for _, tc := range []struct {
		name, key string
		value     any
		remove    bool
	}{
		{"missing unit", "unit", nil, true},
		{"bad unit", "unit", 8, false},
		{"missing package", "expected_package_id", nil, true},
		{"null package", "expected_package_id", nil, false},
		{"empty package", "expected_package_id", "", false},
		{"missing media", "expected_media_id", nil, true},
		{"null media", "expected_media_id", nil, false},
		{"numeric media", "expected_media_id", 1, false},
		{"bad expected media", "expected_media_id", "bad", false},
		{"bad role", "media_role", "cartridge", false},
		{"missing role", "media_role", nil, true},
		{"missing id", "media_id", nil, true},
		{"bad id", "media_id", "bad", false},
		{"unknown", "path", "/private", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := map[string]any{}
			for k, v := range base {
				value[k] = v
			}
			if tc.remove {
				delete(value, tc.key)
			} else {
				value[tc.key] = tc.value
			}
			body, _ := json.Marshal(value)
			s := &coreMediaAPIService{}
			out := mediaRequest(hostapi.New(s), "PUT", "/api/v1/library/core-entries/core-test/media", string(body), "application/json")
			if out.Code != 400 || s.calls != 0 {
				t.Fatalf("status=%d calls=%d body=%s", out.Code, s.calls, out.Body)
			}
		})
	}
	for _, body := range []string{
		`{"package_id":"` + pkg + `","media":[{"unit":0,"role":"blob","media_id":""}]}`,
		`{"package_id":"` + pkg + `","media":[{"unit":0,"role":"","media_id":"` + id + `"}]}`,
		`{"package_id":"` + pkg + `","cartridge_media_id":"bad"}`,
		`{"package_id":"` + pkg + `","media":[{"unit":0,"role":"blob","media_id":"bad"}]}`,
		`{"package_id":"` + pkg + `","media":[{"unit":0,"role":"blob","media_id":"` + id + `"}],"cartridge_media_id":"` + id + `"}`,
		`{"package_id":"` + pkg + `","media":[{"unit":0,"role":"blob","media_id":"` + id + `"},{"unit":0,"role":"disk","media_id":"` + pkg + `"}]}`,
	} {
		s := &coreMediaAPIService{}
		out := mediaRequest(hostapi.New(s), "POST", "/api/v1/library/core-entries", body, "application/json")
		if out.Code != 400 || s.calls != 0 {
			t.Fatalf("status=%d calls=%d body=%s", out.Code, s.calls, out.Body)
		}
	}
	for _, body := range []string{`{}`, `null`, `{} {}`, `{`} {
		s := &coreMediaAPIService{}
		out := mediaRequest(hostapi.New(s), "PUT", "/api/v1/library/core-entries/core-test/media", body, "application/json")
		if out.Code != 400 || s.calls != 0 {
			t.Fatalf("status=%d calls=%d", out.Code, s.calls)
		}
	}
}

func TestCoreMediaClearRequiresExplicitNonNullPair(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	for _, suffix := range []string{
		"", `,"media_role":""`, `,"media_id":""`,
		`,"media_role":null,"media_id":""`,
		`,"media_role":"","media_id":null`,
		`,"media_role":null,"media_id":null`,
		`,"media_role":null`, `,"media_id":null`,
		`,"media_role":"","media_id":""`,
	} {
		t.Run(suffix, func(t *testing.T) {
			s := &coreMediaAPIService{}
			body := `{"unit":0,"expected_package_id":"` + pkg + `","expected_media_id":"` + pkg + `"` + suffix + `}`
			out := mediaRequest(hostapi.New(s), "PUT", "/api/v1/library/core-entries/core-test/media", body, "application/json")
			wantStatus, wantCalls := 400, 0
			if suffix == `,"media_role":"","media_id":""` {
				wantStatus, wantCalls = 200, 1
			}
			if out.Code != wantStatus || s.calls != wantCalls {
				t.Fatalf("status=%d calls=%d body=%s", out.Code, s.calls, out.Body)
			}
			if wantCalls == 1 && !reflect.DeepEqual(s.args, []string{"core-test", pkg, "0", pkg, "", ""}) {
				t.Fatalf("clear args=%v", s.args)
			}
		})
	}
}

func TestCoreMediaErrorsAreReturnedWithoutReplay(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	for _, tc := range []struct {
		err  error
		want int
		code string
	}{
		{&protocol.APIError{Code: protocol.CodeBadRequest}, 400, "BAD_REQUEST"},
		{&protocol.APIError{Code: protocol.CodeROMNotFound}, 404, "ROM_NOT_FOUND"},
		{&protocol.APIError{Code: protocol.CodeStaleRevision}, 409, "STALE_REVISION"},
		{&protocol.APIError{Code: protocol.CodeMiSTerUnavailable}, 503, "MISTER_UNAVAILABLE"},
		{errors.New("private storage path"), 500, "INTERNAL"},
	} {
		for _, op := range []struct{ method, path, body, content string }{
			{"POST", "/api/v1/core-media", "abc", "application/octet-stream"},
			{"GET", "/api/v1/core-media/" + pkg, "", ""},
			{"POST", "/api/v1/library/core-entries", `{"title":"Core","package_id":"` + pkg + `","media":[{"unit":0,"role":"blob","media_id":"` + pkg + `"}]}`, "application/json"},
			{"PUT", "/api/v1/library/core-entries/core-test/media", `{"unit":0,"expected_package_id":"` + pkg + `","expected_media_id":"","media_role":"","media_id":""}`, "application/json"},
		} {
			s := &coreMediaAPIService{err: tc.err}
			out := mediaRequest(hostapi.New(s), op.method, op.path, op.body, op.content)
			if out.Code != tc.want || s.calls != 1 || !strings.Contains(out.Body.String(), tc.code) || strings.Contains(out.Body.String(), "private storage path") {
				t.Fatalf("status=%d calls=%d body=%s", out.Code, s.calls, out.Body)
			}
		}
	}
}

func TestLauncherAdmitsCoreMediaSelection(t *testing.T) {
	s := &coreMediaAPIService{}
	handler, err := hostapi.NewLauncherHandler(hostapi.New(s), hostapi.LauncherConfig{Token: launcherToken, TargetID: launcherID})
	if err != nil {
		t.Fatal(err)
	}
	pkg, media := strings.Repeat("a", 64), strings.Repeat("b", 64)
	body := `{"unit":0,"expected_package_id":"` + pkg + `","expected_media_id":"","media_role":"cassette","media_id":"` + media + `"}`
	req := launcherRequest(http.MethodPut, "http://192.0.2.1:8789/api/v1/library/core-entries/fpga-zx81/media", strings.NewReader(body))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusOK || s.calls != 1 || !reflect.DeepEqual(s.args, []string{"fpga-zx81", pkg, "0", "", "cassette", media}) {
		t.Fatalf("selection status=%d calls=%d args=%v body=%s", response.Code, s.calls, s.args, response.Body)
	}
	// Media reads and malformed selection routes stay outside the launcher.
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/v1/core-media/" + strings.Repeat("a", 64)},
		{"PUT", "/api/v1/library/core-entries/Nope/media"},
		{"PUT", "/api/v1/library/core-entries/fpga-zx81/media/extra"},
	} {
		req := launcherRequest(tc.method, "http://192.0.2.1:8789"+tc.path, strings.NewReader("{}"))
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != http.StatusNotFound || s.calls != 1 {
			t.Fatalf("status=%d calls=%d body=%s", out.Code, s.calls, out.Body)
		}
	}
}

func TestLauncherAdmitsCoreMediaName(t *testing.T) {
	s := &coreMediaAPIService{}
	handler, err := hostapi.NewLauncherHandler(hostapi.New(s), hostapi.LauncherConfig{Token: launcherToken, TargetID: launcherID})
	if err != nil {
		t.Fatal(err)
	}
	pkg, media := strings.Repeat("a", 64), strings.Repeat("b", 64)
	body := `{"unit":0,"expected_package_id":"` + pkg + `","media_id":"` + media + `","media_name":"MAZE.P"}`
	req := launcherRequest(http.MethodPut, "http://192.0.2.1:8789/api/v1/library/core-entries/fpga-zx81/media-name", strings.NewReader(body))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusOK || s.calls != 1 || !reflect.DeepEqual(s.args, []string{"fpga-zx81", pkg, "0", media, "MAZE.P"}) {
		t.Fatalf("name status=%d calls=%d args=%v body=%s", response.Code, s.calls, s.args, response.Body)
	}
	for _, path := range []string{
		"/api/v1/library/core-entries/Nope/media-name",
		"/api/v1/library/core-entries/fpga-zx81/media-name/extra",
	} {
		req := launcherRequest(http.MethodPut, "http://192.0.2.1:8789"+path, strings.NewReader(body))
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != http.StatusNotFound || s.calls != 1 {
			t.Fatalf("%s: status=%d calls=%d body=%s", path, out.Code, s.calls, out.Body)
		}
	}
}

func TestCoreEntryMediaNameRoute(t *testing.T) {
	pkg, id := strings.Repeat("a", 64), strings.Repeat("b", 64)
	path := "/api/v1/library/core-entries/test-zx81/media-name"
	body := func(name string) string {
		return `{"unit":0,"expected_package_id":"` + pkg + `","media_id":"` + id + `","media_name":` + strconv.Quote(name) + `}`
	}
	s := &coreMediaAPIService{}
	out := mediaRequest(hostapi.New(s), "PUT", path, body("MAZE.P"), "application/json")
	var got catalog.CoreEntry
	if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &got) != nil ||
		!reflect.DeepEqual(s.args, []string{"test-zx81", pkg, "0", id, "MAZE.P"}) {
		t.Fatalf("status=%d body=%s args=%v", out.Code, out.Body, s.args)
	}
	if slot, ok := got.Slot(0); !ok || slot.Name != "MAZE.P" {
		t.Fatalf("entry=%+v", got)
	}
	for _, bad := range []string{
		body(""), body("maze.txt"), body("dir/maze.p"), body("ma\nze.p"),
		`{"unit":0,"expected_package_id":"` + pkg + `","media_id":"` + id + `"}`,
		`{"unit":0,"expected_package_id":"` + pkg + `","media_id":"","media_name":"MAZE.P"}`,
		`{"expected_package_id":"` + pkg + `","media_id":"` + id + `","media_name":"MAZE.P"}`,
		`{"unit":0,"expected_package_id":"` + pkg + `","media_id":"` + id + `","media_name":"MAZE.P","extra":1}`,
	} {
		s := &coreMediaAPIService{}
		if out := mediaRequest(hostapi.New(s), "PUT", path, bad, "application/json"); out.Code != 400 || s.calls != 0 {
			t.Fatalf("%s: status=%d calls=%d", bad, out.Code, s.calls)
		}
	}
	if out := mediaRequest(hostapi.New(&coreLibraryAPIService{}), "PUT", path, body("MAZE.P"), "application/json"); out.Code != 501 {
		t.Fatalf("unsupported service status=%d", out.Code)
	}
}

func TestCoreEntryMediaSetRoute(t *testing.T) {
	pkg, first, two, three := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), strings.Repeat("d", 64)
	path := "/api/v1/library/core-entries/test-st/media-set"
	body := func(expected, more string) string {
		return `{"unit":0,"expected_package_id":"` + pkg + `","expected_media_id":"` + first + `","expected_more_media":` + expected + `,"more_media":` + more + `}`
	}
	s := &coreMediaAPIService{}
	item := func(id, name string) string { return `{"media_id":"` + id + `","media_name":"` + name + `"}` }
	out := mediaRequest(hostapi.New(s), "PUT", path, body(`["`+two+`"]`, `[`+item(three, "C.ST")+`,`+item(two, "B.ST")+`]`), "application/json")
	var got catalog.CoreEntry
	if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &got) != nil ||
		!reflect.DeepEqual(s.args, []string{"test-st", pkg, "0", first, two, three + "=C.ST", two + "=B.ST"}) {
		t.Fatalf("status=%d body=%s args=%v", out.Code, out.Body, s.args)
	}
	if slot, ok := got.Slot(0); !ok || !reflect.DeepEqual(slot.More, []catalog.SetMedia{{MediaID: three, MediaName: "C.ST"}, {MediaID: two, MediaName: "B.ST"}}) {
		t.Fatalf("entry=%+v", got)
	}
	for _, bad := range []string{
		body(`[]`, `[`+item(first, "A.ST")+`]`),
		body(`[]`, `[`+item(two, "B.ST")+`,`+item(two, "C.ST")+`]`),
		body(`[]`, `[`+item("disk", "B.ST")+`]`),
		body(`[]`, `[`+item(two, "notes.txt")+`]`),
		body(`[]`, `[`+item(two, "")+`]`),
		body(`[]`, `["`+two+`"]`),
		body(`["disk"]`, `[]`),
		body(`null`, `[]`),
		body(`[]`, `null`),
		`{"expected_package_id":"` + pkg + `","expected_media_id":"` + first + `","expected_more_media":[],"more_media":[]}`,
		`{"unit":0,"expected_package_id":"` + pkg + `","expected_media_id":"","expected_more_media":[],"more_media":[]}`,
		`{"unit":0,"expected_package_id":"` + pkg + `","expected_media_id":"` + first + `","more_media":[]}`,
		body(`[]`, `[]`)[:len(body(`[]`, `[]`))-1] + `,"extra":1}`,
	} {
		s := &coreMediaAPIService{}
		if out := mediaRequest(hostapi.New(s), "PUT", path, bad, "application/json"); out.Code != 400 || s.calls != 0 {
			t.Fatalf("%s: status=%d calls=%d", bad, out.Code, s.calls)
		}
	}
	if out := mediaRequest(hostapi.New(&coreLibraryAPIService{}), "PUT", path, body(`[]`, `[]`), "application/json"); out.Code != 501 {
		t.Fatalf("unsupported service status=%d", out.Code)
	}
}

func TestLauncherAdmitsCoreEntryMediaSet(t *testing.T) {
	s := &coreMediaAPIService{}
	handler, err := hostapi.NewLauncherHandler(hostapi.New(s), hostapi.LauncherConfig{Token: launcherToken, TargetID: launcherID})
	if err != nil {
		t.Fatal(err)
	}
	pkg, first, two := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	body := `{"unit":0,"expected_package_id":"` + pkg + `","expected_media_id":"` + first + `","expected_more_media":[],"more_media":[{"media_id":"` + two + `","media_name":"B.ST"}]}`
	req := launcherRequest(http.MethodPut, "http://192.0.2.1:8789/api/v1/library/core-entries/fpga-st-game/media-set", strings.NewReader(body))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusOK || s.calls != 1 || !reflect.DeepEqual(s.args, []string{"fpga-st-game", pkg, "0", first, "", two + "=B.ST"}) {
		t.Fatalf("set status=%d calls=%d args=%v body=%s", response.Code, s.calls, s.args, response.Body)
	}
}
