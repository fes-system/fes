// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/shell"
	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeDisplayFrameCtrl struct {
	frame  protocol.CapturedFrame
	monoNS uint64
	apiErr *protocol.APIError
}

func (f fakeDisplayFrameCtrl) CaptureFrame(context.Context, string) (protocol.CapturedFrame, *protocol.APIError) {
	return f.frame, f.apiErr
}

func (f fakeDisplayFrameCtrl) CaptureFrameMonotonic(context.Context, string) (protocol.CapturedFrame, uint64, *protocol.APIError) {
	return f.frame, f.monoNS, f.apiErr
}

func testCapturedRGB24() protocol.CapturedFrame {
	return protocol.CapturedFrame{
		Meta: protocol.DisplayFrameMetadata{
			Source:        protocol.DisplayFrameSourceRaw,
			CaptureFormat: "fvc1",
			PixelFormat:   protocol.DisplayFramePixelFormatRGB24,
			Width:         4,
			Height:        2,
			Stride:        12,
			Sequence:      17,
			CoreID:        "fes.c64",
		},
		Data: bytes.Repeat([]byte{0x10, 0x80, 0xF0}, 8),
	}
}

func TestDisplayFrameHTTPFormatsAuthAndNoKitLease(t *testing.T) {
	frame := testCapturedRGB24()
	const wantMonoNS uint64 = 123456789
	ctrl := fakeDisplayFrameCtrl{frame: frame, monoNS: wantMonoNS}
	leaseMgr := NewKitLeaseManager(KitLeaseManagerConfig{BootID: "boot-test"})
	if _, err := leaseMgr.Claim(kitlease.ClaimRequest{
		RequestID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Owner:     "other-client",
		Purpose:   "exclusive test",
	}); err != nil {
		t.Fatalf("claim kit lease: %v", err)
	}
	base := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	handler := newDisplayFrameMux(base, ctrl, "secret-token", false)
	handler = newKitControlMux(handler, NewStateController(StateControllerConfig{Board: "de25-nano"}), leaseMgr, nil, nil, false, "secret-token", false)

	// Unauthenticated rejected.
	wUnauth := httptest.NewRecorder()
	handler.ServeHTTP(wUnauth, httptest.NewRequest(http.MethodGet, "/v1/display/frame", nil))
	if wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", wUnauth.Code)
	}

	// PNG succeeds without kit lease header even while another owner holds the lease.
	reqPNG := httptest.NewRequest(http.MethodGet, "/v1/display/frame?source=raw&format=png", nil)
	reqPNG.Header.Set("Authorization", "Bearer secret-token")
	wPNG := httptest.NewRecorder()
	handler.ServeHTTP(wPNG, reqPNG)
	if wPNG.Code != http.StatusOK || wPNG.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("png unexpected: code=%d ct=%q body=%s", wPNG.Code, wPNG.Header().Get("Content-Type"), wPNG.Body.String())
	}
	if img, err := png.Decode(bytes.NewReader(wPNG.Body.Bytes())); err != nil || img.Bounds().Dx() != 4 || img.Bounds().Dy() != 2 {
		t.Fatalf("invalid png: err=%v", err)
	}
	if wPNG.Header().Get(protocol.DisplayFrameSourceHeader) != "raw" || wPNG.Header().Get(protocol.DisplayFrameSequenceHeader) != "17" {
		t.Fatalf("missing frame headers: %v", wPNG.Header())
	}

	// JPEG.
	reqJPG := httptest.NewRequest(http.MethodGet, "/v1/display/frame?format=jpeg&quality=80", nil)
	reqJPG.Header.Set("Authorization", "Bearer secret-token")
	wJPG := httptest.NewRecorder()
	handler.ServeHTTP(wJPG, reqJPG)
	if wJPG.Code != http.StatusOK || wJPG.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("jpeg unexpected: code=%d", wJPG.Code)
	}
	if _, err := jpeg.Decode(bytes.NewReader(wJPG.Body.Bytes())); err != nil {
		t.Fatalf("invalid jpeg: %v", err)
	}

	// Raw RGB24.
	reqRaw := httptest.NewRequest(http.MethodGet, "/v1/display/frame?format=raw", nil)
	reqRaw.Header.Set("Authorization", "Bearer secret-token")
	wRaw := httptest.NewRecorder()
	handler.ServeHTTP(wRaw, reqRaw)
	if wRaw.Code != http.StatusOK || !bytes.Equal(wRaw.Body.Bytes(), frame.Data) {
		t.Fatalf("raw mismatch: code=%d len=%d", wRaw.Code, wRaw.Body.Len())
	}

	// MJPEG and raw FESF streams succeed without kit lease header.
	srv := httptest.NewServer(handler)
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	mjpegReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/display/stream?format=mjpeg&fps=10", nil)
	mjpegReq.Header.Set("Authorization", "Bearer secret-token")
	mjpegResp, err := http.DefaultClient.Do(mjpegReq)
	if err != nil {
		cancel()
		t.Fatalf("mjpeg stream failed: %v", err)
	}
	if !strings.HasPrefix(mjpegResp.Header.Get("Content-Type"), "multipart/x-mixed-replace") {
		cancel()
		mjpegResp.Body.Close()
		t.Fatalf("unexpected mjpeg ct: %q", mjpegResp.Header.Get("Content-Type"))
	}
	buf := make([]byte, 2048)
	n, _ := mjpegResp.Body.Read(buf)
	cancel()
	mjpegResp.Body.Close()
	if !bytes.Contains(buf[:n], []byte("--fes-frame")) || !bytes.Contains(buf[:n], []byte("image/jpeg")) {
		t.Fatalf("unexpected mjpeg chunk: %q", string(buf[:n]))
	}

	ctx2, cancel2 := context.WithCancel(context.Background())
	rawReq, _ := http.NewRequestWithContext(ctx2, http.MethodGet, srv.URL+"/v1/display/stream?format=raw&fps=15", nil)
	rawReq.Header.Set("Authorization", "Bearer secret-token")
	rawResp, err := http.DefaultClient.Do(rawReq)
	if err != nil {
		cancel2()
		t.Fatalf("raw stream failed: %v", err)
	}
	var hdrBuf [protocol.RawStreamFrameHeaderBytes]byte
	_, err = io.ReadFull(rawResp.Body, hdrBuf[:])
	if err != nil {
		cancel2()
		rawResp.Body.Close()
		t.Fatalf("read raw header: %v", err)
	}
	hdr, err := protocol.DecodeRawStreamFrameHeader(hdrBuf)
	if err != nil {
		cancel2()
		rawResp.Body.Close()
		t.Fatalf("decode raw header: %v", err)
	}
	payload := make([]byte, hdr.PayloadBytes)
	_, err = io.ReadFull(rawResp.Body, payload)
	cancel2()
	rawResp.Body.Close()
	if err != nil || !bytes.Equal(payload, frame.Data) {
		t.Fatalf("raw stream payload mismatch: err=%v", err)
	}
	if hdr.MonoNS != wantMonoNS {
		t.Fatalf("raw stream MonoNS = %d, want %d", hdr.MonoNS, wantMonoNS)
	}
}

