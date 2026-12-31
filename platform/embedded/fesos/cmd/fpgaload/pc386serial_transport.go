//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"net"
	"net/netip"

	"github.com/fes-system/fes/platform/de25runtime/pc386serial"
	"github.com/fes-system/fes/platform/embedded/fesos/network"
)

type pc386SerialInterfaceTransport struct {
	ctx   context.Context
	iface *network.Interface
}

// newPC386SerialInterfaceTransport adapts a live bare-metal *network.Interface
// to pc386serial.Transport for DE25 pc386 COM1 serial bridge launches.
func newPC386SerialInterfaceTransport(ctx context.Context, iface *network.Interface) pc386serial.Transport {
	if iface == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return pc386SerialInterfaceTransport{ctx: ctx, iface: iface}
}

func (t pc386SerialInterfaceTransport) DialTCP(ctx context.Context, host string, port uint16) (net.Conn, error) {
	if port == 0 {
		return nil, errors.New("pc386serial: port must be non-zero")
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		addrs, rErr := t.iface.ResolveA(ctx, host, network.DNSConfig{})
		if rErr != nil {
			return nil, rErr
		}
		if len(addrs) == 0 {
			return nil, errors.New("pc386serial: hostname resolved to no IPv4 addresses")
		}
		addr = addrs[0]
	}
	return t.iface.DialTCP(ctx, netip.AddrPortFrom(addr, port))
}

func (t pc386SerialInterfaceTransport) ListenTCP(port uint16) (net.Listener, error) {
	return t.iface.ListenTCP(t.ctx, port)
}
