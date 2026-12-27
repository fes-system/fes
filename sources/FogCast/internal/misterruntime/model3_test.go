package misterruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/fes-system/fes/sources/software/model3"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestModel3ResolveVerifiedImage(t *testing.T) {
	ctx := context.Background()
	r := &Runtime{diskImageRoot: t.TempDir()}
	media := make([]byte, model3.HeaderSize+512)
	copy(media, model3.Magic)
	key := fmt.Sprintf("%x", sha256.Sum256(media))
	if _, e := r.resolveModel3Image(key); e == nil {
		t.Fatal("missing image admitted")
	}
	if _, e := r.StageDiskImage(ctx, key, int64(len(media)), bytes.NewReader(media)); e != nil {
		t.Fatal(e)
	}
	path, e := r.resolveModel3Image(key)
	if e != nil || path != r.diskImagePath(key) {
		t.Fatalf("valid image %q, %v", path, e)
	}
	media[len(media)-1] = 1
	if err := os.WriteFile(path, media, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, e := r.resolveModel3Image(key); e == nil || e.Code != protocol.CodeDigestMismatch {
		t.Fatalf("corrupt image result %v", e)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("corrupt image would be reused")
	}
}

func TestModel3LoadSocket(t *testing.T) {
	socket := newSequenceSocketFixture(t, []string{fixtureLines(t, "protocol-v2.jsonl")[5] + "\n"})
	client := NewClient(socket.path)
	for _, file := range []string{"", "relative", "/tmp/games/../m3"} {
		if _, err := client.LoadModel3Core(context.Background(), "/tmp/package", fixturePackageID, file, CoreDataRoot, "vf3"); !errors.Is(err, errInvalidRuntimeRequest) {
			t.Fatalf("image %q error %v", file, err)
		}
	}
	if _, err := client.LoadModel3Core(context.Background(), "/tmp/package", fixturePackageID, "/tmp/game.fesm3", CoreDataRoot, "vf3"); err == nil {
		t.Fatal("unexpected active package for non-model3 response")
	}
	calls := socket.wait(t)
	var got map[string]any
	if len(calls) != 1 || json.Unmarshal([]byte(calls[0]), &got) != nil ||
		got["protocol"] != float64(2) ||
		got["operation"] != "load_model3_core" ||
		got["package_id"] != fixturePackageID ||
		got["package_path"] != "/tmp/package" ||
		got["image_path"] != "/tmp/game.fesm3" ||
		got["data_root"] != CoreDataRoot ||
		got["game_id"] != "vf3" {
		t.Fatalf("calls %+v", calls)
	}
}
