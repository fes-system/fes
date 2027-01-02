package btagent

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path"
	"strings"
	"time"
)

func (a *agent) nameOwner(ctx context.Context, name string) (string, error) {
	reply, err := a.call(ctx, dbusDest, dbusPath, dbusIface, "GetNameOwner", "s", bodyString(name), 10*time.Second)
	if err != nil {
		return "", err
	}
	d := &decoder{b: reply.Body}
	owner, rest, err := d.readComplete("s")
	if err != nil || rest != "" {
		return "", errors.New("D-Bus GetNameOwner returned an invalid owner")
	}
	value, ok := owner.(string)
	if !ok || value == "" {
		return "", errors.New("D-Bus GetNameOwner returned an empty owner")
	}
	return value, nil
}

func (a *agent) setupBlueZ(ctx context.Context) error {
	if a.bluezOwner == "" {
		return nil
	}
	if a.registeredOwner != a.bluezOwner {
		err := a.callVoid(ctx, bluezDest, "/org/bluez", "org.bluez.AgentManager1", "RegisterAgent", "os", bodyPathString(agentPath, agentCap), 10*time.Second)
		if err != nil && !isName(err, "org.bluez.Error.AlreadyExists") {
			return fmt.Errorf("RegisterAgent: %w", err)
		}
		if err := a.callVoid(ctx, bluezDest, "/org/bluez", "org.bluez.AgentManager1", "RequestDefaultAgent", "o", bodyPath(agentPath), 10*time.Second); err != nil {
			return fmt.Errorf("RequestDefaultAgent: %w", err)
		}
		a.registeredOwner = a.bluezOwner
		log.Printf("bluetooth: agent registered as default for org.bluez owner %s", a.bluezOwner)
	}
	if err := a.refresh(ctx); err != nil {
		return fmt.Errorf("refresh BlueZ adapters: %w", err)
	}
	return nil
}

func (a *agent) handleSignals(ctx context.Context) error {
	for {
		batch := a.bus.drain()
		if len(batch) == 0 {
			return nil
		}
		for _, msg := range batch {
			if err := a.onSignal(ctx, msg); err != nil {
				return err
			}
		}
	}
}

func (a *agent) refresh(ctx context.Context) error {
	reply, err := a.call(ctx, bluezDest, "/", objectsIface, "GetManagedObjects", "", nil, 10*time.Second)
	if err != nil {
		return err
	}
	devices, adapters, err := decodeObjects(reply.Body)
	if err != nil {
		return err
	}
	for devicePath, next := range devices {
		pairingInFlight := a.attempts != nil && a.attempts.Has(devicePath)
		if old, ok := a.devices[devicePath]; !ok || (old.Paired != next.Paired && !(pairingInFlight && !old.Paired && next.Paired)) {
			a.invalidateDevice(devicePath)
		}
		if pairingInFlight {
			if a.pairDisconnected == nil {
				a.pairDisconnected = map[string]bool{}
			}
			if old, ok := a.devices[devicePath]; ok && old.Connected && !next.Connected {
				a.pairDisconnected[devicePath] = true
			} else if next.Connected {
				delete(a.pairDisconnected, devicePath)
			}
		}
	}
	for devicePath := range a.devices {
		if _, ok := devices[devicePath]; !ok {
			a.invalidateDevice(devicePath)
		}
	}
	a.devices = devices
	a.retryPendingPairingCleanup()
	a.adapters = adapters
	for path := range a.configuredAdapters {
		if _, ok := a.adapters[path]; !ok {
			delete(a.configuredAdapters, path)
		}
	}
	for path := range adapters {
		a.configure(ctx, path)
	}
	a.publishSnapshot()
	for _, dev := range devices {
		a.act(ctx, dev)
	}
	return nil
}

func (a *agent) addSignalMatches(ctx context.Context) error {
	rules := []string{
		"type='signal',sender='org.bluez',path='/',interface='org.freedesktop.DBus.ObjectManager',member='InterfacesAdded'",
		"type='signal',sender='org.bluez',path='/',interface='org.freedesktop.DBus.ObjectManager',member='InterfacesRemoved'",
		"type='signal',sender='org.bluez',path_namespace='/org/bluez',interface='org.freedesktop.DBus.Properties',member='PropertiesChanged'",
		"type='signal',sender='org.freedesktop.DBus',path='/org/freedesktop/DBus',interface='org.freedesktop.DBus',member='NameOwnerChanged',arg0='org.bluez'",
	}
	for _, rule := range rules {
		if err := a.callVoid(ctx, dbusDest, dbusPath, dbusIface, "AddMatch", "s", bodyString(rule), 10*time.Second); err != nil {
			return fmt.Errorf("dbus AddMatch: %w", err)
		}
	}
	return nil
}

