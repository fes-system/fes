# mister-packages

Development lives in the FES repository under `sources/mister-packages`.
The former standalone repository is archived.

This module owns shared board/SoC/MMIO definitions, FES ABI contracts,
programming-profile declarations, format-2/3/4/5 package schemas and conformance
fixtures. Go emitters generate C, C++14, Go and Verilog consumers. FES runs
`make generate` and `make check-generated` across the tracked modules.

## Schema and generation flow

Every wire offset, ABI opcode, programming profile, and package conformance
corpus has one canonical source here; `make generate` (`scripts/generate.py`)
validates the YAML definitions backing `consistency.GENERATED` and emits
checked-in consumers across all four modules, and `make check-generated`
(`scripts/generate.py --check`) also validates standalone `consistency.VALIDATED`
definitions (such as `packages/board/de25_nano.yaml`) and fails on any drift:

```mermaid
flowchart LR
  subgraph Sources["Canonical Definitions (sources/mister-packages/)"]
    YAML["packages/\nabi/ | board/ | cpu/ | fabric/\nplatform/ | programming/ | registers/ | soc/"]
    Fix["testdata/\ncore-bundle-v2..v5 | core-persistence-v1\nmedia-data-v1 | *-exchanges.json"]
  end

  Gen["make generate\n(scripts/generate.py +\ncmd/mister-packages validate / emit-*)"]

  subgraph Consumers["Checked-in Consumers (78 generated files + synced fixtures)"]
    FES["FES parent\n(emit-c, emit-cpp, emit-go:\nimage/kernel/, platform/embedded/)"]
    FC["FogCast\n(emit-go + corepackage/protocol fixtures)"]
    RT["libmister-runtime\n(emit-cpp + unit test fixtures)"]
    OSS["misteross\n(emit-c, emit-cpp, emit-verilog\n+ core/board generated RTL & fixtures)"]
  end

  YAML --> Gen
  Fix --> Gen
  Gen --> FES
  Gen --> FC
  Gen --> RT
  Gen --> OSS
```

