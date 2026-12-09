package hostclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestImportCoreMedia(t *testing.T) {
	t.Parallel()
	payload := bytes.Repeat([]byte{0x55, 0xaa}, int(protocol.FirmwareBytes/2))
	wantID := fmt.Sprintf("%x", sha256.Sum256(payload))
	var gotBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/core-media":
			if r.Header.Get("Content-Type") != "application/octet-stream" || r.ContentLength != protocol.FirmwareBytes {
				t.Errorf("import headers = %q len=%d", r.Header.Get("Content-Type"), r.ContentLength)
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read body: %v", err)
			}
			gotBody = body
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(CoreMedia{MediaID: wantID, Size: int64(len(body))})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := NewClient(server.URL, server.Client())
	media, err := client.ImportCoreMedia(context.Background(), protocol.FirmwareBytes, bytes.NewReader(payload))
	if err != nil || media.MediaID != wantID || media.Size != protocol.FirmwareBytes {
		t.Fatalf("import = %+v err=%v", media, err)
	}
	if !bytes.Equal(gotBody, payload) {
		t.Fatalf("stored %d bytes", len(gotBody))
	}

}

func TestImportCoreMediaRejectsEmptyAndMismatchedIdentity(t *testing.T) {
	t.Parallel()
	client := NewClient("http://127.0.0.1:1", nil)
	if _, err := client.ImportCoreMedia(context.Background(), 0, strings.NewReader("x")); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty err = %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(CoreMedia{MediaID: strings.Repeat("a", 64), Size: 3})
	}))
	t.Cleanup(server.Close)
	if _, err := NewClient(server.URL, server.Client()).ImportCoreMedia(context.Background(), 4, strings.NewReader("abcd")); err == nil || !strings.Contains(err.Error(), "identity") {
		t.Fatalf("mismatch err = %v", err)
	}
}

func TestBundledFirmwareReadsListAndOlderHosts(t *testing.T) {
	t.Parallel()
	good := protocol.BundledFirmware{ID: "emutos-192us", CoreID: "fes.atari-st", ROMID: "atari-st-firmware", Size: 196608, MediaID: strings.Repeat("e", 64), Licence: "GPL-2.0-only"}
	bad := good
	bad.MediaID = "not-a-digest"
	for _, tc := range []struct {
		name   string
		status int
		body   any
		want   int
		err    bool
	}{
		{name: "list", status: http.StatusOK, body: protocol.BundledFirmwareList{Firmware: []protocol.BundledFirmware{good, bad}}, want: 1},
		{name: "older host", status: http.StatusNotFound, want: 0},
		{name: "unsupported", status: http.StatusNotImplemented, want: 0},
		{name: "refused", status: http.StatusForbidden, err: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/library/firmware/bundled" {
					t.Errorf("request %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				if tc.body != nil {
					_ = json.NewEncoder(w).Encode(tc.body)
				}
			}))
			defer server.Close()
			list, err := NewClient(server.URL, server.Client()).BundledFirmware(context.Background())
			if (err != nil) != tc.err || len(list) != tc.want {
				t.Fatalf("list %+v err=%v", list, err)
			}
			if tc.want == 1 {
				if fw, ok := BundledFirmwareFor(list, "fes.atari-st", "atari-st-firmware", 196608); !ok || fw != good {
					t.Fatalf("lookup %+v %v", fw, ok)
				}
				if _, ok := BundledFirmwareFor(list, "fes.atari-st", "atari-st-firmware", 262144); ok {
					t.Fatal("lookup ignored size")
				}
			}
		})
	}
}
