package hostclient

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/protocol"
)

// PrepareLocalCoreEntry resolves a local package and an optional scanned
// cartridge for it to a host entry. The host takes the first of packageIDs
// that can start the game, with anyCopy from any of the game's copies. model is
// the one of a family core to start it on.
func (c *Client) PrepareLocalCoreEntry(ctx context.Context, packageIDs []string, gameID string, anyCopy bool, model protocol.KitHostModel) (CoreEntry, error) {
	return c.prepareLocalCoreEntry(ctx, packageIDs, gameID, anyCopy, "", model)
}

// PrepareLocalMachine resolves a local package to the host entry that starts
// it with nothing in its drives. system is the core's, when it is known: the
// host looks for firmware in that system's BIOS folders.
func (c *Client) PrepareLocalMachine(ctx context.Context, packageID string, system protocol.System, model protocol.KitHostModel) (CoreEntry, error) {
	return c.prepareLocalCoreEntry(ctx, []string{packageID}, "", false, system, model)
}

func (c *Client) prepareLocalCoreEntry(ctx context.Context, packageIDs []string, gameID string, anyCopy bool, system protocol.System, model protocol.KitHostModel) (CoreEntry, error) {
	packageIDs = packageIDs[:min(len(packageIDs), protocol.MaxLocalCoreEntryPackages)]
	if len(packageIDs) == 0 || slices.ContainsFunc(packageIDs, func(id string) bool { return protocol.ValidateDigest(id) != nil }) || (gameID != "" && protocol.ValidateGameID(gameID) != nil) {
		return CoreEntry{}, fmt.Errorf("invalid package or game identity")
	}
	var entry CoreEntry
	request := struct {
		PackageIDs []string        `json:"package_ids"`
		GameID     string          `json:"game_id"`
		AnyCopy    bool            `json:"any_copy,omitempty"`
		System     protocol.System `json:"system,omitempty"`
		Model protocol.KitHostModel `json:"model,omitzero"`
	}{packageIDs, gameID, anyCopy, system, model}
	if err := c.libraryOperation().doJSONStatuses(ctx, http.MethodPost, "/api/v1/library/local-core-entry", request, &entry, http.StatusOK); err != nil {
		return CoreEntry{}, err
	}
	if protocol.ValidateGameID(entry.GameID) != nil || protocol.ValidateDigest(entry.PackageID) != nil || !slices.Contains(packageIDs, entry.PackageID) || entry.CoreID == "" {
		return CoreEntry{}, fmt.Errorf("kit host entry identity mismatch")
	}
	return entry, nil
}

// KitLocalCores returns the kit agent's selected inventory through the host.
func (c *Client) KitLocalCores(ctx context.Context) ([]localcores.Core, error) {
	var result struct {
		Cores []localcores.Core `json:"cores"`
	}
	if err := c.getJSON(ctx, "/api/v1/kit/local-cores", &result); err != nil {
		return nil, err
	}
	if result.Cores == nil {
		return nil, fmt.Errorf("invalid kit core inventory")
	}
	for _, core := range result.Cores {
		if core.CoreID == "" || protocol.ValidateDigest(core.PackageID) != nil {
			return nil, fmt.Errorf("invalid kit core identity")
		}
	}
	return result.Cores, nil
}
