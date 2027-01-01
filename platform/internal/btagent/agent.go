package btagent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"time"
)

const (
	systemSocket = "/var/run/dbus/system_bus_socket"
	agentPath    = "/org/fes/bluetooth/agent"
	agentCap     = "DisplayOnly"
	dbusDest     = "org.freedesktop.DBus"
	dbusPath     = "/org/freedesktop/DBus"
	dbusIface    = "org.freedesktop.DBus"
	bluezDest    = "org.bluez"
	adapterIface = "org.bluez.Adapter1"
	deviceIface  = "org.bluez.Device1"
	agentIface   = "org.bluez.Agent1"
	propsIface   = "org.freedesktop.DBus.Properties"
	objectsIface = "org.freedesktop.DBus.ObjectManager"
	flagNoReply  = 1
	// staleBondRemovalMax bounds recovery attempts for one device during this
	// agent lifetime, including attempts whose RemoveDevice call fails.
	staleBondRemovalMax = 3
	pairCallTimeout     = 35 * time.Second
	pairCleanupTimeout  = 10 * time.Second
	maxReconnects       = 4
	maxPairs            = 4
)

type dbusError struct {
	Name    string
	Message string
}

func (e *dbusError) Error() string {
	if e.Name == "" {
		return "dbus error"
	}
	if e.Message != "" {
		return e.Name + ": " + e.Message
	}
	return e.Name
}

func isName(err error, name string) bool {
	var de *dbusError
	return errors.As(err, &de) && de.Name == name
}

type devInfo struct {
	Path             string
	Address          string
	AddressType      string
	Name             string
	UUIDs            []string
	Class            uint32
	Appearance       uint16
	Modalias         string
	ManufacturerData map[uint16][]byte
	Paired           bool
	Connected        bool
	Trusted          bool
}

type adapterInfo struct {
	Path        string
	Name        string
	Alias       string
	Address     string
	Powered     bool
	Discovering bool
}

// ServeWithControl dials the system bus and pairs controllers until
// ctx is cancelled or the bus connection fails. If ctrl is non-nil, it
// also handles pairing-window and device-removal commands from the local UI.
func ServeWithControl(ctx context.Context, ctrl *ControlServer) error {
	conn, err := net.DialTimeout("unix", systemSocket, 2*time.Second)
	if err != nil {
		return err
	}
	return RunWithControl(ctx, conn, ctrl)
}

// RunWithControl pairs Bluetooth controllers until ctx is
// cancelled or the bus connection fails. The caller redials.
func RunWithControl(ctx context.Context, raw io.ReadWriteCloser, ctrl *ControlServer) error {
	defer raw.Close()
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			raw.Close()
		case <-stop:
		}
	}()
	bus, err := handshake(raw)
	if err != nil {
		return err
	}
	a := &agent{
		bus:                      bus,
		attempts:                 newAttempts(),
		devices:                  map[string]devInfo{},
		adapters:                 map[string]adapterInfo{},
		configuredAdapters:       map[string]struct{}{},
		pendingPairingCancel:     map[string]struct{}{},
		logged:                   map[string]time.Time{},
		staleBondRemoved:         map[string]struct{}{},
		staleBondRemovalAttempts: map[string]int{},
		reconnectDone:            make(chan reconnectResult, maxReconnects),
		pairDone:                 make(chan pairResult, maxPairs),
		activePairAdapters:       map[string]struct{}{},
		deviceGeneration:         map[string]uint64{},
		pairDisconnected:         map[string]bool{},
		forgotten:                map[string]struct{}{},
		controlCh:                make(chan controlRequest, 8),
	}
	a.initSwitch2()
	bus.onCall = a.handleCall
	go bus.readLoop()
	if ctrl != nil {
		ctrl.attach(a)
		defer ctrl.detach(a)
	}
	if err := a.run(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	return nil
}

type agent struct {
	bus                      *bus
	attempts                 *attempts
	devices                  map[string]devInfo
	adapters                 map[string]adapterInfo
	logged                   map[string]time.Time
	bluezOwner               string
	registeredOwner          string
	configuredAdapters       map[string]struct{}
	pendingPairingCancel     map[string]struct{}
	staleBondMu              sync.Mutex
	staleBondRemoved         map[string]struct{}
	staleBondRemovalAttempts map[string]int
	reconnectDone            chan reconnectResult
	reconnects               int
	reconnectCtx             context.Context
	reconnectCancel          context.CancelFunc
	pairDone                 chan pairResult
	pairs                    int
	activePairAdapters       map[string]struct{}
	pairingCtx               context.Context
	pairingCancel            context.CancelFunc
	deviceGeneration         map[string]uint64
	pairDisconnected         map[string]bool
	// callUntil is how long FES itself may connect each paired device; see
	// allowCall.
	callUntil map[string]time.Time

	pairingUntil           time.Time
	pairedAddress          string // Status.PairedAddress
	passkeyDevice          string
	pairingPasskey         string
	pairingTimer           *time.Timer
	forgotten              map[string]struct{}
	controlCh              chan controlRequest
	now                    func() time.Time
	switch2                *switch2Manager
	switch2Events          chan switch2Event
	switch2PausedDiscovery map[string]bool

	statusMu           sync.RWMutex
	cachedStatus       Status
	cachedPairingUntil time.Time
}

type reconnectResult struct {
	dev        devInfo
	owner      string
	trustErr   error
	err        error
	generation uint64
}

type pairResult struct {
	dev                    devInfo
	owner                  string
	generation             uint64
	pairErr                error
	pendingCancel          bool
	restoreFailedAfterPair bool
	restoreErr             error
	trustErr               error
	connectErr             error
}

