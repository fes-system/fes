package rooms

import (
	"context"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"slices"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// fakeGamesPlaces is a kit host for the games step: folders, shares, USB
// drives, browsing and games places.
type fakeGamesPlaces struct {
	fakeFolderServices
	shares     hostclient.NetworkShares
	servers    []hostclient.ShareServer
	shareNames map[string][]string // server address -> share names
	loginFor   string              // a server that wants a name and password
	added      []string
	drives     []hostclient.USBGameDrive
	used       []string
	folders    map[string]hostclient.GamesFolderListing
	// finds is what FES finds in a place, by path, once it has been asked
	// for the places listingFor times; the scan is foundScan's then.
	finds       map[string]hostclient.GamesPlace
	foundScan   *hostclient.LibraryScanStatus
	listingFor  int
	placed      []string
	places      hostclient.GamesPlaces
	gotUsername string
	gotPassword string
	bios        hostclient.BIOSFolders
	biosShares  []string
}

func (f *fakeGamesPlaces) ListNetworkShares(context.Context) (hostclient.NetworkShares, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.shares, nil
}

func (f *fakeGamesPlaces) AddNetworkShare(_ context.Context, server, share, username, _, _ string) (hostclient.NetworkShare, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.added = append(f.added, server+"/"+share)
	sh := hostclient.NetworkShare{ID: share, Server: server, Share: share, Username: username, Path: "/run/fogcast/shares/" + share, Mounted: true}
	f.shares.Shares = append(f.shares.Shares, sh)
	return sh, nil
}

func (f *fakeGamesPlaces) FindShareServers(context.Context) ([]hostclient.ShareServer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.servers, nil
}

func (f *fakeGamesPlaces) ListShares(_ context.Context, address, username, password, _ string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if address == f.loginFor && username == "" {
		return nil, &hostclient.HTTPStatusError{StatusCode: 403, Code: "SHARE_LOGIN_FAILED"}
	}
	f.gotUsername, f.gotPassword = username, password
	return f.shareNames[address], nil
}

func (f *fakeGamesPlaces) USBGameDrives(context.Context) ([]hostclient.USBGameDrive, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.drives, nil
}

func (f *fakeGamesPlaces) UseUSBGameDrive(_ context.Context, id string) (hostclient.USBGameDrive, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.used = append(f.used, id)
	for i := range f.drives {
		if f.drives[i].ID == id {
			f.drives[i].Mounted = true
			f.drives[i].Path = "/run/fogcast/usb/" + id
			return f.drives[i], nil
		}
	}
	return hostclient.USBGameDrive{}, &hostclient.HTTPStatusError{StatusCode: 404, Code: "NOT_FOUND"}
}

func (f *fakeGamesPlaces) BrowseGamesFolder(_ context.Context, path string) (hostclient.GamesFolderListing, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	listing, ok := f.folders[path]
	if !ok {
		listing = hostclient.GamesFolderListing{Path: path}
	}
	return listing, nil
}

func (f *fakeGamesPlaces) GamesPlaces(context.Context) (hostclient.GamesPlaces, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := hostclient.GamesPlaces{Places: append([]hostclient.GamesPlace{}, f.places.Places...), Offers: f.places.Offers}
	for i, place := range out.Places {
		if place.State != "listing" {
			continue
		}
		if f.listingFor > 0 {
			f.listingFor--
			f.places.Places[i].Files += 1698
			continue
		}
		found := f.finds[place.Path]
		found.Path = place.Path
		if found.State == "" {
			found.State = "ready"
		}
		f.places.Places[i], out.Places[i] = found, found
		if f.foundScan != nil {
			f.scan = *f.foundScan
		}
	}
	return out, nil
}

func (f *fakeGamesPlaces) AddGamesPlace(_ context.Context, path string) (hostclient.GamesPlaces, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.placed = append(f.placed, path)
	f.places.Places = append([]hostclient.GamesPlace{}, append(f.places.Places, hostclient.GamesPlace{Path: path, State: "listing", Files: 1698})...)
	f.places.Offers = nil
	return hostclient.GamesPlaces{Places: append([]hostclient.GamesPlace{}, f.places.Places...)}, nil
}

func (f *fakeGamesPlaces) SharedBIOSFolders(_ context.Context, offers bool) (hostclient.BIOSFolders, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := hostclient.BIOSFolders{Folders: append([]hostclient.BIOSFolder{}, f.bios.Folders...)}
	if offers {
		out.Offers = append(out.Offers, f.bios.Offers...)
	}
	return out, nil
}

func (f *fakeGamesPlaces) ChooseBIOSFolder(_ context.Context, path string) (hostclient.BIOSFolders, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bios.Folders = append(f.bios.Folders, hostclient.BIOSFolder{Path: path, Chosen: true, State: "reading"})
	return hostclient.BIOSFolders{Folders: append([]hostclient.BIOSFolder{}, f.bios.Folders...)}, nil
}

func (f *fakeGamesPlaces) ForgetBIOSFolder(_ context.Context, path string) (hostclient.BIOSFolders, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bios.Folders = slices.DeleteFunc(f.bios.Folders, func(have hostclient.BIOSFolder) bool { return have.Path == path })
	return hostclient.BIOSFolders{Folders: append([]hostclient.BIOSFolder{}, f.bios.Folders...)}, nil
}

func (f *fakeGamesPlaces) UseBIOSShare(_ context.Context, from, share string) (hostclient.NetworkShare, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.biosShares = append(f.biosShares, from+"/"+share)
	f.bios.Offers = nil
	path := "/run/fogcast/shares/" + share
	f.bios.Folders = append(f.bios.Folders, hostclient.BIOSFolder{Path: path, State: "read"})
	sh := hostclient.NetworkShare{ID: share, Share: share, Path: path, Mounted: true}
	f.shares.Shares = append(f.shares.Shares, sh)
	return sh, nil
}

func gamesRoom(t *testing.T, svc Services) *Instance {
	t.Helper()
	r := newRoom(t, examplePack(t, "example.setup-folders"), Options{Services: svc, Setup: Setup{Step: 4, Steps: 6, ID: "folders"}})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func waitText(t *testing.T, r *Instance, want ...string) string {
	t.Helper()
	f := stepUntil(t, r, func(f Frame) bool {
		text := frameText(f)
		for _, w := range want {
			if !strings.Contains(text, w) {
				return false
			}
		}
		return true
	})
	return frameText(f)
}

// press sends one input and fails if the room does not take it.
func press(t *testing.T, r *Instance, cmd string) {
	t.Helper()
	if !r.Input(cmd) {
		t.Fatalf("room ignored %q", cmd)
	}
}

func TestSetupGamesShowsThreeWaysIn(t *testing.T) {
	svc := &fakeGamesPlaces{
		shares:  hostclient.NetworkShares{Supported: true},
		servers: []hostclient.ShareServer{{Name: "NAS", Address: "192.168.10.5"}},
		drives:  []hostclient.USBGameDrive{{ID: "stick", Label: "SANDISK", Present: true, Games: true}},
	}
	svc.scan = hostclient.LibraryScanStatus{Generation: 1, Roots: []hostclient.LibraryScanRoot{{System: "nes", State: "done", Games: 9}, {System: "spectrum", State: "done", Games: 3}}}
	feed := &setupStatusFeed{}
	feed.set(SetupStatus{GamesPage: "http://192.168.10.120:8080", GamesPagePIN: "482913"})
	r := newRoom(t, examplePack(t, "example.setup-folders"), Options{Services: svc, Setup: Setup{Step: 4, Steps: 6, ID: "folders"}, SetupStatus: feed.get})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	text := waitText(t, r, "WHERE ARE YOUR GAMES?", "NAS\n", "SANDISK\n")
	for _, want := range []string{
		"4 GAMES\n", "FROM A COMPUTER OR PHONE\n", "ON A NETWORK SHARE\n", "ON A USB DRIVE\n",
		"192.168.10.120:8080\n", "PIN\n", "482913\n", "12 games", "Has games\n", "Continue\n", "Skip for now\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}
	// The QR code is drawn: many black squares on a white plate.
	f := stepUntil(t, r, func(Frame) bool { return true })
	black := 0
	for _, op := range f.Ops {
		if op.Kind == OpRect && op.Color == (gfx.Color{A: 255}) {
			black++
		}
	}
	if black < 50 {
		t.Fatalf("QR code drew %d dark runs", black)
	}
}

func TestSetupGamesPicksAShareFolderAndShowsWhatWasFound(t *testing.T) {
	svc := &fakeGamesPlaces{
		shares:     hostclient.NetworkShares{Supported: true},
		servers:    []hostclient.ShareServer{{Name: "NAS", Address: "192.168.10.5"}},
		shareNames: map[string][]string{"192.168.10.5": {"Games"}},
		folders: map[string]hostclient.GamesFolderListing{
			"/run/fogcast/shares/Games": {Path: "/run/fogcast/shares/Games", Folders: []hostclient.GamesFolder{
				{Name: "NES", Path: "/run/fogcast/shares/Games/NES", Files: 412, Usable: 412},
				{Name: "Spectrum", Path: "/run/fogcast/shares/Games/Spectrum", Files: 220, Usable: 220},
			}},
		},
		finds: map[string]hostclient.GamesPlace{
			"/run/fogcast/shares/Games": {Files: 632, Systems: []hostclient.GamesPlaceSystem{
				{System: "nes", Path: "NES", Files: 412, RootID: "nes"},
				{System: "spectrum", Path: "Spectrum", Files: 220, RootID: "spectrum"},
			}},
		},
	}
	svc.foundScan = &hostclient.LibraryScanStatus{Generation: 2, Roots: []hostclient.LibraryScanRoot{
		{System: "nes", State: "done", Games: 412},
		{System: "spectrum", State: "done", Games: 220, Unrecognised: 3},
	}}
	r := gamesRoom(t, svc)
	waitText(t, r, "NAS\n")
	// The library as it is once FES has added the systems it finds.
	svc.mu.Lock()
	svc.settings.Libraries = []hostclient.LibraryRoot{
		{ID: "phone", System: "spectrum", Root: "/media/fat/games/Spectrum"},
		{ID: "nes", System: "nes", Root: "/run/fogcast/shares/Games/NES"},
	}
	svc.mu.Unlock()
	press(t, r, "up") // to the network share card
	if d := r.Destination(); d.Set() {
		t.Fatalf("a server should be picked by the room, got %+v", d)
	}
	press(t, r, "select")
	waitText(t, r, "SHARES ON NAS", "Games\n")
	press(t, r, "select")
	text := waitText(t, r, "PICK A FOLDER ON NAS", "NES\n", "412 files\n", "Spectrum\n")
	if !strings.Contains(text, "NAS › Games\n") || !strings.Contains(text, "SIGNED IN AS guest\n") {
		t.Fatalf("browse screen:\n%s", text)
	}
	// Down past the folders to Use this folder.
	press(t, r, "down")
	press(t, r, "down")
	press(t, r, "select")
	text = waitText(t, r, "FES FOUND 632 GAMES", "412 games  ·  NAS › Games › NES\n")
	for _, want := range []string{"Not sorted\n", "3 files FES couldn't place\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("found screen missing %q:\n%s", want, text)
		}
	}
	svc.mu.Lock()
	saved, placed := svc.savedRoots, svc.placed
	added := svc.added
	svc.mu.Unlock()
	if len(added) != 1 || added[0] != "192.168.10.5/Games" {
		t.Fatalf("added shares = %v", added)
	}
	if len(saved) != 0 || !slices.Equal(placed, []string{"/run/fogcast/shares/Games"}) {
		t.Fatalf("places = %v, saved roots = %+v", placed, saved)
	}
	// The NES core is installed in the test presentations; a system with
	// no installed core offers Get the missing systems.
	if strings.Contains(text, "Get the missing systems\n") == strings.Contains(text, "Continue\n") {
		t.Fatalf("found buttons:\n%s", text)
	}
	if d := r.Destination(); d.LauncherAction != "setup_continue" {
		t.Fatalf("focus on the found screen = %+v, want setup_continue", d)
	}
	press(t, r, "up")
	if d := r.Destination(); d.LauncherAction != "games_folders" {
		t.Fatalf("above the found buttons = %+v, want a system's folder", d)
	}
}

func TestSetupGamesAsksForALoginAndTypesItOnScreen(t *testing.T) {
	svc := &fakeGamesPlaces{
		shares:     hostclient.NetworkShares{Supported: true},
		servers:    []hostclient.ShareServer{{Name: "NAS", Address: "192.168.10.5"}},
		shareNames: map[string][]string{"192.168.10.5": {"Games"}},
		loginFor:   "192.168.10.5",
	}
	r := gamesRoom(t, svc)
	waitText(t, r, "NAS\n")
	press(t, r, "up")
	press(t, r, "select")
	text := waitText(t, r, "NAS wants a name and password")
	if !strings.Contains(text, "Network share") {
		t.Fatalf("login screen should point at the games page:\n%s", text)
	}
	press(t, r, "details") // Y: on-screen keys
	waitText(t, r, "NAME FOR NAS")
	r.Text("player")
	r.Input("text_done")
	waitText(t, r, "PASSWORD FOR NAS")
	r.Text(" secret ")
	text = waitText(t, r, "••••••••")
	if strings.Contains(text, "secret") {
		t.Fatalf("password shown in clear:\n%s", text)
	}
	r.Input("text_done")
	waitText(t, r, "SHARES ON NAS", "Games\n", "SIGNED IN AS player\n")
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.gotUsername != "player" || svc.gotPassword != " secret " {
		t.Fatalf("listed shares as %q with password %q", svc.gotUsername, svc.gotPassword)
	}
}

func TestSetupGamesOpensAUSBDrive(t *testing.T) {
	svc := &fakeGamesPlaces{
		shares: hostclient.NetworkShares{Supported: false},
		drives: []hostclient.USBGameDrive{{ID: "stick", Label: "SANDISK", Present: true}},
	}
	r := gamesRoom(t, svc)
	// A card without FUSE says that shares need a newer card. Drives and
	// shares are looked up separately, so either can show first.
	waitText(t, r, "SANDISK\n", "can't open network shares yet")
	// Without shares there is no server address to type.
	if r.Input("details") {
		t.Fatal("Y opened the address keys on a card that can't open shares")
	}
	press(t, r, "up") // the share card has nothing to pick: straight to USB
	press(t, r, "select")
	waitText(t, r, "PICK A FOLDER ON SANDISK", "ON THIS DRIVE\n")
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.used) != 1 || svc.used[0] != "stick" {
		t.Fatalf("used drives = %v", svc.used)
	}
}

func TestSetupGamesWithoutAKitHostStillCarriesOn(t *testing.T) {
	r := gamesRoom(t, &fakeServices{})
	text := waitText(t, r, "WHERE ARE YOUR GAMES?", "Skip for now\n")
	if !strings.Contains(text, "Network shares open on a kit") {
		t.Fatalf("no-host share card:\n%s", text)
	}
	if d := r.Destination(); d.LauncherAction != "setup_continue" {
		t.Fatalf("destination = %+v, want setup_continue", d)
	}
}

// The folder's own card stays a choice when USB drives can't be listed.
func TestGamesScreenKeepsTheCardWithoutUSBDrives(t *testing.T) {
	status := func() SetupStatus {
		return SetupStatus{ReplaceID: "psx", ReplaceSystem: "psx", ReplaceRoot: "/media/fat/games/psx"}
	}
	r := newRoom(t, examplePack(t, "example.setup-folders"), Options{Services: &fakeServices{}, SetupStatus: status})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	waitText(t, r, "A NEW FOLDER FOR", "USB drives for games work on a kit.", "THIS FES'S CARD")
}

// Settings › Games folders › Change folder: the picked folder takes the
// place of that games folder, for the same system, and the room goes back.
func TestGamesScreenChangesOneFolder(t *testing.T) {
	svc := &fakeGamesPlaces{
		drives: []hostclient.USBGameDrive{{ID: "u1", Label: "GAMES", Present: true}},
		folders: map[string]hostclient.GamesFolderListing{
			"/run/fogcast/usb/u1":     {Path: "/run/fogcast/usb/u1", Folders: []hostclient.GamesFolder{{Name: "PSX", Path: "/run/fogcast/usb/u1/PSX", Files: 9, Usable: 9}}},
			"/run/fogcast/usb/u1/PSX": {Path: "/run/fogcast/usb/u1/PSX"},
		},
	}
	svc.settings.Libraries = []hostclient.LibraryRoot{
		{ID: "nes", System: "nes", Root: "/media/fat/games/NES"},
		{ID: "psx", System: "psx", Root: "/media/fat/games/psx"},
	}
	status := func() SetupStatus {
		return SetupStatus{ReplaceID: "psx", ReplaceSystem: "psx", ReplaceRoot: "/media/fat/games/psx"}
	}
	r := newRoom(t, examplePack(t, "example.setup-folders"), Options{Services: svc, SetupStatus: status})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	waitText(t, r, "A NEW FOLDER FOR", "THIS FES'S CARD", "GAMES\n")
	// The drive card: this FES's card first, then the USB drive.
	press(t, r, "up")
	press(t, r, "down")
	press(t, r, "select")
	waitText(t, r, "9 files\n")
	press(t, r, "select") // into PSX
	waitText(t, r, "This folder is empty.\n")
	press(t, r, "down") // past Up one level
	press(t, r, "select")
	stepUntil(t, r, func(Frame) bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.savedRoots) == 1
	})
	svc.mu.Lock()
	saved := svc.savedRoots[0]
	placed := svc.placed
	svc.mu.Unlock()
	if len(saved) != 2 || saved[0].Root != "/media/fat/games/NES" || saved[1].ID != "psx" || saved[1].System != "psx" || saved[1].Root != "/run/fogcast/usb/u1/PSX" {
		t.Fatalf("saved = %+v", saved)
	}
	if len(placed) != 0 {
		t.Fatalf("a changed folder is no new place, got %v", placed)
	}
	stepUntil(t, r, func(Frame) bool {
		for _, a := range r.TakeActions() {
			if a.Kind == ActionBack {
				return true
			}
		}
		return false
	})
}

