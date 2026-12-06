# DE25 B1 image gate on Kit D25, 3 December 2026

Plan item B1 of [#2329](https://github.com/DeanoC/fes/issues/2329): image
update, rollback to the previous image, and watchdog recovery from a boot that
never confirms, on Kit D25 (`de25-j8g`, serial `TRWU8J8G`). The gate uses the
supported `fes-update` and `fes-software` clients through a private
`fogcast-api`, not the serial console. It runs
[`scripts/powerboat/de25-image-gate.py`](../../../scripts/powerboat/de25-image-gate.py),
which is documented in [the D25 kit guide](../../de25-kit-hil.md#b1-image-update-rollback-and-watchdog-gate).

**Result: PASS.** G1, G2 and G3 passed in one claim. The kit was then restored
to its baseline, all 22 restore checks passed, the HDMI MENU check passed, and
the kit was released FREE.

| Step | What it proves | Result |
| --- | --- | --- |
| P0 | Kit is stable on baseline A′ and bundle N | boot `64beb4d6`, Good A′ |
| G1 | `fes-update --action update` A′→B′, reboot, trial, confirm | PASS in 132.8 s; Good B′, Previous A′ |
| G2 | `fes-update --action rollback` B′→A′, reboot, trial, confirm | PASS in 97.2 s; Good A′, Previous B′; software settled 48.5 s after confirm |
| G3 | `fes-update` A′→B′ with the client stopped at "activation accepted", so the B′ trial is never confirmed | PASS: trial boot on B′ at 41 s; hardware watchdog cold reset; fallback boot on A′ at 277 s; UART shows `Reset state: Cold` |
| Restore | Baseline image and bundle, ready, idle, lease free, native state, gate receipt binding, HDMI MENU | PASS (22/22 checks) |

The UART capture holds two cold resets
([`receipts/g3-uart-excerpt.txt`](receipts/g3-uart-excerpt.txt)). The first
is the activation reboot from A′ into the B′ trial. Between the two, the B′
trial kernel boots to its login prompt. The second follows the trial kernel's
`watchdog did not stop!` at 194.8 s and the guard's failed confirmation read,
and its U-Boot then boots A′. The gate now counts a cold reset only in the
UART text captured after the trial boot is observed up.

In G1 and G2 the post-confirm kit-software refresh went `free` → `maintenance` →
`free`. It never passed through `recovery-required`, so the
[#1469](https://github.com/DeanoC/fes/issues/1469) and
[#2540](https://github.com/DeanoC/fes/issues/2540) fence did not appear
([`receipts/g1-observations.json`](receipts/g1-observations.json),
[`receipts/g2-observations.json`](receipts/g2-observations.json)).

## Images and bundle

All three were built from main `de5d12e2c24c`, which includes
[#2541](https://github.com/DeanoC/fes/pull/2541)
([`kit/b1gate-build-main.sh`](kit/b1gate-build-main.sh)).

| | SHA-256 | Notes |
| --- | --- | --- |
| Image A′ | `cacaa8daef0e15e39f4d59e7d4e8a3903b0e7db6cc960a4c64df063b602e6f20` | New D25 baseline image |
| Image B′ | `2f6d524c6354adeda1f8c3092663d57149625e4fcd9b6e02ea8e54f66d14a5a9` | Same source; its embedded kit-software binaries carry bundle version `b1gate-de5d12e2-b` ([`kit/b1gate-build-main-b.sh`](kit/b1gate-build-main-b.sh)) |
| Bundle N | `f33e0412bdaae8fc5167d8b563c8af88ac0c60e8c270184ba524605240c54a0c` | New D25 baseline bundle |

The release version string does not reach the rootfs, so two releases from one
factory have the same image hash. B′ therefore embeds binaries from a second
bundle build of the same source with a different version string. Three of its
four binaries carry that version, which makes the image differ.

## D25 baseline moved to A′ + N

The fix for #2540 lives in two places: `mister-agent`/`kitlease` in the
kit-software bundle, and `fes-kit-software` in the base image. The previous
baseline (image `a1c51ac3…`, bundle `cbf46803…`) predates it, so a gate that
returns to that baseline would hit the fence again. With Deano's approval, the
baseline moved first
([`kit/b1gate-baseline-move.py`](kit/b1gate-baseline-move.py),
[`receipts/baseline-move-move-observations.json`](receipts/baseline-move-move-observations.json),
[`receipts/baseline-move-a2-observations.json`](receipts/baseline-move-a2-observations.json)):

1. Software went before the image: N was installed and activated on image A.
2. `fes-update --action update` moved the kit to A′. It settled in 161 s.
3. The HDMI MENU check passed, and a new `current-restore-de25.json` was written
   for A′ + N. The previous record was kept as
   `current-restore-de25.before-b1-baseline-move-20261203T124905Z.json`.
4. The kit ledger's FREE line names the new baseline and the previous one, so
   HILQ and other D25 users can see the change.

After the gate, the baseline boot ID moved to the G3 fallback boot `398fee8c`
(backup `current-restore-de25.before-b1-image-gate-20261203T130655Z.json`).

## The first attempt (1 December)

The first run used the old baseline A + `cbf46803` and an image B from main
`ecd1d566`. G1 failed: after the confirm, the kit-software refresh reported
`data unavailable: trial` and fenced the lease as `recovery-required` for about
10 s ([`receipts/2026-12-01-failed-gate-receipt.json`](receipts/2026-12-01-failed-gate-receipt.json),
[`receipts/2026-12-01-failed-g1-observations.json`](receipts/2026-12-01-failed-g1-observations.json)).
That was filed as #2540 and fixed by #2541. Deano approved a restore through
`fes-update --action rollback` to A, which then passed verification
([`kit/b1gate-restore-a.py`](kit/b1gate-restore-a.py),
[`kit/b1gate-restore-finish.py`](kit/b1gate-restore-finish.py)).

## Restore snapshot after the watchdog reset

On this run, the gate's first restore snapshot stopped with "host and kernel
disagree on boot ID". After the G3 cold reset, the private `fogcast-api` still
reported the trial boot `55cce0b2` while the kernel was on fallback boot
`398fee8c`. The kit itself was correct. The gate now waits up to 180 s for the
host to follow the kernel boot before it snapshots; any other snapshot error
still fails at once. That retry was used to finish the restore of this run
([`kit/b1gate-rerun-finish.py`](kit/b1gate-rerun-finish.py)). The receipt
records both attempts under `restore_first_attempt`.

## Not covered

A runtime that hangs after its image is confirmed has no watchdog. The guard
only covers the unconfirmed trial. That gap is
[#2535](https://github.com/DeanoC/fes/issues/2535).

## Evidence on Powerboat

- Gate run: `/data/claude-b1-gate-ecd1d566/rerun-20261203T145644`
- Baseline move: `/data/claude-b1-gate-ecd1d566/baseline-move-20261203T144512`
- First attempt and its restore: `/data/claude-b1-gate-ecd1d566/run-20261201T140222`,
  `/data/claude-b1-gate-ecd1d566/restore-20261201T140718`
- Gate head `e6bbdd65`; restore finished with `6f7842e2`

## Evidence addendum — 4 December 2026

The PASSed Kit D25 run is now recorded against the unpublished merge head
`6f7abf6891ea02cd65b78427e0ba0e4b7351f29d` (main
`632775aee1ca99d3ae9726f6aa79dee5a50b26ae` + PR head
`364c49d9fb0b3d2e2c8ee42a27028360d2388c66`). G1 update, G2 rollback, G3
watchdog fallback and restore verification all passed. See the corrected
[merge-head gate receipt](receipts/gate-receipt.json) and the preserved
[3 December receipt](receipts/2026-12-03-pre-merge-head-gate-receipt.json).

The main-delta check covers all 69 changed paths through `4d994ec78f445747a287c4baf3d7c9fd80cfa29c`.
It found no overlap with the gate script, `fes-update` or appliance update
handlers, the DE25 image recipe, or boot/kernel/initramfs inputs, so this delta
does not change the A→B update, B→A rollback, or watchdog-fallback result.
Details: [closure check](closure-check.json).
