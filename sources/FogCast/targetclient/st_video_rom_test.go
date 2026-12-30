package targetclient_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func partsStatus() protocol.Status {
	id := strings.Repeat("a", 64)
	c := expansion.PartsComposition{PackageID: id, Layout: expansion.AtariStVideoLayout, Parts: []expansion.PartSelection{{Role: "video", PartID: strings.Repeat("c", 64)}}, ShellSHA256: strings.Repeat("d", 64), PayloadSHA256: strings.Repeat("e", 64), PayloadSize: 40408}
	c.ID, _ = expansion.PartsCompositionID(c.PackageID, c.Layout, c.Parts, c.PayloadSHA256)
	return protocol.Status{State: protocol.StateActive, Development: true, CorePackage: &protocol.CorePackageStatus{PackageID: id, Generation: 7, ABI: protocol.RuntimeContract{ID: "fes.computer", Major: 1}, BuildID: strings.Repeat("b", 32), PersistenceMode: "volatile", ActiveInterfaces: []protocol.RuntimeInterface{{ID: "fes.video.fixed-720p60", Major: 1}}, PartsComposition: &c}}
}

func TestSTROMPartsClientUsesOrdinaryLibraryLoadAndRejectsMixedReceipts(t *testing.T) {
	for _, name := range []string{"paired", "persistent disk", "persistent disk without parts", "bad disk revision", "read-only disk", "missing ROM", "wrong ABI", "foreign layout", "wrong identity", "persistent without disk", "persistent without disk or parts"} {
		t.Run(name, func(t *testing.T) {
			status := partsStatus()
			value := status.CorePackage
			c := value.PartsComposition
			value.ROMLink = &corepackage.ROMLinkIdentity{ROMID: "atari-st-firmware", Role: "firmware", MapSHA256: strings.Repeat("a", 64), SourceSHA256: strings.Repeat("b", 64), SourceSize: 192 << 10, ProgrammedSHA256: strings.Repeat("f", 64), ProgrammedSize: 50000}
			if name == "persistent disk" || name == "persistent disk without parts" || name == "bad disk revision" || name == "read-only disk" {
				value.PersistenceMode = "persistent"
				value.ActiveInterfaces = []protocol.RuntimeInterface{{ID: protocol.AtariStFloppyInterface().ID, Major: 1}, {ID: protocol.AtariStFloppyWriteInterface().ID, Major: 1}, {ID: "fes.video.fixed-720p60", Major: 1}}
				value.MediaUnits = []protocol.MediaUnitStatus{{Interface: protocol.AtariStFloppyInterface(), MinBytes: uint32(protocol.AtariStFloppyBytes), MaxBytes: uint32(protocol.AtariStFloppyBytes), ChunkBytes: 512, State: protocol.MediaUnitReady, Persistence: &protocol.MediaDataStatus{Mode: "persistent", GameID: "st-desktop", BaseMediaID: strings.Repeat("9", 64), Revision: "absent"}}}
				if name == "bad disk revision" {
					value.MediaUnits[0].Persistence.Revision = "invalid"
				}
				if name == "read-only disk" {
					value.ActiveInterfaces = append(value.ActiveInterfaces[:1:1], value.ActiveInterfaces[2])
				}
			}
			switch name {
			case "missing ROM":
				value.ROMLink = nil
			case "wrong ABI":
				value.ABI.ID = "fes.application"
			case "foreign layout":
				c.Layout = "fes.other-video.parts/1"
			case "wrong identity":
				c.PayloadSHA256 = strings.Repeat("9", 64)
			case "persistent without disk":
				value.PersistenceMode = "persistent"
			case "persistent without disk or parts":
				value.PersistenceMode = "persistent"
				value.PartsComposition = nil
			case "persistent disk without parts":
				value.PartsComposition = nil
			}
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				want := "/v1/library/core/load"
				if r.URL.Path != want || r.Header.Get("X-FogCast-Package-ID") != value.PackageID {
					t.Error("wrong ordinary library request", r.URL)
				}
				_ = json.NewEncoder(w).Encode(status)
			}))
			defer server.Close()
			base, _ := url.Parse(server.URL)
			client := targetclient.NewClient(base, "secret", server.Client())
			_, err := client.LoadLibraryCore(context.Background(), 5, strings.NewReader("input"), value.PackageID)
			if (err == nil) != (name == "paired" || name == "persistent disk" || name == "persistent disk without parts") || calls != 1 {
				t.Fatalf("error=%v calls=%d", err, calls)
			}
		})
	}
}
