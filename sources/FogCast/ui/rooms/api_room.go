package rooms

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/fes-system/fes/sources/software/coreoptions"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/systems"
	"github.com/fes-system/fes/sources/software/ui/gfx"

	lua "github.com/yuin/gopher-lua"
)

func (r *Instance) installAPI() {
	L := r.L
	L.SetGlobal("gfx", r.installGfx())
	L.SetGlobal("image", r.installImage())
	L.SetGlobal("library", r.installLibrary())
	L.SetGlobal("hardware", r.installHardware())
	L.SetGlobal("rooms", r.installRooms())
	L.SetGlobal("session", r.installSession())
	L.SetGlobal("store", r.installStore())
	L.SetGlobal("destination", r.installDestination())
	L.SetGlobal("room", r.installRoom())
	L.SetGlobal("catalog", r.installCatalog())
	// kit exists only when a local-control client is injected. On the host
	// the global stays nil, so scripts can tell a kit screen from a host one.
	if r.opts.Local != nil {
		L.SetGlobal("kit", r.installKit())
	}
}

func (r *Instance) installRoom() *lua.LTable {
	L := r.L
	t := L.NewTable()
	t.RawSetString("id", lua.LString(r.pack.ID))
	t.RawSetString("title", lua.LString(r.pack.Title))
	t.RawSetString("width", lua.LNumber(r.opts.Width))
	t.RawSetString("height", lua.LNumber(r.opts.Height))
	t.RawSetString("time", lua.LNumber(0))
	t.RawSetString("reduced_motion", lua.LBool(r.opts.ReducedMotion))
	// room.kit_name() is the kit's name, empty off a kit's own display.
	t.RawSetString("kit_name", L.NewFunction(func(L *lua.LState) int {
		name := ""
		if r.opts.KitName != nil {
			name = r.opts.KitName()
		}
		L.Push(lua.LString(name))
		return 1
	}))
	// room.hint(text) draws a hint's button words as the glyphs of the pad
	// in use.
	t.RawSetString("hint", L.NewFunction(func(L *lua.LState) int {
		L.Push(lua.LString(gfx.PromptHint(L.CheckString(1), r.prompts)))
		return 1
	}))
	// room.dev_mode() is {hold, user} on a kit in developer mode, else nil.
	t.RawSetString("dev_mode", L.NewFunction(func(L *lua.LState) int {
		var dev DevMode
		if r.opts.DevMode != nil {
			dev = r.opts.DevMode()
		}
		if !dev.Enabled {
			L.Push(lua.LNil)
			return 1
		}
		row := L.NewTable()
		row.RawSetString("hold", lua.LBool(dev.Hold))
		row.RawSetString("user", lua.LString(dev.User))
		L.Push(row)
		return 1
	}))
	// room.modal(open) tells the launcher the room has a menu of its own
	// open: Back and Y then reach on_input as "back" and "details" until
	// the room calls room.modal(false).
	t.RawSetString("modal", L.NewFunction(func(L *lua.LState) int {
		r.modal = L.ToBool(1)
		return 0
	}))
	// room.text_input(on) asks the launcher for typed text: while on, a
	// physical keyboard's characters reach on_text(str) instead of acting
	// as shortcuts, and Backspace reaches on_input as "backspace". The
	// room draws its own field and on-screen keys.
	t.RawSetString("text_input", L.NewFunction(func(L *lua.LState) int {
		r.textInput = L.ToBool(1)
		return 0
	}))
	// room.core_shown(core_id) follows coreShown: release-only rooms hide
	// held-back cores except for the core this room was opened for.
	t.RawSetString("core_shown", L.NewFunction(func(L *lua.LState) int {
		L.Push(lua.LBool(r.coreShown(L.CheckString(1))))
		return 1
	}))
	// room.core_presentations() lists the installed cores whose catalog
	// entry carries machine copy, in catalog order: id, label, family_id,
	// family_label, mark, model, media, disk, cassette, hint, drive,
	// maker, year, system, systems (every system it plays, its own first),
	// origin, core_class, shelf, adf (its floppy drives take Amiga disks),
	// disc (its system's games are discs),
	// icon (the icon blob's digest when the entry names one; pass it to
	// image.core_icon), machine_models (a family core's models, each {value,
	// label}) and facts ({label, value} pairs). stdlib/systems.lua
	// builds its rows from it.
	t.RawSetString("core_presentations", L.NewFunction(r.luaCorePresentations))
	// room.core_presentations_version() changes whenever
	// room.core_presentations() would answer differently, so a room can skip
	// rebuilding its tables when nothing was installed or changed.
	t.RawSetString("core_presentations_version", L.NewFunction(func(L *lua.LState) int {
		L.Push(lua.LString(r.corePresentationsVersion()))
		return 1
	}))
	// room.core_name(core_id) names a core from its catalog entry, else its
	// core id.
	t.RawSetString("core_name", L.NewFunction(func(L *lua.LState) int {
		L.Push(lua.LString(r.coreName(L.CheckString(1), "")))
		return 1
	}))
	// room.pads() lists the kit's attached pads, players first, and a
	// number that changes whenever they or their held buttons do.
	t.RawSetString("pads", L.NewFunction(r.roomPads))
	// room.setup is the first-run setup state: step and steps for a setup
	// room, unfinished and skipped once setup was skipped.
	setup := L.NewTable()
	setup.RawSetString("step", lua.LNumber(r.opts.Setup.Step))
	setup.RawSetString("steps", lua.LNumber(r.opts.Setup.Steps))
	setup.RawSetString("id", lua.LString(r.opts.Setup.ID))
	setup.RawSetString("guided", lua.LBool(r.opts.Setup.Guided))
	setup.RawSetString("unfinished", lua.LBool(r.opts.Setup.Unfinished))
	skipped := L.NewTable()
	for _, id := range r.opts.Setup.Skipped {
		skipped.Append(lua.LString(id))
	}
	setup.RawSetString("skipped", skipped)
	t.RawSetString("setup", setup)
	// room.setup_status() is the live state the network and update steps
	// show (see SetupStatus); an empty table off setup.
	t.RawSetString("setup_status", L.NewFunction(r.luaSetupStatus))
	t.RawSetString("qr", L.NewFunction(r.luaQR))
	// room.system_label(id) is a system's display name ("Atari ST" for
	// atari-st), or "" when FES doesn't know the system.
	t.RawSetString("system_label", L.NewFunction(func(L *lua.LState) int {
		L.Push(lua.LString(systems.Label(protocol.System(strings.TrimSpace(L.CheckString(1))))))
		return 1
	}))
	// room.release_only is true when the launcher lists only the cores in
	// this release; Home then leaves out its Library and Systems routes.
	t.RawSetString("release_only", lua.LBool(r.opts.ReleaseOnly))
	t.RawSetString("has_catalog", lua.LBool(r.opts.Catalog != nil))
	t.RawSetString("has_local_shell", lua.LBool(r.opts.LocalShell))
	t.RawSetString("live_controls", lua.LBool(!r.opts.SessionDisplayRequired))
	t.RawSetString("overlay", lua.LBool(false))
	t.RawSetString("initial_game_id", lua.LString(r.opts.InitialGameID))
	t.RawSetString("initial_core_id", lua.LString(r.opts.InitialCoreID))
	t.RawSetString("initial_model", lua.LBool(r.opts.InitialModel))
	th := r.opts.Theme
	colors := L.NewTable()
	background := FormatHexColor(th.SofaBackground)
	if r.pack.Theme.Background != "" {
		background = r.pack.Theme.Background
	}
	accent := FormatHexColor(th.Accent)
	if th.Accent.A == 0 {
		accent = FormatHexColor(th.Highlight)
	}
	if r.pack.Theme.Accent != "" {
		accent = r.pack.Theme.Accent
	}
	surface := FormatHexColor(th.Surface)
	if th.Surface.A == 0 {
		surface = FormatHexColor(th.LabelBar)
	}
	raised := FormatHexColor(th.Raised)
	if th.Raised.A == 0 {
		raised = FormatHexColor(th.HeaderBar)
	}
	textColor := FormatHexColor(th.Text)
	if th.Text.A == 0 {
		textColor = FormatHexColor(th.Label)
	}
	secondary := FormatHexColor(th.Secondary)
	if th.Secondary.A == 0 {
		secondary = FormatHexColor(th.Status)
	}
	divider := FormatHexColor(th.Divider)
	if th.Divider.A == 0 {
		divider = FormatHexColor(th.CoverFrame)
	}
	onAccent := FormatHexColor(th.OnAccent)
	if th.OnAccent.A == 0 {
		onAccent = FormatHexColor(th.Flash)
	}
	colors.RawSetString("name", lua.LString(th.Name))
	colors.RawSetString("background", lua.LString(background))
	colors.RawSetString("accent", lua.LString(accent))
	colors.RawSetString("surface", lua.LString(surface))
	colors.RawSetString("raised", lua.LString(raised))
	colors.RawSetString("text", lua.LString(textColor))
	colors.RawSetString("secondary", lua.LString(secondary))
	colors.RawSetString("divider", lua.LString(divider))
	colors.RawSetString("on_accent", lua.LString(onAccent))
	colors.RawSetString("is_dark", lua.LBool(isDarkHexColor(background)))
	colors.RawSetString("highlight", lua.LString(FormatHexColor(th.Highlight)))
	colors.RawSetString("flash", lua.LString(FormatHexColor(th.Flash)))
	colors.RawSetString("label", lua.LString(FormatHexColor(th.Label)))
	colors.RawSetString("label_bar", lua.LString(FormatHexColor(th.LabelBar)))
	colors.RawSetString("status", lua.LString(FormatHexColor(th.Status)))
	colors.RawSetString("header", lua.LString(FormatHexColor(th.Header)))
	colors.RawSetString("header_bar", lua.LString(FormatHexColor(th.HeaderBar)))
	colors.RawSetString("footer_bar", lua.LString(FormatHexColor(th.FooterBar)))
	colors.RawSetString("cover_frame", lua.LString(FormatHexColor(th.CoverFrame)))
	// The 2× pixel-grid look: gradient end, bevel edges, selection bar end,
	// faces and class accents. A theme that sets none of them draws flat.
	backgroundEnd := background
	if th.BackgroundEnd.A != 0 && r.pack.Theme.Background == "" {
		backgroundEnd = FormatHexColor(th.BackgroundEnd)
	}
	highlightEnd := FormatHexColor(th.Highlight)
	if th.HighlightEnd.A != 0 {
		highlightEnd = FormatHexColor(th.HighlightEnd)
	}
	colors.RawSetString("background_end", lua.LString(backgroundEnd))
	colors.RawSetString("highlight_end", lua.LString(highlightEnd))
	colors.RawSetString("bevel_light", lua.LString(FormatHexColor(th.BevelLight)))
	colors.RawSetString("bevel_dark", lua.LString(FormatHexColor(th.BevelDark)))
	// on_<surface> is the main text colour that reads on that surface in
	// this theme, and dim_on_<surface> the secondary one (theme_ink.go).
	main := []string{textColor, FormatHexColor(th.Label), FormatHexColor(th.Header), onAccent,
		FormatHexColor(th.Flash), FormatHexColor(th.LabelBar), background}
	dim := []string{secondary, FormatHexColor(th.Status), divider,
		FormatHexColor(th.BevelDark), FormatHexColor(th.BevelLight)}
	inks := map[string][]string{}
	for _, s := range []struct {
		name    string
		surface []string
	}{
		{"background", []string{background, backgroundEnd}},
		{"surface", []string{surface}},
		{"raised", []string{raised}},
		{"highlight", []string{FormatHexColor(th.Highlight), highlightEnd}},
		{"label_bar", []string{FormatHexColor(th.LabelBar)}},
		{"header_bar", []string{FormatHexColor(th.HeaderBar)}},
		{"footer_bar", []string{FormatHexColor(th.FooterBar)}},
	} {
		on := inkFor(s.surface, main, inkMinContrast, true)
		colors.RawSetString("on_"+s.name, lua.LString(on))
		d := inkFor(s.surface, dim, dimMinContrast, false)
		if d == "" {
			d = on
		}
		colors.RawSetString("dim_on_"+s.name, lua.LString(d))
		inks[s.name] = s.surface
	}
	// room.ink(color, surface[, dim]) is color when it reads on surface,
	// else the theme colour that reads best there. surface is a name
	// (background, surface, raised, highlight, label_bar, header_bar,
	// footer_bar), a #hex colour, or a list of them when text spans several
	// (a gradient's colours under it); the colour must read on all of them.
	// A layout keeps its own colours where they read and stays legible in
	// every theme. Answers are cached for the room's theme.
	inkCache := map[string]string{}
	surfaceColors := func(L *lua.LState, v lua.LValue) ([]string, string) {
		var out []string
		var key strings.Builder
		add := func(item lua.LValue) {
			name, ok := item.(lua.LString)
			if !ok {
				L.ArgError(2, "surface must be a theme surface name, a #hex colour or a list of them")
			}
			key.WriteString(string(name) + ",")
			if colors, ok := inks[string(name)]; ok {
				out = append(out, colors...)
				return
			}
			if _, err := ParseHexColor(string(name)); err != nil {
				L.ArgError(2, "surface must be a theme surface name, a #hex colour or a list of them")
			}
			out = append(out, string(name))
		}
		if tbl, ok := v.(*lua.LTable); ok {
			tbl.ForEach(func(_, item lua.LValue) { add(item) })
		} else {
			add(v)
		}
		return out, key.String()
	}
	t.RawSetString("ink", L.NewFunction(func(L *lua.LState) int {
		c, dimmed := L.CheckString(1), L.ToBool(3)
		surface, skey := surfaceColors(L, L.Get(2))
		key := c + "|" + skey
		if dimmed {
			key += "|dim"
		}
		if got, ok := inkCache[key]; ok {
			L.Push(lua.LString(got))
			return 1
		}
		// The colour itself comes first, so it stays whenever it reads, and
		// also when nothing reads better.
		got := ""
		if _, err := ParseHexColor(c); err == nil {
			if dimmed {
				got = inkFor(surface, append([]string{c}, dim...), dimMinContrast, false)
			}
			if got == "" {
				got = inkFor(surface, append([]string{c}, main...), inkMinContrast, true)
			}
		} else {
			got = inkFor(surface, main, inkMinContrast, true)
		}
		inkCache[key] = got
		L.Push(lua.LString(got))
		return 1
	}))
	colors.RawSetString("title_face", lua.LString(th.TitleWeight().String()))
	colors.RawSetString("body_face", lua.LString(th.BodyWeight().String()))
	classes := L.NewTable()
	for name, c := range th.Classes {
		classes.RawSetString(name, lua.LString(FormatHexColor(c)))
	}
	colors.RawSetString("classes", classes)
	t.RawSetString("theme", colors)
	r.roomTable = t
	return t
}

