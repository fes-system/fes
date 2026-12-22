# DE25 Pentium-class resource fits

The diagnostic arms use the DE25 `A5EB013BB23BE4SCS`. Performance fits use a
111.904762 MHz AT motherboard clock. The executable boot board also has a
61.437908 MHz bring-up profile. They retain the board's HPS DDR
window, firmware ROMs, VGA capture, 720p presenter and audio. Each omits
the 486DX CPU and its 32 KiB physical read cache.

| Arm | Hardware under measurement |
| --- | --- |
| `shell` | A 512-bit shift register drives distinct CPU-side signals and samples the dynamic responses to keep the shell interfaces live. |
| `lean` | The same shift register and endpoint ID as `shell`. Removes the EMS board. CMOS advertises zero EMS pages. The floppy drives (A: 1.44M, B: 1.2M, boot from A: then C:) and ATAPI CD-ROM stay, as on the DE25 pc386 board. |
| `scalar` | The cached execution engine owns the 128-bit Avalon ROM/RAM path, with the second integer slot tied low at synthesis. |
| `boot` | The executable scalar/P5 CPU exclusively drives the lean AT motherboard. Uses the same reset ROM, memory, byte I/O, IRQ boundary and DMA connections as the whole-machine boot simulation. |
| `paired` | The scalar arm's hardware and endpoint ID with the second slot tied high. The comparison checks that the tie accounts for the entire machine-netlist difference. |

The scalar and paired slice arms include fetch alignment and the CPU's I/D caches. They
use synthetic cold-start, I/O, IRQ, DMA and MMIO stimulus. These fits
measure physical area and timing. DOS boot, gameplay, sealing and kit
testing require the complete runtime machine. The boot arm measures the actual
guest CPU and its implemented system features. The shell total includes the
stimulus generator. CPU headroom estimated by subtraction depends
on packing and routing once the CPU and peripherals share the fabric.

The [measurement receipts](measurements) contain the physical results and
input hashes. The revised scalar receipt covers project staging for the
paired iteration. Only a receipt carrying a fitter resource summary and
TimeQuest results has a completed route.

## Seed 2 results

| Board and CPU | ALMs needed / 46,800 | M20Ks / 358 | DSPs / 188 | Machine setup at 111.905 MHz | Machine hold | Restricted Fmax estimate |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Full shell | 17,313.5 | 111 | 21 | +1.061 ns | 0.000 ns | 127.11 MHz |
| Lean shell | 16,328.2 | 109 | 20 | +1.109 ns | 0.000 ns | 127.76 MHz |
| Full shell with scalar CPU slice | 26,636.3 | 123 | 30 | −7.907 ns | +0.001 ns | 59.37 MHz |
| Full shell with paired CPU slice | 28,572.6 | 123 | 30 | −15.183 ns | 0.000 ns | 41.46 MHz |
| Full shell with revised paired slice | 28,076.4 | 123 | 30 | −9.195 ns | +0.001 ns | 55.15 MHz |
| Executable lean boot board at `6f135359d6` | 27,784.5 | 121 | 29 | −7.534 ns | +0.001 ns | 60.72 MHz |
| Executable lean boot board at `dd158c082d` | 28,680.9 | 122 | 29 | −5.427 ns | 0.000 ns | 69.62 MHz |
| Executable lean boot board at `fb9e9b34fa` | 30,809.0 | 123 | 29 | −7.285 ns | +0.003 ns | 61.65 MHz |
| Same `fb9e9b34fa` board with cache lookup patch `2c45c39fef` | 29,464.4 | 123 | 29 | −5.688 ns | +0.001 ns | 68.38 MHz |
| Executable `559a4f5c03` | 30,118.4 | 123 | 29 | −5.926 ns | +0.003 ns | 67.29 MHz |

All reported timing rows passed for both shell-only builds. Removing
EMS and the floppy hardware together saved 985.3 ALMs, two M20Ks and
one DSP at this seed. All three execution-slice builds failed machine setup.
The original scalar and paired worst paths started in the instruction
line buffer and ended at x87 dispatch or operand capture. Registering
the RAM response and revising the integer execution path moved the
paired limit to an 18.476 ns path from the fetch buffer to the D-cache.

