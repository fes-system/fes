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

ZX81, SMS, SG-1000, Apple II, C64, Spectrum and Atari ST seal format-3 packages
containing a blank base RBF and an authenticated ROM map. ZX81 requires an
exact 8192-byte firmware input (`make zx81-openrom` builds a free one into
`build/zx81-openrom`; see [FES ZX81](../../docs/fes-zx81.md#open-rom)); SMS requires an exact 32768-byte cartridge
input; SG-1000 requires an exact 16384-byte cartridge input. The factory
Coleco producer seals format-4 packages with an exact 8192-byte `coleco-bios`
and 16384-byte `coleco-cart`. Map extraction checks the selected Mistral
database, routed ROM placements and blank INIT bits. ROM-less producers
retain format 2. The Coleco MegaCart development producer emits format 4.
Which format is current is the FES [core alignment](../../docs/core-alignment.md)
contract. See [functional input identity](docs/architecture/identity-and-lanes.md#functional-input-identity).

Coleco [video parts](docs/cores.md#video-parts-development-lane) link direct or
scanline processing into a frozen pixel-clock socket. The separate native-pixel
lane moves frame capture/scaling into a shared Direct/Scanlines consumer;
`make sim-fes-native-video` and `make sim-fes-coleco-native` validate it on the
host. `make synth-fes-native-video CACHE_ROOT=/absolute/cache` checks both
native consumers with the locked compiler; it does not route or seal them.
`make build-fes-coleco-native-video` seals a shell with a wider socket;
the existing part producer selects the matching native Direct/Scanlines backend
from its sealed marker. `make sim-fes-native-socket` checks the socket and both
parts together. FES selects this native shell for the factory package and
publishes both parts against that exact package. Native shells require a linked
part before launch. The raster lane remains available through
`make build-fes-coleco-video`, with separate slot/map/layout identities.
Hardware acceptance is recorded separately. The standalone `make build-fes-coleco`
command retains its CPU-only socket; `make build-fes-coleco-video` explicitly
builds the video variant. The shared RTL contract is owned by
[mister-packages](../mister-packages/docs/video-parts.md).

The bootstrap image installs `fes.menu` only (fes#919). First-party playable
offerings install through the core library; `config/core-library.toml` registers
`fes.pong`, `fes.zx81`, `fes.coleco` and `fes.ramtest` as supported, and
`fes.spectrum`, `fes.spectrum128`,
`fes.spectrum-plus3`, `fes.pentagon`, `fes.atari-st`, `fes.c64`, `fes.apple2`
and `fes.riscv` as experimental. `fes.menu` is the idle display,
not a playable library entry. A package is not registered merely because its
producer exists. SMS and SG-1000 retain development recipes but are outside
the first-party catalog.

The first 16-bit machine is the [Atari 520ST](cores/fes-atari-st/README.md):
real 68000, physical SDRAM arbitration, pluggable 192 KiB firmware and
expansion, peripherals, and all three ST video modes through shared
direct/scanline parts. Stock EmuTOS reaches GEM in host simulation through
the SDRAM and video paths. Run `make sim-fes-atari-st`; the registered HIP
producer is `make build-fes-atari-st`. The library install selects its firmware
shell and sealed Direct/Scanlines companions. Firmware remains a separate user
input; the image does not bundle EmuTOS or Atari ROMs.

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
`build/fes-pcxt-quartus/`. The [core README](cores/fes-pcxt/README.md) describes
tool selection and the separate advisory nextpnr diagnostic. Exact-package DOS acceptance is recorded in [core status](../../docs/core-status.md);
a fresh seal needs its own hardware check. The diagnostic ROM, raw board builds
and offline capture checkers remain development tools. External
SDRAM/HDMI timing, whole-board qualification, physically linkable ISA sockets
and BIOS/DOS/game compatibility remain open.

The standalone [PC/AT 286 CPU slice](cores/fes-pc286/README.md) replays
silicon bus traces against first-party CPU RTL and retains a separate SPK286
speaker control. `make sim-fes-pc286` runs both. `make build-fes-pc286`
builds the experimental DE10 protected-mode package and `make pc286-dos-disk`
creates a local FreeDOS disk. The opt-in
[protected AT system test](cores/fes-pc286/README.md#protected-at-system-simulation)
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
[core README](cores/fes-pc386/README.md).

The DE25 486SX, 486DX and Pentium host simulators also accept
`--fes-bios probe` or `--fes-bios boot` for the experimental
[FES AT and Super VGA BIOS](cores/fes-pc386/firmware/fes_at/README.md).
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

The persistent HDMI+PR shell producer `boards/de25nano/producers/build_hdmi_pr_shell_package.py`
seals the `de25-hdmi-pr-shell-v1` bundle (`shell.core.rbf` plus the default 14-persona set
`idle`, `zx81`, `486sx`, `pong`, `riscv`, `spectrum` / `persona_spectrum_b2.slot0.rbf` ->
`persona_spectrum.rbf`, `c64` / `persona_c64_b2.slot0.rbf` -> `persona_c64.rbf`, `pcxt` /
`persona_pcxt_b2.slot0.rbf` -> `persona_pcxt.rbf`, `atari_st` /
`persona_atari_st_b2.slot0.rbf` -> `persona_atari_st.rbf`, `apple2` /
`persona_apple2_b2.slot0.rbf` -> `persona_apple2.rbf`, `pc286` /
`persona_pc286_b2.slot0.rbf` -> `persona_pc286.rbf`, `sg1000` /
`persona_sg1000_b2.slot0.rbf` -> `persona_sg1000.rbf`, `coleco` /
`persona_coleco_b2.slot0.rbf` -> `persona_coleco.rbf`, and `sms` /
`persona_sms_b2.slot0.rbf` -> `persona_sms.rbf` with `MAX_BUILD_RECORD_SIZE = 128 * 1024`).
Unlike the standalone ZX81 persona's compiled ROM, `spectrum` requires a 16 KiB ROM (`128 KiB`
M20K tape/snapshot store), `c64` requires a 36 KiB ROM (`174,848`-byte M20K D64 disk store),
`pcxt` (`0xc0030008`, `fes.pcxt-dos`) requires a 73,728-byte BIOS+CGA/MDA font image plus the
256 MiB HPS DDR window, `atari_st` (`0xc0030009`, `fes.atari-st`) requires a 192 KiB
ROM plus an HPS DDR SMMU window (`512 KiB` ST RAM + `820 KiB` writable `.st` floppy store), and
`apple2` (`0xc003000a`, `fes.apple2`) requires a 16 KiB Apple II+ ROM (`143,360`-byte M20K Disk II store), all uploaded at launch via
`fes.fabric.firmware-upload` `1.0`, while `pc286` (`0xc003000b`, `fes.pc286`) uses a built-in
96 KiB M20K VGA+AT BIOS ROM with the 256 MiB HPS DDR window and `fes.computer` `1.1` (`fes.media.ata-disk`, `fes.keyboard.events`), and `sg1000` (`0xc003000c`, `fes.sg1000`, `fes.application` `1.0` `caps=0x0036`), `coleco` (`0xc003000d`, `fes.coleco`, `fes.application` `1.0` `caps=0x007e` with built-in 8 KiB reset ROM), and `sms` (`0xc003000e`, `fes.sms`, `fes.simple-computer` `1.0` `caps=0x001f`) stage cartridges over `fes.media.blob`/`fes.media.blob-stream` with deferred `ExecutionRelease`; see [boards/de25nano/hdmi_pr_shell/README.md](boards/de25nano/hdmi_pr_shell/README.md).
The standard pc386 producer is `boards/de25nano/producers/build_pc386_package.py`;
its package is format 2, with all machine memory in a window in HPS DDR.
The 486SX and 486DX models link the GPLv3 [FES AT and Super VGA BIOS](cores/fes-pc386/firmware/fes_at/)
by default.
`build_pcp5_package.py` builds `fes.pcp5`, the same DE25 AT board with the P5 CPU,
as a format 2 package of the same form.
The canonical standard ZX81 producer is `boards/de25nano/producers/build_zx81_package.py`.
Its `--model zx81|zx80|ts1000|ts1500` selects the ZX81-family machine; each model
is its own package (`fes.zx81`, `fes.zx80`, `fes.ts1000`, `fes.ts1500`) with the
model's open ROM linked and its `zx81_model.vh` define in the QSF. The ZX80 package
declares no tape write.
It selects the shared computer core, the model's stock internal RAM (1 KiB ZX81 and
ZX80, 2 KiB TS1000, 16 KiB TS1500, mirrored through `$4000`–`$7FFF`), allocated session
display and fixed audio under `de25-linux-computer-v1`. The board recipe binds
actual Quartus tools and source before generation, keeps scanout as the sole
fabric memory initiator and verifies the generated topology before and after
compilation. Package export requires complete numerical/signoff coverage,
fresh fitted input/output-reference review and an independently identical RBF.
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

The original RV32I CPU in `cores/fes-common/rtl/riscv` is the first-party
RISC-V lane; `make sim-fes-riscv` checks it against an independent model and
runs the [fes.riscv](cores/fes-riscv/README.md) system and board shell.
`make build-fes-riscv` seals that package through the shared HIP lane.

The DE25 combined client proof (`boards/de25nano/link-proof/zx81-computer/proof.py`)
runs the runtime's DE25 computer and PR control code against the ZX81 RTL.
`make sim-fes-de25-combined` runs it with the native client only; CI runs this
target for pull requests that change a runtime file it compiles (the set is
declared in `scripts/test_policy.py`). `make sim-fes-de25-combined-full` adds
the AArch64 client, built with `aarch64-linux-gnu-g++` and run under QEMU; the
nightly runs it as the `de25-combined` simulation family, and a failure holds
back only the DE25 ZX81-family cells.

The original shared Z80 CPU has NMOS and documented fast variants. Run
`make sim-fes-z80` for standalone instruction, flag and pin timing checks; see
[the CPU contract](cores/fes-common/rtl/z80/README.md) for interfaces and the
Cyclone V timing diagnostic. SG-1000, ZX81 and the Spectrum models select the
NMOS variant; the Spectrum ULA stretches its clock enables for contention.
Coleco and SMS still instantiate TV80/T80. [Core alignment](../../docs/core-alignment.md)
schedules the move onto `fes_z80_nmos` one machine at a time. That swap has
not landed for those two packages.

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
| `fes.zx81` | `make sim-fes-zx81` (includes live session display) | `make build-fes-zx81` (advisory) | `make build-fes-zx81-quartus` (registered) | library, supported |
| `fes.zx80` | `make sim-fes-zx81` | `make build-fes-zx80` (advisory) | `make build-fes-zx81-quartus MODEL=zx80` (registered) | library, experimental, package-only |
| `fes.ts1000` | `make sim-fes-zx81` | `make build-fes-ts1000` (advisory) | `make build-fes-zx81-quartus MODEL=ts1000` (registered) | library, experimental, package-only |
| `fes.ts1500` | `make sim-fes-zx81` | `make build-fes-ts1500` (advisory) | `make build-fes-zx81-quartus MODEL=ts1500` (registered) | library, experimental, package-only |
| `fes.coleco` | `make sim-fes-coleco` | `make build-fes-coleco` | `make build-fes-coleco-quartus` (oracle) | library, supported |
| `fes.sms` | `make sim-fes-sms` and `make sim-fes-sms-oss` | `make build-fes-sms` | `make build-fes-sms-quartus` (oracle) | development; outside first-party catalog |
| `fes.sg1000` | `make sim-fes-sg1000-rom-link` (plus `make sim-fes-sg1000` and `make sim-fes-sg1000-oss` diagnostics) | `make build-fes-sg1000` | `make build-fes-sg1000-quartus` (oracle) | development; outside first-party catalog |
| `fes.spectrum` (48K) | `make sim-fes-spectrum` | `make build-fes-spectrum` | none | library, experimental |
| `fes.spectrum128` (128K/+2) | `make sim-fes-spectrum` | `make build-fes-spectrum128` | none | library, experimental |
| `fes.spectrum-plus3` (+2A/+3) | `make sim-fes-spectrum` | `make build-fes-spectrum-plus3` | none | library, experimental |
| `fes.pentagon` (Pentagon 128) | `make sim-fes-spectrum` | `make build-fes-pentagon` | none | library, experimental |
| `fes.ramtest` | `make sim-fes-ramtest` | `make build-fes-ramtest-100` | `make build-fes-ramtest-quartus` (oracle) | library utility, supported, OSS 100 MHz |
| `fes.riscv` | `make sim-fes-riscv` | `make build-fes-riscv` | none | library, experimental |
| splash / idle | `make sim-fes-splash` | `make build-fes-splash` | none | `sealed/fes-splash.rbf`, not a play package |

Set `FES_ZX81_ROM` to the user-supplied edition 3 BASIC image for the BASIC,
expansion and SAVE simulations. No ZX81-family package build takes a ROM: the
OSS and Quartus producers both seal blank ROM lanes, and the user's ROM is
linked at launch. Pull-request CI runs
`make sim-fes-zx81-smoke`, which boots the open diagnostic firmware and runs the
ROM-independent model and ZX80 tape-load probes.

`fes.sms` uses `fes.simple-computer`; `fes.sg1000` uses `fes.application`
with two gamepad ports. Both use sealed, linked cartridge ROMs. Their Quartus
diagnostic builds use a media mailbox; the ROM-link OSS packages disable blob
commands. Do not use `fes.mastersystem`.
The SMS OSS producer (`fes-sms`) is a first-pass HIP
seed/weight search: it starts at seed 3 / HeAP 1000, then the remaining seeds
and weight 300. Core details are in [Cores](docs/cores.md).

Sealed outputs:

```text
build/fes-pong/core.rbf
build/fes-zx81-oss/core.rbf
build/fes-coleco-socket-v2/core.rbf
build/fes-sms-oss/core.rbf
build/fes-sg1000-oss/core.rbf
build/fes-riscv/core.rbf
build/packages/<package-id>/manifest.toml
build/packages/<package-id>/core.rbf
build/fes-splash/core.rbf
sealed/fes-splash.rbf
```

The Quartus column has two kinds of command. A `(registered)` entry is the
package producer that `config/core-recipes.toml` selects for that core: the
ZX81 family is sealed by Quartus Lite, its seeds come from that row's
`[recipes.quartus].seeds`, and its nextpnr build is advisory. An `(oracle)`
entry is a bring-up check whose `build/fes-<name>-quartus/core.rbf` is not a
product artifact. Neither kind is a fallback when an OSS producer fails.

The ZX81 1.7.0 source drives HDMI through the shared `fes.video.session-display`
plane, which blends runtime-owned DDR frames over the machine picture for
in-session HDMI controls. Opening and returning preserve CPU, RAM, firmware, expansion, capture
and audio. Simulation covers complete-frame presentation, asynchronous display
control, live cassette operations and ordered drain/fault handling. A scoped
zero-build-ID route demonstrates three-clock feasibility with the locked ZX81
tools; it is not a sealed package or kit acceptance. A new clean-source seal and
exact-artifact HDMI/machine-state check remain required before hardware acceptance.

## Toolchains

```sh
make toolchain-check
make toolchain
```

`make toolchain` is the generic OSS lane (GPU router off), including splash.
`make toolchain-fes` provisions the repository-level `toolchain.lock` HIP
lane for consumers that still select that lock. Every registered OSS core has a
matching `toolchain-fes-<core>` target that provisions its
`cores/fes-<core>/toolchain.lock`: menu, Pong, Coleco, SMS,
SG-1000, Apple II, C64, Spectrum, RISC-V, RAM Tester and Atari ST. Without a
cache, each producer reads the local install that its own target writes.
The ZX81 family's registered lock is `cores/fes-zx81/quartus.lock`
(Quartus Lite through `QUARTUS_ROOTDIR`). Its `make toolchain-fes-zx81`
target provisions `cores/fes-zx81/toolchain.lock`, which supplies the pinned
Mistral ROM database that producer reads and the advisory nextpnr shell and
carts. Menu and the advisory ZX81 lane pin nextpnr `1eecf877`, Pong's lock pins `552ba246`, and
RISC-V's `8f453ebc`, so each has its own slot. Apple II, Atari ST and C64 use
nextpnr `5fe55f3d` from nextpnr #276; their shell validators require that
producer pin's exact F0/F1 `$ROUTETHRU` map. Apple II and C64 share one slot,
while the Atari ST lock has its own. Spectrum uses nextpnr main `bd7a1c0d`,
which contains #276 as merged, and has its own slot. Coleco has its own slot
at nextpnr `bec82e36`, which includes #296 and #299 and retains #276's exact
F0/F1 `$ROUTETHRU` map. Its Yosys pin matches the repository lock
(`a4f4f071`). The Coleco
development shell still uses nextpnr `9128800f`, whose exact route-through
map is C/D. The validators select the map from each producer's lock; they do
not broaden the reserved-boundary guard. The other four locks are byte copies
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
| `cores/fes-apple2/toolchain.lock`, `cores/fes-c64/toolchain.lock` | Per-core locks using nextpnr `5fe55f3d` for the #276 F0/F1 boundary route-through map |
| `cores/fes-spectrum/toolchain.lock` | Per-core lock using nextpnr main `bd7a1c0d` (#276 merged, same F0/F1 map) |
| `cores/fes-coleco/toolchain.lock` | Coleco's nextpnr `bec82e36` pin; Yosys matches the repository lock (`a4f4f071`). The nextpnr pin has its own HIP cache slot |
| `boards/de10nano/` | Shared device and pin constraints |
| `sealed/` | Tracked splash/idle RBF |
| `build/` | Generated tools and RBFs, not source |
| `docs/validation/` | Dated evidence |

`make clean` is not implemented. Remove one experiment's `build/oss/<name>`
directory. Do not delete `build/toolchain` unless you intend to rebuild the
compilers.
