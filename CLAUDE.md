# Working in FES

## Rules for all agents

Never rebase, force-push, or amend pushed commits on any PR branch or main. Update a PR branch by merging main into it. Don't push to a PR branch you weren't asked to work on.

Running a core never needs a new SD card or OS image. Send its `.fcore` package over the network to a kit that is already running: [Run a core on a kit](docs/run-a-core.md). Don't build an image or write a card to try a core.

GPU work goes through `gpu-run`. HIP, CUDA, Metal and CPU are equal nextpnr evidence. Don't require a specific GPU, vendor or host. One job per physical GPU; a leased GPU must be the device that ran. Details: [Shared GPUs](docs/ops/shared-gpus.md). Every Quartus run holds the Quartus lease. For a pushed commit, dispatch with `python3 scripts/quartus_jobs.py remote --edition lite|pro --host auto -- ...` from `sources/misteross` so a host with a free slot and the memory for the job can take it. Use `quartus_jobs.py run` only for uncommitted bytes, a manual `quartus_sh`, or a job that must stay on this host (`--stay` when the tree or outputs are local). See [Quartus hosts](docs/design/quartus-hosts.md). The pool is the host file (`$FES_QUARTUS_POOL_FILE`, else `~/.config/fes/quartus-pool.toml`, else `/etc/fes/quartus-pool.toml`); the in-repo table is only the fallback, and an unlisted host is refused.

Every Verilator build and simulation on a listed build host goes through the Verilator queue. For a pushed commit, dispatch with `python3 scripts/verilator_jobs.py remote --host auto -- ...` from `sources/misteross` so a host with Verilator, a free slot and the memory for the job can take it. Use `verilator_jobs.py run` only for uncommitted bytes, a local tree, or a job that must stay on this host (`--stay` when the tree or outputs are local). Do not run raw unleased `verilator` or `V*` simulation binaries on Powerboat or the other listed hosts. See [Verilator hosts](docs/design/verilator-hosts.md). `fes-hetzner` is preferred when it has Verilator and capacity; Verilator 5.032 is installed at `/usr/local/bin/verilator` there, and `pick` still skips a host that has no `verilator`.

Nobody kills a GPU job, and nobody touches Deano's harness (~/harnesses on Powerboat) or its processes.

Never relax a seal or timing check; stop and report instead.

Every work folder you create gets an `OWNER` file with an `expires:` date that you move forward while you need it, you clean your own build outputs when done, and you never delete a folder another owner made before its date has passed. Full rules: "Work folders and disk space" in [AGENTS.md](AGENTS.md).

Delete superseded code instead of keeping compatibility shims or "kept for older kits" branches.

A core's locked nextpnr is only its last known good, not a required pin. If a newer nextpnr closes that core's timing, move the lock forward instead of changing RTL to fit the old version. Timing and seal checks still apply.

## PR scope

- One scope per PR. Don't bundle unrelated fixes.
- The PR body says `Closes #N` for the issue it resolves. Agents may open that issue themselves when opening the PR.
- Small, self-explanatory PRs may skip the issue and the `Closes #N` line.
- Before opening a PR, check for an open PR that already covers the change, and don't duplicate it.
- Stay inside the repo and the scope the task names.
- To be merged, complete a `@codex review` cycle until Codex reports okay (no major issues) or only nitpicky (P3) findings, then mark the PR ready (not draft) and put it in `lane:lander`.

## Shared kits and Powerboat (READ FIRST)

The checklist lives in [docs/ops/shared-kits-and-powerboat.md](docs/ops/shared-kits-and-powerboat.md). Obey it. Kit add, flash, re-image, Linux or FesOS update, baseline promote and rollback: [docs/ops/kit-provisioning.md](docs/ops/kit-provisioning.md). Shared kit rules live in [AGENTS.md](AGENTS.md); do not keep a second copy here.

GPU evidence, the per-GPU lease, and design identity (`BUILD_ID`, front end, `device_family`) are in [Shared GPUs](docs/ops/shared-gpus.md).

Read [AGENTS.md](AGENTS.md) for every other working rule.
