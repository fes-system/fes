package rooms

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"io/fs"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	lua "github.com/yuin/gopher-lua"
)

const (
	imageTypeName  = "rooms.image"
	coverPrefix    = "cover:"
	assetPrefix    = "asset:"
	stdlibPrefix   = "stdlib:"
	coreIconPrefix = "core-icon:"
)

// Image is a script-visible bitmap handle. Key is "asset:<path>" for pack
// files and "cover:<gameID>" for catalog artwork the launcher fetches.
type Image struct {
	Key   string
	Ready bool
	Err   string
	W, H  int
	Img   *image.RGBA

	requested bool
	// retryAt is when a failed core icon may be asked for again.
	retryAt time.Time
}

// IsCover reports whether the handle refers to catalog artwork.
func (im *Image) IsCover() bool { return strings.HasPrefix(im.Key, coverPrefix) }

// GameID is the catalog id behind a cover handle.
func (im *Image) GameID() string { return strings.TrimPrefix(im.Key, coverPrefix) }

func (r *Instance) installImage() *lua.LTable {
	r.stdlibImages = drawAssets()
	L := r.L
	mt := L.NewTypeMetatable(imageTypeName)
	L.SetField(mt, "__index", L.NewFunction(r.imageIndex))
	L.SetField(mt, "__tostring", L.NewFunction(func(L *lua.LState) int {
		im := r.checkImage(L, 1)
		L.Push(lua.LString(im.Key))
		return 1
	}))
	t := L.NewTable()
	L.SetFuncs(t, map[string]lua.LGFunction{
		"load":            r.imageLoad,
		"cover":           r.imageCover,
		"stdlib":          r.imageStdlib,
		"prefetch_stdlib": r.imagePrefetchStdlib,
		"core_icon":       r.imageCoreIcon,
		"gradient":        r.imageGradient,
	})
	return t
}

func (r *Instance) checkImage(L *lua.LState, idx int) *Image {
	ud := L.CheckUserData(idx)
	if im, ok := ud.Value.(*Image); ok {
		return im
	}
	L.ArgError(idx, "image expected")
	return nil
}

func (r *Instance) imageIndex(L *lua.LState) int {
	im := r.checkImage(L, 1)
	switch L.CheckString(2) {
	case "ready":
		L.Push(lua.LBool(im.Ready && im.Err == ""))
	case "w", "width":
		L.Push(lua.LNumber(im.W))
	case "h", "height":
		L.Push(lua.LNumber(im.H))
	case "err", "error":
		if im.Err == "" {
			L.Push(lua.LNil)
		} else {
			L.Push(lua.LString(im.Err))
		}
	case "key":
		L.Push(lua.LString(im.Key))
	default:
		L.Push(lua.LNil)
	}
	return 1
}

func (r *Instance) handle(L *lua.LState, key string) (*Image, *lua.LUserData) {
	im, ok := r.images[key]
	if !ok {
		im = &Image{Key: key}
		r.images[key] = im
	}
	ud := L.NewUserData()
	ud.Value = im
	L.SetMetatable(ud, L.GetTypeMetatable(imageTypeName))
	return im, ud
}

// image.load("assets/bg.png") decodes a pack file on an engine goroutine.
func (r *Instance) imageLoad(L *lua.LState) int {
	rel := L.CheckString(1)
	clean, err := cleanPackPath(rel)
	if err != nil {
		L.ArgError(1, err.Error())
	}
	im, ud := r.handle(L, assetPrefix+clean)
	if !im.requested {
		im.requested = true
		go r.decodeAsset(im.Key, clean)
	}
	L.Push(ud)
	return 1
}

// image.cover(game_id) asks the launcher for catalog artwork.
func (r *Instance) imageCover(L *lua.LState) int {
	id := strings.TrimSpace(L.CheckString(1))
	if id == "" {
		L.ArgError(1, "game id required")
	}
	_, ud := r.handle(L, coverPrefix+id)
	L.Push(ud)
	return 1
}

// image.core_icon(core_id, icon) decodes the icon an installed core's
// catalog entry names, as the kit stored it; icon is the row's icon value
// (the blob digest), so a changed catalog icon gets a fresh handle. A core
// whose icon is not stored yet gives a handle with err set, and the room
// draws its mark; asking again after coreIconRetry tries the store again, so
// an icon downloaded later appears.
func (r *Instance) imageCoreIcon(L *lua.LState) int {
	id := strings.TrimSpace(L.CheckString(1))
	if id == "" {
		L.ArgError(1, "core id required")
	}
	digest := strings.TrimSpace(L.OptString(2, ""))
	im, ud := r.handle(L, coreIconPrefix+id+"@"+digest)
	now := time.Now()
	if !im.requested || (im.Ready && im.Err != "" && now.After(im.retryAt)) {
		im.requested = true
		im.Ready, im.Err = false, ""
		im.retryAt = now.Add(coreIconRetry)
		go r.decodeCoreIcon(im.Key, id)
	}
	L.Push(ud)
	return 1
}

// coreIconRetry spaces retries of a core icon that was not stored yet.
const coreIconRetry = 5 * time.Second

func (r *Instance) decodeCoreIcon(key, coreID string) {
	var data []byte
	ok := false
	if r.opts.CoreIcon != nil {
		data, ok = r.opts.CoreIcon(coreID)
	}
	if !ok {
		r.deliver(asyncResult{imageKey: key, err: fmt.Errorf("no icon for %s", coreID)})
		return
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		r.deliver(asyncResult{imageKey: key, err: fmt.Errorf("decode icon for %s: %w", coreID, err)})
		return
	}
	r.deliver(asyncResult{imageKey: key, img: toRGBA(src)})
}

