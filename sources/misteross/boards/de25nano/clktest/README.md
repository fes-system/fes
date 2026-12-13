# DE25-Nano Dual Fractional Clock Synthesis Test (`clktest`)

Diagnostic core modeled after the managed DE25 RAM Tester (`ramtest_managed/`).
Uses the qualified DE25 computer/display shell (`CLOCK0_50` 74.25 MHz HDMI +
`CLOCK2_50` 100 MHz `clk_sys` + `CLOCK1_50` 50 MHz machine PLL) to synthesize
and measure **`12,288,000 Hz`** (`48 kHz * 256` audio master clock) via **both**
Agilex 5 fractional-clock techniques simultaneously against the 100 MHz `clk_sys`
reference:

1. **Unpulled single IOPLL baseline (`BASE`)**: `clktest_pll1.outclk_1`
   (`N=5, M=102, C1=83, VCO=1020 MHz -> 12,289,156.63 Hz`, `+94.13 ppm`).
2. **Technique 1 — Cascaded integer IOPLLs (`CASCADE`)**: `clktest_pll_casc1`
   on `CLOCK0_50` (`IOPLL_X63_*` `CAN_CASCADE`, `N=5, M=102, C0=5 -> 204 MHz`)
   routed over core clock routing to `clktest_pll2`
   (`N=17, M=128, C0=125, VCO=1536 MHz -> 12,288,000.00 Hz`, `0.0000 ppm`)
   with `.permit_cal(casc1_locked)` wired directly (`Error 20181`) and `pll2_rst` sequenced by `fes_clock_cascade_ctrl`.
   (`HVIO_IOPLL` locations do not have `CAN_CASCADE` on Agilex 5, and `IOPLL_X63_*` spine locations do not have `HVIO_IOPLL`, so Technique 1 uses two `IOPLL_X63_*` sites while Technique 2 uses one perimeter `HVIO_IOPLL`.)
3. **Technique 2 — Single IOPLL + Dynamic Phase Shifting (`DPS`)**:
   `clktest_pll1.outclk_3` (`C3=83`) dynamically delayed at `5/332` of
   `machine_clk` (`51 MHz`) by `fes_dps_frac_stepper` + `fes_dps_hvio_avl`
   over the HVIO `core_avl_*` Avalon-MM reconfiguration port (`122.55 ps` per
   `T_VCO/8` step -> `12,288,000.00 Hz` average, `0.0000 ppm`).

## Commands

```sh
make -C sources/misteross sim-fes-clock
make -C sources/misteross sim-fes-de25-clktest
python3 -m unittest -v sources/misteross/boards/de25nano/clktest/test_build.py
```
