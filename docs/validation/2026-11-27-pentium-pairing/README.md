# A second integer slot or more x87 overlap on DE25

The proposed DE25 Pentium-compatible core could spend logic on a second integer issue slot or on letting more independent x87 operations proceed. The full 111.905 MHz 486DX machine already reached 45,205 of 46,800 ALMs in its fullest reported fit. This experiment measures what each change could buy on Doom and Quake before budgeting a prototype. [486DX fit](https://github.com/DeanoC/fes/pull/2264)

## Which prototype to fit

**Fit the x87 prototype first.** In Quake after the first sampled rendered frame, x87 alone blocked issue on 528,526,285 clocks. The restricted integer slot found 15,200,990 candidate pairs in that same interval. At the C28 clock, recovering 2.88% of those x87 stall clocks would equal the integer slot's best case of one saved clock per pair. The integer slot's best case in Doom H2 was 2.53% of clocks. [Verified counters, inputs and digests](c28-replay.json)

| C28 window | Clocks | Retirements | Eligible pairs | Pairs per 100 retirements | Max clocks saved by pairing | Sole x87 stall clocks (% of window) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Doom G4 H2, x87 off | 55,952,384 | 31,690,474 | 1,415,435 | 4.47 | 2.53% | 0 (0.00%) |
| Quake G5, full 20 s | 2,238,095,296 | 640,601,632 | 39,229,579 | 6.12 | 1.75% | 587,630,856 (26.26%) |
| Quake G5, from first sampled render | 1,063,095,232 | 249,801,864 | 15,200,990 | 6.09 | 1.43% | 528,526,285 (49.72%) |

Each pair consumes two adjacent retirements. The shares of retired instructions in candidate pairs are 8.93%, 12.25% and 12.17%, respectively. At one saved clock per pair with other costs fixed, the corresponding break-even clocks for a dual-issue fit are 109.07, 109.94 and 110.30 MHz against the 111.905 MHz C28 baseline.

| Sole x87 stall clocks by observed hold condition | Full Quake | From first sampled render |
| --- | ---: | ---: |
| Waiting for a prior operation only | 512,929,110 | 462,843,479 |
| Waiting for a store value only | 33,087,994 | 29,633,155 |
| Both prior operation and store value | 41,613,743 | 36,049,651 |
| Pending control only | 9 | 0 |

The first prototype should target the wait for a prior x87 operation. Quake already issued a non-ESC, non-WAIT micro-op during x87 work on 20,398,630 clocks of the rendered interval. Of its 528,526,285 sole-stall clocks, the probe identified 275,846 with a true stack-register read-after-write dependency and 363,819 without one in the covered register-arithmetic forms. The other 527,886,620 lack a dependency classification. Even recovering all 363,819 clocks in the no-RAW class would save only 0.034% of the interval.

A second full Quake replay counted the older and waiting opcodes when the prior-operation hold was asserted, including simultaneous store-value holds. In the rendered interval it attributed 456,079,052 of 498,893,130 such clocks. The remaining 42,814,078 lacked a live pair. The largest group was `FMUL m32real` followed by `FXCH ST(1)` (31,064,223 clocks). Next came `FMUL m32real` followed by `FLD m32real` (14,621,255). Both pairs depend on the stack contents or its mapping. The first experiment should shorten multiply completion latency and measure how many of those wait clocks it actually removes. Every original counter in both windows and the complete historical CPU profile reproduced. [Opcode counts](c28-quake-opcodes.json)

### First prototype fit

On the C28 whole machine, the prototype issues a normalized multiply to the backend in `A_OP`, one clock earlier when the backend is ready. Backpressure still uses the existing `B_ISSUE` handshake. Apply the diagnostic patch to replay revision `35b061f58b`. The host x87 unit suite passed all 18,337 cases. [Prototype patch](c28-early-fmul.patch)

Quartus Pro 26.3 seed 1 passed the board producer at 111.905 MHz using 45,116 of 46,800 ALMs (1,684 free). All 165 timing summary rows passed. The single seed establishes fit feasibility. Multi-seed qualification and kit acceptance remain open. [Fit receipt](early-fmul-seed1.json)

### Quake throughput with the board CPU settings

The early multiply prototype ran **0.651% faster** across 108 matched `demo1` timedemo frame intervals in whole-machine RTL simulation. At 111.905 MHz, C28 took **1,136,779,294 clocks (10.632 fps)** and the prototype took **1,129,428,328 clocks (10.701 fps)**. That saves 7,350,966 clocks. This measures the combined effect on gameplay throughput, including other machine stalls. [Frame cycles, capture hashes and build identities](board-quake-result.json)

Both arms used the board DX cache configuration, `I486=1`, x87 enabled, a level-4 Bochs boot oracle and the same clock, firmware and hash-checked census disk. Both ran entirely in RTL after the same prompt handover. The host probe observes the unmodified DOS executable at its timedemo frame gate (EIP 0x3ab3, immediately after Quake stores the host frame number in `td_lastframe`) and its successful demo-message read (EIP 0x3ba7). Both complete 20-second windows read the same first 114 message payloads from the pinned 975-message demo. Timing starts at frame boundary 1, omitting the first interval, and ends at 109, the last common boundary. The displayed images matched byte for byte at both endpoints and at 95 of the 109 measured boundaries. The capture samples the most recently published display buffer. The result covers this demo segment in the board-configured model. Physical board throughput remains unmeasured.

To reproduce, apply the prototype patch in a second C28 checkout. Run `board_quake.py --source CHECKOUT --output NEW_DIRECTORY --drives CENSUS_DISKS --cache-root LOCKED_TOOLS` once per checkout. Extract `demo1.dem` from the bench disk's Quake PAK0 and run `board_quake_result.py demo1.dem C28_OUTPUT PROTOTYPE_OUTPUT` to verify messages and endpoints and report the equal-frame result.

### Restoring the C28 integer path

**Restore the 16 KiB four-way L1 data cache first.** It improved Quake throughput by 2.644% and the full machine passed its C28 seed-1 fit without a transcendental-engine change. These are independent restorations to C28 with its original x87. Each row measures the same 108 intervals from demo frame boundary 1 to 109 at 111.905 MHz. [Benchmark receipt](c28-restorations.json)

| Single change | Machine clocks | Frames/s | Throughput gain |
| --- | ---: | ---: | ---: |
| C28 control | 1,136,779,294 | 10.632 | — |
| Load forwarding | 1,133,057,818 | 10.666 | 0.328% |
| 16 KiB L1D | 1,107,496,078 | 10.913 | 2.644% |
| 16 KiB L1I | 1,133,935,979 | 10.658 | 0.251% |

All arms consumed the original demo payloads in order and ran with zero oracle fallback steps after handover. The L1D and L1I runs matched both C28 endpoint images. The forwarding run differed at boundary 109. Across boundaries 1–97, where all four arms matched both endpoint images, the gains were 2.511% for L1D, 0.325% for forwarding and 0.221% for L1I. The ordering holds on both intervals.

The L1D winner used 45,634 of 46,800 ALMs (1,166 free) in Quartus Pro 26.3. This is one whole-machine seed. Multi-seed timing and physical Quake throughput remain open. [Fit receipt](l1d-seed1.json)

For each arm, run `restore_c28.py CHECKOUT forwarding|l1d|l1i` in a separate clean checkout of the historical source and commit its single change. Run the board benchmark above, then `compare_c28_restorations.py demo1.dem C28_OUTPUT FORWARDING_OUTPUT L1D_OUTPUT L1I_OUTPUT`.

## Renderer loops

| Work examined | Result | Scope |
| --- | --- | --- |
| Doom column renderer | One eligible pair in a 15-instruction loop. Its two PCs account for at most 524,960 pairs or 1.05% of a 50-million-clock DX window, assuming one saved clock per pair. | Original shareware instructions matched against the earlier DX site profile. The 15 sites account for 27.79% of retirements. |
| Doom span renderer | Zero eligible pairs in the 16-instruction loop. | One pass through the same executable's loop. |
| Quake textured span | Twelve eligible pairs in 114 instructions on the continuing eight-pixel path, twelve in 108 on the path leading to the last pixel. | Two paths in id Software's i386 renderer, also matched in the DOS executable. The continuing path executes 30 integer or control instructions after issuing a divide. |

The static paths explain which operations the classifier accepts. The full replay above measures how often the running workload actually presents a pair. [Doom loop evidence](doom_column/results.md) · [Quake span evidence](quake_span/README.md)

## Full replay

**The published game replay and the fitted board have different CPU identities.** The original runner uses the DX caches and load-forwarding changes at the C28 clock, but it elaborates the standalone CPU with its default `I486=0`. It enables x87 for Quake only. The board package sets `I486=1` and `X87_PRESENT=1`. This experiment preserves the published settings for its profile comparison. Doom serves as an x87-off control. A production-DX speed claim needs measurements with the board settings. [Historical game setup](https://github.com/DeanoC/fes/blob/35b061f58bfb2c97eb143a00fdb35818e0a67594/docs/validation/2026-11-25-de25-486dx-clock/sim_games.py#L127) · [CPU compilation](https://github.com/DeanoC/fes/blob/35b061f58bfb2c97eb143a00fdb35818e0a67594/docs/validation/2026-11-25-de25-486dx-clock/sim_games.py#L293) · [Board parameters](https://github.com/DeanoC/fes/blob/35b061f58bfb2c97eb143a00fdb35818e0a67594/sources/misteross/boards/de25nano/pc386/build.py#L202)

Run the script from this directory against a separate checkout of the post-F3 C28 replay revision `35b061f58bfb2c97eb143a00fdb35818e0a67594`. It uses the original game launch arguments, firmware, memory model, clock and hash-checked game disks. Output goes to a fresh directory. Each workload writes its original CPU profile, online counters, and a verified result after checking the profile digest and window. `--workload doom` and `--workload quake` are supported separately.

```sh
python3 replay.py --source /path/to/fes-c28 --drives /path/to/census-disks \
    --cache-root /path/to/locked-tools --output /path/to/new-output
```

- **Doom** uses the second half of the one-second DX window after flip 40. The historical site-count exercise above uses a different DX revision and clock.
- **Quake** uses all 20 seconds of the RTL replay, from cycle 503,571,519 to 2,741,666,815. A separate count starts at cycle 1,678,571,583, when the first sampled frame shows the rendered demo. The full and latter windows overlap and must be interpreted separately.
- **Integer pairing** consumes adjacent retired instructions greedily. V accepts simple unprefixed register moves, arithmetic and comparisons. U additionally accepts simple MOV loads and stores. The model rejects register and status-flag conflicts, including partial-register aliases. Unsupported instructions, faults and control-flow boundaries break pairs. This is the proposed small V slot. A full P5 would admit different pairs.
- **x87 stalls** count machine clocks when x87 was the sole local issue blocker, while recording idle/parked clocks, competing blockers and integer issue during x87 work separately. For two supported non-popping register arithmetic operations, the probe distinguishes read-after-write stack-register dependencies from other serialization. All other forms retain an explicit unclassified count. Speculative work, memory latency and ordered retirement can constrain how many of these clocks a redesigned unit could recover.

Pair eligibility and sole-blocker samples measure different events in the same execution. Their percentages cannot be added to predict a speedup.

## Checks

The fetched opcode, ModR/M, SIB, prefix count, mode and length travel through the simulation CPU to writeback. This allows the trace to follow the bytes actually executed under paging and self-modifying code. The host tests cover partial-register aliases, cache/address operands, control-flow and profile-window boundaries, parked clocks and x87 stall accounting. The compact fetch tag produced identical classifier results to full bytes on 5,898,240 inputs.

slang 12.2 elaborated the original C28 CPU and the instrumented CPU, each with both ISA settings, with zero errors or warnings. The bound probe was present in the elaborated design. On Powerboat, the instrumented RTL completed both replays with zero oracle fallback steps after handover. The complete Doom and Quake CPU profiles matched their published SHA-256 digests, as did the Doom H2 window and the three published Quake frame checkpoints. All 25 raw Quake frames matched the retained C28 control. The unpaged retire crosschecks found zero disagreements in either game. Full Quake had 3,627 untagged ordinary retirements, including 1,116 in the rendered interval. These break the pair stream. [Doom reference](https://github.com/DeanoC/fes/blob/122b82c4e78ed08b8a011993c9d0af99ecf85d04/docs/validation/2026-11-25-de25-486dx-clock/sim-c28-f3-g4.json) · [Quake reference](https://github.com/DeanoC/fes/blob/122b82c4e78ed08b8a011993c9d0af99ecf85d04/docs/validation/2026-11-25-de25-486dx-clock/quake-c28-f3-full.json)
