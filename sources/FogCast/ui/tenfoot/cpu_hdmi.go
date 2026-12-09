package tenfoot

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

type cpuHdmiOption struct {
	id    string
	label string
}

var (
	cpuHdmiModeOptions = []cpuHdmiOption{
		{id: "off", label: "Off"},
		{id: "beam", label: "Beam"},
		{id: "stripe", label: "Stripe"},
		{id: "frame", label: "Frame"},
	}
	cpuHdmiCRTOptions = []cpuHdmiOption{
		{id: "none", label: "Off"},
		{id: "scanlines", label: "Scanlines"},
		{id: "grille", label: "Aperture grille"},
		{id: "shadow_mask", label: "Shadow mask"},
		{id: "crt_full", label: "CRT full"},
	}
	cpuHdmiScaleOptions = []cpuHdmiOption{
		{id: "bilinear", label: "Bilinear"},
		{id: "nearest", label: "Nearest"},
	}
)

func normalizeCpuHdmiOption(value string, options []cpuHdmiOption) string {
	clean := strings.ToLower(strings.TrimSpace(value))
	for _, opt := range options {
		if clean == opt.id {
			return opt.id
		}
	}
	return options[0].id
}

func cpuHdmiOptionLabel(value string, options []cpuHdmiOption) string {
	norm := normalizeCpuHdmiOption(value, options)
	for _, opt := range options {
		if opt.id == norm {
			return opt.label
		}
	}
	return options[0].label
}

func stepCpuHdmiOption(current string, delta int, options []cpuHdmiOption) string {
	norm := normalizeCpuHdmiOption(current, options)
	idx := 0
	for i, opt := range options {
		if opt.id == norm {
			idx = i
			break
		}
	}
	n := len(options)
	return options[((idx+delta)%n+n)%n].id
}

func normalizeCpuHdmiMode(v string) string  { return normalizeCpuHdmiOption(v, cpuHdmiModeOptions) }
func normalizeCpuHdmiCRT(v string) string   { return normalizeCpuHdmiOption(v, cpuHdmiCRTOptions) }
func normalizeCpuHdmiScale(v string) string { return normalizeCpuHdmiOption(v, cpuHdmiScaleOptions) }

func cpuHdmiModeLabel(v string) string  { return cpuHdmiOptionLabel(v, cpuHdmiModeOptions) }
func cpuHdmiCRTLabel(v string) string   { return cpuHdmiOptionLabel(v, cpuHdmiCRTOptions) }
func cpuHdmiScaleLabel(v string) string { return cpuHdmiOptionLabel(v, cpuHdmiScaleOptions) }

func stepCpuHdmiMode(v string, delta int) string {
	return stepCpuHdmiOption(v, delta, cpuHdmiModeOptions)
}
func stepCpuHdmiCRT(v string, delta int) string {
	return stepCpuHdmiOption(v, delta, cpuHdmiCRTOptions)
}
func stepCpuHdmiScale(v string, delta int) string {
	return stepCpuHdmiOption(v, delta, cpuHdmiScaleOptions)
}

func (a *App) SetCpuHdmiMode(mode string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setCpuHdmiModeLocked(mode, false)
}

func (a *App) SetCpuHdmiCRT(crt string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setCpuHdmiCRTLocked(crt, false)
}

func (a *App) SetCpuHdmiScale(scale string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setCpuHdmiScaleLocked(scale, false)
}

func (a *App) setCpuHdmiModeLocked(mode string, persist bool) {
	norm := normalizeCpuHdmiMode(mode)
	a.cpuHdmiMode = norm
	a.cpuHdmiFailed = false
	a.displaySurroundOverride = nil
	if persist {
		a.persistPrefsLocked("cpu-hdmi-mode")
		a.status = "CPU HDMI " + cpuHdmiModeLabel(norm)
	}
	a.syncSurroundLocked()
	a.syncCpuHdmiLocked()
}

