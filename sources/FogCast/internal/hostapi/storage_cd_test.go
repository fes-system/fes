package hostapi_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/storage"
)

func TestStorageDriveCdPurpose(t *testing.T) {
	root := t.TempDir()
	isoSize := storage.MaxExtendedFileBytes + 4096
	for name, size := range map[string]int64{
		"disc.iso": isoSize,
		"tiny.iso": protocol.AtapiCdMinBytes - 1,
		"huge.iso": protocol.AtapiCdMaxBytes + int64(protocol.AtapiCdSectorBytes),
	} {
		f, err := os.Create(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(size); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	manager := storage.New(filepath.Join(t.TempDir(), "drives.json"))
	manager.Backend = driveFixture{root: root}
	d, err := manager.Save(storage.Drive{Kind: "usb", Source: "fixture-uuid", Label: "Test USB"})
	if err != nil {
		t.Fatal(err)
	}
	service := &settingsFake{settings: fogcast.LibraryConfig{SelectedTarget: "kit-a", Targets: []fogcast.TargetConfig{{Name: "kit-a", Enabled: true, TargetID: launcherID}}}}
	srv := httptest.NewServer(hostapi.New(service, hostapi.WithStorage(manager)))
	t.Cleanup(srv.Close)

	endpoint := srv.URL + "/api/v1/storage/drives/" + d.ID + "/file?"
	for _, tc := range []struct {
		name, query string
		status      int
		wantSize    int64
	}{
		{"valid-cd", "path=disc.iso&purpose=cd", http.StatusOK, isoSize},
		{"ordinary-rejects-cd-size", "path=disc.iso", http.StatusBadRequest, 0},
		{"cd-rejects-tiny", "path=tiny.iso&purpose=cd", http.StatusBadRequest, 0},
		{"cd-rejects-huge", "path=huge.iso&purpose=cd", http.StatusBadRequest, 0},
		{"cd-rejects-max-bytes", "path=disc.iso&purpose=cd&max_bytes=33554432", http.StatusBadRequest, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := srv.Client().Get(endpoint + tc.query)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.status {
				body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
				t.Fatalf("status=%d want=%d body=%s", resp.StatusCode, tc.status, body)
			}
			if tc.status == http.StatusOK && resp.ContentLength != tc.wantSize {
				t.Fatalf("content length=%d want=%d", resp.ContentLength, tc.wantSize)
			}
		})
	}
}
