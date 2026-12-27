package fogcast

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// extensionKitClient is a kit whose software does or does not report that it
// reads a file's extension.
type extensionKitClient struct {
	*defaultMediaPackageClient
	reads bool
}

func (c *extensionKitClient) Capabilities(context.Context) (protocol.TargetCapabilities, error) {
	return protocol.TargetCapabilities{MediaExtension: c.reads}, nil
}

func misterShellPackageFixture(t *testing.T, core string) []byte {
	t.Helper()
	base := "../corepackage/testdata/core-bundle-v2/"
	manifest, err := os.ReadFile(base + "manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := os.ReadFile(base + "payloads/fes-fixture.rbf")
	if err != nil {
		t.Fatal(err)
	}
	return testCorePackageArchive(t, []byte(strings.NewReplacer(
		`id = "fes.pong"`, `id = "`+core+`"`,
		`platform = "de10_nano"`, `platform = "de25_nano"`,
		`device = "5CSEBA6U23I7"`, `device = "A5EB013BB23BE4SCS"`,
		`programming_profile = "fes-gp-v1"`, `programming_profile = "`+protocol.MisterShellProfile+`"`,
		`id = "fes.simple-game"`, `id = "fes.mister-shell"`,
		`id = "fes.gamepad"`, `id = "fes.media.blob"`,
		`id = "fes.video.fixed-720p60"`, `id = "fes.media.blob-stream"`,
	).Replace(string(manifest))), payload)
}

func misterShellStatus(inspection corepackage.Inspection) protocol.Status {
	active := coreEntryActiveStatus(inspection, 7, true)
	active.CorePackage.ProgrammingProfile = protocol.MisterShellProfile
	active.CorePackage.MediaStream = &protocol.MediaStreamCapability{Interface: protocol.MediaStreamInterface(), MinBytes: 1, MaxBytes: 32 << 20, ChunkBytes: 512}
	active.CorePackage.ActiveInterfaces = []protocol.RuntimeInterface{
		{ID: "fes.media.blob", Major: 1}, {ID: "fes.media.blob-stream", Major: 1}}
	return active
}

func TestOnlyAKitThatReadsExtensionsGetsAFileOfAnotherType(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reads   bool
		refused bool
	}{
		{name: "Song.nsf", reads: true},
		{name: "Song.nsf", refused: true},
		{name: "Game.nes"},
	} {
		ctx := context.Background()
		s, media, entry, inspection := newCoreEntryLaunchFixture(t, misterShellPackageFixture(t, "mister.nes"), "NES")
		s.targetClients["dev"] = &extensionKitClient{defaultMediaPackageClient: media, reads: tc.reads}
		file := []byte("a file")
		asset, _, err := s.ImportCoreMedia(ctx, int64(len(file)), bytes.NewReader(file))
		if err != nil {
			t.Fatal(err)
		}
		if entry, err = s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, 0, "", "blob", asset.MediaID); err != nil {
			t.Fatal(err)
		}
		if _, err = s.SetCoreEntryMediaName(ctx, entry.GameID, entry.PackageID, 0, asset.MediaID, tc.name); err != nil {
			t.Fatal(err)
		}
		active := misterShellStatus(inspection)
		media.mediaStatus = active
		loads := 0
		media.coreLoad = func(context.Context, int64, io.Reader) (protocol.Status, error) {
			loads++
			media.statusResult = active
			return active, nil
		}
		_, err = s.Launch(ctx, entry.GameID, nil)
		if tc.refused {
			var apiErr *protocol.APIError
			if !errors.As(err, &apiErr) || apiErr.Code != protocol.CodeUnsupportedOperation || !strings.Contains(apiErr.Message, "update the FES software") || loads != 0 {
				t.Fatalf("%s on an older kit: %v, %d core loads", tc.name, err, loads)
			}
			continue
		}
		if err != nil || loads != 1 || media.mediaCalls != 1 || media.mediaBinding.Extension != protocol.MediaExtension(tc.name) {
			t.Fatalf("%s: %v, %d core loads, media %+v", tc.name, err, loads, media.mediaBinding)
		}
	}
}

