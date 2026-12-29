package hostapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/usbgames"
	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeGamesPlaces struct {
	drives    []usbgames.Drive
	forgotten []string
}

func (f *fakeGamesPlaces) USBGameDrives(context.Context) ([]usbgames.Drive, error) {
	return f.drives, nil
}

func (f *fakeGamesPlaces) UseUSBGameDrive(_ context.Context, id string) (usbgames.Drive, error) {
	for _, d := range f.drives {
		if d.ID == id {
			d.Games, d.Mounted, d.Path = true, true, "/run/fogcast/usb/"+id
			return d, nil
		}
	}
	return usbgames.Drive{}, usbgames.ErrUnknownDrive
}

func (f *fakeGamesPlaces) ForgetUSBGameDrive(id string) error {
	f.forgotten = append(f.forgotten, id)
	return nil
}

func (f *fakeGamesPlaces) BrowseGamesFolder(_ context.Context, path string) (fogcast.GamesFolderListing, error) {
	if path != "/run/fogcast/usb/AAAA" {
		return fogcast.GamesFolderListing{}, fogcast.ErrBrowseOutside
	}
	return fogcast.GamesFolderListing{Path: path, Folders: []fogcast.GamesFolderEntry{{Name: "NES", Path: path + "/NES", Files: 3}, {Name: "PSX", Path: path + "/PSX", Uncounted: true}}}, nil
}

func (f *fakeGamesPlaces) SystemBIOSFolders(system protocol.System) []string {
	return []string{"/run/fogcast/usb/AAAA/BIOS/" + string(system)}
}

func (f *fakeGamesPlaces) SystemBIOSFiles(protocol.System, protocol.SystemBIOSPart) []string {
	return nil
}

func gamesPlacesClient(t *testing.T, service any) *hostclient.Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/library/usb-drives", func(w http.ResponseWriter, r *http.Request) { handleUSBGameDrives(w, r, service) })
	mux.HandleFunc("POST /api/v1/library/usb-drives/{id}", func(w http.ResponseWriter, r *http.Request) { handleUseUSBGameDrive(w, r, service) })
	mux.HandleFunc("DELETE /api/v1/library/usb-drives/{id}", func(w http.ResponseWriter, r *http.Request) { handleForgetUSBGameDrive(w, r, service) })
	mux.HandleFunc("GET /api/v1/library/browse", func(w http.ResponseWriter, r *http.Request) { handleBrowseGamesFolder(w, r, service) })
	mux.HandleFunc("GET /api/v1/library/bios-folders", func(w http.ResponseWriter, r *http.Request) { handleBIOSFolders(w, r, service) })
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return hostclient.NewClient(server.URL, server.Client())
}

func TestGamesPlacesRoutes(t *testing.T) {
	ctx := context.Background()
	fake := &fakeGamesPlaces{drives: []usbgames.Drive{{ID: "AAAA", Label: "SANDISK", Present: true}}}
	client := gamesPlacesClient(t, fake)
	drives, err := client.USBGameDrives(ctx)
	if err != nil || len(drives) != 1 || drives[0].Label != "SANDISK" {
		t.Fatalf("drives %+v %v", drives, err)
	}
	drive, err := client.UseUSBGameDrive(ctx, "AAAA")
	if err != nil || !drive.Games || drive.Path != "/run/fogcast/usb/AAAA" {
		t.Fatalf("use %+v %v", drive, err)
	}
	var status *hostclient.HTTPStatusError
	if _, err := client.UseUSBGameDrive(ctx, "BBBB"); !errors.As(err, &status) || status.StatusCode != http.StatusNotFound {
		t.Fatalf("use of a missing drive %v", err)
	}
	if folders, err := client.BIOSFolders(ctx, "psx"); err != nil || len(folders) != 1 || folders[0] != "/run/fogcast/usb/AAAA/BIOS/psx" {
		t.Fatalf("BIOS folders %v %v", folders, err)
	}
	listing, err := client.BrowseGamesFolder(ctx, "/run/fogcast/usb/AAAA")
	if err != nil || len(listing.Folders) != 2 || listing.Folders[0].Files != 3 || listing.Folders[0].Uncounted || !listing.Folders[1].Uncounted {
		t.Fatalf("browse %+v %v", listing, err)
	}
	if _, err := client.BrowseGamesFolder(ctx, "/etc"); !errors.As(err, &status) || status.StatusCode != http.StatusBadRequest {
		t.Fatalf("browse outside %v", err)
	}
	if err := client.ForgetUSBGameDrive(ctx, "AAAA"); err != nil || len(fake.forgotten) != 1 {
		t.Fatalf("forget %v %v", err, fake.forgotten)
	}
}

func TestGamesPlacesRoutesAnswer501WhereTheHostHasNone(t *testing.T) {
	client := gamesPlacesClient(t, struct{}{})
	var status *hostclient.HTTPStatusError
	if _, err := client.USBGameDrives(context.Background()); !errors.As(err, &status) || status.StatusCode != http.StatusNotImplemented {
		t.Fatalf("drives on a desktop host %v", err)
	}
}
