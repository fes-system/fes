# Catalog and first-run

This is the practical guide to catalog v2, starter games, firmware from
the catalog, the Tenfoot first-run flow, and the room catalog API. It
records what the live tree wires up, and which catalog lists are still
empty. The catalog lists were checked on 26 December 2026.

Related: [What FES is today](what-fes-is-today.md),
[catalog spec](https://github.com/fes-system/fes-distribution/blob/main/config/catalog-v2/README.md),
[bundled firmware](bundled-firmware.md),
[ADR 0007](adr/0007-core-release-is-a-signed-catalog-entry.md),
[ADR 0014](adr/0014-firmware-from-the-catalog.md),
[first-boot plan](plans/v1-first-release-first-boot-setup.md),
[rooms](../sources/FogCast/docs/rooms.md).

## Catalog v2

The official catalog is publisher `org.fes.official`, served at
`https://catalog.fes-system.org/v2/{channel}`. Channels are `stable`,
`experimental` and `nightly`
([ADR 0009](adr/0009-release-channels-and-cadence.md)). Kits pin the
root key; nightly uses a delegated channel key
([ADR 0010](adr/0010-signing-key-hierarchy.md)).

Untested builds of single cores have their own publisher,
`org.fes.experimental`, at `https://catalog.fes-system.org/v2/experimental-cores`
([ADR 0017](adr/0017-experimental-cores-feed.md)). It is built into kits and
off until **Settings › Updates › Experimental cores** turns it on.

The current publisher spec is
[`config/catalog-v2/official.toml` in fes-distribution](https://github.com/fes-system/fes-distribution/blob/main/config/catalog-v2/official.toml).
fes no longer keeps a copy
([ADR 0015](adr/0015-fes-is-a-leaf-distribution-repository.md)).

The spec records, per core, only what a sealed `.fcore` does not carry:
`release_scope`, `standing`, `core_class`, licence and media hints.
`core_id`, version, platform, ABI and interfaces come from each archive
at publish time. Archives are staged beside the spec; they are not
committed.

Tenfoot shows a core by default when its saved catalog entry says `v1`
or `v2`, and any installed core that has an entry, until it is removed. Other
held-back cores appear only under Show all cores. A core with no catalog entry is
held back.

### What `official.toml` lists today

The spec currently contains `[[cores]]` rows only. There are no
`[[firmware]]`, `[[starter_games]]` or `[[os_images]]` tables. The nightly
catalog adds kit software and OS images when it is staged.

DE10-Nano rows (`fcore/de10_nano/…`):

| Core id | Label | Release scope | Standing |
| --- | --- | --- | --- |
| `fes.zx81` | ZX81 family | v1 | supported |
| `fes.spectrum` | ZX Spectrum family | v1 | experimental |
| `fes.atari-st` | Atari ST | v1 | experimental |
| `fes.c64` | Commodore 64 | v1 | experimental |
| `fes.pcxt-dos` | PC/XT | v2 | experimental |
| `fes.pc386` | PC 386 | v2 | experimental |
| `fes.pong` | Pong | held-back | supported |
| `fes.ramtest` | RAM Tester | held-back | supported |
| `fes.pc286` | PC 286 | held-back | experimental |

DE25-Nano rows (`platform = "de25_nano"`, `fcore/de25_nano/…`) repeat a
subset of those cores: `fes.zx81`, `fes.spectrum`, `fes.c64`,
`fes.atari-st`, `fes.pcxt-dos` and `fes.pc386`. `fes.pcp5` (v2) and the
held-back Amiga models have a DE25 row only. No Amiga package is published yet, so
no catalog lists it.

Absent from `official.toml` today:

- MiSTer ports. The nightly catalog takes a qualified port's row from
  the fork's `fes/port.toml` at the pin in
  [config/cores.toml](https://github.com/fes-system/fes-distribution/blob/main/config/cores.toml), never from this spec.
- `fes.menu`. MENU is factory display firmware, installed with the
  default image.

`config/core-library.toml` is the older v1 local catalog. Keep standing
in step with it until that catalog is retired.

## Starter games

[`scripts/starter_games.py`](../scripts/starter_games.py) stages the
catalog's starter games: Thwaite 0.03 and Concentration Room 0.02 for
the NES, both by Damian Yerrick under GPL-3.0-or-later. A publisher
lists each staged directory with `[[starter_games]] dir = "..."`.

The kit reader and installer are in the tree. Catalog v2 decodes
`starter_games`. Tenfoot's catalog manager can install a starter game
through `PUT /api/v1/library/starter-games/{id}`. **Pick your systems**
installs a ticked row together with its starter games when the catalog
lists them and the kit can put those games in its own folders
(`catalog.install_starter_game`).

`config/catalog-v2/official.toml` currently has no `[[starter_games]]`
entries, so a kit talking to that spec receives none.

## Firmware from the catalog

[ADR 0014](adr/0014-firmware-from-the-catalog.md) moves free firmware
and disks onto catalog entries so a kit fetches a core's firmware with
the core. Catalog v2 can list a `firmware` array. The index writes that
list only when it is not empty.

What is wired up:

- The publisher can pack a staged bundled-firmware directory as a
  `[[firmware]]` entry.
- Kits decode `firmware` on catalog v2.
- On a Linux kit, Tenfoot's catalog manager installs a core's firmware
  entries with the core through
  `PUT /api/v1/library/firmware/catalog/{id}`.
- A catalog object wins over a bundled one for the same core and ROM.
- [`scripts/bundled_firmware.py --catalog`](../scripts/bundled_firmware.py)
  stages the ZX81-family ROMs, FES XT BIOS and the 36 KiB
  [FES Open C64](https://github.com/fes-system/fes-c64/blob/main/cores/fes-c64/openrom/README.md) image.
  On a channel carrying that image, a C64 title with no saved firmware
  selection uses it by default. A separate [Field Notes 64](bundled-firmware.md#field-notes-64)
  disk can accompany the C64. On a writable package its disk shelf makes
  personal notebooks without changing the catalog copy. **Pick your systems**
  preselects the C64 when the catalog supplies its ROM. If the catalog
  offers only the notebook disk, setup still asks for the user's ROMs.

What is still pending:

- `config/catalog-v2/official.toml` has no `[[firmware]]` entries.
- ADR 0014: no catalog may list firmware until the kits that follow it
  run a reader, and publishing the first entries needs Deano's OK.
- Kit software still stages the bundled set
  ([bundled firmware](bundled-firmware.md)): Amstrad Spectrum 48K, 128K
  and +3 ROMs, EmuTOS 1.4, the PC/XT FreeDOS boot disk, and the free
  `TimGM6mb.sf2` General MIDI SoundFont for `fes.pc386`. Those objects
  stay until kits on every channel read the catalog's.
- The ZX81, ZX80, TS1000, TS1500 and C64 still need a user selection
  until their catalog defaults are published. The 48 KiB Pentagon image
  remains user-supplied.
- FesOS has no catalog firmware store and keeps its bundled files
  until it does.

The first-use firmware card still shows once per family. See
[bundled firmware](bundled-firmware.md#the-first-use-card).

## First-run setup as shipped

With no first-run marker in `tenfoot.json`, a rooms Home on the kit
opens setup instead (`App.SetFirstRun` in
`sources/FogCast/ui/tenfoot/setup.go`). Skip setup goes to Home, which
then offers to finish the skipped steps. An unfinished first run
reopens at the saved step after a restart.

The steps, in the order `setup.go` walks them:

| Step | Room | What happens |
| --- | --- | --- |
| Controllers | `example.setup-controllers` | Find the player's pad, try its buttons, swap A and B if needed. A keyboard works everywhere. A Bluetooth pad pairs when its pairing button is held. Skip setup is available here. |
| Network | `example.setup-network` | Shown only when the kit has no wired address. Continue appears once DHCP gives an address. Continue offline skips Update. When the host can set a static address, the step also offers **Set a static address**. |
| Update | `example.setup-update` | Shown only when setup is not offline. Setup grows the data partition to fill the card, then updates kit software, the system image, and installed cores. The lane button on this step switches Stable or Nightly. Experimental stays in Settings. |
| Start | `example.setup-start` | **Get me playing** walks the guided steps. **Set up myself** goes straight to Ready. |
| Games | `example.setup-folders` | Guided path. Three cards side by side, usable together. **From a computer or phone**: the games page as a QR code, its address and PIN, and the games that have arrived so far. **On a network share**: the file servers FES found and the shares already added; pick one, then a folder on it (a share that wants a name and password points at the games page's Network share tab, or Y opens on-screen keys). Shown only on a card that can open shares (`/dev/fuse`). **On a USB drive**: a plugged-in drive shows up by itself. One folder is picked even when it holds a folder per system: it becomes a games place (`library.add_place`), and FES finds the systems in it, scans them and picks up later changes by itself. When the player's folders sit side by side in one folder, a button offers to use all of that folder. The Found screen lists games per system, with Ready, Needs the core, or a Not sorted row; **Get the missing systems** goes on to Pick your systems, **Not now** (`setup_skip_systems`) goes past it. FES only reads chosen folders; it never moves, renames or creates files. |
| Pick your systems | `example.setup-systems` | Guided path, and only with a network. Lists catalog machines a family at a time. Each row says what it needs: nothing, a free system file the catalog brings, or the owner's own ROM files. When the library scan found games, each row shows its count, the systems with games come first, and only those that need no ROM of the owner's are ticked (with no games found, every system that needs no ROM is ticked). The games step can be left while FES still lists or scans the picked folder: the room then follows `library.places` and the scan, ticks a system once its folder is found, and ticks nothing before that. Ticked rows install together with their starter games when the catalog lists those games. Opening it refreshes the catalog, which also brings installed systems any free files listed since; their rows name the free files they hold, and a system still missing one can be installed again. |
| Ready | `example.setup-ready` | Summary of games, machines ready to start, machines that still need firmware files, and games per machine. Finish writes the first-run marker and opens Home. |

Network is optional for play: Continue offline keeps Home working with
what is on the card. Catalog systems need a network, so an offline kit
skips **Pick your systems**.

Games come before systems, so **Pick your systems** can tick the
systems of the games the scan found.

### Controllers and Bluetooth pairing

The Controllers room lists attached pads from `room.pads()`, lets the
player try buttons, and can swap A and B. Mapping a pad button by
button is Settings › Controllers.

While a setup room shows, setup keeps a Bluetooth pairing window open
(`setupPairingWindow`, 2 minutes, renewed below 1 minute remaining). A
pad, keyboard or mouse in pairing mode appears without a separate
pairing step. Settings over setup owns Bluetooth: its Pair and Stop
stay as the person left them.

### Network and static IP

The Network step appears only when the kit has no wired address. It
reports cable, DHCP wait, or a connected address from
`room.setup_status()`.

Settings › Network sets a static address as a trial the kit host undoes
unless Keep comes in time. The first-run Network step offers the same
action when the host can set a static address (`setup_static` opens
Settings › Network), and hides it when the host cannot.

### After Ready

Setup does not replace Settings. After Ready, the person uses Settings
for controllers, games folders, firmware, display, network (including
static IP), updates, and **Run setup again**. Get More and Systems
cover machines that **Set up myself** left for later.

## Room API

Rooms are sandboxed Lua screens. The authoring guide is
[FogCast rooms](../sources/FogCast/docs/rooms.md). First-run and Get
More use the catalog table the launcher injects as the global
`catalog` (`sources/FogCast/ui/rooms/api_catalog.go`):

| Call | Role |
| --- | --- |
| `catalog.snapshot([refresh,] fn)` | Sources, cores, rooms, themes, jobs and starter games. Each core row can carry `firmware_file` and the `firmware` objects the catalog serves for it, each with a `state` of `held` or `missing` after a refresh (empty when not known). |
| `catalog.install_core(source_id, core_id, fn)` | Queue a core install. The catalog manager also installs that core's catalog firmware when entries exist. |
| `catalog.install_starter_game(source_id, game_id, fn)` | Queue a starter-game install on kits that keep starter games in their own folders. |
| `catalog.remove_core(core_id)` | Remove an installed core where the snapshot says removal is allowed. |
| `catalog.install_room` / `catalog.install_theme` / `catalog.apply_theme` | Room packs and themes from the catalog. |
| `catalog.cancel(job_id)` | Cancel a queued catalog job. |
| `catalog.detect_folders` / `catalog.add_folder` | Folder onboarding after a core install, where the launcher provides it. |

`catalog.snapshot` reports `can_install_starter_games` so a room can
hide starter-game installs on a launcher that cannot store them.

First-run rooms also read `room.setup` and `room.setup_status()`, and
they fire the allowlisted setup actions (`setup_continue`,
`setup_skip`, `setup_offline`, `setup_static`, `setup_guided`,
`setup_manual`, `setup_finish`, and the rest listed in the rooms
guide). Library queries stay on the `library` table.

A launcher with no catalog service answers catalog calls with an
error. **Pick your systems** then reports that it cannot reach the
catalog.

## What a kit actually receives

Until the official spec grows the missing tables, a kit that follows
`config/catalog-v2/official.toml` can list and install the native cores
in that file for its own platform. It does not receive catalog
firmware objects or starter games from that spec. Bundled firmware
still arrives with kit software on Linux kits. MiSTer ports reach a
published catalog only after the farm builds the pin and the nightly
catalog takes the fork's `fes/port.toml` row.
