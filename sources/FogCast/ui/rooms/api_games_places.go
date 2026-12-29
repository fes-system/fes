package rooms

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	lua "github.com/yuin/gopher-lua"
)

// GamesPlaceServices is what the games screen needs from the host beyond
// the folder calls: the network shares and USB drives games can be on,
// browsing their folders, and sorting one folder into systems. Only a kit
// host serves them; elsewhere the calls answer an error and the screen
// shows the computer-or-phone card alone.
type GamesPlaceServices interface {
	ListNetworkShares(ctx context.Context) (hostclient.NetworkShares, error)
	AddNetworkShare(ctx context.Context, server, share, username, password, domain string) (hostclient.NetworkShare, error)
	FindShareServers(ctx context.Context) ([]hostclient.ShareServer, error)
	ListShares(ctx context.Context, address, username, password, domain string) ([]string, error)
	USBGameDrives(ctx context.Context) ([]hostclient.USBGameDrive, error)
	UseUSBGameDrive(ctx context.Context, id string) (hostclient.USBGameDrive, error)
	BrowseGamesFolder(ctx context.Context, path string) (hostclient.GamesFolderListing, error)
	PlanGamesFolder(ctx context.Context, root string) (hostclient.GamesFolderPlan, error)
	PlanFilesSeen(ctx context.Context, root string) (int, error)
}

var errNoGamesPlaces = errors.New("network shares and USB drives are not available in this launcher")

// gamesPlaceCallTimeout bounds one call; finding servers listens for about
// two seconds, and a slow share can take a while to list.
const gamesPlaceCallTimeout = 30 * time.Second

// slowShareCallTimeout is longer, for listing a share's folder: the host
// counts its folders for up to 20 s after listing it, and hostclient waits
// 60 s for the answer.
const slowShareCallTimeout = 70 * time.Second

func (r *Instance) installGamesPlacesAPI(t *lua.LTable) {
	r.L.SetFuncs(t, map[string]lua.LGFunction{
		"network_shares": r.libraryNetworkShares,
		"add_share":      r.libraryAddShare,
		"find_servers":   r.libraryFindServers,
		"list_shares":    r.libraryListShares,
		"usb_drives":     r.libraryUSBDrives,
		"use_usb":        r.libraryUseUSB,
		"browse":         r.libraryBrowse,
		"plan_folder":    r.libraryPlanFolder,
		"plan_progress":  r.libraryPlanProgress,
		"cancel_plan":    r.libraryCancelPlan,
	})
}

func (r *Instance) gamesPlaces() (GamesPlaceServices, bool) {
	svc, ok := r.opts.Services.(GamesPlaceServices)
	return svc, ok && svc != nil
}

// gamesPlaceCall runs call off the frame and hands its result, in JSON
// shape, to the Lua callback.
func (r *Instance) gamesPlaceCall(api string, cb *lua.LFunction, call func(context.Context, GamesPlaceServices) (any, error)) {
	r.gamesPlaceCallWithin(api, gamesPlaceCallTimeout, cb, call)
}

func (r *Instance) gamesPlaceCallWithin(api string, timeout time.Duration, cb *lua.LFunction, call func(context.Context, GamesPlaceServices) (any, error)) {
	r.gamesPlaceCallIn(r.ctx, api, timeout, cb, call)
}

func (r *Instance) gamesPlaceCallIn(ctx context.Context, api string, timeout time.Duration, cb *lua.LFunction, call func(context.Context, GamesPlaceServices) (any, error)) {
	svc, ok := r.gamesPlaces()
	if !ok {
		r.deliver(asyncResult{api: api, cb: cb, err: errNoGamesPlaces})
		return
	}
	go func() {
		if timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		value, err := call(ctx, svc)
		if err != nil {
			r.deliver(asyncResult{api: api, cb: cb, err: err})
			return
		}
		plain, err := jsonShape(value)
		r.deliver(asyncResult{api: api, cb: cb, plain: plain, hasPlain: err == nil, err: err})
	}()
}

func jsonShape(value any) (any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var plain any
	err = json.Unmarshal(data, &plain)
	return plain, err
}

// gamesPlaceWriteAllowed is the same rule as library.save_folders: only
// the built-in games step adds shares and drives.
func (r *Instance) gamesPlaceWriteAllowed() bool {
	return r.pack.embeddedExample && r.pack.ID == setupFoldersRoomID && r.pack.Revision == ""
}

var errGamesPlaceWriteDenied = errors.New("adding network shares and USB drives is only available in the built-in games step")

// library.network_shares(function(result, err) end): {supported, shares}.
func (r *Instance) libraryNetworkShares(L *lua.LState) int {
	cb := L.CheckFunction(1)
	r.gamesPlaceCall("library.network_shares", cb, func(ctx context.Context, svc GamesPlaceServices) (any, error) {
		return svc.ListNetworkShares(ctx)
	})
	return 0
}

// library.add_share({server, share, username, password, domain},
// function(share, err) end) mounts a share and remembers it.
func (r *Instance) libraryAddShare(L *lua.LState) int {
	opts := L.CheckTable(1)
	cb := L.CheckFunction(2)
	if !r.gamesPlaceWriteAllowed() {
		r.deliver(asyncResult{api: "library.add_share", cb: cb, err: errGamesPlaceWriteDenied})
		return 0
	}
	server, share := optString(opts, "server"), optString(opts, "share")
	username, password, domain := optString(opts, "username"), rawString(opts, "password"), optString(opts, "domain")
	r.gamesPlaceCall("library.add_share", cb, func(ctx context.Context, svc GamesPlaceServices) (any, error) {
		return svc.AddNetworkShare(ctx, server, share, username, password, domain)
	})
	return 0
}

