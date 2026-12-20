<!-- Generated from docs/support-matrix.json by docs/support-matrix.py. Edit the JSON, then run python3 docs/support-matrix.py --write -->

# Core support matrix

Short view of cores, boards and toolchains. Locks, evidence, feature notes and the full policy wording stay in [`support-matrix.json`](support-matrix.json). Edit that file, then run `python3 docs/support-matrix.py --write`.

Native recipes come from `config/core-recipes.toml` and the Spectrum family file `sources/misteross/cores/fes-spectrum/fes/core.toml`. MiSTer port pins live in `config/cores.toml` and are not rows on this native matrix. DE25-Nano is the primary board; FesOS is the primary DE25 OS and Linux is the backup.

Package ABI and standing: [core status](core-status.md). Build steps: [misteross cores](../sources/misteross/docs/cores.md). MiSTer ports: [cores.toml](../config/cores.toml).

## Legend

Tiers are derived from role and media signals in the JSON and an owned-RTL activity snapshot as of 2026-10-29. Role, media and dated kit notes may be updated after that snapshot. Catalog standing is recorded and is not a tier. Owned RTL is a commit that changes that core's `rtl/` and names the core, or that core holds at least half of the commit's RTL files and at least two files. A one-file edit inside another core's commit does not count. A recorded override from Deano 2026-10-29 replaces the derived tier.

Coleco is Aging: work toward Current is in progress and still needs work. Spectrum and Atari ST stay Current; their kit HIL pass on the latest RTL is pending and expected soon. C64 NTSC and Atari STE are Bring-up (queued).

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

**DE10-Nano** (MiSTer, Cyclone V) **OSS** is Yosys + nextpnr-mistral, the installed toolchain. i386, pc386 and PC/XT are Quartus (primary, policy) (policy: Deano 2026-10-29), and so is the ZX81 family (policy: Deano 2026-11-15, where nextpnr closure is hard). nextpnr builds there are advisory; a miss is filed as a nextpnr issue, not a blocker. A dash means this row has no DE10-Nano bitstream. i386 is a CPU spike with no board shell of its own; the sealed pc386 development package runs on the DE10-Nano.

**DE25-Nano** (Agilex 5) follows Quartus-only (policy) (policy: Deano 2026-10-29). Quartus marks a registered DE25 recipe or a development producer profile; a dash means neither is present. A group with only some profiles names those core IDs. A producer is not hardware acceptance. Agilex 5 has no OSS reverse-engineering.

`oss` and `quartus` are the Debian-style labels in [Quartus-built cores](design/quartus-cores.md). Both labelled builds ship only when results differ by the 15% rule. No registered recipe ships both today. Bluetooth and mesh are host services, so they are not columns.

ColecoVision still uses the old media handling. Its example arcade room shows an empty-library status when no matching titles are available. Updating it is low priority and is folded into the wider Coleco work, including Adam support (policy: Deano 2026-10-29).

Atari ST is still the only optional recipe (`FES_SKIP_OPTIONAL_CORES`). That flag is not its tier.

## Cores

