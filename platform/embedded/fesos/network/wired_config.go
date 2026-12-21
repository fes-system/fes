// SPDX-License-Identifier: GPL-3.0-or-later

package network

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"strings"
)

const (
	// WiredConfigPath is the primary wired IPv4 configuration path on the boot FAT volume.
	WiredConfigPath = "FES/NET.JSON"
	// WiredConfigFallbackPath matches FogCast's kitnetwork.DefaultPath mounted under lowercase fesdata3.
	WiredConfigFallbackPath = "fesdata3/network/wired.json"
	// MaxWiredConfigBytes bounds wired config JSON reads.
	MaxWiredConfigBytes = 1024
	// maxWiredDNS bounds configured DNSv4 servers.
	maxWiredDNS = 3
)

// WiredConfig matches FogCast's kitnetwork.Settings JSON schema so Linux and
// bare-metal TamaGo share a single static/DHCP wired IPv4 format.
type WiredConfig struct {
	Mode    string   `json:"mode"`
	Address string   `json:"address,omitempty"`
	Gateway string   `json:"gateway,omitempty"`
	DNS     []string `json:"dns,omitempty"`
}

// ErrInvalidWiredConfig reports malformed or unsafe wired IPv4 settings.
var ErrInvalidWiredConfig = errors.New("network: invalid wired config")

func invalidWired(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidWiredConfig, fmt.Sprintf(format, args...))
}

func wiredBroadcast(p netip.Prefix) netip.Addr {
	b := p.Masked().Addr().As4()
	hostBits := 32 - p.Bits()
	mask := uint32(0xffffffff)
	if hostBits < 32 {
		mask = (uint32(1) << hostBits) - 1
	}
	b[0] |= byte(mask >> 24)
	b[1] |= byte(mask >> 16)
	b[2] |= byte(mask >> 8)
	b[3] |= byte(mask)
	return netip.AddrFrom4(b)
}

func isValidWiredHostAddr(a netip.Addr) bool {
	if !a.Is4() {
		return false
	}
	return !a.IsUnspecified() && !a.IsLoopback() && !a.IsMulticast() && !a.IsLinkLocalUnicast()
}

// ValidateWiredConfig normalizes and validates cfg. A bare IPv4 address in
// static mode defaults to /24.
func ValidateWiredConfig(cfg WiredConfig) (WiredConfig, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	switch mode {
	case "dhcp":
		if strings.TrimSpace(cfg.Address) != "" || strings.TrimSpace(cfg.Gateway) != "" || len(cfg.DNS) != 0 {
			return WiredConfig{}, invalidWired("DHCP takes no address, gateway, or DNS")
		}
		return WiredConfig{Mode: "dhcp"}, nil
	case "static":
	default:
		return WiredConfig{}, invalidWired("mode must be dhcp or static")
	}

	rawAddr := strings.TrimSpace(cfg.Address)
	if rawAddr == "" {
		return WiredConfig{}, invalidWired("static mode requires an address")
	}
	if !strings.Contains(rawAddr, "/") {
		rawAddr += "/24"
	}
	prefix, err := netip.ParsePrefix(rawAddr)
	if err != nil || !prefix.Addr().Is4() {
		return WiredConfig{}, invalidWired("address must look like 192.168.1.50/24")
	}
	if bits := prefix.Bits(); bits < 8 || bits > 30 {
		return WiredConfig{}, invalidWired("prefix length must be /8 to /30")
	}
	addr := prefix.Addr()
	if !isValidWiredHostAddr(addr) {
		return WiredConfig{}, invalidWired("%s is not a valid unicast IPv4 host address", addr)
	}
	netPrefix := prefix.Masked()
	if addr == netPrefix.Addr() || addr == wiredBroadcast(netPrefix) {
		return WiredConfig{}, invalidWired("%s is the network or broadcast address", addr)
	}

	gw, err := netip.ParseAddr(strings.TrimSpace(cfg.Gateway))
	if err != nil || !gw.Is4() {
		return WiredConfig{}, invalidWired("gateway must look like 192.168.1.1")
	}
	if !netPrefix.Contains(gw) || gw == netPrefix.Addr() || gw == wiredBroadcast(netPrefix) || !isValidWiredHostAddr(gw) {
		return WiredConfig{}, invalidWired("gateway must be another unicast host in %s", netPrefix)
	}
	if gw == addr {
		return WiredConfig{}, invalidWired("gateway cannot equal the kit address")
	}

	if len(cfg.DNS) > maxWiredDNS {
		return WiredConfig{}, invalidWired("at most %d DNS servers supported", maxWiredDNS)
	}
	var dns []string
	for _, entry := range cfg.DNS {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		d, err := netip.ParseAddr(trimmed)
		if err != nil || !isValidWiredHostAddr(d) {
			return WiredConfig{}, invalidWired("invalid DNS server %q", trimmed)
		}
		dns = append(dns, d.String())
	}

	return WiredConfig{
		Mode:    "static",
		Address: prefix.String(),
		Gateway: gw.String(),
		DNS:     dns,
	}, nil
}

// ParseWiredConfig strictly decodes JSON wired config bytes and validates them.
func ParseWiredConfig(raw []byte) (WiredConfig, error) {
	if len(raw) == 0 || len(raw) > MaxWiredConfigBytes {
		return WiredConfig{}, invalidWired("size %d outside [1, %d]", len(raw), MaxWiredConfigBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var cfg WiredConfig
	if err := dec.Decode(&cfg); err != nil {
		return WiredConfig{}, invalidWired("malformed JSON")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return WiredConfig{}, invalidWired("trailing JSON data")
	}
	return ValidateWiredConfig(cfg)
}

// EncodeWiredConfig validates and renders canonical JSON bytes for cfg.
func EncodeWiredConfig(cfg WiredConfig) ([]byte, error) {
	norm, err := ValidateWiredConfig(cfg)
	if err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(norm, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// LoadWiredConfig reads FES/NET.JSON, falling back to FESDATA3/network/wired.json.
// When neither exists, it returns (WiredConfig{Mode: "dhcp"}, "default", nil).
func LoadWiredConfig(fsys fs.FS) (WiredConfig, string, error) {
	fallback := WiredConfig{Mode: "dhcp"}
	if fsys == nil {
		return fallback, "default", nil
	}
	for _, candidate := range []string{WiredConfigPath, WiredConfigFallbackPath} {
		f, err := fsys.Open(candidate)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return fallback, candidate, err
		}
		raw, readErr := io.ReadAll(io.LimitReader(f, MaxWiredConfigBytes+1))
		_ = f.Close()
		if readErr != nil {
			return fallback, candidate, readErr
		}
		cfg, parseErr := ParseWiredConfig(raw)
		if parseErr != nil {
			return fallback, candidate, parseErr
		}
		return cfg, candidate, nil
	}
	return fallback, "default", nil
}