Format5 describes a DE25 cold-start base plus its default empty partial persona.
The three exact members, controller identity and frozen-root bindings are
specified in [the schema guide](docs/schema.md#static-expansion-package-format-5).
The shared Go/C++/Python structural fixtures do not qualify a physical partial
configuration. The static programming pair is declared; runtime admission stays
disabled by default and requires its explicit qualification build flag.

Standalone board definitions support `validate` and `report`, independently of
SoC and CPU definitions. DE25-Nano starts with descriptive FPGA bring-up pins;
the DE25 programming registry declares the BRAM computer, allocated MENU and
standard allocated-session and static-startup computer pairs. The standard profile is
`de25-linux-computer-v1`; runtime admission requires its exact ZX81 contract,
without a reserved HPS DDR window. These rows do not qualify a hardware package. Board metadata
does not emit Quartus constraints. For example, from this module:

```sh
go run ./cmd/mister-packages validate packages/board/de25_nano.yaml
go run ./cmd/mister-packages report packages/board/de25_nano.yaml
```

The internal [`fes.fabric.de25-hps-mailbox`](packages/fabric/fes_fabric_de25_hps_mailbox.yaml)
definition supplies matching Verilog and C++ constants for the standalone
DE25 GHRD mailbox diagnostic. Its offsets are relative to a diagnostic
Avalon-MM endpoint; it declares no Linux physical address or runtime admission.

The separate [`fes.fabric.de25-ddr-probe`](packages/fabric/fes_fabric_de25_ddr_probe.yaml)
defines bounded, read-only DMA diagnostic registers. [DE25 DDR](docs/de25-ddr.md)
specifies its drain behavior, address domains and planned Linux-owned MENU
allocation. It adds no production runtime or GP interface.

[`fes.fabric.de25-scanout`](packages/fabric/fes_fabric_de25_scanout.yaml) adds
the separate allocated-buffer display diagnostic. [DE25 scanout](docs/de25-scanout.md)
specifies coherent snapshots, accepted/current/displayed identities, slot
ownership and cross-clock drain/reset limits. Version1.3 retains the first
underflow's raster, reader occupancy and maximum request/response gaps through
STOP and drain. It grants no hardware admission.

[`fes.fabric.de25-computer`](packages/fabric/fes_fabric_de25_computer.yaml)
defines the standalone HPS-to-ZX81 command transport. [DE25 computer](docs/de25-computer.md)
describes atomic GPO submission, retained ACK state, keyboard/tape delivery and
permanent fault containment. Its generated C++ consumer also serves the
scripted-register native runtime diagnostic client. It adds no runtime
programming or MMIO admission. Its Go consumer gives FogCast the same exact
16,375-byte BRAM tape limit; the agent binds that report to the DE25 target
instead of applying another computer's 16,384-byte window.

The experimental [embedded computer contract](docs/embedded-computer.md) is separate from the Linux transport.

The experimental [`fes.fabric.embedded-rom`](packages/fabric/fes_fabric_embedded_rom.yaml)
definition supplies matching C and Verilog constants for the relative ROM FIFO
endpoint. It describes identity, held state, exact byte counts and CRC; it names
no physical address, SMC operation or accepted programming profile.

[`fes.fabric.firmware-upload`](docs/firmware-upload.md) carries launch-time
machine firmware over the fes.computer mailbox framing, for boards whose
bitstream cannot take linked ROM lanes. It supplies Verilog constants; a
package declares it as a required manifest interface.

[`fes.fabric.de25-ata-paged`](packages/fabric/fes_fabric_de25_ata_paged.yaml)
defines the demand-paged ATA hard-disk shared-window protocol for DE25 486
cores (up to 2 GiB, 4,194,304 512-byte sectors, with BIOS CHS translation modes
in `DiskCommit` word 7 bits 1:0). It supplies matching Verilog, C++ and Go
constants; a DE25 486 package declares it as a required manifest interface
alongside `fes.media.ata-disk` 1.0 and `fes.fabric.de25-hps-window` 1.0.
The optional `fes.fabric.de25-ata-paged-large` 1.0 beside it raises the limit
to 128 GiB less one sector, and 65,535 cylinders
([computer I/O](docs/computer-io.md#images-past-2-gib-fesfabricde25-ata-paged-large-10)).

[`fes.fabric.pc386-atapi-cd`](packages/fabric/fes_fabric_pc386_atapi_cd.yaml)
defines the shared-window control page and data ring layout for pc386 ATAPI
CD-ROM transport (`0x02000000`–`0x024FFFFF`). It supplies matching Verilog and
C++ constants shared between the RTL transport and the runtime MMC-1 library.

[`fes.fabric.de25-save-memory`](packages/fabric/fes_fabric_de25_save_memory.yaml)
defines how a core's [save memory](docs/computer-io.md#save-memory) passes
through the shared window (`0x03000000`–`0x0303FFFF`). It supplies matching
Verilog, C++ and Go constants; a package declares it as a required manifest
interface alongside `fes.media.atapi-cd` 1.0.

[`fes.fabric.pc386-mpu401`](packages/fabric/fes_fabric_pc386_mpu401.yaml)
defines the shared-window control page and ring layout for pc386 MPU-401 MIDI
(UART mode, `330h`–`331h`, IRQ 2/9) TX/RX byte rings and 48 kHz stereo PCM audio
return (`0x02500000`–`0x0257FFFF`). It supplies matching Verilog, C++ and Go
constants shared between the RTL bridge and the runtime transport.

[`fes.fabric.pc386-serial`](packages/fabric/fes_fabric_pc386_serial.yaml)
defines the shared-window control page and ring layout for DE25 pc386 COM1
NS16550A UART (`3F8h`–`3FFh`, IRQ 4) TX/RX byte rings and modem control lines
(`0x02580000`–`0x0258FFFF`). It supplies matching Verilog, C++ and Go constants
shared between the DE25 RTL bridge and the runtime transport.

[`fes.fabric.pc386-net`](packages/fabric/fes_fabric_pc386_net.yaml)
defines the shared-window control page and 16-slot Ethernet frame rings for DE25
pc386 paravirtualized networking (I/O `0x300`–`0x30F`, IRQ 10,
`0x025A0000`–`0x025BFFFF`). It supplies matching Verilog, C++ and Go constants
shared between the DE25 RTL bridge and the runtime transport.

[`fes.fabric.de25-model3-loader`](packages/fabric/fes_fabric_de25_model3_loader.yaml)
(1.8, backward-compatible with 1.0 through 1.7 packages) defines the HPS LWH2F cursor bridge
(`0x10440`), `M3L1` control/input/EEPROM registers, Bank B Backup RAM, `315-5881` Security RAM, upper 32 MiB VROM window, and DSB2 MPEG program/audio windows,
and `FESM3R1` stream constants for Sega Model 3 Step 1.0, Step 1.5, Step 2.0, and Step 2.1 DE25-Nano
cores. Minor version 1.1 adds `CFG` (`0xA8`, bit 0 `FesDe25Model3LoaderCfgStep15`),
stepping values (`FesDe25Model3LoaderStepping10 = 0`, `FesDe25Model3LoaderStepping15 = 1`
at header offset `36..40`), and `FesDe25Model3LoaderInputModeSoccer = 3`.
Minor version 1.2 adds `FesDe25Model3LoaderInputModeVehicleShift4 = 4` and
`FesDe25Model3LoaderInputModeVehicleShiftUpDown = 5` for racing titles.
Minor version 1.3 adds `FesDe25Model3LoaderInputModeAnalogGun = 6` for
positional analog lightgun titles (*The Lost World: Jurassic Park*).
Minor version 1.4 adds `FesDe25Model3LoaderCfgStep20 = 0x02` and
`FesDe25Model3LoaderStepping20 = 2` for Step 2.0 titles (*Virtua Striker 2*).
Minor version 1.5 adds `FesDe25Model3LoaderCfgStep21 = 0x04`,
`FesDe25Model3LoaderStepping21 = 3`, `FesDe25Model3LoaderSecKeyOffset = 0xAC`,
`FesDe25Model3LoaderSecurityRamOffset = 0x01020000`, and
`FesDe25Model3LoaderSecurityRamBytes = 0x00020000` for Step 2.1 and `315-5881`
encrypted 32 MiB-VROM titles (*Virtua Striker 2 '98*, *Virtua Striker 2 '99.1* / *'99*).
Minor version 1.6 adds `FesDe25Model3LoaderCfgVrom64 = 0x08`,
`FesDe25Model3LoaderCfgSki = 0x10`, `FesDe25Model3LoaderBankBVromHiOffset = 0x20000000`,
`FesDe25Model3LoaderBankBVromHiBytes = 0x02000000`, and input modes
`FesDe25Model3LoaderInputModeAnalogGunStd = 7`, `Harley = 8`, `TwinStick = 9`,
`Ski = 10`, and `MagTruck = 11` for 64 MiB-VROM non-MPEG Step 2.0 / 2.1 titles.
Minor version 1.7 adds `FesDe25Model3LoaderCfgDsb2 = 0x20`,
`FesDe25Model3LoaderCfgDsb232m = 0x40`,
`FesDe25Model3LoaderBankBDsb2PrgOffset = 0x06280000`,
`FesDe25Model3LoaderBankBDsb2PrgBytes = 0x00020000`,
`FesDe25Model3LoaderBankBDsb2MpegOffset = 0x22000000`, and
`FesDe25Model3LoaderBankBDsb2MpegBytes = 0x02000000` for optional DSB2 MPEG
Layer II audio boards (*Sega Rally 2*).
Minor version 1.8 adds `FesDe25Model3LoaderInputModeAnalogJoystick = 12` for
analog-joystick DSB2 titles (*Star Wars Trilogy Arcade*).
Existing 1.0 packages remain valid for Step 1.0 streams (`stepping = 0`). It
supplies matching C++ and Go constants; a package declares it as a required
manifest interface alongside `fes.memory.hps-ddr` 1.0 and
`fes.fabric.de25-hps-window` 1.0.

[`fes.fabric.de25-nds-loader`](packages/fabric/fes_fabric_de25_nds_loader.yaml)
defines the DS host port at `0x10800`, including the `NDS1` identity, input
fields, and Bank B cursor ranges. Reads at `+0x08` return version 1.0
(`0x00010000`). Writes at that offset issue LOAD, RUN! or STOP. It supplies
matching Verilog, C++ and Go constants. A DS package would require this
interface alongside `fes.memory.hps-ddr` 1.0 and `fes.fabric.de25-hps-window`
1.0. The constants alone grant no capability or runtime admission.

The `emit-c` command supplies standalone numeric constant headers for fabric
and ABI consumers such as the DE25 firmware diagnostics. ABI output contains
only declared constants; it does not expand identity/interface metadata into
additional macros. From this module:

```sh
go run ./cmd/mister-packages emit-c packages/fabric/fes_fabric_de25_ddr_probe.yaml
go run ./cmd/mister-packages emit-c packages/abi/fes_computer.yaml
```

The guarded header contains unsigned 32-bit `#define` constants with the same
uppercase macro names as the Verilog consumer. It needs no system headers;
emitting constants grants no Linux device binding or DMA admission.

The standalone [DE25 RAM Tester fabric](packages/fabric/fes_fabric_de25_ramtest.yaml)
defines diagnostic register constants for its three memory channels. Its
generated consumers stay in the [DE25 board diagnostic](../misteross/boards/de25nano/ramtest/README.md);
the definition creates no core package, runtime ABI or ownership of HPS DDR.

[`fes.fabric.de25-pr-control`](packages/fabric/fes_fabric_de25_pr_control.yaml)
defines the diagnostic HPS-controlled freeze/drain/reset/resume contract for one
DE25 PR slot. [DE25 PR control](docs/de25-pr-control.md) specifies its base and
persona identity checks, command completion and permanent fault rules. It
does not admit physical programming or a production device backend.

[`fes.fabric.de25-coherent-arena`](packages/fabric/fes_fabric_de25_coherent_arena.yaml)
defines the bounded Tier B coherent arena (`256 KiB`–`2 MiB`, power-of-two,
`Normal-WB Inner-Shareable`) over DE25 `fpga2hps` 256-bit ACE5-Lite into the
Agilex 5 CCU/DSU shared L3 cache (control CSRs at LWH2F `0x10800`, identity
`"D2CA"`, SMMU stream ID 14). It supplies matching Verilog, C, C++14 and Go
constants; any Format-6 core declaring `[cpu.fpga_coupling].coherent_bytes > 0`
requires this interface at major 1.

The [DE10 programming registry](packages/programming/de10_nano.yaml) pairs
`fes-gp-v1` with `fes.simple-game`, `fes.simple-computer`, `fes.application`
and `fes.computer`. It also declares the pinned MiSTer application
profiles, including `mister-megacd-v1` and `mister-gba-v1` with `fes.application` major 1.
The DE10 runtime verifies the exact Sega CD package and RBF before
programming. The diagnostic-only `development-contained-v1` has no ABI pair.
Format-2 structural fixtures may describe arbitrary ABIs. Syntax validity
does not confer activation support. Historical oracle records remain
provenance.

The DE25 registry pairs `de25-hps-first-v1` with `fes.computer` major1 and
`de25-linux-menu-v1` with `fes.application` major1 on the SCS board part.
Runtime preflight requires explicit DE25 selection and either the exact BRAM
computer contract or MENU's fixed-video/menu-display/scanout1.3 contract.
The latter uses kernel-allocated coherent DMA, not a boot-latched HPS DDR window.
Metadata never selects a hardware backend or establishes hardware acceptance.
The production factory separately checks the board, lease, kernel receipt and
owner ABI3. C++ profile row types include their platform prefix.

The runtime owns physical programming and compatibility admission; FogCast
owns library/session context; misteross owns source builds and RBF provenance.
Shared persistence layouts and wire contracts remain here.
The experimental native Go compatibility checker consumes the same generated
ABI constants and DE10 programming registry. The separate
[`de25_nano` registry](packages/programming/de25_nano.yaml) describes the native
computer package pairing and generates a board-specific Go consumer. It is a
compatibility definition, with no electrical setup, boot ownership or physical
programming capability. The native runtime separately requires implemented
drivers, held-ROM delivery and trusted firmware integration.
The experimental [embedded identity/drain contract](docs/embedded-control.md)
generates constants for a standalone FPGA endpoint and FES firmware adapter.
It registers no production ABI or Nano programming profile.
The separate [owned firmware bridge channel](docs/embedded-bridges.md) includes
the private generation-bound pre-overwrite source-release request. Its default
platform denies permission; the CPU's atomic successor reservation does not
itself qualify source reuse or SMMU rearming. The channel generates
C/Go constants for an opt-in Nano SiP experiment. It supplies no boot proof or
physical admission and does not change FPGA endpoint build inputs.
Version 1.10 adds two read-only digest operations for a fixed, source-bound
HPS pinmux observation. They take only the existing owner/generation and
grant no boot or programming authority.
The [firmware-owned SD lease](docs/embedded-sd.md) supplies a separate C/Go
channel sharing that owner and generation. It remains unready without trusted
platform initialization and permits only closed-bridge PIO.
The [firmware-owned USB lease](docs/embedded-usb.md) uses an independent
generation, prepared and confirmed phases, and a checked stop. It permits USB
PIO in the existing ClosedOnly mode or an explicitly bound SharedPio mode.
The shared mode requires trusted cold/master composition; the default provider
is unbound and no composed boot profile is selected. See the lease contract
for dynamic data-containment flags and retained-failure behavior.

The [live C64 control observation](docs/embedded-c64-scope.md) binds a
running shared-shell C64 and its control-only bridge to one confirmed MAC0
generation for bounded local accesses.

The [fixed firmware MAC lease](docs/embedded-mac.md) uses a private generation,
separate grant/confirmation and an independent drain callback for a permanently
pinned DMA window. Its portable engine/native client do not supply a physical
Nano dispatcher binding, trusted boot provider or enabled Ethernet profile.

The experimental [initial tape handoff](docs/embedded-tape.md) generates C/Go
constants for a fixed-window descriptor and private secure call. Its service
and publication lease have portable joined tests. An explicit firmware build
flag connects the Nano dispatcher and strong supplier. Explicit native SDK
selection now binds the entry/cold profile and CPU hook together; defaults
leave it unselected. It grants no new ABI,
programming profile or hardware authority.

Run `make test` with Go and the Python dependencies from
`requirements-test.txt` installed.
Use `make fixtures` to regenerate canonical fixtures and `make check-fixtures`
to verify them. See [schema](docs/schema.md),
[application I/O](docs/application-io.md), [home-computer I/O](docs/computer-io.md)
and [stream media](docs/media-stream.md). The running-machine
[session display](docs/session-display.md) shares the fixed DDR framebuffer
layout and blends premultiplied RGBA over machine pixels while preserving
machine execution. Its shared plane constants are the
[`fes.fabric.video.display-plane`](packages/fabric/fes_fabric_video_display_plane.yaml)
fabric definition. [MiSTer shell audio capture](docs/mister-shell-audio-capture.md)
describes the registers the HPS reads a MiSTer port's sound from.

Atari ST adds the read-only 720 KiB unit-0 media interface to the existing
computer ABI and a separate internal [68000 expansion fabric contract](packages/fabric/fes_fabric_atari_st_bus.yaml).
Neither changes GP framing or establishes hardware acceptance.

[Timed video parts](docs/video-parts.md) define an internal FPGA fabric socket
using a separate `kind: fabric` package and the existing Verilog constant
emitter. Its fixed 720p proof adds no GP ABI or runtime capability assignment.

The computer contract also defines opt-in relative mouse and writable ST disk
capture. [Computer I/O](docs/computer-io.md) owns the GP framing/capabilities;
[media data](docs/media-data.md) owns the durable complete-image record and
patterned independent fixture. Existing read-only computer endpoints retain
their earlier capability set and reject the added opcodes.

Required `fes.media.atari-st-floppy-geometry` 1.0 adds capability 10 for bounded
80–82 track, one/two-head, nine/ten-sector raw ST disks with 512-byte sectors.
Legacy 720 KiB behavior and durable record bytes remain unchanged; nonlegacy
saved records use layout 1.1. See [computer I/O](docs/computer-io.md).

`fes.media.pcxt-floppy` 1.0 describes a read-only 360 KiB raw XT floppy in
unit 0. It uses bit 20 of the opt-in `fes.computer` 1.1 extended capability
word; existing 1.0 endpoints retain their identities and behavior.

`fes.computer` 1.1 adds identity word 16 for capability bits 16..31 and the
pc386 contracts on them: the `fes.media.ata-disk` hard disk that the runtime
writes into the DDR window, `fes.persistence.words` with the
`fes.pc386.machine` layout keyed per library game, the `fes.rtc.wall-clock`
seed, and the `fes.ata-disk.delta` chunk record in [media data](docs/media-data.md).
1.0 endpoints and manifests are unchanged. See [computer I/O](docs/computer-io.md).

[PC/XT ISA fabric](docs/pcxt-isa.md) defines the internal byte-transaction
prepare/commit boundary for PC/XT expansion development. Its generated Verilog
consumer adds no GP capability, physical layout or activation support.

DE25 computer fabric1.1 exposes board-owned HDMI readiness at offset24. The
single synchronized bit gates managed Start; it confers no physical video or
production construction acceptance. See docs/de25-computer.md.
