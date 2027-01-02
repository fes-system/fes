# DE25 CPU-Driven HDMI Capture-to-Scanout Path

Persona switching, the live `de25-hdmi-pr-shell-v1` persona list, the
optional manifest `capture` field, and the current FPGA-mux video path
on PR-shell personas are in
[DE25 PR-shell personas](../de25-pr-shell-personas.md).

## Overview and Motivation

FES moves guest video scaling, pixel processing, and CRT simulation off FPGA logic onto Cortex-A76 cores on the DE25-Nano. On both DE10-Nano and DE25-Nano, the ADV7513 HDMI transmitter pins connect physically to the FPGA fabric, so "taking video out of the FPGA" means removing `pc386_presenter`, FPGA scaling line buffers, DSP blenders, and future CRT video-part IP while retaining a minimal FPGA DDR-to-HDMI scanout engine (`fes_de25_scanout` / `fes_de25_session_display`).

This document records:

1. **Phase 1 (PR #70 — `cpu_hdmi_capture_path`)**: An in-process `libmister-runtime` capture-to-scanout pipeline on the existing sealed DE25 `fes.pc386` bitstream (`de25-linux-computer-v1` + `fes.capture.pc386-native` 1.0 + `fes.video.session-display` 1.0), establishing 30.0 Hz DOOM scanout (`6.30 ms` bilinear `scale_write`) and zero-reboot lifecycle ownership.
2. **Phase 2 (PR #71 — `cpu_hdmi_low_latency`)**: DE25-derived RTL low-latency enhancements (`COMPLETE_FRAME_ACK=0` early back-slot handoff, `TRAILER+3` stripe watermark every 16 lines, slot-0 `TRAILER+4` `"RAST"` raster beacon, and `suppress_presenter` DDR port-2 gating) plus `stripe` and out-of-order hazard-aware `beam` delivery modes — breaking the 30 Hz ceiling up to **70.23 fps** (`0` `slot_races`, `0.788 ms` min stripe-to-scanout) on `de25-cbl`.
3. **Phase 3 (PR #71 — `cpu_hdmi_low_latency`)**: Real-time L1-cached AArch64 NEON CRT effects (`scanlines`, `grille`, `shadow_mask`, `crt_full` with vectorized 5-tap separable bloom/halation) running within the 60 Hz (`16.67 ms`) frame budget on Cortex-A76 core 3 with **0 hardware underflows** across all modes and presets.
4. **Phase 4 (PR #93 — `optimize_crt_full_scalar`)**: Cortex-A76-tuned ARMv8.0-A NEON assembly kernels (`sources/libmister-runtime/src/linux/cpu_hdmi_aarch64_asm.hpp`), compacted L1 working buffers (`masked_ring_[5][960]`, once-per-slot `ClearPillarboxes`, `ScaleBandEx` stripe caching), and default dual-Cortex-A76 (`MIDR_EL1` `0x41`/`0xD0B`) `CpuHdmiBandHelper` parallelism cutting `crt_full` bilinear scaling to **3.45–3.99 ms** (~4.1× faster than commit `728c3c5d2`) on `de25-j8g`.
5. **Milestone 1 (PR #134 — `cpu_hdmi_overlay_compositing`)**: Continuous CPU-side premultiplied `ARGB8888` Tenfoot surround and focused launcher overlay compositing via an 8 MiB 2-slot `memfd` + 3-buffer staging queue, keeping CPU HDMI live across focus handoffs.
6. **Milestone 2 (`cpu_hdmi_compact_capture`)**: Compact `FVI1` (`INDEX8`, 800 B/row + 1 KiB widened `BGRX8888` DAC LUT at `slot_base + 0x1FF800` + `TRAILER+5` `{fmt_magic, token}`) enabled via `MENU_CONTROL(1, 3)`, 63-frame mid-frame `dac_write`/`b_black != sof_black` fallback to `FVC1` (`frame_valid <= 0` abort on torn frames), and runtime/native decoder support for both `FVI1` and `FV56` (`RGB565`, 1,600 B/row).
7. **Milestone 3 (`cpu_hdmi_active_box_crop`)**: Active-box `crop_960` scanout (`MENU_CONTROL(1, 7)`), packing clean `960x720` frames (`172,800` 128-bit DDR beats instead of `230,400`, a **25%** scanout DDR read/write reduction) while `fes_menu_video` emits black opaque (`alpha=0xFF`) pillarboxes for `h < 160` and `h >= 1120` and atomically switches to full `1280x720` whenever a Tenfoot overlay opens.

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
   - Each 2 MiB slot's last 64 bytes (`0x1FFFC0`) hold the trailer: word `[0]` nonzero sequence counter, `[1]` capture geometry, `[2..3]` 64-bit CRTC frame-start clock, `[4]` magic `0x31435646` (`FVC1`), `[5]` IEEE CRC32.
   - Trailer word `[1]` bit layout (backward compatible): bits `9:0` width, bit `10` interlaced, bit `11` field odd, bits `15:12` reserved zero, bits `25:16` height, bits `31:26` reserved zero. Progressive captures and older bitstreams leave bits `10` and `11` clear, so the packed value remains `(height << 16) | width`. Readers mask width and height to 10 bits.
   - The shared FesOS and Linux Go CPU-HDMI presenter keeps the progressive scaler path bit-identical when bit 10 is clear. Interlaced fields are copied out of the 3-slot ring after a sequence check, then motion-adaptive weave is used on static lines and phase-aligned bob on moving lines. Even-field line `i` lands on woven row `2i`; odd-field line `i` lands on woven row `2i+1`. Overlay refreshes reuse the last woven frame so a repeated sequence cannot fall back to bob and flicker. Stripe and beam wait for a committed frame before the first present, and again for every field once the stream is interlaced, because bits 10 and 11 are written with the commit. If a newer field is already in progress, the worker presents the newest committed field instead of dropping it. After a progressive stripe, the worker re-reads those bits at commit so a 240p to 480i switch cannot publish a field as progressive.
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

5. **Direct frames (`FVD1`)**:
   - A core that keeps a 1280x720 true-colour picture of its own doesn't send it through the 2 MiB slots, which hold at most `800 x 600`. The picture stays where the core draws it, and the slot carries only a trailer that says where that is. The CPU copies it 1:1 to scanout, with the Tenfoot overlay over it; scaling, CRT effects and rotation don't apply.
   - Trailer: word `[0]` the sequence, committed last; word `[1]` and the progress words `[6..7]` zero; word `[4]` the magic `0x31445646` (`FVD1`); word `[12]` the picture's byte offset in the window; word `[13]` its stride in bytes; word `[14]` `(720 << 16) | 1280`; word `[15]` zero.
   - The pixels are `BGRX8888`. The whole picture lies in window offsets `0x08000000-0x0FFFFFFF`, and offset and stride are multiples of 64 bytes. A trailer that breaks any of this is ignored. `fes.fabric.de25-ata-paged` keeps its page at the start of the same range, so a core with both puts its picture above that page.
   - The core commits a trailer to the next slot whenever the picture may have changed, at most once per shown frame. A still picture needs none. For a page flip it commits the new offset. It may draw into a picture that is being copied; that tears as it would on a graphics card.
   - Captured frames and direct frames share the slots and one rising sequence, so a core switches between them by what it commits next.
   - `raw` network captures return the picture as `fvd1`. Linux and standalone FesOS cores have this path; PR-shell personas on FesOS don't. Kit software from before it ignores the magic and keeps the last captured picture.

### Worker Threading, Lifecycle Ownership, and CLI / Protocol 2 Control

- **CPU affinity & scheduling**:
  - When `--cpu` is omitted (`cpu < 0`), `CpuHdmiWorker::Start` queries sysfs `/sys/devices/system/cpu/cpu*/regs/identification/midr_el1` (`implementer 0x41`, `part 0xD0B`) across CPUs allowed by `sched_getaffinity`. For any active CRT preset (`scanlines`, `grille`, `shadow_mask`, or `crt_full`) with at least two Cortex-A76 cores available, it pins the primary worker thread to the highest Cortex-A76 core (`cpu3` on DE25) and spawns a companion `CpuHdmiBandHelper` thread (with `WindowWriteFence()` `dsb sy` on helper band completion) pinned to the second-highest Cortex-A76 core (`cpu2` on DE25); **both** threads attempt `SCHED_FIFO` priority `50` when realtime scheduling is enabled (recording `realtime_active = false` cleanly on `EPERM` without failing). For `none` (or when only one Cortex-A76 core is present), only the primary worker is pinned to the highest Cortex-A76 core; with zero Cortex-A76 cores it falls back to the highest CPU in `sched_getaffinity`.
  - Passing an explicit `--cpu N` pins a single worker thread to CPU `N` with **no** `CpuHdmiBandHelper` spawned (even for CRT presets), reserving all other cores for callers that require core isolation.
  - When active (CRT presets on dual A76), `ScaleFrame` (`frame` mode) splits `[0, 720)` into two 360-row bands, `stripe` mode pairs adjacent stripes, and `beam` mode dispatches non-overlapping capture-ready stripes concurrently.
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

## Phase 2: DE25 RTL + `stripe` & Out-of-Order `beam` Modes

### Implemented DE25 RTL (`sources/misteross/boards/de25nano/`, DE10 `cores/fes-pc386/rtl/` untouched)

1. **Early back-slot handoff (`COMPLETE_FRAME_ACK=0`)**:
   - `fes_menu_video.v`, `fes_de25_scanout.v`, `fes_de25_session_display.v`, and `fes_de25_pc386_standard.v` default `COMPLETE_FRAME_ACK` to `0` on DE25 `pc386`, releasing software's back slot as soon as `FETCH -> DISPLAY` updates `current_slot` instead of holding it through the full frame. Breaks Phase 1's 30.0 Hz ceiling cleanly on the existing 2-slot 8 MiB grant without kernel ABI changes.
2. **Sub-frame stripe progress watermark (`TRAILER+3`)**:
   - `boards/de25nano/pc386/derive.py` extends `pc386_vga_scanout.sv` cleanly for DE25 while leaving DE10 `cores/fes-pc386/rtl/` byte-for-byte untouched.
   - Publishes `{frame_token, width, height, write_line}` atomically via seqlock (`TRAILER+2` / `TRAILER+3`, where `kProgressLoWord = 8`, `kProgressHiWord = 9`) every 16 written capture lines so the CPU knows immediately when a stripe's source rows (`SourceRowsForBand`) are resident in DDR without waiting for the entire guest frame.
3. **Slot-0 HDMI raster beacon (`TRAILER+4`, `"RAST"`)**:
   - `fes_de25_session_display.v`, `fes_de25_scanout.v`, and `fes_de25_pc386_standard.v` forward the 720p60 active scanout vertical line (`video_v`) into slot 0's trailer (`kBeaconWord = 10`, magic `0x54534152` `"RAST"` at `kBeaconMagicWord = 11`), updated every 16 HDMI scanlines across a toggle/grey CDC boundary (`pc386-clocks.sdc` false-path constrained).
   - `CpuHdmiWorker::RasterEstimator` interpolates line position between beacons at `kRasterLineNs = 22,222 ns` (`750` lines × `22.22 us` = `16.67 ms`).
4. **Presenter DDR port-2 suppression (`suppress_presenter`)**:
   - The derived DE25 `pc386_presenter.sv` has a `suppress_ddr` input that stops its DDR port-2 reads (`~74 MB/s`) and blanks the presenter output while sync keeps running.
   - `fes_de25_pc386_standard.v` drives `suppress_presenter` from `cpu_hdmi_owns_sync[1] && ui_active`, where `cpu_hdmi_owns_scanout` is controlled explicitly via `MENU_CONTROL(index=1, arg=1/0)` and auto-clears on `!machine_reset_n`, `display_quiesced`, or `MENU_CONTROL(0, QUIESCE)`. `LinuxCpuHdmiBackend` claims suppression in `Open()` and clears it in `Close()`. That way Tenfoot surround and room overlays (which set `ui_active=1` without CPU-HDMI ownership) keep the FPGA machine picture visible behind alpha-0 cutouts while active CPU-HDMI stripe/beam sessions eliminate presenter DDR bandwidth contention.

### Delivery Modes (`--mode frame|stripe|beam --stripes 1..16`)

`CpuHdmiWorker` (`sources/libmister-runtime/src/linux/cpu_hdmi.cpp`) supports three runtime modes controlled over CLI (`mister-runtime cpu-hdmi-start`) and Protocol 2 (`op: "cpu_hdmi_start"`):

1. **`frame` (full-frame double-buffered)**: Waits for committed `FVC1` frame, runs full-frame `ScaleFrame`, calls `Present()` (with `COMPLETE_FRAME_ACK=0`: **60.00 Hz** on DOOM `320x400`, `0` underflows).
2. **`stripe` (capture-raced + tear-free VSYNC flip)**: Picks newest `frame_valid` capture slot (including active `in_progress` slots), scales each partition `0..stripes-1` via `ScaleBand` as soon as `write_line >= sy_end` (overlapping DDR scaling inside VGA active scan), then calls `Present()` (`0` underflows, **0.788 ms** min / **0.806 ms** avg `stripe_to_scanout` on DOOM `320x400`).
3. **`beam` (out-of-order hazard-aware stripe-in + stripe-out)**:
   - Performs one initial `Present()` to latch scanout slot 0, then renders directly into the active scanout slot without per-frame `Present()` waits, polling `Hardware::PollMenuScanout` every 15 frames / 250 ms for health and cumulative underflow accounting (falling back automatically to double-buffered `Present()` if `"RAST"` beacon is absent).
   - Uses a `remaining_mask` out-of-order scheduler across `0..stripes-1`: on each pass, immediately scales and stores the first capture-ready stripe whose output band `[oy_begin, oy_end)` is free of the active HDMI raster hazard window (`[est_v - 4, est_v + 16]`), only sleeping when *all* capture-ready remaining stripes fall inside the beam guard window. That eliminates sequential beam-chase stalls, driving DOOM `320x400` to **70.23 fps** (`0` `slot_races`, `0` skipped frames, `min_beam_margin_lines = 5`).

**Seam overlap rules (`SourceRowsForBand`)**:
- `nearest`: zero overlap across adjacent output stripes.
- `bilinear`: at most 1 overlapping source row at stripe boundaries.
- `crt_full`: adds `kBloomRadiusY = 4` output rows of vertical halo overlap above and below each band so `ScaleBand` across any `stripes` count (`1..16`) is 100% bit-exact with `ScaleFrame`.

---

## Phase 3: Real-Time AArch64 NEON CRT Pipeline

Controlled via `--crt none|scanlines|grille|shadow_mask|crt_full` in `CpuHdmiScaler`:

1. **Integer-ratio vertical scanlines (`scanlines`, `grille`, `shadow_mask`, `crt_full`)**:
   - `EnsureLuts` precomputes a 720-entry `scan_gain_[720]` L1 LUT modeling inter-scanline vertical distance (`kCrtMinScanlineGain = 120`..`255`) and two 960-pixel alternating triad mask LUT rows (`mask_row_[2][960]` for aperture grille `[255,196,196]` and staggered shadow mask).
   - `ApplyCrtMaskRow` modulates 4 BGRA pixels per NEON iteration (`NeonScaleBytes`).
2. **Vectorized 5-tap separable phosphor bloom / halation (`crt_full`)**:
   - `ExtractBrightRow` downsamples 4-pixel horizontal blocks into 240 blocks using NEON `vld4q_u8` + `vpaddlq_u8` + `vqsub_u8(..., kCrtBloomThreshold)`.
   - `BlurBloomHoriz` runs a NEON 5-tap `[1, 4, 6, 4, 1]` horizontal tent blur (`vrshrn_n_u16(..., 4)`) into a 9-row rolling ring (`bloom_h_ring_[9][240]`).
   - `ScaleBand` reuses cached `scaled_ring_` + `bloom_h_ring_` entries whenever an integer-repeated vertical row (`yw == 0 || y0 == y1`) matches the prior row (~44% savings on `400 -> 720` scaling).
   - `ApplyCrtMaskAndBloomRow` runs a 4-block (`16`-pixel) AArch64 NEON 5-tap vertical tent blur + strength scale (`kCrtBloomStrength = 96`) + `vdupq_laneq_u32` broadcast + `vqaddq_u8` additive glow, bit-exact with the scalar C++14 reference.

---

## Verification, Quartus Pro 26.3 Seal & Live Silicon Telemetry (`de25-cbl`)

### Build, Simulation & Timing Seal Summary

- **DE25 Python / Verilator unit tests**: `PYTHONPATH=sources/misteross python3 -m unittest discover -s sources/misteross/tests -p 'test_de25_*.py'` — **219 OK** (4 skipped), including `scanout/sim.py --case all` and `test_de25_pc386_low_latency.py`.
- **Full 486SX FreeDOS Verilator system sim**: `pc386/sim.py --model 486sx --download` — **`PASS de25 system`** (176 frames, 0 underflows, 0 drops).
- **Quartus Pro 26.3 Sealed Package**: `d235614c4121de3dc84cbc55316df2b47dcaf368daf3f94559d5304d4d30ae76.fcore` (`build_id = 5a04630a9417ed71bca2069062974d77`, `attempt-x_yi_xow`):
  - **Timing closed**: `fes_machine_pll|machine_pll_outclk0` setup **+0.492 ns**, `video_clock` setup **+0.012 ns**, hold **0.000 ns**, `TNS: 0.000`, **0 unreviewed CDC findings**.
  - **Utilization**: **36,929 / 46,800 ALMs (79%)**, 38,682 registers, 1,782,634 block memory bits (24%), 166 / 358 RAM blocks (46%), 23 / 188 DSPs (12%).
- **Runtime / QEMU / TSan / Consistency**:
  - `make -C sources/libmister-runtime -j4 test && make -C sources/libmister-runtime archive-audit` (`cpu_hdmi_test`, `active_tree_test`, `hardware support truth`).
  - ThreadSanitizer (`cpu_hdmi_test`) and AArch64 Cortex-A76 NEON QEMU (`qemu-aarch64-static -cpu cortex-a76`, scalar-vs-NEON bit-exact across all 5 CRT presets + `ScaleBand` seam + out-of-order beam skip).
  - `make check` (`81` generated consumers, `48` fixture copies, `0` copied source pins).

### Live Silicon Benchmark on `de25-cbl` (`TRWU8CBL`, Cortex-A76 Core 3)

Measured live on sealed `.fcore` `d235614c` + FreeDOS (`720 x 400` bilinear) and DOOM (`320 x 400` bilinear, `pmode.img`) with **0 underflows** across all 12 runs and clean zero-reboot teardown (`scripts/de25_restore.py` `"passed": true`, `boot_id` unchanged). **Run 1** (`b004e7fb1`) vs **Run 2** (`9812ba705`, vectorized NEON bloom tent + single-row bloom cache + out-of-order `remaining_mask` beam scheduler):

| Workload / Mode / CRT | `scale_write` avg (Run 1 -> Run 2) | `frame_interval` / FPS (Run 1 -> Run 2) | `beam_waits` / `slot_races` (Run 2) | `capture_to_displayed` avg / `s2s` avg (Run 2) | `uf` |
| --- | ---: | ---: | ---: | ---: | ---: |
| DOOM `frame` / `none` | 6.33 ms -> **6.332 ms** | 59.62 -> **60.00 fps** (`16.67 ms`) | 0 / 52 | 15.385 ms / — | 0 |
| DOOM `stripe` / `none` | 6.45 ms -> **6.449 ms** | 60.00 -> **59.81 fps** (`16.72 ms`) | 0 / **0** | 16.723 ms / **0.806 ms** (`0.788` min) | 0 |
| DOOM `beam` / `none` | 6.45 ms -> **6.456 ms** | 50.42 -> **70.23 fps** (`14.24 ms`) | **427** (was 2,421) / **0** (was 52) | **13.582 ms** / **0.984 ms** (`0.788` min, margin `5`) | 0 |
| DOOM `beam` / `crt_full` | 16.90 ms -> **14.440 ms** | 46.21 -> **65.84 fps** (`15.19 ms`) | 119 / 11 (was 62) | **14.732 ms** / 6.423 ms (`1.755` min, margin `5`) | 0 |
| FreeDOS `frame` / `none` | 7.66 ms -> **7.663 ms** | 52.76 -> **53.14 fps** (`18.82 ms`) | 0 / 30 (was 37) | 16.386 ms / — | 0 |
| FreeDOS `stripe` / `none` | 7.82 ms -> **7.828 ms** | 52.71 -> **51.59 fps** (`19.38 ms`) | 0 / 50 | 18.045 ms / **0.978 ms** (`0.951` min) | 0 |
| FreeDOS `beam` / `none` | 7.82 ms -> **7.835 ms** | 53.48 -> **58.14 fps** (`17.20 ms`) | **408** (was 1,645) / 62 | **13.775 ms** / **1.144 ms** (`0.949` min, margin `5`) | 0 |
| FreeDOS `beam` / `scanlines` | 9.42 ms -> **9.404 ms** | 53.12 -> **57.38 fps** (`17.43 ms`) | 350 (was 1,335) / 55 | 14.026 ms / 1.362 ms (`1.147` min, margin `5`) | 0 |
| FreeDOS `beam` / `grille` | 11.54 ms -> **11.489 ms** | 52.23 -> **59.84 fps** (`16.71 ms`) | 378 (was 1,480) / 43 | 14.248 ms / 1.660 ms (`1.406` min, margin `5`) | 0 |
| FreeDOS `beam` / `shadow_mask` | 11.54 ms -> **11.484 ms** | 53.82 -> **57.62 fps** (`17.36 ms`) | 369 (was 1,440) / 52 | 14.309 ms / 1.658 ms (`1.407` min, margin `5`) | 0 |
| FreeDOS `beam` / `crt_full` | 18.36 ms -> **15.900 ms** (`16.333` max) | 37.12 -> **53.41 fps** (`18.72 ms`) | 39 / 68 (was 103) | **16.331 ms** / 5.554 ms (`1.928` min, margin `6`) | 0 |
| FreeDOS `stripe` / `crt_full` | 18.38 ms -> **15.915 ms** (`16.172` max) | 26.67 -> **29.06 fps** (`34.41 ms`) | 0 / 31 (was 48) | 31.782 ms / 1.990 ms (`1.925` min) | 0 |

Key takeaways from Run 2 silicon telemetry:
- **`crt_full` fits inside the 16.67 ms 60 Hz budget on single-core Cortex-A76**: `15.900 ms` avg / `16.333 ms` max on `720 x 400` bilinear and `14.440 ms` avg / `14.721 ms` max on `320 x 400` bilinear (`65.84 fps`!).
- **Out-of-order `beam` scheduler locks DOOM 1:1 at 70 Hz**: `doom_beam_none` jumped from `50.42 fps` (52 races) to **`70.23 fps` (`0` races, `0` skipped frames)** while cutting `beam_waits` by **82%** (`2,421 -> 427`) and keeping minimum beam guard clearance at **5 scanlines**.

---

## Phase 4: Cortex-A76 NEON Assembly & Dual-Core `crt_full` Execution

1. **Cortex-A76-tuned ARMv8.0-A NEON kernels (`sources/libmister-runtime/src/linux/cpu_hdmi_aarch64_asm.hpp`)**:
   - Retains ARMv8.0-A instruction encodings for Cortex-A53 compatibility while tuning dual-issue `V0`/`V1` scheduling, zero stack spills, `prfm pldl1strm` L1 prefetching, and `stnp` non-temporal scanout stores for Normal-NC DDR.
   - Replaces per-row copies with specialized direct-from-Normal-NC horizontal scalers (`320`/`640`/`720`/`800`, `nearest` and `bilinear`), fuses vertical interpolation + bright-pass downsample + grille + scanline scaling (`fes_cpu_hdmi_produce_crt_full_row_a64`), uses symmetric `umlal` horizontal bloom (`fes_cpu_hdmi_blur_bloom_h_a64`), and fuses 5-tap vertical bloom + additive glow + `stnp` store (`fes_cpu_hdmi_add_bloom_store_a64`).
2. **L1 compression, stripe caching & cross-core Normal-NC ordering (`cpu_hdmi.hpp`, `cpu_hdmi.cpp`)**:
   - Compacts L1 buffers to `masked_ring_[5][960]`, `bloom_bright_padded_[4 + 240 + 4]`, and `uint8_t` horizontal interpolation weights (`x_w8_`/`x_invw8_`).
   - Moves pillarbox clearing out of hot per-frame/per-band loops via once-per-slot `ClearPillarboxes`, and reuses contiguous stripe rows via `ScaleBandEx(..., frame_token)` with `InvalidateFrameCache`.
   - `CpuHdmiBandHelper::ThreadMain` issues `WindowWriteFence()` (`dsb sy` on AArch64) after helper band stores so `cpu2`'s `stnp` writes drain to DDR before `cpu3` publishes. Originally PR #93 restricted dual-A76 dispatch to `crt_full` because `k93` dropped single-source-row text strokes under masked dual-core runs (`#102`). Kit D25 (`de25-j8g`) diagnostics measuring `pc386_status.scanout_underflows` and raw `FVC1` frames with `CpuHdmiWorker` completely OFF (`dual_a76_window_read` at `0.836 GB/s` -> `12,514` `scanout_underflows` in 10 s and `0x000000` glyph rows inside `FVC1`, vs `465–489` even on single-core `crt=none`/`shadow_mask`) proved the root cause was FPGA `pc386_vga_scanout` Port-1 DDR read starvation (`164` single-beat reads per `31.78 us` scanline with an `82`-deep char-to-font dependency chain). The DE25 `pc386` derivation (`boards/de25nano/pc386/derive.py`) eliminates that bottleneck with up to 32-beat Port-1 burst fetches and a 64 KiB on-chip plane-2 font shadow RAM (`font_shadow_lo`/`font_shadow_hi` with write collision bypass), allowing dual-A76 dispatch to be re-enabled for all CRT presets (`scanlines`, `grille`, `shadow_mask`, and `crt_full`).
3. **Standalone Kit D25 (`de25-j8g`, `cpu2`/`cpu3` Cortex-A76) benchmark (`7c4b375e8` vs `728c3c5d2`)**:
   - Verified `cpu_hdmi_test.opt` bit-exact on physical silicon (`cpu_hdmi_test: passed`). Managed Kit D25 exact-artifact bundle HIL remains pending.

| Mode (`bilinear crt_full`) | Baseline `frame` (`728c3c5d2`) | Baseline `8stripe` | Opt `frame` | Opt `8stripe_ex` | Opt `dual` (2xA76) | Opt `dual_8stripe` | Speedup (`frame` / `dual`) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| `320 x 400` | 14.092 ms | 14.850 ms | 7.008 ms | 6.175 ms | **3.450 ms** | 3.572 ms | 2.01x / **4.08x** |
| `640 x 480` | 15.568 ms | 16.069 ms | 7.597 ms | 6.645 ms | **3.835 ms** | 3.891 ms | 2.05x / **4.06x** |
| `720 x 400` | 14.485 ms | 15.029 ms | 7.240 ms | 6.453 ms | **3.542 ms** | 3.765 ms | 2.00x / **4.09x** |
| `800 x 600` | 16.229 ms | 17.012 ms | 7.762 ms | 6.773 ms | **3.989 ms** | 4.019 ms | 2.09x / **4.07x** |

---

## FogCast Control Plane & Tenfoot UI Integration

- **Protocol & admission (`sources/FogCast/protocol/cpu_hdmi.go`)**: `CpuHdmiCapable` admits an active `fes.computer` `1.1` package on `de25-linux-computer-v1` reporting `fes.video.session-display` `1.0`, `fes.capture.pc386-native` `1.0`, and `fes.fabric.de25-scanout` `1.3`. `DevelopmentMediaBinding.MatchesCpuHdmi` binds control calls to the exact `package_id` and `generation`.
- **Target daemon & coordinator (`internal/misterruntime`, `internal/agent`, `internal/httpapi`, `targetclient`)**: Translates validated `start` (`mode`, `scale`, `crt`, `stripes`, `cpu`, `realtime`, `poll_us`), `status`, and `stop` actions to Protocol 2 `cpu_hdmi_start`/`cpu_hdmi_status`/`cpu_hdmi_stop`, served over `POST /v1/session/cpu-hdmi` under kit-lease and maintenance guards.
- **Host API & client (`fogcast`, `internal/hostapi`, `hostclient`)**: `POST /api/v1/session/cpu-hdmi` checks launcher/session target binding (`X-FogCast-Session-Id`, package ID, generation, target) before forwarding to the captured kit.
- **Tenfoot UI (`ui/tenfoot`)**: Adds persisted Display & sound settings (`CPU HDMI · DE25 pc386` cycling `"beam"`/`"stripe"`/`"frame"` with no `"off"` option, `CPU HDMI CRT · DE25 pc386`, `CPU HDMI scale · DE25 pc386`, defaulting to `beam` / `none` / `bilinear`; legacy `"off"` normalizes to `"beam"`), auto-starts CPU HDMI (`beam`, `bilinear`, `none`, `stripes=8`) on DE25 `pc386` core load (`LoadCore` -> `MaybeAutoStartCpuHdmi`) with idempotent no-op / atomic in-place reconfiguration on subsequent `cpu_hdmi_start` calls, keeps Protocol 2 `cpu_hdmi_stop` for teardown/diagnostics, removes `pc386_presenter` and `pc386_snapshot` from DE25 `pc386` `486sx` in favor of a pure-black 720p60 CEA-861 timing generator + 3-slot `present_buffer` rotation, and keeps CPU HDMI active across TV surround and focused launcher overlays.

---

## Milestone 2: Compact Capture Formats (`FVI1` / `FV56`)

1. **DE25 `pc386` FPGA Writer (`sources/misteross/boards/de25nano/pc386/derive.py`, `fes_de25_pc386_standard.v`)**:
   - Extends `MENU_CONTROL(index=1)` to accept `arg=3` (claim scanout and enable `cpu_hdmi_compact_index8`), alongside `arg=1` (`FVC1`) and `arg=0` (release both); quiescing also clears both flags.
   - `MenuDisplayDriver::SetPresenterSuppressed(true)` requests `MENU_CONTROL(1, 3)` directly (`MENU_CONTROL(1, 0)` clears both flags).
   - When `compact_index8=1`, `index8_pal_ready=1`, and no `midframe_fallback` cooldown is active, `pc386_vga_scanout` writes 8-bit `dac_index` pixels packed 8 per 64-bit beat at `100` beats/`800` bytes per row (a **4×** capture bandwidth and F2SDRAM reduction vs `FVC1`), snapshots the frozen SOF 256-entry widened `BGRX8888` palette (`dac_snap`, mirrored in `dac_crc` for CRC32) to `slot_base + 0x1FF800` (beats `0x3ff00..0x3ff7f`, 1 KiB inside the tail page) before row 0, stamps `TRAILER+5` (`{fmt_magic, token}`) prior to active capture so `stripe`/`beam` readers know the slot format immediately, and commits `TRAILER+2` (`SIGNATURE`) with magic `0x31495646` (`FVI1`) and the IEEE CRC32 over the frozen-palette expanded pixels.
   - Any `dac_write` while a compact capture is active (`frame_open && !frame_end_pending`), any `dac_8bit != sof_dac_8bit` change, or any mid-frame blanking/unblanking transition (`capture_pixel && (b_black != sof_black)`) leaves the in-flight `FVI1` frame intact with its frozen SOF palette and bit-exact CRC32 (zero dropped frames, exact native cadence) and arms a 63-frame `FVC1` cooldown (`midframe_fallback`) during which `dac_snap`/`dac_crc` resync from `dac_cap` before cleanly returning to `FVI1`.
2. **Runtime & Native Reader (`sources/libmister-runtime/src/linux/cpu_hdmi.{hpp,cpp}`, `scripts/pc386_native_capture_reader.c`)**:
   - `CpuHdmiScaler`, `CpuHdmiBandHelper`, and `CpuHdmiWorker` dispatch `FVC1` (`BGRX8888`), `FVI1` (`INDEX8`), and `FV56` (`RGB565`, `1600` B/row) capture frames identically across `frame`, `stripe`, and `beam` modes, expanding compact rows into L1 `src_row_` (0-LSB bit-exact with `FVC1`) before entering the NEON horizontal scalers and CRT/overlay compositors, and preserving `last_frame_palette` for paused `overlay_only_refresh`.
   - `scripts/pc386_native_capture_reader.c` selects `FVC1` and `FVI1` slots uniformly, reads the 1 KiB palette at `trailer - 496` words (same mapped tail 4 KiB page), uses `800`-byte row stride for cache invalidation/grants/uncached `ldp` copies, and expands into pixels prior to CRC32 verification and network streaming. Width and height are masked to 10 bits so interlaced trailer flags in bits 10 and 11 do not inflate geometry.

---

## Milestone 3: Active-Box `crop_960` Scanout (`960x720`, `-25%` Scanout DDR Bandwidth)

1. **DE25 Scanout RTL & SDC (`fes_menu_reader.v`, `fes_menu_video.v`, `fes_de25_scanout.v`, `fes_de25_session_display.v`, `fes_de25_pc386_standard.v`, `pc386-clocks.sdc`)**:
   - `MENU_CONTROL(index=1)` bit 2 (`arg=5` without compact `FVI1`, `arg=7` with compact `FVI1`) sets `cpu_hdmi_crop_960` (2-FF synchronized across `machine_clk -> pixel_clk` into `crop_960_pixel = cpu_hdmi_crop_sync[1] && cpu_hdmi_owns_sync[1]`, intentionally not gated by `ui_active` so Frame 1 already fetches `960x720`).
   - `fes_menu_video` latches `pending_crop` on `submit_valid && submit_ready`, promotes `fetch_crop` at `DRAIN -> START` (`v == 720`), updates `current_crop` on `FETCH -> DISPLAY` at `frame_end`, gates `pixel_ready`, `raster_index`, `underflows`, and `first_fault_state` on `active_de = de && (!current_crop || (h >= 160 && h < 1120))`, and outputs black with opaque `alpha = 0xFF` on `pillarbox_de`.
   - `fes_menu_reader` latches `selected_crop <= crop_960` at `start` and fetches exact `172,800` 128-bit beats (`691,200` pixels = `2,764,800` bytes) instead of `230,400` beats (`3,686,400` bytes), keeping existing `fes.fabric.de25-scanout` 1.3 and kernel UAPI unchanged.
2. **Runtime State Machine & Packed Scaler (`sources/libmister-runtime/`)**:
   - Adds `Hardware::SetCpuHdmiScanoutCrop` / `MenuDisplay::SetScanoutCrop` (`MENU_CONTROL(1, 7)` for `crop_960=1`, `MENU_CONTROL(1, 3)` for `crop_960=0`), probing once cleanly with fallback to `1280x720` if an older bitstream or mock rejects crop.
   - `CpuHdmiScaler::ScaleBandEx` detects packed `dst_stride_words == 960` (`dst_x_offset = 0`), skipping all pillarbox writes; `FillCroppedBlack` clears `960x720` words when returning to black.
   - `CpuHdmiWorker` uses `crop_960=1` whenever `active_overlay == nullptr`, forces a double-buffered `Present` across `0 <-> 1` crop transitions (never in-place `beam` overwrite), and invalidates per-slot pillarbox versions when a slot held cropped data.

---

## Milestone 4 (PR B): DE25 486SX `pc386_presenter` Removal

1. **Scope**: Applies only to DE25 `pc386` `486sx` (`486dx`, `pcp5`, and DE10 `cores/fes-pc386/rtl/` remain unchanged).
2. **RTL, SDC & Signoff Changes**:
   - `sources/misteross/boards/de25nano/pc386/{derive.py,build.py,pc386-clocks.sdc,signoff_bases.py}` and `boards/de25nano/scanout/machine_findings.py` remove `pc386_presenter` and `pc386_snapshot` (`pixel_counts`) plus presenter/counts/pixel-reset CDCs for `486sx`, replacing them with a pure-black 720p60 CEA-861 timing generator and combinational 3-slot `present_buffer` rotation (`0 -> 2`, `1 -> 0`, `2 -> 1`), while setting `presenter_removed=true` in `build-inputs.json` and selecting `BASES_NO_PRESENTER` in signoff findings review.
   - `sources/FogCast/ui/tenfoot/cpu_hdmi.go` removes `"off"` from `cpuHdmiModeOptions` (`Beam` / `Stripe` / `Frame`; legacy `"off"` normalizes to `"beam"`), while Protocol 2 `cpu_hdmi_stop` stays intact across `protocol`, `targetclient`, `httpapi`, and `libmister-runtime` for teardown and diagnostics.
3. **Measured Sealed Quartus Pro 26.3 Results (`486sx`, `A5EB013BB23BE4SCS`, `26.3.0 Build 114`)**:
   - Baseline PR #164 (`4cbe8bdd8`, run `4cbe8bdd8e71-20261211T091626Z-k164-de25-sx-4cbe8bdd-9bf2f4`, `.fcore` `d8fd29e9...` `3,777,536` B, sha256 `721ff599ec29b0876520d2bc8333621742d95dc124b16f516ec719c83feca0c0`) vs PR B (`15998fdc95aa`, run `15998fdc95aa-20261211T094657Z-prb-486sx-no-presenter-bebaa5`, `.fcore` `59030b413b4d874603224fc9822b0ca9ee55bf2ef7a99aee4a64d063b516a3ab` `3,687,424` B, sha256 `38e86adcd15f50dc0d351864ccded6023ce0cf039fff3633b64dba61acc7a414`):
     - **ALMs**: `37,114 / 46,800 (79%)` -> `36,349 / 46,800 (78%)` (`-765 ALMs`)
     - **Dedicated logic registers**: `38,664` -> `37,331` (`-1,333`)
     - **Block memory bits**: `2,314,890 (32%)` -> `2,159,226 (29%)` (`-155,664 bits`)
     - **RAM Blocks (M20K)**: `198 / 358 (55%)` -> `190 / 358 (53%)` (`-8 M20K`)
     - **DSP Blocks**: `23 / 188 (12%)` -> `11 / 188 (6%)` (`-12 DSPs`, `-52%`)
     - **`fes_machine_pll|machine_pll_outclk0` (`120.51 MHz` target)**: Fmax `126.74 MHz` (setup `+0.206 ns`, hold `+0.002 ns`) -> `126.47 MHz` (setup `+0.389 ns`, hold `0.000 ns`)
     - **`fes_video_inst|video_clock|iopll_0_outclk0` (`74.25 MHz` target)**: Fmax `139.28 MHz` (setup `+0.261 ns`, hold `+0.004 ns`) -> `152.88 MHz` (`+13.60 MHz`, setup `+0.016 ns`, hold `+0.005 ns`)
     - **Timing & Signoff**: `TNS = 0.000` across all corners/clocks, `0` failed clocks, `0` SDC errors, `0` unreviewed signoff findings.

### Packed BGR888 capture experiment

The Dreamcast frame-export model writes `FV24` (magic `0x34325646`) for
packed BGR888 with 2,400 bytes per slot row. This is the three-byte native
pixel order, with row padding outside the published width. The presenter
reads an exact row into its local buffer, expands BGR to BGRX, and uses the
existing horizontal scaler and overlay path. The native AArch64 expansion
handles groups of 16 pixels with a scalar tail. The model also emits the
existing `FV56` and `FVC1` formats. It publishes only completed
frames or complete bobbed-field inputs, so its hardware interface does not
publish an in-progress stripe or guest raster beacon. This format is
covered by simulation and CPU presenter unit tests.

---

## Network Screenshot and Frame Streaming (Raw & Display)

To avoid gating non-scanout DE25 development and automated HIL on the single
physical HDMI capture card, the runtime, target agent, and FogCast host expose
read-only network frame capture and streaming endpoints:

1. **Runtime IPC (`libmister-runtime`)**:
   - `Runtime::CaptureFrame(FrameCaptureSource, CapturedFrame*)` accepts
     `auto`, `raw`, or `display`.
   - When `cpu_hdmi_active_`, `CpuHdmiWorker::QueueFrameCapture` coalesces
     concurrent waiters (cap 16) and serves either the unscaled, uncomposited
     capture buffer (`raw`: `FVC1`/`FV56`/`FVI1`/`FV24` with tear-free
     sequence+magic verification before and after row reads) or the presented
     display slot (`display`: `960x720` pillarboxed or `1280x720`). Static
     screens are served immediately from `last_frame` when its trailer sequence
     still matches. A `display` copy runs on its own ordinary thread, off the
     presenter's core; it starts over if the presenter begins rewriting the
     slot, and beam mode presents double-buffered while one is wanted.
   - When `fes.dreamcast` is active without CPU-HDMI, `auto`/`raw` fall back
     to `Hardware::QueueDreamcastFrame`.
   - When idle on `MENU`, `auto`/`display` capture the active `MENU` display
     slot via `Hardware::CaptureMenuFrame` (with `FES_DE25_DMA_POLL` bracketing);
     `raw` returns `unsupported_target`. The launcher's grant, begin and commit
     wait for a running capture instead of being refused, and go before the next
     one.
   - Daemon Protocol 2 operation `"capture_frame"` writes RGB24 bytes into a
     sealed `memfd` (`F_SEAL_WRITE | F_SEAL_GROW | F_SEAL_SHRINK | F_SEAL_SEAL`)
     transferred over `SCM_RIGHTS`, alongside `"frame_capture"` metadata.
     The `"capture"` error phase is accepted by `protocol_v2_validate.go`.
2. **Target Agent (`mister-agent`)**:
   - `GET /v1/display/frame?source=auto|raw|display&format=png|jpeg|raw&quality=N`
     (Bearer-authenticated, **no kit lease required**, no `Coordinator`
     transition lock). Returns `image/png` (`png.BestSpeed`), `image/jpeg`, or
     raw RGB24 `application/octet-stream` with `X-FES-Frame-*` headers.
   - `GET /v1/display/stream?source=auto|raw|display&format=mjpeg|raw&fps=N&quality=N`
     (Bearer-authenticated, **no kit lease required**, max 4 concurrent streams,
     per-frame `SetWriteDeadline(10s)` overriding `mister-agent`'s global
     `WriteTimeout`). Streams either `multipart/x-mixed-replace; boundary=fes-frame`
     JPEG frames or raw binary frames prefixed with a 32-byte little-endian
     `FESF` header (`magic[4]`, `width u16`, `height u16`, `pixel_format u8`,
     `source u8`, `reserved u16`, `sequence u32`, `mono_ns u64`,
     `payload_bytes u32`, `reserved2 u32`).
3. **FogCast Host & CLI**:
   - `GET /api/v1/session/frame?target=<name>&source=...&format=...&quality=...`
   - `GET /api/v1/session/stream?target=<name>&source=...&format=...&fps=...&quality=...`
   - `fogcast --api <origin> screenshot [--target NAME] [--source auto|raw|display] [--format png|jpeg|raw] [--quality N] [OUTPUT]`
     (`-` writes image bytes to stdout; `--json` emits captured frame metadata).
4. **Bare-Metal FesOS DE25 (`platform/embedded/fesos/`)**:
   - Mirrors the same wire contract on `agentapi`: Bearer-authenticated,
     no-kit-lease, non-`ReadOnly`-gated `GET /v1/display/frame` and
     `GET /v1/display/stream` (max 4 concurrent streams, per-frame
     `SetWriteDeadline(10s)`, `multipart/x-mixed-replace` or 32-byte LE `FESF`).
   - `cpuhdmi.Worker.CaptureFrame` coalesces up to 16 concurrent waiters via
     `kernels.ResolveCpuHdmiPointer`, serves unscaled/uncomposited `FVC1`/`FV56`/`FVI1`
     raw frames (tear-free trailer checks, static `last_frame` reuse) or
     presented `960x720`/`1280x720` display slots, and drains waiters cleanly on
     stop.
   - `nativefabric.ProgramService.CaptureFrame` routes active CPU-HDMI cores
     and PR-shell personas without taking `s.state.operation`, rejects active
     non-CPU-HDMI cores, and falls back to `shell.FrameCapture.CaptureWithMeta`
     on idle `MENU` (`raw` refused). `FESF` `mono_ns` is stamped at capture time
     from `monoclock.NowNS()` (`CNTPCT_EL0` / `runtime/goos.Nanotime`, immune to
     SNTP wall-clock steps).
   - `GET /v1/audio/stream?format=pcm|wav|raw|fesa` on FesOS `agentapi`
     mirrors Linux `mister-agent` (Bearer-authenticated, no kit lease, not
     `ReadOnly`-gated, independent 4-stream cap, per-chunk
     `SetWriteDeadline(10s)`), backed by `audiotap.Tap` reading `PCM1`
     (`0x01005000`, detached synchronously before HPS window release), the
     PR-shell `0x4143` capture FIFO (`prshell.Session.ReadAudioCapturePCM`,
     non-blocking `TryLock`), or timed 20 ms silence, with `FESA` `mono_ns`
     sharing `monoclock.NowNS()`. Live DE25 kit HIL remains pending.

4. **Network audio stream** (alongside the frame endpoints above):
   - Runtime Protocol 2 `"capture_audio"` copies every contiguous 48 kHz
     stereo `s16le` block after `after_seq` (one source, up to 1 s) from a
     bounded non-blocking tap (`AudioTap`: 1 s ring for any block size,
     drop-oldest, producer never waits), so a request slower than one
     5.33 ms `PCM1` block loses nothing. Live samples come from
     the pc386 native-capture `PCM1` ring at HPS window offset `0x01005000`
     when that ring is mapped; otherwise, when the DE25 persistent HDMI+PR
     shell exposes the `0x4143` stereo audio capture FIFO
     (`fes_pr_bridge.computer` offsets `0x28`/`0x2c`, `source=fpga_fifo`),
     `AudioTap` drains LRCLK-paced stereo samples non-blockingly (clearing
     stale samples on attach); otherwise the tap emits timed 20 ms silence
     so a host can keep A/V clocks moving. PCM1 blocks are accepted only
     after publication fences and a matching payload CRC. Core stop or
     replace unmaps the tap before the HPS window is revoked. Slow or
     disconnected HTTP clients skip dropped history and never stall playback.
   - `GET /v1/audio/stream?format=pcm|wav|raw|fesa` (Bearer-authenticated,
     **no kit lease required**, max 4 concurrent audio streams, per-chunk
     `SetWriteDeadline(10s)`). Default `pcm` and `raw` are headerless
     `s16le` stereo at 48 kHz. `wav` writes a streaming 44-byte PCM WAV
     header (`data` size `0xffffffff`) then the same samples. `fesa`
     prefixes each chunk with a 32-byte little-endian header (`magic[4]`,
     `version u8`, `format u8`, `channels u8`, `reserved u8`,
     `sample_rate u32`, `sequence u32`, `mono_ns u64`, `payload_bytes u32`,
     `first_sequence u32`). `first_sequence` and `sequence` are the first
     and last tap blocks in the payload, and `mono_ns` is the first
     block's. A payload whose `first_sequence` is not the previous
     `sequence + 1` follows lost samples; the tap also skips a number when
     it falls behind the FPGA ring. `first_sequence` 0 means not reported
     (FesOS, one block per payload). The headerless formats and `wav` cannot
     mark a gap. Both `FESF` and `FESA` carry capture-time
     `CLOCK_MONOTONIC` nanoseconds (`monotonic_ns` from runtime
     `capture_frame`/`capture_audio`, falling back to `CLOCK_MONOTONIC`
     when unset) so a host muxer can align video and audio without NTP or
     HTTP-send jitter.
   - Idle / no live PCM: the stream stays open and emits timed silence
     chunks (`source=silence`) rather than failing, so muxing with
     `/v1/display/stream` continues while MENU is idle. Capture fails with
     a JSON error only when the runtime is not healthy.
   - FogCast host proxy: `GET /api/v1/session/audio/stream?target=<name>&format=...`
   - Example synced record (replace host, token, and target). MJPEG plus
     WAV are the ffmpeg-friendly pair; `fesa`/`FESF` are for capture tools
     that need sequence and `mono_ns`:

```
ffmpeg \
  -headers "Authorization: Bearer $TOKEN" \
  -f mpjpeg -i "http://KIT:PORT/v1/display/stream?format=mjpeg&fps=15" \
  -headers "Authorization: Bearer $TOKEN" \
  -f wav -i "http://KIT:PORT/v1/audio/stream?format=wav" \
  -c:v libx264 -c:a aac -shortest capture.mkv
```

Physical HDMI capture remains required for scanout timing/scaling checks,
`fes.menu` / `fes.ramtest` scanout verification, and HDMI audio checks
that need the analog/HDMI sink itself. Network audio lets a kit without
HDMI capture hardware still record the runtime PCM tap.
In DE25 HIL, all CPU-HDMI cores default to network video and audio capture
across all dynamically discovered DE25 kits (`fes.menu` and `fes.ramtest`
remain on HDMI capture on J8G unless `DE25_CAPTURE_MODE=network` is set):
`fes.pc386` (`486sx`/`486dx`) and `fes.pcp5` qualify Quake audio from the
hardware `fes.capture.pc386-native` (`PCM1`) ring, `de25_conformance.py`
consumes `/api/v1/session/audio/stream?format=wav` via `--audio-url`, and
`verify_fesos_2b.py` supports `--audio-mode auto|hdmi|network` against
`/v1/audio/stream?format=wav`.
