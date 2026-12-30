package rooms

import (
	"strings"

	lua "github.com/yuin/gopher-lua"

	"github.com/fes-system/fes/sources/software/hostclient"
)

func (r *Instance) installDestination() *lua.LTable {
	L := r.L
	t := L.NewTable()
	L.SetFuncs(t, map[string]lua.LGFunction{
		"set":          r.destinationSet,
		"clear":        r.destinationClear,
		"get":          r.destinationGet,
		"classify":     r.destinationClassify,
		"play_history": r.destinationPlayHistory,
	})
	return t
}

// Destination is the location the script last published for the compact panel.
func (r *Instance) Destination() Destination {
	if r == nil {
		return Destination{}
	}
	return displayDestination(r.dest)
}

func (r *Instance) destinationSet(L *lua.LState) int {
	opts := L.CheckTable(1)
	kind := parseKind(optString(opts, "kind"))
	launcherAction := ""
	packageID := ""
	coreID := ""
	if kind == KindAction {
		// Checked on every call. Room scripts are dynamic Lua, so this API
		// boundary is the validation; nothing is stored until it passes.
		launcherAction = optString(opts, "action")
		if launcherAction == "" {
			L.RaiseError("destination.set: launcher action required")
		}
		if !LauncherActionAllowed(launcherAction) {
			L.RaiseError("destination.set: unknown launcher action %q", launcherAction)
		}
	}
	if kind == KindFamily {
		if !ValidRoomID(optString(opts, "room_id")) {
			L.RaiseError("destination.set: family room_id %q is not a room id", optString(opts, "room_id"))
		}
		coreID = optString(opts, "core_id")
		if coreID != "" && !validCoreID(coreID) {
			L.RaiseError("destination.set: core_id %q is not a core id", coreID)
		}
	}
	if kind == KindCore {
		packageID = optString(opts, "package_id")
		if packageID == "" {
			L.RaiseError("destination.set: package_id required")
		}
		if !ValidPackageID(packageID) {
			L.RaiseError("destination.set: package_id %q is not a package id", packageID)
		}
		coreID = optString(opts, "core_id")
		if coreID != "" && !validCoreID(coreID) {
			L.RaiseError("destination.set: core_id %q is not a core id", coreID)
		}
	}
	if kind == KindGame {
		// The core the player chose for a scanned game; another takes its
		// place when it can't start the game.
		coreID = optString(opts, "core_id")
		if coreID != "" && !validCoreID(coreID) {
			L.RaiseError("destination.set: core_id %q is not a core id", coreID)
		}
	}
	d := Destination{
		Kind:           kind,
		Label:          optString(opts, "label"),
		System:         optString(opts, "system"),
		GameID:         optString(opts, "game_id"),
		RoomID:         optString(opts, "room_id"),
		LauncherAction: launcherAction,
		Note:           optString(opts, "note"),
		NoteBy:         optString(opts, "note_by"),
		Query:          optString(opts, "query"),
		Platform:       optString(opts, "platform"),
		Kicker:         optString(opts, "kicker"),
		CoreID:         coreID,
	}
	if d.NoteBy == "" {
		d.NoteBy = strings.TrimSpace(r.pack.Author)
	}
	if kind == KindFamily {
		// A family is not a play row: its game id only opens the workbench
		// on that model.
		d.CoreID = coreID
		d.Availability = parseAvailability(optString(opts, "availability"))
		if d.Availability == "" {
			d.Availability = AvailChecking
		}
		d.Models = optString(opts, "models")
		d.Details = optStrings(opts, "details")
		d.FamilyNeeds = optString(opts, "needs")
		d.Status = optString(opts, "status")
		d.Action = optString(opts, "explain")
		d.FillCopy()
		r.dest = d
		return 0
	}
	d.Matches = r.gamesFromLua(opts.RawGetString("matches"))
	if len(d.Matches) == 0 && d.GameID != "" {
		if g, ok := r.games[d.GameID]; ok {
			d.Matches = []hostclient.Game{g}
		}
	}
	switch {
	case d.Kind == KindAction:
		d.Availability = AvailReady
	case d.Kind == KindCore:
		d.PackageID = packageID
		d.CoreID = coreID
		d.CoreBlock = optString(opts, "block")
		d.CoreNeeds = optString(opts, "needs")
		d.CorePending = optBool(opts, "pending")
		d.CoreLaunchable = !d.CorePending && coreLaunchable(opts, d.CoreBlock)
		if d.CorePending {
			d.Availability = AvailChecking
		} else if d.CoreLaunchable {
			d.Availability = AvailReady
		} else {
			d.Availability = AvailUnavailable
		}
	case optBool(opts, "resolving"):
		d.Availability = AvailChecking
		if d.Kind == "" {
			d.Kind = KindUnresolved
		}
	case optBool(opts, "missing"):
		d.Availability = AvailMissing
		if d.Kind == "" {
			d.Kind = KindGame
		}
	case optString(opts, "availability") != "":
		d.Availability = parseAvailability(optString(opts, "availability"))
	case d.Kind == KindRoom:
		// Confirm enters the room; availability is unused.
	case len(d.Matches) > 0:
		d.storePlay(d.Matches, false)
		if d.Kind == "" {
			d.Kind = KindGame
		}
	case d.GameID != "":
		if g, ok := r.games[d.GameID]; ok {
			d.storePlay([]hostclient.Game{g}, false)
		} else {
			d.Availability = AvailChecking
		}
		if d.Kind == "" {
			d.Kind = KindGame
		}
	default:
		if d.Kind == "" {
			d.Kind = KindUnresolved
			if d.Availability == "" {
				d.Availability = AvailChecking
			}
		} else if d.Kind != KindUnresolved && d.Availability == "" {
			d.Availability = AvailChecking
		}
		// Explicit unresolved without resolving/missing is a non-game
		// location (platform row, empty list). Leave availability empty so
		// Confirm stays with the room.
	}
	d.Inputs = inputNames(opts.RawGetString("inputs"))
	if d.Kind == KindGame && d.System == "" && d.Platform != "" {
		d.System = d.Platform
	}
	d.FillCopy()
	d.FillHistory()
	// An unresolved row with no availability may carry the room's own
	// sentence. FillCopy would otherwise replace it with the generic
	// "Choose a title" line, so the compact strip and the room body diverge.
	if d.Kind == KindUnresolved && d.Availability == "" {
		if status := optString(opts, "status"); status != "" {
			d.Status = status
			d.Action = status
		}
	}
	// A room may say what it is checking. Confirm still waits.
	if d.Kind == KindUnresolved && d.Availability == AvailChecking {
		if status := optString(opts, "status"); status != "" {
			d.Status = status
		}
	}
	r.dest = d
	return 0
}

