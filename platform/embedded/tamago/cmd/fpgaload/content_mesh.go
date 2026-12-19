//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/agentapi"
	"github.com/fes-system/fes/platform/embedded/tamago/board/de25nano"
	"github.com/fes-system/fes/platform/embedded/tamago/nativefabric"
	"github.com/fes-system/fes/platform/embedded/tamago/network"
)

func newProgramMeshHTTPClient(iface *network.Interface) (*http.Client, error) {
	if iface == nil {
		return nil, errors.New("network interface unavailable")
	}
	resolver, err := network.NewDNSResolverFunc(func(ctx context.Context, name string) (network.DNSAnswer, error) {
		addrs, err := iface.ResolveA(ctx, name, network.DNSConfig{})
		return network.DNSAnswer{Addrs: addrs, TTL: time.Minute}, err
	}, nil)
	if err != nil {
		return nil, err
	}
	return iface.NewHTTPClient(network.TransportConfig{
		TLSConfig:     &tls.Config{},
		Resolver:      resolver,
		WallClock:     func() time.Time { t, _ := de25nano.WallTime(); return t },
		ClientTimeout: 60 * time.Second,
	})
}

func attachProgramContentAndMesh(
	opts *nativefabric.TargetServiceOptions,
	clientFn func() (*http.Client, error),
	targetID string,
) {
	if opts == nil || programStorageCtrl == nil {
		return
	}
	var contentFS agentapi.ContentFS = programStorageCtrl
	opts.ContentCache = agentapi.NewContentCache(agentapi.ContentCacheConfig{
		FS:           contentFS,
		ReserveBytes: agentapi.DefaultContentCacheReserveBytes,
	})
	if targetID == "" {
		return
	}
	source := agentapi.NewLauncherMeshSource(func(ctx context.Context) ([]byte, error) {
		return contentFS.ReadFile(ctx, agentapi.DefaultMeshLauncherConfigPath)
	}, clientFn)
	opts.MeshContent = agentapi.NewMeshContentStore(agentapi.MeshContentStoreConfig{
		FS:           contentFS,
		NodeID:       targetID,
		Source:       source,
		ReserveBytes: agentapi.DefaultMeshContentReserveBytes,
		PackageInventory: func() ([]agentapi.MeshEligibleABI, []string) {
			var abis []agentapi.MeshEligibleABI
			for _, abi := range nativefabric.DE25TargetCapabilities(opts.HdmiPrShell != nil).ABIs {
				abis = append(abis, agentapi.MeshEligibleABI{ID: abi.ID, Major: int(abi.Major)})
			}
			var pkgs []string
			if opts.Packages != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if list, err := opts.Packages.List(ctx); err == nil {
					for _, p := range list {
						if p.PackageID != "" {
							pkgs = append(pkgs, p.PackageID)
						}
						if p.Descriptor.ABI.ID != "" && p.Descriptor.ABI.Major >= 1 {
							abis = append(abis, agentapi.MeshEligibleABI{ID: p.Descriptor.ABI.ID, Major: int(p.Descriptor.ABI.Major)})
						}
					}
				}
			}
			return abis, pkgs
		},
	})
}
