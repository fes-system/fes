# Native core family repositories

This document describes how a native core family is built from its own
repository ([ADR 0013](adr/0013-native-cores-in-family-repositories.md)). It
is the contract that the Spectrum pilot is built to.

## Pinning a family

A family repository is pinned in `config/cores.toml` like a MiSTer port:

```toml
[[cores]]
family = "spectrum"
origin = "native"
repo = "https://github.com/fes-system/fes-spectrum"
commit = "<40-hex commit>"
```

The repository is always `fes-system/fes-<family>`. A family is either in-tree
(listed in `config/core-recipes.toml` `families`) or pinned, never both, so the
PR that pins a family's repository deletes its in-tree copy.
`scripts/cores.py check` fetches each pinned commit and runs assembly's checks
on it: `fes/core.toml` is valid, pins `fes_ref` and names the row's family, and
every file sits inside the family's roots. `scripts/cores.py pin` moves a
family's pin the same way it moves a port's.

## Layout of a family repository

A family repository mirrors the `sources/misteross` paths it owns, so the
producers, simulations and tests run unchanged once they are placed back into
a fes tree:

```
fes/core.toml                     # the family's contract with fes (below)
fes/core.mk                       # its make targets (sims, diagnostics, builds)
AGENTS.md, CLAUDE.md              # merge rules for Lander and other agents (not copied into fes)
cores/fes-<family>/...            # RTL, sims, locks, OSS constraints
cores/fes-<family>/source_closures.json  # audited source roots of its OSS producers
boards/de25nano/<family>/...      # DE25 board top, derive, signoff bases
boards/de25nano/producers/build_<family>_package.py
scripts/build_fes_<family>_oss.py # and the family's other scripts
tests/test_<family>_*.py          # the family's Python tests
```

Only these roots are allowed:

- `cores/fes-<family>/`
- `boards/<board>/<family>/`
- files named for the family under `boards/<board>/producers/`, `scripts/` and `tests/`,
  and files or directories named for it under `tests/fixtures/`

A family of several machines lists them as `members` in `fes/core.toml`. Each
member has the same roots as a family of that name, so the machines of the PC
family can keep `cores/fes-pcxt/`, `cores/fes-pc386/` and so on in one
repository. There is still one contract, one `fes/core.mk` and one pin.

A family of several machines lists them as `members` in `fes/core.toml`. Each
member has the same roots as a family of that name, so the machines of the PC
family can keep `cores/fes-pcxt/`, `cores/fes-pc386/` and so on in one
repository. There is still one contract, one `fes/core.mk` and one pin.

Assembly fails on any other path, and on any path that the fes tree at
`fes_ref` also has. A family can never shadow a fes file.

## `fes/core.toml`

```toml
version = 1
family = "spectrum"
fes_ref = "<40-hex fes-system/fes commit>"   # what it builds against
cores = ["fes.spectrum"]
# optional: the machines of a family that holds several (see Layout above)
# members = ["pcxt", "pc386"]
# optional: DE25 HDMI+PR shell persona modules (paths from sources/misteross)
hdmi_pr_personas = ["boards/de25nano/spectrum/hdmi_pr_persona/persona_spectrum.py"]

# optional: what the DE25 seal gate needs, for every listed core (ADR 0015)
[de25]
producer = "boards/de25nano/producers/build_spectrum_package.py"
input_profile = "computer"                              # or "scanout"
signoff_bases = "boards/de25nano/spectrum/signoff_bases.py"   # optional
# When the cores differ, write one such table for each DE25 core instead:
# [de25."fes.pcxt-dos"]

[[recipes]]        # the family's rows, moved from config/core-recipes.toml
core_id = "fes.spectrum"
board = "de25-nano"
# ... same schema as config/core-recipes.toml

# optional: a nextpnr row for a core whose DE10 producer is Quartus. Same
# schema as an OSS [[recipes]] row. Only the nextpnr tools read it; packages
# and images never select it.
# [[advisory_recipes]]
# core_id = "fes.spectrum"

[simulations.spectrum]   # simulation family -> make targets per CI tier
full = ["sim-fes-spectrum"]          # nightly and manual runs
smoke = ["sim-fes-spectrum-smoke"]   # pull requests; optional, defaults to full
```

