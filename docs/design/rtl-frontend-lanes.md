# RTL front-end lanes

This page records the current RTL front-end lanes and the design-identity
policies that sealed records still use. The November 2026 implementation
plan for archive DeanoC/fes#1581 is history; landed slices keep their
validation records under `docs/validation/`.

Path convention: `M/` means `sources/misteross/`. Recipe rows live in
`config/core-recipes.toml` and, for the in-tree Spectrum family,
`sources/misteross/cores/fes-spectrum/fes/core.toml`. The loader is
`scripts/recipes.py`.

## Current lanes

Each recipe names the place-and-route tool (`toolchain`) and, on Quartus
rows, the tool that elaborates the core (`front_end`).

- **`toolchain`** is `oss` (nextpnr) or `quartus`. DE25 recipes require
  `toolchain = "quartus"`.
- **`front_end`** is `yosys`, `quartus-lite` or `quartus-pro`. OSS rows
  elaborate with Yosys and cannot name a front end; the loader resolves
  them to `yosys`. Quartus rows must name `front_end`. The front end
  selects the Quartus edition and device family:
  `yosys` may pair with Lite/Cyclone V or Pro/Agilex 5; `quartus-lite`
  requires Lite/Cyclone V; `quartus-pro` requires Pro/Agilex 5.

Legal combinations in the registry today:

| front_end | toolchain | Edition / device | Where it is used |
| --- | --- | --- | --- |
| yosys | oss | nextpnr / Cyclone V | DE10 OSS producers (menu, pong, Coleco, SMS, SG-1000, Apple II, C64 family, RISC-V, RAM tester, Atari ST, Spectrum family) |
| yosys | quartus | Lite / Cyclone V | DE10 `fes.pcxt-dos`, `fes.pc286`, `fes.pc386` |
| quartus-lite | quartus | Lite / Cyclone V | DE10 ZX81 family (`fes.zx81`, `fes.zx80`, `fes.ts1000`, `fes.ts1500`) |
| quartus-pro | quartus | Pro / Agilex 5 | Most DE25 recipes, including MENU, ZX81 family, Spectrum 48K, Atari ST, C64, PC/XT, RAM tester |
| yosys | quartus | Pro / Agilex 5 | DE25 `fes.pc386` and `fes.pcp5` (Yosys elaborates; Quartus Pro fits) |

Quartus Pro does not target Cyclone V. A quartus-pro build stands alone.

MiSTer ports on DE25 use Quartus Pro 26.3 from `config/cores.toml`
(`[producer.mister-port]`). Native family repositories
([ADR 0013](../adr/0013-native-cores-in-family-repositories.md)) carry
their own recipe rows; Spectrum is still in-tree.

The portability header `M/cores/fes-common/include/fes_toolchain.svh` is
not in the tree. Lane macros and the S8 reader census remain unimplemented.
`QUARTUS` and `FES_*_OSS` guards are still the live mechanism.

## Identity fields

A Quartus recipe's `[recipes.quartus]` table carries `version`, `seeds`,
`threads`, `edition` and `device_family`. The validator rejects a front
end that disagrees with that pair.

