# 0002. Archive Bulk Validation Payloads Off-Repo on Wizball

- **Status:** Accepted
- **Date:** 2026-12-02
- **Links:** archive DeanoC/fes#2554, [archive_validation.py](../../scripts/archive_validation.py)

## Context

`docs/validation/` and `sources/misteross/docs/validation/` accumulated more than 13,000 raw capture files (images, video captures, UART logs, JSON telemetry, and intermediate tool traces), inflating clone size, slowing git operations, and drowning code search and review diffs.

## Decision

Archive bulk unreferenced validation payloads off-repo to the Wizball NAS (`wizball:/beast/archive/fes-validation/`), retaining only concise Markdown summaries and actively linked files in git. Enforce ongoing hygiene in CI via `scripts/check_diff.py` (blocking large or raw bulk validation payloads outside explicit lightweight allowances) paired with `scripts/archive_validation.py` (merged in archive DeanoC/fes#2554).

## Consequences

- Git diffs, grep results, and CI planning remain fast and focused on code and concise evidence summaries.
- Raw historical captures stay verifiable and recoverable from Wizball with SHA-256 manifests.
- Any validation capture that *must* live in-tree to satisfy `scripts/check_doc_links.py` is explicitly referenced by documentation and kept small.
