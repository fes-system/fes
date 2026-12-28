package catalogmanager

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/sources/software/appliance/software"
	"github.com/fes-system/fes/sources/software/appliance/softwarecontrol"
	"github.com/fes-system/fes/sources/software/corecatalog"
)

// testFactoryCommitted is when the source of the tests' factory releases was
// committed, before anything their channels publish unless a test says so.
const testFactoryCommitted = "2026-11-30T00:00:00Z"

func testSoftwareBundle(t *testing.T, board, version string, base ...string) (software.Release, []byte) {
	t.Helper()
	files := fstest.MapFS{}
	contract := "fes-base-v1"
	if len(base) != 0 {
		contract = base[0]
	}
	m := software.Manifest{
		Format: software.Format, Board: board, Architecture: "armv7", BaseContract: contract, Version: version,
		Interfaces: map[string]string{"runtime": "2"}, Provenance: map[string]string{"fes": "test", software.ProvenanceCommitted: "2026-12-01T00:00:00Z"},
	}
	switch {
	case strings.HasPrefix(version, "late-"):
		m.Provenance[software.ProvenanceCommitted] = "2026-11-29T00:00:00Z"
	case strings.HasPrefix(version, factoryVersionPrefix):
		m.Provenance[software.ProvenanceCommitted] = testFactoryCommitted
	}
	for _, p := range append(append([]string{}, software.RequiredExecutables...), "share/fogcast/assets/"+version) {
		data := []byte(p + version)
		h := sha256.Sum256(data)
		mode := uint32(0o444)
		if strings.HasPrefix(p, "bin/") {
			mode = 0o555
		}
		m.Files = append(m.Files, software.File{Path: p, SHA256: hex.EncodeToString(h[:]), Size: int64(len(data)), Mode: mode})
		files[p] = &fstest.MapFile{Data: data, Mode: 0o755}
	}
	var buf bytes.Buffer
	if err := software.WriteBundle(&buf, m, files); err != nil {
		t.Fatal(err)
	}
	id, err := m.ID()
	if err != nil {
		t.Fatal(err)
	}
	return software.Release{ID: id, Manifest: m}, buf.Bytes()
}

// withCommitted is release with another source commit time, "" for none.
func withCommitted(release software.Release, committed string) software.Release {
	m := release.Manifest
	m.Provenance = map[string]string{"fes": "test"}
	if committed != "" {
		m.Provenance[software.ProvenanceCommitted] = committed
	}
	id, _ := m.ID()
	return software.Release{ID: id, Manifest: m}
}

func entryFor(release software.Release, published string, bundle []byte) corecatalog.SoftwareV2 {
	sum := sha256.Sum256(bundle)
	return corecatalog.SoftwareV2{
		ID: release.ID, Version: release.Manifest.Version, Platform: release.Manifest.Board, PublishedAt: published,
		URL: "blobs/" + release.ID + ".tar", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(bundle)),
	}
}

func sourceWith(official bool, entries ...corecatalog.SoftwareV2) SourceState {
	return SourceState{
		Source: corecatalog.Source{ID: map[bool]string{true: "official", false: "community"}[official], Official: official, Enabled: true},
		Index:  &corecatalog.IndexV2{KitSoftware: entries},
	}
}

