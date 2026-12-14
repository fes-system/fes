package fogcast

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/kitpackages"
	"github.com/fes-system/fes/sources/software/protocol"
)

// unpackFactoryPackage installs archive as the image does: an unpacked
// directory named by its package ID under root.
func unpackFactoryPackage(t *testing.T, root string, archive []byte) string {
	t.Helper()
	stage := filepath.Join(t.TempDir(), "stage")
	if err := os.Mkdir(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	staged, err := corepackage.StageBytes(context.Background(), stage, archive)
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Cleanup()
	directory := filepath.Join(root, staged.PackageID)
	if err := os.Mkdir(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	members, err := os.ReadDir(staged.Directory)
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range members {
		data, err := os.ReadFile(filepath.Join(staged.Directory, member.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, member.Name()), data, 0o444); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(directory, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(directory, 0o700) })
	return staged.PackageID
}

func kitHostService(t *testing.T) (*Service, *packageLibraryClient, string, *kitpackages.Store) {
	t.Helper()
	root := t.TempDir()
	store, err := catalog.OpenContext(context.Background(), filepath.Join(root, "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	durable, err := kitpackages.New(filepath.Join(root, "core-library"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = filepath.WalkDir(filepath.Join(root, "core-library"), func(path string, entry os.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				return os.Chmod(path, 0o700)
			}
			return err
		})
	})
	factory := filepath.Join(root, "factory")
	if err := os.Mkdir(factory, 0o755); err != nil {
		t.Fatal(err)
	}
	client := &packageLibraryClient{fakeServiceClient: &fakeServiceClient{statusResult: protocol.Status{State: protocol.StateIdle}}}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	view := kitpackages.NewView(func(context.Context) (*kitpackages.Store, error) { return durable, nil }, kitpackages.NewFactory(factory))
	t.Cleanup(view.Close)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err := view.List(context.Background()); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("view did not open: %v", err)
		}
	}
	s.corePackages = view
	return s, client, factory, durable
}

// A kit host titles and reads a factory package without uploading it, and
// imports into the durable store.
func TestKitHostServesFactoryPackagesAndImportsDurably(t *testing.T) {
	ctx := context.Background()
	s, client, factory, durable := kitHostService(t)
	archive := libraryPackageFixture(t, "1.0.0")
	id := unpackFactoryPackage(t, factory, archive)

	listed, err := s.CorePackages(ctx)
	if err != nil || len(listed) != 1 || listed[0].PackageID != id {
		t.Fatalf("listed %+v %v", listed, err)
	}
	if inspection, err := s.CorePackage(ctx, id); err != nil || inspection.PackageID != id {
		t.Fatalf("package %+v %v", inspection, err)
	}
	if _, data, err := s.readInstalledCore(ctx, id); err != nil || !bytes.Equal(data, archive) {
		t.Fatalf("read equal=%v %v", bytes.Equal(data, archive), err)
	}
	client.inspection = protocol.CoreInspection{PackageID: id, Descriptor: listed[0].Descriptor, Compatible: true}
	entry, err := s.CreateCoreEntry(ctx, "Factory Pong", id)
	if err != nil || entry.PackageID != id {
		t.Fatalf("entry %+v %v", entry, err)
	}

	upload := libraryPackageFixture(t, "2.0.0")
	imported, created, err := s.ImportCorePackage(ctx, int64(len(upload)), bytes.NewReader(upload))
	if err != nil || !created {
		t.Fatalf("import %+v %v %v", imported, created, err)
	}
	inDurable, err := durable.List(ctx)
	if err != nil || len(inDurable) != 1 || inDurable[0].PackageID != imported.PackageID {
		t.Fatalf("durable %+v %v", inDurable, err)
	}
	if listed, err = s.CorePackages(ctx); err != nil || len(listed) != 2 {
		t.Fatalf("listed after import %+v %v", listed, err)
	}
}

func TestKitHostWithoutDurableStorageReportsItUnavailable(t *testing.T) {
	ctx := context.Background()
	s, _, factory, _ := kitHostService(t)
	id := unpackFactoryPackage(t, factory, libraryPackageFixture(t, "1.0.0"))
	s.corePackages = kitpackages.NewView(func(context.Context) (*kitpackages.Store, error) {
		return nil, errors.New("FESDATA3 is not mounted")
	}, kitpackages.NewFactory(factory))
	_, listErr := s.CorePackages(ctx)
	_, inspectErr := s.CorePackage(ctx, id)
	archive := libraryPackageFixture(t, "2.0.0")
	_, _, importErr := s.ImportCorePackage(ctx, int64(len(archive)), bytes.NewReader(archive))
	for name, err := range map[string]error{"list": listErr, "inspect": inspectErr, "import": importErr} {
		var apiErr *protocol.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != protocol.CodeCorePackageStoreUnavailable || apiErr.Message != coreStoreUnavailableMessage {
			t.Fatalf("%s error = %v, want %s", name, err, protocol.CodeCorePackageStoreUnavailable)
		}
	}
}

