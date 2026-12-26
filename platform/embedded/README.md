# Embedded FES base

**The intended primary DE25 OS, not released yet**
([ADR 0004](../../docs/adr/0004-de25-fesos-primary-linux-backup.md)). Set
`FES_EXPERIMENTAL_DE25_EMBEDDED=1` when building native Go, the CPU entry,
BL31, SPL/U-Boot or flash images. The flag stays until FesOS passes the ADR's
exit gate. Building this does not change the ordinary Linux DE10/DE25 image,
release or board defaults.
Host/model tests require no opt-in and open no physical devices.

```sh
FES_EXPERIMENTAL_DE25_EMBEDDED=1 make embedded EMBEDDED_ARGS="--help"
```

This directory develops the Linux-free DE25-Nano stack: a single-core
bare-metal Go (**TamaGo**) EL1 application running FogCast's actual Tenfoot UI
and software renderer, backed by a contained TF-A (BL31) EL3 firmware layer, an
AArch64 EL2→EL1 entry stub, and a dedicated U-Boot/SPL boot chain.

## Start here

| Area | Guide |
| --- | --- |
| **System architecture, boot chain & delegation diagrams** | **[ARCHITECTURE.md](ARCHITECTURE.md)** |
| FesOS Go runtime (TamaGo), QEMU regression suites & model checks | [fesos/README.md](fesos/README.md) |
| Board selection (`qemu` vs `de25-nano`) & schema-8 handoff | [fesos/board/README.md](fesos/board/README.md) |
| Native SD launcher build, keyboard & clean-reboot settings | [nano/launcher.md](nano/launcher.md) |
| Host boot-chain tooling, QSPI packaging, recovery & JTAG gate | [nano/README.md](nano/README.md) |
| Contained TF-A (BL31) EL3 firmware, bridges & SDM control | [firmware/README.md](firmware/README.md) |
| Freestanding AArch64 EL2→EL1 boot entry stub | [entry/README.md](entry/README.md) |
| Native contained-fabric orchestrator (`nativefabric`) | [fesos/nativefabric/README.md](fesos/nativefabric/README.md) |
| Zero-QSPI Dual-Boot alongside Linux | [../../docs/de25-dualboot.md](../../docs/de25-dualboot.md) |
| Original feasibility study (historical context) | [de25-embedded-os.md](../../docs/design/de25-embedded-os.md) |

## Current services and boundaries

See [ARCHITECTURE.md](ARCHITECTURE.md) for how these components are wired and
delegate to each other.

