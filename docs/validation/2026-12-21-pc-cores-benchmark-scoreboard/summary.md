# PC Cores Standard Benchmark Set & Clocks-per-Frame Scoreboard (2026-12-21)

Resolves [#153](https://github.com/fes-system/fes/issues/153) (sub-issue of [#155](https://github.com/fes-system/fes/issues/155)). All bulky captures, extracted guest logs, seal metadata, manifests, and kit restore receipts are archived on Wizball — see [ARCHIVE.md](ARCHIVE.md) (`sha256=7f07cb9564f4ffe6c0ba9ade9354e26ad790e77073df0f32bd5b28d77501018f`). No copyrighted DOS game binaries or disk images are committed or archived.

Clocks per frame are derived as **MHz ÷ FPS** (millions of CPU/machine clocks per frame; **lower is better**).

## 1. Quake `demo1` (320×200) — Clocks-per-Frame Scoreboard

| Core / System | Clock (MHz) | Quake `demo1` FPS | M clocks/frame | Sound | Source |
| --- | ---: | ---: | ---: | --- | --- |
| FES WIP `pcp5` (unrecorded) | 61.0 | 16.2 | 3.77 | — | Deano, 10 Dec 2026 ([#153](https://github.com/fes-system/fes/issues/153), not yet in a validation record) |
| Intel Pentium 100 (Sanglard ref) | 100.0 | 26.0 | 3.85 | sound + CD music, view 101 | [Fabien Sanglard](https://fabiensanglard.net/quake_pc/quake/index.html) (cited in `fes-pcp5/README.md`) |
| `z86 FULL` (ZCU104, author's claim) | 100.0 / 150.0 | 25.6 / 37.8 | 3.91 / 3.97 | author's claim | [nand2mario/z86 README](https://github.com/nand2mario/z86/blob/main/README.md) |
| **FES DE25 `pcp5` (`ef91f539…`, PR #671 ref)** | **61.44** | **14.2** | **4.33** | muted | PR `#671` `4eee80d5` J8G run (`68.3 s`) |
| Intel Pentium 100 (median) | 100.0 | 23.0 | 4.35 | Phil's database | Phil's Ultimate VGA DB (via [z86 README](https://github.com/nand2mario/z86/blob/main/README.md)) |
| **FES DE25 `pcp5` (`ef91f539…`, this run)** | **61.44** | **14.1** | **4.36** | muted | **This record** (`TRWU8J8G` HDMI, `969 frames / 68.6 s`) |
| **FES DE25 `pcp5` (`ef91f539…`, this run)** | **61.44** | **13.6** | **4.52** | SB16 16-bit DMA ch5 (`11025 Hz`) | **This record** (`TRWU8J8G` HDMI, `969 frames / 71.3 s`, peak RMS `11,299`) |
| **FES DE25 `pcp5` (`ef91f539…`, PR #671 ref)** | **61.44** | **13.6** | **4.52** | SB16 16-bit DMA ch5 | PR `#671` `4eee80d5` J8G run (`71.4 s`, repeat `71.4 s`) |
| Intel Pentium Pro 200 (median) | 200.0 | 41.9 | 4.77 | Phil's database | Phil's Ultimate VGA DB (via [z86 README](https://github.com/nand2mario/z86/blob/main/README.md)) |
| Intel Pentium 133 (median) | 133.0 | 24.2 | 5.50 | Phil's database | Phil's Ultimate VGA DB (via [z86 README](https://github.com/nand2mario/z86/blob/main/README.md)) |
| Intel Pentium 166 (median) | 166.0 | 28.1 | 5.91 | Phil's database | Phil's Ultimate VGA DB (via [z86 README](https://github.com/nand2mario/z86/blob/main/README.md)) |
| `z86 LITE` (KV260, author's claim) | 100.0 / 150.0 | 15.1 / 22.5 | 6.62 / 6.67 | author's claim | [nand2mario/z86 README](https://github.com/nand2mario/z86/blob/main/README.md) |
| **FES DE25 `486DX` (`672d1bdb…`, this run)** | **111.90** | **13.6** | **8.23** | muted | **This record** (`TRWU8J8G` HDMI, `969 frames / 71.3 s`) |
| **FES DE25 `486DX` (`672d1bdb…`, this run)** | **111.90** | **13.0** | **8.61** | SB16 16-bit DMA ch5 (`11025 Hz`) | **This record** (`TRWU8J8G` HDMI, `969 frames / 74.4 s`, peak RMS `12,134`) |
| FES DE25 `486DX` control (2 Dec 2026) | 111.90 | 12.0 / 11.6 | 9.33 / 9.65 | muted / SB2 DMA ch1 | [Quake control record](../2026-12-02-de25-pcp5-quake-control/summary.md) (`3dd77a8461`) |
| Intel i486DX4-100 (median) | 100.0 | 9.4 | 10.64 | Phil's database | Phil's Ultimate VGA DB (via [z86 README](https://github.com/nand2mario/z86/blob/main/README.md)) |
| `z486 XL` (KV260, author's claim) | 100.0 | 8.1 | 12.35 | author's claim | [nand2mario/z86 README](https://github.com/nand2mario/z86/blob/main/README.md) |
| `z486` (MiSTer, author's claim) | 85.0 | 6.8 | 12.50 | author's claim | [nand2mario/z86 README](https://github.com/nand2mario/z86/blob/main/README.md) |
| *Goal: 20 FPS @ 111.90 MHz* | *111.90* | *20.0* | *5.60* | *target* | *`fes.pcp5` acceptance bar ([#153](https://github.com/fes-system/fes/issues/153))* |
| *Goal: 20 FPS @ 61.44 MHz* | *61.44* | *20.0* | *3.07* | *target* | *`fes.pcp5` acceptance bar ([#153](https://github.com/fes-system/fes/issues/153))* |

## 2. Full Standard Benchmark Set (FPS and M clocks/frame)

Each cell reports **`FPS (M clk/f)`** where `M clk/f = MHz ÷ FPS`. Blank cells (`—`) indicate no published or runnable measurement.

| Core / System | Clock (MHz) | 3DBench 1.0 | 3DBench 1.0c | PC Player (320×200) | DOOM `demo3` MAX | Quake `demo1` (muted) | Duke3D v1.3D (320×200) | Source |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| **FES DE25 `486DX` (`672d1bdb…`)** | **111.90** | *42.8\** | **141.3 (0.79)** | **23.7 (4.72)** | **58.12 (1.93)** | **13.6 (8.23)** | **48 (2.33)†** | **This record** (`TRWU8J8G` HDMI) |
| **FES DE25 `pcp5` (`ef91f539…`)** | **61.44** | **19.2 (3.20)** | **19.1 (3.22)** | *hung‡* | **14.35 (4.28)** | **14.1 (4.36)** | *hung‡* | **This record** (`TRWU8J8G` HDMI) |
| FES DE10 `pc386` `max` (19 Nov) | 61.44 | 76.9 (0.80) | 75.7 (0.81)§ | 13.3 (4.62) | 36.22 (1.70) | — (no FPU) | — | `docs/validation/2026-11-19-i486-s3-speed/summary.md` (`0c7af0728`) |
| `z86 FULL` (ZCU104) | 100.0 | — | 102.9 (0.97) | 41.4 (2.42) | 61.3 (1.63) | 25.6 (3.91) | — | [z86 README](https://github.com/nand2mario/z86/blob/main/README.md) |
| `z86 FULL` (ZCU104) | 150.0 | — | 154.7 (0.97) | 61.8 (2.43) | 90.0 (1.67) | 37.8 (3.97) | — | [z86 README](https://github.com/nand2mario/z86/blob/main/README.md) |
| `z86 LITE` (KV260) | 100.0 | — | 67.1 (1.49) | 24.6 (4.07) | 38.1 (2.62) | 15.1 (6.62) | — | [z86 README](https://github.com/nand2mario/z86/blob/main/README.md) |
| `z86 LITE` (KV260) | 150.0 | — | 100.8 (1.49) | 36.6 (4.10) | 56.2 (2.67) | 22.5 (6.67) | — | [z86 README](https://github.com/nand2mario/z86/blob/main/README.md) |
| `z486 XL` (KV260) | 100.0 | — | 65.1 (1.54) | — | 38.5 (2.60) | 8.1 (12.35) | — | [z86 README](https://github.com/nand2mario/z86/blob/main/README.md) |
| `z486` (MiSTer) | 85.0 | — | 53.1 (1.60) | — | 31.3 (2.72) | 6.8 (12.50) | — | [z86 README](https://github.com/nand2mario/z86/blob/main/README.md) |
| `TetriumSX` (MiSTer) | 69.0 | — | 100.1 (0.69) | — | 37.5 (1.84) | — | — | [z86 README](https://github.com/nand2mario/z86/blob/main/README.md) |
| `ao486` (MiSTer) | 90.0 | — | 43.6 (2.06) | — | 21.0 (4.29) | — | — | [z86 README](https://github.com/nand2mario/z86/blob/main/README.md) |
| `z386` (MiSTer) | 85.0 | — | 34.0 (2.50) | — | 23.0 (3.70) | — | — | [z86 README](https://github.com/nand2mario/z86/blob/main/README.md) |
| i486DX4-100 (median) | 100.0 | — | 62.6 (1.60) | 15.8 (6.33) | 36.4 (2.75) | 9.4 (10.64) | — | Phil's VGA DB (via [z86 README](https://github.com/nand2mario/z86/blob/main/README.md)) |
| Intel Pentium 100 (median) | 100.0 | — | 91.3 (1.10) | 27.5 (3.64) | 54.2 (1.85) | 23.0 (4.35) | — | Phil's VGA DB (via [z86 README](https://github.com/nand2mario/z86/blob/main/README.md)) |
| Intel Pentium 133 (median) | 133.0 | — | 101.2 (1.31) | 31.5 (4.22) | 50.7 (2.62) | 24.2 (5.50) | — | Phil's VGA DB (via [z86 README](https://github.com/nand2mario/z86/blob/main/README.md)) |
| Intel Pentium 166 (median) | 166.0 | — | 113.5 (1.46) | 34.8 (4.77) | 65.3 (2.54) | 28.1 (5.91) | — | Phil's VGA DB (via [z86 README](https://github.com/nand2mario/z86/blob/main/README.md)) |
| Intel Pentium Pro 200 (median) | 200.0 | — | 144.0 (1.39) | 60.1 (3.33) | 71.2 (2.81) | 41.9 (4.77) | — | Phil's VGA DB (via [z86 README](https://github.com/nand2mario/z86/blob/main/README.md)) |

Notes:
- `*` **3DBench 1.0 (`3DBENCH.EXE`)** overflows / wraps modulo 100 above 100 FPS; `486DX` displays `42.8` alongside `3DBench 1.0c`'s `141.3`.
- `†` **Duke Nukem 3D v1.3D** has no built-in automated `timedemo` summary in DOS (unlike Quake/DOOM); measured with the built-in `DNRATE` FPS counter on E1L1 rooftop start (`320×200`, chained Mode 0, `/ns /nm`).
- `‡` **DE25 `fes.pcp5` (`ef91f539…`)** hung immediately after the extender banner under **both `DOS/4GW 1.97` and `DOS/32A 9.1.2`** on `PCPBENCH.EXE`, `WHETCOD.EXE`/`WHETDCD.EXE`/`LINPCOD.EXE`, and `DUKE3D.EXE` (zero screen delta over 25–35 s probes; `pcp5` stops at unimplemented encodings/paths). By contrast, `DOOM.EXE` (which uses its bundled `DOS/4GW Pro 1.97` stub) and `QUAKE.EXE` (`CWSDPMI`) ran cleanly. Real-mode/unpaged `pcp5` paths are also substantially slower than `486DX` (`19.1` vs `141.3` in 3DBench 1.0c, `14.35` vs `58.12` in DOOM MAX).
- `§` DE10 `2026-11-19-i486-s3-speed` recorded `757` for 3DBench 1.0c; see [Section 4](#4-3dbench-10-vs-10c-scale-resolution) confirming it is **`75.7` FPS**.
- Raw DOOM `demo3` MAX realtics (`fps = 74,690 / realtics`, 2,134 gametics): `486DX` = `1,285` realtics (`58.12` FPS), `pcp5` = `5,205` realtics (`14.35` FPS), DE10 `pc386 max` = `2,062` realtics (`36.22` FPS).

## 3. FPU-Only Benchmarks — DOS Whetstone & LINPACK

Roy Longbottom's classic DOS numeric suite (`dostests.zip`, `sha256=456057df3a64abf57ea0fc489de680b3dde315344596a072a11dea86698420a9`), compiled with **Watcom C/C++ 10.5 (`DOS/4GW 1.97`)**:

| Core / System | Clock (MHz) | Whetstone SP (`WHETCOD`, MWIPS) | SP MWIPS/MHz | Whetstone DP (`WHETDCD`, MWIPS) | DP MWIPS/MHz | LINPACK DP Rolled n=100 (`LINPCOD`, MFLOPS) | DP MFLOPS/MHz | Notes |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| **FES DE25 `486DX` (`672d1bdb…`)** | **111.90** | **25.560** | **0.2284** | **22.168** | **0.1981** | **3.40** | **0.0304** | Flags: Whetstone `-otexan -zp4 -om -fp5 -5r`; LINPACK `-otexan -zp8 -fp5 -5r`, `norm resid=0.4`, `resid=7.42e-14`, `machep=1.00e-15` |
| **FES DE25 `pcp5` (`ef91f539…`)** | **61.44** | *hung* | — | *hung* | — | *hung* | — | Hung after banner under both `DOS/4GW 1.97` and `DOS/32A 9.1.2` |
| *`z86 FULL` (Linux reference, non-DOS)* | *150.0* | — | — | *250.0* | *1.667* | — | — | *Different OS/compiler (`i686` Linux 6.18 + GCC 14.3 `-march=pentiumpro -mfpmath=387`); [z86 README](https://github.com/nand2mario/z86/blob/main/README.md)* |

Per-loop Whetstone breakdown on DE25 `486DX` (from archived `logs/486dx/WHETS.TXT`):
- **Single-precision (`25.560 MWIPS`):** N1 `7.821` MFLOPS, N2 `6.055` MFLOPS, N3 `22.950` MOPS, N4 `16.227` MOPS, N5 `0.840` MOPS, N6 `3.968` MFLOPS, N7 `5.876` MOPS, N8 `0.488` MOPS.
- **Double-precision (`22.168 MWIPS`):** N1 `4.838` MFLOPS, N2 `4.107` MFLOPS, N3 `21.894` MOPS, N4 `14.651` MOPS, N5 `0.958` MOPS, N6 `2.980` MFLOPS, N7 `4.253` MOPS, N8 `0.484` MOPS.

## 4. 3DBench 1.0 vs 1.0c Scale Resolution

**Settled:** `3DBench 1.0c` (`3DBENCH2.EXE`) and `3DBench 1.0` (`3DBENCH.EXE`) use the **same FPS scale (tenths of a frame per second)**. There is no 10× multiplier.

4× nearest-neighbor crops of our HDMI captures (archived under `captures/crops/`) show why the earlier DE10 reading looked 10× larger:
1. **`3DBENCH.EXE` (1.0)** draws a tall, clearly centered decimal point inside its orange score box.
2. **`3DBENCH2.EXE` (1.0c)** draws a **tiny 1-pixel decimal point wedged right into the bottom white bezel** between the ones and tenths digits, making it easy to miss or misread via OCR:
   - **DE25 `pcp5` (61.44 MHz):** `1.0` displays **`19.2`**; `1.0c` displays **`19.1`** (dot visibly peeking from bottom bezel between `9` and `1`).
   - **DE25 `486DX` (111.90 MHz):** `1.0` wraps modulo 100 to **`42.8`**; `1.0c` displays **`141.3`** (dot visibly peeking from bottom bezel between `1` and `3`).
   - **DE10 `pc386 max` (61.44 MHz, 19 Nov 2026):** `1.0` displayed `76.9`; `1.0c` was recorded as `757`, which is **`75.7` FPS** (matching the same ~1–2% gap between 1.0 and 1.0c across all presets in `2026-11-19-i486-s3-speed/summary.md`).

## 5. Run Provenance & Reproducibility Matrix

### Tested Artifacts and Kit Restore

| Core | Commit / Seal | Sealed `.fcore` SHA-256 | Machine Clock | Timing Slack / ALMs | Kit & Restore |
| --- | --- | --- | ---: | --- | --- |
| **DE25 `486DX`** | `10514bb2684feb12e60ef64f8000c557debb726a` (PR `#747`, seed 1; zero `fes-pc386` RTL/producer diff vs `07e75bc39`) | `672d1bdb…fcore` (`a8918474a731726567b497d6e6aeefedc0064f2c2e81a8bade533171a99e3cc6`) | `111.904762 MHz` | `+0.258 ns` (`115.23 MHz`), `0` failing endpoints, `45,012/46,800` ALMs | `TRWU8J8G` HDMI, **21/21** `de25_restore.py` **PASS** (both runs) |
| **DE25 `fes.pcp5`** | `09de7547be927247e67a4a511592ff846e6acef7` (PR `#671`, seed 11; bit-identical `pcp5_exec.sv` blob `5f93abf8…` vs `07e75bc39`) | `ef91f539…fcore` (`21bb3ef9b60ebd387f6c0d5935fde561d50def0fdcc175d5596ba36c12366b54`) | `61.437908 MHz` (`c51hc`) | `+0.268 ns` (`62.47 MHz`), `0` failing endpoints, `44,215/46,800` ALMs | `TRWU8J8G` HDMI, **21/21** `de25_restore.py` **PASS** (both runs) |

An initial network-video attempt on `TRWU8CBL` aborted before mutation because baseline software `9ee9284b` returned `HTTP 404` on `/v1/display/frame`; `TRWU8CBL` stopped to `idle`, passed **21/21** `de25_restore.py` checks, and was released `FREE`.

Disk images (local only, never committed/uploaded):
- `std-bench.img` (`134,184,960` bytes, `sha256=51a82f7f67261efe58c7cd1d9204eedf134f5fb6f498959872605037d0410a9e`, initial HDMI suite)
- `std-bench-v2.img` (`134,184,960` bytes, `sha256=e3081ebff31620f32e5a3dd4150fd6e94a3aaf5543cf0797ca2b5978ea2d8299`, adds `DOS32A.EXE` `sha256=d189be60…` for follow-up pass)

### Benchmark Inputs (Executables, Data, Demos, Modes, Sound)

| Benchmark | Executable SHA-256 | Data / Config / Demo SHA-256 | Command | Video Mode | Sound |
| --- | --- | --- | --- | --- | --- |
| Quake 1.06 `demo1` (muted) | `QUAKE.EXE`: `7cdb244122cc607cc6f162524bfcac60f6d11d8ca2ff07473d6cd962311161fb` | `PAK0.PAK`: `35a9c55e…`, `demo1.dem`: `893e5279…`, `MODE0.CFG`: `21749242…`, `CWSDPMI.EXE`: `0a890815…` | `quake -condebug -nosound -nocdaudio -nojoy +exec mode0.cfg +timedemo demo1` | 320×200 | Off |
| Quake 1.06 `demo1` (sound) | same | same | `set blaster=a220 i7 d1 h5 t6` + `quake -condebug -nocdaudio -nojoy +exec mode0.cfg +timedemo demo1` | 320×200 | SB16 16-bit DMA ch5, 11025 Hz |
| DOOM 1.9 `demo3` MAX | `DOOM.EXE`: `b8020523561a5ad9706e009a52d61c578f37faafd85ac471962308406292ce27` | `DOOM1.WAD`: `1d7d43be…`, `MAX.CFG`: `6e0678ef…` | `doom -config max.cfg -timedemo demo3` | 320×200 | Off (`MAX.CFG`) |
| 3DBench 1.0 | `3DBENCH.EXE`: `ae644264ab9cdd3f98ba6698f54cbbd1867fd4d2a1a611a17ddd0b6008cc2bf4` | DOSBench v1.5 `MARKS/3DBENCH` | `3dbench` | 320×200 Mode 13h | Off |
| 3DBench 1.0c | `3DBENCH2.EXE`: `bd68a100852af7807e9f4d24ea37add640cbbb3efc49e473dd120f61a6b9eac2` | DOSBench v1.5 `MARKS/3DBENCH2` | `3dbench2` | 320×200 Mode 13h | Off |
| PC Player Benchmark | `PCPBENCH.EXE`: `b68200ddb0e11e774c551dc2bf18b046d30bc34c259f93144f8e46c85a3a95ef` | `PCPBENCH.DAT`: `86809e78…`, `DOS4GW.EXE`: `b8265123…` (`DOS32A.EXE`: `d189be60…`) | `pcpbench /vgamode` | 320×200 8bpp | Off |
| Duke Nukem 3D v1.3D | `DUKE3D.EXE`: `ae78e7b013d3a7b00cb0db9da3298b88be42ffe4378d6dd78a0c41dc91aa9e7f` | `DUKE3D.GRP`: `7c729a8f…`, `BENCH320.CFG`: `8b1bf0bd…`, `DEMO1.DMO`: `00b42af3…`, `DEMO2.DMO`: `c4b616a2…` | `duke3d /ns /nm /v1 /l1 -setupfile bench320.cfg` (`DNRATE`) | 320×200 Chained | Off (`/ns /nm`) |
| Whetstone SP | `WHETCOD.EXE`: `3ad7531018875b07072d074406938285cedb2309cc53daf8a354518b10060e4a` | `dostests.zip`: `456057df…`, `DOS4GW.EXE`: `b8265123…` | `whetcod No input` | Text mode | Off |
| Whetstone DP | `WHETDCD.EXE`: `80439de6cb1d597e59dd69ee21ac0132185bb3f86b9783db6e308b5b6fbf6fcc` | same | `whetdcd No input` | Text mode | Off |
| LINPACK DP (n=100) | `LINPCOD.EXE`: `97c5d35fb957c5068741e058a8bcdcd99bd577ab8fdba498f3a13493fd1bf247` | same | `linpcod No input` | Text mode | Off |