func TestKitHostServiceCloseCancelsPackageStoreOpen(t *testing.T) {
	s, _, factory, _ := kitHostService(t)
	started, finished := make(chan struct{}), make(chan struct{})
	s.corePackages = kitpackages.NewView(func(ctx context.Context) (*kitpackages.Store, error) {
		close(started)
		<-ctx.Done()
		close(finished)
		return nil, ctx.Err()
	}, kitpackages.NewFactory(factory))
	<-started
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("service close did not cancel the package-store open")
	}
}

func TestKitHostStoreFailureAfterOpenReportsItUnavailable(t *testing.T) {
	ctx := context.Background()
	s, _, factory, _ := kitHostService(t)
	id := unpackFactoryPackage(t, factory, libraryPackageFixture(t, "1.0.0"))
	// The view has already opened and served a durable list. Losing its lock
	// afterwards must withhold factory packages and report the same 503 code
	// as an agent store failure, not the host's generic INTERNAL error.
	if err := os.Remove(filepath.Join(filepath.Dir(factory), "core-library", ".lock")); err != nil {
		t.Fatal(err)
	}
	archive := libraryPackageFixture(t, "2.0.0")
	_, listErr := s.CorePackages(ctx)
	_, inspectErr := s.CorePackage(ctx, id)
	_, _, readErr := s.readInstalledCore(ctx, id)
	_, _, importErr := s.ImportCorePackage(ctx, int64(len(archive)), bytes.NewReader(archive))
	for name, err := range map[string]error{"list": listErr, "inspect": inspectErr, "read": readErr, "import": importErr} {
		var apiErr *protocol.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != protocol.CodeCorePackageStoreUnavailable || apiErr.Message != coreStoreUnavailableMessage {
			t.Fatalf("%s error = %v, want %s", name, err, protocol.CodeCorePackageStoreUnavailable)
		}
	}
}

func TestKitHostPackageViewsPreserveContextErrors(t *testing.T) {
	s, _, factory, _ := kitHostService(t)
	id := unpackFactoryPackage(t, factory, libraryPackageFixture(t, "1.0.0"))

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	deadline, cancelDeadline := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelDeadline()

	for _, tc := range []struct {
		name string
		ctx  context.Context
		want error
	}{
		{name: "canceled", ctx: canceled, want: context.Canceled},
		{name: "deadline", ctx: deadline, want: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, listErr := s.CorePackages(tc.ctx)
			_, inspectErr := s.CorePackage(tc.ctx, id)
			_, _, readErr := s.readInstalledCore(tc.ctx, id)
			for name, err := range map[string]error{"list": listErr, "inspect": inspectErr, "read": readErr} {
				if !errors.Is(err, tc.want) {
					t.Errorf("%s error = %v, want context cause %v", name, err, tc.want)
				}
				var apiErr *protocol.APIError
				if !errors.As(err, &apiErr) || apiErr.Code != protocol.CodeCorePackageStoreUnavailable {
					t.Errorf("%s error = %v, want store-unavailable API error", name, err)
				}
			}
		})
	}
}

func TestCorePackagesKitSurvivesACanonicalConfigRewrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	content := `base_url = "http://192.0.2.20:8182"
token = "test-token"
request_timeout_seconds = 12
upload_timeout_seconds = 60

[core_packages]
kit = true
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(path)
	if err != nil || !loaded.CorePackages.Kit {
		t.Fatalf("loaded %#v %v", loaded.CorePackages, err)
	}
	if err := writeCanonicalConfig(path, nil, []TargetConfig{{Name: "kit", Enabled: true, Address: "http://127.0.0.1:8182", Agent: "test-token", AgentSet: true}}, "kit"); err != nil {
		t.Fatal(err)
	}
	if loaded, err = LoadConfig(path); err != nil || !loaded.CorePackages.Kit {
		t.Fatalf("after rewrite %#v %v", loaded.CorePackages, err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(content, "[core_packages]\nkit = true\n", "", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if loaded, err = LoadConfig(path); err != nil || loaded.CorePackages.Kit {
		t.Fatalf("default %#v %v", loaded.CorePackages, err)
	}
}

// Image game cores are factory packages, most with a ROM map. One must read
// back as the canonical archive a desktop host would import.
func TestKitHostReadsAFactoryPackageWithAROMMap(t *testing.T) {
	ctx := context.Background()
	s, _, factory, _ := kitHostService(t)
	archive := twoROMLibraryPackageFixture(t)
	id := unpackFactoryPackage(t, factory, archive)
	inspected, err := s.CorePackage(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if inspected.Descriptor.Format < 3 {
		t.Fatalf("fixture format = %d, want a ROM-map package", inspected.Descriptor.Format)
	}
	read, data, err := s.readInstalledCore(ctx, id)
	if err != nil || !bytes.Equal(data, archive) || !reflect.DeepEqual(read, inspected) {
		t.Fatalf("read equal=%v same inspection=%v %v", bytes.Equal(data, archive), reflect.DeepEqual(read, inspected), err)
	}
	desktop, err := corepackage.NewStore(filepath.Join(t.TempDir(), "desktop"))
	if err != nil {
		t.Fatal(err)
	}
	imported, _, err := desktop.Import(ctx, int64(len(data)), bytes.NewReader(data))
	if err != nil || imported.PackageID != id {
		t.Fatalf("desktop import %+v %v", imported, err)
	}
}
