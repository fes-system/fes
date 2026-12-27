package tenfoot

import (
	"context"
	"strings"
)

// kitSoftwareView is the Settings view of kit software against the channel.
// State is one of none, current, available or pending.
type kitSoftwareView struct {
	State          string
	Version        string
	RunningVersion string
	Automatic      bool
	Reason         string
}

// kitSoftwareService installs the channel's kit software through the kit's
// software supervisor. It is set only on a kit whose software is managed.
type kitSoftwareService interface {
	Offer(ctx context.Context, refresh bool) (kitSoftwareView, error)
	Install(ctx context.Context) error
}

func (a *App) refreshKitSoftwareLocked(refresh bool) {
	if a == nil || a.kitSoftware == nil || a.kitSoftwareLoading {
		return
	}
	svc := a.kitSoftware
	a.kitSoftwareLoading = true
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		view, err := svc.Offer(ctx, refresh)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.kitSoftwareLoading = false
		defer a.finishCheckLocked(checkingKitSoftware, "FES software", a.settingsKitSoftwareValueLocked, err)
		if err != nil {
			a.kitSoftwareErr = err.Error()
			return
		}
		a.kitSoftwareErr = ""
		a.kitSoftwareView = view
		a.kitSoftwareHaveView = true
	}()
}

func (a *App) installKitSoftwareLocked() {
	if a == nil || a.kitSoftware == nil || a.kitSoftwareBusy {
		return
	}
	if !a.kitSoftwareHaveView || a.kitSoftwareView.State != "available" {
		a.refreshKitSoftwareLocked(true)
		a.settingsStatus = checkingKitSoftware
		a.status = a.settingsStatus
		return
	}
	svc := a.kitSoftware
	a.kitSoftwareBusy = true
	a.settingsStatus = "Downloading FES software " + a.kitSoftwareView.Version + "..."
	a.status = a.settingsStatus
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		err := svc.Install(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.kitSoftwareBusy = false
		if err != nil {
			a.settingsStatus = "FES software: " + err.Error()
		} else {
			a.settingsStatus = "FES software queued; your FES switches when idle"
		}
		a.status = a.settingsStatus
		a.refreshSettingsUpdatesLocked(false)
		a.refreshKitSoftwareLocked(false)
	}()
}

func (a *App) settingsKitSoftwareValueLocked() string {
	if a.kitSoftwareBusy {
		return "Installing..."
	}
	if !a.kitSoftwareHaveView {
		if a.kitSoftwareErr != "" {
			return "Check failed  ·  Select to retry"
		}
		return "Select to check"
	}
	view := a.kitSoftwareView
	current := strings.TrimSpace(view.RunningVersion)
	if current == "" {
		current = "Unknown"
	}
	switch view.State {
	case "current":
		return current + "  ·  Up to date"
	case "pending":
		return current + "  ·  Switches when idle"
	case "available":
		return current + "  ·  Select to install " + view.Version
	default:
		return current + "  ·  None in this channel"
	}
}
