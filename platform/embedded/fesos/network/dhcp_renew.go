// SPDX-License-Identifier: GPL-3.0-or-later

package network

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"time"
)

const (
	// RFC 2131 §4.4.5 recommends waiting half of the remaining time until T2 or
	// lease expiration, down to a minimum of 60 seconds, between renewal retries.
	defaultRenewMinInterval = 60 * time.Second
	// Short pause-aware retry used when SendRawFrame reports ErrPaused (e.g. during
	// FPGA reconfiguration) so no request was actually transmitted on the wire.
	defaultRenewPausedRetry = 250 * time.Millisecond
	// Default cooldown and probe bound for link-up DHCP lease verification.
	defaultLinkUpDebounce     = 5 * time.Second
	defaultLinkUpProbeTimeout = 10 * time.Second
	// RFC 2131 §3.3 reserves lease time 0xffffffff seconds (option 51) for an
	// infinite lease, which never expires and is never renewed. leaseTimers
	// treats any duration at or above it as infinite.
	dhcpInfiniteLease = time.Duration(0xffffffff) * time.Second
)

var (
	// ErrLeaseNAK is returned when a DHCP server rejects renewal, rebind or a
	// link-up INIT-REBOOT verification with DHCPNAK.
	ErrLeaseNAK = errors.New("network: DHCP renewal rejected with NAK")
	// ErrLeaseChanged is returned when renewal yields a different IP prefix or gateway
	// than the currently configured IP stack address.
	ErrLeaseChanged = errors.New("network: DHCP renewal changed IP address or gateway")
	// ErrLeaseExpired is returned when neither T1 renewal nor T2 rebind succeeded before expiry.
	ErrLeaseExpired = errors.New("network: DHCP lease expired")
	// ErrRenewerStarted is returned when LeaseRenewer.Start is called more than once.
	ErrRenewerStarted = errors.New("network: DHCP lease renewer already started")
	// ErrRenewerStopped is returned when LeaseRenewer.Start is called after Stop.
	ErrRenewerStopped = errors.New("network: DHCP lease renewer stopped")
	// ErrRenewerActive is returned when another LeaseRenewer already owns the Interface or Link.
	ErrRenewerActive = errors.New("network: DHCP lease renewer already active")
)

type renewerClaimer interface {
	claimRenewer() bool
	releaseRenewer()
}

// DHCPFramePort is the minimal raw Ethernet frame interface used by DHCP renewal
// over an active Link (satisfied by *Link).
type DHCPFramePort interface {
	SendRawFrame(frame []byte) error
	AddTap(fn func(frame []byte)) (remove func())
	Err() error
}

var _ DHCPFramePort = (*Link)(nil)

// RenewConfig configures RFC 2131 DHCPv4 T1/T2 lease renewal.
type RenewConfig struct {
	Hostname           string          // Optional option 12 hostname (default "fes-native")
	ServerMAC          string          // Optional unicast DHCP server MAC for T1 renew (empty -> broadcast)
	RetryInterval      time.Duration   // Minimum retransmit floor for RFC 2131 §4.4.5 remaining-time pacing (default 60s)
	AcquiredAt         time.Time       // Time the initial lease was granted (zero -> time.Now() at NewLeaseRenewer)
	XID                uint32          // Optional fixed transaction ID for deterministic tests (0 -> random)
	LinkUpDebounce     time.Duration   // Minimum cooldown between NotifyLinkUp()-triggered verifications (default 5s)
	LinkUpProbeTimeout time.Duration   // Maximum duration of a NotifyLinkUp() INIT-REBOOT verification (default 10s)
	OnRenew            func(DHCPLease) // Optional callback invoked after each successful renewal; must not call Stop synchronously.
	OnError            func(error)     // Optional callback invoked when renewal terminates with error; must not call Stop synchronously.
}

