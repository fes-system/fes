# DE25 CPU-Driven HDMI Capture-to-Scanout Path

## Overview and Motivation

FES moves guest video scaling, pixel processing, and CRT simulation off FPGA logic onto a dedicated Cortex-A76 core on the DE25-Nano. On both DE10-Nano and DE25-Nano, the ADV7513 HDMI transmitter pins connect physically to the FPGA fabric, so "taking video out of the FPGA" means removing `pc386_presenter`, FPGA scaling line buffers, DSP blenders, and future CRT video-part IP while retaining a minimal FPGA DDR-to-HDMI scanout engine (`fes_de25_scanout` / `fes_de25_session_display`).

This document records:

1. **Phase 1 (implemented in software)**: An in-process `libmister-runtime` capture-to-scanout pipeline on the existing sealed DE25 `fes.pc386` bitstream (`de25-linux-computer-v1` + `fes.capture.pc386-native` 1.0 + `fes.video.session-display` 1.0).
2. **Phase 2 (RTL + kernel roadmap)**: Removing `pc386_presenter`, breaking Phase 1's 30.0 Hz scanout ceiling, adding FPGA-to-HPS frame/scanline interrupts, and enabling strip/beam-raced sub-frame latency.
3. **Phase 3 (CPU NEON CRT roadmap)**: Real-time scanlines, aperture grille / shadow mask LUTs, bloom/halation, and curvature on the dedicated Cortex-A76 core.

---

## Phase 1: Software-First on Sealed DE25 `fes.pc386`

### Architecture and Dataflow

Phase 1 runs inside `mister-runtime` (`sources/libmister-runtime/src/linux/cpu_hdmi.hpp`, `cpu_hdmi.cpp`) as a single dedicated worker thread sharing process virtual mappings with `Hardware::DuplicateNativeCaptureWindow` and `Hardware::ShareMenuWindow`, avoiding Unix-socket frame IPC.

```mermaid
flowchart LR
  VGA["pc386_vga_scanout\n(FVC1 3 slots at +0x00A00000,\nBGRX8888, 3200 B stride)"] -->|"De25HpsWindow mmap\n(6 MiB RO, Normal-NC)"| WORKER["CpuHdmiWorker\n(Dedicated A76 core,\nSCHED_FIFO 50 opt.)"]
  WORKER -->|"Acquire trailer load\n+ slot-race check"| SCALER["CpuHdmiScaler\n(L1 line buffers, AArch64 NEON\nnearest / bilinear, alpha=0xFF)"]
  SCALER -->|"de25-dma mmap\n(8 MiB RW, 2x4 MiB slots)"| SCANOUT["fes_de25_session_display\n(FES_DE25_DMA_PUBLISH +\nkernel-only PollScanout)"]
  SCANOUT -->|"1280x720@60 BGRA8888\nalpha=0xFF opaque override"| HDMI["ADV7513 HDMI TX\n(FPGA pins)"]
```

### Memory Layout and Zero-Swizzle Format Match

1. **Capture source (`FVC1` in `De25HpsWindow`)**:
   - Mapped read-only from `DuplicateNativeCaptureWindow()` at window offset `0x00A00000`, spanning 6 MiB (`3` slots × `2 MiB`).
   - Surface row stride is `800` 32-bit words (`3,200` bytes), supporting guest active modes up to `800 x 600`.
   - Pixel format from `pc386_vga_scanout.sv` is little-endian `0x00RRGGBB` (bytes `[B, G, R, 0]`).
   - Each 2 MiB slot's last 64 bytes (`0x1FFFC0`) hold the trailer: word `[0]` nonzero sequence counter, `[1]` `(height << 16) | width`, `[2..3]` 64-bit CRTC frame-start clock, `[4]` magic `0x31435646` (`FVC1`), `[5]` IEEE CRC32.
   - Unlike the network recording reader (`scripts/pc386_native_capture_reader.c`), `CpuHdmiWorker` skips software CRC32 hashing per frame and instead reads `trailer[0]` with acquire semantics before scaling and reloads `trailer[0]` after scaling to count/retry `slot_races`, reserving CPU cycles for scaling and future CRT effects.

