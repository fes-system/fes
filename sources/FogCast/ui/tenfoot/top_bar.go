package tenfoot

import (
	"slices"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// The top bar holds the launcher's places: Home's GAMES and SYSTEMS, Get
// More and Settings. L1/R1 step through it from each of them. A page opened
// from one of them shows its own title instead, and its L1/R1 are its own.

var topBarLabels = map[string]string{
	rooms.PlaceGames:    "GAMES",
	rooms.PlaceSystems:  "SYSTEMS",
	rooms.PlaceCatalog:  "Get More",
	rooms.PlaceSettings: "Settings",
}

// topBarPlacesLocked lists the places in the order L1/R1 step through them.
func (a *App) topBarPlacesLocked() []string {
	places := []string{rooms.PlaceGames, rooms.PlaceSystems}
	if a.catalogSvc != nil {
		places = append(places, rooms.PlaceCatalog)
	}
	return append(places, rooms.PlaceSettings)
}

// stepTopBarLocked goes from Settings to the place delta along the bar.
func (a *App) stepTopBarLocked(delta int) {
	places := a.topBarPlacesLocked()
	at := slices.Index(places, rooms.PlaceSettings)
	a.goToPlaceLocked(places[(at+delta+len(places))%len(places)])
}

// goToPlaceLocked opens one of the launcher's places. Each stands on Home,
// so Back from Get More or Settings returns there. It does nothing while
// setup is unfinished or a game has the screen.
func (a *App) goToPlaceLocked(place string) {
	if a.setupPendingLocked() || a.roomDuringPlay || a.launch.Phase == "launching" || a.settingsBlockedLocked() {
		return
	}
	a.closeSettingsLocked()
	if place == rooms.PlaceCatalog && a.room != nil && a.room.ID() == catalogRoomID {
		return
	}
	if !a.openHomeRoomAsRootLocked() || a.room == nil {
		a.status = "Home could not open."
		return
	}
	switch place {
	case rooms.PlaceSettings:
		a.openSettingsLocked()
	case rooms.PlaceCatalog:
		a.openNestedRoomLocked(catalogRoomID, "")
	default:
		a.room.ShowPlace(place)
		a.applyRoomActionsLocked()
	}
}

// topBarItem is one place on the bar as Settings draws it.
type topBarItem struct {
	Place string
	Rect  rectI
}

// settingsTopBar lays out the bar in the Settings header as Home's room
// does (retro.top_bar), so nothing moves between them: GAMES and SYSTEMS from
// the left, the others from the right.
func settingsTopBar(places []string, header rectI, s int, pal settingsControlPalette) []topBarItem {
	titleSize, bodySize := settingsHeaderSizes(s, pal)
	h := max(8, header.H-6*s)
	items := make([]topBarItem, len(places))
	x := header.X + 52*s
	right := header.X + header.W - 8*s
	for i, place := range places {
		if place == rooms.PlaceGames || place == rooms.PlaceSystems {
			w := retroMeasure(topBarLabels[place], titleSize, pal.titleFace)
			items[i] = topBarItem{place, rectI{x - 6*s, header.Y + 3*s, w + 12*s, h}}
			x += w + 24*s
		}
	}
	for i := len(places) - 1; i >= 0; i-- {
		if place := places[i]; place != rooms.PlaceGames && place != rooms.PlaceSystems {
			w := retroMeasure(topBarLabels[place], bodySize, pal.bodyFace)
			items[i] = topBarItem{place, rectI{right - w - 4*s, header.Y + 3*s, w + 8*s, h}}
			right -= w + 16*s
		}
	}
	return items
}

func settingsHeaderSizes(s int, pal settingsControlPalette) (title, body int) {
	if !pal.isRetro {
		return 18, 16
	}
	return 8 * s, 8 * s
}

// headerInk is the colour of unlit words on the header and footer bars.
func (pal settingsControlPalette) headerInk() gfx.Color {
	if !pal.isRetro {
		return pal.textLight
	}
	return pal.bevelLight
}

// drawSettingsHeader draws the top bar on the Control Panel, and the page's
// own title on a section opened from it.
func drawSettingsHeader(dev gfx.Device, lay settingsControlLayout, pal settingsControlPalette, labels map[string]gpuTexture, used map[string]struct{}) {
	s := lay.Scale
	dev.FillRect(gfx.Rect{X: float32(lay.Header.X), Y: float32(lay.Header.Y), W: float32(lay.Header.W), H: float32(lay.Header.H)}, pal.barBG)
	dev.FillRect(gfx.Rect{X: float32(lay.Header.X), Y: float32(lay.Header.Y + lay.Header.H), W: float32(lay.Header.W), H: float32(s)}, pal.rule)
	titleSize, bodySize := settingsHeaderSizes(s, pal)
	hy := lay.Header.Y + (lay.Header.H-titleSize)/2
	hx := lay.Header.X + 8*s
	drawRetroLine(dev, labels, used, "", hx, hy, 80*s, titleSize, pal.titleFace, pal.hiTop, "FES")
	ink := pal.headerInk()
	if len(lay.TopBar) == 0 {
		hx += retroMeasure("FES", titleSize, pal.titleFace) + 12*s
		drawRetroLine(dev, labels, used, "", hx, hy, lay.Header.W/2, titleSize, pal.titleFace, pal.textCyan, "SETTINGS")
		return
	}
	for _, item := range lay.TopBar {
		r := item.Rect
		label := topBarLabels[item.Place]
		switch item.Place {
		case rooms.PlaceGames, rooms.PlaceSystems:
			drawRetroLine(dev, labels, used, "", r.X+6*s, hy, r.W, titleSize, pal.titleFace, ink, label)
		case rooms.PlaceSettings:
			drawRetroGradient(dev, r, pal.hiTop, pal.hiBot, 6)
			drawRetroLine(dev, labels, used, "", r.X+4*s, r.Y, r.W, bodySize, pal.bodyFace, pal.textDark, label)
		default:
			drawRetroLine(dev, labels, used, "", r.X+4*s, r.Y, r.W, bodySize, pal.bodyFace, ink, label)
		}
	}
}
