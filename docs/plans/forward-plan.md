# FES forward plan

**Status:** current roadmap, updated 2 January 2027 against `fes-system/fes`
main and `fes-system/fes-distribution`. Earlier text dated 13–23 November 2026
described a DE10-first four-computer v1 that this project has outgrown.
Accepted ADRs are the decision record; this page says where the live tree is
and what defines the DE25-led `v1` public release.

## The short version

FES is a two-board platform with a signed catalog and living-room UI on top.

- **DE25-Nano** is the primary board. Bare-metal FesOS and DE25 Linux are
  co-equal first-class OSes with mandatory dual-OS parity for new features
  ([ADR 0018](../adr/0018-de25-dual-os-parity.md), superseding
  [ADR 0004](../adr/0004-de25-fesos-primary-linux-backup.md)) and a shared
  pure-Go DE25 runtime ([ADR 0019](../adr/0019-shared-go-de25-runtime-and-flows.md)).
- **DE10-Nano** is the lite option and stays supported. Nightly
  qualification still builds and kit-tests DE10 cells. The parent `make`
  default is still the DE10 package-only image.
- **The first public release (`v1`) leads with the DE25-Nano** (Deano,
  26 December 2026; channel model decided 2 January 2027 — see
  [v1](#v1-de25-nano-first-de10-nano-as-the-lite-option) and
  [ADR 0021](../adr/0021-channel-quality-bars.md)), with the DE10-Nano
  shipping alongside as the lite edition. `v1` defines platform, display,
  UX, reliability and compliance gates rather than a fixed list of cores that
  goes out of date.
- **Channels state both machine fidelity and living-room polish**
  ([ADR 0021](../adr/0021-channel-quality-bars.md)): `Stable` works ~98% like
  the real thing across a wide range of games and apps *and* includes finished
  icons, in-play overlays/surrounds, and consistent button maps (no random
  button-guessing for Coin, Start or Pause); `Nightly` works like the real
  machine on a sampling of software while broader testing or UX polish
  continues; `Experimental` ([ADR 0017](../adr/0017-experimental-cores-feed.md))
  makes no promises.
- **Tenfoot on the kit** is the sole interactive UI
  ([ADR 0003](../adr/0003-tenfoot-sole-interactive-ui.md)).
- **Cores ship as signed catalog entries**
  ([ADR 0007](../adr/0007-core-release-is-a-signed-catalog-entry.md)).
  Firmware and disks follow the same catalog
  ([ADR 0014](../adr/0014-firmware-from-the-catalog.md)), and bleeding-edge
  per-core builds publish to the opt-in Experimental cores feed
  ([ADR 0017](../adr/0017-experimental-cores-feed.md)).
- **Native families and MiSTer ports live outside fes.** Families live in
  `fes-system/fes-<family>` ([ADR 0013](../adr/0013-native-cores-in-family-repositories.md)),
  able to bundle sandboxed ARM routines via `fes.appcore.v1`
  ([ADR 0020](../adr/0020-de25-appcore-hybrid-execution.md)). Ports are pinned
  forks on the DE25 MiSTer shell
  ([ADR 0011](../adr/0011-mister-ports-as-forks.md)). `fes` is the platform
  repository and `fes-system/fes-distribution` lists what ships
  ([ADR 0015](../adr/0015-fes-is-a-leaf-distribution-repository.md)).

The November plan's five contracts (board package, core port, package
identity, runtime backend, OS contract) remain the architecture target. They
are not restated here as unfinished November measurements.

## Where the tree is now

Verified against `fes-system/fes` and `fes-system/fes-distribution` on
2 January 2027. [What FES is today](../what-fes-is-today.md) lists every core
and port.

