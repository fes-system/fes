# DE25 PC/XT: where one compile first diverges (#2182)

Main's DE25 PC/XT (`fes.pcxt-dos`) compile gives a different RBF from run to
run, even at one `BUILD_ID` and one output path. This record locates the first
observed divergence at placement and records how D12 should handle it; it does
not identify the fitter's remaining source of nondeterminism.

**Finding.** The Quartus Prime Pro 26.3.0 Build 114 fitter places and routes
one synthesized PC/XT project differently from run to run. It does so even
with every input file's bytes and mtime fixed, one path, one seed, a fixed PID,
ASLR off and one processor. Each control was tested below. None of the inputs
FES sets or records today makes the fit repeat, so FES has no setting that
makes two PC/XT compiles give the same RBF. This record doesn't establish which
remaining source the fitter uses: it may be thread timing, the clock or the
random reads listed below. Those weren't controlled.

## Method

All runs used chip-30x0-ai-dev under the `/tmp/lander-quartus-3090.lock` Pro
lease (`scripts/quartus_jobs.py run --edition pro`).

1. Synthesis isn't the cause. Earlier D12 runs at `c7b4df32…` (A6, A6r, C6,
   C6s) synthesized the same design every time: 15,341 registers, and synthesis
   reports that differ only in merged register names. Atari ST and C64 show the
   same naming difference, and their RBFs still repeat. The runs first part at
   the place stage.
2. Every fit below starts from A6-pcxt's synthesized project
   (`signoff/combined/hps/project`), copied fresh with `cp -a` to one fixed directory each
   time. Each run is
   `quartus_fit --read_settings_files=on --write_settings_files=off golden_top -c golden_top`,
   and only `NUM_PARALLEL_PROCESSORS` is changed.
3. A run is fingerprinted by the place, route and finalize reports, after
   dropping times, durations, memory, CPU and process-ID lines and collapsing
   whitespace.

## Results

| Processors | ASLR | PID | Fits | Placements | Routes |
| --- | --- | --- | --- | --- | --- |
| 1 | on | host | 3 | 2 kinds (2 + 1) | follow placement |
| 2 | on | host | 3 | 2 kinds (2 + 1) | follow placement |
| 8 | on | host | 3 | 3 kinds | — |
| 8 | off (`setarch -R`) | host | 4 | **1 kind** | 2 kinds (2 + 2) |
| 1 | off | host | 4 | 2 kinds (2 + 2) | follow placement |
| 1 | off | fixed: Quartus is PID 1 | 4 | 3 kinds (2 + 1 + 1) | follow placement |
| 1 | off | fixed, and every input mtime pinned | 4 | 2 kinds (3 + 1) | follow placement |

The fixed-PID fits ran under
`unshare -U -c -p -f --mount-proc setarch x86_64 -R quartus_fit …`. The `-f`
forks into the new PID namespace, and each of the four fit logs reports
`System process ID: 1`.

Each placement had 12,604 or 12,624 ALMs. The earliest message where two fits
differ is the clock promotion, for example `CLOCK0_50 (43 fanout) drives clock
sector (1, 0)` against `sectors (0, 0) to (1, 0)`. That choice doesn't predict
the placement, though, so it is a symptom.

With ASLR off at 8 processors, all four placements were the same, but the
router still split two ways. The differences are a handful of wires per
resource class, for example Block interconnects 71,462 against 71,465. Turning
ASLR off narrows the spread but doesn't remove it. At one processor, with ASLR
off, it doesn't help at all.

An `strace -f` of one fit shows what else the fitter reads from the host:

- one 8-byte `getrandom` per process at start-up (from the C library);
- one `/dev/urandom` open, next to the SQLite qdb journal;
- about 2,600 `clock_gettime` system calls, plus any vDSO clock reads strace
  can't see;
- about 30 threads, even with one parallel processor.

None of these is a setting that FES passes or records. Nor were they
controlled or replayed here. The random reads may only be C library and SQLite
start-up, and the clock reads may only feed reports. So this list says where a
remaining cause could be, not which one it is. Pinning them would need
shimming the C library, SQLite and the clock under Quartus, or a fixed-time
wrapper (libfaketime isn't installed on this host). That would be a toolchain
change in its own right, and is left as a follow-up if PC/XT needs a
repeatable RBF.

## What this rules out

- **Project path.** It is fixed here and the runs still differ.
- **Seed.** The QSF seed is fixed, and the fitter reads no other seed setting.
- **Input file timestamps.** Each fit's project is copied with `cp -a`, which
  keeps every file's contents and modification time from the one synthesized
  source. Only `golden_top.qsf` is rewritten to set the processor count. The
  last table row also resets that file's mtime to the source's
  (`touch -r`), so every input file had the same bytes and the same mtime in
  every fit. Those four fits still gave two placements. Only change times
  (ctime) and access times differ between copies, and FES couldn't pin ctime
  even if Quartus read it.
- **8 parallel processors (#2249).** One processor varies too, so going back to
  one wouldn't make PC/XT repeat. It would also move every DE25 `BUILD_ID`.
- **ASLR and PID.** Fixing either, or both, still gives differing fits.

An ASLR-off wrapper around every leased Quartus launch was written and tested
during this work, then dropped. It doesn't give a repeatable fit, and the
codebase drops code that fixes nothing.

## D12 handling for PC/XT

- PC/XT keeps the full D12 rule. Every round still builds main at main's
  `BUILD_ID` twice and makes the A-against-C RBF comparison. The variation is
  chance, so some baselines do repeat: in
  `docs/validation/2026-11-25-de25-486sx-9216/summary.md`, PC/XT reproduced.
  When the baseline repeats, the comparison is measured and must match byte for
  byte, as for every other DE25 machine.
- Only when main's own baseline fails to repeat in that round is PC/XT's RBF
  comparison **not measurable**. The record says so, gives both baseline
  digests, and points to this README. Not measurable isn't a pass. The D12
  exception isn't shown for that round, so PC/XT owes its normal reseal and
  HIL unless Deano accepts the round as he did for #2036. The netlist
  comparison and the timing and seal gates always apply.
- Hardware acceptance follows exact bytes. The PC/XT RBF that gets sealed is
  the one that passes HIL, so a reseal (for example, after the DQ capture/hold
  fix in `2026-11-22-de25-pcxt-compile`) must HIL-test those exact bytes. It
  can't reuse an earlier RBF's acceptance.
- If a later Quartus Pro release repeats this fit every time, re-run this
  check and drop the not-measurable case.

The scripts and kept reports are on chip-30x0-ai-dev under
`/data/projects/fes-2182/`.

[2026-11-29-de25-pcxt-fit-controls](../2026-11-29-de25-pcxt-fit-controls/README.md)
narrows the wall clock (per thread), random reads (apart from glibc's
start-up call), some `/proc` statistics and the CPU, and places twice from
each of four plan snapshots. Two places from one snapshot can differ, so the
variation is inside the place invocation. The fitter's own CPU-time reads,
its thread scheduling and its memory figures stay uncontrolled.
