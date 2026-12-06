# Coleco native Scanlines timing playbook, 2026-11-30

This is a **diagnostic sweep on a retained historical shell**, not a production seal or hardware acceptance. The shell's source revision is `890e3f7452d0e225566a1b641bd5a01f9d07823a`; the observing producer was `af9d79f79b9d82ddd5d44f9a8c8acb04b43d7374`. A direct hash comparison found 18 of the shell's 81 recorded source inputs differ from the current candidate worktree (`7ca76151efba59c4b8e7a9b4682d7761478837d3`). The sweep does not establish a timing result for a newly built current-source shell.

The original native Scanlines route at weight 300, criticality exponent 2, seed 13 missed pixel timing at 71.551 MHz against 74.250 MHz. An exact replay on the same frozen inputs and authenticated binary produced the identical timing report, routed netlist and RBF hashes. The 35 subsequent routes completed with 31 timing passes and four timing misses; the exact replay is recorded separately. The minimum passing standard is 2 of 3 seeds, a **candidate** only. System clock was 53.990/52.225 MHz and audio clock 176.491/12.288 MHz in every recorded route; the table gives pixel achieved MHz against the recorded 74.250069 MHz constraint.

| Weight | Critexp | Fork flags | Seed 13 | Seed 14 | Seed 15 | Timing passes |
| ---: | ---: | --- | ---: | ---: | ---: | ---: |
| 300 | 2 | none | 71.551 | 76.394 | 76.552 | 2/3 |
| 300 | 5 | none | 78.217 | 76.687 | 75.284 | 3/3 |
| 1000 | 2 | none | 76.371 | 78.186 | 72.265 | 2/3 |
| 1000 | 5 | none | 75.267 | 78.358 | 74.979 | 3/3 |
| 2000 | 2 | none | 77.262 | 77.375 | 76.494 | 3/3 |
| 2000 | 5 | none | 70.532 | 71.078 | 75.347 | 1/3 |
| 300 | 5 | arrival-pin-assignment | 79.039 | 78.370 | 75.296 | 3/3 |
| 300 | 5 | isolated-lut-placement | 75.483 | 75.930 | 77.220 | 3/3 |
| 300 | 5 | arrival-pin-assignment + isolated-lut-placement | 75.341 | 75.781 | 78.076 | 3/3 |
| 1000 | 2 | arrival-pin-assignment | 75.821 | 77.724 | 74.096 | 2/3 |
| 1000 | 2 | isolated-lut-placement | 76.523 | 75.850 | 74.856 | 3/3 |
| 1000 | 2 | arrival-pin-assignment + isolated-lut-placement | 76.476 | 76.057 | 77.652 | 3/3 |

The historical-shell result initially motivated a bounded native Scanlines exponent-5 candidate. On the freshly built current-source shell that candidate failed its normal production seed; the unchanged exponent-2 policy subsequently passed a normal-producer control on that shell. These findings do not justify a timing-recipe change or a kit HIL run for the discarded candidate. The control is not hardware acceptance; see the current-shell record below.

## Evidence and budget

`runs.jsonl` holds 37 rows: the original failed route, its exact replay and all 35 later routes. Each later route retains its original start and finish receipts without alteration, with route argv, normalized controlled environment, identities, frozen hashes, backend and physical grants, observed waits, all clock values and route elapsed time. Contention beyond observed phase-lease waits was not independently established. The original route argv and normalized environment are reconstructed from the matching authenticated recipe and exact replay; the original ambient lease configuration was not recorded. Replay and original report `<private-build-home>` because that is how the execution receipt normalized HOME. Other environment fields and raw receipts were not redacted or changed.

The raw per-route logs and original artifacts remain in the private worktree recorded by their absolute `route_log_path` and SHA-256 in each row. The original campaign JSONL SHA-256 is `c8d4db9222e077cf74ad8328e4e6f7a506da2d70f44fc92e110e4ecd91b1bc02`. These paths are retained evidence locations, not portable source files; preserve that worktree until the evidence is deliberately archived. No raw campaign records or logs were modified by this summary.

