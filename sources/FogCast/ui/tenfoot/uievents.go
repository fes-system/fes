package tenfoot

import (
	"context"
	"github.com/fes-system/fes/sources/software/hostclient"
	"strings"
	"time"
)

func (a *App) rememberFlightLocked(id string) {
	id = strings.TrimSpace(id)
	if !validClientFlightID(id) {
		return
	}
	a.flightID = id
}

func (a *App) rememberFlightsFromEventsLocked(events []hostclient.SessionEvent) {
	for i := len(events) - 1; i >= 0; i-- {
		if validClientFlightID(events[i].FlightID) {
			a.flightID = events[i].FlightID
			return
		}
	}
}

func (a *App) clientStampLocked() ClientStamp {
	return ClientStampNow().withFlight(a.flightID)
}

func (a *App) postUIEventLocked(kind string, detail map[string]string) {
	if a == nil || a.client == nil {
		return
	}
	stamp := a.clientStampLocked()
	if a.skipDuplicateUIEventLocked(kind, detail) {
		return
	}
	event := UIEvent{
		TSUTC:    stamp.TsUTC,
		MonoMS:   stamp.MonoMS,
		FlightID: stamp.FlightID,
		Layer:    "ui",
		Kind:     kind,
		Severity: "ok",
		Detail:   detail,
	}
	client := a.client
	parent := a.ctx
	go func() {
		ctx := parent
		if ctx == nil {
			ctx = context.Background()
		}
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		_ = client.PostUIEvent(cctx, event)
	}()
}

func (a *App) skipDuplicateUIEventLocked(kind string, detail map[string]string) bool {
	key := uiEventKey(kind, detail)
	if key == "" {
		return false
	}
	if kind == "ui.nav" {
		if a.lastNavKey == key {
			return true
		}
		a.lastNavKey = key
		return false
	}
	return false
}

func uiEventKey(kind string, detail map[string]string) string {
	if kind == "ui.nav" {
		return strings.TrimSpace(detail["view"])
	}
	return ""
}

func (a *App) debugHUDSnapshotLocked() DebugHUDSnapshot {
	if !a.debugHUD {
		return DebugHUDSnapshot{}
	}
	lines := make([]string, 0, 4)
	if id := strings.TrimSpace(a.flightID); id != "" {
		short := id
		if len(short) > 8 {
			short = short[:8]
		}
		lines = append(lines, "flight "+short)
	} else {
		lines = append(lines, "flight —")
	}
	if a.kitLeaseHave {
		gen := shortLeaseGeneration(a.kitLease.Generation)
		if gen == "" {
			gen = "—"
		}
		ttl := formatLeaseExpiry(a.kitLease)
		if ttl == "" {
			ttl = "—"
		}
		lines = append(lines, "gen "+gen+"  ttl "+ttl)
	} else {
		lines = append(lines, "lease unread")
	}
	errLine := strings.TrimSpace(a.launch.ErrorMessage)
	if errLine == "" {
		errLine = strings.TrimSpace(a.launch.Message)
	}
	if a.launch.Phase != "error" && a.launch.Phase != "host" {
		if a.stopPhase == "error" || a.stopPhase == "host" {
			errLine = strings.TrimSpace(a.stopMessage)
		} else {
			errLine = ""
		}
	}
	if errLine == "" {
		lines = append(lines, "err —")
	} else {
		lines = append(lines, "err "+errLine)
	}
	return DebugHUDSnapshot{Enabled: true, Lines: lines}
}
