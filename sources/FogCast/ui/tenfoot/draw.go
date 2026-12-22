package tenfoot

import (
	"fmt"
	"image"
	"os"
	"strings"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/shared"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// gpuTexture is a Device-backed bitmap plus the CPU source used to decide
// when to upload again. Keys "preview" and "attract" are park/teardown exceptions.
type gpuTexture struct {
	tex          gfx.Texture
	w            int
	h            int
	src          *image.RGBA
	seq          int
	labelSource  string
	labelDisplay string
	// A text entry in labels has no texture. w×h is its layout box, and
	// drawMask draws mask's maskSrc part at maskAt from the box's top-left.
	mask    *gfx.Mask
	maskSrc image.Rectangle
	maskAt  image.Point
}

func presentFrame(dev gfx.Device, snap Snapshot, textures, labels map[string]gpuTexture, parked bool) bool {
	if snap.Attract.Active {
		for id, item := range textures {
			if id == "attract" {
				continue
			}
			dev.Destroy(item.tex)
			delete(textures, id)
		}
		drawAttract(dev, snap, textures, labels)
		return parked
	}
	if item, ok := textures["attract"]; ok {
		dev.Destroy(item.tex)
		delete(textures, "attract")
	}
	if !snap.GPUParked {
		if item, ok := textures["preview"]; ok {
			dev.Destroy(item.tex)
			delete(textures, "preview")
		}
	}
	return applyGPUPark(dev, snap, textures, labels, parked)
}

func applyGPUPark(dev gfx.Device, snap Snapshot, textures, labels map[string]gpuTexture, parked bool) bool {
	if snap.GPUParked {
		for id, item := range textures {
			if id == "preview" {
				continue
			}
			dev.Destroy(item.tex)
			delete(textures, id)
		}
		if !parked {
			clear(labels)
		}
		if snap.Surround.Active {
			drawSurround(dev, snap, labels)
		} else {
			drawNowPlaying(dev, snap, textures, labels)
		}
		return true
	}
	syncTextures(dev, snap, textures)
	syncRoomTextures(dev, snap, textures)
	syncDesktopTextures(dev, snap, textures)
	drawFrame(dev, snap, textures, labels)
	return false
}

const desktopTexturePrefix = "wb-img:"

func syncDesktopTextures(dev gfx.Device, snap Snapshot, textures map[string]gpuTexture) {
	needed := map[string]struct{}{}
	if snap.Console.Open && snap.Console.Desktop.Active {
		for _, ws := range snap.Console.Desktop.Windows {
			if ws.Kind != winImage || ws.Image == nil {
				continue
			}
			key := fmt.Sprintf("%s%d", desktopTexturePrefix, ws.ID)
			needed[key] = struct{}{}
			if existing, ok := textures[key]; ok && existing.src == ws.Image {
				continue
			}
			if existing, ok := textures[key]; ok {
				dev.Destroy(existing.tex)
				delete(textures, key)
			}
			tex, err := uploadTexture(dev, ws.Image)
			if err != nil {
				fmt.Fprintf(os.Stderr, "tenfoot: desktop image texture %s: %v\n", ws.FilePath, err)
				continue
			}
			tex.src = ws.Image
			textures[key] = tex
		}
	}
	for id, item := range textures {
		if !strings.HasPrefix(id, desktopTexturePrefix) {
			continue
		}
		if _, ok := needed[id]; ok {
			continue
		}
		dev.Destroy(item.tex)
		delete(textures, id)
	}
}

func syncTextures(dev gfx.Device, snap Snapshot, textures map[string]gpuTexture) {
	start, end := snap.Grid.PrefetchRange(prefetchRows)
	needed := map[string]struct{}{}
	for i := start; i < end && i < len(snap.Games); i++ {
		id := snap.Games[i].ID
		img := snap.Covers[id]
		if img == nil {
			continue
		}
		needed[id] = struct{}{}
		if existing, ok := textures[id]; ok && existing.src == img {
			continue
		}
		if existing, ok := textures[id]; ok {
			dev.Destroy(existing.tex)
			delete(textures, id)
		}
		tex, err := uploadTexture(dev, img)
		if err != nil {
			fmt.Fprintf(os.Stderr, "tenfoot: cover texture %s: %v\n", id, err)
			continue
		}
		tex.src = img
		textures[id] = tex
	}
	for handle, img := range snap.Screenshots {
		if img == nil {
			continue
		}
		id := screenshotWorkKey(handle)
		needed[id] = struct{}{}
		if existing, ok := textures[id]; ok && existing.src == img {
			continue
		}
		if existing, ok := textures[id]; ok {
			dev.Destroy(existing.tex)
			delete(textures, id)
		}
		tex, err := uploadTexture(dev, img)
		if err != nil {
			fmt.Fprintf(os.Stderr, "tenfoot: screenshot texture %s: %v\n", handle, err)
			continue
		}
		tex.src = img
		textures[id] = tex
	}
	for id, item := range textures {
		if id == "attract" || id == "preview" || strings.HasPrefix(id, roomTexturePrefix) || strings.HasPrefix(id, desktopTexturePrefix) {
			continue
		}
		if _, ok := needed[id]; ok {
			continue
		}
		dev.Destroy(item.tex)
		delete(textures, id)
	}
}

func uploadTexture(dev gfx.Device, img *image.RGBA) (gpuTexture, error) {
	tex, err := dev.CreateRGBA(img)
	if err != nil {
		return gpuTexture{}, err
	}
	return gpuTexture{tex: tex, w: tex.Width(), h: tex.Height()}, nil
}

func drawGPU(dev gfx.Device, tex gpuTexture, x, y, w, h float32) {
	dev.Draw(tex.tex, nil, gfx.Rect{X: x, Y: y, W: w, H: h})
}

// drawMask draws a text entry with its box's top-left at x, y in c.
func drawMask(dev gfx.Device, text gpuTexture, x, y int, c gfx.Color) {
	if text.mask != nil {
		dev.DrawMask(text.mask, text.maskSrc, x+text.maskAt.X, y+text.maskAt.Y, c)
	}
}

// dropUnusedLabels forgets the text entries this frame did not draw.
func dropUnusedLabels(labels map[string]gpuTexture, used map[string]struct{}) {
	for key := range labels {
		if _, ok := used[key]; !ok {
			delete(labels, key)
		}
	}
}

func drawTheme(snap Snapshot) theme.Theme {
	return snap.Theme.Complete()
}

func drawFrame(dev gfx.Device, snap Snapshot, textures, labels map[string]gpuTexture) {
	dev.BeginFrame()
	used := map[string]struct{}{}
	if snap.Session.MediaSelector && snap.Session.ControlsOpen {
		dev.Clear(gfx.Color{})
		if !snap.TapePicker.Open {
			drawLabel(dev, labels, used, "media-return", 48, 48, snap.Grid.Width-96, 20, snap.Status)
		}
	} else if snap.Room.Open {
		drawRoom(dev, snap, textures, labels, used)
		if snap.Detail.Open {
			drawDetail(dev, snap, labels, used, textures)
		}
		drawRoomChoice(dev, snap, labels, used)
		drawLaunchOverlay(dev, snap, labels, used)
	} else {
		background := loungeBackground
		if th := drawTheme(snap); th.Name != theme.NameDefault && th.Name != theme.NameNight {
			background = th.SofaBackground
		}
		dev.Clear(background)
		drawHeader(dev, snap, labels, used)
		if snap.Grid.Mode == LayoutList {
			drawListRows(dev, snap, textures, labels, used)
		} else {
			drawCoverCells(dev, snap, textures, labels, used)
		}
		drawDetail(dev, snap, labels, used, textures)
		drawViewPicker(dev, snap, labels, used)
		drawCollectionMenu(dev, snap, labels, used)
	}
	drawFirmwarePicker(dev, snap, labels, used)
	drawTapePicker(dev, snap, labels, used)
	drawSettings(dev, snap, labels, used)
	drawControllers(dev, snap, labels, used)
	// Settings › Firmware opens a family's card over Settings.
	drawFirmwareCard(dev, snap, labels, used)
	if snap.CoreLibrary.Open {
		overlay := snap
		overlay.FirmwarePicker = snap.CoreLibrary
		drawFilePicker(dev, overlay, labels, used, func(row FirmwarePickerRow) string {
			if row.Kind == firmwarePickerKindFile {
				return row.Name + " · " + formatByteSize(row.Size)
			}
			return row.Name
		})
	}
	if snap.Storage.Open {
		overlay := snap
		overlay.FirmwarePicker = snap.Storage
		drawFilePicker(dev, overlay, labels, used, func(row FirmwarePickerRow) string { return row.Name })
	}
	drawFilters(dev, snap, labels, used)
	drawOSK(dev, snap, labels, used)
	drawConsole(dev, snap, textures, labels, used)
	drawDebugHUD(dev, snap)
	dropUnusedLabels(labels, used)
	dev.Present()
}

func drawCoverCells(dev gfx.Device, snap Snapshot, textures, labels map[string]gpuTexture, used map[string]struct{}) {
	start, end := snap.Grid.VisibleRange()
	for i := start; i < end && i < len(snap.Games); i++ {
		x, y, ok := snap.Grid.CellOrigin(i)
		if !ok {
			continue
		}
		game := snap.Games[i]
		focused := i == snap.Grid.Focus && !snap.BrowseActions.Focused
		if focused {
			dev.FillRect(gfx.Rect{X: float32(x - 4), Y: float32(y - 4), W: float32(snap.Grid.CellW + 8), H: float32(snap.Grid.CellH + 8)}, loungeAccent)
		}
		dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(snap.Grid.CellW), H: float32(snap.Grid.CellH)}, loungeSurface)
		if tex, ok := textures[game.ID]; ok {
			dx, dy, dw, dh := shared.CoverDestRect(x, y, snap.Grid.CellW, snap.Grid.CellH-40, tex.w, tex.h)
			drawGPU(dev, tex, dx, dy, dw, dh)
		} else {
			r, g, b := placeholderColor(game.Title)
			fillRect(dev, float32(x+8), float32(y+8), float32(snap.Grid.CellW-16), float32(snap.Grid.CellH-52), r, g, b, 255)
			// Keep missing-art identity on paper rather than variable colour.
			dev.FillRect(gfx.Rect{X: float32(x + 12), Y: float32(y + 16), W: float32(snap.Grid.CellW - 24), H: 30}, loungeSurface)
			// Missing art names the platform, not an acronym; the full
			// title is the label under the art.
			drawFESLabel(dev, labels, used, "i:"+game.ID, x+16, y+20, snap.Grid.CellW-32, 18, placeholderSystem(snap, game))
		}
		drawCellBlockTag(dev, labels, used, x+8, y+snap.Grid.CellH-44, snap.Grid.CellW-16, game, snap.KitPlay)
		loungeLine(dev, labels, used, x+6, y+snap.Grid.CellH-31, snap.Grid.CellW-12, 20, i == snap.Grid.Focus, loungeText, game.Title)
	}
}

