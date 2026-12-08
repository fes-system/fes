//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/google/uuid"

	"github.com/DeanoC/FogCast/targethttp"
	"github.com/DeanoC/fes/platform/embedded/tamago/adv7513"
	"github.com/DeanoC/fes/platform/embedded/tamago/agentapi"
	"github.com/DeanoC/fes/platform/embedded/tamago/block"
	"github.com/DeanoC/fes/platform/embedded/tamago/board"
	"github.com/DeanoC/fes/platform/embedded/tamago/board/de25nano"
	"github.com/DeanoC/fes/platform/embedded/tamago/gic"
	"github.com/DeanoC/fes/platform/embedded/tamago/network"
	"github.com/DeanoC/fes/platform/embedded/tamago/ota"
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

	var svc *agentapi.Service
	if expectedAgentControllable == "1" {
		if spec.AllowUnauthenticated || token == "" || nativeProgramBackend == nil || programNetworkBootOwner == 0 {
			return func() {}, errors.New("native controllable agentapi requires token, native backend, and boot owner")
		}
		bootID := programCardBootID
		if bootID == "" {
			if id := de25nano.BootID(); id != ([16]byte{}) {
				bootID = uuid.UUID(id).String()
			}
		}
		if bootID == "" {
			return func() {}, errors.New("native controllable agentapi requires non-empty boot ID")
		}
		svc, err = nativeProgramBackend.NewControllableTargetService(iface, agentapi.Provisioning{
			TargetID: spec.TargetID,
			Token:    token,
			Port:     spec.Port,
		}, programNetworkBootOwner, bootID, func(err error) {
			fmt.Printf("FES_NATIVE_AGENT_ERROR err=%q\n", err)
		})
	} else {
		ctrl := agentapi.NewStateController(agentapi.StateControllerConfig{
			Board:   board.Name,
			Address: iface.Address(),
		})
		svc, err = agentapi.NewService(agentapi.ServiceConfig{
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
	}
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
