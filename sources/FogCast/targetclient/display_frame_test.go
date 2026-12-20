package targetclient

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestCaptureFrameAndOpenDisplayStream(t *testing.T) {
	wantPayload := []byte{1, 2, 3, 4, 5, 6}
	var gotAuth string
	var gotLease string
	var gotFrameQuery string
	var gotStreamQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotLease = r.Header.Get("X-FES-Kit-Lease")
		switch r.URL.Path {
		case "/v1/display/frame":
			gotFrameQuery = r.URL.RawQuery
			w.Header().Set("Content-Type", "application/octet-stream")
			protocol.SetDisplayFrameHeaders(w.Header(), protocol.DisplayFrameMetadata{
				Source:        protocol.DisplayFrameSourceRaw,
				CaptureFormat: "fvc1",
				PixelFormat:   protocol.DisplayFramePixelFormatRGB24,
				Width:         2,
				Height:        1,
				Sequence:      7,
				CoreID:        "fes.c64",
			})
			_, _ = w.Write(wantPayload)
		case "/v1/display/stream":
			gotStreamQuery = r.URL.RawQuery
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(wantPayload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(base, "tok123", srv.Client())

	frame, err := client.CaptureFrame(context.Background(), protocol.DisplayFrameOptions{
		Source: protocol.DisplayFrameSourceRaw,
		Format: protocol.DisplayFrameFormatRaw,
	})
	if err != nil {
		t.Fatalf("CaptureFrame failed: %v", err)
	}
	if gotAuth != "Bearer tok123" || gotLease != "" {
		t.Fatalf("unexpected headers: auth=%q lease=%q", gotAuth, gotLease)
	}
	if gotFrameQuery != "format=raw&source=raw" {
		t.Fatalf("unexpected frame query: %q", gotFrameQuery)
	}
	if !bytes.Equal(frame.Data, wantPayload) || frame.Meta.Width != 2 || frame.Meta.Sequence != 7 || frame.Meta.CoreID != "fes.c64" {
		t.Fatalf("unexpected frame: %+v data=%x", frame.Meta, frame.Data)
	}

	resp, err := client.OpenDisplayStream(context.Background(), protocol.DisplayStreamOptions{
		Source: protocol.DisplayFrameSourceAuto,
		Format: protocol.DisplayStreamFormatRaw,
		FPS:    12,
	})
	if err != nil {
		t.Fatalf("OpenDisplayStream failed: %v", err)
	}
	defer resp.Body.Close()
	if gotStreamQuery != "format=raw&fps=12&source=auto" {
		t.Fatalf("unexpected stream query: %q", gotStreamQuery)
	}
	got, err := io.ReadAll(resp.Body)
	if err != nil || !bytes.Equal(got, wantPayload) {
		t.Fatalf("unexpected stream payload: err=%v data=%x", err, got)
	}
}