The executable boot board at `6f135359d6` left 19,015.5 ALMs available. Its worst path
ran from the scalar instruction pointer to the fetch line buffer, with
16.362 ns of data delay. This build failed the 111.905 MHz setup gate.
It includes the BIOS reset sequencer, integer/x87 execution, coherent DMA,
real byte I/O, the interrupt boundary and the complete lean motherboard.
The snapshot stops at an enabled external interrupt. The receipt records
timing on the routed design. The board has no timedemo or kit result.

At `dd158c082d`, the machine setup deficit fell by 2.107 ns. The
longest data path still began at the scalar instruction pointer and now
ended in the fetch alignment shifter after 14.411 ns. TimeQuest traced 21
logic levels through aligned instruction bytes, fast operand decode, scalar
arithmetic and range checking, and the U/V next-PC mux. The fit used
896.4 additional ALMs and one additional M20K, leaving 18,119.1 ALMs.
The seed, clock, routed QSF and AT netlist matched the earlier boot board.
The new revision changed the scalar instruction packet and ISA support,
x87 stores and D-cache write-through hits. It also generated a new embedded
build ID. The measurement covers those changes together. [Routed receipt](measurements/boot-dd158c08-seed2.json)

At `fb9e9b34fa`, the scalar sequencer and x87 read their operands
independently from the same architectural register file. The board also
includes the intervening PIC, scalar firmware execution and cache changes.
Eight staged files differed from `dd158c082d`, including its AT netlist.
With the same clock, seed and routed QSF, the integrated board used
2,128.1 more ALMs and one more M20K. Its setup deficit grew by 1.858 ns.
The worst path moved to the fast pipeline. It ran from locked fetch bytes
through U instruction length, V decode and pairing, memory operand
selection and effective-address calculation, then through cache lookup to
the RAM bus-line register. TimeQuest reported 27 logic levels and 16.258 ns
of data delay. The fit leaves 15,991 ALMs available. [Routed receipt](measurements/boot-fb9e9b34-seed2.json)

Applying only the registered cache lookup patch `2c45c39fef` to the
`fb9e9b34fa` executable board saved 1,344.6 ALMs and improved setup slack
by 1.597 ns at seed 2. Three of the 155 prepared project files changed.
The embedded ID, motherboard netlist, routed QSF and all 24 recorded SDC
files matched. The worst path now starts in AT memory region and read-data
selection, runs through scalar arithmetic, instruction-pointer selection and
fetch alignment, and ends in fast integer decode. TimeQuest reported 25 logic
levels and 14.694 ns of data delay. This route still misses the 111.905 MHz
constraint by 5.688 ns. [Matched route receipt](measurements/boot-fb9e9b34-cachelookup-seed2.json)

The executable board at `559a4f5c03` includes the BIOS indirect control transfers, string copies and scans, flat dword stack operations, and the revised AT read response. At seed 2 it used 30,118.4 ALMs, 123 M20Ks and 29 DSPs. Machine setup was −5.926 ns at 111.905 MHz and hold was +0.003 ns. The restricted Fmax estimate was 67.29 MHz. The 24-level limiting path ran from scalar IP bit 4 to the memory controller with 14.532 ns of data delay. Later ATA string I/O, integer division, partition-loader and x87 status changes require their own route. [Executable board receipt](measurements/boot-559a4f5c-seed2.json)

## Executable board at 61.438 MHz

At revision `64dd21ffb6`, Quartus Pro 26.3 routed the kernel-banner board at seed 2. TimeQuest reported machine setup **+0.068 ns** and hold **+0.004 ns**, and a restricted Fmax of **61.70 MHz**. All 166 timing checks passed. The fitted machine, audio and video PLL periods were 16.276, 81.382 and 13.468 ns. The fit used 31,345.8 of 46,800 ALMs, 123 M20Ks and 29 DSPs.

