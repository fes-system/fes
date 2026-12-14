package corecatalog

import (
	"crypto/ed25519"
	"encoding/hex"
	"strings"
)

const (
	// OfficialSourceID is the publisher and source identifier of the built-in FES catalog.
	OfficialSourceID = "org.fes.official"
	// OfficialSourceLabel is the display label for the built-in official catalog source.
	OfficialSourceLabel = "FES Official"
	// OfficialCatalogBaseURL is the HTTPS base URL template for the official Catalog v2 feed.
	OfficialCatalogBaseURL = "https://catalog.fes-system.org/v2/{channel}"
	// OfficialCatalogPublicKeyHex is the pinned Ed25519 public key for the official catalog feed.
	OfficialCatalogPublicKeyHex = "1baed1704c5c99ee0a269e235d1568bf30f509e64ee5c81c6fd064e97c08e27e"
)

// OfficialDelegatedChannels are the official channels signed by the farm's
// online key rather than the pinned key (ADR 0010). The pinned key certifies
// that key in the channel's channel-key.json; kits accept it for these
// channels and nothing else.
var OfficialDelegatedChannels = []string{"nightly"}

// DefaultOfficialSource returns the built-in pinned FES official catalog source
// configured for channel ("stable", "experimental", or "nightly").
func DefaultOfficialSource(channel string) Source {
	ch := strings.ToLower(strings.TrimSpace(channel))
	switch ch {
	case "experimental", "nightly":
	default:
		ch = "stable"
	}
	pub, err := hex.DecodeString(OfficialCatalogPublicKeyHex)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		panic("catalog v2: invalid built-in official public key")
	}
	return Source{
		ID:                OfficialSourceID,
		Label:             OfficialSourceLabel,
		BaseURL:           OfficialCatalogBaseURL,
		Channel:           ch,
		PublicKey:         ed25519.PublicKey(pub),
		DelegatedChannels: append([]string(nil), OfficialDelegatedChannels...),
		Official:          true,
		Enabled:           true,
	}
}