func isDarkHexColor(hex string) bool {
	c, err := ParseHexColor(hex)
	if err != nil {
		return true
	}
	luma := (299*int(c.R) + 587*int(c.G) + 114*int(c.B)) / 1000
	return luma < 128
}

func (r *Instance) installRooms() *lua.LTable {
	L := r.L
	t := L.NewTable()
	L.SetFuncs(t, map[string]lua.LGFunction{
		"home": func(L *lua.LState) int {
			r.actions = append(r.actions, Action{Kind: ActionHome})
			return 0
		},
		"place": func(L *lua.LState) int {
			place := L.CheckString(1)
			switch place {
			case PlaceGames, PlaceSystems, PlaceCatalog, PlaceSettings:
			default:
				L.ArgError(1, "unknown place")
			}
			r.actions = append(r.actions, Action{Kind: ActionPlace, Place: place})
			return 0
		},
		"open": func(L *lua.LState) int {
			id := strings.TrimSpace(L.CheckString(1))
			if id == "" {
				L.ArgError(1, "room id required")
			}
			if r.opts.Index != nil {
				if p, ok := r.opts.Index.Find(id); !ok || !p.Valid() {
					L.RaiseError("rooms.open: unknown room %q", id)
				}
			}
			initialGameID := strings.TrimSpace(optString(L.OptTable(2, nil), "game_id"))
			r.actions = append(r.actions, Action{Kind: ActionOpenRoom, RoomID: id, InitialGameID: initialGameID, InitialCoreID: strings.TrimSpace(optString(L.OptTable(2, nil), "core_id"))})
			return 0
		},
		"back": func(L *lua.LState) int {
			r.actions = append(r.actions, Action{Kind: ActionBack})
			return 0
		},
		"list": func(L *lua.LState) int {
			out := L.NewTable()
			if r.opts.Index != nil {
				for _, p := range r.opts.Index.Packs {
					if !p.Valid() {
						continue
					}
					row := L.NewTable()
					row.RawSetString("id", lua.LString(p.ID))
					row.RawSetString("title", lua.LString(p.Title))
					row.RawSetString("author", lua.LString(p.Author))
					row.RawSetString("description", lua.LString(p.Description))
					out.Append(row)
				}
			}
			L.Push(out)
			return 1
		},
	})
	return t
}

