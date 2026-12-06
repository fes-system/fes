# DE25 486SX clock ladder: results

Method: [method.md](method.md), committed at `619a0f0e9` before any fit.

**Outcome: the `486sx` ships at C0 = 26, 120.512821 MHz** (was C0 = 34,
92.156863 MHz). C0 = 28 and C0 = 26 pass every gate on all four seeds.
C0 = 24 fails on all four seeds, so the ladder stops there. The `486dx` is
unchanged at C0 = 28.

The fits and host simulation are below. Hardware qualification passed on Kit
D25 (`de25-j8g`) with the restore verified ([hil-j8g.md](hil-j8g.md)). The
package was built at `fd8575e6f`, and it boots FreeDOS with a live HDMI
picture and runs DOOM to E1M1. The method excluded kit actions. Deano added
this run to the scope and approved it separately.

| C0 | Machine MHz | Candidate | Result |
| ---: | ---: | :-- | :-- |
| 28 | 111.904762 | `b33b95fc1` | pass, 4 of 4 seeds |
| 26 | 120.512821 | `158415d91` | pass, 4 of 4 seeds (shipped) |
| 24 | 130.555556 | `d2fefa28c` (not merged) | fail, 0 of 4 seeds |

All fits ran on Powerboat with Quartus Pro 26.3 under the Pro lease
(`scripts/quartus_jobs.py run --edition pro`), using the registered producer
with `--gpu-router HIP`. Each seed was checked with [collect_fit.py](collect_fit.py)
against the control. The four seeds of a rung were then combined with
`--seed-reports`: [c28-rung.json](c28-rung.json), [c26-rung.json](c26-rung.json)
and [c24-rung.json](c24-rung.json).

## Control

The control is a fresh registered producer fit of main's `486sx` at
`17cbddbec` (C0 = 34, five-cycle presenter), seed 1. It sealed with exit 0.
Every rung seed's F5 comparison is bound to this one control fit. Its
build-inputs SHA-256 is `1592b0ed…` and its DRC report SHA-256 is
`82656d0a…`, and both are recorded in each seed report.

## Per-rung generated inputs

At each rung the SX's generated Qsys parent was byte-identical to #2264's
reviewed 486DX parent at the same C0. Every other pinned generated input
also kept its pin. The SX PLL IP was byte-identical to the DX's IP at that
C0.

| C0 | Parent | Review | PLL IP |
| ---: | :-- | :-- | :-- |
| 28 | `0cccfdc8…` | [parent-c28.txt](parent-c28.txt) | `b6bfea6b…` |
| 26 | `b900cf95…` | [parent-c26.txt](parent-c26.txt) | `e46fe244…` |
| 24 | `66d997f6…` | [parent-c24.txt](parent-c24.txt) | `4e510e9f…` |

## Fits (F1–F6)

The tables give the worst slack in ns over all four corners. LOADED is the
worst route total (data delay plus absolute clock skew) in ns.

### C0 = 28: pass

| Seed | Setup | Hold | Recovery | Removal | MPW | LOADED (≤ 3.9) | ALMs | New CDC/RDC rows | Admitted |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | :-- |
| 1 | +0.711 | +0.001 | +5.569 | +0.092 | +0.220 | 2.319 | 40,489.8 | 0 | yes |
| 2 | +0.530 | +0.000 | +6.025 | +0.113 | +0.220 | 2.514 | 40,547.8 | 0 | yes |
| 3 | +0.643 | +0.003 | +5.902 | +0.102 | +0.220 | 2.722 | 40,542.7 | 0 | yes |
| 4 | +0.198 | +0.000 | +5.320 | +0.002 | +0.220 | 1.958 | 40,502.9 | 0 | yes |

Raw machine netlist (all four seeds): `16cd6e0a8e25f67e294dacdff18dd3e284304ccfd8f78facea5e03c5aad838eb`.

### C0 = 26: pass

| Seed | Setup | Hold | Recovery | Removal | MPW | LOADED (≤ 3.9) | ALMs | New CDC/RDC rows | Admitted |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | :-- |
| 1 | +0.005 | +0.000 | +5.446 | +0.056 | +0.220 | 2.217 | 40,568.2 | 0 | yes |
| 2 | +0.006 | +0.001 | +5.197 | +0.048 | +0.220 | 2.405 | 40,581.4 | 0 | yes |
| 3 | +0.004 | +0.000 | +4.841 | +0.026 | +0.220 | 2.184 | 40,576.3 | 0 | yes |
| 4 | +0.030 | +0.002 | +5.531 | +0.025 | +0.220 | 2.353 | 40,622.1 | 0 | yes |

Raw machine netlist (all four seeds): `a2169d47c044060f9ca8deac41fafc13352523aaf76a8449945c92fe51ff169d`.

C0 = 26 closes setup by only 4–30 ps. "+0.000" means the reported slack
rounds to zero and is not negative, which meets F2's ≥ 0 rule.

