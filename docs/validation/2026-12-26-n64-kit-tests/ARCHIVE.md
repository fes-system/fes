# Validation Archive: `2026-12-26-n64-kit-tests`

Bulk validation payloads (images, captures, logs, and large dumps) are stored on Wizball rather than committed to `main`.

- **Location:** `wizball:/beast/archive/fes-validation/2026-12-26-n64-kit-tests`
- **Files archived:** 2436
- **Total bytes:** 281,863,131
- **ARCHIVE_SHA256SUMS digest:** `0a9ef4ac99881df4df0651c958a1be69ac92f734b0f2513fc71f01010c553403`

## Archived files

- `README.txt` (1,093 bytes)
- `kt/core_driver.py` (34,543 bytes)
- `kt/kitstate.py` (1,639 bytes)
- `kt/n64a/child.sh` (893 bytes)
- `kt/n64a/child.sh.bak-0110` (319 bytes)
- `kt/n64a/current` (65 bytes)
- `kt/n64a/libraries.toml` (163 bytes)
- `kt/n64a/make_runner.py` (2,085 bytes)
- `kt/n64a/netseq.log` (28 bytes)
- `kt/n64a/run-20261223T040757Z/ensure-restore.log` (52 bytes)
- `kt/n64a/run-20261223T040757Z/logs/baseline-before-verification.log` (0 bytes)
- `kt/n64a/run-20261223T040757Z/logs/bundled-firmware.log` (0 bytes)
- `kt/n64a/run-20261223T040757Z/logs/driver.log` (490 bytes)
- `kt/n64a/run-20261223T040757Z/logs/identity.txt` (0 bytes)
- `kt/n64a/run-20261223T040757Z/logs/menu-status-build.log` (0 bytes)
- `kt/n64a/run-20261223T040757Z/logs/nes.log` (1,213 bytes)
- `kt/n64a/run-20261223T040757Z/logs/private-host.log` (804 bytes)
- `kt/n64a/run-20261223T040757Z/logs/runtime-active.log` (0 bytes)
- `kt/n64a/run-20261223T040757Z/logs/software-activate.log` (109 bytes)
- `kt/n64a/run-20261223T040757Z/logs/software-install.log` (0 bytes)
- `kt/n64a/run-20261223T040757Z/logs/software-restore.log` (109 bytes)
- `kt/n64a/run-20261223T040757Z/logs/software-status-poll.log` (0 bytes)
- `kt/n64a/run-20261223T040757Z/out/baseline-after.json` (3,799 bytes)
- `kt/n64a/run-20261223T040757Z/out/baseline-before-verification.json` (913 bytes)
- `kt/n64a/run-20261223T040757Z/out/baseline-before.json` (3,799 bytes)
- `kt/n64a/run-20261223T040757Z/out/candidate-active.json` (3,902 bytes)
- `kt/n64a/run-20261223T040757Z/out/host-health-before.json` (1,249 bytes)
- `kt/n64a/run-20261223T040757Z/out/menu-baseline-package.claim` (14 bytes)
- `kt/n64a/run-20261223T040757Z/out/menu-baseline-package.txt` (65 bytes)
- `kt/n64a/run-20261223T040757Z/out/menu-live-boundary` (34 bytes)
- `kt/n64a/run-20261223T040757Z/out/menu-live-boundary.sh` (710 bytes)
- `kt/n64a/run-20261223T040757Z/out/menu-log-boundary` (34 bytes)
- `kt/n64a/run-20261223T040757Z/out/menu-log-since.sh` (1,361 bytes)
- `kt/n64a/run-20261223T040757Z/out/menu-scripts.txt` (65 bytes)
- `kt/n64a/run-20261223T040757Z/out/menu-serial-live.sh` (1,073 bytes)
- `kt/n64a/run-20261223T040757Z/out/menu-serial.sh` (1,223 bytes)
- `kt/n64a/run-20261223T040757Z/out/menu-status.sh` (276 bytes)
- `kt/n64a/run-20261223T040757Z/out/n64/cli-attempts.jsonl` (592 bytes)
- `kt/n64a/run-20261223T040757Z/out/n64/health.log` (407 bytes)
- `kt/n64a/run-20261223T040757Z/out/n64/kmsg.log` (114,593 bytes)
- `kt/n64a/run-20261223T040757Z/out/n64/report.json` (1,399 bytes)
- `kt/n64a/run-20261223T040757Z/out/n64/runtime.log` (8,967 bytes)
- `kt/n64a/run-20261223T040757Z/out/n64/sm64-1-failed-load.log` (6,530 bytes)
- `kt/n64a/run-20261223T040757Z/out/n64/supervisor-live.log` (6,753 bytes)
- `kt/n64a/run-20261223T040757Z/out/restore-menu.SkYPvd/claim-token.txt` (14 bytes)
- `kt/n64a/run-20261223T040757Z/out/restore-menu.SkYPvd/judge.txt` (65 bytes)
- `kt/n64a/run-20261223T040757Z/out/restore-menu.SkYPvd/status-1.err` (0 bytes)
- `kt/n64a/run-20261223T040757Z/out/restore-menu.SkYPvd/status-1.json` (3,909 bytes)
- `kt/n64a/run-20261223T040757Z/out/restore-menu.SkYPvd/status-2.err` (0 bytes)
- `kt/n64a/run-20261223T040757Z/out/restore-menu.SkYPvd/status-2.json` (3,909 bytes)
- ...and 2,386 more files listed in remote `ARCHIVE_SHA256SUMS`

Retrieve with:

```sh
rsync -av wizball:/beast/archive/fes-validation/2026-12-26-n64-kit-tests/ ./out/validation/2026-12-26-n64-kit-tests/
```
