# Quartus hosts and the lease

Every Quartus run in FES holds one slot of its build host's **Quartus lease**
for its edition. The lease is a counted pool of `flock` slot files on each
host, sized to that host's RAM, so jobs from producers, fit scripts, Lander's
automation and manual runs share a host without running it out of memory.
Before the lease, most Quartus callers took no lock, and three unleased board
compiles OOM-killed each other on chip-30x0-ai-dev on 20 November 2026 while
Powerboat sat idle.

## The rule

The guard's threat model, under Deano's ruling of 21 Nov 2026 ("Yes, scope
it"), is in the docstring of `tests/test_quartus_lease.py`. In short, it
catches accidental omissions in reviewed code, not deliberate obfuscation; the
runtime hook refuses unresolvable shell command words unless both leases are
held.

- `locate_quartus` in `sources/misteross/scripts/quartus_tools.py` takes the
  lease after it authenticates `quartus_sh`. A producer or fit script that
  finds Quartus through it holds a slot without asking, until the process
  exits.
- A runner that fits several seeds takes `quartus_lease(edition)` once per
  seed, around the Quartus programs of that seed, and calls `locate_quartus`
  inside a lease so it does not hold one for the whole run. Parallel seeds in
  threads each take their own slot (`scripts/quartus_fes_i386.py`,
  `scripts/fit_i386_device.py`).
- Importing `quartus_tools` installs an audit hook. It refuses to start a
  licensed Quartus program from a process that holds no lease for its
  edition. It looks through `run_logged.sh`, `bash -c` strings and
  `os.system`, and reads the child's environment, working directory and
  `PATH`: a bare name needs a lease for every licensed executable of that name
  on the child's `PATH` (so give a full path when both editions are on it).
  A licensed program is one whose directory's `quartus_sh` has a
  digest in `LICENSED_QUARTUS_SH`, which lists every committed
  `quartus.lock` digest, so test stand-ins are never leased.
- Not leased: `--version` and `--help` probes, and `quartus_pfg`, `quartus_cpf`
  and `quartus_pgm`, which convert or program an existing bitstream in seconds
  and a few hundred MB.
- A shell script, a manual `quartus_sh`, uncommitted bytes, or a job that
  must stay on this host runs under
  `python3 scripts/quartus_jobs.py run --edition lite|pro -- …`
  (from `sources/misteross`; add `--stay` when the tree or outputs must stay
  on this host). A pushed commit should use `remote --host auto`
  instead, so another host with a free slot and the memory can take the job.
  `run` holds the slot until every process of the job has exited, and `run` is a
  child subreaper, so a process orphaned anywhere in the job (left in the
  background, daemonized, or started by a producer with a scrubbed
  environment) is reparented to `run` and still counts. It stops the job at its time cap (`--cap-minutes`, default
  240): SIGTERM to every process, SIGKILL after a minute, exit 124.
  It prints a heartbeat every minute, also written to the run directory's
  `heartbeat` file. `run` and `remote` refuse a filesystem with under 30 GiB
  free (exit 75).
  Holding its slot, `run` waits for memory before it starts the command: the
  host's `MemAvailable`, less what every other slot holder's job may still
  grow into (its stage booking less its current resident memory), must
  cover one more job. A Pro job's booking is its IP-generation peak until
  `quartus_ipgenerate` has finished and a later module is running, then the
  fit peak. A host-wide lock serialises the check, so two jobs
  cannot both pass on the same free memory, and a job still waiting marks
  itself so that two waiters never reserve memory against each other. The
  time cap runs from the moment the slot is held, so it covers that wait. A
  direct `run` that is still waiting for a slot or for memory after 3 minutes
  (`--yield-after-minutes`, default 3) asks whether another local host is
  ready. If one is, `run` starts nothing, releases any slot it holds, and
  exits 76 with that host named; resubmit with `remote`. It does not move
  the job itself. If no other local host is ready, it keeps waiting, so this
  waiter still starts when a slot or memory frees. `--stay` skips that
  check. A `run` that `remote` starts yields the same way when that
  checkout's `run --help` lists `--allow-yield`; `remote` feature-detects
  that flag and does not pass it to an older head. `--deadline-epoch` still
  keeps an older `run` waiting, because those heads already accept it and
  reject unknown flags. `remote --host auto` catches exit 76, excludes the
  host that yielded, and re-picks among the remaining ready local hosts.
  Burst is never chosen unless
  it was asked for. A job ended by a relayed signal
  exits nonzero even when its command trapped the signal. Every outcome
  (finished, failed, capped, refused, other-host-ready, wrapper error) goes to
  `result.json` in the run directory and, when `FES_QUARTUS_NOTIFY` is set,
  to that shell command as JSON on stdin. Exit 76 is `other-host-ready`, not
  a failed build.
- Admission is provided by `quartus_jobs.py run` (and `remote`, which starts
  `run` on the selected host). A producer that calls `locate_quartus` directly
  takes a slot but does not wait for memory or reserve its peak. Starting two
  Powerboat Pro producers directly, while both are still in IP generation,
  can therefore consume 52 GiB and breach the documented 20 GiB host reserve.
  Run producer commands through `run` to honor the host reserve; a direct
  producer invocation is limited by slot count only. The producer inherits the wrapper's lease and does not take a
  second slot. For example, from `sources/misteross`:

  ```bash
  python3 scripts/quartus_jobs.py run --edition lite --stay -- \
      make build-fes-zx81-quartus QUARTUS_ROOTDIR=/path/to/quartus
  ```
- `tests/test_quartus_lease.py` fails on any tracked script that could run a
  leased Quartus program unleased. Out of scope are tests (stand-in programs)
  and `docs/validation/` (frozen evidence of past runs).

## Pools

DE25 Quartus Pro project QSFs and build records request **8 parallel
processors per job**. The 3090 builder has 16 CPUs and one Pro slot, so that
job uses half its CPUs; Powerboat has 24 CPUs and two Pro slots, allowing both
slots to run an 8-thread DE25 fit concurrently.

| Host | RAM | Kept back | Pro slots | Lite slots |
|---|---|---|---|---|
| chip-30x0-ai-dev (fes-build-3090) | 23 GB | 8 GB | `/tmp/lander-quartus-3090.lock` | `/tmp/fes-quartus-lite-1.lock`, `/tmp/lander-quartus-3090.lock` |
| powerboat | 62 GB | 20 GB | `/tmp/fes-quartus-pro-1.lock`, `/tmp/lander-quartus-powerboat-pro.lock` | `/tmp/fes-quartus-lite-1.lock`, `/tmp/fes-quartus-lite-2.lock`, `/tmp/lander-quartus-lite.lock` |
| fes-hetzner (rented) | 124 GB | 12 GB | `/tmp/fes-quartus-pro-1.lock` to `-4.lock` | `/tmp/fes-quartus-lite-1.lock` to `-4.lock` |
| fes-gcp-burst (optional GCE `c3d-standard-16`) | 62 GB | 8 GB | `/tmp/fes-quartus-pro-1.lock`, `/tmp/fes-quartus-pro-2.lock` | `/tmp/fes-quartus-lite-1.lock`, `/tmp/fes-quartus-lite-2.lock`, `/tmp/fes-quartus-lite-3.lock` |
| any other host | | | refused. `FES_QUARTUS_ALLOW_UNLISTED=1` takes `/tmp/fes-quartus-pro-1.lock` | the same opt-in takes `/tmp/fes-quartus-lite-1.lock` |

- Slots are tried in order. Each pool's last slot is the lock Lander's
  automation already takes as a whole-job mutex (`seal-remote.sh`,
  `lander-quartus-remote`). New jobs leave it to Lander while another slot is
  free, and a Lander job and new-scheme jobs never overlap on one slot. On
  chip both editions share that lock, because Lander takes it for both.
- A process whose ancestor holds a slot of the right pool already holds the
  lease. That covers `flock(1)`, which leaves its descriptor open in the
  command it runs, and a child of a leasing process (found in `/proc/locks`).
  So a producer that Lander runs under its flock does not wait on its own
  parent.
- Slot files are opened with `"a"`. They are never unlinked or replaced,
  because unlinking a held lock file would let a second job lock a new inode
  at the same path.
- Lock paths are canonical: `/tmp/fes-quartus-<edition>-<index>.lock` with
  indexes starting at 1. The opt-in pool for an unlisted machine is that
  slot 1, so it is the same file as the first slot of the Powerboat and
  fes-gcp-burst pools. Slot 0 (`/tmp/fes-quartus-<edition>-0.lock`) is not a
  slot. It is the path checkouts from before this scheme lock when the host
  is missing from their table.

### Host pool file

The in-repo `LEASE_POOLS` table is the fallback. On a build host the pool
that wins is a file owned by the machine, so a checkout whose table is stale
still takes the host's slots:

1. `$FES_QUARTUS_POOL_FILE` when it is set (that path must exist; a missing
   path is an error and does not fall through)
2. `~/.config/fes/quartus-pool.toml`
3. `/etc/fes/quartus-pool.toml`

A host that is in neither the file nor `LEASE_POOLS` is refused. Quartus does
not start, and the error names `FES_QUARTUS_ALLOW_UNLISTED=1`, the opt-in for
a one-off on a machine that is not a build host. That opt-in takes canonical
slot 1. It does not bypass a pool file that is present.

The file describes the machine it is installed on. `hostname`, when set, must
match `socket.gethostname()` or the file is refused. A dispatcher asking
about a different host still uses `LEASE_POOLS` for that host. `[slots]` is
either a count, which expands to canonical paths 1..N, or a list of absolute
paths (Powerboat's list keeps Lander's lock last). `[peak_rss_gib]` is what
`admit()` reserves for a new job. For Pro that number is the IP-generation
booking. Optional `[pro]` repeats it as `ipgen_peak_gib` (the two values
must match) and sets `fit_peak_gib`, the booking after IP generation. When
`fit_peak_gib` is omitted it is 12 GiB, or the ipgen peak when that is
smaller. One job's ipgen peak must fit in `ram_gib - reserve_gib`, and one
edition's slots at that peak must fit in `ram_gib`. Historical slot 0 is
rejected in the list: it is not a pool slot. Powerboat's list keeps
Lander's lock last. No flock wraps every Pro job; the
memory booking is what admits another compile.

fes-gcp-burst, two Pro slots and three Lite slots:

```toml
hostname = "fes-gcp-burst"
ram_gib = 62
reserve_gib = 8

[peak_rss_gib]
pro = 26
lite = 6

[slots]
pro = 2
lite = 3
```

Powerboat. The last path of each edition is the lock Lander already takes:

```toml
hostname = "powerboat"
ram_gib = 62
reserve_gib = 10

[peak_rss_gib]
pro = 20
lite = 6

[pro]
ipgen_peak_gib = 20
fit_peak_gib = 10

[slots]
pro = ["/tmp/fes-quartus-pro-1.lock", "/tmp/fes-quartus-pro-2.lock", "/tmp/lander-quartus-powerboat-pro.lock"]
lite = [
  "/tmp/fes-quartus-lite-1.lock",
  "/tmp/fes-quartus-lite-2.lock",
  "/tmp/lander-quartus-lite.lock",
]
```

On Powerboat `/etc/fes/quartus-pool.toml` is a link to this file. Package
producers run Quartus with a private `HOME`, so without the link they fall back
to the in-repo table and refuse a job that holds a slot missing from it.

Powerboat has run three Pro slots since 24 December 2026, set in this file only;
the in-repo table above still lists two for a dispatcher on another host. DE25
builds measured that day peaked at 17 to 20 GiB for about a minute of IP
generation and then stayed near or below 10 GiB. A Dreamcast fit has reached
26 GiB, more than this booking, so do not start one beside two other Pro jobs.

chip-30x0-ai-dev keeps the in-repo Pro reservation of 9 GiB (its measured
fits, and a 26 GiB reservation cannot be admitted on 23 GB). Its pool file,
when one is installed, lists Lander's lock as the Pro slot and canonical
Lite slot 1 ahead of that same lock.

### Checkouts that predate the host file

A checkout that contains this change reads the host file, then `LEASE_POOLS`.
On fes-gcp-burst that is Pro slots 1 and 2. It never opens slot 0.

A checkout from after #2568 and before this change already has
`fes-gcp-burst` in `LEASE_POOLS` with those same paths. It does not read the
host file. It still contends, because the paths match.

A checkout like 92bd7e20 (before #2568) has no `fes-gcp-burst` entry. Its
default pool is `/tmp/fes-quartus-pro-0.lock`. It does not read the host
file, and its `admit()` still reserves 9 GiB. The host-side step is a
symlink so slot 0 and slot 1 are one inode. The old process takes one real
slot. A new process looking at slot 1 sees that holder. The old process
cannot open slot 2, so it cannot add a third Pro job beside the two real
slots. Its 9 GiB reservation is unchanged: the symlink closes the extra-slot
hole, and only a checkout that contains this change reserves 26 GiB.

`/tmp` is not durable. Run the installer once (it replaces an unheld regular
file at slot 0, and refuses while that file is held) and install the
tmpfiles snippet so the symlink comes back when `/tmp` is empty at boot.
The `L` line does not replace an existing file.

```bash
cd sources/misteross
python3 scripts/quartus_pool_compat.py install --dry-run
python3 scripts/quartus_pool_compat.py install
sudo python3 scripts/quartus_pool_compat.py install \
    --write-tmpfiles /etc/tmpfiles.d/fes-quartus-pool.conf
```

On chip, slot 0 for Pro points at `/tmp/lander-quartus-3090.lock`, which is
that host's only Pro slot. Lite slot 0 points at canonical Lite slot 1 on
every host.

### Sizing

admit() reserves one verified workload peak before it starts Quartus.
For a full Pro compile that peak is the IP-generation booking: the host
file's `peak_rss_gib.pro` (and `[pro].ipgen_peak_gib` when it is present
and equal). The wrapper watches the job. While `quartus_ipgenerate` is
running it keeps that booking. When IP generation has finished and a later
module is running — `quartus_syn`, `quartus_fit`, or the same fact in the
flow log — it writes `stage = "fit"` on the lease record and the booking
drops to `[pro].fit_peak_gib`. A following `quartus_ipgenerate` puts the
booking back to the ipgen peak, including after the fit reservation has
been raised. The reported peak is the whole job's high water. Growth for
the current stage is separate, so a fit that exceeds the fit booking is
reserved at what that stage used, up to the ipgen peak, and that
reservation stays after the resident set falls. The IP-generation high
water does not keep the fit booking at the ipgen peak. The stage value
counts only when the record's pid and start
time match the live lock holder, so a marker left by a crashed or reused
pid stays at the ipgen peak, and a crashed job drops out of the sum when
its flock is released. A new Pro job is admitted when the sum of the
running jobs' stage bookings plus its own ipgen peak fits in
`ram_gib - reserve_gib`. The host file's peaks are the figures admission
uses; otherwise HOST_PEAK_RSS_GIB in quartus_tools.py, with the same 12 GiB
fit default. Exact direct Quartus version probes use the recorded
identity measurement in quartus-workload-measurements.toml plus headroom.
Fits use a smaller class only when both the exact build-input identity and
canonical command digest match a recorded measurement. The identity is a
SHA-256 of the sorted `git ls-tree -r` entries under `sources/misteross`,
excluding `scripts/quartus-workload-measurements.toml`. The ledger stores
observations about those inputs and is not read by the build. The working tree
must be clean for every other tracked and untracked path under
`sources/misteross`; a dirty ledger alone is allowed. To record a fit, first
commit the build inputs and compute the identity from a clean checkout before
adding the row, for example from `sources/misteross/`:

```sh
python3 -c 'from pathlib import Path; from scripts.quartus_workloads import _source_tree; print(_source_tree(Path("../..").resolve(), "HEAD"))'
```

Copy that value into `source_tree` in the measurement row. Committing or editing
the ledger does not change it. Unknown, changed, and stale workloads use the
full configured Pro peak. A job smaller than a full fit, such as synthesis
alone or a timing report on a finished fit, can declare its own peak with
`--peak-gib N` on `run` or `remote` (class `declared`). The figure only lowers
the reservation: N at or above the full peak is ignored, and a declared job
that grows past N is charged what it uses, up to the full peak, like any other
class. Missing, stale, or incompatible
holder metadata is also charged at full peak. Each active lease publishes its
verified class and reservation beside the slot lock; process identity and start
time bind that record to the lock holder. An idle
host must still be able to admit every individual slot (the peak fits in RAM
minus the reserve), and every Pro slot at that peak fits in physical RAM.
`PoolTests` checks this. The sum of every Pro slot and every Lite slot at the
DE25 Pro peak is larger than the reserve budget on Powerboat and on
fes-gcp-burst. `admit()` will not start that mix: it waits until
`MemAvailable`, less what the other running jobs may still grow into, covers
the new job.

| Job | Peak | Source |
|---|---|---|
| DE25 pc386 board fit, Quartus Pro 26.3 | 8.30 GB virtual (largest of the DE25 pc386 lane's board fits since 15 Nov) | `Peak virtual memory` in each run's `golden_top.*.rpt` on chip |
| DE25 ZX81 board fit, Quartus Pro 26.3 | 5.59 GB `quartus_fit` VmHWM | `/proc/<pid>/status` of Lander's 21 Nov baseline build on chip |
| pc386 machine fit on Agilex 5 (`fit_i386_device.py`) | 6.11 GB `quartus_fit` VmHWM | the same, on x87 slice 6's fit |
| DE10 pc386 Lite seal, Quartus Lite 17.0.2 | 5.65 GB virtual (largest of 18 seals since 17 Nov) | `Peak virtual memory` in `top.*.rpt` under `/data/projects/fes-pc386` on chip |
| pc386 machine fit on Agilex 5, leased run (`fit_i386_device.py --device de25 --design machine`) | **5.93 GiB RSS**; Quartus reports 7.79 GB virtual | `quartus_jobs.py run` on Powerboat, 21 Nov, commit 2290d767a |
| DE10 ZX81 Lite seal, leased run (`build_fes_zx81_quartus.py`) | **2.20 GiB RSS**; Quartus reports 2.74 GB virtual | the same |
| DE25 Quartus Pro on Powerboat and fes-gcp-burst, during `quartus_ipgenerate` | **about 26 GiB RSS** | `peak-rss.json` from leased runs on those hosts, 3 Dec 2026; the peak sits in IP generation |
| DE25 Quartus Pro after IP generation (synthesis, fit, compile) | **9–12 GiB RSS** | the same runs; admission books 12 GiB for that stage |

Powerboat keeps memory back (10 GB in its pool file, 20 GB in the in-repo
table) because it also carries Deano's harness, the
kits, GPU routes and other sessions' simulations. On 21 Nov its baseline with
no Quartus job ran 14–23 GB used, of which the harness processes were about
1.3 GiB resident; the host-owned pool file remains authoritative.

Quartus reports peak *virtual* memory per stage, which bounds resident memory
from above for the smaller fits in the table. Those figures are not the
DE25 Pro jobs that ran on Powerboat and fes-gcp-burst on 3 Dec 2026: their
`peak-rss.json` resident peak was about 26 GiB, and that peak was during
`quartus_ipgenerate`. After IP generation, synthesis and fit stayed in the
9–12 GiB band, so the fit booking defaults to 12 GiB. A fit without a
matching measurement is reserved at the ipgen peak until its stage moves.
Reserving 9 GiB for a whole Pro compile admitted a second and a third job
while each one still had room to grow into that 26. The generic
`PEAK_RSS_GIB` for Pro stays 9, and Lite stays 6. Build hosts with the
larger measurement set Pro to 26 in `HOST_PEAK_RSS_GIB` or the host file.
chip keeps Pro at 9: its measured fits are the smaller rows above, it has
23 GB, and a 26 GiB reservation could never be admitted there. Its fit
booking is also 9, because the default is capped at the ipgen peak.

chip's pool still fits one Pro job beside one Lite job at those figures
(9 + 6 = 15 of 15 GB). fes-gcp-burst fits two Pro jobs at the 26 GiB ipgen
peak (52 of the 54 GB left after the 8 GB reserve) and does not fit those
two plus every Lite slot; `admit()` holds the extra job. Powerboat has a
42 GiB pool cap after its 20 GiB reserve. Two Pro jobs that are both in IP
generation need 52 GiB and wait. One job past IP generation books 12 GiB,
and a new Pro job's 26 GiB ipgen peak fits beside it (38 of 42). A 1 GiB
verified identity probe can fit beside a 26 GiB IP-generation booking,
subject to live available memory. The pool cap, slot locks, FIFO lease
behavior, timeout and heartbeat remain in force. A host file can set a
different ipgen or fit peak without editing the checkout. Those peaks are
retuned by editing the host file after a fresh measurement.

## Pro IP-generation memory

DE25-Nano Quartus Pro projects, including every golden_top QSF their
producers write, set `NUM_PARALLEL_PROCESSORS 4`. A full Pro compile's
resident peak is during `quartus_ipgenerate`. On the 62 GiB burst host a
Dreamcast golden_top peaked at 26.0 GiB with 8 workers, 23.9 GiB with 6, and
19.4 GiB with 4. The pool's reserved Pro peak stays 26 GiB until a leased
re-measurement replaces the row above.

Platform Designer is the Java process inside that step. `FES_QSYS_JAVA_XMX`
(default `8g`; an empty value leaves the heap uncapped) caps it.
Quartus Pro 26.3 documents `qsys-generate --jvm-max-heap-size=<size>`
(Platform Designer command-line options; default 512m). `quartus_ipgenerate`
and `qsys-script` launch that JVM themselves and do not forward the flag, so
the cap is also `_JAVA_OPTIONS` and `JAVA_TOOL_OPTIONS` `-Xmx`, which the
HotSpot launcher reads. A Pro `quartus_jobs.py run`
exports those variables for the job. The DE25 producers set them on
`quartus_ipgenerate`, `qsys-script`, and `qsys-generate`, and pass
`--jvm-max-heap-size` only to a direct `qsys-generate`. The helper is
`sources/misteross/scripts/qsys_java.py`.

## Running on whichever host is free

```bash
cd sources/misteross
python3 scripts/quartus_jobs.py status            # this host's slots and holders
python3 scripts/quartus_jobs.py pick --edition pro
# Pushed commit (HEAD must already be on an origin branch): pick a host,
# build there, copy {run}/package back. --fetch needs a new directory;
# {run} is on the chosen host, so a local absolute --package-output would
# write on that host's disk.
mkdir -p ../../out
python3 scripts/quartus_jobs.py remote --edition lite --host auto \
    --fetch "$PWD/../../out/zx81-package" -- \
    python3 scripts/build_fes_zx81_quartus.py --cache-root {cache} --package-output {run}/package
```

`pick` probes the local hosts (`powerboat`, `chip-30x0-ai-dev`, `fes-hetzner`) first over SSH. It reads `/proc/locks` and `MemAvailable`,
so the probe contends for nothing. It chooses a local host with a free slot and the
memory for one job. When `fes-hetzner` can admit the job it is chosen first,
because it has much more RAM than Powerboat; otherwise the remaining ready
hosts rank by the most free slots, then memory. It chooses freely
for both editions: Deano allowed Quartus Pro on Powerboat as well as chip on
21 Nov 2026, replacing the 31 Oct rule "never run Quartus Pro locally on
Powerboat" (Lander's fixjob note and seal-remote.sh still carry the old rule;
they are Lander's to update). A free slot on a host without
the memory for one job does not count. After `pick` chooses a host, `remote`
writes a short-lived dispatch claim on that host so a second `remote --host
auto` sees the slot and memory as taken until the job holds its real slot.
The claim expires on its own if the dispatch dies first. `pick` and `remote` stay on the local
hosts by default. With `--burst`, when neither local host is ready and
`~/.config/fes/gcp-burst.toml` (or `/etc/fes/gcp-burst.toml`) is present,
`pick` probes `fes-gcp-burst` and `remote` automatically wakes it via
`scripts/gcp_burst.py` (see
[GCP burst host setup](../gcp-burst-host.md)). When no host is ready (or the host
named by `--host` is not), `remote` waits and probes again every minute; it
never dispatches onto a host below the memory threshold. A host that does not
answer, or answers garbage, counts as one failed probe. `remote` takes only a commit on an `origin`
branch, because that is the remote the build host fetches.

A host with under 30 GiB free on `/data` is not ready either. `--fetch DIR`
copies the job's `{run}/package` to a new local directory once the job ends.

`remote` builds only a pushed commit. On the chosen host it fetches that
commit into a blobless mirror this tool owns
(`/data/projects/fes-quartus/mirror-<hash of the origin URL>.git`), then adds a
detached worktree of it at
`/data/projects/fes-quartus/runs/<commit>-<time>-<label>-<random>/src`. Each run gets its
own clean tree. It is a git checkout, not a `git archive`, because producers
ask git for their tree, revision and origin URL. A worktree reads that URL from
its mirror's config, so each spelling of the URL has its own mirror and no
dispatch rewrites it under a running job. The command runs there from
`sources/misteross` under `quartus_jobs.py run`, with `QUARTUS_ROOTDIR` and
`FES_TOOLCHAIN_CACHE_ROOT` set for that host. `{run}` becomes the run
directory, which also holds `job.json`, `job.log` and `peak-rss.json`, and
`{cache}` becomes that host's toolchain cache. DE25 producers keep `vendor.zip`
as a read-only hardlink of a content-hash cache under
`/data/projects/fes-quartus/share-cache` (or `{cache}/run-share` when that
directory is on the same filesystem). Direct producer runs without those
caches use a host-level fallback such as `$XDG_CACHE_HOME/fes/run-share`,
never a directory inside the run. Fitted signoff reviews open a query tree
whose directories are private; TimeQuest report caches and the EDA diagnostic
databases `runlog.db` and `golden_top.eda.qmsgdb` are private writable copies,
and every other fitted file is a read-only hardlink of the original fit. Output never goes to `/tmp`:
Powerboat's `/tmp` is a shared 32 GB tmpfs. After each host-side `run`, the
wrapper best-effort prunes `/data/projects/fes-quartus/runs`. The default
policy keeps the newest 10 unowned completed runs and every unowned completed
run younger than 6 hours; an unowned run outside both limits is deleted.
An `OWNER` file is the per-run pin. `expires:` is an ISO date (`YYYY-MM-DD`,
kept through that UTC day) or an ISO datetime; the run stays until then even
when it is older than the unowned window. An `OWNER` file with no `expires:`
(or only a free-text `when:`) is kept for `owner_max_age_hours` (default 168)
and listed in the prune report. After that cap the run may be deleted.
OWNER-kept runs are not slimmed. Unowned kept runs are slimmed automatically:
the full `src/` checkout and intermediate build products are removed, while
`result.json`, logs, reports (`*.rpt`, `*.summary`) and final bitstreams such
as `core.rbf` remain. Preserved outputs found under `src/` move to the matching
path under `artifacts/src/`.
No prune (automatic, manual or timer) slims or deletes a run in the first two
hours after its `result.json` was written, whatever the retention limits. The
caller copies `result/` itself after `remote` returns, and other jobs finish
and prune in the meantime. The first prune after the two hours handles the run.
Pruning skips runs without `result.json` (queued or still in setup), a run
whose recorded PID is live or unverifiable, a run a live process is using,
and a run named by a retained or baseline record. Sibling `retained/` and
`baseline/` directories next to `runs/`, `[runs] protect`, and
`FES_QUARTUS_PRUNE_PROTECT` are scanned for those names. A lease is per run:
another slot being held does not stop the pass, and a run that itself holds a
lease (or whose lease state cannot be read) is left alone. A delete or slim
that fails is logged and that run is skipped. Directories are made
owner-writable before unlink, including a mode `0555` package-out tree; a slim
does not chmod `package/`.
`[runs] extra_roots` ages ad-hoc build directories outside `runs/` and stays
a dry-run until `extra_roots_apply` is true. Extra roots also honour `OWNER`
expiry. The burst host's hourly timer is in [the GCP burst host doc](../gcp-burst-host.md).
A failure to prune never changes the build result.

Run `python3 scripts/quartus_jobs.py prune --dry-run --json` to inspect the
policy. The dry-run lists each candidate and the total bytes that would be
deleted. Pass `--keep-last N`, `--max-age 6h` (also accepts `s`, `m`, and
`d`; use `off` to disable the age limit), `--owner-max-age 7d`, and `--slim`
to tune a manual run.
The host's existing `~/.config/fes/quartus-pool.toml` or
`/etc/fes/quartus-pool.toml` can add `[runs]` with `keep_last = 10`,
`max_age_hours = 6`, `owner_max_age_hours = 168`, and `auto_prune = true`.
Environment overrides are `FES_QUARTUS_PRUNE_KEEP_LAST`,
`FES_QUARTUS_PRUNE_MAX_AGE` (for example `6h` or `off`),
`FES_QUARTUS_PRUNE_OWNER_MAX_AGE`, and `FES_QUARTUS_AUTO_PRUNE=0` to opt out.
Callers that need an untrimmed artifact must pull it within two hours of
`result.json` appearing. To keep a run longer, write an `OWNER` file with
`expires:`. The prune code comes from the finishing job's own commit, so a
job from a branch without the two-hour window can still slim a fresh run.

## Identity

The lease lives in `scripts/quartus_tools.py`. That file is in
`TOOLCHAIN_INPUTS` for both design-v1 and design-v2, so editing it moves no
design identity (`BUILD_ID`). Of the files this change edits, it is the only
one any registered producer's closure reaches. Producers needed no edit,
because `locate_quartus`, which every registered Quartus producer already
calls, takes the lease.

The guard test pins three files it cannot or need not change, and checks
each pin:

- `scanout/audio_reference.py` is a design input of registered DE25 cores.
  It hands `quartus_sta` to a helper inside its producer's leased process.
- `prototypes/de25_board_control/seal.py` starts only `quartus_pfg`, and
  `cores/fes-pc386/tools/pc386_execution.py` builds Quartus paths only to run
  `ldd` on them.

Run any of them standalone under `quartus_jobs.py run`.

## DE25 seal scripts and the Pro lease

The DE25 exact-head seal scripts live in this repository (#646):

- [`scripts/powerboat/de25-seal-auto.sh`](../../scripts/powerboat/de25-seal-auto.sh)
  runs the Quartus Pro 26.3 producers for one PR head and selection
  (`de25:pr`, `de25:auto`, `de25:full`, `de25:all`, or a core list).
- [`scripts/powerboat/de25-seal-remote.sh`](../../scripts/powerboat/de25-seal-remote.sh)
  dispatches that seal to a listed host.

The fit phase takes the host's Quartus Pro lease. `de25-seal-remote.sh`
runs, from the exact head's `sources/misteross`:

```bash
python3 scripts/quartus_jobs.py run --edition pro --stay --label de25-seal-<PR>-<sha8> \
  --cap-minutes <cap> -- bash <seal-dir>/de25-seal-auto.sh <PR> <HEAD> <SELECTION> <KIND>
```

`FES_QUARTUS_RUN_DIR` points at that build's `quartus-lease` directory.
Producers inherit the lease (ancestor slot). A head that lacks
`sources/misteross/scripts/quartus_jobs.py` is refused. The plan for which
cores a PR rebuilds is [`scripts/de25_seal_plan.py`](../../scripts/de25_seal_plan.py).
