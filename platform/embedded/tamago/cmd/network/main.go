//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/board"
	"github.com/fes-system/fes/platform/embedded/tamago/fat"
	"github.com/fes-system/fes/platform/embedded/tamago/network"
)

func run() error {
	if _, err := board.InitDevices(); err != nil {
		return err
	}
	disk, err := board.OpenStorage()
	if err != nil {
		return err
	}
	volume, err := fat.Mount(disk)
	if err != nil {
		return err
	}
	data, err := volume.ReadFile("FES/BOOT.JSON")
	if err != nil {
		return err
	}
	var config struct {
		APIURL     string `json:"api_url"`
		APIHost    string `json:"api_host"`
		DHCP       bool   `json:"dhcp"`
		DNSHost    string `json:"dns_host"`
		DNSServer  string `json:"dns_server"`
		DNSPort    uint16 `json:"dns_port"`
		SNTPServer string `json:"sntp_server"`
		SNTPPort   uint16 `json:"sntp_port"`
	}
	if err = json.Unmarshal(data, &config); err != nil {
		return err
	}
	api, err := url.Parse(config.APIURL)
	if err != nil {
		return err
	}
	address, err := netip.ParseAddr(api.Hostname())
	if err != nil || !address.Is4() || api.Scheme != "http" || api.User != nil || api.Path != "" || api.RawQuery != "" || api.Fragment != "" {
		return fmt.Errorf("network probe requires plain HTTP IPv4 origin")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var iface board.Network
	if config.DHCP {
		iface, err = board.OpenNetworkDHCP(ctx)
	} else {
		iface, err = board.OpenNetwork(ctx)
	}
	if err != nil {
		return err
	}
	if config.DHCP {
		lease, ok := iface.Lease()
		if !ok {
			return fmt.Errorf("network probe requested DHCP but interface reported no lease")
		}
		dns := "none"
		if len(lease.DNS) > 0 {
			dns = strings.Join(lease.DNS, ",")
		}
		fmt.Printf("FES_NETWORK_DHCP address=%s gateway=%s server=%s lease_s=%d dns=%s\n",
			lease.Address, lease.Gateway, lease.Server, int64(lease.LeaseDuration/time.Second), dns)

		renewed, err := iface.RenewLeaseOnce(ctx, false, network.RenewConfig{RetryInterval: 250 * time.Millisecond})
		if err != nil {
			return fmt.Errorf("network probe DHCP renewal failed: %w", err)
		}
		if renewed.Address != lease.Address || renewed.Gateway != lease.Gateway || renewed.LeaseDuration <= 0 {
			return fmt.Errorf("network probe DHCP renewal mismatch: got %+v, want address=%s gateway=%s",
				renewed, lease.Address, lease.Gateway)
		}
		fmt.Printf("FES_NETWORK_DHCP_RENEW address=%s gateway=%s server=%s lease_s=%d\n",
			renewed.Address, renewed.Gateway, renewed.Server, int64(renewed.LeaseDuration/time.Second))
	}
	if config.DNSHost != "" && config.DNSServer != "" {
		addrs, err := iface.ResolveA(ctx, config.DNSHost, network.DNSConfig{
			Servers:       []string{config.DNSServer},
			ServerPort:    config.DNSPort,
			RetryInterval: 250 * time.Millisecond,
		})
		if err != nil {
			return fmt.Errorf("network probe DNS lookup for %q failed: %w", config.DNSHost, err)
		}
		resolved := addrs[0]
		fmt.Printf("FES_NETWORK_DNS host=%s ip=%s\n", config.DNSHost, resolved.String())
		if port := api.Port(); port != "" {
			api.Host = net.JoinHostPort(resolved.String(), port)
		} else {
			api.Host = resolved.String()
		}
	}
	if config.SNTPServer != "" {
		sntpSyncer, err := iface.NewSNTPSyncer(network.SNTPSyncConfig{
			SNTP: network.SNTPConfig{
				Servers:       []string{config.SNTPServer},
				ServerPort:    config.SNTPPort,
				RetryInterval: 250 * time.Millisecond,
			},
			Sink: board.WallClock(),
		})
		if err != nil {
			return fmt.Errorf("network probe configure SNTP syncer: %w", err)
		}
		defer sntpSyncer.Stop()
		sntpRes, err := sntpSyncer.SyncOnce(ctx)
		if err != nil {
			return fmt.Errorf("network probe SNTP query failed: %w", err)
		}
		fmt.Printf("FES_NETWORK_SNTP server=%s stratum=%d unix=%d rtt_ms=%d\n",
			sntpRes.Server, sntpRes.Stratum, sntpRes.Time.Unix(), sntpRes.RTT.Milliseconds())
	}
	fmt.Printf("FES_NETWORK_READY board=%s address=%s\n", board.Name, iface.Address())
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, api.String()+"/api/v1/games", nil)
	if err != nil {
		return err
	}
	if config.APIHost != "" {
		request.Host = config.APIHost
	}
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil {
		return err
	}
	if len(body) > 1<<20 || response.StatusCode != 200 {
		return fmt.Errorf("network probe HTTP status=%d bytes=%d", response.StatusCode, len(body))
	}
	var catalog struct {
		Games []struct {
			ID string `json:"id"`
		} `json:"games"`
	}
	if err = json.Unmarshal(body, &catalog); err != nil {
		return err
	}
	ids := make([]string, 0, len(catalog.Games))
	for _, game := range catalog.Games {
		ids = append(ids, game.ID)
	}
	encoded, _ := json.Marshal(ids)
	if err = iface.Err(); err != nil {
		return err
	}
	fmt.Printf("FES_NETWORK_PROBE PASS ids=%s stats=%s\n", encoded, iface.Stats())
	return nil
}
func main() {
	if err := run(); err != nil {
		panic(err)
	}
}
