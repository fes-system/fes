# C64 disk and tape timing on DE10

This campaign covers the C64 1.2.0 design with writable D64 media and TAP playback. The display, system and audio targets are 74.250, 52.224 and 12.288 MHz respectively. Every row uses timing weight 2000, criticality exponent 5 and the 900 s route limit. A dash means no final clock result was available.

| FES | Pass type | nextpnr | Synth | Backend | Seed | Result | Display MHz | System MHz | Audio MHz | Wall s ≤ | GPU s ≤ |
|---|---|---|---|---|---:|---|---:|---:|---:|---:|---:|
| `6cb5a07f` | Replay | `bd7a1c0d` | `6653873d` | HIP | 5 | Timeout | — | — | — | 903 | 572 |
| `6cb5a07f` | Replay | `bd7a1c0d` | `6653873d` | HIP | 4 | Timeout | — | — | — | 901 | 571 |
| `6cb5a07f` | Replay | `bd7a1c0d` | `6653873d` | HIP | 2 | Timeout | — | — | — | 902 | 515 |
| `6cb5a07f` | Replay | `219c260e` | `6653873d` | HIP | 5 | Timeout | — | — | — | 905 | 576 |
| `6cb5a07f` | Replay | `bd7a1c0d` | `6653873d` | HIP | 1 | Timeout | — | — | — | 903 | 515 |
| `6cb5a07f` | Replay | `219c260e` | `6653873d` | HIP | 4 | Pass | 76.864 | 52.654 | 163.052 | 813 | 415 |
| `6cb5a07f` | Replay | `bd7a1c0d` | `6653873d` | HIP | 3 | Timeout | — | — | — | 902 | 577 |
| `68b0df05` | Build | `bd7a1c0d` | `afb6e3b1` | HIP | 5 | Timeout | — | — | — | 907 | 234 |
| `68b0df05` | Build | `bd7a1c0d` | `afb6e3b1` | HIP | 4 | Timeout | — | — | — | 905 | 410 |
| `68b0df05` | Build | `bd7a1c0d` | `afb6e3b1` | HIP | 2 | Timeout | — | — | — | 904 | 386 |
| `68b0df05` | Build | `bd7a1c0d` | `afb6e3b1` | HIP | 1 | Timeout | — | — | — | 905 | 564 |
| `68b0df05` | Replay | `219c260e` | `afb6e3b1` | HIP | 5 | Pass | 77.286 | 53.668 | 200.965 | 826 | 485 |
| `68b0df05` | Build | `bd7a1c0d` | `afb6e3b1` | HIP | 3 | Timeout | — | — | — | 903 | 545 |
| `68b0df05` | Replay | `219c260e` | `afb6e3b1` | HIP | 4 | Timeout | — | — | — | 906 | 451 |
| `68b0df05` | Build | `bd7a1c0d` | `afb6e3b1` | HIP | 6 | Timeout | — | — | — | 903 | 473 |
| `68b0df05` | Replay | `219c260e` | `afb6e3b1` | HIP | 2 | Pass | 83.759 | 52.362 | 200.763 | 581 | 223 |
| `8a9fd8c1` | Build | `bd7a1c0d` | `cf954bf9` | CUDA | 5 | Timeout | — | — | — | 903 | 675 |
| `68b0df05` | Build | `bd7a1c0d` | `afb6e3b1` | HIP | 7 | Timeout | — | — | — | 905 | 567 |
| `8a9fd8c1` | Build | `bd7a1c0d` | `cf954bf9` | CUDA | 4 | Timeout | — | — | — | 902 | 689 |
| `68b0df05` | Build | `bd7a1c0d` | `afb6e3b1` | HIP | 8 | Miss | 72.469 | 48.522 | 223.264 | 745 | 504 |
| `68b0df05` | Build | `bd7a1c0d` | `afb6e3b1` | HIP | 9 | Timeout | — | — | — | 905 | 607 |
| `8a9fd8c1` | Build | `bd7a1c0d` | `cf954bf9` | CUDA | 2 | Timeout | — | — | — | 903 | 704 |
| `68b0df05` | Build | `bd7a1c0d` | `afb6e3b1` | HIP | 10 | Timeout | — | — | — | 904 | 594 |
| `8a9fd8c1` | Build | `bd7a1c0d` | `cf954bf9` | CUDA | 1 | Timeout | — | — | — | 902 | 757 |
| `8a9fd8c1` | Build | `bd7a1c0d` | `cf954bf9` | CUDA | 3 | Timeout | — | — | — | 901 | 745 |
| `8a9fd8c1` | Build | `bd7a1c0d` | `cf954bf9` | CUDA | 6 | CPU placement stopped | — | — | — | 11 | 0 |

A replay reuses the saved synthesis, board constraints and production recipe. A build runs the producer from source. “Pass” in the table applies to the reported clocks. The package seal and kit tests are separate checks.

Each routing phase uses an exclusive `gpu-run` lease. The archive records the device grants, waits, command, environment and log digest for each attempt. When a series ended before the producer wrote its ranking, we reconstructed the command from the frozen recipe and recorded invocation environment. The record identifies those rows. The rows use conservative time bounds including overhead.

The GPU budget accounts for at most 16,642 of 21,600 seconds including 3,288 seconds charged in full for initial setup. That first build held a lease during synthesis and stopped before routing when the nested lease was refused. Subsequent builds let the producer lease each phase.

The full record is `runs.jsonl` with SHA-256 `5c0b4d91aa8358b5d8ddbda45d820fb0c324fbc3dbf22483c8ecb569db8b36f2`.

## Selection

The `bd7a1c0d` build on `68b0df05` tried the ten production seeds. The finished seed 8 route reached 72.47 MHz on the display clock and 48.52 MHz on the system clock. Both miss their targets. The other seeds exhausted the route limit. A second production run on `8a9fd8c1` used CUDA. After five unsuccessful routes, we stopped the duplicate search during CPU placement for seed 6, before a GPU grant, to reserve the remaining budget for the new build.

The paired replays used the same `afb6e3b1` synthesis and constraints for both compilers. With `219c260e`, two of the three production seeds tested met all three targets. Seed 5 reached 77.29, 53.67 and 200.96 MHz. Seed 2 reached 83.76, 52.36 and 200.76 MHz. Seed 4 timed out. This selects a candidate for a fresh build. The earlier `6cb5a07f` runs used a separate disk memory port for snapshots and serve as a comparison only.

The new compiler can select a different input pin under LUT contention. In all three successful replay designs the two C64 expansion sockets held 186 paired buffers. The 126 lower-half buffers used F0 and the 60 upper-half buffers used F1. The socket checker binds this compiler revision to that exact input map and still rejects other pins. The C64 clock constraints, route limits, seed order, weight and criticality exponent stay unchanged.

## Production check

The full production build must pass the normal timing and package checks. Its separate validation record on Wizball belongs under `/beast/archive/fes-validation/2026-12-27-c64-timing-production/`. [PR 1381](https://github.com/fes-system/fes/pull/1381) records the source commit, production manifest digest, clocks, package hash and kit results. The table above covers the search only.
