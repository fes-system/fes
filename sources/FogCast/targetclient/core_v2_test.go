package targetclient

import (
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestValidCorePackageStatusAcceptsCoreV2GamepadAndUnits(t *testing.T) {
	status := protocol.Status{
		State:       protocol.StateActive,
		Development: true,
		CorePackage: &protocol.CorePackageStatus{
			PackageID:          strings.Repeat("a", 64),
			Generation:         1,
			ProgrammingProfile: "de25-core-v2",
			ABI:                protocol.RuntimeContract{ID: protocol.CoreV2ABIID, Major: 2, Minor: 0},
			BuildID:            "0123456789abcdef0123456789abcdef",
			Gamepad:            true,
			ActiveInterfaces: []protocol.RuntimeInterface{
				{ID: protocol.CoreInputGamepadInterface().ID, Major: 1, Minor: 0},
				{ID: protocol.StorageRemovableInterface().ID, Major: 1, Minor: 0},
				{ID: protocol.StorageRomLoadInterface().ID, Major: 1, Minor: 0},
				{ID: protocol.CoreVideoScanoutInterface().ID, Major: 1, Minor: 0},
			},
			MediaUnits: []protocol.MediaUnitStatus{
				{Unit: 0, Interface: protocol.StorageRomLoadInterface(), MinBytes: 1024, MaxBytes: 1 << 20, ChunkBytes: protocol.CoreMediaChunkBytes, State: protocol.MediaUnitReady},
				{Unit: 1, Interface: protocol.StorageRemovableInterface(), MinBytes: 1024, MaxBytes: 1 << 20, ChunkBytes: protocol.CoreMediaChunkBytes, State: protocol.MediaUnitEmpty},
			},
		},
	}
	if !validCorePackageStatus(status) {
		t.Fatal("expected validCorePackageStatus to accept fes.core 2.0 with cartridge + removable units")
	}
}