Every listed core needs at least one recipe, and every recipe names a listed
core. `scripts/ci_simulations.py` takes each simulation family's targets from
here; a family name it also declares itself is refused.

The catalog spec rows (`config/catalog-v2/official.toml`), the port-style
signoff and SDC tables, and the conformance rows stay in fes. The catalog
describes what fes publishes, not how a core is built.

For `fes.nds`, the DE25 computer uses FPGA LPDDR4 Bank B for guest
memory. Its HPS window holds video and stereo capture buffers. Both
ends of the window bridge use the 100 MHz peripheral clock. The DS
family owns its project, constraints and placement advisory table.
The [Bank B review](../sources/misteross/boards/de25nano/scanout/nds_bank.py)
checks the generated EMIF constraints, reset release paths and calibration
transfer on a copy of the fitted database. The shared producer also
requires the FIFO, scanout, HDMI and stereo clock reviews on the same fit.
It counts each failed rule once, including rules with both a display
crossing and a memory or audio crossing. A compile-only run retains the
raw findings and cannot qualify a package.

The DS audio source shares the Bank B port reset. Its timed release
destinations identify the live bits in the held stereo sample. With
direct DAC output, bits 6–15 and 22–31 carry the two 10-bit channels.
Selectable speaker attenuation can shift each channel right by six,
so all 32 positions can carry data. Only the original reviewed pair
of bus and mixer sources may use the narrower set. Check the staged
bytes against both inventories and require all 32 bits on any change
to either source. The fitted query follows every live bit to its matching
PCM bit on the audio PLL. It checks setup, hold and data delay in
each of four operating conditions, including
the effective 10 ns maximum, 0 ns minimum and 10 ns data delay.
The [scanout review](../sources/misteross/boards/de25nano/scanout/min_scanout_findings.py)
requires the same width in the two-stage stereo crossing. A missing
bit, a different combination of bits or a mismatch stops export.

A family's [core settings](core-options.md) stay with its core, in
`cores/fes-<family>/fes/options.json`. `scripts/nightly_catalog.py stage`
reads that file from the family repository at its pin. A member's cores use
`cores/fes-<member>/fes/options.json`: `fes.pcxt-dos` belongs to `pcxt`.

## `fes/firmware.toml`

A family can offer a free ROM or starter disk to the
[firmware catalog](bundled-firmware.md) from
`cores/fes-<family>/fes/firmware.toml`. The optional file has one `[[firmware]]`
table per ROM and one `[[disk]]` table per disk. Paths are from `sources/misteross`:

```toml
[[firmware]]
id = "fes-open-zx81"
name = "FES Open ZX81 and ZX80 ROMs"
version = "1.0"
core_id = "fes.zx81"           # one of the family's cores
rom_id = "machine-rom"         # the ROM input of its package
file = "zx81-family-openrom.bin"
size = 12288
builder = "scripts/build_zx81_openrom.py"   # writes the whole image to --image <file>
sources = ["cores/fes-zx81/openrom", "scripts/z80asm.py"]   # a folder means its .asm and .inc files
licence = "GPL-2.0-or-later"
licence_name = "GNU General Public License v2 or later"
licence_files = ["../FogCast/licenses/spdx/GPL-2.0.txt"]    # joined into LICENSE.txt
notice = "An original ROM written for FES."
```

A `[[disk]]` table has the same fields as a `[[firmware]]` table except that it
has no `rom_id`. Its builder writes the complete disk bytes to the `--image`
path. List non-assembly source files, such as a BASIC listing, explicitly in
`sources`; a directory entry includes only its `.asm` and `.inc` files. The
catalog manifest records `kind = "disk"` and the licence and source records.

`scripts/nightly_catalog.py` builds each declared object in the family's
assembled tree when the catalog spec lists `generated-firmware/<id>`. The published source list names
the family's files in the family's repository at the pin, and the other files
in fes at `fes_ref`.

## Assembly

`scripts/native_core.py assemble --repo <family repository> --commit <sha>
--output <dir> [--fes <local fes repository>]`:

1. Fetches the family repository at the commit and checks `fes/core.toml`,
   which must pin `fes_ref`.
2. Exports fes at `fes_ref` (`git archive` of the local fes repository).
3. Copies the family tree into `sources/misteross`, refusing paths outside the
   allowed roots, paths fes already has, links and submodules. Repository
   files such as `README*`, `LICENSE*`, `AGENTS.md`, `CLAUDE.md` and `.github/` are
   not copied.
