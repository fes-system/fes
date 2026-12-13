# FES Shared Fractional Clock Synthesis Library

Reusable RTL and Python tools for synthesizing arbitrary rational (NTSC/PAL/arcade/audio) clock frequencies on FPGAs without hardware fractional PLLs — specifically targeting Altera Agilex 5 (`A5EB013BB23BE4SCS` on the DE25-Nano), plus a portable PHY adapter for legacy Altera PLLs.

## Modules

| File | Purpose |
| --- | --- |
| `pll_calc.py` | Agilex 5 integer IOPLL search (`best_single`, `best_cascade`) and rational Bresenham step solver (`dps_params`). |
| `fes_clock_cascade_ctrl.v` | Safe lock/reset sequencer for two cascaded IOPLLs (`PLL1 -> PLL2`) over core clock routing with settled-lock reset gating and lock-loss tracking. |
| `fes_dps_frac_stepper.v` | Bresenham fractional phase-stepping accumulator emitting 1/8-VCO-period steps and maintaining wrapped Agilex 5 `(counter_preset, phase_mux)` phase state. |
| `fes_dps_hvio_avl.v` | Agilex 5 HVIO `core_avl_*` Avalon-MM reconfiguration FSM (`gui_en_hvio_reconf=true`, production word addressing `byte_offset >> 2`, 5-cycle preamble/payload/idle framing, shadow read-modify-write). |
| `fes_dps_native_phy.v` | Legacy parallel DPS interface (`dps_phase_en`, `dps_up_dn`, `dps_cnt_sel`, `dps_phase_done`) adapter for Cyclone V / Arria 10 / Stratix 10 / Agilex 7. |
| `fes_clock_measure.v` | Gate-windowed asynchronous frequency counter using a toggle-held CDC handshake and dead-clock watchdog. |

## Technique Selection Guide

- **Cascaded integer IOPLLs (`PLL1 -> PLL2`)**: best when two fabric-feeding (`IOPLL_X63_*`) IOPLLs are available and low deterministic jitter (~ps) is preferred (e.g. HDMI/audio/video pixel clocks). Achieved `<= 0.061 ppm` across all common MiSTer targets from 50 MHz. On Agilex 5 (`A5EB013BB23BE4SCS`), `CAN_CASCADE` sits only on the `IOPLL_X63_*` spine IOPLLs (not the perimeter `HVIO_IOPLL` banks), requires `gui_enable_upstream_out_clk=true` on `PLL1`, `.permit_cal(pll1_locked)` wired directly (`Error 20181`), and `fes_clock_cascade_ctrl` holding `pll2_rst` until `PLL1.locked` settles.
- **Single IOPLL + Dynamic Phase Shifting (`fes_dps_frac_stepper` + `fes_dps_hvio_avl`)**: best when only one `HVIO_IOPLL` is available or exact `0.000 ppm` average rate/genlock trimming is needed. On Agilex 5, `gui_en_hvio_reconf=true` (`core_avl_*`) sits only on the perimeter `HVIO_IOPLL` banks (`!CAN_CASCADE`, disjoint from the cascading `IOPLL_X63_*` sites). Steps the target `C` counter phase by `T_VCO / 8` (`~52–125 ps` pk-pk dither) at a programmable rational rate without asserting PLL reset (`0x80`) or recalibration (`0x88`).