// FileIO replies only identify the package generation. The host can
// associate a title with it because it launched the library entry.
func TestMisterShellTitleFollowsPackageGeneration(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name                    string
		stream, replace, detach bool
	}{
		{name: "package"},
		{name: "cartridge", stream: true},
		{name: "replacement", stream: true, replace: true},
		{name: "detached", stream: true, detach: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, kit, entry, inspection := newCoreEntryLaunchFixture(t, misterShellPackageFixture(t, "mister.gba"), "GBA")
			if tc.stream {
				image := []byte("linked GBA test")
				asset, _, err := s.ImportCoreMedia(ctx, int64(len(image)), bytes.NewReader(image))
				if err != nil {
					t.Fatal(err)
				}
				entry, err = s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, 0, "", "blob", asset.MediaID)
				if err != nil {
					t.Fatal(err)
				}
			}
			active := misterShellStatus(inspection)
			kit.mediaStatus = active
			kit.coreLoad = func(context.Context, int64, io.Reader) (protocol.Status, error) {
				kit.statusResult = active
				return active, nil
			}
			launch, err := s.Launch(ctx, entry.GameID, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.stream && (kit.mediaCalls != 1 || !kit.mediaBinding.Stream || kit.mediaBinding.GameID != entry.GameID) {
				t.Fatalf("cartridge binding %+v", kit.mediaBinding)
			}
			check := func(stage string, st protocol.Status) {
				t.Helper()
				if st.GameID == nil || *st.GameID != entry.GameID || st.System == nil || *st.System != catalog.CorePlatform ||
					st.CorePackage == nil || st.CorePackage.Generation != 7 || st.CorePackage.PackageID != entry.PackageID {
					t.Errorf("%s lost library play %+v", stage, st)
				}
			}
			check("launch", launch.Status)
			poll, err := s.Status(ctx)
			if err != nil {
				t.Fatal(err)
			}
			check("poll", poll)
			if exec, err := s.SessionExecution(ctx, entry.GameID); err != nil || exec != ExecutionFPGADevelopment {
				t.Fatalf("shell execution changed to %q, error %v", exec, err)
			}
			expected := SessionStopBinding{Target: "dev", GameID: entry.GameID, PackageID: entry.PackageID, Generation: 7}
			if tc.replace || tc.detach {
				replacement := misterShellStatus(inspection)
				if tc.detach {
					replacement.CorePackage = nil
				} else {
					replacement.CorePackage.Generation++
				}
				kit.statusResult = replacement
				poll, err = s.Status(ctx)
				if err != nil || poll.GameID != nil || poll.System != nil {
					t.Fatalf("replacement inherited title %+v %v", poll, err)
				}
				// Observe twice so adopting the new status cannot make the
				// previous play look like a match on the next poll.
				poll, err = s.Status(ctx)
				if err != nil || (poll.CorePackage == nil) != tc.detach || (poll.CorePackage != nil && poll.CorePackage.CoreID != "") || poll.GameID != nil || poll.System != nil {
					t.Fatalf("replacement inherited core identity %+v %v", poll, err)
				}
				if _, err = s.StopExpected(ctx, expected); !errors.Is(err, ErrSessionChanged) || kit.stopCalls != 0 {
					t.Fatalf("stale Stop called kit %d times, error %v", kit.stopCalls, err)
				}
				return
			}
			kit.stopResult = protocol.Status{State: protocol.StateIdle}
			if stopped, err := s.StopExpected(ctx, expected); err != nil || stopped.State != protocol.StateIdle || kit.stopCalls != 1 {
				t.Fatalf("bound Stop called kit %d times, state %q, error %v", kit.stopCalls, stopped.State, err)
			}
		})
	}
}
