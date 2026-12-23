// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import (
	"crypto/sha256"
	"errors"
	"net"
	"strings"

	"github.com/fes-system/fes/platform/embedded/fesos/mdns"
)

// PairedStationMAC returns the stable local unicast MAC derived from the
// provisioned FogCast target UUID.
func PairedStationMAC(targetID string) (string, error) {
	return pairedStation(targetID)
}

// DefaultDHCPHostname formats "fes-de25-<last6mac>" to match Linux
// S20mister-network. Returns "" when mac is missing or invalid.
func DefaultDHCPHostname(mac string) string {
	hex := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(mac), ":", ""))
	if len(hex) != 12 || hex == "000000000000" {
		return ""
	}
	for i := 0; i < len(hex); i++ {
		c := hex[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return ""
		}
	}
	return "fes-de25-" + hex[6:]
}

// pairedStation derives a stable local unicast address from the provisioned
// FogCast target. The boot UUID and bearer never enter a link-layer frame.
func pairedStation(targetID string) (string, error) {
	if !mdns.ValidID(targetID) || targetID == "00000000-0000-0000-0000-000000000000" {
		return "", errors.New("de25-nano: paired station requires a provisioned target UUID")
	}
	sum := sha256.Sum256([]byte("FES DE25 paired station v1\x00" + targetID))
	sum[0] = (sum[0] & 0xfc) | 0x02
	return net.HardwareAddr(sum[:6]).String(), nil
}
