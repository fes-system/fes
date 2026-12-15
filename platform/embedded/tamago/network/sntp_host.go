// SPDX-License-Identifier: GPL-3.0-or-later

package network

import (
	"context"
	"fmt"
	"net/netip"
)

// DefaultSNTPHost is the time service a DHCP build uses when it was built
// without an SNTP server address. Without a wall clock a kit cannot check
// HTTPS certificates, so it cannot fetch its catalog.
const DefaultSNTPHost = "pool.ntp.org"

// maxSNTPHostServers bounds how many resolved addresses one query tries.
const maxSNTPHostServers = 4

// SNTPHostQuery returns an SNTPQueryFunc that resolves host before every query
// and asks the resolved IPv4 addresses in order. Resolving each time follows
// pool rotation and lets a failed lookup be retried by the syncer's backoff.
func SNTPHostQuery(host string, resolve func(context.Context, string) ([]netip.Addr, error), query SNTPQueryFunc) SNTPQueryFunc {
	return func(ctx context.Context, cfg SNTPConfig) (SNTPResult, error) {
		addrs, err := resolve(ctx, host)
		if err != nil {
			return SNTPResult{}, fmt.Errorf("resolve %s: %w", host, err)
		}
		servers := make([]string, 0, maxSNTPHostServers)
		for _, a := range addrs {
			if a.Is4() && !a.IsUnspecified() && !a.IsMulticast() && len(servers) < maxSNTPHostServers {
				servers = append(servers, a.String())
			}
		}
		if len(servers) == 0 {
			return SNTPResult{}, fmt.Errorf("%w: %s has no IPv4 address", ErrSNTPInvalidConfig, host)
		}
		cfg.Servers = servers
		return query(ctx, cfg)
	}
}
