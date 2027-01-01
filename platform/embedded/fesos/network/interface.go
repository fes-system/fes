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

	"github.com/soypat/lneto"
	gnet "github.com/usbarmory/go-net"
)

// Interface owns one board NIC for the lifetime of the image. The board must
// initialize a shared DMA arena outside Go's heap before Open is called.
// DMA must be mapped Normal memory; no buffer is returned to the allocator
// after the device begins DMA. This prototype polls rather than using IRQs.
type Interface struct {
	config       Config
	device       Device
	bridge       *Link
	ctx          context.Context
	stop         context.CancelCauseFunc
	irqEnabled   atomic.Bool
	leaseState   interfaceLease
	staticDNSMu  sync.RWMutex
	staticDNS    []string
	current      *atomic.Pointer[Interface]
	receiverDone chan struct{}
}

const (
	// The DE25 XGMAC RX ring has 32 descriptors. Keep the advertised receive
	// window to half that ring so a burst upload leaves headroom for packet-loop
	// scheduling and other traffic.
	fesosTCPWindowSegments = 16
	fesosTCPBufSize        = fesosTCPWindowSegments * (gnet.MTU - 40)
	fesosTCPQueueLen       = 32
)

func interfaceLnetoConfig() *gnet.LnetoConfig {
	cfg := gnet.DefaultLnetoStackConfig()
	cfg.Hostname = "fes-native"
	cfg.MaxActiveTCPPorts = 16
	cfg.MaxListenerConns = 24
	cfg.TCPBufferSize = fesosTCPBufSize
	cfg.TCPQueueSize = fesosTCPQueueLen
	return cfg
}

func newInterface(ctx context.Context, c Config, nic Device, lease DHCPLease, leaseAcquiredAt time.Time, hasLease bool, current *atomic.Pointer[Interface]) (*Interface, error) {
	cfg := interfaceLnetoConfig()
	runCtx, stop := context.WithCancelCause(ctx)
	iface := &Interface{config: c, device: nic, ctx: runCtx, stop: stop, current: current, receiverDone: make(chan struct{})}
	iface.leaseState.init(lease, leaseAcquiredAt, hasLease)
	backoff := func(consecutive uint) time.Duration {
		if !iface.irqEnabled.Load() || consecutive == 0 {
			return lneto.BackoffFlagGosched
		}
		return 5 * time.Millisecond
	}
	cfg.BackoffStack = backoff
	cfg.NewBackoffTCP = func() lneto.BackoffStrategy { return backoff }
	var err error
	var expired func() bool
	if hasLease {
		expired = iface.dhcpExpired
	}
	iface.bridge, err = newLink(cfg, nic, c.Address, nic.MAC(), c.Gateway, expired)
	if err != nil {
		stop(err)
		return nil, err
	}
	go func() {
		defer close(iface.receiverDone)
		err := iface.bridge.Start(runCtx)
		if err == nil {
			err = errors.New("network: receive loop stopped")
		}
		stop(err)
	}()
	return iface, nil
}

// Address returns the configured IPv4 CIDR address string.
func (i *Interface) Address() string { return i.config.Address }

// DNSServers returns configured IPv4 DNS servers (DHCP lease DNS first, then static DNS).
func (i *Interface) DNSServers() []netip.Addr {
	if i == nil {
		return nil
	}
	var raw []string
	if lease, ok := i.Lease(); ok && len(lease.DNS) > 0 {
		raw = lease.DNS
	} else {
		raw = i.getStaticDNS()
	}
	var out []netip.Addr
	for _, s := range raw {
		if addr, err := netip.ParseAddr(s); err == nil && addr.Is4() {
			out = append(out, addr)
		}
	}
	return out
}

