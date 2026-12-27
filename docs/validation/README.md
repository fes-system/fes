# Validation Records & Evidence Archive

Dated records under `docs/validation/` describe what a named artifact did on a
named day. They are not current instructions. Current core standing lives in
[core status](../core-status.md) and the [support matrix](../support-matrix.md).

[ADR 0002](../adr/0002-validation-payload-archival-off-repo.md) archives bulk
validation payloads off-repo. Git keeps this README, `ARCHIVE.md` pointers, and
the records that current documentation, the support matrix, or CI still link to
or read. Unreferenced dated receipts, logs, screenshots and captures were
removed from the tip; recover them from git history.

- **Snapshot prior to cleanup (`76c6748e2`, 2026-12-01):** `wizball:/beast/archive/fes-validation/snapshot-2026-12-01-76c6748e2` (13,376 files, verified by `SHA256SUMS`).
- **New evidence records:** Archive bulky directories with `python3 scripts/archive_validation.py --record <local-dir> --name <YYYY-MM-DD-slug> --pointer-dir docs/validation/<YYYY-MM-DD-slug>` before committing.

CI (`scripts/check_diff.py`) rejects newly added/modified binary media, archives, logs, and files larger than 100 KiB under `docs/validation/` and `sources/misteross/docs/validation/`.

- **PC cores benchmark scoreboard (`#153`, 2026-12-21):** [summary.md](2026-12-21-pc-cores-benchmark-scoreboard/summary.md) · [scoreboard.json](2026-12-21-pc-cores-benchmark-scoreboard/scoreboard.json) · [ARCHIVE.md](2026-12-21-pc-cores-benchmark-scoreboard/ARCHIVE.md)
- **x87 `FMUL`/`FADD` latency, overlap & narrow-24 sweep (`#152`, 2026-12-22):** [summary.md](2026-12-22-x87-latency-overlap-sweep/summary.md) · [results.json](2026-12-22-x87-latency-overlap-sweep/results.json) · [ARCHIVE.md](2026-12-22-x87-latency-overlap-sweep/ARCHIVE.md)
- **N64 port, thirty games on DE25-Nano kits (2026-12-26):** [2026-12-26-n64-games.md](2026-12-26-n64-games.md)
- **N64 port, the pad's sticks and buttons as the machine reads them (2026-12-26):** [2026-12-26-n64-pad.md](2026-12-26-n64-pad.md) · [ARCHIVE.md](2026-12-26-n64-kit-tests/ARCHIVE.md)
- **N64 port, the pin with the pad's sticks on three DE25-Nano kits (2026-12-27):** [2026-12-27-n64-pin.md](2026-12-27-n64-pin.md) · [ARCHIVE.md](2026-12-27-n64-pin-kit-tests/ARCHIVE.md)
