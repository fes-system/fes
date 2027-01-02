//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/board/de25nano"
	"github.com/fes-system/fes/platform/embedded/fesos/gic"
	"github.com/fes-system/fes/platform/embedded/fesos/maccontrol"
	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/platform/embedded/fesos/network"
	"github.com/fes-system/fes/platform/de25runtime/pc386net"
	"github.com/fes-system/fes/platform/de25runtime/pc386serial"
	"github.com/fes-system/fes/platform/embedded/fesos/xgmac"
)

// Opt-in network settings from the selected board build. The shipped SD profile
// currently keeps networking disabled; a matched network-enabled profile must
// also satisfy the qualified EL3 MAC lease and DMA-drain contract.
var (
	expectedNetworkDHCP            string
	expectedNetworkDHCPHostname    string
	expectedNetworkSNTPServer      string
	expectedNetworkSNTPPort        string
	expectedNetworkAllow100M       string
	expectedNetworkRecoverLinkFlap string
)

// This owner is captured under the original accepted cold context, before USB,
// SD or menu ownership. A source/catalogue cannot select or replace it.
var programNetworkBootOwner uint64
var programCardBootID string

func parseProgramNetworkSpec() (network.StartupSpec, error) {
	return network.ParseStartupFlags(network.StartupFlags{
		DHCP:            expectedNetworkDHCP,
		DHCPHostname:    expectedNetworkDHCPHostname,
		SNTPServer:      expectedNetworkSNTPServer,
		SNTPPort:        expectedNetworkSNTPPort,
		Allow100Full:    expectedNetworkAllow100M,
		RecoverLinkLoss: expectedNetworkRecoverLinkFlap,
	})
}

func prepareProgramNetwork(v *nativefabric.HPSContextVerifier) error {
	spec, err := parseProgramNetworkSpec()
	if err != nil {
		return err
	}
	if !de25nano.NetworkEnabled() {
		if spec.DHCP || spec.SNTPServer != "" || spec.Allow100Full || spec.RecoverLinkLoss {
			return errors.New("native Ethernet opt-in options require a network-enabled profile")
		}
		return nil
	}
	if expectedSelectedPrograms != "1" || expectedTenfootSerial != "1" || expectedCompiledMenuProgram == "" {
		return errors.New("native Ethernet requires the owned paired-menu program")
	}
	before, err := v.Verify(v.Identity())
	if err != nil {
		return err
	}
	if !before.Bridges.NeverEnabled || before.Bridges.Generation != 1 || before.Bridges.Owner == 0 {
		return errors.New("native Ethernet lost initial boot ownership")
	}
	programNetworkBootOwner = before.Bridges.Owner
	return nil
}

