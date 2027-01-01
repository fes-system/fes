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

// An outstanding operation belongs to one BlueZ owner. Cancellation frees a
// slot promptly on daemon restart; the unique destination also prevents an
// old call from being delivered to the new daemon before the signal arrives.
func (a *agent) resetReconnectContext(ctx context.Context) {
	if a.reconnectCancel != nil {
		a.reconnectCancel()
	}
	a.reconnectCtx, a.reconnectCancel = context.WithCancel(ctx)
}

func (a *agent) resetPairingContext(ctx context.Context) {
	if a.pairingCancel != nil {
		a.pairingCancel()
	}
	a.pairingCtx, a.pairingCancel = context.WithCancel(ctx)
}

func (a *agent) invalidateDevice(devicePath string) {
	if a.deviceGeneration == nil {
		a.deviceGeneration = map[string]uint64{}
	}
	a.deviceGeneration[devicePath]++
}

func (a *agent) reconnect(ctx context.Context, dev devInfo, owner string, generation uint64) {
	trustErr := a.callVoid(ctx, owner, dev.Path, propsIface, "Set", "ssv", bodyProp(deviceIface, "Trusted", "b", true, 0), 10*time.Second)
	var err error
	if ctx.Err() == nil {
		err = a.callVoid(ctx, owner, dev.Path, deviceIface, "Connect", "", nil, 35*time.Second)
	} else {
		err = ctx.Err()
	}
	// At most maxReconnects workers exist, and the channel has that many
	// slots, so shutdown does not leave a worker blocked on result delivery.
	a.reconnectDone <- reconnectResult{dev: dev, owner: owner, generation: generation, trustErr: trustErr, err: err}
}

func (a *agent) handleReconnectResult(ctx context.Context, result reconnectResult) error {
	// A reply and earlier BlueZ signals can both be queued when select wakes.
	// Process those signals first so a removed/replaced device or BlueZ owner
	// invalidates an old missing-key result before it can remove a bond.
	if err := a.handleSignals(ctx); err != nil {
		return err
	}
	a.finishReconnect(ctx, result)
	return nil
}

func (a *agent) finishReconnect(ctx context.Context, result reconnectResult) {
	a.reconnects--
	a.attempts.Finish(result.dev.Path, false, time.Now())
	// The response belongs to the BlueZ owner captured at dispatch. In
	// particular, never remove a bond from a newly restarted daemon.
	if result.owner != a.bluezOwner || result.generation != a.deviceGeneration[result.dev.Path] {
		a.attempts.ForgetConnect(result.dev.Path)
		return
	}
	if device, exists := a.devices[result.dev.Path]; !exists || !device.Paired || device.Connected {
		return
	}
	if result.trustErr != nil {
		a.logf("trust:"+result.dev.Path, "bluetooth: trust %s: %v", result.dev.Path, result.trustErr)
	}
	if result.err == nil || isName(result.err, "org.bluez.Error.AlreadyConnected") {
		return
	}
	if result.dev.Paired && isInputDevice(result.dev) && isStaleBondError(result.err) && a.claimStaleBondRemoval(result.dev.Path) {
		adapterPath := path.Dir(result.dev.Path)
		log.Printf("bluetooth: removing stale bond for %s after missing-key error: %v", result.dev.Path, result.err)
		if err := a.callVoid(ctx, result.owner, adapterPath, adapterIface, "RemoveDevice", "o", bodyPath(result.dev.Path), 10*time.Second); err != nil {
			a.releaseStaleBondRemoval(result.dev.Path)
			a.logf("remove-stale-bond:"+result.dev.Path, "bluetooth: remove stale bond %s: %v", result.dev.Path, err)
		} else {
			a.invalidateDevice(result.dev.Path)
			delete(a.devices, result.dev.Path)
			delete(a.pairDisconnected, result.dev.Path)
			a.attempts.AllowPairAfterBondRemoval(result.dev.Path)
			a.publishSnapshot()
		}
		return
	}
	a.logf("connect:"+result.dev.Path, "bluetooth: connect %s: %v", result.dev.Path, result.err)
}

func (a *agent) pairAndConnect(ctx context.Context, dev devInfo, owner string, generation uint64) {
	res := a.runPairDevice(ctx, owner, dev, pairCallTimeout)
	res.generation = generation
	if res.pairErr != nil {
		a.pairDone <- res
		return
	}
	if ctx.Err() != nil {
		res.connectErr = ctx.Err()
		a.pairDone <- res
		return
	}
	res.trustErr = a.callVoid(ctx, owner, dev.Path, propsIface, "Set", "ssv", bodyProp(deviceIface, "Trusted", "b", true, 0), 10*time.Second)
	if ctx.Err() != nil {
		res.connectErr = ctx.Err()
		a.pairDone <- res
		return
	}
	log.Printf("bluetooth: connecting %s %s", dev.Path, dev.Name)
	res.connectErr = a.callVoid(ctx, owner, dev.Path, deviceIface, "Connect", "", nil, 35*time.Second)
	a.pairDone <- res
}