The limiting path goes from the scalar instruction pointer to the AT memory address register, with 28 logic levels and 15.891 ns of data delay. This is the path to revisit when raising the clock after DOS and Quake run. The package-signoff parser reports nine unreviewed Design Assistant rules and zero waivers. This result covers one diagnostic route. Kit boot and timedemo acceptance remain open. [Routed receipt and signoff inventory](measurements/boot-64dd21ff-bringup-seed2.json) · [Simulated FreeDOS boot from the same source](../../../../../docs/validation/2026-12-02-pcp5-boot-reference/bringup-banner.json)

Revision `e567293f4c` reached the FreeCOM prompt in whole-board simulation with the writable-directory DOS fixture. Its seed-2 fit used 32,877.6 ALMs, 123 M20Ks and 29 DSPs. TimeQuest reported **−0.377 ns** setup and **+0.001 ns** hold at the same clock, with a restricted Fmax of **60.05 MHz**. The failed setup path crossed fetch alignment, U/V decode and the AT data-cache address. Of 166 timing rows, one failed. Eleven Design Assistant rules still require review. [Routed receipt and simulation boundary](measurements/boot-e567293f-bringup-seed2.json)

The matched seed-2 reroute at `9d7387f109` changed only the unpaged data-cache lookup to use the registered AT address. Setup improved by **0.393 ns** to **+0.016 ns**. Hold was **+0.001 ns**, all 166 timing rows passed, and restricted Fmax reached **61.50 MHz**. The fit used 33,038.1 ALMs, 123 M20Ks and 29 DSPs. The worst path now runs from the scalar handoff state to the U/V next-PC register through 24 logic levels. The diagnostic has nine unreviewed Design Assistant failures and zero waivers. The package parser also rejected the comma-formatted violation count in the design-rule inventory. Whole-board simulation reached the FreeCOM prompt on the same revision. [Matched route, raw report hashes and board result](measurements/boot-9d7387f1-bringup-seed2.json)

The expanded CPU at `2e506ecde0` routed with the same clock and seed after staging its x87 ROM with Agilex M20K hints. It used 40,970 ALMs, 130 M20Ks and 29 DSPs. Setup was **−2.600 ns** and hold was **+0.002 ns**, with restricted Fmax **52.98 MHz**. The one failed timing row includes the protected gate stack-address calculations in its 30-level critical path. Eleven Design Assistant rules also remain open. The same CPU revision reached FreeCOM, echoed typed text and accumulated ten mouse packets in the input fixture before encountering a separate guest instruction stop. [Route, ROM derivation and same-revision simulation](measurements/boot-2e506ecd-bringup-seed2.json)

Revision `6daea1fc2e` adds privileged stack switching and registers each gate frame slot before checking its address. At 61.438 MHz its seed-2 fit used 41,908 ALMs, 130 M20Ks and 29 DSPs. TimeQuest reported **−9.304 ns** setup and **−2.721 ns** hold, with seven failed timing rows and a restricted Fmax estimate of **39.09 MHz**. The 39-level setup path ran from the U/V PC through address generation to the fetch-window hold register. The worst hold path crossed from the pixel counter copy to the machine counter snapshot. Ten Design Assistant rules remain open. The same revision booted FreeCOM and echoed typed input in simulation. [Routed receipt and raw report hashes](measurements/boot-6daea1fc-bringup-seed2.json)

Revision `799a6232eb` includes the remaining Quake timedemo instruction forms, the separate gate bus mux and an x87-only operand range check. Its seed-2 route at 61.438 MHz used 42,191.1 ALMs, 130 M20Ks and 29 DSPs. TimeQuest reported **−7.477 ns** setup and **+0.002 ns** hold. The remaining failed timing row includes a 37-level path from the U/V PC through instruction fetch and the x87 operand handshake to an x87 condition-code register. Restricted Fmax was **42.10 MHz**, and ten Design Assistant rules remain open. The same revision booted FreeCOM and echoed typed input in simulation. [Routed receipt and raw report hashes](measurements/boot-799a6232-bringup-seed2.json)

