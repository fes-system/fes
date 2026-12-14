package fogcast

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

type hdmiPrShellServiceClient struct {
	fakeServiceClient
	calls int
	last  protocol.HdmiPrShellRequest
	err   error
}

func (c *hdmiPrShellServiceClient) HdmiPrShell(_ context.Context, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, error) {
	c.calls++
	c.last = req
	if c.err != nil {
		return protocol.HdmiPrShellStatus{}, c.err
	}
	out := protocol.HdmiPrShellStatus{Supported: true}
	switch req.Action {
	case "start":
		out.Active = true
		out.ScanoutActive = true
		out.ActivePersona = "idle"
	case "switch":
		out.Active = true
		out.ScanoutActive = true
		out.ActivePersona = req.Persona
		out.WindowOpen = req.RequiresHpsWindow
		out.CoreRunning = true
	case "stop_to_idle":
		out.Active = true
		out.ScanoutActive = true
		out.ActivePersona = "idle"
	}
	return out, nil
}

func (c *hdmiPrShellServiceClient) ListHdmiPrShells(context.Context) (protocol.KitHdmiPrShellInventory, error) {
	c.calls++
	if c.err != nil {
		return protocol.KitHdmiPrShellInventory{}, c.err
	}
	return protocol.KitHdmiPrShellInventory{Bundles: []protocol.HdmiPrShellBundleInfo{{PackageID: strings.Repeat("a", 64)}}}, nil
}

func (c *hdmiPrShellServiceClient) InstallHdmiPrShell(_ context.Context, _ int64, r io.Reader) (protocol.KitHdmiPrShellInstall, error) {
	c.calls++
	if r != nil {
		_, _ = io.Copy(io.Discard, r)
	}
	if c.err != nil {
		return protocol.KitHdmiPrShellInstall{}, c.err
	}
	return protocol.KitHdmiPrShellInstall{Bundle: protocol.HdmiPrShellBundleInfo{PackageID: strings.Repeat("a", 64)}, Created: true}, nil
}

func (c *hdmiPrShellServiceClient) SelectHdmiPrShell(_ context.Context, pkgID string) (protocol.HdmiPrShellBundleInfo, error) {
	c.calls++
	if c.err != nil {
		return protocol.HdmiPrShellBundleInfo{}, c.err
	}
	return protocol.HdmiPrShellBundleInfo{PackageID: pkgID, Signed: true}, nil
}

func (c *hdmiPrShellServiceClient) DeleteHdmiPrShell(context.Context, string) error {
	c.calls++
	return c.err
}

func TestHdmiPrShellServiceRoutesExplicitAndSelectedTargets(t *testing.T) {
	a := &hdmiPrShellServiceClient{}
	b := &hdmiPrShellServiceClient{}
	s := &Service{
		requestTimeout: time.Second,
		uploadTimeout:  time.Second,
		selectedTarget: "kit-b",
		targets: []TargetConfig{
			{Name: "kit-a", TargetID: "target-a", Enabled: true},
			{Name: "kit-b", TargetID: "target-b", Enabled: true},
		},
		targetClients: map[string]serviceClient{"kit-a": a, "kit-b": b},
	}

	got, err := s.HdmiPrShell(context.Background(), "", protocol.HdmiPrShellRequest{Action: "status"})
	if err != nil || !got.Supported || b.calls != 1 || a.calls != 0 {
		t.Fatalf("selected status got=%+v err=%v a=%d b=%d", got, err, a.calls, b.calls)
	}
	got, err = s.HdmiPrShell(context.Background(), "kit-a", protocol.HdmiPrShellRequest{Action: "start", BundlePath: "/tmp/pr-shell"})
	if err != nil || !got.Active || a.calls != 1 || b.calls != 1 {
		t.Fatalf("explicit start got=%+v err=%v a=%d b=%d", got, err, a.calls, b.calls)
	}
	if _, err := s.HdmiPrShell(context.Background(), "missing", protocol.HdmiPrShellRequest{Action: "status"}); err == nil {
		t.Fatal("unknown target must fail")
	}

	pkgID := strings.Repeat("a", 64)
	if inv, err := s.ListHdmiPrShells(context.Background(), "kit-a"); err != nil || len(inv.Bundles) != 1 || a.calls != 2 {
		t.Fatalf("ListHdmiPrShells = (%+v, %v) a.calls=%d", inv, err, a.calls)
	}
	if inst, err := s.InstallHdmiPrShell(context.Background(), "kit-a", 4, bytes.NewReader([]byte("test"))); err != nil || !inst.Created || a.calls != 3 {
		t.Fatalf("InstallHdmiPrShell = (%+v, %v) a.calls=%d", inst, err, a.calls)
	}
	if sel, err := s.SelectHdmiPrShell(context.Background(), "kit-a", pkgID); err != nil || sel.PackageID != pkgID || a.calls != 4 {
		t.Fatalf("SelectHdmiPrShell = (%+v, %v) a.calls=%d", sel, err, a.calls)
	}
	if err := s.DeleteHdmiPrShell(context.Background(), "kit-a", pkgID); err != nil || a.calls != 5 {
		t.Fatalf("DeleteHdmiPrShell = %v a.calls=%d", err, a.calls)
	}
}
