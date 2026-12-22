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
	"time"
)

func TestParseStreamRecordArgsValidation(t *testing.T) {
	if _, err := parseStreamRecordArgs([]string{"--duration", "-1s"}); err == nil {
		t.Fatal("expected negative duration to fail")
	}
	if _, err := parseStreamRecordArgs([]string{"--format", "flv"}); err == nil {
		t.Fatal("expected invalid format to fail")
	}
	if _, err := parseStreamRecordArgs([]string{"--source", "bogus"}); err == nil {
		t.Fatal("expected invalid source to fail")
	}
	if _, err := parseStreamRecordArgs([]string{"a.mkv", "b.mkv"}); err == nil {
		t.Fatal("expected extra output path to fail")
	}
	parsed, err := parseStreamRecordArgs([]string{"--target", "de25-cbl", "--source", "raw", "--fps", "15", "--duration", "2s"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if parsed.output != "capture.mkv" || parsed.target != "de25-cbl" || parsed.opts.Source != "raw" || parsed.opts.FPS != 15 || parsed.duration != 2*time.Second {
		t.Fatalf("unexpected parsed args: %+v", parsed)
	}
}

func TestStreamRecordCLIRejectsJSONWithStdout(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--api", "http://127.0.0.1:8787", "--json", "stream-record", "-"}, &stdout, &stderr, nil)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 (stderr=%s stdout=%s)", code, stderr.String(), stdout.String())
	}
}

func TestStreamRecordCLIDurationBoundedFileAndJSON(t *testing.T) {
	chunk := []byte{0x1a, 0x45, 0xdf, 0xa3, 0x01, 0x02, 0x03, 0x04}
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/session/av/stream" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "video/x-matroska")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		for {
			if _, err := w.Write(chunk); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}))
	defer srv.Close()

	outPath := filepath.Join(t.TempDir(), "out.mkv")
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{
		"--api", srv.URL,
		"--json",
		"stream-record",
		"--target", "de25-cbl",
		"--source", "raw",
		"--fps", "12",
		"--quality", "80",
		"--duration", "120ms",
		outPath,
	}, &stdout, &stderr, nil)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}
	if gotQuery != "format=mkv&fps=12&quality=80&source=raw&target=de25-cbl" {
		t.Fatalf("unexpected query: %q", gotQuery)
	}
	data, err := os.ReadFile(outPath)
	if err != nil || len(data) == 0 || !bytes.HasPrefix(data, chunk) {
		t.Fatalf("unexpected file output: err=%v len=%d", err, len(data))
	}
	var res streamRecordResult
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		t.Fatalf("decode json: %v (raw=%s)", err, stdout.String())
	}
	if res.Output != outPath || res.Target != "de25-cbl" || res.Source != "raw" || res.Format != "mkv" || res.FPS != 12 || res.Bytes != int64(len(data)) {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestStreamRecordCLIStdoutAndError(t *testing.T) {
	want := []byte{0x1a, 0x45, 0xdf, 0xa3, 0xde, 0xad, 0xbe, 0xef}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("target") == "busy" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"BUSY","message":"too many concurrent A/V streams","phase":"display"}}`))
			return
		}
		w.Header().Set("Content-Type", "video/x-matroska")
		_, _ = w.Write(want)
	}))
	defer srv.Close()

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--api", srv.URL, "stream-record", "-"}, &stdout, &stderr, nil)
	if code != 0 || !bytes.Equal(stdout.Bytes(), want) {
		t.Fatalf("stdout capture failed: code=%d stderr=%s got=%x", code, stderr.String(), stdout.Bytes())
	}

	stdout.Reset()
	stderr.Reset()
	errCode := Run(context.Background(), []string{"--api", srv.URL, "--json", "stream-record", "--target", "busy", filepath.Join(t.TempDir(), "busy.mkv")}, &stdout, &stderr, nil)
	if errCode != 1 {
		t.Fatalf("busy exit code = %d, want 1", errCode)
	}
	var env errorResult
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("decode error json: %v (raw=%s)", err, stdout.String())
	}
	if env.Error.Code != "BUSY" {
		t.Fatalf("unexpected error code: %+v", env)
	}
}
