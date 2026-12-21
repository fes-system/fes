// SPDX-License-Identifier: GPL-3.0-or-later

package network

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// LeaseRenewer runs an opt-in RFC 2131 T1/T2 DHCPv4 lease renewal loop.
// Creating a LeaseRenewer starts no background work until Start is called.
// An infinite lease (RFC 2131 §3.3, lease time 0xffffffff) is never renewed:
// the started renewer stays Running without sending until Stop or cancellation.
type LeaseRenewer struct {
	port        DHCPFramePort
	mac         string
	cfg         RenewConfig
	acquiredAt  time.Time
	onClaim     func() error
	onUpdate    func(DHCPLease, time.Time)
	onTerminal  func(error)
	onRelease   func()
	releaseOnce sync.Once

	mu       sync.Mutex
	started  bool
	stopped  bool
	lease    DHCPLease
	lastErr  error
	stopCh   chan struct{}
	linkUpCh chan struct{}
	wg       sync.WaitGroup
	running  atomic.Bool
	renewals atomic.Uint64
}

// NewLeaseRenewer validates inputs and returns an idle LeaseRenewer.
// If port enforces single-renewer ownership (such as *Link), ownership is
// claimed on Start and released automatically when the renewal loop exits.
func NewLeaseRenewer(port DHCPFramePort, mac string, initial DHCPLease, cfg RenewConfig) (*LeaseRenewer, error) {
	if port == nil {
		return nil, fmt.Errorf("%w: nil frame port", ErrDHCPInvalidConfig)
	}
	if _, err := parseUnicastMAC(mac); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDHCPInvalidConfig, err)
	}
	if _, err := staticConfig(initial.Address, initial.Gateway); err != nil {
		return nil, fmt.Errorf("%w: invalid initial lease: %v", ErrDHCPInvalidConfig, err)
	}
	serverIP, err := netip.ParseAddr(initial.Server)
	if err != nil || !serverIP.Is4() || serverIP.IsUnspecified() || serverIP.IsMulticast() {
		return nil, fmt.Errorf("%w: invalid lease server %q", ErrDHCPInvalidConfig, initial.Server)
	}
	if initial.LeaseDuration <= 0 {
		return nil, fmt.Errorf("%w: lease duration must be > 0", ErrDHCPInvalidConfig)
	}
	if err := validateRenewConfig(cfg); err != nil {
		return nil, err
	}
	var onClaim func() error
	var onRelease func()
	if claimer, ok := port.(renewerClaimer); ok {
		onClaim = func() error {
			if !claimer.claimRenewer() {
				return ErrRenewerActive
			}
			return nil
		}
		onRelease = claimer.releaseRenewer
	}
	acquiredAt := cfg.AcquiredAt
	if acquiredAt.IsZero() {
		acquiredAt = time.Now()
	}
	return &LeaseRenewer{
		port:       port,
		mac:        mac,
		cfg:        cfg,
		acquiredAt: acquiredAt,
		onClaim:    onClaim,
		onRelease:  onRelease,
		lease:      cloneLease(initial),
		stopCh:     make(chan struct{}),
		linkUpCh:   make(chan struct{}, 1),
	}, nil
}

// NotifyLinkUp signals that the underlying Ethernet carrier returned (for
// example from xgmac.Config.OnLinkChange). For a finite DHCP lease awaiting T1,
// the renewer then broadcasts one RFC 2131 INIT-REBOOT DHCPREQUEST (ciaddr 0,
// the lease address in option 50, no server identifier), debounced by
// LinkUpDebounce and bounded by LinkUpProbeTimeout. A DHCPACK refreshes the
// lease; a DHCPNAK from any server, or an ACK for another address or gateway,
// halts the link. RFC 2131 §4.3.2 asks a server to NAK this form when the
// address is on the wrong network, so a kit moved to another subnet halts once
// a server there answers. A server may stay silent instead (RFC 2131 §3.2: one
// whose information is not guaranteed to be accurate SHOULD NOT respond); with
// no answer within LinkUpProbeTimeout the still-valid lease stays in place
// until T1/T2. Safe to call from any goroutine or callback.
func (r *LeaseRenewer) NotifyLinkUp() {
	if r == nil || r.linkUpCh == nil {
		return
	}
	select {
	case r.linkUpCh <- struct{}{}:
	default:
	}
}

