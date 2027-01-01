# What FES is today

This page is the public overview of FPGA Emulation System (FES) as it
actually stands. Use it for the website, videos and social posts. It was
checked on 26 December 2026 against `main`, the pins and catalog spec in
[fes-distribution](https://github.com/fes-system/fes-distribution), and the
live catalogs.

This is the only overview page that lists cores and ports. The
[README](../README.md), the [documentation index](README.md) and the
[project map](project-map.md) link here instead of keeping their own lists.
CI (`scripts/check_doc_links.py`) fails when a core in
[config/core-recipes.toml](../config/core-recipes.toml) or a port in
[config/cores.toml](https://github.com/fes-system/fes-distribution/blob/main/config/cores.toml) is missing from this page, or a
port's release scope here is wrong. The rest is prose: a change that makes a
sentence wrong updates it in the same PR.

FES is unfinished in public. A core that builds, a core that passes a kit
test and a core in a catalog are three different results. Copy that treats
any of them as a finished consumer product overclaims.

## What FES is

FES is an open FPGA platform for classic computers, consoles and arcade
machines, descended from MiSTer. A kit boots its own living-room UI, installs
machines from a signed catalog, and plays without a second computer. Cores,
kit software and operating-system images update independently.

First-party source is GPL-3.0-or-later ([LICENSE](../LICENSE)). Cores come
from two places:

- **Native cores** (`fes.*`) are written for FES.
- **MiSTer ports** (`mister.*`) use the DE25-Nano MiSTer shell. Most are rebuilt
  from upstream sources. Each port keeps a licence record in its own repository.

## Repositories

| Repository | Holds |
| --- | --- |
| [fes](https://github.com/fes-system/fes) | The platform: UI, host, runtime, both boards' shells, FesOS, image builds, shared core parts, and the native cores that have not moved out yet |
| [fes-distribution](https://github.com/fes-system/fes-distribution) | What ships: the pinned fes commit, the core pins and the catalog spec |
| `fes-<family>` | One native core family each ([ADR 0013](adr/0013-native-cores-in-family-repositories.md)) |
| `<Core>_MiSTer` | One MiSTer port each, forked from the original core ([ADR 0011](adr/0011-mister-ports-as-forks.md)) |
| [fes-pce](https://github.com/fes-system/fes-pce) | Original GPL-2.0-or-later PC Engine components and a DE25 port on the `fes` branch |
| [jtcores](https://github.com/fes-system/jtcores) | Shared JTFRAME fork for Capcom CPS and Sega arcade boards |
| [website](https://github.com/fes-system/website) | fes-system.org |

The move out of fes is under way, not finished:

- [fes-spectrum](https://github.com/fes-system/fes-spectrum),
  [fes-atari-st](https://github.com/fes-system/fes-atari-st),
  [fes-zx81](https://github.com/fes-system/fes-zx81) and
  [fes-c64](https://github.com/fes-system/fes-c64) have moved. fes no longer
  has a copy of any of them. fes-distribution pins the first two; the ZX81's
  and the C64's pins wait for the fes pin there to pass their removals.
- [fes-amiga](https://github.com/fes-system/fes-amiga),
  [fes-model3](https://github.com/fes-system/fes-model3) and
  [fes-nds](https://github.com/fes-system/fes-nds) started in their own
  repositories.
- The other families are still under `sources/misteross/cores/`.
- The pins, catalog spec and nightly qualification live only in
  fes-distribution ([ADR 0015](adr/0015-fes-is-a-leaf-distribution-repository.md)).

CPUs and other parts that several cores use live in
`sources/misteross/cores/fes-common`, and a new general-purpose CPU starts
there. The shared 68000 already serves the Atari ST and the Amiga.

## Boards and operating systems

**DE25-Nano is the primary board** and the one for the bigger machines. Every
MiSTer port, the Pentium-class PC, and the CD-i, Dreamcast, Amiga and Model 3
work target it alone.

**DE10-Nano is the lite option.** It stays supported, and the nightly still
builds and kit-tests its cores: the home computers, the PCs up to the 386, and
the older consoles. It is also still what a plain `make` builds.

There are three operating-system images:

| Image | State |
| --- | --- |
| DE10-Nano Linux | Published on nightly |
| DE25-Nano Linux | Published on nightly. Co-equal first-class DE25 OS alongside FesOS ([ADR 0018](adr/0018-de25-dual-os-parity.md)) |
| DE25-Nano FesOS | FES's own bare-metal OS, co-equal first-class DE25 OS alongside DE25 Linux ([ADR 0018](adr/0018-de25-dual-os-parity.md), superseding [ADR 0004](adr/0004-de25-fesos-primary-linux-backup.md)). Nightly Contract 5 HIL qualifies `de25-nano.fesos` on Powerboat |

Both DE25 OSes are maintained at parity under [ADR 0018](adr/0018-de25-dual-os-parity.md)
(new DE25 features land on both, and existing gaps are tracked in the
[dual-OS parity plan](plans/forward-plan.md)). Neither replaces the other.

There is no public SD card image yet. A new card means a
[source build](bootable-media.md).

On paper the DE10-Nano is still board tier 1 and the DE25-Nano tier 2
([tiers](plans/forward-plan.md#tiers)). A tier says what has been proved, not
which board comes first. The first release
[leads with the DE25-Nano](plans/forward-plan.md#v1-de25-nano-first-de10-nano-as-the-lite-option),
so it waits for the DE25-Nano to reach tier 1.

## Native cores

| Core | Machine | Boards | State |
| --- | --- | --- | --- |
| `fes.zx81` | ZX81, ZX80, TS1000 and TS1500 | both | Catalog; built from fes-zx81 |
| `fes.spectrum` | Spectrum 48K, 128K, +3 and Pentagon | both | Catalog; built from fes-spectrum |
| `fes.c64` | Commodore 64 and 64C, PAL and NTSC | both | Catalog; built from fes-c64 |
| `fes.atari-st` | Atari 520ST | both | Catalog; built from fes-atari-st |
| `fes.pcxt-dos` | PC/XT with FreeDOS | both | Catalog |
| `fes.pc386` | 386 and 486-class PC | both | Catalog |
| `fes.pcp5` | Pentium-class PC | DE25 | Nightly catalog |
| `fes.pc286` | 286 PC | DE10 | Held back, experimental |
| `fes.pong` | Pong | DE10 | Held back; demo |
| `fes.ramtest` | RAM tester | both | Held back; tool |
| `fes.cdi` | Philips CD-i 490 | DE25 | In no catalog; in development; built from fes-cdi. You supply the player's ROMs |
| `fes.menu` | The kit's own menu display | both | Part of the image |

Boards are the ones with a registered recipe. "Held back" means the kit lists
the core only under Show all cores.

The RISC-V demo core (`fes.riscv`) and our own Apple II (`fes.apple2`), Master
System (`fes.sms`) and SG-1000 (`fes.sg1000`) cores were removed on 27 December
2026. Commit `031009ae` still has the source of all four. The DE10 RISC-V and
Apple II packages left both catalogs on 28 December; the other two were never in
one.

Our own ColecoVision core (`fes.coleco`, DE10-Nano only) was removed on 29
December 2026, after the MiSTer port `mister.colecovision` had played ten games
on the DE25-Nano. Commit `e4b6ccd3` still has its source. Its DE10 package
left both catalogs the same day.

**One core per family.** The ZX81, Spectrum and C64 families are one core
each, with the model as a setting. Nightly has them. Stable still has the older
packages, one per model.

In development, with no registered recipe and in no published catalog:

- **Dreamcast** (`sources/misteross/boards/de25nano/dreamcast`) has a DE25
  development package that plays GDI discs; compatibility testing is under way
  ([tested software](../sources/misteross/boards/de25nano/dreamcast/tested-software.md)).
- **Amiga** ([fes-amiga](https://github.com/fes-system/fes-amiga)): A500, A500+,
  A600, A1200 and CD32, PAL and NTSC. All ten have DE25 development packages that
  have run games on kits, and those with disks have started Workbench from floppy
  and hard disk. The
  [test record](https://github.com/fes-system/fes-amiga/blob/main/cores/fes-amiga/docs/tested-software.md)
  lists the titles, and the
  [board page](https://github.com/fes-system/fes-amiga/blob/main/boards/de25nano/amiga/README.md)
  says what is untried.
- **Sega Model 3** ([fes-model3](https://github.com/fes-system/fes-model3)): a native family repository with a sealed DE25 package that runs Step 1.0 (*Virtua Fighter 3*, *Virtua Fighter 3 Team Battle*, *Sega Bass Fishing Deluxe*), Step 1.5 (*Virtua Striker 2*, *Scud Race*, *Scud Race Plus*, *Le Mans 24*, *The Lost World: Jurassic Park*), Step 2.0 (*Virtua Striker 2*, encrypted *Virtua Striker 2 '98*, encrypted *Fighting Vipers 2*, *Harley-Davidson and L.A. Riders*, encrypted *Cyber Troopers Virtual-On Oratorio Tangram*, *Ski Champ*, and *Sega Rally 2* with optional DSB2 MPEG audio), and Step 2.1 (encrypted *Virtua Striker 2 '99.1* / *'99*, encrypted *The Ocean Hunter*, encrypted *L.A. Machineguns*, encrypted *Emergency Call Ambulance*, encrypted *Magical Truck Adventure*, encrypted *Dirt Devils*, and DSB2 MPEG titles *Daytona USA 2*, *Daytona USA 2 - Power Edition*, *Star Wars Trilogy Arcade*, *Spikeout*, and *Spikeout Final Edition*) with live audio, 64 MiB VROM, and persistence. It is pinned in the official catalog as `v2` / `supported` (DE25-only, via [fes-distribution#103](https://github.com/fes-system/fes-distribution/pull/103)); DE25 FesOS parity (ADR 0018) is tracked in [#1715](https://github.com/fes-system/fes/issues/1715) / [#1667](https://github.com/fes-system/fes/issues/1667).
- **Nintendo DS** ([fes-nds](https://github.com/fes-system/fes-nds)) targets
  DE25 first. Both guest processors run on the
  [shared ARM and Thumb RTL](../sources/misteross/cores/fes-common/rtl/arm/README.md).
  A [sealed development package on DE25](https://github.com/fes-system/fes/pull/1388#issuecomment-8125630309)
  ran two original cards. Beacon responded to buttons and pen input.
  The EEPROM test reloaded a 64 KiB save after Stop. All six raw
  captures matched simulation. The [paired SDL launcher](../sources/FogCast/docs/launcher-host.md#ds-play-in-the-paired-sdl-launcher)
  can select an installed core and a raw card, display both screens
  and send stylus input. The DS core remains outside the catalog.
  Commercial game compatibility is unqualified.

The [support matrix](support-matrix.md) has each core's toolchain, tier and
DE25 evidence, and [core status](core-status.md) its ABI and interfaces. Their
kit evidence names one exact package at a time, so a rebuilt core, such as the
three family cores, starts again there.

## MiSTer ports

All ports run on the DE25-Nano MiSTer shell. The [porter guide](mister-ports.md)
says how one is made.

The experimental `mister.fes-pce` port runs headerless PC Engine and TurboGrafx-16
HuCards (`.pce`) and SuperGrafx cartridges (`.sgx`). PC Engine CD uses a
[separate disc library](../sources/FogCast/docs/core-package-library.md#pc-engine-cd)
and your own 256 KiB System Card. With matching DE25 kit software, the
read-only drive accepts a single Mode 1 ISO. CUE and CHD discs also need
a port with the mixed-mode drive. Extract archives before scanning.
The DE25 port has no save export.

DE25 Linux has six experimental JTFRAME packages in the v2 nightly
catalog. Choose **Sega System 16A** for Fantasy Zone (Rev A, World),
**Sega System 16B** for Golden Axe or **Sega System 18** for Shadow
Dancer (World). The Capcom packages cover CPS-1, CPS-1.5 and CPS-2.
See the [gameplay checks and package IDs](https://github.com/fes-system/fes-distribution/pull/105#issuecomment-8269148158).

Use your own arcade ROM sets. FogCast can launch the built-in sets by
zip alone. For other sets supply the matching JTCPS1, JTCPS15, JTCPS2,
JTS16, JTS16B or JTS18 MRA. FogCast also recognises JTOUTRUN for OutRun
and JTHARIER for Space Harrier ahead of their nightly qualification. JTS16 names System 16A. CPS-1.5 and CPS-2
also need the QSound data named by the MRA. On System 16A and 16B
the optional **Board status** setting shows startup progress and memory
checks on the native video output.
[FesOS System 16B loading](https://github.com/fes-system/fes/issues/1678)
tracks the corresponding indexed MRA transfers and kit tests on FesOS.

| Core id | Machine | Release scope |
| --- | --- | --- |
| `mister.nes` | NES | v2 |
| `mister.snes` | SNES | v2 |
| `mister.gba` | Game Boy Advance | v2 |
| `mister.megadrive` | Mega Drive | v2 |
| `mister.neogeo` | Neo Geo | v2 |
| `mister.pengo` | Pengo | v2 |
| `mister.taitosj` | Taito SJ arcade | v2 |
| `mister.timepilot` | Time Pilot | v2 |
| `mister.ladybug` | Lady Bug | v2 |
| `mister.arkanoid` | Arkanoid | v2 |
| `mister.gameboy` | Game Boy and Game Boy Color | v2 |
| `mister.psx` | PlayStation | v2 |
| `mister.svi328` | Spectravideo SVI-328 | v2 |
| `mister.pacman` | Pac-Man arcade | v2 |
| `mister.n64` | Nintendo 64 | v2 |
| `mister.megacd` | Mega-CD / Sega CD | held-back |
| `mister.colecovision` | ColecoVision and SG-1000 | v2 |
| `mister.jtcps1` | Capcom CPS-1 | v2 |
| `mister.jtcps15` | Capcom CPS-1.5 | v2 |
| `mister.jtcps2` | Capcom CPS-2 | v2 |
| `mister.jts16` | Sega System 16A | v2 |
| `mister.jts16b` | Sega System 16B | v2 |
| `mister.jts18` | Sega System 18 | v2 |
| `mister.fes-pce` | PC Engine, TurboGrafx-16, SuperGrafx and PC Engine CD | held-back |
| `mister.template` | MiSTer's template core | held-back |

The scope is what the pin asks for, not proof of a release. On the morning of
26 December the nightly catalog had nine ports: every v2 port above except the
Game Boy Advance, the four that became v2 later that day (Game Boy,
PlayStation, SVI-328 and Pac-Man), the Nintendo 64 and both Capcom ports.
The stable catalog had only the NES.

Which games were tested on each core, with the result, is on the
systems pages of [fes-system.org](https://fes-system.org/cores/). The records
are `tested.toml` files, in the
[format the website documents](https://github.com/fes-system/website/blob/main/docs/tested-toml.md).

## Catalogs

The official catalog is signed and served at
`https://catalog.fes-system.org/v2/{channel}`
([ADR 0007](adr/0007-core-release-is-a-signed-catalog-entry.md)). For a live
list per board, read the
[systems page](https://fes-system.org/cores/). On 26 December 2026:

| | Stable | Nightly |
| --- | --- | --- |
| Native cores | One package per model for the ZX81, Spectrum and C64 families | One core per family, plus the Pentium-class PC and the 286 |
| MiSTer ports | NES | Nine ports |
| Kit software and OS images | None | DE10 and DE25 kit software, DE10 and DE25 Linux images |
| Firmware and starter games | None | None |

A merge to fes or fes-distribution never changes stable. Moving something
there is a separate step.

Kits also know a second catalog, Experimental cores, which is off until someone
turns it on under **Settings › Updates**. It is for untested builds, one core
at a time ([ADR 0017](adr/0017-experimental-cores-feed.md)).

Free firmware (the Spectrum ROMs, EmuTOS and the FreeDOS disk) still ships in
kit software. [ADR 0014](adr/0014-firmware-from-the-catalog.md) moves it to the
catalog. Kits can already read such entries, and none are published.
[FES Open C64](https://github.com/fes-system/fes-c64/blob/main/cores/fes-c64/openrom/README.md) builds a free
36 KiB replacement for manual selection and catalog staging. FesOS keeps
bundled files.

The standalone C64 1.2.0 sources add a writable 1541 and a TAP player.
The [disk and cassette guide](../sources/FogCast/docs/core-package-library.md#writable-c64-disks-and-cassettes)
covers library saves and playback. Check the installed package for
`fes.media.c64-disk-write` and `fes.media.c64-tape` before using them.
An earlier package with just the disk interface stays write-protected.

## Living-room software

**Tenfoot** on the kit is the only interactive UI
([ADR 0003](adr/0003-tenfoot-sole-interactive-ui.md)). Home has a GAMES and a
SYSTEMS tab, a retro theme, and one page per system. The old browser app is
gone; the host serves a JSON API and a plain status page.

A new kit opens setup: controllers, network if needed, update, then either a
guided path with **Pick your systems** or straight to Ready. See
[Catalog and first-run](catalog-and-first-run.md).

**FogCast** is the rest of the software around it: the game library, host
services and the target agent. It can also show a kit's picture and sound over
the network. A kit's games and media can be managed from its storage screen or
from a web page on the local network.

## How cores reach the screen on the DE25

Three shells exist side by side:

- The **MiSTer shell** runs the ports.
- The **[HDMI+PR shell](../sources/misteross/boards/de25nano/hdmi_pr_shell/README.md)**
  keeps HDMI running and swaps native cores ("personas") behind it. A persona
  shows that the shell can load that machine. It is not a kit pass or a catalog
  entry.
- **Full-chip builds** of native cores. These are what the catalog has today.

[ADR 0016](adr/0016-unified-core-abi-and-declarative-slots.md) replaces the
two older native core interfaces with one, `fes.core` 2.0. A pilot core is on
`main`; the shipping cores still use the older ones.

Builds use the open toolchain (Yosys and nextpnr) for most DE10 cores. The
DE10 ZX81, PC/XT, 286 and 386, and every DE25 core, use Quartus
([policy](design/quartus-cores.md)).

## Public copy

Say that FES is an open FPGA platform with a DE25-Nano focus, a catalog and a
living-room UI, and name machines with the state this page gives them.

Do not say that:

- FesOS has replaced Linux.
- An SD card image can be downloaded.
- Every HDMI+PR persona is a released product.
- The held-back ports, CD-i, Dreamcast, Amiga, Model 3 or Nintendo DS are in
  the catalog.
- A nightly core is a stable release.
- Firmware comes from the published catalog.

## Where to read more

| Topic | Page |
| --- | --- |
| Catalog, starter games, first-run and the room API | [Catalog and first-run](catalog-and-first-run.md) |
| Developer setup | [Getting started](getting-started.md) |
| Core ABI and standing | [Core status](core-status.md) |
| Boards, toolchains and tiers | [Core support matrix](support-matrix.md) |
| Family repositories | [Native core repositories](native-core-repos.md) |
| Roadmap | [Forward plan](plans/forward-plan.md) |
| DE25 App Cores (`fes.appcore.v1`) | [ADR 0020](adr/0020-de25-appcore-hybrid-execution.md) and [design](design/de25-appcore-hybrid.md) (Phases 1–4 implemented; Phase 4 adds `fes.fabric.de25-coherent-arena` 1.0) |
| Decisions | [ADRs](adr/README.md) |
