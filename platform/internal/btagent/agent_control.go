package btagent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"
)

func (a *agent) isForgotten(dev devInfo) bool {
	if len(a.forgotten) == 0 {
		return false
	}
	addr := deviceAddress(dev)
	if addr == "" {
		return false
	}
	_, suppressed := a.forgotten[addr]
	return suppressed
}

func (a *agent) submitControl(ctx context.Context, req controlRequest) (Status, error) {
	req.ctx = ctx
	req.reply = make(chan controlResult, 1)
	select {
	case a.controlCh <- req:
	case <-a.bus.done:
		return Status{}, &controlError{code: http.StatusServiceUnavailable, err: errors.New("bluetooth agent stopped")}
	case <-ctx.Done():
		return Status{}, ctx.Err()
	}
	select {
	case res := <-req.reply:
		return res.status, res.err
	case <-a.bus.done:
		return Status{}, &controlError{code: http.StatusServiceUnavailable, err: errors.New("bluetooth agent stopped")}
	case <-ctx.Done():
		return Status{}, ctx.Err()
	}
}

func (a *agent) handleControl(ctx context.Context, req controlRequest) {
	if req.ctx != nil && req.ctx.Err() != nil {
		req.reply <- controlResult{status: a.snapshot(), err: req.ctx.Err()}
		return
	}
	opCtx := ctx
	if req.ctx != nil {
		var cancelOp context.CancelFunc
		opCtx, cancelOp = context.WithCancel(ctx)
		stopAfter := context.AfterFunc(req.ctx, cancelOp)
		defer func() {
			stopAfter()
			cancelOp()
		}()
	}
	switch req.kind {
	case controlStartPairing:
		st, err := a.startPairing(opCtx, req.duration, req.extend)
		req.reply <- controlResult{status: st, err: err}
		if err == nil {
			for _, dev := range a.devices {
				a.act(ctx, dev)
			}
		}
	case controlStopPairing:
		st := a.stopPairing(ctx, opCtx)
		req.reply <- controlResult{status: st}
	case controlForgetDevice:
		st, err := a.forgetDevice(opCtx, req.address)
		req.reply <- controlResult{status: st, err: err}
	default:
		req.reply <- controlResult{err: &controlError{code: http.StatusBadRequest, err: errors.New("unknown control request")}}
	}
}

func (a *agent) startPairing(ctx context.Context, duration time.Duration, extend bool) (Status, error) {
	if a.bluezOwner == "" || len(a.adapters) == 0 {
		return a.snapshot(), &controlError{code: http.StatusConflict, err: errors.New("no Bluetooth adapter available")}
	}
	now := a.clock()
	if extend && a.pairingActive(now) {
		a.pairingKeep = true
		// Extending an open window keeps it as it is: discovery already
		// runs, and a device forgotten in it stays forgotten. First-run
		// setup keeps one open this way for as long as it shows. A plain
		// start is a fresh window.
		if until := now.Add(duration); until.After(a.pairingUntil) {
			a.pairingUntil = until
			a.resetPairingTimer(duration)
		}
		a.publishSnapshot()
		return a.snapshot(), nil
	}
	a.switch2.CancelConnecting()
	clear(a.switch2PausedDiscovery)
	a.pairingKeep = extend
	a.pairedAddress = ""
	prevForgotten := maps.Clone(a.forgotten)
	clear(a.forgotten)
	a.pairingUntil = now.Add(duration)
	a.resetPairingTimer(duration)
	started := false
	var firstErr error
	for adapterPath := range a.adapters {
		delete(a.configuredAdapters, adapterPath)
		a.configure(ctx, adapterPath)
		if info, ok := a.adapters[adapterPath]; ok && info.Discovering {
			started = true
		} else if firstErr == nil {
			firstErr = errors.New("bluetooth adapter could not start discovery")
		}
		if ctx.Err() != nil {
			break
		}
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		a.forgotten = prevForgotten
		a.pairingUntil = time.Time{}
		a.stopPairingTimer()
		if started {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), pairCleanupTimeout)
			a.stopDiscoveryAll(cleanupCtx)
			cancel()
		}
		a.publishSnapshot()
		return a.snapshot(), ctxErr
	}
	if !started && firstErr != nil {
		a.forgotten = prevForgotten
		a.pairingUntil = time.Time{}
		a.stopPairingTimer()
		a.publishSnapshot()
		return a.snapshot(), &controlError{code: http.StatusInternalServerError, err: firstErr}
	}
	a.publishSnapshot()
	return a.snapshot(), nil
}

func (a *agent) stopPairing(agentCtx, opCtx context.Context) Status {
	a.stopPairingTimer()
	a.pairingUntil = time.Time{}
	clear(a.switch2PausedDiscovery)
	a.resetPairingContext(agentCtx)
	a.stopDiscoveryAll(opCtx)
	a.publishSnapshot()
	return a.snapshot()
}

// endPairingAfterPair closes a window opened to pair a device, now that one
// has paired and connected. A window that first-run setup keeps open by
// extending it stays for the next device, as does one still pairing another.
func (a *agent) endPairingAfterPair(ctx context.Context) {
	if a.pairingKeep || a.pairs > 0 || a.switch2.ConnectingCount() > 0 || !a.pairingActive(a.clock()) {
		return
	}
	a.stopPairing(ctx, ctx)
}

