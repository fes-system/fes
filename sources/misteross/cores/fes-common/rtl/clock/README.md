# FES Shared Fractional Clock Synthesis Library

Reusable RTL and Python tools for synthesizing arbitrary rational (NTSC/PAL/arcade/audio) clock frequencies on FPGAs without hardware fractional PLLs — specifically targeting Altera Agilex 5 (`A5EB013BB23BE4SCS` on the DE25-Nano), plus a portable PHY adapter for legacy Altera PLLs.

## PLL rules for DE25 cores

These hold for every DE25 core, a MiSTer port or one of our own. Read them
before you choose or change a core's clocks.

1. **Feed every PLL from a clock pin of the board, never from another PLL.** That
   is the 50 MHz pin. A core with the FPGA's own LPDDR4 has a second one, that
   memory's 166.67 MHz reference, for a PLL it does not retune. Between two PLLs a
   register or the core clock network does not help. Altera does not
   support an HVIO IOPLL behind another PLL ([813671, PLL
   Cascading](https://www.intel.com/content/www/us/en/docs/programmable/813671/24-3/pll-cascading.html)),
   and Quartus refuses it (errors 22851 and 175005). Halving the first PLL's
   clock in a register gets past the error, but the core then does not always
   start. On kit J8G (24 December 2026) the Game Boy never came up in 12 of 33
   starts with two chained PLLs, and in 0 of 18 with one
   ([record](../../../../../../docs/validation/2026-12-24-de25-chained-pll/ARCHIVE.md)).
   In a failed start the second PLL reports a lock while its outputs stand still.
2. **Use the PLL's whole range, then take the small error that is left.** A
   PLL's whole-number counters put most cores a little off their own clock, every
   output by the same share. `pll_calc.py` finds the closest setting over all
   that the DE25's part allows, a VCO of 600 to 3,200 MHz ([data
   sheet](https://www.intel.com/content/www/us/en/docs/programmable/813918/current/i-o-pll-specifications.html),
   speed grade -4S). The pinned ports are then within 91 ppm, 0.3 s in an hour.
   PSX's CPU clocks are the furthest off, and they need the memory's reference:
   from the 50 MHz they would be 432 ppm off. The MiSTer shell picks the closer
   pin and refuses more than 200 ppm in any setting. Don't add a PLL to come
   closer, and don't change the core's own numbers. A core that has to be further
   off says so in its fork (`single_pll_ppm`).
3. **Ask for no phase on a PLL that the core retunes, and retune it through
   [`fes_pll_reconfig_hvio.v`](fes_pll_reconfig_hvio.v).** A retune that changes N
   or M recalibrates the IOPLL, and then all its outputs rise together, while the
   timing analysis still counts on the phases ([what the kit
   showed](../../../../../../docs/de25-sdram.md#on-a-pll-the-core-retunes)). A
   clock edge at another time has to come from an output's high time. A new M also
   needs another charge pump current, which the bridge writes with it. A PLL that
   is never retuned keeps its phases.
4. **Look at the plan before a fit.**
   [`mister_shell/build.py plan --port <fork>`](../../../../boards/de25nano/mister_shell/README.md)
   prints every clock the shell builds and how far off it is. It refuses a port
   that breaks rule 2 or 3, and the shell has no way to build a chain.

One chain is supported: two I/O bank IOPLLs, with the second's `permit_cal` wired
to the first's `locked`. The shell doesn't build it, because the HDMI clock and the
memory controllers already sit on I/O bank IOPLLs. Only
[`clktest`](../../../../boards/de25nano/clktest/README.md) has one.

## Modules

| File | Purpose |
| --- | --- |
| `pll_calc.py` | Agilex 5 integer IOPLL search (`best_single`, `best_single_multi`, `best_cascade`), HVIO C-divider modulator solver (`best_hvio_cdiv`), the MiSTer shell's `choose_mister_pll_plan`, and rational Bresenham step solver (`dps_params`). |
| `fes_clock_cascade_ctrl.v` | Lock/reset sequencer for `clktest`'s two cascaded I/O bank IOPLLs (`PLL1 -> PLL2`), with settled-lock reset gating and lock-loss tracking. Not for a core (rule 1). |
| `fes_dps_frac_stepper.v` | Bresenham fractional phase-stepping accumulator emitting 1/8-VCO-period steps and maintaining wrapped Agilex 5 / legacy native phase state. |
| `fes_hvio_cdiv_mod.v` | Bresenham `C <-> C+1` integer post-scale divider modulator across fixed slots for glitch-free fractional frequency synthesis on Agilex 5 HVIO I/O PLLs. |
| `fes_dps_hvio_avl.v` | Agilex 5 HVIO `core_avl_*` Avalon-MM reconfiguration FSM (`gui_en_hvio_reconf=true`, production word addressing `byte_offset >> 2`, 5-cycle transfer / 5-cycle idle framing, shadow read-modify-write, supports `C_DIV_MOD=1` `low_count` delta modulation). |
| `fes_pll_reconfig_hvio.v` | Cyclone V `altera_pll_reconfig` (`mgmt_*` waitrequest and polling modes) to Agilex 5 HVIO `core_avl_*` runtime reconfiguration bridge with glitch-free C-only updates, full N/M/C reset/recalibration sequence, and parameterized Cyclone V `K`-profile LUTs. |
| `fes_dps_native_phy.v` | Legacy parallel DPS interface (`dps_phase_en`, `dps_up_dn`, `dps_cnt_sel`, `dps_phase_done`) adapter for Cyclone V / Arria 10 / Stratix 10 / Agilex 7. |
| `fes_clock_measure.v` | Gate-windowed asynchronous frequency counter using a toggle-held CDC handshake and dead-clock watchdog. |

## Technique Selection Guide

- **Cascaded integer IOPLLs (`PLL1 -> PLL2`)**: `clktest` only, not for a core (rule 1). Two fabric-feeding (`IOPLL_X63_*`) IOPLLs give low deterministic jitter (~ps). Achieved `<= 0.061 ppm` across all common MiSTer targets from 50 MHz. On Agilex 5 (`A5EB013BB23BE4SCS`), `CAN_CASCADE` sits only on the `IOPLL_X63_*` spine IOPLLs (not the perimeter `HVIO_IOPLL` banks), requires `gui_enable_upstream_out_clk=true` on `PLL1`, `.permit_cal(pll1_locked)` wired directly (`Error 20181`), and `fes_clock_cascade_ctrl` holding `pll2_rst` until `PLL1.locked` settles.
- **Single HVIO IOPLL + `C <-> C+1` Divider Modulation (`fes_hvio_cdiv_mod` + `fes_dps_hvio_avl(C_DIV_MOD=1)`)**: best when only one `HVIO_IOPLL` is available or `0.0000 ppm` average rate/genlock trimming is needed. On Agilex 5, `gui_en_hvio_reconf=true` (`core_avl_*`) sits on perimeter `HVIO_IOPLL` banks (`!CAN_CASCADE`) and uses 5-cycle byte-serialized transfers + 5-cycle idle gaps. Silicon characterization on DE25-Nano (`A5EB013BB23BE4SCS`) established that live writes to `C_k[18:11]` (`counter_preset`) have zero effect and live writes to `C_k[21:19]` (`phase_mux`) inject PVT-dependent runt/glitch edges, whereas keeping `phase_mux = 0` and toggling `low_count` (`C_k[30:23]`, alternating `C <-> C+1`) over aligned VCO slots is completely glitch-free without asserting PLL reset (`0x80`) or recalibration (`0x88`).
- **Dynamic Runtime PLL Reconfiguration Bridge (`fes_pll_reconfig_hvio`)**: drops into Cyclone V MiSTer cores that instantiate `altera_pll_reconfig` (`pll_cfg` + `reconfig_to_pll`/`reconfig_from_pll`, e.g. NTSC/PAL switching). Accepts `0x00..0x09` `mgmt_*` transfers and maps fractional `K` (`0x07`) writes via parameterized profile LUTs. A profile sets `N`, `M` and every `C` it covers, whatever the core writes beside `K` for the same start: such values are a Cyclone V's, for another VCO (PSX writes `C0` = 8 with each `K`; until 25 December 2026 that gave 259.4 MHz in PAL where 53.2 MHz is wanted). The bridge keeps `C`-counter-only updates glitch-free without reset, and on `N`/`M` changes writes the charge pump current for the new `M` (`0x44[15:1]`, 813671 Table 23) and sequences full `0x48[14]`/`0x58`/`0x80[2]`/`0x88[11]` recalibration + relock. After that recalibration every output rises at the same moment: a phase set in the IP does not come back, though the timing analysis counts on it ([measured](../../../../../../docs/de25-sdram.md#on-a-pll-the-core-retunes)). A clock edge at another time has to come from an output's high time.