func (a *agent) handlePairResult(ctx context.Context, result pairResult) error {
	if err := a.handleSignals(ctx); err != nil {
		return err
	}
	a.finishPair(ctx, result)
	return nil
}

func (a *agent) finishPair(ctx context.Context, result pairResult) {
	a.pairs--
	delete(a.activePairAdapters, path.Dir(result.dev.Path))
	disconnected := a.pairDisconnected[result.dev.Path]
	delete(a.pairDisconnected, result.dev.Path)
	if result.owner != a.bluezOwner || result.generation != a.deviceGeneration[result.dev.Path] {
		a.attempts.Finish(result.dev.Path, false, time.Now())
		if a.clearPasskey(result.dev.Path) {
			a.publishSnapshot()
		}
		return
	}
	pairSucceeded := result.pairErr == nil
	a.attempts.Finish(result.dev.Path, pairSucceeded, time.Now())
	a.applyPairOutcome(result)
	if !pairSucceeded {
		if a.clearPasskey(result.dev.Path) {
			a.publishSnapshot()
		}
		a.logf("pair:"+result.dev.Path, "bluetooth: pair %s: %v", result.dev.Path, result.pairErr)
		return
	}
	a.clearPasskey(result.dev.Path)
	a.attempts.ForgetConnect(result.dev.Path)
	a.resetStaleBondRemoval(result.dev.Path)
	a.allowCall(result.dev.Path)
	dev := result.dev
	if existing, ok := a.devices[result.dev.Path]; ok {
		dev = existing
	}
	dev.Paired = true
	a.pairedAddress = deviceAddress(dev)
	if result.trustErr != nil {
		a.logf("trust:"+dev.Path, "bluetooth: trust %s: %v", dev.Path, result.trustErr)
	}
	if result.connectErr != nil && !isName(result.connectErr, "org.bluez.Error.AlreadyConnected") {
		a.devices[dev.Path] = dev
		a.publishSnapshot()
		a.logf("connect:"+dev.Path, "bluetooth: connect %s: %v", dev.Path, result.connectErr)
		if disconnected && !dev.Connected {
			a.act(ctx, dev)
		}
		return
	}
	if !disconnected {
		dev.Connected = true
	}
	a.devices[dev.Path] = dev
	a.publishSnapshot()
	if !dev.Connected {
		a.act(ctx, dev)
	}
}

func (a *agent) applyPairOutcome(result pairResult) {
	adapterPath := path.Dir(result.dev.Path)
	if result.pendingCancel {
		if a.pendingPairingCancel == nil {
			a.pendingPairingCancel = map[string]struct{}{}
		}
		a.pendingPairingCancel[result.dev.Path] = struct{}{}
		delete(a.configuredAdapters, adapterPath)
		return
	}
	if result.restoreFailedAfterPair {
		delete(a.configuredAdapters, adapterPath)
		a.logf("restore-pairable:"+adapterPath, "bluetooth: restore adapter pairability %s after successful pairing: %v", adapterPath, result.restoreErr)
	}
}

