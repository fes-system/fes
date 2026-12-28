// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/gfx"
)

type ndsStep int

const (
	ndsReading ndsStep = iota
	ndsRetry
	ndsCore
	ndsSave
	ndsConfirm
)

var ndsBackups = [...]struct {
	bytes uint32
	label string
}{
	{512, "EEPROM   512 bytes"},
	{8192, "EEPROM   8 KiB"},
	{65536, "EEPROM   64 KiB"},
	{262144, "Flash    256 KiB"},
	{524288, "Flash    512 KiB"},
	{1048576, "Flash    1 MiB"},
}

// Only Details for a single raw card offers setup. Keep the catalog's generic
// launch gate closed and preserve placement, readiness and source checks.
func (a *App) canSetUpNDSLocked() bool {
	return a.externalNDSPickerLocked() && a.room != nil && !a.roomDuringPlay && a.detailOpen &&
		a.detailRemoveID == "" && !a.detailRemoveBusy && !a.sessionStopOfferedLocked() && a.roomDetail.CanSetUpNDS()
}

func (a *App) externalNDSPickerLocked() bool {
	return a.client != nil && a.client.paired && !a.kitHost && !a.kitDisplay
}

// Home loads each title's releases concurrently. Share one lazy check per
// room. Details checks again with the exact card when the player opens setup.
func (a *App) ndsReleaseLabelLocked(roomID string) func(context.Context, hostclient.Game) string {
	if (roomID != defaultHomeID && roomID != gameInfoRoomID) || !a.externalNDSPickerLocked() {
		return nil
	}
	client := a.client
	var once sync.Once
	var label string
	return func(ctx context.Context, g hostclient.Game) string {
		if !g.CanSetUpNDS() {
			return ""
		}
		once.Do(func() {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			if packages, err := client.NDSPackages(ctx); err == nil && len(packages) > 0 {
				label = "Set up DS"
			}
		})
		return label
	}
}

type ndsSetup struct {
	cancel            context.CancelFunc
	options           hostclient.NDSOptions
	step              ndsStep
	index, core, save int
	lastSave          uint32
	message           string
}

const ndsSaveHistoryLimit = 1024

// A hint only. The player still chooses the package and capacity and
// confirms Play. A replacement at the same path has a different digest.
func (a *App) ndsSaveHintLocked(sha string) uint32 {
	prefs, err := a.readPreferencesLocked()
	if err == nil {
		for _, c := range prefs.NDSSaves {
			if c.SHA256 == sha && c.Valid() {
				return c.SaveBytes
			}
		}
	}
	return 0
}

func (a *App) rememberNDSSaveLocked(card protocol.NDSCard) {
	if a.preferenceStore == nil && a.prefsPath == "" {
		return
	}
	prefs, err := a.readPreferencesLocked()
	if err != nil {
		if a.preferenceStore != nil || !os.IsNotExist(err) {
			return
		}
		prefs.SafeAreaPct = DefaultSafeAreaPct
	}
	if len(prefs.NDSSaves) > 0 && prefs.NDSSaves[0] == card {
		return
	}
	rest := slices.DeleteFunc(prefs.NDSSaves, func(c protocol.NDSCard) bool { return c.SHA256 == card.SHA256 || !c.Valid() })
	prefs.NDSSaves = slices.Insert(rest[:min(len(rest), ndsSaveHistoryLimit-1)], 0, card)
	// Preference failures are reported independently of the active game.
	a.writePreferencesLocked(a.prefsPath, prefs)
}

func (a *App) closeNDSSetupLocked() {
	if p := a.ndsSetup; p != nil {
		p.cancel()
		a.ndsSetup = nil
	}
}

func (a *App) openNDSSetupLocked() {
	a.closeNDSSetupLocked()
	if !a.canSetUpNDSLocked() || a.kitMutationBlockedLocked() {
		return
	}
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	p := &ndsSetup{cancel: cancel}
	a.ndsSetup = p
	id, client := a.roomDetail.ID, a.client
	go func() {
		defer cancel()
		options, err := client.NDSLaunchOptions(ctx, id)
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.ndsSetup != p {
			return
		}
		if ctx.Err() != nil || a.client != client || !a.canSetUpNDSLocked() || a.roomDetail.ID != id {
			a.closeNDSSetupLocked()
			return
		}
		switch {
		case err != nil:
			p.step, p.message = ndsRetry, "Check the card and the connection to your FES."
		case len(options.Packages) == 0:
			p.step, p.message = ndsRetry, "Install a DS core compatible with your paired DE25."
		default:
			p.step, p.options = ndsCore, options
			p.lastSave = a.ndsSaveHintLocked(options.CardSHA256)
			for i, b := range ndsBackups {
				if b.bytes == p.lastSave {
					p.save = i
					break
				}
			}
		}
	}()
}

