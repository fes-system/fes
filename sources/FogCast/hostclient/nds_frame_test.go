// SPDX-License-Identifier: GPL-3.0-or-later
package hostclient

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/ndsframe"
	"github.com/fes-system/fes/sources/software/protocol"
)

func ndsPreviewSession() SessionResult {
	p := &SessionCorePackage{CoreID: protocol.NDSCore, ProgrammingProfile: protocol.NDSProfile, PackageID: strings.Repeat("b", 64), Generation: 1<<60 + 3, ABI: SessionCoreABI{ID: protocol.ComputerABIID, Major: 1}}
	for _, id := range []string{protocol.NDSLoaderInterface, "fes.memory.hps-ddr", "fes.fabric.de25-hps-window"} {
		p.ActiveInterfaces = append(p.ActiveInterfaces, SessionCoreInterface{ID: id, Major: 1})
	}
	return SessionResult{State: "active", ID: "play", Target: "kit", TargetID: "id", CorePackage: p, Input: &SessionInput{State: "attached", SessionID: "123"},
		RuntimeInput: &protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDescribed, RuntimeInstance: strings.Repeat("a", 32), PackageID: p.PackageID, Generation: p.Generation}}
}

func TestNDSFrameSessionGuard(t *testing.T) {
	client := NewClient("http://host", &http.Client{Transport: sessionStopTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("sent a request for an invalid session")
		return nil, nil
	})})
	for _, edit := range []func(*SessionResult){
		func(s *SessionResult) { s.ID = "" },
		func(s *SessionResult) { s.State = "stopping" },
		func(s *SessionResult) { s.Target = "" },
		func(s *SessionResult) { s.TargetID = "" },
		func(s *SessionResult) { s.Input = nil },
		func(s *SessionResult) { s.Input.State = "detached" },
		func(s *SessionResult) { s.Input.SessionID = "" },
		func(s *SessionResult) { s.RuntimeInput = nil },
		func(s *SessionResult) { s.RuntimeInput.RuntimeInstance = "" },
		func(s *SessionResult) { s.RuntimeInput.Generation++ },
		func(s *SessionResult) { s.RuntimeInput.PackageID = strings.Repeat("c", 64) },
		func(s *SessionResult) { s.CorePackage.ActiveInterfaces[0].Major++ },
		func(s *SessionResult) { s.CorePackage.CoreID = "fes.zx81" },
	} {
		s := ndsPreviewSession()
		edit(&s)
		if _, _, err := client.NDSFrame(t.Context(), s); err == nil || NDSFrameCapable(s) {
			t.Fatalf("invalid session accepted: %+v", s)
		}
	}
}

func TestNDSFrameReplyGuard(t *testing.T) {
	s := ndsPreviewSession()
	frame := protocol.DisplayFrameMetadata{CoreID: protocol.NDSCore, PackageID: s.CorePackage.PackageID, Generation: s.CorePackage.Generation,
		Source: "raw", CaptureFormat: "fv56", PixelFormat: "rgb24", Width: 256, Height: 384}
	data := make([]byte, ndsframe.Bytes+1)
	for _, tc := range []struct {
		name string
		edit func(*http.Response)
	}{
		{"zero sequence", nil},
		{"HTTP", func(r *http.Response) { r.StatusCode = 409 }},
		{"target", func(r *http.Response) { r.Header.Set(protocol.HostTargetIDHeader, "other") }},
		{"binding", func(r *http.Response) { r.Header.Del(protocol.HostSessionIDHeader) }},
		{"runtime", func(r *http.Response) { r.Header.Del("X-FogCast-Runtime-Instance") }},
		{"generation", func(r *http.Response) { r.Header.Del(protocol.DisplayFrameGenerationHeader) }},
		{"duplicate", func(r *http.Response) { r.Header.Add(protocol.DisplayFrameWidthHeader, "512") }},
		{"sequence", func(r *http.Response) { r.Header.Set(protocol.DisplayFrameSequenceHeader, "4294967296") }},
		{"display", func(r *http.Response) { r.Header.Set(protocol.DisplayFrameSourceHeader, "display") }},
		{"unknown length", func(r *http.Response) { r.ContentLength = -1 }},
		{"too large", func(r *http.Response) { r.ContentLength++ }},
		{"truncated", func(r *http.Response) { r.Body = io.NopCloser(bytes.NewReader(data[:ndsframe.Bytes-1])) }},
		{"extra byte", func(r *http.Response) { r.Body = io.NopCloser(bytes.NewReader(data)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewClient("http://host", &http.Client{Transport: sessionStopTransport(func(req *http.Request) (*http.Response, error) {
				r := &http.Response{StatusCode: 200, ContentLength: ndsframe.Bytes, Body: io.NopCloser(bytes.NewReader(data[:ndsframe.Bytes])), Header: req.Header.Clone()}
				protocol.SetDisplayFrameHeaders(r.Header, frame)
				r.Header.Set("Content-Type", "application/octet-stream")
				if tc.edit != nil {
					tc.edit(r)
				}
				return r, nil
			})})
			img, seq, err := c.NDSFrame(t.Context(), s)
			if (err == nil) != (tc.edit == nil) || (img != nil) != (tc.edit == nil) || seq != 0 {
				t.Fatalf("pixels=%t sequence=%d err=%v", img != nil, seq, err)
			}
		})
	}
}