2. **Scanout destination (`fes_de25_session_display` via `de25-dma` ABI 3)**:
   - Mapped read-write from `ShareMenuWindow()` at offset `0`, spanning 8 MiB (`2` slots × `4 MiB`, `1280 x 720`, `5,120` B stride).
   - Pixel format matches `FesDisplayPlanePixelFormatPremultipliedRgba` (little-endian `0xAARRGGBB`, bytes `[B, G, R, A]`).
   - No RGB channel swizzling is required: widening `[B, G, R, X]` by setting byte 3 to `0xFF` (`0xFF000000u`) produces a 100% opaque `960 x 720` picture (`x = 160..1119`) flanked by opaque black `160`-pixel pillarboxes (`x = 0..159` and `1120..1279`), completely overriding `pc386_presenter`'s output whenever the session display plane is shown with game focus (`launcher_focus = false`).

3. **Normal Non-Cacheable DDR & AArch64 NEON Row Bursts**:
   - Both `de25_dma.c` and `de25_dma_window.c` map coherent Normal Non-Cacheable (`Normal-NC`) memory rather than strongly ordered Device memory, permitting unaligned/vector 32-byte `ldp q0, q1` capture row loads and `stp q0, q1` scanout row stores without per-frame cache-clean ioctls (`clean_us = 0`).
   - `CpuHdmiScaler` keeps L1-resident scratch buffers (`src_row_[800]`, two sliding `h_row_[2][960]` intermediate horizontal lines, and `out_row_[1280]`) aligned to 64 bytes, plus NEON `vmlaq_n_u16` + `vrshrn_n_u16` 4-pixel vertical blending bit-exact with its scalar C++14 fallback.

4. **Fast Kernel-Only Scanout Poll (`PollScanout`)**:
   - `LinuxDe25Menu::PollScanout` (`src/native/linux/de25_menu.cpp`) calls `Refresh(deadline)` (`FES_DE25_DMA_POLL` ioctl only), bypassing per-poll GP `ReadInfo` mailbox transactions while still updating `MenuDisplayInfo`.
   - `Hardware::PresentMenuSlotPaced` (`src/native/hardware.cpp`) shares `PresentMenuSlotInternal` with `PresentMenuSlot`, parameterizing poll sleep (`poll_us` clamped to `10..5000` us, default `100` us) and using `PollScanout`.

### Worker Threading, Lifecycle Ownership, and CLI / Protocol 2 Control

- **CPU affinity & scheduling**: Defaults to the highest CPU ID present in `sched_getaffinity` (Cortex-A76 core 3 on DE25) or an explicit `--cpu N`, and attempts `SCHED_FIFO` priority `50` (recording `realtime_active = false` cleanly on `EPERM` without failing).
- **Latest-frame selection**: Snapshots the 3 initial trailer sequences on `Start()` before spawning the worker thread so pre-existing DDR garbage from earlier runs is ignored, picks the newest valid `FVC1` slot on each loop iteration, and skips intermediate guest frames (`source_frames_skipped`) whenever the 70 Hz VGA guest outpaces the scanout loop.
- **Plane ownership**:
  - `Runtime::CpuHdmi(CpuHdmiAction::start)` requires active `fes.pc386` on `de25_nano` advertising `fes.video.session-display` 1.0 and `fes.capture.pc386-native` 1.0, automatically shows the session plane if hidden, and guards `BeginMenuFrame` / `ShareMenuWindow` with `Busy` while running.
  - `SetSessionDisplay(..., launcher_focus = true)` or `visible = false`, as well as `Stop()` / `RetireCoreGeneration()` / `~Impl()`, synchronously stops `CpuHdmiWorker` and unmaps/closes the capture and scanout views before switching focus or revoking `De25HpsWindow` / `de25-dma` grants (`OWNER_REAP` / `OWNER_IDLE` compatibility).
