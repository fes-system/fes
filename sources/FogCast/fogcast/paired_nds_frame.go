// SPDX-License-Identifier: GPL-3.0-or-later
package fogcast

import (
	"context"

	"github.com/fes-system/fes/sources/software/internal/ndsframe"
	"github.com/fes-system/fes/sources/software/protocol"
)

// PairedNDSFrame reads both observations from one paired client. Calling
// Service.Status here would also adopt observed plays. The launcher checks
// the returned status and its local attachment before sending any bytes.
func (s *Service) PairedNDSFrame(parent context.Context, b ndsframe.Binding) (protocol.CapturedFrame, protocol.Status, error) {
	if !b.Valid() || PairedTargetFromContext(parent) != b.TargetID || s.pairedTargetName(b.TargetID) != b.Target {
		return protocol.CapturedFrame{}, protocol.Status{}, canonicalError(protocol.CodeTargetNotFound, nil)
	}
	client, ok := s.pairedTargetClient(b.TargetID)
	if !ok {
		return protocol.CapturedFrame{}, protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	target, ok := client.(displayFrameTarget)
	if !ok {
		return protocol.CapturedFrame{}, protocol.Status{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	ctx, cancel := serviceTimeout(parent, s.requestTimeout)
	defer cancel()
	// Auto arranges the native samples as two stacked LCDs. Explicit raw
	// source would leave them side by side in capture order.
	frame, err := target.CaptureFrame(ctx, protocol.DisplayFrameOptions{Source: protocol.DisplayFrameSourceAuto, Format: protocol.DisplayFrameFormatRaw})
	if err != nil {
		return protocol.CapturedFrame{}, protocol.Status{}, err
	}
	st, err := client.Status(ctx)
	return frame, st, err
}
