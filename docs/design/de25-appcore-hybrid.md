# DE25 App Cores & Tight-Coupled Hybrid Execution (`fes.appcore.v1`)

This document specifies the engineering contract for [ADR 0020](../adr/0020-de25-appcore-hybrid-execution.md):
how DE25-Nano cores allocate the three non-OS ARM cores (`eff0`, `perf0`, `perf1`),
compose built-in system routines with custom freestanding AArch64 code (`appcore.elf`),
opt into strict-`W^X` dual-alias dynarec (`JIT`), override `perf1` for custom scanout
presenters, and couple tightly to FPGA logic on both bare-metal FesOS and DE25 Linux
([ADR 0018](../adr/0018-de25-dual-os-parity.md)).

---

## 1. Overview & Design Principles

1. **Cores and routines, not OS threads.** There is no preemptive thread scheduler,
   runqueue, or general OS multitasking on the App Cores. Each physical slot runs
   either one `exclusive` loop (100% of the core, OS timer ticks masked) or a static
   unrolled `pipeline` of non-blocking cooperative `step()` routines.
2. **Zero BL31 / QSPI reflash for Phases 1–3.** On DE25-Nano (`A5EB013BB23BE4SCS`),
   contained EL3 BL31 ([`nano_cold.c`](../../platform/embedded/firmware/nano_cold.c))
   and [`topology.go`](../../platform/embedded/fesos/smp/topology.go) already
   authorize all three secondary CPUs (`0x100`, `0x200`, `0x300`) via `PSCI_CPU_ON`.