func TestSetupGamesNamesASystemByItsFamily(t *testing.T) {
	svc := &fakeGamesPlaces{
		shares: hostclient.NetworkShares{Supported: false},
		drives: []hostclient.USBGameDrive{{ID: "stick", Label: "SANDISK", Present: true}},
		finds: map[string]hostclient.GamesPlace{
			"/run/fogcast/usb/stick": {Files: 5, Systems: []hostclient.GamesPlaceSystem{{System: "zx81", Path: "ZX81", Files: 5}}},
		},
	}
	svc.foundScan = &hostclient.LibraryScanStatus{Generation: 2, Roots: []hostclient.LibraryScanRoot{{System: "zx81", State: "done", Games: 5}}}
	// No ZX81 is installed yet (games come before systems), so the name
	// comes from the catalog, which lists the TS1000 first; both are the
	// ZX81 family.
	cat := &fakeCatalogSvc{snap: CatalogSnapshot{Cores: []CatalogCoreItem{
		{SourceID: "official", CoreID: "fes.ts1000", System: "zx81", FamilyID: "zx81", FamilyLabel: "Sinclair ZX81", Label: "Timex Sinclair 1000", CoreClass: "computer", Status: "ready"},
		{SourceID: "official", CoreID: "fes.zx81", System: "zx81", FamilyID: "zx81", FamilyLabel: "Sinclair ZX81", Label: "Sinclair ZX81", CoreClass: "computer", Status: "ready"},
	}}}
	r := newRoom(t, examplePack(t, "example.setup-folders"), Options{Services: svc, Catalog: cat, Setup: Setup{Step: 4, Steps: 6, ID: "folders"},
		CorePresentations: func() []corecatalog.CoreV2 { return nil }})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	waitText(t, r, "SANDISK\n")
	press(t, r, "up")
	press(t, r, "select")
	waitText(t, r, "PICK A FOLDER ON SANDISK", "This folder is empty.")
	press(t, r, "down") // to Use this folder
	press(t, r, "select")
	text := waitText(t, r, "FES FOUND", "Sinclair ZX81")
	if strings.Contains(text, "Timex") {
		t.Fatalf("found screen names the ZX81 by one model:\n%s", text)
	}
}