// runPairDevice enables the adapter's bondable state only while pairing an
// unpaired, policy-approved controller. BlueZ otherwise can complete a
// temporary pairing without persisting its link key. Restore the idle state
// even if Pair fails or the caller is cancelled.
func (a *agent) runPairDevice(ctx context.Context, dest string, dev devInfo, timeout time.Duration) pairResult {
	if dest == "" {
		dest = bluezDest
	}
	adapterPath := path.Dir(dev.Path)
	res := pairResult{dev: dev, owner: dest}
	if err := a.setAdapterPairableDest(ctx, dest, adapterPath, true); err != nil {
		enableErr := fmt.Errorf("enable adapter bondability: %w", err)
		if restoreErr := a.restoreAdapterPairableDest(dest, adapterPath); restoreErr != nil {
			res.pairErr = errors.Join(enableErr, fmt.Errorf("restore adapter pairability: %w", restoreErr))
			return res
		}
		res.pairErr = enableErr
		return res
	}
	pairErr := a.callVoid(ctx, dest, dev.Path, deviceIface, "Pair", "", nil, timeout)
	if pairErr != nil {
		var bluezErr *dbusError
		if !errors.As(pairErr, &bluezErr) {
			if cancelErr := a.cancelPairingDest(dest, dev.Path); cancelErr != nil {
				res.pairErr = errors.Join(pairErr, fmt.Errorf("cancel pairing before restoring adapter bondability: %w", cancelErr))
				res.pendingCancel = true
				return res
			}
		}
	}
	restoreErr := a.restoreAdapterPairableDest(dest, adapterPath)
	if pairErr != nil {
		if restoreErr != nil {
			res.pairErr = errors.Join(pairErr, fmt.Errorf("restore adapter pairability: %w", restoreErr))
			return res
		}
		res.pairErr = pairErr
		return res
	}
	if restoreErr != nil {
		// Pair has already created the bond. Retry transient restoration errors,
		// but keep the successful pairing path moving even if BlueZ still refuses
		// to restore its idle state. The next adapter refresh will configure it
		// again because this entry is no longer marked configured.
		if retryErr := a.restoreAdapterPairableDest(dest, adapterPath); retryErr != nil {
			restoreErr = errors.Join(restoreErr, retryErr)
		} else {
			return res
		}
		res.restoreFailedAfterPair = true
		res.restoreErr = restoreErr
	}
	return res
}

func (a *agent) restoreAdapterPairable(adapterPath string) error {
	return a.restoreAdapterPairableDest(bluezDest, adapterPath)
}

func (a *agent) restoreAdapterPairableDest(dest, adapterPath string) error {
	if dest == "" {
		dest = bluezDest
	}
	cleanupCtx, cancel := context.WithTimeout(context.Background(), pairCleanupTimeout)
	defer cancel()
	return a.setAdapterPairableDest(cleanupCtx, dest, adapterPath, false)
}

func (a *agent) cancelPairing(devicePath string) error {
	return a.cancelPairingDest(bluezDest, devicePath)
}

func (a *agent) cancelPairingDest(dest, devicePath string) error {
	if dest == "" {
		dest = bluezDest
	}
	cleanupCtx, cancel := context.WithTimeout(context.Background(), pairCleanupTimeout)
	defer cancel()
	err := a.callVoid(cleanupCtx, dest, devicePath, deviceIface, "CancelPairing", "", nil, pairCleanupTimeout)
	if isName(err, "org.bluez.Error.DoesNotExist") {
		return nil
	}
	return err
}

func (a *agent) setAdapterPairableDest(ctx context.Context, dest, adapterPath string, pairable bool) error {
	if dest == "" {
		dest = bluezDest
	}
	return a.callVoid(ctx, dest, adapterPath, propsIface, "Set", "ssv",
		bodyProp(adapterIface, "Pairable", "b", pairable, 0), 10*time.Second)
}

func (a *agent) claimStaleBondRemoval(devicePath string) bool {
	a.staleBondMu.Lock()
	defer a.staleBondMu.Unlock()
	if a.staleBondRemoved == nil {
		a.staleBondRemoved = map[string]struct{}{}
	}
	if a.staleBondRemovalAttempts == nil {
		a.staleBondRemovalAttempts = map[string]int{}
	}
	if _, exists := a.staleBondRemoved[devicePath]; exists {
		return false
	}
	if a.staleBondRemovalAttempts[devicePath] >= staleBondRemovalMax {
		return false
	}
	a.staleBondRemovalAttempts[devicePath]++
	a.staleBondRemoved[devicePath] = struct{}{}
	return true
}

func (a *agent) releaseStaleBondRemoval(devicePath string) {
	a.staleBondMu.Lock()
	defer a.staleBondMu.Unlock()
	delete(a.staleBondRemoved, devicePath)
}

// A successful pairing creates a fresh bond. Clear the current-bond claim,
// while retaining the cumulative cap to prevent an unbounded remove/pair loop.
func (a *agent) resetStaleBondRemoval(devicePath string) {
	a.releaseStaleBondRemoval(devicePath)
}

// BlueZ owner changes invalidate in-flight claims but preserve the attempt cap.
func (a *agent) resetStaleBondRemovalClaims() {
	a.staleBondMu.Lock()
	defer a.staleBondMu.Unlock()
	a.staleBondRemoved = map[string]struct{}{}
}

func isStaleBondError(err error) bool {
	if err == nil {
		return false
	}
	var bluezErr *dbusError
	if !errors.As(err, &bluezErr) {
		return false
	}
	message := strings.ToLower(bluezErr.Message)
	return strings.Contains(message, "key missing") || strings.Contains(message, "missing key") ||
		strings.Contains(message, "key-missing") || strings.Contains(message, "key_missing")
}