func (a *agent) stopDiscoveryAll(ctx context.Context) {
	for adapterPath, info := range a.adapters {
		delete(a.configuredAdapters, adapterPath)
		if !info.Discovering {
			continue
		}
		if a.bluezOwner != "" {
			if err := a.callVoid(ctx, bluezDest, adapterPath, adapterIface, "StopDiscovery", "", nil, 10*time.Second); err != nil && !isStopDiscoveryBenign(err) {
				a.logf("stop-discovery:"+adapterPath, "bluetooth: stop discovery %s: %v", adapterPath, err)
				continue
			}
		}
		info.Discovering = false
		a.adapters[adapterPath] = info
	}
}

func (a *agent) forgetDevice(ctx context.Context, address string) (Status, error) {
	addr := strings.ToUpper(strings.TrimSpace(address))
	if addr == "" {
		return a.snapshot(), &controlError{code: http.StatusBadRequest, err: errors.New("bluetooth address is required")}
	}
	var target *devInfo
	for _, dev := range a.devices {
		if strings.EqualFold(deviceAddress(dev), addr) {
			copyDev := dev
			target = &copyDev
			break
		}
	}
	sw2Known := a.switch2.HasAddress(addr)
	if target == nil && !sw2Known {
		return a.snapshot(), &controlError{code: http.StatusNotFound, err: fmt.Errorf("bluetooth device %s not found", addr)}
	}
	if !sw2Known && target != nil && a.bluezOwner == "" {
		return a.snapshot(), &controlError{code: http.StatusServiceUnavailable, err: errors.New("bluetooth service unavailable")}
	}
	if sw2Known {
		if err := a.switch2.Forget(addr); err != nil {
			a.logf("forget:sw2:"+addr, "bluetooth: forget switch2 %s: %v", addr, err)
			return a.snapshot(), &controlError{code: http.StatusInternalServerError, err: fmt.Errorf("forget switch2 device %s: %w", addr, err)}
		}
	}
	if target != nil && a.bluezOwner != "" {
		err := a.callVoid(ctx, a.bluezOwner, path.Dir(target.Path), adapterIface, "RemoveDevice", "o", bodyPath(target.Path), 10*time.Second)
		if err != nil && !isName(err, "org.bluez.Error.DoesNotExist") {
			a.logf("forget:"+target.Path, "bluetooth: remove forgotten device %s: %v", target.Path, err)
			if !sw2Known {
				return a.snapshot(), &controlError{code: http.StatusInternalServerError, err: fmt.Errorf("remove bluetooth device %s: %w", addr, err)}
			}
		} else {
			a.invalidateDevice(target.Path)
			delete(a.devices, target.Path)
			delete(a.pairDisconnected, target.Path)
			a.attempts.AllowPairAfterBondRemoval(target.Path)
			a.resetStaleBondRemoval(target.Path)
		}
	}
	if a.forgotten == nil {
		a.forgotten = map[string]struct{}{}
	}
	a.forgotten[addr] = struct{}{}
	a.publishSnapshot()
	return a.snapshot(), nil
}

func (a *agent) publishSnapshot() {
	var adapterNames []string
	for p, info := range a.adapters {
		name := strings.TrimSpace(info.Alias)
		if name == "" {
			name = strings.TrimSpace(info.Name)
		}
		if name == "" {
			name = path.Base(p)
		}
		adapterNames = append(adapterNames, name)
	}
	slices.Sort(adapterNames)

	st := Status{
		AdapterConnected: len(a.adapters) > 0,
		PairedAddress:    a.pairedAddress,
	}
	if len(adapterNames) > 0 {
		st.AdapterName = adapterNames[0]
	}
	seenAddr := map[string]struct{}{}
	for _, dev := range a.devices {
		if _, isSw2 := parseSwitch2Adv(dev.ManufacturerData); isSw2 {
			continue
		}
		if !isInputDevice(dev) || (!dev.Paired && !dev.Connected) {
			continue
		}
		addr := deviceAddress(dev)
		if addr == "" || a.switch2.HasAddress(addr) {
			continue
		}
		seenAddr[addr] = struct{}{}
		name := strings.TrimSpace(dev.Name)
		if name == "" {
			name = addr
		}
		if dev.Connected {
			st.ConnectedCount++
		}
		st.Devices = append(st.Devices, DeviceStatus{
			Address:   addr,
			Name:      name,
			Kind:      controllerKindLabel(dev),
			Connected: dev.Connected,
		})
	}
	for _, dev := range a.switch2.Devices() {
		if _, exists := seenAddr[dev.Address]; exists {
			continue
		}
		if dev.Connected {
			st.ConnectedCount++
		}
		st.Devices = append(st.Devices, dev)
	}
	slices.SortFunc(st.Devices, func(a, b DeviceStatus) int {
		if c := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return cmp.Compare(a.Address, b.Address)
	})

	a.statusMu.Lock()
	a.cachedStatus = st
	a.cachedPairingUntil = a.pairingUntil
	a.statusMu.Unlock()
}

func (a *agent) snapshot() Status {
	now := a.clock()
	a.statusMu.RLock()
	st := a.cachedStatus
	until := a.cachedPairingUntil
	if len(a.cachedStatus.Devices) > 0 {
		st.Devices = append([]DeviceStatus(nil), a.cachedStatus.Devices...)
	}
	a.statusMu.RUnlock()

	if !until.IsZero() && now.Before(until) {
		st.PairingActive = true
		st.PairingRemainingMS = until.Sub(now).Milliseconds()
	}
	return st
}
