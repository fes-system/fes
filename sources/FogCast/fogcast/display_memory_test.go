package fogcast

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/meshcontent"
	"github.com/fes-system/fes/sources/software/internal/meshplace"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestDisplayMemoryEmptyDefaults(t *testing.T) {
	service := newTestService(&fakeServiceCatalog{}, &fakeServicePreparer{}, &fakeServiceClient{})
	opts := service.PlaceOptions()
	if opts != (meshplace.Options{}) {
		t.Fatalf("options %+v", opts)
	}
	service.SetDisplayPreference("   ")
	if service.PlaceOptions().DisplayPreference != "" {
		t.Fatalf("blank preference stored %+v", service.PlaceOptions())
	}
}

func TestDisplayPreferenceRoundTrip(t *testing.T) {
	service := newTestService(&fakeServiceCatalog{}, &fakeServicePreparer{}, &fakeServiceClient{})
	service.SetDisplayPreference("  kit-den ")
	opts := service.PlaceOptions()
	if opts.DisplayPreference != "kit-den" || opts.LastDisplaySink != "" || opts.OverrideNodeID != "" || opts.MissingRequiredSlot {
		t.Fatalf("options %+v", opts)
	}
	service.SetDisplayPreference("")
	if service.PlaceOptions().DisplayPreference != "" {
		t.Fatalf("cleared options %+v", service.PlaceOptions())
	}
}

