"""Tests for DE25 HPS-first pure-FPGA splash preparation and fabric verification."""
from __future__ import annotations

import hashlib
import importlib.util
import json
from pathlib import Path
import tempfile
import unittest
from unittest import mock
import zipfile

HERE = Path(__file__).resolve().parent
SPEC = importlib.util.spec_from_file_location("de25_splash_builder_test", HERE / "build.py")
B = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(B)


def _load(path: Path, name: str):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class SplashBuildTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="de25-splash-test-")
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.hps_tests = _load(HERE.parent / "hps/test_build.py", "splash_hps_fixture")
        display_tests = _load(HERE.parent / "display/test_build.py", "splash_display_fixture")
        display_fx = display_tests.DisplayBuildTests()
        display_fx.setUp()
        self.addCleanup(display_fx.doCleanups)

        self.sources = B.capture()
        self.files = self.hps_tests.vendor_files()
        self.files["golden_top.qsf"] += display_fx.baseline.split(b"\n", 1)[1]
        self.files["golden_top.v"] = self.files["golden_top.v"].replace(
            b"qsys_top soc_inst (",
            b"qsys_top soc_inst (\n.ninit_done_ninit_done                     (ninit_done),",
        )
        # Satisfy linux_dma.retire_managed_jtag_constraints() exact GHRD_SDC_SHA256.
        # Match what hps.correct_stale_constraints() checks and emits!
        dma = _load(HERE.parent / "scanout/linux_dma.py", "splash_dma_fixture")
        jtag_sdc = self.files["jtag.sdc"]
        self.sources[B.SCANOUT + "linux_dma.py"] = (
            self.sources[B.SCANOUT + "linux_dma.py"]
            .replace(
                dma.JTAG_SDC_SHA256.encode(),
                hashlib.sha256(jtag_sdc).hexdigest().encode(),
            )
        )
        self.files["ghrd_timing.sdc"] = self.files["ghrd_timing.sdc"].replace(
            b"source ./jtag.sdc\n",
            b"# sourcing JTAG related SDC\nsource ./jtag.sdc\n",
        )
        # Compute post-correct_stale_constraints SHA256 for ghrd_timing.sdc.
        post_ghrd = (
            b'# 50MHz board input and pinned 166.6666MHz LPDDR4A EMIF reference\n'
            b'create_clock -name EMIF_REF_CLOCK -period "166.6666MHz" [get_ports LPDDR4A_REFCLK_p]\n'
            b'# sourcing JTAG related SDC\nsource ./jtag.sdc\n'
            b'set_false_path -from [get_ports {KEY[*]}] -to *\n'
            b'set_false_path -from [get_ports {SW[*]}] -to *\n'
        )
        self.sources[B.SCANOUT + "linux_dma.py"] = (
            self.sources[B.SCANOUT + "linux_dma.py"].replace(
                dma.GHRD_SDC_SHA256.encode(),
                hashlib.sha256(post_ghrd).hexdigest().encode(),
            )
        )
        # Update HPS IP in vendor fixture to include the parameters checked by configure_splash_qsys.
        self.files[self.hps_tests.HPS] = self.hps_tests.component_xml((
            ("device", "A5EB013BB23BE4SCS"),
            ("H2F_Width", "128"),
            ("LWH2F_Width", "32"),
            ("f2s_data_width", "256"),
            ("f2sdram_data_width", "256"),
            ("f2sdram_SMMU", "false"),
            ("Rst_hps_warm_en", "false"),
        ))

        self.archive = self.root / "vendor.zip"
        with zipfile.ZipFile(self.archive, "w") as z:
            for name, data in self.files.items():
                z.writestr(self.hps_tests.PREFIX + name, data)
            for name, data in display_fx.files.items():
                z.writestr("Demonstration/FPGA/HDMI_ASx4/" + name, data)
        for prefix in (B.HPS, B.DISPLAY):
            key = prefix + "vendor.lock.toml"
            lock = B.tomllib.loads(self.sources[key].decode())
            self.sources[key] = self.sources[key].replace(
                lock["archive"]["sha256"].encode(),
                B.sha(self.archive.read_bytes()).encode(),
            )

    def prepare(self, revision=None):
        with mock.patch.object(B, "capture", return_value=self.sources):
            return B.prepare(self.archive, self.root / "prepared", revision)

    def test_prepare_configures_hps_first_zero_master_splash_and_hdmi_inputs(self):
        output, hps, _ = self.prepare(revision="a" * 40)
        project = output / "hps/project"
        inputs = json.loads((output / "hps/inputs.json").read_text())

        self.assertEqual(inputs["fes_revision"], "a" * 40)
        self.assertEqual(inputs["f2sdram_master_profile"], "splash-pure-fpga")
        self.assertEqual(inputs["allowed_hps_parameter_changes"], {B.HPS_IP: B.SPLASH_HPS_PARAMETERS})
        self.assertEqual(inputs["splash"]["hps_initialization"], "HPS FIRST")
        self.assertEqual(inputs["splash"]["fabric_to_hps"], [])
        self.assertFalse(inputs["splash"]["ddr_scanout"])

        qsf = (project / "golden_top.qsf").read_text()
        self.assertEqual(qsf.count('set_global_assignment -name HPS_INITIALIZATION "HPS FIRST"'), 1)
        for name in (
            "fes_splash/sys_pll.ip",
            "fes_splash/clocks.sdc",
            "fes_splash/fes_de25_splash_board.v",
            "fes_splash/fes_splash_core.v",
            "fes_splash/fes_de25_scanout_hdmi_config.v",
            "fes_splash/fes_de25_scanout_i2c_controller.v",
        ):
            self.assertIn(name, qsf)

        top = (project / "golden_top.v").read_text()
        self.assertIn(".h2f_warm_reset_handshake_reset_ack         (1'b1)", top)
        self.assertIn("fes_de25_splash_board fes_video_inst", top)

        tcl = (project / "integrate-mailbox.tcl").read_text()
        self.assertIn("set_component_parameter_value f2s_data_width 0", tcl)
        self.assertNotIn("set_component_parameter_value f2sdram_data_width 0", tcl)
        self.assertIn("set_component_parameter_value f2sdram_SMMU true", tcl)
        self.assertIn("set_component_parameter_value H2F_Width 0", tcl)
        self.assertIn("set_component_parameter_value Rst_hps_warm_en true", tcl)
        self.assertNotIn("remove_interface f2sdram_clk", tcl)
        self.assertNotIn("remove_interface f2sdram_rst", tcl)
        self.assertIn("remove_instance f2sdram_adapter", tcl)
        self.assertIn("add_instance f2sdram_idle fes_de25_f2sdram_idle 1.0", tcl)
        self.assertIn("add_connection f2sdram_idle.axi4_man agilex_hps.f2sdram", tcl)
        self.assertIn("add_connection clk_100.out_clk subsys_hps.f2sdram_idle_clk", tcl)
        self.assertIn("add_connection rst_in.out_reset subsys_hps.f2sdram_idle_rst", tcl)
        self.assertIn('set_global_assignment -name IP_SEARCH_PATHS "custom_ip/**/*;fes_mailbox;fes_splash"', qsf)
        self.assertIn("remove_instance ext_hps_f2sdram_master", tcl)
        self.assertIn("remove_instance ocm", tcl)
        self.assertNotIn("fes_ddr_probe", tcl)

        # Verify hdmi_inputs.py derivation ran on vendor I2C sources.
        hdmi_cfg = (project / "fes_splash/fes_de25_scanout_hdmi_config.v").read_text()
        self.assertIn("module fes_de25_scanout_hdmi_config (I2C_SDAT_IN,", hdmi_cfg)
        self.assertIn("sda_hold", hdmi_cfg)

        # Verify clocks.sdc matches the splash board hierarchy and ADV7513 delays.
        sdc = (project / "fes_splash/clocks.sdc").read_text()
        self.assertIn("fes_video_inst|hdmi_config|mI2C_CTRL_CLK", sdc)
        self.assertIn("create_generated_clock -name HDMI_TX_CLK", sdc)
        self.assertIn("-invert [get_ports {HDMI_TX_CLK}]", sdc)

        # Verify jtag.sdc was retired.
        ghrd_sdc = (project / "ghrd_timing.sdc").read_text()
        self.assertNotIn("source ./jtag.sdc", ghrd_sdc)
        self.assertEqual(set(hps.fes_sources()), set(inputs["source_sha256"]))

    def test_verify_splash_fabric_accepts_clean_graph_and_rejects_mutations(self):
        output, hps, _ = self.prepare(revision="a" * 40)
        project = output / "hps/project"
        (project / "qsys_top/synth").mkdir(parents=True)
        (project / "qsys_top/qsys_top.sopcinfo").parent.mkdir(parents=True, exist_ok=True)

        # Set Agilex HPS IP parameters to expected post-generation state.
        (project / B.HPS_IP).write_bytes(
            self.hps_tests.component_xml((
                ("device", "A5EB013BB23BE4SCS"),
                ("H2F_Width", "0"),
                ("LWH2F_Width", "32"),
                ("f2s_data_width", "0"),
                ("f2sdram_data_width", "256"),
                ("f2sdram_SMMU", "true"),
                ("Rst_hps_warm_en", "true"),
            ))
        )

        comp_def = (
            '<component><boundary><interfaces>'
            '<interface><name>lwhps2fpga</name></interface>'
            '<interface><name>f2sdram</name></interface>'
            '<interface><name>f2sdram_axi_clock</name></interface>'
            '<interface><name>f2sdram_axi_reset</name></interface>'
            '<interface><name>h2f_warm_reset_handshake</name></interface>'
            '<interface><name>fpga2hps_interrupt</name></interface>'
            '</interfaces></boundary></component>'
        )
        sopc = (
            '<EnsembleReport>'
            '<module path="subsys_periph.fes_mailbox" kind="fes_de25_mailbox" version="1.0"/>'
            '<module path="subsys_hps.f2sdram_idle" kind="fes_de25_f2sdram_idle" version="1.0"/>'
            '<module path="subsys_hps.agilex_hps" kind="agilex_hps" version="1.0">'
            '<parameter name="componentDefinition"><value>'
            + comp_def.replace("<", "&lt;").replace(">", "&gt;")
            + "</value></parameter></module>"
            '<connection kind="avalon" start="subsys_hps_agilex_hps.lwhps2fpga" end="subsys_periph_pb_cpu_0.s0"/>'
            '<connection kind="avalon" start="subsys_periph_pb_cpu_0.m0" end="subsys_periph_fes_mailbox.avs"/>'
            '<connection kind="avalon" start="subsys_hps_f2sdram_idle.axi4_man" end="subsys_hps_agilex_hps.f2sdram"><parameter name="baseAddress"><value>0x0</value></parameter></connection>'
            '<connection kind="clock" start="clk_100.out_clk" end="subsys_hps_agilex_hps.f2sdram_axi_clock"><parameter name="clockRateSysInfo"><value>100000000</value></parameter></connection>'
            '<connection kind="reset" start="rst_in.out_reset" end="subsys_hps_agilex_hps.f2sdram_axi_reset"/>'
            '<connection kind="clock" start="clk_100.out_clk" end="subsys_hps_f2sdram_idle.clock"><parameter name="clockRateSysInfo"><value>100000000</value></parameter></connection>'
            '<connection kind="reset" start="rst_in.out_reset" end="subsys_hps_f2sdram_idle.reset"/>'
            "</EnsembleReport>"
        )
        sopc_path = project / "qsys_top/qsys_top.sopcinfo"
        sopc_path.write_text(sopc)
        parent_v = (
            "module qsys_top;\n"
            "\tqsys_top_subsys_hps subsys_hps (\n"
            "\t\t.lwhps2fpga_awvalid (1'b0),\n"
            "\t\t.f2sdram_clk_clk (clk_100_out_clk),\n"
            "\t\t.f2sdram_rst_reset (rst_in_out_reset),\n"
            "\t\t.f2sdram_idle_clk_clk (clk_100_out_clk),\n"
            "\t\t.f2sdram_idle_rst_reset (rst_in_out_reset),\n"
            "\t\t.h2f_warm_reset_handshake_reset_ack (1'b1)\n"
            "\t);\n"
            "endmodule\n"
        )
        parent_path = project / "qsys_top/synth/qsys_top.v"
        parent_path.write_text(parent_v)

        receipt = B.verify_splash_fabric(project, hps)
        self.assertEqual(receipt["fabric_to_hps"], [])
        self.assertEqual(receipt["idle_f2sdram_terminator"], "subsys_hps.f2sdram_idle")
        self.assertEqual(receipt["disabled_bridges"], ["f2s", "h2f"])
        self.assertEqual(receipt["idle_bridges"], ["f2sdram"])
        self.assertEqual(receipt["f2sdram_data_width"], 256)
        self.assertTrue(receipt["f2sdram_smmu"])

        # Negative controls: stray JTAG master, stray fabric-to-HPS route, missing f2sdram clk/rst, wrong HPS param, stray parent port, mutated idle terminator.
        sopc_path.write_text(sopc.replace("</EnsembleReport>", '<module path="subsys_debug" kind="altera_jtag_avalon_master"/></EnsembleReport>'))
        with self.assertRaisesRegex(ValueError, "removed memory/debug instance"):
            B.verify_splash_fabric(project, hps)

        sopc_path.write_text(sopc.replace("</EnsembleReport>", '<connection kind="avalon" start="subsys_periph_pb_cpu_0.m0" end="subsys_hps_agilex_hps.f2sdram"/></EnsembleReport>'))
        with self.assertRaisesRegex(ValueError, "initiator/ingress inventory differs"):
            B.verify_splash_fabric(project, hps)

        sopc_path.write_text(sopc.replace('<connection kind="clock" start="clk_100.out_clk" end="subsys_hps_agilex_hps.f2sdram_axi_clock"><parameter name="clockRateSysInfo"><value>100000000</value></parameter></connection>', ""))
        with self.assertRaisesRegex(ValueError, "missing idle f2sdram clock/reset"):
            B.verify_splash_fabric(project, hps)
        sopc_path.write_text(sopc.replace('<connection kind="reset" start="rst_in.out_reset" end="subsys_hps_f2sdram_idle.reset"/>', ""))
        with self.assertRaisesRegex(ValueError, "missing idle f2sdram clock/reset"):
            B.verify_splash_fabric(project, hps)
        sopc_path.write_text(sopc.replace("<value>100000000</value>", "<value>50000000</value>"))
        with self.assertRaisesRegex(ValueError, "missing idle f2sdram clock/reset"):
            B.verify_splash_fabric(project, hps)
        sopc_path.write_text(sopc)

        idle_path = project / "fes_splash/fes_de25_f2sdram_idle.v"
        idle_orig = idle_path.read_text()
        idle_path.write_text(idle_orig.replace("assign man_arvalid = 1'b0;", "assign man_arvalid = 1'b1;"))
        with self.assertRaisesRegex(ValueError, "missing zero tie-off"):
            B.verify_splash_fabric(project, hps)
        idle_path.write_text(idle_orig)

        parent_path.write_text(parent_v.replace(".lwhps2fpga_awvalid", ".f2sdram_arvalid"))
        with self.assertRaisesRegex(ValueError, "parent bridge ports differ"):
            B.verify_splash_fabric(project, hps)
        parent_path.write_text(parent_v)

        for bad_params in (
            (("H2F_Width", "0"), ("f2s_data_width", "0"), ("f2sdram_data_width", "0"), ("f2sdram_SMMU", "true"), ("Rst_hps_warm_en", "true")),
            (("H2F_Width", "0"), ("f2s_data_width", "0"), ("f2sdram_data_width", "256"), ("f2sdram_SMMU", "false"), ("Rst_hps_warm_en", "true")),
            (("H2F_Width", "0"), ("f2s_data_width", "256"), ("f2sdram_data_width", "256"), ("f2sdram_SMMU", "true"), ("Rst_hps_warm_en", "true")),
        ):
            (project / B.HPS_IP).write_bytes(self.hps_tests.component_xml(bad_params))
            with self.assertRaisesRegex(ValueError, "generated HPS parameters differ"):
                B.verify_splash_fabric(project, hps)


if __name__ == "__main__":
    unittest.main()