// RenewDHCPOnce executes one RFC 2131 RENEWING (rebind=false) or REBINDING
// (rebind=true) DHCPREQUEST -> DHCPACK/DHCPNAK exchange over port.
func RenewDHCPOnce(ctx context.Context, port DHCPFramePort, macStr string, current DHCPLease, rebind bool, cfg RenewConfig) (DHCPLease, error) {
	lease, _, err := renewDHCPOnceWithTime(ctx, port, macStr, current, renewRequestState(rebind), cfg)
	return lease, err
}

// dhcpRequestState is the RFC 2131 §4.3.2 client state a DHCPREQUEST for an
// already-held lease is sent from. It fixes the request's wire form and whose
// replies count.
type dhcpRequestState uint8

const (
	// requestRenewing (T1): ciaddr and the IPv4 source carry the lease address
	// and there is no option 50. Unicast to the leasing server when ServerMAC is
	// known, otherwise broadcast; only that server's replies count.
	requestRenewing dhcpRequestState = iota
	// requestRebinding (T2): the RENEWING form, always broadcast; any server
	// may answer.
	requestRebinding
	// requestInitReboot (link-up verification): ciaddr and the IPv4 source are
	// zero and option 50 carries the lease address, with no server identifier;
	// always broadcast, and any server may answer. RFC 2131 §4.3.2 asks a server
	// to NAK this form when the address is on the wrong network. It sets no such
	// rule for the RENEWING/REBINDING form, whose ciaddr a server on another
	// network has no lease for and need not answer.
	requestInitReboot
)

func renewRequestState(rebind bool) dhcpRequestState {
	if rebind {
		return requestRebinding
	}
	return requestRenewing
}

