package hostapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/systems"
	"github.com/fes-system/fes/sources/software/internal/usbgames"
	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeGamesPlaces struct {
	chosen    []protocol.System
	places    []fogcast.GamesPlace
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

func (f *fakeGamesPlaces) ListGamesPlaces() (fogcast.GamesPlaces, error) {
	return fogcast.GamesPlaces{Places: f.places, Offers: []string{}, Chosen: f.chosen}, nil
}

func (f *fakeGamesPlaces) AddGamesPlace(path string) (fogcast.GamesPlaces, error) {
	if path == "" {
		return fogcast.GamesPlaces{}, fogcast.ErrGamesPlace
	}
	f.places = append(f.places, fogcast.GamesPlace{Path: path, State: "waiting", Systems: []fogcast.GamesPlaceMatched{
		{MatchedFolder: systems.MatchedFolder{System: "nes", Path: "NES", Files: 3}, RootID: "library-nes"}},
		Left: []systems.LeftFolder{{Path: "Mixed"}}})
	return f.ListGamesPlaces()
}

func (f *fakeGamesPlaces) RemoveGamesPlace(_ context.Context, path string) error {
	if len(f.places) == 0 || f.places[0].Path != path {
		return fogcast.ErrUnknownGamesPlace
	}
	f.places = nil
	return nil
}

func (f *fakeGamesPlaces) ScanGamesPlace(_ context.Context, path string) error {
	if len(f.places) == 0 || f.places[0].Path != path {
		return fogcast.ErrUnknownGamesPlace
	}
	f.places[0].State = "listing"
	return nil
}

func (f *fakeGamesPlaces) IgnoreGamesFolder(path string) error {
	f.places[0].Left = slices.DeleteFunc(f.places[0].Left, func(left systems.LeftFolder) bool { return f.places[0].Path+"/"+left.Path == path })
	return nil
}

func (f *fakeGamesPlaces) SetGamesFoldersAutomatic(_ context.Context, system protocol.System, automatic bool) error {
	if system != "nes" {
		return fogcast.ErrGamesSystem
	}
	f.chosen = nil
	if !automatic {
		f.chosen = []protocol.System{system}
	}
	return nil
}

func gamesPlacesClient(t *testing.T, service any) *hostclient.Client {
	t.Helper()
	mux := http.NewServeMux()
	registerGamesPlaces(mux, service)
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

func TestGamesPlacesAreAddedListedAndRemoved(t *testing.T) {
	ctx := t.Context()
	client := gamesPlacesClient(t, &fakeGamesPlaces{})
	const drive = "/run/fogcast/usb/AAAA/My Games & more"
	if _, err := client.AddGamesPlace(ctx, drive); err != nil {
		t.Fatal(err)
	}
	list, err := client.GamesPlaces(ctx)
	if err != nil || len(list.Places) != 1 || list.Places[0].Path != drive || list.Places[0].State != "waiting" {
		t.Fatalf("places %+v %v", list, err)
	}
	if got := list.Places[0].Systems; len(got) != 1 || got[0] != (hostclient.GamesPlaceSystem{System: "nes", Path: "NES", Files: 3, RootID: "library-nes"}) {
		t.Fatalf("systems %+v", got)
	}
	status := func(err error) int {
		var failed *hostclient.HTTPStatusError
		if !errors.As(err, &failed) {
			return 0
		}
		return failed.StatusCode
	}
	if _, err := client.AddGamesPlace(ctx, ""); status(err) != http.StatusBadRequest {
		t.Errorf("a place without a folder: %v", err)
	}
	if err := client.RemoveGamesPlace(ctx, "/other"); status(err) != http.StatusNotFound {
		t.Errorf("removing another folder: %v", err)
	}
	if list, err := client.ScanGamesPlace(ctx, drive); err != nil || list.Places[0].State != "listing" {
		t.Errorf("scan: %+v %v", list, err)
	}
	if _, err := client.ScanGamesPlace(ctx, "/other"); status(err) != http.StatusNotFound {
		t.Errorf("scanning another folder: %v", err)
	}
	if list, err := client.IgnoreGamesFolder(ctx, drive+"/Mixed"); err != nil || len(list.Places[0].Left) != 0 {
		t.Errorf("ignore: %+v %v", list, err)
	}
	if list, err := client.SetGamesFoldersAutomatic(ctx, "nes", false); err != nil || !slices.Equal(list.Chosen, []string{"nes"}) {
		t.Errorf("chosen: %+v %v", list, err)
	}
	if list, err := client.SetGamesFoldersAutomatic(ctx, "nes", true); err != nil || len(list.Chosen) != 0 {
		t.Errorf("automatic: %+v %v", list, err)
	}
	if _, err := client.SetGamesFoldersAutomatic(ctx, "nope", true); status(err) != http.StatusBadRequest {
		t.Errorf("an unknown system: %v", err)
	}
	if err := client.RemoveGamesPlace(ctx, drive); err != nil {
		t.Fatal(err)
	}
	if list, err = client.GamesPlaces(ctx); err != nil || len(list.Places) != 0 {
		t.Fatalf("places %+v %v", list, err)
	}
	if _, err := gamesPlacesClient(t, struct{}{}).GamesPlaces(ctx); status(err) != http.StatusNotImplemented {
		t.Errorf("a host without places: %v", err)
	}
}