// Start launches the background T1/T2 renewal goroutine. Fails closed if already
// started, previously stopped, or another renewer is already active on the same
// Interface or Link. Pre-start rejections never leak ownership.
func (r *LeaseRenewer) Start(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("%w: nil context", ErrDHCPInvalidConfig)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return ErrRenewerStopped
	}
	if r.started {
		return ErrRenewerStarted
	}
	if r.onClaim != nil {
		if err := r.onClaim(); err != nil {
			return err
		}
	}
	r.started = true
	r.running.Store(true)
	r.wg.Add(1)
	go r.loop(ctx)
	return nil
}

// Stop halts background renewal and waits for the goroutine (including any
// in-flight OnRenew/OnError callback) to exit. Idempotent. Callbacks must not
// call Stop synchronously.
func (r *LeaseRenewer) Stop() {
	r.mu.Lock()
	if !r.stopped {
		r.stopped = true
		close(r.stopCh)
	}
	r.mu.Unlock()
	r.wg.Wait()
}

func (r *LeaseRenewer) release() {
	r.releaseOnce.Do(func() {
		if r.onRelease != nil {
			r.onRelease()
		}
	})
}

// Running reports whether the background renewal goroutine is active.
func (r *LeaseRenewer) Running() bool { return r.running.Load() }

// Renewals reports the count of completed lease renewals since Start.
func (r *LeaseRenewer) Renewals() uint64 { return r.renewals.Load() }

// Lease returns a snapshot of the most recent active DHCPv4 lease.
func (r *LeaseRenewer) Lease() DHCPLease {
	r.mu.Lock()
	defer r.mu.Unlock()
	return cloneLease(r.lease)
}

// Err returns the first terminal error that stopped renewal.
func (r *LeaseRenewer) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastErr
}

func (r *LeaseRenewer) fail(err error) {
	r.mu.Lock()
	if r.lastErr == nil {
		r.lastErr = err
	}
	r.mu.Unlock()
	// RFC 2131 §4.4.5: stop network processing immediately when a lease expires,
	// is NAK'd, or changes address so the stack never transmits with an unleased IP.
	if r.onTerminal != nil {
		r.onTerminal(err)
	} else if f, ok := r.port.(interface{ fail(error) }); ok {
		f.fail(err)
	}
	if r.cfg.OnError != nil {
		r.cfg.OnError(err)
	}
}

// leaseTimers returns the RFC 2131 §4.4.5 T1 (RENEWING) and T2 (REBINDING)
// offsets from lease acquisition. renew is false for an infinite lease
// (RFC 2131 §3.3), which is never renewed whatever options 58/59 say.
func leaseTimers(l DHCPLease) (t1, t2 time.Duration, renew bool) {
	d := l.LeaseDuration
	if d >= dhcpInfiniteLease {
		return 0, 0, false
	}
	t1 = d / 2
	t2 = d - d/8 // 7/8 of d; d*7 overflows int64 for leases over ~1.32e9 s
	if l.RenewalTime > 0 && l.RenewalTime < d {
		t1 = l.RenewalTime
	}
	if l.RebindTime > 0 && l.RebindTime < d {
		t2 = l.RebindTime
	}
	if t2 < t1 {
		t1 = t2
	}
	if t1 <= 0 {
		t1 = time.Millisecond
	}
	if t2 <= 0 {
		t2 = d
	}
	return t1, t2, true
}

