# Working in FES

## Rules for all agents

Never rebase, force-push, or amend pushed commits on any PR branch or main. Update a PR branch by merging main into it. Don't push to a PR branch you weren't asked to work on.

Running a core never needs a new SD card or OS image. Send its `.fcore` package over the network to a kit that is already running: [Run a core on a kit](docs/run-a-core.md). Don't build an image or write a card to try a core.

GPU work goes through `gpu-run`. HIP, CUDA, Metal and CPU are equal nextpnr evidence. Don't require a specific GPU, vendor or host. One job per physical GPU; a leased GPU must be the device that ran. Full rules: [docs/ops/shared-gpus.md](docs/ops/shared-gpus.md).

Every Verilator build and simulation on a listed build host goes through the Verilator queue. For a pushed commit, dispatch with `python3 scripts/verilator_jobs.py remote --host auto -- ...` from `sources/misteross`. Use `verilator_jobs.py run` only for uncommitted bytes, a local tree, or a job that must stay on this host (`--stay` when the tree or outputs are local). Do not run raw unleased `verilator` or `V*` simulation binaries on Powerboat or the other listed hosts. `fes-hetzner` is preferred when it has Verilator and capacity; Verilator 5.032 is installed at `/usr/local/bin/verilator` there, and `pick` still skips a host that has no `verilator`. Full rules: [docs/design/verilator-hosts.md](docs/design/verilator-hosts.md).

Nobody touches Deano's harness (~/harnesses on Powerboat) or its processes.

DE25 dual-OS parity ([ADR 0018](docs/adr/0018-de25-dual-os-parity.md)): DE25 FesOS and DE25 Linux are co-equal first-class OS targets. Every new DE25 feature, core loader/runtime interface, or user flow must be implemented on both OSes (in the same PR, or paired with an explicit tracked parity PR/issue before closing the feature). Do not widen the gap between DE25 Linux and DE25 FesOS. Under [ADR 0019](docs/adr/0019-shared-go-de25-runtime-and-flows.md), new DE25 runtime loaders and Phase 2 flows should target shared pure-Go packages behind thin OS-driver/store interfaces rather than duplicating logic across C++ and Go.

A core's locked nextpnr is only its last known good, not a required pin. If a newer nextpnr closes that core's timing, move the lock forward instead of changing RTL to fit the old version. Timing and seal checks still apply.

## Work folders and disk space

1. Every folder you create for work (scratch builds, worktrees, kit runs, caches) gets an `OWNER` file at its top before you put anything big in it.
2. `OWNER` says who made it (tool and project or thread), what it is for, and when it can go. It always has an `expires:` date (`YYYY-MM-DD`, kept through that UTC day, or an ISO datetime). You may add a `when:` condition such as "PR 948 merged", but the date is still required. The prune on the Quartus and Verilator hosts reads only `expires:`. It keeps a run whose `OWNER` has no `expires:` until the host owner age cap (default 7 days) and lists it in the prune report.
3. While you still need the folder, move `expires:` forward before it passes. Once the date has passed, a clean-up may delete the folder after the checks in rule 6, whoever made it. For a folder that scripts keep using (caches, vendor files, kit backups), add `renew: 30 days` and list it in the renewal list on that machine (on Powerboat, `~/fes-scratch/.project-sweep/renew`, read daily by `~/bin/fes-owner-renew`). Take it off the list when nothing uses it any more.
4. When the job is done, delete your own build outputs (Quartus trees, `out/`, images, vendor zips). Keep only logs and small result files, then set `expires:` to today.
5. Nothing a script or another job reads may live in a dated work folder. Put lasting files in a named, documented place, and note that place in `OWNER`.
6. Before deleting anything, check for open files and running jobs, and check that no kit restore record or status file names it.
7. Never delete or edit a folder whose `OWNER` names someone else, unless its `expires:` date has passed (rule 3). If there is no `OWNER` file, it is not yours: report it, and don't delete it. The Quartus and Verilator run pruners are the exception for finished job directories under their `runs/` roots: an unowned finished run expires after the host unowned age (default 6 hours).
8. A weekly report lists the biggest folders that have no `OWNER` or are past their date. It deletes nothing.

