package misterruntime

import (
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestCorePackageStatusCarriesProgrammingProfile(t *testing.T) {
	const profile = "mister-megadrive-v1"
	status := corePackageStatus(CoreActivation{Descriptor: corepackage.Descriptor{
		Target: corepackage.Target{ProgrammingProfile: profile},
	}})
	if status.ProgrammingProfile != profile {
		t.Fatalf("programming profile = %q, want %q", status.ProgrammingProfile, profile)
	}
}

func TestApplicationDecoderConsumesRuntimeSerializerFixtures(t *testing.T) {
	lines := fixtureLines(t, "protocol-v2-application-responses.jsonl")
	if len(lines) != 6 {
		t.Fatalf("application fixture rows=%d", len(lines))
	}
	for mode, line := range lines {
		response, err := decodeProtocol2Response([]byte(line))
		if err != nil {
			t.Fatalf("mode %d: %v", mode, err)
		}
		p := response.ActivePackage
		activation := activationFromProtocol2(p.PackageID, p.Descriptor, response)
		status := corePackageStatus(activation)
		if status.CoreID != p.Descriptor.Core.ID {
			t.Fatalf("mode %d package identity projection = %q, want descriptor core %q",
				mode, status.CoreID, p.Descriptor.Core.ID)
		}
		ports, keypad := protocol.ControllerPorts(status)
		if ports != (mode >= 4) || keypad != (mode >= 4) {
			t.Fatalf("mode %d ports projection %+v", mode, status)
		}
		media := mode == 1 || mode == 2 || mode == 5
		if activation.Gamepad != (mode > 0) || protocol.DevelopmentMediaCapable(status) != media || protocol.MediaStreamCapable(status) != (mode == 2 || mode == 5) {
			t.Fatalf("mode %d capability projection: %+v", mode, status)
		}
		audio := false
		for _, contract := range status.ActiveInterfaces {
			if contract.ID == "fes.audio.pcm-s16-stereo-48k" {
				audio = true
			}
			if contract.ID == "fes.keyboard" {
				t.Fatal("application controller misrepresented as keyboard")
			}
		}
		if audio != (mode == 3) {
			t.Fatalf("mode %d audio interface propagation: %+v", mode, status)
		}
		binding := protocol.DevelopmentMediaBinding{PackageID: p.PackageID, Generation: activation.Generation, Stream: mode == 2 || mode == 5}
		if mediaResponseMatches(response, binding) != media {
			t.Fatalf("mode %d media binding mismatch", mode)
		}
		binding.Generation++
		if mediaResponseMatches(response, binding) {
			t.Fatal("stale application media binding accepted")
		}
	}
}

func TestGameBoyActivationRequiresPinnedRBFAndStandardStream(t *testing.T) {
	response, err := decodeProtocol2Response([]byte(fixtureLines(t, "protocol-v2-application-responses.jsonl")[2]))
	if err != nil {
		t.Fatal(err)
	}
	core := "GAMEBOY"
	response.Core = &core
	response.Capabilities.ProgrammingProfiles = append(response.Capabilities.ProgrammingProfiles, "mister-gameboy-v1")
	p := response.ActivePackage
	p.Descriptor.Core.ID = "mister.gameboy"
	p.Descriptor.Target.ProgrammingProfile = "mister-gameboy-v1"
	p.Descriptor.Payload.Size = 3782524
	p.Descriptor.Payload.SHA256 = "b282728c2bb6f21c49fb39e3cc1c78966a8c1b06fc5ca0ec343eb10e7a4f5bbe"
	p.Observed.ABI, p.Observed.BuildID = nil, nil

	if !validProtocol2Response(response) {
		t.Fatal("pinned Game Boy activation rejected")
	}
	response.Capabilities.MediaStream.MinBytes = 32768
	if validProtocol2Response(response) {
		t.Fatal("cartridge size accepted as the transport minimum")
	}
	response.Capabilities.MediaStream.MinBytes = 1
	p.Descriptor.Payload.SHA256 = "a" + p.Descriptor.Payload.SHA256[1:]
	if validProtocol2Response(response) {
		t.Fatal("unpinned Game Boy payload accepted")
	}
}

func TestSNESActivationRequiresPinnedRBF(t *testing.T) {
	response, err := decodeProtocol2Response([]byte(fixtureLines(t, "protocol-v2-application-responses.jsonl")[2]))
	if err != nil {
		t.Fatal(err)
	}
	core := "SNES"
	response.Core = &core
	response.Capabilities.ProgrammingProfiles = append(response.Capabilities.ProgrammingProfiles, "mister-snes-v1")
	p := response.ActivePackage
	p.Descriptor.Core.ID = "mister.snes"
	p.Descriptor.Target.ProgrammingProfile = "mister-snes-v1"
	p.Descriptor.Payload.Size = 4446024
	p.Descriptor.Payload.SHA256 = "0c13347c0939f597ead5f1f835532d4508b10613e82e7316e902eabe712a9c83"
	p.Observed.ABI, p.Observed.BuildID = nil, nil
	if !validProtocol2Response(response) {
		t.Fatal("pinned SNES activation rejected")
	}
	p.Descriptor.Payload.SHA256 = "f" + p.Descriptor.Payload.SHA256[1:]
	if validProtocol2Response(response) {
		t.Fatal("unpinned SNES payload accepted")
	}
}

func TestNESActivationRequiresPinnedRBF(t *testing.T) {
	response, err := decodeProtocol2Response([]byte(fixtureLines(t, "protocol-v2-application-responses.jsonl")[2]))
	if err != nil {
		t.Fatal(err)
	}
	core := "NES"
	response.Core = &core
	response.Capabilities.ProgrammingProfiles = append(response.Capabilities.ProgrammingProfiles, "mister-nes-v1")
	p := response.ActivePackage
	p.Descriptor.Core.ID = "mister.nes"
	p.Descriptor.Target.ProgrammingProfile = "mister-nes-v1"
	p.Descriptor.Payload.Size = 3282472
	p.Descriptor.Payload.SHA256 = "a4c023defa4f7856585e5dba429a3b61aee3e01eb3de2c731bb0036c12f11701"
	p.Observed.ABI, p.Observed.BuildID = nil, nil
	response.Capabilities.MediaStream.MaxBytes = 16 + 40*1024
	if !validProtocol2Response(response) {
		t.Fatal("pinned NES activation rejected")
	}
	response.Capabilities.MediaStream.MinBytes = 16 + 24*1024
	if validProtocol2Response(response) {
		t.Fatal("NES cartridge size accepted as the transport minimum")
	}
	response.Capabilities.MediaStream.MinBytes = 1
	p.Descriptor.Payload.SHA256 = "f" + p.Descriptor.Payload.SHA256[1:]
	if validProtocol2Response(response) {
		t.Fatal("unpinned NES payload accepted")
	}
}

func TestPCERuntimeRequiresPinnedRBF(t *testing.T) {
	response, err := decodeProtocol2Response([]byte(fixtureLines(t, "protocol-v2-application-responses.jsonl")[2]))
	if err != nil {
		t.Fatal(err)
	}
	core := "TGFX16"
	response.Core = &core
	response.Capabilities.ProgrammingProfiles = append(response.Capabilities.ProgrammingProfiles, "mister-pce-v1")
	p := response.ActivePackage
	p.Descriptor.Core.ID = "mister.pce"
	p.Descriptor.Target.ProgrammingProfile = "mister-pce-v1"
	p.Descriptor.Payload.Size = 4226552
	p.Descriptor.Payload.SHA256 = "06e07d5a73737d2b7a37c8b9a9fb95f6fe25acfde2a2a0e03b9936df66067988"
	p.Observed.ABI, p.Observed.BuildID = nil, nil
	response.Capabilities.MediaStream.MaxBytes = 1 << 20
	if !validProtocol2Response(response) {
		t.Fatal("pinned PC Engine activation rejected")
	}
	p.Descriptor.Payload.Size++
	if validProtocol2Response(response) {
		t.Fatal("PC Engine activation accepted a different payload size")
	}
	p.Descriptor.Payload.Size--
	p.Descriptor.Payload.SHA256 = "f" + p.Descriptor.Payload.SHA256[1:]
	if validProtocol2Response(response) {
		t.Fatal("unpinned PC Engine payload accepted")
	}
}