func TestDisplayStreamFallbackMonotonicNS(t *testing.T) {
	frame := testCapturedRGB24()
	ctrl := fakeDisplayFrameCtrl{frame: frame, monoNS: 0}
	base := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	handler := newDisplayFrameMux(base, ctrl, "secret-token", false)
	srv := httptest.NewServer(handler)
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/display/stream?format=raw&fps=15", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("raw stream failed: %v", err)
	}
	defer resp.Body.Close()
	var hdrBuf [protocol.RawStreamFrameHeaderBytes]byte
	if _, err := io.ReadFull(resp.Body, hdrBuf[:]); err != nil {
		t.Fatalf("read raw header: %v", err)
	}
	hdr, err := protocol.DecodeRawStreamFrameHeader(hdrBuf)
	if err != nil || hdr.MonoNS == 0 {
		t.Fatalf("expected non-zero fallback MonoNS, got hdr=%+v err=%v", hdr, err)
	}
}

func TestMenuDisplayFrameController(t *testing.T) {
	fc := shell.NewFrameCapture()
	img := image.NewRGBA(image.Rect(0, 0, 2, 1))
	img.SetRGBA(0, 0, color.RGBA{R: 0xAA, G: 0xBB, B: 0xCC, A: 0xFF})
	img.SetRGBA(1, 0, color.RGBA{R: 0x11, G: 0x22, B: 0x33, A: 0xFF})
	fc.SetLoopPaused(true, func() (*image.RGBA, string) { return img, "tenfoot" })
	fc.Publish(img, "tenfoot")

	ctrl := NewMenuDisplayFrameController(fc)
	if _, apiErr := ctrl.CaptureFrame(context.Background(), protocol.DisplayFrameSourceRaw); apiErr == nil || apiErr.Code != protocol.CodeUnsupportedOperation {
		t.Fatalf("expected unsupported_operation for raw on menu, got %+v", apiErr)
	}
	got, apiErr := ctrl.CaptureFrame(context.Background(), protocol.DisplayFrameSourceAuto)
	if apiErr != nil {
		t.Fatalf("menu auto capture: %+v", apiErr)
	}
	want := []byte{0xAA, 0xBB, 0xCC, 0x11, 0x22, 0x33}
	if got.Meta.Source != protocol.DisplayFrameSourceMenu || got.Meta.Sequence != 1 || !bytes.Equal(got.Data, want) {
		t.Fatalf("unexpected menu frame: meta=%+v data=%x", got.Meta, got.Data)
	}
}

func TestDisplayRoutesCORS(t *testing.T) {
	ctrl := &fakeDisplayFrameCtrl{
		frame: protocol.CapturedFrame{
			Meta: protocol.DisplayFrameMetadata{
				Source:      protocol.DisplayFrameSourceRaw,
				PixelFormat: protocol.DisplayFramePixelFormatRGB24,
				Width:       2,
				Height:      1,
				Stride:      6,
				Sequence:    1,
			},
			Data: []byte{1, 2, 3, 4, 5, 6},
		},
	}
	handler := newDisplayFrameMux(http.NotFoundHandler(), ctrl, "secret-token", false)
	for _, path := range []string{"/v1/display/frame", "/v1/display/stream"} {
		wOpt := httptest.NewRecorder()
		handler.ServeHTTP(wOpt, httptest.NewRequest(http.MethodOptions, path, nil))
		if wOpt.Code != http.StatusNoContent ||
			wOpt.Header().Get("Access-Control-Allow-Origin") != "*" ||
			wOpt.Header().Get("Access-Control-Allow-Headers") != "Authorization" {
			t.Fatalf("OPTIONS %s = %d headers=%v", path, wOpt.Code, wOpt.Header())
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/display/frame?format=raw", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("GET /v1/display/frame = %d headers=%v", w.Code, w.Header())
	}
}
