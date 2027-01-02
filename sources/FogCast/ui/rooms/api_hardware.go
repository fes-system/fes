package rooms

import (
	"context"
	"errors"
	"strconv"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	lua "github.com/yuin/gopher-lua"
)

// HardwareServices is an optional, typed extension to library services.
// Admission and durable selection stay on the host, never in room storage.
type HardwareServices interface {
	Hardware(context.Context) (hostclient.HardwareSnapshot, error)
	SelectCoreEntryExpansion(context.Context, string, string, string, string) (hostclient.CoreEntryExpansion, error)
}

var errNoHardware = errors.New("hardware setups are not available from this host")

func (r *Instance) installHardware() *lua.LTable {
	L := r.L
	t := L.NewTable()
	L.SetFuncs(t, map[string]lua.LGFunction{
		"open_expansions": r.openSystemExpansions,
		"setup": func(L *lua.LState) int {
			coreID := ""
			if opts, ok := L.Get(1).(*lua.LTable); ok {
				coreID = optString(opts, "core_id")
			}
			r.actions = append(r.actions, Action{Kind: ActionHardwareSetup, CoreID: coreID})
			return 0
		},
		// core_settings({core_id, game_id, title}) opens the core's settings and
		// comes back to the room. has_settings(core_id) reports a core with any.
		"core_settings": func(L *lua.LState) int {
			opts := L.CheckTable(1)
			action := Action{Kind: ActionCoreSettings, CoreID: optString(opts, "core_id"), GameID: optString(opts, "game_id"), Title: optString(opts, "title")}
			if action.CoreID == "" {
				L.ArgError(1, "core_id is required")
			}
			r.actions = append(r.actions, action)
			return 0
		},
		"has_settings": func(L *lua.LState) int {
			L.Push(lua.LBool(r.opts.CoreHasSettings != nil && r.opts.CoreHasSettings(L.CheckString(1))))
			return 1
		},
		// firmware_info shows a family's firmware card. first_use asks for it
		// only when the family's card has not been continued past yet.
		"firmware_info": func(L *lua.LState) int {
			opts := L.CheckTable(1)
			action := Action{Kind: ActionFirmwareInfo, CoreID: optString(opts, "core_id"), FamilyID: optString(opts, "family_id"),
				FamilyLabel: optString(opts, "family_label"), FirstUse: lua.LVAsBool(opts.RawGetString("first_use"))}
			if action.CoreID == "" || action.FamilyID == "" {
				L.ArgError(1, "core_id and family_id are required")
			}
			if ids, ok := opts.RawGetString("core_ids").(*lua.LTable); ok {
				ids.ForEach(func(_, value lua.LValue) {
					if id, ok := value.(lua.LString); ok && string(id) != "" {
						action.CoreIDs = append(action.CoreIDs, string(id))
					}
				})
			}
			if action.FirstUse {
				r.firmwareInfo = &action
			} else {
				r.actions = append(r.actions, action)
			}
			return 0
		},
		"open_media": func(L *lua.LState) int {
			r.actions = append(r.actions, hardwareSetupAction(L, ActionHardwareMedia))
			return 0
		},
		// add_disk adds one disk, chosen from a file, after the game's last.
		"add_disk": func(L *lua.LState) int {
			r.actions = append(r.actions, hardwareSetupAction(L, ActionHardwareAddDisk))
			return 0
		},
		// open_disks opens the family's disk shelf. package_id is the
		// installed package a new disk is made for.
		"open_disks": func(L *lua.LState) int {
			opts := L.CheckTable(1)
			action := Action{Kind: ActionHardwareDisks, CoreID: optString(opts, "core_id"), PackageID: optString(opts, "package_id")}
			if action.CoreID == "" || action.PackageID == "" {
				L.ArgError(1, "core_id and package_id are required")
			}
			r.actions = append(r.actions, action)
			return 0
		},
		"open_tapes": func(L *lua.LState) int {
			r.actions = append(r.actions, hardwareSetupAction(L, ActionHardwareTapes))
			return 0
		},
		"import_expansion": func(L *lua.LState) int {
			r.actions = append(r.actions, hardwareSetupAction(L, ActionHardwareImportExpansion))
			return 0
		},
		"read": func(L *lua.LState) int {
			cb := L.CheckFunction(1)
			s, ok := r.opts.Services.(HardwareServices)
			if !ok {
				r.deliver(asyncResult{api: "hardware.read", cb: cb, err: errNoHardware})
				return 0
			}
			if r.hardwareReading {
				r.deliver(asyncResult{api: "hardware.read", cb: cb, err: errors.New("hardware refresh already in progress")})
				return 0
			}
			r.hardwareReading = true
			go func() {
				v, err := s.Hardware(r.ctx)
				r.deliver(asyncResult{api: "hardware.read", cb: cb, hardware: &v, err: err, hardwareRead: true})
			}()
			return 0
		},
		"select_expansion": func(L *lua.LState) int {
			opts, cb := L.CheckTable(1), L.CheckFunction(2)
			s, ok := r.opts.Services.(HardwareServices)
			if !ok {
				r.deliver(asyncResult{api: "hardware.select_expansion", cb: cb, err: errNoHardware})
				return 0
			}
			if r.hardwareSaving {
				r.deliver(asyncResult{api: "hardware.select_expansion", cb: cb, err: errors.New("a setup is already being saved")})
				return 0
			}
			game, pkg := optString(opts, "game_id"), optString(opts, "package_id")
			if game == "" || pkg == "" {
				L.ArgError(1, "game_id and package_id are required")
			}
			// Require an explicit expected value, including the empty socket.
			if _, ok := opts.RawGetString("expected_expansion_id").(lua.LString); !ok {
				L.ArgError(1, "expected_expansion_id is required")
			}
			if _, ok := opts.RawGetString("expansion_id").(lua.LString); !ok {
				L.ArgError(1, "expansion_id is required (empty removes)")
			}
			expected, id := optString(opts, "expected_expansion_id"), optString(opts, "expansion_id")
			r.hardwareSaving = true
			go func() {
				v, err := s.SelectCoreEntryExpansion(r.ctx, game, pkg, expected, id)
				r.deliver(asyncResult{api: "hardware.select_expansion", cb: cb, selection: &v, err: err, hardwareSave: true})
			}()
			return 0
		},
	})
	return t
}

