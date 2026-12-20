package targetclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestSoundFontClientProbeAndStage(t *testing.T) {
	t.Parallel()
	data := append([]byte("RIFF\x10\x00\x00\x00sfbk"), bytes.Repeat([]byte{3}, 16)...)
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/library/soundfonts/probe":
			_ = json.NewEncoder(w).Encode(protocol.SoundFontStatus{SHA256: sha, Staged: false})
		case "/v1/library/soundfonts":
			_ = json.NewEncoder(w).Encode(protocol.SoundFontStatus{SHA256: sha, Size: int64(len(data)), Staged: true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	client := NewClient(base, "tok", srv.Client())

	st, err := client.SoundFont(context.Background(), sha)
	if err != nil || st.Staged {
		t.Fatalf("probe = %+v %v", st, err)
	}
	st, err = client.StageSoundFont(context.Background(), sha, int64(len(data)), bytes.NewReader(data))
	if err != nil || !st.Staged || st.Size != int64(len(data)) {
		t.Fatalf("stage = %+v %v", st, err)
	}
}
