//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later

package pc386net

import (
	"context"
	"net"
	"net/netip"

	"github.com/fes-system/fes/platform/embedded/fesos/network"
)

type interfaceHostNet struct {
	iface *network.Interface
}

type udpConnAdapter struct {
	conn *network.UDPConn
}

func (a udpConnAdapter) LocalPort() uint16 {
	return a.conn.LocalPort()
}

func (a udpConnAdapter) TryReadFrom() (netip.AddrPort, []byte, bool) {
	pkt, ok := a.conn.TryReadFrom()
	if !ok {
		return netip.AddrPort{}, nil, false
	}
	return pkt.From, pkt.Payload, true
}

func (a udpConnAdapter) SendTo(ctx context.Context, dst netip.AddrPort, payload []byte) error {
	return a.conn.SendTo(ctx, dst, payload)
}

func (a udpConnAdapter) Close() error {
	return a.conn.Close()
}

// NewInterfaceHostNet adapts a live bare-metal *network.Interface to HostNet.
// Returns nil when iface is nil.
func NewInterfaceHostNet(iface *network.Interface) HostNet {
	if iface == nil {
		return nil
	}
	return interfaceHostNet{iface: iface}
}

func (h interfaceHostNet) OpenUDP(localPort uint16) (UDPSocket, error) {
	c, err := h.iface.OpenUDP(localPort)
	if err != nil {
		return nil, err
	}
	return udpConnAdapter{conn: c}, nil
}

func (h interfaceHostNet) DialTCP(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
	return h.iface.DialTCP(ctx, addr)
}

func (h interfaceHostNet) ResolveIPv4(ctx context.Context, host string) ([]netip.Addr, error) {
	return h.iface.ResolveA(ctx, host, network.DNSConfig{})
}

func (h interfaceHostNet) DNSServers() []netip.Addr {
	return h.iface.DNSServers()
}

func (h interfaceHostNet) ExchangeICMP(ctx context.Context, target netip.Addr, id, seq uint16, payload []byte) ([]byte, bool, error) {
	return h.iface.ExchangeICMP(ctx, target, id, seq, payload)
}
