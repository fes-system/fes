//go:build !tamago

package hostclient

import (
	"context"
	"fmt"
	"net/http"

	"github.com/fes-system/fes/sources/software/internal/kitnetwork"
)

// KitNetwork reads the kit's wired address choice.
func (c *Client) KitNetwork(ctx context.Context) (kitnetwork.State, error) {
	if c == nil {
		return kitnetwork.State{}, fmt.Errorf("host client is nil")
	}
	var st kitnetwork.State
	err := c.getJSON(ctx, "/api/v1/kit/network", &st)
	return st, err
}

// SetKitNetwork switches the kit to DHCP, or to a static address on trial
// until ConfirmKitNetwork keeps it.
func (c *Client) SetKitNetwork(ctx context.Context, s kitnetwork.Settings) (kitnetwork.State, error) {
	if c == nil {
		return kitnetwork.State{}, fmt.Errorf("host client is nil")
	}
	var st kitnetwork.State
	err := c.doJSON(ctx, http.MethodPut, "/api/v1/kit/network", s, &st)
	return st, err
}

// ConfirmKitNetwork keeps the static address on trial.
func (c *Client) ConfirmKitNetwork(ctx context.Context) (kitnetwork.State, error) {
	if c == nil {
		return kitnetwork.State{}, fmt.Errorf("host client is nil")
	}
	var st kitnetwork.State
	err := c.mutateJSON(ctx, http.MethodPost, "/api/v1/kit/network/confirm", &st)
	return st, err
}