Revision `b873b67a3a` separates x87 operand size from store exceptions and removes memory handshakes from the register-only condition-code writes. Its seed-2 route at 61.438 MHz used 42,447.9 ALMs, 130 M20Ks and 29 DSPs. TimeQuest reported **−6.701 ns** setup and **0.000 ns** hold, with one failed timing row and ten unreviewed Design Assistant rules. The 34-level limiting path includes the ITLB, x87 address formation and operand check before an x87 register update. The restricted Fmax estimate was **43.52 MHz**. The same revision reached the FreeCOM prompt in simulation. [Routed receipt and raw report hashes](measurements/boot-b873b67a-bringup-seed2.json)

Revision `db470da143` registers the bounded x87 memory operand before its segment-limit check. At 61.438 MHz the seed-2 fit used 42,556.6 ALMs, 130 M20Ks and 29 DSPs. TimeQuest reported **−4.075 ns** setup and **+0.001 ns** hold, with one failed timing row and nine unreviewed Design Assistant rules. The 35-level setup path passes from the U/V PC through the ITLB and x87 store dispatch into the integer stop and next-PC logic. The restricted Fmax estimate was **49.14 MHz**. The same revision booted FreeCOM and echoed typed input. [Routed receipt and raw report hashes](measurements/boot-db470da1-bringup-seed2.json)

Revision `1bf985b228` tests the signed integer conversion range before selecting the x87 store width. At 61.438 MHz the seed-2 fit used 42,641.8 ALMs, 130 M20Ks and 29 DSPs. TimeQuest reported **−4.089 ns** setup and **+0.001 ns** hold, with one failed timing row and eleven unreviewed Design Assistant rules. The ten worst setup paths now end at the same x87 arithmetic operand register. The worst passes through the ITLB, x87 format selection and operand normalization across 36 logic levels. The restricted Fmax estimate was **49.10 MHz**. The same revision booted FreeCOM and echoed typed input. [Routed receipt and raw report hashes](measurements/boot-1bf985b2-bringup-seed2.json)

Revision `25f311eebb` starts integer widening before x87 format selection and derives the format from the raw instruction bytes. The seed-2 fit at 61.438 MHz used 41,940.2 ALMs, 130 M20Ks and 29 DSPs. TimeQuest reported **−3.174 ns** setup and **0.000 ns** hold, with one failed timing row and ten unreviewed Design Assistant rules. The 35-level setup path passes through both U/V instruction lengths and the paired next-PC logic. The restricted Fmax estimate was **51.41 MHz**. Whole-board simulation reached FreeCOM, echoed typed input and recorded all ten mouse packets. The input diagnostic then stopped at its `ROL AX,4`. [Routed receipt and raw report hashes](measurements/boot-25f311ee-bringup-seed2.json)

Revision `d6afbe6687` calculates the bytes available to V during its decode and derives operand length directly from ModR/M and SIB. The seed-2 fit at 61.438 MHz used 42,488.5 ALMs, 130 M20Ks and 29 DSPs. TimeQuest reported **−3.012 ns** setup and **+0.005 ns** hold, with one failed timing row and eleven unreviewed Design Assistant rules. The limiting path still traverses both decoders and the paired PC selection, now across 33 logic levels. The restricted Fmax estimate was **51.85 MHz**. The same revision reproduced the FreeCOM, keyboard and mouse diagnostic boundary. [Routed receipt and raw report hashes](measurements/boot-d6afbe66-bringup-seed2.json)

Revision `5002cfa792` separates instruction length from operand decode. The seed-2 fit at 61.438 MHz used 42,280.9 ALMs, 130 M20Ks and 29 DSPs. TimeQuest reported **−3.238 ns** setup and **0.000 ns** hold, with one failed timing row and twelve unreviewed Design Assistant rules. The worst 37-level path now runs through the ITLB, x87 status-store dispatch and the U/V next-PC logic. The restricted Fmax estimate was **51.25 MHz**. The same revision reproduced the FreeCOM, keyboard and mouse diagnostic boundary. [Routed receipt and raw report hashes](measurements/boot-5002cfa7-bringup-seed2.json)

