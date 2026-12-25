package httpapi_test

import (
	"bytes"
	"context"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeDisplayFrameController struct {
	*fakeController
	frame  protocol.CapturedFrame
	apiErr *protocol.APIError
}

func (f *fakeDisplayFrameController) CaptureFrame(context.Context, string) (protocol.CapturedFrame, *protocol.APIError) {
	return f.frame, f.apiErr
}

func testRGB24Frame() protocol.CapturedFrame {
	return protocol.CapturedFrame{
		Meta: protocol.DisplayFrameMetadata{
			Source:        protocol.DisplayFrameSourceRaw,
			CaptureFormat: "fvc1",
			PixelFormat:   protocol.DisplayFramePixelFormatRGB24,
			Width:         4,
			Height:        2,
			Stride:        12,
			Sequence:      17,
			MonotonicNS:   424242,
			CoreID:        "fes.c64",
		},
		Data: bytes.Repeat([]byte{0x10, 0x80, 0xF0}, 8),
	}
}

func TestDisplayFrameEndpointFormatsAndAuth(t *testing.T) {
	ctrl := &fakeDisplayFrameController{
		fakeController: &fakeController{status: protocol.Status{State: protocol.StateIdle}},
		frame:          testRGB24Frame(),
	}
	handler := httpapi.New(ctrl, "test-token", "test", nil)

	// Unauthenticated must be rejected.
	unauth := httptest.NewRecorder()
	handler.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "/v1/display/frame", nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", unauth.Code)
	}

	// PNG default.
	reqPNG := httptest.NewRequest(http.MethodGet, "/v1/display/frame?source=raw&format=png", nil)
	reqPNG.Header.Set("Authorization", "Bearer test-token")
	wPNG := httptest.NewRecorder()
	handler.ServeHTTP(wPNG, reqPNG)
	if wPNG.Code != http.StatusOK || wPNG.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("png unexpected response: code=%d ct=%q body=%s", wPNG.Code, wPNG.Header().Get("Content-Type"), wPNG.Body.String())
	}
	if img, err := png.Decode(bytes.NewReader(wPNG.Body.Bytes())); err != nil || img.Bounds().Dx() != 4 || img.Bounds().Dy() != 2 {
		t.Fatalf("invalid png output: err=%v", err)
	}
	if wPNG.Header().Get(protocol.DisplayFrameSourceHeader) != "raw" || wPNG.Header().Get(protocol.DisplayFrameSequenceHeader) != "17" {
		t.Fatalf("missing frame headers: %v", wPNG.Header())
	}

	// JPEG.
	reqJPG := httptest.NewRequest(http.MethodGet, "/v1/display/frame?format=jpeg&quality=80", nil)
	reqJPG.Header.Set("Authorization", "Bearer test-token")
	wJPG := httptest.NewRecorder()
	handler.ServeHTTP(wJPG, reqJPG)
	if wJPG.Code != http.StatusOK || wJPG.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("jpeg unexpected response: %d", wJPG.Code)
	}
	if _, err := jpeg.Decode(bytes.NewReader(wJPG.Body.Bytes())); err != nil {
		t.Fatalf("invalid jpeg output: %v", err)
	}

	// Raw RGB24.
	reqRaw := httptest.NewRequest(http.MethodGet, "/v1/display/frame?format=raw", nil)
	reqRaw.Header.Set("Authorization", "Bearer test-token")
	wRaw := httptest.NewRecorder()
	handler.ServeHTTP(wRaw, reqRaw)
	if wRaw.Code != http.StatusOK || !bytes.Equal(wRaw.Body.Bytes(), ctrl.frame.Data) {
		t.Fatalf("raw mismatch: code=%d len=%d", wRaw.Code, wRaw.Body.Len())
	}
}

