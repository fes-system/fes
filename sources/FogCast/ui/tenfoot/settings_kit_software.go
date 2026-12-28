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
	// Outcome is how an earlier switch to Version ended when it did not
	// stay: recovered, cancelled or empty.
	Outcome string
}

// outcomeText says how an earlier switch to the offered release ended, or ""
// when there was none.
func (v kitSoftwareView) outcomeText() string {
	switch v.Outcome {
	case "recovered":
		return "The new FES software didn't start, so your FES went back to the old one."
	case "cancelled":
		return "The switch to the new FES software was cancelled."
	}
	return ""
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
	gen := a.systemUpdateGen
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
		if gen != a.systemUpdateGen {
			return
		}
		a.kitSoftwareErr = ""
		a.kitSoftwareView = view
		a.kitSoftwareHaveView = true
		a.moveLineLocked(&a.kitSoftwareLine, a.kitSoftwareTextLocked())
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
	a.sayLineLocked(&a.kitSoftwareLine, a.kitSoftwareTextLocked())
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		err := svc.Install(ctx)
		view, viewErr := svc.Offer(ctx, false)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.kitSoftwareBusy = false
		a.systemUpdateGen++
		if viewErr == nil {
			a.kitSoftwareView = view
		} else if err == nil {
			a.kitSoftwareView.State = "pending"
		}
		if err != nil {
			a.settingsStatus = "FES software didn't install: " + err.Error()
			a.status = a.settingsStatus
		} else {
			a.sayLineLocked(&a.kitSoftwareLine, a.kitSoftwareTextLocked())
		}
		a.refreshSettingsUpdatesLocked(false)
	}()
}

// kitSoftwareProgressLocked is how far a running FES software download is,
// or "" when none runs.
func (a *App) kitSoftwareProgressLocked() string {
	if j, ok := a.systemJobLocked(jobKindSoftware); ok {
		return jobPhaseText(j)
	}
	if a.kitSoftwareBusy {
		return "downloading"
	}
	return ""
}

// kitSoftwareTextLocked is the FES software update on the status line: its
// download, what the switch waits for, or how it ended. A switch restarts
// this launcher, so the row says when it went in (noteRunningReleaseLocked).
func (a *App) kitSoftwareTextLocked() string {
	view := a.kitSoftwareView
	if progress := a.kitSoftwareProgressLocked(); progress != "" {
		return "FES software " + view.Version + ": " + progress
	}
	if view.State == "pending" {
		if a.gameRunningLocked() {
			return "FES software installed. It starts when the game ends."
		}
		return "FES software installed. It starts when your FES is idle; the menu restarts."
	}
	if text := view.outcomeText(); text != "" {
		return text
	}
	return "FES software: " + a.settingsKitSoftwareValueLocked()
}

func (a *App) settingsKitSoftwareValueLocked() string {
	if progress := a.kitSoftwareProgressLocked(); progress != "" {
		return a.kitSoftwareView.Version + "  ·  " + progress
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
		if a.kitSoftwareUpdated {
			return "Updated  ·  " + current + " is up to date"
		}
		return current + "  ·  Up to date"
	case "pending":
		if a.gameRunningLocked() {
			return "Starts when the game ends  ·  " + view.Version + " is installed"
		}
		return "Starts once idle  ·  " + view.Version + " is installed"
	case "available":
		switch view.Outcome {
		case "recovered":
			return view.Version + " didn't start  ·  Select to retry  ·  Running " + current
		case "cancelled":
			return view.Version + " was cancelled  ·  Select to retry  ·  Running " + current
		}
		return current + "  ·  Select to install " + view.Version
	default:
		return current + "  ·  None in this channel"
	}
}