| Service | Current implementation | Active boundary / open work |
| --- | --- | --- |
| Boot, CPU & core services | HPS-first SPL → guarded U-Boot `fesboot` (`--native-autoboot`) → `entry` EL2→EL1 → TamaGo EL1 ↔ contained BL31 EL3; [gic](fesos/gic/README.md) GICv3 + `WFI` idle, [dmaops](fesos/dmaops/README.md) uncached DMA pool, [psci](fesos/psci/README.md) reset/entropy, [rtc](fesos/rtc/README.md) PL031, [wdt](fesos/wdt/README.md) opt-in `L4WD0`/`L4WD1` supervisor with liveness probes in `fpgaload`, [fpgairq](fesos/fpgairq/README.md) FPGA-to-HPS doorbells | Matched R1 image cold-booted twice to Tenfoot (archive DeanoC/fes#2026) and R1 factory recovery/native reinstall trial recorded (archive DeanoC/fes#2350); full hardware qualification remains open under archive DeanoC/fes#1867 |
| Display | 1280×720 Tenfoot software renderer over 8 MiB two-slot DDR [scanout](fesos/scanout/README.md) (QEMU `ramfb` off-board), plus bare-metal [i2c](fesos/i2c/README.md) (DesignWare APB I2C) and [adv7513](fesos/adv7513/README.md) (HDMI TX / EDID 1.4 with `adv7513.hpp` register parity) wired into `board`, `agentapi`, `cmd/tenfoot`, `cmd/fpgaload`, `cmd/display`, and `build.py` (gated on an `hdmi_i2c` routed profile) | Physical HDMI observation on the matched native launcher artifact and board HPS-I2C pinmux/routing (`hdmi_i2c` profile excluding FPGA I2C) remain open |
| Input | [DWC2](fesos/dwc2/README.md) PIO USB2 host (single boot keyboard/gamepad or 16-ch `MultiHost` with Multi-TT hotplug) via [usbcontrol](fesos/usbcontrol/README.md) with GICv3 SPI 125 wakeup, `input/usbhub` + `input/controllers` (DualSense, DS4, XInput, Xbox GIP, Switch Pro, generic HID; Settings › Controllers family glyphs & per-pad remapping), [bt](fesos/bt/README.md) Classic Bluetooth (HCI/L2CAP/SSP/HIDP over USB dongles such as RTL8761BU), low-latency gameplay fast path (`fes.keyboard.events`, relative mouse, & legacy row matrix), neutral-report fences, `F12`/`Ctrl+Alt+M` media picker & `Ctrl+Alt+Escape` return | Physical gamepad, Bluetooth dongle, and USB 3 hub qualification remain open |
| Storage & FAT32 | Owned [SDHCI](fesos/sdhci/README.md) (default 1-bit PIO; opt-in 25 MHz, 4-bit, multi-block, ADMA2 & GICv3 SPI 128 IRQ) + [sdcontrol](fesos/sdcontrol/README.md) + [block](fesos/block/README.md) LRU sector cache + [FAT32](fesos/fat/README.md) (64 KiB coalescing, `ReadAt`/`Seek`, CoW `ReplaceFile`, `RemoveFile`, optional RTC/SNTP timestamps) + `storagepolicy` (incl. swappable SD appliance mode) + [packagestore](fesos/packagestore/README.md) (dual-unit `Tape`/`Disk`, save words/media) + `atapaged` demand-paged ATA delta store + crash-safe A/B [ota](fesos/ota/README.md) (`FES/OTA/*`) | Closed-bridge mutual exclusion (SD paused while a core runs) remains the default; opt-in shared concurrent SD/FPGA/Ethernet lease mode landed in EL3 & `nativefabric` (archive DeanoC/fes#2374); read-only default outside explicitly compiled writable card plans; physical ADMA2 awaits EL3 SMMU stream grant |
| Network | [network](fesos/network/README.md) (`lneto` TCP/IP, `HTTPServer`/`HTTPClient`, RFC 2131 DHCPv4 + T1/T2 renewal, RFC 1035 DNSv4, periodic `SNTPSyncer`) + [mdns](fesos/mdns/README.md) (RFC 6762/6763 `_fogcast._tcp`) + [agentapi](fesos/agentapi/README.md) (`FogCast/targethttp`, read-only `NewTargetService` & controllable `NewControllableTargetService`, read-only no-lease `/v1/display/{frame,stream}` raw/display/idle-MENU screenshot & MJPEG/`FESF` streaming, `/v1/audio/stream` `pcm|wav|raw|fesa` over `PCM2`/`PCM1` / PR-shell & MiSTer shell 1.10+ `0x4143` stereo FIFO / silence with shared monotonic `mono_ns` & `first_sequence` gap reporting, `/v1/ota*`, `FATPackageStore`, and `/v1/diagnostics` telemetry in QEMU `cmd/tenfoot` and opt-in DE25-Nano `cmd/fpgaload`, plus SNTP telemetry in `cmd/fpgaload`) + [shell](fesos/shell/README.md) & [sshd](fesos/sshd/README.md) (opt-in SSH server with password/pubkey auth, simple shell, SCP & SFTP v3, requiring hardware RNG on DE25-Nano via `FES/SSH.JSON`) over QEMU VirtIO-net or [XGMAC 2.10](fesos/xgmac/README.md) (1000BASE-T + opt-in 100BASE-TX, link-flap recovery, GICv3 RX IRQ, `dmaops`) | Disabled/dormant in default Nano SD boot profile; CBL MAC0 startup & bounded TX measured (archive DeanoC/fes#2363); full physical RGMII/PHY/SMMU MAC lease qualification and DE25 kit HIL for `/v1/display/{frame,stream}` and `/v1/audio/stream` remain open |
| FPGA lifecycle & cores | Contained EL3 SDM/SMMU config, master stop & bridge closure in [firmware](firmware/README.md) (incl. `nano_hps_window.{h,c}` bounded HPS DDR window), `hpswindow/`, `board/de25nano/hps_window.go`, and [nativefabric](fesos/nativefabric/README.md); preserved `de25-native-*` profiles (ZX81/ZX80, Spectrum 48K, C64) plus `WithDE25StandardCores()` supporting all 13 DE25 standard cores (`fes.zx81`, `fes.zx80`, `fes.ts1000`, `fes.ts1500`, `fes.spectrum`, `fes.spectrum128`, `fes.spectrum-plus3`, `fes.pentagon`, `fes.atari-st`, `fes.c64`, `fes.pcxt-dos`, `fes.ramtest`, `fes.pc386`), live unit media swap/eject/save, `fes.persistence.words`, `fes.rtc.wall-clock`, and dual-unit staged catalogs | Full formal ownership, repeated/injected failure, DMA-drain and appliance-readiness audit tracked in archive DeanoC/fes#1867 |

## Verification and CI

- **Automated `fesos` CI lane** (`scripts/ci_tamago.sh`, `scripts/fesos_ci.py`):
  runs host `go vet` and `-race` tests, dual-board bare-metal cross-builds
  (QEMU `virt` and DE25-Nano), and 12 QEMU regression runs (`probe`,
  `mapcheck`, `fabric`, `keyboard`, `display`, `packages`, `admission`,
  `network`, `network-dhcp`, `tenfoot`, `storage`, `play`).
- **Kit boundary:** Bare-metal TamaGo needs exact-head HIL on any free
  DE25 kit, the same as Linux. A flaky result is investigated and rerun,
  not waived. The `fesos` CI lane above stays the host, QEMU and cross-build
  check. SD boot trials need no separate human approval. Flash, JTAG and QSPI
  writes still need the owner's direct message. Let the kit queue pick
  the kit; only jobs that need HDMI capture go to J8G. Historical DE25
  bring-up and trial records are preserved under `docs/validation/*de25*`.
