# SPDX-License-Identifier: GPL-2.0-or-later
"""The RAM tester stays on fes.application and scans the whole HPS DDR window."""

import contextlib
import io
import shutil
import subprocess
import tempfile
import unittest
from unittest.mock import patch
from scripts.core_package import read_package
from scripts.quartus_tools import load_quartus_lock
from scripts import build_fes_ramtest as producer
from scripts import build_fes_ramtest_quartus as quartus
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
CORE = ROOT / "cores" / "fes-ramtest"
COMMON = ROOT / "cores" / "fes-common"

# The locked Quartus's TimeQuest tables the Quartus diagnostic's timing gate reads, at 100 MHz.
MEMORY_ROW = "; ram_clock|pll|general[0].gpll~PLL_OUTPUT_COUNTER|divclk   ; 0.412 ; 0.000         ;"
PIXEL_ROW = "; video_clock|pll|general[0].gpll~PLL_OUTPUT_COUNTER|divclk ; 5.205 ; 0.000         ;"
ILLEGAL_ROW = "; Illegal Clocks                  ; 0     ; 0    ;"
UNCONSTRAINED_ROW = "; Unconstrained Clocks            ; 0     ; 0    ;"
CAPTURE_ROW = "; ram_clock|pll|general[1].gpll~PLL_OUTPUT_COUNTER|divclk   ; Generated ; 10.000 ; 100.0 MHz ; 9.167 ; 14.167 ;"
PASSING_REPORT = f"""\
+--------------------------------------------------------------------------------------------+
; Clocks                                                                                     ;
+-----------------------------------------------------------+-----------+--------+-----------+-------+--------+
; Clock Name                                                ; Type      ; Period ; Frequency ; Rise  ; Fall   ;
+-----------------------------------------------------------+-----------+--------+-----------+-------+--------+
; FPGA_CLK1_50                                              ; Base      ; 20.000 ; 50.0 MHz  ; 0.000 ; 10.000 ;
; ram_clock|pll|general[0].gpll~PLL_OUTPUT_COUNTER|divclk   ; Generated ; 10.000 ; 100.0 MHz ; 0.000 ; 5.000  ;
{CAPTURE_ROW}
; video_clock|pll|general[0].gpll~PLL_OUTPUT_COUNTER|divclk ; Generated ; 13.464 ; 74.27 MHz ; 0.000 ; 6.732  ;
+-----------------------------------------------------------+-----------+--------+-----------+-------+--------+


+-----------------------------------------------------------------------------------+
; Slow 1100mV 100C Model Setup Summary                                              ;
+-----------------------------------------------------------+-------+---------------+
; Clock                                                     ; Slack ; End Point TNS ;
+-----------------------------------------------------------+-------+---------------+
{MEMORY_ROW}
; ram_clock|pll|general[1].gpll~PLL_OUTPUT_COUNTER|divclk   ; 1.904 ; 0.000         ;
{PIXEL_ROW}
+-----------------------------------------------------------+-------+---------------+


+------------------------------------------------+
; Unconstrained Paths Summary                    ;
+---------------------------------+-------+------+
; Property                        ; Setup ; Hold ;
+---------------------------------+-------+------+
{ILLEGAL_ROW}
{UNCONSTRAINED_ROW}
; Unconstrained Input Ports       ; 2     ; 2    ;
; Unconstrained Input Port Paths  ; 2     ; 2    ;
; Unconstrained Output Ports      ; 34    ; 34   ;
; Unconstrained Output Port Paths ; 1102  ; 1102 ;
+---------------------------------+-------+------+
"""
# The native report contains all four device corners. Keep each setup/hold
# section independent so a mutation can fail one corner while the others pass.
_SETUP_SECTION = PASSING_REPORT.split("; Slow 1100mV 100C Model Setup Summary", 1)[1].split("\n\n", 1)[0]
PASSING_REPORT += "".join(
    f"\n\n; {corner} Model {kind} Summary" + _SETUP_SECTION + "\n\n"
    for corner in quartus.TIMING_CORNERS for kind in ("Setup", "Hold")
    if (corner, kind) != ("Slow 1100mV 100C", "Setup")
)
# Each report and the error the gate must raise for it.
FAILING_REPORTS = (
    ("memory setup miss", PASSING_REPORT.replace(MEMORY_ROW, MEMORY_ROW.replace("; 0.412 ; 0.000 ", "; -0.123 ; -0.123")),
     "memory setup slack is -0.123 ns"),
    ("sub-picosecond memory setup miss",
     PASSING_REPORT.replace(MEMORY_ROW, MEMORY_ROW.replace("; 0.412 ; 0.000 ", "; -0.000 ; -0.000")),
     "memory setup slack is -0.000 ns"),
    ("pixel setup miss", PASSING_REPORT.replace(PIXEL_ROW, PIXEL_ROW.replace("; 5.205 ; 0.000 ", "; -1.250 ; -9.875")),
     "pixel setup slack is -1.250 ns"),
    ("sub-picosecond pixel setup miss",
     PASSING_REPORT.replace(PIXEL_ROW, PIXEL_ROW.replace("; 5.205 ; 0.000 ", "; -0.000 ; -0.000")),
     "pixel setup slack is -0.000 ns"),
    ("infinite memory setup slack", PASSING_REPORT.replace(MEMORY_ROW, MEMORY_ROW.replace("; 0.412 ", "; inf   ")),
     "memory setup slack is inf ns"),
    ("NaN memory setup slack", PASSING_REPORT.replace(MEMORY_ROW, MEMORY_ROW.replace("; 0.412 ", "; nan   ")),
     "memory setup slack is nan ns"),
    ("unreadable memory setup slack", PASSING_REPORT.replace(MEMORY_ROW, MEMORY_ROW.replace("; 0.412 ", "; N/A   ")),
     "memory setup slack N/A is not a number"),
    ("infinite pixel setup slack", PASSING_REPORT.replace(PIXEL_ROW, PIXEL_ROW.replace("; 5.205 ", "; inf   ")),
     "pixel setup slack is inf ns"),
    ("NaN pixel setup slack", PASSING_REPORT.replace(PIXEL_ROW, PIXEL_ROW.replace("; 5.205 ", "; nan   ")),
     "pixel setup slack is nan ns"),
    ("unreadable pixel setup slack", PASSING_REPORT.replace(PIXEL_ROW, PIXEL_ROW.replace("; 5.205 ", "; N/A   ")),
     "pixel setup slack N/A is not a number"),
    ("no unconstrained paths summary",
     PASSING_REPORT.replace(f"{ILLEGAL_ROW}\n", "").replace(f"{UNCONSTRAINED_ROW}\n", ""),
     "unconstrained paths summary"),
    ("no illegal clocks row", PASSING_REPORT.replace(f"{ILLEGAL_ROW}\n", ""), "unconstrained paths summary"),
    ("no unconstrained clocks row", PASSING_REPORT.replace(f"{UNCONSTRAINED_ROW}\n", ""),
     "unconstrained paths summary"),
    ("unconstrained clocks row twice",
     PASSING_REPORT.replace(UNCONSTRAINED_ROW, f"{UNCONSTRAINED_ROW}\n{UNCONSTRAINED_ROW}"),
     "unconstrained paths summary"),
    ("unconstrained setup clock", PASSING_REPORT.replace(UNCONSTRAINED_ROW, UNCONSTRAINED_ROW.replace("; 0     ;", "; 1     ;")),
     "unconstrained clocks: 1 setup, 0 hold"),
    ("illegal hold clock", PASSING_REPORT.replace(ILLEGAL_ROW, ILLEGAL_ROW.replace("; 0    ;", "; 3    ;")),
     "illegal clocks: 0 setup, 3 hold"),
)


