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
	OfficialCatalogBaseURL = "https://catalog.fes-project.org/v2/{channel}"
	// OfficialCatalogPublicKeyHex is the pinned Ed25519 public key for the official catalog feed.
	OfficialCatalogPublicKeyHex = "e6495aca9051efc74b78af450abd626251ffd34a254d4517b3c72037787e21d6"
)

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
		ID:        OfficialSourceID,
		Label:     OfficialSourceLabel,
		BaseURL:   OfficialCatalogBaseURL,
		Channel:   ch,
		PublicKey: ed25519.PublicKey(pub),
		Official:  true,
		Enabled:   true,
	}
}
