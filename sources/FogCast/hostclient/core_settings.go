package hostclient

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/fes-system/fes/sources/software/protocol"
)

// CoreEntrySettings reads the next-launch settings the kit keeps for a title.
func (c *Client) CoreEntrySettings(ctx context.Context, gameID string) (protocol.CoreData, error) {
	return c.coreEntrySettings(ctx, http.MethodGet, gameID, nil)
}

// SetCoreEntrySettings changes a title's next-launch settings. The host refuses
// the update when the title's package or saved revision has moved on.
func (c *Client) SetCoreEntrySettings(ctx context.Context, gameID string, update protocol.CoreSettingsUpdate) (protocol.CoreData, error) {
	return c.coreEntrySettings(ctx, http.MethodPut, gameID, &update)
}

func (c *Client) coreEntrySettings(ctx context.Context, method, gameID string, update *protocol.CoreSettingsUpdate) (protocol.CoreData, error) {
	if protocol.ValidateGameID(gameID) != nil {
		return protocol.CoreData{}, fmt.Errorf("invalid settings game")
	}
	var payload any
	if update != nil {
		// The path names the title.
		payload = struct {
			ExpectedPackageID string                         `json:"expected_package_id"`
			ExpectedRevision  string                         `json:"expected_revision"`
			MachineModel      *protocol.MachineModelSettings `json:"machine_model"`
		}{update.ExpectedPackageID, update.ExpectedRevision, update.MachineModel}
	}
	var result protocol.CoreData
	if err := c.doJSON(ctx, method, "/api/v1/library/core-entries/"+url.PathEscape(gameID)+"/settings", payload, &result); err != nil {
		return protocol.CoreData{}, err
	}
	if !result.Valid() {
		return protocol.CoreData{}, fmt.Errorf("host returned invalid core settings")
	}
	return result, nil
}
