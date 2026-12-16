package targetclient

import (
	"context"
	"errors"
	"net/http"

	"github.com/fes-system/fes/sources/software/appliance"
)

// The calls below let a host on the kit follow its update channel for the OS
// image (ADR 0012). Unlike UpdateApplianceForBoard they are separate steps:
// an image is staged when it has downloaded and activated later, when the kit
// is idle, and the new image's own host confirms its trial after the reboot.

// ApplianceCapacityForBoard is ApplianceCapacity for an explicitly selected board.
func (c *Client) ApplianceCapacityForBoard(ctx context.Context, m appliance.Manifest, board string) (appliance.Capacity, error) {
	return c.applianceCapacityForBoard(ctx, m, board)
}

// ActivateAppliance selects a staged image as the next trial and reboots the
// kit. It claims the kit lease the way a recovery does and never takes it from
// another owner. A lost response may still have committed: the caller reads
// status after the reboot rather than sending activation again.
func (c *Client) ActivateAppliance(ctx context.Context, image string) error {
	if !appliance.ValidHash(image) {
		return errors.New("image must be a 64-character lowercase SHA-256")
	}
	if c.kitLease != nil {
		if err := c.kitLease.Acquire(ctx); err != nil {
			return err
		}
	}
	var accepted ApplianceStatus
	err := c.doJSON(ctx, http.MethodPost, "/v1/update/activate", map[string]string{"image_sha256": image}, &accepted)
	if err == nil || !definiteActivationRejection(err) {
		// The kit is rebooting, or may be: drop the pre-reboot authority.
		c.InvalidateKitSession()
	}
	return err
}