The campaign conservatively charged 600 seconds for the original observer, denied trace preflight and successful replay; retained creation/end timestamps bound those full wall intervals to 329 + 11 + 156 = 496 seconds. Each later sequential route's full elapsed time, including CPU work and GPU queue wait, counted against the budget. The final incident accounting was 4419.23 seconds, below the six-hour (21,600-second) limit. A completed route means the diagnostic router returned and its clock data was validated; it does not imply a sealed part or kit PASS.


## Current-shell incident and unchanged-policy control

The shell built at `c6f90f73c4467b12266cb965d5b9447588c2450f` has build ID `c7f057854095f36bb94aff8d0b6fefa9`, package ID `af500961eb924a4cb1c4e13a1ad1a042a80c72d295fa134f40d0568c8929ecab`, and RBF SHA-256 `2f4a504cd8fc917ac811e9fc341408cce09ed0ac94394d69561c4077b69a556e`. Its normal shell build passed its own timing and seal checks; this does not establish hardware acceptance.

| Current-shell run | Outcome | Pixel MHz | System MHz | Audio MHz |
| --- | --- | ---: | ---: | ---: |
| 300/5 seed 13, normal producer | Rejected: analogue-repair route ERROR; timing miss | 70.472 | 53.028 | 151.057 |
| 300/5 seed 13, exact replay | Same route ERROR and identical timing/RBF/routed hashes | 70.472 | 53.028 | 151.057 |
| 300/5 seed 14 | Valid route, timing miss | 68.752 | 53.028 | 151.057 |
| 300/5 seed 15 | Valid diagnostic route, timing pass | 77.736 | 53.028 | 151.057 |
| 300/2 seed 13 | Valid diagnostic route, timing pass | 76.348 | 53.028 | 151.057 |
| 300/2 seed 14 | Producer-rejected analogue-repair ERROR; diagnostic clocks only | 71.256 | 53.028 | 151.057 |
| 300/2 seed 15 | Valid diagnostic route, timing pass | 76.092 | 53.028 | 151.057 |
| 1000/5 seed 13 | Producer-rejected analogue-repair ERROR; diagnostic clocks only | 71.813 | 53.028 | 151.057 |
| 300/2 seed 13, normal producer control | Route, timing, CRAM and seal checks passed | 76.348 | 53.028 | 151.057 |

The original and replayed 300/5 route emitted a failed VRAM-address arc during analogue repair; the runner returned normally but the producer correctly rejected the ERROR. The two other ERROR-bearing routes were also excluded from timing candidates. The control was built from local control revision `5ece8e51d8f1fc6a1ec7f70ae101c28c03ef3506` against the same shell from `c6f90f73c4467b12266cb965d5b9447588c2450f`; it retained the existing 300/2 seed-13 policy. Its sealed Scanlines part ID is `4da1d8f2445cf36f2a8ae3fd4f3a0c6d7a1f8816908db8739d1b668f8be53883` and archive SHA-256 is `ec3dee7628b62fe0fedbe6ed1ceecf79e2a708d68cb3b3b49045735923fd686f`. Strict-rectangle CRAM recorded zero outside bits and the linked preview matched the routed CRAM. This is a host production-path control, not a kit HIL pass.

`current-shell-runs.jsonl` preserves nine records and each complete raw route log with SHA-256, source/shell IDs, frozen input and output hashes, all clocks, GPU backend/grants and contention uncertainty. Search records include their original start and finish receipts. Original production and control route argv are reconstructed from the matching producer and replay; ambient lease configuration was not recorded. No recorded fields or logs were sanitized; HOME was already normalized in the original receipts.

The stopped search accounted 5473.82 seconds including the earlier historical-shell campaign and both current-shell original/replay attempts. The control's full wall interval is conservatively bounded by 149 seconds from retained directory/status timestamps. The combined upper-bound accounting is therefore 5622.82 seconds, below the same six-hour limit. No extra timing sweep, production rebuild or HIL is implied by these results.