func (r *Instance) installSession() *lua.LTable {
	L := r.L
	t := L.NewTable()
	L.SetFuncs(t, map[string]lua.LGFunction{
		"stop": func(L *lua.LState) int {
			r.actions = append(r.actions, roomSessionAction(L, ActionStop))
			return 0
		},
		"open_tape": func(L *lua.LState) int {
			act := roomSessionAction(L, ActionOpenTape)
			if L.GetTop() >= 2 && L.Get(2) != lua.LNil {
				n := L.CheckInt(2)
				if n < 0 || n > 255 || !protocol.ValidMediaUnit(uint8(n)) {
					L.ArgError(2, "invalid media unit")
				}
				act.MediaUnit = uint8(n)
				act.HasMediaUnit = true
			}
			r.actions = append(r.actions, act)
			return 0
		},
		"change_disk": func(L *lua.LState) int {
			act := roomSessionAction(L, ActionChangeDisk)
			act.MediaID, act.MediaName = strings.TrimSpace(L.CheckString(2)), strings.TrimSpace(L.CheckString(3))
			if protocol.ValidateDigest(act.MediaID) != nil {
				L.ArgError(2, "media ID must be a digest")
			}
			if !protocol.AdmitLiveMediaName(act.MediaName) {
				L.ArgError(3, "media name is not a disk or tape name")
			}
			if L.GetTop() >= 4 && L.Get(4) != lua.LNil {
				n := L.CheckInt(4)
				if n < 0 || n > 255 || !protocol.ValidMediaUnit(uint8(n)) {
					L.ArgError(4, "invalid media unit")
				}
				act.MediaUnit = uint8(n)
				act.HasMediaUnit = true
			}
			r.actions = append(r.actions, act)
			return 0
		},
		"resume": func(L *lua.LState) int {
			r.actions = append(r.actions, Action{Kind: ActionResumeSession})
			return 0
		},
		"launch": func(L *lua.LState) int {
			id := strings.TrimSpace(L.CheckString(1))
			if id == "" {
				L.ArgError(1, "game id required")
			}
			packageID, expectedPackageID := strings.TrimSpace(L.OptString(2, "")), strings.TrimSpace(L.OptString(3, ""))
			if (packageID == "") != (expectedPackageID == "") || (packageID != "" && (protocol.ValidateDigest(packageID) != nil || protocol.ValidateDigest(expectedPackageID) != nil)) {
				L.ArgError(2, "package and expected package IDs must both be valid digests")
			}
			r.actions = append(r.actions, Action{Kind: ActionLaunch, GameID: id, PackageID: packageID, ExpectedPackageID: expectedPackageID})
			return 0
		},
		"launch_cartridge": func(L *lua.LState) int {
			id, coreID := strings.TrimSpace(L.CheckString(1)), strings.TrimSpace(L.CheckString(2))
			if id == "" {
				L.ArgError(1, "game id required")
			}
			if coreID == "" {
				L.ArgError(2, "core id required")
			}
			r.actions = append(r.actions, Action{Kind: ActionLaunchCartridge, GameID: id, CoreID: coreID, Model: luaKitHostModel(L, 3)})
			return 0
		},
		"launch_core": func(L *lua.LState) int {
			packageID := strings.TrimSpace(L.CheckString(1))
			if protocol.ValidateDigest(packageID) != nil {
				L.ArgError(1, "installed core package ID required")
			}
			r.actions = append(r.actions, Action{Kind: ActionLaunchCore, PackageID: packageID, FamilyLabel: strings.TrimSpace(L.OptString(2, "")), Model: luaKitHostModel(L, 3)})
			return 0
		},
		"state": func(L *lua.LState) int {
			L.Push(lua.LString(r.sessionState))
			return 1
		},
	})
	return t
}

