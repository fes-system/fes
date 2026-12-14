package fogcast

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

type packageLibraryClient struct {
	*fakeServiceClient
	inspection  protocol.CoreInspection
	inspections int
}

func (c *packageLibraryClient) InspectCore(ctx context.Context, n int64, r io.Reader) (protocol.CoreInspection, error) {
	c.inspections++
	staged, err := corepackage.Stage(ctx, os.TempDir(), n, r)
	if err != nil {
		return protocol.CoreInspection{}, err
	}
	defer staged.Cleanup()
	if staged.PackageID != c.inspection.PackageID {
		return protocol.CoreInspection{PackageID: staged.PackageID, Descriptor: staged.Descriptor, Compatible: true}, nil
	}
	return c.inspection, nil
}

func libraryPackageFixture(t *testing.T, version string, extras ...string) []byte {
	t.Helper()
	base := "../corepackage/testdata/core-bundle-v2/"
	manifest, err := os.ReadFile(base + "manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	manifest = bytes.Replace(manifest, []byte(`version = "0.1.0"`), []byte(`version = "`+version+`"`), 1)
	for _, extra := range extras {
		manifest = append(manifest, []byte(extra)...)
	}
	return corePackageArchiveFixture(t, manifest)
}

func pcxtDosLibraryPackageFixture(t *testing.T) []byte {
	t.Helper()
	return corePackageArchiveFixture(t, pcxtDosLibraryManifest(t))
}

func pcxtDosLibraryManifest(t *testing.T) []byte {
	t.Helper()
	base := "../corepackage/testdata/core-bundle-v2/"
	manifest, err := os.ReadFile(base + "manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	manifest = bytes.Replace(manifest, []byte(`id = "fes.pong"`), []byte(`id = "fes.pcxt-dos"`), 1)
	manifest = bytes.Replace(manifest, []byte(`id = "fes.simple-game"`), []byte(`id = "fes.computer"`), 1)
	manifest = bytes.Replace(manifest,
		[]byte("[abi]\nid = \"fes.computer\"\nmajor = 1\nminor = 0"),
		[]byte("[abi]\nid = \"fes.computer\"\nmajor = 1\nminor = 1"), 1)
	manifest = bytes.Replace(manifest, []byte(`id = "fes.gamepad"`), []byte(`id = "fes.media.pcxt-floppy"`), 1)
	return manifest
}

func corePackageArchiveFixture(t *testing.T, manifest []byte) []byte {
	t.Helper()
	base := "../corepackage/testdata/core-bundle-v2/"
	payload, err := os.ReadFile(base + "payloads/fes-fixture.rbf")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for _, e := range []struct {
		name string
		data []byte
	}{{"manifest.toml", manifest}, {"core.rbf", payload}} {
		h := make([]byte, 512)
		copy(h, e.name)
		copy(h[100:], "0000644\x00")
		copy(h[108:], "0000000\x00")
		copy(h[116:], "0000000\x00")
		copy(h[124:], fmt.Sprintf("%011o\x00", len(e.data)))
		copy(h[136:], "00000000000\x00")
		copy(h[148:], "        ")
		h[156] = '0'
		copy(h[257:], "ustar\x00")
		copy(h[263:], "00")
		sum := 0
		for _, v := range h {
			sum += int(v)
		}
		copy(h[148:], fmt.Sprintf("%06o\x00 ", sum))
		out.Write(h)
		out.Write(e.data)
		out.Write(make([]byte, (512-len(e.data)%512)%512))
	}
	out.Write(make([]byte, 1024))
	return out.Bytes()
}

func TestCreateLibraryEntryForPcxtDosAfterRuntimeInspection(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store, err := catalog.OpenContext(ctx, filepath.Join(root, "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	packages, err := corepackage.NewStore(filepath.Join(root, "packages"))
	if err != nil {
		t.Fatal(err)
	}
	client := &packageLibraryClient{fakeServiceClient: &fakeServiceClient{statusResult: protocol.Status{State: protocol.StateIdle}}}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.corePackages = packages
	raw := pcxtDosLibraryPackageFixture(t)
	installed, created, err := s.ImportCorePackage(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil || !created {
		t.Fatalf("import: %v new=%v", err, created)
	}
	if installed.Descriptor.Core.ID != "fes.pcxt-dos" || installed.Descriptor.ABI.ID != "fes.computer" || installed.Descriptor.ABI.Minor != 1 {
		t.Fatalf("imported descriptor: %+v", installed.Descriptor)
	}
	client.inspection = protocol.CoreInspection{PackageID: installed.PackageID, Descriptor: installed.Descriptor, Compatible: true}
	entry, err := s.CreateCoreEntry(ctx, "FreeDOS", installed.PackageID)
	if err != nil {
		t.Fatal(err)
	}
	if entry.CoreID != "fes.pcxt-dos" || entry.PackageID != installed.PackageID || client.inspections != 1 {
		t.Fatalf("created entry=%+v inspections=%d", entry, client.inspections)
	}
}

func TestCoreEntryConflictMapsToStaleRevision(t *testing.T) {
	err := mapCoreEntryError(catalog.ErrCoreEntryConflict)
	var apiErr *protocol.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %T %v, want API error", err, err)
	}
	if apiErr.Code != protocol.CodeStaleRevision {
		t.Fatalf("code = %q, want %q", apiErr.Code, protocol.CodeStaleRevision)
	}
	if apiErr.Message != "core entry selection changed; refresh and retry" {
		t.Fatalf("message = %q", apiErr.Message)
	}
}

type failedLaunchLeaseStub struct {
	held     bool
	releases int
}

func (l *failedLaunchLeaseStub) Held() bool { return l.held }
func (l *failedLaunchLeaseStub) Release(context.Context) error {
	l.releases++
	l.held = false
	return nil
}

func TestUpdateConflictReleasesOnlyNewLaunchLease(t *testing.T) {
	conflict := &protocol.APIError{Code: "UPDATE_CONFLICT", Message: "revision changed"}
	t.Run("newly acquired", func(t *testing.T) {
		lease := &failedLaunchLeaseStub{held: true}
		got := releaseFailedLaunchLease(conflict, false, lease, false)
		if !errors.Is(got, conflict) || lease.releases != 1 || lease.held {
			t.Fatalf("error=%v lease=%+v", got, lease)
		}
	})
	t.Run("pre-existing live play", func(t *testing.T) {
		lease := &failedLaunchLeaseStub{held: true}
		got := releaseFailedLaunchLease(conflict, true, lease, true)
		if !errors.Is(got, conflict) || lease.releases != 0 || !lease.held {
			t.Fatalf("error=%v lease=%+v", got, lease)
		}
	})
	t.Run("new grant adopted by live play", func(t *testing.T) {
		lease := &failedLaunchLeaseStub{held: true}
		got := releaseFailedLaunchLease(conflict, false, lease, true)
		if !errors.Is(got, conflict) || lease.releases != 0 || !lease.held {
			t.Fatalf("error=%v lease=%+v", got, lease)
		}
	})
}

func TestFailedCoreLaunchCleanupDoesNotReenterTargetMu(t *testing.T) {
	statusEntered := make(chan struct{})
	finishStatus := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			_ = json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", Ready: true})
		case "/v1/status":
			close(statusEntered)
			<-finishStatus
			http.Error(w, "status unavailable", http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	client := targetclient.NewClient(base, "secret", srv.Client()).WithKitLease(targetclient.NewKitLease(base, "secret", srv.Client(), "host", "test"))
	s := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	done := make(chan error, 1)
	go func() {
		_, err := s.loadCoreLocked(context.Background(), context.Background(), func(context.Context) (coreLoadSource, error) {
			return coreLoadSource{size: 1, body: bytes.NewReader([]byte{1})}, nil
		})
		done <- err
	}()
	select {
	case <-statusEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("launch did not reach status")
	}
	writerDone := make(chan struct{})
	go func() { s.targetMu.Lock(); s.targetMu.Unlock(); close(writerDone) }()
	deadline := time.Now().Add(time.Second)
	for s.targetMu.TryRLock() {
		s.targetMu.RUnlock()
		if time.Now().After(deadline) {
			t.Fatal("target writer did not queue")
		}
		runtime.Gosched()
	}
	close(finishStatus)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("launch unexpectedly succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("failed launch cleanup blocked behind queued target writer")
	}
	select {
	case <-writerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("target writer did not complete")
	}
}

func TestInstalledPackageSelectionAndLibraryLaunch(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store, err := catalog.OpenContext(ctx, filepath.Join(root, "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	packages, err := corepackage.NewStore(filepath.Join(root, "packages"))
	if err != nil {
		t.Fatal(err)
	}
	client := &packageLibraryClient{fakeServiceClient: &fakeServiceClient{statusResult: protocol.Status{State: protocol.StateIdle}}}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.corePackages = packages
	raw := libraryPackageFixture(t, "0.1.0")
	first, created, err := s.ImportCorePackage(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil || !created {
		t.Fatalf("import: %v new=%v", err, created)
	}
	if client.inspections != 0 || client.coreCalls != 0 {
		t.Fatal("import contacted target")
	}
	client.inspection = protocol.CoreInspection{PackageID: first.PackageID, Descriptor: first.Descriptor, Compatible: true}
	entry, err := s.CreateCoreEntry(ctx, "Standalone Pong", first.PackageID)
	if err != nil {
		t.Fatal(err)
	}
	client.coreLoad = func(_ context.Context, n int64, r io.Reader) (protocol.Status, error) {
		b, _ := io.ReadAll(r)
		if !bytes.Equal(raw, b) {
			t.Fatal("wrong selected archive")
		}
		core := "fes.pong"
		return protocol.Status{State: protocol.StateActive, Development: true, ObservedCore: &core, CorePackage: &protocol.CorePackageStatus{PackageID: first.PackageID, Generation: 4, ABI: protocol.RuntimeContract{ID: first.Descriptor.ABI.ID, Major: 1}, BuildID: first.Descriptor.Build.ID, Gamepad: true}}, nil
	}
	response, err := s.Launch(ctx, entry.GameID, nil)
	if err != nil || response.Status.GameID == nil || *response.Status.GameID != entry.GameID ||
		response.Status.CorePackage == nil || response.Status.CorePackage.CoreID != entry.CoreID {
		t.Fatalf("launch: %+v %v", response, err)
	}
	client.statusResult = response.Status
	client.statusResult.GameID = nil
	client.statusResult.System = nil
	got, err := s.Status(ctx)
	if err != nil || got.GameID == nil || *got.GameID != entry.GameID {
		t.Fatalf("status %+v %v", got, err)
	}
	secondRaw := libraryPackageFixture(t, "0.2.0")
	second, _, err := s.ImportCorePackage(ctx, int64(len(secondRaw)), bytes.NewReader(secondRaw))
	if err != nil {
		t.Fatal(err)
	}
	client.inspection = protocol.CoreInspection{PackageID: second.PackageID, Descriptor: second.Descriptor, Compatible: false, CompatibilityError: &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "unsupported", Phase: "compatibility"}}
	if _, err = s.SelectCoreEntry(ctx, entry.GameID, first.PackageID, second.PackageID); err == nil {
		t.Fatal("incompatible selected")
	}
	selected, err := s.CoreEntry(ctx, entry.GameID)
	if err != nil || selected.PackageID != first.PackageID {
		t.Fatalf("changed selection: %+v %v", selected, err)
	}
	client.inspection.Compatible = true
	client.inspection.CompatibilityError = nil
	if _, err = s.SelectCoreEntry(ctx, entry.GameID, first.PackageID, second.PackageID); err != nil {
		t.Fatal(err)
	}
	got, err = s.Status(ctx)
	if err != nil || got.CorePackage.PackageID != first.PackageID || got.GameID == nil {
		t.Fatalf("selection relabeled active: %+v %v", got, err)
	}

	if _, err = s.SelectCoreEntry(ctx, entry.GameID, first.PackageID, second.PackageID); err == nil {
		t.Fatal("stale selection accepted")
	}
	client.inspection = protocol.CoreInspection{PackageID: first.PackageID, Descriptor: first.Descriptor, Compatible: true}
	if _, err = s.SelectCoreEntry(ctx, entry.GameID, second.PackageID, first.PackageID); err != nil {
		t.Fatal("rollback:", err)
	}
	client.statusResult.CorePackage.Generation++
	got, err = s.Status(ctx)
	if err != nil || got.GameID != nil {
		t.Fatalf("new external generation inherited game: %+v %v", got, err)
	}
	if client.coreCalls != 1 {
		t.Fatal("selection activated package")
	}
	// A contradictory active identity is not allowed to acquire controls through a later status poll.
	unexpected := client.statusResult
	copied := *unexpected.CorePackage
	copied.PackageID = second.PackageID
	copied.Generation = 99
	unexpected.CorePackage = &copied
	unexpected.GameID = nil
	unexpected.System = nil
	client.coreLoad = func(context.Context, int64, io.Reader) (protocol.Status, error) { return unexpected, nil }
	client.stopErr = errors.New("lost stop")
	client.statusResult = unexpected
	response, err = s.Launch(ctx, entry.GameID, nil)
	if err == nil || response.Status.LastError == nil {
		t.Fatalf("unexpected identity accepted: %+v %v", response, err)
	}
	got, err = s.Status(ctx)
	if err != nil || got.LastError == nil || got.GameID != nil {
		t.Fatalf("rejected identity regained controls: %+v %v", got, err)
	}
	client.stopErr = nil
	client.stopResult = protocol.Status{State: protocol.StateIdle}
	if _, err = s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	client.statusResult = protocol.Status{State: protocol.StateIdle}
	got, err = s.Status(ctx)
	if err != nil || got.LastError != nil {
		t.Fatalf("stop did not clear rejection: %+v %v", got, err)
	}

}

func TestSelectCoreEntryInspectsThePairedKitWhileAnotherKitIsForeground(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store, err := catalog.OpenContext(ctx, filepath.Join(root, "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	packages, err := corepackage.NewStore(filepath.Join(root, "packages"))
	if err != nil {
		t.Fatal(err)
	}

	foreground := &packageLibraryClient{fakeServiceClient: &fakeServiceClient{healthErr: errors.New("foreground kit is offline")}}
	paired := &packageLibraryClient{fakeServiceClient: &fakeServiceClient{healthResult: protocol.Health{APIVersion: "v1", TargetID: "kit-b-id"}}}
	s := newService(Config{
		Targets: []TargetConfig{
			{Name: "kit-a", TargetID: "kit-a-id", Enabled: true},
			{Name: "kit-b", TargetID: "kit-b-id", Enabled: true},
		},
		SelectedTarget: "kit-a", RequestTimeout: time.Second, UploadTimeout: time.Second,
	}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, foreground)
	s.targetClients["kit-b"] = paired
	s.corePackages = packages

	oldRaw := libraryPackageFixture(t, "0.1.0")
	old, _, err := s.ImportCorePackage(ctx, int64(len(oldRaw)), bytes.NewReader(oldRaw))
	if err != nil {
		t.Fatal(err)
	}
	nextRaw := libraryPackageFixture(t, "0.2.0")
	next, _, err := s.ImportCorePackage(ctx, int64(len(nextRaw)), bytes.NewReader(nextRaw))
	if err != nil {
		t.Fatal(err)
	}
	entry, err := store.CreateCoreEntry(ctx, "ZX81 workshop", old.Descriptor.Core.ID, old.PackageID)
	if err != nil {
		t.Fatal(err)
	}

	selected, err := s.SelectCoreEntry(WithSessionTarget(ctx, "kit-b"), entry.GameID, old.PackageID, next.PackageID)
	if err != nil || selected.PackageID != next.PackageID {
		t.Fatalf("paired selection = %+v err=%v", selected, err)
	}
	if s.selectedTarget != "kit-a" {
		t.Fatalf("paired selection changed foreground target to %q", s.selectedTarget)
	}
	if foreground.healthCalls != 0 || foreground.inspections != 0 {
		t.Fatalf("foreground kit was consulted: health=%d inspections=%d", foreground.healthCalls, foreground.inspections)
	}
	if paired.healthCalls == 0 || paired.inspections < 2 {
		t.Fatalf("paired kit was not used for compatibility and persistence: health=%d inspections=%d", paired.healthCalls, paired.inspections)
	}
	stored, err := s.CoreEntry(ctx, entry.GameID)
	if err != nil || stored.PackageID != next.PackageID {
		t.Fatalf("saved selection = %+v err=%v", stored, err)
	}
}

func TestPackageRejectionClearsOnNewRawOwnership(t *testing.T) {
	core := "dev.rbf"
	active := protocol.Status{State: protocol.StateActive, Development: true, ObservedCore: &core}
	client := &fakeServiceClient{developmentLoad: func(context.Context, int64, io.Reader) (protocol.Status, error) { return active, nil }, statusResult: active,
		stopResult: protocol.Status{State: protocol.StateIdle}}
	s := newTestService(&fakeServiceCatalog{}, &fakeServicePreparer{}, client)
	s.plays[s.selectedTarget] = targetPlay{execution: ExecutionFPGADevelopment, packageRejection: &protocol.APIError{Code: protocol.CodeUnrecognizedCore, Phase: "identity"}}
	if _, err := s.LoadDevelopmentRBF(context.Background(), 3, bytes.NewReader([]byte("rbf"))); err != nil {
		t.Fatal(err)
	}
	if client.stopCalls != 1 {
		t.Fatalf("rejected package recovery stops=%d", client.stopCalls)
	}
	status, err := s.Status(context.Background())
	if err != nil || status.LastError != nil {
		t.Fatalf("new raw load inherited rejection: %+v %v", status, err)
	}
}

func TestPendingPackageRejectionPreservesRecoveryFailure(t *testing.T) {
	rejection := &protocol.APIError{Code: protocol.CodeUnrecognizedCore, Phase: "identity", Expected: "selected", Observed: "unexpected"}
	unexpected := protocol.Status{
		State:       protocol.StateActive,
		Development: true,
		CorePackage: &protocol.CorePackageStatus{PackageID: "unexpected", Generation: 9},
	}
	client := &fakeServiceClient{
		statusResult: unexpected,
		stopErr:      errors.New("target stop lost"),
	}
	s := newTestService(&fakeServiceCatalog{}, &fakeServicePreparer{}, client)
	s.plays[s.selectedTarget] = targetPlay{execution: ExecutionFPGADevelopment, packageRejection: rejection}

	status, err := s.LoadCore(context.Background(), 3, bytes.NewReader([]byte("new")))
	var apiErr *protocol.APIError
	if !errors.As(err, &apiErr) || apiErr.Phase != "recovery" || apiErr.Code != protocol.CodeMiSTerUnavailable {
		t.Fatalf("error = %#v, want MISTER_UNAVAILABLE recovery", err)
	}
	if status.CorePackage == nil || status.CorePackage.PackageID != "unexpected" || status.LastError != rejection {
		t.Fatalf("status lost recovery evidence: %+v", status)
	}
	if client.coreCalls != 0 {
		t.Fatalf("new package dispatched during pending recovery: %d", client.coreCalls)
	}
}

func TestStopUsesUploadTimeoutForPendingPackageRejection(t *testing.T) {
	client := &fakeServiceClient{}
	client.statusFn = func(ctx context.Context) (protocol.Status, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) < 500*time.Millisecond {
			return protocol.Status{}, errors.New("recovery received request timeout")
		}
		return protocol.Status{State: protocol.StateIdle}, nil
	}
	s := newService(
		Config{RequestTimeout: 10 * time.Millisecond, UploadTimeout: time.Second},
		Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client,
	)
	s.plays[s.selectedTarget] = targetPlay{packageRejection: &protocol.APIError{Code: protocol.CodeUnrecognizedCore, Phase: "identity"}}

	status, err := s.Stop(context.Background())
	if err != nil || status.State != protocol.StateIdle {
		t.Fatalf("stop = %+v, %v", status, err)
	}
}

func (c *packageLibraryClient) InspectCoreData(ctx context.Context, n int64, r io.Reader, id string) (protocol.CoreDataInspection, error) {
	staged, err := corepackage.Stage(ctx, os.TempDir(), n, r)
	if err != nil {
		return protocol.CoreDataInspection{}, err
	}
	defer staged.Cleanup()
	return protocol.CoreDataInspection{CoreData: protocol.CoreData{PackageID: staged.PackageID, CoreID: staged.Descriptor.Core.ID, Mode: "volatile", Revision: "absent", PaddleSpeed: 1}, Descriptor: staged.Descriptor}, nil
}
func (c *packageLibraryClient) UpdateCoreSettings(context.Context, int64, io.Reader, protocol.CoreSettingsUpdate) (protocol.CoreDataInspection, error) {
	return protocol.CoreDataInspection{}, errors.New("unexpected settings write")
}
func (c *packageLibraryClient) LoadLibraryCore(ctx context.Context, n int64, r io.Reader, id string) (protocol.Status, error) {
	return c.LoadCore(ctx, n, r)
}
