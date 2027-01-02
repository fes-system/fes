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

	"github.com/fes-system/fes/sources/software/dreamcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestDreamcastResolveVerifiedImage(t *testing.T) {
	ctx := context.Background()
	r := &Runtime{diskImageRoot: t.TempDir()}
	media := make([]byte, dreamcast.HeaderSize+dreamcast.BIOSSize+dreamcast.FlashSize)
	copy(media, "FESGDI1\x00")
	key := fmt.Sprintf("%x", sha256.Sum256(media))
	if _, e := r.resolveDreamcastImage(key); e == nil {
		t.Fatal("missing firmware admitted")
	}
	if _, e := r.StageDiskImage(ctx, key, int64(len(media)), bytes.NewReader(media)); e != nil {
		t.Fatal(e)
	}
	path, e := r.resolveDreamcastImage(key)
	if e != nil || path != r.diskImagePath(key) {
		t.Fatalf("valid image %q, %v", path, e)
	}
	// A launch checks the copy's size and does not read it all again.
	if err := os.Truncate(path, int64(len(media))-1); err != nil {
		t.Fatal(err)
	}
	if _, e := r.resolveDreamcastImage(key); e == nil || e.Code != protocol.CodeBadRequest {
		t.Fatalf("short image result %v", e)
	}
}

func TestDreamcastLoadSocket(t *testing.T) {
	// A successful response for another core must never bind this launch.
	socket := newSequenceSocketFixture(t, []string{fixtureLines(t, "protocol-v2.jsonl")[5] + "\n"})
	client := NewClient(socket.path)
	for _, file := range []string{"", "relative", "/tmp/games/../bios"} {
		if _, err := client.LoadDreamcastCore(context.Background(), "/tmp/package", fixturePackageID, file); !errors.Is(err, errInvalidRuntimeRequest) {
			t.Fatalf("image %q error %v", file, err)
		}
	}
	if _, err := client.LoadDreamcastCore(context.Background(), "/tmp/package", fixturePackageID, "/tmp/game.img"); err == nil {
		t.Fatal("unexpected active package")
	}
	calls := socket.wait(t)
	var got map[string]any
	if len(calls) != 1 || json.Unmarshal([]byte(calls[0]), &got) != nil || len(got) != 5 || got["protocol"] != float64(2) || got["operation"] != "load_dreamcast_core" || got["package_id"] != fixturePackageID || got["package_path"] != "/tmp/package" || got["image_path"] != "/tmp/game.img" {
		t.Fatalf("calls %+v", calls)
	}
}
