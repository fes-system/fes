package tenfoot

import (
	"context"
	"strings"
	"time"
)

// osImageIdle is how long a kit must go without input and without a game
// before it applies a downloaded OS image on its own (ADR 0012).
const osImageIdle = 15 * time.Minute

// OSImageView is the Settings view of the kit's OS image against the
// channel. State is one of current, available, staged, trial,
// software-first, failed or none.
type OSImageView struct {
	State          string
	Version        string
	RunningVersion string
	Automatic      bool
	Reason         string
}

// OSImageService follows the channel's OS image. A managed Linux kit sets
// it from the catalog manager; a FesOS kit sets its own with
// SetOSImageService.
type OSImageService interface {
	Offer(ctx context.Context, refresh bool) (OSImageView, error)
	// Download downloads and stages the offered image.
	Download(ctx context.Context) error
	// Apply reboots the kit into a trial of the staged image.
	Apply(ctx context.Context) error
}

// SetOSImageService adds the Settings > Updates System image row backed by
// svc. The idle rule counts from this call.
func (a *App) SetOSImageService(svc OSImageService) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.osImage = svc
	a.osImageStartedAt = time.Now()
}

// IdleFor reports whether the kit has had no input and no game for d, the
// rule a follower uses before it restarts the kit into a new OS image.
func (a *App) IdleFor(now time.Time, d time.Duration) bool { return a.osImageIdleFor(now, d) }

// noteOSImageActivityLocked records a running game. The idle rule counts
// from the later of the last input and the last tick a game ran, so a kit
// is not rebooted right after a game that a remote client stopped.
func (a *App) noteOSImageActivityLocked(now time.Time) {
	if a.osImage == nil {
		return
	}
	if a.gameRunningLocked() {
		a.osImageLastGame = now
	}
}

func (a *App) gameRunningLocked() bool {
	switch a.session.State {
	case "active", "launching", "stopping":
		return true
	}
	return a.launch.Phase == "launching" || a.stopPhase == "stopping"
}

// osImageIdleFor reports whether the kit has had no input and no game for d.
func (a *App) osImageIdleFor(now time.Time, d time.Duration) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.gameRunningLocked() || a.osImageBusy {
		return false
	}
	// Real input only: attract resets lastInput whenever it has nothing to
	// play, which would keep a kit without attract items busy forever.
	last := a.userInputAt
	if a.osImageLastGame.After(last) {
		last = a.osImageLastGame
	}
	if a.osImageStartedAt.After(last) {
		last = a.osImageStartedAt
	}
	return !last.IsZero() && now.Sub(last) >= d
}

func (a *App) refreshOSImageLocked(refresh bool) {
	if a == nil || a.osImage == nil || a.osImageLoading {
		return
	}
	svc := a.osImage
	a.osImageLoading = true
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		view, err := svc.Offer(ctx, refresh)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.osImageLoading = false
		defer a.finishCheckLocked(checkingOSImage, "System image", a.settingsOSImageValueLocked, err)
		if err != nil {
			a.osImageErr = err.Error()
			return
		}
		a.osImageErr = ""
		a.osImageView = view
		a.osImageHaveView = true
	}()
}

// selectOSImageLocked downloads an available image, or restarts into a
// staged one. Both are a person's choice, so they skip the automatic rules.
func (a *App) selectOSImageLocked() {
	if a == nil || a.osImage == nil || a.osImageBusy {
		return
	}
	if !a.osImageHaveView {
		a.refreshOSImageLocked(true)
		a.settingsStatus = checkingOSImage
		a.status = a.settingsStatus
		return
	}
	view := a.osImageView
	var run func(context.Context) error
	var doing, done string
	switch view.State {
	case "available", "failed":
		run = a.osImage.Download
		doing = "Downloading system image " + view.Version + "..."
		done = "System image " + view.Version + " is ready  ·  Select to restart"
	case "staged":
		if a.gameRunningLocked() {
			a.settingsStatus = "Stop the game before restarting to update"
			a.status = a.settingsStatus
			return
		}
		run = a.osImage.Apply
		doing = "Restarting to system image " + view.Version + "..."
		done = "Restarting..."
	default:
		a.refreshOSImageLocked(true)
		a.settingsStatus = checkingOSImage
		a.status = a.settingsStatus
		return
	}
	a.osImageBusy = true
	a.settingsStatus = doing
	a.status = a.settingsStatus
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		err := run(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.osImageBusy = false
		if err != nil {
			a.settingsStatus = "System image: " + err.Error()
		} else {
			a.settingsStatus = done
		}
		a.status = a.settingsStatus
		a.refreshOSImageLocked(false)
	}()
}

func (a *App) settingsOSImageValueLocked() string {
	if a.osImageBusy {
		return "Working..."
	}
	if !a.osImageHaveView {
		if a.osImageErr != "" {
			return "Check failed  ·  Select to retry"
		}
		return "Select to check"
	}
	view := a.osImageView
	current := strings.TrimSpace(view.RunningVersion)
	if current == "" {
		current = "Unknown"
	}
	switch view.State {
	case "current":
		return current + "  ·  Up to date"
	case "available":
		return current + "  ·  Select to download " + view.Version
	case "staged":
		if view.Automatic {
			return current + "  ·  Select to restart to " + view.Version + " (or it updates when idle)"
		}
		return current + "  ·  Select to restart to " + view.Version
	case "trial":
		return current + "  ·  Checking the new image"
	case "software-first":
		return current + "  ·  " + view.Version + " needs newer FES software first"
	case "failed":
		return current + "  ·  " + view.Version + " did not start  ·  Select to retry"
	default:
		return current + "  ·  None in this channel"
	}
}