Example `OWNER` file:

```
owner: claude / FES project / thread "Build arcade loader with Pac-Man"
purpose: Pac-Man and PSX DE25 fits and kit runs for PR 948
created: 2026-12-21
expires: 2027-01-05
keep: logs/*.log, reports/
```

## PR workflow: lanes, merge gate, review, stacks, HIL, ops

This section is the shared rulebook for every agent (Codex, Cursor, Claude, Grok Bot) in every fes-system repository, and in nextpnr, yosys and mistral. [Repositories](#repositories) says what differs outside fes.

### Lanes and labels
- `lane:lander`: Lander's team drives the PR to merge (fixes, review, CI, HIL).
- `lane:deano`: Deano and his side agents own it. Lander's team does not touch it.
- `needs:design`: too big for a merge-fix. Add it together with `lane:deano` to hand a PR back.
- Lander takes only PRs that carry `lane:lander`. An unlabelled PR is not merged, in any repository. The pin and upstream sync workflows open their PRs without a label, so whoever finishes one adds it.
- A PR that is reviewed and green but waits for something else (a nightly, another PR, Deano's OK) stays a draft, and its description says what it waits for. Mark it ready and add the label together.
- Draft means "not ready to merge yet". It is not an ownership signal.
- To hand off a PR for merge, run a `@codex review` cycle until Codex reports okay (no major issues) or only nitpicky (P3) findings, then mark the PR ready (not draft), add `lane:lander`, and comment why and what is left.
- To hand off between lanes otherwise, swap the lane label and comment why and what is left.
- Take `lane:deano` work only when Deano assigned it to you.

### Merge gate
Merge only when all of these hold:
- The PR is ready (not draft) and in `lane:lander` (for Lander merges; Deano merges `lane:deano` PRs or tells Lander to).
- The head SHA is exactly the one checked.
- CI is green: `gh pr checks N --json name,bucket --jq 'if length==0 then error("no checks") else map(select(.bucket!="pass" and .bucket!="skipping")) | length end'` exits 0 and prints `0`. Any error, no checks, or a non-zero count means not green.
- 0 unresolved review threads.
- A clean SuperGrok or Codex review on the exact head (okay / no major issues, or only nitpicky P3 findings). One exception: a clean review carries over to a new head that only adds a merge from the base branch, when the PR's own diff against its base is unchanged and CI is green on the new head.
- HIL is PASS on the exact head, N/A, or explicitly waived by Deano. It is owed for the cores the PR changes or rebuilds; a core that only picks up a shared change at its next build owes HIL at that build, not on this PR ([Shared RTL under D12](#shared-rtl-under-d12)). Record the disposition per affected cell on mixed PRs. HIL N/A means no kit test applies: the PR changes no kit-run bitstream, firmware or runtime (docs, CI, host tooling, tests only). Bare-metal FesOS (`platform/embedded/`) needs exact-head DE25 kit HIL; a flaky result is investigated and rerun, not waived. pc386/i386 changes need DE10 kit HIL with restore verified (386 is DE10 tier 1). DE25 hardware changes, Linux and FesOS, use any DE25 kit and require PASS on the exact head with that kit's restore diff verified. A pass on a diagnostic build does not count. A DE10 pass does not satisfy DE25, or the reverse.
- The base branch is live, and no open PR uses this head branch as its base.
- Stacks merge top-down. After each merge, the next PR's tree must equal the reviewed tree, or it needs a fresh review.

Merge authority: Lander may merge `lane:lander` PRs in every fes-system repository, nextpnr, yosys and mistral itself, only after the full gate passes, with `gh pr merge N --squash --match-head-commit <sha>` (`--merge` for a MiSTer fork's upstream sync PR), and sends Deano an FYI after each merge. Deano merges `lane:deano` PRs or tells Lander to. Other agents do not merge.

### Repositories
Every fes-system repository has GitHub issues switched on, the `lane:lander`, `lane:deano` and `needs:design` labels and an `AGENTS.md` that points here and says what differs there. That file wins for its own repository.

| Repository | PR base | What differs |
| --- | --- | --- |
| `fes` | `main` | Nothing: this file. |
| `fes-distribution` | `main` | Pins and the catalog spec. A merged pin is built and published to nightly. HIL is N/A: the nightly runs it. |
| MiSTer forks (`*_MiSTer`) | `fes`, never the upstream mirror | HIL is owed at the pin, not on the fork PR. Upstream sync PRs take a merge commit. |
| Native core families (`fes-<family>`) | `main` | HIL is owed at the pin, not on the family PR. |
| `website` | `main` | A merge deploys fes-system.org. HIL is N/A. |

Whoever creates a repository sets it up for Lander before its first PR:

1. Switch issues on (GitHub creates a fork with them off) and create the labels:

   ```sh
   R=fes-system/<name>
   gh repo edit $R --enable-issues
   gh label create lane:lander -R $R --force --color 1D76DB --description "Lander's team drives it to merge"
   gh label create lane:deano -R $R --force --color d380f5 --description "Deano and his side agents own this work."
   gh label create needs:design -R $R --force --color d93f0b --description "Requires a design change before merge."
   ```

2. Add `AGENTS.md`, and a `CLAUDE.md` holding only `@AGENTS.md`, on the branch PRs merge into. `make port-init` writes both for a MiSTer fork. For another repository, copy the ones from the closest repository above and correct the base branch, the checks and the kit-test rule.
3. Add a row to the table above if it is a new kind of repository.

Every repository's README and GitHub description say what it is today (Deano, 2 January 2027):

- A PR that changes what a user or builder would read there updates the README in the same PR.
- A fork's own README starts with what it is for, where it comes from and what we changed. In a MiSTer fork, `fes/README.md` has the full list with reasons. Keep upstream's text below.
- The description names FES and, for a fork, its upstream: `gh repo edit <owner>/<name> --description "..."`. A cloud session can't change it, so it says what the description should be in its handoff.

### Review
- Before handing a PR off to `lane:lander` for merge, run a `@codex review` cycle (comment `@codex review` and address findings) until Codex reports okay (no major issues) or only nitpicky (P3) findings.
- One full review, then re-reviews check only the fix.
- P3s never block. File a follow-up issue instead.
- Budget is 4 review rounds. After that the PR goes to one owner for a bigger fix, or to `needs:design` + `lane:deano`.

### Stacks
- Max stack depth is 2. Land deeper work on main behind feature flags.
- One owning agent per stack, end to end.
- Batch fixes. Update a PR branch from main (by merge, never rebase; see the rules at the top) only when it is needed: a conflict, or a main fix the PR depends on. Don't merge main in just to stay current.
- A clean review carries over across base-only merges (see the merge gate exception).

### PR size
- Prefer one PR per coherent feature or milestone, not one PR per step.
- Don't mix unrelated subsystems in one PR.
- Don't split work into stacked chains. Stacks stay at most 2 deep.
- Put unfinished new work behind a feature flag and land it on main (trunk-based) instead of holding long stacks. A flag gates new code that is not done yet; it is not a compatibility shim. Don't use flags to keep old paths alive, and remove the flag when the work is finished (see "Delete superseded code" below).
- Small PRs are still right for isolated fixes.

### HIL
- Run pre-merge HIL in parallel with review. Use any free kit of the required type.
- DE25 paths (Linux board, package, runtime, image, and bare-metal FesOS) run on any free DE25 kit in the live pool ([kit capabilities](docs/ops/shared-kits-and-powerboat.md)). DE10 paths run on any free DE10 kit (A or B). Do not name a kit: say what the job needs and let the queue pick ([when a kit may be named](docs/ops/shared-kits-and-powerboat.md#let-the-queue-pick-the-kit)). DE25 work stays on Quartus Pro 26.3. A DE10 pass does not satisfy a DE25 check. Jobs that need HDMI capture go to J8G, the only DE25 kit that has it, by passing `--needs-video yes`, not `--kit J8G`. A job that omits `--needs-video` defaults to network frame capture, which works on any DE25 kit running the FES runtime (`--needs-video network`). Joined kits take only jobs that pass `--joined-kits`. Include `tamago` in the PR title for `platform/embedded/` work. QEMU, host tests and cross-builds stay the CI lane and do not replace kit HIL.
- Stop after 2 FAILs on the same head and fix instead.
- Report HIL as started only once the kit is claimed in its status file (see Shared kits below) and the test bundle, image or core under test is loaded on it. A core-only run does not need a bundle install or reflash.
- For a DE10 kit, restore exactly the baseline bundle and image named in its status file. For a DE25 kit, follow that kit's serial-bound restore record and verifier in `docs/de25-kit-hil.md`. Log a kit FREE only after the applicable restore checks pass. Baselines are promoted only from main HIL passes.

### Kit HIL baseline tracking
- The kit HIL baseline (shared host plus kit agent and software, recorded in `current.json` in Powerboat's hil-queue) tracks main. Do not pin it to an old host.
- DE25 kits in the live pool follow the same claim, lock, exact-head HIL, restore and recovery rules as DE10. The pool is the lab kits J8G and CBL, plus any kits that joined by themselves. Get the live list from `de25_pool.py` (no arguments or `--queue`), the files in Powerboat `~/kit-status/`, `kit_hold.py status`, or [Shared kits and Powerboat](docs/ops/shared-kits-and-powerboat.md). Each kit has its own ledger, locks and restore baseline. `de25_kit_update.py` moves the kits in its list, and their records, to the kit software of `main` once a day ([how](docs/ops/kit-provisioning.md#de25-test-kits-follow-main)). Recover a kit on its own serial console when that console is attached to this host, as `docs/de25-kit-hil.md` describes. A joined kit has a serial console only when `kit_join.py` has recorded a verified USB-serial binding and that device is present on this host.
- Powerboat's `lander-baseline-promote.timer` checks every 15 minutes; `lander-baseline-nightly.timer` is the 02:30 Europe/Sofia backstop. Both start `lander-baseline-promote.service`, which runs `baseline-auto.py`. The [tracked poller and its adoption procedure](docs/kit-sharing.md#baseline-promoter-source-and-adoption) compare the complete range from the published baseline commit to `origin/main`, passing that baseline as `--since` to `post-merge-promote.sh`. Merging the tracked source does not install it; verify adoption on Powerboat before relying on this behavior. Let this automation handle main updates; do not run a manual promote after each qualifying merge. The promotion lock is non-blocking: if another run holds it, the timer records `AUTO_WAIT` and leaves the candidate for a later pass. A direct run without `--since` checks only the tip commit, so it does not catch up multiple unchecked commits. Kit add, flash, re-image, image update, promote and rollback steps are in [docs/ops/kit-provisioning.md](docs/ops/kit-provisioning.md).
- Baseline promotion considers every non-documentation, non-test file under `sources/FogCast/`, `sources/libmister-runtime/`, `sources/mister-packages/`, `platform/` and `image/`, plus `Makefile`, `scripts/build.py`, `scripts/kit_software.py` and `scripts/environment.py`. ABI or capability changes, and any `abi_path` edit, select hil-queue `core+sw`; that classification does not decide whether to promote the baseline.
- `promote-baseline.sh` builds from fetched main only. It smokes available kits and logs busy kits as `BUSY`; if neither kit is free, maintenance waits for Kit B's lock until it is `FREE`, then continues. It publishes `current.json` only after smoke and activation succeed and keeps the previous baseline. A failed candidate is latched and reported rather than retried automatically.
- `rollback-baseline.sh` restores the previous host, databases and software. Automatic rollback uses it.
- The `hilq.py` dispatcher writes `baseline.json` and a gate entry for dispatched runs. Promote smoke writes `baseline.json` and `stamp.json`; `baseline_change` appends `BASELINE_CHANGE` to `~/lander-poller/gate.log`. Direct `hil-run.sh` and `hil-core.sh` runs do not write that stamp, so runs started outside hilq or promote have no `baseline.json`.
- PRs that bump the ABI or add a capability use the hil-queue core+sw mode: the sealed core runs against a host and kit software built from the PR head, so they do not wait for a promote.
- The host and agent keep accepting the previous ABI minor version (`fes.computer` 1.0 alongside 1.1), so open PRs survive a promote.
- The scripts live in `~/lander-hilq` on Powerboat.

### Toolchains
- Quartus is primary for DE25 (`Pro 26.3`, any DE25 kit), pc386, PC/XT, and DE10 ZX81; Cyclone V uses Quartus Lite. All Quartus runs take a `quartus_jobs.py` lease from a listed host pool (unlisted hosts are refused unless `FES_QUARTUS_ALLOW_UNLISTED=1` is set). For a pushed commit, dispatch with `quartus_jobs.py remote --host auto`; use `run` only for uncommitted bytes or a job that must stay local. Burst still needs `--burst`. Full lease, pool config, cache, and burst rules: [docs/ops/toolchains-and-d12.md](docs/ops/toolchains-and-d12.md#toolchains).
- Every Verilator build and simulation on a listed build host takes a `verilator_jobs.py` lease. For a pushed commit, dispatch with `verilator_jobs.py remote --host auto`; use `run` only for uncommitted bytes or a job that must stay local. Do not run raw unleased `verilator` or `V*` simulation binaries on Powerboat. Multi-target remote simulations still use `scripts/sim_jobs.py remote`, which runs each target under the Verilator lease when that checkout has the queue. Burst still needs `--burst`. Full rules: [docs/design/verilator-hosts.md](docs/design/verilator-hosts.md).

### Shared RTL under D12
- Cores are applications on the FES OS (Deano, 2026-12-06). A built core package stays in use until something the core owns changes (its paths in `config/core-ownership.toml`, producer script, toolchain lock or recipe), an interface it declares bumps its major version, or someone asks for a rebuild. A minor interface bump is compatible and rebuilds nothing. Full rules: [When a core is rebuilt](docs/nightly-qualification.md#when-a-core-is-rebuilt).
- Shared RTL, generators and board infrastructure act like a statically linked library: a change there reaches a core the next time that core is built. A PR that changes them passes the shared-unit benches and the checks for the cores it owns on the reviewed head. It owes no rebuild, netlist comparison, reseal or HIL for other cores. The nightly simulates every core and files a regression issue when one breaks; it never withdraws a package.
- Work on a core itself keeps every normal gate: timing, seal and exact-artifact HIL on the build that ships. When a core is next built, that build owes them too, whatever shared change it picks up. Details: [docs/ops/toolchains-and-d12.md](docs/ops/toolchains-and-d12.md#shared-rtl-under-d12).

### Hard rules
- No rebase, force-push or amend.
- Never relax timing or seal checks.
- Never feed a DE25 core's PLL from another PLL. Read the [PLL rules](sources/misteross/cores/fes-common/rtl/clock/README.md#pll-rules-for-de25-cores) before you choose or change a core's clocks.
- For design-v1 records, audited packaging/recording edits do not move `BUILD_ID` and require no rebuild, reseal or HIL when the original sealed package and record are reused unchanged. Toolchain drift is advisory for reuse; rebuilding with a different execution needs fresh timing/seal checks and applicable exact-artifact HIL. A design ID alone is never exact artifact acceptance.
- `design-v1` is frozen; never edit its sets. `design-v2` (#1984, [design](docs/design/rtl-frontend-lanes.md#design-identity-policies)) keeps every v1 rule and adds two roles that leave the design ID but stay in the record identity: `evidence` (the i386 oracle, the lockstep suite less `yosys_netlist.py`, the pc386 lockstep runners, and fes.pcxt-dos's Verilator lint configuration, testbench C++ and testbench tops under `cores/fes-pcxt/sim`), with its own `identities.evidence` digest, and `firmware-generator` (the pc386 firmware recipe and `firmware.lock`), whose output digests, `rom_hex` included, the record's `firmware` parameter must carry. Never give either role to a file a compiler reads or code the seal process runs. Adding a file to `oracle_sources.toml` adds it to `EVIDENCE_INPUTS` in the same commit; the v2 sets are append-only and never take a path a sealed v2 record holds. A v1-to-v2 move is a one-time design-ID migration and takes a normal reseal. An evidence-only change does not by itself allow reuse of a sealed package: that needs a fresh full lockstep on the current suite against the regenerated CPU netlist (#1984 S3). For fes.pcxt-dos (on design-v2 since #2096), a lint configuration or testbench file added under `cores/fes-pcxt/sim` goes into `PCXT_EVIDENCE_INPUTS` in the same commit; `sim_fes_pcxt.py`, the `.S` programs and the BIOS and FreeDOS locks stay design because the seal runs or reads them. After an evidence-only change there, the sealed fes.pcxt-dos package may be reused once the pcxt sim targets pass in CI on the new configuration (Deano, 22 Nov 2026). That means the full pcxt suite, `sim-fes-pcxt-dos` included: a PR touching `cores/fes-pcxt/sim` runs it in place of the smoke tier (`FULL_TIER_INPUTS` in `scripts/ci_simulations.py`).
- Do not close PRs without Deano's OK. One kind has it for good (Deano, 25 December 2026): a bot's pin PR (`port-pin/*`) that a newer one replaces. CI closes those; close by hand the ones it leaves open, once nobody works with them.


### Ops & Machines
- Check disk (`>=30G` free), use heartbeats/time caps, and run hardware/Quartus/Verilator/burst jobs on designated hosts (Powerboat `~/kit-status/`, `chip-30x0-ai-dev`, `fes-hetzner`, `fes-gcp-burst`). Machine specs and capture rules: [docs/ops/toolchains-and-d12.md](docs/ops/toolchains-and-d12.md#machines).

## PR scope

- One scope per PR. Don't bundle unrelated fixes.
- The PR body says `Closes #N` for the issue it resolves. Agents may open that issue themselves when opening the PR.
- Small, self-explanatory PRs may skip the issue and the `Closes #N` line.
- Before opening a PR, check for an open PR that already covers the change, and don't duplicate it.
- Stay inside the repo and the scope the task names.


## Shared kits and Powerboat (READ FIRST)

Claim any kit in Powerboat `~/kit-status/` before touching it (`kitA-STATUS.md`, `kitB-STATUS.md`, lab DE25 files `de25-<SERIAL>-STATUS.md`, and joined DE25 files `joined-de25-<SERIAL>-STATUS.md`). The live DE25 pool is the lab kits J8G and CBL plus any kits that joined by themselves; get the current list from [docs/ops/shared-kits-and-powerboat.md](docs/ops/shared-kits-and-powerboat.md). Every DE25 kit claim must go through `de25_pool.py --wait --run` (FIFO queue), not a hand-rolled `flock` or a pool call without `--wait`. Kits of one type are equivalent, so do not pass `--kit` unless the test cannot give a valid result on another kit, and then write the reason in the PR or job notes. Keep Kit B's `usb-storage.quirks=152d:0583:i`, restore and verify that kit's baseline image and bundle before freeing, never run broad `pkill`/`killall` or interactive OAuth/browser logins on Powerboat, and never open unrelated PRs on archived component repos. Full checklist: [docs/ops/shared-kits-and-powerboat.md](docs/ops/shared-kits-and-powerboat.md). Provisioning, flashing, re-imaging and baseline update: [docs/ops/kit-provisioning.md](docs/ops/kit-provisioning.md).

## Start every task here

1. Read [README.md](README.md) and [the project map](docs/project-map.md);
   add [core status](docs/core-status.md) when a described core is involved.
2. Pick the owner below, state the change and its bounded scope, and preserve
   unrelated work. The user's task defines the scope.
3. For component edits, read that component's `AGENTS.md`, `README.md` and the
   architecture section for the path you change, then trace that path.
4. Commands are in [the development guide](docs/development.md). Resolve stale
   prose against the code and [current boundaries](docs/component-boundaries.md).
   Plans and dated validation records are context, not instructions
   ([documentation index](docs/README.md)).
   A change that makes [What FES is today](docs/what-fes-is-today.md) wrong
   (a core, a port, a repository, what is released) updates it in the same PR.

## Choose the owner

| Work | Owner |
| --- | --- |
| Component selection, compatibility, orchestration, image assembly (`image/`) and integration evidence | FES |
| UI, game library, host services, network-facing target agent | FogCast |
| FPGA programming, physical lifecycle, media/input delivery and hardware recovery | libmister-runtime |
| FPGA source builds, RBF provenance, simulations and compiler recipes | misteross (`sources/misteross`) |
| Shared board/protocol/source definitions and their schema/emitter | mister-packages |

Physical transitions stay in the runtime; network/session coordination stays in
the FogCast agent. Main_MiSTer is a comparison reference, not a dependency. Core
settings and progress follow the [core persistence guide](docs/core-persistence.md);
never infer persistence from a display name, package path or raw RBF.

## Change and validate

- One task, one FES worktree at `out/dev/<task>` and one branch, covering
  every affected module. Agree file ownership before parallel edits.
- A shared-definition change regenerates its consumers in the same change
  (`make generate`, then `make check`).
- Use the component's focused tests while developing, then `make test-changed`
  and parent checks. `make dev` is the incremental native integration build;
  keep cold `make build` / `make verify` and Quartus for stabilized integration.
- Parent builds use committed module bytes. Never claim a build tested edits it
  did not select.
- Delete superseded code; don't keep it. When a replacement lands, remove the
  old path, its tests, build targets and docs in the same or the next PR. Don't
  add compatibility shims, fallbacks or "kept for older kits" branches: the
  kits are test kits and an SD reburn is pre-approved for a change to the OS or boot
  files (a core change [never needs one](docs/run-a-core.md)). Removal needs no special
  justification. Keeping legacy code does. The current list is tracked as
  archive DeanoC/fes#871. `make deadcode` fails CI on unused Go functions,
  types, fields and variables; delete what it reports.


## Shared GPUs

All GPU fits and replays go through `gpu-run`. HIP, CUDA, Metal and CPU are equal nextpnr evidence. One flock per physical GPU; no per-owner cap and no owner yields. Full lease, design-identity, and setup details: [docs/ops/shared-gpus.md](docs/ops/shared-gpus.md).

## Timing-failure playbook (P&R misses)

Never relax clocks, SDC/QSF constraints, timing gates, or seals (`--timing-allow-fail` forbidden). For timing misses or pin bumps, follow the bounded search matrix, 6h GPU budget, Wizball `runs.jsonl` archiving (`scripts/archive_validation.py`), and fresh production-build requirements in [docs/ops/timing-failure-playbook.md](docs/ops/timing-failure-playbook.md).

## Hardware, media and releases

Pre-release PRs validate only the changed artifact's affected software/hardware path (`scripts/hil_plan.py`), and image/media changes go through `make media`, `make verify-media`, and `make rollback-media` under the media lease. Full release and media runbook: [docs/ops/pre-release-and-media.md](docs/ops/pre-release-and-media.md).

## Operational runbooks

See [docs/ops/README.md](docs/ops/README.md) for the full extracted runbooks referenced above. Kit provisioning, flashing, re-imaging and updating: [docs/ops/kit-provisioning.md](docs/ops/kit-provisioning.md).

## Finish with a handoff

State scope, base and result commit (or uncommitted diff), tests and results,
hardware evidence class, effects on module/shared contracts, and the next
integration step. Commit, push and open PRs as needed without further approval.
To be merged, complete a `@codex review` cycle until Codex reports okay (no
major issues) or only nitpicky (P3) findings, then mark the PR ready (not draft)
and put it in `lane:lander`. Merging requires review by Deano or another
agent/model reviewer; agents never merge on their own authority.