func startProgramNetwork(g *gic.Controller, provision *agentapi.Provisioning, wiredCfg *network.WiredConfig, targetOpts nativefabric.TargetServiceOptions) (*network.Interface, *network.SNTPSyncer, func() error, func(), error) {
	noopPublish := func() error { return nil }
	spec, err := parseProgramNetworkSpec()
	if err != nil {
		return nil, nil, noopPublish, func() {}, err
	}
	if !de25nano.NetworkEnabled() {
		if provision != nil {
			fmt.Println("FES_NATIVE_AGENT_UNAVAILABLE reason=ethernet-disabled")
		}
		return nil, nil, noopPublish, func() {}, nil
	}
	// CNTPCT may repeat after cold reset. The physical target uses one fresh
	// UUID for this boot, independent of the stable SD-provisioned target ID.
	adapter := de25nano.NetworkAdapter()
	if adapter != "" && provision == nil {
		fmt.Println("FES_NATIVE_AGENT_UNAVAILABLE reason=pairing-required")
		return nil, nil, noopPublish, func() {}, nil
	}
	if adapter != "" {
		// The first MENU frame has completed. A contained query cannot start
		// DMA. Only an explicit unsupported reply permits local-only use.
		available, err := maccontrol.Available(context.Background(), de25nano.FabricCPUTransport{}, programNetworkBootOwner)
		if err != nil {
			return nil, nil, noopPublish, func() {}, err
		}
		if !available {
			fmt.Println("FES_NATIVE_AGENT_UNAVAILABLE reason=mac-supplier-unavailable")
			return nil, nil, noopPublish, func() {}, nil
		}
	}
	bootID := programCardBootID
	if provision != nil {
		if bootID == "" {
			if id := de25nano.BootID(); id != ([16]byte{}) {
				bootID = uuid.UUID(id).String()
			}
		}
		if bootID == "" {
			fmt.Println("FES_NATIVE_AGENT_UNAVAILABLE reason=boot-entropy-unavailable")
			if adapter != "" {
				return nil, nil, noopPublish, func() {}, nil
			}
			provision = nil
		}
	}
	var activeRenewer atomic.Pointer[network.LeaseRenewer]
	netOpts := de25nano.NetworkOptions{
		Allow100Full:    spec.Allow100Full,
		RecoverLinkLoss: spec.RecoverLinkLoss,
		ReceiveMDNS:     provision != nil,
		OnLinkChange: func(up bool, speed xgmac.LinkSpeed) {
			fmt.Printf("FES_NATIVE_NETWORK_LINK up=%t speed=%d\n", up, speed)
			if up {
				if ren := activeRenewer.Load(); ren != nil {
					ren.NotifyLinkUp()
				}
			}
		},
	}
	if adapter != "" {
		netOpts.TargetID = provision.TargetID
		fmt.Println("FES_NATIVE_NETWORK_ADAPTER", adapter)
	}
	var iface *network.Interface
	var controller *network.Controller
	var networkLifetime context.Context
	usingStatic := wiredCfg != nil && wiredCfg.Mode == "static"
	useDHCP := spec.DHCP && !usingStatic
	dhcpHostname := spec.DHCPHostname
	if useDHCP && dhcpHostname == "" && adapter != "" && provision != nil {
		if mac, macErr := de25nano.PairedStationMAC(provision.TargetID); macErr == nil {
			dhcpHostname = de25nano.DefaultDHCPHostname(mac)
		}
	}
	err = programService.StartNetworkWithTimeout(context.Background(), de25nano.NetworkStartupTimeout(useDHCP), programNetworkBootOwner, func(ctx, lifetime context.Context, owner uint64) (*network.Controller, error) {
		networkLifetime = lifetime

		var err error
		if usingStatic {
			iface, controller, err = de25nano.OpenNetworkWithControlStaticOptions(ctx, lifetime, owner, wiredCfg.Address, wiredCfg.Gateway, netOpts)
			if err == nil && iface != nil {
				dns := wiredCfg.DNS
				if len(dns) == 0 && wiredCfg.Gateway != "" {
					dns = []string{wiredCfg.Gateway}
				}
				iface.SetStaticDNS(dns)
			}
		} else if useDHCP {
			iface, controller, err = de25nano.OpenNetworkWithControlDHCPOptions(ctx, lifetime, owner, network.DHCPConfig{
				Hostname: dhcpHostname,
			}, netOpts)
		} else {
			iface, controller, err = de25nano.OpenNetworkWithControlOptions(ctx, lifetime, owner, netOpts)
		}
		return controller, err
	})
	if err != nil {
		return nil, nil, noopPublish, func() {}, err
	}
	if dhcpHostname == "" && iface != nil {
		dhcpHostname = de25nano.DefaultDHCPHostname(iface.MAC())
	}
	if usingStatic && iface != nil {
		fmt.Printf("FES_NATIVE_NETWORK_STATIC address=%s gateway=%s\n", wiredCfg.Address, wiredCfg.Gateway)
	}

	var cleanups []func()
	runCleanups := sync.OnceFunc(func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	})

	if g != nil && iface != nil {
		if err := iface.EnableIRQ(g); err != nil {
			if !errors.Is(err, gic.ErrUnsupported) {
				runCleanups()
				return nil, nil, noopPublish, func() {}, err
			}
		} else {
			cleanups = append(cleanups, func() { iface.DisableIRQ(g) })
		}
	}

	var sntpSyncer *network.SNTPSyncer
	sntpServer, sntpQuery := spec.SNTPServer, network.SNTPQueryFunc(nil)
	sntpConfig := network.SNTPConfig{Servers: []string{spec.SNTPServer}, ServerPort: spec.SNTPPort}
	if sntpServer == "" && (useDHCP || usingStatic) && iface != nil {
		// A DHCP build without a fixed server takes time from the public pool,
		// so the wall clock (and with it HTTPS) works on an ordinary home LAN.
		sntpServer = network.DefaultSNTPHost
		sntpQuery = network.SNTPHostQuery(sntpServer, func(ctx context.Context, host string) ([]netip.Addr, error) {
			return iface.ResolveA(ctx, host, network.DNSConfig{})
		}, iface.QuerySNTP)
		sntpConfig.Servers = nil
	}
	if sntpServer != "" && iface != nil {
		syncer, err := iface.NewSNTPSyncer(network.SNTPSyncConfig{
			SNTP:  sntpConfig,
			Query: sntpQuery,
			Sink:  de25nano.WallClock(), DeferInitialSync: true,
			OnSync: func(res network.SNTPResult) {
				fmt.Printf("FES_NATIVE_NETWORK_SNTP server=%s stratum=%d unix=%d rtt_ms=%d\n", res.Server, res.Stratum, res.Time.Unix(), res.RTT.Milliseconds())
			},
			OnError: func(syncErr error) {
				fmt.Printf("FES_NATIVE_NETWORK_SNTP_WARN server=%s err=%v\n", sntpServer, syncErr)
			},
		})
		if err != nil {
			runCleanups()
			return nil, nil, noopPublish, func() {}, err
		}
		if programClockTarget != nil {
			programClockTarget.SetClock(func() time.Time { t, _ := de25nano.WallTime(); return t })
		}
		// Initial SNTP is advisory; periodic retries continue after startup.
		sntpCtx, sntpCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _ = syncer.SyncOnce(sntpCtx)
		sntpCancel()
		syncCtx, syncCancel := context.WithCancel(context.Background())
		if err := syncer.Start(syncCtx); err != nil {
			syncCancel()
			syncer.Stop()
			runCleanups()
			return nil, nil, noopPublish, func() {}, err
		}
		sntpSyncer = syncer
		targetOpts.SNTP = syncer
		cleanups = append(cleanups, func() { syncCancel(); syncer.Stop() })
	}

	// These services bind one leased IP. Replacements only occur behind the
	// original MAC controller, after all old sockets/taps have been retired.
	var currentTarget *agentapi.Service
	var activeEndpoint atomic.Pointer[network.Interface]
	var servicesMu sync.Mutex
	var stopServices func()
	withdraw := func() {
		servicesMu.Lock()
		defer servicesMu.Unlock()
		activeEndpoint.Store(nil)
		if stopServices != nil {
			stopServices()
			stopServices = nil
		}
	}
	publish := func(endpoint *network.Interface) error {
		servicesMu.Lock()
		defer servicesMu.Unlock()
		if stopServices != nil {
			return errors.New("native network endpoint still serving")
		}
		activeEndpoint.Store(endpoint)
		var cleanup []func()
		stop := func() {
			for n := len(cleanup) - 1; n >= 0; n-- {
				cleanup[n]()
			}
		}
		if useDHCP && endpoint != nil {
			if lease, ok := endpoint.Lease(); ok {
				fmt.Printf("FES_NATIVE_NETWORK_DHCP address=%s gateway=%s server=%s lease_s=%d hostname=%s\n",
					lease.Address, lease.Gateway, lease.Server, int64(lease.LeaseDuration/time.Second), dhcpHostname)
			}
			ren, err := endpoint.NewLeaseRenewer(network.RenewConfig{
				Hostname: dhcpHostname,
				OnRenew: func(l network.DHCPLease) {
					fmt.Printf("FES_NATIVE_NETWORK_DHCP_RENEW address=%s server=%s lease_s=%d\n",
						l.Address, l.Server, int64(l.LeaseDuration/time.Second))
				},
				OnError: func(err error) {
					fmt.Printf("FES_NATIVE_NETWORK_DHCP_ERROR err=%v\n", err)
				},
			})
			if err != nil {
				stop()
				return err
			}
			renCtx, renCancel := context.WithCancel(networkLifetime)
			if err := ren.Start(renCtx); err != nil {
				renCancel()
				stop()
				return err
			}
			activeRenewer.Store(ren)
			cleanup = append(cleanup, func() {
				activeRenewer.Store(nil)
				renCancel()
				ren.Stop()
			})
		}

		if provision != nil {
			var next *agentapi.Service
			var err error
			if currentTarget == nil {
				attachProgramContentAndMesh(&targetOpts, func() (*http.Client, error) {
					return newProgramMeshHTTPClient(activeEndpoint.Load())
				}, provision.TargetID)
				if expectedAgentControllable == "1" {
					if nativeProgramBackend == nil {
						stop()
						return errors.New("native controllable agentapi requires nativeProgramBackend")
					}
					next, err = nativeProgramBackend.NewControllableTargetServiceWithOptions(endpoint, *provision, programNetworkBootOwner, bootID, targetOpts, func(err error) {
						fmt.Printf("FES_NATIVE_AGENT_ERROR err=%q\n", err)
					})
				} else {
					next, err = programService.NewTargetServiceWithOptions(endpoint, *provision, programNetworkBootOwner, bootID, targetOpts, func(err error) {
						fmt.Printf("FES_NATIVE_AGENT_ERROR err=%q\n", err)
					})
				}
			} else {
				next, err = currentTarget.OnNewEndpoint(endpoint)
			}
			if err == nil {
				err = next.Start(networkLifetime)
			}
			if err != nil {
				stop()
				return err
			}
			cleanup = append(cleanup, func() {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				if err := next.Stop(ctx); err != nil {
					fmt.Printf("FES_NATIVE_AGENT_STOP_ERROR err=%q\n", err)
				}
			})
			currentTarget = next
			fmt.Printf("FES_NATIVE_AGENT_READY addr=%s target_id=%s\n", next.Addr(), provision.TargetID)
		}
		stopServices = stop
		return nil
	}
	// Defer endpoint publishing until the caller constructs and populates
	// nativeProgramBackend, while opening the network before NewProgramBackend
	// so StartNetworkWithTimeout runs while backendClaimed is still false.
	publishTarget := func() error {
		if err := publish(iface); err != nil {
			runCleanups()
			return err
		}
		cleanups = append(cleanups, withdraw)
		if useDHCP && adapter != "" && provision != nil {
			err := iface.RecoverDHCPAfterPause(controller, networkLifetime, network.DHCPConfig{Hostname: dhcpHostname},
				withdraw, publish, func(err error) { fmt.Printf("FES_NATIVE_AGENT_UNAVAILABLE reason=dhcp-reacquisition err=%q\n", err) })
			if err != nil {
				runCleanups()
				return err
			}
		}
		programService.SetPC386NetHost(func() pc386net.HostNet {
			return newPC386NetInterfaceHostNet(activeEndpoint.Load())
		})
		programService.SetPC386SerialTransport(func() pc386serial.Transport {
			return newPC386SerialInterfaceTransport(networkLifetime, activeEndpoint.Load())
		})
		return nil
	}
	return iface, sntpSyncer, publishTarget, runCleanups, nil
}
