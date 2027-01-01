package tenfoot

import (
	"context"
	"errors"
	"image"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

const roomCoverWorkers = 4

// RoomSnapshot is the frame-loop readable copy of the open room.
type RoomSnapshot struct {
	Open   bool
	ID     string
	Title  string
	Frame  rooms.Frame
	Images map[string]*image.RGBA
	Err    string
	// Starting shows the launcher's startup screen while a fresh VM is pending.
	Starting bool
	// CachedGames counts the host library entries the room has read.
	CachedGames int
	// Setup is a first-run setup step, which shows no library.
	Setup bool
	// OffsetX/OffsetY translate room coordinates (0,0 = top-left of the
	// safe content area) into window pixels.
	OffsetX, OffsetY int
	Width, Height    int
	Destination      rooms.Destination
	Choice           RoomChoiceSnapshot
	// Parents is the nested-room stack under the current room (root first).
	// Return-from-play must keep this stack; Back still pops one parent.
	Parents []string
	// ReducedMotion is the launcher preference currently exposed to the script.
	ReducedMotion bool
	// DuringPlay means the room owns local navigation while the core runs.
	DuringPlay   bool
	CoreSettings bool
	Notice       string
	// NoPanel is a room that draws its own copy and actions, with no FES
	// destination panel.
	NoPanel bool
	// WaitAck acknowledges a Confirm held while its item is Checking.
	WaitAck bool
	// Answer is what the launcher says back to the last press.
	Answer string
	// ErrHome means the failed room is the root Home, so Back reopens Home.
	ErrHome bool
	// HomeRetry is the 1-based automatic Home reopen waiting, or 0.
	HomeRetry int
}

// roomServices adapts the host client for room scripts.
type roomServices struct {
	ndsCards bool
	client   *Client
}

var (
	_ rooms.WindowedServices   = roomServices{}
	_ rooms.ReleaseServices    = roomServices{}
	_ rooms.FolderScanServices = roomServices{}
)

var errNoHostClient = errors.New("no host connection")

// connected is false without a host client: the room's library calls then
// answer with an error.
func (s roomServices) connected() bool { return s.client != nil && s.client.Client != nil }

func (s roomServices) QueryWindow(ctx context.Context, q rooms.GameWindowQuery) (rooms.GameWindowPage, error) {
	if !s.connected() {
		return rooms.GameWindowPage{}, errNoHostClient
	}
	query := q.Query
	query.Limit = q.Limit
	if strings.TrimSpace(query.Availability) == "" {
		query.Availability = "all"
	}
	page, err := s.client.ListGamesWindow(ctx, hostclient.GameWindowQuery{
		Query:         query,
		Offset:        q.Offset,
		Letter:        q.Letter,
		Around:        q.Around,
		FavoritesOnly: q.FavoritesOnly,
		PlayedOnly:    q.PlayedOnly,
		Grouped:       !q.Editions,
		ByGame:        q.ByGame,
		HiddenOn:      q.HiddenOn,
		ShowHidden:    q.ShowHidden,
	})
	if err != nil {
		return rooms.GameWindowPage{}, err
	}
	return rooms.GameWindowPage{
		Games:         page.Games,
		Total:         page.Total,
		Offset:        page.Offset,
		LetterOffsets: page.LetterOffsets,
		ArcadeSets:    page.ArcadeSets,
		Hidden:        page.Hidden,
	}, nil
}

func (s roomServices) GameReleases(ctx context.Context, gameKey string) ([]hostclient.Game, error) {
	if !s.connected() {
		return nil, errNoHostClient
	}
	if s.ndsCards {
		return s.client.GameReleasesWithNDSCards(ctx, gameKey)
	}
	return s.client.GameReleases(ctx, gameKey)
}

func (s roomServices) SetFavorite(ctx context.Context, gameID string, favorite bool) error {
	if !s.connected() {
		return errNoHostClient
	}
	return s.client.SetFavorite(ctx, gameID, favorite)
}

func (s roomServices) SetHidden(ctx context.Context, gameID, coreID string, hidden bool) error {
	if !s.connected() {
		return errNoHostClient
	}
	return s.client.SetHidden(ctx, gameID, coreID, hidden)
}

func (s roomServices) QueryGames(ctx context.Context, q hostclient.GameListQuery, max int) ([]hostclient.Game, bool, error) {
	if !s.connected() {
		return nil, false, errNoHostClient
	}
	if q.HomeFamily {
		if max <= 0 {
			return nil, false, errors.New("Home family query requires a positive limit")
		}
		if !slices.Equal(q.Platforms, []string{"fpga"}) || len(q.CoreIDs) == 0 || q.Collection != "" {
			return nil, false, errors.New("Home family query requires FPGA core IDs and no collection")
		}
		q.HomeFamily = false
		q.CoreEntryKind = "machine"
		machines, more, err := s.queryGamesPages(ctx, q, max)
		if err != nil {
			return nil, false, err
		}
		if more {
			return nil, true, errors.New("too many machine entries to determine readiness")
		}
		remaining := max - len(machines)
		q.CoreEntryKind = "title"
		if remaining == 0 {
			// Find whether any titles exist without exceeding the returned budget.
			titles, _, err := s.queryGamesPages(ctx, q, 1)
			return machines, len(titles) > 0, err
		}
		titles, more, err := s.queryGamesPages(ctx, q, remaining)
		if err != nil {
			return nil, false, err
		}
		return append(machines, titles...), more, nil
	}
	return s.queryGamesPages(ctx, q, max)
}

func (s roomServices) queryGamesPages(ctx context.Context, q hostclient.GameListQuery, max int) ([]hostclient.Game, bool, error) {
	if q.Limit <= 0 || q.Limit > defaultPageLimit {
		q.Limit = defaultPageLimit
	}
	if max > 0 && q.Limit > max {
		q.Limit = max
	}
	// Rooms classify offline and missing-media rows. Other ListGames callers
	// keep the ready-only default by leaving Availability empty.
	if strings.TrimSpace(q.Availability) == "" {
		q.Availability = "all"
	}
	var out []hostclient.Game
	var next string
	for {
		page, cursor, err := s.client.ListGames(ctx, q)
		if err != nil {
			return nil, false, err
		}
		next = cursor
		out = append(out, page...)
		if next == "" || len(page) == 0 || (max > 0 && len(out) >= max) {
			break
		}
		q.Cursor = next
	}
	if max > 0 && len(out) > max {
		out = out[:max]
		return out, true, nil
	}
	return out, next != "", nil
}

func (s roomServices) Platforms(ctx context.Context) ([]hostclient.Platform, error) {
	if !s.connected() {
		return nil, errNoHostClient
	}
	return s.client.Platforms(ctx)
}

func (s roomServices) Collections(ctx context.Context) ([]hostclient.Collection, error) {
	if !s.connected() {
		return nil, errNoHostClient
	}
	return s.client.Collections(ctx)
}

func (s roomServices) Game(ctx context.Context, id string) (hostclient.Game, error) {
	if !s.connected() {
		return hostclient.Game{}, errNoHostClient
	}
	return s.client.Game(ctx, id)
}

func (s roomServices) hostFolderAPIAllowed() bool {
	return s.connected() && !s.client.paired
}

func (s roomServices) LibrarySettings(ctx context.Context) (hostclient.LibrarySettings, error) {
	if !s.hostFolderAPIAllowed() {
		return hostclient.LibrarySettings{}, errNoHostClient
	}
	return s.client.LibrarySettings(ctx)
}

func (s roomServices) SaveLibraryRoots(ctx context.Context, roots []hostclient.LibraryRoot) (hostclient.LibrarySettings, error) {
	if !s.hostFolderAPIAllowed() {
		return hostclient.LibrarySettings{}, errNoHostClient
	}
	cp := append([]hostclient.LibraryRoot(nil), roots...)
	if cp == nil {
		cp = []hostclient.LibraryRoot{}
	}
	// Folders on a network share can take minutes to scan: the games
	// screen follows the scan's progress rather than wait for it here.
	return s.client.PatchLibrarySettings(ctx, hostclient.LibrarySettingsPatch{Libraries: &cp, ScanInBackground: true})
}

func (s roomServices) LibrarySuggestions(ctx context.Context) ([]hostclient.LibraryFolderSuggestion, error) {
	if !s.hostFolderAPIAllowed() {
		return nil, errNoHostClient
	}
	return s.client.LibrarySuggestions(ctx, "")
}

func (s roomServices) StartLibraryScan(ctx context.Context) (hostclient.LibraryScanStatus, error) {
	if !s.hostFolderAPIAllowed() {
		return hostclient.LibraryScanStatus{}, errNoHostClient
	}
	return s.client.StartLibraryScan(ctx)
}

func (s roomServices) LibraryScanStatus(ctx context.Context) (hostclient.LibraryScanStatus, error) {
	if !s.hostFolderAPIAllowed() {
		return hostclient.LibraryScanStatus{}, errNoHostClient
	}
	return s.client.LibraryScanStatus(ctx)
}

var _ rooms.GamesPlaceServices = roomServices{}

func (s roomServices) ListNetworkShares(ctx context.Context) (hostclient.NetworkShares, error) {
	if !s.hostFolderAPIAllowed() {
		return hostclient.NetworkShares{}, errNoHostClient
	}
	return s.client.ListNetworkShares(ctx)
}

func (s roomServices) AddNetworkShare(ctx context.Context, server, share, username, password, domain string) (hostclient.NetworkShare, error) {
	if !s.hostFolderAPIAllowed() {
		return hostclient.NetworkShare{}, errNoHostClient
	}
	return s.client.AddNetworkShare(ctx, server, share, username, password, domain)
}

func (s roomServices) FindShareServers(ctx context.Context) ([]hostclient.ShareServer, error) {
	if !s.hostFolderAPIAllowed() {
		return nil, errNoHostClient
	}
	return s.client.FindShareServers(ctx)
}

func (s roomServices) ListShares(ctx context.Context, address, username, password, domain string) ([]string, error) {
	if !s.hostFolderAPIAllowed() {
		return nil, errNoHostClient
	}
	return s.client.ListShares(ctx, address, username, password, domain)
}

func (s roomServices) USBGameDrives(ctx context.Context) ([]hostclient.USBGameDrive, error) {
	if !s.hostFolderAPIAllowed() {
		return nil, errNoHostClient
	}
	return s.client.USBGameDrives(ctx)
}

func (s roomServices) UseUSBGameDrive(ctx context.Context, id string) (hostclient.USBGameDrive, error) {
	if !s.hostFolderAPIAllowed() {
		return hostclient.USBGameDrive{}, errNoHostClient
	}
	return s.client.UseUSBGameDrive(ctx, id)
}

func (s roomServices) BrowseGamesFolder(ctx context.Context, path string) (hostclient.GamesFolderListing, error) {
	if !s.hostFolderAPIAllowed() {
		return hostclient.GamesFolderListing{}, errNoHostClient
	}
	return s.client.BrowseGamesFolder(ctx, path)
}

func (s roomServices) GamesPlaces(ctx context.Context) (hostclient.GamesPlaces, error) {
	if !s.hostFolderAPIAllowed() {
		return hostclient.GamesPlaces{}, errNoHostClient
	}
	return s.client.GamesPlaces(ctx)
}

func (s roomServices) AddGamesPlace(ctx context.Context, path string) (hostclient.GamesPlaces, error) {
	if !s.hostFolderAPIAllowed() {
		return hostclient.GamesPlaces{}, errNoHostClient
	}
	return s.client.AddGamesPlace(ctx, path)
}

func (s roomServices) SharedBIOSFolders(ctx context.Context, offers bool) (hostclient.BIOSFolders, error) {
	if !s.hostFolderAPIAllowed() {
		return hostclient.BIOSFolders{}, errNoHostClient
	}
	return s.client.SharedBIOSFolders(ctx, offers)
}

func (s roomServices) ChooseBIOSFolder(ctx context.Context, path string) (hostclient.BIOSFolders, error) {
	if !s.hostFolderAPIAllowed() {
		return hostclient.BIOSFolders{}, errNoHostClient
	}
	return s.client.ChooseBIOSFolder(ctx, path)
}

func (s roomServices) ForgetBIOSFolder(ctx context.Context, path string) (hostclient.BIOSFolders, error) {
	if !s.hostFolderAPIAllowed() {
		return hostclient.BIOSFolders{}, errNoHostClient
	}
	return s.client.ForgetBIOSFolder(ctx, path)
}

func (s roomServices) UseBIOSShare(ctx context.Context, from, share string) (hostclient.NetworkShare, error) {
	if !s.hostFolderAPIAllowed() {
		return hostclient.NetworkShare{}, errNoHostClient
	}
	return s.client.UseBIOSShare(ctx, from, share)
}
