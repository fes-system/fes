# DE25-Nano Three-Tier Video Architecture and Minimal Scanout

On the DE25-Nano (`Agilex 5 A5EB013BB23BE4SCS`), HDMI display output uses a dedicated CPU-composited 720p60 framebuffer scanout contract (`fes.fabric.video.de25-scanout` 1.3) rather than duplicating FPGA scalers, scanline filters, TV surrounds, or OSD blending planes across cores. For every option except the rarely used custom escape hatch, the FPGA fabric produces only raw core frames (plus audio/input/state) while the HPS ARM CPUs handle scaling, CRT effects, TV surround art, and launcher/hardware-room overlays (see [cpu-hdmi-capture-path.md](cpu-hdmi-capture-path.md)). Which HDMI+PR personas build today, how switching works, and that current PR-shell personas still present through the FPGA video mux, are in [DE25 PR-shell personas](../de25-pr-shell-personas.md).

## The Three Video Options

| Option | Bitstream model | FPGA video hardware | Who owns scaling, CRT effects, surround, OSD | Intended scope |
| --- | --- | --- | --- | --- |
| **1. Persistent HDMI + PR shell** | Static HPS + HDMI base (`hdmi_pr_shell`) stays live across core loads; cores load into the Partial Reconfiguration region (`slot_inst`) | Static `fes_de25_min_scanout` + `fes_de25_scanout_board`; PR core writes frames into the 8 MiB two-slot DDR window | HPS ARM CPU (libmister-runtime / FogCast / `de25_dma`) | Default for every core that fits inside the PR region (`fes.zx81`, `fes.pc386` `486sx`, etc.) |
| **2. Built-in minimal scanout** | Standalone full-chip bitstream built around the core | Identical `fes_de25_min_scanout` + `fes_de25_scanout_board` embedded in the full-chip peripheral subsystem | HPS ARM CPU (same kernel DMA + userspace presenter/OSD path as Option 1) | Cores that exceed the PR region footprint (for example Dreamcast or large SoC cores) |
| **3. Optional custom video** | Standalone full-chip bitstream | Core drives ADV7513 (`HDMI_TX_*`) directly | Core-specific | Rarely used escape hatch only when CPU-composited 720p60 scanout cannot satisfy hard raster/timing requirements |

Options 1 and 2 share the exact same scanout CSR ABI (`0x00..0x7C`), kernel SMMU DMA driver contract (`fes.fabric.de25-scanout` 1.3), and CPU presentation pipeline. Selecting between Option 1 and Option 2 depends only on whether a core fits inside the PR partition — never on separate host/runtime display stacks.

## Minimal Dual-Clock Scanout (`fes_de25_min_scanout`)

Standard DE25 scanout instantiated `fes_de25_scanout` on `pixel_clk` (74.25 MHz) behind Qsys Avalon clock-crossing bridges (`fes_ctrl_cdc` for CSR access and `fes_mem_cdc` + `fes_mem_cdc_s0_agent_rsp_fifo` for 128-bit F2SDRAM burst reads). Together, the endpoint and its two Qsys CDC bridges consumed `2,392.6` ALMs and `17.0` M20Ks.

[`fes_de25_min_scanout.v`](../../sources/misteross/boards/de25nano/scanout/fes_de25_min_scanout.v) eliminates both Qsys CDC bridges by splitting domains directly at the M20K pixel FIFO:

