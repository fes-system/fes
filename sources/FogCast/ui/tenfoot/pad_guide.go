package tenfoot

import (
	"fmt"
	"image"
	"strings"

	"golang.org/x/image/vector"

	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/gfx"
)

// PadGuideSnapshot is a read-only view over the live controls. The prompt
// remains available without a local USB identity (keyboard and network pads).
type PadGuideSnapshot struct {
	Hint       string
	Pad        ControllersSnapshot
	CoreLabels bool
	DPad       [4]bool
}

// Only borrow the shoulders once the launcher owns input. While playing,
// both shoulders (including an arcade game's sixth button) belong to the core.
func (a *App) padGuideAvailableLocked() bool {
	if !a.roomDuringPlay || a.session.State != "active" || a.sessionDisplayBusy || a.sessionDisplayUncertain || a.stopPhase == "stopping" || a.retryStopLock {
		return false
	}
	if a.settingsOpen || a.roomChoiceOpen || a.detailOpen || a.firmwarePickerOpen || a.firmwareCard.Open || a.guestKeyboard.Machine != "" || a.tapePickerBusy || a.sessionKeypadLocked() {
		return false
	}
	pkg := a.session.CorePackage
	if pkg == nil {
		return false
	}
	// Computers keep their own live keyboard, disk and mouse controls.
	machine := a.machineArtLocked()
	if id := desktopProfiles[machine].family; id != "" {
		switch id {
		case "psx", "megacd", "dreamcast", "cdi", "cd32":
			return true
		default:
			return false
		}
	}
	if machine == "spectrum" || machine == "c64" || machine == "zx81" {
		return false
	}
	if pkg.Gamepad || len(pkg.PadActions) > 0 || a.session.System == "arcade" {
		return true
	}
	// Some kit hosts only report ports or the shell identity.
	for _, iface := range pkg.ActiveInterfaces {
		if iface.ID == "fes.gamepad.ports" || iface.ID == "fes.gamepad" || iface.ID == "fes.gamepad.analog" {
			return true
		}
	}
	return strings.HasPrefix(pkg.CoreID, "mister.") && !a.session.CoreMouse
}

// openPadGuideLocked shows the controls of the pad in use over the menu.
func (a *App) openPadGuideLocked() {
	a.padGuideOpen = true
	a.padGuideID = a.affinity.current.ID
	a.repeat.Clear()
	a.hold.Clear()
}

func (a *App) padGuideSnapshotLocked() PadGuideSnapshot {
	if !a.padGuideAvailableLocked() {
		return PadGuideSnapshot{}
	}
	g := PadGuideSnapshot{Hint: "]  Controls"}
	if a.affinity.current.Kind == InputGamepad {
		g.Hint = a.padHintLocked("RB Controls")
	}
	if !a.padGuideOpen {
		return g
	}
	id := a.padGuideID
	if a.pads[id].Player <= 0 {
		if ids := a.padIDsLocked(); len(ids) > 0 {
			id = ids[0]
		}
	}
	info := a.pads[id]
	p := &g.Pad
	p.Open, p.Family, p.Player, p.Focus = true, info.Family, info.Player, len(padSources)
	p.Identity = info.Name
	if p.Identity == "" {
		p.Identity = "Standard controller"
	}
	if p.Player > 0 {
		p.Identity = fmt.Sprintf("P%d   %s", p.Player, p.Identity)
	} else if _, ok := a.pads[id]; ok {
		p.Identity += "   ·   Menus only"
	}
	a.appendPadRowsLocked(p, id)
	names := a.session.CorePackage.PadActions
	g.CoreLabels = len(names) != 0
	remap := a.padRemapLocked(info.GUID)
	for i, s := range padSources {
		row := &p.Rows[i]
		target := remap.Target(s.code)
		if g.CoreLabels {
			key := padActionKey(target)
			if name := names[key]; name != "" {
				row.Target = strings.ToUpper(strings.Join(strings.Fields(name), " "))
			} else if key != "" {
				row.Target = "Unassigned"
			}
		}
	}
	for i, code := range []remoteinput.Code{remoteinput.ButtonDPadUp, remoteinput.ButtonDPadRight, remoteinput.ButtonDPadDown, remoteinput.ButtonDPadLeft} {
		g.DPad[i] = a.padDown[id][code]
	}
	return g
}

