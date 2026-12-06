# Validation Archive: `2026-12-02-pcp5-boot-reference`

Bulk validation payloads (images, captures, logs, and large dumps) are stored on Wizball rather than committed to `main`.

- **Location:** `wizball:/beast/archive/fes-validation/2026-12-02-pcp5-boot-reference`
- **Files archived:** 12
- **Total bytes:** 340,227
- **ARCHIVE_SHA256SUMS digest:** `63a382952067da6461a57711af96477563ee22392c069c533642f4c1a35afb88`

## Archived files

- `bringup-freecom-echo.log` (9,348 bytes)
- `bringup-freecom-prompt.log` (7,516 bytes)
- `bringup-pristine-freecom.log` (7,545 bytes)
- `original-dosbench-cwsdpmi-entry.log` (6,276 bytes)
- `original-dosbench-cwsdpmi-return.log` (4,159 bytes)
- `original-dosbench-muted-d5cf.log.gz` (176,081 bytes)
- `original-dosbench-paged-task.log` (6,887 bytes)
- `original-dosbench-paged-user.log` (8,208 bytes)
- `original-dosbench-quake-client-push.log` (37,217 bytes)
- `original-dosbench-quake-command.log` (6,897 bytes)
- `original-dosbench-quake-locked-image.log` (61,771 bytes)
- `original-dosbench-user-rep.log` (8,322 bytes)

Retrieve with:

```sh
rsync -av wizball:/beast/archive/fes-validation/2026-12-02-pcp5-boot-reference/ ./out/validation/2026-12-02-pcp5-boot-reference/
```