- **CLI & Protocol 2 operations**:
  - `mister-runtime cpu-hdmi-start [--scale nearest|bilinear] [--cpu N] [--no-rt] [--poll-us N]` (`op: "cpu_hdmi_start"`)
  - `mister-runtime cpu-hdmi-status` (`op: "cpu_hdmi_status"`)
  - `mister-runtime cpu-hdmi-stop` (`op: "cpu_hdmi_stop"`)
  - Telemetry reported inside the `cpu_hdmi` JSON section (`cpu_hdmi_*` responses only; standard `status` JSON layout is unchanged for FogCast compatibility): `capture_wait`, `scale_write`, `publish`, `scanout_wait`, `capture_to_publish`, `capture_to_displayed`, and `frame_interval` (each with `calls`, `total_ns`, `min_ns`, `max_ns`), plus `frames_presented`, `source_frames_observed`, `source_frames_skipped`, `slot_races`, `underflows` (cumulative hardware underflows), `source_width`, `source_height`, `last_source_sequence`, and `last_displayed_sequence`.

---

### Why Phase 1 Peaks at 30.0 Hz on the Existing Sealed Bitstream

On the existing sealed DE25 scanout RTL (`sources/misteross/cores/fes-menu/rtl/fes_menu_video.v` instantiated with `COMPLETE_FRAME_ACK = 1` and 2 DDR scanout slots):

- The 720p60 raster runs at `74.25 MHz` with `1650` pixels/line (`22.22 us`/line) and `750` lines/frame (`16.67 ms`/frame).
- `DISPLAY -> DRAIN` triggers at `blank_start` (end of visible line `v = 719`, `h = 1279`), where `displayed_sequence` updates and `pending` clears (`pending <= 1'b0` if `pending_sequence == fetch_sequence`).
- On the very first line of vertical blanking (`v = 720, h < 1280`), `DRAIN -> START` immediately latches `fetch_slot <= pending ? pending_slot : current_slot` once `reader_idle` holds.
- The gap between `pending` clearing (`v = 719, h = 1279`) and `START` latching (`v = 720, h = 0`) is only the end-of-line blanking interval (~`370` clocks ≈ `5 us`) up to at most 1 scanline (`22.2 us`).
- Because software polling (`FES_DE25_DMA_POLL`) plus DDR `ScaleFrame()` + `FES_DE25_DMA_PUBLISH` takes ~1–3 ms, any newly published frame arrives during active scan or late blanking of frame N+1 (`v > 720`) and cannot be latched until `v = 720` of frame N+2.
- Consequently, every software present spans 2 VSYNC periods (`33.3 ms` = **30.0 Hz** maximum cadence) on the current 2-slot `COMPLETE_FRAME_ACK = 1` bitstream.

### Live Cortex-A76 Measurements (`de25-cbl`)

Measured live on DE25-Nano kit `de25-cbl` (`TRWU8CBL`) running sealed `fes.pc386` 486SX (`4169190c...`) + FreeDOS/DOOM (`pmode.img`) with `CpuHdmiWorker` pinned to Cortex-A76 core 3 (`SCHED_FIFO 50`, `poll_us = 100`, `0` `slot_races`, `0` `underflows`):

| Workload | Resolution | Scale | Scalar H `scale_write` avg | NEON H `scale_write` avg (min–max) | NEON H `capture_to_publish` avg | `frame_interval` avg |
| --- | --- | --- | ---: | ---: | ---: | ---: |
| FreeDOS text | `720 x 400` | `nearest` | 4.68 ms | **4.37 ms** (4.30–4.51) | 4.99 ms | 44.66 ms (`232` frames / 10.3 s) |
| FreeDOS text | `720 x 400` | `bilinear` | 11.77 ms | **7.62 ms** (7.55–7.84) | 8.24 ms | 44.49 ms (`231` frames / 10.3 s) |
| DOOM Mode X | `320 x 400` | `nearest` | 3.36 ms | **3.05 ms** (3.02–3.13) | 3.67 ms | **33.33 ms** (`308` frames, 30.0 Hz) |
| DOOM Mode X | `320 x 400` | `bilinear` | 9.01 ms | **6.30 ms** (6.27–6.43) | 6.92 ms | **33.33 ms** (`307` frames, 30.0 Hz) |

