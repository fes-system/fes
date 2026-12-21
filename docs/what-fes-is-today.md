# What FES is today

This page is the public overview of FPGA Emulation System (FES) as the
live tree actually stands. Use it for the website, videos and social posts.
Every claim below was checked against this repository on 20 December 2026:
the product [README](../README.md), [config/cores.toml](https://github.com/fes-system/fes-distribution/blob/main/config/cores.toml),
[config/catalog-v2/](https://github.com/fes-system/fes-distribution/blob/main/config/catalog-v2), the [ADRs](adr/README.md),
[core status](core-status.md), the [support matrix](support-matrix.md) and
recent `main` commits. If a later commit changes a fact, update this page
in the same change.

FES is unfinished in public. A machine that builds, a persona that loads,
and a catalog row are three different results. Copy that treats any of
them as a finished consumer product overclaims.

## What FES is

FES is an open FPGA retro-computing platform descended from MiSTer. It is
meant to be a kit that boots its own living-room UI, installs machines
from a catalog, and plays without a second computer.

The live repository is [fes-system/fes](https://github.com/fes-system/fes).
First-party source is GPL-3.0-or-later ([LICENSE](../LICENSE)).

It exists so a household can run classic computers and consoles as FPGA
cores, with a catalog, first-run setup and kit software that update
independently of the operating-system image. Cores are applications on
that OS: a built package stays in use until something the core owns
changes, a declared interface moves to a new major version, or someone
asks for a rebuild.

Builds use an open toolchain (Yosys + nextpnr) where that route closes
timing, and Quartus where the accepted policy records Quartus as the
product lane. On DE25-Nano, registered recipes select Quartus Pro 26.3.
See [Quartus-built cores](design/quartus-cores.md).

## Hardware today

**DE25-Nano is the primary board.** Two interchangeable Quartus Pro 26.3
kits are in use: J8G (`TRWU8J8G`) and CBL (`TRWU8CBL`). See
[DE25 kit HIL](de25-kit-hil.md).

**Bare-metal FesOS is the intended primary DE25 OS**
([ADR 0004](adr/0004-de25-fesos-primary-linux-backup.md)). DE25 Linux
stays the backup path for recovery and hardware validation until FesOS
passes the OS-contract exit gate: OS-contract conformance plus automated
DE25 kit HIL. FesOS image builds still require the Makefile gate
`FES_EXPERIMENTAL_DE25_EMBEDDED=1`. That flag is a build interlock. It
does not mean FesOS has already replaced Linux.

**DE10-Nano remains supported.** Nightly qualification still builds and
kit-tests DE10 cells ([nightly qualification](nightly-qualification.md)).
The parent `make` default is still the DE10 `native-integration-dev`
package-only image. That default is a build convenience. DE10 is no
longer the only supported board. DE10-Nano is board tier 1. DE25-Nano
stays board tier 2 until its shell hosts every tier 1 machine and its
image passes update and recovery on hardware
([forward plan](plans/forward-plan.md#tiers)).

## What runs today

### DE25 HDMI+PR personas

`de25-hdmi-pr-shell-v1` keeps a persistent HDMI static shell and
hot-swaps core personas. The shell currently builds idle/MENU, ZX81,
486SX/`fes.pc386`, Pong, RISC-V, Spectrum, C64, PC/XT, Atari ST, Apple II,
PC/286, SG-1000, Coleco and SMS. Linux runtime and FesOS both drive
persona switches. See the
[HDMI+PR shell](../sources/misteross/boards/de25nano/hdmi_pr_shell/README.md).

A persona in that list means the shell can build and load that machine.
It does not by itself mean the matching catalog row, kit-acceptance
receipt, or public release exists.

### MiSTer ports on the DE25 MiSTer shell

Ports are pinned forks
([ADR 0011](adr/0011-mister-ports-as-forks.md),
[config/cores.toml](https://github.com/fes-system/fes-distribution/blob/main/config/cores.toml),
[porter guide](mister-ports.md)). Main currently pins:

| Core id | Fork | Release scope in `cores.toml` |
| --- | --- | --- |
| `mister.template` | `fes-system/Template_MiSTer` | held-back |
| `mister.nes` | `fes-system/NES_MiSTer` | v2 |
| `mister.snes` | `fes-system/SNES_MiSTer` | v2 |
| `mister.gba` | `fes-system/GBA_MiSTer` | v2 |

Those four pins are the ports the farm is told to build. Runtime and
FogCast also launch PSX discs (`mister.psx`) and Neo Geo `.neo`
cartridges and MAME set zips (`mister.neogeo`) on the DE25 MiSTer shell. Neither of those
two cores is pinned in `config/cores.toml`. The runtime support matrix
records no PSX kit run yet.

The 29 November 2026 DE10 Kit A NES record used an unmodified upstream
NES RBF. That record is DE10 evidence for that artifact. The current
DE25 `mister.nes` pin is a separate cell.

### Native cores

Native machines still live mostly in this tree under
`sources/misteross/cores/`. Spectrum already reads recipes from its
in-tree family file
`sources/misteross/cores/fes-spectrum/fes/core.toml`.
[ADR 0013](adr/0013-native-cores-in-family-repositories.md) moves each
family to `fes-system/fes-<family>`. No native family repository is
pinned in `config/cores.toml` yet. After the split,
[ADR 0015](adr/0015-fes-is-a-leaf-distribution-repository.md) makes fes a
leaf and puts the ship list in `fes-system/fes-distribution`. That
distribution repository is the accepted destination; this tree still
holds the pins, catalog spec and in-tree families.

The default image carries the OS, kit software and MENU display
firmware. Playable cores install from the catalog.

Registered DE25 Quartus Pro recipes currently include `fes.menu`, the
ZX81 family (`fes.zx81`, `fes.zx80`, `fes.ts1000`, `fes.ts1500`),
`fes.spectrum` (the DE25 Spectrum producer also builds `fes.spectrum128`,
`fes.spectrum-plus3` and `fes.pentagon`), `fes.atari-st`, `fes.c64`,
`fes.pcxt-dos`, `fes.ramtest`, `fes.pc386` and `fes.pcp5`. Use the
[recipe registry](../config/core-recipes.toml) and the Spectrum family
file for the exact set.

DE25 tier 1 progress on the [support matrix](support-matrix.md) is
uneven. Kit-accepted cells today are `fes.zx81`, `fes.zx80`,
`fes.ts1500`, `fes.atari-st`, `fes.pcxt-dos` and `fes.pc386`. Sealed
cells include `fes.ts1000` and the Spectrum family plus `fes.c64`.
Update and recovery on DE25 hardware is still open.

### PCP5 and the pc386 x86 cores

The PC family in this tree is:

- `fes.pcxt-dos` — PC/XT FreeDOS, DE10 Quartus Lite and DE25 Quartus Pro
- `fes.pc286` — experimental DE10 286; HDMI+PR also builds a PC/286 persona
- `fes.pc386` — 386 AT machine, DE10 Quartus Lite and DE25 Quartus Pro;
  the HDMI+PR persona is 486SX
- `fes.pcp5` — DE25-only Pentium-class PC, registered Quartus Pro recipe,
  development only, with no first-party catalog entry

`fes.pc386` is registered on both boards. DE25 `486dx` kit smoke and
acceptance remain pending. PCP5 is bring-up work, not a catalog machine.

## User experience and software stack

**FogCast** is the host, game library, host services and network-facing
target agent. **Tenfoot on the kit is the sole interactive UI**
([ADR 0003](adr/0003-tenfoot-sole-interactive-ui.md)). The host still
serves a versioned JSON API and a minimal zero-JS status page at `/`.
The old browser SPA is retired.

A new kit with no first-run marker opens Tenfoot setup: controllers,
network when needed, update, then either a guided path or Ready. The
guided path includes **Pick your systems** when the kit has a network.
The practical guide is [Catalog and first-run](catalog-and-first-run.md).

Catalog v2 is the official signed catalog
(`org.fes.official`, `https://catalog.fes-system.org/v2/{channel}`).
[ADR 0007](adr/0007-core-release-is-a-signed-catalog-entry.md) makes a
release a signed catalog entry. [ADR 0014](adr/0014-firmware-from-the-catalog.md)
moves free firmware and disks onto catalog entries. Kit software still
stages the current bundled set (Amstrad Spectrum ROMs, EmuTOS, the PC/XT
FreeDOS disk) until every channel can read those entries.
`config/catalog-v2/official.toml` currently lists native `fes.*` cores
only. It has no `[[firmware]]`, `[[starter_games]]` or `[[os_images]]`
entries.

FesOS still has no catalog firmware store
([ADR 0014](adr/0014-firmware-from-the-catalog.md)) and keeps bundled
files until it does.

## What works now vs what is still in active development

Use the left column for public copy. Treat the right column as in
progress, even when a demo, persona or host path already exists.

| Works now | Still in active development |
| --- | --- |
| Two-board tree: DE25-Nano primary, DE10-Nano still built and kit-tested in nightly gates | DE25-Nano remains board tier 2; DE25 update and recovery on hardware is still open |
| DE25 Linux images, dual-boot cards, and FesOS as the intended primary DE25 OS | FesOS has not passed the ADR 0004 exit gate; image builds still need `FES_EXPERIMENTAL_DE25_EMBEDDED=1`; DE25 Linux is still required for recovery and HIL |
| HDMI+PR shell builds the personas listed above; Linux and FesOS can switch them | Persona presence is not kit-acceptance or a public release; ADR 0015's per-family persona contract waits for a working proof |
| Native cores registered for DE10 and, where listed, DE25; default images ship MENU only | Most native families are still in this tree; no `fes-<family>` repository is pinned; `fes-distribution` is decided and not yet the live ship list |
| MiSTer port pins for Template, NES, SNES and GBA on DE25 | Template is held-back; NES, SNES and GBA are v2 scope (GBA: occasional white start, fes-system/fes#697); PSX and Neo Geo launch paths exist without pins; PSX has no kit run recorded |
| Tenfoot first-run, Home, Systems, catalog install, and kit software updates | Catalog firmware and starter-game readers exist; the official spec still publishes neither; bundled firmware still ships in kit software |
| PCP5 and pc386 recipes exist; pc386 is kit-accepted on DE25 for the recorded `486sx` package | PCP5 is development-only and absent from the catalog; DE25 `486dx` acceptance is pending; `fes.pc286` is experimental and held back |
| Signed catalog v2, channels, and Tenfoot as the kit UI | A tagged public release is still tracked on current `fes-system/fes` issues and milestones |

Public posts can say FES is an open FPGA platform with a DE25-Nano
focus, a catalog, and a living-room UI. They should name specific
machines only with the standing on this page, [core status](core-status.md)
and the [support matrix](support-matrix.md). They should not say that
FesOS has replaced Linux, that every HDMI+PR persona is a released
product, that NES/SNES/GBA/PSX are finished catalog systems, or that
firmware already comes from the published catalog.

## Where to read more

| Topic | Page |
| --- | --- |
| Catalog, starter games, first-run and the room API | [Catalog and first-run](catalog-and-first-run.md) |
| Developer setup | [Getting started](getting-started.md) |
| Core ABI and standing | [Core status](core-status.md) |
| Boards, toolchains and tiers | [Core support matrix](support-matrix.md) |
| Roadmap | [Forward plan](plans/forward-plan.md) |
| Decisions | [ADRs](adr/README.md) |