// library.find_servers(function(servers, err) end): the file servers that
// answered on the network.
func (r *Instance) libraryFindServers(L *lua.LState) int {
	cb := L.CheckFunction(1)
	r.gamesPlaceCall("library.find_servers", cb, func(ctx context.Context, svc GamesPlaceServices) (any, error) {
		servers, err := svc.FindShareServers(ctx)
		if servers == nil {
			servers = []hostclient.ShareServer{}
		}
		return servers, err
	})
	return 0
}

// shareList is library.list_shares' answer: the share names, or
// login_needed when the server wants a name and password for that.
type shareList struct {
	Shares      []string `json:"shares"`
	LoginNeeded bool     `json:"login_needed"`
}

// library.list_shares({address, username, password, domain},
// function(list, err) end): a server's folder shares for that account, as
// {shares = {...}, login_needed = bool}. A server that refuses the account
// answers login_needed rather than an error, so the screen can ask for one.
func (r *Instance) libraryListShares(L *lua.LState) int {
	opts := L.CheckTable(1)
	cb := L.CheckFunction(2)
	address := optString(opts, "address")
	username, password, domain := optString(opts, "username"), rawString(opts, "password"), optString(opts, "domain")
	r.gamesPlaceCall("library.list_shares", cb, func(ctx context.Context, svc GamesPlaceServices) (any, error) {
		names, err := svc.ListShares(ctx, address, username, password, domain)
		var status *hostclient.HTTPStatusError
		if errors.As(err, &status) && status.Code == "SHARE_LOGIN_FAILED" {
			return shareList{Shares: []string{}, LoginNeeded: true}, nil
		}
		if err != nil {
			return nil, err
		}
		if names == nil {
			names = []string{}
		}
		return shareList{Shares: names}, nil
	})
	return 0
}

// library.usb_drives(function(drives, err) end): plugged-in USB drives and
// the ones used for games.
func (r *Instance) libraryUSBDrives(L *lua.LState) int {
	cb := L.CheckFunction(1)
	r.gamesPlaceCall("library.usb_drives", cb, func(ctx context.Context, svc GamesPlaceServices) (any, error) {
		drives, err := svc.USBGameDrives(ctx)
		if drives == nil {
			drives = []hostclient.USBGameDrive{}
		}
		return drives, err
	})
	return 0
}

// library.use_usb(id, function(drive, err) end) mounts a USB drive for
// games and remembers it.
func (r *Instance) libraryUseUSB(L *lua.LState) int {
	id := L.CheckString(1)
	cb := L.CheckFunction(2)
	if !r.gamesPlaceWriteAllowed() {
		r.deliver(asyncResult{api: "library.use_usb", cb: cb, err: errGamesPlaceWriteDenied})
		return 0
	}
	r.gamesPlaceCall("library.use_usb", cb, func(ctx context.Context, svc GamesPlaceServices) (any, error) {
		return svc.UseUSBGameDrive(ctx, id)
	})
	return 0
}

// library.browse(path, function(listing, err) end): a folder's folders.
func (r *Instance) libraryBrowse(L *lua.LState) int {
	path := L.CheckString(1)
	cb := L.CheckFunction(2)
	// Opening a folder means the plan of the folder before is no longer
	// wanted; on a share it would hold up this listing.
	r.stopPlan()
	r.gamesPlaceCallWithin("library.browse", slowShareCallTimeout, cb, func(ctx context.Context, svc GamesPlaceServices) (any, error) {
		return svc.BrowseGamesFolder(ctx, path)
	})
	return 0
}

// library.plan_folder(path, function(plan, err) end): the systems one
// folder holds, without changing anything. A big folder on a slow share
// takes as long as it takes; library.cancel_plan stops it.
func (r *Instance) libraryPlanFolder(L *lua.LState) int {
	path := L.CheckString(1)
	cb := L.CheckFunction(2)
	r.stopPlan()
	ctx, cancel := context.WithCancel(r.ctx)
	r.planCancel = cancel
	r.gamesPlaceCallIn(ctx, "library.plan_folder", 0, cb, func(ctx context.Context, svc GamesPlaceServices) (any, error) {
		defer cancel()
		return svc.PlanGamesFolder(ctx, path)
	})
	return 0
}

// library.plan_progress(path, function(files, err) end): how many files the
// plan of path has seen so far.
func (r *Instance) libraryPlanProgress(L *lua.LState) int {
	path := L.CheckString(1)
	cb := L.CheckFunction(2)
	r.gamesPlaceCall("library.plan_progress", cb, func(ctx context.Context, svc GamesPlaceServices) (any, error) {
		return svc.PlanFilesSeen(ctx, path)
	})
	return 0
}

// library.cancel_plan() stops the folder plan under way: its callback then
// gets an error, which the room ignores. The host stops listing once the
// request ends.
func (r *Instance) libraryCancelPlan(L *lua.LState) int {
	r.stopPlan()
	return 0
}

func (r *Instance) stopPlan() {
	if r.planCancel != nil {
		r.planCancel()
		r.planCancel = nil
	}
}

// rawString is a string field as given: a password keeps its spaces.
func rawString(t *lua.LTable, key string) string {
	if v, ok := t.RawGetString(key).(lua.LString); ok {
		return string(v)
	}
	return ""
}
