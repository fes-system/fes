package fogcastcli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestScreenshotCLIWritesFileAndJSON(t *testing.T) {
	want := []byte("\x89PNG\r\n\x1a\nfake-png-payload")
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/session/frame" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "image/png")
		protocol.SetDisplayFrameHeaders(w.Header(), protocol.DisplayFrameMetadata{
			Source:        protocol.DisplayFrameSourceRaw,
			CaptureFormat: "fvc1",
			PixelFormat:   protocol.DisplayFramePixelFormatRGB24,
			Width:         320,
			Height:        200,
			Sequence:      42,
			CoreID:        "fes.c64",
		})
		_, _ = w.Write(want)
	}))
	defer srv.Close()

	outPath := filepath.Join(t.TempDir(), "shot.png")
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{
		"--api", srv.URL,
		"--json",
		"screenshot",
		"--target", "kit-b",
		"--source", "raw",
		"--format", "png",
		outPath,
	}, &stdout, &stderr, nil)
	if code != 0 {
		t.Fatalf("unexpected exit code %d: stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}
	if gotQuery != "format=png&source=raw&target=kit-b" {
		t.Fatalf("unexpected query: %q", gotQuery)
	}
	gotBytes, err := os.ReadFile(outPath)
	if err != nil || !bytes.Equal(gotBytes, want) {
		t.Fatalf("output file mismatch: err=%v len=%d", err, len(gotBytes))
	}
	var res screenshotResult
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		t.Fatalf("decode json output: %v (raw=%s)", err, stdout.String())
	}
	if res.Width != 320 || res.Height != 200 || res.Sequence != 42 || res.Source != "raw" || res.CoreID != "fes.c64" {
		t.Fatalf("unexpected json metadata: %+v", res)
	}
}
