# SPDX-License-Identifier: GPL-2.0-or-later
"""The DE10 SDRAM timing in RTL matches the cited part tables.

fes_sdram_de10's defaults are the de10-addon composite, and the RAM tester's
167 MHz build uses the Etron EM63B165TS-6 numbers. The RTL cannot read
parts.toml, so this keeps the copies equal and checks each rate's CAS latency
and period against the part's minimum clock period. It also recomputes each
rate's read sample time from the pin-window rule
(docs/validation/2026-11-30-fes-sdram-pad-capture) and checks the tester, its
PLL and both benches use it.
"""
import re
import unittest
from pathlib import Path

from scripts.sim_fes_sdram import cas_for, load_parts

ROOT = Path(__file__).resolve().parents[1]
WRAPPER = ROOT / "cores/fes-common/rtl/sdram/fes_sdram_de10.v"
TOP = ROOT / "cores/fes-ramtest/rtl/top.v"
PLL = ROOT / "cores/fes-ramtest/rtl/ram_pll.v"
BENCHES = (ROOT / "cores/fes-ramtest/sim/bench.v", ROOT / "cores/fes-ramtest/sim/byte_bench.v")
# The zero-flight read window after the launch edge, from the stage A
# Quartus fit with every SDRAM register in its pad: 6.740 ns + tAC to the
# period + 1.518 ns + tOH. The declared board round trip is 0.2 to 1.4 ns.
WINDOW_START_PS, WINDOW_END_PS, FLIGHT_CENTRE_PS = 6740, 1518, 800
# A PLL phase step is an eighth of a VCO period, and Quartus refuses a phase
# off that grid. The VCO is 300 MHz at 50 and 100 MHz and three times the
# rate above that, so a clock has 8 * VCO / rate steps.
STEPS_PER_CLOCK = {50: 48, 100: 24, 120: 24, 133: 24, 143: 24, 167: 24}
TIMES = {"T_RCD_PS": "t_rcd_ps", "T_RP_PS": "t_rp_ps", "T_RAS_PS": "t_ras_ps",
         "T_RC_PS": "t_rc_ps", "T_RRD_PS": "t_rrd_ps", "T_WR_PS": "t_wr_ps",
         "T_RFC_PS": "t_rfc_ps", "T_MRD_PS": "t_mrd_ps", "T_MRD_CK": "t_mrd_ck",
         "T_REFI_PS": "refi_ps", "T_INIT_PS": "t_init_ps"}


class FesSdramDe10Test(unittest.TestCase):
    def setUp(self):
        self.parts, _boards = load_parts()

    def test_wrapper_defaults_are_the_addon_composite(self):
        text = WRAPPER.read_text()
        part = self.parts["de10-addon"]
        for name, key in TIMES.items():
            with self.subTest(name=name):
                found = re.search(rf"parameter integer {name} = (\d+),", text)
                self.assertIsNotNone(found)
                self.assertEqual(int(found.group(1)), part[key])

    def test_tester_167_mhz_uses_etron_6(self):
        text = TOP.read_text()
        etron, composite = self.parts["etron-em63b165ts-6"], self.parts["de10-addon"]
        overrides = re.findall(r"\.(T_[A-Z_]+_PS)\(RAM_ETRON_6 \? (\d+) : (\d+)\)", text)
        self.assertTrue(overrides)
        for name, fast, slow in overrides:
            with self.subTest(name=name):
                self.assertEqual(int(fast), etron[TIMES[name]])
                self.assertEqual(int(slow), composite[TIMES[name]])
        # Every timing the two tables disagree on is overridden.
        differing = {name for name, key in TIMES.items() if etron[key] != composite[key]}
        self.assertEqual(differing, {name for name, _fast, _slow in overrides})

    def sample_rule(self, mhz, clk_ps, cas):
        part = self.parts["etron-em63b165ts-6" if mhz == 167 else "de10-addon"]
        start = WINDOW_START_PS + part["t_ac_ps"][str(cas)]
        end = clk_ps + WINDOW_END_PS + part["t_oh_ps"]
        sample = (start + end) // 2 + FLIGHT_CENTRE_PS
        capture = (2 * cas + 1) * clk_ps // 2 + sample
        step = clk_ps / STEPS_PER_CLOCK[mhz]
        snapped = round(round((capture % clk_ps) / step) * step)
        sample += snapped - capture % clk_ps
        capture += snapped - capture % clk_ps
        return sample, capture % clk_ps, end - start

    def test_each_rate_is_inside_its_part_and_samples_by_the_rule(self):
        text = TOP.read_text()
        table = dict((int(mhz), int(ps)) for mhz, ps in
                     re.findall(r"RAM_RATE_MHZ == (\d+) \? (\d+)", text[:text.index("RAM_CAS =")]))
        samples = dict((int(mhz), int(ps)) for mhz, ps in
                       re.findall(r"RAM_RATE_MHZ == (\d+) \? (\d+)", text[text.index("RAM_READ_SAMPLE_PS ="):
                                                                          text.index("RAM_CAPTURE_PS =")]))
        pll = PLL.read_text()
        rates = {int(mhz): (freq, phase) for mhz, freq, phase in re.findall(
            r"RAM_MHZ_(\d+)\n`define RAM_PLL_MHZ \d+\n`define RAM_PLL_FREQ \"([\d.]+) MHz\"\n"
            r"`define RAM_PLL_CAPTURE \"(\d+) ps\"", pll)}
        self.assertEqual(set(table), set(rates))
        self.assertEqual(set(table), set(STEPS_PER_CLOCK))
        self.assertEqual(set(table), set(samples))
        for bench in BENCHES:
            found = dict((int(mhz), int(ps)) for mhz, ps in re.findall(r"MHZ == (\d+) \? (\d+)",
                         bench.read_text()[bench.read_text().index("READ_SAMPLE_PS ="):]))
            with self.subTest(bench=bench.name):
                self.assertEqual(found, samples)
        closed = set()
        for mhz, clk_ps in table.items():
            with self.subTest(mhz=mhz):
                self.assertLessEqual(clk_ps, 10**6 / mhz + 15)
                part = self.parts["etron-em63b165ts-6" if mhz == 167 else "de10-addon"]
                cas = 2 if clk_ps >= 10000 else 3
                self.assertEqual(cas, cas_for(part, clk_ps))
                frequency, phase = rates[mhz]
                self.assertAlmostEqual(10**6 / float(frequency), clk_ps, delta=1.0)
                sample, capture_phase, width = self.sample_rule(mhz, clk_ps, cas)
                self.assertEqual(samples[mhz], sample)
                self.assertEqual(int(phase), capture_phase)
                if width > 0:
                    closed.add(mhz)
        # Only 50 and 100 MHz have a read window at all four corners.
        self.assertEqual(closed, {50, 100})

    def test_tester_and_phy_share_the_sample_time(self):
        top, wrapper = TOP.read_text(), WRAPPER.read_text()
        self.assertIn(".READ_SAMPLE_PS(RAM_READ_SAMPLE_PS), .CAPTURE_PS(RAM_CAPTURE_PS)", top)
        self.assertIn("parameter integer READ_SAMPLE_PS = 14167,", wrapper)
        self.assertIn("parameter integer CAPTURE_PS = 9167,", wrapper)
        self.assertNotIn("BOARD_RETURN", top + wrapper)


if __name__ == "__main__":
    unittest.main()