func TestNonPlayPathsLeaveLastSinkUnset(t *testing.T) {
	observed := "DEVCORE"
	client := &fakeServiceClient{
		developmentLoad: func(context.Context, int64, io.Reader) (protocol.Status, error) {
			return protocol.Status{State: protocol.StateActive, Development: true, ObservedCore: &observed}, nil
		},
		statusResult: protocol.Status{State: protocol.StateActive, Development: true, ObservedCore: &observed},
	}
	service := newTestService(&fakeServiceCatalog{}, &fakeServicePreparer{}, client)
	service.targets[0].TargetID = "kit-living"
	service.SetDisplayPreference("kit-den")

	if _, err := service.Status(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := service.LoadDevelopmentRBF(context.Background(), 3, strings.NewReader("rbf")); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Status(context.Background()); err != nil {
		t.Fatal(err)
	}
	opts := service.PlaceOptions()
	if opts.LastDisplaySink != "" || opts.DisplayPreference != "kit-den" {
		t.Fatalf("non-play options %+v", opts)
	}
}

func TestStatusAdoptDoesNotRecordLastSink(t *testing.T) {
	packageID := strings.Repeat("f", 64)
	observed := "fes.zx81"
	client := &fakeServiceClient{statusResult: protocol.Status{
		State: protocol.StateActive, Development: true, ObservedCore: &observed,
		CorePackage: &protocol.CorePackageStatus{
			PackageID: packageID, Generation: 2,
			ABI: protocol.RuntimeContract{ID: "fes.simple-computer", Major: 1}, BuildID: strings.Repeat("1", 32),
		},
	}}
	service := newTestService(&fakeServiceCatalog{}, &fakeServicePreparer{}, client)
	service.targets[0].TargetID = "kit-living"

	if _, err := service.Status(context.Background()); err != nil {
		t.Fatal(err)
	}
	if service.plays[service.selectedTarget].execution != ExecutionFPGANative {
		t.Fatalf("kit play = %+v", service.plays[service.selectedTarget])
	}
	if got := service.PlaceOptions().LastDisplaySink; got != "" {
		t.Fatalf("status recorded last sink %q", got)
	}
}

func TestFPGAPlayStartRecordsBoundDisplaySink(t *testing.T) {
	ctx := context.Background()
	raw := libraryPackageFixture(t, "0.1.0")
	service, client, entry, inspection := newCoreEntryLaunchFixture(t, raw, "Standalone Pong")
	client.coreLoad = pongCoreLoad(inspection)
	service.targets = []TargetConfig{
		{Name: "den", TargetID: "kit-den", Enabled: true},
		{Name: "living", TargetID: "kit-living", Enabled: true},
	}
	service.selectedTarget = "den"
	service.targetClients = map[string]serviceClient{"den": client, "living": client}
	service.SetDisplayPreference("kit-den")

	if _, err := service.LaunchOn(ctx, entry.GameID, "living", nil); err != nil {
		t.Fatal(err)
	}
	opts := service.PlaceOptions()
	if opts.DisplayPreference != "kit-den" || opts.LastDisplaySink != "kit-living" || opts.OverrideNodeID != "" || opts.MissingRequiredSlot {
		t.Fatalf("options %+v", opts)
	}

	client.statusResult = protocol.Status{State: protocol.StateIdle}
	if _, err := service.Status(ctx); err != nil {
		t.Fatal(err)
	}
	if got := service.PlaceOptions(); got.LastDisplaySink != "kit-living" || got.DisplayPreference != "kit-den" {
		t.Fatalf("status changed options %+v", got)
	}
}

func TestLastSinkWaitsForTheLaunchMedia(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mediaErr error
		want     string
	}{
		{name: "media delivered", want: "kit-living"},
		{name: "media rejected", mediaErr: errors.New("diagnostic media rejected")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, client, entry, inspection := newCoreEntryLaunchFixture(t, colecoLibraryPackageFixture(t), "Coleco Graphics I")
			s.targets[0].TargetID = "kit-living"
			active := coreEntryActiveStatus(inspection, 8, true)
			client.mediaStatus = active
			client.mediaErr = tc.mediaErr
			client.stopResult = protocol.Status{State: protocol.StateIdle}
			client.coreLoad = func(context.Context, int64, io.Reader) (protocol.Status, error) {
				client.statusResult = active
				return active, nil
			}
			_, err := s.Launch(ctx, entry.GameID, nil)
			if (err != nil) != (tc.mediaErr != nil) {
				t.Fatalf("launch error %v", err)
			}
			if client.mediaCalls != 1 {
				t.Fatalf("media calls %d", client.mediaCalls)
			}
			if got := s.PlaceOptions().LastDisplaySink; got != tc.want {
				t.Fatalf("last sink %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFPGAPlayWithoutNodeIDLeavesLastSinkEmpty(t *testing.T) {
	ctx := context.Background()
	raw := libraryPackageFixture(t, "0.1.0")
	service, client, entry, inspection := newCoreEntryLaunchFixture(t, raw, "Standalone Pong")
	client.coreLoad = pongCoreLoad(inspection)
	service.SetDisplayPreference("kit-den")
	if _, err := service.Launch(ctx, entry.GameID, nil); err != nil {
		t.Fatal(err)
	}
	if service.plays[service.selectedTarget].execution != ExecutionFPGANative {
		t.Fatalf("kit play = %+v", service.plays[service.selectedTarget])
	}
	opts := service.PlaceOptions()
	if opts.LastDisplaySink != "" || opts.DisplayPreference != "kit-den" {
		t.Fatalf("options %+v", opts)
	}
}

func TestBoundPlaySinkFeedsPlace(t *testing.T) {
	service := newTestService(&fakeServiceCatalog{}, &fakeServicePreparer{}, &fakeServiceClient{})
	service.targets = []TargetConfig{
		{Name: "den", TargetID: "kit-den", Enabled: true},
		{Name: "living", TargetID: "kit-living", Enabled: true},
	}
	service.selectedTarget = "den"
	service.SetDisplayPreference("kit-den")
	service.targetMu.Lock()
	service.executionMu.Lock()
	service.activeTarget = "living"
	service.plays["living"] = targetPlay{execution: ExecutionFPGANative}
	service.notePlayDisplaySinkLocked()
	service.executionMu.Unlock()
	service.targetMu.Unlock()

	opts := service.PlaceOptions()
	got := meshplace.Place(displayMemoryFPGAEntry(), []meshplace.Candidate{
		displayMemoryFPGACandidate("kit-living"),
		displayMemoryFPGACandidate("kit-den"),
	}, opts)
	if got.Outcome != meshplace.OutcomeSelected || got.Choice.Execute != "kit-den" {
		t.Fatalf("place %+v opts %+v", got, opts)
	}
	if opts.LastDisplaySink != "kit-living" {
		t.Fatalf("last sink %q", opts.LastDisplaySink)
	}
}

func pongCoreLoad(inspection corepackage.Inspection) func(context.Context, int64, io.Reader) (protocol.Status, error) {
	return func(context.Context, int64, io.Reader) (protocol.Status, error) {
		core := "fes.pong"
		return protocol.Status{State: protocol.StateActive, Development: true, ObservedCore: &core, CorePackage: &protocol.CorePackageStatus{
			PackageID: inspection.PackageID, Generation: 4,
			ABI: protocol.RuntimeContract{ID: inspection.Descriptor.ABI.ID, Major: 1}, BuildID: inspection.Descriptor.Build.ID, Gamepad: true,
		}}, nil
	}
}

func displayMemoryFPGAEntry() meshcontent.Entry {
	return meshcontent.Entry{
		TitleID:    "coleco-frogger",
		System:     "coleco",
		Launchable: true,
		Execute:    []meshcontent.Execute{{Kind: meshcontent.ExecuteFPGANative}},
		Slots: []meshcontent.Slot{
			meshcontent.PackageSlot(meshcontent.PackageABI{
				PackageID: strings.Repeat("ab", 32),
				ABI:       "fes.application",
				Major:     1,
			}),
			meshcontent.PrimaryMediaSlot(meshcontent.SumSHA256([]byte("cart"))),
		},
	}
}

func displayMemoryFPGACandidate(id string) meshplace.Candidate {
	return meshplace.Candidate{
		NodeID:      id,
		MeshMajorOK: true,
		Execute:     []string{meshcontent.ExecuteFPGANative},
		DisplaySink: true,
		InputSource: true,
		ABIs:        []meshcontent.EligibleABI{{ID: "fes.application", Major: 1}},
	}
}
