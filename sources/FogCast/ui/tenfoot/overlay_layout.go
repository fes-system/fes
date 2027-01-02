package tenfoot

// Shared overlay geometry for draw and pointer hit-testing.
// Numbers match the current sofa chrome in draw.go.

type rectI struct {
	X, Y, W, H int
}

func (r rectI) contains(x, y int) bool {
	return r.W > 0 && r.H > 0 && x >= r.X && y >= r.Y && x < r.X+r.W && y < r.Y+r.H
}

type listPanel struct {
	X, Y, W, H     int
	HeaderH        int
	FooterH        int
	RowH           int
	Start, Visible int
}

func (p listPanel) contains(x, y int) bool {
	return rectI{p.X, p.Y, p.W, p.H}.contains(x, y)
}

func (p listPanel) rowAt(px, py int) (int, bool) {
	if p.RowH < 1 || p.Visible < 1 {
		return 0, false
	}
	if px < p.X || px >= p.X+p.W {
		return 0, false
	}
	bodyY := p.Y + p.HeaderH
	if py < bodyY {
		return 0, false
	}
	vis := (py - bodyY) / p.RowH
	if vis < 0 || vis >= p.Visible {
		return 0, false
	}
	if py >= bodyY+p.Visible*p.RowH {
		return 0, false
	}
	return p.Start + vis, true
}

func (p listPanel) rowY(visibleIndex int) int {
	return p.Y + p.HeaderH + visibleIndex*p.RowH
}

type detailGeom struct {
	Pane     rectI
	Carousel rectI
}

func detailGeomOf(snap Snapshot) (detailGeom, bool) {
	h := snap.Screen.FooterHeight
	if snap.Detail.Open {
		h = detailPaneHeight(snap.Screen)
	}
	if h < 1 {
		return detailGeom{}, false
	}
	x := snap.Screen.contentLeft()
	w := snap.Screen.contentWidth()
	y := snap.Screen.Height - snap.Screen.Safe.Bottom - h
	minY := snap.Screen.headerY() + snap.Screen.HeaderHeight
	if y < minY {
		y = minY
		h = snap.Screen.Height - snap.Screen.Safe.Bottom - y
	}
	if h < 1 {
		return detailGeom{}, false
	}
	g := detailGeom{Pane: rectI{X: x, Y: y, W: w, H: h}}
	if !snap.Detail.Open || snap.Detail.Count < 1 {
		return g, true
	}
	pad := 24
	shotW := w * 38 / 100
	if shotW < 160 {
		shotW = 160
	}
	if shotW > w/2 {
		shotW = w / 2
	}
	textW := w - shotW - 3*pad
	if textW < 160 {
		return g, true
	}
	g.Carousel = rectI{X: x + w - pad - shotW, Y: y + 12, W: shotW, H: h - 24}
	return g, true
}

func launchOverlayPanel(snap Snapshot) (rectI, bool) {
	if !launchOverlayVisible(snap) {
		return rectI{}, false
	}
	g := snap.Screen
	panelW := 640
	if max := g.contentWidth() - 48; panelW > max {
		panelW = max
	}
	if panelW < 280 {
		panelW = g.contentWidth()
	}
	copy := launchOverlayCopy(snap)
	// Heading, title, phase, progress bar, elapsed time and hint each
	// need their own line; 148 put the elapsed time under the hint.
	panelH := 172
	if copy.Failed {
		panelH = 196
		if n := len(launchOverlayReasonLines(copy.Reason, panelW)); n > 1 {
			panelH += (n - 1) * launchReasonStep
		}
	}
	x := g.contentLeft() + (g.contentWidth()-panelW)/2
	y := g.contentTop() + (g.contentHeight()-panelH)/2
	if y < g.contentTop()+8 {
		y = g.contentTop() + 8
	}
	return rectI{X: x, Y: y, W: panelW, H: panelH}, true
}

// roomDestGeom is the compact destination strip.
func roomDestGeom(snap Snapshot) (rectI, bool) {
	if !snap.Room.Open || snap.Room.Err != "" || snap.Detail.Open || snap.Room.Choice.Open || snap.CoreLibrary.Open || snap.FirmwarePicker.Open || snap.TapePicker.Open || launchOverlayVisible(snap) {
		return rectI{}, false
	}
	if !snap.Room.Destination.Set() || snap.Room.NoPanel {
		return rectI{}, false
	}
	pad := 16
	h := 118
	w := snap.Room.Width - 2*pad
	if w < 120 {
		return rectI{}, false
	}
	x := snap.Room.OffsetX + pad
	y := snap.Room.OffsetY + snap.Room.Height - h - 8
	if y < snap.Room.OffsetY+48 {
		y = snap.Room.OffsetY + 48
		h = snap.Room.OffsetY + snap.Room.Height - 8 - y
	}
	if h < 72 {
		return rectI{}, false
	}
	return rectI{X: x, Y: y, W: w, H: h}, true
}