Format-2 records keep the existing `toolchain` field. Quartus records also
carry `parameters.front_end`. Design identity is separate from the record
identity; see [Design identity policies](#design-identity-policies).

GPU backend (HIP, CUDA, Metal) and CPU are equal nextpnr evidence. One
physical GPU runs one job. See [Shared GPUs](../ops/shared-gpus.md).

## Design identity policies

A format-2 record with separated identities declares its policy in
`parameters.identity_policy`. `M/scripts/input_identity.py` holds both
policies. Each is immutable once a sealed record uses it, so every sealed
record stays independently verifiable.

- **`design-v1`** is frozen. Its sets cannot be extended: the
  [#1984 record](../validation/2026-11-18-1984-pc386-identity-scope/README.md)
  measured that adding the oracle and suite to v1's packaging set makes
  the sealed #1951 pc386 record fail `validate_identities`. Every producer
  but pc386's writes v1, and pc386's seals before #1984 S4 hold v1
  records, which stay valid.
- **`design-v2`** (D14) keeps every v1 role, parameter rule and the record
  identity, and adds two roles that leave the design projection:
  - **`evidence`**: the i386 Bochs oracle (adapter, Bochs patch,
    provisioner and `oracle_sources.toml`), the lockstep suite less
    `M/scripts/yosys_netlist.py`, and the two pc386 lockstep runners
    (`EVIDENCE_INPUTS`). They stay in `source_inputs`, so the record
    identity binds them, and get a third digest, `identities.evidence`.
    `yosys_netlist.py` is in the suite list but is also the seal's Yosys
    program, so it stays `design`.
  - **`firmware-generator`**: `M/scripts/build_pc386_firmware.py` and
    `firmware.lock` (`FIRMWARE_GENERATOR_INPUTS`). The design is bound to
    their output instead: a v2 record that holds either must carry the
    BIOS, VGA BIOS and `rom_hex` digests in its `firmware` parameter, and
    `input_identity` refuses one that does not. The seal checks the file
    Yosys reads against the `rom_hex` pin (#1984 S1).
  - v2 has its own domains (`fes-design-v2`, `fes-toolchain-v2`,
    `fes-evidence-v2`), so a v2 ID never equals a v1 ID. Moving a producer
    to v2 is a one-time design-ID migration.
- **Membership rules for both v2 sets**, each a test
  (`M/tests/test_input_identity_design_v2.py`):
  - (a) no compiler reads the file. The sets are checked against the
    record's generated `classification.json` (the Yosys trace, the QSF
    declaration and the QSF inline). A compiler-read file given either
    role is refused, and so is an evidence file whose code generates
    compiler input. A member the table has no row for is refused unless a
    live check of the sealer's source lists and generated QSF clears it.
  - (b) no member runs in the seal process: every Python member is in the
    seal-process exclusions that S1's tests check
    (`M/tests/test_pc386_seal_process.py`).
  - (c) members are listed explicitly. Unknown files stay `design`.
  - These rules were measured for pc386's seal. Another producer that
    adopts design-v2 measures them for its own compilers and seal process
    first.
- **How the sets grow.** The sets are literals, not derived from the
  oracle's lists, so an edit to a list (itself evidence) can never move a
  file out of `design`. They are append-only, and only for paths that no
  sealed v2 record contains. The PR that adds a file to
  `oracle_sources.toml` adds it to `EVIDENCE_INPUTS` in the same commit,
  and the growth test refuses it otherwise.
- **The accepted decisions** (D14, 18 November 2026, Deano: "Accept all
  six"):
  1. The oracle, the lockstep suite and the pc386 lockstep runners leave
     the design ID under `design-v2`, with their own evidence digest.
  2. Reuse after an evidence-only change: a sealed package is reused only
     after a fresh full lockstep on the current suite passes against the
     regenerated CPU netlist, with no Quartus run (S3). For
     `fes.pcxt-dos`, an evidence-only change under `cores/fes-pcxt/sim`
     may reuse the sealed package once the full pcxt suite passes in CI
     on the new configuration.
  3. Firmware option F2: the design is bound to the firmware output
     digests, and the ROM hex digest is confirmed on a GitHub runner as
     well as Powerboat (done in S1).
  4. The v1-to-v2 migration takes a normal reseal (S4), not D12 evidence.
  5. S1 merged under the in-progress pc386 exemption. That waives only
     the seal at S1's exact head and relaxes no timing or seal check, and
     S4's reseal is the only seal.
  6. The format-1 manual pc386 sealer is deleted in its own PR (S5).
- **Slices:** S1 (seal process), S2 (this policy; moves no `BUILD_ID`,
  [measured](../validation/2026-11-19-1984-s2-design-v2/README.md)), S3
  (reuse under evidence drift), S4 (the pc386 producer writes design-v2
  records, by a normal migration reseal,
  [record](../validation/2026-11-20-1984-s4-design-v2-migration/README.md))
  and S5 (delete the manual sealer,
  [record](../validation/2026-11-20-1984-s5-delete-manual-sealer/README.md)).

On 22 November 2026, `fes.pcxt-dos` adopted `design-v2`. Its Verilator
lint configuration and testbench files under `cores/fes-pcxt/sim` are
`PCXT_EVIDENCE_INPUTS` (`evidence`). `sim_fes_pcxt.py`, the `.S` programs
and the BIOS and FreeDOS locks stay `design` because the seal runs or
reads them.

`design-v1` is frozen; never edit its sets. `design-v2` keeps every v1
rule. Never give either v2 role to a file a compiler reads or code the
seal process runs. The binding rule is in
[AGENTS.md](../../AGENTS.md#hard-rules).

## Landed slices still cited elsewhere

- **S1a–S1d** spikes: [parse census](../validation/2026-11-10-1581-parse-census/README.md),
  [Pro probe](../validation/2026-11-10-1581-pro-probe/README.md),
  [Quartus-netlist simulation](../validation/2026-11-10-1581-netlist-sim/README.md),
  [MLAB inference](../validation/2026-11-10-1581-mlab-inference/README.md).
- **S6a** per-core Quartus Lite locks and **S6b** the DE25 Pro lock are on
  main. [Quartus-built cores](quartus-cores.md) still cites those slices
  for pinning.
- **S8** (`fes_toolchain.svh`) has a
  [reader census](../validation/2026-11-14-1581-s8-reader-census/README.md)
  and has not landed.

## Decisions that still bind

- **D3.** Yosys on Quartus Pro is legal and is used by DE25 `fes.pc386`
  and `fes.pcp5`.
- **D10.** The recipe names one production `front_end` per core and board.
- **D12.** A BUILD_ID change caused only by a closure edit follows the
  rule in [AGENTS.md](../../AGENTS.md#hard-rules). Shared RTL reaches a
  core the next time that core is built.
- **D14.** pc386 identity scope, as recorded under
  [Design identity policies](#design-identity-policies).

A core's locked nextpnr is only its last known good. If a newer nextpnr
closes that core's timing, move the lock forward. Timing and seal checks
still apply.