func renewDHCPOnceWithTime(ctx context.Context, port DHCPFramePort, macStr string, current DHCPLease, state dhcpRequestState, cfg RenewConfig) (DHCPLease, time.Time, error) {
	if ctx == nil || port == nil {
		return DHCPLease{}, time.Time{}, fmt.Errorf("%w: nil context or port", ErrDHCPInvalidConfig)
	}
	if err := ctx.Err(); err != nil {
		return DHCPLease{}, time.Time{}, err
	}
	mac, err := parseUnicastMAC(macStr)
	if err != nil {
		return DHCPLease{}, time.Time{}, fmt.Errorf("%w: %v", ErrDHCPInvalidConfig, err)
	}
	if err := validateRenewConfig(cfg); err != nil {
		return DHCPLease{}, time.Time{}, err
	}
	if _, err := staticConfig(current.Address, current.Gateway); err != nil {
		return DHCPLease{}, time.Time{}, fmt.Errorf("%w: invalid current lease: %v", ErrDHCPInvalidConfig, err)
	}
	prefix := netip.MustParsePrefix(current.Address)
	serverIP, err := netip.ParseAddr(current.Server)
	if err != nil || !serverIP.Is4() || serverIP.IsUnspecified() || serverIP.IsMulticast() {
		return DHCPLease{}, time.Time{}, fmt.Errorf("%w: invalid lease server %q", ErrDHCPInvalidConfig, current.Server)
	}

	var dstMAC [6]byte
	var dstIP [4]byte
	useBroadcast := state != requestRenewing || cfg.ServerMAC == ""
	if useBroadcast {
		dstMAC = broadcastMAC
		dstIP = [4]byte{255, 255, 255, 255}
	} else {
		dstMAC, err = parseUnicastMAC(cfg.ServerMAC)
		if err != nil {
			return DHCPLease{}, time.Time{}, fmt.Errorf("%w: invalid ServerMAC: %v", ErrDHCPInvalidConfig, err)
		}
		dstIP = serverIP.As4()
	}

	hostname := cfg.Hostname
	if hostname == "" {
		hostname = "fes-native"
	}
	minInterval := cfg.RetryInterval
	if minInterval == 0 {
		minInterval = defaultRenewMinInterval
	}
	xid := cfg.XID
	if xid == 0 {
		xid = randomXID()
	}

	txFrame := buildDHCPRenewFrame(state, mac, dstMAC, prefix.Addr().As4(), dstIP, xid, hostname, useBroadcast)
	expectedServer := serverIP.As4()
	deadline, hasDeadline := ctx.Deadline()

	type renewResult struct {
		lease      DHCPLease
		receivedAt time.Time
		err        error
	}
	replyCh := make(chan renewResult, 1)
	remove := port.AddTap(func(frame []byte) {
		receivedAt := time.Now()
		reply, ok := parseDHCPFrame(frame, mac, xid)
		if !ok {
			return
		}
		switch reply.msgType {
		case dhcpMsgNak:
			if state == requestRenewing && reply.hasServer && reply.serverID != expectedServer {
				return
			}
			select {
			case replyCh <- renewResult{receivedAt: receivedAt, err: ErrLeaseNAK}:
			default:
			}
		case dhcpMsgAck:
			if state == requestRenewing && reply.hasServer && reply.serverID != expectedServer {
				return
			}
			lease, ok := mergeRenewedLease(current, reply)
			if !ok {
				return
			}
			if lease.Address != current.Address || lease.Gateway != current.Gateway {
				select {
				case replyCh <- renewResult{receivedAt: receivedAt, err: ErrLeaseChanged}:
				default:
				}
				return
			}
			select {
			case replyCh <- renewResult{lease: lease, receivedAt: receivedAt}:
			default:
			}
		}
	})
	defer remove()

	var requestSentAt time.Time
	for {
		if err := ctx.Err(); err != nil {
			return DHCPLease{}, time.Time{}, err
		}
		if err := port.Err(); err != nil {
			return DHCPLease{}, time.Time{}, err
		}
		attemptAt := time.Now()
		paused := false
		if err := port.SendRawFrame(txFrame); err != nil {
			// If traffic is temporarily paused (e.g., FPGA reconfiguration), wait briefly
			// and retry rather than applying RFC 2131 unanswered-request backoff.
			if !errors.Is(err, ErrPaused) {
				return DHCPLease{}, time.Time{}, err
			}
			paused = true
		} else if requestSentAt.IsZero() {
			// RFC 2131 §4.4.5: anchor renewed T1/T2/expiration conservatively to when
			// the DHCPREQUEST for this XID was first transmitted.
			requestSentAt = attemptAt
		}
		var wait time.Duration
		if paused {
			pauseRetry := defaultRenewPausedRetry
			if minInterval < pauseRetry {
				pauseRetry = minInterval
			}
			wait = boundedWait(ctx, pauseRetry)
		} else {
			wait = nextRenewWait(ctx, minInterval)
		}
		if wait <= 0 {
			if err := ctx.Err(); err != nil {
				return DHCPLease{}, time.Time{}, err
			}
			return DHCPLease{}, time.Time{}, context.DeadlineExceeded
		}
		timer := time.NewTimer(wait)
		select {
		case res := <-replyCh:
			timer.Stop()
			if err := ctx.Err(); err != nil {
				return DHCPLease{}, time.Time{}, err
			}
			if res.err == nil && hasDeadline && (!res.receivedAt.Before(deadline) || !time.Now().Before(deadline)) {
				return DHCPLease{}, time.Time{}, context.DeadlineExceeded
			}
			if requestSentAt.IsZero() {
				requestSentAt = attemptAt
			}
			return res.lease, requestSentAt, res.err
		case <-ctx.Done():
			timer.Stop()
			return DHCPLease{}, time.Time{}, ctx.Err()
		case <-timer.C:
		}
	}
}

// boundedWait clamps d to the remaining context deadline if one is set.
func boundedWait(ctx context.Context, d time.Duration) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return d
	}
	rem := time.Until(deadline)
	if rem <= 0 {
		return 0
	}
	if d > rem {
		return rem
	}
	return d
}