Revision `b5aa2b9d8b` gives `FNSTSW AX` a dedicated low-half EAX write. The seed-2 fit at 61.438 MHz used 42,737.1 ALMs, 130 M20Ks and 29 DSPs. TimeQuest reported **−3.547 ns** setup and **+0.001 ns** hold, with one failed timing row and nine unreviewed Design Assistant rules. The worst 34-level path crosses the ITLB, general x87 request dispatch and unpaged AT memory arbitration. The restricted Fmax estimate was **50.45 MHz**. The same revision reproduced the FreeCOM, keyboard and mouse diagnostic boundary. [Routed receipt and raw report hashes](measurements/boot-b5aa2b9d-bringup-seed2.json)

Revision `28d8d5a1c3` captures unpaged CPU memory requests at arbitration. The seed-2 fit at 61.438 MHz used 41,912.4 ALMs, 130 M20Ks and 29 DSPs. TimeQuest reported **−3.835 ns** setup and **−2.751 ns** hold, with three failed timing rows and twelve unreviewed Design Assistant rules. The 32-level setup path passes through scalar effective-address generation before memory multiply dispatch. Two attached-clock display and mailbox return paths failed their existing minimum-delay requirements. The restricted Fmax estimate was **49.72 MHz**. The same revision reproduced the FreeCOM, keyboard and mouse diagnostic boundary. [Routed receipt and raw report hashes](measurements/boot-28d8d5a1-bringup-seed2.json)

Revision `4208935c26` restored the RTL bytes from `d6afbe6687`, the best measured seed-2 setup result among these executable-board fits. It retains the original 16-pixel Quake span check and the DMA handshake sampling correction in the AT IRQ test. The restored source passed the P5 simulation suite, all three Quake span targets and Pentium lockstep. The full 61.438 MHz sound-on timedemo uses its own frozen `0ff834ef83` whole-board build. [Quake run and workload checks](../../../../../docs/validation/2026-12-02-pcp5-quake-host/summary.md)

## Reproduce a project

From `sources/misteross`, prepare the locked
`build/firmware/pc386/pc386-rom.hex` using
`scripts/build_pc386_firmware.py`. Supply the DE25 vendor archive and
the pc386 recipe's authenticated toolchain cache. The Git revision
selects the original motherboard and shared x87 sources. For CPU
comparisons, freeze the five execution-engine files together and use
the same directory for both arms. Each receipt records their SHA-256
digests. Use a fresh output directory for each project.

```sh
fit=boards/de25nano/pcp5/fit_shell.py
common=(--project-only --seed 2 --vendor-archive "$vendor_zip" --cache-root "$tool_cache")

python3 "$fit" "${common[@]}" --arm shell --output "$runs/shell"
python3 "$fit" "${common[@]}" --arm lean --full-shell-control "$runs/shell" --output "$runs/lean"
python3 "$fit" "${common[@]}" --arm scalar --engine-dir "$engine_snapshot" --output "$runs/scalar"
python3 "$fit" "${common[@]}" --arm paired --engine-dir "$engine_snapshot" \
  --scalar-control "$runs/scalar" --output "$runs/paired"

python3 -m unittest -v boards.de25nano.pcp5.test_fit_shell boards.de25nano.pcp5.test_lean
```

To reproduce a measured project separately, add `--replay FILE` to its
staging command and supply its original `shell-fit.json`. This verifies
the seed, fixture, motherboard, clock and CPU source hashes, uses the
same embedded diagnostic build ID, and checks the newly elaborated
machine against the recorded netlist digest. The paired and lean
comparisons still require their corresponding staged controls.

## Stage the executable motherboard

Select the commit used for the full-system boot simulation. The command
reads the AT wiring, lean profile, CPU RTL and five x87
dependencies from that commit. Yosys elaborates the AT fabric with the
CPU port declaration. Quartus compiles the real CPU behind those ports.
The standalone project has no synthetic stimulus generator.

