package tenfoot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/internal/kitnetwork"
)

type recordingPort struct {
	mu      sync.Mutex
	statics []string
	dhcps   int
}

func (p *recordingPort) ApplyStatic(_ context.Context, s kitnetwork.Static) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.statics = append(p.statics, s.Prefix.String()+" via "+s.Gateway.String())
	return nil
}

func (p *recordingPort) ApplyDHCP(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dhcps++
	return nil
}

func networkRows(app *App) map[string]string {
	out := map[string]string{}
	for _, row := range app.Snapshot().Settings.Rows {
		out[row.ID] = row.Value
	}
	return out
}

func pressNetworkRow(t *testing.T, app *App, id string, cmd Command, now time.Time) {
	t.Helper()
	snap := app.Snapshot()
	for i, row := range snap.Settings.Rows {
		if row.ID == id {
			app.mu.Lock()
			app.settingsIndex = i
			app.mu.Unlock()
			app.HandleCommand(cmd, now)
			return
		}
	}
	t.Fatalf("no row %q in %#v", id, snap.Settings.Rows)
}

func typeNetworkField(t *testing.T, app *App, text string) {
	t.Helper()
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.settingsOSKKind == settingsOSKNone {
		t.Fatal("no keyboard open")
	}
	app.settingsOSKField.Buffer = text
	app.submitSettingsOSKLocked()
}

// On the kit's own screen, Settings › Network sets a static address as a
// trial and keeps it with Keep, through the kit host's real routes.
func TestSettingsNetworkSetsAndKeepsAStaticAddress(t *testing.T) {
	previous := kitWiredStatus
	kitWiredStatus = func() string { return "Connected  ·  waiting for an address" }
	t.Cleanup(func() { kitWiredStatus = previous })
	port := &recordingPort{}
	manager := kitnetwork.New(t.TempDir()+"/wired.json", port)
	defer manager.Close()
	network := hostapi.KitNetworkHandler(manager)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/kit/network") {
			network.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 0)
	app.SetKitDisplay("fes-kit-test")
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	app.mu.Lock()
	app.openSettingsSectionLocked(settingsSectionNetwork)
	app.mu.Unlock()
	waitSnapshot(t, app, func(Snapshot) bool { return networkRows(app)[netModeRow] == "Automatic (DHCP)" })

	pressNetworkRow(t, app, netModeRow, CmdRight, now)
	rows := networkRows(app)
	if rows[netModeRow] != "Static" || rows[netAddressRow] == "" || rows[netGatewayRow] == "" {
		t.Fatalf("static rows: %v", rows)
	}
	pressNetworkRow(t, app, netAddressRow, CmdSelect, now)
	typeNetworkField(t, app, "192.168.1.50")
	pressNetworkRow(t, app, netGatewayRow, CmdSelect, now)
	typeNetworkField(t, app, "10.0.0.1")
	if got := networkRows(app)[netAddressRow]; got != "192.168.1.50/24" {
		t.Fatalf("a bare address should get /24: %q", got)
	}
	// A gateway outside the network is refused here, before the kit host.
	pressNetworkRow(t, app, netApplyRow, CmdSelect, now)
	if st := app.Snapshot().Settings.Status; !strings.Contains(st, "gateway must be another address") || len(port.statics) != 0 {
		t.Fatalf("bad gateway: %q, applied %v", st, port.statics)
	}
	pressNetworkRow(t, app, netGatewayRow, CmdSelect, now)
	typeNetworkField(t, app, "192.168.1.1")
	pressNetworkRow(t, app, netApplyRow, CmdSelect, now)
	waitSnapshot(t, app, func(Snapshot) bool { return strings.Contains(networkRows(app)[netKeepRow], "back to DHCP in") })
	if len(port.statics) != 1 || port.statics[0] != "192.168.1.50/24 via 192.168.1.1" {
		t.Fatalf("applied %v", port.statics)
	}
	if _, ok := networkRows(app)[netApplyRow]; ok {
		t.Fatal("Use this address still offered for the address in force")
	}
	pressNetworkRow(t, app, netKeepRow, CmdSelect, now)
	waitSnapshot(t, app, func(Snapshot) bool { _, ok := networkRows(app)[netKeepRow]; return !ok })
	if st := manager.State(); st.Trial || st.Address != "192.168.1.50/24" {
		t.Fatalf("kit host state %+v", st)
	}

	// Back to automatic.
	pressNetworkRow(t, app, netModeRow, CmdSelect, now)
	pressNetworkRow(t, app, netApplyRow, CmdSelect, now)
	waitSnapshot(t, app, func(Snapshot) bool { _, ok := networkRows(app)[netApplyRow]; return !ok && networkRows(app)[netModeRow] == "Automatic (DHCP)" })
	if port.dhcps != 1 || manager.State().Mode != kitnetwork.ModeDHCP {
		t.Fatalf("dhcp = %d, state %+v", port.dhcps, manager.State())
	}
}

// A kit host without the routes shows only the wired status, and setup's
// Network step offers no static address.
func TestSettingsNetworkHidesTheFormOnAnOlderKitHost(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 0)
	app.SetKitDisplay("fes-kit-test")
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	app.mu.Lock()
	app.openSettingsSectionLocked(settingsSectionNetwork)
	app.mu.Unlock()
	waitSnapshot(t, app, func(Snapshot) bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return !app.network.loading
	})
	rows := networkRows(app)
	if _, ok := rows[netModeRow]; ok || rows["wired"] == "" {
		t.Fatalf("rows on an older host: %v", rows)
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.setupStatusLocked().StaticAddress {
		t.Fatal("setup offers a static address the host cannot set")
	}
}
