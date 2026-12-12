# Working in FES

## Rules for all agents

Never rebase, force-push, or amend pushed commits on any PR branch or main. Update a PR branch by merging main into it. Don't push to a PR branch you weren't asked to work on.

Never pin a GPU vendor.

Nobody touches Deano's harness (~/harnesses on Powerboat) or its processes.

A core's locked nextpnr is only its last known good, not a required pin. If a newer nextpnr closes that core's timing, move the lock forward instead of changing RTL to fit the old version. Timing and seal checks still apply.

## PR workflow: lanes, merge gate, review, stacks, HIL, ops

This section is the shared rulebook for every agent (Codex, Cursor, Claude, Grok Bot) in DeanoC/fes, nextpnr, yosys and mistral.

### Lanes and labels
- `lane:lander`: Lander's team drives the PR to merge (fixes, review, CI, HIL).
- `lane:deano`: Deano and his side agents own it. Lander's team does not touch it.
- `needs:design`: too big for a merge-fix. Add it together with `lane:deano` to hand a PR back.
- An unlabelled ready PR counts as `lane:lander`.
- Draft means only "not ready for review". It is not an ownership signal.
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
- HIL is PASS on the exact head, N/A, explicitly waived by Deano, or pending nightly qualification for shared RTL or a D12 closure-only sweep under [D12](#shared-rtl-under-d12), but only after the protected main nightly qualification has produced a first baseline. Until then, those PRs need normal pre-merge exact-head kit HIL. Record the disposition per affected cell on mixed PRs. HIL N/A means no kit test applies: the PR changes no kit-run bitstream, firmware or runtime (docs, CI, host tooling only), or the PR is bare-metal TamaGo work under `platform/embedded/` (which cannot be tested on the Linux-focused Kit D25 `de25-j8g` yet). pc386/i386 changes need DE10 kit HIL with restore verified (386 is DE10 tier 1). Outside the shared RTL deferral, DE25 Linux hardware changes use either free DE25 kit and require PASS on the exact head with the restore diff verified. A pass on a diagnostic build does not count.
- The base branch is live, and no open PR uses this head branch as its base.
- Stacks merge top-down. After each merge, the next PR's tree must equal the reviewed tree, or it needs a fresh review.

Merge authority: Lander may merge `lane:lander` PRs in fes, nextpnr, yosys and mistral itself, only after the full gate passes, with `gh pr merge N --squash --match-head-commit <sha>`, and sends Deano an FYI after each merge. Deano merges `lane:deano` PRs or tells Lander to. Other agents do not merge.

### Review
- Before handing a PR off to `lane:lander` for merge, run a `@codex review` cycle (comment `@codex review` and address findings) until Codex reports okay (no major issues) or only nitpicky (P3) findings.
- One full review, then re-reviews check only the fix.
- P3s never block. File a follow-up issue instead.
- Budget is 2 review rounds. After that the PR goes to one owner for a bigger fix, or to `needs:design` + `lane:deano`.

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
- Run pre-merge HIL in parallel with review. For deferred shared RTL or a deferred D12 closure-only sweep (only after a first nightly baseline exists), run applicable HIL against the frozen nightly candidate on the designated kit.
- Use any free kit of the required board type. DE10 jobs can use A or B. DE25 jobs can use J8G (`de25-j8g`, serial `TRWU8J8G`) or CBL (`de25-cbl`, serial `TRWU8CBL`). Only CBL currently has HDMI capture. Use CBL for checks that need HDMI, including a visual MENU restore. Use only `/dev/v4l/by-id/fes-ms2109-hil` and confirm the feed belongs to the claimed kit.
- DE25 work stays on Quartus Pro 26.3 with the managed DE25 HIL flow. Use a runner for the selected serial. A DE10 pass cannot qualify DE25. Include `tamago` in the PR title for bare-metal work under `platform/embedded/`.
- Stop after 2 FAILs on the same head and fix instead.
- Report HIL as started only once the kit is claimed in its status file (see Shared kits below) and the test bundle, image or core under test is loaded on it. A core-only run does not need a bundle install or reflash.
- For Kit A/B, restore exactly the baseline bundle and image named in its status file. For each DE25 kit, follow the serial-bound restore record and verifier in `docs/de25-kit-hil.md`. Log a kit FREE only after the applicable restore checks pass. Baselines are promoted only from main HIL passes.

### Kit HIL baseline tracking
- The kit HIL baseline (shared host plus kit agent and software, recorded in `current.json` in Powerboat's hil-queue) tracks main. Do not pin it to an old host.
- Each DE25 has its own ledger, locks and restore record on Powerboat. Hold both `~/kit-status/de25-<SERIAL>-STATUS.lock` and `~/kit-status/de25-<SERIAL>-STATUS.md.lock` for the entire run. Check the latest ledger entry, claim a verified free kit before access and verify that kit’s identity and baseline before release. J8G uses `~/fes-hil/baselines/current-restore-de25.json`. CBL uses `~/fes-hil/baselines/current-restore-de25-TRWU8CBL.json`.
- J8G’s independent promotion runner builds exact-main MENU and ZX81 with Quartus Pro 26.3, requires both exact-main smokes and verified restore, and updates only the J8G record. The DE25 timer remains enabled only after a clean promotion. The serial-checked J8G recovery procedure in `docs/de25-kit-hil.md` applies only to J8G.
- Powerboat's `lander-baseline-promote.timer` checks every 15 minutes; `lander-baseline-nightly.timer` is the 02:30 Europe/Sofia backstop. Both start `lander-baseline-promote.service`, which runs `baseline-auto.py`. The [tracked poller and its adoption procedure](docs/kit-sharing.md#baseline-promoter-source-and-adoption) compare the complete range from the published baseline commit to `origin/main`, passing that baseline as `--since` to `post-merge-promote.sh`. Merging the tracked source does not install it; verify adoption on Powerboat before relying on this behavior. Let this automation handle main updates; do not run a manual promote after each qualifying merge. The promotion lock is non-blocking: if another run holds it, the timer records `AUTO_WAIT` and leaves the candidate for a later pass. A direct run without `--since` checks only the tip commit, so it does not catch up multiple unchecked commits.
- Baseline promotion considers every non-documentation, non-test file under `sources/FogCast/`, `sources/libmister-runtime/`, `sources/mister-packages/`, `platform/` and `image/`, plus `Makefile`, `scripts/build.py`, `scripts/kit_software.py` and `scripts/environment.py`. ABI or capability changes, and any `abi_path` edit, select hil-queue `core+sw`; that classification does not decide whether to promote the baseline.
- `promote-baseline.sh` builds from fetched main only. It smokes available kits and logs busy kits as `BUSY`; if neither kit is free, maintenance waits for Kit B's lock until it is `FREE`, then continues. It publishes `current.json` only after smoke and activation succeed and keeps the previous baseline. A failed candidate is latched and reported rather than retried automatically.
- `rollback-baseline.sh` restores the previous host, databases and software. Automatic rollback uses it.
- The `hilq.py` dispatcher writes `baseline.json` and a gate entry for dispatched runs. Promote smoke writes `baseline.json` and `stamp.json`; `baseline_change` appends `BASELINE_CHANGE` to `~/lander-poller/gate.log`. Direct `hil-run.sh` and `hil-core.sh` runs do not write that stamp, so runs started outside hilq or promote have no `baseline.json`.
- PRs that bump the ABI or add a capability use the hil-queue core+sw mode: the sealed core runs against a host and kit software built from the PR head, so they do not wait for a promote.
- The host and agent keep accepting the previous ABI minor version (`fes.computer` 1.0 alongside 1.1), so open PRs survive a promote.
- The scripts live in `~/lander-hilq` on Powerboat.

### Toolchains
- Quartus is primary for DE25 (`Pro 26.3`, J8G or CBL), pc386, PC/XT, and DE10 ZX81; Cyclone V uses Quartus Lite. All Quartus runs take a `quartus_jobs.py` lease from a listed host pool (unlisted hosts are refused unless `FES_QUARTUS_ALLOW_UNLISTED=1` is set); remote/burst builds use `quartus_jobs.py remote` and `scripts/sim_jobs.py remote`. Full lease, pool config, cache, and burst rules: [docs/ops/toolchains-and-d12.md](docs/ops/toolchains-and-d12.md#toolchains).

### Shared RTL under D12
- Shared RTL edits identify every affected core/board/lane from transitive compiled inputs and pass affected simulations + synthesis on the reviewed head (with pre-merge exact-head kit HIL until the protected main nightly qualification baseline exists). Nightly candidate promotion and release selection rules: [docs/ops/toolchains-and-d12.md](docs/ops/toolchains-and-d12.md#shared-rtl-under-d12).

### Hard rules
- No rebase, force-push or amend.
- Never relax timing or seal checks.
- For design-v1 records, audited packaging/recording edits do not move `BUILD_ID` and require no rebuild, reseal or HIL when the original sealed package and record are reused unchanged. Toolchain drift is advisory for reuse; rebuilding with a different execution needs fresh timing/seal checks and applicable exact-artifact HIL. A design ID alone is never exact artifact acceptance. The following measured D12 exception still applies to legacy records, the one-time design-ID migration, and design-generating producer changes without RTL edits.
- `design-v1` is frozen; never edit its sets. `design-v2` (#1984, [design](docs/design/rtl-frontend-lanes.md#design-identity-policies)) keeps every v1 rule and adds two roles that leave the design ID but stay in the record identity: `evidence` (the i386 oracle, the lockstep suite less `yosys_netlist.py`, the pc386 lockstep runners, and fes.pcxt-dos's Verilator lint configuration, testbench C++ and testbench tops under `cores/fes-pcxt/sim`), with its own `identities.evidence` digest, and `firmware-generator` (the pc386 firmware recipe and `firmware.lock`), whose output digests, `rom_hex` included, the record's `firmware` parameter must carry. Never give either role to a file a compiler reads or code the seal process runs. Adding a file to `oracle_sources.toml` adds it to `EVIDENCE_INPUTS` in the same commit; the v2 sets are append-only and never take a path a sealed v2 record holds. A v1-to-v2 move is a one-time design-ID migration and takes a normal reseal. An evidence-only change does not by itself allow reuse of a sealed package: that needs a fresh full lockstep on the current suite against the regenerated CPU netlist (#1984 S3). For fes.pcxt-dos (on design-v2 since #2096), a lint configuration or testbench file added under `cores/fes-pcxt/sim` goes into `PCXT_EVIDENCE_INPUTS` in the same commit; `sim_fes_pcxt.py`, the `.S` programs and the BIOS and FreeDOS locks stay design because the seal runs or reads them. After an evidence-only change there, the sealed fes.pcxt-dos package may be reused once the pcxt sim targets pass in CI on the new configuration (Deano, 22 Nov 2026). That means the full pcxt suite, `sim-fes-pcxt-dos` included: a PR touching `cores/fes-pcxt/sim` runs it in place of the smoke tier (`FULL_TIER_INPUTS` in `scripts/ci_simulations.py`).
- For actual shared RTL changes, apply [nightly qualification](#shared-rtl-under-d12). The following measured exception covers a different case. A change that moves a core's `BUILD_ID` only through its build record or source closure (a producer script, lock or helper edit, with no RTL change) needs no reseal or HIL when the PR shows all of: the core's Yosys netlist (for a native Quartus front end, its QSF) is byte-identical to main apart from the `BUILD_ID` constant and from file paths in `src` attributes (the checkout and the tool install directory: a toolchain at the same commit is the same toolchain wherever it is installed); a build with the PR's tooling and main's `BUILD_ID` reproduces main's RBF byte for byte; and the PR's own build passes the core's normal timing and seal gates. Until the protected main nightly qualification has produced a first baseline, a full core still owes all three conditions pre-merge. After that baseline exists, the PR records the netlist comparison (the first condition) for each affected core pre-merge; the RBF reproduction, the timing and seal gate and the HIL move to the nightly candidate, as for shared RTL. A failed netlist comparison means the core counts as touched and keeps every pre-merge gate. "Main" in those comparisons means the PR's current merge base. Merging main forward does not by itself void recorded evidence: a comparison still holds for a core whose compiled source set is unchanged between the old base and the new one and whose route-deciding inputs are unchanged too — its toolchain lock, its timing and pin constraints, and its placement recipe. Where any of those moved, the RBF comparison must be re-measured for that core even where its netlist is byte-identical, because a different router, constraint or seed list places the same netlist differently. A core whose compiled source set did change still keeps its recorded comparison where main's own netlist is byte-identical at the old base and the new one, apart from the `BUILD_ID` constant and the paths this rule already exempts. Run both sides with one tool install, and in the same checkout path where that is possible, so the comparison is byte-identical with nothing normalised away. Record both digests, and the command that produced them, in the PR's validation record. That measurement is the only thing that carries: that a change looks inert is not evidence that it is. Where the netlist moved, the comparison is re-measured however small the source change was. Quartus maps a different `BUILD_ID` constant differently, so resource counts and the RBF may differ; that alone does not need a reseal. Any other difference needs the core's normal reseal and HIL. (#1581, D12)
- For a core the support matrix records at `check_level: reduced`, that same closure change owes only the first of those three: its netlist comparison is still measured and recorded exactly as the rule above says, and the RBF reproduction, the timing and seal gate and the HIL are not expected of it. A netlist that is not byte-identical puts that core back under the full rule, as does any change that touches the core's own RTL, programs, toolchain lock or placement recipe, and as does any change that ships it. The levels are derived in `docs/support-matrix.py` from the quality ladder in `docs/plans/forward-plan.md` and are listed in [the support matrix](docs/support-matrix.md): they say which cores a sweep is not about, and they never lower a gate on work being done to a core, which the rule above this one still forbids. (#1863, accepted 2026-11-15)
- Do not close PRs without Deano's OK.


### Ops & Machines
- Check disk (`>=30G` free), use heartbeats/time caps, and run hardware/Quartus/burst jobs on designated hosts (Powerboat `~/kit-status/`, `chip-30x0-ai-dev`, `fes-gcp-burst`). Machine specs and capture rules: [docs/ops/toolchains-and-d12.md](docs/ops/toolchains-and-d12.md#machines).

## PR scope

- One scope per PR. Don't bundle unrelated fixes.
- The PR body says `Closes #N` for the issue it resolves. Agents may open that issue themselves when opening the PR.
- Small, self-explanatory PRs may skip the issue and the `Closes #N` line.
- Before opening a PR, check for an open PR that already covers the change, and don't duplicate it.
- Stay inside the repo and the scope the task names.


## Shared kits and Powerboat (READ FIRST)

Claim any kit in Powerboat `~/kit-status/` (`kitA-STATUS.md`, `kitB-STATUS.md`, `de25-TRWU8J8G-STATUS.md`, `de25-TRWU8CBL-STATUS.md`) before touching it, keep Kit B's `usb-storage.quirks=152d:0583:i`, restore and verify the baseline image & bundle before freeing, never run broad `pkill`/`killall` or interactive OAuth/browser logins on Powerboat, and never open unrelated PRs on archived component repos. Full checklist: [docs/ops/shared-kits-and-powerboat.md](docs/ops/shared-kits-and-powerboat.md).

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
  add compatibility shims, fallbacks or "kept for older kits" branches: both kits
  are test kits and an SD reburn is pre-approved. Removal needs no special
  justification. Keeping legacy code does. [#871](https://github.com/DeanoC/fes/issues/871)
  tracks the current list. `make deadcode` fails CI on unused Go functions,
  types, fields and variables; delete what it reports.


## Shared GPUs

All GPU fits/replays on Powerboat (HIP), `chip-30x0-ai-dev` (CUDA), and Apple Silicon Macs (Metal) go through `gpu-run` leases (`GPU_LEASE_MAX_PER_OWNER=2` for Lander); HIP/CUDA/Metal yield bit-identical route outcomes. Full lease, design-identity, and setup details: [docs/ops/shared-gpus.md](docs/ops/shared-gpus.md).

## Timing-failure playbook (P&R misses)

Never relax clocks, SDC/QSF constraints, timing gates, or seals (`--timing-allow-fail` forbidden). For timing misses or pin bumps, follow the bounded search matrix, 6h GPU budget, Wizball `runs.jsonl` archiving (`scripts/archive_validation.py`), and fresh production-build requirements in [docs/ops/timing-failure-playbook.md](docs/ops/timing-failure-playbook.md).

## Hardware, media and releases

Pre-release PRs validate only the changed artifact's affected software/hardware path (`scripts/hil_plan.py`), and image/media changes go through `make media`, `make verify-media`, and `make rollback-media` under the media lease. Full release and media runbook: [docs/ops/pre-release-and-media.md](docs/ops/pre-release-and-media.md).

## Operational runbooks

See [docs/ops/README.md](docs/ops/README.md) for the full extracted runbooks referenced above.

## Finish with a handoff

State scope, base and result commit (or uncommitted diff), tests and results,
hardware evidence class, effects on module/shared contracts, and the next
integration step. Commit, push and open PRs as needed without further approval.
To be merged, complete a `@codex review` cycle until Codex reports okay (no
major issues) or only nitpicky (P3) findings, then mark the PR ready (not draft)
and put it in `lane:lander`. Merging requires review by Deano or another
agent/model reviewer; agents never merge on their own authority.