3. **One pure-Go loader across both DE25 OSes.** Manifest admission, ELF validation,
   relocation, and ring setup live once in `CGO_ENABLED=0` Go (aligned with
   [ADR 0018](../adr/0018-de25-dual-os-parity.md),
   [#1858](https://github.com/fes-system/fes/issues/1858), and
   [ADR 0019](../adr/0019-shared-go-de25-runtime-and-flows.md)). FesOS runs custom code
   at `EL0t` via PSCI; DE25 Linux runs the same `appcore.elf` inside an isolated
   `seccomp` helper process (`fes-appcore-host`) pinned to `cpu1..3`.
4. **Decoupled CPU and FPGA identities.** `appcore.elf` sits alongside `core.rbf`
   inside `.fcore`. Editing CPU routines reseals `.fcore` with a new `package_id` in
   under a second without changing `core.rbf`, its `BUILD_ID`, or its Quartus Pro
   STA signoff, and deploys over the network ([Run a core on a kit](../run-a-core.md)).

---

## 2. Physical Topology & Slot Allocation Archetypes

Agilex 5 places all four cores inside a single DynamIQ DSU cluster sharing an
Inner-Shareable L3 cache:

| Physical Core | MPIDR | Logical Slot | Role & Characteristics |
| --- | --- | --- | --- |
| **Cortex-A55 #0** | `0x000` | **`os`** (Fixed) | FesOS TamaGo runtime or Linux `mister-agent`, Tenfoot UI, SD/FAT/network, watchdog, session lifecycle, EL3 SMCs. Never runs core code. |
| **Cortex-A55 #1** | `0x100` | **`eff0`** | In-order, deterministic I/O: USB PIO/HID polling, audio FIFO feeding, drive/bus state machines, or light secondary guest CPUs. |
| **Cortex-A76 #0** | `0x200` | **`perf0`** | Out-of-order, dual 128-bit NEON: 2nd CPU-HDMI CRT band helper *or* dedicated hybrid emulation CPU / DSP / FPU / 3D geometry loop. |
| **Cortex-A76 #1** | `0x300` | **`perf1`** | Out-of-order, dual 128-bit NEON: primary 60/70 Hz `beam`/`stripe` CPU-HDMI presenter, custom presenter, *or* 2nd dedicated compute core. |

```mermaid
flowchart LR
  subgraph CPU0["Core 0 (A55 - os)"]
    OS["FesOS / mister-agent\nTenfoot + OverlayView + Media I/O\nLifecycle + EL3 SMCs"]
  end
  subgraph EFF0["Slot eff0 (A55 - pipeline)"]
    direction TB
    H0["Slot Harness"] --> R1["1. fes.routine.usb_input"]
    R1 -->|"L1 input snapshot"| R2["2. custom:bus_io_step"]
    R2 -->|"L1 PCM ring"| R3["3. fes.routine.audio_fifo"]
  end
  subgraph PERF0["Slot perf0 (A76 - exclusive)"]
    C1["custom:coproc_run()\n100% A76, zero timer ticks,\nopt-in dual-alias JIT"]
  end
  subgraph PERF1["Slot perf1 (A76 - exclusive)"]
    V1["fes.routine.hdmi_scanout\n(or custom presenter)"]
  end

  OS <-->|"Lock-free rings (Media / Chords)"| EFF0
  OS -->|"Atomic OverlayView + Focus"| PERF1
  EFF0 <-->|"Shared WB Arena"| PERF0
  PERF0 <-->|"MMIO + Window/L3 + IRQ + WFE"| FPGA["Agilex 5 FPGA Core"]
  EFF0 <-->|"Input / Audio / Drive CSRs"| FPGA
  FPGA -->|"Raw Capture Slots"| PERF1
  PERF1 -->|"Scanout Slots (SVC publish)"| FPGA
```

### Canonical Slot Layouts

| Archetype | `perf1` (A76) | `perf0` (A76) | `eff0` (A55) |
| --- | --- | --- | --- |
| **Default** (`[cpu]` omitted) | `exclusive`: `fes.routine.hdmi_scanout` | `exclusive`: `fes.routine.hdmi_helper` | `pipeline`: `[usb_input, audio_fifo]` |
| **1 HDMI + 1 Hybrid + Shared I/O** | `exclusive`: `fes.routine.hdmi_scanout` | `exclusive`: `custom:main_coproc` | `pipeline`: `[usb_input, custom:bus_io_step, audio_fifo]` |
| **Dual-A76 Hybrid** | `exclusive`: `custom:guest_cpu` | `exclusive`: `custom:dsp_or_3d` | `pipeline`: `[usb_input, fes.routine.hdmi_nearest, custom:io_step]` |
| **Custom Dual-Screen Presenter** | `exclusive`: `custom:nds_presenter` (`scanout_role = "presenter"`) | `exclusive`: `custom:guest_assist` | `pipeline`: `[usb_input, fes.routine.audio_fifo]` |

Moving the default CPU-HDMI presenter off CPU 0's current `Dispatch`/`Wait` loop in
[`cpuhdmi/worker.go`](../../platform/embedded/fesos/cpuhdmi/worker.go) onto
self-driving `perf1`+`perf0` removes CPU 0 from steady-state gameplay presentation
(see [CPU-HDMI capture path](cpu-hdmi-capture-path.md) and
[DE25 video tiers](de25-video-tiers.md)).

---

## 3. Slot Harness & `fes.appcore.v1` C ABI

The existing leaf-worker mailbox in [`slot.go`](../../platform/embedded/fesos/smp/slot.go)
and [`entry_tamago.s`](../../platform/embedded/fesos/smp/entry_tamago.s) evolves into
a static per-session **Slot Harness** with no heap allocation on the App Cores.

### 3.1 Export Table & Routine Vtable

Custom binaries emit an export table in section `.fes_appcore_exports` containing
null-terminated routine names (prefixed `custom:` in `manifest.toml`) paired with
`fes_routine_vtable_t` pointers:

```c
#define FES_APPCORE_ABI_VERSION 1u
#define FES_STEP_DID_WORK       0u
#define FES_STEP_IDLE_MAX       0xffffffffu

typedef struct fes_input_snapshot {
    uint64_t seq;              /* Odd while updating; even when stable */
    uint32_t armed;            /* 1 = guest input live, 0 = Tenfoot/overlay focused */
    uint32_t pad_count;
    struct {
        uint32_t buttons;
        int16_t  axes[6];
    } pads[4];
    uint8_t  kbd_hid[8];       /* Boot-protocol merged keyboard report */
    int16_t  mouse_dx, mouse_dy;
    uint16_t mouse_buttons;
    uint16_t gun_x, gun_y;
    uint32_t gun_flags;
} fes_input_snapshot_t;

typedef struct fes_viewport_hint {
    uint16_t x, y, width, height; /* Active guest rect inside 1280x720 (e.g. docked overlay) */
    uint32_t overlay_focused;     /* 1 = Tenfoot owns input and overlays the picture */
    uint32_t crop_960_allowed;    /* 1 = no overlay active; packed 960x720 scanout permitted */
} fes_viewport_hint_t;

typedef struct fes_media_req {
    uint32_t unit;
    uint32_t op;                  /* READ=1, WRITE=2, FLUSH=3 */
    uint64_t lba_or_offset;
    uint32_t len;
    uint32_t shared_buf_offset;   /* Offset inside ctx->shared_mem */
    uint64_t tag;
} fes_media_req_t;

typedef struct fes_media_resp {
    uint64_t tag;
    int32_t  status;              /* 0 = OK, <0 = error */
    uint32_t bytes_transferred;
} fes_media_resp_t;

typedef struct fes_host_api_v1 {
    uint32_t struct_size;
    uint32_t version;
    const fes_input_snapshot_t *input;    /* L1-cached snapshot produced by usb_input */
    const fes_viewport_hint_t  *viewport; /* Read-only viewport/overlay hint from os */
    /* Lock-free SPSC media page ring serviced by Core 0 (never touches SDHCI directly) */
    int      (*media_try_submit)(const fes_media_req_t *req);
    int      (*media_try_poll)(fes_media_resp_t *out);
    /* Minimal SVC-backed services (cold paths only) */
    void     (*log_utf8)(const char *ptr, uint32_t len);
    int      (*scanout_present)(uint32_t slot_index, uint32_t crop_960);
    void     (*jit_flush_all)(void);
} fes_host_api_v1_t;

typedef struct fes_routine_ctx {
    uint32_t abi_version;
    uint32_t slot_id;             /* 0=eff0, 1=perf0, 2=perf1 */
    volatile uint32_t *stop_req;  /* Acquire-load in hot loops; set to 1 on Stop */
    uint64_t cntfrq_hz;           /* Architectural counter frequency */

    /* Memory arenas (NULL / 0 if not declared) */
    void    *scratch_mem;         uint64_t scratch_bytes;
    void    *shared_mem;          uint64_t shared_bytes;
    void    *hps_window_mem;      uint64_t hps_window_bytes;
    void    *coherent_mem;        uint64_t coherent_bytes;

    /* Opt-in dual-alias dynarec (NULL / 0 unless jit_bytes > 0) */
    uint8_t *jit_rw;              /* RW, UXN=1, PXN=1 */
    const void *jit_rx;           /* RO, UXN=0, PXN=1 (exec slots only, else NULL) */
    uint64_t jit_bytes;

    /* FPGA register / burst / scanout mappings (NULL unless declared) */
    volatile uint32_t *mmio_core;     uint64_t mmio_core_bytes;   /* 0x2002_0000 64 KiB */
    volatile void     *burst_window;  uint64_t burst_bytes;       /* Optional 128-bit HPS2FPGA */
    void              *scanout_slots[2];                          /* perf1 presenter only */
    const void        *capture_slots[3];                          /* perf1 presenter only (RO) */
    const uint32_t    *raster_beacon;                             /* perf1 presenter only (RO) */

    const fes_host_api_v1_t *host;
} fes_routine_ctx_t;

typedef struct fes_routine_vtable {
    uint32_t abi_version;
    uint32_t flags;
    int      (*init)(fes_routine_ctx_t *ctx);
    void     (*run)(fes_routine_ctx_t *ctx);
    uint32_t (*step)(fes_routine_ctx_t *ctx, uint64_t now_cntpct);
    void     (*quiesce)(fes_routine_ctx_t *ctx);
    void     (*on_irq)(fes_routine_ctx_t *ctx, uint32_t fpga_irq_line);
} fes_routine_vtable_t;

typedef struct fes_appcore_export {
    const char                 *name;   /* NUL-terminated ASCII, e.g. "sh4_loop" */
    const fes_routine_vtable_t *vtable;
} fes_appcore_export_t;
```

### 3.2 Execution Modes

- **`mode = "exclusive"`:** Harness calls `init(ctx)` while the FPGA is held in reset,
  waits for `ExecutionRelease`, masks OS timer ticks on the slot, and enters `run(ctx)`.
  The routine owns 100% of the core until `atomic_load_acquire(ctx->stop_req) != 0`,
  then returns so `quiesce(ctx)` runs before FPGA hold.
- **`mode = "pipeline"`:** Harness runs a flat loop over the slot's static routine
  array (`step[0]`, `step[1]`, …). Each `step()` is budgeted (default `max_step_us = 100`,
  hard fuse `2 ms` for custom code) and returns either `FES_STEP_DID_WORK` or the max
  `CNTPCT_EL0` ticks until its next deadline. If any routine did work, the loop
  repeats immediately; otherwise the harness arms the core-local `CNTP_TVAL_EL0` timer
  to the minimum deadline and sleeps in `WFE`. Every call is bracketed by two
  `CNTPCT_EL0` reads to publish `max_step_ns` and `overrun_count` telemetry.

### 3.3 Built-In Routine Library & `usb_input` Fast-Path Split

System routines (`fes.routine.hdmi_scanout`, `fes.routine.hdmi_helper`,
`fes.routine.usb_input`, `fes.routine.audio_fifo`, `fes.routine.ata_paged`,
`fes.routine.atapi_cd`) remain scheduleable in slots and run at `EL1h` on FesOS.

On `eff0`, `fes.routine.usb_input` polls DWC2 PIO at 1000–8000 Hz with zero Go/UI
jitter:

- Writes merged keyboard, controller, mouse, and lightgun state into the L1-cached
  `fes_input_snapshot_t` so a co-scheduled `custom:` step (e.g. Dreamcast Maple,
  Saturn SMPC, PSX SIO0, or JVS I/O) consumes fresh input on the next instruction.
- Writes standard `fes.core` input registers directly whenever `guest_input_armed == 1`.
- Detects reserved Tenfoot chords (`Home`, `Ctrl+Alt+Esc`, `F12`, 1 s `Select` hold),
  USB hub hotplug, and Bluetooth L2CAP/pairing traffic (preserving the rules in
  [`program_multi_input_poll.go`](../../platform/embedded/fesos/nativefabric/program_multi_input_poll.go)),
  immediately clears `guest_input_armed = 0`, neutralizes guest input, and rings a
  doorbell to Core 0.

### 3.4 Async Media Page Service

Custom routines never touch `SDHCI`, `ext4`/`fat`, or EL3 storage SMCs directly.
Work currently hardcoded inside Core 0 loops such as
[`dreamcast.go`](../../platform/embedded/fesos/nativefabric/dreamcast.go) instead
reads pre-staged RAM or posts non-blocking `fes_media_req_t` descriptors over a
lock-free SPSC ring in `ctx->shared_mem` serviced by Core 0 (under the shared-SD lease
when live storage is enabled).

---

## 4. Tight CPU ↔ FPGA Coupling Planes

| Plane | Contract / Address | Memory Type & Latency | Phase |
| --- | --- | --- | --- |
| **1a. Core MMIO** | LWH2F `0x2002_0000..0x2002_FFFF` (64 KiB) | `Device-nGnRE`; ~150 ns reads, posted writes. Page-isolated from system CSRs (`0x2001_0300..0x2001_0700`). | Phase 2 |
| **1b. Burst FIFO** | Optional HPS2FPGA 128-bit window | `Normal-NC` write-combining; NEON `ldp`/`stp q0, q1` 32/64 B bursts into FPGA command/polygon/audio FIFOs at multi-GB/s. | Phase 2+ |
| **2a. Bulk DDR (Tier A)** | Sub-slice of [`fes.fabric.de25-hps-window`](../../sources/mister-packages/packages/fabric/fes_fabric_de25_hps_window.yaml) (256 MiB) | `Normal-NC` (`F2SDRAM`); zero cache-flush ioctls, bulk guest RAM/VRAM/ring buffers. | Phase 2 |
| **2b. L3 Coherent (Tier B)** | [`fes.fabric.de25-coherent-arena`](../../sources/mister-packages/packages/fabric/fes_fabric_de25_coherent_arena.yaml) 1.0 (LWH2F `0x10800`, SMMU StreamID `14`, `256 KiB–2 MiB` pow2) | `F2H` (`fpga2hps`) 256-bit ACE5-Lite → Agilex 5 CCU/DSU shared L3, `Normal-WB Inner-Shareable`; ~30–40 ns FPGA↔ARM latency, zero DDR round-trips, zero flushes. | Phase 4 |
| **3. Direct FPGA IRQs** | `f2s_irq[63:0]` → GIC-600 SPIs `48..111` | `GICD_IROUTER<n>` routes declared lines directly to `eff0`/`perf0`/`perf1`, bypassing Core 0. | Phase 2 |
| **4. Cycle Budget** | `CNTPCT_EL0` + FPGA cycle counter | Slack-windowed execution: run up to `T_fpga + N` cycles, stalling only on cross-chip bus reads. | Phase 2 |

### 4.1 Hardware `LDAXR` + `WFE` Doorbell (Tier B)

Inside the `F2H` L3 coherent arena, an ARM core can wait on a 64-byte mailbox line
with:

```asm
1:  ldaxr   w0, [x1]        // arm global exclusive monitor on coherent line
    cbnz    w0, 2f
    wfe                     // sleep until FPGA coherent write clears monitor
    b       1b
2:
```

A coherent 64-byte write from the FPGA fabric automatically clears the global
exclusive monitor and wakes the A76 in ~35 ns with zero GIC interrupt, zero MMIO
read, and zero polling traffic. `fes_appcore.h` provides the portable helpers
`fes_coherent_arm_monitor32()` and `fes_coherent_wait_change32()`.

On DE25 FesOS, EL3 installs `STE[14]` (Normal Outer-WB Inner-WB, `SHCFG=ISH`,
`S2AP=RW`, `XN=1`) via `FesEmbeddedBridgeCoherentArena` and releases bridge mask
`12` (`F2SDRAM0 | FPGA2SOC`); teardown calls `ReleaseAfterQuiesce`, revokes
`STE[14]`, unmaps the slot's `EL0t` pages, and zeroes the arena. On DE25 Linux,
`fes_de25_coherent.ko` (`/dev/fes-de25-coherent`) attaches synthetic StreamID
`14` to `arm,smmu-v3` via `iommu_fwspec_init()` before `platform_device_add()`
(no DT overlay needed) and hands a bounded grant FD (`O_RDWR | O_CLOEXEC`,
`VM_MAYEXEC` cleared) to the unprivileged `seccomp-bpf` `appcore-host` worker.
In hardware, `fes_de25_coherent_arena` enforces natural alignment and
`[offset, offset + 64) <= grant_span` (latching sticky `FaultNoGrant` /
`FaultOutside` / `FaultResponse` with zero bus traffic on guard violation) and
uses a compact single 16×32 MLAB staging buffer + shared 256-bit beat shift
register over a 32-bit word-streaming `core_coh` conduit.

### 4.2 Direct FPGA Interrupt Modes

Extending [`fpgairq/dispatcher.go`](../../platform/embedded/fesos/fpgairq/dispatcher.go),
each declared `fpga_irqs` entry specifies `line`, `target` (`eff0`/`perf0`/`perf1`),
`trigger` (`edge`/`level`), and `mode`:

- **Masked-IRQ Inline `WFI` Wakeup (`mode = "wfi"`, default):** The slot runs with
  `PSTATE.I = 1` and `ICC_IGRPEN1_EL1 = 1`. A rising SPI wakes `WFI` inline in
  ~15 cycles with zero exception-vector jump or register spill; the routine
  acknowledges `ICC_IAR1_EL1` directly (exposed via the harness helper on `EL0t`
  when custom).
- **Vector Preemption (`mode = "vector"`):** Invokes `vtable->on_irq(ctx, line)`
  to preempt a long interpreter or compute block immediately.

---

## 5. Sandbox, Opt-In Dynarec, Custom `perf1` Presenters & Lifecycle

### 5.1 FesOS `EL0t` Hardware Sandbox (Zero Hot-Loop Traps)

Built-in routines execute at `EL1h`. Custom `.fcore` code drops via `ERET` to `EL0t`
under a per-slot `TTBR0_EL1` L3 page table:

| Region | EL0 Access | Attr / Execute | Notes |
| --- | --- | --- | --- |
| `appcore.elf` `.text` / `.rodata` | `RO` | `Normal-WB`, `UXN=0`, `PXN=1` | Strict `W^X`; `EL1` never executes |
| `appcore.elf` `.data`/`.bss`, stack, `scratch_mem` | `RW` | `Normal-WB`, `UXN=1`, `PXN=1` | From boot-reserved App Core Arena outside Go RAM |
| `shared_mem` (inter-slot + media ring) | `RW` | `Normal-WB`, `UXN=1`, `PXN=1` | Mapped only into declared slots + `os` |
| `jit_rw` (opt-in `jit_bytes > 0`) | `RW` | `Normal-WB`, `UXN=1`, `PXN=1` | All slots declaring `jit_bytes` access |
| `jit_rx` (opt-in `jit_exec_slots`) | `RO` | `Normal-WB`, `UXN=0`, `PXN=1` | Same PA as `jit_rw`; exec slots only |
| `hps_window_mem` slice | `RW` | `Normal-NC`, `UXN=1`, `PXN=1` | Never outside `[offset, offset+bytes)` |
| `coherent_mem` (Phase 4) | `RW` | `Normal-WB ISH`, `UXN=1`, `PXN=1` | SMMU/firewall-bounded `F2H` arena |
| `mmio_core` (`0x2002_0000` 64 KiB) | `RW` | `Device-nGnRE`, `UXN=1`, `PXN=1` | Core-private registers only |
| `scanout_slots[2]` (`perf1` presenter) | `RW` (back slot only) / **Unmapped** (overlay active) | `Normal-NC`, `UXN=1`, `PXN=1` | Published front slot revoked until scanout retires it; both slots host-only while any Tenfoot overlay is visible |
| `presenter_staging` (`perf1` presenter, overlay active) | `RW` | `Normal-NC`, `UXN=1`, `PXN=1` | Uncomposited frame source read by host `OverlayView` compositor and `/v1/display/frame?source=raw` |
| `capture_slots[3]`, `raster_beacon` (`perf1` presenter) | `RO` | `Normal-NC`, `UXN=1`, `PXN=1` | Read-only capture + beacon words |
| Go RAM, Tenfoot, SDHCI, XGMAC, GICD, `0x2001_0300..0x2001_0700`, EL3 | **Unmapped** | `EL1-only` | Wild pointer faults cleanly into slot `EL1` vector |

`SCTLR_EL1.nTWE = 1`, `SCTLR_EL1.UCI = 1`, and `CNTKCTL_EL1.EL0PCTEN = 1` allow
`WFE`, `SEV`, `NEON`, `DC CVAU`, `IC IVAU`, and `CNTPCT_EL0` natively at `EL0t` with
zero traps in the hot loop. Core 0 keeps its strict identity-mapped check in
[`board/arm64map`](../../platform/embedded/fesos/board/arm64map/README.md); App Core
roots live in a separate validated table-page arena.

Cold-path `SVC` numbers exposed to `EL0t`:

| `SVC` | Purpose |
| --- | --- |
| `FES_SVC_EXIT` | Clean return from `init()`, `run()`, or `quiesce()` |
| `FES_SVC_STEP_DONE` | Return `(ticks_or_did_work)` from cooperative `step()` (~20 ns) |
| `FES_SVC_SCANOUT_PRESENT` | Validate `slot_index` & `crop_960`, issue `DSB SY`, composite active `OverlayView` if focused/docked, publish scanout slot (`perf1` presenter only) |
| `FES_SVC_JIT_FLUSH_ALL` | Issue `IC IALLUIS` across Inner-Shareable cluster (rare full-cache reset) |
| `FES_SVC_LOG` | Copy bounded UTF-8 slice into Core 0 ring log |

### 5.2 Opt-In Dual-Alias Dynarec (`jit_bytes`)

Disabled by default (`jit_bytes = 0`). Cores that opt in declare:
- `jit_bytes`: page-aligned size (bounded by platform arena budget, e.g. `<= 16 MiB`
  on DE25 FesOS; enforced at admission).
- `jit_exec_slots`: subset of slots allowed to receive the `jit_rx` alias (e.g.
  `["perf0"]`).

```c
static inline void fes_jit_publish_range(const fes_routine_ctx_t *ctx,
                                         uint64_t offset, uint64_t len) {
    /* CTR_EL0.DminLine / IminLine determine line stride (64 B on A55/A76). */
    uintptr_t rw = (uintptr_t)ctx->jit_rw + offset;
    uintptr_t rx = (uintptr_t)ctx->jit_rx + offset;
    uintptr_t end_rw = rw + len, end_rx = rx + len;
    for (uintptr_t p = rw & ~63ULL; p < end_rw; p += 64)
        __asm__ volatile("dc cvau, %0" :: "r"(p) : "memory");
    __asm__ volatile("dsb ish" ::: "memory");
    for (uintptr_t p = rx & ~63ULL; p < end_rx; p += 64)
        __asm__ volatile("ic ivau, %0" :: "r"(p) : "memory");
    __asm__ volatile("dsb ish; isb" ::: "memory");
}
```

- **Strict `W^X`:** At no point is any virtual page simultaneously writable and
  executable.
- **No self-modifying `EL1` risk:** Both aliases carry `PXN=1`.
- **Clean teardown:** On session `Stop`, `EL1` unmaps `jit_rx` and `jit_rw`, zeroes
  the backing pages, and executes `IC IALLUIS` so no generated code leaks across cores.

### 5.3 Custom `perf1` Scanout Presenters (`scanout_role = "presenter"`)

When `perf1` specifies `scanout_role = "presenter"`:
- Scanout DMA address and guard CSRs remain `EL1-only`, and optional `capture_slots[0..2]`
  + `raster_beacon` are mapped read-only.
- **Unspoofable buffer ownership:** The custom presenter may never write into a scanout
  buffer that hardware DMA is actively scanning out or that contains a host-composited
  Tenfoot overlay:
  - **Overlay inactive (zero-copy double-buffered path):** The harness grants `EL0` `RW`
    permission solely to the current back slot (`scanout_slots[back]`). Inside
    `FES_SVC_SCANOUT_PRESENT`, the host validates `slot_index == back`, executes `DSB SY`,
    atomically revokes `EL0` write access to that slot (switching its L3 PTE to `RO`/unmapped
    with `TLBI`), flips the hardware scanout slot, and grants `EL0` `RW` on the retired
    slot only after hardware scanout completes (`displayed_sequence` advances).
  - **Overlay visible, docked, or focused (host-only output path):** The host revokes
    `EL0` write access on **both** hardware `scanout_slots[0..1]` (`EL1-only` on FesOS;
    unmapped from `fes-appcore-host` on DE25 Linux). The presenter writes its uncomposited
    frame into a separate `Normal-NC` `presenter_staging` buffer; inside
    `FES_SVC_SCANOUT_PRESENT`, the host copies and NEON-composites `presenter_staging`
    with `OverlayView` into the host-only back `scanout_slot` and publishes it.
- The presenter renders `1280×720` (or packed `960×720` when
  `ctx->host->viewport->crop_960_allowed == 1`) and calls
  `ctx->host->scanout_present(slot_index, crop_960)` (`FES_SVC_SCANOUT_PRESENT`).
  Writing to a revoked slot faults cleanly into the slot's `EL1` handler without corrupting
  the displayed Tenfoot UI.
- Network frame capture (`/v1/display/frame`) continues to work: `source=display`
  reads the host-owned front scanout slot; `source=raw` reads `capture_slots` (or the
  uncomposited `presenter_staging` buffer when no FPGA capture window is used) so
  automated OCR always reads unscaled, pre-scaler frames.

### 5.4 Lifecycle, Cooperative Fuse & Fail-Closed `Stop`

```mermaid
sequenceDiagram
  autonumber
  participant OS as Core 0 (os)
  participant EL1 as App Slot EL1 Harness
  participant EL0 as Custom Routine (EL0t)
  participant EL3 as BL31 EL3 (0xc2000301)

  Note over OS,EL3: Launch (FPGA held in reset)
  OS->>OS: Validate manifest + appcore.elf (W^X, relocs, hash)
  OS->>EL1: Populate L3 PTEs, arenas, jit_rw/jit_rx, rings
  EL1->>EL0: ERET -> init(ctx)
  EL0-->>EL1: SVC FES_SVC_EXIT (0)
  OS->>EL3: ExecutionRelease
  EL1->>EL0: ERET -> run(ctx) / pipeline step() loop

  Note over OS,EL0: Pipeline Fuse (eff0)
  EL1->>EL1: Arm CNTP_TVAL_EL0 = 2 ms
  EL1->>EL0: ERET -> custom:step()
  alt Hangs > 2 ms
    EL1-->>EL1: Timer PPI preempts EL0t, retires custom routine
    Note right of EL1: usb_input & Home chord stay alive
  end

  Note over OS,EL3: Session Stop (always completes <= 5 ms)
  OS->>EL1: stop_req = 1 + SEV
  alt Does not quiesce within 5 ms
    OS->>EL1: GICv3 SGI -> force abort EL0t
  end
  EL1->>EL1: DSB SY, revoke EL0 PTEs, zero/IC IALLUIS JIT, park core
  OS->>EL3: Drain FPGA masters & close bridges
```

---

## 6. `.fcore` Manifest (`[cpu]`), ELF Rules & Decoupled Sealing

Building on Format 6 ([`format6.go`](../../sources/FogCast/corepackage/format6.go)),
`manifest.toml` adds an optional `[cpu]` table and an optional `appcore.elf` archive
member (hashed into `package_id` when present):

```toml
[cpu]
abi = "fes.appcore.v1"

[cpu.binary]
file = "appcore.elf"
size = 65536
sha256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
scratch_bytes = 2097152          # 2 MiB private WB arena
shared_bytes  = 65536            # 64 KiB inter-slot WB arena
jit_bytes     = 4194304          # optional opt-in dual-alias JIT arena (default 0)
jit_exec_slots = ["perf0"]       # required iff jit_bytes > 0

[cpu.fpga_coupling]
mmio_aperture    = "core-64k"                                  # 0x2002_0000..0x2002_FFFF
burst_window     = false                                       # optional 128-bit HPS2FPGA
hps_window_slice = { offset = 0x02000000, bytes = 0x02000000 } # 32 MiB slice of HPS window
coherent_bytes   = 0                                           # Phase 4 F2H L3 arena
fpga_irqs        = [{ line = 0, target = "perf0", trigger = "edge", mode = "wfi" }]

[cpu.slots.perf1]
mode = "exclusive"
routine = "custom:nds_presenter" # or "fes.routine.hdmi_scanout"
scanout_role = "presenter"       # optional: grants pixel slots + SVC scanout_present

[cpu.slots.perf0]
mode = "exclusive"
routine = "custom:sh4_dynarec"

[cpu.slots.eff0]
mode = "pipeline"
routines = ["fes.routine.usb_input", "custom:maple_gdrom_step", "fes.routine.audio_fifo"]
max_step_us = 100
```

### `appcore.elf` Admission Rules

The shared pure-Go validator accepts `appcore.elf` only when all of the following hold:

1. `ELF64`, little-endian, `EM_AARCH64`, `ET_DYN` compiled with
   `-static-pie -ffreestanding -nostdlib` (pinned toolchain flags for reproducibility).
2. No `PT_INTERP`, no `DT_NEEDED`, no external/undefined symbols.
3. Only `R_AARCH64_RELATIVE` relocations (applied inside the arena base before `init()`).
4. Strictly `W^X` `PT_LOAD` segments (`PF_W | PF_X` rejected).
5. Every `custom:<name>` referenced in `[cpu.slots.*]` resolves inside
   `.fes_appcore_exports` with `abi_version == 1`.
6. Total declared `scratch_bytes + shared_bytes + jit_bytes` and `hps_window_slice`
   fit within platform bounds and do not overlap reserved system offsets.
7. `core.rbf`'s FPGA `BUILD_ID` and STA signoff receipt remain bound independently of
   `appcore.elf` — rebuilding only `appcore.elf` produces a new `package_id` while
   reusing the sealed bitstream without Quartus.

*(When `[cpu]` specifies only `fes.routine.*` overrides, `[cpu.binary]` is omitted
and no `appcore.elf` member is included.)*

---

## 7. Cross-Target Parity

| Environment | Loader & Sandbox | Slot Execution | JIT Dual Alias |
| --- | --- | --- | --- |
| **DE25 FesOS** | Shared Go validator + `EL1` PSCI harness | `EL0t` on `eff0` (`0x100`), `perf0` (`0x200`), `perf1` (`0x300`) | Dual L3 PTE aliases to physical App Arena (`jit_rw` / `jit_rx`, `PXN=1`) |
| **DE25 Linux** | Shared Go validator + isolated `fes-appcore-host` worker process (`seccomp-bpf`, no filesystem/network/exec) | `SCHED_FIFO` threads pinned to `cpu1..3` (reserved via `isolcpus` / cgroup where configured) | One `memfd` mapped twice: `PROT_READ\|PROT_WRITE` (`jit_rw`) and `PROT_READ\|PROT_EXEC` (`jit_rx`) |
| **QEMU `virt` CI** | Same FesOS `EL0t` harness | QEMU secondary ARM64 cores | Same dual L3 PTE aliases |
| **Verilator Co-Sim** | Host C shim (`fes_appcore_cosim.h`) | Same `fes_routine_vtable_t` C source compiled natively against Verilated RTL | Optional host `mmap` dual alias |

Because `fes_routine_vtable_t` is pure C and the loader/validator is pure
`CGO_ENABLED=0` Go, a core family repository (`fes-<family>/cpu/`) writes its hybrid
code once and tests it directly in `verilator_jobs.py` co-simulation before running
a Quartus Pro fit.

---

## 8. Four-Phase Rollout & Verification Gates

| Phase | Scope | Static Shell / BL31 Changes | Verification Gates |
| --- | --- | --- | --- |
| **Phase 1** | Slot harness (`exclusive` + `pipeline` loops), built-in routines (`hdmi_scanout`, `hdmi_helper`, `usb_input`, `audio_fifo`), and `[cpu]` slot overrides without custom ELF. Offloads default CPU-HDMI loop from CPU 0. | None | Host `go test -race`, QEMU `fesos` CI lane, exact-head DE25 FesOS + DE25 Linux kit HIL (HDMI, USB, audio, Stop/restore). |
| **Phase 2** | `appcore.elf` validation/relocation in `corepackage` & pure-Go `de25runtime/appcore`, `EL0t` & Linux `seccomp` sandboxes, `2 ms` cooperative fuse, `5 ms` SGI force-park, Tier A coupling (`0x2002_0000` MMIO + HPS window slice + direct SPIs), async media page ring, and `fes_appcore_cosim.h`. | Core wrapper adds `0x2002_0000` page + IRQ line (no BL31/QSPI change) | Negative security tests (`W+X`, `PT_INTERP`, wild pointer fault, hung `step()` keeping `Home` alive, hung `run()` killed in `<= 5 ms`), Verilator co-sim, exact-head DE25 FesOS + Linux HIL. |
| **Phase 3** | Opt-in dual-alias `jit_bytes` dynarec (`DC CVAU`/`IC IVAU`, `memfd` dual alias, teardown zeroing) and custom `perf1` (`scanout_role = "presenter"`) with forced NEON `OverlayView` compositing and raw/display capture. | None | On-silicon `W^X` fault & dual-alias execution test, teardown cache-clear check, custom `perf1` overlay focus & `/v1/display/frame?source=raw\|display` HIL on DE25 FesOS + Linux. |
| **Phase 4** | Tier B `fes.fabric.de25-coherent-arena` 1.0: bounded `256 KiB–2 MiB` `F2H` ACE-Lite → Agilex 5 CCU/DSU L3 coherent arena + `LDAXR`/`WFE` doorbell. | Next static `hdmi_pr_shell` revision | Quartus Pro 26.3 STA/CDC signoff, SMMU/firewall bounds fault test, measured `LDAXR`+`WFE` latency benchmark, exact-head DE25 FesOS + Linux HIL. |