func (r *Instance) destinationClear(L *lua.LState) int {
	r.dest = Destination{}
	return 0
}

func (r *Instance) destinationGet(L *lua.LState) int {
	L.Push(r.destinationTable(r.dest))
	return 1
}

func (r *Instance) destinationClassify(L *lua.LState) int {
	games := r.gamesFromLua(L.CheckTable(1))
	opts := L.OptTable(2, nil)
	query := optString(opts, "q")
	if query == "" {
		query = optString(opts, "query")
	}
	d := Destination{Kind: KindGame, Query: query}
	d.storePlay(games, false)
	if d.Availability == AvailReady && len(d.Matches) == 1 {
		d.GameID = d.Matches[0].ID
		d.System = d.Matches[0].System
		d.Label = d.Matches[0].Title
	}
	d.FillCopy()
	d.FillHistory()
	L.Push(r.destinationTable(d))
	return 1
}

// candidateTable is the retained sibling set. A blocked row is Unavailable
// with its reason and is not marked as a play choice.
func (r *Instance) candidateTable(d Destination) *lua.LTable {
	if r == nil || len(d.Candidates) == 0 {
		return nil
	}
	chosen := map[string]struct{}{}
	if d.Availability == AvailReady || d.Availability == AvailNeedsChoice {
		for _, g := range d.Matches {
			if g.LaunchEligible() {
				if id := strings.TrimSpace(g.ID); id != "" {
					chosen[id] = struct{}{}
				}
			}
		}
	}
	candidates := r.L.NewTable()
	for _, g := range d.Candidates {
		row := r.gameTable(g)
		if _, ok := chosen[strings.TrimSpace(g.ID)]; !ok && !g.LaunchEligible() {
			if g.LaunchBlock() == hostclient.LaunchEnsureProgress {
				row.RawSetString("availability", lua.LString(string(AvailChecking)))
			} else {
				row.RawSetString("availability", lua.LString(string(AvailUnavailable)))
				if reason := LaunchBlockCopy(g); reason != "" {
					row.RawSetString("reason", lua.LString(reason))
				}
			}
		}
		candidates.Append(row)
	}
	return candidates
}