4. Places `fes/core.toml` at `cores/fes-<family>/fes/core.toml`, where an
   in-tree family file lives, and `fes/core.mk` at `cores/fes-<family>/core.mk`.
   The misteross Makefile includes every `cores/*/core.mk`.
5. Adds the family file to the recipe registry's `families` list, so its
   recipes, simulations and personas are read like an in-tree family's.
6. Writes `native-core-assembly.json` (repository, commit, family, `fes_ref`,
   files) at the top of the output.

Assembling today's in-tree Spectrum files as a family repository against a fes
commit without them gives back the same `sources/misteross` tree.

## Parts that several families share

Families share parts through fes, never through each other's repositories
(Deano, 2026-12-25).

- A new general-purpose CPU or other standard chip, one that shipped in several
  machines, starts in `cores/fes-common/rtl/<part>`, with its tests in
  `cores/fes-common/sim/<part>`. It does not wait for a second user (Deano,
  2026-12-26).
- A part made for one machine, such as a custom chip, stays in that family. If a
  second family needs it, it moves to those two folders and the first family
  deletes its copy.
- A shared chip keeps the pins and the behaviour of the real part. Clock
  enables, address decoding and board timing go in a small wrapper in each
  core. A part is not forked for one machine.
- A shared part depends on nothing else in fes. Its RTL and tests use only
  their own two folders, the simulator, a compiler and Python, so its tests
  pass from a copy of `rtl/<part>` and `sim/<part>` alone. That lets parts move
  to a repository of their own later without a rewrite (Deano, 2026-12-25).
  `fes-common` code that is tied to the board shells or the build tools is not
  a shared part in this sense and stays beside them.
- A family takes shared parts from its `fes_ref`. A change to a part runs the
  part's own tests in the fes PR. It reaches a pinned family when that family
  moves `fes_ref`, and that PR's CI checks it.
- MiSTer ports keep the CPUs of their upstream.

The DE25's three-port HPS DDR window is board code, so it is in
`boards/de25nano/shared-rtl` (`fes_de25_hps_window.v`, its arbiter and its
unpacker), and `boards/de25nano/machine/window_guard.py` derives its guard. The
CD drive unit and the sound record that use it are `pc386_atapi_media.sv` and
`pc386_native_pcm.sv`, still in `cores/fes-pc386/rtl`. They move when the PC
family does. A family whose HDMI+PR persona
loads `retarget_window_guard` from `boards/de25nano/pc386/derive.py` loads it from
`window_guard.py` in the change that moves its `fes_ref` past this one.

The first part moved under this rule is the
[68000](../sources/misteross/cores/fes-common/rtl/m68000/README.md), which was
written for the Amiga.

## Farm cells

The nightly farm (`scripts/nightly_qualification.py`) builds a pinned family's
cores from its assembled tree:

- It assembles each pinned family commit once, against the farm's fes clone,
  and keeps the tree in the qualification store. `fes_ref` must be on the
  nightly main.
- The family's recipes come from that tree's registry. A core that fes main
  also builds is refused.
- A family recipe's `hil_check` names a check in fes, which runs at the nightly
  main. A check that needs files of the core, such as its font or test disk,
  reads them from the family's assembled tree (`FES_NIGHTLY_CORE_TREE`).
- The cell is prepared by the tree's own `scripts/core_dev.py`, so the
  producers at `fes_ref` build it. The package records the family repository
  and the assembled commit. The assembled commit can be reproduced exactly
  from the family commit, which names its `fes_ref`.
- The cell rebuilds when the pin moves. A change on fes main does not rebuild
  it.
- The cell waits for its family's simulations (the keys of `[simulations]` in
  `fes/core.toml`) to pass in the nightly simulation receipt. The nightly
  plans them with `scripts/native_core.py simulations` and runs each full
  target in its own `native-simulation (<simulation>, <target>)` job on the
  assembled tree. A simulation family name that fes also declares is refused.
  If the plan fails, the families are missing from the receipt, so their cells
  are held back.
- The kit request names `native` (repo, commit, `fes_ref`, assembled commit).
  The kit worker checks the prepared package against the assembled commit and
  runs the kit's host and kit software at the nightly main, like a MiSTer
  port's.

### Smoke ROM