func drawListRows(dev gfx.Device, snap Snapshot, textures, labels map[string]gpuTexture, used map[string]struct{}) {
	start, end := snap.Grid.VisibleRange()
	for i := start; i < end && i < len(snap.Games); i++ {
		x, y, ok := snap.Grid.CellOrigin(i)
		if !ok {
			continue
		}
		game := snap.Games[i]
		focused := i == snap.Grid.Focus && !snap.BrowseActions.Focused
		if focused {
			dev.FillRect(gfx.Rect{X: float32(x - 4), Y: float32(y - 2), W: float32(snap.Grid.CellW + 8), H: float32(snap.Grid.CellH + 4)}, loungeAccent)
		}
		dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(snap.Grid.CellW), H: float32(snap.Grid.CellH)}, loungeSurface)
		tx, ty, tw, th := snap.Grid.listThumbRect(x, y)
		dev.FillRect(gfx.Rect{X: float32(tx), Y: float32(ty), W: float32(tw), H: float32(th)}, loungeSurface)
		if tex, ok := textures[game.ID]; ok {
			dx, dy, dw, dh := shared.CoverDestRect(tx, ty, tw, th, tex.w, tex.h)
			drawGPU(dev, tex, dx, dy, dw, dh)
		} else {
			r, g, b := placeholderColor(game.Title)
			fillRect(dev, float32(tx+2), float32(ty+2), float32(tw-4), float32(th-4), r, g, b, 255)
		}
		textX := tx + tw + 16
		textW := x + snap.Grid.CellW - textX - 12
		if textW < 1 {
			textW = 1
		}
		title := game.Title
		if game.Favorite {
			title = "* " + title
		}
		loungeLine(dev, labels, used, textX, y+12, textW, 22, i == snap.Grid.Focus, loungeText, title)
		meta := strings.TrimSpace(game.System)
		if year := strings.TrimSpace(game.Year); year != "" {
			if meta != "" {
				meta += "  ·  " + year
			} else {
				meta = year
			}
		}
		if play := classifyLibraryGame(game, snap.KitPlay).Availability.Label(); play != "" {
			if meta != "" {
				meta += "  ·  " + play
			} else {
				meta = play
			}
		}
		drawFESLabel(dev, labels, used, "lm:"+game.ID, textX, y+40, textW, 16, meta)
	}
}