// A disc of PC Engine CD keeps that name, and says whether the PC Engine core
// that plays it is there: in the catalog to get, or installed.
func TestSetupGamesKnowsTheCoreThatPlaysADisc(t *testing.T) {
	pce := corecatalog.CoreV2{CoreID: "mister.fes-pce", System: "pce", FamilyID: "pce", Label: "PC Engine",
		MediaProfile: corecatalog.MediaProfileV2{Extensions: []string{".pce", ".sgx"}}, Presentation: &corecatalog.PresentationV2{FamilyLabel: "PC Engine"}}
	for name, tc := range map[string]struct {
		installed []corecatalog.CoreV2
		chip      string
	}{
		"to get":    {nil, "Needs the core"},
		"installed": {[]corecatalog.CoreV2{pce}, "Ready"},
	} {
		t.Run(name, func(t *testing.T) {
			svc := &fakeGamesPlaces{
				shares: hostclient.NetworkShares{Supported: false},
				drives: []hostclient.USBGameDrive{{ID: "stick", Label: "SANDISK", Present: true}},
				finds: map[string]hostclient.GamesPlace{
					"/run/fogcast/usb/stick": {Files: 5, Systems: []hostclient.GamesPlaceSystem{{System: "pcecd", Path: "PC Engine CD", Files: 5}}},
				},
			}
			svc.foundScan = &hostclient.LibraryScanStatus{Generation: 2, Roots: []hostclient.LibraryScanRoot{{System: "pcecd", State: "done", Games: 5}}}
			cat := &fakeCatalogSvc{snap: CatalogSnapshot{Cores: []CatalogCoreItem{
				{SourceID: "official", CoreID: pce.CoreID, System: "pce", Extensions: pce.MediaProfile.Extensions, FamilyID: "pce", FamilyLabel: "PC Engine", Label: "PC Engine", CoreClass: "console", Status: "ready"},
			}}}
			r := newRoom(t, examplePack(t, "example.setup-folders"), Options{Services: svc, Catalog: cat, Setup: Setup{Step: 4, Steps: 6, ID: "folders"},
				CorePresentations: func() []corecatalog.CoreV2 { return tc.installed }})
			if err := r.Load(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(r.Close)
			waitText(t, r, "SANDISK\n")
			press(t, r, "up")
			press(t, r, "select")
			waitText(t, r, "PICK A FOLDER ON SANDISK", "This folder is empty.")
			press(t, r, "down") // to Use this folder
			press(t, r, "select")
			waitText(t, r, "FES FOUND", "PC Engine CD", tc.chip)
		})
	}
}

// A big folder shows how many files FES has seen. B goes back to the cards
// while FES carries on, and the button there returns to the progress.
func TestSetupGamesFollowsABigFolderAndLeavesItRunning(t *testing.T) {
	const share = "/run/fogcast/shares/NES"
	svc := &fakeGamesPlaces{
		shares:     hostclient.NetworkShares{Supported: true},
		servers:    []hostclient.ShareServer{{Name: "NAS", Address: "192.168.10.5"}},
		shareNames: map[string][]string{"192.168.10.5": {"NES"}},
		listingFor: 1 << 20,
		finds:      map[string]hostclient.GamesPlace{share: {Files: 9000, Systems: []hostclient.GamesPlaceSystem{{System: "nes", Files: 9000}}}},
		foundScan:  &hostclient.LibraryScanStatus{Generation: 2, Roots: []hostclient.LibraryScanRoot{{System: "nes", State: "done", Games: 9000}}},
	}
	svc.scan = hostclient.LibraryScanStatus{Generation: 1, Roots: []hostclient.LibraryScanRoot{{System: "nes", State: "done", Games: 3}}}
	r := gamesRoom(t, svc)
	waitText(t, r, "NAS\n")
	press(t, r, "up")
	press(t, r, "select")
	waitText(t, r, "SHARES ON NAS", "NES\n")
	press(t, r, "select")
	waitText(t, r, "PICK A FOLDER ON NAS")
	press(t, r, "select") // Use this folder
	waitText(t, r, "LOOKING THROUGH YOUR GAMES", "Finding the systems in NAS › NES…", "1,698 files so far", "Continue\n")
	waitText(t, r, "3,396 files so far")
	press(t, r, "back")
	waitText(t, r, "WHERE ARE YOUR GAMES?")
	press(t, r, "down") // past the share just added
	press(t, r, "down")
	press(t, r, "select") // Continue
	waitText(t, r, "LOOKING THROUGH YOUR GAMES")
	svc.mu.Lock()
	svc.listingFor = 0
	svc.mu.Unlock()
	waitText(t, r, "FES FOUND 9,000 GAMES")
}

// Folders picked one at a time that sit in one folder: the cards offer
// that folder as a place.
func TestSetupGamesOffersTheWholeFolder(t *testing.T) {
	const share = "/run/fogcast/shares/a"
	svc := &fakeGamesPlaces{
		shares: hostclient.NetworkShares{Supported: true, Shares: []hostclient.NetworkShare{{ID: "a", Server: "192.168.10.5", Share: "Games", Path: share, Mounted: true}}},
		places: hostclient.GamesPlaces{Offers: []string{share}},
	}
	r := gamesRoom(t, svc)
	waitText(t, r, "Use all of 192.168.10.5 › Games\n")
	for range 3 {
		r.Input("right")
	}
	press(t, r, "select")
	stepUntil(t, r, func(Frame) bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return slices.Equal(svc.placed, []string{share})
	})
	text := waitText(t, r, "There are no game files in", "WHERE ARE YOUR GAMES?")
	if strings.Contains(text, "Use all of") {
		t.Fatalf("still offered:\n%s", text)
	}
}

