# Working in FES

## Rules for all agents

Never rebase, force-push, or amend pushed commits on any PR branch or main. Update a PR branch by merging main into it. Don't push to a PR branch you weren't asked to work on.

GPU work goes through `gpu-run`. HIP, CUDA, Metal and CPU are equal nextpnr evidence. Don't require a specific GPU, vendor or host. One job per physical GPU; a leased GPU must be the device that ran. Details: [Shared GPUs](docs/ops/shared-gpus.md). Every Quartus run holds the Quartus lease (`python3 scripts/quartus_jobs.py run --edition lite|pro -- ...` from `sources/misteross` for shell scripts/manual runs; see [Quartus hosts](docs/design/quartus-hosts.md)). The pool is the host file (`$FES_QUARTUS_POOL_FILE`, else `~/.config/fes/quartus-pool.toml`, else `/etc/fes/quartus-pool.toml`); the in-repo table is only the fallback, and an unlisted host is refused.

Nobody kills a GPU job, and nobody touches Deano's harness (~/harnesses on Powerboat) or its processes.

Never relax a seal or timing check; stop and report instead.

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

The checklist lives in [docs/ops/shared-kits-and-powerboat.md](docs/ops/shared-kits-and-powerboat.md). Obey it.

Kits of the same type are equivalent. DE10-Nano kits (A and B) are interchangeable. DE25-Nano kits (J8G `TRWU8J8G` and CBL `TRWU8CBL`) are interchangeable. Never substitute a DE10 kit for a DE25 kit or the reverse. One job per kit: claim that kit's ledger (every DE25 claim must go through `de25_pool.py --wait --run`, not a hand-rolled `flock`), restore its own baseline, and keep the serial-bound identity check and card-write guard. Both DE25 kits share one HDMI capture switch. Capture defaults to J8G; CBL's HDMI capture is unusable (USB fault), so non-video jobs prefer CBL and video jobs default to J8G.

Bare-metal TamaGo (`platform/embedded/`) needs exact-head DE25 kit HIL, the same as Linux. A flaky result is investigated and rerun, not waived. SD boot trials need no separate human approval. Flash, JTAG and QSPI writes still need the owner's direct message.

GPU evidence, the per-GPU lease, and design identity (`BUILD_ID`, front end, `device_family`) are in [Shared GPUs](docs/ops/shared-gpus.md).

Read [AGENTS.md](AGENTS.md) for every other working rule.
