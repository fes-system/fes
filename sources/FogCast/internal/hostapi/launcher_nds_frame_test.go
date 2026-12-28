// SPDX-License-Identifier: GPL-3.0-or-later
package hostapi_test

import (
	"context"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/host"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/internal/ndsframe"
	"github.com/fes-system/fes/sources/software/protocol"
)

type ndsPreviewFixture struct {
	*displayFrameTestService
	runtime           protocol.RuntimeInputIdentity
	browser, launcher http.Handler
	session           hostclient.SessionResult
}

func (f *ndsPreviewFixture) PairedNDSFrame(ctx context.Context, b ndsframe.Binding) (protocol.CapturedFrame, protocol.Status, error) {
	f.gotTarget = b.Target
	st, err := f.Status(ctx)
	return f.frame, st, err
}

func newNDSPreviewFixture(t *testing.T, input host.RemoteInputController) *ndsPreviewFixture {
	t.Helper()
	f := &ndsPreviewFixture{runtime: protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDescribed, RuntimeInstance: strings.Repeat("a", 32), PackageID: strings.Repeat("b", 64), Generation: 1<<60 + 3}}
	pkg := &protocol.CorePackageStatus{CoreID: protocol.NDSCore, ProgrammingProfile: protocol.NDSProfile, PackageID: f.runtime.PackageID, Generation: f.runtime.Generation, ABI: protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1}}
	for _, name := range []string{protocol.NDSLoaderInterface, "fes.memory.hps-ddr", "fes.fabric.de25-hps-window"} {
		pkg.ActiveInterfaces = append(pkg.ActiveInterfaces, protocol.RuntimeInterface{ID: name, Major: 1})
	}
	f.displayFrameTestService = &displayFrameTestService{
		displayHostService: displayHostService{
			settings: fogcast.LibraryConfig{SelectedTarget: "other", Targets: []fogcast.TargetConfig{
				{Name: "other", Enabled: true, TargetID: launcherIDB}, {Name: "playing", Enabled: true, TargetID: launcherID},
			}},
			statusTargetHook: func(ctx context.Context, target string) (protocol.Status, error) {
				if target != "playing" || fogcast.PairedTargetFromContext(ctx) != launcherID {
					t.Error("wrong paired target")
				}
				return protocol.Status{State: protocol.StateActive, Development: true, RuntimeInput: &f.runtime, CorePackage: pkg}, nil
			},
		},
		frame: protocol.CapturedFrame{Meta: protocol.DisplayFrameMetadata{
			Source: protocol.DisplayFrameSourceRaw, CaptureFormat: "fv56", PixelFormat: protocol.DisplayFramePixelFormatRGB24,
			Width: 256, Height: 384, Stride: 768, Sequence: 0xfa012345, CoreID: pkg.CoreID, PackageID: pkg.PackageID, Generation: pkg.Generation,
		}, Data: make([]byte, 256*384*3), ContentType: "application/octet-stream"},
	}
	f.browser = hostapi.New(f, hostapi.WithRemoteInputFactory(func(target string) (host.RemoteInputController, error) {
		if target != "playing" {
			t.Error("wrong input target")
		}
		return input, nil
	}))
	var err error
	f.launcher, err = hostapi.NewLauncherHandler(f.browser, distinctKitConfig())
	if err != nil {
		t.Fatal(err)
	}
	// Keep the real test bridge alive across subsequent HTTP requests.
	rec := httptest.NewRecorder()
	f.launcher.ServeHTTP(rec, launcherRequest("GET", "/api/v1/session", nil))
	stream := sessionStreamID(t, rec)
	s, err := hostclient.DecodeSession(rec.Code, rec.Body.Bytes())
	if err != nil || s.Target != "playing" || s.TargetID != launcherID || s.ID == "" || s.Input == nil || s.Input.SessionID != stream || s.RuntimeInput == nil || *s.RuntimeInput != f.runtime || !hostclient.NDSFrameCapable(s) {
		t.Fatalf("DS session did not round-trip: %v %+v %s", err, s, rec.Body)
	}
	f.session = s
	return f
}

