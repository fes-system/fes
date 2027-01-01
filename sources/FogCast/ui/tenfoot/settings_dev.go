package tenfoot

import (
	"context"
	"errors"
	"net/http"
	"runtime"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/kitdev"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// devModeEvery is how often the kit's own screen reads developer mode again:
// the test pool changes who is using the kit.
const devModeEvery = 5 * time.Second

const devModeRow = "dev-mode"

// devModeState is the kit's developer mode as the kit host has it.
type devModeState struct {
	supported   bool // the kit host answered GET /api/v1/kit/dev-mode
	unsupported bool // the kit host has no such route: stop asking
	saving      bool
	gen         int // a save makes a read that is still under way stale
	readAt      time.Time
	state       kitdev.State
}

func (a *App) devModeAvailableLocked() bool {
	return a.kitDisplay && a.client != nil && a.client.Client != nil && !a.dev.unsupported
}

// tickDevModeLocked keeps the shown developer mode current.
func (a *App) tickDevModeLocked(now time.Time) {
	if !a.devModeAvailableLocked() || a.dev.saving || (!a.dev.readAt.IsZero() && now.Sub(a.dev.readAt) < devModeEvery) {
		return
	}
	a.dev.readAt = now
	a.callDevModeLocked(func(ctx context.Context, c *Client) (kitdev.State, error) { return c.KitDevMode(ctx) }, nil)
}

func (a *App) setDevModeLocked(s kitdev.Settings, done string) {
	if !a.devModeAvailableLocked() || !a.dev.supported || a.dev.saving {
		return
	}
	a.dev.saving = true
	a.callDevModeLocked(func(ctx context.Context, c *Client) (kitdev.State, error) { return c.SetKitDevMode(ctx, s) },
		func(err error) {
			a.settingsStatus = done
			if err != nil {
				a.settingsStatus = "Couldn't save developer mode."
			}
			a.status = a.settingsStatus
		})
}

// callDevModeLocked runs one kit host call off the frame. After a change,
// done reports its result with a.mu held.
func (a *App) callDevModeLocked(call func(context.Context, *Client) (kitdev.State, error), done func(error)) {
	a.dev.gen++
	gen, client, ctx := a.dev.gen, a.client, a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		st, err := call(ctx, client)
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.dev.gen != gen {
			return
		}
		a.dev.saving = false
		if err == nil {
			a.dev.supported, a.dev.state = true, st
			a.publishDevModeLocked()
		} else if status := (*hostclient.HTTPStatusError)(nil); errors.As(err, &status) && status.StatusCode == http.StatusNotFound {
			a.dev.unsupported, a.dev.supported = true, false
		}
		if done != nil {
			done(err)
		}
	}()
}

// devModeStatus says what the switch changed. Only Linux ties SSH to it; FesOS
// (goos tamago) has its own SSH login.
func devModeStatus(goos string, on bool) string {
	switch {
	case on && goos == "tamago":
		return "Developer mode is on: tests allowed. Hold it from Home."
	case on:
		return "Developer mode is on: tests and SSH allowed. Hold it from Home."
	case goos == "tamago":
		return "Developer mode is off. No test pool."
	default:
		return "Developer mode is off. No test pool, no SSH."
	}
}

func (a *App) toggleDevModeLocked() {
	if a.dev.state.Enabled {
		a.setDevModeLocked(kitdev.Settings{}, devModeStatus(runtime.GOOS, false))
		return
	}
	a.setDevModeLocked(kitdev.Settings{Enabled: true}, devModeStatus(runtime.GOOS, true))
}

// toggleKitHoldLocked is Home's Hold kit and Release kit.
func (a *App) toggleKitHoldLocked() {
	if !a.dev.state.Enabled {
		a.status = "This kit is not in developer mode."
		return
	}
	if a.dev.state.Hold {
		a.setDevModeLocked(kitdev.Settings{Enabled: true}, "Released. Tests may use this kit again.")
		return
	}
	done := "This kit is yours. No new test will start on it."
	if a.dev.state.User != "" {
		done = "No new test will start. " + a.dev.state.User + " finishes first."
	}
	a.setDevModeLocked(kitdev.Settings{Enabled: true, Hold: true}, done)
}

func (a *App) publishDevModeLocked() {
	st := a.dev.state
	a.devShown.Store(rooms.DevMode{Enabled: st.Enabled, Hold: st.Hold, User: st.User})
}

// shownDevMode is room.dev_mode(): safe to call from a room without a.mu.
func (a *App) shownDevMode() rooms.DevMode {
	st, _ := a.devShown.Load().(rooms.DevMode)
	return st
}
