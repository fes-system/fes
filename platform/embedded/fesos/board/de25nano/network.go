//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import (
	"context"
	"fmt"
	"github.com/fes-system/fes/platform/embedded/fesos/maccontrol"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/mdns"
	"github.com/fes-system/fes/platform/embedded/fesos/network"
	"github.com/fes-system/fes/platform/embedded/fesos/xgmac"
)

type macRegisters struct{}

func (macRegisters) Read32(offset uint32) uint32  { return load32(profileNetworkBase + uintptr(offset)) }
func (macRegisters) Write32(offset, value uint32) { store32(profileNetworkBase+uintptr(offset), value) }
func (macRegisters) Now() time.Time               { return time.Now() }

// The generic diagnostic opener has no independently accepted boot owner.
// Native startup must explicitly select OpenNetworkWithControl instead.
func OpenNetwork(ctx context.Context) (*network.Interface, error) {
	if !profileNetworkEnabled {
		return nil, fmt.Errorf("de25-nano: Ethernet explicitly disabled in firmware profile")
	}
	return nil, fmt.Errorf("de25-nano: Ethernet requires trusted boot ownership and controlled startup")
}

var networkLock sync.Mutex
var networkAttempted bool
var ownedNetworkMemory *xgmac.PoolMemory // Never reclaim or replace failed DMA resources.
var ownedNetworkDevice *xgmac.Device
var ownedNetworkInterface *network.Interface
var ownedNetworkController *network.Controller

// NetworkEnabled reports the explicit compiled selection, not qualification.
// The controlled opener still requires the independent boot owner and complete
// firmware MAC/DMA contract; disabled profiles must never invoke it.
func NetworkEnabled() bool { return profileNetworkEnabled }

// NetworkAdapter identifies the explicitly selected paired launcher adapter.
func NetworkAdapter() string { return profileNetworkAdapter }

// NetworkInMenuOnly keeps this adapter contained while a core owns the GP port.
func NetworkInMenuOnly() bool { return profileNetworkInMenuOnly }

func currentMACReceipt() (maccontrol.Receipt, bool) {
	networkLock.Lock()
	defer networkLock.Unlock()
	return ownedNetworkDevice.MACReceipt()
}

// C64NetworkScope is populated exclusively by the matched package build.
func C64NetworkScope() (string, func() (maccontrol.Receipt, bool)) {
	if profileC64NetworkScope == "" {
		return "", nil
	}
	// Build and entry validate both full digests and the complete ELF marker.
	parts := strings.Split(profileC64NetworkScope, "/")
	if len(parts) != 3 || parts[0] != "fes-c64-gp-v1" || len(parts[1]) != 64 || len(parts[2]) != 64 {
		panic("invalid compiled C64 network scope")
	}
	return parts[1], currentMACReceipt
}

// NetworkMACReceipt returns the retained MAC receipt callback when an
// explicitly paired-Ethernet board build permits scoped core execution.
func NetworkMACReceipt() func() (maccontrol.Receipt, bool) {
	if !profileNetworkEnabled || !profileNetworkInMenuOnly {
		return nil
	}
	return currentMACReceipt
}

// NetworkStartupTimeout includes the selected physical device open and, when
// requested, the subsequent DHCP acquisition. It does not bound stack lifetime.
func NetworkStartupTimeout(dhcp bool) time.Duration {
	return networkStartupTimeout(profileNetworkBase, profileNetworkPHY, profileNetworkPHYID, dhcp)
}

// NetworkOptions configures opt-in XGMAC link speed and link-flap recovery
// behaviors forwarded from trusted board startup. Zero values preserve strict
// 1000BASE-T full-duplex, fail-closed carrier enforcement.
type NetworkOptions struct {
	TargetID        string // Stable validated SD pairing for the matched DHCP adapter.
	Allow100Full    bool
	RecoverLinkLoss bool
	ReceiveMDNS     bool
	OnLinkChange    func(up bool, speed xgmac.LinkSpeed)
}

// OpenNetworkWithControl requires the owner from the trusted boot admission,
// not from package metadata or a previous MAC receipt. Return the controller to
// ProgramService.AttachNetwork before frontend ownership. This hook supplies
// no secure MAC qualification and leaves unqualified profiles disabled.
// ctx bounds controller startup; lifetime owns the background socket/IP workers.
// Canceling startup after successful return must not terminate those workers.
func OpenNetworkWithControl(ctx, lifetime context.Context, bootOwner uint64) (*network.Interface, *network.Controller, error) {
	return OpenNetworkWithControlOptions(ctx, lifetime, bootOwner, NetworkOptions{})
}

// OpenNetworkWithControlOptions is the link-policy parameterized counterpart to
// OpenNetworkWithControl for static IPv4 startup.
func OpenNetworkWithControlOptions(ctx, lifetime context.Context, bootOwner uint64, opts NetworkOptions) (*network.Interface, *network.Controller, error) {
	return OpenNetworkWithControlStaticOptions(ctx, lifetime, bootOwner, profileNetworkAddress, profileNetworkGateway, opts)
}

// OpenNetworkWithControlStaticOptions opens the controlled XGMAC interface with
// an explicit runtime-configured static IPv4 prefix and gateway.
func OpenNetworkWithControlStaticOptions(ctx, lifetime context.Context, bootOwner uint64, address, gateway string, opts NetworkOptions) (*network.Interface, *network.Controller, error) {
	return openControlledNetwork(ctx, lifetime, bootOwner, opts, false, func(_ context.Context, _ string, factory func() (network.Device, error)) (*network.Interface, error) {
		return network.OpenDevice(lifetime, address, gateway, factory)
	})
}

