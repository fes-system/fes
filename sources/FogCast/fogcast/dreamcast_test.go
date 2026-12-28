package fogcast

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/dreamcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

func dreamcastFixture(t *testing.T) []byte {
	t.Helper()
	base, err := os.ReadFile("../corepackage/testdata/core-bundle-v2/manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer("fes.pong", "fes.dreamcast", "name = \"FES Pong\"", "name = \"Dreamcast\"\nsystem = \"dc\"", "de10_nano", "de25_nano", "5CSEBA6U23I7", "A5EB013BB23BE4SCS", "fes-gp-v1", protocol.DreamcastProfile, "fes.simple-game", "fes.application", "fes.gamepad", "fes.gamepad.ports").Replace(string(base))
	for _, iface := range []string{"fes.fabric.de25-scanout", "fes.memory.hps-ddr", "fes.fabric.de25-hps-window", "fes.video.session-display", "fes.capture.de25-native"} {
		minor, required := "0", "true"
		if iface == "fes.fabric.de25-scanout" {
			minor = "3"
		}
		if iface == "fes.capture.de25-native" {
			required = "false"
		}
		text += "\n[[interfaces]]\nid = \"" + iface + "\"\nmajor = 1\nminor = " + minor + "\nrequired = " + required + "\n"
	}
	return corePackageArchiveFixture(t, []byte(text))
}

type dreamcastClient struct {
	*cdMachineClient
	inspect corepackage.Inspection
}

func (c *dreamcastClient) LoadLibraryMachineCore(_ context.Context, _ int64, _ io.Reader, id string, b protocol.LibraryMachineBinding) (protocol.Status, error) {
	c.loads++
	c.binding = b
	status := coreEntryActiveStatus(c.inspect, uint64(c.loads), false)
	p := status.CorePackage
	p.ProgrammingProfile = protocol.DreamcastProfile
	p.CoreID = protocol.DreamcastCore
	p.PersistenceMode = "volatile"
	p.ActiveInterfaces = nil
	for _, iface := range c.inspect.Descriptor.Interfaces {
		p.ActiveInterfaces = append(p.ActiveInterfaces, protocol.RuntimeInterface{ID: iface.ID, Major: 1, Minor: uint16(iface.Minor)})
	}
	c.statusResult = status
	return status, nil
}

func TestDreamcastLibrary(t *testing.T) {
	exerciseDreamcastLibrary(t, dreamcastFixture(t))
}

func TestDreamcastAcceptsAlternateCoreID(t *testing.T) {
	base, err := os.ReadFile("../corepackage/testdata/core-bundle-v2/manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer("fes.pong", "org.dreamcast-alt", "name = \"FES Pong\"", "name = \"Dreamcast\"\nsystem = \"dc\"", "de10_nano", "de25_nano", "5CSEBA6U23I7", "A5EB013BB23BE4SCS", "fes-gp-v1", protocol.DreamcastProfile, "fes.simple-game", "fes.application", "fes.gamepad", "fes.gamepad.ports").Replace(string(base))
	for _, iface := range []string{"fes.fabric.de25-scanout", "fes.memory.hps-ddr", "fes.fabric.de25-hps-window", "fes.video.session-display", "fes.capture.de25-native"} {
		minor, required := "0", "true"
		if iface == "fes.fabric.de25-scanout" {
			minor = "3"
		}
		if iface == "fes.capture.de25-native" {
			required = "false"
		}
		text += "\n[[interfaces]]\nid = \"" + iface + "\"\nmajor = 1\nminor = " + minor + "\nrequired = " + required + "\n"
	}
	archive := filepath.Join(t.TempDir(), "alt-dc.fcore")
	if err := os.WriteFile(archive, corePackageArchiveFixture(t, []byte(text)), 0o600); err != nil {
		t.Fatal(err)
	}
	desc, err := corepackage.Inspect(archive)
	if err != nil {
		t.Fatal(err)
	}
	if !protocol.DeclaresDreamcast(desc) || !directCDPackageTakesDisc(desc) {
		t.Fatalf("expected non-fes.dreamcast core ID accepted: %+v", desc)
	}
	emptyID := desc
	emptyID.Core.ID = ""
	if protocol.DeclaresDreamcast(emptyID) || directCDPackageTakesDisc(emptyID) {
		t.Fatal("expected empty core ID rejected for Dreamcast")
	}
}