// OpenUDP binds an IPv4 UDP socket on localPort (0 for ephemeral) over this
// interface's active *Link. Binding succeeds even while the link is paused so
// services set up during FPGA quiesce activate once Ethernet resumes.
func (i *Interface) OpenUDP(localPort uint16) (*UDPConn, error) {
	if i == nil || i.bridge == nil {
		return nil, ErrControl
	}
	if err := i.Err(); err != nil {
		return nil, err
	}
	return i.bridge.OpenUDP(localPort)
}

// ExchangeICMP sends an ICMPv4 Echo Request carrying payload to target and
// waits for the matching Echo Reply payload over this interface's active *Link.
func (i *Interface) ExchangeICMP(ctx context.Context, target netip.Addr, id, seq uint16, payload []byte) ([]byte, bool, error) {
	if i == nil || i.bridge == nil {
		return nil, false, ErrControl
	}
	if err := i.Err(); err != nil {
		return nil, false, err
	}
	return i.bridge.ExchangeICMP(ctx, target, id, seq, payload)
}

// SetStaticDNS stores DNSv4 servers used by ResolveA when no DHCP lease DNS is present.
func (i *Interface) SetStaticDNS(servers []string) {
	if i == nil {
		return
	}
	var out []string
	for _, s := range servers {
		if s != "" {
			out = append(out, s)
		}
	}
	i.staticDNSMu.Lock()
	i.staticDNS = out
	i.staticDNSMu.Unlock()
}

func (i *Interface) getStaticDNS() []string {
	if i == nil {
		return nil
	}
	i.staticDNSMu.RLock()
	defer i.staticDNSMu.RUnlock()
	if len(i.staticDNS) == 0 {
		return nil
	}
	return append([]string(nil), i.staticDNS...)
}

// Lease returns the acquired DHCPv4 lease and true if the interface was opened
// via DHCP, or the zero value and false for static IPv4 configurations.
func (i *Interface) Lease() (DHCPLease, bool) {
	if i == nil {
		return DHCPLease{}, false
	}
	return i.leaseState.get()
}

// NewLeaseRenewer creates an opt-in RFC 2131 DHCPv4 T1/T2 LeaseRenewer wired
// to this interface's active *Link (preserving its pause/DMA failure gate and
// original lease acquisition timestamp). Only one LeaseRenewer may be active on
// the interface at a time (concurrent Start calls fail with ErrRenewerActive
// until the active renewer stops or exits). Successful renewals synchronize back
// to Interface.Lease() and future renewer starts. If the lease expires, is
// NAK'd, or changes IP/gateway, the interface and link are halted immediately
// per RFC 2131 §4.4.5 so traffic stops using the unleased address.
// Returns ErrDHCPInvalidConfig if the interface was not opened via DHCP.
func (i *Interface) NewLeaseRenewer(cfg RenewConfig) (*LeaseRenewer, error) {
	if i == nil || i.bridge == nil || i.device == nil {
		return nil, fmt.Errorf("%w: interface has no active DHCP lease", ErrDHCPInvalidConfig)
	}
	if err := i.Err(); err != nil {
		return nil, err
	}
	return i.leaseState.newRenewer(i.bridge, i.device.MAC(), cfg, i.Err, func(err error) {
		i.bridge.fail(err)
		if i.stop != nil {
			i.stop(err)
		}
	})
}

// RenewLeaseOnce executes one RFC 2131 DHCPv4 RENEWING (rebind=false) or
// REBINDING (rebind=true) exchange over this interface's active *Link and
// synchronizes the renewed lease back to Interface.Lease(). Fails with
// ErrRenewerActive if another renewal or LeaseRenewer is already active, and
// halts the interface immediately on ErrLeaseNAK or ErrLeaseChanged.
func (i *Interface) RenewLeaseOnce(ctx context.Context, rebind bool, cfg RenewConfig) (DHCPLease, error) {
	if i == nil || i.bridge == nil || i.device == nil {
		return DHCPLease{}, fmt.Errorf("%w: interface has no active DHCP lease", ErrDHCPInvalidConfig)
	}
	return i.leaseState.renewOnce(ctx, i.bridge, i.device.MAC(), rebind, cfg, i.Err, func(err error) {
		i.bridge.fail(err)
		if i.stop != nil {
			i.stop(err)
		}
	})
}