// A share that stops answering part way keeps what FES found, and says so.
func TestSetupGamesSaysThatAPlaceStoppedAnswering(t *testing.T) {
	svc := &fakeGamesPlaces{
		shares: hostclient.NetworkShares{Supported: false},
		drives: []hostclient.USBGameDrive{{ID: "stick", Label: "SANDISK", Present: true}},
		finds: map[string]hostclient.GamesPlace{
			"/run/fogcast/usb/stick": {State: "offline", Files: 5, Systems: []hostclient.GamesPlaceSystem{{System: "nes", Path: "NES", Files: 5}}},
		},
		foundScan: &hostclient.LibraryScanStatus{Generation: 2, Roots: []hostclient.LibraryScanRoot{{System: "nes", State: "done", Games: 5}}},
	}
	r := gamesRoom(t, svc)
	waitText(t, r, "SANDISK\n")
	press(t, r, "up")
	press(t, r, "select")
	waitText(t, r, "PICK A FOLDER ON SANDISK", "This folder is empty.")
	press(t, r, "down")
	press(t, r, "select")
	text := waitText(t, r, "FES FOUND 5 GAMES")
	if flat := strings.Join(strings.Fields(text), " "); !strings.Contains(flat, "SANDISK stopped answering part way; FES goes on when it is back.") {
		t.Fatalf("found screen:\n%s", text)
	}
}

