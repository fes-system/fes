# x87 `FMUL`/`FADD` Latency, Overlap & Narrow-24 Sweep (2026-12-22)

Resolves [#152](https://github.com/fes-system/fes/issues/152) (sub-issue of [#155](https://github.com/fes-system/fes/issues/155)). **Strictly a measurement study: zero RTL, firmware, or simulator changes are committed in this PR.** All logs, traces, CPU profiles, unit/TestFloat logs, Quartus Pro 26.3 pricing reports, sweep scripts, and exact uncommitted harness patches are archived on Wizball — see [ARCHIVE.md](ARCHIVE.md) (`sha256=5c7d766df9f9b46d00f08fdc2715407e2cc07c67e0b850f4cdd3a8fc09062133`, 133 files, 20,222,748 bytes). No copyrighted game binaries, disk images, ROMs, or screenshots are committed or archived.

## 1. Executive Conclusion & Architecture Recommendation

1. **`origin/main` (`fes_i486dx_x87.sv`, `A1`) already won `-22.46%` (`1.290×`) over the legacy Nov 27 baseline (`fes_i386_x87.sv`, `A0`)** on Quake `demo1` (`5.9803` vs `7.7123 M clk/f`, `other_wait` down from `47.98%` to `32.93%`). This explains the live DE25 `486DX` improvement recorded in [#153](https://github.com/fes-system/fes/issues/153) (`8.23 M clk/f` vs Dec 2's `9.33 M clk/f`).
2. **`II=1` overlap + 16-physical-register renaming beats raw latency reduction alone:** `A10_ovl_9_9_ren` (`9/9` clk with `II=1` overlap) achieves **`-9.32%`**, beating `A9_both_5_3_seq` (`5/3` clk sequential, **`-7.99%`**) despite nearly double the per-op latency.
3. **Recommended x87 target is `II=1` overlap + `FXCH` rename + `5/3` latency (`A11_ovl_5_3_ren`):**
   - Quake `demo1` `2..12` post-warmup: **`-12.65%`** (`5.9803 → 5.2238 M clk/f`).
   - Quake `demo1` 50-frame invariance (`2..52`): **`-14.17%` (`1.1651×`)** (`5.0940 → 4.3723 M clk/f`, `qframe_0052.ppm` **`0 / 128,000`** differing pixels).
   - Pushing further from `5/3` to `3/3` (`A13_ovl_3_3_ren`) yields only **`+0.60 pp`** (`-13.25%` vs `-12.65%`).
   - **`FXCH` tag rename is 2× more valuable under overlap:** disabling it costs **`+1.18%`** sequentially (`A2` vs `A1`), vs **`+2.36%`** under overlap (`A12` vs `A11`, where `ovl_raw_stall` jumps **8.75×** from `204,708` to `1,791,204` cycles).
4. **Even aggressive x87 overlap does NOT alone close the gap to 20 FPS / `pcp5` / `z86`:**
   - Normalized onto [#153](../2026-12-21-pc-cores-benchmark-scoreboard/summary.md)'s full-969-frame live DE25 `486DX` baseline (`8.23 M clk/f`, `13.6` FPS @ `111.905 MHz`):
     - `A11_ovl_5_3_ren` projects to **`7.06 – 7.19 M clk/f` (`15.6 – 15.8` FPS)**
     - `A13_ovl_3_3_ren` / `A14_narrow24_hyb` project to **`~7.01 – 7.14 M clk/f` (`~15.7 – 16.0` FPS)**
     - Target 20 FPS @ `111.905 MHz` is **`5.60 M clk/f`**; DE25 `pcp5` is **`4.36 M clk/f`**; `z86 FULL` is **`3.91 M clk/f`**.
   - After `A11` cuts `other_wait` from `33.49%` to `22.53%` (`2..52`), the remaining budget is dominated by integer issue (`issue_first` **`42.39%`**), L1D stalls (`frz_l1d` **`22.66%`**), and non-`FMUL`/`FADD` `other_wait` (**`22.53%`** — `FDIV`/`FSQRT`/`FISTP`/`FCOM`/`FNSTSW`/drain). Reaching `5.60 M clk/f` requires addressing L1D latency/bandwidth and integer/remaining-x87 stalls alongside `II=1` overlap.
5. **Bit-exact narrow-24 `FMUL` is an easy area/DSP win:** Checking `a[39:0]==0 && b[39:0]==0` and running a 1-DSP `24×24→48` fast path (with 10-cycle iterative fallback) passes **18,337/18,337** unit checks and all **3,356,352 Berkeley TestFloat Level-1 `extF80` vectors (84 configs, 0 failures)**, fits in **`445 / 46,800 ALMs (<1%)`, `630` regs, `1 / 188 DSP (<1%)`, `0 M20Ks`, `125.49 MHz` Fmax** on Agilex-5 (`>111.905 MHz` DE25 `486DX` clock), hits on **`99.83%–99.87%`** of Quake `demo1` `FMUL`s and **`75.97%`** of Screamer `FMUL`s (even under PC=64!), and costs only **`+0.03%`** on Quake (`A14` vs `A13`) and **`-0.02%`** on Screamer (`A14` vs `A11`) while saving **8 of 9 DSPs**.
6. **Screamer (`1.95s–2.20s`, live 3D intro) is I/O + L1D bound, not x87 bound:** `frz_io + io_serial = 22.69%`, `frz_l1d = 13.61%`, `other_wait = 9.31%` (`A1`). Going all the way from legacy `A0` (`13/13`) to `A11` (`5/3`, `II=1`, ren=1) yields only **`+2.09%`** retired instructions (`8,744,417 → 8,926,567`).

## 2. Native Latency Micro-Benchmark (`lat_bench.cpp`, Verilator)

Measured verbatim from `logs/lat_bench_all.txt` (`wb->busy0` cycles):

| Model | `FMUL` (`m32`/`ST0,1`/`P`) | `FMUL` `DC` (`ST1,0`) | `FADD` / `FSUB` / `FSUBR` | `FLD m32` | `FXCH ST1` | 4-op Seq (`FMUL+FXCH+FLD+FADD`) | 4× Indep `FMUL` via `FXCH` |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Legacy `fes_i386_x87` (Nov 27) | `13` | `13` | `13` | `5` | `6` | `57` | — |
| `origin/main` `fes_i486dx_x87` (`Q=4`) | `10` | `11` | `10` | `2` | `1` | `25` | `45` |
| `m2_9_9` (seq forced 9/9) | `9` | `9` | `9` | `2` | `1` | `23` | `41` |
| `m2_5_5` (seq forced 5/5) | `5` | `5` | `5` | `2` | `1` | `15` | `25` |
| `m2_3_3` (seq forced 3/3) | `3` | `3` | `3` | `2` | `1` | `13` | `18` |
| `m3_9_9_ren1` (`II=1`, ren=1) | `9` | `9` | `9` | `1` | `1` | `17` | `22` |
| `m3_5_3_ren1` (`II=1`, ren=1) | `5` | `5` | `3` | `1` | `1` | `11` | `18` |
| `m3_5_3_ren0` (`II=1`, ren=0) | `5` | `5` | `3` | `1` | `2` | `16` | `31` |

Every parameterized sweep configuration (`m2_9_9`, `m2_5_5`, `m2_3_3`, `m3_9_9_ren1`, `m3_5_3_ren1`, `m3_5_3_ren0`, `m3_3_3_ren1`, `m3_n24_hyb`) passed **18,337 / 18,337** x87 unit checks (**146,696 / 146,696**, 0 failures).

## 3. Quake 1.06 `demo1` Full 15-Arm RTL Sweep (`bench.img`, `MODE0.CFG`)

All 15 arms ran on unmodified `QUAKE.EXE` (`sha256=7cdb2441…`) handing over at exact timedemo frame gate `EIP=0x3ab3` (`cycle=100,980,820`, `cr0=e0000011`, `cpl=3`, `cw=037f` around `_Host_Frame`, switching to PC=24 inside `R_RenderView`). **Every single arm finished with `rc=0`, `oracle_steps=0` (zero unimplemented stops), and `msgs=12`.**

Post-warmup window `2..12` (skipping cold handover frame `1→2`) plus `6..12`. Normalized live projections scale DE25 `486DX`'s `8.23 M clk/f` (`13.6` FPS, [#153](../2026-12-21-pc-cores-benchmark-scoreboard/summary.md)) by each arm's `mclk / A1_mclk` ratio. (Raw opening-window `A1` `5.98 M clk/f` is lower than full-969-frame live `8.23 M clk/f` because the opening scene is lighter and the sim DDR model omits pixel-clock port-2 contention.)

| Arm | Config | `M clk/f` (`2..12`) | `M clk/f` (`6..12`) | Δ vs `A1` | Norm. DE25 `M clk/f` (FPS) | `other_wait` | `frz_l1d` | `n24` hit % | `ovl (iss / raw / drain)` |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| `A0_legacy_13` | Legacy `13/13`, FLD=5, FXCH=6 | `7.7123` | `7.4809` | `+28.96%` | `10.614 (10.54)` | `47.98%` | `15.80%` | — | — |
| `A2_main_no_fxch` | `10/10`, FXCH rename OFF | `6.0510` | `5.8703` | `+1.18%` | `8.327 (13.44)` | `33.66%` | `20.05%` | `99.87%` | — |
| **`A1_main_baseline`** | **`origin/main` `10/10`, ren=1** | **`5.9803`** | **`5.8004`** | **`0.00%`** | **`8.230 (13.60)`** | **`32.93%`** | **`20.26%`** | **`99.87%`** | — |
| `A6_fadd_9` | `10/9` seq | `5.9090` | `5.7260` | `-1.19%` | `8.132 (13.76)` | `32.07%` | `20.53%` | `99.83%` | — |
| `A3_fmul_9` | `9/10` seq | `5.8954` | `5.7132` | `-1.42%` | `8.113 (13.79)` | `31.95%` | `20.56%` | `99.83%` | — |
| `A7_fadd_5` | `10/5` seq | `5.7817` | `5.5984` | `-3.32%` | `7.957 (14.06)` | `30.51%` | `20.96%` | `99.83%` | — |
| `A8_fadd_3` | `10/3` seq | `5.7270` | `5.5413` | `-4.24%` | `7.881 (14.20)` | `29.90%` | `21.15%` | `99.83%` | — |
| `A4_fmul_5` | `5/10` seq | `5.7231` | `5.5421` | `-4.30%` | `7.876 (14.21)` | `29.84%` | `21.17%` | `99.83%` | — |
| `A5_fmul_3` | `3/10` seq | `5.6479` | `5.4654` | `-5.56%` | `7.773 (14.40)` | `28.97%` | `21.44%` | `99.83%` | — |
| `A9_both_5_3_seq` | `5/3` seq | `5.5026` | `5.3098` | `-7.99%` | `7.573 (14.78)` | `27.12%` | `21.96%` | `99.83%` | — |
| `A10_ovl_9_9_ren` | `9/9`, `II=1`, ren=1 | `5.4230` | `5.2225` | `-9.32%` | `7.463 (14.99)` | `26.16%` | `22.25%` | `99.87%` | `2,429,879 / 1,014,167 / 1,223,117` |
| `A12_ovl_5_3_noren` | `5/3`, `II=1`, ren=0 | `5.3502` | `5.1562` | `-10.54%` | `7.363 (15.20)` | `25.15%` | `22.54%` | `99.87%` | `2,429,875 / 1,791,204 / 154,468` |
| **`A11_ovl_5_3_ren`** | **`5/3`, `II=1`, ren=1** | **`5.2238`** | **`5.0325`** | **`-12.65%`** | **`7.189 (15.57)`** | **`23.29%`** | **`23.10%`** | **`99.87%`** | **`2,429,895 / 204,708 / 291,278`** |
| `A13_ovl_3_3_ren` | `3/3`, `II=1`, ren=1 (9 DSPs) | `5.1879` | `4.9997` | `-13.25%` | `7.140 (15.67)` | `22.82%` | `23.23%` | `99.87%` | `2,429,895 / 53,749 / 142,361` |
| **`A14_narrow24_hyb`** | **`3/3`, `II=1`, ren=1 (1 DSP)** | **`5.1895`** | **`5.0003`** | **`-13.22%`** | **`7.142 (15.67)`** | **`22.82%`** | **`23.24%`** | **`99.87%`** | **`2,429,895 / 55,163 / 142,450`** |

*(Note: `SWEEP_MODE=2` counts all `FMUL`/`FADD` forms including `m64`/`fi*` — 925k `FMUL`s in 12 frames — while `SWEEP_MODE=0/3` counts fast-path issued forms — 745k `FMUL`s. Both report `99.83%–99.87%` narrow-24 hits.)*

### 50-Frame Window Invariance (`2..52`, `msgs=52`, `oracle_steps=0`)

| Arm | `M clk/f` (`2..52`) | `M clk/f` (`6..52`) | Raw FPS @111.905 MHz | Δ vs `A1` | Norm. DE25 `M clk/f` (FPS) | `other_wait` | `frz_l1d` | `n24` hit % |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `A1_main_baseline` | `5.0940` | `4.9935` | `21.97` | `0.00%` | `8.230 (13.60)` | `33.49%` | `19.51%` | `99.847%` |
| **`A11_ovl_5_3_ren`** | **`4.3723`** | **`4.2733`** | **`25.59`** | **`-14.17%` (`1.1651×`)** | **`7.064 (15.84)`** | **`22.53%`** | **`22.66%`** | **`99.847%`** |

*(Overlap speedup grew slightly from `-12.65%` on `2..12` to `-14.17%` on `2..52` as full-screen 3D rendering replaced the opening console overlay.)*

### Correctness & Determinism Checks
- **`--no-audio` invariance (`qrtl_na1` vs `qrtl_na0`, `A1_main_baseline`):** bit-identical `FRAME 1..3` cycles (`109,425,479`, `116,572,682`, `122,891,384`), `retired=8,206,372`, `oracle_steps=0`, all `X87-SWEEP` counters, and both PPM digests (`qframe_0001.ppm` `6fd3a8825675…`, `qframe_0003.ppm` `d130ab05b0fd…`).
- **Frame 1 (`qframe_0001.ppm`):** identical SHA-256 across **all 15 arms**.
- **Frame 12 (`qframe_0012.ppm`):** `0` differing pixels in the entire 3D viewport and HUD/status bar (`y=38..399`, `90.7%` of screen) across all 15 arms. Rows `0..37` contain Quake's `realtime`-driven console slide-up bar, which advances smoothly with wall-clock time (`A0`/`A2`/`A3`/`A6` match `A1` identically; faster arms shift monotonically `y_max=5 → 7 → 11 → 19 → 23 → 27 → 35 → 37`; `A13` and `A14` match identically).
- **Frame 52 (`qframe_0052.ppm`, after console clears):** **`0 / 128,000` differing pixels (`0.000%`)** between `A1_main_baseline` and `A11_ovl_5_3_ren` after **9,306,705** overlapped x87 ops and **2,622,275** `FMUL`s.

## 4. Screamer 7-Arm Sweep (`dpmi.img`, `1.95s–2.20s` Live 3D Intro)

Handed over at `cycle=195,000,003` (`cr0=60000011`, `cpl=0`, `320×400` live 3D track + cars + start gantry) for `25,000,000` RTL cycles (`--rtl-for 0.25`). All 7 arms finished with `rc=0` and `oracle_steps=0`.

> **Precision control-word finding:** Although Screamer runs `cw=127f` (PC=53) during DOS init (`FLIP 3`), inside the live 3D intro window (`1.95s–2.20s`) it runs with **`cw=037f` (PC=64, 80-bit extended precision)** — `mul_pc64=29,192`, `mul_pc53=0`, `add_pc64=23,827`. Even under PC=64, **`75.97%` (`22,176 / 29,192`)** of Screamer's `FMUL`s hit the narrow-24 fast path!

| Arm | Retired (`25M` clk) | Δ vs `A1` | CPI | `other_wait` | `frz_l1d` | `frz_io+io_serial` | `n24` hit % | `ovl (iss / raw / drain)` |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| `A0_legacy_13` | `8,744,417` | `-1.32%` | `2.8590` | `11.57%` | `13.55%` | `20.98%` | — | — |
| `A1_main_baseline` | `8,861,063` | `0.00%` | `2.8213` | `9.31%` | `13.61%` | `22.69%` | `75.97%` | — |
| `A2_main_no_fxch` | `8,858,651` | `-0.03%` | `2.8221` | `9.35%` | `13.61%` | `22.64%` | `75.97%` | — |
| `A9_both_5_3_seq` | `8,915,676` | `+0.62%` | `2.8040` | `8.27%` | `13.65%` | `23.43%` | `77.39%` | — |
| `A12_ovl_5_3_noren` | `8,920,785` | `+0.67%` | `2.8024` | `8.22%` | `13.59%` | `23.52%` | `75.98%` | `76,515 / 40,476 / 5,002` |
| `A11_ovl_5_3_ren` | `8,926,567` | `+0.74%` | `2.8006` | `8.11%` | `13.61%` | `23.60%` | `75.98%` | `76,515 / 17,249 / 5,023` |
| `A14_narrow24_hyb` (1 DSP) | `8,924,576` | `+0.72%` | `2.8013` | `8.12%` | `13.64%` | `23.55%` | `75.98%` | `76,515 / 18,409 / 16,364` |

`A14`'s `ovl_drain_stall` increases (`5,023 → 16,364`) on the ~24% wide-64 fallback multiplies, costing just **`-0.02%`** retired instructions (`8,924,576` vs `8,926,567`).

## 5. Bit-Exact Narrow-24 `FMUL` Experiment & Agilex-5 Pricing

Uncommitted experiment in `fes_x87_fast.sv` (`patches/narrow24_fmul.patch`):

- **Fast-path condition:** `narrow24 = (s1.a[39:0] == 0) && (s1.b[39:0] == 0)`
- **Exact product:** `{s1.a[63:40] * s1.b[63:40], 80'd0}` (zero rounding approximation; falls back to full 64×64 for any non-zero low 40 bits).
- **Unit verification:** `18,337 passed, 0 failed` (`logs/narrow24_unit.log`).
- **Berkeley TestFloat Level-1 `extF80`:** `18,421 passed, 0 failed; 3,356,352 vectors across 84 configurations` (SoftFloat `07ebd29d` + TestFloat `a9c849f1`, `SPECIALIZE_TYPE=8086-SSE`). In the 474,852 normal `extF80_mul` vectors, 4,992 (1.05%) hit narrow-24 (`logs/narrow24_testfloat_counts.json`).
- **Standalone Agilex-5 Quartus Pro 26.3 Pricing** (`A5EB013BB23BE4SCS`, virtual pins, 5.0 ns SDC, seed 1, `quartus_price/output_files/fmul_narrow24_price.fit.summary` + `fmax.rpt`):

| Metric | `fmul_narrow24_price` (1-DSP fast + 10-cyc iterative fallback) | Baseline `fes_x87_pipe` (ref) |
| --- | ---: | ---: |
| ALMs | **`445 / 46,800 (<1%)`** | `2,660` |
| Dedicated registers | `630` | — |
| DSP blocks | **`1 / 188 (<1%)`** | `9` |
| M20K RAM blocks | **`0 / 358 (0%)`** | `4` |
| Slow fix4 0C Fmax | **`125.49 MHz`** | `200 MHz` (+0.228 ns slack) |

`125.49 MHz` closes DE25 `486DX`'s **`111.905 MHz`** clock with ~1.0 ns headroom while saving **8 of 9 DSPs**, **~2,215 ALMs**, and **4 M20Ks**. (Note: it is single-stage combinational 24×24 with iterative 22×22-limb fallback, not 200 MHz pipelined.)

## 6. Reproducibility

- **Base commit:** `6e893d3f28d89381592cc6618bf64ad3971c6ef5` (`origin/main`).
- **Archive:** `wizball:/beast/archive/fes-validation/2026-12-22-x87-latency-overlap-sweep` (`ARCHIVE.md`, `sha256=5c7d766df9f9b46d00f08fdc2715407e2cc07c67e0b850f4cdd3a8fc09062133`).
- **Archived patches:** `patches/x87_sweep_harness.patch`, `patches/narrow24_fmul.patch`, `patches/machine_tb_trace.patch`, `patches/cpu_profile_vlt.patch`.
- **Archived scripts:** `scripts/build_sweep_machines.py`, `scripts/run_x87_unit_matrix.py`, `scripts/lat_bench.cpp`, `scripts/run_game_sweep.py`, `scripts/analyze_sweep.py`.
- **Disk fixtures (local only, never committed/archived):** private scratch copies of `bench.img` and `dpmi.img` with `SWITCHES=/F` and `AUTOEXEC.BAT` auto-launch (`MENU` skipped); original images untouched.
- **HIL:** N/A (measurement/validation record only; zero RTL, firmware, or runtime changes).