func exerciseDreamcastLibrary(t *testing.T, raw []byte) {
	ctx := context.Background()
	for _, disc := range []bool{false, true} {
		s, base, entry, inspection := newCoreEntryLaunchFixture(t, raw, "Dreamcast", time.Minute)
		if !protocol.DeclaresDreamcast(inspection.Descriptor) {
			t.Fatal(inspection.Descriptor)
		}
		client := &dreamcastClient{&cdMachineClient{defaultMediaPackageClient: base, staged: map[string][]byte{}}, inspection}
		s.targetClients[s.selectedTarget] = client
		folder := t.TempDir()
		write := func(name string, b []byte) string {
			path := filepath.Join(folder, name)
			if err := os.WriteFile(path, b, 0600); err != nil {
				t.Fatal(err)
			}
			return path
		}
		gameID := entry.GameID
		if disc {
			write("game.gdi", []byte("3\n1 0 4 2048 one.bin 0\n2 450 0 2352 two.raw 0\n3 45000 4 2048 three.bin 0\n"))
			write("one.bin", make([]byte, 2048))
			write("two.raw", make([]byte, 2352))
			write("three.bin", append([]byte{0x71}, make([]byte, 2047)...))
			root := catalog.Root{ID: "dc", System: protocol.DreamcastPlatform, Path: folder}
			s.rootsByID = map[string]catalog.Root{"dc": root}
			store := s.catalog.(*catalog.Store)
			if _, err := (catalog.Scanner{Store: store, Platforms: catalog.DefaultPlatforms()}).Scan(ctx, []catalog.Root{root}); err != nil {
				t.Fatal(err)
			}
			games, err := store.Games(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range games {
				if g.RelativePath == "game.gdi" {
					gameID = g.ID
				}
			}
			if gameID == entry.GameID {
				t.Fatal("disc missing from catalog")
			}
		}
		if _, err := s.Launch(ctx, gameID, nil); err == nil || client.loads != 0 {
			t.Fatalf("started without BIOS %v", err)
		}
		s.dreamcastBIOS = write("bios", make([]byte, dreamcast.BIOSSize))
		resp, err := s.Launch(ctx, gameID, nil)
		if err != nil {
			t.Fatalf("disc=%v launch %v", disc, err)
		}
		if client.loads != 1 || client.binding.GameID != gameID || !client.binding.Valid() || !protocol.CpuHdmiCapable(resp.Status.CorePackage) {
			t.Fatalf("binding %+v, response %+v", client.binding, resp)
		}
		image := client.staged[client.binding.DreamcastImage]
		sum := sha256.Sum256(image)
		if !protocol.AdmitDreamcastSize(int64(len(image))) || client.binding.DreamcastImage != hex.EncodeToString(sum[:]) || string(image[:8]) != "FESGDI1\x00" || image[dreamcast.HeaderSize+dreamcast.BIOSSize] != 0xff {
			t.Fatal("bad staged media")
		}
		if disc && (image[8] != 3 || image[dreamcast.HeaderSize+dreamcast.BIOSSize+dreamcast.FlashSize+2048+2352] != 0x71) {
			t.Fatal("missing sector")
		}
		if !disc && image[8] != 0 {
			t.Fatal("expected empty drive")
		}
		headers := make(http.Header)
		client.binding.SetHeaders(headers)
		binding, ok := protocol.LibraryMachineHeaders(headers)
		if !ok || binding.DreamcastImage != client.binding.DreamcastImage {
			t.Fatal("missing launch binding")
		}
		headers.Set(protocol.CDImageHeader, "3:"+client.binding.DreamcastImage)
		if _, ok := protocol.LibraryMachineHeaders(headers); ok {
			t.Fatal("mixed machine binding")
		}
	}
}