func TestPlanKitSoftware(t *testing.T) {
	factory, _ := testSoftwareBundle(t, "de10-nano", "factory-0123456789ab")
	older, olderBytes := testSoftwareBundle(t, "de10-nano", "kit-2026.12.01")
	newer, newerBytes := testSoftwareBundle(t, "de10-nano", "kit-2026.12.08")
	operator, _ := testSoftwareBundle(t, "de10-nano", "kit-operator")
	de25, de25Bytes := testSoftwareBundle(t, "de25-nano", "kit-2026.12.09")
	olderEntry := entryFor(older, "2026-12-01T00:00:00Z", olderBytes)
	newerEntry := entryFor(newer, "2026-12-08T00:00:00Z", newerBytes)
	de25Entry := entryFor(de25, "2026-12-09T00:00:00Z", de25Bytes)
	otherBase, otherBaseBytes := testSoftwareBundle(t, "de10-nano", "kit-2026.12.10", "fes-base-v2")
	otherBaseEntry := entryFor(otherBase, "2026-12-10T00:00:00Z", otherBaseBytes)
	otherBaseEntry.BaseContract = "fes-base-v2"
	// After an image change the supervisor runs the new image's factory
	// release and holds back the old selection.
	factoryV2, _ := testSoftwareBundle(t, "de10-nano", "factory-ba5e00000002", "fes-base-v2")
	heldBack := softwarecontrol.Status{State: softwarecontrol.State{Selected: newer.ID}, ActiveBundle: factoryV2.ID, HeldBack: newer.ID}
	// A card written after the channel's last release holds newer software.
	freshCard := withCommitted(factory, "2026-12-08T00:00:00Z")
	unknownAge := withCommitted(factory, "")
	releases := []software.Release{factory, older, newer, operator, factoryV2, freshCard, unknownAge}
	channel := []SourceState{sourceWith(true, olderEntry, newerEntry, de25Entry)}

	for _, tc := range []struct {
		name      string
		sources   []SourceState
		status    softwarecontrol.Status
		state     SoftwareState
		automatic bool
		entry     string
		unusable  map[string]bool
	}{
		{"factory follows the channel", channel, softwarecontrol.Status{State: softwarecontrol.State{Selected: factory.ID}}, SoftwareAvailable, true, newer.ID, nil},
		{"factory newer than the channel stays", channel, softwarecontrol.Status{State: softwarecontrol.State{Selected: freshCard.ID}}, SoftwareCurrent, false, newer.ID, nil},
		{"factory of unknown age waits for a person", channel, softwarecontrol.Status{State: softwarecontrol.State{Selected: unknownAge.ID}}, SoftwareAvailable, false, newer.ID, nil},
		{"older channel release moves forward", channel, softwarecontrol.Status{State: softwarecontrol.State{Selected: older.ID}}, SoftwareAvailable, true, newer.ID, nil},
		{"current release", channel, softwarecontrol.Status{State: softwarecontrol.State{Selected: newer.ID}}, SoftwareCurrent, false, newer.ID, nil},
		{"operator release waits for a person", channel, softwarecontrol.Status{State: softwarecontrol.State{Selected: operator.ID}}, SoftwareAvailable, false, newer.ID, nil},
		{"pending switch", channel, softwarecontrol.Status{State: softwarecontrol.State{Selected: older.ID, Pending: &softwarecontrol.Operation{Request: softwarecontrol.Request{Candidate: newer.ID}}}}, SoftwarePending, false, newer.ID, nil},
		{"recovered release is not retried", channel, softwarecontrol.Status{State: softwarecontrol.State{Selected: older.ID, Receipts: map[string]softwarecontrol.Receipt{
			"r": {Request: softwarecontrol.Request{Candidate: newer.ID}, Result: "recovered"},
		}}}, SoftwareAvailable, false, newer.ID, nil},
		{"cancelled release is not retried", channel, softwarecontrol.Status{State: softwarecontrol.State{Selected: factory.ID, Receipts: map[string]softwarecontrol.Receipt{
			"r": {Request: softwarecontrol.Request{Candidate: newer.ID}, Result: "cancelled"},
		}}}, SoftwareAvailable, false, newer.ID, nil},
		{"community sources never ship kit software", []SourceState{sourceWith(false, newerEntry)}, softwarecontrol.Status{State: softwarecontrol.State{Selected: factory.ID}}, SoftwareNone, false, "", nil},
		{"other boards are ignored", []SourceState{sourceWith(true, de25Entry)}, softwarecontrol.Status{State: softwarecontrol.State{Selected: factory.ID}}, SoftwareNone, false, "", nil},
		{"another base contract is passed over", []SourceState{sourceWith(true, olderEntry, otherBaseEntry)}, softwarecontrol.Status{State: softwarecontrol.State{Selected: factory.ID}}, SoftwareAvailable, true, older.ID, nil},
		{"a held-back selection plans for the running base", []SourceState{sourceWith(true, olderEntry, newerEntry, otherBaseEntry)}, heldBack, SoftwareAvailable, true, otherBase.ID, nil},
		{"an unusable bundle is passed over", channel, softwarecontrol.Status{State: softwarecontrol.State{Selected: factory.ID}}, SoftwareAvailable, true, older.ID, map[string]bool{newer.ID: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			offer, err := PlanKitSoftware(tc.sources, tc.status, releases, tc.unusable)
			if err != nil {
				t.Fatal(err)
			}
			if offer.State != tc.state || offer.Automatic != tc.automatic || offer.Entry.ID != tc.entry || offer.Board != "de10-nano" {
				t.Fatalf("offer = %+v", offer)
			}
			// The offer says how the earlier switch to it ended.
			if want := tc.status.Receipts["r"].Result; offer.Outcome != want {
				t.Fatalf("outcome = %q, want %q", offer.Outcome, want)
			}
		})
	}
	if _, err := PlanKitSoftware(channel, softwarecontrol.Status{State: softwarecontrol.State{Selected: strings.Repeat("f", 64)}}, releases, nil); err == nil {
		t.Fatal("a selection missing from the inventory was planned")
	}
}

