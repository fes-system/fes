//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"time"

	"github.com/DeanoC/FogCast/targethttp"
	"github.com/DeanoC/fes/platform/embedded/tamago/adv7513"
	"github.com/DeanoC/fes/platform/embedded/tamago/agentapi"
	"github.com/DeanoC/fes/platform/embedded/tamago/block"
	"github.com/DeanoC/fes/platform/embedded/tamago/board"
	"github.com/DeanoC/fes/platform/embedded/tamago/board/de25nano"
	"github.com/DeanoC/fes/platform/embedded/tamago/bootconfig"
	"github.com/DeanoC/fes/platform/embedded/tamago/gic"
	"github.com/DeanoC/fes/platform/embedded/tamago/network"
	"github.com/DeanoC/fes/platform/embedded/tamago/ota"
	"github.com/DeanoC/fes/platform/embedded/tamago/sdcontrol"
	"github.com/DeanoC/fes/platform/embedded/tamago/sdhci"
	"github.com/DeanoC/fes/platform/embedded/tamago/storagepolicy"
	"github.com/DeanoC/fes/platform/embedded/tamago/wdt"
)

func startProgramAgent(
	ctx context.Context,
	iface *network.Interface,
	g *gic.Controller,
	wdtSup *wdt.Supervisor,
	hdmiCtrl *adv7513.HDMIController,
	sntpSyncer *network.SNTPSyncer,
	storageMetrics *block.Metrics,
	vol fs.FS,
	writableFS agentapi.PackageFS,
	writableVol *storagepolicy.Volume,
	lease *sdcontrol.Session,
) (func(), error) {
	spec, enabled, err := parseProgramAgentSpec()
	if err != nil {
		return func() {}, err
	}
	if !enabled {
		return func() {}, nil
	}
	if !de25nano.NetworkEnabled() || iface == nil {
		return func() {}, errors.New("native agentapi requires an active network interface")
	}

	var token string
	if !spec.AllowUnauthenticated {
		token, err = agentapi.ReadBearerToken(vol, agentapi.DefaultTokenPath)
		if err != nil {
			return func() {}, fmt.Errorf("load native agentapi token: %w", err)
		}
	}

	var otaMgr *ota.Manager
	if spec.OTA {
		if writableFS == nil {
			return func() {}, errors.New("native agentapi OTA requires writable storage")
		}
		otaCfg := ota.Config{
			Board: board.Name,
			Now: func() time.Time {
				if t, ok := de25nano.WallTime(); ok {
					return t
				}
				return time.Unix(0, 0).UTC()
			},
		}
		otaCtx, otaCancel := context.WithTimeout(ctx, 5*time.Second)
		otaMgr, err = ota.Open(otaCtx, writableFS, otaCfg)
		otaCancel()
		if err != nil {
			return func() {}, fmt.Errorf("open native OTA manager: %w", err)
		}
		st := otaMgr.Status()
		fmt.Printf("FES_NATIVE_OTA_READY active_slot=%s phase=%s generation=%d\n", st.ActiveSlot, st.Phase, st.Generation)
	}

	var pkgStore targethttp.PackageStore
	if spec.Packages {
		if writableFS == nil {
			return func() {}, errors.New("native agentapi package store requires writable storage")
		}
		openedStore, err := agentapi.OpenFATPackageStore(ctx, writableFS, agentapi.FATPackageStoreConfig{})
		if err != nil {
			return func() {}, fmt.Errorf("open native core package store: %w", err)
		}
		pkgStats := openedStore.Stats()
		fmt.Printf("FES_NATIVE_PACKAGES_READY packages=%d selections=%d\n", pkgStats.Packages, pkgStats.Selections)
		pkgStore = openedStore
	}

	var bootSwitch agentapi.BootSwitcher
	var onBootSwitchReboot func()
	if writableVol != nil {
		bootSwitch = &programBootSwitcher{vol: writableVol, lease: lease}
		onBootSwitchReboot = func() {
			go func() {
				time.Sleep(250 * time.Millisecond)
				if lease != nil {
					if err := lease.Quiesce(); err != nil && !errors.Is(err, sdhci.ErrQuiesced) {
						fmt.Printf("FES_NATIVE_BOOT_SWITCH_WARN quiesce=%v\n", err)
					}
				}
				fmt.Println("FES_NATIVE_BOOT_SWITCH_REBOOT reason=http")
				if err := de25nano.Reset(); err != nil {
					fmt.Printf("FES_NATIVE_BOOT_SWITCH_WARN reset=%v\n", err)
				}
			}()
		}
	}

	ctrl := agentapi.NewStateController(agentapi.StateControllerConfig{
		Board:   board.Name,
		Address: iface.Address(),
	})
	svc, err := agentapi.NewService(agentapi.ServiceConfig{
		Endpoint:             iface,
		Port:                 spec.Port,
		TargetID:             spec.TargetID,
		Token:                token,
		AllowUnauthenticated: spec.AllowUnauthenticated,
		AdvertiseMDNS:        spec.MDNS,
		MDNSInstance:         spec.MDNSInstance,
		MDNSHost:             spec.MDNSHost,
		Controller:           ctrl,
		Packages:             pkgStore,
		OTA:                  otaMgr,
		BootSwitch:           bootSwitch,
		OnBootSwitchReboot:   onBootSwitchReboot,
		HDMI:                 hdmiCtrl,
		Storage:              storageMetrics,
		Watchdog:             wdtSup,
		Clock:                de25nano.WallClock(),
		SNTP:                 sntpSyncer,
		GIC:                  g,
		OnError: func(err error) {
			fmt.Printf("FES_NATIVE_AGENT_ERROR err=%q\n", err)
		},
	})
	if err != nil {
		return func() {}, err
	}
	if err := svc.Start(ctx); err != nil {
		return func() {}, err
	}
	fmt.Printf("FES_NATIVE_AGENT_READY addr=%s target_id=%s mdns=%t ota=%t packages=%t\n", svc.Addr(), spec.TargetID, spec.MDNS, spec.OTA, spec.Packages)
	return func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = svc.Stop(stopCtx)
	}, nil
}