```sh
python3 boards/de25nano/pcp5/fit_boot.py --revision "$boot_commit" --seed 2 --clock bringup \
  --vendor-archive "$vendor_zip" --cache-root "$tool_cache" --output "$runs/boot"
python3 -m unittest -v boards.de25nano.pcp5.test_boot
```

Executable fits default to the bring-up profile. Use `--clock performance`
for the 111.904762 MHz target, `--clock c51hc` for the package profile
(the high-clock RTL at the bring-up clock), `--clock c48` for the
65.277778 MHz margin check, or
`--clock target100` for the 101.075269 MHz candidate. The package profile and every
profile faster than bring-up select the high-clock RTL (`PCP5_HIGH_CLOCK`:
registered U/V decode and AT fetch translation) and the video mailboxes,
which carry the video-to-machine crossings in dual-clock M20Ks. The fabric
crossings missed hold by about 2.8 ns in every high-clock fit, where clock
skew put their hold requirement above the fitter's 3 ns hold-fix limit. The package producer derives the same
mailboxes and display reply, and its fit gate requires each placed as a
dual-clock M20K. Each
profile's PLL keeps the VCO (M=188, N=3) and the audio divider (C1=255),
and its generated reset parent is reviewed and pinned with
`fit_shell.py --observe-clock-parent`. The fes.pcp5 package uses
`clocks.PACKAGE_PROFILE` (c51hc, 61.437908 MHz); the same head is also fitted at c48 to show its margin, and target100 is not a timing-closure claim. The bring-up profile
selects the 61.437908 MHz machine PLL in both the FPGA and the whole-board
simulator. VGA needs two machine cycles for each 28.322 MHz dot, so its current
minimum is 56.644 MHz. Both profiles retain the HDMI pixel clock and I²S master
clock. The guest-rate generator derives PIT, DMA, VGA, RTC and audio enables
and the ATA reset interval from the selected frequency. Replay uses the clock
profile recorded for that project.

The test compares the six derived motherboard RTL files, including
the complete CPU connection, against the actual simulation inputs.
The boot receipt records each digest. Use `--replay` and the boot
receipt for an exact netlist and embedded-ID check when restaging.

For the matched cache experiment, copy the original prepared `fb9e9b34fa`
project before generation. From its `combined/hps/project/fes_mailbox`,
apply the three-file Git diff from `2f01de2cc2` to `2c45c39fef` with
`git apply -p6`. Update the three engine source hashes in `shell-fit.json`
and their staged source hashes in `snapshot.json` and `combined/hps/inputs.json`.
Check the project and patch digests in the matched receipt. The archived Qsys
script embeds the original absolute project path. Run the leased command
below inside a private `bwrap --bind / / --dev-bind /dev /dev --bind
"$trial" "$control"` mount with `--output "$control"` so Qsys writes to the
copy. The receipt also records the staging failures and generated scratch
recovery from the first attempts.

## Run Quartus

Select build storage with at least 30 GiB free and set `QUARTUS_ROOTDIR`
to the locked Quartus Pro installation. The execution host may differ
from the staging host. Copy the complete prepared directory to the
same absolute path and use the matching Git revision. The lease runner
provides the heartbeat, time cap and completion status.

```sh
python3 scripts/quartus_jobs.py run --edition pro --label "pcp5-$arm" --cap-minutes 160 -- \
  python3 "$fit" --run-prepared --output "$runs/$arm"
```

For an engine iteration, stage its scalar control with
`--previous-scalar-control "$runs/scalar"`, then stage its paired arm
against the new scalar control. This reuses the original endpoint ID and
checks that the only functional changes from the previous scalar board
are the changed execution-engine files. Use the original checkout path
for staging this comparison and for exact receipt replay. Yosys names
anonymous wires using paths encountered during elaboration.

A completed fit writes `shell-fit.json` with the input identities, ALMs
needed, block RAM, DSPs, full timing summary status, machine setup/hold
slack, and restricted Fmax estimate. The executable board uses the selected PLL frequency for timing analysis.
A higher frequency requires a new constrained fit.
