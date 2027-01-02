<!-- Generated from docs/support-matrix.json by docs/support-matrix.py. Edit the JSON, then run python3 docs/support-matrix.py --write -->

# Core support matrix

Short view of cores, boards and toolchains. Locks, evidence, feature notes and the full policy wording stay in [`support-matrix.json`](support-matrix.json). Edit that file, then run `python3 docs/support-matrix.py --write`.

Native recipes come from `config/core-recipes.toml`; native family repositories such as fes-spectrum, fes-atari-st, fes-zx81, fes-c64 and fes-pc keep their own. MiSTer port pins live in `config/cores.toml` in fes-system/fes-distribution and are not rows on this native matrix. DE25-Nano is the primary board; bare-metal FesOS and DE25 Linux are co-equal first-class DE25 OSes ([ADR 0018](adr/0018-de25-dual-os-parity.md)).

Package ABI and standing: [core status](core-status.md). Build steps: [misteross cores](../sources/misteross/docs/cores.md). MiSTer ports: [cores.toml](https://github.com/fes-system/fes-distribution/blob/main/config/cores.toml).

## Legend

Tiers are derived from role and media signals in the JSON and an owned-RTL activity snapshot as of 2026-10-29. Role, media and dated kit notes may be updated after that snapshot. Catalog standing is recorded and is not a tier. Owned RTL is a commit that changes that core's `rtl/` and names the core, or that core holds at least half of the commit's RTL files and at least two files. A one-file edit inside another core's commit does not count. A recorded override from Deano 2026-10-29 replaces the derived tier.

| Tier | Meaning |
| --- | --- |
| Firmware | Boot package or pinned idle RBF. |
| Current | Owned RTL on or after 2026-10-16, and media is not the old generation. |
| Aging | Owned RTL in the 60-day window, before 2026-10-16. |
| Stale | No owned RTL in the 60-day window. |
| Bring-up | The machine is still in bring-up. Its package is a diagnostic or development profile, and what it is accepted for is the dated evidence on the row. |
| Bring-up (queued) | No package yet. Queued by Deano 2026-10-29. |
| Shared | CPU RTL used by other cores. Not a system package. |
| Demo | Registered demo package, not a machine. |
| Reference | Simulation module or non-play shell. |

**DE10-Nano** (MiSTer, Cyclone V) **OSS** is Yosys + nextpnr-mistral, the installed toolchain. The i386 CPU, and the PC/XT and pc386 in fes-pc, are Quartus (primary, policy) (policy: Deano 2026-10-29). nextpnr builds there are advisory; a miss is filed as a nextpnr issue, not a blocker. A dash means this row has no DE10-Nano bitstream. i386 is a CPU with no board shell of its own.

**DE25-Nano** (Agilex 5) follows Quartus-only (policy) (policy: Deano 2026-10-29). Quartus marks a registered DE25 recipe or a development producer profile; a dash means neither is present. A group with only some profiles names those core IDs. A producer is not hardware acceptance. Agilex 5 has no OSS reverse-engineering.

`oss` and `quartus` are the Debian-style labels in [Quartus-built cores](design/quartus-cores.md). Both labelled builds ship only when results differ by the 15% rule. No registered recipe ships both today. Bluetooth and mesh are host services, so they are not columns.

## Cores

| Core | Tier | DE10-Nano | DE25-Nano | Features | Details |
| --- | --- | --- | --- | --- | --- |
| `fes.menu` | Firmware | OSS | Quartus | HDMI | [README](../sources/misteross/cores/fes-menu/README.md) |
| splash / idle | Firmware | OSS | — | HDMI | [README](../sources/misteross/cores/fes-splash/README.md) |
| `fes.pong` | Stale | OSS | — | pad, HDMI | [cores](../sources/misteross/docs/cores.md) |
| `fes.ramtest` | Current | OSS | Quartus | pad, HDMI | [README](../sources/misteross/cores/fes-ramtest/README.md) |
| `cores/pong` simulation | Reference | — | — | — | [cores](../sources/misteross/docs/cores.md) |
| `fes_i386_cpu` | Shared | — | — | — | [design](../sources/misteross/docs/i386-cpu-design.md) |
| SH-4 / SH7091 | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/sh4/README.md) |
| Dreamcast Holly | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/holly/README.md) |
| `fes_z80_nmos` / `fes_z80_fast` | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/z80/README.md) |
| `fes_68070` (SCC68070) | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/m68070/README.md) |
| `cpu6502` | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/cpu6502/README.md) |
| `m68000` | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/m68000/README.md) |
| `m68020` | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/m68020/README.md) |
| `m68882` | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/m68882/README.md) |
| `fast68k` | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/fast68k/README.md) |
| `arm` | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/arm/README.md) |
| `fes_sdram` | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/sdram/README.md) |
| `fes_clock` | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/clock/README.md) |
| `zonx_ay` | Shared | — | — | — | [Z80 cores](../sources/misteross/docs/architecture/cores-z80.md) |
| `floppy` | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/floppy/README.md) |

## Release scope

The release classifications below remain v1, v2 and held back. Tenfoot Home, first-run setup and the core catalog show the planned v1 and v2 cores by default. A held-back core that is installed is shown too. Show all cores adds the others for development and HIL. Visibility does not change release scope or quality tier, and it does not mean the exact release package has passed kit HIL.

- **v1:** none in fes; the v1 families are in their own repositories
- **v2:** none in fes; the v2 families are in their own repositories
- **Held back:** `fes.pong`, `fes.ramtest`

## Quality tier

The [forward plan](plans/forward-plan.md) assigns quality tiers per machine and board. The freshness tier is derived independently from dates. The tier 1 machines are all in their own repositories, so no row here has that tier.

Cores are applications on the FES OS: a built core package stays in use until something the core owns changes, an interface it declares moves to a new major version, or someone asks for a rebuild (see [nightly qualification](nightly-qualification.md#when-a-core-is-rebuilt)). Shared RTL reaches a core when that core is next built, so a change outside a core owes that core no rebuild, reseal or HIL. The quality tier says how much attention a core gets, not what a change owes it.

| Quality tier | Meaning |
| --- | --- |
| Outside the ladder | Utilities and demos: Pong and RAM Tester. |

- **Outside the ladder:** `fes.pong`, `fes.ramtest`

## Open

These cells are still open. The wording is in [`support-matrix.json`](support-matrix.json).

- Every row with a pad or keyboard — Bluetooth
- Every row — Mesh / FogCast
- Registered recipes — Ship both builds
- Catalog-supported and experimental rows — Current-byte kit acceptance

## Needs Deano

- Pong catalog standing is supported. No owned RTL in the 60-day window, so the tier is stale. The catalog flag was not used.
- Open issues on each row are title matches, not a full blocker audit.
- RAM Tester is outside the ladder as a utility and is under active timing work (#1832, #1767).