| Area | Current state |
| --- | --- |
| Organization | Live work is `fes-system/fes` ([ADR 0005](../adr/0005-new-org-fresh-repositories.md)). `LICENSE` is GPL-3.0-or-later. |
| DE25 OS | FesOS (`platform/embedded/`) and DE25 Linux (`image/`) are co-equal first-class OSes ([ADR 0018](../adr/0018-de25-dual-os-parity.md)), converging on shared pure-Go `platform/de25runtime` ([ADR 0019](../adr/0019-shared-go-de25-runtime-and-flows.md), `#1858`). Zero-QSPI dual-boot SD images share one `FESDATA3` library/save partition (`#1460`). |
| DE25 shells & hybrid ABI | Persistent HDMI+PR shell `de25-hdmi-pr-shell-v1` loads personas. The DE25 MiSTer shell runs pinned ports. Full-chip native recipes build catalog packages. `fes.appcore.v1` ([ADR 0020](../adr/0020-de25-appcore-hybrid-execution.md)) exposes sandboxed Cortex-A55/A76 slots and coherent L3 arenas. |
| Native cores | `fes-spectrum`, `fes-atari-st`, `fes-zx81`, `fes-c64` and `fes-cdi` have moved out of `fes`; `fes-amiga`, `fes-model3` and `fes-nds` started in their own repositories. ZX81, Spectrum and C64 are one core per family. PC families (`fes-pcxt`, `fes-pc286`, `fes-pc386`, `fes-pcp5`) and Dreamcast remain in-tree. |
| Core ABI | [ADR 0016](../adr/0016-unified-core-abi-and-declarative-slots.md) (`fes.core` 2.0) is accepted with its pilot on `main`; shipping cores migrate incrementally. |
| Distribution | [fes-distribution](https://github.com/fes-system/fes-distribution) owns all core pins, the Catalog v2 spec and distribution qualification ([ADR 0015](../adr/0015-fes-is-a-leaf-distribution-repository.md)). |
| MiSTer ports | 30+ pinned forks on the DE25 MiSTer shell, with 27 qualified on `nightly` as of 2 January 2027 ([list](../what-fes-is-today.md#mister-ports)). |
| x86 | `fes.pcxt-dos`, `fes.pc286`, `fes.pc386` (defaulting to 125.33 MHz `486dx` on DE25) and DE25 `fes.pcp5` are registered. |
| Catalog | Default images install MENU only; playable cores install from `catalog.fes-system.org/v2/{channel}` plus opt-in `v2/experimental-cores` ([ADR 0017](../adr/0017-experimental-cores-feed.md)). `EmuTOS`, `FreeDOS` and two NES starter games are live; no downloadable flashable SD image is published yet. |
| Display | DE25 supports 720p60 and 720p50 (`74.25 MHz`) with ARM64 NEON `cpu-hdmi` scaling/CRT filters and FPGA EDID readback; `1080p60`/`1080p50` (`148.5 MHz`, `#877`) is required for `v1`. |
| Nightly | The farm rebuilds a cell when that core's owned inputs or a declared major interface change. DE10 and DE25 cells both qualify. Shared RTL reaches a core at its next build. |
| Toolchains | DE10 OSS is Yosys + nextpnr. DE10 ZX81 family, PC/XT, pc286 and pc386 use Quartus Lite. DE25 uses Quartus Pro 26.3. GPU fits go through `gpu-run`. |

## Contract 2: the core port and the board shell

A core is a machine behind a board shell. DE25 already has two shells in
tree: the persistent HDMI+PR shell and the MiSTer port shell. Native DE25
recipes still carry per-core board tops. The remaining work is to finish the
shared port so a new board costs a board package and a new core costs a
core, then delete forked board RTL.

Until ADR 0015's persona-contract proof lands, the HDMI+PR shell keeps
building the personas fes holds.

## Contract 5: the OS contract

The userland needs a small OS surface: load a bitstream, map granted memory,
scan out a frame, read input, mount data, select a boot slot, kick a
watchdog, bring up a network.

Today that surface has three implementations:

1. DE10 Linux (Buildroot, ARMv7).
2. DE25 Linux (Buildroot + Terasic BSP, AArch64), co-equal DE25 OS.
3. DE25 FesOS (`platform/embedded/`), co-equal DE25 OS.

Under [ADR 0018](../adr/0018-de25-dual-os-parity.md) (superseding
[ADR 0004](../adr/0004-de25-fesos-primary-linux-backup.md)), DE25 Linux and
DE25 FesOS stay at parity as co-equal first-class OSes; every new DE25 feature
must land on both OSes, and DE25 Linux is not narrowed to recovery-only.

## Release cadence for software and cores

Releases are signed catalog entries with readable versions
([ADR 0007](../adr/0007-core-release-is-a-signed-catalog-entry.md)).
Channels and cadence follow [ADR 0009](../adr/0009-release-channels-and-cadence.md),
[ADR 0017](../adr/0017-experimental-cores-feed.md), and the machine-fidelity
channel bars in [ADR 0021](../adr/0021-channel-quality-bars.md):

| Channel | What it means for a `(core, board)` cell | Entry / update bar |
| --- | --- | --- |
| **`Stable`** (`v2/stable`, default) | **Works ~98% like the real machine AND feels like a finished living-room system.** A wide range of games and applications work with no major differences, paired with proper icons, working in-play Menu/loading/surround overlays, and consistent physical/FES button maps & legends (never guessing Coin, Start or Pause). | Sealed product build, conformance, broad `tested.toml` software coverage, declared saves working, UX/presentation & real-pad button-map signoff, and exact-byte kit HIL; regressions in fidelity or UX polish block updating that cell on `Stable`. |
| **`Nightly`** (`v2/nightly`) | **Works like the real machine.** A sampling of games and applications work on hardware, while some places or full `Stable` presentation/button-map polish still need testing or fixes. | Pinned in `fes-distribution`, passes timing/seal checks and automated farm/kit smoke plus initial `tested.toml` gameplay checks. |
| **`Experimental`** (`v2/experimental-cores`, opt-in) | **No promises — work in progress.** | Commit on the core repository's published branch builds and passes producer timing and seal checks ([ADR 0017](../adr/0017-experimental-cores-feed.md)). |

Release plans never freeze a static list of cores. Any native core or MiSTer
port enters or advances across channels independently as soon as that
`(core, board)` cell earns the bar. Live membership lives in the signed
catalogs, rendered on `fes-system.org/cores/` and summarized in
[What FES is today](../what-fes-is-today.md).

OS images follow the same channels
([ADR 0012](../adr/0012-os-images-follow-update-channels.md)):
`de10-nano.linux`, `de25-nano.linux`, `de25-nano.fesos`.
Signing uses an offline root and online channel keys
([ADR 0010](../adr/0010-signing-key-hierarchy.md),
[ADR 0017](../adr/0017-experimental-cores-feed.md)).
Images assemble from published packages, and a software change never rebuilds
a core it did not touch.

## Shell releases

A shell change is an ABI change. Version it, land it rarely, and reseal the
cells that shell hosts in one farm run. Between shell releases, a core
rebuilds only its own cells.

On DE25 the HDMI+PR shell is the persona path. MiSTer ports sit on the
MiSTer shell, which ADR 0011 allows to become a persona adapter inside the
HDMI+PR shell.

## Tiers

Tiers apply to a **(core, board) cell**, and to boards.

| Tier | Meaning | Bar |
| --- | --- | --- |
| 1 | Release quality and supported | Sealed on the product lane; conformance passes in simulation and on a kit; a precommitted game corpus passes against a reference emulator; persistence as declared; regressions block any release that includes it |
| 2 | Supported preview | Sealed; conformance passes on a kit; known gaps and tested games listed; badged as Preview (or shown behind "Show all cores" when held back); regressions get an issue, not a block |
| 3 | Experimental | Builds and passes producer timing/seal checks; published to the opt-in Experimental cores feed ([ADR 0017](../adr/0017-experimental-cores-feed.md)); no gameplay promise |

Board tiers: DE10-Nano is tier 1. DE25-Nano is tier 2 until its shell hosts
every tier 1 machine and its image passes update and recovery on hardware.
Those two conditions are v1 work, because v1 leads with the DE25-Nano. A board
tier says what has been proved; it does not say which board comes first.

A tier is an internal engineering bar on a `(core, board)` cell. Public
channel placement follows [ADR 0021](../adr/0021-channel-quality-bars.md)
(`Stable`, `Nightly`, `Experimental`) rather than a fixed per-release core list.

Tier 1 set on DE10 (decided): ZX81 family, Spectrum family, C64, Atari ST, PC/XT and pc386. Pong and RAM Tester are utilities and demos, outside the ladder.
The native ColecoVision core left the ladder on 29 December 2026, when Deano chose the
MiSTer port instead; ports earn channel promotion through DE25 kit checks and `tested.toml` records rather than native matrix rows.

On 20 November 2026, Deano judged the remaining #1494 pin-timing uncertainty
non-blocking for DE10 pc386 tier 1. #1494 stays open; this disposition is not a
pin-timing pass or board-level timing signoff.

On 20 November 2026, Deano waived Ultima VI's measured speaker-pitch
divergence at the pc386 286-12 preset as a tier-1 blocker on DE10, superseding
the 16 November decision. The
[pitch investigation](../validation/2026-11-15-pc386-u6-lute-pitch-cause/summary.md)
identifies a governor cost-model divergence but does not establish a fix. The
pitch discrepancy and its fix remain open as archive DeanoC/fes#2013;
the waiver is not a pitch pass. On 21 November 2026, Deano authorized accepting practical gameplay speed for
tier 1. For archive DeanoC/fes#1368 we accept Ultima VI walking and Ultima VII NPC pace with
documented timing exceptions. Ultima VI completed the reference route, but
guest key consumption and the kit/reference walking-speed ratio remain
undetermined. For Ultima VII, the kit's 8.733 s walk cycle was 26% shorter
than the 11.800 s cycle on the original 86Box reference (TopBench 40).
DOSBox 0.74-3, normal 386 core at 2,600 fixed cycles/ms, scored 51 in the
accepted 47–56 range and reached The Black Gate title screen. Its NPC period
remains unmeasured. Archive issues archive DeanoC/fes#1853 and archive DeanoC/fes#1866 track the comparison and discrepancy.
Physical 386 validation can follow when a machine is available (archive DeanoC/fes#2040).
The promotion covers the default governor on DE10.

A core may not be tier 1 on board B merely because it is on board A. With
the port and the shell model, promoting it should need a build and a kit run,
not RTL work.

The quality-tier checker in `docs/support-matrix.py` still cites the
sentences above. Do not reword those sentences without updating that
checker in the same change.

## The product

The product journey is: power on, see the shelf, pick something, play, stop,
come back. Tenfoot on the kit is the single UI.

### v1: DE25-Nano first, DE10-Nano as the lite option

On 26 December 2026 Deano chose to lead the first public release with the
DE25-Nano and ship the DE10-Nano beside it as the lite option. On
2 January 2027 Deano replaced November's fixed four-computer `v1` list
([v1 first-boot and setup](v1-first-release-first-boot-setup.md)) with
evergreen channel quality bars ([ADR 0021](../adr/0021-channel-quality-bars.md)):
`v1` ships when the **platform, display, UX, reliability, and legal gates**
below pass and the `Stable` catalog carries an audited set of DE25 (and DE10
Lite) machines that truly meet the `Stable` bar — while `Nightly` and opt-in
`Experimental` remain one setting away in Tenfoot for newer machines.

#### `v1` exit gates

1. **Channel honesty & `Stable` fidelity + UX audit ([ADR 0021](../adr/0021-channel-quality-bars.md)):**
   - Every `(core, board)` cell in `Stable` meets **both** halves of the `Stable` bar: **~98% real-machine fidelity across a wide game/app library** (`tested.toml` + exact-byte kit HIL) **and complete living-room polish** (proper system icon, clean presentation metadata and BIOS/media prompts, working in-play Menu/loading/surround overlays, and consistent physical/FES button maps with pad-matched legends so players never guess Coin, Start, Pause or Exit). Existing `Stable` entries missing either half stay on `Nightly` until closed; any core or MiSTer port that passes both promotes to `Stable` immediately.
   - At `v1` cut, DE25 `Stable` spans enough home computers, x86 PCs, and console/arcade systems to demonstrate why Agilex 5 leads the platform, while `Nightly` (sampling of games working) and opt-in `Experimental` (work in progress, no promises) expose the fast-moving frontier honestly.
2. **Downloadable Zero-QSPI Dual-Boot SD Card Image (`fes-system.org/install`):**
   - Publish a verified, flashable `.img.xz` for a factory-stock DE25-Nano (no JTAG or QSPI reflash) carrying **both** co-equal DE25 OSes ([ADR 0018](../adr/0018-de25-dual-os-parity.md), [de25-dualboot](../de25-dualboot.md), `#1460`) sharing one `FESDATA3` game library, core store, save directory and Tenfoot preference state, alongside a DE10-Nano Linux `.img.xz` for the lite edition.
   - Add a **1-click OS Mode switcher in Tenfoot `Settings`** (`FesOS` ↔ `DE25 Linux`) with automatic watchdog/panic fallback to Linux.
   - **Default boot slot gate:** FesOS boots by default once `#1667` Phase 1+2 parity and `#1858` shared pure-Go runtime close *and* measured hardware benchmarks demonstrate FesOS's ~3–5 s cold boot and deterministic low-latency USB input (`eff0` direct polling + `cpu-hdmi` `beam`/`stripe` scanout) against Linux. Until both hold, the dual-boot card defaults to DE25 Linux with 1-click reboot into FesOS.
3. **1080p HDMI Output (`#877`):**
   - Support `1080p60` and `1080p50` (`148.5 MHz`, the ADV7513 transmitter ceiling) alongside `720p60` and `720p50` (`74.25 MHz`) in `Settings › Display` on both DE25 Linux and FesOS, with FPGA EDID detection, 15-second revert fallback, sustained 60 Hz dual-Cortex-A76 `cpu-hdmi` scaling/CRT filters (including `1440×1080` 4:3 active-box scanout), `2 × 8 MiB` scanout DMA slots, and zero DDR scanout FIFO underflows (`#1105`, `#1905`).
4. **Session, Update and Recovery Hardening (DE25 Board Tier 1 Gate):**
   - Close rapid Stop-to-relaunch `MISTER_UNAVAILABLE` refusals (`#1670`).
   - Close large-library (`>250 MB` `library.sqlite3`) software-switch rollback timeouts (`#2127`).
   - Close 3-strike scanout memory-stall `reboot_required` lockouts (`#1105`).
   - Close first-import Home game-list misses (`#2007`) and `>60 fps` rotated arcade frame drops (`#973`).
   - Pass end-to-end hardware A/B update and rollback checks on DE25 and DE10.
5. **60-Second Out-of-Box Play ([ADR 0014](../adr/0014-firmware-from-the-catalog.md)):**
   - Publish permitted free firmware (`EmuTOS 1.4`, `FreeDOS`, Amstrad `Spectrum` ROMs, `FES Open C64`) and free starter games/demos in `Stable` so a fresh networked card plays out of **Pick your systems** without user-supplied ROM files.
6. **GPL / LGPL Redistribution Compliance ([licensing gaps](../licensing/README.md#gaps)):**
   - Publish corresponding source archives for DE25 and DE10 card images (`#79`, `#80`) and `emutos-src-1.4.tar.gz` beside binary downloads, generate `NOTICE` and `SOURCE.md` into every GPL/LGPL `.fcore` package, replace remaining `DeanoC/fes` URLs with `fes-system/*`, and resolve `pc386-native-capture-reader` LGPL-2.1 §6 `glibc` compliance.

## Sequence

| Milestone | Scope | Exit & Rollout Gate |
| --- | --- | --- |
| **M1: Stability, 1080p & Compliance** | Close `#1670`, `#2127`, `#1105`, `#2007`, `#973`; land `#877` (`1080p60`/`1080p50` `cpu-hdmi` + scanout); finish `#79`/`#80` source bundles and `.fcore` licence notices. | Sustained multi-core switching at 1080p60 on DE25 with zero underflows and compliant binary/source packaging. |
| **M2: Dual-OS Parity, Latency Proof & Dual-Boot Card** | Close `#1667` Phase 1+2 and `#1858` shared Go DE25 runtime; add Tenfoot OS-mode toggle; benchmark FesOS vs. Linux boot time and end-to-end USB-to-HDMI latency; assemble verified Zero-QSPI dual-boot `.img.xz`. | One downloadable Zero-QSPI DE25 SD image booting cleanly on stock hardware with measured FesOS latency evidence. |
| **M3: Channel Audit & Public Preview (Influencer Wave 1)** | Audit `Stable` cells against the ~98% bar ([ADR 0021](../adr/0021-channel-quality-bars.md)) and promote ready DE25 / DE10 cores and ports; publish catalog firmware & starter games; verify `Nightly` and opt-in `Experimental` switching in Tenfoot. | Public Preview SD image ready to seed to technical FPGA & architecture creators (*Wave 1*), who can test `Stable` plus `Nightly` / `Experimental` frontiers. |
| **M4: `v1.0` General Release (Influencer Wave 2)** | Fold in Wave 1 TV/controller/NAS feedback; pass exact-artifact DE25 + DE10 Lite A/B update and recovery checks; publish final images, checksums, quickstart and source archives on `fes-system.org/install`. | Tagged `v1.0` DE25-led public release + DE10 Lite edition, ready for broad retro & living-room media (*Wave 2*). |

## After v1

1. **Continuous `Experimental` → `Nightly` → `Stable` promotions ([ADR 0021](../adr/0021-channel-quality-bars.md)).** Advance cores and ports independently as their `tested.toml` software coverage and hardware fidelity reach each channel's bar, and expand `fes.appcore.v1` ([ADR 0020](../adr/0020-de25-appcore-hybrid-execution.md)) hybrid cores.
2. **Consumer peripheral & wireless breadth (`#1667` Phase 3).** USB Wi-Fi + Tenfoot/phone Wi-Fi onboarding, plug-and-play exFAT/NTFS USB storage scan prompts, USB/Bluetooth audio & MIDI, and expanded controller/dongle drivers across DE25 Linux and FesOS.
3. **Unified native ABI & persona convergence.** Migrate shipping native cores onto `fes.core` 2.0 ([ADR 0016](../adr/0016-unified-core-abi-and-declarative-slots.md)) and expand persistent `de25-hdmi-pr-shell-v1` instant-switch coverage.
4. **In-play experience & physical ecosystem.** Save states as a declared core-port capability, per-game input profiles, menu audio (`#211`), and recommended 3D-printable DE25-Nano living-room enclosures on `fes-system.org/hardware`.

## Decisions

The binding architecture and release decisions are recorded in the ADRs:

1. Fresh organization repositories ([ADR 0005](../adr/0005-new-org-fresh-repositories.md), [ADR 0006](../adr/0006-platform-monorepo-and-satellite-repositories.md)).
2. Signed catalog releases, ABI lock, channels, signing keys, and machine-fidelity channel bars ([ADR 0007](../adr/0007-core-release-is-a-signed-catalog-entry.md)–[ADR 0010](../adr/0010-signing-key-hierarchy.md), [ADR 0017](../adr/0017-experimental-cores-feed.md), [ADR 0021](../adr/0021-channel-quality-bars.md)).
3. Tenfoot is the sole interactive UI ([ADR 0003](../adr/0003-tenfoot-sole-interactive-ui.md)).
4. DE25 dual-OS parity for FesOS and Linux ([ADR 0018](../adr/0018-de25-dual-os-parity.md), superseding [ADR 0004](../adr/0004-de25-fesos-primary-linux-backup.md)) over a shared pure-Go DE25 runtime ([ADR 0019](../adr/0019-shared-go-de25-runtime-and-flows.md)).
5. MiSTer ports as pinned forks ([ADR 0011](../adr/0011-mister-ports-as-forks.md)).
6. OS images follow update channels ([ADR 0012](../adr/0012-os-images-follow-update-channels.md)).
7. Native cores in family repositories ([ADR 0013](../adr/0013-native-cores-in-family-repositories.md)) with unified `fes.core` 2.0 slots ([ADR 0016](../adr/0016-unified-core-abi-and-declarative-slots.md)) and `fes.appcore.v1` tight-coupled hybrid execution ([ADR 0020](../adr/0020-de25-appcore-hybrid-execution.md)).
8. Firmware from the catalog ([ADR 0014](../adr/0014-firmware-from-the-catalog.md)).
9. fes is a leaf platform repository; `fes-distribution` lists what ships ([ADR 0015](../adr/0015-fes-is-a-leaf-distribution-repository.md)).
10. Quartus where nextpnr closure is hard: DE10 ZX81 family, PC/XT, pc286, pc386; Quartus Pro 26.3 on DE25 ([Quartus-built cores](../design/quartus-cores.md)).
11. The DE10 quality ladder in [Tiers](#tiers) still cites the support matrix.

Do not start a second roadmap beside this page.
