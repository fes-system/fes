package catalogmanager

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/appliance"
	"github.com/fes-system/fes/sources/software/appliance/software"
	"github.com/fes-system/fes/sources/software/appliance/softwarecontrol"
	"github.com/fes-system/fes/sources/software/corecatalog"
)

const osImageTestRev = "0123456789abcdef0123456789abcdef01234567"

var osImageTestKernel = strings.Repeat("b", 64)

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// testOSImage builds a DE10 Linux image payload, its descriptor and the
// catalog entry that points at the descriptor.
func testOSImage(t *testing.T, version, published string) (corecatalog.OSImageV2, []byte, []byte, corecatalog.OSImageDescriptor) {
	t.Helper()
	payload := bytes.Repeat([]byte(version), 4096/len(version)+1)[:4096]
	image := hashOf(payload)
	manifest, err := json.Marshal(map[string]any{
		"format": 1, "board": "de10-nano", "boot_abi": "fes-bootstrap-v1", "version": version,
		"kernel_sha256": osImageTestKernel, "image_sha256": image, "image_size": len(payload),
		"fes_revision": osImageTestRev, "fogcast_revision": osImageTestRev, "runtime_revision": osImageTestRev,
	})
	if err != nil {
		t.Fatal(err)
	}
	d := corecatalog.OSImageDescriptor{
		Format: corecatalog.OSImageDescriptorFormat, FormatVersion: "1.0",
		Platform: "de10-nano.linux", Board: "de10-nano", OS: corecatalog.OSLinux,
		Version: version, FESRevision: osImageTestRev,
		Payload:  corecatalog.OSImagePayload{Kind: corecatalog.PayloadApplianceRootfs, URL: "blobs/" + image + ".img", SHA256: image, Size: int64(len(payload))},
		Requires: corecatalog.OSImageRequires{BootstrapABI: "fes-bootstrap-v1", KernelSHA256: osImageTestKernel},
		Linux: &corecatalog.LinuxImage{
			ReleaseManifest: manifest,
			SoftwareBase:    corecatalog.SoftwareBase{Board: "de10-nano", Architecture: "armv7", BaseContract: "fes-base-v1", Interfaces: map[string]string{"kit-host": "1"}, Requires: map[string]string{"runtime": "2"}},
		},
	}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	entry := corecatalog.OSImageV2{
		ID: "de10-nano.linux-" + version, Version: version, Platform: "de10-nano.linux", PublishedAt: published,
		URL: "blobs/" + hashOf(raw) + ".json", SHA256: hashOf(raw), Size: int64(len(raw)),
	}
	return entry, raw, payload, d
}

func osImageCandidateFor(entry corecatalog.OSImageV2, d corecatalog.OSImageDescriptor) osImageCandidate {
	return osImageCandidate{sourceID: "official", entry: entry, descriptor: d}
}

func TestPlanOSImage(t *testing.T) {
	olderEntry, _, _, older := testOSImage(t, "2026.12.01-1", "2026-12-01T00:00:00Z")
	newerEntry, _, _, newer := testOSImage(t, "2026.12.08-1", "2026-12-08T00:00:00Z")
	candidates := []osImageCandidate{osImageCandidateFor(newerEntry, newer), osImageCandidateFor(olderEntry, older)}
	factory := strings.Repeat("f", 64)
	stored := func(running string, version string, reasons ...string) appliance.ImageState {
		return appliance.ImageState{
			Status: appliance.BootStatus{Board: "de10-nano", ImageSHA256: running},
			Images: []appliance.StoredImage{{ImageSHA256: running, Version: version, ProtectionReasons: reasons}},
		}
	}
	cardCommitted := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name      string
		state     appliance.ImageState
		committed time.Time
		tried     map[string]bool
		want      OSImageState
		automatic bool
	}{
		{name: "factory image follows the channel", state: stored(factory, "factory", "factory"), committed: cardCommitted, want: OSImageAvailable, automatic: true},
		{name: "factory image newer than the channel stays", state: stored(factory, "factory", "factory"), committed: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC), want: OSImageCurrent},
		{name: "factory image of unknown age waits for a person", state: stored(factory, "factory", "factory"), want: OSImageAvailable},
		{name: "older channel image follows the channel", state: stored(older.Payload.SHA256, older.Version), want: OSImageAvailable, automatic: true},
		{name: "operator image is offered, not automatic", state: stored(strings.Repeat("e", 64), "operator"), want: OSImageAvailable},
		{name: "newest image is current", state: stored(newer.Payload.SHA256, newer.Version), want: OSImageCurrent},
		{name: "fallen back from the newest", state: stored(older.Payload.SHA256, older.Version), tried: map[string]bool{newer.Payload.SHA256: true}, want: OSImageFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			offer := PlanOSImage(tc.state, "de10-nano.linux", candidates, tc.tried, nil, tc.committed)
			if offer.State != tc.want || offer.Automatic != tc.automatic {
				t.Fatalf("offer = %s automatic=%v (%s), want %s automatic=%v", offer.State, offer.Automatic, offer.Reason, tc.want, tc.automatic)
			}
		})
	}

	staged := stored(factory, "factory", "factory")
	staged.Images = append(staged.Images, appliance.StoredImage{ImageSHA256: newer.Payload.SHA256, Version: newer.Version})
	if offer := PlanOSImage(staged, "de10-nano.linux", candidates, nil, nil, cardCommitted); offer.State != OSImageStaged || !offer.Automatic {
		t.Fatalf("staged offer = %+v", offer)
	}
	trial := stored(newer.Payload.SHA256, newer.Version)
	trial.Status.Trial = true
	if offer := PlanOSImage(trial, "de10-nano.linux", candidates, nil, nil, cardCommitted); offer.State != OSImageTrial {
		t.Fatalf("trial offer = %+v", offer)
	}
	if offer := PlanOSImage(stored(factory, "factory", "factory"), "de10-nano.linux", nil, nil, nil, cardCommitted); offer.State != OSImageNone {
		t.Fatalf("empty channel offer = %+v", offer)
	}
	// Kit software for the same base that lacks an interface the image needs
	// is updated first.
	selected, _ := testSoftwareBundle(t, "de10-nano", "kit-old")
	selected.Manifest.Interfaces = map[string]string{"runtime": "1"}
	if offer := PlanOSImage(stored(factory, "factory", "factory"), "de10-nano.linux", candidates, nil, &selected, cardCommitted); offer.State != OSImageSoftwareFirst {
		t.Fatalf("software-first offer = %+v", offer)
	}
}

