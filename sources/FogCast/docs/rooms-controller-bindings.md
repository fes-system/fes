# Room controller bindings

Maps the logical actions in [rooms-experience.md](rooms-experience.md) §3
onto the tip tenfoot / rooms input path. Button prompts should follow the
connected controller; this page is the physical table those prompts resolve
to.

**Present tense** describes `ui/tenfoot` on main tip (`input.go`,
`keyboard.go`, `sdl_keys.go` GUIDE, `room.go` delivery). Rows marked **proposed**
or **gap** are not current room behaviour.

Attract is not a common controller action. Decided policy (2026-09-19, PR
#271): default **off** while a room is the focused surface; a room author may
opt in, including a **custom attract**. When attract runs it must not steal
focus, move selection, or block Direction / Confirm / Details / Back /
System menu. Missing attract-in-room is consistent with default-off, not a
rooms-input regression. Policy text lives in `rooms-experience.md`.

---

## Rule: no essential-only long press or chord

These five actions are essential in a room:

| Action | Behaviour |
| --- | --- |
| Direction | Move within the room |
| Confirm | Perform the displayed primary action |
| Details | Open information and available actions for the selected game |
| Back | Close the current panel or return to the previous room |
| System menu | Open a FES-owned menu with a reliable route Home |

**No essential action may have a long press or button combination as its only
route.** Long-press and chord bindings that already exist on the sofa are
optional shortcuts (see below). Authors may style prompts; they must not
suppress Back or the system menu.

---

## Logical action ↔ tip command

SDL gamepads use a **positional** face-button layout (Xbox-style). FogCast
maps those positions after SDL normalization (`CommandFromButton`,
`commandFromSDLButton`). Kit evdev pads get the same positions from their SDL
GameControllerDB entry (`ui/controller`). A kit pad's saved profile remaps
buttons after that step (`ui/inputmap`); GUIDE / `CmdSettings` is never remapped.

| Logical action | Tenfoot command | Room `on_input` name | Tap / click route exists? |
| --- | --- | --- | --- |
| Direction | `CmdUp` `CmdDown` `CmdLeft` `CmdRight` | `up` `down` `left` `right` | Yes (d-pad, left stick, arrows) |
| Confirm | `CmdSelect` | `select` | Yes (South / Enter / primary click on a hit) |
| Details | `CmdDetails` (Y / North also treated as Details while a room is focused) | `details` | Yes (North / Y / Triangle / `NORTH`; keyboard `i`; pointer tap on the compact destination strip) |
| Back | `CmdBack` | `back` (unconsumed Back leaves the room) | Yes (East / Esc) |
| System menu | `CmdSettings` | not delivered (launcher owns it) | Yes (GUIDE / `o`) |

`CmdHome` is **not** an essential action. It is a shortcut to Home; the
essential route Home is **Back**, which walks up the room stack to Home.

While a room is focused, the launcher hold-gate is off for Confirm / Search /
Sort so those buttons fire on tap. Back still accepts an optional long-press
(Home / rooms picker) **in addition to** tap Back.

---

## Binding table (common pads)

PlayStation names below are the **SDL Western** layout (Cross = bottom =
South, Circle = right = East). On the kit, a player who confirms with Circle
can save the `swap-ab` preset for the pad ([kit launcher](kit-launcher.md)).
Nintendo pads are also positional: South is Nintendo B, East is Nintendo A —
the same preset makes Nintendo A Confirm.

| Logical action | Xbox-style | PlayStation-style | Generic SDL gamepad | Keyboard | Pointer |
| --- | --- | --- | --- | --- | --- |
| Direction | D-pad or left stick | D-pad or left stick | `DPAD_*` or left stick past the gate | Arrows; `W`/`A`/`D` (`S` is **Stop**, not Down) | Hover a room hit region |
| Confirm | **A** (bottom) | **Cross** (bottom) | `SOUTH` | Enter or Space | Primary click on a room hit region |
| Details | **Y** (North) | **Triangle** | `NORTH` | `i` | Compact selected-destination strip |
| Back | **B** | **Circle** | `EAST` | Esc or Backspace | **no room route** (overlays: click empty) |
| System menu | **Xbox / Guide** | **PS button** | `GUIDE` | `o` | **no pointer route** |

Left-stick samples use the existing sofa gate / hysteresis
(`CommandFromStickHeld`); they emit the same Direction commands as the d-pad.

### What rooms actually receive

`docs/rooms.md` lists the command names delivered to `on_input`. Face and
shoulder buttons that are not Back / Home / Settings are passed through:

| Physical (Xbox / SDL) | Command name in the room |
| --- | --- |
| A / South | `select` |
| B / East | `back` |
| X / West | `sort` |
| Y / North | `details` (launcher opens the shared game-info panel; not delivered as `search`). A selection with nothing to confirm (no destination, or an `unresolved` one that is not Checking) is offered to the room as `details` first (the system view opens its menu, Home opens Game info); while `room.modal(true)`, Y and Back go to the room |
| LB / RB | `filter_prev` / `filter_next` |
| Select / View / `BACK` | `layout_cycle` |
| Start / Menu | `quit` (launcher; not a room action) |
| Guide | settings overlay (not delivered). A room can publish an allowlisted Settings destination; that is not this button |
| hold B | Home (`CmdHome`; not delivered). Opens `home_room` when that pack can be opened; otherwise the rooms picker |

Home's family tiles open their system view; they do not launch a
core. X on Home's GAMES tab, and in a system view's games list, jumps to
the next letter. Search games in a system view's Y menu, or Confirm on the
search field over a long list, opens the on-screen keys; B there deletes, and
over the results it clears the search. Confirm on a game or a Continue title starts it. Up from Home's top row
reaches the header. In the v1 release scope, Settings is the only Home header
route and Back at the Home root keeps Home open. Show all cores adds the
Library and Systems routes. Library Down
from the bottom visible item row enters its Play/Details controls. Systems
Confirm launches and its Set up control opens the selected model's setup.
Independently installed rooms can publish game, library and nested-room
destinations through the same API.

---

## Long-press and chord shortcuts (not essential-only)

These are extra sofa routes. They must not be the only way to perform an
essential action.

| Shortcut | Binding | Result |
| --- | --- | --- |
| Home | hold East / B (≥450 ms), or `h` / Home | Open `home_room` as the root, or the built-in Home when it cannot be opened (`CmdHome`) |
| Library view list | hold South / A (library browse only; disabled in a room) | View picker |
| Favorite | hold North / Y (library browse only) | Toggle favorite |
| Filters | hold West / X (library browse only) | Filter overlay |
| Stop a live session | East / B, or `s`, while now-playing | Session Stop (not a room explore action) |
| Open or close the play menu | Guide or F12, or hold Select alone (1 s) on a pad without Guide | Back to game, change media, core settings and stop, over the running machine. A shorter Select, or one with another button, goes to the machine |
| Stop a kit session | hold Select + Start (1 s) on one pad | Stop the current host session and release its kit lease |

System menu (GUIDE / `o`) remains a tap. Settings includes a **Home** row:
Left/Right still chooses the start screen; Confirm goes Home now, so a
controller-only player can reach Home without holding B.

---

## Gaps / follow-ups (not fixed in this pass)

Cheap sofa/room input already matches Direction, Confirm, Back, Details,
and System menu on keyboard, a standard gamepad, and pointer Details on
the compact strip. The remaining gaps need a dedicated change, not a
binding drive-by:

1. **Details tap is wired (task #3 and the #273 follow-up).** North / Y /
   Triangle / `NORTH`, keyboard `i`, and a pointer tap on the compact
   selected-destination strip open the shared game-info panel while a room
   is focused. Strip taps do not steal Direction, Confirm, Back, or the
   system menu. Rooms that previously used Y as `search` (library hand-off)
   should use Tab instead.
2. **Pointer-only Back and System menu.** Room empty-space clicks are a
   no-op (so clicking the map does not leave). Overlay “click empty” Back
   does not apply inside an open room. No on-screen settings control.
3. **Pads without a GUIDE button** have no gamepad System menu. Keyboard
   `o` is the tap fallback. Start remains Quit. Kit Home
   (`example.home`) keeps Settings reachable as a header route: Up from the
   top row reaches it. Back at Home keeps the root room
   open. Other rooms still depend
   on GUIDE, `o`, or their own Settings destination.
   During a kit session, holding Select and Start on one pad for one second
   stops the session. F12 and Guide open the play menu; in a session it cannot be
   shown over they stop instead.
4. **A room script can consume `back` and swallow leave.** Experience rule:
   authors must not suppress Back. Launcher enforcement is task #10, not a
   remap.
5. **Attract-in-room** is policy, not a binding. Default off while a room is
   focused; do not re-open that decision here.

---

## Source

| Path | Role |
| --- | --- |
| `ui/tenfoot/input.go` | `CommandFromButton`, hold-gate, long-press map |
| `ui/tenfoot/keyboard.go` | `CommandFromKey` |
| `ui/tenfoot/sdl_keys.go` | `SDL_GAMEPAD_BUTTON_GUIDE` → `CmdSettings` |
| `ui/tenfoot/room.go`, `ui/tenfoot/room_actions.go` | room delivery; Home vs unconsumed Back |
| `ui/tenfoot/pointer.go` | compact destination strip hit → Details |
| `ui/tenfoot/hints.go` | affinity prompt words (A / B / GUIDE / Enter / Esc) |
| `ui/inputmap` | a kit pad's saved profile: the `swap-ab` preset and single-control bindings |