// Every card heading on the games step shows whole, in every theme and
// at every usual size: a heading too long for its card's bar is cut short
// for the card, never drawn past its edge.
// A folder FES has no system for says so in the list, and Use this folder
// says what it held; one with some games says what was left out.
func TestSetupGamesSaysWhatItCannotUse(t *testing.T) {
	const share = "/run/fogcast/shares/Games"
	svc := &fakeGamesPlaces{
		shares:     hostclient.NetworkShares{Supported: true},
		servers:    []hostclient.ShareServer{{Name: "NAS", Address: "192.168.10.5"}},
		shareNames: map[string][]string{"192.168.10.5": {"Games"}},
		folders: map[string]hostclient.GamesFolderListing{
			share: {Path: share, Folders: []hostclient.GamesFolder{
				{Name: "Amiga", Path: share + "/Amiga", Files: 3696},
				{Name: "Mixed", Path: share + "/Mixed", Files: 52, Usable: 40},
			}},
			share + "/Amiga": {Path: share + "/Amiga", Files: 3696},
		},
		finds: map[string]hostclient.GamesPlace{
			share + "/Amiga": {Files: 3696, Left: []hostclient.GamesPlaceLeft{{Path: "", Files: 3696, Types: []string{".zip", ".adf", ".adz"}}}},
			share: {Files: 3748, Systems: []hostclient.GamesPlaceSystem{{System: "nes", Path: "Mixed", Files: 40}},
				Left:   []hostclient.GamesPlaceLeft{{Path: "Amiga", Files: 3696, Types: []string{".zip", ".adf", ".adz"}}, {Path: "NES", System: "nes", Files: 12, Types: []string{".7z"}}},
				NoCore: []hostclient.GamesPlaceNoCore{{Path: "PS3", Name: "PlayStation 3"}}},
		},
	}
	svc.foundScan = &hostclient.LibraryScanStatus{Generation: 2, Roots: []hostclient.LibraryScanRoot{{System: "nes", State: "done", Games: 40}}}
	r := gamesRoom(t, svc)
	waitText(t, r, "NAS\n")
	press(t, r, "up")
	press(t, r, "select")
	waitText(t, r, "SHARES ON NAS", "Games\n")
	press(t, r, "select")
	waitText(t, r, "3,696 files  ·  FES can't sort these\n", "52 files  ·  FES can sort 40\n")
	press(t, r, "select")
	waitText(t, r, "No folders here, 3,696 files.")
	press(t, r, "down")
	press(t, r, "select")
	text := waitText(t, r, "No games added:")
	if flat := strings.Join(strings.Fields(text), " "); !strings.Contains(flat, "FES can't tell the system of 3,696 files (.zip, .adf, .adz) in NAS › Games › Amiga.") ||
		!strings.Contains(flat, "ZIPs need a folder named for a system FES knows, like NES.") {
		t.Fatalf("folder with no games:\n%s", text)
	}
	press(t, r, "back")
	waitText(t, r, "52 files")
	press(t, r, "down")
	press(t, r, "down")
	press(t, r, "select")
	text = waitText(t, r, "FES FOUND 40 GAMES")
	if flat := strings.Join(strings.Fields(text), " "); !strings.Contains(flat, "FES left out 3,696 files (.zip, .adf, .adz) in NAS › Games: it can't tell their system. FES can't read .7z files for") ||
		!strings.Contains(flat, "FES has no core yet for PlayStation 3.") {
		t.Fatalf("found screen:\n%s", text)
	}
}