type fakeOSImageKit struct {
	mu          sync.Mutex
	state       appliance.ImageState
	staged      []byte
	manifest    []byte
	activated   string
	activateErr error
	confirmed   bool
}

func (k *fakeOSImageKit) KitImageState(context.Context) (appliance.ImageState, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.state, nil
}

func (k *fakeOSImageKit) StageKitImage(_ context.Context, manifest []byte, size int64, r io.Reader) (appliance.ImageState, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return appliance.ImageState{}, err
	}
	if int64(len(data)) != size {
		return appliance.ImageState{}, errors.New("short image")
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.staged, k.manifest = data, manifest
	k.state.Images = append(k.state.Images, appliance.StoredImage{ImageSHA256: hashOf(data)})
	return k.state, nil
}

func (k *fakeOSImageKit) ActivateKitImage(_ context.Context, image string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.activateErr != nil {
		return k.activateErr
	}
	k.activated = image
	k.state.Status.Pending = image
	return nil
}

func (k *fakeOSImageKit) ConfirmKitImage(context.Context) (appliance.BootStatus, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.confirmed = true
	k.state.Status.Trial = false
	return k.state.Status, nil
}

func TestOSImageFollowsTheSignedChannel(t *testing.T) {
	entry, descriptor, payload, d := testOSImage(t, "2026.12.08-1", "2026-12-08T00:00:00Z")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	idx := corecatalog.IndexV2{SchemaVersion: 2, PublisherID: "org.fes.official", Channel: "nightly", PublishedAt: "2026-12-08T00:00:00Z",
		Cores: []corecatalog.CoreV2{}, Rooms: []corecatalog.RoomV2{}, Themes: []corecatalog.ThemeV2{}, KitSoftware: []corecatalog.SoftwareV2{}, OSImages: []corecatalog.OSImageV2{entry}}
	raw, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := corecatalog.SignIndexV2(raw, priv)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			_, _ = w.Write(raw)
		case "/index.json.sig":
			_, _ = w.Write([]byte(sig))
		case "/" + entry.URL:
			_, _ = w.Write(descriptor)
		case "/" + d.Payload.URL:
			_, _ = w.Write(payload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	factory := strings.Repeat("f", 64)
	kit := &fakeOSImageKit{state: appliance.ImageState{
		Status: appliance.BootStatus{Board: "de10-nano", ImageSHA256: factory},
		Images: []appliance.StoredImage{{ImageSHA256: factory, Version: "factory", ProtectionReasons: []string{"factory"}}},
	}}
	kitDir := t.TempDir()
	card, _ := testSoftwareBundle(t, "de10-nano", "factory-0123456789ab", "fes-base-card")
	// Factory software of a newer image the kit booted before stays in its
	// store and says nothing about the image it boots now.
	other, _ := testSoftwareBundle(t, "de10-nano", "factory-ba9876543210", "fes-base-other")
	other = withCommitted(other, "2026-12-20T00:00:00Z")
	mgr, err := New(Config{
		Software:   &fakeSoftwareKit{status: softwarecontrol.Status{State: softwarecontrol.State{Selected: card.ID}, FactoryBundle: card.ID}, releases: []software.Release{card, other}},
		Remote:     &corecatalog.RemoteClient{HTTPClient: srv.Client(), CacheDir: filepath.Join(kitDir, "cache")},
		WorkDir:    filepath.Join(kitDir, "work"),
		Sources:    []corecatalog.Source{{ID: "official", BaseURL: srv.URL, Channel: "nightly", PublicKey: pub, Official: true, Enabled: true}},
		OSImages:   kit,
		OSImageDir: filepath.Join(kitDir, "os-images"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	ctx := context.Background()
	mgr.RefreshSources(ctx)

	offer, err := mgr.OSImageOffer(ctx)
	if err != nil || offer.State != OSImageAvailable || !offer.Automatic || offer.Image() != d.Payload.SHA256 {
		t.Fatalf("offer = %+v, %v", offer, err)
	}
	job, err := mgr.EnqueueOSImage(offer)
	if err != nil {
		t.Fatal(err)
	}
	if snap := waitForJob(t, mgr, job.ID); snap.Phase != PhaseReady || snap.Kind != JobOSImage || snap.PackageID != d.Payload.SHA256 {
		t.Fatalf("job = %+v", snap)
	}
	if !bytes.Equal(kit.staged, payload) || !bytes.Equal(kit.manifest, d.Linux.ReleaseManifest) {
		t.Fatal("the kit did not receive the image and its release manifest")
	}
	// The image streams into the release store; no copy lands on the kit's
	// prefs partition, which on DE10 has no room for one.
	_ = filepath.WalkDir(kitDir, func(path string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			if info, ierr := e.Info(); ierr == nil && info.Size() >= int64(len(payload)) {
				t.Errorf("image copy left at %s", path)
			}
		}
		return nil
	})

	offer, err = mgr.OSImageOffer(ctx)
	if err != nil || offer.State != OSImageStaged {
		t.Fatalf("staged offer = %+v, %v", offer, err)
	}
	// A refused activation is not a fallback: the image stays automatic.
	kit.activateErr = errors.New("kit is leased")
	if err := mgr.ApplyOSImage(ctx, offer); err == nil {
		t.Fatal("refused activation reported success")
	}
	if offer, _ = mgr.OSImageOffer(ctx); offer.State != OSImageStaged || !offer.Automatic {
		t.Fatalf("after refusal offer = %+v", offer)
	}
	kit.activateErr = nil
	if err := mgr.ApplyOSImage(ctx, offer); err != nil || kit.activated != d.Payload.SHA256 {
		t.Fatalf("activate = %v, kit activated %q", err, kit.activated)
	}

	// The kit fell back: it boots the factory image, nothing pending, and
	// the image is still stored. Settings can restart into it again; the
	// idle rule cannot.
	kit.state.Status.Pending = ""
	if offer, _ = mgr.OSImageOffer(ctx); offer.State != OSImageStaged || offer.Automatic {
		t.Fatalf("after fallback offer = %+v", offer)
	}
	// A refused manual retry keeps the fallback record: the image does not
	// become automatic again.
	kit.activateErr = errors.New("kit is leased")
	if err := mgr.ApplyOSImage(ctx, offer); err == nil {
		t.Fatal("refused retry reported success")
	}
	if offer, _ = mgr.OSImageOffer(ctx); offer.State != OSImageStaged || offer.Automatic {
		t.Fatalf("after refused retry offer = %+v", offer)
	}
	kit.activateErr = nil
	if err := mgr.ApplyOSImage(ctx, offer); err != nil {
		t.Fatalf("manual retry: %v", err)
	}

	// Once the kit no longer stores it, the image is failed until Settings
	// downloads it again, which stages it for a manual restart.
	kit.state.Status.Pending = ""
	kit.state.Images = kit.state.Images[:1]
	if offer, _ = mgr.OSImageOffer(ctx); offer.State != OSImageFailed || offer.Automatic {
		t.Fatalf("after removal offer = %+v", offer)
	}
	job, err = mgr.EnqueueOSImage(offer)
	if err != nil {
		t.Fatal(err)
	}
	if snap := waitForJob(t, mgr, job.ID); snap.Phase != PhaseReady {
		t.Fatalf("retry download = %+v", snap)
	}
	if offer, _ = mgr.OSImageOffer(ctx); offer.State != OSImageStaged || offer.Automatic {
		t.Fatalf("after retry download offer = %+v", offer)
	}
}
