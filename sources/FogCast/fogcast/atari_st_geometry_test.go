package fogcast

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestLiveAtariStGeometryValidatesSizeAndActiveExtension(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.Open(t.TempDir() + "/catalog.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	id := strings.Repeat("a", 64)
	status := func(state string) protocol.Status {
		s := computerSessionStatus(id, 4, state)
		s.CorePackage.ActiveInterfaces = []protocol.RuntimeInterface{{ID: protocol.AtariStFloppyInterface().ID, Major: 1}, {ID: protocol.AtariStFloppyGeometryInterface().ID, Major: 1}}
		s.CorePackage.MediaUnits = []protocol.MediaUnitStatus{{Interface: protocol.AtariStFloppyInterface(), MinBytes: uint32(protocol.AtariStFloppyGeometryMinBytes), MaxBytes: uint32(protocol.AtariStFloppyGeometryMaxBytes), ChunkBytes: 512, State: state}}
		return s
	}
	client := &mediaUnitServiceClient{fakeServiceClient: fakeServiceClient{statusResult: status("empty")}, after: status}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.activeExecution = ExecutionFPGANative
	b := protocol.DevelopmentMediaBinding{PackageID: id, Generation: 4, Target: "dev"}
	for _, size := range []int{409600, 839680} {
		data := bytes.Repeat([]byte{0xa5}, size) // no BPB
		good, _, err := store.ImportCoreMediaStream(ctx, int64(size), bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.ReplaceLiveMedia(ctx, protocol.AtariStFloppyUnit, good.MediaID, "demo.st", b)
		if err != nil || got.CorePackage == nil || !bytes.Equal(client.inserted, data) {
			t.Fatal("valid demo replacement failed", err)
		}
		calls := client.inserts
		broken, _, err := store.ImportCoreMediaStream(ctx, int64(size-512), bytes.NewReader(data[512:]))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.ReplaceLiveMedia(ctx, protocol.AtariStFloppyUnit, broken.MediaID, "demo.st", b); err == nil || client.inserts != calls {
			t.Fatal("a size that is no layout reached target")
		}
		client.statusResult = status("ready")
		client.statusResult.CorePackage.ActiveInterfaces = client.statusResult.CorePackage.ActiveInterfaces[:1]
		if _, err := s.ReplaceLiveMedia(ctx, protocol.AtariStFloppyUnit, good.MediaID, "demo.st", b); err == nil || client.inserts != calls {
			t.Fatal("unnegotiated geometry reached target")
		}
		client.statusResult = status("ready")
	}
	raw := bytes.Repeat([]byte{0xa5}, int(protocol.TrackImageBytes))
	original, _, err := store.ImportCoreMediaStream(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	calls := client.inserts
	if _, err := s.ReplaceLiveMedia(ctx, protocol.AtariStFloppyUnit, original.MediaID, "demo.st", b); err == nil || client.inserts != calls {
		t.Fatal("raw tracks reached a drive without them")
	}
	plain := status
	status = func(state string) protocol.Status {
		s := plain(state)
		s.CorePackage.ActiveInterfaces = append(s.CorePackage.ActiveInterfaces, protocol.RuntimeInterface{ID: corepackage.AtariStTracksInterfaceID, Major: 1})
		return s
	}
	client.statusResult, client.after = status("ready"), status
	if _, err := s.ReplaceLiveMedia(ctx, protocol.AtariStFloppyUnit, original.MediaID, "demo.st", b); err != nil || !bytes.Equal(client.inserted, raw) {
		t.Fatal("raw tracks refused", err)
	}
}