1. **`clk_sys` (100 MHz `periph_clk`) owns the CSR slave (`avs`), frame state machine, and 128-bit F2SDRAM burst reader (`avm`)**, connecting directly to `pb_cpu_0` (via `fes_de25_scanout_guard`) and `subsys_hps.f2sdram_adapter_axi4_sub` (`integrate_min.tcl`).
2. **Inferred dual-clock M20K FIFO (`fifo_mem`, 512 × 128 bits)** absorbs returning DDR beats on `clk_sys` (`wr_bin_sys` / `wr_gray_sys`) and feeds a 2-stage FWFT pixel unpacker on `pixel_clk` (`rd_bin_pix` / `rd_gray_pix`).
3. **`pixel_clk` (74.25 MHz) owns only the CEA-861 720p60 / 720p50 timing generator (rate picked by the scanout's output-mode command, taken at a frame boundary), `crop_960` pillarbox gating, beacon toggles (`hdmi_vsync_toggle`, `hdmi_line16_toggle`), and small Gray-pointer / toggle-handshake CDC registers** constrained in [`clocks_min.sdc`](../../sources/misteross/boards/de25nano/scanout/clocks_min.sdc).

Separately, [`fes_de25_pr_core_bridge_hw.tcl`](../../sources/misteross/boards/de25nano/hdmi_pr_shell/fes_de25_pr_core_bridge_hw.tcl) capped the PR core window AXI/Avalon write master `maximumPendingWriteTransactions` from `255` down to `16` so Qsys stops sizing `subsys_hps_f2sdram_adapter_axi4_sub_agent|write_rsp_fifo` at 255 deep (`991.4` ALMs / `2,110` FFs in `pr_base_b2.fit.rpt`).

## Measured Quartus Pro 26.3 Results

All measurements below were captured on Agilex 5 (`A5EB013BB23BE4SCS`) with Quartus Prime Pro `26.3.0 Build 114 SC Pro Edition`:

- **Baseline standard scanout + CDC**: from PR `#242` static PR base fit (`pr_base_b2.fit.rpt`).
- **Minimal scanout (`fes_de25_min_scanout`)**: from commit `24a1889d8` diagnostic HPS-first Linux-DMA build (`--minimal-scanout`) compiled via `quartus_jobs.py remote` (`chip-30x0-ai-dev`, `golden_top.fit.rpt` and `golden_top.sta.rpt`).

### Scanout & CDC Resource Comparison

| Component | Standard (`fes_de25_scanout` + CDC, `pr_base_b2`) | Minimal (`fes_de25_min_scanout`, `golden_top`) | Delta |
| --- | ---: | ---: | ---: |
| `fes_scanout` ALMs (Regs) | `1,225.7` ALMs | `1,088.7` ALMs (`1,592` regs) | `-137.0` ALMs (`-11.2%`) |
| `fes_scanout` M20Ks | `10.0` M20Ks | `3.0` M20Ks (`0.0` ALM mem) | `-7.0` M20Ks |
| `fes_mem_cdc` | `129.9` ALMs, `4.0` M20Ks | Removed (`0`) | `-129.9` ALMs, `-4.0` M20Ks |
| `fes_mem_cdc_s0_agent_rsp_fifo` | `981.9` ALMs | Removed (`0`) | `-981.9` ALMs |
| `fes_ctrl_cdc` | `55.1` ALMs, `3.0` M20Ks | Removed (`0`) | `-55.1` ALMs, `-3.0` M20Ks |
| **Total scanout + CDC** | **`2,392.6` ALMs, `17.0` M20Ks, `0` DSPs** | **`1,088.7` ALMs, `3.0` M20Ks, `0` DSPs** | **`-1,303.9` ALMs (`-54.5%`), `-14.0` M20Ks (`-82.4%`)** |

*Note:* Quartus Pro inferred `fifo_mem_rtl_0` using `3.0` M20Ks (`0.0` ALM memory) because the top byte lane per 32-bit `BGRX8888` pixel (`[31:24]`, padding `X`) has no consumer on the 24-bit RGB output, leaving `96` active bits × `512` words packed into 3 M20K blocks.

Other measured blocks in the `--minimal-scanout` `golden_top.fit.rpt` build:

- `fes_scanout_guard`: `104.3` ALMs, `149` regs, `0` M20Ks
- `fes_video_inst` (`fes_de25_scanout_board` + ADV7513 I2C + `sys_pll`): `94.2` ALMs, `169` regs, `0` M20Ks
- `soc_inst|subsys_periph`: `1,435.6` ALMs, `2,206` regs, `3.0` M20Ks
- `soc_inst|mm_interconnect_0` (F2SDRAM interconnect): `421.4` ALMs, `1,028` regs, `0` M20Ks

In the static PR shell baseline (`pr_base_b2.fit.rpt`), `subsys_hps_f2sdram_adapter_axi4_sub_agent|write_rsp_fifo` consumed `991.4` ALMs (`2,110` FFs) vs `97.2` ALMs for `read_rsp_fifo`. After switching Option 1 onto `fes_de25_min_scanout` (`WRITE_ACCEPTANCE_CAPABILITY = 16` was already set in `altera_merlin_axi_slave_ni`, so Qsys retains wide AXI write-response metadata in `write_rsp_fifo` at `982.1` ALMs), `pr_base_b2.fit.rpt` measures `5,168 / 46,800 ALMs (11%)`, `57,344 / 7,331,840` block memory bits (`< 1%`), `4 / 358` RAM blocks (`1%`, `3.0` M20Ks in `fes_scanout` and `1.0` in `slot_inst`), `0 / 188` DSPs, and `0` critical warnings; `fes_scanout` drops to `1,121.2` ALMs and `3.0` M20Ks with `0` `fes_ctrl_cdc`/`fes_mem_cdc`, and all 6 Option 1 revisions (`pr_base_b2`, `idle`, `zx81`, `486sx`, `pong`, `riscv`) close Quartus Pro 26.3 timing (`0` failing endpoints, `0.000` TNS, `0` unconstrained clocks).

### Timing Closure (`golden_top.sta.rpt`)

All 4 Quartus Pro timing corners (`Slow fix4 100C`, `Slow fix4 0C`, `Slow fix4a 0C`, `Fast fix4 0C`) closed with **`0` failing endpoints, `0.000` TNS, and `0` unconstrained clocks**:

| Check | Worst Slack | Failing / TNS | Notes |
| --- | ---: | ---: | --- |
| Setup (`HDMI_TX_CLK`) | `+0.968 ns` | `0 / 0.000` | External ADV7513 bus |
| Setup (`pll_inst\|iopll_0_outclk0`, `clk_sys` 100 MHz) | `+3.122 ns` | `0 / 0.000` | CSR + F2SDRAM DMA + M20K write side |
| Setup (`fes_video_inst\|video_clock\|iopll_0_outclk0`, `pixel_clk` 74.25 MHz) | `+3.501 ns` | `0 / 0.000` | Raster + M20K read side + board visibility |
| Setup (`adv7513_config`) | `+16.538 ns` | `0 / 0.000` | I2C config clock |
| Hold (all 7 clocks) | `>= 0.000 ns` | `0 / 0.000` | All domains non-negative |
| Recovery (all clocks) | `+7.522 ns` | `0 / 0.000` | Reset synchronizer trees |
| Removal (all clocks) | `+0.041 ns` | `0 / 0.000` | Fast 0C corner |
| Minimum Pulse Width | `+0.220 ns` | `0 / 0.000` | EMIF + PLL + fabric clocks |
| CDC Max Skew (`clocks_min.sdc`) | `+7.438 ns .. +7.995 ns` | `0` | Gray pointers `0.400..0.562 ns`; held bundle `1.505 ns` |
| CDC Net Delay (`clocks_min.sdc`) | `+5.054 ns .. +7.269 ns` | `0` | Gray pointers `0.731..0.834 ns`; held bundles `3.560..4.446 ns` |

## Rollout Plan

1. **Step 1 (PR 1, `#308`)**: Land opt-in `fes_de25_min_scanout` (`scanout/build.py --minimal-scanout`, `integrate_min.tcl`, `clocks_min.sdc`), async `100 MHz <-> 74.25 MHz` Verilator suite, Quartus Pro 26.3 fit + STA verification, PR bridge `maximumPendingWriteTransactions 255 -> 16`, and this architecture spec.
2. **Step 2 (PR 2, `#318`)**: Wire Option 1 (`sources/misteross/boards/de25nano/hdmi_pr_shell`) static base onto `fes_de25_min_scanout`, re-measure the full 6-revision Quartus Pro 26.3 build (`pr_base_b2`: `5,168 / 46,800` ALMs `11%`, `3.0` static M20Ks in `fes_scanout`, `write_rsp_fifo` `982.1` ALMs, all 6 revisions closing timing), and run DE25 CBL HDMI HIL on the rebuilt PR base.
3. **Step 3a (Dreamcast Option 2, `#322`)**: Add `--minimal-scanout` (`MANAGED_MINIMAL_SCANOUT=1`) to `dreamcast/managed.py`, with `scanout/shared_resets.py` preserving only the two `fes_gdrom_cdc` 100 MHz reset delays when `minimal_scanout=True`. Verified in a real Quartus Pro 26.3 fit (`c9f4d827c`, `--seed 4 --gdrom --live-video --native-aica --aica-sdram --minimal-scanout`, `all_reported_timing_pass: true`, `0.000` TNS, `0` unconstrained clocks):
   - Whole chip: `43,106 / 46,800` ALMs (`92%`), `4,534 / 4,680` LABs (`97%`), `99 / 358` M20Ks (`28%`, `961,592` block memory bits), `45 / 188` DSPs (`24%`).
   - `fes_scanout`: `1,024.8` ALMs, `1,547` regs, `3.0` M20Ks (`0` `fes_ctrl_cdc`/`fes_mem_cdc`), `fes_scanout_guard`: `85.5` ALMs, `fes_gdrom_cdc`: `53.1` ALMs / `3.0` M20Ks, `subsys_periph` total: `1,437.0` ALMs / `6.0` M20Ks.
   - Clocks: SH-4 (`200 MHz`) Setup `+0.281 ns` / Hold `+0.019 ns`, Holly (`100 MHz`) Setup `+0.556 ns` / Hold `0.000 ns`, `DRAM_CLK` (`50 MHz`) Setup `+5.651 ns` / Hold `+6.564 ns`, `clk_sys` (`100 MHz`) Setup `+3.118 ns` / Hold `0.000 ns`, `pixel_clk` (`74.25 MHz`) Setup `+3.154 ns` / Hold `+0.055 ns`, `HDMI_TX_CLK` Setup `+0.817 ns` / Hold `+6.107 ns`, `clocks_min.sdc` `set_max_skew >= +7.041 ns` and `set_net_delay >= +4.679 ns`.
4. **Step 3b (`fes.pc386` / `fes.pcp5` Option 2, `#325`)**: Move standalone `fes.pc386` (`486sx`, `486dx`) and `fes.pcp5` onto `fes_de25_min_scanout` + `fes_de25_min_session_display` on `clk_sys` with `win` `maximumPendingWriteTransactions` capped to `16` (replacing the `clk_scanout` compositor and `fes_ctrl_cdc`/`fes_mem_cdc` Qsys bridges).
5. **Step 3c (`fes.menu`, `#336`)**: Move the standalone DE25 menu package producer (`boards/de25nano/producers/build_menu_package.py`) onto `fes_de25_min_scanout`:
   - Scope `clocks_min.sdc` clear cuts strictly to `rst_controller_001` so same-clock `clk_sys` reset controllers stay timed (`RES-50101` / `RDC-50003` on `pll_inst|iopll_0_outclk0` eliminated).
   - Register `arm_crop_sys` synchronously in `fes_de25_min_scanout.v` (`always @(posedge clk_sys)`) so standalone `fes.menu` (`crop_960 = 0`) never triggers `RES-50010`, and split `scanout_release` from `first_lock_seen` via `output_reset.separate_scanout_reset` (`menu_scanout_reset = first-lock-split-v1`) so `first_lock_seen` never drives both async reset and clock enable (`LNT-30010`).
   - Admit the 8 reviewed dual-clock minimal-scanout CDC crossings (`CDC-50001` ×2 held frame-status flags, `CDC-50008` ×2 Gray pointers, `CDC-50102` ×4 held buses) via source-bound [`min_scanout_findings.py`](../../sources/misteross/boards/de25nano/scanout/min_scanout_findings.py) (`de25-reviewed-minimal-scanout-cdc-v1`), verify zero unreviewed signoff findings in Quartus Pro 26.3 (`2,945 / 46,800` ALMs `6%`, `3` M20Ks `< 1%`, `all_reported_timing_pass: true`), and run exact-head DE25 CBL (`TRWU8CBL`) HDMI HIL.
   - Standalone `fes.spectrum` (`#354`) and `fes.c64` (`#363`) also moved onto `fes_de25_min_scanout` + `fes_de25_min_session_display` + `fes_de25_raw_capture.v` (`FV56`/`FVI1` CPU-HDMI capture).
6. **Step 3d (`fes.pcxt-dos`, `#365`)**: Move standalone `fes.pcxt-dos` (`xt`) onto `fes_de25_min_scanout` + `fes_de25_min_session_display` and dynamic-geometry `FVI1` CPU-HDMI raw-frame capture (`fes_de25_raw_capture_dyn` + `fes_de25_hps_window_capture` + `fes_de25_hps_window_control`):
   - `derive.strip_unused_video` removes `pcxt_video_output` inside `pcxt_system_de25.sv` without modifying DE10 `cores/fes-pcxt/` sources or `design-v2` identity, eliminating the legacy framebuffer PRAMs (`pcxt_video_dynamic`, `coleco_video_dpram`), direct video path, `fes_ctrl_cdc`, and `fes_mem_cdc`.
   - `fes_de25_raw_capture_dyn.v` latches per-frame geometry and mode/tint metadata at SOF so PC/XT mode transitions (CGA `640x200` IBM RGBI with brown correction, MDA `720x350`, Hercules `720x348` White/Green P39/Amber P3) emit exact-dimension `FVI1` frames and palettes into the 3-slot HPS DDR capture window.
   - Signoff CDC/FLP findings are bound via [`pcxt/signoff_bases.py`](https://github.com/fes-system/fes-pc/blob/main/boards/de25nano/pcxt/signoff_bases.py) against `pcxt-clocks.sdc` and `clocks_min.sdc`.
7. **Step 3e (`fes.atari-st`, `#379`)**: Move standalone `fes.atari-st` (`520st`) onto `fes_de25_min_scanout` + `fes_de25_min_session_display` and dynamic-geometry `FV56` (`RGB565`) CPU-HDMI raw-frame capture (`fes_de25_raw_capture_dyn` + `fes_de25_hps_window_capture` + `fes_de25_hps_window_control`):
   - `derive.retarget_native_low_stream` strips the 3-bank M10K/M20K frame store and `st_native_border` inside `st_native_low_video_de25.sv` (without modifying `cores/fes-atari-st/`), streaming Low-res `416x276` (PAL) / `416x255` (NTSC) pixels in `clk_sys` (`52.222 MHz`).
   - `fes_st_med_high_capture.v` emits Medium (`640x200` 4-colour) and High (`640x400` monochrome) `FV56` frames in `clk_sys`, eliminating `st_video_adapter`, `st_video`, `fes_video_part_direct`, `fes_ctrl_cdc`, and `fes_mem_cdc`.
   - Signoff CDC/FLP findings are bound via [`atari-st/signoff_bases.py`](https://github.com/fes-system/fes-atari-st/blob/main/boards/de25nano/atari-st/signoff_bases.py) against `atari-st-clocks.sdc` and `clocks_min.sdc`.
8. **Step 3f (`fes.zx81` family: `fes.zx81`, `fes.zx80`, `fes.ts1000`, `fes.ts1500`, `#392`)**: Move standalone DE25 ZX81-family packages (`min_build.py` + `fes_de25_zx81_min_standard`) onto `fes_de25_min_scanout` + `fes_de25_min_session_display` and monochrome `FVI1` (`INDEX8`, `328x270`, 2-entry white/black palette, `STRIDE_WORDS = 50`, `PALETTE_WORDS = 4`) CPU-HDMI raw-frame capture (`fes_zx81_raw_capture` + `fes_de25_raw_capture_dyn` + `fes_de25_hps_window_capture` + `fes_de25_hps_window_control`) on `clk_sys`:
   - `zx81-hps/build.py`, `fes_de25_zx81_standard.v`, `standard-clocks.sdc`, `scanout/build.py`, and all `link-proof/zx81-standard/reviewed-inputs.json` assets remain untouched so the static-expansion reference stays unchanged; `build_zx81_static_package.py` continues selecting `static_expansion=True`.
   - `fes_zx81_raw_capture.v` emits `21`-beat rows across `328x270` directly from the 6.5 MHz ULA raster (padding NTSC 254-line frames with white paper to `270` lines and skipping empty FAST-mode vblanks), eliminating `zx81_video_720p` (`270 x 512` `M10K`/`M20K` framebuffer), `fes_menu_reader`, `fes_menu_video`, `fes_ctrl_cdc`, and `fes_mem_cdc`.
   - `output_reset.separate_scanout_reset` (`standard_scanout_reset = first-lock-split-v1`) keeps `first_lock_seen` off reset duty (`LNT-30010`), and [`min_scanout_findings.py`](../../sources/misteross/boards/de25nano/scanout/min_scanout_findings.py) binds `STANDARD_BASE` (`display|memory`) and `standard-min-clocks.sdc`. Verified in Quartus Pro 26.3 (`7,147 / 46,800` ALMs `15%`, `28 / 358` RAM blocks `8%`, `all_reported_timing_pass: true`) and exact-head DE25 J8G (`TRWU8J8G`) HDMI HIL.
9. **Step 3g (`fes_de25_raw_capture.v` backport, `#397`)**: Landed — backported pure synchronous dual-port `M20K, no_rw_check` `line_buf`, aborted-frame slot invalidation (clearing `0x0001FFFD` and `0x0001FFFE[127:64]` while preserving slot-0 RAST beacon), unstarted-SOF queued-line discard, and `eof_busy` / `line_drain_valid` EOF drain protection from `fes_de25_raw_capture_dyn.v` into `fes_de25_raw_capture.v`. Verified via Verilator `raw-capture` Tests 1–8 (`spectrum --model 48` and `c64` benches pass; shared RTL under D12).
10. **Step 3h+ (remaining follow-up)**: Migrate the remaining legacy-scanout DE25 boards (`ramtest/managed`, `clktest`, `mister_shell`) onto `fes_de25_min_scanout` while keeping the static-expansion reference assets pinned by `link-proof/zx81-standard/reviewed-inputs.json` intact, remove unreferenced legacy scanout/menu-plane files, and expand Option 1 `hdmi_pr_shell` personas (`fes.spectrum` 48K landed in `#367`; C64 PAL in `#389`; `fes.pcxt-dos` / `fes.atari-st` candidates). Any other standalone packages pick up shared-RTL updates at their next rebuild under [shared RTL / D12 rules](../nightly-qualification.md#when-a-core-is-rebuilt).