type fakeSoftwareKit struct {
	mu        sync.Mutex
	status    softwarecontrol.Status
	releases  []software.Release
	installed []byte
	queued    string
	requester string
}

func (k *fakeSoftwareKit) KitSoftwareStatus(context.Context) (softwarecontrol.Status, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.status, nil
}
func (k *fakeSoftwareKit) KitSoftwareReleases(context.Context) ([]software.Release, error) {
	return k.releases, nil
}
func (k *fakeSoftwareKit) InstallKitSoftware(_ context.Context, size int64, r io.Reader, id string) (software.Release, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return software.Release{}, err
	}
	rel, err := software.InspectBundle(bytes.NewReader(data))
	if err != nil || int64(len(data)) != size || rel.ID != id {
		return software.Release{}, io.ErrUnexpectedEOF
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.installed = data
	return rel, nil
}
func (k *fakeSoftwareKit) QueueKitSoftware(_ context.Context, candidate, requester string) (softwarecontrol.Status, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.queued, k.requester = candidate, requester
	k.status.Pending = &softwarecontrol.Operation{Request: softwarecontrol.Request{Candidate: candidate, Requester: requester}}
	return k.status, nil
}

func TestKitSoftwareFollowsTheSignedChannel(t *testing.T) {
	factory, _ := testSoftwareBundle(t, "de10-nano", "factory-0123456789ab")
	newer, newerBytes := testSoftwareBundle(t, "de10-nano", "kit-2026.12.08")
	_, otherBytes := testSoftwareBundle(t, "de10-nano", "kit-other")
	entry := entryFor(newer, "2026-12-08T00:00:00Z", newerBytes)
	// A second entry whose blob hashes correctly but holds a different release.
	mislabelled := entryFor(newer, "2026-12-09T00:00:00Z", otherBytes)
	mislabelled.URL = "blobs/other.tar"
	// An entry without base_contract whose bundle needs another base image.
	otherBase, otherBaseBytes := testSoftwareBundle(t, "de10-nano", "kit-2026.12.10", "fes-base-v2")
	otherBaseEntry := entryFor(otherBase, "2026-12-10T00:00:00Z", otherBaseBytes)

	// Published after the card was made, from source older than the card's.
	late, lateBytes := testSoftwareBundle(t, "de10-nano", "late-release")
	lateEntry := entryFor(late, "2026-12-11T00:00:00Z", lateBytes)

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var raw, sig []byte
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/index.json":
			_, _ = w.Write(raw)
		case "/index.json.sig":
			_, _ = w.Write(sig)
		case "/" + entry.URL:
			_, _ = w.Write(newerBytes)
		case "/" + lateEntry.URL:
			_, _ = w.Write(lateBytes)
		case "/blobs/other.tar":
			_, _ = w.Write(otherBytes)
		case "/" + otherBaseEntry.URL:
			_, _ = w.Write(otherBaseBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	publish := func(entries ...corecatalog.SoftwareV2) {
		idx := corecatalog.IndexV2{SchemaVersion: 2, PublisherID: "org.fes.official", Channel: "nightly", PublishedAt: "2026-12-08T00:00:00Z",
			Cores: []corecatalog.CoreV2{}, Rooms: []corecatalog.RoomV2{}, Themes: []corecatalog.ThemeV2{}, KitSoftware: entries, OSImages: []corecatalog.OSImageV2{}}
		data, err := json.Marshal(idx)
		if err != nil {
			t.Fatal(err)
		}
		signature, err := corecatalog.SignIndexV2(data, priv)
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		raw, sig = data, []byte(signature)
		mu.Unlock()
	}
	publish(entry)

	kit := &fakeSoftwareKit{status: softwarecontrol.Status{State: softwarecontrol.State{Selected: factory.ID}}, releases: []software.Release{factory, newer}}
	mgr, err := New(Config{
		Remote:   &corecatalog.RemoteClient{HTTPClient: srv.Client(), CacheDir: filepath.Join(t.TempDir(), "cache")},
		WorkDir:  t.TempDir(),
		Sources:  []corecatalog.Source{{ID: "official", BaseURL: srv.URL, Channel: "nightly", PublicKey: pub, Official: true, Enabled: true}},
		Software: kit,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	updater := SoftwareUpdater{Manager: mgr}

	offer, err := updater.Offer(context.Background(), true)
	if err != nil || offer.State != SoftwareAvailable || !offer.Automatic {
		t.Fatalf("offer = %+v, %v", offer, err)
	}
	job, err := updater.Install(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if snap := waitForJob(t, mgr, job.ID); snap.Phase != PhaseReady || snap.Kind != JobSoftware || snap.PackageID != newer.ID {
		t.Fatalf("job = %+v", snap)
	}
	if !bytes.Equal(kit.installed, newerBytes) || kit.queued != newer.ID || kit.requester != SoftwareRequesterAutomatic {
		t.Fatalf("kit saw install %d bytes, queue %q by %q", len(kit.installed), kit.queued, kit.requester)
	}
	if offer, err := updater.Offer(context.Background(), false); err != nil || offer.State != SoftwarePending {
		t.Fatalf("after queue offer = %+v, %v", offer, err)
	}

	// A signed entry whose bytes are another release is refused before upload.
	kit.mu.Lock()
	kit.status.Pending, kit.installed, kit.queued = nil, nil, ""
	kit.mu.Unlock()
	publish(mislabelled)
	if _, err := updater.Offer(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	job, err = updater.Install(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if snap := waitForJob(t, mgr, job.ID); snap.Phase != PhaseFailed || !strings.Contains(snap.Error, "does not match catalog entry") {
		t.Fatalf("mislabelled job = %+v", snap)
	}
	if kit.installed != nil || kit.queued != "" {
		t.Fatal("a mislabelled bundle reached the kit")
	}

	// An update never takes the kit back to older source on its own.
	publish(lateEntry)
	if offer, err := updater.Offer(context.Background(), true); err != nil || offer.Entry.ID != late.ID || !offer.Automatic {
		t.Fatalf("late offer = %+v, %v", offer, err)
	}
	job, err = updater.Install(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if snap := waitForJob(t, mgr, job.ID); snap.Phase != PhaseFailed || !strings.Contains(snap.Error, "not newer than the one on the card") {
		t.Fatalf("late job = %+v", snap)
	}
	if kit.installed != nil || kit.queued != "" {
		t.Fatal("an older bundle reached the kit")
	}

	// A bundle for another base image never reaches the kit, and the entry is
	// passed over afterwards instead of downloaded again.
	publish(otherBaseEntry)
	if offer, err := updater.Offer(context.Background(), true); err != nil || offer.Entry.ID != otherBase.ID {
		t.Fatalf("other base offer = %+v, %v", offer, err)
	}
	job, err = updater.Install(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if snap := waitForJob(t, mgr, job.ID); snap.Phase != PhaseFailed || !strings.Contains(snap.Error, "another base image") {
		t.Fatalf("other base job = %+v", snap)
	}
	if kit.installed != nil || kit.queued != "" {
		t.Fatal("a bundle for another base reached the kit")
	}
	if offer, err := updater.Offer(context.Background(), false); err != nil || offer.State != SoftwareNone {
		t.Fatalf("after other base offer = %+v, %v", offer, err)
	}
}

func TestAutomaticInstallRefusesAnUnknownSelection(t *testing.T) {
	operator, _ := testSoftwareBundle(t, "de10-nano", "kit-operator")
	newer, newerBytes := testSoftwareBundle(t, "de10-nano", "kit-2026.12.08")
	kit := &fakeSoftwareKit{status: softwarecontrol.Status{State: softwarecontrol.State{Selected: operator.ID}}, releases: []software.Release{operator}}
	mgr, err := New(Config{WorkDir: t.TempDir(), Software: kit})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	mgr.sources = []SourceState{sourceWith(true, entryFor(newer, "2026-12-08T00:00:00Z", newerBytes))}
	if _, err := (SoftwareUpdater{Manager: mgr}).Install(context.Background(), true); err == nil || !strings.Contains(err.Error(), "not an automatic update") {
		t.Fatalf("automatic install of an unknown selection: %v", err)
	}
}