func (a *agent) onSignal(ctx context.Context, msg *Message) error {
	switch msg.Member {
	case "NameOwnerChanged":
		name, _, newOwner, err := decodeNameOwnerChanged(msg.Body)
		if err != nil {
			a.logf("owner", "bluetooth: NameOwnerChanged: %v", err)
			return nil
		}
		if name != bluezDest || newOwner == a.bluezOwner {
			return nil
		}
		previousOwner := a.bluezOwner
		a.resetReconnectContext(ctx)
		a.resetPairingContext(ctx)
		a.bluezOwner = newOwner
		a.registeredOwner = ""
		a.adapters = map[string]adapterInfo{}
		a.devices = map[string]devInfo{}
		a.configuredAdapters = map[string]struct{}{}
		a.pendingPairingCancel = map[string]struct{}{}
		a.pairDisconnected = map[string]bool{}
		a.callUntil = nil
		a.switch2PausedDiscovery = map[string]bool{}
		a.stopPairingTimer()
		a.pairingUntil = time.Time{}
		a.resetStaleBondRemovalClaims()
		a.publishSnapshot()
		if newOwner == "" {
			log.Printf("bluetooth: org.bluez owner disappeared from %s", previousOwner)
			return nil
		}
		log.Printf("bluetooth: org.bluez owner changed from %s to %s; restoring agent and adapters", previousOwner, newOwner)
		if err := a.setupBlueZ(ctx); err != nil {
			log.Printf("bluetooth: setup failed for org.bluez owner %s: %v", newOwner, err)
		}
	case "InterfacesAdded":
		path, ifaces, err := decodeAdded(msg.Body)
		if err != nil {
			a.logf("added", "bluetooth: InterfacesAdded: %v", err)
			return nil
		}
		if props, ok := ifaces[adapterIface]; ok {
			a.mergeAdapter(path, props)
			a.configure(ctx, path)
			a.publishSnapshot()
		}
		if props, ok := ifaces[deviceIface]; ok {
			if _, exists := a.devices[path]; !exists {
				a.invalidateDevice(path)
				delete(a.pairDisconnected, path)
			}
			a.merge(path, props)
			a.publishSnapshot()
			a.noteDiscovered(path, props)
			a.act(ctx, a.devices[path])
		}
	case "InterfacesRemoved":
		path, names, err := decodeRemoved(msg.Body)
		if err != nil {
			return nil
		}
		for _, name := range names {
			switch name {
			case deviceIface:
				a.invalidateDevice(path)
				a.clearPasskey(path)
				delete(a.devices, path)
				delete(a.pairDisconnected, path)
				delete(a.callUntil, path)
			case adapterIface:
				delete(a.adapters, path)
				delete(a.configuredAdapters, path)
			}
		}
		a.publishSnapshot()
	case "PropertiesChanged":
		iface, props, err := decodeChanged(msg.Body)
		if err != nil {
			a.logf("changed", "bluetooth: PropertiesChanged: %v", err)
			return nil
		}
		if iface == deviceIface && msg.Path != "" {
			pairingInFlight := a.attempts != nil && a.attempts.Has(msg.Path)
			if paired, ok := props["Paired"].(bool); ok && a.devices[msg.Path].Paired != paired {
				if !(pairingInFlight && !a.devices[msg.Path].Paired && paired) {
					a.invalidateDevice(msg.Path)
				}
			}
			if connected, ok := props["Connected"].(bool); ok && pairingInFlight {
				if connected {
					delete(a.pairDisconnected, msg.Path)
				} else {
					if a.pairDisconnected == nil {
						a.pairDisconnected = map[string]bool{}
					}
					a.pairDisconnected[msg.Path] = true
				}
			}
			a.merge(msg.Path, props)
			a.publishSnapshot()
			a.noteDiscovered(msg.Path, props)
			a.act(ctx, a.devices[msg.Path])
		}
		if iface == adapterIface && msg.Path != "" {
			a.mergeAdapter(msg.Path, props)
			if adapterNeedsSetup(props, a.wantAdapterDiscovery(msg.Path)) {
				delete(a.configuredAdapters, msg.Path)
			}
			a.configure(ctx, msg.Path)
			a.publishSnapshot()
		}
	}
	return nil
}