Observations from silicon:
- Vectorizing `ScaleHorizRow` + 64-byte `LoadCaptureRow` / `StoreScanoutRow` NEON bursts cut `bilinear` `scale_write` by 35% on `720 x 400` and 30% on `320 x 400`, locking DOOM solidly at 30.0 Hz (`33.33 ms`, <0.5 ms jitter).
- At `720 x 400` in FreeDOS, `pc386_vga_scanout.sv` intermittently skipped `COMMIT` under F2SDRAM contention when `pc386_presenter` was also reading DDR, inflating `capture_wait` (~11.8–12.0 ms avg, ~22 Hz effective). Removing `pc386_presenter` in Phase 2 resolves that DDR contention.
- **Session teardown quiesce fix (`StopExposure`)**: On DE25 HPS-window cores with an active `fes.video.session-display`, `fes_computer_mailbox.v` rejects `HoldReset` while `!display_quiesced`, while `FES_DE25_DMA_OWNER_REAP` refuses to reap while the HPS window is open. `QuiesceForReplacement()` now calls `MenuMemory::StopExposure()` (`FES_DE25_DMA_REVOKE` on the scanout grant FD, stopping/draining `fes_de25_scanout` without releasing the owner's window lease) before `active_driver_->Quiesce()`, breaking the cycle with no kernel or RTL changes.

---

## Phase 2: RTL and Kernel Plan (Removing `pc386_presenter` and Reaching 60/70 Hz)

Once Phase 1 confirms A76 scaling headroom and DDR bandwidth on DE25:

1. **Remove `pc386_presenter` from DE25 `fes.pc386`**:
   - Eliminates `pc386_presenter` (`826` ALMs, `8` M10K line buffers, `5` DSP blocks in the Cyclone V reference baseline recorded in `sources/misteross/docs/pc386-machine-design.md`) and removes up to `~74 MB/s` of DDR port 2 presenter read traffic alongside ~`221 MB/s` when/if alpha-plane overlay composition also moves to the CPU.
2. **Break the 30.0 Hz scanout ceiling (two options)**:
   - **Option A — 3-slot scanout ring (12 MiB grant)**: Adds a 3rd `4 MiB` scanout slot so the CPU always has one free write slot while scanout holds one live front slot and one queued `pending` slot, letting CPU prepare frame N+2 during frame N+1 and flip on every VSYNC (**60.0 Hz**).
   - **Option B — Early back-slot handoff (`frame_end` / `current_slot` ACK)**: Keeps the 2-slot 8 MiB grant, releases software's back slot as soon as `FETCH -> DISPLAY` updates `current_slot` cleanly at active-frame start (`frame_end`, `v = 0`), giving the CPU ~`16.0 ms` of active scan time to render and queue the next flip before the next `v = 720` `DRAIN -> START` latch.
3. **FPGA-to-HPS VSYNC / programmable scanline IRQ**:
   - Wire an interrupt from `fes_de25_scanout` (`blank_start` / configurable raster line `v`) to the HPS GIC and expose `poll()` / `epoll()` wakeup in `image/kernel/de25-dma/de25_dma.c`, eliminating `poll_us` busy/sleep polling jitter and idle CPU wakeups.
4. **Sub-frame latency via beam-raced strip capture & optional 70 Hz mode**:
   - Emit intermediate row-band completion markers in `pc386_vga_scanout.sv` (`FVC1` strip sequence / row count in the trailer cache line) and trigger a mid-frame scanline IRQ before `v = 720` so A76 scales finished top bands just ahead of scanout, reducing glass-to-glass latency below 1 frame (~3–5 ms target) while optionally negotiating 70 Hz HDMI output matching native DOS VGA cadence on supporting sinks.
5. **Retire FPGA alpha blend plane**:
   - Once all DE25 cores move presentation/overlay compositing to the CPU scanout ring, retire the FPGA alpha-blend plane (`fes.video.blend-plane`) for those cores so only thin raw scanout remains in fabric.

### Stripe / Sub-Frame Beam-Racing Architecture

Because `CpuHdmiScaler::ScaleFrame` scales sequentially in `y` (`oy = 0..719`) using sliding 2-row L1 buffers (`ScaleBand` / `SourceRowsForBand`), splitting a frame into `N = 8` output stripes of `90` lines (`50` VGA source lines each at `400` lines/frame) divides per-update NEON work cleanly: at the measured Cortex-A76 core 3 speed (`7.62 ms` bilinear / `4.37 ms` nearest for `720 x 400`, `6.30 ms` bilinear / `3.05 ms` nearest for `320 x 400`), one 90-line stripe takes **`~0.79 ms` (`bilinear`) / `~0.38 ms` (`nearest`)** vs `~1.8–2.1 ms` per 50 VGA input scanlines (`~14.3 ms` active frame @ `70 Hz`).

| Mode | Frame Cadence & Sync | Glass-to-Glass Latency | Tear Behavior |
| --- | --- | --- | --- |
| **1. Full-frame 60 Hz** (`COMPLETE_FRAME_ACK=0` or 3-slot ring) | Full `FVC1` frame wait -> full scale -> VSYNC flip | ~25–30 ms | Completely tear-free |
| **2. Hybrid stripe-capture + VSYNC flip** | Scale stripe `k` as VGA writes stripe `k`, flip finished frame at VSYNC | **~10–18 ms** (`scale_write` overlapped inside VGA active frame) | **Completely tear-free** even for 70 Hz VGA -> 60 Hz HDMI |
| **3. Beam-raced stripe-in + stripe-out** (`ScaleBand` chasing live `raster_v`) | Scale + store directly into live scanout slot ahead of HDMI `raster_v` | **~3–4 ms** (< 1/4 frame) | Tear-free when guest & HDMI are rate-matched/genlocked (60 Hz consoles, or 70 Hz VGA -> 70 Hz/VRR HDMI); shows a rolling ~10 Hz beat tear if chasing 70 Hz VGA directly into a fixed 60 Hz scanout slot |

**Seam overlap rules (`SourceRowsForBand`)**:
- `nearest`: zero overlap across adjacent output stripes (`0` extra rows).
- `bilinear`: at most 1 overlapping source row (`~35 us` at `70 Hz` VGA) at stripe boundaries, computed deterministically by `CpuHdmiScaler::SourceRowsForBand()`.
- Future Phase 3 CRT bloom/halation (`R`-row vertical kernel radius): waits `R` extra output rows (`~150–300 us` for `R = 6..12`) before committing the final blurred pixels of stripe `k`.

**Minimal RTL support needed for Phase 2 stripes**:
1. `pc386_vga_scanout.sv`: maintain an 8-byte capture progress watermark (`{frame_token, write_line}`) in the trailer cache line (updated every 32–40 completed burst lines, ~15 LUTs, 0 M10K/DSP) alongside a live read-only register or scanline IRQ.
2. `fes_de25_scanout.v`: expose read-only `RASTER_V` / `RASTER_H`, programmable scanline IRQ (`blank_start` + mid-frame stripes), and `COMPLETE_FRAME_ACK=0` (or optional single-buffer chase mode once genlocked/70 Hz).

---

## Phase 3: CPU NEON CRT Effects Roadmap

Gated on Phase 1's measured `scale_write` budget on Cortex-A76 (target `< 6 ms` at 60 Hz to preserve `> 10 ms` headroom for effects and OS jitter, or `< 4 ms` per frame under beam-raced scanout):

1. **Integer-ratio scanline modulation**: Per-output-row luminance attenuation driven by fractional vertical phase (`y_w_` / sub-line distance), applied via NEON `vmulq`/`vqrdmulhq` on L1 `out_row_` before the `stp q0, q1` DDR write burst.
2. **RGB aperture grille / shadow mask**: Repeat small tile/pattern LUT rows in L1 cache (e.g., 3/4/6-pixel horizontal triad periods aligned cleanly at 1280p/960p or future 1080p) using NEON `vtbl`/`vld1` masks so no random DDR gathers occur.
3. **Separable bloom / halation**: Downsample bright pixels from `h_row_` into an L1/L2 scratch buffer (`1/4` or `1/8` resolution), run separable horizontal + vertical NEON box/Gaussian passes, and additively blend back (`vqaddq_u8`) into `out_row_` prior to DDR store.
4. **CRT barrel curvature**: Replace 1D horizontal/vertical LUTs in `CpuHdmiScaler` with precomputed chunked/band row-offset tables when geometry changes, preserving sequential DDR burst stores (`StoreScanoutRow`).