func TestDisplayStreamEndpointMJPEGAndRaw(t *testing.T) {
	ctrl := &fakeDisplayFrameController{
		fakeController: &fakeController{status: protocol.Status{State: protocol.StateIdle}},
		frame:          testRGB24Frame(),
	}
	handler := httpapi.New(ctrl, "test-token", "test", nil)

	srv := httptest.NewServer(handler)
	defer srv.Close()

	// Cancel context immediately after first frame is read.
	ctx, cancel := context.WithCancel(context.Background())
	clientReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/display/stream?format=mjpeg&fps=10", nil)
	clientReq.Header.Set("Authorization", "Bearer test-token")
	resp, err := http.DefaultClient.Do(clientReq)
	if err != nil {
		cancel()
		t.Fatalf("mjpeg request failed: %v", err)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "multipart/x-mixed-replace") {
		cancel()
		resp.Body.Close()
		t.Fatalf("unexpected mjpeg ct: %q", resp.Header.Get("Content-Type"))
	}
	buf := make([]byte, 2048)
	n, _ := resp.Body.Read(buf)
	cancel()
	resp.Body.Close()
	if !bytes.Contains(buf[:n], []byte("--fes-frame")) || !bytes.Contains(buf[:n], []byte("image/jpeg")) {
		t.Fatalf("unexpected mjpeg chunk: %q", string(buf[:n]))
	}

	// Raw FESF stream.
	ctx2, cancel2 := context.WithCancel(context.Background())
	rawReq, _ := http.NewRequestWithContext(ctx2, http.MethodGet, srv.URL+"/v1/display/stream?format=raw&fps=15", nil)
	rawReq.Header.Set("Authorization", "Bearer test-token")
	rawResp, err := http.DefaultClient.Do(rawReq)
	if err != nil {
		cancel2()
		t.Fatalf("raw stream request failed: %v", err)
	}
	var hdrBuf [protocol.RawStreamFrameHeaderBytes]byte
	if _, err := io.ReadFull(rawResp.Body, hdrBuf[:]); err != nil {
		cancel2()
		rawResp.Body.Close()
		t.Fatalf("read raw header failed: %v", err)
	}
	hdr, err := protocol.DecodeRawStreamFrameHeader(hdrBuf)
	if err != nil {
		cancel2()
		rawResp.Body.Close()
		t.Fatalf("decode raw header failed: %v", err)
	}
	payload := make([]byte, hdr.PayloadBytes)
	if _, err := io.ReadFull(rawResp.Body, payload); err != nil {
		cancel2()
		rawResp.Body.Close()
		t.Fatalf("read raw payload failed: %v", err)
	}
	cancel2()
	rawResp.Body.Close()
	if !bytes.Equal(payload, ctrl.frame.Data) {
		t.Fatal("raw stream payload mismatch")
	}
	if hdr.MonoNS != 424242 {
		t.Fatalf("expected raw stream MonoNS=424242, got %d", hdr.MonoNS)
	}

	// Raw FESF stream falls back to a non-zero monotonic timestamp when unset.
	ctrl.frame.Meta.MonotonicNS = 0
	ctx3, cancel3 := context.WithCancel(context.Background())
	fbReq, _ := http.NewRequestWithContext(ctx3, http.MethodGet, srv.URL+"/v1/display/stream?format=raw&fps=15", nil)
	fbReq.Header.Set("Authorization", "Bearer test-token")
	fbResp, err := http.DefaultClient.Do(fbReq)
	if err != nil {
		cancel3()
		t.Fatalf("fallback raw stream request failed: %v", err)
	}
	if _, err := io.ReadFull(fbResp.Body, hdrBuf[:]); err != nil {
		cancel3()
		fbResp.Body.Close()
		t.Fatalf("read fallback raw header failed: %v", err)
	}
	cancel3()
	fbResp.Body.Close()
	fbHdr, err := protocol.DecodeRawStreamFrameHeader(hdrBuf)
	if err != nil || fbHdr.MonoNS == 0 {
		t.Fatalf("expected non-zero fallback MonoNS, got %+v err=%v", fbHdr, err)
	}
}