func TestSetupGamesCardHeadingsFit(t *testing.T) {
	for _, th := range []theme.Theme{theme.Default(), theme.Paper(), theme.Arcade(), theme.Night(), theme.Retro()} {
		for _, size := range [][2]int{{640, 480}, {768, 432}, {1024, 600}, {1280, 720}, {1920, 1080}} {
			svc := &fakeGamesPlaces{shares: hostclient.NetworkShares{Supported: true}}
			feed := &setupStatusFeed{}
			feed.set(SetupStatus{GamesPage: "http://192.168.10.120:8080", GamesPagePIN: "482913"})
			r := newRoom(t, examplePack(t, "example.setup-folders"), Options{Width: size[0], Height: size[1], Theme: th,
				Services: svc, Setup: Setup{Step: 4, Steps: 6, ID: "folders"}, SetupStatus: feed.get})
			if err := r.Load(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(r.Close)
			f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "ON A NETWORK SHARE") })
			found := false
			for _, op := range f.Ops {
				if op.Text != "FROM A COMPUTER OR PHONE" && op.Text != "COMPUTER OR PHONE" {
					continue
				}
				found = true
				// The heading's bar: the narrowest flat rect under its start.
				var bar *Op
				for i := range f.Ops {
					c := &f.Ops[i]
					if c.Kind == OpRect && c.X <= op.X && c.Y <= op.Y && op.Y < c.Y+c.H && c.H < 40 && (bar == nil || c.W < bar.W) {
						bar = c
					}
				}
				if bar == nil {
					t.Fatalf("%s at %dx%d: no bar under %q", th.Name, size[0], size[1], op.Text)
				}
				if w := float32(gfx.MeasureTextWeight(op.Text, op.Size, op.Face)); op.X+w > bar.X+bar.W {
					t.Errorf("%s at %dx%d: %q runs %.0f px past its bar", th.Name, size[0], size[1], op.Text, op.X+w-bar.X-bar.W)
				}
				// The hint beside the code is whole: its lines read the full
				// sentence, with nothing cut off.
				const fullHint = "Scan, or open the address below"
				var hintLines []string
				hintX := float32(-1)
				for _, op := range f.Ops {
					text := strings.TrimSuffix(op.Text, "...")
					if op.Kind != OpText || len(text) < 3 || !strings.Contains(fullHint, text) || (hintX >= 0 && op.X != hintX) {
						continue
					}
					if hintX < 0 && !strings.HasPrefix(fullHint, text) {
						continue
					}
					hintX = op.X
					hintLines = append(hintLines, op.Text)
				}
				if got := strings.Join(hintLines, " "); got != fullHint {
					t.Errorf("%s at %dx%d: hint reads %q", th.Name, size[0], size[1], got)
				}
				// The hint beside the code stays inside the card too.
				for _, hint := range f.Ops {
					if hint.Kind != OpText || !strings.Contains("Scan, or open the address below", hint.Text) || len(hint.Text) < 3 {
						continue
					}
					if w := float32(gfx.MeasureTextWeight(hint.Text, hint.Size, hint.Face)); hint.X+w > bar.X+bar.W {
						t.Errorf("%s at %dx%d: %q runs %.0f px past its card", th.Name, size[0], size[1], hint.Text, hint.X+w-bar.X-bar.W)
					}
				}
			}
			if !found {
				t.Errorf("%s at %dx%d: no heading for the games page card", th.Name, size[0], size[1])
			}
		}
	}
}

