// SPDX-License-Identifier: GPL-3.0-or-later
package hostclient

import (
	"context"
	"errors"
	"fmt"
	"image"
	"net/http"

	"github.com/fes-system/fes/sources/software/internal/ndsframe"
	"github.com/fes-system/fes/sources/software/protocol"
)

func ndsFrameBinding(s SessionResult) (ndsframe.Binding, bool) {
	p := s.CorePackage
	if s.State != "active" || s.ErrorCode != "" || p == nil || s.RuntimeInput == nil || s.Input == nil ||
		(s.Input.State != "attached" && s.Input.State != "reconnecting") {
		return ndsframe.Binding{}, false
	}
	b := ndsframe.Binding{Target: s.Target, TargetID: s.TargetID, Session: s.ID, Input: s.Input.SessionID, Runtime: *s.RuntimeInput}
	if !b.Valid() || b.Runtime.Generation != p.Generation || b.Runtime.PackageID != p.PackageID {
		return ndsframe.Binding{}, false
	}
	return b, protocol.NDSActive(diskPackage(p))
}

// IsNDSCorePackage reports whether p is an active DS core package.
func IsNDSCorePackage(p *SessionCorePackage) bool {
	return protocol.NDSActive(diskPackage(p))
}

// NDSFrameCapable checks the active DS package and input attachment.
// The caller supplies the authenticated paired launcher client.
func NDSFrameCapable(s SessionResult) bool {
	_, ok := ndsFrameBinding(s)
	return ok
}

// NDSFrame obtains the two stacked LCDs and capture sequence for one
// observed play. A stale binding or a display fallback returns no pixels.
func (c *Client) NDSFrame(ctx context.Context, expected SessionResult) (*image.RGBA, uint32, error) {
	b, ok := ndsFrameBinding(expected)
	if !ok {
		return nil, 0, errors.New("DS preview requires an attached DS session")
	}
	req, err := c.NewRequest(ctx, http.MethodGet, ndsframe.Path, http.NoBody)
	if err != nil {
		return nil, 0, err
	}
	b.SetHeaders(req.Header)
	resp, err := c.HTTPClient().Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("DS preview: HTTP %d", resp.StatusCode)
	}
	m, ok := b.Reply(resp.Header)
	if !ok || resp.ContentLength != ndsframe.Bytes {
		return nil, 0, errors.New("invalid DS preview metadata")
	}
	rgb, err := ReadResponseBody(resp, ndsframe.Bytes)
	if err != nil {
		return nil, 0, err
	}
	dst := image.NewRGBA(image.Rect(0, 0, ndsframe.Width, ndsframe.Height))
	for src, i := 0, 0; src < len(rgb); src, i = src+3, i+4 {
		dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = rgb[src], rgb[src+1], rgb[src+2], 255
	}
	return dst, m.Sequence, nil
}
