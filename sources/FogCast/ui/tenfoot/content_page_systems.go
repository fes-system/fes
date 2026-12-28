package tenfoot

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/internal/systems"
	"github.com/fes-system/fes/sources/software/protocol"
)

// The kit's LAN games page offers games only for the systems the kit's
// installed cores play. The host can't tell which systems those are (a
// package names no system; the catalog entry does), so the launcher sends
// them over loopback whenever they change, and again now and then in case
// the host restarted.
const (
	contentSystemsInterval = 30 * time.Second
	contentSystemsResend   = 5 * time.Minute
)

type contentSystemsSender interface {
	SetContentPageSystems(context.Context, []string, map[string]string) error
}

// contentPageSystems are the systems the installed cores play, sorted: each
// core's catalog system and the systems its file types also play
// (systems.Played), and each core's own catalog system. Cores with no
// catalog entry add nothing.
func (a *App) contentPageSystems(ctx context.Context) ([]string, map[string]string, error) {
	a.mu.Lock()
	local, info := a.localCores, a.coreInfo
	a.mu.Unlock()
	if local == nil || info == nil {
		return nil, nil, fmt.Errorf("kit inventory unavailable")
	}
	cores, err := local.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{}
	coreSystems := map[string]string{}
	for _, c := range cores {
		if c.CoreID == "" || c.PackageID == "" {
			continue
		}
		entry, ok, err := info.Get(c.CoreID)
		if err != nil || !ok || entry.Core.System == "" {
			continue
		}
		coreSystems[c.CoreID] = entry.Core.System
		for _, system := range systems.Played(protocol.System(entry.Core.System), entry.Core.MediaProfile.Extensions) {
			seen[string(system)] = true
		}
	}
	out := make([]string, 0, len(seen))
	for system := range seen {
		out = append(out, system)
	}
	slices.Sort(out)
	return out, coreSystems, nil
}

// followContentPageSystems sends the page's systems until ctx ends.
func (a *App) followContentPageSystems(ctx context.Context, host contentSystemsSender) {
	ticker := time.NewTicker(contentSystemsInterval)
	defer ticker.Stop()
	var sent string
	var sentAt time.Time
	for {
		list, coreSystems, err := a.contentPageSystems(ctx)
		if err == nil {
			key := strings.Join(list, ",") + "|" + fmt.Sprint(coreSystems)
			if key != sent || time.Since(sentAt) >= contentSystemsResend {
				callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				err = host.SetContentPageSystems(callCtx, list, coreSystems)
				cancel()
				if err == nil {
					sent, sentAt = key, time.Now()
				} else if ctx.Err() == nil && key != sent {
					fmt.Fprintf(os.Stderr, "tenfoot: games page systems: %v\n", err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