func TestNDSFramePairedPreview(t *testing.T) {
	// Exercise the live bridge. The default 40 ms dial budget belongs to the stream failure tests.
	rig := newStreamRigWithTiming(t, time.Hour, 2*time.Second)
	f := newNDSPreviewFixture(t, rig.input)
	owner, err := rig.input.ClaimSource(f.session.Input.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	data := f.frame.Data
	copy(data, []byte{1, 2, 3})
	copy(data[len(data)/2:], []byte{4, 5, 6})
	copy(data[len(data)-3:], []byte{7, 8, 9})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+launcherToken)
		r.Header.Set(protocol.HostTargetIDHeader, launcherID)
		f.launcher.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	client := hostclient.NewClient(server.URL, server.Client())
	s, err := client.Session(t.Context())
	if err != nil || s.ID != f.session.ID || !hostclient.NDSFrameCapable(s) {
		t.Fatalf("paired session: %+v %v", s, err)
	}
	img, seq, err := client.NDSFrame(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	server.Close()
	if f.gotTarget != "playing" || seq != f.frame.Meta.Sequence || img.Bounds() != image.Rect(0, 0, 256, 384) ||
		img.RGBAAt(0, 0) != (color.RGBA{1, 2, 3, 255}) || img.RGBAAt(0, 192) != (color.RGBA{4, 5, 6, 255}) || img.RGBAAt(255, 383) != (color.RGBA{7, 8, 9, 255}) {
		t.Fatalf("bad preview: target=%q sequence=%d bounds=%v", f.gotTarget, seq, img.Bounds())
	}
	if err := owner.Check(); err != nil {
		t.Fatal("input owner displaced", err)
	}
}

func (f *ndsPreviewFixture) request() *http.Request {
	s := f.session
	req := launcherRequest("GET", ndsframe.Path, nil)
	ndsframe.Binding{Target: s.Target, TargetID: s.TargetID, Session: s.ID, Input: s.Input.SessionID, Runtime: *s.RuntimeInput}.SetHeaders(req.Header)
	return req
}

func TestNDSFrameGuard(t *testing.T) {
	f := newNDSPreviewFixture(t, &launcherInput{})
	for _, tc := range []struct {
		name string
		edit func(*http.Request)
	}{
		{"no bearer", func(r *http.Request) { r.Header.Del("Authorization") }},
		{"other bearer", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+launcherTokenB) }},
		{"wrong kit", func(r *http.Request) { r.Header.Set(protocol.HostTargetIDHeader, launcherIDB) }},
		{"foreground", func(r *http.Request) { r.Header.Set(protocol.HostTargetHeader, "other") }},
		{"session", func(r *http.Request) { r.Header.Set(protocol.HostSessionIDHeader, "old") }},
		{"input", func(r *http.Request) { r.Header.Set("X-FogCast-Input-Session-ID", "1") }},
		{"runtime", func(r *http.Request) { r.Header.Set("X-FogCast-Runtime-Instance", strings.Repeat("c", 32)) }},
		{"package", func(r *http.Request) { r.Header.Del(protocol.CorePackageIDHeader) }},
		{"generation", func(r *http.Request) { r.Header.Set(protocol.CoreGenerationHeader, "5") }},
		{"duplicate", func(r *http.Request) { r.Header.Add(protocol.HostTargetIDHeader, launcherIDB) }},
		{"query", func(r *http.Request) { r.URL.RawQuery = "target=other" }},
		{"body", func(r *http.Request) { r.ContentLength = 1 }},
		{"post", func(r *http.Request) { r.Method = "POST" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := f.request()
			tc.edit(req)
			rec := httptest.NewRecorder()
			f.launcher.ServeHTTP(rec, req)
			if rec.Code < 400 || rec.Code >= 500 || f.gotTarget != "" {
				t.Fatalf("dispatched or accepted: %d target=%q", rec.Code, f.gotTarget)
			}
		})
	}
	req := f.request()
	req.Host = "127.0.0.1"
	rec := httptest.NewRecorder()
	f.browser.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound || f.gotTarget != "" {
		t.Fatalf("browser route: %d target=%q", rec.Code, f.gotTarget)
	}
}

func TestNDSFrameRejectsStaleOrMalformedCapture(t *testing.T) {
	f := newNDSPreviewFixture(t, &launcherInput{})
	original := f.frame
	for _, tc := range []struct {
		name string
		edit func(*protocol.CapturedFrame)
	}{
		{"display", func(c *protocol.CapturedFrame) { c.Meta.Source = "display" }},
		{"side by side", func(c *protocol.CapturedFrame) { c.Meta.Width, c.Meta.Height, c.Meta.Stride = 512, 192, 1536 }},
		{"stride", func(c *protocol.CapturedFrame) { c.Meta.Stride++ }},
		{"capture format", func(c *protocol.CapturedFrame) { c.Meta.CaptureFormat = "fvc1" }},
		{"encoding", func(c *protocol.CapturedFrame) { c.ContentType = "image/png" }},
		{"core", func(c *protocol.CapturedFrame) { c.Meta.CoreID = "fes.zx81" }},
		{"package", func(c *protocol.CapturedFrame) { c.Meta.PackageID = strings.Repeat("c", 64) }},
		{"generation", func(c *protocol.CapturedFrame) { c.Meta.Generation++ }},
		{"short", func(c *protocol.CapturedFrame) { c.Data = c.Data[:len(c.Data)-1] }},
		{"long", func(c *protocol.CapturedFrame) { c.Data = append(c.Data, 0) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.frame = original
			tc.edit(&f.frame)
			rec := httptest.NewRecorder()
			f.launcher.ServeHTTP(rec, f.request())
			if rec.Code != 503 || rec.Body.Len() >= ndsframe.Bytes {
				t.Fatalf("frame was not rejected: %d bytes=%d", rec.Code, rec.Body.Len())
			}
		})
	}
}

type previewInput struct {
	launcherInput
	replaced bool
}

func (in *previewInput) Status() host.RemoteInputStatus {
	st := in.launcherInput.Status()
	if in.replaced {
		st.SessionID = "456"
	}
	return st
}

func TestNDSFrameSessionChangedDuringCapture(t *testing.T) {
	for _, change := range []string{"restart", "idle", "attachment", "kit"} {
		t.Run(change, func(t *testing.T) {
			in := &previewInput{}
			f := newNDSPreviewFixture(t, in)
			status := f.statusTargetHook
			f.statusTargetHook = func(ctx context.Context, target string) (protocol.Status, error) {
				st, err := status(ctx, target)
				switch change {
				case "restart": // Same package and generation in a new daemon.
					f.runtime.RuntimeInstance = strings.Repeat("c", 32)
				case "idle":
					st.State = protocol.StateIdle
				case "attachment":
					in.replaced = true
				case "kit":
					f.settings.Targets[1].Enabled = false
				}
				return st, err
			}
			rec := httptest.NewRecorder()
			f.launcher.ServeHTTP(rec, f.request())
			if rec.Code != 409 || rec.Body.Len() >= ndsframe.Bytes || f.gotTarget != "playing" {
				t.Fatalf("did not reject changed session after capture: %d", rec.Code)
			}
		})
	}
}
