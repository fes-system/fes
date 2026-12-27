package btagent

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"
)

func (a *agent) initSwitch2() {
	if a.switch2Events == nil {
		a.switch2Events = make(chan switch2Event, 16)
	}
	if a.switch2PausedDiscovery == nil {
		a.switch2PausedDiscovery = map[string]bool{}
	}
	if a.switch2 == nil {
		a.switch2 = newSwitch2Manager(newSwitch2Store(""), a.switch2Events)
	}
}

func (a *agent) wantAdapterDiscovery(adapterPath string) bool {
	if !a.pairingActive(a.clock()) {
		return false
	}
	return !a.switch2PausedDiscovery[adapterPath]
}

func (a *agent) anyAdapterDiscoveringOrPairing() bool {
	if a.pairs > 0 || len(a.pendingPairingCancel) > 0 {
		return true
	}
	for _, info := range a.adapters {
		if info.Discovering {
			return true
		}
	}
	return false
}

func (a *agent) connectedClassicGamepadCount() int {
	n := 0
	for _, dev := range a.devices {
		if _, isSw2 := parseSwitch2Adv(dev.ManufacturerData); isSw2 {
			continue
		}
		if dev.Connected && isGamepad(dev) {
			n++
		}
	}
	return n
}

func (a *agent) pauseDiscoveryForSwitch2(ctx context.Context, adapterPath string) bool {
	info, ok := a.adapters[adapterPath]
	if !ok || !info.Discovering || a.bluezOwner == "" {
		return true
	}
	if err := a.callVoid(ctx, a.bluezOwner, adapterPath, adapterIface, "StopDiscovery", "", nil, 10*time.Second); err != nil && !isStopDiscoveryBenign(err) {
		a.logf("sw2-stop-disc:"+adapterPath, "bluetooth: pause discovery for switch2 %s: %v", adapterPath, err)
		return false
	}
	info.Discovering = false
	a.adapters[adapterPath] = info
	if a.switch2PausedDiscovery == nil {
		a.switch2PausedDiscovery = map[string]bool{}
	}
	a.switch2PausedDiscovery[adapterPath] = true
	delete(a.configuredAdapters, adapterPath)
	return true
}

func (a *agent) actSwitch2(ctx context.Context, dev devInfo, adv switch2Adv) {
	if a.switch2 == nil || a.isForgotten(dev) {
		return
	}
	addr := deviceAddress(dev)
	if addr == "" || a.switch2.IsConnected(addr) || a.switch2.IsConnecting(addr) {
		return
	}
	rec, bonded := a.switch2.BondedRecord(addr)
	wantBond := adv.PairingMode || !bonded
	if wantBond && (!adv.PairingMode || !a.pairingActive(a.clock())) {
		return
	}
	adapterPath := path.Dir(dev.Path)
	adapter, ok := a.adapters[adapterPath]
	if !ok || adapter.Address == "" {
		return
	}
	if !wantBond {
		if !strings.EqualFold(adv.ReconnectMAC, adapter.Address) {
			return
		}
		if rec.AdapterAddress != "" && !strings.EqualFold(rec.AdapterAddress, adapter.Address) {
			return
		}
	}
	if !a.pauseDiscoveryForSwitch2(ctx, adapterPath) {
		return
	}
	workerCtx := a.reconnectCtx
	if workerCtx == nil {
		workerCtx = ctx
	}
	var pairCtx context.Context
	if wantBond {
		pairCtx = a.pairingCtx
	}
	started := a.switch2.StartConnect(workerCtx, switch2ConnectTarget{
		Address:     addr,
		AddressType: dev.AddressType,
		AdapterMAC:  adapter.Address,
		AdapterPath: adapterPath,
		Bond:        wantBond,
		DialTimeout: 5 * time.Second,
		PairCtx:     pairCtx,
	}, a.connectedClassicGamepadCount())
	if !started && a.switch2PausedDiscovery[adapterPath] {
		delete(a.switch2PausedDiscovery, adapterPath)
		if a.pairingActive(a.clock()) {
			delete(a.configuredAdapters, adapterPath)
			a.configure(ctx, adapterPath)
		}
	}
}

func (a *agent) handleSwitch2Event(ctx context.Context, ev switch2Event) {
	if ev.Kind == switch2EventAttemptFailed && ev.Err != nil && !errors.Is(ev.Err, context.Canceled) && !errors.Is(ev.Err, context.DeadlineExceeded) {
		a.logf("sw2:"+ev.Address, "bluetooth: switch2 %s: %v", ev.Address, ev.Err)
	}
	if ev.Kind == switch2EventConnected && ev.Bond {
		a.pairedAddress = ev.Address
		a.endPairingAfterPair(ctx)
	}
	if ev.AdapterPath != "" && a.switch2PausedDiscovery[ev.AdapterPath] && a.switch2.ConnectingCountForAdapter(ev.AdapterPath) == 0 {
		delete(a.switch2PausedDiscovery, ev.AdapterPath)
		if a.pairingActive(a.clock()) {
			delete(a.configuredAdapters, ev.AdapterPath)
			a.configure(ctx, ev.AdapterPath)
		}
	}
	a.publishSnapshot()
}

func (a *agent) trySwitch2Reconnect(ctx context.Context) {
	if a.switch2 == nil || a.bluezOwner == "" || a.pairingActive(a.clock()) || a.anyAdapterDiscoveringOrPairing() || a.switch2.ConnectingCount() > 0 {
		return
	}
	rec, ok := a.switch2.NextReconnectTarget()
	if !ok {
		return
	}
	var chosen adapterInfo
	found := false
	for _, info := range a.adapters {
		if info.Address == "" || !info.Powered {
			continue
		}
		if rec.AdapterAddress != "" && !strings.EqualFold(info.Address, rec.AdapterAddress) {
			continue
		}
		chosen = info
		found = true
		break
	}
	if !found {
		return
	}
	workerCtx := a.reconnectCtx
	if workerCtx == nil {
		workerCtx = ctx
	}
	a.switch2.StartConnect(workerCtx, switch2ConnectTarget{
		Address:     rec.Address,
		AddressType: rec.AddressType,
		AdapterMAC:  chosen.Address,
		AdapterPath: chosen.Path,
		Bond:        false,
		DialTimeout: 2500 * time.Millisecond,
	}, a.connectedClassicGamepadCount())
}