func (r *Instance) hardwareTable(v hostclient.HardwareSnapshot) *lua.LTable {
	L := r.L
	out, machines := L.NewTable(), L.NewTable()
	for _, m := range v.Machines {
		if !r.coreShown(m.CoreID) {
			continue
		}
		row := L.NewTable()
		for k, s := range map[string]string{"game_id": m.GameID, "title": m.Title, "core_id": m.CoreID, "package_id": m.PackageID, "launch_package_id": m.LaunchPackageID, "unavailable_reason": m.UnavailableReason, "draft_expansion_id": m.DraftExpansionID, "media_id": m.MediaID, "media_name": m.MediaName} {
			row.RawSetString(k, lua.LString(s))
		}
		for k, b := range map[string]bool{"package_ready": m.PackageReady, "firmware_ready": m.FirmwareReady, "ready": m.Ready} {
			row.RawSetString(k, lua.LBool(b))
		}
		socket := L.NewTable()
		socket.RawSetString("id", lua.LString(m.Socket.ID))
		socket.RawSetString("label", lua.LString(m.Socket.Label))
		socket.RawSetString("supported", lua.LBool(m.Socket.Supported))
		row.RawSetString("socket", socket)
		choices := L.NewTable()
		for _, c := range m.Choices {
			choice := L.NewTable()
			for k, s := range map[string]string{"expansion_id": c.ExpansionID, "label": c.Label, "description": c.Description, "unavailable_reason": c.UnavailableReason} {
				choice.RawSetString(k, lua.LString(s))
			}
			choice.RawSetString("ready", lua.LBool(c.Ready))
			choice.RawSetString("in_progress", lua.LBool(c.InProgress))
			choices.Append(choice)
		}
		row.RawSetString("choices", choices)
		machines.Append(row)
	}
	out.RawSetString("machines", machines)
	computers := L.NewTable()
	for _, c := range v.Computers {
		if !r.coreShown(c.CoreID) {
			continue
		}
		row := L.NewTable()
		for k, s := range map[string]string{"game_id": c.GameID, "title": c.Title, "core_id": c.CoreID, "package_id": c.PackageID, "unavailable_reason": c.UnavailableReason} {
			row.RawSetString(k, lua.LString(s))
		}
		row.RawSetString("ready", lua.LBool(c.Ready))
		computers.Append(row)
	}
	out.RawSetString("computers", computers)
	// packages[package_id][role] is true when that role keeps what the
	// computer writes, false when it only reads. A package or role that is
	// missing is not known, as from a host from before this list.
	packages := L.NewTable()
	for _, p := range v.Packages {
		if p.PackageID == "" {
			continue
		}
		roles := L.NewTable()
		for _, m := range p.Media {
			if m.Role != "" {
				roles.RawSetString(m.Role, lua.LBool(m.Saves))
			}
		}
		packages.RawSetString(p.PackageID, roles)
	}
	out.RawSetString("packages", packages)
	// start_disks[package_id] names the disk a title of that package starts
	// from while it has none, such as the PC/XT's bundled FreeDOS disk.
	startDisks := L.NewTable()
	for _, p := range v.Packages {
		if p.PackageID != "" && p.StartDisk != "" {
			startDisks.RawSetString(p.PackageID, lua.LString(p.StartDisk))
		}
	}
	out.RawSetString("start_disks", startDisks)
	// built_in_firmware[core_id] is true when the host fills that core's
	// firmware by default, so it needs no firmware files from the user.
	builtIn := L.NewTable()
	for _, id := range v.BuiltInFirmware {
		if id != "" {
			builtIn.RawSetString(id, lua.LTrue)
		}
	}
	out.RawSetString("built_in_firmware", builtIn)
	// bios_sizes[system][size] is true when a file of that size is in one of
	// the system's BIOS folders: the host takes a package's firmware of that
	// size from there at launch. The size is a string: Lua keeps a whole number
	// as an array index and fills the array up to it, millions of entries for
	// one file.
	bios := L.NewTable()
	for system, sizes := range v.BIOSSizes {
		set := L.NewTable()
		for _, size := range sizes {
			set.RawSetString(strconv.FormatInt(size, 10), lua.LTrue)
		}
		bios.RawSetString(system, set)
	}
	out.RawSetString("bios_sizes", bios)
	// missing_bios[core_id] is true when that core's games can't start until
	// the user adds the system's BIOS.
	missing := L.NewTable()
	for _, id := range v.MissingBIOS {
		if id != "" {
			missing.RawSetString(id, lua.LTrue)
		}
	}
	out.RawSetString("missing_bios", missing)
	out.RawSetString("session_error", lua.LString(v.SessionError))
	// Save support is separate from a machine's content readiness. An omitted
	// field stays absent so an older unpaired host keeps its existing save.
	if v.ExpansionSelection != nil {
		out.RawSetString("expansion_selection", lua.LBool(*v.ExpansionSelection))
	}
	if s := v.Session; s != nil {
		session := L.NewTable()
		_, tapeErr := hostclient.LiveMediaBinding(*s)
		// An empty tape unit is still removable media. The workshop button
		// follows that offer, so a library with no .p files does not hide it.
		// Menu-display kits also require the session-display plane.
		displayOK := !r.opts.SessionDisplayRequired || hostclient.SessionDisplayCapable(s.CorePackage)
		removableCapable := hostclient.RemovableMediaCapable(s.CorePackage)
		tapeAvailable := (tapeErr == nil || removableCapable) && displayOK
		removable := removableCapable && displayOK
		r.SetLiveControls(displayOK)
		session.RawSetString("tape_available", lua.LBool(tapeAvailable))
		session.RawSetString("removable_available", lua.LBool(removable))
		// The running setup is known only from the kit's receipt for this
		// load: a matching composition, or a verified empty socket. It is
		// never taken from the saved Next start setup.
		known := false
		expansionID := ""
		if c := s.CorePackage; c != nil {
			if receipt := c.StaticComposition; receipt != nil {
				id, err := expansion.StaticCompositionID(*receipt)
				known = err == nil && id == receipt.ID && receipt.PackageID == c.PackageID &&
					c.Composition == nil && c.PartsComposition == nil && c.ROMLink == nil && c.ROMLinks == nil && c.ExpansionSocket == ""
				if known {
					expansionID = receipt.ExpansionID
				}
			} else if c.Composition != nil {
				known = c.Composition.PackageID == c.PackageID
				if known {
					expansionID = c.Composition.ExpansionID
				}
			} else {
				known = c.ExpansionSocket == protocol.ExpansionSocketEmpty
			}
		}
		session.RawSetString("hardware_known", lua.LBool(known))
		// media_name is the name of the medium put in during play; empty
		// means the one the game started with.
		for k, str := range map[string]string{"id": s.ID, "game_id": s.GameID, "state": s.State, "target": s.Target, "target_id": s.TargetID, "flight_id": s.FlightID, "media_name": s.MediaName} {
			session.RawSetString(k, lua.LString(str))
		}
		mediaNames := L.NewTable()
		for unit, name := range s.MediaNames {
			if name != "" {
				mediaNames.RawSet(lua.LNumber(unit), lua.LString(name))
			}
		}
		if s.MediaName != "" {
			mediaNames.RawSet(lua.LNumber(0), lua.LString(s.MediaName))
		}
		session.RawSetString("media_names", mediaNames)
		if units := hostclient.LiveMediaUnits(s.CorePackage); len(units) > 0 {
			liveUnits := L.NewTable()
			for _, u := range units {
				row := L.NewTable()
				row.RawSetString("unit", lua.LNumber(u.Unit))
				row.RawSetString("interface", lua.LString(u.Interface.ID))
				row.RawSetString("state", lua.LString(u.State))
				row.RawSetString("label", lua.LString(hostclient.LiveMediaUnitLabel(u)))
				// The library disk in a drive that keeps its changes.
				if u.Persistence != nil && u.Persistence.BaseMediaID != "" {
					row.RawSetString("media_id", lua.LString(u.Persistence.BaseMediaID))
				}
				liveUnits.Append(row)
			}
			session.RawSetString("media_units", liveUnits)
		}
		if c := s.CorePackage; c != nil {
			session.RawSetString("generation", lua.LString(strconv.FormatUint(c.Generation, 10)))
			session.RawSetString("package_id", lua.LString(c.PackageID))
			session.RawSetString("expansion_id", lua.LString(expansionID))
		}
		out.RawSetString("session", session)
	}
	return out
}

func hardwareSetupAction(L *lua.LState, kind ActionKind) Action {
	opts := L.CheckTable(1)
	game, coreID, pkg := optString(opts, "game_id"), optString(opts, "core_id"), optString(opts, "package_id")
	if game == "" || pkg == "" {
		L.ArgError(1, "game_id and package_id are required")
	}
	if kind == ActionHardwareTapes || kind == ActionHardwareMedia {
		if coreID == "" {
			L.ArgError(1, "core_id is required")
		}
		if _, ok := opts.RawGetString("expected_media_id").(lua.LString); !ok {
			L.ArgError(1, "expected_media_id is required")
		}
	}
	act := Action{Kind: kind, GameID: game, CoreID: coreID, PackageID: pkg, ExpectedMediaID: optString(opts, "expected_media_id")}
	if raw := opts.RawGetString("unit"); raw != lua.LNil {
		num, ok := raw.(lua.LNumber)
		if !ok || num < 0 || num > 255 || float64(uint8(num)) != float64(num) || !protocol.ValidMediaUnit(uint8(num)) {
			L.ArgError(1, "unit must be a valid media unit")
		}
		act.MediaUnit = uint8(num)
		act.HasMediaUnit = true
	}
	return act
}