// luaKitHostModel reads an optional {value=, label=} choice of a row's
// machine_models. The core's default model goes without a name.
func luaKitHostModel(L *lua.LState, arg int) protocol.KitHostModel {
	t := L.OptTable(arg, nil)
	if t == nil {
		return protocol.KitHostModel{}
	}
	value, ok := t.RawGetString("value").(lua.LNumber)
	model := protocol.KitHostModel{Value: uint16(value)}
	if model.Value != 0 {
		model.Name = optString(t, "label")
	}
	if !ok || lua.LNumber(model.Value) != value || !model.Valid() {
		L.ArgError(arg, "machine model required")
	}
	return model
}

// The host process ID alone is not a play identity. Carry the exact observed
// target/package/generation and flight through Stop and live-media controls.
func roomSessionAction(L *lua.LState, kind ActionKind) Action {
	s := L.CheckTable(1)
	id := optString(s, "id")
	generation, err := strconv.ParseUint(optString(s, "generation"), 10, 64)
	binding := protocol.DevelopmentMediaBinding{PackageID: optString(s, "package_id"), Generation: generation, Target: optString(s, "target"), TargetID: optString(s, "target_id")}
	if id == "" || err != nil || !binding.Valid() || binding.Target == "" {
		L.ArgError(1, "expected live session binding required")
	}
	return Action{Kind: kind, SessionID: id, GameID: optString(s, "game_id"), FlightID: optString(s, "flight_id"), MediaBinding: binding}
}

