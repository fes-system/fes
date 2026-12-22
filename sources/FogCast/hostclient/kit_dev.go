package hostclient

import (
	"context"
	"fmt"
	"net/http"

	"github.com/fes-system/fes/sources/software/internal/kitdev"
)

// KitDevMode reads the kit's developer mode and who is using the kit.
func (c *Client) KitDevMode(ctx context.Context) (kitdev.State, error) {
	if c == nil {
		return kitdev.State{}, fmt.Errorf("host client is nil")
	}
	var st kitdev.State
	err := c.getJSON(ctx, "/api/v1/kit/dev-mode", &st)
	return st, err
}

// SetKitDevMode saves developer mode and the hold on the kit.
func (c *Client) SetKitDevMode(ctx context.Context, s kitdev.Settings) (kitdev.State, error) {
	if c == nil {
		return kitdev.State{}, fmt.Errorf("host client is nil")
	}
	var st kitdev.State
	err := c.doJSON(ctx, http.MethodPut, "/api/v1/kit/dev-mode", s, &st)
	return st, err
}
