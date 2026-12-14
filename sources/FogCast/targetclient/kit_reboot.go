package targetclient

import (
	"context"
	"fmt"
	"net/http"
)

// RebootKit requests a controlled reboot of an idle target, acquiring the kit
// lease if free and refusing if another session holds it.
func (c *Client) RebootKit(ctx context.Context) error {
	var accepted struct {
		Rebooting bool `json:"rebooting"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/v1/kit/reboot", nil, &accepted); err != nil {
		return err
	}
	if !accepted.Rebooting {
		return fmt.Errorf("kit reboot response did not confirm reboot")
	}
	return nil
}