Seed 2's first attempt never reached Quartus. Seeds 1 and 2 started together
in a fresh checkout, both built the dev86 assembler at once, and seed 2's
`as86` link failed. That attempt produced no fit, so it was not a timing
result. It was set aside without changes, and seed 2 ran again with the same
inputs. The table shows that rerun. For C0 = 24 the firmware was built once
before the seeds were queued.

### C0 = 24: fail

| Seed | Setup | Hold | Recovery | Removal | MPW | LOADED (≤ 3.9) | ALMs | New CDC/RDC rows | Admitted |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | :-- |
| 1 | -0.340 | +0.000 | +4.614 | +0.054 | +0.220 | 2.289 | 40,575.0 | 0 | no |
| 2 | -0.398 | +0.000 | +4.669 | +0.002 | +0.220 | 2.617 | 40,608.7 | 0 | no |
| 3 | -0.576 | +0.000 | +4.920 | +0.082 | +0.220 | 2.370 | 40,656.0 | 0 | no |
| 4 | -0.459 | +0.000 | +4.824 | +0.088 | +0.220 | 2.151 | 40,618.3 | 0 | no |

Raw machine netlist (all four seeds): `100b84ea0f82e1e247ecf3b2027071c0dfb4fa5b20635fcfd92e72a2aeaa16f8`.

The producer refused every seed with "package blocked by reported
timing/signoff findings". Each negative setup path is in one of two held
bundles. `pc386-clocks.sdc` bounds both bundles by `machine_bundle_max_ns`,
one machine period (7.659 ns here). No path inside the machine or the CPU
fails. [c24-negative-setup.txt](c24-negative-setup.txt) lists every failing
path on the slow 0 °C corner.

| Seed | Display command bundle: paths, worst ns | Status-counter bundle: paths, worst ns |
| ---: | :-- | :-- |
| 1 | 29, −0.340 | 2, −0.139 |
| 2 | 30, −0.398 | 0 |
| 3 | 31, −0.430 | 11, −0.576 |
| 4 | 28, −0.459 | 9, −0.303 |

- The display command bundle is
  `fes_scanout|display|crossing|payload[*]` →
  `pixel_index[*]` / `pixel_argument[*]`, latched in the video clock. It is
  the `fes_display_cdc` crossing (`cores/fes-common/rtl/fes_display_cdc.v`)
  and is constrained by the `command` held bundle.
- The status-counter bundle is
  `fes_scanout|system|pixel_counts_copy[*]` → `pixel_counts_snapshot[*]`,
  latched in the machine clock. It is the status counters' `pc386_snapshot`
  crossing in `cores/fes-pc386/rtl/pc386_system.sv` and is constrained by
  the `counts` held bundle.

Under the method this is a display-path setup miss, so the rung fails. It is
not repaired here. That rules out reviving #2264's unmerged 5.046 ns display
command target, and it rules out any new constraint or basis. LOADED,
hold, recovery, removal, MPW and CDC all pass at C0 = 24.

## Acceptance at the shipped clock (G2/G4/G5)

- **G2, lockstep L3 and L4:** PASS with [g2_compare](../2026-11-24-i486dx-s1/g2_compare.py)
  on main `17cbddbec` against `905243251` ([L3](g2-l3-905243251.txt),
  [L4](g2-l4-905243251.txt)). From `905243251` to `158415d91` only the SX PLL
  IP, `model_clocks.py` and two tests changed. Neither lockstep script reads
  those files, so the `905243251` result is carried forward to `158415d91`.
  Three reruns at `158415d91` never reached a comparison. Each failed while
  downloading the 941 MOO test files for an L3 run: twice with "Network is
  unreachable" and once on a TLS handshake timeout. The base side's L3 and L4
  passed on the third attempt before the candidate's L3 download failed. No
  rerun comparison exists, so G2 at `158415d91` rests on the carried-forward
  `905243251` result.
- **G4, DOOM and 3DBench:** PASS at C0 = 26 ([games-c26.json](games-c26.json),
  `158415d91` against the control `17cbddbec`). Both workloads ran their
  windows. 3DBench captured frames and stopped at its intended 11.5 s limit.
  The CPI ratio, candidate over control, is 1.000 for DOOM and 0.970 for
  3DBench (reported, not gated).
- **G5, Quake (no `--x87`):** PASS. The candidate and the control both
  finish the RTL window with exit 0.
- C0 = 28 passed the same G4/G5 comparison ([games-c28.json](games-c28.json)):
  the CPI ratio is 0.999 for DOOM and 0.976 for 3DBench.

## Identity (G-ID1–3) at `158415d91`

- **G-ID1, DE10:** PASS. The DE10 netlist bytes, design, evidence, record
  and toolchain identities are unchanged from main ([de10-158415d91.txt](de10-158415d91.txt)).
- **G-ID2, D12:** the input selection is identical for all seven DE25
  packages ([d12-selection-158415d91.txt](d12-selection-158415d91.txt)). The
  PC/XT RBF is "not measurable" under #2182, as method.md states.
- **G-ID3, 486DX unchanged:** PASS. The derived files, CPU, raw netlist,
  record parameters, clock, PLL IP and SDC are byte-identical to main
  ([dx-identity-158415d91.txt](dx-identity-158415d91.txt)).
