# Dreamcast on DE25 · 12 December 2026

[Combined source](https://github.com/fes-system/fes/commit/f80c73c79ea1993d9c6d0fc15d6d81fb1b5028cd) · [Changes since the Holly build](https://github.com/fes-system/fes/compare/ee2c7ee15...f80c73c79) · [Disc branch input](https://github.com/fes-system/fes/commit/0dffb31d80a2fbd8d7709afb1c650548e20db8e8)

The combined renderer, SH-4 and memory changes cut the measured City Escape interval from **37.819 to 32.451 ms**. All 15 recorded outputs match. The disc changes preserve that gain. The GD-ROM mailbox completed 925 packet requests from four other games. All **99 original captures** across five games rendered, including all 19 previous failures. The 17 additional captures from the disc session also completed. A completed frame can still have visual errors.

**Hardware limit.** At `f80c73c79` Quartus needed **4,710 of 4,680 logic array blocks (LABs)**. Placement stopped 30 blocks over capacity. The WRAM session’s converter trial on the same renderer was 35 over. Neither reached timing analysis or produced a loadable image.

## What is in this branch

Each row adds to the one above it. The PR numbers below identify source changes. The integration does not change those PRs or their target branches.

| Revision | Contents |
| --- | --- |
| [cce30b8f0](https://github.com/fes-system/fes/commit/cce30b8f0) | [#143](https://github.com/fes-system/fes/pull/143) landed the 6d wet profile on the City Escape branch. |
| [ee2c7ee15](https://github.com/fes-system/fes/commit/ee2c7ee15) | City renderer, FP32 depth, 128-bit framebuffer row reads, [69cdc6154](https://github.com/fes-system/fes/commit/69cdc6154) Holly list-marker forwarding and that fit’s physical checks. |
| [013570f88](https://github.com/fes-system/fes/commit/013570f88) | Grouped WRAM writeback with fault handling, streamed refills, ordered TA buffering and SH-4 optimizations through [#246](https://github.com/fes-system/fes/pull/246). |
| [060c8a8ff](https://github.com/fes-system/fes/commit/060c8a8ff) | [#251](https://github.com/fes-system/fes/pull/251) at `dddc096ab` and [#245](https://github.com/fes-system/fes/pull/245) at `0f74f1c16`. Scalar floating-point completion and ATA NOP handling. |
| [052968d95](https://github.com/fes-system/fes/commit/052968d95) | The first three disc commits through `cc77aebc3`. Q subcode and CD audio transport, indexed and YUV422 texture sampling, packed RGB888, interlaced fields and scanout. |
| [baede304f](https://github.com/fes-system/fes/commit/baede304f) | Disc changes through `342f92ea7`. Strip culling, reused face colours, texture and vertex alpha, table fog and constant depth for fixed-point overlays. |
| [f80c73c79](https://github.com/fes-system/fes/commit/f80c73c79) | Disc changes through `0dffb31d8`. Decal and blend modes, cutouts, full-range clamps and sprite visibility. City retains FP32 depth and excludes modifier draws from the sprite row discard. |

[#251](https://github.com/fes-system/fes/pull/251) landed on main as [161e2f1bc](https://github.com/fes-system/fes/commit/161e2f1bc). Its PR head is the same one used here. The branch and PR inventory reflects 16:52 UTC. The disc, WRAM and SH-4 sessions continued to work independently after these inputs were selected.

The renderers use different framebuffer interfaces. The integration keeps two logical row slots and eight 16-bit banks. A packed pixel can write two adjacent halfwords while the AXI client reads the opposite slot 128 bits at a time. The writer holds the published row through the final write response. Indexed and YUV samples bypass raw tap reuse because an index lane or a chroma partner is needed. The City sampler is derived from the exact updated stock, reciprocal and Gouraud sources. The combined TA keeps the modifier-volume header normalization, preserves strip winding across ring-buffer splits and excludes modifier draws from ordinary triangle culling. The renderer policy advances to `compact-city-escape-fp32-depth-wram-disc-v7`. The runtime and simulated drive share the new subcode and CD audio transport logic. The shared board contracts and software ABI are unchanged.

## Where the other PRs belong

| Work | Decision |
| --- | --- |
| [#230](https://github.com/fes-system/fes/pull/230), [#231](https://github.com/fes-system/fes/pull/231), [#235](https://github.com/fes-system/fes/pull/235), [#239](https://github.com/fes-system/fes/pull/239), [#241](https://github.com/fes-system/fes/pull/241), [#246](https://github.com/fes-system/fes/pull/246) | Main already has warm loads, delay-slot fetch, scalar arithmetic, queue posting, paired FTRV, P1 prefetch overlap, earlier FP reads and faster FSRRA. The combined build uses their City ports. |
| [#192](https://github.com/fes-system/fes/pull/192), [#196](https://github.com/fes-system/fes/pull/196), [#203](https://github.com/fes-system/fes/pull/203), [#227](https://github.com/fes-system/fes/pull/227) | The earlier drafts overlap [#230](https://github.com/fes-system/fes/pull/230), [#231](https://github.com/fes-system/fes/pull/231) and [#235](https://github.com/fes-system/fes/pull/235). City retains streamed instruction refills and its own bus layout. Each change is counted once. |
| [#144](https://github.com/fes-system/fes/pull/144), [#147](https://github.com/fes-system/fes/pull/147) | Priority notes and the diagnostic counters stay separate. The stage map changed again in [#251](https://github.com/fes-system/fes/pull/251). A profiler build needs new bindings and evidence. |
| [#117](https://github.com/fes-system/fes/pull/117), [#128](https://github.com/fes-system/fes/pull/128) | Separate storage experiments. [#117](https://github.com/fes-system/fes/pull/117) needs a different refill layout and an extra memory read port. [#128](https://github.com/fes-system/fes/pull/128)’s previous full-device test reached zero hold slack on a different placement. Neither result predicts savings on this fit. |
| [#113](https://github.com/fes-system/fes/pull/113), [#126](https://github.com/fes-system/fes/pull/126) | Closed alternatives for TA and perspective arithmetic. |
| [#200](https://github.com/fes-system/fes/pull/200) | Main has the wider FogCast memory-fault recovery change. This City branch has the drive changes above and does not import the separate host changes. |
| [#256](https://github.com/fes-system/fes/pull/256) | Framebuffer capture and MENU verification on either DE25 kit remain separate. A trial application of `78d0b0eac` relative to main conflicts in the DE25 driver and three runtime documents. Preserve both the GD-ROM service and serialized capture paths when resolving those conflicts. |

The [branch inventory](2026-12-12-dreamcast-city-branches.csv) lists all 52 live remote branches with Dreamcast, Holly, SH4 or AICA in the name, including this integration. The 73 local names shared 42 names and tips with the remote. That yielded 83 entries at 82 distinct commits.

The comparison uses each head’s merge base with main for a main PR, with the Holly baseline for the integration and with the shared City base otherwise. File counts compare the Git object IDs at changed paths, including deletions. A port can implement the same behaviour with different bytes. These counts alone do not establish which branches are safe to remove. The local and published City Escape tips differ. The local modifier volume ending is represented by the City TA’s normalized modifier header.

## City Escape measurements

Verilator replay used the same saved input, passive observer, memory schedule and 200 MHz CPU conversion. Time runs from the first completed framebuffer write to the second applied STARTRENDER. The driver also submits 4,224 words from the captured routine. A gameplay frame rate cannot be inferred from this interval.

| Configuration | Gap in CPU clocks | Gap in ms | Routine clocks |
| --- | ---: | ---: | ---: |
| Original control | 7,563,838 | 37.81919 | 301,842 |
| Holly forwarding | 7,140,174 | 35.70087 | 283,518 |
| Forwarding and TA buffering | 6,571,974 | 32.85987 | 258,852 |
| WRAM and SH-4 through [#246](https://github.com/fes-system/fes/pull/246) | 6,494,806 | 32.47403 | 206,240 |
| Add [#251](https://github.com/fes-system/fes/pull/251) | 6,490,126 | 32.45063 | 201,554 |
| Add disc transport and formats | 6,490,126 | 32.45063 | 201,554 |
| Add strip and alpha handling | 6,490,126 | 32.45063 | 201,554 |
| Add decals, cutouts and sprite fixes | 6,490,126 | 32.45063 | 201,554 |

The full gap fell **14.20%** versus the control and **9.10%** versus forwarding alone. [#251](https://github.com/fes-system/fes/pull/251) saved 4,680 clocks in this window. Each render visited 307,200 pixels exactly once. The two RGB565 frames, the accepted TA stream, ordered writes, final memories and all other recorded checksums matched across all eight runs. At `baede304f` the board model shared 93 source files byte for byte with the staged DE25 project. Simulation used its own system wrapper, FP models and observer.

A different workload replayed 58 captured guest calls through the CPU and bus. The measurement ends after the queue drains. Per-call checks covered the retired state, PC sequence, load addresses, queue contents, TA data and writes.

| Routine | Calls | [#246](https://github.com/fes-system/fes/pull/246) plus WRAM, clocks | Combined, clocks | Saved |
| --- | ---: | ---: | ---: | ---: |
| `8c141b96` | 32 | 1,688,680 | 1,644,854 | 43,826 |
| `8c1418ae` | 24 | 1,744,784 | 1,694,408 | 50,376 |
| `8c155ab0` | 2 | 285,124 | 269,124 | 16,000 |
| Total | 58 | 3,718,588 | 3,608,386 | 110,202 |

The 58 calls saved **0.55101 ms (2.96%)** with the same 354,979 retired instructions and 53,344 TA words. The calls overlap the work represented in the frame comparison. Keep the two measurements separate.

The last hardware comparison covered the earlier Holly change alone. Across 159 matched intervals the road build on J8G produced 3.518 completed writes per second and marker forwarding on CBL produced 3.580. Those rates belong to the older builds.

## Other games

The host drove the simulated M20K GD-ROM mailbox with packet logs and the original media, transferring 31,738,466 bytes including 389 Q subcode requests. It compared DMA words and PIO replies with the drive model and observed zero CHECK responses. SET MODE payloads were zero-filled. CD audio transport covers play, pause, resume and status. PCM output remains open.

Verilator replayed the captured PVR state and TA words independently of the GD-ROM traces. Each completed frame produced all 307,200 RGB565 pixels. The first 99 captures include 91 distinct pairs of event and VRAM hashes. The 17 additional pairs are all distinct. These tests cover individual scenes and do not establish continuous play.

| Game | GD-ROM packets | `baede304f` | `f80c73c79` on same inputs | Extra at `f80c73c79` |
| --- | ---: | ---: | ---: | ---: |
| Crazy Taxi | 144 | 19 / 34 | 34 / 34 | 15 / 15 |
| Marvel vs. Capcom 2 | 447 | 40 / 40 | 40 / 40 | — |
| Shenmue | 275 | 8 / 12 | 12 / 12 | 2 / 2 |
| Sonic Adventure 2 | — | 8 / 8 | 8 / 8 | — |
| Soul Calibur | 59 | 5 / 5 | 5 / 5 | — |
| Total | 925 | 80 / 99 | 99 / 99 | 17 / 17 |

The 15 Crazy Taxi and four Shenmue captures that stopped at a TA fault on both `baede304f` and the disc build at `342f92ea7` now complete. All 80 previously successful replays kept identical RGB565 output. Marvel vs. Capcom 2 accounts for 388 of the Q subcode requests and Shenmue for the other one. The four initial Marvel frames that failed on `052968d95` already rendered at `baede304f`. The two-frame Sonic test is separate.

The [scene ledger](2026-12-12-dreamcast-city-scenes.csv) records both revisions, input and output hashes and the independent video comparisons. The earlier pixel differences compare `baede304f` with `342f92ea7`. A blank fixed-point count means the primary render matched or never completed. The separate disc session provided exact `0dffb31d8` outputs for 54 distinct input pairs. Of these, 6 outputs match byte for byte.

**Reference video at `f80c73c79`.** The Flycast reference hashes match across sessions for 46 of these pairs. The integrated FP32 renderer had lower mean absolute channel error on 38, the same error to four decimal places on 4 and higher error on 4. The fixed-point disc renderer and the City renderer also differ in mip selection and modifier handling. These comparisons cannot isolate the effect of depth on their own.

Across these 46 matched references, channel error averaged 8.205 for City and 8.677 for the disc build on a 0–255 scale. Crazy Taxi drive 09 remained a poor match at 29.117. Some scenes improve substantially with the separate shadow change below.

### Earlier depth investigation at `baede304f`

**Depth comparison.** The disc renderer uses fixed-point depth. The integrated build keeps FP32 depth. Of the 80 completed captures, 20 matched the disc output pixel for pixel. In separate simulations of the other 60 captures, changing only depth produced 39 more exact matches. The 21 that still differed were nine Crazy Taxi captures, 11 Marvel captures and one Sonic capture. The 11 Marvel cases had 68 differing pixels in total. In a further fixed-depth control, disabling projected mip selection reduced the difference in Crazy Taxi attract 21 from 25,748 to 136 pixels. It reduced attract 12 from 17,793 to 17,374. The two Marvel cases tested with the same setting did not change.

**Independent video comparison.** For 14 Crazy Taxi and four Shenmue captures with a complete render and a corresponding Flycast video frame, the comparison used the first recorded VIDEO after each SNAP. It expanded RGB565 to 8-bit channels and averaged the absolute channel differences over the frame. City was closer in 11 cases, equal in four and slightly further away in three. The largest RGB565 difference was Crazy Taxi attract 16. Of 307,200 pixels, 220,709 differed from the disc build. Switching only depth to fixed point reduced this to 21 pixels. Against Flycast frame 2681 the FP32 build averaged **10.60** levels of error and the disc build **20.47** on a scale of 0–255. Both still exceeded 29 levels on drive 09. Flycast is an emulator reference and the capture pairing can introduce presentation differences.

### Crazy Taxi shadow experiment

The separate patch allows a producer’s object pointer blocks (OPB) above its ISP parameters on one page. During pickup the parameters span `0x400040–0x49fb00` and the OPB spans `0x49fc00–0x4bbc80`. The existing roster invalidates the first pointer write even though the 1 KiB blocks do not overlap. The trial tracks both write orders, rejects overlaps and preserves invalidation for other producers and external writes. It reproduced the failure on case 1 with the published roster and passed all 13 directed checks with the patch.

| Scene | Restored shadow groups | Before | With patch |
| --- | ---: | ---: | ---: |
| Crazy Taxi driving 04 | 21 | 12.4649 | 3.2155 |
| Crazy Taxi pickup 05 | 20 | 3.0045 | 2.5595 |
| Shenmue close-up 19 | 0 | 2.5410 | 2.5410 |

Values are mean absolute channel error out of 255 against the same Flycast frame. The six output hashes match the disc session’s independent City comparison. The later Shenmue pointer write remains outside the declared pages.

In a standalone `synth -flatten -lut 6` comparison of `fes_holly_modifier_roster`, Yosys `d273c1cb7` mapped 5,629 versus 5,687 LUTs and 9,741 versus 9,752 flip-flops. This gives a relative cost in generic logic. It cannot predict DE25 packing, memory inference or timing. The patch stays outside the branch and all Quartus builds.

**Wider sample.** Across [all 54 captures with reference video](2026-12-12-dreamcast-city-shadows.csv), the experiment reduced mean error on 38 of the 44 Crazy Taxi captures. The remaining six and all ten Shenmue captures kept identical output. No sampled frame had higher mean error. For Crazy Taxi the average fell from 9.730 to 3.702 levels, at a **34.75% increase in total replay cycles**. Across both games cycles rose from 438,745,426 to 558,199,092 (+27.23%). These counts include a complete scene replay and cannot predict hardware FPS.

The largest proportional increase was Crazy Taxi attract 16, from 6,243,079 to 21,391,776 cycles. Drive 19 rose from 10,895,732 to 30,964,941. Profile the extra work per shadow group in these scenes before integrating the patch. Smaller differences are also visible in the timing, including three byte-identical frames that took additional cycles.

### Repeating the checks

The [Holly replay guide](../../sources/misteross/cores/fes-common/rtl/holly/README.md#city-escape-scene-replay) describes how to run both models on a matching `.events` and `.vram64` pair. No game data is part of this branch.

```sh
cd sources/misteross
python3 -B -m unittest discover -s tests -p 'test_dreamcast*.py'
make sim-fes-sh4
make -C cores/fes-common/rtl/holly city-frame-replay-model city-frame-replay-fixed
```

## Physical check and validation

The diagnostic builds used Quartus Pro 26.3, seed 4, the managed wet profile `de25-wet-wip-v1`, `--holly-city` and `--city-preserve-ta-reset`. The source and project checks covered the QSF, generated FP IP and all 11 SDC files. The only constraint-file delta from the WRAM baseline is the disc branch’s additional RGB24 scanout token and synchronizer. The SH-4 and Holly targets remain 200 MHz and 100 MHz.

All slack values are in ns. Each pair is the worst setup and hold slack across corners. Quartus can exit successfully with negative slack. Each result below uses the numeric TimeQuest summaries.

| Source | ALMs / 46,800 | RAM blocks / 358 | DSPs / 188 | SH-4 setup / hold | Holly setup / hold |
| --- | ---: | ---: | ---: | ---: | ---: |
| `013570f88` | 46,343 | 329 | 100 | +0.046 / +0.004 | +0.035 / 0.000 |
| `052968d95` | 46,536 | 333 | 101 | +0.002 / +0.002 | −0.101 / 0.000 |
| `baede304f` (placement failed) | 46,896 | 338 | 101 | — | — |
| `f80c73c79` (placement failed) | 46,825 | 338 | 101 | — | — |

`052968d95` (build `426e615a8039856a60d6332446c09def`) missed Holly setup at 133 endpoints, with −7.911 ns total negative slack. The worst path starts at region state bit 5 and ends at a retimed copy of `wide_x[0]`. There was no timing exception on that path.

`baede304f` (build `fc3412a828ecb10a06805638e3a4e463`) stopped before routing. Quartus error 22191 reports **4,721 LABs required for 4,680 available** at the highest packing effort. Its QSF bytes matched `052968d95`. There is no TimeQuest result for this revision.

The provisional ALM count is a separate estimate. It rose by 360, from 46,536 to 46,896. Across the whole chip, usage increased by 61, the estimate recoverable by denser packing fell by 260, and input limits made another 39 unavailable. The block memory payload stayed at 1,807,640 bits. The incomplete placement cannot assign the shortfall to a single module.

The WRAM session tested a single-addition rounding change (`a8aadffde`) separately on `baede304f` with the same seed and clocks. It recovered 23 LABs, leaving **4,698 / 4,680** despite an estimate of 46,695 ALMs. On `052968d95` the same rounding change (`420786806`) raised the required ALMs to 46,804 and failed placement at 4,711 LABs, so it could not establish a timing improvement. These experiments and the later carry-chain follow-up are outside the integration.

**Latest combined build.** Quartus stopped on `f80c73c79` (build `21cac85eb28d4e5304c32b7ace8712ec`) with error 22191 at 4,710 LABs. This requires 11 fewer LABs than `baede304f`. The six changed staged inputs relative to `baede304f` are the frame, opaque, region, TA, texture and tile RTL. The two-frame model shares 93 source files byte for byte with this project, including the derived sampler.

**Controlled WRAM comparison.** The shared converter (`1d92e780f`) needed 4,707 LABs on `baede304f`, still 27 over capacity. On `f80c73c79` the same converter (`dfde23587`, build `992dfbe1b4365248292bff0557b5c2d8`) needed 4,715 LABs and 46,846 ALMs. The trial added 5 LABs and increased the provisional count by 21 ALMs. Only `dreamcast/fes_holly_region.sv` differed among 395 staged files. Both builds used the same Quartus tools, project settings, 11 SDCs and generated FP inputs, with 338 M20Ks and 101 DSPs. No timing comparison is possible after failed placement.

**Checks.** All 194 Dreamcast tests passed on `f80c73c79`, including the staged sampler and framebuffer reset regression. Both City replay models built. The full `make sim-fes-sh4` target passed, including AICA SDRAM, SH-4 and all 26 Holly benches. That target uses the derived sampler for the affected benches. The initial stock setup failed on missing City ports and lint. The updated Makefile selects the derived sampler for nine benches with assertions and default Verilator warnings. The remaining targets keep their existing flags, including the stock texture-stream test.

The earlier combined revision passed the SH-4 one-hot suite, six identity and 36 display tests, the DE25 runtime menu test and seven board targets covering the mailbox, framebuffer tooling, burst writes, live video and WRAM streaming, writeback and clearing. The newer renderer changes no CPU, bus, drive, runtime or board interface source.

The first CI run used Verilator 5.054, which flagged `PROCASSINIT` in the quad LOD bench after the local suite passed on 5.032. A two-state clock removed the conflicting declaration initializer. The targeted test reproduced the failure on 5.054 and passed after the change, then all of `make sim-fes-sh4` passed locally on that version with warnings enabled. The bench is excluded from the staged FPGA sources.

**Repository checks.** `make check` passed on `f80c73c79`. The broader `make test-changed` run from `ee2c7ee15` to `052968d95` timed out after 75½ minutes during the FPGA module suite, at the PC/XT simulation. The two selector suites, whitespace checks, 3,131 parent tests (26 skipped), host and runtime stages had passed. Eight FPGA tests had reported errors or failures with the system tools. Six passed separately with newer Yosys or Verilator. Both C64 synthesis checks reached their time caps with the pinned Yosys. The broader run remains incomplete.

In a separate run of the remaining affected simulations, PC/XT passed with the newer Verilator. Atari ST, PC/XT DOS and C64 reached their time caps. The batch ended during Spectrum before ZX81 started. These results leave the full repository run open.

**Next integration step.** Recover packing margin on the full renderer. Check one area change at a time against the same seed 4 control. A candidate needs a complete fit, multicorner timing, the physical route checks and an exact package before a hardware comparison. Keep the CPU and Holly clocks and all package checks intact. No FPGA image was assembled or installed and no kit was claimed for these integration trials.
