package tenfoot

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/internal/kitnetwork"
)

// settingsNetworkState is the kit's wired address in Settings › Network:
// what the kit host has in force, and the person's edit of it. A new
// static address is a trial the kit host undoes unless Keep comes in time.
type settingsNetworkState struct {
	supported bool // the kit host answered GET /api/v1/kit/network
	loading   bool
	busy      bool
	gen       int
	state     kitnetwork.State
	// trialUntil is the trial's end on this clock.
	trialUntil time.Time
	draft      kitnetwork.Settings
	editing    bool // draft differs from state on purpose
}

// Settings › Network rows for the wired address.
const (
	netModeRow    = "net-mode"
	netAddressRow = "net-address"
	netGatewayRow = "net-gateway"
	netDNSRow     = "net-dns"
	netApplyRow   = "net-apply"
	netKeepRow    = "net-keep"
)

// kitNetworkAvailableLocked is the kit's own screen talking to its own
// kit host, which can set the wired address.
func (a *App) kitNetworkAvailableLocked() bool {
	return a.kitDisplay && a.client != nil && a.client.Client != nil
}

// refreshKitNetworkLocked reads the wired choice as Network opens.
func (a *App) refreshKitNetworkLocked() {
	if !a.kitNetworkAvailableLocked() || a.network.busy {
		return
	}
	n := &a.network
	n.gen++
	n.loading = true
	gen, client, ctx := n.gen, a.client, a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		st, err := client.KitNetwork(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.network.gen != gen {
			return
		}
		a.network.loading = false
		if err != nil {
			// An older kit host has no route: no rows.
			a.network.supported = false
			return
		}
		a.network.supported = true
		a.setKitNetworkStateLocked(st)
	}()
}

func (a *App) setKitNetworkStateLocked(st kitnetwork.State) {
	n := &a.network
	n.state = st
	n.trialUntil = time.Time{}
	if st.Trial {
		n.trialUntil = a.clockNowLocked().Add(time.Duration(st.TrialRemainingMS) * time.Millisecond)
	}
	if !n.editing {
		n.draft = st.Settings
		n.draft.DNS = append([]string(nil), st.DNS...)
	}
}

func (a *App) settingsKitNetworkRowsLocked() []SettingsRow {
	n := &a.network
	if !a.kitNetworkAvailableLocked() || !n.supported {
		return nil
	}
	mode := "Automatic (DHCP)"
	if n.draft.Mode == kitnetwork.ModeStatic {
		mode = "Static"
	}
	if n.busy {
		mode += "  ·  applying…"
	}
	rows := []SettingsRow{{ID: netModeRow, Label: "Address", Value: mode}}
	if n.draft.Mode == kitnetwork.ModeStatic {
		rows = append(rows,
			SettingsRow{ID: netAddressRow, Label: "IP address", Value: orHint(n.draft.Address, "e.g. 192.168.1.50/24")},
			SettingsRow{ID: netGatewayRow, Label: "Gateway", Value: orHint(n.draft.Gateway, "e.g. 192.168.1.1")},
			SettingsRow{ID: netDNSRow, Label: "DNS server", Value: orHint(strings.Join(n.draft.DNS, ", "), "same as the gateway")},
		)
	}
	if a.kitNetworkDraftChangedLocked() {
		rows = append(rows, SettingsRow{ID: netApplyRow, Label: "Use this address", Value: a.padHintLocked("A apply")})
	}
	if n.state.Trial {
		value := a.padHintLocked("A keep")
		if left := n.trialUntil.Sub(a.clockNowLocked()); left > 0 {
			value = a.padHintLocked(fmt.Sprintf("A keep  ·  back to DHCP in %ds", int(left.Seconds()+0.5)))
		}
		rows = append(rows, SettingsRow{ID: netKeepRow, Label: "Keep " + n.state.Address, Value: value})
	}
	return rows
}

func orHint(value, hint string) string {
	if strings.TrimSpace(value) == "" {
		return hint
	}
	return value
}

func (a *App) kitNetworkDraftChangedLocked() bool {
	n := &a.network
	d, s := n.draft, n.state.Settings
	if d.Mode != s.Mode {
		return true
	}
	return d.Mode == kitnetwork.ModeStatic && (d.Address != s.Address || d.Gateway != s.Gateway || strings.Join(d.DNS, ",") != strings.Join(s.DNS, ","))
}

