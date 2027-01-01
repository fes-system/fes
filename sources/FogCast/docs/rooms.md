# Rooms: scriptable menu screens for the tenfoot launcher

A room is a self-contained tenfoot screen with its own presentation and local
navigation. Built-in Home and Systems lead to the library and model-specific
setup pages. Independently installed rooms can provide curated collections,
maps or other presentations through the same sandboxed API.

The intended explore-and-play experience is specified in
[rooms-experience.md](rooms-experience.md). Logical actions map to common
pads in [rooms-controller-bindings.md](rooms-controller-bindings.md). This
page is the authoring and API guide.

The embedded [Sinclair ZX81 hardware workbench](../../../docs/hardware-rooms.md)
adds an illustrated view of host-owned setups, exact-package expansion
selection, and the existing live tape picker during play.

Rooms are Lua scripts plus data, run inside the launcher in a sandboxed
[gopher-lua](https://github.com/yuin/gopher-lua) VM (`ui/rooms`). A script
never touches the graphics device: each frame it records primitives into a
display list that the launcher replays through `gfx.Device`, so the same room
works on SDL3, the software rasterizer, the FC2D stream and linuxfb. Pointer
hit-testing reads the same display list.

## Installing and opening rooms

Rooms live one directory each under the rooms directory:

The directory precedence is `-rooms DIR`, `tenfoot.json` `rooms_dir`,
`FOGCAST_ROOMS`, then `<UserConfigDir>/FogCast/rooms` (next to
`tenfoot.json`). On a kit the default is `/media/fat/fogcast/state/FogCast/rooms`.

The built-in rooms (`ui/rooms/examples`, ids `example.*`) are always
listed. A user pack with the same id replaces an embedded one.

First-party source packs declare the same `example.*` ids as the built-in
rooms, so installing one updates that room instead of creating a second entry.
Use the already installed launcher binary, with the room source directory
available on the same machine:

```sh
fogcast-tenfoot room-install --rooms /path/to/rooms /path/to/home
```

To distribute one file instead of a source directory, export a validated pack:

```sh
fogcast-tenfoot room-export --output home.room.zip /path/to/home
fogcast-tenfoot room-install --rooms /path/to/rooms home.room.zip
```

The ZIP contains `room.toml`, Lua and assets directly at its root, without a
wrapper directory. Export validates through the ordinary installer and publishes
atomically; a failed export preserves an existing output. Unchanged source
bytes produce the same archive bytes. Install accepts either a directory or a
portable archive and uses the same installed revision and rollback format.
Archives are extracted privately before selection; links, duplicate/unsafe
paths, corrupt/truncated files, more than 2,048 entries, files over 16 MiB and
expanded contents over 64 MiB are rejected. Compressed input is capped at 72 MiB.
No archive permissions or executable bits are carried into the installed room.
Transfer the file to the launcher's machine before installing it; remote catalog
transport is separate from this local operation.

On a kit, omit `--rooms` to use its configured room directory. Reopen Rooms
and select Home (or the updated room) to trial the new Lua and artwork in the
running launcher. No Go compilation, agent restart, MENU build or OS rebuild
is needed. The current room stays pinned to its old snapshot until reopened.
To undo an update:

```sh
fogcast-tenfoot room-rollback --rooms /path/to/rooms example.home
```

Reopen the room again. The previous installed snapshot returns; rolling back
a first install reveals the built-in room. Invalid Lua is rejected before
selection, and a failed runtime trial restores the previous selection.
Built-in rooms remain the offline recovery defaults; refreshing those binary
snapshots is a software update, separate from normal room-pack delivery.

Open **Home** with **h** / **Home** on a keyboard, or **hold B** on a
gamepad (a shortcut, not the only Home route). Start and Home open
`home_room` as the root and clear the nested stack; if that root room is
already showing, Home stays there. When `home_room` is unset or cannot be
opened, the built-in GAMES / SYSTEMS Home (`example.home`) opens instead.
There is no room picker and no Settings row for the start screen. The old
`home` value in `tenfoot.json` is no longer read, and nothing in the product
opens the old Library grid: `-home` accepts only `rooms` (older kit images
still pass it), and FesOS opens Home even when its saved preferences say
`"home":"library"`. **GUIDE/o** opens the system menu as a tap.

`home_room` is a room id. Precedence is `-home-room`, then `tenfoot.json`
`home_room`, then `FOGCAST_HOME_ROOM`. The id must match the pack id
rule (`[a-z0-9][a-z0-9._-]{0,63}`). If the id is malformed, the pack is
missing or invalid, or the room cannot be created, the built-in Home is
opened. The id and reason are written to stderr and posted once per
start or Home attempt as `ui.home_room_fallback` (`room`, `reason`).
They are not shown on the TV. Back inside a nested room pops as usual.
Back at the home-room root keeps Home open, except on a failed root Home,
where Back or Confirm reopens a fresh Home (see Budgets). Back from any
other root room opens Home. While a session is
active, Home keeps the playing-view path and does not substitute
`home_room`.

In a room, **B/Esc** goes back (closes Details first, then the parent
room, then Home). Rooms cannot suppress **Back** or the **system menu**.
**Y/`i`** opens Details, **GUIDE/o** still opens
settings, and safe-area nudges still work. Direction, Confirm, and the
other face/shoulder buttons are delivered to the script unless the
launcher owns Confirm/Details for a published destination. Confirm on a
Ready game shows a FES launch overlay immediately; a second Confirm
does not POST again while that launch is in flight. Launch failure keeps
the selected location and offers Retry or Back to room. Pointer tap on
the compact selected-destination strip is Details (same path as Y / `i`)
when the destination is a game; it does not Confirm. After Stop (and any
required saving) the same room, selected location, and nested parent stack
return. A failed save stays on failed-save chrome and is not shown as a
successful completion. No essential room action is long-press-only or
chord-only; see
[rooms-controller-bindings.md](rooms-controller-bindings.md).

A room that fails to compile or errors at runtime shows a Go-drawn error
panel with the message; Back returns to Home. A room can never wedge
the launcher: each script call has a deadline, frames have an op cap, and
images have a pixel budget (see Budgets).

## Pack layout

```
mario-world/
  room.toml
  main.lua
  lib/paths.lua        -- require "lib.paths"
  assets/bg.png        -- image.load("assets/bg.png")
```

`room.toml` (unknown keys are rejected):

```toml
id = "my-collection"          # [a-z0-9][a-z0-9._-]{0,63}
title = "My collection"
author = "you"
description = "shown in the picker"
version = 1
main = "main.lua"           # default main.lua
icon = "assets/icon.png"    # optional
destination_panel = "strip" # optional: "strip" (default) or "none"

[theme]                     # optional overrides for room.theme
background = "#5c94fc"
accent = "#ffd300"
```

Paths are relative to the pack and may not escape it (`..` and absolute
paths are rejected). Source files are capped at 2 MiB, assets at 16 MiB.

`destination_panel` places the FES selected-destination panel. `strip` is
the compact strip along the bottom of the room. `none` draws
no FES panel and no FES footer line: the room draws all of its copy,
actions and footer hint (Home and the first-run setup screens). Confirm still uses
the published destination; a condition the player can act on (an
unreachable host, a launch error) is drawn at the left of the room's footer
band.

## Script lifecycle

Define any of these globals:

| callback | when |
| --- | --- |
| `load()` | once, after the file has run; start `library.*` queries here |
| `update(dt)` | every tick before `draw`; `dt` in seconds (clamped to 0.1) |
| `draw()` | every tick; the only place `gfx.*` drawing calls are allowed |
| `on_input(cmd) -> bool` | a command name (below); return `true` when consumed. `settings` and `home` are never delivered. A room can still offer Settings by publishing an allowlisted action destination (below). FES owns **Back** after overlays (Details / choice / launch); unconsumed `back` is not required for leave |
| `on_hover(id)` / `on_activate(id)` | pointer over / primary click on a region registered with `gfx.hit` |
| `on_text(str)` | characters typed on a physical keyboard while `room.text_input(true)` is on |
| `on_place(place)` | on the Home room, when LB/RB or a click on the top bar comes to its GAMES or SYSTEMS tab: `place` is `"games"` or `"systems"` |
| `on_resume()` | when the launcher returns to this room after a play session or a nested room (the room instance is suspended, not reloaded, while a nested room is open) |
| `on_resize(w, h)` | when the safe content box changes (safe-area nudge); `room.width`/`room.height` are already updated |
| `unload()` | when the room closes |

Command names: `up down left right select back stop search tab tab_prev
filter_prev filter_next sort favorite view_prev view_next view_picker
layout_cycle filters details`. While a room is focused, Y / North is Details
(the launcher opens the shared game-info panel) and is not delivered as
`search`. A selection with nothing to confirm (no destination, or an
`unresolved` one that is not Checking) gives the room Y as `details` first, and
the launcher acts only when `on_input` returns false; a room with
`room.modal(true)` gets Back and Y as `back` and `details`. Keyboard `i` is Details. A pointer tap on the compact destination
strip is the same Details path. `search` still arrives from `/` or `f`
when those keys are used. See [rooms-controller-bindings.md](rooms-controller-bindings.md).

## API

### `room`

`room.id`, `room.title`, `room.width`, `room.height` (logical pixels of the
safe content area; `0,0` is its top-left), `room.time` (seconds since
load), `room.reduced_motion` (boolean; the launcher reduced-motion
preference), `room.core_shown(core_id)` (true for every ID when Show all cores
is on; otherwise true for planned v1 and v2 cores and the nonempty core the
room was opened for, and false for an empty or other held-back ID),
`room.kit_name()` (the kit's name from Settings › About, empty when the
launcher is not a kit's own display), `room.hint(text)` (`text` with each button
word that opens a prompt (`A`, `B`, `X`, `Y`, `LB`, `RB`, `START`, `SELECT`,
`D-pad`, as in `"A Play   LB/RB Tab"`) drawn as the glyph on the pad in use, or on the last
one used while a keyboard or mouse is in use or that pad sleeps;
`retro.footer` applies it. When the player picks up another kind of pad,
`room.presented` turns false so the next draw paints again), `room.modal(open)` (true while the room shows a menu of its own: the launcher then delivers Back as `back` and Y as `details` to `on_input` instead of acting on them; call it with false when the menu closes), `room.text_input(on)` (true while the room takes typed text: a physical keyboard's characters reach `on_text` instead of acting as shortcuts, Backspace reaches `on_input` as `backspace` and Enter as `text_done`; the room draws its own field and on-screen keys), `room.core_presentations()` (the installed cores whose saved catalog entry has
a `presentation`, in its `order`: `id`, `label`, `family_id`, `family_label`,
`mark`, `model`, `media`, `disk`, `cassette`, `hint`, `drive`, `shelf`,
`adf` (true when its floppy drives take Amiga disks), `disc`
(true when its system's games are discs),
`maker`, `year`, `system`, `systems` (every system the core plays, its own
first), `origin`, `origin_name` (the project the core comes from, such as FES,
MiSTer or JTCORES, read from the catalog entry's source), `core_class`,
`icon` (the icon blob's digest when the entry names one) and `facts` as `{label, value}` rows; `stdlib/systems.lua` builds its families from
it), `room.core_name(core_id)` (the catalog label, else the core id), `room.setup` (first-run setup:
`step`, `steps` and `id` (`controllers`, `network`, `update`, `start`,
`folders` or `ready`) for a setup room, 0 and "" outside setup; `guided` when
Start chose Get me playing; `unfinished` after Skip setup and before Finish;
`skipped`, the step ids not done yet), `room.setup_status()` (what the
Network and Update steps show, read live: `network` (`connected`, `waiting`,
`down` or `none`) and `address`; `offline`; `static_address` (the kit can
take a static address); `storage` (`checking`,
`growing`, `full`, `later`, `restart`, `failed` or `unknown`) and
`storage_text`; `channel`; `kit_software`, `os_image` and `cores`, each
`checking`, `current`, `available`, `pending`, `staged`, `busy`, `failed` or
`none`, with a `_text` line; `next` (`kit-software`, `os-image`, `restart`,
`cores`, `check`, `wait`, or "" when up to date) and `next_label`, what
`setup_update` does next; `note`, its last outcome. An empty table outside
setup),
`room.pads()` (the kit's attached pads, players first, and a number that
changes whenever a pad attaches, leaves, presses or releases a button, or has
its profile saved; each row has `player` (0 for a menu-only pad), `name`,
`family` (`xbox`, `playstation`, `nintendo` or `generic`), `recognised`,
`bluetooth`, `swap_ab`, `mapped`, `glyphs` (the pad's prompt glyph for
`south`, `east`, `west`, `north`, `l`, `r`, `select`, `start` and `dpad`),
`sends` (what FES reads from each of those buttons, such as `"A"`) and
`pressed` (a set of the held controls, with `up`, `down`, `left` and `right`
for the D-pad); empty off the kit),
`room.release_only` (true unless Show all cores is on), `room.overlay`
(boolean; true while the room is drawn over a
running machine on the kit's HDMI session plane with launcher focus, false
on host windows; a room that reads it can clear translucently so the machine
stays visible, and must include it in any reused-picture key), `room.theme`
(hex strings: `background`, `accent`, `highlight`,
`flash`, `label`, `label_bar`, `status`, `header`, `header_bar`,
`footer_bar`, `cover_frame`; also `background_end` and `highlight_end`,
the far ends of the background gradient and selection bar, which equal
`background` and `highlight` in a flat theme; `bevel_light` and
`bevel_dark`, the edges of raised panels; `title_face` and `body_face`, the
face names for titles and body text; and `classes`, a table of accent
colours by core class: `computers`, `consoles`, `handhelds`, `arcade`,
`utilities`; `on_<surface>` and `dim_on_<surface>` for the surfaces
`background`, `surface`, `raised`, `highlight`, `label_bar`, `header_bar`
and `footer_bar`: the theme's own colour that reads on that surface at WCAG
contrast 4.5, and its secondary colour at 3, falling back to the main one),
and `room.ink(color, surface[, dim])`: `color` when it reaches that contrast
on `surface` (one of those names, a `#hex` colour, or a list of them for text
that spans several, such as a band of a gradient), else the theme colour that
reads best on all of them. A room that draws one layout in every theme passes its text
colours through it, as stdlib `retro` does with `retro.text`'s `on` and
`dim` options; Home, Game info, the system view, and the first-run setup
rooms (`example.setup-controllers`, `example.setup-network`,
`example.setup-update`, `example.setup-start`, `example.setup-folders`,
`example.setup-ready`) do, and tests check their text in every built-in
theme.

### `gfx` (inside `draw` only, except `measure`)

Colours are `"#rgb"`, `"#rrggbb"`, `"#rrggbbaa"` or `{r, g, b[, a]}` in 0..255,
with straight (not premultiplied) alpha. A translucent clear, or a fill under
`gfx.blend("none")`, stores its premultiplied form. Over the kit's session
plane that is what lets the running machine show through.

| call | effect |
| --- | --- |
| `gfx.clear(color)` | background for this frame |
| `gfx.rect(x, y, w, h, color)` | filled rectangle |
| `gfx.rects(list, color)` | one filled rectangle in `color` for each `x, y, w, h` in the flat `list` `{x1, y1, w1, h1, x2, ...}`: the ops of a `gfx.rect` call per rectangle, in one call |
| `gfx.image(img, x, y[, w, h[, sx, sy, sw, sh]])` | blit an `image` handle (skipped until `img.ready`) |
| `gfx.bevel(x, y, w, h, fill, light, dark[, edge=1])` | raised panel: `fill` inside, `edge`-wide `light` lines along the top and left and `dark` along the bottom and right; swap `light` and `dark` for a sunken panel. Five rect ops |
| `gfx.text(str, x, y[, {size=18, bold=false, face=, color=, max_w=0, align="left"}])` | text in an embedded UI face; `face` is `regular`, `bold`, `pixel` or `terminal` (`bold = true` is `face = "bold"`); `align` is `left`, `center` or `right` (relative to `x`, or within `max_w` when set) |
| `gfx.measure(str, size[, bold or face]) -> w, h` | text metrics |
| `gfx.clip(x, y, w, h)` / `gfx.unclip()` | push/pop a clip rectangle (rects and images are cropped) |
| `gfx.hit(id, x, y, w, h)` | register a pointer region; later regions win |
| `gfx.blend("alpha"|"none")` | blend mode for following fills |
| `gfx.paint(commands)` | record a whole frame in one call. Each command is `{"c", color}`, `{"r", x, y, w, h, color}`, `{"t", text, x, y, size, color, max_w, bold or face, align}`, `{"i", image, x, y, w, h}` or `{"h", id, x, y, w, h}` |
| `gfx.extend(commands)` | append those commands to the frame already presented, after any drawing recorded earlier in this draw. A clear already recorded in this draw replaces the presented clear |
| `gfx.reuse()` | keep the frame already presented and return true. Returns false until one has been presented. Call it before other drawing |
| `gfx.segment(key, fn, ...)` | draw `fn(...)` as a run named `key`, or copy the run the presented frame drew under `key` without calling `fn`. Returns true when it copied |

`gfx.paint` records the frame in one call. Include a clear command (`{"c", color}`). `gfx.extend` copies the presented frame, keeps ops and hits already recorded in this draw after that copy, then appends its commands. A clear recorded before the call replaces the presented clear, and a clear inside the commands replaces that. A second `gfx.extend` in the same draw appends more commands and does not copy the presented frame again, so a picture can be filled in over several draws. A finished paint or extend that misses only the soft budget is still presented, and `room.presented` becomes true, so the next unchanged draw can call `gfx.reuse` and return. Eight consecutive slow paints still retire the room. A draw that does not paint, and misses the soft budget, keeps the previous frame and sets `room.presented` false. The 4× hard deadline still retires the room on that callback.

`gfx.segment` lets a draw redraw only the parts of a picture that changed.
The run is every op and hit region `fn` records, in order; a copy puts them
at the same place in the new frame, so hit order is what `fn` would give.
The key must name everything the run's pixels depend on apart from the room
size, such as focus and a data generation: Lua is not run to check. A run
is copied only from the frame on screen and only when the clip rectangles
and blend mode before it are the same. A resize, a frame that is not
presented (`room.presented` false) and a new room instance drop every run.
`gfx.reuse` keeps them, and `gfx.extend` keeps the presented frame's runs
and moves runs drawn earlier in that draw behind the copy. A run that
skipped an image still loading is not kept. A key may be drawn once per
frame, and runs do not nest. Inside `fn`, `gfx.clear`, `gfx.paint`,
`gfx.extend` and `gfx.reuse` raise an error: a copy holds only ops and hits.
A copy does not call `fn`, so `fn` must do nothing but draw: caches,
counters, image loads or `destination.set` inside it are skipped whenever
the run is copied. A key drawn earlier in a draw that then calls
`gfx.extend` must not also be in the presented frame, or `gfx.extend`
raises an error, which retires the room.

There are no lines, circles or rotation: the device has none. Draw paths as
chains of small rects (see `widgets.nodemap`).

### `image`

`image.load("assets/x.png") -> img` decodes a pack PNG/JPEG on a background
goroutine. `image.cover(game_id) -> img` asks the launcher for the catalog
cover. `image.core_icon(core_id, icon) -> img` decodes the icon an installed core's
catalog entry names, as the kit downloaded it when it recorded the core; pass
the row's `icon` digest so a changed icon gets a fresh handle. A core whose icon
is not stored yet gives a handle with `err` set, so draw its mark; asking again
after a few seconds retries, so an icon that finishes downloading appears. Handles
expose `ready`, `w`, `h`, `err`. Draw nothing until `ready`.
`image.gradient(w, h, top, bottom[, levels=8]) -> img` builds a `w`×`h`
vertical gradient synchronously: `levels` flat bands from `top` to `bottom`,
each blended into the next with a 4×4 ordered dither rather than a smooth
ramp. Build it at the logical size and let `gfx.image` scale it, so the dither
lands on whole screen pixels. Gradients are shared between rooms (at most
1280 on a side).

### `library` (asynchronous; callbacks run on a later tick)

| call | callback |
| --- | --- |
| `library.query({platform or platforms, core_ids, core_entry_kind, collection, q, sort, genre, year, region, hide_prerelease, hide_hacks, limit, home_family, count_only}, fn(games, err, transient, more))` | `games` is an array of game tables. The query returns matching catalog rows, including titles that are not ready. `platforms` is a list and keeps the games of any system in it. `core_ids` restricts results to prepared core-package entries with those core IDs; `core_entry_kind` (`machine` or `title`) to machine entries or titles of them. `transient` identifies retryable network or temporary host errors; `more` says rows remain beyond the limit. `home_family` performs bounded machine-first and title reads; each row's `core_entry_kind` identifies its source. Its titles leave out disks made on a shelf, which are listed on that shelf instead. If machine entries exceed the budget, it returns an error with `more` true. The returned function cancels an outstanding query. |
| `library.window({..., by_game}, fn(page, err, transient))` | `{games, total, offset, letter_offsets}` for one bounded slice (same filters as `query`, plus `offset`, `letter`, `around`, `favorites_only`, `played_only`). `around`, a game id, answers with the `limit`-sized page that holds that game (see `offset`), or the slice asked for when it is not listed. `by_game` returns one row per game across systems, each with `game_key`; a launcher without windowed queries answers with an error. `editions` lists each edition of a title as its own row instead of one row per title. With `platform = "arcade"` and `core_ids`, the slice holds only the games whose MRA names one of those cores, and `arcade_sets` lists `{title, file}` for each MAME zip a built-in MRA of those cores reads. `hidden_on`, a core id, leaves out the games known not to work on that core and those the player hid there; the page's `hidden` counts them and is nil from a host that can't hide games. `show_hidden` lists them too, each with its reason in `hidden_why`. |
| `library.set_hidden(game_id, core_id, on[, fn(ok, err)])` | hides one game in the lists of one core, or with `on` false keeps it there although FES knows that it doesn't work |
| `library.set_favorite(game_id, on[, fn(ok, err)])` | marks or clears one game as a favourite (the `favorites` collection) |
| `library.releases(game_key, fn(releases, err, transient))` | one game's releases across systems: the preferred edition per system, as game rows. A launcher that cannot group games answers with an error. |
| `library.platforms(fn(platforms, err))` | `{id, label, game_count, online, launchable, tags}` |
| `library.collections(fn(collections, err))` | `{id, name}` |
| `library.game(id, fn(game, err)[, {fresh = true}])` | one game. `fresh` always asks the host; only then can the row have `favorite_copy`, how it stands with the copy of a network share's favourite on the card (`ready`, `copying` with `favorite_copy_percent`, `waiting`, `no_space`, `failed`, or `""`). Otherwise a cached list row is returned immediately. When `variant_count` is greater than one and that row has no `variants`, the call loads the detail row so grouped editions are present. |
| `library.folders_state(fn(state, err))` | `{libraries, suggestions, scan}` when the launcher provides `FolderScanServices` (host-local launchers). |
| `library.save_folders(roots, fn(result, err))` | saves `{id, system, root}` rows and returns `{libraries}`; only the embedded `example.setup-folders` room can call it. Settings › Games folders saves through Tenfoot. |
| `library.start_scan(fn(scan, err))` | starts an async library scan and returns `{generation, running, started_at, completed_at, error, roots, by_system}`. |
| `library.scan_status(fn(scan, err))` | polls the current or most recent scan status. `listing` is set, with `listing_files` so far, while a games place is listed for the first time. |
| `library.games_folders(systems)` | opens Settings › Games folders on those systems (`{"gb", "gbc"}`) and resumes the room when it closes. |

Home-family response conversion runs in batches; the callback still receives
one complete result. With `home_family` and `count_only` set, the worker
returns the number of matching titles, each edition counted, in place of the
array.
Home and setup use this form. Machine readiness comes from `hardware.computers` independently.

Game tables: `id, title, system, game_key, core_id, package_id, media_id, media_role, genre, year, region, state, series,
launchable, launch_block, favorite, play_count, last_played_at,
played, completed, collections, variant_count, expansion_id, expansion_ready,
slot_expansions, variants`. `core_id` is set for an installed core-package
row, along with that entry's `package_id` and, when the entry saved media,
`media_id` and `media_role`. `variant_count` is the grouped edition count. `variants` lists those
editions as sibling rows. `expansion_id` and `slot_expansions` (`slot`,
`expansion_id`, `ready`) are the composition the library already stored.
`played` is FES recorded play activity
(`play_count` or `last_played_at`). `completed` is an explicit completion
record only and is false today (no household completion store). Returning
from a launch is not Completed. Game ids are derived from library path and title, so resolve
titles by search (`q`) at load rather than hard-coding ids; `pong` and core
entries are the stable exceptions.

Platform `tags` classify hardware (`cpu:z80`, `vdp:tms9918-family`,
`handheld`, ...) from `systems/table.go`; they also appear in
`GET /api/v1/platforms`.

### `destination`

The selected location the launcher uses for the compact info panel, Confirm,
and Details. Loading results must not move the player’s selection; publish
the current destination after a match lands, without moving focus. Built-in
Home publishes its selected game or family and draws its own copy;
installed authored rooms can use the compact destination panel.

`destination.set{kind, label, system, game_id, room_id, action, package_id,
core_id, launchable, block, needs, inputs, query, platform, matches,
resolving, missing, pending, status, explain, models, details, kicker, note,
note_by}` publishes one location. `kicker` is a short line above the title
("Continue").
On a `game`, `core_id` is the core the player chose for a scanned file: Play
tries it first, then the other installed cores of the game's system.
`inputs` lists required input devices (`keyboard`, `mouse`; anything else
is ignored) so FES can say so before Play. A pad is not listed: its
presence does not establish a mapping. With `resolving=true`, `status`
replaces the generic Checking sentence (for example "Looking for this
kit's machines…"); Confirm still waits.
`kind` is `game`, `room`, `action`, `core`, `family`, or `unresolved`. Omit availability to
let the host classify `matches` into Checking / Missing / Needs a choice /
Unavailable / Ready. `resolving=true` is Checking. Unresolved without a
match probe is a non-game location (a platform row, an empty list): the
strip shows **Unresolved** and Confirm stays with the room. Republishing
`matches` does not overwrite host `play_count` or `last_played_at` on
catalog rows the room already cached.

`kind = "action"` is a launcher-internal operation, not a shell command.
The allowlisted ids are `settings`, `controllers` (Settings › Controllers,
whose Back returns to the room), `games_folders` (Settings › Games folders on
host-local launchers, returning to the room on close), the first-run setup moves
`setup_continue`, `setup_back`, `setup_skip`, `setup_finish` and
`setup_resume`, the Controllers step's `setup_swap_ab` (Swap A / B on
the first listed pad, Player 1's when attached), the Network step's
`setup_offline` and `setup_static` (Settings › Network, to type a static
address; Back returns to the step), the Update step's `setup_update` (the next update) and
`setup_channel` (Stable or Nightly), and the Start step's `setup_guided` and
`setup_manual` (see Built-in rooms):

```lua
destination.set{ kind = "action", action = "settings", label = "Settings" }
```

Rooms are dynamic Lua, so the check runs on every `destination.set`
call; that API boundary is the validation. A missing id, or any id
outside the allowlist, raises a Lua error (`destination.set: unknown launcher
action "..."` or `destination.set: launcher action required`) and is not
stored. The room's existing error panel shows it. An accepted action is
Ready. The host may still refuse it at Confirm — Settings does not open
while a session is active or launching, a stop is in progress, the GPU
is parked, or a development load is running — and then shows a short
status instead of doing nothing. Confirm runs the action. Details
(Y / `i`, or a pointer tap on the compact strip) shows the status line
and does not run it. `destination.get()` keeps `action` as the panel
copy and reports the id as `launcher_action`. There is no `rooms.action`
call.

`kind = "family"` is a computer family on Home. Confirm opens `room_id`,
the family's system view, on `core_id` and `game_id` (both optional; a
present `core_id` must be a safe token), where the model is chosen:

```lua
destination.set{
  kind = "family",
  label = "Sinclair ZX81",
  room_id = "example.core",
  core_id = "fes.zx81",
  game_id = machine.game_id,
  availability = "ready",   -- "checking", "ready" or "unavailable"
  status = "38 games",      -- the headline
  explain = "Open it to choose a model and a game.",
  models = "4 models: ZX81, ZX80, TS1000, TS1500",
  needs = "",               -- "firmware" describes a missing firmware need
  details = { "ZX81: Ready", "ZX80: Needs firmware" },
}
```

Checking waits on Confirm; every other state opens that room, where a
missing firmware is added.

`kind = "core"` is an installed package on this kit, not a library row:

```lua
destination.set{
  kind = "core",
  package_id = row.package_id,
  core_id = row.core_id,
  label = row.name,
  launchable = row.launchable,
  block = row.block,
  needs = row.needs,
  inputs = row.inputs,
}
```

`package_id` is required and must be a lowercase SHA-256 hex id. A missing
or unsafe id raises a Lua error and is not stored. An unknown `kind` is
still dropped. `core_id`, when set, must be a safe token (`fes.pong`).
A non-empty `block`, or `launchable = false`, does not launch; the block
line is the status ("Needs a cartridge", "Needs firmware"). Details (Y / `i`,
or A on a blocked core) shows that status. A core selection is resolved into a host library entry and launched
through the normal host session. A remembered package not yet listed is
Checking while inventory warms; a held lease is reported as unavailable.
Tenfoot connects the inventory socket when started with `-gfx menu-display`.

`destination.classify(games, {q=})` returns that result without changing
focus. `matches` is the viable play rows when any can play. `candidates`
is the full set: a blocked sibling stays Unavailable with its `reason`
and is not a choice. Rooms that keep the classify result should publish
`candidates` so a refresh can reclassify a sibling
that becomes viable. `destination.play_history(game_or_facts)`
returns `{played, completed, line}` from play facts; `completed` is true
only when the facts include an explicit completion record. Published
destinations expose the same `played` / `completed` / `history` fields.
`destination.get()` / `destination.clear()`.

Confirm never silently no-ops: Ready plays, a room destination enters,
and an allowlisted action runs or explains why it cannot. Needs a choice
opens an edition list unless a household edition preference
is saved for that query and platform, Missing says to add the game to a
games folder in Settings, Checking and Unavailable show honest copy (Unavailable also opens Details). Confirm
during Checking is acknowledged ("Still checking. It opens as soon as that is
done.") and kept for that item: once the item is checked, the launcher carries
it out. It is dropped if another item is selected, anything else is pressed or
30 seconds pass, so it can't start something the player has not seen.

What a press leaves in the status line is also shown in a bar above the footer
of a room with `destination_panel = "none"`, until the next press or for 8
seconds. A select that the room does not handle (`on_input` returns false)
on a destination with nothing to confirm shows that destination's `status`.
A room's own legend names only the buttons that do something where the focus
is. A kit
lease held by another session is applied to each candidate before viable
choices are counted. A lone leased option is Unavailable
with the copy "In use" / "Someone else is playing on this machine. You can play
when they're done." (or "{name} is playing {title}" when a friendly name
exists). There is no take-over option. (The "executor in use" wording is
only for logs and host diagnostics.) Confirm explains and does not launch
or take that lease. The shell that already holds the grant, including after
Soft-stop, stays Ready. A saved
preference that still matches makes Confirm Play and Details open the shared
game panel; a stale preference still forces a choice. Details
(Y / `i`, or a pointer tap on the compact strip) opens the shared
game-info panel with Play as primary; a room `note` is attributed as
“Note from <author>”. Strip taps do not steal Direction, Confirm, Back, or
the system menu. Esc/B closes Details and
keeps the room. Played vs Completed copy on the compact panel and Details
comes from `destination.play_history` / `ClassifyHistory`; returning from
a launch is not Completed.

### `kit` (only when a local-control client is injected)

On a host launcher `kit` is nil. When the launcher injects a client,
`kit.cores(function(rows, err) end)` lists installed cores on a later tick;
`kit.cores({core_ids = {...}}, fn)` lists only those cores.
Each row is `{package_id, core_id, name, abi, needs, launchable, cartridge, block, inputs}`;
`cartridge` is true for a package that starts a game from its games folder (a
cartridge image, tape, disk or disc);
`abi` is the package's ABI id (`fes.computer`, `fes.application`).
Planned v1 and v2 cores, including PC/XT and PC 386, are shown by default.
Show all cores adds held-back cores; a room also retains the core it was opened
for. `hardware.read` machines and computers, and the `systems` stdlib table,
follow the same rule. Visibility does not change a core's quality tier.
`name` is the core's catalog label, or the supplied manifest name for a core
with no saved catalog entry. Home gives each `fes.computer` row with no catalog
`presentation` a bare `systems` row and family of its own (`systems.add_bare`),
and `systems.refresh()` rebuilds the tables in place when Home reloads. The local-control protocol retains raw
metadata; this is the room presentation adapter. `needs` is `none`, `media`, `firmware`, `parts`
or `unsupported`. `block` is empty when `launchable` is true. `inputs` lists
`keyboard` when the package requires `fes.keyboard.hid`, or when it requires
plain `fes.keyboard` 1.0 together with `fes.video.session-display` 1.0 and
has no cartridge ROM. That pair is the ZX81 bring-up computer. The same
matrix on Master System, SG-1000 and the earlier ColecoVision package is the
joystick and is not listed. `mouse` is a required `fes.mouse*` interface.
An older agent omits `inputs`.

### `session`, `rooms`, `store`, `log`

- `session.launch(game_id)` launches through the ordinary host path (the
  same admission rules as the library). The optional
  `session.launch(game_id, package_id, expected_package_id)` first saves that
  package for the entry with compare-and-swap, then launches it; the host still
  checks package, media and persistence compatibility. `session.state()` is the current
  host session state.
- `session.launch_cartridge(game_id, core_id)` starts a scanned cartridge
  (a library row with `kit_cartridge`) on that installed kit core, which must
  boot one cartridge image (`kit.cores` `cartridge`) and play the game's
  system. The kit host prepares the entry; elsewhere it does nothing but say why.
  A third argument, one of the core's `machine_models` (`{value, label}`), is
  the model of a family core to start it on.
- `session.stop(snapshot.session)` requests the ordinary Stop/save path;
  `session.open_tape(snapshot.session)`
  opens the live tape or disk picker only for an eligible active session.
  A Commodore 64 session uses it for the 1541 `.d64` unit.
  `session.resume()` returns from a room to the running session. They never
  replace a live tape swap with a launch. Both carry the exact observed play
  identity, so a stale room cannot act on another foreground play. The
  launcher rejects Launch while
  a session is active. A script must explain Stop's memory consequences.
- `rooms.home()` opens the home room when `home_room` is valid, and
  otherwise the built-in Home. In a room visited during play,
  Back returns to the playing view without stopping it. The visible Hardware
  room button, physical keyboard Home and controller Select/View (held for a
  second on a kit) return to the active system workbench (or the Sinclair specialist workbench).
  Held computer keys are released before menu input.
- `rooms.place(id)` opens one of the launcher's places on the top bar:
  `"games"` or `"systems"` (Home, on that tab), `"catalog"` (Get More) or
  `"settings"`. Get More and Settings open over Home, so Back returns there.
- `rooms.open(id, {game_id=..., core_id=...})` opens a nested room (Back returns
  here and calls `on_resume`). The optional selection is exposed as
  `room.initial_game_id` and `room.initial_core_id`. `room.initial_model` is
  true when a family destination set with `model = true` opened the room: it is
  for that core, not for its family. `rooms.back()` and
  `rooms.list()` navigate or list rooms.
- `store.get(key[, default])` / `store.set(key, value)` persist strings,
  numbers, booleans and plain tables per room in
  `<config>/FogCast/rooms/<id>.state.json`. On a kit, config is
  `/media/fat/fogcast/state` (`XDG_CONFIG_HOME`, or that directory when
  `HOME` cannot hold a config directory). A config directory that already
  holds readable state or a room pack is still loaded when it is read-only.
  A failed write is logged once and the room keeps running.

### `hardware` (optional host services)

`hardware.read(function(snapshot, err) ... end)` asynchronously returns
`machines` and `session`, plus `session_error` when the running state is
unavailable. `expansion_selection` is present when the host advertises
whether this listener accepts the single-entry next-start save. It is
separate from socket and card readiness. False means inspect only. An
omitted field is an older host: a paired kit projects false, and an
unpaired host keeps the existing save. Machines expose `game_id`, `title`, `core_id`, `package_id`,
`package_ready`, `firmware_ready`, `ready`, `unavailable_reason`,
`draft_expansion_id`, `socket = {id, label, supported}`, and
`choices = {{expansion_id, label, description, ready, unavailable_reason}}`.
The `machines` projection contains Sinclair specialist setups. The separate
`computers` list contains prepared playable core entries for Home, with
`game_id`, `title`, `core_id`, `package_id`, `ready`, and `unavailable_reason`.
Session fields are
`id`, `game_id`, `state`, `target`, `target_id`, `flight_id`, `package_id`,
`expansion_id`, `generation` (a decimal string preserving all 64 bits),
`hardware_known`, `tape_available`, and `removable_available`. The last three
prevent a missing receipt from being mistaken for an empty connector or a
supported tape or disk path. `removable_available` is true for a running
package that reports a supported unit, including a Commodore 64 `.d64`.
`hardware_known` requires the kit's receipt for this load: a composition
naming the active package (its `expansion_id` is the fitted card), or
`core_package.expansion_socket = "empty"`, which the agent reports when a
package with an optional rear socket loaded with no composition, slot or
parts receipt. The runtime refuses a load whose echoed composition differs
from the staged one, so the load had none; for a ZX81 RomInit load this
rests on the host staging none, as a composed receipt does. `expansion_id`
is then empty.
A missing or mismatched receipt, including from an agent that predates
`expansion_socket`, reads "Machine running · setup unavailable" while that
machine is current. The saved Next start setup is never used instead.

`hardware.select_expansion({game_id=..., package_id=...,
expected_expansion_id=..., expansion_id=...}, function(selection, err) ... end)`
saves through the existing host API. Both expansion fields are required;
empty strings explicitly mean an empty connector. The callback receives
`{game_id, expansion_id}` on success. Read again after success or failure,
and never replay an ambiguous mutation automatically. One hardware read and
one save may be outstanding per room. Unsupported launchers report an error
to the callback instead of failing the room.

`hardware.setup({core_id=...})` opens guided installed-package setup for a
system. With no argument it opens the Sinclair family selector.
`hardware.open_media({game_id=..., core_id=..., package_id=...,
expected_media_id=...})` opens the next-start picker for the exact displayed
entry. An empty expected media ID is explicit. The native picker reads the
package's media capabilities and saves with compare-and-swap. A file named
as one disk of a set, such as "Game (Disk 2 of 3).d64", brings every disk of
that set in its folder: disk 1 becomes the next-start disk and the rest follow
it ([disk sets](core-package-library.md#disk-sets)).
`hardware.add_disk({game_id=..., core_id=..., package_id=..., unit=...,
expected_media_id=...})` opens the same picker to add one file after the
game's last disk in that slot's drive (`unit` defaults to the primary slot).
`hardware.open_media({game_id=..., core_id=..., package_id=..., unit=...,
expected_media_id=...})` opens the next-start media picker for that slot.
`hardware.open_disks({core_id=..., package_id=...})` opens the family's disk
shelf: the disks made here and the game disks with saved changes. The package
is the installed one a new disk is made for. It may be opened during play;
the host refuses changes that need the computer stopped.
`hardware.core_settings({core_id=..., game_id=..., title=...})` opens Settings ›
Core settings on that core, with the title chosen in the room, and comes back to
the room. `hardware.has_settings(core_id)` reports a core that has any.

`hardware.open_expansions({game_id=..., core_id=..., package_id=...})` opens
manifest-derived sockets and exact-package cards. Importing and fitting are
separate actions. These setup actions require an idle machine; live media uses
`session.open_tape(snapshot.session [, unit])` (omitting `unit` opens the
slot list on multi-unit cores, or directly opens the sole slot) and its
observed session binding.
`session.change_disk(snapshot.session, media_id, media_name [, unit])` puts one
library medium in the running machine's drive through the live media change,
by its media ID and the file name it was imported under: the core screen's Next
disk. A PC or Amiga floppy drive takes it through the floppy insert instead,
with the game's saved changes to that disk. The session's `media_names` table maps unit number to the last confirmed
basename put in during play (and `media_name` continues to report unit 0);
`media_units` lists the running core's live-changeable `{unit, interface, state,
label, media_id?}` slots, where `media_id` is the library disk in a drive that
keeps its changes. Game rows carry `media` as a list of `{unit, role, media_id,
name, more}` slots, where `more` lists `{media_id, media_name}` for disks 2 to N
in that slot.
`hardware.firmware_info({core_id=..., family_id=..., family_label=...,
core_ids={...}, first_use=...})` asks for a family's firmware card
([bundled firmware](../../../docs/bundled-firmware.md#the-first-use-card)).
With `first_use = true` it is a standing request, not an action: the room
keeps only the latest one and the launcher shows the card only if the family
has not been continued past. Without it, the card always opens.

Keep configuration out of `store`: it is presentation state, not the host
catalogue. Room code may display compatibility results but must not infer
them from labels, art or hardware family names.
- `log(...)` / `print(...)` write to stderr and the debug HUD.

`require "name"` loads `stdlib` modules first, then `name` with dots as
directory separators inside the pack (`require "lib.paths"` →
`lib/paths.lua`). `os`, `io`, `debug`, `package`, `dofile`, `loadfile`,
`load`, `loadstring` and `string.dump` are not available.

## Standard library (Lua, embedded)

| module | purpose |
| --- | --- |
| `systems` | Registered model labels and family navigation (`families`, `family_by_core`); package manifests determine admission |
| `families` | Home and first-run setup's shared computer order and readiness (`list`, `load(on_change)`, `reload`, `settled`, `state`, `tile`, `games`, `details`, `publish`, `on_kit`) plus shared art, colours and header (`grounds`, `hash`, `ground`, `mark`, `plain_mark`, `chip`, `outline`) |
| `play_on` | One game's Play-on list: `load(game_key, fn(rows, err))` pairs each release from `library.releases` with the installed cores that run it (rows `{game, core_id, system, label, model, origin, origin_name, port, ready, word}`, FES native before ports; a game with a scanned cartridge waits for `kit.cores`); `default(rows)` is the row to pre-select (last core picked for the last system picked, else a Ready core remembered for another listed system, else the first Ready row); `pick(row)` remembers a pick in the room's store; a room that keeps rows on show calls `update()` from its own `update()` and loads them again when it returns true (the kit's cartridge cores changed), and `expire()` when the installed cores may have |
| `retro` | The 2× pixel-grid drawing kit for the late-90s look. `grid()` is `{scale, w, h, ox, oy}`: a logical grid of at least 512×300 (640×360 at 1280×720, 512×300 at 1024×600) scaled by one integer. Every call takes that grid and logical coordinates: `rect`, `bevel(g, x, y, w, h[, {fill, light, dark, inset}])`, `text(g, str, x, y[, {size=8, face, title, color, max_w, align}])` (size 8 is the pixel face's design size and half the terminal face's, so both land on whole pixels; `title = true` uses `room.theme.title_face`, otherwise `body_face`), `measure` (remembered per face, size and text), `fit` (cut with "..." to a width), `wrap` (lines within a width; a word wider than it is cut), `background` (the theme's dithered gradient), `select_bar` (highlight to highlight_end), `focus` (2-px frame and a ▶ that blinks unless `room.reduced_motion`), `boxart(g, x, y, w, h, {title, mark, class})` (generated cover for a title without one: class-coloured dithered body, system mark band, title in the pixel face), `cover_art()` (core id → class and mark; build it on load and `on_resume`, not per frame), `cover(g, game, x, y, w, h, art)` (the game's cover image when loaded, else `boxart` in its core's class colour), `hit` (`gfx.hit` in logical pixels), `footer(g, legend)` (the bottom legend bar) `top_bar(g, here, routes, opts)` draws the launcher's top bar, `places()` lists its places and `step_place(here, delta)` names the next one for LB/RB. |
| `setup` | First-run setup chrome on the `retro` grid: `grid`, `frame` (clear, background, header with the step tabs, footer legend and kit name; `chrome` is the same without the clear, for a `gfx.segment` run), `prepare` (measure the tabs and buttons ahead of a draw), `title`, `panel`, `wrap` (remembered), `text`, `buttons`, `chip`, `mark`, `kit_name` |
| `widgets.core_screen` | The system view for one machine: model row, machine card, drive, games and a Y menu. Call the returned function; the machine comes from `room.initial_core_id` |
| `widgets.system_workbench` | Shared system workbench; call the returned function with an optional fixed `core_id` |
| `widgets.list` | focusable scrolling rows: `new{x,y,w,h,row_h,items,id}`, `input(cmd)`, `selected()`, `set_items`, `on_hover/on_activate(id)`, `draw{label=, background=, focus_color=}` |
| `widgets.grid` | cover/icon grid with the library's focus rules: `new{x,y,w,h,cell_w,cell_h,gap,items,id}`, same methods, `draw{cover=fn(item), label=fn(item), plate=, hide_labels=}` |
| `widgets.nodemap` | overworld graph: `new{nodes={{id,x,y,label,icon,played,done,color}}, edges={{a,b}}, radius}`, d-pad follows edges (falls back to the nearest node in that direction), `focused()`, `draw{edge_color, node_color, played_color, done_color, focus_color, path_width, labels_focused_only}`. `played` is recorded play; `done` is Completed only. Edges are navigation, not unlock gates |
| `util.color` | `parse`, `rgba`, `with_alpha`, `mix`, `shade` |
| `util.ease` | easing curves, `pulse(time, period)`, `tween(from, to, duration)` |

Nodemap `edges` (the drawn paths between locations) express relationships
and navigation. They do not lock or unlock destinations. A path on the map
is not a gate unless the room script adds that mechanic itself. See
[rooms-experience.md](rooms-experience.md) §2.

## Built-in rooms (`ui/rooms/examples`)

The launcher ships two navigation screens, the system view and two internal setup
templates. Old demo rooms and the separate C64 wrapper are removed. Independently installed room
packs still use the same authoring, install, rollback and nested-room APIs.

| id | purpose |
| --- | --- |
| `example.home` | **GAMES / SYSTEMS Home** in the late-90s look (stdlib `retro`): the kit's default Home. `destination_panel = "none"`. GAMES: a Continue strip (recents), a filter rail (Search, All, Favourites, Recent, Computers, Consoles, Handhelds, Arcade, plus a bottom-pinned **Workbench** `local_shell` action when `room.has_local_shell` is true) and a cover shelf from `library.window{by_game = true}` with an info line (readiness word and one chip per system from stdlib `play_on`). A game with exactly one Ready release is published as that game, so Confirm plays it; any other is published unresolved and Confirm opens `example.game-info` on it. SYSTEMS: a class rail with counts and a wall of machine tiles (families from stdlib `families`, a tile per installed model once a family has two or more, consoles and arcades outside one) grouped by maker under headings; Up and Down move between rows, and when focus leaves the view the wall turns a page (the focused row lands at the top going down, at the bottom going up). Wall tiles and shelf covers are `gfx.segment` runs, so an unchanged tile or cover is copied rather than drawn; the shelf reads 60 games at a time and keeps three pages ready the way the player turns, so tiles and cursor turn together; a game not read yet is a blank tile that starts nothing. X (`sort`) on GAMES jumps the shelf to the next letter that has games ("#", then A to Z, wrapping) from the focused game's, using the page's `letter_offsets`. Search (Confirm on it, or Tab) takes text with `room.text_input` and `room.modal`: the search field replaces the Continue strip, on-screen keys (A to Z, 0 to 9, a few marks, SPACE, DELETE, DONE) cover the lower shelf, a keyboard types straight in, and the shelf reads `library.window{q = text}` after a 0.3 s pause; B deletes a character and, with none left, puts the keys away; DONE or Enter leaves focus on the results. A tile's top band names the project its cores come from (`origin_name`); when several do not fit it names the first with a `+`, other projects before FES. A tile is published as a family, so Confirm opens its core screen. LB/RB step through the top bar (`retro.top_bar`): GAMES, SYSTEMS, Get More with `room.has_catalog`, and Settings, wrapping; the last tab is stored and opens next time, and `on_place` shows the tab LB/RB came back to. Up from the top row reaches the bar's right end (Get More, Settings) too; Back at Home keeps Home open. While `room.setup.unfinished`, a Finish setup banner (`setup_resume`) takes the Continue slot. The footer's right end shows the kit name (`room.kit_name`). |
| `example.game-info` | Internal **Game info** opened by `example.home` with `rooms.open("example.game-info", {game_id = id})`; Back returns to Home. Cover, year, genre and series, and the Play-on list: each release paired with a core that runs it (stdlib `play_on`), FES native cores before ports, each with the project it comes from (`origin_name`) and its Ready word. The focused row is published as that game, with its core for a scanned file, so Confirm plays it there; focusing a row remembers it as the pick. X marks or clears the game as a favourite (`library.set_favorite`), shown as a FAVOURITE tag. |
| `example.core` | Internal **system view** for one machine, opened from Home's SYSTEMS wall for every family, ColecoVision and cores with no presentation included. `destination_panel = "none"`; retro look. The model row lists the family's models, then installed cores of a `system` those models play from other families (a core that is not FES's own is tagged with its `origin_name`); LB/RB step it. The machine card shows the mark, a badge with the core's `origin_name`, readiness and up to five facts over its buttons (Turn on for a computer; Set up, Games folders, Return to play and Stop when they apply). The right column has the drive row of a running machine with removable media (Confirm changes what is in it; Next disk while a set runs) and the games for the model, read 50 at a time from `library.window` as the list scrolls, so every title is listed; X jumps to the next letter; a game row starts that exact entry. A PC/XT title with no disk names the host's start disk (`start_disks`, the bundled FreeDOS disk) in its row. Y opens the menu: About (facts, origin and catalog credits), Firmware, Expansions for the ZX81 family (opens `example.hardware`), Your disks for the Atari ST and PC/XT, Choose a disk or tape for the focused entry's next start, Add a disk or tape to the focused game, Hide this game on this model (or Stop hiding it), and Show hidden games when some are hidden; Back or Y closes it (`room.modal`). An arcade core is a machine of its own: its view lists only the games it plays, and names the MAME zip it needs when it has none. |
| `example.system` | Internal **System setup** template for registered families and their hardware variants, including PC/XT and PC 386. Next system changes family; Variant chooses the model. Entry, edition, media and expansion selections keep exact core/package identities. Retro look with its own legend (`destination_panel = "none"`). |
| `example.setup-controllers` | **First-run setup, step 1, Controls** (#980): waits for a pad (Continue with keyboard; the keyboard and a mouse work without a step), then lists each pad with its player, connection, layout, and `Tested` badge (`tested` from `room.pads()`, #1348), lights the shown pad's held buttons, and offers Continue, Swap A / B (`setup_swap_ab`), Controller settings (`controllers`) and Skip setup (`setup_skip`). Bluetooth pads pair by holding their pairing button; the step says so. The footer names choose and back with Player 1's own printed glyphs (they follow Swap A / B and saved mappings). |
| `example.setup-network` | **First-run setup, step 2, Network**, opened only while the kit has no wired address: says what `room.setup_status()` sees (no cable, waiting for DHCP, connected) and offers Continue offline (`setup_offline`, which skips Update) and, on a kit whose host can set one, Set a static address (`setup_static`) until an address arrives, then Continue. |
| `example.setup-update` | **First-run setup, step 3, Update**: one line each for storage (grown by tenfoot as setup opens), kit software, the system image and what is installed, from `room.setup_status()`; the next update (`setup_update`, labelled by `next_label`), Continue, the lane (`setup_channel`, Stable or Nightly) and Back. |
| `example.setup-start` | **First-run setup, step 4, Start**: Get me playing (`setup_guided`, on to Games folders) or Set up myself (`setup_manual`, straight to Ready). |
| `example.setup-folders` | **First-run setup, guided path under Start** (#1346): shows one row per library system that an installed machine (other than utilities and machines without media) plays, from `systems.rows` (machines sharing a system share a row; configured and suggested systems first, then by maker), or, with no presentations, the systems the host's folders and suggestions name. Each row shows its configured folder or host suggestion; the list scrolls. It lets `X` skip a family or `Choose folders` (`games_folders`) open Settings › Games folders, saves chosen roots (`library.save_folders`), starts a scan (`library.start_scan`), polls `library.scan_status` (files checked, no percentages), and summarizes game and unrecognised counts. While scanning and on the results, Up and Down scroll the list. |
| `example.setup-ready` | **First-run setup, last step**: games found (while FES still looks for them, the games and files so far), machines ready to start and machines that need firmware files (with where to add them), then games per machine; Finish (`setup_finish`) or Back (`setup_back`, also B). |
| `example.hardware` | Internal **Sinclair setup** template with the rear-connector shelf and cassette controls for the ZX81. Retro look with its own legend (`destination_panel = "none"`). |
| `example.catalog` | **Get More** (Settings and Home's header route): the top bar (LB/RB step to SYSTEMS and Settings), CORES / ROOMS / THEMES / ACTIVITY tabs (Up, then Left/Right), core class filters, a list with a detail panel and its own legend, in the retro look. `destination_panel = "none"` and no destination, so Confirm and Y act in the room: install/apply/cancel and remove/cancel. Folder onboarding after a core install is a modal in the room. The chrome, tabs, rows, detail and footer are `gfx.segment` runs, and text is cut and wrapped a few items at a time while the picture on screen stays (`gfx.reuse`), so a DE10 stays inside the draw budget with a long list. |

Only Home, Systems and independently installed presentation rooms appear in the
room/default-start pickers. Setup templates open from Systems or the active
session and cannot be selected as a startup screen. A saved reference to a
removed room follows the normal missing-room fallback; no legacy alias is kept.

```sh
make build-fogcast-tenfoot
bin/fogcast-tenfoot -api http://127.0.0.1:8787
```

## Budgets

| limit | default |
| --- | --- |
| `load()` and the file body | 250 ms |
| `update` and `draw` per tick | 12 ms soft, 48 ms hard each |
| input / pointer / resume callbacks | 8 ms soft, 32 ms hard each |
| display-list ops per frame | 4096 (also hit regions) |
| decoded image pixels per room | 16 M |
| games per `library.query` | 2000 |

On Linux, recurring callbacks in the embedded rooms use the pinned thread's
CPU time for both limits. A wait that takes the callback past its hard wall
time target is logged with elapsed time and thread usage. A background
read of the pinned thread’s `wchan` at that target adds the kernel wait
function when available, so a storage wait can be distinguished from a
futex wait. The menu can still
pause during the wait. Installed and loose packs, loading, platforms without
thread CPU measurements and failed samples use wall time.

Exceeding a deadline or the op cap fails the room with a message naming the
budget; deadline errors also name the callback that missed it, such as
`draw callback`, `on_input callback` or `async library.query callback` (the API
whose result was being delivered). On Linux a hard deadline miss also lists
the load average, how busy the CPUs were and the three busiest processes over the
second or so before the miss; the launcher log has a longer list. A time
failure (a callback deadline, a callback that returned past its hard limit,
or retirement after consecutive soft overruns) is
`errors.Is(inst.Err(), rooms.ErrBudget)`; Lua, load, compile and API errors,
including the op cap, are not. During the first five seconds of launcher startup, Home and
first-run Welcome can retry `ErrBudget` failures up to three times. The
watchdog logs every failure. “Starting FES…” appears while a retry is
pending. Persistent failures show the normal error panel. Home also has a
backoff for later timeouts and shares its three attempts across both paths.
Script errors receive no automatic retries (see `docs/ARCHITECTURE.md`).
Budgets are `rooms.Budget` in Go and can be tuned by the launcher.

A time failure says where the time went, in two labelled parts that cover
different windows. On Linux, `script run` is the script run's wall time and,
over that run, the callback thread's CPU time, voluntary/involuntary switches,
major/minor page faults and the KiB it read from storage (`ru_inblock`,
counted by the kernel in 512-byte units). Faults and KiB read appear only when
non-zero. These come from one `clock_gettime` and one `getrusage` before and
after the script, plus a thread clock check when a built-in callback
runs long enough to reach its CPU limit.

The second part, `since step start` (or `since callback start` for a callback
outside a frame, such as `on_input`), runs from a baseline read before the
callback's elapsed time starts to just after it ends. A frame takes one
baseline that its callbacks share; the second read is taken only for a
callback whose timing is reported, after its elapsed time is measured, so
neither counts against a budget. Over that window it gives the thread's CPU
time and run-queue wait (`runnable`, when the kernel has
`/proc/thread-self/schedstat`), the Go GC cycles and GC stop-the-world time
across the process (only when non-zero), the longest Go scheduler wait of any
goroutine that ended in it (`Go sched wait`, from 1ms up), and the
`unaccounted` rest of the window: its wall time minus that thread CPU and
runnable (shown with `runnable`). GC stop-the-world is process-wide and can
overlap the thread's own CPU or run-queue time, so it is shown beside
`unaccounted` as context, not subtracted from it. If the callback ran on
another OS thread than the baseline read, the window says `thread changed`
and keeps only the process-wide fields. For example
`script run 235.61ms: thread cpu 3.11ms, 15 voluntary/2 involuntary switches,
41 major/380 minor faults, 480 KiB read; since step start 241.2ms: thread cpu
5.4ms, runnable 1.2ms, unaccounted 234.6ms`. Faults and KiB read point at
storage, GC at the Go runtime, runnable time at a CPU that was busy
elsewhere, and Go sched wait at goroutines waiting for a Go scheduler slot.

GC stop-the-world time is a close estimate, the runtime's GC pause CPU time
divided by GOMAXPROCS. The runtime does not scale the stopping phase of a
pause by GOMAXPROCS, so the estimate can be a little low. `Go sched wait` is process-wide, its value is the lower bound of
a histogram bucket, and the runtime records only about one goroutine wakeup
in eight, so its absence does not rule out a Go scheduler wait by the script itself.
Unaccounted time with voluntary switches and no faults, KiB read or GC beside
it means the thread slept for a reason this data cannot name: a Go
locked-thread handoff, a GC mark assist whose cycle ended outside the window,
or a lock.

## Testing rooms without a display

`ui/rooms` tests build packs in memory with `testing/fstest.MapFS` and drive
`Instance.Load/Step/Input`; `ui/tenfoot/room_test.go` runs a room against an
`httptest` host and asserts display-list replay with `gfx.NewRecorder()`. The
engine is pure Go, so `go test -race ./ui/rooms/ ./ui/tenfoot/` covers it
without SDL3.