| Core | Tier | DE10-Nano | DE25-Nano | Features | Details |
| --- | --- | --- | --- | --- | --- |
| `fes.menu` | Firmware | OSS | Quartus | HDMI | [README](../sources/misteross/cores/fes-menu/README.md) |
| splash / idle | Firmware | OSS | — | HDMI | [README](../sources/misteross/cores/fes-splash/README.md) |
| `fes.pong` | Stale | OSS | — | pad, HDMI | [cores](../sources/misteross/docs/cores.md) |
| `fes.ramtest` | Current | OSS | Quartus | pad, HDMI | [README](../sources/misteross/cores/fes-ramtest/README.md) |
| ZX81 (ZX81, ZX80, TS1000, TS1500) | Current | Quartus | Quartus | tape, keys, HDMI | [cores](../sources/misteross/docs/cores.md) |
| `fes.coleco` | Aging | OSS | — | cart, pad, HDMI | [README](../sources/misteross/cores/fes-coleco/README.md) |
| `fes.sms` | Aging | OSS | — | cart, keys, HDMI | [README](../sources/misteross/cores/fes-sms/README.md) |
| `fes.sg1000` | Aging | OSS | — | cart, pad, HDMI | [README](../sources/misteross/cores/fes-sg1000/README.md) |
| `fes.apple2` | Aging | OSS | — | disk, keys, HDMI | [README](../sources/misteross/cores/fes-apple2/README.md) |
| C64 (PAL) | Current | OSS | Quartus | disk, keys, HDMI | [README](../sources/misteross/cores/fes-c64/README.md) |
| C64 (NTSC) | Bring-up (queued) | OSS | — | disk, keys, HDMI | [README](../sources/misteross/cores/fes-c64/README.md) |
| C64 (early NTSC) | Bring-up | OSS | — | disk, keys, HDMI | [README](../sources/misteross/cores/fes-c64/README.md) |
| Drean C64 (PAL-N) | Bring-up | OSS | — | disk, keys, HDMI | [README](../sources/misteross/cores/fes-c64/README.md) |
| C64C (PAL) | Bring-up | OSS | — | disk, keys, HDMI | [README](../sources/misteross/cores/fes-c64/README.md) |
| C64C (NTSC) | Bring-up | OSS | — | disk, keys, HDMI | [README](../sources/misteross/cores/fes-c64/README.md) |
| Spectrum (48K, 128K, +2, +2A/+3, Pentagon) | Current | OSS | Quartus | tape, disk (some), keys, HDMI | [README](../sources/misteross/cores/fes-spectrum/README.md) |
| Atari ST (520ST) | Current | OSS | Quartus | disk, keys, mouse, HDMI | [README](../sources/misteross/cores/fes-atari-st/README.md) |
| Atari ST (STE) | Bring-up (queued) | — | — | — | [README](../sources/misteross/cores/fes-atari-st/README.md) |
| `fes.riscv` | Aging | OSS | — | pad, HDMI | [README](../sources/misteross/cores/fes-riscv/README.md) |
| `cores/pong` simulation | Reference | — | — | — | [cores](../sources/misteross/docs/cores.md) |
| PC/XT (FreeDOS) | Current | Quartus | Quartus | disk, keys, HDMI | [README](../sources/misteross/cores/fes-pcxt/README.md) |
| pc286 | Bring-up | Quartus | — | DOS, VGA, keys, ATA, speaker | [README](../sources/misteross/cores/fes-pc286/README.md) |
| pc386 | Bring-up | Quartus | Quartus | disk, keys, mouse, HDMI | [README](../sources/misteross/cores/fes-pc386/README.md) |
| PCP5 (DE25 diagnostic) | Bring-up | — | Quartus | U/V, x87, AT sim | [README](../sources/misteross/cores/fes-pcp5/README.md) |
| CD-i (simulation) | Bring-up | — | — | — | [README](../sources/misteross/cores/fes-cdi/README.md) |
| `fes_i386_cpu` | Shared | — | — | — | [design](../sources/misteross/docs/i386-cpu-design.md) |
| SH-4 / SH7091 | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/sh4/README.md) |
| Dreamcast Holly | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/holly/README.md) |
| `fes_z80_nmos` / `fes_z80_fast` | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/z80/README.md) |
| `fes_68070` (SCC68070) | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/m68070/README.md) |
| `cpu6502` | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/cpu6502/README.md) |
| `fx68k` | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/fx68k/README.md) |
| TV80 | Shared | — | — | — | [alignment](core-alignment.md) |
| `fes_sdram` | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/sdram/README.md) |
| `fes_clock` | Shared | — | — | — | [README](../sources/misteross/cores/fes-common/rtl/clock/README.md) |
| `zonx_ay` | Shared | — | — | — | [Z80 cores](../sources/misteross/docs/architecture/cores-z80.md) |

## Release scope

The release classifications below remain v1, v2 and held back. Tenfoot Home, first-run setup, the Systems room and the core catalog show the planned v1 and v2 cores by default, including PC/XT and PC 386. Show all cores adds held-back cores for development and HIL. Visibility does not change release scope or quality tier, and it does not mean the exact release package has passed kit HIL.

- **v1:** `fes.zx81`, `fes.zx80`, `fes.ts1000`, `fes.ts1500`, `fes.c64`, `fes.spectrum`, `fes.spectrum128`, `fes.spectrum-plus3`, `fes.pentagon`, `fes.atari-st`
- **v2:** `fes.pcxt-dos`, `fes.pc386`
- **Held back:** `fes.pong`, `fes.ramtest`, `fes.coleco`, `fes.sms`, `fes.sg1000`, `fes.apple2`, C64 NTSC, C64 early NTSC, C64 PAL-N, C64C PAL, C64C NTSC, Atari STE, `fes.riscv`, `fes.pc286`

## DE25 tier 1 progress