// nextRenewWait implements RFC 2131 §4.4.5 retransmission pacing: half of the
// remaining phase duration down to minInterval (default 60s), never exceeding
// the remaining deadline.
func nextRenewWait(ctx context.Context, minInterval time.Duration) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return minInterval
	}
	rem := time.Until(deadline)
	if rem <= 0 {
		return 0
	}
	wait := rem / 2
	if wait < minInterval {
		wait = minInterval
	}
	if wait > rem {
		wait = rem
	}
	return wait
}

func validateRenewConfig(cfg RenewConfig) error {
	if cfg.RetryInterval < 0 {
		return fmt.Errorf("%w: negative RetryInterval", ErrDHCPInvalidConfig)
	}
	if cfg.LinkUpDebounce < 0 {
		return fmt.Errorf("%w: negative LinkUpDebounce", ErrDHCPInvalidConfig)
	}
	if cfg.LinkUpProbeTimeout < 0 {
		return fmt.Errorf("%w: negative LinkUpProbeTimeout", ErrDHCPInvalidConfig)
	}
	if len(cfg.Hostname) > 255 {
		return fmt.Errorf("%w: hostname exceeds 255 bytes", ErrDHCPInvalidConfig)
	}
	for i := 0; i < len(cfg.Hostname); i++ {
		if cfg.Hostname[i] < 0x20 || cfg.Hostname[i] > 0x7e {
			return fmt.Errorf("%w: non-ASCII hostname", ErrDHCPInvalidConfig)
		}
	}
	if cfg.ServerMAC != "" {
		if _, err := parseUnicastMAC(cfg.ServerMAC); err != nil {
			return fmt.Errorf("%w: invalid ServerMAC: %v", ErrDHCPInvalidConfig, err)
		}
	}
	return nil
}

func mergeRenewedLease(current DHCPLease, r dhcpParsedReply) (DHCPLease, bool) {
	if r.leaseTime <= 0 {
		return DHCPLease{}, false
	}
	curPrefix, err := netip.ParsePrefix(current.Address)
	if err != nil {
		return DHCPLease{}, false
	}
	prefixBits := curPrefix.Bits()
	if r.hasMask {
		bits, ok := maskPrefixBits(r.mask)
		if !ok {
			return DHCPLease{}, false
		}
		prefixBits = bits
	}
	addr := netip.AddrFrom4(r.yiaddr)
	prefix := netip.PrefixFrom(addr, prefixBits)

	var gw string
	if len(r.routers) > 0 {
		for _, candidate := range r.routers {
			g := netip.AddrFrom4(candidate)
			if _, err := staticConfig(prefix.String(), g.String()); err == nil {
				gw = g.String()
				break
			}
		}
		if gw == "" {
			return DHCPLease{}, false
		}
	} else {
		gw = current.Gateway
	}
	cfg, err := staticConfig(prefix.String(), gw)
	if err != nil {
		return DHCPLease{}, false
	}

	server := current.Server
	if r.hasServer {
		srv := netip.AddrFrom4(r.serverID)
		if srv.IsUnspecified() || srv.IsMulticast() {
			return DHCPLease{}, false
		}
		server = srv.String()
	}

	var dns []string
	if len(r.dns) > 0 {
		for _, d := range r.dns {
			a := netip.AddrFrom4(d)
			if !a.IsUnspecified() && !a.IsMulticast() {
				dns = append(dns, a.String())
			}
		}
	} else if len(current.DNS) > 0 {
		dns = append([]string(nil), current.DNS...)
	}

	return DHCPLease{
		Address:       cfg.Address,
		Gateway:       cfg.Gateway,
		Server:        server,
		DNS:           dns,
		LeaseDuration: r.leaseTime,
		RenewalTime:   r.renewalTime,
		RebindTime:    r.rebindTime,
	}, true
}

