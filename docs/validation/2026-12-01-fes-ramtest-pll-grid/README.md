# fes.ramtest: every rate's capture phase on the PLL grid, 1 December 2026

Issue: [#2542](https://github.com/DeanoC/fes/issues/2542). Part of
[#2451](https://github.com/DeanoC/fes/issues/2451); found by slice 3's
phase sweep, whose rate diagnostics could not build.

## The defect

Slice 1 (#2533) set every rate's read sample from the pin-window rule and
snapped only 100 MHz to a phase the PLL can make. It assumed Quartus would
round the others. Quartus does not: the fitter refuses a PLL phase that is
not on its grid (an eighth of a VCO period). On main, at `ab6210d86`'s
non-100 MHz sources (unchanged from main), the Quartus check build gave:

| Rate | Phase on main | Quartus 17.0.2 |
|---|---|---|
| 50 MHz | 9179 ps | `phase_shift` illegal value `9179 ps`, fitter fails |
| 100 MHz | 9167 ps | builds |
| 120 MHz | 845 ps | illegal value `845 ps`, fitter fails |
| 133 MHz | 1679 ps | illegal value `1679 ps`, fitter fails |
| 143 MHz | 2179 ps | illegal value `2179 ps`, fitter fails |
| 167 MHz | 2879 ps | builds; realised 172.5° (2875 ps) at a 1000 MHz VCO |

## The fix

- Every rate's sample is snapped to the nearest phase on a grid of a
  clock / 24 (a VCO at three times the rate), or a clock / 48 at 50 MHz
  (a 300 MHz VCO, 0.417 ns, as at 100 MHz). `top.v`, `ram_pll.v` and both
  benches carry the new values; `tests/test_fes_sdram_de10.py` applies the
  snap at every rate.

  | Rate | Sample before | Sample after | Phase after |
  |---|---|---|---|
  | 50 MHz | 19.179 ns | 19.167 ns | 9167 ps (165°) |
  | 100 MHz | 14.167 ns | 14.167 ns | 9167 ps (330°), unchanged |
  | 120 MHz | 13.345 ns | 13.194 ns | 694 ps (30°) |
  | 133 MHz | 12.929 ns | 12.812 ns | 1562 ps (75°) |
  | 143 MHz | 12.679 ns | 12.542 ns | 2042 ps (105°) |
  | 167 MHz | 11.879 ns | 12.000 ns | 3000 ps (180°) |

  Only 50 and 100 MHz have a read window at all four corners; the others
  stay diagnostics. The 50 MHz sample moves 12 ps, the same snap 100 MHz
  already had.
- The Quartus check build now reads the capture clock's rise from the STA
  clock table and fails unless it is the phase `ram_pll.v` asks for, to the
  table's 1 ps. An off-grid phase cannot pass silently again.

## Results

**Sims.** `make sim-fes-sdram sim-fes-ramtest` pass: the byte bench at all
six rates, the integrated bench at 100 and 143 MHz, and the early (4167 ps)
and late (24167 ps) negative controls fail the byte preflight as they must.

**Quartus check builds at all six rates** (`quartus-rates.json`: each
build's realised phase, capture clock row, memory slacks and slow-corner
Fmax). Every rate now fits and realises exactly its requested phase:

| Rate | Realised phase | Timing gate |
|---|---|---|
| 50 MHz | 9167 ps | pass |
| 100 MHz | 9167 ps | pass |
| 120 MHz | 694 ps | pass |
| 133 MHz | 1562 ps | pass |
| 143 MHz | 2042 ps | **fail**: memory setup −0.613 ns |
| 167 MHz | 3000 ps | **fail**: memory setup −1.589 ns |

143 and 167 MHz miss on the memory clock's own paths (slow-corner Fmax
131.35 and 132.33 MHz), not the capture phase. That is the controller's
fabric speed on Quartus, outside this fix; those two rates stay
unmeasurable on a kit.

**Seal.** The fix changes `top.v` and `ram_pll.v`, which are in
fes.ramtest's source closure, so the 100 MHz design is resealed although
its values are unchanged. `make build-fes-ramtest-100` at `d7c9b1207`,
seed 6, HIP: memory **102.02**, pixel **79.63**, capture **121.07** MHz.
BUILD_ID `6e2ee08f6635ad970c02395130545088`, package
`6e0ba93182dd02889e02ddf6adc27788db261952aec16ad6c6d0775337305050`,
`core.rbf` `afca463c148dd4164fd20830303b10868cb553279af90fdf45ea4857267910b7`
(`seal.log`, `seal-build-summary.json`). It supersedes `4087a26f`.

The seal ran at `d7c9b1207`. The later commit `a26a06bff` changes only the
Quartus check build (not in fes.ramtest's source closure): at zero phase
Quartus drives the capture registers from the memory clock's own counter
and lists no separate capture clock (slice 3's S = 15.000 ns point), so the
phase check accepts a missing capture row only when 0 ps is requested.

**Kits A and B: pass** on both, as in slice 1: byte preflight 0x80/0x80
cases and 0x200/0x200 reads, full scan of six patterns through `03ffffff`
with `ERR 00000000`, HPS DDR ports 0-2 PASS, SDRAM latency 12 clocks first
word and 222 for the line's last ([Kit A](kitA-6e0ba931-pass.png),
[Kit B](kitB-6e0ba931-pass.png)). Core-only development load of `.fcore`
`e39d4eb9…`, no install. Both restored: same boot, baseline image
`179affbb` with bundles `b21b5e1f` (A) and `81dbb68f` (B) active before and
after, leases free. Receipts:
`~/fes-hil/fes-sdram-s2-hil/ramtest-kitA-20261201T181829Z/` and
`ramtest-kitB-20261201T182346Z/`.