func (a *agent) configure(ctx context.Context, path string) {
	if _, ok := a.configuredAdapters[path]; ok {
		return
	}
	if a.configuredAdapters == nil {
		a.configuredAdapters = map[string]struct{}{}
	}
	sets := []struct {
		name string
		body []byte
	}{
		{"Powered", bodyProp(adapterIface, "Powered", "b", true, 0)},
	}
	pairingPending := a.adapterHasPendingPairing(path)
	if !pairingPending {
		// Keep BlueZ bondability off while idle. Pairable is BlueZ's controller
		// bondable setting, so pairing enables it only for Pair.
		sets = append(sets, struct {
			name string
			body []byte
		}{"Pairable", bodyProp(adapterIface, "Pairable", "b", false, 0)})
	}
	sets = append(sets, struct {
		name string
		body []byte
	}{"Discoverable", bodyProp(adapterIface, "Discoverable", "b", false, 0)})
	configured := true
	for _, set := range sets {
		if ctx.Err() != nil {
			return
		}
		if err := a.callVoid(ctx, bluezDest, path, propsIface, "Set", "ssv", set.body, 10*time.Second); err != nil {
			configured = false
			log.Printf("bluetooth: adapter setup failed %s set %s: %v", path, set.name, err)
			if ctx.Err() != nil {
				return
			}
		}
	}
	wantDiscovery := a.wantAdapterDiscovery(path)
	info := a.adapters[path]
	if wantDiscovery {
		err := a.callVoid(ctx, bluezDest, path, adapterIface, "StartDiscovery", "", nil, 10*time.Second)
		if err != nil && !isName(err, "org.bluez.Error.InProgress") {
			configured = false
			log.Printf("bluetooth: adapter setup failed %s start discovery: %v", path, err)
			if ctx.Err() != nil {
				// The request may have reached BlueZ before cancellation interrupted
				// waiting for its reply. Keep the state conservative so the caller's
				// cancellation cleanup attempts StopDiscovery.
				info.Discovering = true
				a.adapters[path] = info
				return
			}
		} else {
			info.Discovering = true
			a.adapters[path] = info
		}
	} else if info.Discovering {
		err := a.callVoid(ctx, bluezDest, path, adapterIface, "StopDiscovery", "", nil, 10*time.Second)
		if err != nil && !isStopDiscoveryBenign(err) {
			configured = false
			log.Printf("bluetooth: adapter setup failed %s stop discovery: %v", path, err)
		} else {
			info.Discovering = false
			a.adapters[path] = info
		}
	}
	if configured {
		a.configuredAdapters[path] = struct{}{}
		stateDesc := "discovery idle"
		if wantDiscovery {
			stateDesc = "discovery active"
		}
		if pairingPending {
			log.Printf("bluetooth: adapter setup succeeded %s (Pairable restoration pending, %s)", path, stateDesc)
		} else {
			log.Printf("bluetooth: adapter setup succeeded %s (Powered=true Pairable=false Discoverable=false, %s)", path, stateDesc)
		}
	}
}

func isStopDiscoveryBenign(err error) bool {
	var de *dbusError
	if !errors.As(err, &de) {
		return false
	}
	if de.Name == "org.bluez.Error.NotReady" || de.Name == "org.bluez.Error.DoesNotExist" {
		return true
	}
	return de.Name == "org.bluez.Error.Failed" && strings.Contains(strings.ToLower(de.Message), "no discovery")
}

func (a *agent) adapterHasPendingPairing(adapterPath string) bool {
	if _, active := a.activePairAdapters[adapterPath]; active {
		return true
	}
	for devicePath := range a.pendingPairingCancel {
		if path.Dir(devicePath) == adapterPath {
			return true
		}
	}
	return false
}

