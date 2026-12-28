// SPDX-License-Identifier: GPL-3.0-or-later
// Package ndsframe defines the paired launcher's single-frame contract.
package ndsframe

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	Path        = "/api/v1/launcher/nds-frame"
	Width       = 256
	Height      = 384
	Bytes       = Width * Height * 3
	ContentType = "application/octet-stream"
)

// Binding names both the active host play and its exact input attachment.
// Capturing a preview neither acquires nor releases the input source.
type Binding struct {
	Target, TargetID string
	Session, Input   string
	Runtime          protocol.RuntimeInputIdentity
}

func (b Binding) Valid() bool {
	for _, v := range []string{b.Target, b.TargetID, b.Session, b.Input} {
		if v == "" || strings.TrimSpace(v) != v {
			return false
		}
	}
	return b.Runtime.Kind == protocol.RuntimeInputDescribed && b.Runtime.Validate() == nil
}

func (b Binding) SetHeaders(h http.Header) {
	h.Set(protocol.HostTargetHeader, b.Target)
	h.Set(protocol.HostTargetIDHeader, b.TargetID)
	h.Set(protocol.HostSessionIDHeader, b.Session)
	h.Set("X-FogCast-Input-Session-ID", b.Input)
	h.Set("X-FogCast-Runtime-Instance", b.Runtime.RuntimeInstance)
	h.Set(protocol.CorePackageIDHeader, b.Runtime.PackageID)
	h.Set(protocol.CoreGenerationHeader, strconv.FormatUint(b.Runtime.Generation, 10))
}

func (b Binding) Matches(h http.Header) bool {
	want := make(http.Header)
	b.SetHeaders(want)
	return exactlyOnce(h, want)
}

// Reply also rejects absent, non-canonical or duplicate frame headers.
// ParseDisplayFrameHeaders alone maps bad sequence values to a valid zero.
func (b Binding) Reply(h http.Header) (protocol.DisplayFrameMetadata, bool) {
	m := protocol.ParseDisplayFrameHeaders(h)
	want := make(http.Header)
	b.SetHeaders(want)
	protocol.SetDisplayFrameHeaders(want, m)
	want.Set("Content-Type", ContentType)
	return m, b.Accepts(m) && exactlyOnce(h, want)
}

func exactlyOnce(h, want http.Header) bool {
	for k, v := range want {
		if got := h.Values(k); len(got) != 1 || got[0] != v[0] {
			return false
		}
	}
	return true
}

func (b Binding) Accepts(m protocol.DisplayFrameMetadata) bool {
	return m.CoreID == protocol.NDSCore && m.PackageID == b.Runtime.PackageID && m.Generation == b.Runtime.Generation &&
		m.Source == protocol.DisplayFrameSourceRaw && m.CaptureFormat == "fv56" && m.PixelFormat == protocol.DisplayFramePixelFormatRGB24 &&
		m.Width == Width && m.Height == Height && m.Stride == Width*3
}
