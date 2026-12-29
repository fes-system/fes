// SPDX-License-Identifier: GPL-3.0-or-later
package ndsframe

import (
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestBindingAcceptsAnyNonEmptyCoreID(t *testing.T) {
	id := protocol.RuntimeInputIdentity{
		Kind:            protocol.RuntimeInputDescribed,
		RuntimeInstance: strings.Repeat("a", 32),
		PackageID:       strings.Repeat("1", 64),
		Generation:      7,
	}
	b := Binding{Target: "kit", TargetID: "paired", Session: "s1", Input: "i1", Runtime: id}
	m := protocol.DisplayFrameMetadata{
		CoreID:        "org.custom-nds",
		PackageID:     id.PackageID,
		Generation:    id.Generation,
		Source:        protocol.DisplayFrameSourceRaw,
		CaptureFormat: "fv56",
		PixelFormat:   protocol.DisplayFramePixelFormatRGB24,
		Width:         Width,
		Height:        Height,
		Stride:        Width * 3,
	}
	if !b.Accepts(m) {
		t.Fatalf("expected alternate core ID frame accepted: %+v", m)
	}
	m.CoreID = ""
	if b.Accepts(m) {
		t.Fatalf("expected empty core ID frame rejected: %+v", m)
	}
}
