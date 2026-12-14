# Timing-Failure Playbook and Toolchain Pin Bumps

Policy root: [AGENTS.md](../../AGENTS.md).

## Toolchain pin bump checklist

- A committed toolchain pin bump is deliberate adoption and must force-build every core it touches before merging; a design-cache hit does not satisfy this check. A newer available compiler alone is advisory and does not require moving a lock.


## Timing-failure playbook (P&R misses)

This applies when a factory build, sweep, replay or nightly run misses timing on any core. Don't just reroll seeds.

A job must never patch a shared script or repro directory in place; each job works on its own private copy.

1. **Confirm the miss is real.** Replay the core's production recipe (seed, weight, critexp, every flag, env, timeout) on the same frozen `synth.json` and the same binary, using whichever GPU is free via `gpu-run`. If the old binary is in question, run a paired old/new replay as well. Record the GPU backend/device and whether it was contended.
2. **Never relax a constraint.** Don't edit the SDC/QSF clocks, add `--timing-allow-fail` to a signoff, loosen a seal, or lower a required clock. If closing would need any of these, stop and report.
3. **Work through the core's option matrix in order, within the budget:**
   1. the production seed list at the production weight (what the producer does already)
   2. timing weight variants {production, 300, 1000, 2000} × critexp {production, 2, 5}
   3. known-helpful fork flags, one at a time, on the best two weight/critexp pairs: `--arrival-pin-assignment`, `--isolated-lut-placement`, then both
   4. any core-specific entries listed in that core's recipe `playbook` table
   - **Seeds:** use the production seed + 2 per combination, unless the recipe says otherwise.
4. **Budget:** at most 6 GPU-hours per core per incident (ST: 10). Route everything
   through `gpu-run`, FIFO, never preempting or killing anyone else's job.
   Heavy sweeps and confirmation can use whichever device is free. HIP, CUDA,
   Metal and CPU route outcomes are interchangeable evidence. A job that took
   a GPU lease must use that device; silent CPU fallback is rejected.
5. **Record every run**: core, fes SHA, synth hash, toolchain slot, full argv, env, seed, GPU, contended or not, per-clock fmax, route time. Archive `runs.jsonl` (and any bulk campaign logs) to Wizball (`wizball:/beast/archive/fes-validation/<date>-<core>-timing-playbook/` via `scripts/archive_validation.py`) and commit only the human-readable summary table plus Wizball pointer under `docs/validation/<date>-<core>-timing-playbook/`.
6. **If a combination closes** on at least 2 of 3 seeds, treat it as a candidate, not promotion evidence. Before promotion, rerun the full production build with the proposed recipe and require fresh timing evidence from that build, with its embedded `BUILD_ID` reflecting the new recipe; a frozen-`synth.json` sweep alone is insufficient. Record this build in the campaign evidence. The recipe-change PR contains only that core's recipe change plus the summary table and Wizball pointer under `docs/validation/<date>-<core>-timing-playbook/` (referencing the Wizball-archived `runs.jsonl` and its manifest digest). Include the run table and before/after per-clock fmax in the PR body as well. A recipe change follows the normal merge bar, including HIL for cores that ship in the image. A flag that helps one core is never made a global default.
7. **If nothing closes within budget**, the core stays on its current pin and recipe. File or update the core's timing issue with the run table and stop. Don't keep sweeping without Deano's OK.

Long term this matrix becomes an automatic, alphamister-style search over the same option space, with the same budget and recording rules.