func roomChoicePanel(snap Snapshot) (listPanel, bool) {
	if !snap.Room.Choice.Open {
		return listPanel{}, false
	}
	return choicePanel(snap, len(snap.Room.Choice.Rows), snap.Room.Choice.Index, 0), true
}

func choicePanel(snap Snapshot, rows, index, statusLines int) listPanel {
	if rows < 1 {
		rows = 1
	}
	g := snap.Screen
	panelW := 640
	if max := g.contentWidth() - 48; panelW > max {
		panelW = max
	}
	if panelW < 280 {
		panelW = g.contentWidth()
	}
	headerH, footerH, rowH := retroListGeometry(snap, false, statusLines, 44)
	visible := rows
	if visible > 6 {
		visible = 6
	}
	panelH := headerH + footerH + visible*rowH + 8
	x := g.contentLeft() + (g.contentWidth()-panelW)/2
	y := g.contentTop() + (g.contentHeight()-panelH)/2
	if y < g.contentTop()+8 {
		y = g.contentTop() + 8
	}
	start := index - visible/2
	if start < 0 {
		start = 0
	}
	if start > rows-visible {
		start = rows - visible
	}
	if start < 0 {
		start = 0
	}
	return listPanel{X: x, Y: y, W: panelW, H: panelH, HeaderH: headerH, FooterH: footerH, RowH: rowH, Start: start, Visible: visible}
}

func firmwarePickerPanel(snap Snapshot) (listPanel, bool) {
	if !snap.FirmwarePicker.Open {
		return listPanel{}, false
	}
	rows := len(snap.FirmwarePicker.Rows)
	if rows < 1 {
		rows = 1
	}
	g := snap.Screen
	panelW := 760
	if max := g.contentWidth() - 48; panelW > max {
		panelW = max
	}
	if panelW < 280 {
		panelW = g.contentWidth()
	}
	headerH, footerH, rowH := retroListGeometry(snap, snap.FirmwarePicker.Path != "", 2, 52)
	visible := rows
	if visible > 8 {
		visible = 8
	}
	maxRows := max(1, (g.contentHeight()-24-headerH-footerH-8)/rowH)
	visible = min(visible, maxRows)
	panelH := headerH + footerH + visible*rowH + 8
	x := g.contentLeft() + (g.contentWidth()-panelW)/2
	y := g.contentTop() + (g.contentHeight()-panelH)/2
	if y < g.contentTop()+8 {
		y = g.contentTop() + 8
	}
	start := snap.FirmwarePicker.Index - visible/2
	if start < 0 {
		start = 0
	}
	if start > rows-visible {
		start = rows - visible
	}
	if start < 0 {
		start = 0
	}
	return listPanel{X: x, Y: y, W: panelW, H: panelH, HeaderH: headerH, FooterH: footerH, RowH: rowH, Start: start, Visible: visible}, true
}

func tapePickerPanel(snap Snapshot) (listPanel, bool) {
	if !snap.TapePicker.Open {
		return listPanel{}, false
	}
	rows := len(snap.TapePicker.Rows)
	if rows < 1 {
		rows = 1
	}
	g := snap.Screen
	panelW := 760
	if max := g.contentWidth() - 48; panelW > max {
		panelW = max
	}
	if panelW < 280 {
		panelW = g.contentWidth()
	}
	footerLines := 2
	if snap.TapePicker.KeyboardHint != "" {
		footerLines++ // separate shortcut line on the retro picker
	}
	headerH, footerH, rowH := retroListGeometry(snap, true, footerLines, 52)
	if machineMediaPanel(snap) {
		headerH = 174
		footerH = 98
		rowH = 48
	}
	visible := rows
	if visible > 8 {
		visible = 8
	}
	maxRows := max(1, (g.contentHeight()-24-headerH-footerH-8)/rowH)
	visible = min(visible, maxRows)
	panelH := headerH + footerH + visible*rowH + 8
	x := g.contentLeft() + (g.contentWidth()-panelW)/2
	y := g.contentTop() + (g.contentHeight()-panelH)/2
	if y < g.contentTop()+8 {
		y = g.contentTop() + 8
	}
	start := snap.TapePicker.Index - visible/2
	if start < 0 {
		start = 0
	}
	if start > rows-visible {
		start = rows - visible
	}
	if start < 0 {
		start = 0
	}
	return listPanel{X: x, Y: y, W: panelW, H: panelH, HeaderH: headerH, FooterH: footerH, RowH: rowH, Start: start, Visible: visible}, true
}

