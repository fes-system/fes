# Validation Records & Evidence Archive

Human-readable validation summaries (`.md`) and lightweight test/matrix fixtures referenced by CI stay in Git. Bulk payloads (screenshots, video/audio captures, compressed archives, raw logs, and >100 KiB dumps) are archived off-repo on Wizball NAS:

- **Snapshot prior to cleanup (`76c6748e2`, 2026-12-01):** `wizball:/beast/archive/fes-validation/snapshot-2026-12-01-76c6748e2` (13,376 files, verified by `SHA256SUMS`).
- **New evidence records:** Archive bulky directories with `python3 scripts/archive_validation.py --record <local-dir> --name <YYYY-MM-DD-slug> --pointer-dir docs/validation/<YYYY-MM-DD-slug>` before committing.

CI (`scripts/check_diff.py`) rejects newly added/modified binary media, archives, logs, and files larger than 100 KiB under `docs/validation/` and `sources/misteross/docs/validation/`.
