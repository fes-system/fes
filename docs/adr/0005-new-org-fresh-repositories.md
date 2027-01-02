# 0005. Publish FES from Fresh Repositories in a New GitHub Organization

- **Status:** Accepted
- **Date:** 2026-12-04
- **Links:** [Forward plan: v1 legal blockers](../plans/forward-plan.md#v1-de25-nano-first-de10-nano-as-the-lite-option), [v1 firmware licensing](../plans/v1-firmware-licensing.md), DeanoC/fes#387, DeanoC/fes#1381, DeanoC/fes#1799, DeanoC/fes#1808

## Context

ZX81 and ZX80 ROM bytes, and 512 bytes of the ZX81 character set, were committed to this repository with no verified permission to redistribute them. The tip is clean, but the history is not: `sources/misteross/cores/fes-zx81/rtl/zx8x.hex` and `zx8x.mif` arrived with `3a1d20fad` (#92, 20 September 2026), and on 4 December 2026 1,537 of the repository's 1,595 branches still contained that commit. Other history paths carry the same bytes (`zx81machine/machine.rom`, the `qs_chrs` files, several capture archives). `DeanoC/fes` is public and has no licence file.

On 13 November 2026 Deano chose a fresh repository over a history rewrite. A rewrite changes every hash, breaks every open PR, worktree and kit clone, and still leaves GitHub's PR refs and caches until a Support purge. The move to an organization is the natural cutover point.

## Decision

1. Create a new GitHub organization for FES. Its first repositories are `fes`, `catalog` and `website` ([ADR 0006](0006-platform-monorepo-and-satellite-repositories.md)), plus the yosys, mistral and nextpnr forks.
2. Seed the new `fes` from one squashed snapshot commit of this tree. Its message names the source commit in the archive.
3. The snapshot is taken only when all of these hold on that exact tree:
   - a byte-signature ROM scan, including nested archives and every encoding the 13 November scan used, finds nothing;
   - the #387 notice audit has no open finding;
   - `LICENSE` is GPL-3.0-or-later for first-party source (forward plan decision 3);
   - bulk validation payloads are archived off-repo ([ADR 0002](0002-validation-payload-archival-off-repo.md)).
4. On the day the new `fes` is public, make `DeanoC/fes` private and turn off its Actions, not before. PR CI uses GitHub-hosted runners, which are free only on public repositories. The original `DeanoC/misteross` import repository, and any other public import repository whose history holds the ROM bytes, goes private the same day.
5. The private `DeanoC/fes` stays as a read-only archive. New docs may cite it as `DeanoC/fes#N`.

Out of scope: rewriting history in place, and recalling copies already cloned.

## Consequences

- New URLs for everyone. Worktrees, kit scripts, Powerboat clones, labels, `lane:*` workflow, CODEOWNERS, branch protection, secrets and the Codex review loop are repointed or recreated as one checklist.
- Open issues worth keeping are re-filed in the new repository with a link to the archive; open PRs are merged or closed before the snapshot.
- `git blame` before the snapshot is available only in the private archive.
- Executing steps 1 and 4 needs Deano's explicit go at the time, because they are hard to undo.
