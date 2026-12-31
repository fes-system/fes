//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"net"
	"net/netip"

	"github.com/fes-system/fes/platform/de25runtime/pc386net"
	"github.com/fes-system/fes/platform/embedded/fesos/network"
)

type pc386InterfaceHostNet struct {
	iface *network.Interface
}

type pc386UDPConnAdapter struct {
	conn *network.UDPConn
}

func (a pc386UDPConnAdapter) LocalPort() uint16 {
	return a.conn.LocalPort()
}

func (a pc386UDPConnAdapter) TryReadFrom() (netip.AddrPort, []byte, bool) {
	pkt, ok := a.conn.TryReadFrom()
	if !ok {
		return netip.AddrPort{}, nil, false
	}
	return pkt.From, pkt.Payload, true
}

func (a pc386UDPConnAdapter) SendTo(ctx context.Context, dst netip.AddrPort, payload []byte) error {
	err := a.conn.SendTo(ctx, dst, payload)
	if errors.Is(err, network.ErrPaused) {
		return errors.Join(pc386net.ErrNetworkPaused, err)
	}
	return err
}

func (a pc386UDPConnAdapter) Close() error {
	return a.conn.Close()
}

// newPC386NetInterfaceHostNet adapts a live bare-metal *network.Interface to pc386net.HostNet.
func newPC386NetInterfaceHostNet(iface *network.Interface) pc386net.HostNet {
	if iface == nil {
		return nil
	}
	return pc386InterfaceHostNet{iface: iface}
}

func (h pc386InterfaceHostNet) OpenUDP(localPort uint16) (pc386net.UDPSocket, error) {
	c, err := h.iface.OpenUDP(localPort)
	if err != nil {
		return nil, err
	}
	return pc386UDPConnAdapter{conn: c}, nil
}

func (h pc386InterfaceHostNet) DialTCP(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
	return h.iface.DialTCP(ctx, addr)
}

func (h pc386InterfaceHostNet) ResolveIPv4(ctx context.Context, host string) ([]netip.Addr, error) {
	return h.iface.ResolveA(ctx, host, network.DNSConfig{})
}

func (h pc386InterfaceHostNet) DNSServers() []netip.Addr {
	return h.iface.DNSServers()
}

func (h pc386InterfaceHostNet) ExchangeICMP(ctx context.Context, target netip.Addr, id, seq uint16, payload []byte) ([]byte, bool, error) {
	return h.iface.ExchangeICMP(ctx, target, id, seq, payload)
}
