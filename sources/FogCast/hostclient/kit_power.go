package hostclient

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// kitPowerHTTPTimeout outlasts a stop that writes a large save, then the
// host's own power request bound.
const kitPowerHTTPTimeout = 4 * time.Minute

// RestartKit stops what the kit runs and restarts it.
func (c *Client) RestartKit(ctx context.Context) error { return c.kitPower(ctx, "restart") }

// ShutDownKit stops what the kit runs and shuts it down.
func (c *Client) ShutDownKit(ctx context.Context) error { return c.kitPower(ctx, "shutdown") }

func (c *Client) kitPower(ctx context.Context, action string) error {
	if c == nil {
		return fmt.Errorf("host client is nil")
	}
	power := *c
	powerHTTP := *c.launchHTTP
	powerHTTP.Timeout = kitPowerHTTPTimeout
	power.httpClient = &powerHTTP
	var result struct {
		Accepted bool `json:"accepted"`
	}
	return power.doJSONStatuses(ctx, http.MethodPost, "/api/v1/kit/power", map[string]string{"action": action}, &result, http.StatusAccepted)
}