func (r *Instance) installStore() *lua.LTable {
	L := r.L
	t := L.NewTable()
	L.SetFuncs(t, map[string]lua.LGFunction{
		"get": func(L *lua.LState) int {
			key := L.CheckString(1)
			v, ok := r.store.values[key]
			if !ok {
				L.Push(L.Get(2))
				return 1
			}
			L.Push(goToLua(L, v))
			return 1
		},
		"set": func(L *lua.LState) int {
			key := L.CheckString(1)
			v, ok := luaToGo(L.Get(2), 0)
			if !ok {
				L.ArgError(2, "store values must be strings, numbers, booleans or plain tables")
			}
			r.store.set(key, v)
			return 0
		},
	})
	return t
}

// SetPads replaces what room.pads() lists. gen identifies this list; the
// launcher passes a new one only when the pads changed.
func (r *Instance) SetPads(gen uint64, pads []Pad) {
	r.pads = pads
	r.padsGen = gen
}

// SetPrompts gives the room the button glyphs room.hint draws, by word; none
// leaves the words. A change drops the presented frame, so the next draw
// paints the hints again.
func (r *Instance) SetPrompts(glyphs map[string]string) {
	if maps.Equal(r.prompts, glyphs) {
		return
	}
	r.prompts = maps.Clone(glyphs)
	r.presentFrame(false)
}

