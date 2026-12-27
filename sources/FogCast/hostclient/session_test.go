package hostclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestDecodeSessionMountedMediaIsPresentationOnly(t *testing.T) {
	s, err := DecodeSession(http.StatusOK, []byte(`{"state":"active","core_package":{"core_id":"fes.spectrum"},"media_units":[{"unit":1,"mounted":true,"format":"spectrum-dsk","bytes":123}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.MountedMedia, []MountedMedium{{Unit: 1, Mounted: true, Format: "spectrum-dsk"}}) || RemovableMediaCapable(s.CorePackage) {
		t.Fatalf("mounted media %+v package %+v", s.MountedMedia, s.CorePackage)
	}
}

func TestReadResponseBodyRejectsOversize(t *testing.T) {
	response := &http.Response{
		Body:          io.NopCloser(strings.NewReader("12345")),
		ContentLength: 5,
	}
	_, err := ReadResponseBody(response, 4)
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("error = %v, want ErrResponseTooLarge", err)
	}
}

func TestReadResponseBodyRejectsTruncatedBody(t *testing.T) {
	response := &http.Response{
		Body:          io.NopCloser(strings.NewReader("123")),
		ContentLength: 5,
	}
	_, err := ReadResponseBody(response, 8)
	if !errors.Is(err, ErrResponseTruncated) {
		t.Fatalf("error = %v, want ErrResponseTruncated", err)
	}
}

func TestContentTypeMainCanonicalizesMediaTypes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "parameters", input: " Image/PNG; charset=utf-8 ", want: "image/png"},
		{name: "empty", input: "", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ContentTypeMain(tc.input); got != tc.want {
				t.Fatalf("ContentTypeMain() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAPIStatusErrorPreservesStructuredAndPlainErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{name: "structured", status: http.StatusNotFound, body: `{"error":{"code":"NOT_FOUND","message":"missing"}}`, want: "host API 404 NOT_FOUND: missing"},
		{name: "plain", status: http.StatusBadGateway, body: "not-json", want: "host API status 502"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := APIStatusError(tc.status, []byte(tc.body)).Error(); got != tc.want {
				t.Fatalf("APIStatusError() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNormalizeHandleCanonicalizesAndRejectsHandles(t *testing.T) {
	t.Parallel()
	valid := strings.Repeat("aB", 32)
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "canonical", input: strings.Repeat("ab", 32), want: strings.Repeat("ab", 32)},
		{name: "trim-and-lower", input: " \t" + valid + "\n", want: strings.Repeat("ab", 32)},
		{name: "empty", input: "", want: ""},
		{name: "short", input: strings.Repeat("a", 63), want: ""},
		{name: "non-hex", input: strings.Repeat("g", 64), want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := NormalizeHandle(tc.input); got != tc.want {
				t.Fatalf("NormalizeHandle() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDecodeSessionPreservesKitFieldsAndUint64Precision(t *testing.T) {
	body := []byte(`{"state":"active","game_id":"pong","execution":"fpga_development","input":{"state":"attached","ready":true,"session_id":"kit-session"},"core_package":{"generation":18446744073709551614,"gamepad":true,"active_interfaces":[{"id":"fes.keyboard","major":1,"minor":0},{"id":"fes.gamepad","major":1,"minor":0}]}}`)

	result, err := DecodeSession(http.StatusOK, body)
	if err != nil {
		t.Fatal(err)
	}
	if result.State != "active" || result.GameID != "pong" || result.Execution != "fpga_development" {
		t.Fatalf("session = %+v", result)
	}
	if result.Input == nil || result.Input.SessionID != "kit-session" {
		t.Fatalf("input = %+v", result.Input)
	}
	if result.CorePackage == nil {
		t.Fatal("core package missing")
	}
	if result.CorePackage.Generation != ^uint64(0)-1 {
		t.Fatalf("generation = %d, want %d", result.CorePackage.Generation, ^uint64(0)-1)
	}
	if !result.CorePackage.Gamepad || len(result.CorePackage.ActiveInterfaces) != 2 {
		t.Fatalf("core package = %+v", result.CorePackage)
	}
	if !result.CoreKeyboard {
		t.Fatal("keyboard capability not detected")
	}
}

func TestDecodeSessionPreservesMediaNameWhitespace(t *testing.T) {
	result, err := DecodeSession(http.StatusOK, []byte(`{"state":"active","media_name":" disk.d64"}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.MediaName != " disk.d64" {
		t.Fatalf("media name = %q, want leading space preserved", result.MediaName)
	}
}

func TestDecodeSessionPreservesConfirmedMediaEject(t *testing.T) {
	result, err := DecodeSession(http.StatusOK, []byte(`{"state":"active","media_ejected":true}`))
	if err != nil || !result.MediaEjected {
		t.Fatalf("confirmed eject = %+v, error = %v", result, err)
	}
}

func TestDecodeSessionRecognizesExactComputerKeyboardHID(t *testing.T) {
	body := func(abi, keyboard string) []byte {
		return []byte(`{"state":"active","execution":"fpga_native","core_package":{"package_id":"` + strings.Repeat("a", 64) +
			`","generation":3,"gamepad":true,"abi":{"id":"` + abi + `","major":1,"minor":0},"active_interfaces":[` + keyboard + `]}}`)
	}
	hid := `{"id":"fes.keyboard.hid","major":1,"minor":0}`
	result, err := DecodeSession(http.StatusOK, body("fes.computer", hid))
	if err != nil || !result.CoreKeyboardHID || result.CoreKeyboard {
		t.Fatalf("computer HID = %+v %v", result, err)
	}
	if result, err := DecodeSession(http.StatusOK, body("fes.mister-shell", hid)); err != nil || !result.CoreKeyboardHID || result.CoreKeyboard {
		t.Fatalf("MiSTer port HID = %+v %v", result, err)
	}
	for name, raw := range map[string][]byte{
		"other abi":       body("fes.simple-computer", hid),
		"future hid":      body("fes.computer", `{"id":"fes.keyboard.hid","major":2,"minor":0}`),
		"matrix keyboard": body("fes.computer", `{"id":"fes.keyboard","major":1,"minor":0}`),
	} {
		if result, err := DecodeSession(http.StatusOK, raw); err != nil || result.CoreKeyboardHID {
			t.Fatalf("%s: %+v %v", name, result, err)
		}
	}
}

func TestDecodeSessionPreservesStructuredError(t *testing.T) {
	result, err := DecodeSession(http.StatusConflict, []byte(`{"error":{"code":"KIT_LEASE_BLOCKED","message":"another session owns the kit"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.HTTPStatus != http.StatusConflict || result.ErrorCode != "KIT_LEASE_BLOCKED" || result.ErrorMessage != "another session owns the kit" {
		t.Fatalf("result = %+v", result)
	}
}

func TestGetSessionUsesCallerClientAndRejectsOversize(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/session" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("accept = %q", r.Header.Get("Accept"))
		}
		_, _ = io.WriteString(w, `{"state":"idle"}`+strings.Repeat("x", 32))
	}))
	defer server.Close()

	result, err := GetSession(context.Background(), server.Client(), server.URL, 16)
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("result = %+v, error = %v, want ErrResponseTooLarge", result, err)
	}
}

func TestDecodeSessionHPSFramebufferIsOptional(t *testing.T) {
	omitted, err := DecodeSession(http.StatusOK, []byte(`{"state":"idle"}`))
	if err != nil {
		t.Fatal(err)
	}
	if omitted.HPSFramebuffer != nil {
		t.Fatalf("omitted framebuffer = %v", *omitted.HPSFramebuffer)
	}
	off, err := DecodeSession(http.StatusOK, []byte(`{"state":"idle","hps_framebuffer":false}`))
	if err != nil {
		t.Fatal(err)
	}
	if off.HPSFramebuffer == nil || *off.HPSFramebuffer {
		t.Fatalf("explicit false = %v", off.HPSFramebuffer)
	}
	on, err := DecodeSession(http.StatusOK, []byte(`{"state":"idle","hps_framebuffer":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if on.HPSFramebuffer == nil || !*on.HPSFramebuffer {
		t.Fatalf("explicit true = %v", on.HPSFramebuffer)
	}
}

func TestStopRetainLeasePostsRetainFlag(t *testing.T) {
	t.Parallel()
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/session/stop" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		_, _ = io.WriteString(w, `{"state":"idle"}`)
	}))
	t.Cleanup(server.Close)
	client := NewClient(server.URL, server.Client())
	if _, err := client.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := client.StopRetainLease(context.Background(), ClientStamp{TsUTC: "2026-09-23T12:00:00Z", MonoMS: 1}); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 || bodies[0] != "" || bodies[1] != `{"retain_lease":true}` {
		t.Fatalf("stop bodies = %#v", bodies)
	}
}

func TestReleaseIdleGrantsPostsFlagAndAcceptsActivePlay(t *testing.T) {
	t.Parallel()
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body = string(raw)
		_, _ = io.WriteString(w, `{"state":"active","game_id":"nes-still"}`)
	}))
	t.Cleanup(server.Close)
	result, err := NewClient(server.URL, server.Client()).ReleaseIdleGrants(context.Background(), ClientStamp{TsUTC: "2026-09-23T12:00:00Z", MonoMS: 1})
	if err != nil {
		t.Fatal(err)
	}
	if result.State != "active" || result.GameID != "nes-still" {
		t.Fatalf("release = %#v", result)
	}
	if body != `{"release_idle":true}` {
		t.Fatalf("body = %q", body)
	}
}