func (p *ndsSetup) count() int {
	switch p.step {
	case ndsReading:
		return 0
	case ndsCore:
		return len(p.options.Packages)
	case ndsSave:
		return len(ndsBackups)
	default:
		return 1
	}
}

func (a *App) handleNDSSetupLocked(cmd Command) {
	p := a.ndsSetup
	if p == nil {
		return
	}
	if cmd == CmdBack {
		switch p.step {
		case ndsConfirm:
			p.step, p.index = ndsSave, p.save
		case ndsSave:
			p.step, p.index = ndsCore, p.core
		default:
			a.closeNDSSetupLocked()
		}
		return
	}
	n := p.count()
	if n == 0 {
		return
	}
	switch cmd {
	case CmdUp, CmdLeft:
		p.index = (p.index + n - 1) % n
	case CmdDown, CmdRight:
		p.index = (p.index + 1) % n
	case CmdSelect:
		switch p.step {
		case ndsRetry:
			a.openNDSSetupLocked()
		case ndsCore:
			p.core, p.step, p.index = p.index, ndsSave, p.save
		case ndsSave:
			p.save, p.step, p.index = p.index, ndsConfirm, 0
		case ndsConfirm:
			if !a.canSetUpNDSLocked() || a.roomDetail.ID != p.options.GameID {
				a.closeNDSSetupLocked()
				return
			}
			card := protocol.NDSCard{SHA256: p.options.CardSHA256, SaveBytes: ndsBackups[p.save].bytes}
			a.startGameLocked(a.roomDetail, launchPlan{nds: &protocol.NDSSelection{PackageID: p.options.Packages[p.core].ID, NDSCard: card}})
		}
	}
}

// The renderer and hit test share a detached list. A selection is never
// inferred from the edition that happens to be focused behind Details.
type ndsSetupView struct {
	title, status, hint string
	rows                []string
	index               int
}

func (p *ndsSetup) view(kind InputKind, title string) *ndsSetupView {
	if p == nil {
		return nil
	}
	v := &ndsSetupView{title: "Nintendo DS", index: p.index, status: title}
	action := "choose"
	switch p.step {
	case ndsReading:
		v.status = "Checking the card and installed cores..."
		v.hint = backWord(kind) + " cancel"
		return v
	case ndsRetry:
		v.status = p.message
		v.rows = []string{"Try again"}
		action = "retry"
	case ndsCore:
		v.title = "Choose a DS core"
		for i, pkg := range p.options.Packages {
			v.rows = append(v.rows, fmt.Sprintf("%d   %.12s   %s", i+1, pkg.ID, pkg.Version))
		}
	case ndsSave:
		v.title = "Choose the card's save size"
		v.status = "Use the save type and capacity required by this card."
		for _, b := range ndsBackups {
			label := b.label
			if b.bytes == p.lastSave {
				label += "   Last used"
			}
			v.rows = append(v.rows, label)
		}
	case ndsConfirm:
		v.title = "Start Nintendo DS"
		v.status = fmt.Sprintf("Core %d  %.12s   Card %.12s   %s", p.core+1, p.options.Packages[p.core].ID, p.options.CardSHA256, title)
		v.rows = []string{"Play with " + ndsBackups[p.save].label}
		action = "play"
	}
	v.hint = selectWord(kind) + " " + action + "   " + backWord(kind) + " back"
	return v
}

func (v *ndsSetupView) panel(s Snapshot) listPanel {
	return choicePanel(s, len(v.rows), v.index, 2)
}

func (v *ndsSetupView) draw(dev gfx.Device, s Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	p, l := v.panel(s), retroLookFor(s)
	drawRetroWindow(dev, s, labels, used, l, rectI{p.X, p.Y, p.W, p.H}, "nds-setup-title", v.title, true)
	drawRetroListRows(dev, labels, used, l, p, "nds-setup", len(v.rows), v.index, func(i int) string { return v.rows[i] })
	drawRetroListFooter(dev, labels, used, l, p, "nds-setup", v.status, s.padHint(v.hint))
}
