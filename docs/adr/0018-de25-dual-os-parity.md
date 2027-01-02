# 0018. Maintain Dual-OS Parity on DE25-Nano (FesOS and Linux)

- **Status:** Accepted
- **Date:** 2026-12-29
- **Supersedes:** [ADR 0004](0004-de25-fesos-primary-linux-backup.md)
- **Links:** [ADR 0004](0004-de25-fesos-primary-linux-backup.md), [ADR 0019](0019-shared-go-de25-runtime-and-flows.md), [Embedded Architecture](../../platform/embedded/ARCHITECTURE.md), [DE25 Linux](../de25-linux.md), [DE25 Dual-Boot](../de25-dualboot.md), [DE25 Kit HIL](../de25-kit-hil.md)

## Context

[ADR 0004](0004-de25-fesos-primary-linux-backup.md) designated bare-metal FesOS as the sole primary DE25-Nano OS and planned to narrow DE25 Linux to a recovery-only backup with no new product features once FesOS passed its exit gate.

In practice, both operating systems deliver distinct, lasting value:

- **FesOS (TamaGo bare-metal Go unikernel)** provides a fast, silent console boot (~3–5 s), a small auditable codebase, and direct deterministic control over FPGA bridges and scanout.
- **DE25 Linux (Buildroot AArch64)** provides upstream driver breadth (USB Wi-Fi, arbitrary Bluetooth/USB peripherals, exFAT/NTFS/UAS storage, audio/MIDI) and faster delivery of heavy cores and consumer onboarding features (such as FUSE SMB mounts, LAN share discovery, Sega Model 3, Nintendo DS, PC386 MPU-401 General MIDI, and PC386 paravirt Ethernet/IPX).

Treating either OS as secondary caused drift between them — recent user-facing features landed on Linux first while core parity lagged on FesOS, making dual-boot and user expectations inconsistent.

## Decision

1. **Co-equal DE25 OSes.** Bare-metal FesOS (`platform/embedded/fesos/`) and DE25 Linux (`image/de25-nano/`, `sources/libmister-runtime/`, `sources/FogCast/`) are co-equal first-class operating systems on DE25-Nano. Both remain shipped and dual-bootable alongside DE10-Nano Linux as the lite option. DE25 Linux is **not** narrowed to recovery-only.
2. **Mandatory dual-OS parity for new features.** Every new DE25 user-facing feature, core loader/runtime contract, and Tenfoot/host flow must be implemented on **both** DE25 Linux and DE25 FesOS — either in the same PR, or in paired PRs tied to an explicit tracking issue before the feature is considered complete. No PR may silently widen the gap between the two OSes.
3. **Ordered convergence plan.** Existing gaps close in three phases:
   - **Phase 1 — Core parity:** Bring FesOS and Linux into parity across all DE25 cores and runtime bridges (Sega Model 3 loader, Nintendo DS loader/dual-panel/touch, PC386 MPU-401 General MIDI / SoundFont, PC386 paravirt Ethernet/IPX, and MiSTer shell media/DSP/player-2 parity).
   - **Phase 2 — Flow parity:** Align first-run guided setup (`Games folders` -> `Pick your systems` with found-games auto-tick), phone-browser Games page (BIOS upload, LAN SMB share discovery and setup), USB/SMB games-folder onboarding, and maintenance/backup/recovery flows across both OSes.
   - **Phase 3 — Important consumer drivers:** Prioritize user-critical drivers across both OSes where practical — on Linux: USB Wi-Fi + TV/phone Wi-Fi setup, exFAT/NTFS plug-and-play USB prompt, fast silent boot with power-pull-safe recovery and A/B rollback, Bluetooth/USB audio, and expanded controller plug-and-play; on FesOS: exFAT USB storage, expanded Bluetooth dongle and controller support, and networking/storage enhancements.
4. **Verification.** Both DE25 FesOS (Contract 5, exact-head DE25 HIL, and nightly) and DE25 Linux (exact-head DE25 HIL and `kit-sw`) remain first-class merge and nightly gates. Where an OS-specific hardware driver cannot immediately land on the sibling OS (for example Linux `cfg80211` Wi-Fi vs bare-metal drivers), the PR must explicitly state the cross-OS status rather than leaving undocumented drift.

## Consequences

- Shared contracts (`sources/mister-packages/`, `corepackage`, Tenfoot rooms) remain the single source of truth driving both OS implementations.
- Contributors and agents implement DE25 features, core loaders, and user flows on both OS paths together, and review checks that neither OS is left behind without a tracked follow-up.
- Both DE25 FesOS and DE25 Linux remain active product targets in release planning, CI, nightly qualification, and documentation.
- DE25 runtime loaders and Phase 2 user flows converge into shared pure-Go packages behind thin OS-driver and store interfaces under [ADR 0019](0019-shared-go-de25-runtime-and-flows.md) ([#1858](https://github.com/fes-system/fes/issues/1858)).