// PadsGeneration is the gen of the last SetPads, 0 before it.
func (r *Instance) PadsGeneration() uint64 { return r.padsGen }

func (r *Instance) roomPads(L *lua.LState) int {
	list := L.NewTable()
	for _, p := range r.pads {
		row := L.NewTable()
		row.RawSetString("player", lua.LNumber(p.Player))
		row.RawSetString("name", lua.LString(p.Name))
		row.RawSetString("family", lua.LString(p.Family))
		row.RawSetString("recognised", lua.LBool(p.Recognised))
		row.RawSetString("bluetooth", lua.LBool(p.Bluetooth))
		row.RawSetString("tested", lua.LBool(p.Tested))
		row.RawSetString("swap_ab", lua.LBool(p.SwapAB))
		row.RawSetString("mapped", lua.LBool(p.Mapped))
		glyphs := L.NewTable()
		for k, v := range p.Glyphs {
			glyphs.RawSetString(k, lua.LString(v))
		}
		row.RawSetString("glyphs", glyphs)
		sends := L.NewTable()
		for k, v := range p.Sends {
			sends.RawSetString(k, lua.LString(v))
		}
		row.RawSetString("sends", sends)
		pressed := L.NewTable()
		for _, c := range p.Pressed {
			pressed.RawSetString(c, lua.LTrue)
		}
		row.RawSetString("pressed", pressed)
		list.Append(row)
	}
	L.Push(list)
	L.Push(lua.LNumber(r.padsGen))
	return 2
}

