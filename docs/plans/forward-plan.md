# FES forward plan

**Status:** current roadmap, rewritten 20 December 2026 against `fes-system/fes`
main. Earlier text dated 13–23 November 2026 described a DE10-first tree that
this repository has left. Accepted ADRs are the decision record; this page
says where the live tree is and what remains.

## The short version

FES is a two-board platform with a catalog on top.

- **DE25-Nano** is the primary board. Bare-metal FesOS and DE25 Linux are
  co-equal first-class OSes with mandatory dual-OS parity for new features
  ([ADR 0018](../adr/0018-de25-dual-os-parity.md), superseding
  [ADR 0004](../adr/0004-de25-fesos-primary-linux-backup.md)).
- **DE10-Nano** is the lite option and stays supported. Nightly
  qualification still builds and kit-tests DE10 cells. The parent `make` default is still the DE10
  package-only image.
- **The first release leads with the DE25-Nano.** The DE10-Nano ships beside
  it as the lite option (Deano, 26 December 2026; see
  [v1](#v1-de25-nano-first-de10-nano-as-the-lite-option)).
- **Tenfoot on the kit** is the sole interactive UI
  ([ADR 0003](../adr/0003-tenfoot-sole-interactive-ui.md)).
- **Cores ship as signed catalog entries**
  ([ADR 0007](../adr/0007-core-release-is-a-signed-catalog-entry.md)).
  Firmware and disks follow the same catalog
  ([ADR 0014](../adr/0014-firmware-from-the-catalog.md)).
- **Native families and MiSTer ports leave fes.** Families move to
  `fes-system/fes-<family>` ([ADR 0013](../adr/0013-native-cores-in-family-repositories.md)).
  Ports are pinned forks on the DE25 MiSTer shell
  ([ADR 0011](../adr/0011-mister-ports-as-forks.md)). After the split, fes
  is a leaf and `fes-system/fes-distribution` lists what ships
  ([ADR 0015](../adr/0015-fes-is-a-leaf-distribution-repository.md)).

The November plan's five contracts (board package, core port, package
identity, runtime backend, OS contract) remain the architecture target. They
are not restated here as unfinished November measurements.

## Where the tree is now

Verified against this repository on 26 December 2026.
[What FES is today](../what-fes-is-today.md) lists every core and port.

| Area | Current state |
| --- | --- |
| Organization | Live work is `fes-system/fes` ([ADR 0005](../adr/0005-new-org-fresh-repositories.md)). `LICENSE` is GPL-3.0-or-later. |
| DE25 OS | FesOS lives in `platform/embedded/`. Image builds run directly with no experimental opt-in. Linux remains for recovery and HIL. Dual-boot images exist. |
| DE25 shells | Persistent HDMI+PR shell `de25-hdmi-pr-shell-v1` loads personas. The DE25 MiSTer shell runs pinned ports. Full-chip native recipes still exist beside those shells. |
| Native cores | Most families still live in this tree. The Spectrum, the Atari ST, the ZX81 and the C64 have moved to [fes-spectrum](https://github.com/fes-system/fes-spectrum), [fes-atari-st](https://github.com/fes-system/fes-atari-st), [fes-zx81](https://github.com/fes-system/fes-zx81) and [fes-c64](https://github.com/fes-system/fes-c64), and the Amiga started in its own repository. The ZX81, Spectrum and C64 are one core per family, with the model as a setting. |
| Core ABI | [ADR 0016](../adr/0016-unified-core-abi-and-declarative-slots.md) is accepted and its pilot core is on `main`. The shipping cores still use the older native ABIs. |
| Distribution | [fes-distribution](https://github.com/fes-system/fes-distribution) pins fes and the cores and runs its own nightly. This tree still has its own pins, catalog spec and qualification until the cut-over. |
| MiSTer ports | Pinned forks on the DE25 MiSTer shell, ten of them in scope for v2 and the rest held back ([list](../what-fes-is-today.md#mister-ports)). |
| x86 | `fes.pcxt-dos`, `fes.pc286`, `fes.pc386` and DE25 `fes.pcp5` are registered. HDMI+PR personas include 486SX and PC/286. |
| Catalog | Default images install MENU only. Playable cores come from the catalog. Catalog firmware readers exist; published firmware entries wait on ADR 0014's kit-reader gate. The nightly catalog also has kit software and Linux OS images for both boards. |
| FogCast | Host, Tenfoot, catalog, first-run and kit software paths are in `sources/FogCast`. |
| Nightly | The farm rebuilds a cell when that core's owned inputs or a declared major interface change. DE10 and DE25 cells both qualify. Shared RTL reaches a core at its next build. |
| Toolchains | DE10 OSS is Yosys + nextpnr. DE10 ZX81 family, PC/XT and pc386 use Quartus Lite. DE25 uses Quartus Pro 26.3. GPU fits go through `gpu-run`. |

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
Channels and cadence follow [ADR 0009](../adr/0009-release-channels-and-cadence.md).
OS images follow the same channels
([ADR 0012](../adr/0012-os-images-follow-update-channels.md)):
`de10-nano.linux`, `de25-nano.linux`, `de25-nano.fesos`.
Signing uses an offline root and a nightly-only online key
([ADR 0010](../adr/0010-signing-key-hierarchy.md)).

Images assemble from published packages. A software change must not rebuild
a core it did not touch. Nightly publishes passing cells; stable promotion
is an exact-byte kit pass.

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
| 2 | Supported preview | Sealed; conformance passes on a kit; known gaps listed; shown behind "Show all cores"; regressions get an issue, not a block |
| 3 | Experimental | Builds; no promise |

Board tiers: DE10-Nano is tier 1. DE25-Nano is tier 2 until its shell hosts
every tier 1 machine and its image passes update and recovery on hardware.
Those two conditions are v1 work, because v1 leads with the DE25-Nano. A board
tier says what has been proved; it does not say which board comes first.

A tier is a quality bar. Release scope is a separate choice: a release lists
a named subset of the tier 1 cells, and nothing below tier 1.

Tier 1 set on DE10 (decided): ZX81 family, Spectrum family, C64, Atari ST, PC/XT and pc386. v1 ships the first four, as its plan says; PC/XT is tier 1 by quality
and is scoped to the release after v1. Pong and RAM Tester are utilities and demos, outside the ladder.
The native ColecoVision core left the ladder on 29 December 2026, when Deano chose the
MiSTer port instead; ports have no quality tier here.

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

On 26 December 2026 Deano chose to plan the first release around the
DE25-Nano, with the DE10-Nano as the lite option. This replaces the DE10-only
scope of 1 November
([v1 first-boot and setup](v1-first-release-first-boot-setup.md)).

- **Both boards** ship the four November families: ZX81 family, Spectrum
  family, C64 and Atari ST. PC/XT and pc386 stay scoped after v1.
- **The DE25-Nano leads.** v1 waits until it is board tier 1 and those
  families are tier 1 on it. The
  [support matrix](../support-matrix.md#de25-tier-1-progress) has the state of
  each one.
- **The DE10-Nano set is the lite option.** It does not ship on its own ahead
  of the DE25-Nano.

Not decided yet:

- Which MiSTer ports, and whether `fes.pcp5`, join v1. All of them are scoped
  v2 or held back today, and a release lists nothing below tier 1.
- Whether v1 waits for FesOS. Until FesOS passes its exit gate the published
  DE25 image is Linux.

What is already true:

- The live repository is `fes-system/fes`, seeded as a fresh history
  ([ADR 0005](../adr/0005-new-org-fresh-repositories.md)).
- `LICENSE` is GPL-3.0-or-later.
- First-run, Home family tiles and Settings surface v1 landed on the old
  tracker; current first-run work is the catalog path in ADR 0014.
- Bundled firmware still ships Spectrum ROMs, EmuTOS and the PC/XT FreeDOS
  disk ([bundled firmware](../bundled-firmware.md)) until catalog firmware
  readers are on every channel.

What remains for a tagged public release is recorded on current
`fes-system/fes` issues and milestones, not on archive `DeanoC/fes` numbers.

## After v1

1. **Catalog firmware and first-run.** Finish ADR 0014: kits read catalog
   firmware, then bundled objects leave kit software. FesOS keeps bundled
   files until it has a catalog store.
2. **Family split.** Pin the Spectrum in fes-distribution, then finish the
   ADR 0015 cut-over: fes drops its pins, catalog spec and qualification.
   Later families follow the ADR 0013 order. Each new repository needs
   Deano's word.
3. **MiSTer ports.** Keep pinning working ports on the DE25 shell, and
   bring the held-back ones up to release.
4. **FesOS exit gate.** OS-contract conformance plus automated DE25 kit
   HIL, then narrow DE25 Linux.
5. **Product finish.** In-play layer, input profiles, library quality, save
   states as a core-port capability, display options beyond fixed 720p60.

## Sequence

| Phase | Work | Exit |
| --- | --- | --- |
| Now | Keep DE10 nightly cells green. Keep DE25 FesOS and DE25 Linux in parity, plus HDMI+PR personas and MiSTer ports moving. | Main stays releasable on both boards. |
| Split | ADR 0013 + ADR 0015: fes becomes a leaf; families, ports and the ship list leave fes. | A core change needs no fes PR unless it needs a new platform interface. |
| Catalog | ADR 0014 firmware entries, first-run install of cores and system files. | A fresh kit reaches play from the catalog alone. |
| Dual-OS parity | ADR 0018 core, flow, and driver parity. | DE25 FesOS and DE25 Linux stay at parity as co-equal OSes. |
| v1 | The DE25 shell hosts every tier 1 machine; update and recovery pass on hardware; the four families reach tier 1 on the DE25. | A DE25-led release, with the DE10 lite set from the same catalog generation. |

## Decisions

The November 2026 decisions that still bind are recorded in the ADRs:

1. Fresh organization repositories ([ADR 0005](../adr/0005-new-org-fresh-repositories.md), [ADR 0006](../adr/0006-platform-monorepo-and-satellite-repositories.md)).
2. Signed catalog releases, ABI lock, channels, signing keys ([ADR 0007](../adr/0007-core-release-is-a-signed-catalog-entry.md)–[ADR 0010](../adr/0010-signing-key-hierarchy.md)).
3. Tenfoot is the sole interactive UI ([ADR 0003](../adr/0003-tenfoot-sole-interactive-ui.md)).
4. DE25 dual-OS parity for FesOS and Linux ([ADR 0018](../adr/0018-de25-dual-os-parity.md), superseding [ADR 0004](../adr/0004-de25-fesos-primary-linux-backup.md)).
5. MiSTer ports as pinned forks ([ADR 0011](../adr/0011-mister-ports-as-forks.md)).
6. OS images follow update channels ([ADR 0012](../adr/0012-os-images-follow-update-channels.md)).
7. Native cores in family repositories ([ADR 0013](../adr/0013-native-cores-in-family-repositories.md)).
8. Firmware from the catalog ([ADR 0014](../adr/0014-firmware-from-the-catalog.md)).
9. fes is a leaf; distribution lists what ships ([ADR 0015](../adr/0015-fes-is-a-leaf-distribution-repository.md)).
10. Quartus where nextpnr closure is hard: DE10 ZX81 family, PC/XT, pc386; Quartus Pro on DE25 ([Quartus-built cores](../design/quartus-cores.md)).
11. The DE10 quality ladder in [Tiers](#tiers) still cites the support matrix.

Do not start a second roadmap beside this page.
