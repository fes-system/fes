# `platform/de25runtime`

Shared pure-Go DE25 runtime module ([ADR 0019](../../docs/adr/0019-shared-go-de25-runtime-and-flows.md), [#1858](https://github.com/fes-system/fes/issues/1858)).

Packages here are consumed by bare-metal DE25 FesOS (`platform/embedded/fesos`) and will be consumed by the DE25 Linux Go driver shim (`platform/linux/de25`) behind thin OS-driver interfaces.

## Packages

- `adv7513` — ADV7513 HDMI TX & EDID/CEA-861 driver over an abstract `Bus` interface
- `atapaged`, `atapicd` — ATA/ATAPI block & CD-ROM protocol helpers
- `audiotap` — PCM1 audio capture tap ring for streaming core audio
- `cpuhdmi` — shared capture, arcade rotation, deinterlacing, scaling, CRT filtering, overlay composition and presentation. `cpuhdmi/kernels` owns the scalar reference and ARM64 NEON bodies. OS adapters provide DMA mappings, fences, display control and execution slots.
- `computer` — native `fes.computer` / `fes.core` mailbox protocol driver
- `dreamcast` — Dreamcast GD-ROM drive state machine
- `fabricmodel` — software FPGA fabric lifecycle model
- `generated` — generated `fes_core` / `fes_computer` / board wire constants
- `hpswindow` — HPS DRAM window management
- `mistershell` — MiSTer core shell protocol, CONF_STR options, cartridge/CD loaders, and audio capture
- `model3loader` — Sega Model 3 ROM/VROM loader
- `monoclock` — strictly monotonic nanosecond clock shared across audio/video capture
- `mpu401` — MPU-401 MIDI UART helper
- `ndsloader` — Nintendo DS ROM/save loader
- `pc386net` — PC386 NE2000 packet bridge
- `pc386serial` — PC386 COM1 NS16550A serial ring (`fes.fabric.pc386-serial 1.0`), Hayes AT modem, and TCP bridge service
- `prshell` — persistent HDMI+PR shell bundle verification, storage, GP mailbox, and persona session control
- `runtimeadmission` — pure-Go core package admission & compatibility checks (including generated `generated`, `de25generated`, and `embeddedgenerated` registries)

## Invariants

Enforced by `imports_test.go`:

- No `github.com/usbarmory/tamago` imports
- No `github.com/fes-system/fes/platform/embedded/fesos` imports
- No `modernc.org/sqlite` imports
- No `syscall` or `golang.org/x/sys/unix` imports
- No `cgo` (`import "C"`)
