# Verilator hosts and the lease

Every Verilator compile and simulation on a listed build host holds one slot of
that host's **Verilator lease**. The lease is a counted pool of `flock` slot
files, sized so Verilator jobs share the machine with Quartus, the kits and
(on Powerboat) Deano's harness instead of filling every core. Before the
lease, agents ran unqueued `verilator`, `g++` and `V*` binaries on Powerboat
beside Quartus, and the host sat at about load 100 on 24 CPUs.

## The rule

Agents run Verilator builds and simulations through the Verilator queue.
They do not start raw unleased `verilator` or `V*` simulation binaries on
Powerboat or the other listed hosts.

- For a pushed commit, dispatch with
  `python3 scripts/verilator_jobs.py remote --host auto -- COMMAND`
  from `sources/misteross`. `pick` chooses a local host that has `verilator`,
  a free slot, and the memory, load and disk for the job. `fes-hetzner` is
  chosen first when it has Verilator and can admit the job.
- Use `python3 scripts/verilator_jobs.py run -- COMMAND` only for uncommitted
  bytes, a local tree, or a job that must stay on this host. Add `--stay`
  when the tree or outputs must stay here.
- Multi-target remote simulations still go through
  `python3 scripts/sim_jobs.py remote`. That dispatcher skips a host without
  `verilator` and runs each target under `verilator_jobs.py run --stay` when
  the checkout has the queue.
- `--burst`, or naming `fes-gcp-burst`, is required to use the paid cloud
  host. `pick` and `remote --host auto` never choose it otherwise.
- `--version` and `--help` probes are not leased. CI runners and laptops are
  not listed build hosts, so the lease is a no-op there unless
  `FES_VERILATOR_LEASE=1` is set.

On a listed host the misteross Makefile uses `scripts/verilator_make_shell`,
so a recipe line that compiles or runs a Verilator simulation takes a slot
for that line. Importing `verilator_tools` (including from
`verilator_waivers.py` and `verilator_config.py`) installs an audit hook that
holds a process-lifetime slot before a real `verilator` or `V*` launch.
A nested `make`, sim script or `verilator_jobs.py run` inside a leased
wrapper inherits the ancestor slot and does not take a second one.

## Hosts and pools

| Host | CPUs | RAM | Verilator slots | Notes |
| --- | --- | --- | --- | --- |
| `powerboat` | 24 | 62 GiB | 4 | Kits, HIL and Deano's harness share this host |
| `chip-30x0-ai-dev` | 16 | 23 GiB | 2 | Also called `fes-build-3090` |
| `fes-hetzner` | 32 | 125 GiB | 8 | Preferred when it has Verilator and capacity. Verilator 5.032 is installed at `/usr/local/bin/verilator` on the default non-interactive SSH `PATH`. `pick` still skips a host that has no `verilator`. |
| `fes-gcp-burst` | 16 | 62 GiB | 4 | Paid overflow; never chosen unless `--burst` or that host is named |

Slot files are `/tmp/fes-verilator-slot-N.lock`. A slot file is never unlinked
or replaced. Each holder writes `slot + ".verilator-job.json"`. Waiters mark
themselves under `/tmp/fes-verilator-admission-waiting/` so kit-status and
`:8099` can inspect the queue. `verilator_jobs.py status` prints this host's
slots and who holds them.

A job is booked at 4 GiB. Admission also keeps a host reserve (20 GiB on
Powerboat, 8 GiB on chip-30x0-ai-dev, 12 GiB on fes-hetzner, 8 GiB on
fes-gcp-burst) and refuses a host whose 1-minute load is at or above twice
its CPU count. `--jobs N` (also `FES_VERILATOR_JOBS`) caps per-job
parallelism and is exported as `MAKEFLAGS=-jN`.

## `run`, `remote` and yield

`run` holds the slot until every process of the job has exited, prints a
heartbeat every minute, and stops the job at its time cap (`--cap-minutes`,
default 120; exit 124). Both `run` and `remote` refuse a filesystem with
under 30 GiB free (exit 75).

A direct `run` that has waited for a slot or for memory for
`--yield-after-minutes` (default 3) asks whether another local host is ready.
If one is, `run` starts nothing, releases any slot it holds, and exits 76
with that host named. Resubmit with `remote`. `--stay` keeps waiting here.
`remote --host auto` catches exit 76, excludes the host that yielded, and
re-picks among the remaining ready local hosts. Exit 76 is
`other-host-ready`, not a failed build.

`remote` writes a short-lived dispatch claim (TTL 600 seconds) on the chosen
host, creates a new run directory under `/data/projects/fes-verilator`, writes
an `OWNER` file with owner, purpose and `expires:` (an ISO date two days
ahead) before checking the pushed commit out, puts a detected Verilator
install on `PATH` (including `/data/fes-verilator/bin` and
`/usr/local/bin`), and runs COMMAND there under `run`. The claim counts as a
used slot until `run` holds a real slot or the TTL expires.
`chip-30x0-ai-dev` and `fes-build-3090` are the same listed host.

After each host-side `run`, the wrapper best-effort prunes
`/data/projects/fes-verilator/runs` with the same OWNER rules as Quartus:
unowned finished runs expire after 6 hours unless they are among the newest
10, an `OWNER` `expires:` date is honoured, and an `OWNER` file with no
`expires:` is kept for 7 days and reported. Queued or running jobs, and any
run named by a retained or baseline record, are left alone.
`python3 scripts/verilator_jobs.py prune --dry-run --json` shows the
candidates and the total bytes. Set `FES_VERILATOR_AUTO_PRUNE=0` to disable
automatic pruning.

See also [Quartus hosts](quartus-hosts.md),
[toolchains](../ops/toolchains-and-d12.md#toolchains) and
[the Hetzner build host](../hetzner-build-host.md).