A package holds no ROM that belongs to the user, so the kit smoke needs one to
start such a core. A family can keep a free image of its own, such as a
diagnostic, at `cores/fes-<family>/fes/smoke.rom`. Never put a licensed ROM
there.

`hil-de25-core.sh` reads the file from the family commit in the package's
`[source]` table, before it claims a kit (`scripts/native_core.py smoke-rom`).
The image serves every core of the family. It is repeated to fill a larger
ROM, so its size must divide the ROM size in each core's package. The smoke
uploads it like a ROM from the kit host's own table (`hil_rom.py`), and an
entry for the core in that table wins.

## Family repository CI

A family repository calls fes's reusable workflow from
`.github/workflows/fes-core-ci.yml`, at a tag so that a change to the
workflow never reruns every family at once:

```yaml
name: FES core CI
on: [push, pull_request]
permissions:
  contents: read
jobs:
  fes:
    uses: fes-system/fes/.github/workflows/core-ci.yml@core-workflows-v2
```

`core-ci.yml` runs three jobs:

- `plan` runs `scripts/native_core.py ci-plan`, which checks `fes/core.toml`
  and the family's paths.
- `tests` runs the family's own Python tests (its `tests/test_*.py`), with
  `unittest`, in the assembled tree's `sources/misteross`.
- `simulation (<simulation>, <target>)` runs each smoke target on the
  assembled tree, with the Verilator build that `fes_ref`'s
  `scripts/ci_verilator.sh` pins.

Each job assembles the commit against the family's own `fes_ref`, so the
family is checked against the fes it builds against. Moving `fes_ref` is a
PR in the family repository, and that PR's CI is the check that the family
still works on the newer fes. The fes nightly runs each pinned family's full
simulations at its pin (see Farm cells).

The `nds` simulation also needs ARM bare-metal binutils for the guest
programs, SDL2 development headers for the runner, Tcl for the component
checks and Yosys for the memory assertions. Packed multidimensional
arrays require Yosys 0.39 or newer. Both simulation jobs use Debian 13
for `nds` only. Family CI caches its Verilator build separately for that
image. Nightly keeps the regression's Verilator artifact. Families
needing this setup must call a workflow release that includes it and
set `tools_ref` to that same release.

## The Spectrum pilot