// BindControl requires a trusted platform supplier and binds once. Ordinary
// OpenDevice and cancellation provide no DMA-drain capability themselves.
func (i *Interface) BindControl(dma DMAControl) (*Controller, error) {
	if i == nil || i.bridge == nil {
		return nil, ErrControl
	}
	if err := i.Err(); err != nil {
		return nil, err
	}
	return NewController(i.bridge, dma)
}

// Err reports cancellation or the first fatal driver error. Existing socket
// operations still need deadlines; new sockets fail immediately after Err.
func (i *Interface) Err() error {
	if err := i.device.Err(); err != nil {
		return err
	}
	if err := i.bridge.Err(); err != nil {
		return err
	}
	return context.Cause(i.ctx)
}

// Done closes when networking becomes unavailable. It is not a DMA fence;
// the device allocations remain reserved until reboot.
func (i *Interface) Done() <-chan struct{} { return i.ctx.Done() }

func (i *Interface) dhcpExpired() bool {
	l := &i.leaseState
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.acquiredAt.IsZero() || l.lease.LeaseDuration <= 0 || (l.lease.LeaseDuration < dhcpInfiniteLease && !time.Now().Before(l.acquiredAt.Add(l.lease.LeaseDuration)))
}

// RecoverDHCPAfterPause gives a paired launcher a fresh software endpoint when
// its C64 session spans a lease expiry. Only the existing exclusive hardware
// controller can install this policy or start the same device again.
func (i *Interface) RecoverDHCPAfterPause(c *Controller, lifetime context.Context, cfg DHCPConfig,
	withdraw func(), publish func(*Interface) error, unavailable func(error)) error {
	if i == nil || c == nil || c.state == nil || lifetime == nil || withdraw == nil || publish == nil || unavailable == nil ||
		i.current == nil || i.current.Load() != i || validateDHCPConfig(cfg) != nil {
		return ErrControl
	}
	state := c.state
	state.operation.Lock()
	defer state.operation.Unlock()
	if state.link != i.bridge || !state.assigned.Load() || state.lease != nil || state.paused {
		return ErrControl
	}
	if _, ok := i.Lease(); !ok {
		return ErrControl
	}
	active := i
	state.lease = &pauseLease{
		expired: func() bool { return active.dhcpExpired() },
		withdraw: func(ctx context.Context) error {
			// The controller has blocked both old packet directions. Stop all
			// application sockets, joins and taps before raw DHCP owns RX.
			active.stop(ErrLeaseExpired)
			withdraw()
			select {
			case <-active.receiverDone:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		acquire: func(ctx context.Context) (*Link, error) {
			if err := lifetime.Err(); err != nil {
				return nil, err
			}
			lease, at, err := acquireDHCPWithTime(ctx, active.device, cfg)
			if err != nil {
				var deviceErr dhcpDeviceError
				if errors.As(err, &deviceErr) {
					active.bridge.failDevice(deviceErr.err)
				}
				return nil, err
			}
			cfg4, err := staticConfig(lease.Address, lease.Gateway)
			if err != nil {
				return nil, err
			}
			fresh, err := newInterface(lifetime, cfg4, active.device, lease, at, true, active.current)
			if err != nil {
				return nil, err
			}
			fresh.irqEnabled.Store(active.irqEnabled.Load())
			if err = publish(fresh); err != nil {
				fresh.bridge.state.paused.Store(true)
				fresh.bridge.fail(err)
				fresh.stop(err)
				return fresh.bridge, err
			}
			fresh.current.Store(fresh)
			active = fresh
			return fresh.bridge, nil
		},
		unavailable: unavailable,
	}
	return nil
}
