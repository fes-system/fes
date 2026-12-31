// SPDX-License-Identifier: GPL-3.0-or-later
package hostapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/host"
	"github.com/fes-system/fes/sources/software/internal/ndsframe"
	"github.com/fes-system/fes/sources/software/protocol"
)

func (s *sessionCoordinator) ndsFrameBinding(targetID string) (ndsframe.Binding, bool) {
	input, ok := s.inputStatus()
	if !ok || (input.State != host.RemoteInputAttached && input.State != host.RemoteInputReconnecting) {
		return ndsframe.Binding{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b := ndsframe.Binding{Target: s.target, TargetID: targetID, Session: s.id, Input: input.SessionID, Runtime: s.inputBinding.ndsTouch}
	return b, !s.busy && b.Valid()
}

func (a *applicationHandler) launcherNDSFrame(w http.ResponseWriter, r *http.Request, targetID string) {
	// CaptureFrame treats a blank name as the foreground target. Never
	// forward caller-selected targets, encodings or capture sources.
	name, ok := a.kitTarget(targetID)
	if !ok || name == "" || name != r.Header.Get(protocol.HostTargetHeader) {
		writeError(w, http.StatusForbidden, "TARGET_MISMATCH", "launcher target does not match the paired target")
		return
	}
	if r.URL.RawQuery != "" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "DS preview does not accept parameters")
		return
	}
	s := a.session.forSessionID(r.Header.Get(protocol.HostSessionIDHeader))
	before, ok := s.ndsFrameBinding(targetID)
	if !ok || before.Target != name || !before.Matches(r.Header) {
		writeError(w, http.StatusConflict, "INPUT_BUSY", "DS input attachment changed")
		return
	}
	svc, ok := a.service.(interface {
		PairedNDSFrame(context.Context, ndsframe.Binding) (protocol.CapturedFrame, protocol.Status, error)
	})
	if !ok {
		writeError(w, http.StatusNotImplemented, string(protocol.CodeUnsupportedOperation), "DS preview is unavailable")
		return
	}
	ctx := s.scoped(fogcast.WithPairedTarget(r.Context(), targetID))
	frame, st, err := svc.PairedNDSFrame(ctx, before)
	if err != nil || !before.Accepts(frame.Meta) || (st.CorePackage != nil && frame.Meta.CoreID != st.CorePackage.CoreID) ||
		len(frame.Data) != ndsframe.Bytes || frame.ContentType != ndsframe.ContentType {
		writeError(w, http.StatusServiceUnavailable, "PREVIEW_UNAVAILABLE", "no current stacked DS frame")
		return
	}
	// A package and generation may recur after a daemon restart. Check
	// the paired runtime itself without reconciling or claiming input.
	current, enabled := a.kitTarget(targetID)
	after, ok := s.ndsFrameBinding(targetID)
	if st.Recovery != "" || st.LastError != nil || ndsTouchBinding(st) != before.Runtime ||
		!enabled || current != name || !ok || before != after {
		writeError(w, http.StatusConflict, "INPUT_BUSY", "DS session changed during capture")
		return
	}
	before.SetHeaders(w.Header())
	protocol.SetDisplayFrameHeaders(w.Header(), frame.Meta)
	w.Header().Set("Content-Type", ndsframe.ContentType)
	w.Header().Set("Content-Length", strconv.Itoa(ndsframe.Bytes))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(frame.Data)
}
