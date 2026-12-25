# Validation Archive: `2026-12-24-de25-late-core-piece`

Bulk validation payloads (images, captures, logs, and large dumps) are stored on Wizball rather than committed to `main`.

- **Location:** `wizball:/beast/archive/fes-validation/2026-12-24-de25-late-core-piece`
- **Files archived:** 45
- **Total bytes:** 773,062
- **ARCHIVE_SHA256SUMS digest:** `b147b65a2ca5be95864bec2d9e5daa753285e8cb16c99b0e4bfc71032717d404`

## Archived files

- `OWNER` (390 bytes)
- `first-run/after-events.json` (0 bytes)
- `first-run/after-supervisor.log` (0 bytes)
- `first-run/conditions.json` (2,026 bytes)
- `first-run/counts.json` (47 bytes)
- `first-run/game.json` (1,464 bytes)
- `first-run/kit-facts.txt` (458 bytes)
- `first-run/kmsg.txt` (30,318 bytes)
- `first-run/lines.txt` (86 bytes)
- `first-run/loads.csv` (107 bytes)
- `first-run/log.txt` (429 bytes)
- `first-run/out/baseline-after.json` (3,336 bytes)
- `first-run/out/baseline-before.json` (3,336 bytes)
- `first-run/out/restore-verification.json` (898 bytes)
- `first-run/state.json` (94 bytes)
- `first-run/verdict.json` (159 bytes)
- `job/OWNER` (157 bytes)
- `job/de25_boot_rerecord.py` (8,831 bytes)
- `job/de25_restore.py` (11,083 bytes)
- `job/feed_proof.py` (21,906 bytes)
- `job/fes_feed.c` (14,508 bytes)
- `job/fes_feed.ko` (20,968 bytes)
- `job/pairs.sh` (2,040 bytes)
- `job/start.sh` (1,230 bytes)
- `job/whole.sh` (1,431 bytes)
- `second-run/OWNER` (269 bytes)
- `second-run/conditions.json` (6,505 bytes)
- `second-run/counts.json` (610 bytes)
- `second-run/game.json` (1,522 bytes)
- `second-run/hang-dmesg.txt` (134,881 bytes)
- `second-run/hang-jtag.txt` (2,063 bytes)
- `second-run/hang-runtime.txt` (60,000 bytes)
- `second-run/hang-software.txt` (60,000 bytes)
- `second-run/hang-state.txt` (5,363 bytes)
- `second-run/kit-facts.txt` (457 bytes)
- `second-run/kmsg.txt` (247,445 bytes)
- `second-run/lines.txt` (43,434 bytes)
- `second-run/loads.csv` (49,749 bytes)
- `second-run/log.txt` (24,932 bytes)
- `second-run/not-revived-jtag.txt` (2,063 bytes)
- `second-run/out/baseline-after.json` (3,336 bytes)
- `second-run/out/baseline-before.json` (3,336 bytes)
- `second-run/out/restore-verification.json` (897 bytes)
- `second-run/state.json` (94 bytes)
- `second-run/verdict.json` (804 bytes)

Retrieve with:

```sh
rsync -av wizball:/beast/archive/fes-validation/2026-12-24-de25-late-core-piece/ ./out/validation/2026-12-24-de25-late-core-piece/
```