Forward-plan phase 4: DE25-Nano stays board tier 2 until its shell hosts every tier 1 machine and its image passes update and recovery on hardware. Each tier 1 core ID has its own DE25 state, separate from its DE10 tier.

A cell is sealed only when its exact package SHA-256 is recorded with an in-repo JSON smoke receipt for that core and package on a Kit D25 board, J8G or CBL (`kit_serial`, `core_id`, `package_sha256`, `verdict` PASS), so a rebuilt or resealed package starts again at builds. Earlier kit runs listed without a receipt predate those receipts. A smoke is not conformance or a game corpus, and update and recovery on DE25 hardware is still open.

| DE25 state | Meaning |
| --- | --- |
| none | No DE25 producer builds it. |
| builds | A DE25 producer builds it, with no recorded smoke of its exact package on Kit D25. |
| sealed | Registered Quartus Pro 26.3 recipe; its exact package (SHA-256) passed the lifecycle smoke on Kit D25, per an in-repo JSON receipt. |
| kit-accepted | Conformance, the DE10 corpus and any declared save round-trip pass on Kit D25 for that package, per a per-core JSON receipt. |
| released | In a DE25 release cut from the same tag as DE10, per a per-core JSON release receipt for that package. |

| Machine | DE25 state | Issues |
| --- | --- | --- |
| ZX81 family | sealed: `fes.ts1000`; kit-accepted: `fes.zx81`, `fes.zx80`, `fes.ts1500` | #2262, #1568, #1875, #2527, #2659 |
| Spectrum family | sealed: `fes.spectrum`, `fes.spectrum128`, `fes.spectrum-plus3`, `fes.pentagon` | #2042, #2262 |
| Atari ST | kit-accepted: `fes.atari-st` | #2042 |
| C64 | sealed: `fes.c64` | #2262 |
| PC/XT | kit-accepted: `fes.pcxt-dos` | #2182 |
| pc386 | kit-accepted: `fes.pc386` | #2029, #2245 |