func (a *App) setCpuHdmiCRTLocked(crt string, persist bool) {
	norm := normalizeCpuHdmiCRT(crt)
	a.cpuHdmiCRT = norm
	a.cpuHdmiFailed = false
	if persist {
		a.persistPrefsLocked("cpu-hdmi-crt")
		a.status = "CPU HDMI CRT " + cpuHdmiCRTLabel(norm)
	}
	a.syncCpuHdmiLocked()
}

func (a *App) setCpuHdmiScaleLocked(scale string, persist bool) {
	norm := normalizeCpuHdmiScale(scale)
	a.cpuHdmiScale = norm
	a.cpuHdmiFailed = false
	if persist {
		a.persistPrefsLocked("cpu-hdmi-scale")
		a.status = "CPU HDMI scale " + cpuHdmiScaleLabel(norm)
	}
	a.syncCpuHdmiLocked()
}

func (a *App) cpuHdmiDesiredLocked() bool {
	return normalizeCpuHdmiMode(a.cpuHdmiMode) != "off" &&
		!a.cpuHdmiFailed &&
		a.session.State == "active" &&
		hostclient.CpuHdmiCapable(a.session.CorePackage)
}

func (a *App) syncCpuHdmiLocked() {
	if a.client == nil || a.session.State != "active" || !hostclient.CpuHdmiCapable(a.session.CorePackage) ||
		a.stopPhase == "stopping" || a.retryStopLock || a.sessionDisplayBusy || a.displayOutbound {
		return
	}
	desiredKey := ""
	mode := normalizeCpuHdmiMode(a.cpuHdmiMode)
	scale := normalizeCpuHdmiScale(a.cpuHdmiScale)
	crt := normalizeCpuHdmiCRT(a.cpuHdmiCRT)
	if a.cpuHdmiDesiredLocked() && !a.launcherDisplayFocusedLocked() && !a.roomDuringPlay && !a.sessionDisplayLocked().Visible {
		desiredKey = fmt.Sprintf("%s|%s|%s", mode, scale, crt)
	}
	if desiredKey == a.cpuHdmiAppliedKey {
		return
	}
	if a.cpuHdmiBusy {
		a.cpuHdmiResync = true
		return
	}
	prior := a.session
	epoch := a.sessionDisplayEpoch
	prevKey := a.cpuHdmiAppliedKey
	client := a.client
	a.cpuHdmiBusy = true
	a.cpuHdmiResync = false
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var err error
		if prevKey != "" {
			_, err = client.CpuHdmi(ctx, prior, protocol.CpuHdmiRequest{Action: "stop"})
		}
		if err == nil && desiredKey != "" {
			req := protocol.CpuHdmiRequest{
				Action: "start",
				Mode:   mode,
				Scale:  scale,
				CRT:    crt,
			}
			if mode == "beam" || mode == "stripe" {
				req.Stripes = 8
			}
			_, err = client.CpuHdmi(ctx, prior, req)
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.cpuHdmiBusy = false
		if a.sessionDisplayEpoch != epoch {
			a.cpuHdmiResync = false
			return
		}
		if err != nil {
			a.cpuHdmiFailed = true
			a.cpuHdmiAppliedKey = ""
			a.cpuHdmiResync = false
			a.status = fmt.Sprintf("CPU HDMI unavailable: %s", err)
			return
		}
		a.cpuHdmiAppliedKey = desiredKey
		if a.cpuHdmiResync {
			a.cpuHdmiResync = false
			a.syncCpuHdmiLocked()
		} else if prevKey != "" && a.cpuHdmiAppliedKey == "" {
			if a.menuDisplay != nil && a.sessionReturnDisplayLocked() == protocol.SessionDisplayShown {
				a.syncSurroundLocked()
			} else if !a.launcherDisplayFocusedLocked() && !a.roomDuringPlay && !a.sessionDisplayBusy && !a.displayOutbound &&
				a.stopPhase != "stopping" && !a.retryStopLock {
				a.beginSessionDisplayLocked(protocol.SessionDisplayClosed, false)
			}
		}
	}()
}