// PrepareDrawAssets prepares the shared font metrics and the directory of
// embedded icons. Menu startup can overlap this with display and input setup.
// New joins it before any script deadline, even for an installed room's trial.
func PrepareDrawAssets() {
	drawAssets()
}

// A prefetch starts at most one worker per embedded PNG across all VMs.
// The worker and synchronous callers join the same OnceValue.
type stdlibIcon struct {
	start  sync.Once
	decode func() Image
}

// No script path can grow this process-wide table. Handles stay local to a room.
var drawAssets = sync.OnceValue(func() map[string]*stdlibIcon {
	for _, face := range []gfx.Weight{gfx.WeightRegular, gfx.WeightBold, gfx.WeightPixel, gfx.WeightTerminal} {
		gfx.MeasureTextWeight("FES", 18, face)
		gfx.TextHeightWeight(18, face)
	}
	icons := make(map[string]*stdlibIcon)
	names, _ := fs.Glob(stdlibFS, "stdlib/icons/*.png")
	for _, name := range names {
		key := stdlibPrefix + strings.TrimPrefix(name, "stdlib/")
		decode := sync.OnceValue(func() Image {
			im := Image{Key: key, Ready: true, requested: true}
			rgba, err := decodeStdlibImage(name)
			if err != nil {
				im.Err = err.Error()
			} else {
				im.Img = rgba
				im.W, im.H = rgba.Bounds().Dx(), rgba.Bounds().Dy()
			}
			return im
		})
		icons[key] = &stdlibIcon{decode: decode}
	}
	return icons
})

// image.prefetch_stdlib(path) declares an icon during room load. Only
// embedded images can be requested. Start decoding alongside the remaining
// Lua setup. Load joins each requested decoder before the first frame.
func (r *Instance) imagePrefetchStdlib(L *lua.LState) int {
	clean, err := cleanPackPath(L.CheckString(1))
	if err != nil {
		L.ArgError(1, err.Error())
	}
	if !r.loaded {
		key := stdlibPrefix + clean
		if icon := r.stdlibImages[key]; icon != nil {
			icon.start.Do(func() { go icon.decode() })
			if r.prefetch == nil {
				r.prefetch = make(map[string]func() Image)
			}
			r.prefetch[key] = icon.decode
		}
	}
	return 0
}

// image.stdlib("icons/zx81.png") returns a ready handle on frame one.
func (r *Instance) imageStdlib(L *lua.LState) int {
	clean, err := cleanPackPath(L.CheckString(1))
	if err != nil {
		L.ArgError(1, err.Error())
	}
	im, ud := r.handle(L, stdlibPrefix+clean)
	if !im.requested {
		if icon := r.stdlibImages[im.Key]; icon != nil {
			*im = icon.decode()
		} else {
			im.requested, im.Ready = true, true
			im.Err = fmt.Sprintf("no embedded image %q", clean)
		}
	}
	L.Push(ud)
	return 1
}

func decodeStdlibImage(name string) (*image.RGBA, error) {
	data, err := readPackFile(stdlibFS, name, maxAssetBytes)
	if err != nil {
		return nil, err
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", name, err)
	}
	return toRGBA(src), nil
}

func (r *Instance) decodeAsset(key, clean string) {
	data, err := readPackFile(r.pack.FS, clean, maxAssetBytes)
	if err != nil {
		r.deliver(asyncResult{imageKey: key, err: err})
		return
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		r.deliver(asyncResult{imageKey: key, err: fmt.Errorf("decode %s: %w", clean, err)})
		return
	}
	r.deliver(asyncResult{imageKey: key, img: toRGBA(src)})
}

func toRGBA(src image.Image) *image.RGBA {
	if rgba, ok := src.(*image.RGBA); ok {
		return rgba
	}
	b := src.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), src, b.Min, draw.Src)
	return out
}

func (r *Instance) applyImage(res asyncResult) {
	im, ok := r.images[res.imageKey]
	if !ok {
		return
	}
	if res.err != nil {
		im.Ready = true
		im.Err = res.err.Error()
		return
	}
	if res.img == nil {
		im.Ready = true
		im.Err = "no image"
		return
	}
	im.Img = res.img
	im.W = res.img.Bounds().Dx()
	im.H = res.img.Bounds().Dy()
	im.Ready = true
}

// TakeCoverRequests returns game ids whose artwork the script wants and the
// launcher has not yet been asked for. The launcher answers with DeliverCover.
func (r *Instance) TakeCoverRequests() []string {
	var ids []string
	for key, im := range r.images {
		if im.requested || !strings.HasPrefix(key, coverPrefix) {
			continue
		}
		im.requested = true
		ids = append(ids, im.GameID())
	}
	return ids
}

// DeliverCover completes a cover request. Safe to call from any goroutine; a
// nil img with nil err marks the cover as missing.
func (r *Instance) DeliverCover(gameID string, img *image.RGBA, err error) {
	if err == nil && img == nil {
		err = fmt.Errorf("no artwork")
	}
	r.deliver(asyncResult{imageKey: coverPrefix + gameID, img: img, err: err})
}

// Images returns every decoded bitmap by handle key for texture upload.
func (r *Instance) Images() map[string]*image.RGBA {
	out := make(map[string]*image.RGBA, len(r.images))
	for key, im := range r.images {
		if im.Img != nil {
			out[key] = im.Img
		}
	}
	return out
}