func TestDisplayFrameAndStreamAllowedWithoutKitLease(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	claimKit(t, manager)
	ctrl := &fakeDisplayFrameController{
		fakeController: &fakeController{status: protocol.Status{State: protocol.StateIdle}},
		frame:          testRGB24Frame(),
	}
	handler := httpapi.New(ctrl, "test-token", "test", nil, httpapi.WithKitLease(manager))

	// Unauthenticated still rejected even for read-only display endpoints.
	unauth := httptest.NewRecorder()
	handler.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "/v1/display/frame", nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", unauth.Code)
	}

	// Single frame succeeds with no kit lease header while another owner holds the lease.
	reqFrame := httptest.NewRequest(http.MethodGet, "/v1/display/frame?format=raw", nil)
	reqFrame.Header.Set("Authorization", "Bearer test-token")
	wFrame := httptest.NewRecorder()
	handler.ServeHTTP(wFrame, reqFrame)
	if wFrame.Code != http.StatusOK || !bytes.Equal(wFrame.Body.Bytes(), ctrl.frame.Data) {
		t.Fatalf("expected 200 without kit lease, got code=%d body=%q", wFrame.Code, wFrame.Body.String())
	}

	// Stream also succeeds with no kit lease header.
	srv := httptest.NewServer(handler)
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	reqStream, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/display/stream?format=raw&fps=10", nil)
	reqStream.Header.Set("Authorization", "Bearer test-token")
	resp, err := http.DefaultClient.Do(reqStream)
	if err != nil {
		cancel()
		t.Fatalf("stream request without kit lease failed: %v", err)
	}
	var hdrBuf [protocol.RawStreamFrameHeaderBytes]byte
	_, readErr := io.ReadFull(resp.Body, hdrBuf[:])
	cancel()
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || readErr != nil {
		t.Fatalf("expected 200 stream without kit lease, got status=%d err=%v", resp.StatusCode, readErr)
	}
}

func TestReadOnlyMonitorCORSHeadersAndPreflight(t *testing.T) {
	ctrl := &fakeDisplayFrameController{
		fakeController: &fakeController{status: protocol.Status{State: protocol.StateIdle}},
		frame:          testRGB24Frame(),
	}
	handler := httpapi.New(ctrl, "test-token", "test", nil)

	for _, path := range []string{"/v1/status", "/v1/display/frame", "/v1/display/stream", "/v1/audio/stream"} {
		opt := httptest.NewRequest(http.MethodOptions, path, nil)
		opt.Header.Set("Origin", "http://127.0.0.1:8788")
		opt.Header.Set("Access-Control-Request-Method", http.MethodGet)
		opt.Header.Set("Access-Control-Request-Headers", "Authorization")
		wOpt := httptest.NewRecorder()
		handler.ServeHTTP(wOpt, opt)
		if wOpt.Code != http.StatusNoContent {
			t.Fatalf("OPTIONS %s = %d, want 204", path, wOpt.Code)
		}
		if wOpt.Header().Get("Access-Control-Allow-Origin") != "*" ||
			wOpt.Header().Get("Access-Control-Allow-Headers") != "Authorization" {
			t.Fatalf("OPTIONS %s missing CORS headers: %v", path, wOpt.Header())
		}
	}

	reqStatus := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
	reqStatus.Header.Set("Authorization", "Bearer test-token")
	wStatus := httptest.NewRecorder()
	handler.ServeHTTP(wStatus, reqStatus)
	if wStatus.Code != http.StatusOK || wStatus.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("GET /v1/status code=%d allow-origin=%q", wStatus.Code, wStatus.Header().Get("Access-Control-Allow-Origin"))
	}

	reqFrame := httptest.NewRequest(http.MethodGet, "/v1/display/frame?format=raw", nil)
	reqFrame.Header.Set("Authorization", "Bearer test-token")
	wFrame := httptest.NewRecorder()
	handler.ServeHTTP(wFrame, reqFrame)
	exposed := wFrame.Header().Get("Access-Control-Expose-Headers")
	if wFrame.Code != http.StatusOK || !strings.Contains(exposed, protocol.DisplayFrameWidthHeader) || !strings.Contains(exposed, protocol.AudioStreamSampleRateHeader) {
		t.Fatalf("GET /v1/display/frame code=%d exposed=%q", wFrame.Code, exposed)
	}

	// Unauthenticated GET still returns 401 with CORS header so browsers can read the status.
	wUnauth := httptest.NewRecorder()
	handler.ServeHTTP(wUnauth, httptest.NewRequest(http.MethodGet, "/v1/status", nil))
	if wUnauth.Code != http.StatusUnauthorized || wUnauth.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("unauth GET /v1/status code=%d allow-origin=%q", wUnauth.Code, wUnauth.Header().Get("Access-Control-Allow-Origin"))
	}

	// Mutating endpoint must not advertise CORS.
	wStop := httptest.NewRecorder()
	handler.ServeHTTP(wStop, httptest.NewRequest(http.MethodOptions, "/v1/stop", nil))
	if wStop.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("OPTIONS /v1/stop unexpectedly set CORS headers: %v", wStop.Header())
	}
}