type programBootSwitcher struct {
	mu    sync.Mutex
	vol   *storagepolicy.Volume
	lease *sdcontrol.Session
}

func (s *programBootSwitcher) BootOSStatus(_ context.Context) (agentapi.BootOSStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg, src, err := bootconfig.Load(s.vol)
	if errors.Is(err, sdhci.ErrQuiesced) && s.lease != nil {
		if rErr := s.lease.Resume(); rErr == nil {
			defer func() { _ = s.lease.Quiesce() }()
			cfg, src, err = bootconfig.Load(s.vol)
		}
	}
	st := agentapi.BootOSStatus{
		Active:  bootconfig.OSTamago,
		Default: cfg.Default,
		Next:    cfg.Next,
		Source:  src,
	}
	if err != nil {
		if errors.Is(err, bootconfig.ErrInvalidConfig) {
			st.Error = err.Error()
			return st, nil
		}
		return agentapi.BootOSStatus{}, err
	}
	return st, nil
}

func (s *programBootSwitcher) SelectBootOS(ctx context.Context, req agentapi.BootOSRequest) (agentapi.BootOSResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	selectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cfg, err := bootconfig.SelectOS(selectCtx, s.vol, req.Target, req.Persist)
	if errors.Is(err, sdhci.ErrQuiesced) && s.lease != nil {
		if rErr := s.lease.Resume(); rErr == nil {
			defer func() { _ = s.lease.Quiesce() }()
			cfg, err = bootconfig.SelectOS(selectCtx, s.vol, req.Target, req.Persist)
		}
	}
	if err == nil {
		err = s.vol.Flush()
	}
	if err != nil {
		return agentapi.BootOSResult{}, err
	}
	return agentapi.BootOSResult{
		BootOSStatus: agentapi.BootOSStatus{
			Active:  bootconfig.OSTamago,
			Default: cfg.Default,
			Next:    cfg.Next,
			Source:  "file",
		},
		Selected: req.Target,
		Persist:  req.Persist,
	}, nil
}