func cloneLease(l DHCPLease) DHCPLease {
	if len(l.DNS) > 0 {
		l.DNS = append([]string(nil), l.DNS...)
	}
	return l
}

// buildDHCPRenewFrame builds a DHCPREQUEST for leaseIP in the given RFC 2131
// §4.3.2 state. RENEWING and REBINDING carry leaseIP in ciaddr and the IPv4
// source. INIT-REBOOT leaves both zero (ciaddr MUST be zero; RFC 2131 §4.1 has
// a client without a confirmed address send from 0.0.0.0) and carries leaseIP
// in option 50. No state sends a server identifier (option 54).
func buildDHCPRenewFrame(state dhcpRequestState, srcMAC, dstMAC [6]byte, leaseIP, dstIP [4]byte, xid uint32, hostname string, broadcast bool) []byte {
	var clientIP [4]byte // ciaddr and IPv4 source; zero for INIT-REBOOT
	if state != requestInitReboot {
		clientIP = leaseIP
	}
	var opts bytes.Buffer
	opts.Write(dhcpMagicCookie[:])
	opts.Write([]byte{dhcpOptMsgType, 1, dhcpMsgRequest})
	if state == requestInitReboot {
		opts.Write([]byte{dhcpOptRequestedIP, 4})
		opts.Write(leaseIP[:])
	}
	if hostname != "" {
		opts.Write([]byte{dhcpOptHostname, byte(len(hostname))})
		opts.WriteString(hostname)
	}
	opts.Write([]byte{dhcpOptParamList, 7, dhcpOptSubnetMask, dhcpOptRouter, dhcpOptDNS, dhcpOptLeaseTime, dhcpOptServerID, dhcpOptRenewalTime, dhcpOptRebindTime})
	opts.WriteByte(dhcpOptEnd)
	for opts.Len() < 64 {
		opts.WriteByte(dhcpOptPad)
	}

	dhcpLen := bootpFixedLen + opts.Len()
	udpLen := udpHeaderLen + dhcpLen
	ipLen := ipv4MinLen + udpLen
	frame := make([]byte, ethHeaderLen+ipLen)

	copy(frame[0:6], dstMAC[:])
	copy(frame[6:12], srcMAC[:])
	binary.BigEndian.PutUint16(frame[12:14], ethTypeIPv4)

	ip := frame[ethHeaderLen : ethHeaderLen+ipv4MinLen]
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:4], uint16(ipLen))
	binary.BigEndian.PutUint16(ip[4:6], uint16(xid))
	ip[8] = 64
	ip[9] = ipProtoUDP
	copy(ip[12:16], clientIP[:])
	copy(ip[16:20], dstIP[:])
	binary.BigEndian.PutUint16(ip[10:12], internetChecksum(ip))

	udp := frame[ethHeaderLen+ipv4MinLen:]
	binary.BigEndian.PutUint16(udp[0:2], dhcpClientPort)
	binary.BigEndian.PutUint16(udp[2:4], dhcpServerPort)
	binary.BigEndian.PutUint16(udp[4:6], uint16(udpLen))

	bootp := udp[udpHeaderLen:]
	bootp[0] = bootpRequest
	bootp[1] = 1
	bootp[2] = 6
	binary.BigEndian.PutUint32(bootp[4:8], xid)
	if broadcast {
		binary.BigEndian.PutUint16(bootp[10:12], dhcpFlagBroadcast)
	}
	copy(bootp[12:16], clientIP[:]) // RFC 2131 §4.3.2 ciaddr: lease address, or zero for INIT-REBOOT
	copy(bootp[28:34], srcMAC[:])
	copy(bootp[bootpFixedLen:], opts.Bytes())

	csum := udpChecksum(ip[12:16], ip[16:20], udp)
	if csum == 0 {
		csum = 0xffff
	}
	binary.BigEndian.PutUint16(udp[6:8], csum)
	return frame
}