// OpenNetworkWithControlDHCP is the opt-in RFC 2131 DHCPv4 counterpart to
// OpenNetworkWithControl. It enforces the same trusted boot-owner, single-attempt
// DMA ownership, and network.Controller lifecycle contract, bounding XGMAC open
// and DHCPv4 lease acquisition to ctx while background stack workers run on lifetime.
func OpenNetworkWithControlDHCP(ctx, lifetime context.Context, bootOwner uint64, dhcpCfg network.DHCPConfig) (*network.Interface, *network.Controller, error) {
	return OpenNetworkWithControlDHCPOptions(ctx, lifetime, bootOwner, dhcpCfg, NetworkOptions{})
}

// OpenNetworkWithControlDHCPOptions combines opt-in RFC 2131 DHCPv4 startup
// with explicit XGMAC 100BASE-TX / link-flap recovery options.
func OpenNetworkWithControlDHCPOptions(ctx, lifetime context.Context, bootOwner uint64, dhcpCfg network.DHCPConfig, opts NetworkOptions) (*network.Interface, *network.Controller, error) {
	if err := network.ValidateDHCPConfig(dhcpCfg); err != nil {
		return nil, nil, err
	}
	// The matched profile starts DHCP's own ten-second window after training.
	if NetworkStartupTimeout(false) > defaultDeviceTimeout && (dhcpCfg.Timeout == 0 || dhcpCfg.Timeout > dhcpStartupBudget) {
		dhcpCfg.Timeout = dhcpStartupBudget
	}
	return openControlledNetwork(ctx, lifetime, bootOwner, opts, true, func(startup context.Context, station string, factory func() (network.Device, error)) (*network.Interface, error) {
		if dhcpCfg.Hostname == "" {
			dhcpCfg.Hostname = DefaultDHCPHostname(station)
		}
		return network.OpenDeviceDHCPWithStartup(startup, lifetime, factory, dhcpCfg)
	})
}

func openControlledNetwork(
	ctx, lifetime context.Context,
	bootOwner uint64,
	opts NetworkOptions,
	dhcp bool,
	openIface func(startup context.Context, station string, factory func() (network.Device, error)) (*network.Interface, error),
) (*network.Interface, *network.Controller, error) {
	if !profileNetworkEnabled || ctx == nil || lifetime == nil || bootOwner == 0 {
		return nil, nil, fmt.Errorf("de25-nano: controlled Ethernet profile and trusted boot owner required")
	}
	// DHCP startup includes the device-open budget plus the lease-acquisition
	// window. Keep device training on its own shorter deadline so it cannot
	// consume that reserved acquisition time.
	startupCtx := ctx
	if timeout := NetworkStartupTimeout(dhcp); timeout > defaultDeviceTimeout {
		var cancel context.CancelFunc
		startupCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	deviceCtx := ctx
	if timeout := NetworkStartupTimeout(false); timeout > defaultDeviceTimeout {
		var cancel context.CancelFunc
		deviceCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if err := startupCtx.Err(); err != nil {
		return nil, nil, err
	}
	if err := lifetime.Err(); err != nil {
		return nil, nil, err
	}
	networkLock.Lock()
	defer networkLock.Unlock()
	if networkAttempted {
		return nil, nil, fmt.Errorf("de25-nano: Ethernet initialization already attempted")
	}
	station := profileNetworkMAC
	if profileNetworkAdapter != "" {
		var err error
		station, err = pairedStation(opts.TargetID)
		if err != nil {
			return nil, nil, err
		}
		if profileNetworkPoolBytes != xgmac.RequiredBytes {
			return nil, nil, fmt.Errorf("de25-nano: MAC pool differs from the matched five-page layout")
		}
	}
	networkAttempted = true
	pool, err := NewUncachedPool(profileNetworkDMAStart, profileNetworkPoolBytes)
	if err != nil {
		return nil, nil, err
	}
	mem, err := xgmac.NewPoolMemory(pool)
	if err != nil {
		return nil, nil, err
	}
	ownedNetworkMemory = mem
	irqID, _ := EMACIRQ(profileNetworkBase)
	var control network.DMAControl
	ownedNetworkInterface, err = openIface(startupCtx, station, func() (network.Device, error) {
		if err := deviceCtx.Err(); err != nil {
			return nil, err
		}
		ownedNetworkDevice, control, err = xgmac.OpenControlled(deviceCtx, FabricCPUTransport{}, bootOwner, macRegisters{}, mem, xgmac.Config{
			MAC:             station,
			ExpectedVersion: profileNetworkMACVersion,
			PHYAddress:      profileNetworkPHY,
			PHYID:           profileNetworkPHYID,
			CSRClockHz:      profileNetworkClock,
			RXBufferShift:   profileNetworkRXShift,
			IRQ:             irqID,
			Allow100Full:    opts.Allow100Full,
			RecoverLinkLoss: opts.RecoverLinkLoss,
			OnLinkChange:    opts.OnLinkChange,
		})
		if err == nil && opts.ReceiveMDNS {
			group := mdns.MulticastMAC()
			err = ownedNetworkDevice.SetMulticastMACs([]net.HardwareAddr{group[:]})
		}
		if err == nil {
			err = deviceCtx.Err()
		}
		return ownedNetworkDevice, err
	})
	if err != nil {
		return nil, nil, err
	}
	if err := startupCtx.Err(); err != nil {
		return nil, nil, err
	}
	control.ResumeTimeout = NetworkStartupTimeout(false)
	ownedNetworkController, err = ownedNetworkInterface.BindControl(control)
	if err != nil {
		return nil, nil, err
	}
	return ownedNetworkInterface, ownedNetworkController, nil
}
