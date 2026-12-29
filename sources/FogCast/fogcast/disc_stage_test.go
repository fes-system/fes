package fogcast

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type discStageClient struct {
	*fakeServiceClient
	held    map[string]protocol.DiskImageStatus
	uploads int
	during  func()
	corrupt bool
}

func (c *discStageClient) DiscImage(_ context.Context, source string) (protocol.DiskImageStatus, error) {
	return c.held[source], nil
}

func (c *discStageClient) StageDiscImage(_ context.Context, source string, size int64, body io.Reader) (protocol.DiskImageStatus, error) {
	c.uploads++
	hash := sha256.New()
	first := make([]byte, 16)
	if _, err := io.ReadFull(body, first); err != nil {
		return protocol.DiskImageStatus{}, err
	}
	hash.Write(first)
	if c.during != nil {
		c.during()
	}
	if c.corrupt {
		hash.Write([]byte{1})
	}
	n, err := io.Copy(hash, body)
	if err != nil {
		return protocol.DiskImageStatus{}, err
	}
	status := protocol.DiskImageStatus{SHA256: hex.EncodeToString(hash.Sum(nil)), Size: n + 16, Staged: true}
	c.held[source] = status
	return status, nil
}

func TestAPsxDiscIsCopiedOnceBeforeItsLaunches(t *testing.T) {
	ctx := t.Context()
	store, err := catalog.OpenContext(ctx, filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	client := &discStageClient{fakeServiceClient: &fakeServiceClient{}, held: map[string]protocol.DiskImageStatus{}}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store,
		&fakeServiceScanner{}, &fakeServicePreparer{}, client)
	root := catalog.Root{ID: "discs", System: protocol.PsxPlatform, Path: t.TempDir()}
	s.roots, s.rootsByID = []catalog.Root{root}, map[string]catalog.Root{root.ID: root}
	port := misterShellPort("psx", protocol.MisterPsxCore, true)
	s.corePackages = directCDPackages{list: []corepackage.Inspection{port}}
	s.psxBIOS = filepath.Join(t.TempDir(), "psx.bin")
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(name, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(s.psxBIOS, bytes.Repeat([]byte{9}, 512<<10))
	write(filepath.Join(root.Path, "Disc.bin"), bytes.Repeat([]byte{1}, 4*2352))
	write(filepath.Join(root.Path, "Disc.cue"), []byte("FILE \"Disc.bin\" BINARY\n TRACK 01 MODE2/2352\n  INDEX 01 00:00:00\n"))
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, s.roots); err != nil {
		t.Fatal(err)
	}
	games, err := store.Games(ctx)
	if err != nil || len(games) != 1 {
		t.Fatalf("scanned %+v, %v", games, err)
	}
	game := games[0]
	size := int64(16 + 12 + 512<<10 + 4*2352)
	client.during = func() {
		if got := s.DiscProgress(); got.GameID != game.ID || got.DoneBytes < 16 || got.DoneBytes > size || got.TotalBytes != size {
			t.Errorf("progress during the copy: %+v", got)
		}
		// The menu asks for health all the time, and a late answer makes it
		// say that the host is unreachable.
		if _, err := s.Health(ctx); err != nil {
			t.Errorf("health during the copy: %v", err)
		}
	}
	done, polled := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(polled)
		for {
			select {
			case <-done:
				return
			default:
				s.DiscProgress()
			}
		}
	}()
	err = s.PrepareDisc(ctx, game.ID)
	close(done)
	<-polled
	if err != nil || client.uploads != 1 {
		t.Fatalf("prepare: %d uploads, %v", client.uploads, err)
	}
	if got := s.DiscProgress(); got != (DiscProgress{}) {
		t.Fatalf("progress after the copy: %+v", got)
	}
	disc, err := catalog.OpenPsxCD(root.Path, "Disc.cue", s.psxBIOS)
	if err != nil {
		t.Fatal(err)
	}
	defer disc.Close()
	stream, err := io.ReadAll(disc)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(stream)
	// The launch reuses the copy, under the digest that names its saves.
	for range 2 {
		media, digest, err := s.readDirectCD(ctx, game.ID, port.Descriptor)
		if err != nil {
			t.Fatal(err)
		}
		media.Close()
		if !media.staged || media.size != size || digest != hex.EncodeToString(sum[:]) || client.uploads != 1 {
			t.Fatalf("media %+v, digest %s, %d uploads", media, digest, client.uploads)
		}
	}
	write(filepath.Join(root.Path, "Disc.bin"), bytes.Repeat([]byte{2}, 4*2352))
	client.corrupt = true
	if err := s.PrepareDisc(ctx, game.ID); apiCode(err) != protocol.CodeDigestMismatch || client.uploads != 2 {
		t.Fatalf("a damaged copy passed: %d uploads, %v", client.uploads, err)
	}
}
