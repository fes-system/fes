package tenfoot

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/internal/systems"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/localfeed"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

const (
	localCoreCheckingCopy   = "Checking which systems this FES can play."
	localCoreCheckingAction = "Wait — still checking."
	// localInventoryRecheck spaces inventory reads asked for by a cartridge
	// whose system has no installed core.
	localInventoryRecheck = 30 * time.Second
	// cartridgeInventoryWait bounds the inventory read Start waits for.
	cartridgeInventoryWait = 5 * time.Second
	localInUseCopy         = rooms.InUseStatus + ". " + rooms.InUseDetail
	machineStatusUnknown   = "Can't tell if this machine is free."
	sessionStopChordHold   = time.Second
	sessionSetupHold       = time.Second
)

// localPadSender is the kit-local input socket. *localfeed.Feed implements it.
type localPadSender interface {
	Send(remoteinput.Event, time.Time) error
	Close()
}

// EnableKitLocal connects the default local-control and local-input sockets.
// Run calls it only for -gfx menu-display, which is how the kit image starts
// tenfoot. A host session does not.
func (a *App) EnableKitLocal() {
	if a == nil {
		return
	}
	a.SetKitLocal(localcores.NewClient(localcores.DefaultSocket), localfeed.New(localfeed.DefaultSocket, nil))
}

// hostKitCores reads room inventory from the kit host package store.
type hostKitCores struct {
	host *hostclient.Client
}

func (c *hostKitCores) List(ctx context.Context) ([]localcores.Core, error) {
	cores, err := c.host.KitLocalCores(ctx)
	if err != nil {
		return nil, errors.Join(localcores.ErrUnavailable, err)
	}
	return cores, nil
}

// EnableKitHost uses the local host for inventory and the local input socket
// for the kit display.
func (a *App) EnableKitHost() {
	if a == nil || a.client == nil {
		return
	}
	a.SetKitLocal(&hostKitCores{host: a.client.Client}, localfeed.New(localfeed.DefaultSocket, nil))
}

// SetKitLocal installs the control client and the pad feed. Both stay nil
// on the host. Call it before Start so the home room sees the client.
// The installed-core list is read here, outside the room lock. A failed
// list keeps Play hidden and retries until one list succeeds.
func (a *App) SetKitLocal(cores rooms.LocalCores, feed localPadSender) {
	a.setLocalCores(cores, feed, false)
}

// EnableNativeLocalCores uses the native backend's /api/v1/kit/local-cores
// inventory without connecting Linux's local input socket or enabling the
// session-display HTTP transition plane.
func (a *App) EnableNativeLocalCores() {
	if a == nil || a.client == nil {
		return
	}
	a.setLocalCores(&hostKitCores{host: a.client.Client}, nil, true)
}

func (a *App) setLocalCores(cores rooms.LocalCores, feed localPadSender, nativeOnly bool) {
	if a == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	old := a.localFeed
	previous := a.localInstallCancel
	a.localInstallGen++
	gen := a.localInstallGen
	a.localInstallCancel = cancel
	a.localCores = cores
	a.nativeLocalOnly = nativeOnly
	a.localFeed = feed
	a.localInstallKnown = false
	a.localInstalled = nil
	a.localCartridges = nil
	a.mu.Unlock()
	if previous != nil {
		previous()
	}
	if old != nil && feed != old {
		old.Close()
	}
	if cores == nil {
		return
	}
	listed, err := cores.List(ctx)
	if err == nil {
		a.rememberInstalled(cores, gen, listed)
		return
	}
	if ctx.Err() != nil {
		return
	}
	go a.retryLocalInstall(ctx, cores, gen)
}

func (a *App) retryLocalInstall(ctx context.Context, cores rooms.LocalCores, gen uint64) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			listed, err := cores.List(ctx)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				continue
			}
			a.rememberInstalled(cores, gen, listed)
			return
		}
	}
}

// A successful empty inventory during startup is only a snapshot. Refresh
// when the kit's target becomes ready, including the first health observation,
// without adding an inventory poll while it stays ready. Suspended Home rooms
// refresh through their normal on_resume callback when they become visible.
func (a *App) refreshKitInventoryLocked(parent context.Context) {
	if cores := a.localCores; cores != nil {
		gen := a.supersedeKitInventoryLocked()
		ctx, cancel := context.WithCancel(parent)
		a.localInstallCancel = cancel
		a.localInstallKnown = false
		a.localInstalled = nil
		a.localCartridges = nil
		go func() {
			listed, err := cores.List(ctx)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				a.retryLocalInstall(ctx, cores, gen)
				return
			}
			a.rememberInstalled(cores, gen, listed)
		}()
	}
	if a.room != nil && builtinHomeRoom(a.room.ID()) {
		a.room.Resume()
	}
}

// supersedeKitInventoryLocked cancels a running inventory read and returns the
// generation the next read publishes under.
func (a *App) supersedeKitInventoryLocked() uint64 {
	if a.localInstallCancel != nil {
		a.localInstallCancel()
		a.localInstallCancel = nil
	}
	a.localInstallGen++
	return a.localInstallGen
}

func coreUsesOf(listed []localcores.Core) localCoreUses {
	var uses localCoreUses
	for _, core := range listed {
		uses.videoParts = uses.videoParts || core.VideoParts
		uses.cpuPicture = uses.cpuPicture || core.CPUPicture
		uses.midi = uses.midi || core.MIDI
	}
	return uses
}