func (a *agent) retryPendingPairingCleanup() {
	for devicePath := range a.pendingPairingCancel {
		if err := a.cancelPairing(devicePath); err != nil {
			a.logf("cancel-pairing:"+devicePath, "bluetooth: cancel pending pairing %s: %v", devicePath, err)
			continue
		}
		adapterPath := path.Dir(devicePath)
		if err := a.restoreAdapterPairable(adapterPath); err != nil {
			a.logf("restore-pairable:"+adapterPath, "bluetooth: restore adapter pairability %s after pairing cancellation: %v", adapterPath, err)
			continue
		}
		delete(a.pendingPairingCancel, devicePath)
		delete(a.configuredAdapters, adapterPath)
	}
}

func adapterNeedsSetup(props map[string]any, pairingActive bool) bool {
	if powered, ok := props["Powered"].(bool); ok && !powered {
		return true
	}
	if pairable, ok := props["Pairable"].(bool); ok && pairable {
		return true
	}
	if discoverable, ok := props["Discoverable"].(bool); ok && discoverable {
		return true
	}
	if discovering, ok := props["Discovering"].(bool); ok && discovering != pairingActive {
		return true
	}
	return false
}

func (a *agent) act(ctx context.Context, dev devInfo) {
	if adv, isSwitch2 := parseSwitch2Adv(dev.ManufacturerData); isSwitch2 {
		a.actSwitch2(ctx, dev, adv)
		return
	}
	what := decide(dev)
	if what == actionIgnore {
		if !isInputDevice(dev) && !dev.Paired && a.pairingActive(a.clock()) {
			a.logf("ignored:"+dev.Path, "bluetooth: not pairing %s %s: class %#x, appearance %#x, %d services, not an input device", dev.Path, dev.Name, dev.Class, dev.Appearance, len(dev.UUIDs))
		}
		return
	}
	if what == actionPair && (!a.pairingActive(a.clock()) || a.isForgotten(dev) || a.adapterHasPendingPairing(path.Dir(dev.Path)) || a.pairs >= maxPairs || a.bluezOwner == "") {
		return
	}
	if what == actionConnect && (!a.mayCall(dev.Path) || a.reconnects >= maxReconnects || a.bluezOwner == "") {
		return
	}
	if !a.attempts.Start(dev, time.Now(), what) {
		return
	}
	if what == actionConnect {
		// Keep the event loop free to observe other devices while BlueZ waits
		// for a controller that does not answer. Pin calls to the current
		// unique owner so an old attempt cannot mutate a replacement BlueZ
		// instance.
		a.reconnects++
		workerCtx := a.reconnectCtx
		if workerCtx == nil {
			workerCtx = ctx
		}
		go a.reconnect(workerCtx, dev, a.bluezOwner, a.deviceGeneration[dev.Path])
		return
	}
	// Keep the event loop free to serve control requests (including
	// POST /pairing/stop) and timer expiry while BlueZ waits on Pair.
	a.pairs++
	if a.activePairAdapters == nil {
		a.activePairAdapters = map[string]struct{}{}
	}
	a.activePairAdapters[path.Dir(dev.Path)] = struct{}{}
	workerCtx := a.pairingCtx
	if workerCtx == nil {
		workerCtx = ctx
	}
	delete(a.pairDisconnected, dev.Path)
	log.Printf("bluetooth: pairing %s %s", dev.Path, dev.Name)
	go a.pairAndConnect(workerCtx, dev, a.bluezOwner, a.deviceGeneration[dev.Path])
}

func (a *agent) merge(path string, props map[string]any) {
	dev := a.devices[path]
	dev.Path = path
	applyProps(&dev, props)
	a.devices[path] = dev
}

func (a *agent) mergeAdapter(adapterPath string, props map[string]any) {
	info := a.adapters[adapterPath]
	info.Path = adapterPath
	applyAdapterProps(&info, props)
	a.adapters[adapterPath] = info
}

func applyAdapterProps(info *adapterInfo, props map[string]any) {
	if s, ok := props["Name"].(string); ok {
		info.Name = s
	}
	if s, ok := props["Alias"].(string); ok && s != "" {
		info.Alias = s
	}
	if s, ok := props["Address"].(string); ok && s != "" {
		info.Address = strings.ToUpper(s)
	}
	if b, ok := props["Powered"].(bool); ok {
		info.Powered = b
	}
	if b, ok := props["Discovering"].(bool); ok {
		info.Discovering = b
	}
}

func (a *agent) logf(key, format string, args ...any) {
	now := time.Now()
	if t, ok := a.logged[key]; ok && now.Sub(t) < 30*time.Second {
		return
	}
	a.logged[key] = now
	log.Printf(format, args...)
}
