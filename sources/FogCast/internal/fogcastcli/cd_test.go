package fogcastcli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestCoreCdInstallSupportsCueBinAndRejectsInvalid(t *testing.T) {
	dir, temp := t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", temp)

	binPath := filepath.Join(dir, "disc.bin")
	binData := bytes.Repeat([]byte{0xa5}, 4*2352)
	if err := os.WriteFile(binPath, binData, 0o600); err != nil {
		t.Fatal(err)
	}
	cuePath := filepath.Join(dir, "disc.cue")
	cueText := "FILE \"disc.bin\" BINARY\n  TRACK 01 MODE1/2352\n    INDEX 01 00:00:00\n" +
		"  TRACK 02 AUDIO\n    INDEX 00 00:00:02\n    INDEX 01 00:00:03\n"
	if err := os.WriteFile(cuePath, []byte(cueText), 0o600); err != nil {
		t.Fatal(err)
	}

	plan, err := protocol.PlanCueDisc(cuePath)
	if err != nil {
		t.Fatal(err)
	}
	rc, err := protocol.OpenCueDiscStream(plan)
	if err != nil {
		t.Fatal(err)
	}
	expectedBytes, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(expectedBytes)
	expectedID := hex.EncodeToString(sum[:])

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/api/v1/core-media/cd" || r.ContentLength != plan.TotalBytes {
			t.Errorf("request=%s %s len=%d want %d", r.Method, r.URL.Path, r.ContentLength, plan.TotalBytes)
		}
		got, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(got, expectedBytes) {
			t.Errorf("body mismatch err=%v len=%d", err, len(got))
		}
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(map[string]any{"media_id": expectedID, "size": plan.TotalBytes})
	}))
	defer server.Close()

	var out, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--api", server.URL, "--json", "core-cd-install", cuePath}, &out, &stderr, nil)
	if code != 0 || calls.Load() != 1 {
		t.Fatalf("code=%d calls=%d stderr=%s", code, calls.Load(), stderr.String())
	}
	assertNoMediaTemps(t, temp)

	// Missing .bin file should fail locally with line-numbered cue error without hitting server.
	missingCue := filepath.Join(dir, "missing.cue")
	if err := os.WriteFile(missingCue, []byte("FILE \"nope.bin\" BINARY\nTRACK 01 AUDIO\nINDEX 01 00:00:00\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result := runCoreLibraryCommand(context.Background(), server.URL, []string{"core-cd-install", missingCue})
	if e, ok := result.err.(*protocol.APIError); !ok || e.Code != protocol.CodeBadRequest || !strings.Contains(e.Message, "cue line 1:") {
		t.Fatalf("expected cue line 1 APIError, got %+v", result)
	}
	if calls.Load() != 1 {
		t.Fatalf("unexpected server call on invalid cue, calls=%d", calls.Load())
	}

	// Non-2048 aligned .iso must be rejected before upload.
	badIso := filepath.Join(dir, "bad.iso")
	if err := os.WriteFile(badIso, make([]byte, 2049), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := Run(context.Background(), []string{"--api", server.URL, "--json", "core-cd-install", badIso}, &out, &stderr, nil); code == 0 || calls.Load() != 1 {
		t.Fatalf("expected local rejection for unaligned iso, code=%d calls=%d", code, calls.Load())
	}
}