// refreshCoreUsesLocked rereads what the installed cores use when Settings
// opens, so a core installed since the last inventory read (from Get More,
// say) shows its settings. Only the uses change; the installed list keeps
// its own refresh rules.
func (a *App) refreshCoreUsesLocked() {
	cores := a.localCores
	if cores == nil || !a.localInstallKnown {
		return
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		listed, err := cores.List(readCtx)
		if err != nil {
			return
		}
		uses := coreUsesOf(listed)
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.localCores == cores {
			a.localUses = uses
		}
	}()
}

func (a *App) rememberInstalled(cores rooms.LocalCores, gen uint64, listed []localcores.Core) {
	ids := make(map[string]string, len(listed))
	carts := map[string]string{}
	uses := coreUsesOf(listed)
	for _, core := range listed {
		id := strings.TrimSpace(core.CoreID)
		if id != "" {
			ids[id] = strings.TrimSpace(core.PackageID)
			if core.Cartridge {
				carts[id] = ids[id]
			}
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.localCores != cores || a.localInstallGen != gen {
		return
	}
	a.localInstalled = ids
	a.localCartridges = carts
	a.localUses = uses
	a.localInstalledAt = time.Now()
	a.localInstallKnown = true
}

// HandleLocalPad sends physical pad events to the active host session.
func (a *App) HandleLocalPad(e remoteinput.Event, now time.Time) bool {
	if a == nil {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}
	a.mu.Lock()
	if a.kitHost && (a.hostAwaitStatus || a.kitHostPreparing) {
		a.mu.Unlock()
		return true
	}
	handled, forward := a.sessionPadLocked(e, now)
	feed := a.localFeed
	a.mu.Unlock()
	for _, event := range forward {
		if feed != nil {
			_ = feed.Send(event, now)
		}
	}
	return handled
}

// cartridgeCoreLocked picks the installed core that plays a scanned
// cartridge's system: one that boots a single cartridge image (the
// inventory's cartridge flag) and plays that system by its catalog entry, native
// cores before MiSTer ports, then by core id. It returns that core's selected
// package.
func (a *App) cartridgeCoreLocked(system string) (string, bool) {
	packages := a.cartridgeCoresLocked(system, "")
	if len(packages) == 0 {
		return "", false
	}
	return packages[0], true
}

// cartridgeCoresLocked is the packages of all such cores in that order, with
// chosen, the core id the player chose, before the others. The host starts the
// game on the first that takes its file.
func (a *App) cartridgeCoresLocked(system, chosen string) []string {
	system = strings.ToLower(strings.TrimSpace(system))
	if system == "" || !a.localInstallKnown {
		return nil
	}
	type pick struct {
		id, pkg string
		port    bool // not FES-native
	}
	var picks []pick
	for id, pkg := range a.localCartridges {
		if pkg == "" {
			continue
		}
		played, port := a.cartridgeSystemsLocked(id)
		if slices.Contains(played, protocol.System(system)) {
			picks = append(picks, pick{id, pkg, port})
		}
	}
	sort.Slice(picks, func(i, j int) bool {
		if a, b := picks[i].id == chosen, picks[j].id == chosen; a != b {
			return a
		}
		if picks[i].port != picks[j].port {
			return !picks[i].port
		}
		return picks[i].id < picks[j].id
	})
	packages := make([]string, len(picks))
	for i, p := range picks {
		packages[i] = p.pkg
	}
	return packages
}

// cartridgePackageLocked is the selected package of one installed cartridge
// core (by core id) when that core plays system: the system view's Start on
// a scanned cartridge with the model the player chose.
func (a *App) cartridgePackageLocked(coreID, system string) (string, bool) {
	system = strings.ToLower(strings.TrimSpace(system))
	if system == "" || !a.localInstallKnown {
		return "", false
	}
	pkg := a.localCartridges[coreID]
	if pkg == "" {
		return "", false
	}
	if played, _ := a.cartridgeSystemsLocked(coreID); !slices.Contains(played, protocol.System(system)) {
		return "", false
	}
	return pkg, true
}

// cartridgeSystemsLocked is the systems an installed cartridge core plays, from
// its catalog entry, and whether it is not FES-native (a port).
func (a *App) cartridgeSystemsLocked(id string) (played []protocol.System, port bool) {
	if a.coreInfo != nil {
		if e, ok, err := a.coreInfo.Get(id); err == nil && ok {
			system := protocol.System(strings.ToLower(strings.TrimSpace(e.Core.System)))
			played, port = systems.Played(system, e.Core.MediaProfile.Extensions), e.Core.Origin != corecatalog.OriginFESNative
		}
	}
	return played, port
}

// systemLabel is a system's display name, such as "Master System" for sms.
func systemLabel(system string) string {
	if label := systems.Label(protocol.System(strings.TrimSpace(system))); label != "" {
		return label
	}
	return strings.ToUpper(strings.TrimSpace(system))
}

// localCoreUses is what any installed core uses that some Settings rows are
// only for.
type localCoreUses struct {
	videoParts bool // a linked video part (Video preference)
	cpuPicture bool // a picture the CPU draws (Picture effects)
	midi       bool // the PC's General MIDI synth
}