func (r *Instance) destinationTable(d Destination) *lua.LTable {
	d = displayDestination(d)
	L := r.L
	t := L.NewTable()
	t.RawSetString("kind", lua.LString(d.Kind))
	t.RawSetString("label", lua.LString(d.Label))
	t.RawSetString("system", lua.LString(d.System))
	t.RawSetString("game_id", lua.LString(d.GameID))
	t.RawSetString("room_id", lua.LString(d.RoomID))
	t.RawSetString("launcher_action", lua.LString(d.LauncherAction))
	inputs := L.NewTable()
	for _, name := range d.Inputs {
		inputs.Append(lua.LString(name))
	}
	t.RawSetString("inputs", inputs)
	if d.Kind == KindCore {
		t.RawSetString("package_id", lua.LString(d.PackageID))
		t.RawSetString("core_id", lua.LString(d.CoreID))
		t.RawSetString("block", lua.LString(d.CoreBlock))
		t.RawSetString("launchable", lua.LBool(d.CoreLaunchable))
		t.RawSetString("pending", lua.LBool(d.CorePending))
		t.RawSetString("needs", lua.LString(d.CoreNeeds))
	}
	if d.Kind == KindFamily {
		t.RawSetString("core_id", lua.LString(d.CoreID))
		t.RawSetString("models", lua.LString(d.Models))
		t.RawSetString("needs", lua.LString(d.FamilyNeeds))
	}
	t.RawSetString("availability", lua.LString(d.Availability))
	t.RawSetString("state", lua.LString(d.Availability))
	if d.Choice != ChoiceNone {
		t.RawSetString("choice", lua.LString(d.Choice))
	}
	t.RawSetString("status", lua.LString(d.Status))
	t.RawSetString("action", lua.LString(d.Action))
	t.RawSetString("note", lua.LString(d.Note))
	t.RawSetString("note_by", lua.LString(d.NoteBy))
	t.RawSetString("query", lua.LString(d.Query))
	t.RawSetString("platform", lua.LString(d.Platform))
	t.RawSetString("ready_block", lua.LString(d.ReadyBlock))
	t.RawSetString("next_action", lua.LString(d.NextAction))
	t.RawSetString("played", lua.LBool(d.History.Played))
	t.RawSetString("completed", lua.LBool(d.History.Completed))
	t.RawSetString("history", lua.LString(d.History.Line()))
	matches := L.NewTable()
	for _, g := range d.Matches {
		matches.Append(r.gameTable(g))
	}
	t.RawSetString("matches", matches)
	if candidates := r.candidateTable(d); candidates != nil {
		t.RawSetString("candidates", candidates)
	}
	if g, ok := d.Game(); ok {
		t.RawSetString("game", r.gameTable(g))
	}
	return t
}

func (r *Instance) gamesFromLua(v lua.LValue) []hostclient.Game {
	t, ok := v.(*lua.LTable)
	if !ok || t == nil {
		return nil
	}
	var out []hostclient.Game
	t.ForEach(func(_, val lua.LValue) {
		row, ok := val.(*lua.LTable)
		if !ok {
			return
		}
		id := optString(row, "id")
		if id != "" {
			if g, cached := r.games[id]; cached {
				// Host catalog play facts stay authoritative. gameTable always
				// emits play_count and last_played_at (including zeros), so
				// copying them from a republished match table would freeze the
				// script snapshot and discard later host values.
				out = append(out, g)
				return
			}
		}
		g := hostclient.Game{
			ID:                 id,
			Kind:               optString(row, "source_kind"),
			Title:              optString(row, "title"),
			FileName:           optString(row, "file_name"),
			System:             optString(row, "system"),
			Genre:              optString(row, "genre"),
			Year:               optString(row, "year"),
			Region:             optString(row, "region"),
			State:              optString(row, "state"),
			Launchable:         optBool(row, "launchable"),
			RootOnline:         true,
			Execution:          optString(row, "execution"),
			ExpansionID:        optString(row, "expansion_id"),
			ExpansionReady:     optBool(row, "expansion_ready"),
			FirmwareRequired:   optBool(row, "firmware_required"),
			FirmwareReady:      optBool(row, "firmware_ready"),
			ROMRequired:        optBool(row, "rom_required"),
			ROMReady:           optBool(row, "rom_ready"),
			PackageUnavailable: optBool(row, "package_unavailable"),
			VideoRequired:      optBool(row, "video_required"),
			VideoReady:         optBool(row, "video_ready"),
			ROMID:              optString(row, "rom_id"),
			ROMMediaID:         optString(row, "rom_media_id"),
			ROMRole:            optString(row, "rom_role"),
			ROMSourceSize:      optInt64(row, "rom_source_size"),
		}
		if raw, ok := row.RawGetString("catalog_launchable").(lua.LBool); ok {
			g.Launchable = bool(raw)
		}
		if online, ok := row.RawGetString("root_online").(lua.LBool); ok {
			g.RootOnline = bool(online)
		}
		if slots, ok := row.RawGetString("slot_expansions").(*lua.LTable); ok {
			slots.ForEach(func(_, value lua.LValue) {
				card, ok := value.(*lua.LTable)
				if !ok {
					g.SlotExpansions = append(g.SlotExpansions, hostclient.SlotExpansion{})
					return
				}
				g.SlotExpansions = append(g.SlotExpansions, hostclient.SlotExpansion{
					Slot: int(optInt64(card, "slot")), ExpansionID: optString(card, "expansion_id"), Ready: optBool(card, "ready"),
				})
			})
		}
		g = applyPlayFacts(g, row)
		if _, ok := row.RawGetString("ready_here").(lua.LBool); ok {
			ready := optBool(row, "ready_here")
			g.ReadyHere = &ready
			g.ReadyBlock = optString(row, "ready_block")
			g.NextAction = optString(row, "next_action")
		}
		if placement := optString(row, "placement"); placement != "" {
			g.Placement = placement
		}
		if g.State == "" && g.Launchable {
			g.State = "available"
		}
		if id != "" || g.Title != "" {
			if id != "" {
				r.cacheGame(id, g)
			}
			out = append(out, g)
		}
	})
	return out
}