The Spectrum was the first family to move. Its files were first made
self-contained inside fes (shared parts to `cores/fes-common`, its DE25
RTL and HDMI+PR persona under `boards/de25nano/spectrum/`, its Makefile
section in `core.mk`, its recipes and simulations in an in-tree
`fes/core.toml`), then
[fes-spectrum](https://github.com/fes-system/fes-spectrum) was cut from
fes's filtered history and the in-tree copy deleted. Its persona is built
in the assembled family tree against a released shell
([how](de25-pr-shell-personas.md#build-one-persona-against-a-released-shell)).

Host code stays in fes: the `spectrumtapes`, `spectrumsnapshots` and
`spectrumdisks` FogCast packages and their commands, and the FesOS
`computer` support. These sit behind declared services, as ADR 0013 decision
4 requires.

## The Atari ST

The Atari ST followed the same steps into
[fes-atari-st](https://github.com/fes-system/fes-atari-st). Two things were new:

- **A factory video part.** Its recipe has a `[recipes.video_part]` table that
  names the part's producer and an adapter module, so
  `scripts/factory_video_parts.py` checks the part without importing the core.
- **Verilator waivers.** A family keeps its own in
  `cores/fes-<family>/sim/verilator-5054.vlt`; `verilator_waivers.lint_config()`
  adds that file to fes's.

The shared 68000 and the YM2149 stay in `cores/fes-common`. Host code stays in
fes: the floppy geometry, blank-disk and firmware support, the catalog rows and
the runtime descriptors.

Its `tests/test_atari_st_video_parts.py` still imports `video_boundary_fixture`
and `add_boundary_route_throughs` from fes's `tests/test_video_parts_build.py`,
which left with our own ColecoVision core. Copy the two helpers into the family
repository in the change that moves its `fes_ref` past that removal.

## The ZX81

The ZX81 family (ZX81, ZX80, TS1000 and TS1500) followed into
[fes-zx81](https://github.com/fes-system/fes-zx81). New with it:

- **Open ROMs.** The family declares the free ROM it ships in
  [`fes/firmware.toml`](#fesfirmwaretoml).
- **Advisory nextpnr rows.** `advisory_recipes` in `fes/core.toml` replaced a
  shared fes file.
- **The DE25 client proof** no longer needs a real core: fes runs it on the
  [reference computer](../sources/misteross/boards/de25nano/reference-computer/README.md).

The Z80, the AY sound engine, the Z80 assembler and the socket experiments
(`893`, `904` to `907`) stay in fes. Host code stays too: the tape format, the
catalog rows and the runtime descriptors.

## Contributor how-to

An in-tree family is one that `config/core-recipes.toml` lists in `families`
(today the PC family, `cores/fes-pc/fes/core.toml`). A family repository must pin `fes_ref`;
`native_core.py` refuses a repository contract without it.

Creating `fes-system/fes-<family>` needs Deano's word
([ADR 0013](adr/0013-native-cores-in-family-repositories.md)). Set it up for
Lander first ([Repositories](../AGENTS.md#repositories)). The fes PR
that deletes the in-tree copy lands before the family's `fes_ref` moves past
it, because assembly refuses a family whose files fes still has.

### Assemble a family repository

Once a family repository exists, assemble it into a fes tree:

```sh
python3 scripts/native_core.py assemble \
  --repo /path/to/fes-spectrum \
  --commit <40-hex family commit> \
  --output /tmp/fes-spectrum-assembled
```

`--fes` defaults to this repository and must contain the family's
`fes_ref`. `--output` must be absent or empty. Assembly writes
`native-core-assembly.json` at the top of the output.

`core_dev.py prepare` in an assembled tree builds a package only if the tree
is that one commit unchanged, its origin is
`https://github.com/fes-system/fes-<family>`, and the core's recipe is a row
of the family's `fes/core.toml`. It runs the scripts of `fes_ref`, not of the
fes commit the distribution pins. A recipe's `producer_options` go to the
producer's `_require_clean_source` and `create_build_record` as keywords.

Plan that repository's CI jobs, and the nightly matrix for whatever
`config/cores.toml` currently pins:

```sh
python3 scripts/native_core.py ci-plan \
  --repo /path/to/fes-spectrum --commit <40-hex family commit>
python3 scripts/native_core.py simulations
```

`ci-plan` prints JSON with `family`, `fes_ref`, `smoke` and `tests`.
`simulations` reads `config/cores.toml` (`--registry` overrides the
path) and prints one row per pinned family's full simulation target.

### Pin a family

A native row is `family`, `origin = "native"`, `repo` and `commit`.
The repository URL is always `https://github.com/fes-system/fes-<family>`.
The cores.toml comment records the commit as one on the repository's
`main` branch. `scripts/cores.py pin --repo <url> --commit <sha>`
rewrites the commit field; its `--commit` help text still says `fes`
because the same command moves a MiSTer port pin.

```sh
python3 scripts/cores.py check
```

`check` fetches each pinned family commit and runs assembly's checks:
valid `fes/core.toml`, a `fes_ref`, the row's family name, and every
file inside the family's roots. A family that `config/core-recipes.toml`
already lists in `families` cannot also be pinned.

### Family repository CI

The family repository's `.github/workflows/fes-core-ci.yml` calls
`fes-system/fes/.github/workflows/core-ci.yml@core-workflows-v2`.
`tools_ref` defaults to `core-workflows-v2` and should stay equal to
that tag. The workflow runs `plan` (`native_core.py ci-plan`), `tests`
(the family's `tests/test_*.py` in the assembled tree) and
`simulation (<simulation>, <target>)` for each smoke target, using the
Verilator build that `fes_ref`'s `scripts/ci_verilator.sh` pins. No
Quartus or nextpnr runs there. Moving `fes_ref` is a PR in the family
repository.

### Nightly

`.github/workflows/nightly.yml` runs `native-plan`
(`python3 scripts/native_core.py simulations`) and, when that matrix is
non-empty, one `native-simulation (<simulation>, <target>)` job per
full target. Each job assembles the family at its pin and runs
`make -C <assembled>/sources/misteross <target>`. Qualification then
builds the family's cores from the assembled tree. `fes_ref` must be
on the nightly main. A family recipe's HIL check must exist on fes main.
A core that fes main also builds is refused. If `native-plan` fails,
the families are missing from the receipt and their cells are held
back.