// handleKitNetworkRowLocked acts on a wired-address row.
func (a *App) handleKitNetworkRowLocked(id string, cmd Command) {
	n := &a.network
	if n.busy {
		return
	}
	switch id {
	case netModeRow:
		switch cmd {
		case CmdLeft, CmdRight, CmdSelect:
			n.editing = true
			if n.draft.Mode == kitnetwork.ModeStatic {
				n.draft = kitnetwork.Settings{Mode: kitnetwork.ModeDHCP}
			} else {
				n.draft.Mode = kitnetwork.ModeStatic
				if n.state.Mode == kitnetwork.ModeStatic {
					n.draft = n.state.Settings
				}
			}
		}
	case netAddressRow, netGatewayRow, netDNSRow:
		if cmd != CmdSelect {
			return
		}
		kind, initial := settingsOSKNetAddress, n.draft.Address
		switch id {
		case netGatewayRow:
			kind, initial = settingsOSKNetGateway, n.draft.Gateway
		case netDNSRow:
			kind, initial = settingsOSKNetDNS, strings.Join(n.draft.DNS, ", ")
		}
		a.openSettingsTextOSKLocked(kind, initial)
		// Addresses are digits, dots and a slash.
		a.settingsOSKField.OSK.CyclePage(1)
	case netApplyRow:
		if cmd == CmdSelect {
			a.applyKitNetworkLocked()
		}
	case netKeepRow:
		if cmd == CmdSelect {
			a.keepKitNetworkLocked()
		}
	}
}

// submitKitNetworkOSKLocked stores a typed field in the draft.
func (a *App) submitKitNetworkOSKLocked() {
	n := &a.network
	text := strings.TrimSpace(a.settingsOSKField.Buffer)
	n.editing = true
	switch a.settingsOSKKind {
	case settingsOSKNetAddress:
		// A bare address gets the common home-network size.
		if text != "" && !strings.Contains(text, "/") {
			text += "/24"
		}
		n.draft.Address = text
	case settingsOSKNetGateway:
		n.draft.Gateway = text
	case settingsOSKNetDNS:
		n.draft.DNS = nil
		for _, f := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' }) {
			n.draft.DNS = append(n.draft.DNS, f)
		}
	}
	a.closeSettingsOSKLocked()
}

// applyKitNetworkLocked sends the draft. A static address comes back as a
// trial the person keeps from the Keep row.
func (a *App) applyKitNetworkLocked() {
	n := &a.network
	if _, _, err := kitnetwork.Check(n.draft); err != nil {
		a.settingsStatus = strings.TrimPrefix(err.Error(), kitnetwork.ErrInvalid.Error()+": ")
		a.status = a.settingsStatus
		return
	}
	n.busy = true
	n.gen++
	gen, client, ctx, draft := n.gen, a.client, a.ctx, n.draft
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		st, err := client.SetKitNetwork(ctx, draft)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.network.busy = false
		if a.network.gen != gen {
			return
		}
		a.network.editing = false
		if err != nil {
			a.settingsStatus = "Couldn't use that address. Your FES is back on DHCP."
			a.status = a.settingsStatus
			a.refreshKitNetworkLocked()
			a.refreshSettingsWiredLocked()
			return
		}
		a.setKitNetworkStateLocked(st)
		a.refreshSettingsWiredLocked()
		if st.Trial {
			a.settingsStatus = "Using " + st.Address + ". Keep it, or your FES goes back to DHCP in 2 minutes."
		} else {
			a.settingsStatus = "Your FES asks your router for an address again."
		}
		a.status = a.settingsStatus
	}()
}

func (a *App) keepKitNetworkLocked() {
	n := &a.network
	n.busy = true
	n.gen++
	gen, client, ctx := n.gen, a.client, a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		st, err := client.ConfirmKitNetwork(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.network.busy = false
		if a.network.gen != gen {
			return
		}
		if err != nil {
			a.settingsStatus = "The new address had already gone back to DHCP."
			a.status = a.settingsStatus
			a.refreshKitNetworkLocked()
			a.refreshSettingsWiredLocked()
			return
		}
		a.setKitNetworkStateLocked(st)
		a.settingsStatus = "Kept " + st.Address + "."
		a.status = a.settingsStatus
	}()
}
