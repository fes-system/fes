package corecatalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetchVerifiedBlob(t *testing.T) {
	payload := []byte("hello verified catalog blob payload")
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.bin":
			_, _ = w.Write(payload)
		case "/extra.bin":
			_, _ = w.Write(append(append([]byte(nil), payload...), '!'))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &RemoteClient{HTTPClient: srv.Client(), BlobHTTPClient: srv.Client()}
	src := Source{ID: "test", BaseURL: srv.URL}

	var calls int
	var lastDown, lastTot int64
	got, err := client.FetchVerifiedBlob(context.Background(), src, "ok.bin", wantSHA, int64(len(payload)), func(d, tot int64) {
		calls++
		lastDown, lastTot = d, tot
	})
	if err != nil {
		t.Fatalf("FetchVerifiedBlob ok: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("got %q, want %q", got, payload)
	}
	if calls == 0 || lastDown != int64(len(payload)) || lastTot != int64(len(payload)) {
		t.Fatalf("progress calls=%d last=(%d,%d)", calls, lastDown, lastTot)
	}

	if _, err := client.FetchVerifiedBlob(context.Background(), src, "ok.bin", "0000000000000000000000000000000000000000000000000000000000000000", int64(len(payload)), nil); err == nil {
		t.Fatal("expected SHA-256 mismatch error")
	}
	if _, err := client.FetchVerifiedBlob(context.Background(), src, "extra.bin", wantSHA, int64(len(payload)), nil); err == nil {
		t.Fatal("expected trailing-byte error")
	}
}
