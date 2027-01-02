# What FES is today

This page is the public overview of FPGA Emulation System (FES) as it
actually stands. Use it for the website, videos and social posts. It was
checked on 2 January 2027 against `main`, the pins and catalog spec in
[fes-distribution](https://github.com/fes-system/fes-distribution), and the
live catalogs.

This is the only overview page that lists cores and ports. The
[README](../README.md), the [documentation index](README.md) and the
[project map](project-map.md) link here instead of keeping their own lists.
CI (`scripts/check_doc_links.py`) fails when a core in
[config/core-recipes.toml](../config/core-recipes.toml) is missing from this
page. It can't see the ports, which are pinned in
[fes-distribution](https://github.com/fes-system/fes-distribution/blob/main/config/cores.toml).
So the rest is kept by hand: a change that makes a sentence wrong updates it in
the same PR, and a PR that pins a new port there adds its row here.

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
  [fes-zx81](https://github.com/fes-system/fes-zx81),
  [fes-c64](https://github.com/fes-system/fes-c64) and
  [fes-cdi](https://github.com/fes-system/fes-cdi) have moved. fes no longer
  has a copy of any of them, and fes-distribution pins all five.
- [fes-amiga](https://github.com/fes-system/fes-amiga),
  [fes-model3](https://github.com/fes-system/fes-model3) and
  [fes-nds](https://github.com/fes-system/fes-nds) started in their own
  repositories, and fes-distribution pins them too.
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
| `fes.pcxt-dos` | PC/XT with FreeDOS | both | Catalog; built from fes-pc |
| `fes.pc386` | 386 and 486-class PC | both | Catalog; built from fes-pc |
| `fes.pcp5` | Pentium-class PC | DE25 | Nightly catalog; built from fes-pc |
| `fes.pc286` | 286 PC | DE10 | Nightly catalog; built from fes-pc |
| `fes.pong` | Pong | DE10 | Catalog; demo |
| `fes.ramtest` | RAM tester | both | Catalog; tool |
| `fes.cdi` | Philips CD-i 490 | DE25 | In no catalog; in development; built from fes-cdi. You supply the player's ROMs |
| `fes.amiga` | Amiga 500, 500+, 600, 1200, 4000 and CD32, PAL and NTSC | DE25 | Nightly catalog, one package per model; built from fes-amiga |
| `fes.model3` | Sega Model 3 arcade | DE25 | Nightly catalog; built from fes-model3. You supply the game ROMs |
| `fes.nds` | Nintendo DS | DE25 | Experimental cores feed; built from fes-nds |
| `fes.menu` | The kit's own menu display | both | Part of the image |

"Catalog" means Stable and Nightly. Some packages are marked held back: the kit
lists those only under Show all cores. On Nightly that is the fast Amiga 4000
pair and the Dreamcast.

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

Notes on the newer machines:

- **Dreamcast** (`sources/misteross/boards/de25nano/dreamcast`) has a DE25
  package that plays GDI discs. It is on Nightly, held back: it can freeze, and
  compatibility testing is under way
  ([tested software](../sources/misteross/boards/de25nano/dreamcast/tested-software.md)).
- **Amiga** ([fes-amiga](https://github.com/fes-system/fes-amiga)): A500, A500+,
  A600, A1200 (also with a 68030, with or without its maths chip), A4000 and
  CD32, PAL and NTSC. The fast A4000 pair is held back. The
  [test record](https://github.com/fes-system/fes-amiga/blob/main/cores/fes-amiga/docs/tested-software.md)
  lists the titles, and the
  [board page](https://github.com/fes-system/fes-amiga/blob/main/boards/de25nano/amiga/README.md)
  says what is untried.
- **Sega Model 3** ([fes-model3](https://github.com/fes-system/fes-model3)): a native family repository with a sealed DE25 package that runs Step 1.0 (*Virtua Fighter 3*, *Virtua Fighter 3 Team Battle*, *Sega Bass Fishing Deluxe*), Step 1.5 (*Virtua Striker 2*, *Scud Race*, *Scud Race Plus*, *Le Mans 24*, *The Lost World: Jurassic Park*), Step 2.0 (*Virtua Striker 2*, encrypted *Virtua Striker 2 '98*, encrypted *Fighting Vipers 2*, *Harley-Davidson and L.A. Riders*, encrypted *Cyber Troopers Virtual-On Oratorio Tangram*, *Ski Champ*, and *Sega Rally 2* with optional DSB2 MPEG audio), and Step 2.1 (encrypted *Virtua Striker 2 '99.1* / *'99*, encrypted *The Ocean Hunter*, encrypted *L.A. Machineguns*, encrypted *Emergency Call Ambulance*, encrypted *Magical Truck Adventure*, encrypted *Dirt Devils*, and DSB2 MPEG titles *Daytona USA 2*, *Daytona USA 2 - Power Edition*, *Star Wars Trilogy Arcade*, *Spikeout*, and *Spikeout Final Edition*) with live audio, 64 MiB VROM, and persistence. It is on Nightly, for the DE25 only; DE25 FesOS parity (ADR 0018) is tracked in [#1715](https://github.com/fes-system/fes/issues/1715) / [#1667](https://github.com/fes-system/fes/issues/1667).
- **Nintendo DS** ([fes-nds](https://github.com/fes-system/fes-nds)) targets
  DE25 first. Both guest processors run on the
  [shared ARM and Thumb RTL](../sources/misteross/cores/fes-common/rtl/arm/README.md).
  A [sealed development package on DE25](https://github.com/fes-system/fes/pull/1388#issuecomment-8125630309)
  ran two original cards. Beacon responded to buttons and pen input.
  The EEPROM test reloaded a 64 KiB save after Stop. All six raw
  captures matched simulation. The [paired SDL launcher](../sources/FogCast/docs/launcher-host.md#ds-play-in-the-paired-sdl-launcher)
  can select an installed core and a raw card, display both screens
  and send stylus input. The DS core is on the Experimental cores feed, not on
  Stable or Nightly.
  Commercial game compatibility is unqualified.

The [support matrix](support-matrix.md) has each core's toolchain, tier and
DE25 evidence, and [core status](core-status.md) its ABI and interfaces. Their
kit evidence names one exact package at a time, so a rebuilt core, such as the
three family cores, starts again there.

## MiSTer ports

All ports run on the DE25-Nano MiSTer shell. The [porter guide](mister-ports.md)
says how one is made.

The `mister.fes-pce` port runs headerless PC Engine and TurboGrafx-16
HuCards (`.pce`) and SuperGrafx cartridges (`.sgx`). PC Engine CD uses a
[separate disc library](../sources/FogCast/docs/core-package-library.md#pc-engine-cd)
and your own 256 KiB System Card. With matching DE25 kit software, the
read-only drive accepts a single Mode 1 ISO. CUE and CHD discs also need
a port with the mixed-mode drive. Extract archives before scanning.
The DE25 port has no save export.

DE25 Linux has eight JTFRAME packages in the experimental nightly catalog.
Choose **Sega OutRun** for Out Run (sitdown-upright, Rev B) or
**Sega Space Harrier** for Space Harrier (Rev A). The
[gameplay checks and package IDs](https://github.com/fes-system/fes-distribution/pull/134#issuecomment-8302257626)
cover Stage 1 of both games.

Choose **Sega System 16A** for Fantasy Zone (Rev A, World),
**Sega System 16B** for Golden Axe or **Sega System 18** for Shadow
Dancer (World). The Capcom packages cover CPS-1, CPS-1.5 and CPS-2.
See the [checks for these six packages](https://github.com/fes-system/fes-distribution/pull/105#issuecomment-8269148158).

Use your own arcade ROM sets. FogCast can launch built-in sets such as
`outrun.zip` and `sharrier.zip` directly. For other sets supply the matching
JTCPS1, JTCPS15, JTCPS2, JTS16, JTS16B, JTS18, JTOUTRUN or JTHARIER MRA.
Hang-On (Rev A) uses JTHARIER. FogCast also recognises JTSHANON for Super
Hang-On ahead of nightly qualification.
JTS16 names System 16A. CPS-1.5 and CPS-2
also need the QSound data named by the MRA. On System 16A and 16B
the optional **Board status** setting shows startup progress and memory
checks on the native video output.
[FesOS System 16B loading](https://github.com/fes-system/fes/issues/1678)
tracks the corresponding indexed MRA transfers and kit tests on FesOS.

| Core id | Machine |
| --- | --- |
| `mister.nes` | NES |
| `mister.snes` | SNES |
| `mister.gba` | Game Boy Advance |
| `mister.megadrive` | Mega Drive |
| `mister.neogeo` | Neo Geo |
| `mister.pengo` | Pengo |
| `mister.taitosj` | Taito SJ arcade |
| `mister.timepilot` | Time Pilot |
| `mister.ladybug` | Lady Bug |
| `mister.arkanoid` | Arkanoid |
| `mister.gameboy` | Game Boy and Game Boy Color |
| `mister.psx` | PlayStation |
| `mister.svi328` | Spectravideo SVI-328 |
| `mister.pacman` | Pac-Man arcade |
| `mister.n64` | Nintendo 64 |
| `mister.megacd` | Mega-CD / Sega CD |
| `mister.colecovision` | ColecoVision and SG-1000 |
| `mister.jtcps1` | Capcom CPS-1 |
| `mister.jtcps15` | Capcom CPS-1.5 |
| `mister.jtcps2` | Capcom CPS-2 |
| `mister.jts16` | Sega System 16A |
| `mister.jts16b` | Sega System 16B |
| `mister.jts18` | Sega System 18 |
| `mister.fes-pce` | PC Engine, TurboGrafx-16, SuperGrafx and PC Engine CD |
| `mister.jtoutrun` | Sega OutRun arcade |
| `mister.jtharier` | Sega Space Harrier arcade |
| `mister.ninjakun` | Ninja-Kun arcade |
| `mister.sprint1` | Sprint 1 arcade |
| `mister.sprint2` | Sprint 2 arcade |
| `mister.superbreakout` | Super Breakout arcade |
| `mister.ultratank` | Ultra Tank arcade |
| `mister.rshnatk` | Rush'n Attack arcade |
| `mister.solomonskey` | Solomon's Key arcade |
| `mister.template` | MiSTer's template core |

This list tracks distribution pins. On 2 January 2027 the nightly catalog
had every port above except the Game Boy Advance, Mega-CD, Ultra Tank
and the template core. The stable catalog had only the NES.

Which games were tested on each core, with the result, is on the
systems pages of [fes-system.org](https://fes-system.org/cores/). The records
are `tested.toml` files, in the
[format the website documents](https://github.com/fes-system/website/blob/main/docs/tested-toml.md).

## Catalogs

The official catalog is signed and served at
`https://catalog.fes-system.org/v2/{channel}`
([ADR 0007](adr/0007-core-release-is-a-signed-catalog-entry.md)). For a live
list per board, read the
[systems page](https://fes-system.org/cores/). On 2 January 2027:

| | Stable | Nightly |
| --- | --- | --- |
| Native cores | The ZX81, Spectrum, C64, Atari ST, PC/XT, 386, Pong and RAM tester, with older one-per-model packages for the ZX81, Spectrum and C64 families | The same machines with one core per family, plus the 286, the Pentium-class PC, the Amigas, Model 3 and the Dreamcast (held back) |
| MiSTer ports | NES | 27 ports |
| Kit software | DE10 and DE25 | DE10 and DE25 |
| OS images | None | DE10 and DE25 Linux |
| Firmware | EmuTOS and the FreeDOS disk | The same |
| Starter games | Two NES games | The same |

A merge to fes or fes-distribution never changes stable. Moving something
there is a separate step.

Kits also know a second catalog, Experimental cores, which is off until someone
turns it on under **Settings › Updates**. It is for untested builds, one core
at a time ([ADR 0017](adr/0017-experimental-cores-feed.md)).

Free firmware (the Spectrum ROMs, EmuTOS and the FreeDOS disk) still ships in
kit software. [ADR 0014](adr/0014-firmware-from-the-catalog.md) moves it to the
catalog. Both catalogs now list EmuTOS and the FreeDOS disk; the Spectrum ROMs
are not there yet.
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
- CD-i or the Nintendo DS is on Stable or Nightly, or that the Dreamcast is
  finished.
- The Amiga, Model 3 or any port except the NES is on Stable.
- A nightly core is a stable release.
- All firmware comes from the catalog.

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
