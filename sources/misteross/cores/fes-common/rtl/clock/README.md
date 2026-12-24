# FES Shared Fractional Clock Synthesis Library

Reusable RTL and Python tools for synthesizing arbitrary rational (NTSC/PAL/arcade/audio) clock frequencies on FPGAs without hardware fractional PLLs — specifically targeting Altera Agilex 5 (`A5EB013BB23BE4SCS` on the DE25-Nano), plus a portable PHY adapter for legacy Altera PLLs.

## Modules

| File | Purpose |
| --- | --- |
| `pll_calc.py` | Agilex 5 integer IOPLL search (`best_single`, `best_single_multi`, `best_cascade`, `best_cascade_multi`), HVIO C-divider modulator solver (`best_hvio_cdiv`), `choose_mister_pll_plan`, and rational Bresenham step solver (`dps_params`). |
| `fes_clock_cascade_ctrl.v` | Safe lock/reset sequencer for two cascaded IOPLLs (`PLL1 -> PLL2`) over core clock routing with settled-lock reset gating and lock-loss tracking. |
| `fes_dps_frac_stepper.v` | Bresenham fractional phase-stepping accumulator emitting 1/8-VCO-period steps and maintaining wrapped Agilex 5 / legacy native phase state. |
| `fes_hvio_cdiv_mod.v` | Bresenham `C <-> C+1` integer post-scale divider modulator across fixed slots for glitch-free fractional frequency synthesis on Agilex 5 HVIO I/O PLLs. |
| `fes_dps_hvio_avl.v` | Agilex 5 HVIO `core_avl_*` Avalon-MM reconfiguration FSM (`gui_en_hvio_reconf=true`, production word addressing `byte_offset >> 2`, 5-cycle transfer / 5-cycle idle framing, shadow read-modify-write, supports `C_DIV_MOD=1` `low_count` delta modulation). |
| `fes_pll_reconfig_hvio.v` | Cyclone V `altera_pll_reconfig` (`mgmt_*` waitrequest and polling modes) to Agilex 5 HVIO `core_avl_*` runtime reconfiguration bridge with glitch-free C-only updates, full N/M/C reset/recalibration sequence, and parameterized Cyclone V `K`-profile LUTs. |
| `fes_dps_native_phy.v` | Legacy parallel DPS interface (`dps_phase_en`, `dps_up_dn`, `dps_cnt_sel`, `dps_phase_done`) adapter for Cyclone V / Arria 10 / Stratix 10 / Agilex 7. |
| `fes_clock_measure.v` | Gate-windowed asynchronous frequency counter using a toggle-held CDC handshake and dead-clock watchdog. |

## Technique Selection Guide

- **Cascaded integer IOPLLs (`PLL1 -> PLL2`)**: best when two fabric-feeding (`IOPLL_X63_*`) IOPLLs are available and low deterministic jitter (~ps) is preferred (e.g. HDMI/audio/video pixel clocks). Achieved `<= 0.061 ppm` across all common MiSTer targets from 50 MHz. On Agilex 5 (`A5EB013BB23BE4SCS`), `CAN_CASCADE` sits only on the `IOPLL_X63_*` spine IOPLLs (not the perimeter `HVIO_IOPLL` banks), requires `gui_enable_upstream_out_clk=true` on `PLL1`, `.permit_cal(pll1_locked)` wired directly (`Error 20181`), and `fes_clock_cascade_ctrl` holding `pll2_rst` until `PLL1.locked` settles.
- **Single HVIO IOPLL + `C <-> C+1` Divider Modulation (`fes_hvio_cdiv_mod` + `fes_dps_hvio_avl(C_DIV_MOD=1)`)**: best when only one `HVIO_IOPLL` is available or `0.0000 ppm` average rate/genlock trimming is needed. On Agilex 5, `gui_en_hvio_reconf=true` (`core_avl_*`) sits on perimeter `HVIO_IOPLL` banks (`!CAN_CASCADE`) and uses 5-cycle byte-serialized transfers + 5-cycle idle gaps. Silicon characterization on DE25-Nano (`A5EB013BB23BE4SCS`) established that live writes to `C_k[18:11]` (`counter_preset`) have zero effect and live writes to `C_k[21:19]` (`phase_mux`) inject PVT-dependent runt/glitch edges, whereas keeping `phase_mux = 0` and toggling `low_count` (`C_k[30:23]`, alternating `C <-> C+1`) over aligned VCO slots is completely glitch-free without asserting PLL reset (`0x80`) or recalibration (`0x88`).
- **Dynamic Runtime PLL Reconfiguration Bridge (`fes_pll_reconfig_hvio`)**: drops into Cyclone V MiSTer cores that instantiate `altera_pll_reconfig` (`pll_cfg` + `reconfig_to_pll`/`reconfig_from_pll`, e.g. NTSC/PAL switching). Accepts `0x00..0x09` `mgmt_*` transfers, maps fractional `K` (`0x07`) writes via parameterized profile LUTs, keeps `C`-counter-only updates glitch-free without reset, and sequences full `0x48[14]`/`0x58`/`0x80[2]`/`0x88[11]` recalibration + relock on `N`/`M` changes. After that recalibration every output rises at the same moment: a phase set in the IP does not come back, though the timing analysis counts on it ([measured](../../../../../../docs/de25-sdram.md#on-a-pll-the-core-retunes)). A clock edge at another time has to come from an output's high time.