func (a *agent) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

func (a *agent) pairingActive(now time.Time) bool {
	return !a.pairingUntil.IsZero() && now.Before(a.pairingUntil)
}

func (a *agent) setPasskey(devicePath, passkey string) {
	a.statusMu.Lock()
	a.passkeyDevice = devicePath
	a.pairingPasskey = passkey
	a.cachedStatus.PairingPasskey = passkey
	a.statusMu.Unlock()
}

func (a *agent) clearPasskey(devicePath string) bool {
	a.statusMu.Lock()
	defer a.statusMu.Unlock()
	if a.pairingPasskey == "" && a.passkeyDevice == "" {
		return false
	}
	if devicePath != "" && a.passkeyDevice != devicePath {
		return false
	}
	a.passkeyDevice = ""
	a.pairingPasskey = ""
	a.cachedStatus.PairingPasskey = ""
	return true
}

// allowCall lets the agent connect a paired device for the next callWindow.
// A device that is merely paired and disconnected is never called: a pad can
// be paired with several consoles, and calling it takes it away from the one
// it is being played on. It connects by itself when its button is pressed.
// The agent calls only a device that just finished pairing here, or one that
// is discoverable while the person has a pairing window open.
func (a *agent) allowCall(devicePath string) {
	if a.callUntil == nil {
		a.callUntil = map[string]time.Time{}
	}
	a.callUntil[devicePath] = a.clock().Add(callWindow)
}

func (a *agent) mayCall(devicePath string) bool {
	return a.clock().Before(a.callUntil[devicePath])
}

// noteDiscovered handles a discovery result: BlueZ reports RSSI only for a
// device that answered the scan.
func (a *agent) noteDiscovered(devicePath string, props map[string]any) {
	if _, seen := props["RSSI"]; seen && a.pairingActive(a.clock()) {
		a.allowCall(devicePath)
	}
}

func (a *agent) resetPairingTimer(d time.Duration) {
	if a.pairingTimer == nil {
		a.pairingTimer = time.NewTimer(d)
		return
	}
	if !a.pairingTimer.Stop() {
		select {
		case <-a.pairingTimer.C:
		default:
		}
	}
	a.pairingTimer.Reset(d)
}

func (a *agent) stopPairingTimer() {
	if a.pairingTimer == nil {
		return
	}
	if !a.pairingTimer.Stop() {
		select {
		case <-a.pairingTimer.C:
		default:
		}
	}
}

func (a *agent) pairingTimerChan() <-chan time.Time {
	if a.pairingTimer == nil {
		return nil
	}
	return a.pairingTimer.C
}

func (a *agent) run(ctx context.Context) error {
	a.resetReconnectContext(ctx)
	a.resetPairingContext(ctx)
	defer func() {
		a.reconnectCancel()
		a.pairingCancel()
		a.stopPairingTimer()
		a.switch2.CloseAll()
	}()
	if _, err := a.call(ctx, dbusDest, dbusPath, dbusIface, "Hello", "", nil, 10*time.Second); err != nil {
		return err
	}
	if err := a.addSignalMatches(ctx); err != nil {
		return err
	}
	owner, err := a.nameOwner(ctx, bluezDest)
	if err != nil {
		if isName(err, "org.freedesktop.DBus.Error.NameHasNoOwner") {
			log.Printf("bluetooth: waiting for %s to acquire its D-Bus name", bluezDest)
		} else {
			return fmt.Errorf("D-Bus GetNameOwner for %s: %w", bluezDest, err)
		}
	} else {
		a.bluezOwner = owner
		if err := a.setupBlueZ(ctx); err != nil {
			log.Printf("bluetooth: setup failed for org.bluez owner %s: %v", owner, err)
		}
	}
	a.publishSnapshot()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	switch2Ticker := time.NewTicker(4 * time.Second)
	defer switch2Ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-a.bus.done:
			a.bus.mu.Lock()
			err := a.bus.err
			a.bus.mu.Unlock()
			if err == nil {
				err = io.ErrClosedPipe
			}
			return err
		case <-a.bus.kick:
			if err := a.handleSignals(ctx); err != nil {
				return err
			}
		case result := <-a.reconnectDone:
			if err := a.handleReconnectResult(ctx, result); err != nil {
				return err
			}
		case result := <-a.pairDone:
			if err := a.handlePairResult(ctx, result); err != nil {
				return err
			}
		case ev := <-a.switch2Events:
			a.handleSwitch2Event(ctx, ev)
		case req := <-a.controlCh:
			a.handleControl(ctx, req)
		case <-a.pairingTimerChan():
			if !a.pairingUntil.IsZero() && !a.clock().Before(a.pairingUntil) {
				a.pairingUntil = time.Time{}
				a.clearPasskey("")
				clear(a.switch2PausedDiscovery)
				a.resetPairingContext(ctx)
				a.stopDiscoveryAll(ctx)
				a.publishSnapshot()
			}
		case <-switch2Ticker.C:
			a.trySwitch2Reconnect(ctx)
		case <-ticker.C:
			if a.bluezOwner == "" {
				continue
			}
			if a.registeredOwner != a.bluezOwner {
				if err := a.setupBlueZ(ctx); err != nil {
					log.Printf("bluetooth: setup failed for org.bluez owner %s: %v", a.bluezOwner, err)
				}
				continue
			}
			if err := a.refresh(ctx); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				a.logf("refresh", "bluetooth: %v", err)
			}
		}
	}
}
