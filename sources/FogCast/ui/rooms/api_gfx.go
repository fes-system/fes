package rooms

import (
	"strings"

	lua "github.com/yuin/gopher-lua"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

func (r *Instance) installGfx() *lua.LTable {
	L := r.L
	t := L.NewTable()
	L.SetFuncs(t, map[string]lua.LGFunction{
		"clear":   r.gfxClear,
		"rect":    r.gfxRect,
		"rects":   r.gfxRects,
		"bevel":   r.gfxBevel,
		"image":   r.gfxImage,
		"text":    r.gfxText,
		"measure": r.gfxMeasure,
		"clip":    r.gfxClip,
		"unclip":  r.gfxUnclip,
		"hit":     r.gfxHit,
		"blend":   r.gfxBlend,
		"paint":   r.gfxPaint,
		"extend":  r.gfxExtend,
		"reuse":   r.gfxReuse,
		"segment": r.gfxSegment,
	})
	return t
}

func (r *Instance) drawing(L *lua.LState, fn string) *Frame {
	if !r.inDraw || r.building == nil {
		L.RaiseError("gfx.%s may only be called inside draw()", fn)
	}
	if len(r.building.Ops) >= r.budget.MaxOps {
		L.RaiseError("gfx.%s: frame exceeds %d draw ops", fn, r.budget.MaxOps)
	}
	return r.building
}

func num(L *lua.LState, idx int) float32 { return float32(L.CheckNumber(idx)) }

func (r *Instance) gfxClear(L *lua.LState) int {
	f := r.drawing(L, "clear")
	r.outsideSegment(L, "clear")
	f.Clear = checkColor(L, 1)
	f.HasClear = true
	return 0
}

func (r *Instance) gfxRect(L *lua.LState) int {
	f := r.drawing(L, "rect")
	f.Ops = append(f.Ops, Op{
		Kind: OpRect, X: num(L, 1), Y: num(L, 2), W: num(L, 3), H: num(L, 4),
		Color: checkColor(L, 5),
	})
	return 0
}

// gfx.rects(list, color) records one rectangle in color for each x, y, w, h
// in the flat list {x1, y1, w1, h1, x2, ...}: the same ops as a gfx.rect call
// for each, in one call.
func (r *Instance) gfxRects(L *lua.LState) int {
	f := r.drawing(L, "rects")
	list := L.CheckTable(1)
	color := checkColor(L, 2)
	n := list.Len()
	if n%4 != 0 {
		L.ArgError(1, "rects needs x, y, w and h for each rectangle")
	}
	if len(f.Ops)+n/4 > r.budget.MaxOps {
		L.RaiseError("gfx.rects: frame exceeds %d draw ops", r.budget.MaxOps)
	}
	for i := 1; i <= n; i += 4 {
		x, okX := list.RawGetInt(i).(lua.LNumber)
		y, okY := list.RawGetInt(i + 1).(lua.LNumber)
		w, okW := list.RawGetInt(i + 2).(lua.LNumber)
		h, okH := list.RawGetInt(i + 3).(lua.LNumber)
		if !okX || !okY || !okW || !okH {
			L.ArgError(1, "rects coordinates must be numbers")
		}
		f.Ops = append(f.Ops, Op{Kind: OpRect, X: float32(x), Y: float32(y), W: float32(w), H: float32(h), Color: color})
	}
	return 0
}

// gfx.bevel(x, y, w, h, fill, light, dark [, edge]) records a raised panel:
// fill inside, edge-wide light lines along the top and left and dark lines
// along the bottom and right (edge defaults to 1). Swap light and dark for a
// sunken panel. It is five gfx.rect ops.
func (r *Instance) gfxBevel(L *lua.LState) int {
	f := r.drawing(L, "bevel")
	x, y, w, h := num(L, 1), num(L, 2), num(L, 3), num(L, 4)
	fill, light, dark := checkColor(L, 5), checkColor(L, 6), checkColor(L, 7)
	edge := float32(L.OptNumber(8, 1))
	if edge <= 0 {
		L.ArgError(8, "edge must be positive")
	}
	if len(f.Ops)+5 > r.budget.MaxOps {
		L.RaiseError("gfx.bevel: frame exceeds %d draw ops", r.budget.MaxOps)
	}
	edge = min(edge, w/2, h/2)
	f.Ops = append(f.Ops,
		Op{Kind: OpRect, X: x + edge, Y: y + edge, W: w - 2*edge, H: h - 2*edge, Color: fill},
		Op{Kind: OpRect, X: x, Y: y, W: w, H: edge, Color: light},
		Op{Kind: OpRect, X: x, Y: y + edge, W: edge, H: h - edge, Color: light},
		Op{Kind: OpRect, X: x + edge, Y: y + h - edge, W: w - edge, H: edge, Color: dark},
		Op{Kind: OpRect, X: x + w - edge, Y: y + edge, W: edge, H: h - 2*edge, Color: dark},
	)
	return 0
}

// gfx.image(img, x, y [, w, h [, sx, sy, sw, sh]])
func (r *Instance) gfxImage(L *lua.LState) int {
	f := r.drawing(L, "image")
	img := r.checkImage(L, 1)
	op := Op{Kind: OpImage, Image: img.Key, X: num(L, 2), Y: num(L, 3)}
	if L.GetTop() >= 5 {
		op.W, op.H = num(L, 4), num(L, 5)
	} else {
		op.W, op.H = float32(img.W), float32(img.H)
	}
	if L.GetTop() >= 9 {
		op.Src = &gfx.Rect{X: num(L, 6), Y: num(L, 7), W: num(L, 8), H: num(L, 9)}
	}
	if !img.Ready || img.Err != "" {
		if img.Err == "" {
			r.seg.uncacheable = true
		}
		return 0
	}
	f.Ops = append(f.Ops, op)
	return 0
}

// gfx.text(str, x, y [, opts{size, bold|weight|face, color, max_w, align}])
// face is regular, bold, pixel or terminal; bold = true is face = "bold".
func (r *Instance) gfxText(L *lua.LState) int {
	f := r.drawing(L, "text")
	text := L.CheckString(1)
	op := Op{Kind: OpText, Text: text, X: num(L, 2), Y: num(L, 3), Size: 18, Color: r.opts.Theme.Label, Align: "left"}
	if opts := L.OptTable(4, nil); opts != nil {
		if v, ok := opts.RawGetString("size").(lua.LNumber); ok && v > 0 {
			op.Size = int(v)
		}
		if v, ok := opts.RawGetString("bold").(lua.LBool); ok && bool(v) {
			op.Face = gfx.WeightBold
		}
		if v, ok := opts.RawGetString("weight").(lua.LString); ok && strings.EqualFold(string(v), "bold") {
			op.Face = gfx.WeightBold
		}
		if v := opts.RawGetString("face"); v != lua.LNil {
			op.Face = checkFace(L, 4, v)
		}
		if c := opts.RawGetString("color"); c != lua.LNil {
			L.Push(c)
			op.Color = checkColor(L, L.GetTop())
			L.Pop(1)
		}
		if v, ok := opts.RawGetString("max_w").(lua.LNumber); ok && v > 0 {
			op.MaxW = int(v)
		}
		if v, ok := opts.RawGetString("align").(lua.LString); ok {
			switch strings.ToLower(string(v)) {
			case "center", "right", "left":
				op.Align = strings.ToLower(string(v))
			default:
				L.ArgError(4, "align must be left, center or right")
			}
		}
	}
	if op.Size > 256 {
		op.Size = 256
	}
	if strings.TrimSpace(text) == "" {
		return 0
	}
	f.Ops = append(f.Ops, op)
	return 0
}

// gfx.measure(str, size [, bold|face]) -> width, height
func (r *Instance) gfxMeasure(L *lua.LState) int {
	r.measures++
	text := L.CheckString(1)
	size := int(L.OptNumber(2, 18))
	if size <= 0 {
		size = 18
	}
	if size > 256 {
		size = 256
	}
	w := gfx.WeightRegular
	switch v := L.Get(3).(type) {
	case lua.LBool:
		if v {
			w = gfx.WeightBold
		}
	case *lua.LNilType:
	default:
		w = checkFace(L, 3, v)
	}
	L.Push(lua.LNumber(gfx.MeasureTextWeight(text, size, w)))
	L.Push(lua.LNumber(gfx.TextHeightWeight(size, w)))
	return 2
}

func (r *Instance) gfxClip(L *lua.LState) int {
	f := r.drawing(L, "clip")
	f.Ops = append(f.Ops, Op{Kind: OpClipPush, X: num(L, 1), Y: num(L, 2), W: num(L, 3), H: num(L, 4)})
	return 0
}

func (r *Instance) gfxUnclip(L *lua.LState) int {
	f := r.drawing(L, "unclip")
	f.Ops = append(f.Ops, Op{Kind: OpClipPop})
	return 0
}

func (r *Instance) gfxHit(L *lua.LState) int {
	f := r.drawing(L, "hit")
	id := L.CheckString(1)
	if len(f.Hits) >= r.budget.MaxOps {
		L.RaiseError("gfx.hit: frame exceeds %d hit regions", r.budget.MaxOps)
	}
	f.Hits = append(f.Hits, Hit{ID: id, X: num(L, 2), Y: num(L, 3), W: num(L, 4), H: num(L, 5)})
	return 0
}

func (r *Instance) gfxBlend(L *lua.LState) int {
	f := r.drawing(L, "blend")
	mode := gfx.BlendAlpha
	switch strings.ToLower(L.CheckString(1)) {
	case "alpha":
	case "none":
		mode = gfx.BlendNone
	default:
		L.ArgError(1, "blend must be alpha or none")
	}
	f.Ops = append(f.Ops, Op{Kind: OpBlend, Blend: mode})
	return 0
}

// gfx.reuse() keeps the frame already presented and ignores anything else
// this draw records. It returns false until a frame has been presented.
func (r *Instance) gfxReuse(L *lua.LState) int {
	if !r.inDraw {
		L.RaiseError("gfx.reuse may only be called inside draw()")
	}
	r.outsideSegment(L, "reuse")
	if !r.frameReady {
		L.Push(lua.LFalse)
		return 1
	}
	r.reuseFrame = true
	L.Push(lua.LTrue)
	return 1
}

// gfx.paint(commands) records a whole frame in one call. Each command is a
// table: {"c", color}, {"r", x, y, w, h, color}, {"t", text, x, y, size,
// color, max_w, bold|face, align}, {"i", image, x, y, w, h} or {"h", id, x, y, w, h}.
// A finished paint is still presented when the draw misses the soft budget.
func (r *Instance) gfxPaint(L *lua.LState) int {
	f := r.drawing(L, "paint")
	r.outsideSegment(L, "paint")
	r.keepSlowFrame = true
	r.applyPaint(L, f, L.CheckTable(1))
	return 0
}

// gfx.extend(commands) appends commands to the frame already presented.
// Ops and hits already recorded in this draw stay after the copied frame,
// in the order they were recorded. A clear recorded before this call
// replaces the presented clear, and a clear in commands replaces that.
// Another extend in the same draw appends again and does not copy the
// presented frame a second time. The script pays for the new commands;
// the copy is the previous picture.
func (r *Instance) gfxExtend(L *lua.LState) int {
	f := r.drawing(L, "extend")
	r.outsideSegment(L, "extend")
	if !r.frameReady {
		L.ArgError(1, "gfx.extend needs a presented frame")
	}
	if !r.extendCopied {
		ops := make([]Op, len(r.frame.Ops)+len(f.Ops))
		copy(ops, r.frame.Ops)
		copy(ops[len(r.frame.Ops):], f.Ops)
		hits := make([]Hit, len(r.frame.Hits)+len(f.Hits))
		copy(hits, r.frame.Hits)
		copy(hits[len(r.frame.Hits):], f.Hits)
		if !f.HasClear {
			f.Clear = r.frame.Clear
			f.HasClear = r.frame.HasClear
		}
		f.Ops = ops
		f.Hits = hits
		r.extendCopied = true
		r.seg.copied += len(r.frame.Ops)
		r.seg.extended(L, f, len(r.frame.Ops), len(r.frame.Hits))
	}
	r.keepSlowFrame = true
	r.applyPaint(L, f, L.CheckTable(1))
	return 0
}

func (r *Instance) applyPaint(L *lua.LState, f *Frame, cmds *lua.LTable) {
	n := cmds.Len()
	for i := 1; i <= n; i++ {
		row, ok := cmds.RawGetInt(i).(*lua.LTable)
		if !ok {
			L.ArgError(1, "paint commands must be tables")
		}
		kind, ok := row.RawGetInt(1).(lua.LString)
		if !ok {
			L.ArgError(1, "paint command missing kind")
		}
		switch string(kind) {
		case "c":
			f.Clear = paintColor(L, row, 2)
			f.HasClear = true
		case "r":
			r.paintOp(L, f, Op{
				Kind: OpRect, X: paintNum(row, 2), Y: paintNum(row, 3), W: paintNum(row, 4), H: paintNum(row, 5),
				Color: paintColor(L, row, 6),
			})
		case "t":
			text, _ := row.RawGetInt(2).(lua.LString)
			if strings.TrimSpace(string(text)) == "" {
				continue
			}
			op := Op{
				Kind: OpText, Text: string(text), X: paintNum(row, 3), Y: paintNum(row, 4),
				Size: int(paintNum(row, 5)), Color: paintColor(L, row, 6), Align: "left",
			}
			if op.Size <= 0 {
				op.Size = 18
			}
			if op.Size > 256 {
				op.Size = 256
			}
			if w, ok := row.RawGetInt(7).(lua.LNumber); ok && w > 0 {
				op.MaxW = int(w)
			}
			switch v := row.RawGetInt(8).(type) {
			case lua.LBool:
				if v {
					op.Face = gfx.WeightBold
				}
			case *lua.LNilType:
			default:
				op.Face = checkFace(L, 1, v)
			}
			if a, ok := row.RawGetInt(9).(lua.LString); ok {
				switch strings.ToLower(string(a)) {
				case "center", "right", "left":
					op.Align = strings.ToLower(string(a))
				default:
					L.ArgError(1, "align must be left, center or right")
				}
			}
			r.paintOp(L, f, op)
		case "i":
			L.Push(row.RawGetInt(2))
			img := r.checkImage(L, L.GetTop())
			L.Pop(1)
			if !img.Ready || img.Err != "" {
				continue
			}
			w, h := paintNum(row, 5), paintNum(row, 6)
			if w == 0 && h == 0 {
				w, h = float32(img.W), float32(img.H)
			}
			r.paintOp(L, f, Op{Kind: OpImage, Image: img.Key, X: paintNum(row, 3), Y: paintNum(row, 4), W: w, H: h})
		case "h":
			id, _ := row.RawGetInt(2).(lua.LString)
			if id == "" {
				L.ArgError(1, "hit id required")
			}
			if len(f.Hits) >= r.budget.MaxOps {
				L.RaiseError("gfx.paint: frame exceeds %d hit regions", r.budget.MaxOps)
			}
			f.Hits = append(f.Hits, Hit{ID: string(id), X: paintNum(row, 3), Y: paintNum(row, 4), W: paintNum(row, 5), H: paintNum(row, 6)})
		default:
			L.ArgError(1, "unknown paint command")
		}
	}
}

func (r *Instance) paintOp(L *lua.LState, f *Frame, op Op) {
	if len(f.Ops) >= r.budget.MaxOps {
		L.RaiseError("gfx.paint: frame exceeds %d draw ops", r.budget.MaxOps)
	}
	f.Ops = append(f.Ops, op)
}

func paintNum(row *lua.LTable, idx int) float32 {
	n, ok := row.RawGetInt(idx).(lua.LNumber)
	if !ok {
		return 0
	}
	return float32(n)
}

func paintColor(L *lua.LState, row *lua.LTable, idx int) gfx.Color {
	L.Push(row.RawGetInt(idx))
	c := checkColor(L, L.GetTop())
	L.Pop(1)
	return c
}

// checkFace is the UI face a script names: regular, bold, pixel or terminal.
func checkFace(L *lua.LState, arg int, v lua.LValue) gfx.Weight {
	name, ok := v.(lua.LString)
	if !ok {
		L.ArgError(arg, "face must be regular, bold, pixel or terminal")
	}
	w, ok := gfx.ParseWeight(strings.ToLower(string(name)))
	if !ok {
		L.ArgError(arg, "face must be regular, bold, pixel or terminal")
	}
	return w
}
