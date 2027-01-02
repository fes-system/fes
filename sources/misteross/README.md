# misteross

FPGA source for FES, built only from this repository under `sources/misteross/`.
The old standalone `DeanoC/misteross` repository is archived. Open PRs against
FES.

This module has two jobs. They share a board and some compilers. They are not
the same task.

| Job | You are here to… | Read |
| --- | --- | --- |
| OSS place-and-route testing | Prove a Cyclone V primitive or a small design through Yosys, nextpnr-mistral and Mistral, and sometimes compare it with Quartus | [OSS place-and-route testing](docs/oss-pnr.md) |
| Core update or new core | Change or add a described FES package, or the board-firmware splash | [Cores](docs/cores.md) |

An `experiments/NNN_*` directory is not a core. A `cores/fes-*` directory is not
an experiment. Do not move console RTL into an experiment to test
place-and-route, and do not grow an experiment into a package.

Build contracts — identity, lanes, compilers, package bytes — live in
[the architecture](docs/architecture.md). That file is not a task list.
Per-experiment results live in [the experiment catalog](docs/oss-experiments.md).
Files under `docs/validation/` are dated records, not current instructions.
The doc index is [docs/README.md](docs/README.md).
The experimental embedded control/drain RTL is a standalone component under
`cores/fes-common/rtl/fes_embedded_control.sv`. The FES
[firmware verifier](../../platform/embedded/firmware/README.md) tests it against
prepared TF-A functions. It has no RBF producer or shipped-core consumer.
The [identity producer prototype](docs/architecture/de25-board.md#embedded-control-endpoint)
builds a source-bound host simulation of that component, not a DE25 bitstream.
The separate [DE25 board-control diagnostic](prototypes/de25_board_control/README.md)
can overlay the endpoint on an explicitly selected board build for integration
experiments; it does not create a production package or program a board.

## What this module does not do

FogCast owns host selection, transfer and the target agent. libmister-runtime
programs the FPGA. misteross stops at the RBF. No build target programs a kit.
`make program` is an explicit JTAG SRAM maintenance diagnostic. Ordinary loads
go through FogCast as described packages; the contained development-RBF path
serves experiments.

ZX81, C64, Spectrum and Atari ST seal format-3 packages
containing a blank base RBF and an authenticated ROM map. The Spectrum, the
Atari ST and the ZX81 live in their own
[family repositories](../../docs/native-core-repos.md). Map extraction checks the selected Mistral
database, routed ROM placements and blank INIT bits. ROM-less producers
retain format 2.
Which format is current is the FES [core alignment](../../docs/core-alignment.md)
contract. See [functional input identity](docs/architecture/identity-and-lanes.md#functional-input-identity).

[FES Open C64](https://github.com/fes-system/fes-c64/blob/main/cores/fes-c64/openrom/README.md),
in [fes-c64](https://github.com/fes-system/fes-c64), supplies the single 36 KiB
`c64-firmware` file for DE10 and DE25. In that repository's assembled tree,
`make c64-openrom` builds it without vendor ROMs.

[Video parts](docs/cores.md#video-parts) link direct or scanline processing into
a frozen pixel-clock socket. The one core that has them is the Atari ST, in its own
repository. `make sim-fes-video-parts` checks the shared part RTL here.

The bootstrap image installs `fes.menu` only (fes#919). First-party playable
offerings install through the core library; `config/core-library.toml` registers
`fes.pong` and `fes.ramtest` as supported, and the PC cores
as experimental. `fes.menu` is the idle display,
not a playable library entry. A package is not registered merely because its
producer exists.

The first 16-bit machine is the [Atari 520ST](https://github.com/fes-system/fes-atari-st/blob/main/cores/fes-atari-st/README.md):
real 68000, physical SDRAM arbitration, pluggable 192 KiB firmware and
expansion, peripherals, and all three ST video modes through shared
direct/scanline parts. It lives in its own repository; its targets, such as
`make sim-fes-atari-st`, run in the assembled family tree
([how](../../docs/native-core-repos.md#assemble-a-family-repository)).

The PC/XT development slice runs an original diagnostic ROM on a pinned 8088
through its motherboard, SDRAM and separate ISA CGA/MDA cards. The assembled
system also exercises DMA and refresh while one selected display crosses into
the shared Direct/Scanlines 720p output. `make sim-fes-pcxt` checks this on the
host. The host-only `make sim-fes-pcxt-fdc` tests the read-only 360 KiB XT
floppy adapter; `make sim-fes-pcxt-media` exercises the runtime mailbox and
physical SDRAM loader, and `make sim-fes-pcxt-mailbox` checks the PC/XT media
ABI. CI runs these focused floppy checks on pull requests. The complete
`make sim-fes-pcxt-dos` simulation boots the pinned GLaBIOS XT/5160 BIOS
and FreeDOS through the same whole-machine SDRAM, keyboard and floppy paths;
it permits downloads of pinned BIOS and FreeDOS fixtures. The DOS profile uses
the runtime PC floppy media path, host HID keyboard input and PC speaker audio.
Host simulations do not qualify hardware. `make build-fes-pcxt-dos CACHE_ROOT=/absolute/toolchain-cache` builds the
normal Quartus DOS package, with authenticated tool/source identity,
three timing seeds and an independent byte-identical rebuild under
`build/fes-pcxt-quartus/`. The [core README](https://github.com/fes-system/fes-pc/blob/main/cores/fes-pcxt/README.md) describes
tool selection and the separate advisory nextpnr diagnostic. Exact-package DOS acceptance is recorded in [core status](../../docs/core-status.md);
a fresh seal needs its own hardware check. The diagnostic ROM, raw board builds
and offline capture checkers remain development tools. External
SDRAM/HDMI timing, whole-board qualification, physically linkable ISA sockets
and BIOS/DOS/game compatibility remain open.

The standalone [PC/AT 286 CPU slice](https://github.com/fes-system/fes-pc/blob/main/cores/fes-pc286/README.md) replays
silicon bus traces against first-party CPU RTL and retains a separate SPK286
speaker control. `make sim-fes-pc286` runs both. `make build-fes-pc286`
builds the experimental DE10 protected-mode package and `make pc286-dos-disk`
creates a local FreeDOS disk. The opt-in
[protected AT system test](https://github.com/fes-system/fes-pc/blob/main/cores/fes-pc286/README.md#protected-at-system-simulation)
runs the complete DE10 system in Verilator with the native CPU. Whole-machine
timing remains provisional.

The pc386 machine's AT core (phase M1 of the [machine design](docs/pc386-machine-design.md))
boots the Bochs BIOS and FreeDOS to a prompt in host simulation with the Bochs
oracle as CPU. Phase M2 adds the RTL VGA, capture, presenter and display plane;
phase M3 adds the speaker, OPL2, Sound Blaster 2.0 DSP and mixer.
`make sim-fes-pc386` runs the device and audio checks plus the presenter,
capture and plane benches. `make sim-fes-pc386-boot` boots FreeDOS, sends a
relative-mouse packet and replays its VGA trace; `make sim-fes-pc386-vga`
checks the marked VGA modes; and `make sim-fes-pc386-sound` runs the audio
start-up exercise. `make sim-fes-pc386-scroll` assembles and runs SCROLLT.COM
against the FreeDOS BIOS on the Bochs oracle CPU. See the
[core README](https://github.com/fes-system/fes-pc/blob/main/cores/fes-pc386/README.md).

The DE25 486SX, 486DX and Pentium host simulators also accept
`--fes-bios probe` or `--fes-bios boot` for the experimental
[FES AT and Super VGA BIOS](https://github.com/fes-system/fes-pc/blob/main/cores/fes-pc386/firmware/fes_at/README.md).
The 64 KiB system and 32 KiB VGA/VESA ROMs build with NASM and Python 3.
The pc386 `vga`, `vbe` and `wfw` machine suites select the pair with
`--fes-bios` on the 486 with DISPI.

## What builds now

Run the commands below from `sources/misteross/`. Preparing one registered
package without an image rebuild is the FES
[core developer workflow](../../docs/core-development.md).

### DE25-Nano board bring-up

The standalone [DE25-Nano diagnostic](boards/de25nano/README.md) exercises
the 50 MHz clock and eight active-low LEDs on the Agilex 5
`A5EB013BB23BE4SCS`. Run `make -C boards/de25nano sim` for host simulation
and `make -C boards/de25nano project` to prepare a local Quartus project.
The explicit Quartus Pro build produces a JTAG `.sof` diagnostic; it does
not export a described package. Compiler fitting, timing and physical
acceptance require the configured Pro installation and a DE25-Nano board.

The board definition lives in
[`mister-packages`](../mister-packages/packages/board/de25_nano.yaml).
The separate canonical DE25 MENU producer shares the four bridge FIFOs'
five-edge reset releases through one flag pipeline per receiving clock; each
FIFO side keeps its local parent as its sole asynchronous functional reset. It checks
and retains the eleven exact generated inputs and verifies the derived wiring
before and after compilation. Existing reset SDCs stay unchanged. This source
repair does not close the remaining reset or HDMI signoff findings; package
and native acceptance remain separate gates.
The standard Spectrum and Atari ST producers are `boards/de25nano/producers/build_spectrum_package.py`
and `build_atari_st_package.py`, sharing `build_machine_package.py` and the ZX81's gates;
their packages are format 3 with firmware uploaded at launch.

A core's own repository can build one persona of that shell:
`boards/de25nano/producers/build_hdmi_pr_shell_release.py` releases the sealed static shell, and
`build_hdmi_pr_persona_package.py` compiles one persona against it into a persona package (`build`)
and puts packages into an ordinary shell bundle (`compose`). See
[the DE25 board notes](docs/architecture/de25-board.md#separately-built-personas).

The persistent HDMI+PR shell producer `boards/de25nano/producers/build_hdmi_pr_shell_package.py`
seals the `de25-hdmi-pr-shell-v1` bundle (`shell.core.rbf` plus the default 9-persona set
`idle`, `zx81`, `486sx`, `pong`, `spectrum` / `persona_spectrum_b2.slot0.rbf` ->
`persona_spectrum.rbf`, `c64` / `persona_c64_b2.slot0.rbf` -> `persona_c64.rbf`, `pcxt` /
`persona_pcxt_b2.slot0.rbf` -> `persona_pcxt.rbf`, `atari_st` /
`persona_atari_st_b2.slot0.rbf` -> `persona_atari_st.rbf`, and `pc286` /
`persona_pc286_b2.slot0.rbf` -> `persona_pc286.rbf` with `MAX_BUILD_RECORD_SIZE = 128 * 1024`).
Unlike the standalone ZX81 persona's compiled ROM, `spectrum` requires a 16 KiB ROM (`128 KiB`
M20K tape/snapshot store), `c64` requires a 36 KiB ROM (`174,848`-byte M20K D64 disk store),
`pcxt` (`0xc0030008`, `fes.pcxt-dos`) requires a 73,728-byte BIOS+CGA/MDA font image plus the
256 MiB HPS DDR window, and `atari_st` (`0xc0030009`, `fes.atari-st`) requires a 192 KiB
ROM plus an HPS DDR SMMU window (`512 KiB` ST RAM + `820 KiB` writable `.st` floppy store), all uploaded at launch via
`fes.fabric.firmware-upload` `1.0`, while `pc286` (`0xc003000b`, `fes.pc286`) uses a built-in
96 KiB M20K VGA+AT BIOS ROM with the 256 MiB HPS DDR window and `fes.computer` `1.1` (`fes.media.ata-disk`, `fes.keyboard.events`); see [boards/de25nano/hdmi_pr_shell/README.md](boards/de25nano/hdmi_pr_shell/README.md).
The standard pc386 producer is `boards/de25nano/producers/build_pc386_package.py`;
its package is format 2, with all machine memory in a window in HPS DDR.
The 486SX and 486DX models link the GPLv3 [FES AT and Super VGA BIOS](https://github.com/fes-system/fes-pc/tree/main/cores/fes-pc386/firmware/fes_at)
by default.
`build_pcp5_package.py` builds `fes.pcp5`, the same DE25 AT board with the P5 CPU,
as a format 2 package of the same form.
The ZX81's DE25 producer is in [fes-zx81](https://github.com/fes-system/fes-zx81).
Compile-only retains an unadmitted candidate; native catalog acceptance remains
separate. The standalone BRAM maintenance recipe remains diagnostic.

The `fes.core` 2.0 Format 6 multi-media pilot producer is
`boards/de25nano/producers/build_core_pilot_package.py`. Invoke it from
`sources/misteross/` as
`python3 boards/de25nano/producers/build_core_pilot_package.py --quartus-root <quartus-pro-26.3> --vendor-archive <de25-vendor-archive>`
(sharing `build_machine_package.py` and the ZX81 timing/signoff gates; accepts
`--compile-only`, `--license-file`, and `--package-output`). Host simulation
runs via `make sim-fes-de25-core-pilot`. Compile outputs are written under
`build/de25-core_pilot/<build-id>/attempt-*/` (`core.rbf`, `manifest.toml`,
`build-inputs.json`, `signoff-timing.json`, `build-summary.json`) and the
sealed Format 6 package is exported to `build/packages/<package-id>/` and
`build/packages/<package-id>.fcore` (or `--package-output`). This pilot is a
pure-BRAM (`BOARD_SDRAM = False`, `WINDOW = False`) `de25-core-v2` core with
unit-0 `rom-load` cartridge (reset-held only), unit-1 `removable` hot-swap
disk, `fes.video.scanout` 1.0 + `fes.video.overlay` 1.0, `fes.input.gamepad`
1.0, and `fes.audio.pcm-s16-stereo-48k` 1.0. It is not registered in
`config/core-library.toml`; misteross stops at the sealed `.fcore`/RBF
artifact, and DE25 Linux/FesOS hardware qualification remains a separate gate.

#### DE25 App Core SDK and `fes.appcore-bench`

The freestanding `fes.appcore.v1` SDK compiles core-supplied AArch64 App Core
routines (`.text`/`.rodata`/`.dynamic`/`.fes_appcore_exports`) into an
`ET_DYN` shared ELF with zero dynamic-linker or libc dependencies:

- **Compiler/linker lane (`scripts/build_appcore_elf.py`):** Uses
  `aarch64-linux-gnu-gcc` with `-std=c11 -O2 -fPIC -ffreestanding -fno-builtin
  -mno-outline-atomics`, `scripts/appcore.lds`, `scripts/appcore_rt.c`, and
  `sources/FogCast/appcore/include/fes_appcore.h`, then validates the output via
  `validate_appcore_elf`.
- **Zero-Quartus repacker (`scripts/repack_appcore.py`):** Repacks an existing
  sealed Format 2, 3, or 6 DE25 `.fcore` into Format 6 carrying `[cpu]` and
  `appcore.elf` without changing `core.rbf` or `build.id`. Writes
  `<package-id>.fcore` and `<package-id>.repack.json`. Both
  `export_core_package.py` copies also accept `--appcore`, and
  `build_machine_package.py` accepts `cpu`, `appcore_sources`,
  `appcore_include_dirs`, and `--appcore-elf` (for Quartus hosts without
  `aarch64-linux-gnu-gcc`).
- **Benchmark producer (`boards/de25nano/producers/build_appcore_bench_package.py`):**
  Builds the Format 6 `de25-core-v2` `fes.appcore-bench` core exercising all
  three DE25 App Core slots (`perf1` custom `1280x720` presenter with lossless
  row-719 telemetry footer, `perf0` opt-in `W^X` JIT check plus 1024-round
  Tier B `fes.fabric.de25-coherent-arena` 1.0 `LDAXR`+`WFE` latency benchmark,
  and `eff0` cooperative pipeline). Invoke from `sources/misteross/` as
  `python3 boards/de25nano/producers/build_appcore_bench_package.py --quartus-root <quartus-pro-26.3> --vendor-archive <de25-vendor-archive>`.
  Compile outputs are written under `build/de25-appcore_bench/<build-id>/attempt-*/`
  and the sealed package under `build/packages/<package-id>.fcore`. Host
  Verilator co-simulation runs via
  `python3 scripts/verilator_jobs.py run --stay -- python3 boards/de25nano/appcore_bench/sim/run_cosim.py`.
- **Dreamcast Hybrid bring-up producer (`boards/de25nano/producers/build_dreamcast_hybrid_package.py`):**
  Builds the Format 6 `de25-core-v2` `fes.dreamcast-hybrid` silicon bring-up
  core (`perf0` AArch64 `W^X` SH-4 JIT + NEON `FTRV`, real SH7091 TMU0/INTC
  ACE5-Lite doorbell wake via `LDAXR`+`WFE`, and autonomous Tier B coherent
  L3 Store Queue DMA drain; `perf1` custom `1280x720` presenter with lossless
  row-719 telemetry footer). This is a bring-up-only silicon verification
  target (not a released consumer Dreamcast core; compile-candidate / FesOS
  silicon verification runs via `scripts/powerboat/hil-de25-fesos.sh` with
  `FESOS_DREAMCAST_HYBRID_FCORE`). Invoke from `sources/misteross/` as
  `python3 boards/de25nano/producers/build_dreamcast_hybrid_package.py --quartus-root <quartus-pro-26.3> --vendor-archive <de25-vendor-archive>`
  (accepts `--compile-only` for bring-up fits and `--appcore-elf` for a
  prebuilt `appcore.elf`). Sources live under `boards/de25nano/dreamcast_hybrid/`,
  compile outputs are written under `build/de25-dreamcast_hybrid/<build-id>/attempt-*/`,
  and the sealed package under `build/packages/<package-id>.fcore`. Host
  Verilator co-simulation runs via
  `python3 scripts/verilator_jobs.py remote --host auto -- make -C cores/fes-common/rtl/sh4 hybrid-coh-cosim`.

Both canonical DE25 producers accept `--license-file /absolute/license.dat`
for an existing local Quartus license. When that option is omitted they
discover `FES_DE25_QUARTUS_LICENSE_FILE`, a local file named by
`LM_LICENSE_FILE`, or the host default `~/.altera.quartus/quartus2_lic.dat`.
They copy the selected file into the private build home, use that same
snapshot for both fits and bind its hash and size to the recorded execution
inputs. Temporary home paths are normalized; license contents are not
published. Ambient license servers remain excluded. Discovery happens before
the private build `HOME` hides `~/.altera.quartus`. A host with no local
license file keeps the previous online-lookup path. The option changes no
timing, independent rebuild or package admission gate.
The existing DE10-Nano producers, package admission and Quartus 17.0.2
oracles retain their current target. The standalone clock/LED diagnostic does
not implement the managed Linux/core lifecycle; see the FES
[DE25 integration guide](../../docs/de25-linux.md) for that path.

The DE25 combined client proof ([reference computer](boards/de25nano/reference-computer/README.md)) runs the
runtime's DE25 computer and PR control code against a small machine that belongs
to no core.
`make sim-fes-de25-combined` runs it with the native client only; CI runs this
target for pull requests that change a file it compiles (the set is
declared in `scripts/test_policy.py`). `make sim-fes-de25-combined-full` adds
the AArch64 client, built with `aarch64-linux-gnu-g++` and run under QEMU; the
nightly runs it as the `de25-combined` simulation family.

The original shared Z80 CPU has NMOS and documented fast variants. Run
`make sim-fes-z80` for standalone instruction, flag and pin timing checks; see
[the CPU contract](cores/fes-common/rtl/z80/README.md) for interfaces and the
Cyclone V timing diagnostic. ZX81 and the Spectrum models select the
NMOS variant; the Spectrum ULA stretches its clock enables for contention.
Each machine needs its own timing and kit acceptance.

### OSS experiments

`make toolchain` (GPU router off), then `make sim EXP=…` and `make oss EXP=…`.
Output is `build/oss/<experiment>/top.rbf`.

The closed set is the keys of `scripts/experiment_policy.py`. Any other name
fails. The narrative list is the [experiment catalog](docs/oss-experiments.md).
Each design's contract is `experiments/<name>/expected.md`.

`make toolchain` and `make toolchain-fes` install into the same
`build/toolchain` prefix. The last one run wins. Freeze-scaffold pass 2 needs
the HIP tools from `make toolchain-fes`, not the GPU-off build.

### Cores

| Package | Simulate | OSS seal | Quartus | Parent recipe |
| --- | --- | --- | --- | --- |
| `fes.menu` | `python3 scripts/sim_fes_menu.py` | `make build-fes-menu-package` | none | image idle display, not a playable core |
| `fes.pong` | `make sim-fes-pong` | `make build-fes-pong` | none on the product path | library, supported |
| `fes.spectrum` (48K, 128K/+2, +2A/+3, Pentagon) | `make sim-fes-spectrum` | `make build-fes-spectrum` | none | library, experimental |
| `fes.ramtest` | `make sim-fes-ramtest` | `make build-fes-ramtest-100` | `make build-fes-ramtest-quartus` (oracle) | library utility, supported, OSS 100 MHz |
| splash / idle | `make sim-fes-splash` | `make build-fes-splash` | none | `sealed/fes-splash.rbf`, not a play package |

Core details are in [Cores](docs/cores.md).

Sealed outputs:

```text
build/fes-pong/core.rbf
build/packages/<package-id>/manifest.toml
build/packages/<package-id>/core.rbf
build/fes-splash/core.rbf
sealed/fes-splash.rbf
```

An `(oracle)` entry in the Quartus column is a bring-up check whose
`build/fes-<name>-quartus/core.rbf` is not a product artifact. It is not a
fallback when an OSS producer fails.

## Toolchains

```sh
make toolchain-check
make toolchain
```

`make toolchain` is the generic OSS lane (GPU router off), including splash.
`make toolchain-fes` provisions the repository-level `toolchain.lock` HIP
lane for consumers that still select that lock. Every registered OSS core has a
matching `toolchain-fes-<core>` target that provisions its
`cores/fes-<core>/toolchain.lock`: menu, Pong,
C64, Spectrum, RAM Tester and Atari ST. Without a
cache, each producer reads the local install that its own target writes.
Menu pins nextpnr `1eecf877` and Pong's lock pins `552ba246`, so each has its own slot. Atari ST uses
nextpnr `5fe55f3d` from nextpnr #276; its shell validator requires that
producer pin's exact F0/F1 `$ROUTETHRU` map. Each lock has its own slot.
Spectrum uses nextpnr `bd7a1c0d` and C64 uses `219c260e`. Both check
the F0/F1 map from #276. The validators select the map from each producer's lock; they do
not broaden the reserved-boundary guard. The other locks are byte copies
of the repository lock (nextpnr `9128800f`), so a shared `CACHE_ROOT` reuses
its cached slot for them. The factory recipe stays HIP. The October kit notes do
not accept a shared-pin seal. See [Cores](docs/cores.md).

## Freeze-scaffold cartridges

These are OSS place-and-route experiments (`900`–`907`), not a `fes.zx81`
seal. Cart rules, the ZX81 socket commands and kit probes are in
[OSS place-and-route testing](docs/oss-pnr.md#freeze-scaffold-cartridges).

Cart A is synth-only. Build it with `make oss EXP=900_expansion_bus`, then
compose it onto a routed 901 shell. Pass 2 needs HIP nextpnr from
`make toolchain-fes`.

```sh
make oss EXP=900_expansion_bus
python3 scripts/build_fes_slot.py \
  --shell-json build/oss/901_plugged_base/routed.json \
  --shell-rbf build/oss/901_plugged_base/top.rbf \
  --cart 900_expansion_bus \
  --output build/oss/composed_901_plus_900.rbf
```

`NEXTPNR_MISTRAL` overrides the binary. Locked nextpnr `9128800f` provides
`--fes-scaffold` and `--fes-cart`. A binary without those flags fails closed.
This path does not seal `fes.zx81`.

## Layout

| Path | What it is |
| --- | --- |
| `experiments/` | OSS primitive and freeze-scaffold designs |
| `cores/` | Described packages and the splash |
| `cores/fes-common/` | RTL shared by more than one core |
| `scripts/experiment_policy.py` | Closed experiment list and checks |
| `scripts/build_fes_*.py` | Core producers |
| `toolchain.lock` | Shared OSS compiler pin (Yosys `a4f4f071`, Mistral `8fcc4cb4`, nextpnr `9128800f`) and the HIP cache slot for every described recipe whose lock matches it |
| `cores/fes-spectrum/toolchain.lock`, `cores/fes-c64/toolchain.lock` | Spectrum pins nextpnr `bd7a1c0d` and C64 pins `219c260e`. Both check the F0/F1 map. |
| `boards/de10nano/` | Shared device and pin constraints |
| `sealed/` | Tracked splash/idle RBF |
| `build/` | Generated tools and RBFs, not source |
| `docs/validation/` | Dated evidence |

`make clean` is not implemented. Remove one experiment's `build/oss/<name>`
directory. Do not delete `build/toolchain` unless you intend to rebuild the
compilers.
