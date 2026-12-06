# DE25 PC/XT: the place stage varies with the host inputs narrowed (#2182)

This extends [2026-11-27-de25-pcxt-fit-repeat](../2026-11-27-de25-pcxt-fit-repeat/README.md).
That record left open whether the fitter's run-to-run variation comes from
the clock, the random reads or thread timing. Here the clock and random reads
are narrowed through the C library, and the process is held to one core.
Thread scheduling, the fitter's own CPU-time reads and glibc's start-up
random call stay uncontrolled. A full fit still varies, and no QSF seed
tried makes it repeat. Placing twice from one saved plan snapshot gives
different placements, so the variation is inside the place stage.

**Finding.** Quartus Prime Pro 26.3.0 Build 114 gives different placements
of one synthesized PC/XT project even with all of these in place:

- a virtual wall clock, which gives each OS thread the same sequence of
  values (not the same value per operation);
- zeroed random sources, apart from glibc's start-up call;
- frozen `/proc/<pid>/stat`, `times()`, `clock()` and `getrusage`;
- ASLR off;
- one parallel processor;
- the whole process pinned to one CPU core.

Under the same controls and at one path, a `--place` run from one saved plan
snapshot doesn't repeat. Two places from the same snapshot gave different
placements, for two of the four snapshots tried. So the variation is inside
the place stage, not something it inherits from the plan. No setting FES controls, and none of seeds 1–4,
gives a repeatable PC/XT RBF. FES has no reproducible PC/XT
compile on this Quartus, and hardware acceptance follows the exact bytes
(this record doesn't change that rule).

## Method

All runs were on chip-30x0-ai-dev under the `/tmp/lander-quartus-3090.lock`
Pro lease (`scripts/quartus_jobs.py run --edition pro`), from A6-pcxt's
synthesized project (`signoff/combined/hps/project`), as in the earlier
record.

The scripts now acquire the Pro lease themselves for each fit, through
`quartus_jobs.py run`, including its disk check, heartbeat and time cap. A
per-output-directory lock covers setup and report collection, and a failed fit
stops without interpreting its reports. The original scripts used for the runs in this record remain available at FES
commit `2d871d6562dab610023de0fd5470b24536034088`. Their SHA-256 values are
`91859b84564c8233f1a9ad52847d537bd55882e1c520b9e8d18e3008620319d0`
(`fes2182-detfit.sh`) and
`fe1d197f55aa76c051d33263306d055cfc25153d50a3a955f327af17d02f9329`
(`fes2182-planonce3.sh`). The added wrapper does not change the recorded
results. Run the updated scripts directly rather than wrapping the whole script
in another `quartus_jobs.py run`.

- [`fes2182-detfit.sh`](fes2182-detfit.sh) copies the project fresh with
  `cp -a` to one fixed path and sets `NUM_PARALLEL_PROCESSORS` (and `SEED`
  when it's given). It resets the QSF's mtime to the source's and runs
  `quartus_fit --read_settings_files=on --write_settings_files=off golden_top -c golden_top`
  in an empty environment (`env -i`).
- Each control is added in front of that command:
  - `LD_PRELOAD` of the shim;
  - `taskset -c 3`, so the whole process tree runs on one core;
  - `setarch x86_64 -R`, for ASLR off.
- A fit is fingerprinted by its place and route reports, after dropping time,
  duration, memory, CPU and process-ID lines and collapsing whitespace.
  Placements are also told apart by their ALM count.

The shim is an experiment only. v1 and v2 were earlier builds of it, in the history of #2441 (`36fadb254`). v3 is [`fes2182_detshim3.c`](fes2182_detshim3.c):

- **Clock.** `clock_gettime`, `gettimeofday` and `time` return a virtual
  clock from 2026-11-29T00:00Z that advances a fixed 50 µs per call.
  - In v1 and v2 the call counter is process-wide. That pins the set of
    clock values, but which thread gets which value still follows the
    scheduling.
  - v3 ([`fes2182_detshim3.c`](fes2182_detshim3.c)) keeps the counter per
    thread. Each OS thread then sees the same sequence, whatever the
    interleaving.
  - Neither pins the value a given *operation* sees. If the fitter hands
    work to its worker threads in a different order, one operation can run
    on a thread that has made a different number of clock calls. Only a
    constant clock would rule that out, and this record didn't run one. So
    the clock is narrowed, not excluded.
- **Randomness.** `getrandom` and `getentropy` return zeros, and opening
  `/dev/urandom` or `/dev/random` opens `/dev/zero`. glibc's own start-up
  `getrandom` isn't interposed: one 8-byte call in each process, before
  `main`, which the strace below shows.
- **Process statistics (v2 and v3).** The second build also redirects
  `/proc/self/stat`, `/proc/thread-self/stat` and `/proc/<pid>/stat` to one
  frozen line. `times()` follows the virtual clock, `clock()` returns 0, and
  `getrusage` returns zeros.

The shim took effect. Every shimmed fit log says
`Processing started: Sun Nov 29 02:00:00 2026` (the virtual epoch in EET),
and the unshimmed fits log the real time.

## Results

| Run | Controls | Fits | Placements (ALMs) |
| --- | --- | --- | --- |
| `fit-detshim` | shim v1, ASLR off, 1 processor | 4 | 3 kinds: 13,877 ×2, 13,880, 13,813 |
| `fit-detshim-cpu1` | shim v1, ASLR off, 1 processor, one core | 4 | 3 kinds: 13,809 ×2, 13,877, 13,813 |
| `fit-detshim2-cpu1` | shim v2, ASLR off, 1 processor, one core | 4 | 3 kinds: 13,809 ×2, 13,813, 13,877 |
| `fit-seed2` | no shim, ASLR on, 2 processors (the producer's), `SEED 2` | 3 | 2 kinds: 13,818 ×2, 13,846 |
| `fit-seed3` | as above, `SEED 3` | 3 | 3 kinds: 13,877, 13,825, 13,771 |
| `fit-seed4` | as above, `SEED 4` | 3 | 2 kinds: 13,852 ×2, 13,789 |

Under the shim, the same few placements recur across runs, with and without
the CPU pin: `78faa14d` (13,809 ALMs), `e789ee6a` (13,813) and `697519f2`
(13,877). So the fitter is choosing among a small set of outcomes, not
drifting.

### Plan once, place many times

The first try, `fes2182-planonce.sh` (in the history of #2441, `36fadb254`), used the
`fit-detshim2-cpu1` controls.

1. It ran `quartus_fit --plan` alone four times, each from a fresh copy. The
   four plan reports are the same lines, apart from the project path and the
   order of rows in the RAM packing table. Row order differs between every
   pair of runs, here and in the earlier record, so it isn't counted as a
   difference.
2. It then copied the first plan's project four times and ran
   `quartus_fit --place` on each.

That try had two gaps. It used shim v2's process-wide clock, and it placed
each copy at a different path (`place-1` to `place-4`). Quartus records the
project path, so those weren't identical inputs.
`fes2182-planonce2.sh` (in the history of #2441, `36fadb254`) closes both. It runs shim v3,
and every plan, place and full fit runs at one path (`work`), restored from
the saved snapshot before each place.

| Run | Controls | Result |
| --- | --- | --- |
| `fit-planonce` | shim v2, a different path per place | 4 × `--place` from one snapshot: 2 kinds, `4c072f17` (13,813) ×3 and `15ce99e0` (13,877) ×1 |
| `fit-planonce2` | shim v3, one path | 4 × `--plan`: the same lines once sorted (`506cb5ce`), but 4 different row orders |
| `fit-planonce2` | shim v3, one path | 4 × `--place` from one snapshot: **1 kind**, `15ce99e0` (13,877) ×4 |
| `fit-planonce2` | shim v3, one path | 4 full fits: 2 kinds, `5695a5e3` (13,880) ×3 and `697519f2` (13,877) ×1 |

The 4-of-4 repeat was chance. The fitter here chooses between two
placements, `4c072f17` and `15ce99e0`, and four draws can all land on one.
[`fes2182-planonce3.sh`](fes2182-planonce3.sh) tests that directly: four plan
snapshots at one path, then two `--place` runs from each, restored to that
path, under shim v3.

| Snapshot | Place 1 | Place 2 |
| --- | --- | --- |
| 1 | `4c072f17` (13,813) | `15ce99e0` (13,877) |
| 2 | `4c072f17` (13,813) | `15ce99e0` (13,877) |
| 3 | `15ce99e0` (13,877) | `4c072f17` (13,813) |
| 4 | `15ce99e0` (13,877) | `15ce99e0` (13,877) |

So one snapshot, at one path and under every control here, gives either
placement. The plan stage's row order (four different orders, the same lines
once sorted) isn't what selects the placement. The placer itself chooses
differently from the same snapshot and path. These aren't fully identical
host inputs: the memory figures in `/proc/self/status` and `/proc/meminfo`
weren't pinned (see below). So this localizes the divergence to the place
invocation, not to a particular cause inside it. The clock-sector promotion message is a
symptom.

## What is left

One input the shim didn't reach stands out. `quartus_fit` reads its own CPU
time with `clock_gettime(CLOCK_PROCESS_CPUTIME_ID)` directly, not through the
C library: 110 calls in the traced fit. That value differs on every run. If
the fitter budgets work by CPU time, it is a candidate cause. This record
doesn't show that it is one.

`strace -f` of a shimmed fit (v1; these reads don't depend on the shim build) shows the fitter's other host reads. None of
these is FES input:

| Read | Count | Controlled here |
| --- | --- | --- |
| `/proc/<pid>/stat` | 433 | yes (v2) |
| `/sys/devices/system/cpu/online` | 163 | no; constant on this host |
| `/proc/self/status` (memory) | 104 | no |
| `/proc/self/stat` | 50 | yes (v2) |
| `/proc/cpuinfo`, `/proc/meminfo` | 4, 1 | no; constant apart from memory figures |
| `sched_getaffinity` | 28 | pinned by `taskset` |
| `getrandom` | 17 | no: one 8-byte glibc start-up call per process (17 processes, mostly `dirname`, `uname` and similar helpers), below the shim |
| `clock_gettime(CLOCK_PROCESS_CPUTIME_ID)` | 110 | **no**: direct system calls from `quartus_fit` itself, below the shim |
| `clock_gettime(CLOCK_REALTIME)` | 1 | no: one direct system call, below the shim |

The fit runs about 30 threads even with one processor. Pinning them all to
one core doesn't stop the placer varying. That points to the fitter's own CPU-time
reads, to thread scheduling or allocation order inside the place stage, or to
a memory-dependent choice (`/proc/self/status`). None of these can be pinned
without changing how Quartus runs, so this record stops here.

## For FES

- No QSF setting FES records, and no seed from 1 to 4, makes the PC/XT fit
  repeat. A seed sweep isn't a fix.
- The earlier record's D12 handling stands. PC/XT keeps the full D12 rule,
  and its RBF comparison is not measurable only in rounds where main's own
  baseline doesn't repeat. Hardware acceptance follows exact bytes: the
  2026-11-29 reseal (#2436) is sealed by its own Kit D25 run.
- Keeping a plan snapshot as a build input wouldn't help: the placer varies
  from one snapshot.
- If a later Quartus Pro release or an Altera fitter option might make the
  place stage repeat, re-run `fes2182-planonce3.sh` and the detfit controls
  against it.

The kept reports and logs are on chip-30x0-ai-dev under
`/data/projects/fes-2182/`.