func (r *LeaseRenewer) loop(parent context.Context) {
	defer func() {
		r.release()
		r.running.Store(false)
		r.wg.Done()
	}()

	runCtx, cancel := context.WithCancel(parent)
	defer cancel()
	go func() {
		select {
		case <-r.stopCh:
			cancel()
		case <-runCtx.Done():
		}
	}()

	acquiredAt := r.acquiredAt
	loopCfg := r.cfg
	debounce := loopCfg.LinkUpDebounce
	if debounce == 0 {
		debounce = defaultLinkUpDebounce
	}
	probeTimeout := loopCfg.LinkUpProbeTimeout
	if probeTimeout == 0 {
		probeTimeout = defaultLinkUpProbeTimeout
	}
	var lastLinkProbe time.Time
	for {
		current := r.Lease()
		t1, t2, renew := leaseTimers(current)
		if !renew {
			// Infinite lease: nothing to renew; idle until Stop or cancellation.
			<-runCtx.Done()
			return
		}
		t1At := acquiredAt.Add(t1)
		t2At := acquiredAt.Add(t2)
		expireAt := acquiredAt.Add(current.LeaseDuration)

		applyRenewal := func(nextLease DHCPLease, sentAt time.Time) {
			if nextLease.Server != current.Server {
				loopCfg.ServerMAC = ""
			}
			acquiredAt = sentAt
			r.mu.Lock()
			r.lease = cloneLease(nextLease)
			r.mu.Unlock()
			if r.onUpdate != nil {
				r.onUpdate(cloneLease(nextLease), acquiredAt)
			}
			r.renewals.Add(1)
			if r.cfg.OnRenew != nil {
				r.cfg.OnRenew(cloneLease(nextLease))
			}
		}

		renewedOnLinkUp := false
		for {
			status, ok := waitUntilOrLinkUp(runCtx, t1At, r.linkUpCh)
			if !ok {
				return
			}
			if status == waitReachedTarget {
				break
			}
			if !lastLinkProbe.IsZero() {
				if since := time.Since(lastLinkProbe); since < debounce {
					rem := debounce - since
					target := time.Now().Add(rem)
					if t1At.Before(target) {
						target = t1At
					}
					if !waitUntil(runCtx, target) {
						return
					}
					if !time.Now().Before(t1At) {
						break
					}
				}
			}
			drainSignal(r.linkUpCh)
			lastLinkProbe = time.Now()
			probeDeadline := lastLinkProbe.Add(probeTimeout)
			if t2At.Before(probeDeadline) {
				probeDeadline = t2At
			}
			probeCtx, probeCancel := context.WithDeadline(runCtx, probeDeadline)
			// INIT-REBOOT, not REBINDING: RFC 2131 §4.3.2 asks a server on the
			// network the kit now sits on to NAK this form when the lease address
			// is on the wrong network, and sets no such rule for REBINDING.
			nextLease, sentAt, err := renewDHCPOnceWithTime(probeCtx, r.port, r.mac, current, requestInitReboot, loopCfg)
			probeCancel()
			if err == nil {
				applyRenewal(nextLease, sentAt)
				renewedOnLinkUp = true
				break
			}
			if runCtx.Err() != nil {
				return
			}
			if errors.Is(err, context.DeadlineExceeded) && r.port.Err() == nil {
				// No ACK or NAK on link return: RFC 2131 §4.4.2 lets the client keep
				// using the unexpired lease, so a silent probe keeps it alive.
				if !time.Now().Before(t1At) {
					break
				}
				continue
			}
			if portErr := r.port.Err(); portErr != nil && errors.Is(err, context.DeadlineExceeded) {
				err = portErr
			}
			r.fail(err)
			return
		}
		if renewedOnLinkUp {
			continue
		}

		// Phase 1: T1 RENEWING (unicast if ServerMAC known) until T2.
		t1Ctx, t1Cancel := context.WithDeadline(runCtx, t2At)
		nextLease, sentAt, err := renewDHCPOnceWithTime(t1Ctx, r.port, r.mac, current, requestRenewing, loopCfg)
		t1Cancel()
		if err == nil {
			applyRenewal(nextLease, sentAt)
			continue
		}
		if runCtx.Err() != nil {
			return
		}
		if !errors.Is(err, context.DeadlineExceeded) || r.port.Err() != nil {
			if portErr := r.port.Err(); portErr != nil && errors.Is(err, context.DeadlineExceeded) {
				err = portErr
			}
			r.fail(err)
			return
		}

		// Phase 2: T2 REBINDING (broadcast) until lease expiry.
		t2Ctx, t2Cancel := context.WithDeadline(runCtx, expireAt)
		nextLease, sentAt, err = renewDHCPOnceWithTime(t2Ctx, r.port, r.mac, current, requestRebinding, loopCfg)
		t2Cancel()
		if err == nil {
			applyRenewal(nextLease, sentAt)
			continue
		}
		if runCtx.Err() != nil {
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			r.fail(ErrLeaseExpired)
		} else {
			r.fail(err)
		}
		return
	}
}

type waitOutcome uint8

const (
	waitReachedTarget waitOutcome = iota
	waitLinkUp
)

func drainSignal(ch <-chan struct{}) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

func waitUntilOrLinkUp(ctx context.Context, target time.Time, linkUp <-chan struct{}) (waitOutcome, bool) {
	d := time.Until(target)
	if d <= 0 {
		return waitReachedTarget, ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return waitReachedTarget, false
	case <-timer.C:
		return waitReachedTarget, true
	case <-linkUp:
		return waitLinkUp, true
	}
}

func waitUntil(ctx context.Context, target time.Time) bool {
	d := time.Until(target)
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