func drawLabel(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, key string, x, y, maxW, sizePx int, text string) {
	drawTintedLabel(dev, labels, used, key, x, y, maxW, sizePx, labelColor, text)
}

// Native Library and shared dialogs use the same paper and ink as Home.
// Keep the dark playback labels independent of this presentation.
func drawFESLabel(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, key string, x, y, maxW, sizePx int, text string) {
	drawTintedLabel(dev, labels, used, key, x, y, maxW, sizePx, loungeText, text)
}

func drawTintedLabel(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, key string, x, y, maxW, sizePx int, color gfx.Color, text string) {
	text = strings.TrimSpace(text)
	if text == "" || maxW < 1 {
		return
	}
	// Hidden suffix changes must not upload or invalidate identical glyphs.
	key = labelCacheKey(key, "", maxW, sizePx)
	used[key] = struct{}{}
	tex, ok := labels[key]
	if !ok || tex.labelSource != text {
		labelMu.Lock()
		face := labelFace(sizePx)
		display := ""
		if face != nil {
			display = fitLabel(face, text, maxW)
		}
		if ok && tex.labelDisplay == display {
			labelMu.Unlock()
			tex.labelSource = text
			labels[key] = tex
			drawMask(dev, tex, x, y, color)
			return
		}
		laid, laidOK := layoutLabel(face, display, maxW, sizePx)
		labelMu.Unlock()
		if !laidOK {
			delete(used, key)
			return
		}
		tex = laid
		tex.labelSource, tex.labelDisplay = text, display
		labels[key] = tex
	}
	drawMask(dev, tex, x, y, color)
}

