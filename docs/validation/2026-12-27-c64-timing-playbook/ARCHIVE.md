# DE10 C64 timing archive

Wizball holds 36 files (2,038,963 bytes), including the routing logs and
the machine-readable results for the [timing comparison](summary.md).

| Record | Value |
| --- | --- |
| Location | `wizball:/beast/archive/fes-validation/2026-12-27-c64-timing-playbook` |
| SHA-256 of `ARCHIVE_SHA256SUMS` | `1e2d581a9e080766bc1b8fb09910de7e939ac006c0ebecb22a6781eac9f1f804` |

## Archived files

- `OWNER` (319 bytes)
- `boundary-219c.log` (609 bytes)
- `cuda-runs.jsonl` (16,328 bytes)
- `de10-68b0df05-s1.log` (88 bytes)
- `route-diagnostic-68b0d-current-ranking.json` (5,656 bytes)
- `route-diagnostic-68b0d-current-s5.log` (163,676 bytes)
- `route-diagnostic-68b0d-more-ranking.json` (7,977 bytes)
- `route-diagnostic-68b0d-more-s2.log` (108,683 bytes)
- `route-diagnostic-68b0d-more-s4.log` (165,301 bytes)
- `route-diagnostic-6cb5-current-ranking.json` (7,862 bytes)
- `route-diagnostic-6cb5-current-s4.log` (162,350 bytes)
- `route-diagnostic-6cb5-current-s5.log` (84,946 bytes)
- `route-diagnostic-6cb5-pinned-s1.log` (40,242 bytes)
- `route-diagnostic-6cb5-pinned-s2.log` (41,822 bytes)
- `route-diagnostic-6cb5-pinned-s3.log` (43,376 bytes)
- `route-diagnostic-6cb5-pinned-s4.log` (41,653 bytes)
- `route-diagnostic-6cb5-pinned-s5.log` (44,185 bytes)
- `route-production-68b0df05-hip-ranking.json` (30,245 bytes)
- `route-production-68b0df05-hip-s1.log` (82,046 bytes)
- `route-production-68b0df05-hip-s10.log` (46,775 bytes)
- `route-production-68b0df05-hip-s2.log` (45,740 bytes)
- `route-production-68b0df05-hip-s3.log` (46,100 bytes)
- `route-production-68b0df05-hip-s4.log` (41,302 bytes)
- `route-production-68b0df05-hip-s5.log` (40,925 bytes)
- `route-production-68b0df05-hip-s6.log` (46,534 bytes)
- `route-production-68b0df05-hip-s7.log` (96,029 bytes)
- `route-production-68b0df05-hip-s8.log` (116,668 bytes)
- `route-production-68b0df05-hip-s9.log` (44,117 bytes)
- `route-production-8a9fd8c1-cuda-s1.log` (86,087 bytes)
- `route-production-8a9fd8c1-cuda-s2.log` (97,341 bytes)
- `route-production-8a9fd8c1-cuda-s3.log` (85,274 bytes)
- `route-production-8a9fd8c1-cuda-s4.log` (42,283 bytes)
- `route-production-8a9fd8c1-cuda-s5.log` (45,467 bytes)
- `route-production-8a9fd8c1-cuda-s6.log` (28,451 bytes)
- `runs.jsonl` (76,585 bytes)
- `summary.md` (5,921 bytes)

## Retrieval and verification

Run these commands from a new, empty work directory with its own `OWNER` file.
The archived copy of `OWNER` belongs to the evidence.

```sh
mkdir evidence
rsync -av wizball:/beast/archive/fes-validation/2026-12-27-c64-timing-playbook/ evidence/
cd evidence
echo '1e2d581a9e080766bc1b8fb09910de7e939ac006c0ebecb22a6781eac9f1f804  ARCHIVE_SHA256SUMS' | sha256sum -c -
sha256sum -c ARCHIVE_SHA256SUMS
```