// corePresentationsVersion digests the presented cores, their copy and which
// of them the room lists: reinstalling a hidden core changes only the last.
func (r *Instance) corePresentationsVersion() string {
	if r.opts.CorePresentations == nil {
		return ""
	}
	cores := r.opts.CorePresentations()
	shown := make([]bool, len(cores))
	for i, c := range cores {
		shown[i] = r.coreShown(c.CoreID)
	}
	raw, err := json.Marshal([]any{cores, shown})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// playedTable lists the systems whose games a core plays (systems.Played).
func playedTable(L *lua.LState, system string, extensions []string) *lua.LTable {
	t := L.NewTable()
	for _, played := range systems.Played(protocol.System(system), extensions) {
		t.Append(lua.LString(played))
	}
	return t
}

func (r *Instance) luaCorePresentations(L *lua.LState) int {
	out := L.NewTable()
	if r.opts.CorePresentations == nil {
		L.Push(out)
		return 1
	}
	for _, c := range r.opts.CorePresentations() {
		p := c.Presentation
		if p == nil {
			continue
		}
		row := L.NewTable()
		for k, v := range map[string]string{
			"id": c.CoreID, "label": c.Label, "family_id": c.FamilyID, "family_label": p.FamilyLabel,
			"mark": p.Mark, "model": p.Model, "media": p.Media, "disk": p.Disk,
			"cassette": p.Cassette, "hint": p.Hint, "drive": p.Drive,
			"maker": p.Maker, "year": p.Year, "system": c.System, "origin": string(c.Origin), "origin_name": c.OriginName(),
			"core_class": string(c.CoreClass),
		} {
			if v != "" {
				row.RawSetString(k, lua.LString(v))
			}
		}
		row.RawSetString("systems", playedTable(L, c.System, c.MediaProfile.Extensions))
		if p.Shelf {
			row.RawSetString("shelf", lua.LTrue)
		}
		if slices.Contains(c.MediaProfile.Extensions, ".adf") {
			row.RawSetString("adf", lua.LTrue)
		}
		if own, ok := systems.Lookup(protocol.System(c.System)); ok && slices.Contains(own.Extensions, ".chd") {
			row.RawSetString("disc", lua.LTrue)
		}
		if c.Icon != nil && r.opts.CoreIcon != nil {
			row.RawSetString("icon", lua.LString(c.Icon.SHA256))
		}
		if len(p.Facts) != 0 {
			facts := L.NewTable()
			for _, f := range p.Facts {
				pair := L.NewTable()
				pair.Append(lua.LString(f.Label))
				pair.Append(lua.LString(f.Value))
				facts.Append(pair)
			}
			row.RawSetString("facts", facts)
		}
		if models := machineModels(c.Options); len(models) > 1 {
			list := L.NewTable()
			for _, m := range models {
				choice := L.NewTable()
				choice.RawSetString("value", lua.LNumber(m.Value))
				choice.RawSetString("label", lua.LString(m.Label))
				list.Append(choice)
			}
			row.RawSetString("machine_models", list)
		}
		out.Append(row)
	}
	L.Push(out)
	return 1
}

// machineModels is the models of a family core, its default (0) first.
func machineModels(options *coreoptions.Schema) []coreoptions.Choice {
	if options == nil || options.Layout != protocol.MachineModelInterface().ID {
		return nil
	}
	for _, option := range options.Options {
		if option.Word == 0 {
			return option.Choices
		}
	}
	return nil
}

func (r *Instance) luaSetupStatus(L *lua.LState) int {
	t := L.NewTable()
	if r.opts.SetupStatus == nil {
		L.Push(t)
		return 1
	}
	st := r.opts.SetupStatus()
	for k, v := range map[string]string{
		"network": st.Network, "address": st.Address,
		"storage": st.Storage, "storage_text": st.StorageText,
		"channel":      st.Channel,
		"kit_software": st.KitSoftware, "kit_software_text": st.KitSoftwareText,
		"os_image": st.OSImage, "os_image_text": st.OSImageText,
		"cores": st.Cores, "cores_text": st.CoresText,
		"next": st.Next, "next_label": st.NextLabel,
		"note":       st.Note,
		"games_page": st.GamesPage, "games_page_pin": st.GamesPagePIN,
		"replace_id": st.ReplaceID, "replace_system": st.ReplaceSystem, "replace_root": st.ReplaceRoot,
		"pick": st.Pick,
	} {
		t.RawSetString(k, lua.LString(v))
	}
	t.RawSetString("offline", lua.LBool(st.Offline))
	t.RawSetString("static_address", lua.LBool(st.StaticAddress))
	L.Push(t)
	return 1
}
