# DE25-Nano Dual Fractional Clock Synthesis Test (`clktest`)

Diagnostic core modeled after the managed DE25 RAM Tester (`ramtest_managed/`).
Uses the qualified DE25 computer/display shell (`CLOCK0_50` 74.25 MHz HDMI +
`CLOCK2_50` 100 MHz `clk_sys` + `CLOCK1_50` 50 MHz machine PLL) to synthesize
and measure **`12,288,000 Hz`** (`48 kHz * 256` audio master clock) via **both**
Agilex 5 fractional-clock techniques simultaneously against the 100 MHz `clk_sys`
reference:

1. **Unpulled single IOPLL baseline (`BASE`)**: `clktest_pll1.outclk_1`
   (`N=5, M=102, C1=83, VCO=1020 MHz -> 12,289,156.63 Hz`, `+94.13 ppm`).
2. **Technique 1 — Cascaded integer IOPLLs (`CASCADE`)**, a measurement that no core
   may copy ([PLL rules](../../../cores/fes-common/rtl/clock/README.md#pll-rules-for-de25-cores)): `clktest_pll_casc1`
   on `CLOCK0_50` (`IOPLL_X63_*` `CAN_CASCADE`, `N=5, M=102, C0=5 -> 204 MHz`)
   routed over core clock routing to `clktest_pll2`
   (`N=17, M=128, C0=125, VCO=1536 MHz -> 12,288,000.00 Hz`, `0.0000 ppm`)
   with `.permit_cal(casc1_locked)` wired directly (`Error 20181`) and `pll2_rst` sequenced by `fes_clock_cascade_ctrl`.
   (`HVIO_IOPLL` locations do not have `CAN_CASCADE` on Agilex 5, and `IOPLL_X63_*` spine locations do not have `HVIO_IOPLL`, so Technique 1 uses two `IOPLL_X63_*` sites while Technique 2 uses one perimeter `HVIO_IOPLL`.)
3. **Technique 2 — Single HVIO IOPLL + C-counter Divider Modulation (`DPS`)**:
   `clktest_pll1.outclk_3` (`C3 = 83 <-> 84`, `low_count = 41 <-> 42`)
   modulated over the 5-cycle HVIO `core_avl_*` reconfiguration port (`C_DIV_MOD=1`)
   by `fes_hvio_cdiv_mod` + `fes_dps_hvio_avl` across fixed `21`-cycle slots of
   `machine_clk` (`51 MHz`, `84 / 10,625` duty -> `12,288,000.00 Hz` average,
   `0.0000 ppm`, glitch-free).

## Commands

```sh
make -C sources/misteross sim-fes-clock
make -C sources/misteross sim-fes-de25-clktest
python3 -m unittest -v sources/misteross/boards/de25nano/clktest/test_build.py
```

## LWH2F Telemetry & Control CSR (`0x10400` / HPS `0x20010400`, 64 B)

| Offset | Name | Access | Description |
| --- | --- | --- | --- |
| `0x00` | `MAGIC` | RO | `0x434C4B54` (`"CLKT"`) |
| `0x04` | `VERSION` | RO | `0x00010004` (v1.4) |
| `0x08` | `STATUS` | RO | `[0]` `casc_pass`, `[1]` `casc_fail`, `[2]` `dps_pass`, `[3]` `dps_fail`, `[4]` `pll1_lock`, `[5]` `casc_lock`, `[6]` `hvio_init`, `[7]` `dps_overrun`, `[8]` `dps_en`, `[9]` `base_alive`, `[10]` `casc_alive`, `[11]` `dps_alive`, `[12]` `ui_active`, `[13]` `display_faulted` |
| `0x0C` | `TARGET_HZ` | RO | Target frequency (`12288000`) |
| `0x10` | `BASE_HZ` | RO | Measured `clktest_pll1.outclk_1` unpulled frequency (Hz) |
| `0x14` | `CASCADE_HZ` | RO | Measured `clktest_pll2.outclk_0` cascaded frequency (Hz) |
| `0x18` | `DPS_HZ` | RO | Measured `clktest_pll1.outclk_3` DPS frequency (Hz) |
| `0x1C` | `DPS_STEPS` | RO | Dynamic reconfiguration toggle count |
| `0x20` | `SAMPLE_SEQS` | RO | Packed `[7:0]` `base_samples`, `[15:8]` `casc_samples`, `[23:16]` `dps_samples` |
| `0x24` | `INIT_SHADOW` | RO | Initial `C3` register shadow captured by `fes_dps_hvio_avl` (`[31:0]`) |
| `0x28` | `INIT_RD_RAW0` | RO | Initial `C3` 5-byte read stream `[31:0]` (`b3..b0`) |
| `0x2C` | `INIT_RD_RAW1` | RO | `b4` (`[7:0]`) + post-step-1 `C3` readback `b7..b5` (`[31:8]`) |
| `0x30` | `BUILD_ID_LO` | RO | `BUILD_ID[31:0]` |
| `0x34` | `DPS_CTRL` | RW | `[0]` runtime modulation enable (`1` default; `0` returns `C3=83`) |
| `0x38` | `INIT_RD_RAW2` | RO | Post-step-1 `C3` readback `b9..b8` in `[15:0]` |
| `0x3C` | `GATE_CYCLES` | RO | Reference gate window cycles in `clk_sys` (`100000000` on hardware) |
