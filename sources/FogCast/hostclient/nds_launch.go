// SPDX-License-Identifier: GPL-3.0-or-later
package hostclient

import (
	"context"
	"errors"
	"net/url"
	"slices"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// NDSPackage identifies one installed package compatible with the paired kit.
type NDSPackage struct {
	ID, Version string
}

// NDSOptions describes the exact catalog row. The user must choose a package
// and a backup size. An empty Packages list means none match this kit.
type NDSOptions struct {
	GameID, CardSHA256 string
	Packages           []NDSPackage
}

// CanSetUpNDS reports whether the paired launcher may offer explicit
// card setup. Check placement and readiness on a copy. The catalog row
// stays browse-only and authorization still requires an exact card.
func (g Game) CanSetUpNDS() bool {
	if g.ID == "" || g.Kind != "raw" || g.System != string(protocol.NDSPlatform) || g.CoreID != "" ||
		g.PackageID != "" || g.Launchable {
		return false
	}
	g.Launchable = true
	return g.LaunchBlock() == ""
}

// GameReleasesWithNDSCards keeps each preferred release and adds raw
// DS siblings for explicit setup. The preferred row may itself be a ZIP.
// Only grouped DS releases need a detail lookup. Neither request hashes
// a card or asks the target to launch it.
func (c *Client) GameReleasesWithNDSCards(ctx context.Context, key string) ([]Game, error) {
	releases, err := c.GameReleases(ctx, key)
	if err != nil {
		return nil, err
	}
	for _, g := range releases {
		if g.System != string(protocol.NDSPlatform) || g.VariantCount < 2 || g.CoreID != "" || g.PackageID != "" {
			continue
		}
		detail, err := c.Game(ctx, g.ID)
		if err != nil || detail.ID != g.ID || detail.GameKey != g.GameKey {
			continue
		}
		for _, sibling := range detail.Editions {
			if sibling.ID == g.ID || sibling.GameKey != g.GameKey || !sibling.CanSetUpNDS() {
				continue
			}
			sibling.VariantCount = detail.VariantCount
			releases = append(releases, sibling)
		}
	}
	return releases, nil
}

// NDSLaunchOptions reads an explicit raw card and checks the host's installed
// packages against the live target on the caller's paired transport.
func (c *Client) NDSLaunchOptions(ctx context.Context, gameID string) (NDSOptions, error) {
	if c == nil {
		return NDSOptions{}, errors.New("host client is nil")
	}
	if !protocol.ValidMediaGameID(gameID) {
		return NDSOptions{}, errors.New("invalid DS game ID")
	}
	// The host hashes up to 512 MiB. Never substitute a launchable sibling
	// via Game(), which would detach the row from the requested digest.
	var row struct {
		Game
		SHA256 string `json:"nds_card_sha256"`
	}
	reader := *c
	reader.httpClient = c.directMediaHTTP()
	if err := reader.getJSON(ctx, "/api/v1/games/"+url.PathEscape(gameID)+"?nds_card=1", &row); err != nil {
		return NDSOptions{}, err
	}
	if row.ID != gameID || row.System != string(protocol.NDSPlatform) || row.Kind != "raw" ||
		!row.RootOnline || row.State != "available" || protocol.ValidateDigest(row.SHA256) != nil {
		return NDSOptions{}, errors.New("DS card is unavailable or has changed")
	}
	packages, err := c.NDSPackages(ctx)
	if err != nil {
		return NDSOptions{}, err
	}
	return NDSOptions{GameID: gameID, CardSHA256: row.SHA256, Packages: packages}, nil
}

// NDSPackages checks installed packages against the caller's live target
// without asking the host to read or hash any library cards.
func (c *Client) NDSPackages(ctx context.Context) ([]NDSPackage, error) {
	caps, err := c.TargetCapabilities(ctx)
	if err != nil {
		return nil, err
	}
	if caps.Platform != "de25_nano" || !slices.Contains(caps.ProgrammingProfiles, protocol.NDSProfile) {
		return nil, nil
	}
	library, err := c.CoreLibrary(ctx)
	if err != nil {
		return nil, err
	}
	var packages []NDSPackage
	for _, pkg := range library.Packages {
		if !protocol.DeclaresNDS(pkg.Descriptor) {
			continue
		}
		installed, err := c.CorePackage(ctx, pkg.PackageID)
		if err != nil {
			return nil, err
		}
		if ndsCompatible(installed.Descriptor, caps.ABIs) {
			packages = append(packages, NDSPackage{ID: installed.PackageID, Version: installed.Descriptor.Core.Version})
		}
	}
	return packages, nil
}

// Match the runtime's first compatible computer ABI. All required
// interfaces must be advertised together on that ABI, at exact versions.
func ndsCompatible(d corepackage.Descriptor, abis []protocol.RuntimeABI) bool {
	if !protocol.DeclaresNDS(d) {
		return false
	}
	for _, abi := range abis {
		if !protocol.ComputerABI(abi.ID, int64(abi.Major), int64(abi.Minor)) || int64(abi.Minor) < d.ABI.Minor {
			continue
		}
		for _, required := range d.Interfaces {
			if required.Required && !slices.ContainsFunc(abi.Interfaces, func(i protocol.RuntimeInterface) bool {
				return i.ID == required.ID && int64(i.Major) == required.Major && int64(i.Minor) == required.Minor
			}) {
				return false
			}
		}
		return true
	}
	return false
}

// LaunchNDSStamped starts one explicitly selected DS card on the paired
// target. Only the host can select private system images.
func (c *Client) LaunchNDSStamped(ctx context.Context, gameID string, selection protocol.NDSSelection, stamp ClientStamp) (SessionResult, error) {
	if c == nil {
		return SessionResult{}, errors.New("host client is nil")
	}
	if !protocol.ValidMediaGameID(gameID) || !selection.Valid() || selection.System != (protocol.NDSSystem{}) {
		return SessionResult{}, errors.New("invalid DS card selection")
	}
	result, err := c.launchStamped(ctx, gameID, &selection, false, stamp)
	if err == nil && result.ErrorCode == "" && (result.GameID != gameID || result.CorePackage == nil ||
		result.CorePackage.CoreID == "" || result.CorePackage.PackageID != selection.PackageID) {
		return SessionResult{}, errors.New("host did not confirm the selected DS game and package")
	}
	return result, err
}