- **ZX81 family.** Proven on Kit D25: the stock-RAM packages from #2610 (1 KiB ZX81 and ZX80, 2 KiB TS1000, 16 KiB TS1500; sealed at `b041c4ad`, same RBF and BUILD_ID as the #2610 reseal) in claim K12, 4–5 December 2026, run in short slices with the kit released between them (`docs/validation/2026-12-05-de25-zx81-family-k12/`). Smoke, conformance and restore pass on all four packages in each counted claim, except one TS1500 smoke `home_after_stop` black still in claim K12s7 (smoke passed in every other claim). ZX81: Z1 1K Tetris, two 335 s runs, 16 restarts after a loss and line clears in each; Z2 Slicer, 19 and 27 bar crossings reaching row 9, with a death on a bar in each. ZX80: Z6 Complex Maths… WITH DRAGONS!, runs of 304 s and 310 s with 17 sums each, right and wrong in turn; all 16 screen-checked sums judged correctly; the first two match EightyOne. TS1500: Z5 Quack!, two 805 s runs, 61 and 60 games, about 745 s each outside the front end, a new hiscore, GAME OVER and returns to the front end. Silent audio throughout; no black frame in 16800 cadence or 6600 in-play frames. Earlier: ZX80 and TS1500 corpus on the 16 KiB packages in K4 (`docs/validation/2026-12-01-de25-zx81-game-acceptance/`); MENU and ZX81 baseline promotion, F12 to the media selector (`docs/validation/2026-11-16-de25-kit-parity/`). Missing for tier 1: TS1000: corpus is inconclusive in K12. Z3 1K Tetris: r1 passes, r2 restarts after each loss but clears no line. Z4 Slicer: 1 of 3 runs crosses bars (8 crossings). The 2 KiB TS1000 drops typed keys (#2659); acceptance waits on that fix or two whole-objective Z3 and Z4 runs. TS1500: one smoke `home_after_stop` black still in K12s7 is open. Zon X and 16K carts wait on expansions.
- **Spectrum family.** Proven on Kit D25: 48K and 128K exact-head HILQ smoke 9/9 with the screens checked (#2042); +2A/+3 `.dsk` and Pentagon `.trd` boots with restore verified (#2046). The `34bb4837` Quartus Pro 26.3 packages for 48K, 128K, +2A/+3 and Pentagon each passed the lifecycle smoke on Kit D25 CBL on 7 December 2026, with its own firmware loaded, HDMI video checked and restore verified (`docs/validation/2026-12-07-de25-catalog-cbl/`). Missing for tier 1: keyboard input on the +3 and Pentagon; tape and snapshot media on the board; the audio-clock review; conformance; the Fuse corpus.
- **Atari ST.** Proven on Kit D25: exact-main (`3f0965af`) Quartus Pro 26.3 `520st` package (`f3f45ca2...`, `.fcore` SHA-256 `f276c797...`) passed the lifecycle smoke and conformance on Kit D25 in two claims, and the DE10 Hatari corpus: Xenon, Gomoku with the mouse, The Lurking Horror disk save (the saved disk equals Hatari's on the same keystrokes except one directory time byte) and the Terramex disk swap, each restore verified, with no black frame during play (#2453) (`docs/validation/2026-11-30-de25-atari-st-reacceptance/`). A rebuilt `34bb4837` package (`.fcore` SHA-256 `ea37ee15...`) also passed the lifecycle smoke on Kit D25 CBL on 7 December 2026 (`docs/validation/2026-12-07-de25-catalog-cbl/`); this cell stays on the accepted package until the rebuilt one is accepted. Missing for tier 1: a long board SDRAM run, which waits on F6; the audio-clock review (F5).
- **C64.** Proven on Kit D25: HDMI frame and D64 mount (#2234). The `34bb4837` Quartus Pro 26.3 PAL package passed the lifecycle smoke on Kit D25 CBL on 7 December 2026, with HDMI video checked and restore verified (`docs/validation/2026-12-07-de25-catalog-cbl/`). Missing for tier 1: typed keyboard input; conformance; the corpus from `docs/validation/2026-11-07-c64-game-acceptance/`; the audio-clock review.
- **PC/XT.** Proven on Kit D25: the package resealed under the ADV7513 Rev. B HDMI timing (`3c9dc0b2...`, `.fcore` SHA-256 `9bdd5181...`, main `3f0965afa`) passed the Kit D25 smoke with GLaBIOS POST and FreeDOS loading, no HDMI dropouts (the only black frames are the guest's own CGA scroll blanking), and a 21/21 verified restore (`docs/validation/2026-11-30-de25-pcxt-sealed/smoke-receipt.json`); every `fes.pcxt-dos` conformance step passes on it (`docs/validation/2026-11-30-de25-pcxt-conformance/conformance-receipt.json`) and Rogue moves in all eight directions key by key (`docs/validation/2026-11-30-de25-pcxt-rogue-directions/summary.md`); on the same bytes, in two further claims with smoke, conformance and 21/21 restores, the DE10 qualification set passed: DOS, library Save and readback, the unsaved write kept over Stop, Ctrl+Alt+Del, Paratrooper and Alley Cat play with game overs and restarts, Rogue play and Rogue save and restore; Paratrooper speed (+0.08%, +0.22%) and tones (within 2.7 cents), the 112-113-note Alley Cat title tune (within 3.3 cents) and its fixed gameplay tones (within 1.7 cents) match a MAME 0.276 `ibm5150` run measured the same way; and the SDRAM at the 100 MHz machine clock ran `FESMEM` for 40 minutes, 153 passes over 444 KB with 0 errors (`docs/validation/2026-11-30-de25-pcxt-closure/acceptance-receipt.json`). Missing for tier 1: power loss and cold power cycle (need Deano at the kit); raw (unbound) insert and repeated relaunch from the TV menu (not run); the Alley Cat window objective and the Rogue stairs on this package (random, inconclusive); memory-bound code runs 1.68x slower than MAME (`FESMEM` 15.8 s against 9.4 s a pass), not yet compared with DE10; a reproducible Quartus compile.
- **pc386.** Proven on Kit D25: warm-reset SMMU fix (#2246); HDMI scanline display-priority/write-credit fix (#2344); relaunch CMOS 0Fh POST fix (#2353 / #2366); exact-main (`3f0965af`) Quartus Pro 26.3 `486sx` package (`2d525ff3...`, `.fcore` SHA-256 `644e2362...`), resealed after the #2481 HDMI clock change, passed the Kit D25 lifecycle + DOOM E1M1 + relaunch smoke in two claims, `scripts/de25_conformance.py --core fes.pc386` with nothing pending (FreeDOS ATA disk, speaker tone, `fes.mouse.relative`, write kept over Stop), the #2405 `fes.persistence.words` / `fes.pc386.machine` round-trip with the `409` stale-revision check, `fes.rtc.wall-clock` and the ATA write kept over relaunch, and the #2405 corpus (WfW 3.11 mouse/DOS/Notepad saves, U7 Black Gate and Serpent Isle FLEX saves, U6 286-12 lute against DE10, DOOM E1M1->E1M2, Wolf3D E1L1->Floor 2), each restore verified 21/21, with no black frame during play (#2453) including 8 minutes of recorded Serpent Isle (`docs/validation/2026-11-30-de25-pc386-reacceptance/`). A rebuilt `34bb4837` package (`.fcore` SHA-256 `a1a002de...`) also passed the lifecycle smoke on Kit D25 CBL on 7 December 2026 (`docs/validation/2026-12-07-de25-catalog-cbl/`); this cell stays on the accepted package until the rebuilt one is accepted. Missing for tier 1: `486dx` Kit D25 smoke and acceptance (#2264), plus release tag cut and DE25 update-recovery coverage for `released`.

## Quality tier

The [forward plan](plans/forward-plan.md) assigns quality tiers per machine and board. Coleco, SMS, SG-1000 and Apple II are tier 2 candidates pending their ports. The freshness tier is derived independently from dates.

Cores are applications on the FES OS: a built core package stays in use until something the core owns changes, an interface it declares moves to a new major version, or someone asks for a rebuild (see [nightly qualification](nightly-qualification.md#when-a-core-is-rebuilt)). Shared RTL reaches a core when that core is next built, so a change outside a core owes that core no rebuild, reseal or HIL. The quality tier says how much attention a core gets, not what a change owes it.

| Quality tier | Meaning |
| --- | --- |
| Tier 1 | Release quality and supported. Decided set: ZX81 family, Spectrum family, C64, Atari ST, PC/XT and pc386 on DE10. |
| Tier 2 pending | The plan puts Coleco, SMS, SG-1000 and Apple II at tier 2 once they meet the port, and names no tier before that. |
| Outside the ladder | Utilities and demos: Pong, RAM Tester and RISC-V. |

- **Tier 1:** `fes.zx81`, `fes.zx80`, `fes.ts1000`, `fes.ts1500`, `fes.c64`, `fes.spectrum`, `fes.spectrum128`, `fes.spectrum-plus3`, `fes.pentagon`, `fes.atari-st`, `fes.pcxt-dos`, `fes.pc386`
- **Tier 2 pending:** `fes.coleco`, `fes.sms`, `fes.sg1000`, `fes.apple2`
- **Outside the ladder:** `fes.pong`, `fes.ramtest`, `fes.riscv`

## Open

These cells are still open. The wording is in [`support-matrix.json`](support-matrix.json).

- Every row with a pad or keyboard — Bluetooth
- Every row — Mesh / FogCast
- Registered recipes — Ship both builds
- Catalog-supported and experimental rows — Current-byte kit acceptance

## Needs Deano

- SMS and SG-1000 are outside the first-party catalog; their development recipes remain registered. Tier aging uses owned RTL on 2026-10-06 and kit diagnostics on 2026-09-29. The catalog flag was not used.
- Pong catalog standing is supported. No owned RTL in the 60-day window, so the tier is stale. The catalog flag was not used.
- ZX80, TS1000 and TS1500 share the ZX81 shell. Kit notes name fes.zx81 (2026-10-22), not those three. The 2026-10-25 model commit is after that note.
- Apple II kit diagnostic is 2026-09-27. Owned RTL is 2026-10-06 (#549). No later kit note was found.
- Open issues on each row are title matches, not a full blocker audit.
- RAM Tester is outside the ladder as a utility and is under active timing work (#1832, #1767).
- SG-1000's newest owned RTL is an ABI migration (#1755) and Apple II's is the original-glyph campaign (#1819). The owned-RTL rule counts both as core activity, so the freshness tier cannot be read as development activity on either row.
- fes.riscv's snapshot last_rtl_change (2026-10-05) reads its core directory only. `dcfa92c98` (2026-10-21) changed `fes_rv32_cpu.sv` in the shared riscv directory that this row holds under `paths`, and the subject names riscv, so whether that commit should move the row to Current inside the same snapshot is open. The owned-RTL check runs on shared rows only, so nothing catches it either way.
- Revisit the pending tier 2 placements when the machines meet the port condition in the forward plan.
- fes.pc386 has DE10 quality tier 1, a bring-up freshness classification and experimental catalog standing. Each hardware result applies to its recorded artifact. Optional MPU-401 General MIDI uses user-supplied `.sf2` SoundFonts via TinySoundFont in `libmister-runtime` (software unit-tested; auto-discovery on `/media/fat/fogcast/soundfonts` with silent fallback; DE10/DE25 exact-head software HIL pending on top of PR #692 hardware).
