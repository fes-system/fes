package tenfoot

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/gfx"
)

// The rows of Settings › Power, which are also its two confirmations.
const (
	settingsPowerRestart  = "power-restart"
	settingsPowerShutDown = "power-shutdown"
)

// powerActionOff follows settingsPowerShutDown once the game is saved and
// closed and the FES has agreed to shut down.
const powerActionOff = "power-off"

// powerReplyLost is how long the power screen stays up when the host went
// away without an answer. A restart that was accepted ends this launcher well
// before that.
const powerReplyLost = 45 * time.Second

// settingsPowerAvailableLocked reports whether this is the FES's own menu on
// a Linux system that manages its software, which can restart itself.
func (a *App) settingsPowerAvailableLocked() bool {
	return a.managedKitSoftware && a.client != nil
}

func (a *App) settingsPowerRowsLocked() []SettingsRow {
	restart, shutDown := "Starts FES again", "Before you switch off the power"
	switch a.settingsConfirm {
	case settingsPowerRestart:
		restart = a.padHintLocked("A again to restart")
	case settingsPowerShutDown:
		shutDown = a.padHintLocked("A again to shut down")
	}
	return []SettingsRow{
		{ID: settingsPowerRestart, Label: "Restart", Value: restart, Description: "Starts FES again, without switching the power off."},
		{ID: settingsPowerShutDown, Label: "Shut down", Value: shutDown, Description: "FES can't switch the power off itself: you do that afterwards."},
	}
}

// selectPowerLocked asks once, then restarts the FES or shuts it down. The
// power screen covers the menu and takes all input until the FES goes, or
// until the request fails.
func (a *App) selectPowerLocked(id string) {
	if !a.settingsPowerAvailableLocked() || a.powerAction != "" {
		return
	}
	if a.storage.expanding {
		a.settingsStatus = "Wait until the data partition is ready"
		return
	}
	if a.settingsConfirm != id {
		a.settingsConfirm = id
		return
	}
	a.settingsConfirm = ""
	a.settingsStatus = ""
	a.powerAction = id
	request := a.client.RestartKit
	if id == settingsPowerShutDown {
		request = a.client.ShutDownKit
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		err := request(ctx)
		if err == nil {
			if id == settingsPowerShutDown {
				a.mu.Lock()
				a.powerAction = powerActionOff
				a.mu.Unlock()
			}
			return
		}
		var answer *hostclient.HTTPStatusError
		if !errors.As(err, &answer) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(powerReplyLost):
			}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.powerAction = ""
		a.settingsStatus = powerFailure(id, err)
		a.status = a.settingsStatus
	}()
}

func powerFailure(id string, err error) string {
	failed := "FES didn't restart. "
	if id == settingsPowerShutDown {
		failed = "FES didn't shut down. "
	}
	var answer *hostclient.HTTPStatusError
	if errors.As(err, &answer) {
		switch protocol.ErrorCode(answer.Code) {
		case protocol.CodeSaveFailed:
			return failed + "Your game couldn't be saved."
		case protocol.CodeKitLeaseBusy, protocol.CodeKitLeaseDenied:
			return failed + "Another computer is using it."
		case "UPDATE_CONFLICT":
			return failed + "An update is still being checked. Try again in a few minutes."
		}
	}
	return failed + err.Error()
}

// powerScreenText is what the power screen says. Neither board can switch its
// own power off, so the shutdown screen says when to do it: not before the
// game is saved, which can take minutes.
func powerScreenText(action string) (title string, lines []string) {
	switch action {
	case settingsPowerShutDown:
		return "Shutting down", []string{"Keep the power on until this screen says you can switch it off."}
	case powerActionOff:
		return "Shutting down", []string{
			"Wait 30 seconds, then you can switch off the power.",
			"To start your FES again, switch the power off and on.",
		}
	}
	return "Restarting", []string{"Your FES will be back in about a minute."}
}

// drawPowerScreen replaces the whole menu while the FES restarts or shuts
// down.
func drawPowerScreen(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture) {
	dev.BeginFrame()
	used := map[string]struct{}{}
	pal := settingsPaletteFor(snap)
	g := snap.Screen
	frame := rectI{g.contentLeft(), g.contentTop(), g.contentWidth(), g.contentHeight()}
	s := 2
	if frame.W < 880 || frame.H < 480 {
		s = 1
	}
	titleSize, bodySize := 12*s, 8*s
	if !pal.isRetro {
		titleSize, bodySize = 14*s, 9*s
	}
	wrapSize := bodySize
	if pal.bodyFace == gfx.WeightTerminal {
		wrapSize = bodySize * 2
	}
	dev.SetBlend(gfx.BlendNone)
	dev.Clear(pal.bgTop)
	dev.SetBlend(gfx.BlendAlpha)
	drawRetroGradient(dev, frame, pal.bgTop, pal.bgBot, 16)

	pad, lineH := 12*s, 14*s
	panel := rectI{W: min(frame.W-2*pad, 380*s)}
	title, text := powerScreenText(snap.PowerAction)
	var lines []string
	for _, line := range text {
		lines = append(lines, gfx.WrapTextWeight(line, wrapSize, panel.W-2*pad, 3, pal.bodyFace)...)
	}
	panel.H = 2*pad + titleSize + pad + len(lines)*lineH
	panel.X, panel.Y = frame.X+(frame.W-panel.W)/2, frame.Y+(frame.H-panel.H)/2
	drawRetroBevel(dev, panel, pal.barBG, pal.bevelLight, pal.bevelDark, s, false)
	drawRetroLine(dev, labels, used, "", panel.X+pad, panel.Y+pad, panel.W-2*pad, titleSize, pal.titleFace, pal.textCyan, strings.ToUpper(title))
	for i, line := range lines {
		drawRetroLine(dev, labels, used, "", panel.X+pad, panel.Y+2*pad+titleSize+i*lineH, panel.W-2*pad, bodySize, pal.bodyFace, pal.textLight, line)
	}
	dropUnusedLabels(labels, used)
	dev.Present()
}