func TestDecodeSessionArmsComputer11HIDAndMouse(t *testing.T) {
	raw := []byte(`{"state":"active","core_package":{"package_id":"` + strings.Repeat("a", 64) +
		`","generation":3,"gamepad":true,"abi":{"id":"fes.computer","major":1,"minor":1},"active_interfaces":[{"id":"fes.keyboard.hid","major":1,"minor":0},{"id":"fes.mouse.relative","major":1,"minor":0}]}}`)
	result, err := DecodeSession(http.StatusOK, raw)
	if err != nil || !result.CoreKeyboardHID || !result.CoreMouse {
		t.Fatalf("computer 1.1 input flags = %+v, error = %v", result, err)
	}
}

func TestDecodeSessionPreservesStaticComposition(t *testing.T) {
	raw, err := os.ReadFile("../corepackage/testdata/core-bundle-v5/compositions.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Name        string          `json:"name"`
		Composition json.RawMessage `json:"composition"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	for _, vector := range vectors {
		t.Run(vector.Name, func(t *testing.T) {
			body := []byte(`{"state":"active","core_package":{"generation":18446744073709551614,"static_composition":` + string(vector.Composition) + `}}`)
			result, err := DecodeSession(http.StatusOK, body)
			if err != nil {
				t.Fatal(err)
			}
			if result.CorePackage == nil || result.CorePackage.StaticComposition == nil {
				t.Fatal("static receipt lost")
			}
			if result.CorePackage.Generation != ^uint64(0)-1 {
				t.Fatal("generation lost precision")
			}
			got, err := json.Marshal(result.CorePackage.StaticComposition)
			if err != nil {
				t.Fatal(err)
			}
			var wantObject, gotObject any
			if err := json.Unmarshal(vector.Composition, &wantObject); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(got, &gotObject); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(gotObject, wantObject) {
				t.Fatalf("receipt changed: %s", got)
			}
		})
	}
}
