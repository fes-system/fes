# 0020. Core-Allocatable DE25 App Cores and Tight-Coupled Hybrid Execution (`fes.appcore.v1`)

- **Status:** Accepted
- **Date:** 2026-12-30
- **Links:** [ADR 0013](0013-native-cores-in-family-repositories.md), [ADR 0016](0016-unified-core-abi-and-declarative-slots.md), [ADR 0018](0018-de25-dual-os-parity.md), [Shared Go DE25 runtime (#1858)](https://github.com/fes-system/fes/issues/1858), [ADR 0019](0019-shared-go-de25-runtime-and-flows.md), [DE25 App Cores & Hybrid Execution Design](../design/de25-appcore-hybrid.md), [Embedded Architecture](../../platform/embedded/ARCHITECTURE.md)

## Context

The DE25-Nano's Agilex 5 HPS (`A5EB013BB23BE4SCS`) provides four ARMv8.2-A cores inside one DynamIQ DSU cluster sharing an Inner-Shareable L3 cache: two Cortex-A55 efficiency cores (MPIDR `0x000`, `0x100`) and two Cortex-A76 performance cores (MPIDR `0x200`, `0x300`). Contained EL3 BL31 ([`nano_cold.c`](../../platform/embedded/firmware/nano_cold.c)) and [`topology.go`](../../platform/embedded/fesos/smp/topology.go) already authorize all three secondary cores via `PSCI_CPU_ON`.

Today, however, cores cannot supply or schedule their own ARM-side code:

- Core-specific host routines (Dreamcast GD-ROM/Maple, Model 3 and NDS loaders, PC386 MPU-401/network, ATAPI/paged ATA) must be compiled into the OS/runtime binaries rather than shipped with the core, blocking [ADR 0013](0013-native-cores-in-family-repositories.md) §4's goal that `.fcore` packages carry their own host code from `fes-<family>` repositories.
- FesOS's `smp.Pool` only dispatches built-in leaf assembly kernels from CPU 0, leaving no way for a core to allocate the three non-OS cores (for example, keeping one A76 for CPU-HDMI, dedicating the second A76 to a custom hybrid emulation loop, and sharing the A55 cooperatively with USB input and audio).
- There is no sanctioned, sandboxed, low-latency coupling contract for custom ARM code to share memory, receive direct FPGA interrupts, run opt-in dynarec code, or supply a custom scanout presenter without risking OS memory, EL3 bridge teardown, or the Tenfoot `Home` chord.

## Decision

1. **One OS core plus three core-allocatable app slots (`eff0`, `perf0`, `perf1`) — no preemptive threading.**
   Core 0 (`0x000`, Cortex-A55) stays exclusively owned by the OS/runtime (`FesOS` TamaGo runtime or DE25 Linux `mister-agent`, Tenfoot UI, storage, networking, watchdog, and EL3 SMCs). The remaining three physical cores are exposed to cores as explicit hardware slots (`eff0` = `0x100` A55, `perf0` = `0x200` A76, `perf1` = `0x300` A76), each running either:
   - **`exclusive`**: one routine owns 100% of that core and its private caches with OS timer ticks masked until session `Stop`, or
   - **`pipeline`**: a static, unrolled array of non-blocking cooperative `step()` routines returning work-done or next-deadline ticks (`CNTP_TVAL_EL0` + `WFE`).
   When `[cpu]` is omitted from `manifest.toml`, packages receive the default layout: `perf1 = fes.routine.hdmi_scanout`, `perf0 = fes.routine.hdmi_helper`, and `eff0 = [fes.routine.usb_input, fes.routine.audio_fifo]`.

2. **Composable built-in routines and freestanding `appcore.elf` (`fes.appcore.v1`).**
   A core may override slot assignments using built-in system routines and/or bundle a freestanding position-independent AArch64 ELF (`appcore.elf`, `-static-pie -ffreestanding -nostdlib`, no `PT_INTERP`, no libc, no OS syscalls) validated and hashed into `package_id`. `appcore.elf` is decoupled from `core.rbf`'s hardware `BUILD_ID` and STA signoff so CPU-side edits recompile and reseal in sub-second builds without re-running Quartus Pro 26.3.

3. **Opt-in dual-alias dynarec (`jit_bytes`) under strict `W^X`.**
   Dynamic code generation is disabled by default (`jit_bytes = 0`). A core that explicitly declares `jit_bytes > 0` and `jit_exec_slots` receives two virtual aliases backed by the same bounded physical arena: `jit_rw` (`RW`, `UXN=1`, `PXN=1`) and `jit_rx` (`RO`, `UXN=0`, `PXN=1`, mapped only in declared exec slots). Code publication uses user-mode `DC CVAU` + `IC IVAU` (`SCTLR_EL1.UCI = 1`). No virtual page is ever mapped `R+W+X`, and `EL1` never executes custom or JIT pages (`PXN=1`).

4. **Overridable `perf1` (`scanout_role = "presenter"`) with unspoofable host overlays.**
   A core may override `perf1` either for non-video compute or as a custom `1280×720` / `960×720` scanout presenter (for example, dual-screen rotation/layout or custom CRT post-processing). Custom presenters have no access to scanout DMA address CSRs and publish frames via a validated host/`EL1` `SVC` mailbox. To keep Tenfoot overlays unspoofable, the host revokes presenter write access on the published front scanout slot until scanout completes (and whenever any overlay is visible or focused, keeps both hardware scanout slots host-only while compositing `OverlayView` from a separate presenter-writable staging buffer). Both `/v1/display/frame` raw and display capture remain intact.

5. **Hardware sandbox, fail-closed teardown, and four-plane FPGA coupling.**
   On FesOS, custom code executes at `EL0t` under per-slot L3 page tables isolating Go RAM, system CSRs, SD/MAC hardware, and EL3 SMCs. A core-local `CNTP_TVAL_EL0` fuse guards custom `step()` calls on `pipeline` slots so a hung routine never kills USB input or the Tenfoot `Home` chord; on `Stop`, a GICv3 SGI enforces a `5 ms` preemption cap, revokes `EL0` mappings, and parks every slot before EL3 (`0xc2000301`) drains masters and closes FPGA bridges. Tight CPU↔FPGA coupling spans four planes:
   - a page-isolated 64 KiB LWH2F core MMIO aperture (`0x2002_0000`) plus an optional 128-bit HPS2FPGA `Normal-NC` burst window;
   - Tier A HPS DDR window slices (`fes.fabric.de25-hps-window` 1.0) and Tier B bounded `F2H` ACE-Lite → Agilex 5 CCU/DSU L3 coherent arenas with ~35 ns `LDAXR`+`WFE` wakeups;
   - direct `GICD_IROUTER` FPGA-to-HPS SPIs (`48..111`) supporting inline masked-IRQ `WFI` wakeup or vector `on_irq()`;
   - `CNTPCT_EL0` plus FPGA master-clock cycle counters for slack-windowed synchronization.

6. **Dual-OS parity ([ADR 0018](0018-de25-dual-os-parity.md)), `CGO_ENABLED=0` shared Go loader, and four-phase rollout.**
   Manifest admission, ELF validation/relocation, and shared-ring setup live once in pure Go (`CGO_ENABLED=0`, aligned with [#1858](https://github.com/fes-system/fes/issues/1858) / [ADR 0019](0019-shared-go-de25-runtime-and-flows.md)), driving four environments from one `fes_routine_vtable_t` contract: bare-metal FesOS (`EL0t` PSCI harness), DE25 Linux (isolated `seccomp` `fes-appcore-host` worker process with pinned `SCHED_FIFO` threads on `cpu1..3` and `memfd` dual-alias JIT), QEMU `virt` CI, and native Verilator C co-simulation. Implementation proceeds in four phases:
   - **Phase 1:** Slot harness, built-in routines, and `[cpu]` slot overrides (zero BL31 or static-shell FPGA changes).
   - **Phase 2:** `appcore.elf` loader, `EL0t`/`seccomp` sandbox, Tier A coupling, async media page ring, and Verilator co-simulation.
   - **Phase 3:** Opt-in `jit_bytes` dual-alias dynarec and custom `perf1` scanout presenters.
   - **Phase 4:** Tier B `F2H` ACE5-Lite → DSU L3 coherent arena (`fes.fabric.de25-coherent-arena` 1.0, SMMU StreamID `14`, LWH2F `0x10800`, `256 KiB..2 MiB` power-of-two naturally aligned Normal-WB ISH arena) with hardware DMA guard, `LDAXR`+`WFE` doorbell helpers, FesOS EL3 `STE[14]` + bridge mask `12`, and DE25 Linux `fes_de25_coherent.ko` FD-passed to unprivileged `appcore-host`.

## Consequences

- **Core family autonomy:** Core-specific CPU/DSP/I/O logic moves into `fes-<family>/cpu/` and ships inside `.fcore`, freeing FesOS and Linux runtime binaries from growing per-core services ([ADR 0013](0013-native-cores-in-family-repositories.md)).
- **Sub-second hybrid iteration:** Updating `appcore.elf` leaves `core.rbf`, its `BUILD_ID`, and its Quartus Pro STA signoff intact, enabling rapid network iteration ([Run a core on a kit](../run-a-core.md)).
- **OS-core offload:** Moving the default CPU-HDMI presenter and input polling onto self-driving `perf1`+`perf0` and `eff0` removes CPU 0 from steady-state gameplay loops.
- **Strict containment invariants:** `W^X` holds unconditionally across static code and opt-in JIT arenas; `PXN=1` prevents `EL1` from executing core code; custom `perf1` presenters cannot spoof Tenfoot overlays or escape scanout slot bounds; `Stop` always preempts within `5 ms` before EL3 bridge teardown.
- **Dual-OS and co-sim parity:** Every core using `fes.appcore.v1` runs identically on DE25 FesOS, DE25 Linux, QEMU `virt` CI, and native Verilator co-simulation with no forked source.
- **Full wire/ABI specification:** Exact structs, page-table permissions, `SVC` calls, manifest examples, and phase gates live in [`docs/design/de25-appcore-hybrid.md`](../design/de25-appcore-hybrid.md).
