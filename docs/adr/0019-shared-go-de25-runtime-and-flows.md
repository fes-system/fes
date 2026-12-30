# 0019. Unify DE25 Runtime and Flows in Shared Pure Go

- **Status:** Accepted
- **Date:** 2026-12-30
- **Links:** [ADR 0018](0018-de25-dual-os-parity.md), [#1858](https://github.com/fes-system/fes/issues/1858), [#1667](https://github.com/fes-system/fes/issues/1667), [Component Boundaries](../component-boundaries.md), [Embedded Architecture](../../platform/embedded/ARCHITECTURE.md), [DE25 Linux](../de25-linux.md)

## Context

[ADR 0018](0018-de25-dual-os-parity.md) established bare-metal FesOS and DE25 Linux as co-equal first-class OS targets with mandatory dual-OS parity for new features. In practice, implementing features twice faces two avoidable duplication axes:

1. **C++ (`sources/libmister-runtime/`) vs CGO-disabled bare-metal Go (`platform/embedded/fesos/`):**
   - TamaGo (`GOOS=tamago GOARCH=arm64`) compiles directly into a bare-metal unikernel ELF with `CGO_ENABLED=0`; it cannot link C++ (`libstdc++`, exceptions, threads, POSIX filesystem).
   - However, `libmister-runtime` is not linked as a C/C++ library on Linux — it runs solely as a standalone daemon (`mister-runtime`) communicating over `/run/mister-runtime.sock` with Go (`mister-agent` / FogCast).
   - FesOS has already proven that pure Go plus minimal ARM64 assembly handles every DE25 real-time path: paged ATA, ATAPI CD + CDDA, MPU-401 SoundFont 2 synthesis, PC386 paravirt Ethernet/IPX, Sega Model 3, Nintendo DS, Dreamcast, and NEON CPU-HDMI scanout.
   - Most of the FesOS runtime is already OS-independent Go: 11 of its 16 runtime/loader packages (`computer`, `mistershell`, `atapaged`, `atapicd`, `ndsloader`, `dreamcast`, `prshell`, `cpuhdmi`, `audiotap`, `adv7513`, `contentpage`) have zero `tamago` or `board/de25nano` references, and the remaining 5 (`runtimeadmission`, `mpu401`, `pc386net`, `model3loader`, `packagestore`) need only minor build-tag or interface shims.
   - By contrast, the Linux-specific OS-driver surface in `sources/libmister-runtime/` is small — 4 thin kernel interfaces excluding `cpu_hdmi`: `fpga_manager` sysfs/configfs + firmware dir, `/dev/fes-de25-scanout` (`FES_DE25_DMA_*` ioctls + `mmap`), `/dev/mem` MMIO, and `/dev/i2c-*` + `evdev`.

2. **Go-to-Go duplication (`sources/FogCast/internal/*` vs `platform/embedded/fesos/`):**
   - Both OSes already run Go for library, onboarding, and phone-browser flows, and FesOS already imports exported pure-Go packages from `sources/FogCast` (`ui/tenfoot`, `ui/rooms`, `ui/gfx`, `ui/inputmap`, `corepackage`, `corecatalog`, `coreoptions`, `contentpage`, `dreamcast`, `model3`, `protocol`, `edid`, `ext4part`, `kitlease`).
   - Phase 2 user flows (games folders, `<games>/BIOS` resolution, SMB discovery, USB drives, phone-browser Games page, ZX81 saves, favorites, settings) remain duplicated because Go's `internal/` boundary blocks `platform/embedded/fesos` from importing `sources/FogCast/internal/*`, and several internal packages mix pure logic with direct `os.*`, Linux FUSE/CIFS, or SQLite calls.
   - Most candidate packages (`hostapi`, `httpapi`, `smbdiscover`, `romfiles`, `bundledfirmware`, `systems`, `zx81tapes`, `spectrum*`, `whdload`, `amigatracks`) already have zero SQLite dependencies, so the duplication in `nativefabric/program_backend*.go` and `contentpage/server.go` is structural rather than fundamental.

## Decision

1. **Acyclic shared Go module architecture for DE25.** DE25 runtime logic and shared user flows converge into one pure-Go stack with strict dependency direction and no `cgo`:

   ```text
   sources/FogCast (github.com/fes-system/fes/sources/software)
     └─ leaf contracts & exported Phase 2 flow packages (fs.FS + Backend/LibraryStore; no os.*/SQLite/syscall)
          ▲
   platform/de25runtime (github.com/fes-system/fes/platform/de25runtime)
     └─ pure-Go DE25 runtime, admission & core loaders (zero tamago, zero Linux syscalls, zero cgo)
          ▲                         ▲
   platform/embedded/fesos   platform/linux/de25
     (TamaGo bare-metal        (thin Linux driver shim via golang.org/x/sys/unix:
      drivers, CGO_ENABLED=0)   fpga_manager, /dev/fes-de25-scanout,
                                /dev/mem, /dev/i2c-*, evdev)
   ```

   - `sources/FogCast` (`github.com/fes-system/fes/sources/software`) owns leaf contracts/types (`protocol`, `corepackage`, `coreoptions`, `dreamcast`, `model3`, `edid`, `ext4part`, `ui/tenfoot`, `contentpage`) and exported, `fs.FS`/interface-backed Phase 2 flow packages. Shared packages must not import `os.*`, SQLite, or OS-specific `syscall`/`unix` packages.
   - `platform/de25runtime` (`github.com/fes-system/fes/platform/de25runtime`) imports only leaf contracts from `sources/software` and owns DE25 runtime admission and core loaders (`runtimeadmission`, `computer`, `mistershell` and all MiSTer loaders, `atapaged`, `atapicd`, `mpu401`, `pc386net`, `pc386serial`, `model3loader`, `ndsloader`, `dreamcast`, `prshell`, `cpuhdmi`, `audiotap`, `adv7513`, and the pure parts of `nativefabric`). It talks to hardware solely through small OS-driver interfaces (`MMIO`, `DMAWindow`, `Scanout`, `FPGAManager`, `I2C`, `Input`, `Clock`, `FS`).
   - `platform/embedded/fesos` plugs in bare-metal TamaGo drivers (`board/de25nano`, `sdm`, `gic`, `arm64map`, `dwc2`, `usb`, `bt`, `xgmac`+`lneto`, `sdhci`, `ext4`/`fat`, `usbstorage`, `smbclient`, `packagestore`). `CGO_ENABLED=0` remains an invariant.
   - `platform/linux/de25` plugs in thin Linux drivers via `golang.org/x/sys/unix` (`fpga_manager`, `/dev/fes-de25-scanout`, `/dev/mem`, `/dev/i2c-*`, `evdev`) and runs `platform/de25runtime` in-process inside `mister-agent`, eliminating the `/run/mister-runtime.sock` IPC hop once cut over. It lands behind a trunk-based feature flag until full DE25 Linux HIL qualification passes, after which the flag and DE25-only C++ code in `sources/libmister-runtime/` are deleted.

2. **Shared pure-Go Phase 2 flows.** Non-OS library, BIOS-folder, onboarding, phone-browser `contentpage`, and `/api/v1/*` Tenfoot backend logic is lifted out of `sources/FogCast/internal/*` into exported packages backed by `fs.FS` plus small `Backend` / `LibraryStore` interfaces (Linux supplies SQLite and `os.DirFS`/FUSE mounts; FesOS supplies `packagestore` and `ext4`/`fat`/`usbstorage`/`smbclient`).

3. **OS-specific Phase 3 drivers remain separate.** Linux consumer drivers (USB Wi-Fi `cfg80211`/`mac80211`/`iwd`, BlueZ, kernel USB/HID/audio, exFAT/NTFS/UAS) and FesOS bare-metal drivers (`dwc2`, `bt`, `usbstorage`, `exfat`) remain OS-specific implementations beneath the shared UI and API flows.

4. **Explicitly out of scope.** DE10-Nano stays on `sources/libmister-runtime/` C++ and is not coupled to this DE25 migration.

5. **Staged rollout (tracked in [#1858](https://github.com/fes-system/fes/issues/1858)):**
   - **Stage 0a — ADR 0019 & tracking epic:** Record this architecture and cross-references.
   - **Stage 0b — Extract `platform/de25runtime`:** Move OS-independent packages out of `platform/embedded/fesos/` (coordinated with in-flight PlayStation/Mega-CD and saved-data PRs), isolating tiny `tamago` shims behind interfaces. Gate: host `go test -race` and exact-head DE25 FesOS HIL with zero behavior change.
   - **Stage 1 — Finish remaining Phase 1 loaders once in `platform/de25runtime`:** Close remaining MiSTer shell parity (contract alignment, P2/multi-pad, keyboard, SD battery saves, SNES header/DSP, Arcade MRA `#1678`, N64, Neo Geo, PCE-CD) and PC386 serial once in shared Go.
   - **Stage 2 — Thin DE25 Linux OS-driver shim + feature-flagged cutover:** Implement `platform/linux/de25`, wire `platform/de25runtime` into `mister-agent` behind a feature flag, and qualify every DE25 core family on DE25 Linux HIL.
   - **Stage 3 — Cutover & DE25 C++ deletion:** Flip the DE25 Linux default to the shared Go runtime, remove the feature flag, and delete superseded DE25-only C++ code from `sources/libmister-runtime/`.
   - **Stage 4 — Unify Phase 2 Go flows (parallel with Stages 1–2):** Export OS-free packages from `sources/FogCast/internal/*`, add `fs.FS` games/BIOS scanning, and share `contentpage` HTTP handlers and `/api/v1/*` Tenfoot handlers behind `Backend`/`LibraryStore`.
   - **Stage 5 — Phase 3 consumer drivers:** Keep adding OS-specific hardware drivers below the shared flows.

## Consequences

- **Single implementation after cutover:** Every new DE25 core loader, runtime contract, and user-facing flow is implemented once in Go and runs on both DE25 FesOS and DE25 Linux automatically, making [ADR 0018](0018-de25-dual-os-parity.md) parity the default rather than a recurring double port.
- **Strict package invariants:** `platform/de25runtime` and shared Phase 2 flow packages must remain free of `tamago`, `cgo`, SQLite, and OS-specific `syscall`/`unix` imports; only the thin OS shell packages touch hardware or kernel APIs.
- **No legacy retention after cutover:** Once Stage 2 passes full DE25 Linux HIL, the feature flag and superseded DE25-only C++ paths in `sources/libmister-runtime/` are deleted in Stage 3 while DE10-Nano support remains intact.
- **Immediate rule for new work:** New DE25 runtime loaders and Phase 2 flows should target shared pure-Go packages behind thin OS-driver or store interfaces rather than introducing new C++ vs Go duplication.
