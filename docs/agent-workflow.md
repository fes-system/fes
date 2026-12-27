# Working with agents through FES

Every agent starts with [AGENTS.md](../AGENTS.md),
[the project map](project-map.md) and the owning module's instructions. The
first-party modules under `sources/` share the FES repository and commit history.
Keep their architectural ownership separate while making cross-module changes
in one branch and PR.

## Repository retirement

The former DeanoC/FogCast, DeanoC/libmister-runtime, DeanoC/mister-packages
and DeanoC/misteross repositories are archived. All development and PRs go to
fes-system/fes. Module names describe ownership, not separate repositories.

Do not resume old component worktrees as active development. Preserve unique
commits or edits, then port the required change into a current FES worktree.
Old orchestrator handoffs and parent-pin instructions are superseded by this guide.

Historical import provenance, dated evidence, immutable artifact URLs and Go
module import paths may retain the old repository names. These are not clone
instructions or development destinations. Yosys, nextpnr and Mistral remain
independent compiler dependencies.

## 1. Route the task

| Example task | Primary owner | Likely coordination |
| --- | --- | --- |
| Browser UI, game library or host API | FogCast | Target agent only if a contract changes |
| Target HTTP requests, content transfer or session coordination | FogCast agent | Runtime for physical operations |
| FPGA programming, media/input delivery or recovery | libmister-runtime | Agent for exposed protocol changes |
| Shared wire definitions or generated constants | mister-packages | Every affected consumer |
| Core RTL, simulation or package production | misteross | Shared definitions and FES artifact selection |
| Image assembly, cache policy or integration evidence | FES | The affected modules |

A cross-module change needs one integrator to reconcile contracts, generated
consumers and validation. Separate workers may implement independent scopes;
delegation is useful when work is genuinely independent, not a requirement.

## 2. Assign a bounded scope

```text
Task: <concrete resulting behavior>
Owner: <logical module and exact files/directories>
Base: <FES commit>
Worktree: <absolute FES task worktree>
Interface: <contracts coordinated with other workers>
Validation: <focused tests and integration checks>
Handoff: <commit or diff, evidence and remaining work>
```

Agree file ownership before concurrent edits. Workers sharing a FES task
worktree must not edit overlapping files independently. Separate tasks use
separate FES worktrees, including when both tasks affect the same module.

## 3. Work in one repository

Use the [FES worktree commands](development.md#isolate-component-work). Edit the
owning module's tracked files there. There is no separate child checkout or
internal gitlink update for each implementation change. Do not edit generated
build snapshots under `out/work/`.

Run focused module tests during iteration. The
[affected test command](test-changed.md) includes working-tree edits and dependent
consumers; runtime changes also run host protocol tests, and shared contracts
select all consumers. Use `make generate` for mapped definitions and fixtures,
then inspect the diff and run `make check-generated`. Canonical source definitions
and runtime serializer fixtures remain owned by their respective modules.

Parent builds require committed module sources. Their disposable snapshots
retain the real FES commit, module path and tree identity. Do not claim that a
parent build tested an uncommitted edit, or that a reused FPGA package was built
from the current commit: its original manifest and the separate selection
provenance receipt identify the actual build and reuse.

## 4. Integrate once

Reconcile worker diffs in the task's FES branch, review the shared contracts and
consumers, and make one compatible commit. No component SHA-only
PRs are needed. FES owns `image/build/native-inputs.toml` and derives the concrete
runtime assembly lock inside disposable build snapshots.

Run `make check`, then the appropriate host or incremental image build. Reserve
cold `make build` / `make verify` for stabilized integration. Shared compiler and
artifact caches default to the primary FES checkout's `out/cache`; an absolute
`FES_CACHE_ROOT` selects a different stable location. Each worktree retains its
own mutable outputs. One parent build operates in a checkout at a time; do not
have every worker rebuild the full image or run the same expensive simulation.

Verilator builds and simulations on a listed build host go through the
Verilator queue. For a pushed commit, dispatch with
`python3 scripts/verilator_jobs.py remote --host auto -- ...` from
`sources/misteross`. Use `verilator_jobs.py run` only for uncommitted bytes, a
local tree, or a job that must stay on this host (`--stay` when the tree or
outputs are local). Do not run raw unleased `verilator` or `V*` simulation
binaries on Powerboat or the other listed hosts. Multi-target remote
simulations still use `python3 scripts/sim_jobs.py remote`. See
[Verilator hosts](design/verilator-hosts.md).

Ordinary kit tests require the existing target lease. Coordinate disruptive
maintenance under [kit sharing](kit-sharing.md), preserve the exact device
qualification and authorization, and report cleanup and release. A passing
software test or build does not authorize deployment to another device.

Commit, push, and open PRs as needed for the requested work without additional
approval. To get a PR merged, run a `@codex review` cycle until Codex reports
okay (no major issues) or only nitpicky (P3) findings, then mark the PR ready
(not draft) and put it in `lane:lander`. Only merging a PR requires review by
Deano or by another agent or model reviewer (for example a Codex review or a
domain-reviewer agent). Agents never merge on their own authority. The imported source
histories and original URLs are recorded in
[config/source-imports.toml](../config/source-imports.toml). Those URLs are
historical import provenance. Do not open day-to-day PRs against standalone
`DeanoC/misteross`; work in FES `sources/misteross`. That module has two
jobs: OSS place-and-route experiments
(`sources/misteross/docs/oss-pnr.md`) and described cores
(`sources/misteross/docs/cores.md`). Do not use one as the instructions for
the other. Preserve old component
worktrees and branches during migration; a separate fresh checkout of the reviewed
import revision avoids destructive replacement of local component work. The
presence of the import mapping does not claim published cutover or hardware
acceptance of the new layout.

## 5. Return a useful handoff

```text
Changed: <behavior, module and bounded scope>
Source: <base FES commit; result commit or worktree plus uncommitted diff>
Checked: <commands and actual results, including skipped checks>
Integration: <contract, consumer, source-selection or artifact-policy effects>
Hardware: <not exercised, diagnostic, or exact-artifact evidence link>
Remaining: <specific next dependency or none>
```

Keep host-only validation, hardware diagnostics and exact-image acceptance
separate. Historical evidence applies to its recorded artifacts, not automatically
to a new commit, imported layout or assembled image. The designated kit and its
operating instructions remain in FogCast's
[development guide](../sources/FogCast/docs/DEVELOPMENT.md).

A core is tested by loading its package on a running kit, with no SD card and no
image build ([Run a core on a kit](run-a-core.md)). Route DE25 changes to any
free DE25 kit under the [DE25 kit HIL guide](de25-kit-hil.md), and DE10 changes
to Kit A or B. [Let the queue pick
it](ops/shared-kits-and-powerboat.md#let-the-queue-pick-the-kit). A DE10 HIL result
cannot replace DE25 PASS on the exact head, and a DE25 run does not satisfy a
DE10 hardware gate.

## GitHub delivery workflow

GitHub issues hold tasks and dependencies, and PRs hold implementation, review
and CI/HIL evidence. Architecture stays in the repository documents.

PR ownership, lane handoffs (`lane:lander`, `lane:deano`, `needs:design`), review
rounds, stacks, HIL routing and merge gates follow the shared rulebook in
[AGENTS.md](../AGENTS.md#pr-workflow-lanes-merge-gate-review-stacks-hil-ops).
The earlier `task:*` issue-state label and `FES-TASK-*` comment coordination
workflow has been retired in favor of that `lane:*` PR workflow.
