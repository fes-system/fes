# Porting a MiSTer core to the DE25

A MiSTer port is a fork of a MiSTer core, built by the farm against the FES
DE25 MiSTer shell and published like any core
([ADR 0011](adr/0011-mister-ports-as-forks.md)). This page is the porter's
procedure. Forks are created only with Deano's word; nothing here creates one.

## The pieces

| Piece | Where | Owner |
| --- | --- | --- |
| Port metadata: core id, project, system, label, class, media, presentation, credits, declared interfaces, licence default and overrides | the fork's `fes/port.toml` | porter |
| Per-file licence record and SPDX expression | the fork's `fes/licenses.json`, written by the scan | porter (generated) |
| Pin: fork, commit on `fes`, board, release scope | [config/cores.toml](https://github.com/fes-system/fes-distribution/blob/main/config/cores.toml) | reviewed PR in fes-system/fes-distribution |
| Generic DE25 producer | `sources/misteross/boards/de25nano/producers/build_mister_port_package.py` | FES |
| Licence scan and gate | `sources/misteross/scripts/port_licenses.py` | FES |
| Fork CI, weekly upstream sync, pin PR | reusable `.github/workflows/port-ci.yml`, `port-sync.yml`, `port-pin.yml`, called from the fork at tag `port-workflows-v9` | FES |

## Steps

1. **Licence check.** In a clone of upstream at the chosen commit, run
   `make port-init PORT_TREE=<clone> PORT_CORE_ID=mister.<name> PORT_UPSTREAM=<upstream URL>`
   (add `PORT_INIT_ARGS="--default-licence <SPDX>"` only when upstream has a
   root licence file that states it). It prints every compiled file the gate
   refuses. A port with refused files can be developed but never published;
   ask the author upstream to license them, or stop.
   It also refuses a file that a `.qip` lists as `SOURCE_FILE`, since the scan
   reads only files listed by their own kind.
   A memory file (`.mif`, `.hex`, `.mem`) that the HDL loads by name must be
   listed in `files.qip` as `MIF_FILE` or `HEX_FILE`, and needs a licence line of
   its own or a `[[licence.overrides]]` entry that says where it comes from. The
   repository's licence does not cover it: such files are often dumps of a chip
   or a game. The scan cannot see a ROM written out as HDL code, or a name the
   HDL puts together from parts: look for both by hand.
2. **Fork** (Deano's word first): into `fes-system` keeping the upstream name;
   create `fes` from the chosen commit, make it the default branch and protect
   it (no force-push); keep `master` as the pure upstream mirror; switch on
   Actions and issues (a fork starts with both off); add topics `mister-port`
   and `de25`; replace upstream's description with one that names FES and the
   upstream repository; create the lane labels
   ([Repositories](../AGENTS.md#repositories)).
3. **Scaffold.** `make port-init` on the `fes` checkout writes `fes/port.toml`
   (name and media extensions seeded from `CONF_STR`), `fes/licenses.json`,
   `fes/README.md`, the three workflow callers, and `AGENTS.md` and `CLAUDE.md`,
   which tell Lander and other agents how PRs merge in the fork. Then put a
   short "What FES changed" section at the top of the fork's own README, above
   upstream's text ([example](https://github.com/fes-system/NES_MiSTer/blob/fes/README.md));
   if upstream has only a `README.txt`, add a `README.md` that links it. Fill every `"todo"`, check
   the rest, rerun the scan (`python3 sources/misteross/scripts/port_licenses.py scan --tree <fork>`)
   and commit. The sync workflow needs the `FES_PORT_BOT_TOKEN` secret for port
   CI to run on its PRs; the pin workflow needs `FES_PIN_TOKEN`.
   A core used with a keyboard lists
   `{ id = "fes.keyboard.hid", major = 1, minor = 0 }` in `interfaces`; the port
   check then wants `hps_io`'s `ps2_key` or `ps2_kbd_clk_out` connected. While
   such a port runs, a keyboard types into the core. Leave it out of a console
   port whose core only maps keys to a pad: without it the keys stay pad buttons.
   An arcade core whose own rotation is missing or wrong for some of its games
   lists `{ id = "fes.arcade.rotation", major = 1, minor = 0 }`: each picture is
   then turned as the game's MRA says in its `rotation` tag. The core still gives
   the shape of the upright picture, and its menu should offer no turn of its
   own. Kit software from before this interface refuses the package.
   A core whose machine has an analog stick lists
   `{ id = "fes.gamepad.analog", major = 1, minor = 0 }`: the pad's left and
   right stick then reach `hps_io`'s `joystick_l_analog` and
   `joystick_r_analog`, and the `jn` line may also name `L2`, `R2`, `L3`, `R3`
   and the right stick's directions (`RS Up`, `RS Right`, `RS Down`, `RS Left`),
   with `/` between several controls for one core button: `RS Down/B`. Without
   it the left stick presses the D-pad, as for every other core. Kit software
   from before this interface refuses the package.
   Write a `jn` line that puts each button where the machine's real pad has it.
   FES names a pad's buttons by place: `A` is the bottom one, `B` the right, `X`
   the left, `Y` the top. Upstream's `jn` lines name SNES places (`A` right, `B`
   bottom, `X` top, `Y` left), so they usually need changing. The SNES port has
   `jn,B,A,Y,X,...` for its `J1,A,B,X,Y,...`. A pad with two buttons side by
   side takes the bottom one for its left button and the right one for its right
   button: `jn,B,A,...` for the NES's `J1,A,B,...`.
   An arcade game's button named `Pause` must pause on one press, run on at the
   next, and end the pause on reset, as upstream's `pause.v` does: FES counts the
   presses to show "Paused, press L1 to continue".
   `extensions` may also list types the core's drives (`S` entries) take: such a
   file is mounted on the drive when it is launched. A library disk of up to
   1 MiB keeps its writes as the game's save, so set `supports_saves`; a larger
   one is read-only.
4. **Build** against the shell, fix what Quartus Pro on Agilex 5 refuses, mark
   every edit to an upstream file `FES:` with its reason, and pass the timing
   gate. An older core writes out emu's port list: replace it with
   `` `include "sys/emu_ports.vh" ``, as newer upstream cores have it.
   Quartus Pro also changes three things silently, which no simulation shows. A
   net inside the FPGA with a `tri0` or `tri1` pull becomes a selector that
   ignores the pull (Warning 13048): while no driver is on, it carries the value
   of one that is off. Read such a net only while something drives it. A Verilog
   value given to a VHDL `std_logic` generic elaborates as `'X'`: make that
   generic an integer. A negative `real` parameter turned into a vector
   (`localparam [31:0] y0 = coeff_y0 * 2097152.0;`) comes out rounded, a 32-bit
   one to a multiple of 4096: turn it into an `integer` first.
   `build_mister_port_package.py --check-only` runs the fetch, the licence gate, the shell's port check and the parse of the port's reviewed signoff
   table (`fes/signoff.toml` in the fork) and, for a core that drives
   `SDRAM_*`, its SDRAM read table (`fes/sdram.toml`: CAS
   latency, capture edge, controller clock; see the shell's README), as the
   farm does. Keep the upstream controller's CAS latency and edges wherever
   timing closes with them (CAS 2 does at 86 MHz on the DE25, narrowly, and
   not at 100 MHz; see [DE25 board SDRAM](de25-sdram.md)): the shell times the read from the table, with no extra clock.
   The shell does not check the controller's rows and refreshes: run it on the
   shared chip model ([Rows and refresh](de25-sdram.md#rows-and-refresh)).
   Fork CI runs
   the same port check on the tree
   (`sources/misteross/boards/de25nano/mister_shell/build.py check --port .`).
5. **Kit smoke** on any free DE25 kit with a freely redistributable test ROM.
   Load the package over the network ([Run a core on a kit](run-a-core.md)); a
   port needs no SD card and no image build.
6. **Register.** A PR adding the port's row to `config/cores.toml`
   (`release_scope = "held-back"` until it is ready to list). Main CI fetches
   the pin and reruns the gate. The next nightly builds, qualifies and
   publishes it to nightly; stable promotion needs Deano's OK as for every
   core.
7. **Record the games.** Every real game a kit test ran goes into the port's
   tested file, with the result, how far the test went and the package id. The
   [website documents the format](https://github.com/fes-system/website/blob/main/docs/tested-toml.md)
   and holds the file (`src/data/tested-seed/<fork>.toml`) until the fork has
   its own `fes/tested.toml`. The website rebuilds daily from the forks, so a
   file merged there goes live without a website PR.

An upstream whose history holds files FES may not publish, such as a console's
BIOS, is not forked. Its repository starts from a copy of that history without
them, and each commit of its `master` ends with the line
`FES-Upstream-Commit: <id>`, from which the catalog names the upstream commit.
Such a port has no weekly sync: its `fes/mirror.sh` rewrites a new upstream
version ([ColecoVision](https://github.com/fes-system/ColecoVision_MiSTer)).

Upstream merges arrive weekly as a PR from `master` into `fes`. Merge it with a
merge commit, never squash or rebase: pins name commits on `fes`, and the
merge base with `master` is the upstream commit the catalog names. A merged
`fes` opens the pin PR here.

## Running MiSTer ports on DE25

A pinned port is a DE25 cell. The farm builds it with Quartus Pro 26.3
against the MiSTer shell, qualifies it on a DE25 kit, and publishes it
like any other core. Pins live in
[config/cores.toml](https://github.com/fes-system/fes-distribution/blob/main/config/cores.toml). Native `fes.*` recipes are
not listed there.

### Pins

The current pins are in the distribution repository's `config/cores.toml`; fes lists none.

The registry is the list: a port is one `[[cores]]` row with
`origin = "mister-port"`, `boards = ["de25-nano"]`, its fork, the pinned
commit and its `release_scope`.
[config/mister-port-producer.toml](../config/mister-port-producer.toml)
sets Quartus Pro 26.3.0, Agilex 5, seed 1, two threads for every port. PSX
launches discs
([core package library](../sources/FogCast/docs/core-package-library.md)).
Neo Geo launches `.neo` cartridges and MAME set zips only with the user's own
BIOS: the `BIOS` folder of the Neo Geo games folder, which the games page fills
from MAME's `neogeo.zip`, or FogCast `[firmware] neogeo_bios`; FES never ships the BIOS.

The distribution's `config/catalog-v2/official.toml` lists native `fes.*` cores. A
qualified port's catalog row comes from the fork's `fes/port.toml` at
the pin (`scripts/cores.py`, `scripts/nightly_catalog.py`). Tenfoot
Home, first-run setup and the core catalog show `v1`
and `v2` cores by default, and any installed core that has a catalog entry.
**Show all cores** adds the other `held-back` cores.

### Shell version

The live shell is `fes.mister-shell` 1.12
(`sources/misteross/boards/de25nano/mister_shell/build.py` `INTERFACE`,
`sources/mister-packages/packages/abi/fes_mister_shell.yaml`). The
programming profile is `de25-mister-shell-v1`. 1.3 captures the core's
native picture as RGB565 `FV56` into the HPS DDR window
(`fes.capture.de25-native`) so CPU HDMI scales and composites. 1.4 offers
DDRAM, 1.6 bursts file data, 1.7 the second SDRAM chip, 1.8 reports the
core's `VIDEO_ARX`/`VIDEO_ARY`, 1.9 the way its `screen_rotate` turns the
picture, which CPU HDMI then does, 1.10 hands the core's sound to the network
stream, 1.11 bursts the words of a disc or SD card read, and 1.12 lets the
runtime open and close the core's menu. Upstream's rules apply to 1.8's shape: a ratio,
the full screen when either is 0, or a size in pixels with bit 12 set. CPU HDMI
always fills the 720 lines and sets the width from the shape, so GBA's 3:2 is
1080 wide and a shape wider than 16:9 is shown at 16:9. A package built before
1.8 keeps 4:3. A package runs on any image of the same major whose
VERSION minor is at least the minor the package declares. A major bump
of the shell rebuilds every port; a minor bump rebuilds none
([nightly qualification](nightly-qualification.md)).

### PLL and SDRAM

`CLK_50M` is the board's 50 MHz `CLOCK1_50` pin. The core's
`altera_pll` becomes an Agilex IOPLL (`fes_mister_core_pll`) referenced
from that pin. An IOPLL in `CLOCK1_50`'s HVIO bank cannot feed another
IOPLL through the core clock network, which is why the shell uses the
pin. One integer-N IOPLL makes every output of the PLL, so the core's
clocks can be a little off: NES is at 0 ppm (NTSC) and -76 ppm (PAL).
In a port with the FPGA's own LPDDR4, that memory's 166.67 MHz reference
feeds the core's `pll` if it comes closer from there: PSX is at +91 ppm.
More than 200 ppm is refused, or, for a PLL with one output, made exact on
average with HVIO divider modulation. A port that exposes
`reconfig_to_pll` / `reconfig_from_pll` uses `hvio-reconfig`, one IOPLL
that the core retunes, and the limit holds for each of its settings.
Read the
[PLL rules](../sources/misteross/cores/fes-common/rtl/clock/README.md#pll-rules-for-de25-cores)
before you touch a core's clocks. Details:
[mister_shell README](../sources/misteross/boards/de25nano/mister_shell/README.md).

A port keeps its reviewed tables in its fork's `fes/` folder, reviewed in
the fork PR that changes them and again in the pin PR that moves to it:
`fes/signoff.toml` (signoff findings inside `emu`), `fes/port.sdc` (its own
constraints, if any), for a core that drives `SDRAM_*`, `fes/sdram.toml`, and,
for a core whose `DDRAM_*` belongs on the board's FPGA-only LPDDR4,
`fes/ddram.toml` (the shell's README says which cores may ask for it).
Read a port's SDRAM settings in its own `fes/sdram.toml` at the pinned commit.

A controller can take the SDRAM's words in registers of its own up to about
75 MHz at CAS 2 and 90 MHz at CAS 3, as NES, Game Boy, N64 and SVI-328 do. A
faster one reads through the shell's capture, as SNES, GBA, PSX, Neo Geo and
Mega Drive do. The shell's timing check counts 1.5 ns for the board, so a read
that would only work on some kits fails its build
([DE25 board SDRAM](de25-sdram.md#one-kit-is-not-enough)).

`mister.template` has a signoff table and no SDRAM table (it ties
`SDRAM_*` off). The shell refuses a port that drives `SDRAM_*` without
a table, and a controller clock faster than the chips allow at that CAS
latency (100 MHz at CAS 2, 166.667 MHz at CAS 3). Board SDRAM notes:
[DE25 board SDRAM](de25-sdram.md).

Each basis in `fes/signoff.toml` gives the exact `count` of rows it covers.
Quartus reports some bounded crossings in one fit and not in the next, the
shell's own among them. Such a basis adds `minimum`, the fewest rows a fit
reports, down to `0`; it never covers more than its count, and the port
keeps the crossing's constraint in `fes/port.sdc` either way.

### Check, pin and sync

Forks call the reusable workflows at tag `port-workflows-v9`:

| Workflow | Role |
| --- | --- |
| `.github/workflows/port-ci.yml` | Validate `fes/port.toml`, licence gate, `mister_shell/build.py check --port .` |
| `.github/workflows/port-sync.yml` | Weekly upstream mirror; open a PR from `master` into `fes` |
| `.github/workflows/port-pin.yml` | On push to `fes`, open a draft PR in fes-system/fes-distribution that moves the pin (tag `port-workflows-v9` or later) |

`port-ci.yml` defaults `fes_ref` to `port-workflows-v9`. Sync needs
`FES_PORT_BOT_TOKEN` so port CI runs on its PRs. Pin needs
`FES_PIN_TOKEN` with write access to fes-system/fes-distribution. Merge a sync PR with a merge commit.

When a newer pin PR opens in fes-distribution, its `replaced-pins.yml` runs
`scripts/replaced_pins.py` from the pinned fes and closes the bot's older ones
for the same fork. A pin PR stays open if anyone but the bot committed to it,
or if it has a lane label.

Every pin needs its own package and its own kit test. The package's build
identity covers the port's commit and its `fes/` tables, and it is compiled into
the FPGA design: two pins never give the same bitstream, even with the same RTL.
So collect a port's small changes into one pin.

The pin workflow opens its PR as a draft and lists what is left: a Codex review,
the package and the kit test. The kit queue does not test pin PRs. Whoever
merged the fork PR does these, marks the pin PR ready and adds `lane:lander`, or
says in it that the pin waits for the port's next change.

From a fes checkout, with `FES_DISTRIBUTION` naming a fes-distribution checkout:

```sh
python3 scripts/cores.py check
python3 scripts/cores.py pin --repo https://github.com/fes-system/NES_MiSTer \
  --commit <commit on the fork's fes branch>
```

`cores.py pin` rewrites every row for that repository in one change. The producer refuses a pin
that is not on the fork's `fes` branch. Main CI fetches every pin when
`config/cores.toml` changes.

Local fetch, licence gate and shell check, with no Quartus:

```sh
python3 sources/misteross/boards/de25nano/producers/build_mister_port_package.py \
  --port-core-id mister.nes \
  --port-repo https://github.com/fes-system/NES_MiSTer \
  --port-commit <commit on the fork's fes branch> \
  --check-only
```

A full package build adds the shell's Quartus arguments (vendor archive,
output). The producer fetches the fork, exports the pin without upstream
`sys/`, and hands the tree to `mister_shell/build.py`. Scaffold a new
fork with `make port-init PORT_TREE=... PORT_CORE_ID=mister.<name>
PORT_UPSTREAM=...` after Deano's word.

The nightly treats a port as a DE25 cell whose recipe comes from its
pin. The port compiles none of the native CI simulation families; its
kit gate qualifies it.

### Several arcade projects in one fork

JTFRAME generates multiple MiSTer projects from one source tree. In a shared
fork, put each complete build tree under `fes/ports/<core_id>/`. For example,
`fes/ports/mister.jtcps1/` contains `jtframe_emu.sv`, `files.qip`, `rtl/pll.v`
and its own `fes/port.toml`, `fes/licenses.json`, SDRAM and signoff tables.
Keep the fork's workflow callers and agent instructions at the repository root.
Use either this layout or a root `fes/port.toml`. A fork with both is refused.

The porter generates the projects in the fork and commits their regular files,
including the headers, initialisation data and submodule inputs they compile.
Upstream merges must refresh them. The farm exports only the selected Git tree
and never runs generators from a fork. Each project passes its own licence and
shell checks and keeps its own core id, release scope, build and kit results.
All rows for the fork must name the same commit on `fes`. A pin update therefore
rebuilds every registered sibling. To list and validate the projects locally,
run `python3 sources/misteross/scripts/mister_port.py validate-shared --tree <fork>`.
Use a revision of the reusable workflow with shared-project support for both
the caller's `uses` and `fes_ref`.

### Arcade games without an MRA file

An arcade port copies the `.mra` files of its games to
`sources/FogCast/catalog/arcademra/` in the PR that pins it. A player can then
add just the MAME zip ([how it works](../sources/FogCast/catalog/arcademra/README.md)).

### Launch

Install the published `.fcore` from the catalog (Tenfoot catalog, or
`POST /v1/core-packages` on the kit). Select it, then Play from Tenfoot
or the FogCast library. The runtime admits `fes.mister-shell` on
`de25-mister-shell-v1`. Media comes from the library the same way as
for native cores: NES/SNES/GBA cartridges from the system folder; PSX
BIN/CUE or CHD plus the owner's BIOS; Neo Geo `.neo` or MAME set zip plus the owner's
BIOS files; N64 `.z64`, `.n64` or `.v64` plus the owner's console boot ROMs
(FogCast `[firmware] n64_boot`). Stop returns to MENU.

A cartridge's battery save is kept per game and written at Stop. It works for
any port whose first file entry is `FS…` and whose menu has a "Save Backup RAM"
entry, with nothing to declare: the runtime reads both from the core's
configuration string. A new NES or GBA game starts from a blank save, because
those cores keep the last game's battery RAM otherwise. Saving during play (upstream's Autosave) and savestates
are not supported. A core that hangs while it reads its save can still be stopped: the game never ran, and its last
save stays.

On Linux a port's own menu settings (region, palette, sound, controller types) are in the
kit's Settings › Core settings while it runs, with nothing to declare: the
runtime reads the `O` and `o` entries of the core's configuration string and
shows the ones the core shows. The core takes a change at once, except the
region on NES, SNES, Neo Geo and Mega Drive: it retunes the clock their SDRAM runs on, which
a running game does not survive, so it waits for the next launch. A port whose
region setting does the same needs a line in the driver's `RetunesMemory`. The kit
keeps shared choices in `/media/fat/fogcast/core-data/options/<core_id>.json`.
A library cartridge can override each choice in
`options/<core_id>/<sha256-of-game-id>.json` under the same core-data root.
Press X to clear a pin. Selecting the first value explicitly still overrides
the parent. See [Core settings](core-options.md) for the DE25 FesOS path.
A setting is kept by its page, name and value, so rebuilding a core with other
status bits keeps it, and renaming one in the fork forgets it. Settings FES
cannot honour, or decides itself, are left out: autosave, savestates, SNAC,
cheats, pause with the OSD open, and the Neo Geo's system type and
BIOS. The aspect ratio needs a package built with shell 1.8 or later, and
offers no `[ARC1]` or `[ARC2]`. One-shot entries (`R`, `T`) are not offered.

On DE25, a 1.3 package that declares `fes.capture.de25-native`,
`fes.video.session-display` and `fes.fabric.de25-scanout` 1.3 is
CPU-HDMI capable. Control is `POST /v1/session/cpu-hdmi` on the kit and
`POST /api/v1/session/cpu-hdmi` on the FogCast host. See
[DE25 PR-shell personas](de25-pr-shell-personas.md) for the capture
contract; ports use the standalone MiSTer shell bitstream, not a PR
persona.