// Draw last on the launcher plane. No live core frame is read back, and the
// underlying hardware room or media list keeps its original focus.
func drawPlayingPadGuide(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	g := snap.PadGuide
	if g.Hint == "" {
		return
	}

	s := newControllersSheet(snap)
	panel := gfx.RGB(17, 26, 43)
	accent := gfx.RGB(112, 234, 217)
	light := gfx.RGB(243, 246, 253)
	muted := gfx.RGB(163, 186, 211)
	if !g.Pad.Open {
		w := sheetTextWidth(s, sheetBody, g.Hint) + 36
		drawRoundRect(dev, s.rect(1240-w, 12, w, 40), s.n(8), panel)
		sheetTextCentre(dev, labels, used, s, 1240-w/2, 32, w, sheetBody, accent, g.Hint)
		return
	}
	snap.Controllers = g.Pad
	fillRectI(dev, image.Rect(0, 0, snap.Screen.Width, snap.Screen.Height), gfx.RGBA(3, 8, 17, 172))
	drawRoundRect(dev, s.rect(20, 66, 1240, 565), s.n(19), gfx.RGB(4, 8, 17))
	drawRoundRect(dev, s.rect(20, 60, 1240, 565), s.n(18), panel)
	sheetText(dev, labels, used, s, 49, 103, 630, sheetTitle, light, "CONTROLS")
	sheetTextRight(dev, labels, used, s, 1230, 103, sheetBody, accent, g.Pad.Identity)
	what := "FES inputs"
	if g.CoreLabels {
		what = "Core actions"
	}
	if snap.Session.System != "" {
		what = strings.ToUpper(snap.Session.System) + "    /    " + what
	}
	if title := snap.Session.Title; title != "" && title != snap.Session.GameID {
		what += "    ·    " + title
	}
	sheetText(dev, labels, used, s, 49, 138, 1180, sheetBody, muted, what)
	drawControllerDiagram(dev, snap, labels, used, s)
	for i, row := range g.Pad.Rows {
		x, y := controllerRowAt[i][0], controllerRowAt[i][1]
		ink, base := light, gfx.RGB(34, 48, 70)
		if row.Pressed {
			ink, base = panel, accent
		}
		drawRoundRect(dev, s.rect(x, y, 340, 44), s.n(8), base)
		w := max(44., sheetTextWidth(s, sheetBody, row.Glyph)+8)
		sheetTextCentre(dev, labels, used, s, x+12+w/2, y+22, w, sheetBody, ink, row.Glyph)
		sheetText(dev, labels, used, s, x+22+w, y+22, 304-w, sheetBody, ink, row.Target)
	}
	sheetText(dev, labels, used, s, 55, 272, 310, sheetBody, light, "D-pad")
	sheetText(dev, labels, used, s, 55, 304, 310, sheetSmall, muted, "Directions")
	fillRectI(dev, s.rect(48, 550, 1184, 2), gfx.RGB(57, 78, 101))
	sheetText(dev, labels, used, s, 49, 585, 720, sheetBody, muted, "Press a button to light it up")
	sheetTextRight(dev, labels, used, s, 1230, 585, sheetBody, light, NewPadPrompts(g.Pad.Family, nil).apply("B Back   ·   SELECT Play"))
}

// Draw the grips as part of the shell. The upper ridge, bottom seam
// and recesses on the sticks keep the silhouette legible at 720p.
func drawGuideBody(dev gfx.Device, s controllersSheet) {
	r := s.rect(413, 202, 454, 274)
	mask := shapeMask(fmt.Sprintf("player-pad:%dx%d", r.Dx(), r.Dy()), r.Dx(), r.Dy(), func(z *vector.Rasterizer) {
		x := float32(r.Dx()) / 454
		y := float32(r.Dy()) / 274
		z.MoveTo(105*x, 0)
		z.CubeTo(31*x, 0, 9*x, 125*y, 2*x, 216*y)
		z.CubeTo(-4*x, 277*y, 49*x, 293*y, 85*x, 247*y)
		z.LineTo(144*x, 185*y)
		z.QuadTo(161*x, 169*y, 180*x, 169*y)
		z.LineTo(274*x, 169*y)
		z.QuadTo(293*x, 169*y, 310*x, 185*y)
		z.LineTo(369*x, 247*y)
		z.CubeTo(405*x, 293*y, 458*x, 277*y, 452*x, 216*y)
		z.CubeTo(445*x, 125*y, 423*x, 0, 349*x, 0)
		z.QuadTo(227*x, 10*y, 105*x, 0)
		z.ClosePath()
	})
	for _, edge := range []struct {
		y int
		c gfx.Color
	}{{7, gfx.RGB(5, 9, 15)}, {3, gfx.RGB(51, 63, 82)}, {-3, gfx.RGB(141, 157, 179)}, {0, gfx.RGB(89, 104, 126)}} {
		drawShape(dev, mask, r.Min.X, r.Min.Y+s.y(float64(edge.y))-s.y(0), edge.c)
	}
}

// The keys are logical FES inputs shared by both shell drivers, never
// translated Settings labels or the legends printed on a particular pad.
func padActionKey(target remoteinput.Code) string {
	switch target {
	case remoteinput.ButtonA:
		return "a"
	case remoteinput.ButtonB:
		return "b"
	case remoteinput.ButtonX:
		return "x"
	case remoteinput.ButtonY:
		return "y"
	case remoteinput.ButtonL:
		return "l"
	case remoteinput.ButtonR:
		return "r"
	case remoteinput.ButtonStart:
		return "start"
	case remoteinput.ButtonSelect:
		return "select"
	}
	return ""
}
