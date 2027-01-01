package misterruntime_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/misterruntime"
	"github.com/fes-system/fes/sources/software/protocol"
)

func testDisc(fill byte) (data []byte, sha, source string) {
	data = append([]byte("FESPSX1\x00"), bytes.Repeat([]byte{fill}, 5000)...)
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:]), strings.Repeat(hex.EncodeToString([]byte{fill}), 32)
}

func TestGameDiscsAreFoundBySourceAndEvicted(t *testing.T) {
	root := filepath.Join(t.TempDir(), "disk-images")
	r := misterruntime.NewRuntime(nil, "", 0, 0, misterruntime.WithDiskImageRoot(root))
	ctx := t.Context()
	data, sha, source := testDisc(1)
	if got, err := r.DiscImage(ctx, source); err != nil || got.Staged {
		t.Fatalf("absent disc: %+v, %v", got, err)
	}
	if _, err := r.StageDiscImage(ctx, source, int64(len(data))+1, bytes.NewReader(data)); err == nil {
		t.Fatal("a short disc was kept")
	}
	if got, err := r.StageDiscImage(ctx, source, int64(len(data)), bytes.NewReader(data)); err != nil || !got.Staged || got.SHA256 != sha || got.Size != int64(len(data)) {
		t.Fatalf("staged %+v, %v", got, err)
	}
	if got, err := r.DiscImage(ctx, source); err != nil || !got.Staged || got.SHA256 != sha || got.Size != int64(len(data)) {
		t.Fatalf("kept disc: %+v, %v", got, err)
	}
	// Four images are kept. Asking for a disc makes it the last to go.
	age := func(sha string, minutes int) {
		at := time.Now().Add(-time.Duration(minutes) * time.Minute)
		if err := os.Chtimes(filepath.Join(root, sha+".img"), at, at); err != nil {
			t.Fatal(err)
		}
	}
	age(sha, 100)
	for fill := byte(2); fill <= 5; fill++ {
		if got, err := r.DiscImage(ctx, source); err != nil || !got.Staged {
			t.Fatalf("a disc in use was evicted: %+v, %v", got, err)
		}
		data, sha, source := testDisc(fill)
		if _, err := r.StageDiscImage(ctx, source, int64(len(data)), bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
		age(sha, 50-int(fill))
	}
	_, _, second := testDisc(2)
	if got, err := r.DiscImage(ctx, second); err != nil || got.Staged {
		t.Fatalf("the least recently used disc was kept: %+v, %v", got, err)
	}
	if left, _ := filepath.Glob(filepath.Join(root, "*.source")); len(left) != 4 {
		t.Fatalf("source files left: %v", left)
	}
}

func TestStagedMediaLoadsTheKeptDisc(t *testing.T) {
	root := filepath.Join(t.TempDir(), "disk-images")
	response := streamResponse()
	loaded := ""
	control := &streamControl{mediaControl: mediaControl{packageControl: packageControl{status2: &response}}}
	control.stream = func(_ context.Context, path, _ string, _ uint64, _ uint32) (misterruntime.Protocol2Response, error) {
		loaded = path
		return response, nil
	}
	r := misterruntime.NewRuntime(control, "", 0, 0, misterruntime.WithDiskImageRoot(root))
	data, sha, source := testDisc(1)
	binding := protocol.DevelopmentMediaBinding{PackageID: strings.Repeat("a", 64), Generation: 9, Stream: true, Staged: true, GameID: "psx-disc", BaseMediaID: sha}
	load := func() *protocol.APIError {
		return r.LoadDevelopmentMedia(t.Context(), int64(len(data)), http.NoBody, binding)
	}
	if err := load(); err == nil || err.Code != protocol.CodeBadRequest || loaded != "" {
		t.Fatalf("a disc the kit lacks was loaded: %v", err)
	}
	if _, err := r.StageDiscImage(t.Context(), source, int64(len(data)), bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(root, sha+".img")
	if err := load(); err != nil || loaded != image {
		t.Fatalf("loaded %q: %v", loaded, err)
	}
	kept := func() bool {
		t.Helper()
		got, err := r.DiscImage(t.Context(), source)
		if err != nil {
			t.Fatal(err)
		}
		return got.Staged
	}
	if !kept() {
		t.Fatal("the disc went with its launch")
	}
	// A refusal for another reason keeps the disc. A copy that changed on the
	// card goes, so that the next launch makes a new one.
	control.stream = func(context.Context, string, string, uint64, uint32) (misterruntime.Protocol2Response, error) {
		return misterruntime.Protocol2Response{Error: &misterruntime.Protocol2Error{Code: "invalid_request", Message: "refused"}}, nil
	}
	if err := load(); err == nil || !kept() {
		t.Fatalf("a sound disc was removed, or a refusal passed: %v", err)
	}
	data[len(data)-1] ^= 1
	if err := os.WriteFile(image, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := load(); err == nil || kept() {
		t.Fatalf("a changed disc was kept, or a refusal passed: %v", err)
	}
}

// Saves are named by the disc alone, so the kit names its copy the same way,
// whatever boot ROMs precede the disc.
func TestADiscWithBootROMsIsNamedByTheDisc(t *testing.T) {
	r := misterruntime.NewRuntime(nil, "", 0, 0, misterruntime.WithDiskImageRoot(filepath.Join(t.TempDir(), "disk-images")))
	disc, sha, _ := testDisc(1)
	for i, rom := range []string{"rom1", "rom2"} {
		_, _, source := testDisc(byte(10 + i))
		data := append([]byte("FESBOOT1\x01\x00\x00\x00\x06\x00\x00\x00\x04\x00\x00\x00"+rom), disc...)
		got, err := r.StageDiscImage(t.Context(), source, int64(len(data)), bytes.NewReader(data))
		if err != nil || got.SHA256 != sha || got.Size != int64(len(data)) {
			t.Fatalf("staged %+v, %v", got, err)
		}
	}
	// The second copy replaced the first.
	_, _, first := testDisc(10)
	if got, err := r.DiscImage(t.Context(), first); err != nil || got.Staged {
		t.Fatalf("the replaced copy is still offered: %+v, %v", got, err)
	}
}