// A BIOS folder away from the games: the Found screen's BIOS files opens the
// BIOS screen, which offers the server's BIOS share and picks any folder.
func TestSetupGamesPicksABIOSFolder(t *testing.T) {
	svc := &fakeGamesPlaces{
		shares: hostclient.NetworkShares{Supported: true, Shares: []hostclient.NetworkShare{
			{ID: "games", Server: "192.168.10.5", Share: "Games", Path: "/run/fogcast/shares/games", Mounted: true},
		}},
		folders: map[string]hostclient.GamesFolderListing{
			"/run/fogcast/shares/games": {Path: "/run/fogcast/shares/games", Folders: []hostclient.GamesFolder{
				{Name: "Firmware", Path: "/run/fogcast/shares/games/Firmware", Folders: 3},
			}},
		},
		bios: hostclient.BIOSFolders{Offers: []hostclient.BIOSShareOffer{{From: "games", Server: "192.168.10.5", Share: "BIOS"}}},
	}
	svc.scan = hostclient.LibraryScanStatus{Generation: 1, Roots: []hostclient.LibraryScanRoot{{System: "nes", State: "done", Games: 9}}}
	r := gamesRoom(t, svc)
	waitText(t, r, "WHERE ARE YOUR GAMES?", "Continue\n")
	press(t, r, "select") // Continue: the Found screen
	waitText(t, r, "FES FOUND 9 GAMES", "BIOS files\n")
	for range 3 {
		r.Input("right")
	}
	press(t, r, "select")
	text := waitText(t, r, "BIOS FILES", "Use 192.168.10.5 › BIOS\n", "Pick a folder\n")
	if !strings.Contains(text, "a folder named BIOS beside your games") {
		t.Fatalf("the BIOS screen doesn't say where FES looks by itself:\n%s", text)
	}
	// The offer is the first row.
	press(t, r, "up")
	press(t, r, "select")
	waitText(t, r, "FES reads it", "Found\n")
	svc.mu.Lock()
	used := slices.Clone(svc.biosShares)
	svc.mu.Unlock()
	if !slices.Equal(used, []string{"games/BIOS"}) {
		t.Fatalf("opened %v", used)
	}
	// Pick a folder: the games share's Firmware folder.
	press(t, r, "down")
	press(t, r, "select")
	waitText(t, r, "WHERE ARE YOUR BIOS FILES?", "Games\n", "THIS FES'S CARD")
	press(t, r, "select") // the share card's first item
	waitText(t, r, "Firmware\n", "Use this folder for BIOS files\n")
	press(t, r, "select") // into Firmware
	press(t, r, "down")
	press(t, r, "select") // Use this folder for BIOS files
	text = waitText(t, r, "BIOS FILES", "You picked it\n")
	if !strings.Contains(text, "FES reads BIOS files from") {
		t.Fatalf("no word of the folder picked:\n%s", text)
	}
	svc.mu.Lock()
	chosen := slices.Clone(svc.bios.Folders)
	svc.mu.Unlock()
	if len(chosen) != 2 || chosen[1].Path != "/run/fogcast/shares/games/Firmware" || !chosen[1].Chosen {
		t.Fatalf("chosen %+v", chosen)
	}
	// X takes a picked folder out again.
	press(t, r, "sort")
	stepUntil(t, r, func(Frame) bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.bios.Folders) == 1
	})
	press(t, r, "back")
	waitText(t, r, "FES FOUND 9 GAMES")
}

// Settings › Firmware opens the room as the BIOS picker alone: Done and B
// leave it.
func TestBIOSPickerAlone(t *testing.T) {
	svc := &fakeGamesPlaces{bios: hostclient.BIOSFolders{Folders: []hostclient.BIOSFolder{{Path: "/media/fat/BIOS", State: "read"}}}}
	feed := &setupStatusFeed{}
	feed.set(SetupStatus{Pick: "bios"})
	r := newRoom(t, examplePack(t, "example.setup-folders"), Options{Services: svc, SetupStatus: feed.get})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	// The focus stays on Pick a folder when the folder rows arrive above it.
	waitText(t, r, "BIOS FILES", "Found\n", "Pick a folder\n", "Done\n")
	press(t, r, "right")
	if d := r.Destination(); d.LauncherAction != "games_places_done" {
		t.Fatalf("Done = %+v", d)
	}
	if r.Input("back") {
		t.Fatal("B should leave the picker to the launcher")
	}
}