func drawHeader(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	x, y, w := snap.Grid.contentLeft(), snap.Grid.headerY(), snap.Grid.contentWidth()
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(w), H: float32(snap.Grid.HeaderHeight)}, loungeBackground)
	title := "FES  |  Library"
	if snap.GPUParked || snap.Session.State == "active" {
		title = "FES  |  Now playing"
	}
	loungeLine(dev, labels, used, x+24, y+6, w-150, 28, true, loungeText, title)
	loungeLine(dev, labels, used, x+w-128, y+14, 104, 16, false, loungeSecondary, snap.AffinityBadge())
	drawFESLabel(dev, labels, used, "chrome", x+24, y+43, w-48, 18, snap.chromeBody())
	for i, line := range gfx.WrapText(snap.HeaderHint(), 18, w-48, 2) {
		loungeLine(dev, labels, used, x+24, y+68+i*22, w-48, 18, false, loungeSecondary, line)
	}
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y + snap.Grid.HeaderHeight - 2), W: float32(w), H: 2}, loungeDivider)
}

func fillRect(dev gfx.Device, x, y, w, h float32, r, g, b, a uint8) {
	dev.FillRect(gfx.Rect{X: x, Y: y, W: w, H: h}, gfx.RGBA(r, g, b, a))
}

func drawDebugHUD(dev gfx.Device, snap Snapshot) {
	if !snap.DebugHUD.Enabled || len(snap.DebugHUD.Lines) == 0 {
		return
	}
	th := drawTheme(snap)
	size := th.CaptionPx()
	if size < 10 {
		size = 10
	}
	x := snap.Grid.contentLeft() + 8
	y := snap.Grid.footerY() - (size+2)*len(snap.DebugHUD.Lines) - 4
	if y < snap.Grid.contentTop()+snap.Grid.HeaderHeight {
		y = snap.Grid.contentTop() + 8
	}
	for _, line := range snap.DebugHUD.Lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		dev.DrawText(x, y, line, size, th.Status)
		y += size + 2
	}
}

func placeholderColor(title string) (uint8, uint8, uint8) {
	var h uint32
	for i := 0; i < len(title); i++ {
		h = h*33 + uint32(title[i])
	}
	return uint8(40 + h%80), uint8(50 + (h>>8)%90), uint8(70 + (h>>16)%100)
}

func destroyTextures(dev gfx.Device, textures map[string]gpuTexture) {
	for id, item := range textures {
		dev.Destroy(item.tex)
		delete(textures, id)
	}
}