func settingsPanel(snap Snapshot) (listPanel, bool) {
	if !snap.Settings.Open || len(snap.Settings.Rows) == 0 {
		return listPanel{}, false
	}
	g := snap.Screen
	contentW := g.contentWidth()
	contentH := g.contentHeight()
	panelW := 860
	if panelW > contentW-48 {
		panelW = contentW - 48
	}
	if panelW < 280 {
		panelW = contentW - 24
	}
	rowH := 44
	headerH := 56
	footerH := 56
	rows := snap.Settings.Rows
	panelH := headerH + len(rows)*rowH + footerH
	maxH := contentH - 24
	if maxH < 120 {
		maxH = contentH
	}
	if panelH > maxH {
		panelH = maxH
	}
	x := g.contentLeft() + (contentW-panelW)/2
	y := g.headerY() + g.HeaderHeight + 12
	if y+panelH > g.footerY()-8 {
		y = g.contentTop() + (contentH-panelH)/2
	}
	visible := (panelH - headerH - footerH) / rowH
	if visible < 1 {
		visible = 1
	}
	if visible > len(rows) {
		visible = len(rows)
	}
	start := snap.Settings.Index - visible/2
	if start < 0 {
		start = 0
	}
	if start+visible > len(rows) {
		start = len(rows) - visible
	}
	if start < 0 {
		start = 0
	}
	return listPanel{
		X: x, Y: y, W: panelW, H: panelH,
		HeaderH: headerH, FooterH: footerH, RowH: rowH,
		Start: start, Visible: visible,
	}, true
}

type oskGeom struct {
	X, Y, W, H int
	HeaderH    int
	FooterH    int
	KeyH, Gap  int
}

func (g oskGeom) contains(x, y int) bool {
	return rectI{g.X, g.Y, g.W, g.H}.contains(x, y)
}

type oskKeyRect struct {
	Row, Col   int
	ID         string
	Label      string
	Focus      bool
	X, Y, W, H int
}

func oskLayout(snap Snapshot) (oskGeom, []oskKeyRect, bool) {
	if !snap.OSK.Open || len(snap.OSK.Rows) == 0 {
		return oskGeom{}, nil, false
	}
	g := snap.Screen
	contentW := g.contentWidth()
	contentH := g.contentHeight()
	panelW := contentW - 48
	if panelW < 280 {
		panelW = contentW - 24
	}
	if panelW < 1 {
		panelW = contentW
	}
	headerH := 48
	footerH := 28
	gap := 6
	rows := snap.OSK.Rows
	maxH := contentH - 24
	if maxH < 120 {
		maxH = contentH
	}
	keyH := 40
	panelH := headerH + len(rows)*keyH + (len(rows)-1)*gap + footerH + 16
	if panelH > maxH {
		remain := maxH - headerH - footerH - 16 - (len(rows)-1)*gap
		if remain < len(rows)*24 {
			remain = len(rows) * 24
		}
		keyH = remain / len(rows)
		if keyH < 22 {
			keyH = 22
		}
		panelH = headerH + len(rows)*keyH + (len(rows)-1)*gap + footerH + 16
		if panelH > maxH {
			panelH = maxH
		}
	}
	x := g.contentLeft() + (contentW-panelW)/2
	y := g.headerY() + g.HeaderHeight + 12
	if y+panelH > g.footerY()-8 {
		y = g.contentTop() + (contentH-panelH)/2
	}
	if y < g.contentTop()+8 {
		y = g.contentTop() + 8
	}
	geom := oskGeom{X: x, Y: y, W: panelW, H: panelH, HeaderH: headerH, FooterH: footerH, KeyH: keyH, Gap: gap}
	innerX := x + 12
	innerW := panelW - 24
	if innerW < 1 {
		innerW = 1
	}
	refCols := 10
	unitW := (innerW - (refCols-1)*gap) / refCols
	if unitW < 8 {
		unitW = 8
	}
	keys := make([]oskKeyRect, 0, 48)
	rowY := y + headerH
	for r, row := range rows {
		colX := innerX
		for c, key := range row {
			span := key.Span
			if span < 1 {
				span = 1
			}
			kw := span*unitW + (span-1)*gap
			if r < 3 {
				kw = unitW
			}
			keys = append(keys, oskKeyRect{
				Row: r, Col: c, ID: key.ID, Label: key.Label, Focus: key.Focus,
				X: colX, Y: rowY, W: kw, H: keyH,
			})
			colX += kw + gap
		}
		rowY += keyH + gap
	}
	return geom, keys, true
}

// retroListGeometry sizes a retro list window for its scaled type: the
// header strip and an optional line under it, rows tall enough for a line
// of the body face (at least minRow), and a footer for statusLines lines
// of status over the button hint.
func retroListGeometry(snap Snapshot, subLine bool, statusLines, minRow int) (headerH, footerH, rowH int) {
	l := retroLookFor(snap)
	s, step := l.s, l.step(firmwareCardText, l.pal.bodyFace)
	headerH = 2*s + firmwareCardHeaderH*s + 4*s
	if subLine {
		headerH += step + 6*s
	}
	footerH = 4*s + statusLines*step + step + 4*s
	rowH = max(minRow, step+8*s)
	return headerH, footerH, rowH
}