func (r *Instance) destinationPlayHistory(L *lua.LState) int {
	opts := L.OptTable(1, nil)
	playCount := optInt64(opts, "play_count")
	lastPlayed := optInt64(opts, "last_played_at")
	completed := optBool(opts, "completed")
	if id := optString(opts, "id"); id != "" {
		if g, ok := r.games[id]; ok {
			if opts == nil || opts.RawGetString("play_count") == lua.LNil {
				playCount = g.PlayCount
			}
			if opts == nil || opts.RawGetString("last_played_at") == lua.LNil {
				lastPlayed = g.LastPlayedAt
			}
		}
	}
	L.Push(r.historyTable(ClassifyHistory(playCount, lastPlayed, completed)))
	return 1
}

func (r *Instance) historyTable(h History) *lua.LTable {
	t := r.L.NewTable()
	t.RawSetString("played", lua.LBool(h.Played))
	t.RawSetString("completed", lua.LBool(h.Completed))
	t.RawSetString("line", lua.LString(h.Line()))
	return t
}

// applyPlayFacts copies play_count / last_played_at from a Lua row onto a
// game that is not already in the host catalog cache. Cached rows keep the
// host values; Lua is not the household play store.
func applyPlayFacts(g hostclient.Game, row *lua.LTable) hostclient.Game {
	if row == nil {
		return g
	}
	if row.RawGetString("play_count") != lua.LNil {
		g.PlayCount = optInt64(row, "play_count")
	}
	if row.RawGetString("last_played_at") != lua.LNil {
		g.LastPlayedAt = optInt64(row, "last_played_at")
	}
	return g
}

func parseKind(s string) Kind {
	switch Kind(strings.ToLower(strings.TrimSpace(s))) {
	case KindGame, KindRoom, KindUnresolved, KindAction, KindCore, KindFamily:
		return Kind(strings.ToLower(strings.TrimSpace(s)))
	default:
		return ""
	}
}

// coreLaunchable is false when the row carries a block line or an explicit
// launchable=false. A missing flag with no block is launchable: the socket
// still refuses a package that needs media or firmware.
func coreLaunchable(opts *lua.LTable, block string) bool {
	if strings.TrimSpace(block) != "" {
		return false
	}
	if opts == nil || opts.RawGetString("launchable") == lua.LNil {
		return true
	}
	return optBool(opts, "launchable")
}

func parseAvailability(s string) Availability {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, " ", "_")
	s = strings.ReplaceAll(s, "-", "_")
	switch Availability(s) {
	case AvailChecking, AvailMissing, AvailNeedsChoice, AvailUnavailable, AvailReady:
		return Availability(s)
	case "needs_a_choice":
		return AvailNeedsChoice
	default:
		return ""
	}
}

// knownInputs are the input requirements a destination may name.
var knownInputs = map[string]struct{}{"keyboard": {}, "mouse": {}}

// inputNames keeps known input names from a Lua array, once each, in order.
func inputNames(v lua.LValue) []string {
	t, ok := v.(*lua.LTable)
	if !ok {
		return nil
	}
	var out []string
	seen := map[string]struct{}{}
	t.ForEach(func(_, value lua.LValue) {
		name := strings.ToLower(strings.TrimSpace(value.String()))
		if _, known := knownInputs[name]; !known {
			return
		}
		if _, dup := seen[name]; dup {
			return
		}
		seen[name] = struct{}{}
		out = append(out, name)
	})
	return out
}