class RamTestAbiTest(unittest.TestCase):
    def test_parent_cli_seals_the_one_shipped_rate(self):
        with patch.object(producer, "build") as build:
            with patch("sys.argv", ["build_fes_ramtest.py", "--root", str(ROOT),
                    "--package-output", str(ROOT / "build/packages"),
                    "--cache-root", "/tmp/ramtest-cache", "--identity-version", "2"]):
                self.assertEqual(producer.main(), 0)
            self.assertEqual(build.call_args.kwargs["package_store"], ROOT / "build/packages")
            self.assertEqual(build.call_args.kwargs["identity_version"], 2)
            self.assertNotIn("memory_mhz", build.call_args.kwargs)
        self.assertEqual(producer.MEMORY_MHZ, 100)

    def test_parent_authentication_uses_shipped_rate_and_shared_cache(self):
        with patch.object(producer, "authenticate_for", return_value={}) as authenticate:
            self.assertEqual(producer._authenticate_tools(ROOT, cache_root=Path("/tmp/cache")), {})
            authenticate.assert_called_once_with(ROOT, Path("/tmp/cache"), "HIP")

    def test_mailbox_and_video_are_fes_application(self):
        top = (CORE / "rtl" / "top.v").read_text()
        self.assertIn("fes_application_gp", top)
        self.assertIn("ENABLE_GAMEPAD(1), .ENABLE_HPS_DDR(1)", top)
        self.assertIn("fes_video_720p", top)
        self.assertIn("16'h5555", (CORE / "rtl" / "mem_channel.v").read_text())
        self.assertIn("16'hAAAA", (CORE / "rtl" / "mem_channel.v").read_text())
        self.assertIn("pattern_latch", top)
        self.assertIn("pattern_latch.v", (ROOT / "scripts" / "sim_fes_ramtest.py").read_text())
        self.assertNotIn("opcode 18", top.lower())
        recipe = (ROOT / "scripts" / "build_fes_ramtest.py").read_text()
        self.assertIn("cores/fes-ramtest/rtl/pattern_latch.v", recipe)
        self.assertIn('"id": "fes.application"', recipe)
        self.assertIn("fes.video.fixed-720p60", recipe)
        self.assertIn("fes.gamepad", recipe)
        self.assertIn("fes-gp-v1", recipe)
        self.assertIn('{"id": "fes.memory.hps-ddr", "major": 1, "minor": 0, "required": True}', recipe)
        self.assertIn('TOOLCHAIN_LOCK = "cores/fes-ramtest/toolchain.lock"', recipe)
        qsf = (CORE / "constraints.qsf").read_text()
        self.assertIn("HDMI_TX_CLK", qsf)
        self.assertIn("SDRAM_DQ[15]", qsf)
        # The SDRAM goes through the shared controller's DE10 PHY, which
        # forwards SDRAM_CLK on the memory clock's falling edge.
        self.assertIn("fes_sdram_de10 #(", top)
        self.assertNotIn("sdram_addon_port", top)
        phy = (COMMON / "rtl" / "sdram" / "fes_sdram_de10.v").read_text()
        self.assertIn(".datain_h(1'b0)", phy)
        self.assertIn(".datain_l(1'b1)", phy)
        self.assertIn('.enable_bus_hold("OFF")', phy)
        self.assertIn('.enable_bus_hold("FALSE")', phy)
        self.assertIn("`ifdef QUARTUS", top)
        self.assertIn("`RAMTEST_BUILD_ID", top)
        quartus = (ROOT / "scripts" / "build_fes_ramtest_quartus.py").read_text()
        self.assertIn("RAMTEST_BUILD_ID", quartus)
        self.assertIn("cores/fes-ramtest/rtl/pattern_latch.v", quartus)
        # One rate per build: no run-time clock switch, no 130 MHz path.
        for removed in ("RAM_RATE_SWEEP", "altclkctrl", "RAM_130_ONLY", "RAM_CAS3_CAPTURE",
                        "RAM_OSS_HIGH_SPEED", "altddio_in"):
            self.assertNotIn(removed, top)
        pll = (CORE / "rtl" / "ram_pll.v").read_text()
        self.assertIn('`define RAM_PLL_FREQ "100.0 MHz"', pll)
        self.assertIn('`define RAM_PLL_CAPTURE "9167 ps"', pll)
        # One PLL instance at a fixed path, which the producer's evidence
        # check names (ram_clock.pll), for every rate.
        self.assertEqual(pll.count("altera_pll #("), 1)
        self.assertIn(") pll (", pll)
        self.assertIn("-D RAM_MHZ_{int(memory_mhz)}", recipe)
        self.assertNotIn("130", pll)


    def test_hps_ddr_ports_use_the_shared_layout_and_window(self):
        wrapper = (COMMON / "rtl" / "fes_hps_ddr.v").read_text()
        self.assertIn("cyclonev_hps_interface_fpga2sdram", wrapper)
        for macro in ("PORT_WIDTH", "CPORT_TYPE", "CPORT_WFIFO_MAP", "CPORT_RFIFO_MAP",
                      "WFIFO_CPORT_MAP", "RFIFO_CPORT_MAP", "AXI_MM_SELECT"):
            self.assertIn(f"`FES_APPLICATION_HPS_DDR_CFG_{macro}", wrapper)
        # Quartus f2sdram::add_port wiring: port 0 readdatavalid is data port 1.
        self.assertIn(".m_readdatavalid(rd_valid_1)", wrapper)
        self.assertIn(".cmd_data_0({18'd0, m0_burstcount, 4'd0, m0_address, command_write0, m0_read})", wrapper)
        for parameter in ("P0_WRITE_ENABLE", "P1_ENABLE", "P2_ENABLE"):
            self.assertIn(f"parameter [0:0] {parameter} = 1'b1", wrapper)
        self.assertIn("wire command_write0 = P0_WRITE_ENABLE && m0_write;", wrapper)
        self.assertIn("fes_hps_ddr_guard", wrapper)
        top = (CORE / "rtl" / "top.v").read_text()
        self.assertIn("`FES_APPLICATION_HPS_DDR_WINDOW_BASE", top)
        self.assertIn("`FES_APPLICATION_HPS_DDR_WINDOW_BYTES / 2", top)
        self.assertEqual(top.count("ddr_channel #("), 3)
        channel = (CORE / "rtl" / "ddr_channel.v").read_text()
        for name in ("ZERO", "ONES", "CHCK", "WALK", "INVR", "BYTE", "ADDR"):
            self.assertIn(name, channel)
        for recipe in ("build_fes_ramtest.py", "build_fes_ramtest_quartus.py"):
            text = (ROOT / "scripts" / recipe).read_text()
            for source in ("fes_hps_ddr.v", "fes_hps_ddr_guard.v", "ddr_channel.v", "ddr_rates.v",
                           "lat_stats.v", "lat_monitor.v"):
                self.assertIn(source, text)
            self.assertNotIn("hps_ddr_port.v", text)
        sim = (ROOT / "scripts" / "sim_fes_ramtest.py").read_text()
        self.assertIn("fes_hps_ddr_guard.v", sim)
        for source in ("lat_stats.v", "lat_monitor.v", "lat_stats_tb.cpp"):
            self.assertIn(source, sim)

    def test_quartus_timing_gate_requires_every_clock_analysed(self):
        with patch.object(quartus, "MHZ", "100"):
            with contextlib.redirect_stdout(io.StringIO()) as output:
                quartus.validate_timing(PASSING_REPORT)
            self.assertIn("memory setup slack 0.412 ns", output.getvalue())
            self.assertIn("pixel setup slack 5.205 ns", output.getvalue())
            for name, report, message in FAILING_REPORTS:
                self.assertNotEqual(report, PASSING_REPORT, name)
                with self.subTest(name), contextlib.redirect_stdout(io.StringIO()), \
                        self.assertRaisesRegex(quartus.BuildError, message):
                    quartus.validate_timing(report)


    def test_quartus_rejects_each_corner_setup_and_hold_failure(self):
        report = PASSING_REPORT
        with patch.object(quartus, "MHZ", "100"), contextlib.redirect_stdout(io.StringIO()):
            quartus.validate_timing(report)
            for corner in quartus.TIMING_CORNERS:
                for kind in ("Setup", "Hold"):
                    heading = f"; {corner} Model {kind} Summary"
                    prefix, tail = report.split(heading, 1)
                    for slack in ("-0.123", "-0.000", "nan", "inf", "N/A"):
                        failed = prefix + heading + tail.replace(
                            MEMORY_ROW, MEMORY_ROW.replace("0.412", slack), 1)
                        with self.subTest(corner=corner, kind=kind, slack=slack), \
                                self.assertRaises(quartus.BuildError):
                            quartus.validate_timing(failed)
                    for broken in (
                        report.replace(heading, heading.replace("Summary", "Missing")),
                        prefix + heading + tail.replace(MEMORY_ROW, "", 1),
                        prefix + heading + tail.replace(MEMORY_ROW, MEMORY_ROW + "\n" + MEMORY_ROW, 1),
                        report + "\n\n" + heading + _SETUP_SECTION + "\n\n",
                    ):
                        with self.subTest(corner=corner, kind=kind, inventory=True), \
                                self.assertRaises(quartus.BuildError):
                            quartus.validate_timing(broken)
            # The controller's memory clock must have endpoints.
            without_memory = "\n".join(line for line in report.splitlines()
                                       if "ram_clock|pll|general[0]" not in line)
            with self.assertRaisesRegex(quartus.BuildError, "required memory endpoint clocks"):
                quartus.validate_timing(without_memory)
            # The capture clock must sit at the phase ram_pll.v asks for.
            for wrong in (CAPTURE_ROW.replace("9.167", "9.583"), ""):
                with self.subTest(capture=wrong), \
                        self.assertRaisesRegex(quartus.BuildError, "capture clock"):
                    quartus.validate_timing(report.replace(CAPTURE_ROW, wrong))
            # At zero phase the capture clock is the memory clock's counter.
            quartus.validate_timing(report.replace(CAPTURE_ROW, ""), capture_ps=0)
            quartus.validate_timing(report.replace(CAPTURE_ROW, CAPTURE_ROW.replace("9.167", "0.000")),
                                    capture_ps=0)
            with self.assertRaisesRegex(quartus.BuildError, "capture clock"):
                quartus.validate_timing(report, capture_ps=0)
            # Another rate's frequency is not this build's.
            with patch.object(quartus, "MHZ", "143"), \
                    self.assertRaisesRegex(quartus.BuildError, "does not mention 142.86 MHz"):
                quartus.validate_timing(report)

    def test_quartus_version_strings_come_from_the_lock(self):
        lock = load_quartus_lock(ROOT, quartus.QUARTUS_LOCK)
        version = lock.version
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for relative in (quartus.QSF_PINS, quartus.QSF_PADS, quartus.QUARTUS_LOCK):
                (root / relative).parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(ROOT / relative, root / relative)
            sh = root / "quartus" / "bin" / "quartus_sh"
            located = []

            def locate(quartus_root, repo_root, given):
                located.append((repo_root, given))
                return root / "quartus", sh, version

            def run(argv, cwd, env, check):
                files = Path(cwd) / "output_files"
                files.mkdir()
                (files / "top.sta.rpt").write_text(PASSING_REPORT, encoding="utf-8")
                (files / "top.rbf").write_bytes(b"rbf")
                return subprocess.CompletedProcess(argv, 0)

            with patch.object(quartus, "MHZ", "100"), \
                    patch.object(quartus, "locate_quartus", side_effect=locate), \
                    patch.object(quartus.subprocess, "run", side_effect=run), \
                    patch.object(quartus.subprocess, "check_output", return_value="0" * 40 + "\n"), \
                    contextlib.redirect_stdout(io.StringIO()):
                output = quartus.compile(root)
            self.assertEqual(located, [(root, lock)])
            project = output / "project"
            qsf = (project / "top.qsf").read_text(encoding="utf-8").splitlines()
            self.assertIn('set_global_assignment -name LAST_QUARTUS_VERSION "17.0.2 Lite Edition"', qsf)
            self.assertEqual(
                (project / "top.qpf").read_text(encoding="utf-8"),
                'QUARTUS_VERSION = "17.0";\nPROJECT_REVISION = "top";\n',
            )
            self.assertEqual(
                (output / "quartus-version.log").read_text(encoding="utf-8"),
                "Version 17.0.2 Build 602 07/19/2017 SJ Lite Edition\n",
            )
            build = read_package(output / "comparison.fcore").fields["build"]
            self.assertEqual(build["toolchain"], "quartus 17.0.2")
            self.assertEqual(build["id"], quartus.BUILD_ID)


if __name__ == "__main__":
    unittest.main()
