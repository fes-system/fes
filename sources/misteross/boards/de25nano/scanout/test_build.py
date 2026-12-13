"""Actual upstream composition, retained-source and fail-closed mutation guards."""
import gzip
import importlib.util
import json
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import unittest
from unittest import mock
import xml.etree.ElementTree as ET

SPEC = importlib.util.spec_from_file_location("de25_scanout_builder_test", Path(__file__).with_name("build.py"))
B = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(B)


class ScanoutBuildTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="de25-scanout-test-")
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        fixture_module = B.load(B.HERE.parent / "combined/test_build.py", "scanout_upstream_fixture")
        self.fixture = fixture_module.CombinedBuildTests()
        self.fixture.setUp()
        self.addCleanup(self.fixture.doCleanups)
        self.sources = B.capture()
        self.sources.update(self.fixture.sources)

    def prepare(self, revision=None, *, hps_first=False, linux_dma=False, package_build_id=None):
        with mock.patch.object(B, "capture", return_value=self.sources):
            return B.prepare(self.fixture.archive, self.root / "prepared", revision, hps_first=hps_first, linux_dma=linux_dma,
                             package_build_id=package_build_id)

    def test_timed_generation_passes_clock_selection_to_fabric_verification(self):
        directory = self.root / "combined/hps"
        directory.mkdir(parents=True)
        (directory / "inputs.json").write_text('{"scanout": {}}')
        generation = directory / "generation.json"
        combined, hps, display = mock.Mock(), mock.Mock(), mock.Mock()
        with mock.patch.object(B, "timed_reset_release", return_value=True), \
             mock.patch.object(B, "repair_generated_reset_timing"), \
             mock.patch.object(B, "shared_reset_helper") as reset, \
             mock.patch.object(B, "verify_generated_reset_timing", return_value={}), \
             mock.patch.object(B, "verify_handoff", return_value={}), \
             mock.patch.object(B, "verify_hdmi_inputs", return_value={}), \
             mock.patch.object(B, "verify_managed_fabric", return_value={"checked": True}) as fabric:
            reset.return_value.verify.return_value = {}
            for wet in (False, True):
                with self.subTest(wet=wet):
                    generation.write_text('{"combined_display": {}}')
                    options = {"wet_audio_ref": True} if wet else {}
                    B.generate(self.root, combined, hps, display, None, "test", **options)
                    fabric.assert_called_with(directory, hps, wet_audio_ref=wet)
                    self.assertEqual(json.loads(generation.read_text())["scanout"]["managed_fabric"],
                                     {"checked": True})

    def test_registered_hdmi_outputs_keep_the_adv7513_contract(self):
        sources = B.capture()
        prefix = "sources/misteross/boards/de25nano/scanout/"
        board = sources[prefix + "fes_de25_scanout_board.v"].decode()
        self.assertIn("output reg HDMI_TX_DE, HDMI_TX_HS, HDMI_TX_VS", board)
        self.assertIn("output reg [23:0] HDMI_TX_D", board)
        for signal in ("HDMI_TX_D", "HDMI_TX_DE", "HDMI_TX_HS", "HDMI_TX_VS"):
            self.assertIn(signal + " <=", board)
            self.assertNotIn("assign " + signal + " =", board)
        sdc = sources[prefix + "clocks.sdc"].decode()
        self.assertIn("assign HDMI_TX_CLK = ~pixel_clk;", board)
        self.assertIn("create_generated_clock -name HDMI_TX_CLK", sdc)
        self.assertIn("-master_clock {fes_video_inst|video_clock|iopll_0_outclk0} -divide_by 1 -invert", sdc)
        self.assertIn("if {[get_collection_size $hdmi_pixel_clock_source] != 1}", sdc)
        self.assertIn("set_output_delay -clock HDMI_TX_CLK -max 1.800", sdc)
        self.assertIn("set_output_delay -clock HDMI_TX_CLK -min -1.300", sdc)
        self.assertIn("setup tVSU >= 1.8 ns and hold tVHLD >= 1.3 ns", sdc)

    def test_output_reset_release_cannot_bypass_the_pixel_synchronizer(self):
        output, _, _, _ = self.prepare()
        project = output / "combined/hps/project"
        board = project / "fes_mailbox/fes_de25_scanout_board.v"
        original = board.read_text()
        for before, after in (("negedge output_release[1]", "negedge pin_allow"),
                              ("output_release[0], 1'b1", "output_release[1], 1'b1"),
                              ("(* dont_replicate *) reg hdmi_active", "reg hdmi_active")):
            self.assertEqual(original.count(before), 1)
            board.write_text(original.replace(before, after))
            with self.assertRaises(ValueError): B.verify_reset_synchronizers(project)
        board.write_text(original)
        sdc = project / "fes_mailbox/clocks.sdc"; original = sdc.read_text()
        sdc.write_text(original.replace('$hdmi_output_release] != 2', '$hdmi_output_release] != 3'))
        with self.assertRaises(ValueError): B.verify_reset_synchronizers(project)

    def test_package_identity_is_inserted_before_generation_with_an_explicit_seed(self):
        selected = "0123456789abcdeffedcba9876543210"
        original_load = B.load
        def load(path, name):
            module = original_load(path, name)
            if name == "scanout_retained_linux_dma":
                # The small upstream fixture has placeholder adapter RTL;
                # its real conversion is exercised by LinuxDMAProfileTests.
                module.configure = mock.Mock(return_value=("# fixture port configuration\n",
                    {"master_ownership": "scanout-only"}, {}))
                module.retire_managed_jtag_constraints = mock.Mock(return_value={})
            return module
        with mock.patch.object(B, "load", side_effect=load):
            output, _, _, _ = self.prepare("a" * 40, hps_first=True, linux_dma=True, package_build_id=selected)
        directory = output / "combined/hps"
        inputs = json.loads((directory / "inputs.json").read_text())
        self.assertEqual(inputs["scanout"]["build_id"], selected)
        self.assertEqual(inputs["scanout"]["build_identity_scheme"], "canonical-functional-record-v2")
        self.assertEqual(inputs["scanout"]["reset_timing"], B.TIMED_RESET_RELEASE)
        self.assertEqual(inputs["scanout"]["managed_fabric"], B.MANAGED_FABRIC)
        self.assertEqual(inputs["scanout"]["shared_fifo_resets"], B.SHARED_FIFO_RESETS)
        self.assertEqual(B.verify_reset_synchronizers(directory / "project")["sdc_clear_pins"], 4)
        self.assertIn("set_instance_parameter_value fes_scanout BUILD_ID 0x" + selected,
                      (directory / "project/integrate-mailbox.tcl").read_text())
        self.assertIn("set_global_assignment -name SEED 1\n", (directory / "project/golden_top.qsf").read_text())

    def reset_timing_fixture(self):
        # Timing-only fixture: normal preparation supplies the board/source
        # snapshot; the actual vendor SDC comes from a retained 26.3 compile.
        output, combined, hps, display = self.prepare(hps_first=True)
        directory = output / "combined/hps"
        inputs = json.loads((directory / "inputs.json").read_text())
        inputs["f2sdram_master_profile"] = "scanout-only"
        inputs["scanout"].update(build_identity_scheme="canonical-functional-record-v2",
                                 reset_timing=B.TIMED_RESET_RELEASE, managed_fabric=B.MANAGED_FABRIC)
        path = directory / "project/fes_mailbox/clocks.sdc"
        path.write_text(B.timed_scanout_sdc(path.read_text()))
        inputs["scanout"]["source_sha256"]["clocks.sdc"] = B.sha(path.read_bytes())
        (directory / "inputs.json").write_text(json.dumps(inputs))
        vendor = gzip.decompress((B.HERE.parents[2] /
            "tests/fixtures/de25_reset_controller.sdc.gz").read_bytes())
        for i in range(6):
            path = directory / f"project/generated-{i}/altera_reset_controller.sdc"
            path.parent.mkdir()
            path.write_bytes(vendor)
        return output, directory, hps

    def test_standard_board_keeps_the_existing_same_clock_reset_derivation(self):
        output, directory, hps = self.reset_timing_fixture()
        path = directory / "inputs.json"
        inputs = json.loads(path.read_text())
        inputs["scanout"]["build_identity_scheme"] = "standard-board-integration-source-profile"
        inputs["standard_zx81"] = {"scope": "standard-core-board-integration", "runtime_admission": "not-qualified", "expansion_socket": False}
        path.write_text(json.dumps(inputs))
        self.assertEqual(B.repair_generated_reset_timing(directory), B.verify_generated_reset_timing(directory))
        inputs["standard_zx81"]["runtime_admission"] = "qualified"
        with self.assertRaises(ValueError):
            B.timed_reset_release(inputs)

    def test_canonical_reset_repair_retains_vendor_inputs_and_checks_both_receipts(self):
        _, directory, _ = self.reset_timing_fixture()
        record = B.repair_generated_reset_timing(directory)
        self.assertEqual(record["timed_instances"], list(B.TIMED_RESET_INSTANCES))
        self.assertEqual(len(record["files"]), 6)
        self.assertEqual(B.verify_generated_reset_timing(directory), record)
        for name, row in record["files"].items():
            self.assertEqual(row["before_sha256"], B.RESET_SDC_SHA256)
            self.assertEqual(B.sha((directory / "reset-timing-originals" / name).read_bytes()), row["before_sha256"])
            self.assertNotEqual(row["before_sha256"], row["after_sha256"])
        for name in ("project/generated-0/altera_reset_controller.sdc",
                     "reset-timing-originals/generated-0/altera_reset_controller.sdc",
                     "project/fes_mailbox/clocks.sdc"):
            path = directory / name
            original = path.read_bytes()
            try:
                path.write_bytes(original + b"\n")
                with self.subTest(path=name), self.assertRaises(ValueError):
                    B.verify_generated_reset_timing(directory)
            finally:
                path.write_bytes(original)

    def test_fifo_release_constraints_reject_later_stages_and_broader_cuts(self):
        _, directory, _ = self.reset_timing_fixture()
        project = directory / "project"
        self.assertEqual(B.verify_reset_synchronizers(project)["fifo_peer_cdc_ingresses"], 2)
        path = project / "fes_mailbox/clocks.sdc"
        original = path.read_text()
        for before, after in (
                ("write_reset_sync|release_pipe[0]|d", "write_reset_sync|release_pipe[1]|d"),
                ("set_false_path -from $fifo_peer_source -to $fifo_peer_head",
                 "set_false_path -to $fifo_peer_head"),
                ("[get_collection_size $fifo_peer_source]!=1", "[get_collection_size $fifo_peer_source]!=2")):
            self.assertEqual(original.count(before), 1)
            path.write_text(original.replace(before, after, 1))
            with self.subTest(after=after), self.assertRaisesRegex(ValueError, "shared FIFO reset"):
                B.verify_reset_synchronizers(project)
        path.write_text(original)
        self.assertEqual(B.verify_reset_synchronizers(project)["fifo_peer_cdc_ingresses"], 2)

    def test_native_reset_repair_rejects_a_reintroduced_debug_reset(self):
        _, directory, _ = self.reset_timing_fixture()
        project = directory / "project"
        originals = list(project.glob("generated-*/altera_reset_controller.sdc"))
        self.assertEqual(len(originals), 6)
        for i, original in enumerate(originals):
            if i < 3:
                owner = project / ("hps_subsys", "peripheral_subsys", "qsys_top")[i]
                owner.mkdir(exist_ok=True)
                original.rename(owner / original.name)
            else:
                original.unlink()
        B.write_vendor_reset_timing(directory, no_debug=True)
        self.assertEqual(len(B.verify_vendor_reset_timing(directory, no_debug=True)["files"]), 3)
        foreign = project / "jtag_subsys"
        foreign.mkdir(exist_ok=True)
        (project / "hps_subsys/altera_reset_controller.sdc").rename(foreign / "altera_reset_controller.sdc")
        with self.assertRaisesRegex(ValueError, "three reviewed subsystems"):
            B.verify_vendor_reset_timing(directory, no_debug=True)

    def test_reset_repair_checks_explicit_extra_vendor_files(self):
        _, directory, _ = self.reset_timing_fixture()
        project = directory / "project"
        extra_name = "sidecar/altera_reset_controller.sdc"
        sidecar = project / extra_name
        sidecar.parent.mkdir()
        sidecar.write_bytes((project / "generated-0/altera_reset_controller.sdc").read_bytes())
        with self.assertRaisesRegex(ValueError, "six files"):
            B.reset_sdc_files(project)
        with self.assertRaisesRegex(ValueError, "explicit additional"):
            B.reset_sdc_files(project, extra_reset_sdcs=("other/" + sidecar.name,))
        record = B.repair_generated_reset_timing(directory, extra_reset_sdcs=(extra_name,))
        self.assertIn(extra_name, record["files"])
        self.assertEqual(record, B.verify_generated_reset_timing(directory, extra_reset_sdcs=(extra_name,)))
        sidecar.write_bytes(sidecar.read_bytes() + b"\n")
        with self.assertRaisesRegex(ValueError, "generated same-clock reset constraints changed"):
            B.verify_generated_reset_timing(directory, extra_reset_sdcs=(extra_name,))

    def test_reset_repair_rejects_unknown_vendor_files_inventory_links_and_profile(self):
        _, directory, _ = self.reset_timing_fixture()
        path = directory / "project/generated-0/altera_reset_controller.sdc"
        original = path.read_bytes()
        for raw in (original + b"\n", original.replace(b"set_false_path", b"set_max_delay", 1)):
            with self.assertRaisesRegex(ValueError, "reviewed Quartus 26.3"):
                B.timed_vendor_reset_sdc(raw)
        path.unlink()
        with self.assertRaisesRegex(ValueError, "six files"):
            B.reset_sdc_files(directory / "project")
        path.symlink_to(directory / "project/generated-1/altera_reset_controller.sdc")
        with self.assertRaisesRegex(ValueError, "six files"):
            B.reset_sdc_files(directory / "project")
        inputs = json.loads((directory / "inputs.json").read_text())
        for changed in (dict(inputs["scanout"], reset_timing="other"),
                        dict(inputs["scanout"], managed_fabric="other"),
                        dict(inputs["scanout"], managed_fabric=None),
                        dict(inputs["scanout"], build_identity_scheme="diagnostic-source-profile"),
                        dict(inputs["scanout"], hps_initialization="AFTER INIT_DONE")):
            with self.assertRaises(ValueError):
                B.timed_reset_release(dict(inputs, scanout=changed))

    @unittest.skipUnless(shutil.which("tclsh"), "Tcl interpreter is unavailable")
    def test_actual_sdc_guard_times_only_selected_receivers_and_preserves_other_cuts(self):
        raw = gzip.decompress((B.HERE.parents[2] /
            "tests/fixtures/de25_reset_controller.sdc.gz").read_bytes())
        others = ("soc_inst|rst_controller_001", "soc_inst|subsys_periph|fes_ctrl_cdc|fifo|read_reset_sync",
                  "soc_inst|subsys_debug|fpga_m|rst_controller")
        for selected in (B.TIMED_RESET_INSTANCES, B.TIMED_RESET_INSTANCES[:2]):
            changed = B.timed_vendor_reset_sdc(raw, timed_instances=selected).decode()
            conditions = re.findall(r"(?m)^if \{(\$(?:aclr|clrn)_counter > 0 && .+)\} \{$", changed)
            self.assertEqual(len(conditions), 2)
            script = ["proc get_current_instance {} {return $::scope}", "set aclr_counter 1", "set clrn_counter 1"]
            for condition in conditions:
                for scope in (*B.TIMED_RESET_INSTANCES, *others):
                    script += ["set scope {" + scope + "}", "if {" + condition + "} {puts cut} else {puts timed}"]
            result = subprocess.run([shutil.which("tclsh")], input="\n".join(script), text=True,
                                    capture_output=True, check=True, timeout=10)
            expected = ["timed" if scope in selected else "cut" for scope in (*B.TIMED_RESET_INSTANCES, *others)] * 2
            self.assertEqual(result.stdout.splitlines(), expected)
        for selected in ((), B.TIMED_RESET_INSTANCES[:1], (*B.TIMED_RESET_INSTANCES, "other")):
            with self.assertRaisesRegex(ValueError, "unreviewed.*receiver"):
                B.timed_vendor_reset_sdc(raw, timed_instances=selected)

    def test_compile_refuses_regenerated_reset_cuts_before_linux_conversion(self):
        output, directory, hps = self.reset_timing_fixture()
        B.repair_generated_reset_timing(directory)
        def compile_then_restore(*args):
            path = directory / "project/generated-0/altera_reset_controller.sdc"
            path.write_bytes((directory / "reset-timing-originals/generated-0/altera_reset_controller.sdc").read_bytes())
            return directory / "not-reached.sof"
        generation = {"scanout": {"managed_fabric": {"fixture": True},
                                  "shared_fifo_resets": {"fixture": True}}}
        (directory / "generation.json").write_text(json.dumps(generation))
        with mock.patch.object(hps, "compile_project", side_effect=compile_then_restore), \
             mock.patch.object(B, "shared_reset_helper") as sharing, \
             mock.patch.object(B, "verify_managed_fabric", return_value={"fixture": True}), \
             mock.patch.object(hps, "linux_configuration_artifacts") as convert:
            sharing.return_value.verify.return_value = {"fixture": True}
            with self.assertRaisesRegex(ValueError, "same-clock reset constraints changed"):
                B.compile_project(output, hps, None, None)
        convert.assert_not_called()

    def test_managed_graph_changes_stop_before_compile_or_linux_conversion(self):
        output, directory, hps = self.reset_timing_fixture()
        reset = B.repair_generated_reset_timing(directory)
        generation = {"scanout": {"managed_fabric": {"fixture": True}, "reset_timing": reset,
                                  "shared_fifo_resets": {"fixture": True}}}
        (directory / "generation.json").write_text(json.dumps(generation))
        for stage, values, compile_calls in (("before", [{"changed": True}], 0),
                                            ("after", [{"fixture": True}, {"changed": True}], 1)):
            with self.subTest(stage=stage), \
                 mock.patch.object(B, "shared_reset_helper") as sharing, \
                 mock.patch.object(B, "verify_managed_fabric", side_effect=values), \
                 mock.patch.object(hps, "compile_project", return_value=directory / "candidate.sof") as compile, \
                 mock.patch.object(hps, "linux_configuration_artifacts") as convert:
                sharing.return_value.verify.return_value = {"fixture": True}
                with self.assertRaisesRegex(ValueError, "managed fabric differs"):
                    B.compile_project(output, hps, None, None)
                self.assertEqual(compile.call_count, compile_calls)
                convert.assert_not_called()

    def test_captured_shared_reset_helper_is_checked_before_execution(self):
        _, directory, _ = self.reset_timing_fixture()
        inputs = json.loads((directory / "inputs.json").read_text())
        inputs["scanout"]["shared_fifo_resets"] = B.SHARED_FIFO_RESETS
        (directory / "inputs.json").write_text(json.dumps(inputs))
        path = directory / "project/fes_mailbox/shared_resets.py"
        path.write_bytes(path.read_bytes() + b"\nraise RuntimeError('must not execute altered helper')\n")
        with mock.patch.object(B, "load") as load:
            with self.assertRaisesRegex(ValueError, "differs from captured source"):
                B.shared_reset_helper(directory)
        load.assert_not_called()

    def test_captured_managed_verifier_is_checked_before_execution(self):
        _, directory, hps = self.reset_timing_fixture()
        path = directory / "project/fes_mailbox/linux_dma.py"
        path.write_bytes(path.read_bytes() + b"\nraise RuntimeError('must not execute altered verifier')\n")
        with mock.patch.object(B, "load") as load:
            with self.assertRaisesRegex(ValueError, "differs from captured source"):
                B.verify_managed_fabric(directory, hps)
            load.assert_not_called()

    def test_retained_hdmi_derivation_and_input_binding_fail_closed(self):
        output, _, hps, _ = self.prepare()
        project = output / "combined/hps/project"
        inputs = json.loads((project.parent / "inputs.json").read_text())
        checked = B.verify_hdmi_inputs(project, inputs, hps)
        self.assertEqual(checked["input_clock_hz"], 50000000)
        self.assertEqual(checked["input_stages"], 2)
        self.assertEqual(checked["acknowledge_samples_redirected"], ["ACK1", "ACK2", "ACK3"])
        self.assertTrue((output / "hdmi-vendor-inputs/I2C_Controller.v").is_file())
        self.assertFalse((project / "fes_combined/I2C_Controller.v").exists())
        qsf = (project / "golden_top.qsf").read_text()
        self.assertIn("VERILOG_FILE fes_mailbox/fes_de25_scanout_i2c_controller.v", qsf)
        board = project / "fes_mailbox/fes_de25_scanout_board.v"
        original = board.read_text()
        for before, after in ((".I2C_SDAT_IN(hdmi_sda_sync[1])", ".I2C_SDAT_IN(HDMI_I2C_SDA)"),
                (".HDMI_TX_INT(hdmi_int_sync[1])", ".HDMI_TX_INT(HDMI_TX_INT)"),
                ("always @(posedge CLOCK0_50 or negedge config_reset_n) begin", "always @(posedge system_clk or negedge config_reset_n) begin")):
            board.write_text(original.replace(before, after, 1))
            with self.subTest(after=after), self.assertRaises(ValueError):
                B.verify_hdmi_inputs(project, inputs, hps)
        board.write_text(original)
        controller = project / "fes_mailbox/fes_de25_scanout_i2c_controller.v"
        controller.write_bytes(controller.read_bytes() + b"\n")
        with self.assertRaisesRegex(ValueError, "derived source changed"):
            B.verify_hdmi_inputs(project, inputs, hps)

    def test_hdmi_derivation_refuses_unknown_raw_reads_and_incomplete_handshake(self):
        output, _, _, _ = self.prepare()
        helper = B.load(B.HERE / "hdmi_inputs.py", "hdmi_input_test")
        raw = output / "hdmi-vendor-inputs"
        config = (raw / "I2C_HDMI_Config.v").read_bytes()
        controller = (raw / "I2C_Controller.v").read_bytes()
        for changed in (controller + b"wire extra = I2C_SDAT;\n",
                        controller.replace(b"ACK2=I2C_SDAT;", b"ACK2=1'b0;"),
                        controller + b"always @(*) ACK1=I2C_SDAT;\n"):
            with self.subTest(changed=changed[-40:]), self.assertRaises(ValueError):
                helper.derive(config, changed)
        with self.assertRaises(ValueError):
            helper.derive(config.replace(b"mSetup_ST <= 1;", b"mSetup_ST <= 2;"), controller)

    def test_hdmi_clear_first_is_one_exact_permutation_with_strict_mutations(self):
        output,_,_,_=self.prepare()
        helper=B.load(B.HERE / "hdmi_inputs.py", "clear_first_test")
        raw=(output / "hdmi-vendor-inputs/I2C_HDMI_Config.v").read_text()
        rows=lambda text:[v.lower() for _,v in sorted(re.findall(r"(?m)^\s*(\d+)\s*:\s*LUT_DATA\s*<=\s*16'h([0-9a-fA-F]{4})",text),key=lambda x:int(x[0]))]
        original=rows(raw);ordered=rows(helper.clear_first(raw))
        self.assertEqual(ordered,[original[15],*original[:15],*original[16:]])
        self.assertEqual(sorted(original),sorted(ordered))
        for changed in [raw.replace("16'h4110","16'h4150"),raw.replace("16'h96f6","16'h96f7"),raw+"\n33: LUT_DATA <= 16'h0000;\n"]:
            with self.subTest(change=changed[-40:]),self.assertRaises(ValueError):helper.clear_first(changed)

    def test_package_identity_rejects_wrong_profile_dirty_source_zero_and_invalid_ids(self):
        for revision, linux_dma, value in ((None, True, "a" * 32), ("b" * 40, False, "a" * 32),
                ("b" * 40, True, "0" * 32), ("b" * 40, True, "A" * 32),
                ("b" * 40, True, "a" * 31), ("b" * 40, True, 1)):
            with self.subTest(revision=revision, linux_dma=linux_dma, value=value), self.assertRaises(ValueError):
                self.prepare(revision, hps_first=True, linux_dma=linux_dma, package_build_id=value)

    def test_build_identity_binds_actual_sources_and_profile(self):
        output, _, _, _ = self.prepare("a" * 40, hps_first=True)
        directory = output / "combined/hps"
        inputs = json.loads((directory / "inputs.json").read_text())
        selected = inputs["scanout"]["build_id"]
        self.assertRegex(selected, r"^[0-9a-f]{32}$")
        self.assertIn("set_instance_parameter_value fes_scanout BUILD_ID 0x" + selected,
                      (directory / "project/integrate-mailbox.tcl").read_text())
        self.assertEqual(selected, B.build_identity(dict(reversed(list(self.sources.items()))), True, False))
        self.assertNotEqual(selected, B.build_identity(self.sources, True, True))
        changed = dict(self.sources)
        changed[B.BOARD + "scanout/fes_de25_scanout.v"] += b"\n"
        self.assertNotEqual(selected, B.build_identity(changed, True, False))

    def test_generated_build_identity_refuses_zero_mismatch_and_overflow(self):
        endpoint = ET.Element("module")
        value = ET.SubElement(ET.SubElement(endpoint, "parameter", {"name": "BUILD_ID"}), "value")
        expected = "0123456789abcdeffedcba9876543210"
        for actual in ("0x" + expected, "128'h" + expected, str(int(expected, 16))):
            value.text = actual
            self.assertEqual(B.endpoint_build_identity(self.root, endpoint, None, expected)["build_id"], expected)
        for actual in ("0", "0x1", str(1 << 128), "unknown"):
            value.text = actual
            with self.subTest(actual=actual), self.assertRaises(ValueError):
                B.endpoint_build_identity(self.root, endpoint, None, expected)

    def test_visibility_cdc_cut_targets_only_the_registered_request_to_the_first_d_pin(self):
        sdc = self.sources[B.BOARD + "scanout/clocks.sdc"].decode()
        self.assertIn("set scanout_visible_source [get_registers {fes_video_inst|visible_request}]", sdc)
        self.assertIn(
            "set scanout_visible_head [get_pins -compatibility_mode -nocase -nowarn "
            "{fes_video_inst|visible_sync[0]|d}]", sdc)
        self.assertIn("if {[get_collection_size $scanout_visible_source] != 1 || "
                      "[get_collection_size $scanout_visible_head] != 1}", sdc)
        self.assertIn("set_false_path -from $scanout_visible_source -to $scanout_visible_head", sdc)
        self.assertNotIn("set_false_path -to $scanout_visible_head", sdc)
        self.assertNotIn("set_clock_groups", sdc)

    def test_hdmi_data_and_de_use_retained_visibility_with_lock_assertion(self):
        output, _, _, _ = self.prepare()
        result = B.verify_reset_synchronizers(output / "combined/hps/project")
        self.assertEqual(result["visibility_protocol"], "retained-fault-token-v1")
        self.assertEqual(result["retained_cdc_ingresses"], 8)
        self.assertEqual(result["fault_latency_system_edges"], 3)
        self.assertEqual(result["readiness_loss_pixel_edges"], 3)

    def test_actual_preparation_replaces_pattern_with_response_preserving_real_scanout(self):
        output, _, hps, _ = self.prepare()
        project = output / "combined/hps/project"
        inputs = json.loads((project.parent / "inputs.json").read_text())
        qsf = (project / "golden_top.qsf").read_text()
        top = (project / "golden_top.v").read_text()
        self.assertNotIn("fes_menu_pattern_memory", qsf)
        self.assertNotIn("fes_de25_combined_video", top)
        self.assertFalse((project / "fes_combined/video.v").exists())
        self.assertFalse((project / "fes_combined/fes_menu_pattern_memory.v").exists())
        self.assertIn("fes_de25_scanout_board fes_video_inst", top)
        self.assertIn(".h2f_warm_reset_handshake_reset_ack         (1'b1)", top)
        self.assertIn(".fes_scanout_pixel_clk_clk (scanout_pixel_clk)", top)
        script = (project / "integrate-mailbox.tcl").read_text()
        self.assertIn("add_instance fes_scanout_pixel_clock altera_clock_bridge 19.2.0", script)
        self.assertIn("add_connection fes_scanout_pixel_clock.out_clk subsys_periph.fes_scanout_pixel_clk", script)
        self.assertIn("fes_scanout_pixel_clk EXPORT_OF fes_scanout_pixel_clock.in_clk", script)
        self.assertTrue(inputs["combined_display"]["ddr_scanout"])
        self.assertFalse(inputs["scanout"]["default_enabled"])
        self.assertNotIn("reviewed_video_derivation", inputs["combined_display"])
        # Preserve the original HPS producer files and its receipt: the new
        # producer must not overwrite fes_mailbox/build.py or integrate.tcl.
        for name, value in inputs["source_sha256"].items():
            self.assertEqual(hps.digest(project / "fes_mailbox" / name), value)
        for name, value in inputs["scanout"]["source_sha256"].items():
            self.assertEqual(hps.digest(project / "fes_mailbox" / name), value)
        self.assertIn("scanout_build.py", inputs["scanout"]["source_sha256"])
        self.assertEqual((project / self.fixture.hps.HPS).read_bytes(), self.fixture.files[self.fixture.hps.HPS])
        self.assertEqual((project / self.fixture.hps.EMIF).read_bytes(), self.fixture.files[self.fixture.hps.EMIF])
        self.assertEqual((project / self.fixture.hps.BOOT).read_bytes(), self.fixture.files[self.fixture.hps.BOOT])

    def test_guard_sits_before_pixel_crossing_on_independent_system_clock_and_reset(self):
        output, _, _, _ = self.prepare()
        project = output / "combined/hps/project"
        script = (project / "integrate-mailbox.tcl").read_text()
        self.assertIn("add_connection pb_cpu_0.m0 fes_scanout_guard.avs", script)
        self.assertIn("add_connection fes_scanout_guard.avm fes_ctrl_cdc.s0", script)
        self.assertIn("add_connection periph_clk.out_clk fes_scanout_guard.clk", script)
        self.assertIn("add_connection periph_rst_in.out_reset fes_scanout_guard.reset", script)
        self.assertNotIn("add_connection fes_scanout_system_reset.out_reset fes_scanout_guard.reset", script)
        self.assertNotIn("add_connection pb_cpu_0.m0 fes_ctrl_cdc.s0", script)
        self.assertEqual((project / "fes_mailbox/fes_de25_scanout_guard.v").read_bytes(),
                         self.sources[B.BOARD + "scanout/fes_de25_scanout_guard.v"])

    def test_linux_dma_preparation_captures_exclusive_profile_and_renders_real_removal(self):
        original_load = B.load
        def load(path, name):
            module = original_load(path, name)
            if name == "scanout_retained_linux_dma":
                # The upstream fixture has a placeholder custom-IP description;
                # conversion has its own parser tests. Exercise the real retained
                # isolation derivation and caller profile/receipt wiring here.
                module.configure = mock.Mock(return_value=("# fixture port configuration\n",
                    {"master_ownership": "scanout-only"}, {}))
            return module
        with mock.patch.object(B, "load", side_effect=load):
            output, _, _, _ = self.prepare(hps_first=True, linux_dma=True)
        project = output / "combined/hps/project"
        script = (project / "integrate-mailbox.tcl").read_text()
        self.assertNotIn("fes_ddr_probe", script)
        self.assertNotIn("fes_probe_mem", script)
        self.assertIn("remove_instance ext_hps_f2sdram_master", script)
        self.assertIn("subsys_periph.fes_scanout_mem subsys_hps.f2sdram_adapter_axi4_sub", script)
        inputs = json.loads((project.parent / "inputs.json").read_text())
        self.assertEqual(inputs["f2sdram_master_profile"], "scanout-only")
        self.assertEqual(inputs["scanout"]["linux_dma"]["master_ownership"], "scanout-only")
        self.assertIn("removed", inputs["combined_display"]["debug_paths"])

    def test_source_snapshot_survives_later_working_source_mutation(self):
        revision = "a" * 40
        output, _, _, _ = self.prepare(revision)
        key = B.BOARD + "scanout/fes_de25_scanout.v"
        original = self.sources[key]
        self.sources[key] = b"unselected edit"
        project = output / "combined/hps/project"
        self.assertEqual((project / "fes_mailbox/fes_de25_scanout.v").read_bytes(), original)
        self.assertEqual((output / "functional-source" / key).read_bytes(), original)
        inputs = json.loads((project.parent / "inputs.json").read_text())
        self.assertEqual(inputs["fes_revision"], revision)
        self.assertNotIn("base_revision", inputs)
        self.assertEqual(inputs["functional_snapshot_sha256"][key], B.sha(original))

    def test_rendered_register_offset_comes_from_selected_generated_definition(self):
        key = B.BOARD + "scanout/generated/fes_de25_scanout.vh"
        self.sources[key] = self.sources[key].replace(b"PERIPHERAL_OFFSET 32'h00010200", b"PERIPHERAL_OFFSET 32'h00010300")
        output, _, _, _ = self.prepare()
        project = output / "combined/hps/project"
        script = (project / "integrate-mailbox.tcl").read_text()
        self.assertIn("pb_cpu_0.m0/fes_scanout_guard.avs baseAddress 0x10300", script)
        self.assertNotIn("@SCANOUT_BASE@", script)
        self.assertIn("subsys_periph.fes_scanout_mem/subsys_hps.f2sdram_adapter_axi4_sub baseAddress 0x0", script)
        self.assertEqual(json.loads((project.parent / "inputs.json").read_text())["scanout"]["peripheral_offset"], 0x10300)

    def test_generation_marks_actual_scanout_and_requires_handoff_validation(self):
        output, combined, hps, display = self.prepare()
        path = output / "combined/hps/generation.json"
        def upstream(*args):
            path.write_text(json.dumps({"combined_display": {"ddr_scanout": False}}))
        with mock.patch.object(combined, "generate", side_effect=upstream), mock.patch.object(B, "verify_handoff", return_value={"ddr_scanout": True}) as verify:
            B.generate(output, combined, hps, display, None, "test")
            self.assertEqual(verify.call_count, 1)
        self.assertTrue(json.loads(path.read_text())["combined_display"]["ddr_scanout"])
        with mock.patch.object(combined, "generate", side_effect=upstream), mock.patch.object(B, "verify_handoff", side_effect=ValueError("bad actual bridge")):
            with self.assertRaisesRegex(ValueError, "bad actual bridge"):
                B.generate(output, combined, hps, display, None, "test")

    def test_top_reset_source_feeds_both_domain_synchronizers_without_changing_board_port(self):
        output, _, _, _ = self.prepare()
        project = output / "combined/hps/project"
        script = (project / "integrate-mailbox.tcl").read_text()
        self.assertIn("add_instance fes_scanout_top_reset altera_reset_bridge 19.2.0", script)
        self.assertIn("add_connection fes_scanout_top_reset.out_reset subsys_periph.fes_scanout_pixel_reset", script)
        self.assertIn("add_connection fes_scanout_top_reset.out_reset subsys_periph.fes_scanout_system_reset", script)
        self.assertIn("add_connection fes_scanout_pixel_clock.out_clk subsys_periph.fes_scanout_pixel_clk", script)
        self.assertIn("fes_scanout_reset EXPORT_OF fes_scanout_top_reset.in_reset", script)
        self.assertNotIn("fes_scanout_reset EXPORT_OF subsys_periph.fes_scanout_reset", script)
        self.assertNotIn("add_connection rst_in.out_reset subsys_periph.fes_scanout_pixel_reset", script)
        self.assertIn(".fes_scanout_reset_reset_n (scanout_reset_n)", (project / "golden_top.v").read_text())
        integrate = (project / "fes_mailbox/scanout_integrate.tcl").read_text()
        self.assertIn("fes_scanout_pixel_reset fes_pixel_clk.out_clk deassert", integrate)
        self.assertIn("fes_scanout_system_reset periph_clk.out_clk deassert", integrate)
        self.assertIn("add_connection fes_scanout_system_reset.out_reset $instance.s0_reset", integrate)
        self.assertIn("add_connection fes_scanout_pixel_reset.out_reset $instance.m0_reset", integrate)
        self.assertIn('if {[string compare $instance "fes_ctrl_cdc"] == 0}', integrate)
        self.assertEqual(B.verify_reset_synchronizers(project)["sdc_clear_pins"], 6)

    def test_generation_reset_guard_rejects_changed_protocol_or_broadened_cuts(self):
        output, _, _, _ = self.prepare()
        project = output / "combined/hps/project"
        board = project / "fes_mailbox/fes_de25_scanout_board.v"
        sdc = project / "fes_mailbox/clocks.sdc"
        original_board, original_sdc = board.read_text(), sdc.read_text()
        board_mutations = (
            ("if (!pending)", "if (1'b1)", "retained fault token"),
            ("if (!first_lock_seen) system_ack", "if (1'b1) system_ack", "retained fault token"),
            ("assign scanout_reset_n = first_lock_seen;", "assign scanout_reset_n = first_lock_seen && pixel_locked;", "retained fault token"),
            ("always @(posedge pixel_clk) begin\n        qualified_sync", "always @(posedge pixel_clk or negedge config_reset_n) begin\n        qualified_sync", "ordinary pixel data"),
            ("HDMI_TX_DE <= video_active && visible_line && video_de;", "HDMI_TX_DE <= visible_request && video_active && visible_line && video_de;", "pin blanking"),
            ("assign display_ready = hdmi_active;", "assign display_ready = video_active;", "retained fault token"),
            ("HDMI_TX_HS <= visible_line && video_hs;", "HDMI_TX_HS <= video_hs;", "pin blanking"),
            ("qualified_sync[0], config_reset_n", "qualified_sync[0], 1'b1", "data connection"),
        )
        for before, after, error in board_mutations:
            self.assertEqual(original_board.count(before), 1, before)
            board.write_text(original_board.replace(before, after, 1))
            with self.subTest(before=before), self.assertRaisesRegex(ValueError, error):
                B.verify_reset_synchronizers(project)
        board.write_text(original_board)
        sdc_mutations = (
            ("{fes_video_inst|config_reset|sync_regs[1]} qualified_sync", "{fes_video_inst|config_reset|sync_regs[0]} qualified_sync", "exactly eight"),
            ("{fes_video_inst|monitor_ready_source} monitor_ready_sync", "{fes_video_inst|fault} monitor_ready_sync", "exactly eight"),
            ("set retained_head [get_pins -compatibility_mode -nocase -nowarn [format {fes_video_inst|%s[0]|d} $head]]", "set retained_head [get_pins -compatibility_mode -nocase -nowarn [format {fes_video_inst|%s[1]|d} $head]]", "unique source/stage0 D"),
            ("$retained_source] != 1", "$retained_source] != 2", "unique source/stage0 D"),
            ("set_false_path -from $retained_source -to $retained_head", "set_false_path -to $retained_head", "cut only reviewed ingress"),
            ("fes_video_inst|hdmi_ready_sync[0]|d", "fes_video_inst|hdmi_ready_sync[1]|d", "ready source to stage0 D"),
            ("$scanout_clear_count != 6", "$scanout_clear_count != 8", "clear-pin cardinality"),
            ("fes_video_inst|config_reset|sync_regs*|aclr", "fes_video_inst|config_reset|sync_regs*|aclr fes_video_inst|video_active|aclr", "clear targets changed"),
            ("rst_controller_002|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain[1]|clrn", "rst_controller_002|missing|clrn", "clear targets changed"),
        )
        for before, after, error in sdc_mutations:
            self.assertEqual(original_sdc.count(before), 1, before)
            sdc.write_text(original_sdc.replace(before, after, 1))
            with self.subTest(before=before), self.assertRaisesRegex(ValueError, error):
                B.verify_reset_synchronizers(project)
        for extra in ("set_false_path -to [get_registers *]", "set_clock_groups -asynchronous -group [all_clocks]"):
            sdc.write_text(original_sdc + "\n" + extra + "\n")
            with self.subTest(extra=extra), self.assertRaisesRegex(ValueError, "cut only reviewed ingress"):
                B.verify_reset_synchronizers(project)
        sdc.write_text(original_sdc)

    def test_sdc_targets_only_existing_configuration_and_bridge_reset_heads(self):
        output, _, _, _ = self.prepare()
        project = output / "combined/hps/project"
        self.assertEqual(B.verify_reset_synchronizers(project)["sdc_clear_pins"], 6)
        sdc = (project / "fes_mailbox/clocks.sdc").read_text()
        self.assertNotIn("visible_release|", sdc)
        self.assertNotIn("lock_qualifier|", sdc)
        self.assertNotIn("altera_reset_synchronizer_int_chain*|", sdc)
        self.assertIn("if {[get_collection_size $scanout_visible_clear] != 0}", sdc)
        self.assertNotIn("set_false_path -to $scanout_visible_clear", sdc)

    def test_clock_fault_ingress_has_quartus_native_identification(self):
        rtl = (B.HERE / "fes_de25_scanout.v").read_text()
        self.assertIn('altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED"', rtl)
        self.assertIn("reg clock_fault_meta;", rtl)
        self.assertIn("clock_fault_meta <= clock_fault;", rtl)
        self.assertIn("clock_fault_sync <= clock_fault_meta;", rtl)
        self.assertIn("clock_fault_meta|d", (B.HERE / "clocks.sdc").read_text())

    def test_postcompile_pll_mutation_is_rejected_with_failed_receipt_retained(self):
        output, _, hps, display = self.prepare()
        directory = output / "combined/hps"
        (directory / "generation.json").write_text("{}\n")
        pll = directory / "project/fes_combined/sys_pll.ip"
        pll.write_bytes(pll.read_bytes().replace(b">74.25<", b">73.0<"))
        def compile_stub(*args):
            (directory / "build.json").write_text("{}\n")
            return directory / "project/output_files/golden_top.sof"
        with mock.patch.object(hps, "compile_project", side_effect=compile_stub):
            with self.assertRaisesRegex(ValueError, "changed pixel PLL"):
                B.compile_project(output, hps, display, None)
        self.assertFalse(json.loads((directory / "build.json").read_text())["post_compile_pixel_pll_parameters_unchanged"])

    def test_hps_first_is_captured_without_changing_loader_or_dma_admission(self):
        output, _, hps, _ = self.prepare("a" * 40, hps_first=True)
        directory = output / "combined/hps"
        inputs = json.loads((directory / "inputs.json").read_text())
        qsf = (directory / "project/golden_top.qsf").read_text()
        self.assertEqual(qsf.count('set_global_assignment -name HPS_INITIALIZATION "HPS FIRST"'), 1)
        self.assertEqual(inputs["scanout"]["hps_initialization"], "HPS FIRST")
        self.assertFalse(inputs["scanout"]["default_enabled"])
        self.assertIn("not-qualified", inputs["scanout"]["dma_admission"])
        self.assertFalse((directory / "linux-programming.json").exists())
        with self.assertRaisesRegex(ValueError, "must be boolean"):
            B.prepare(self.fixture.archive, self.root / "invalid", hps_first=1)
        self.assertFalse((self.root / "invalid").exists())

    def test_hps_first_compile_binds_linux_phases_without_programming(self):
        output, _, hps, display = self.prepare("a" * 40, hps_first=True)
        directory = output / "combined/hps"
        project = directory / "project"
        (directory / "generation.json").write_text("{}\n")
        artifact = project / "output_files/golden_top.sof"
        artifact.parent.mkdir()
        artifact.write_bytes(b"synthetic-not-a-bitstream")
        def compile_stub(*args):
            (directory / "build.json").write_text("{}\n")
            return artifact
        calls = []
        def convert(argv, cwd, log):
            self.assertEqual(Path(argv[0]).name, "quartus_pfg")
            self.assertEqual(cwd, project)
            calls.append(list(map(str, argv)))
            if len(calls) == 1:
                Path(argv[3]).write_bytes(b"synthetic-complete")
            else:
                (directory / "linux-boot.hps.jic").write_bytes(b"synthetic-boot")
                (directory / "linux-boot.core.rbf").write_bytes(b"synthetic-core")
        with mock.patch.object(hps, "compile_project", side_effect=compile_stub), \
             mock.patch.object(hps, "run_logged", side_effect=convert):
            self.assertEqual(B.compile_project(output, hps, display, Path("/tools/quartus_sh")), artifact)
        receipt = json.loads((directory / "linux-programming.json").read_text())
        self.assertEqual(len(calls), 2)
        self.assertEqual(receipt["fes_revision"], "a" * 40)
        self.assertEqual(receipt["hps_initialization"], "HPS FIRST")
        self.assertEqual(len(receipt["scanout_source_sha256"]), 64)
        self.assertEqual(receipt["inputs_sha256"], hps.digest(directory / "inputs.json"))
        self.assertEqual(receipt["generation_sha256"], hps.digest(directory / "generation.json"))
        self.assertEqual(receipt["f2sdram_master_profile"], "diagnostic")
        self.assertIsNone(receipt["linux_dma"])
        self.assertEqual(receipt["hardware_programming"], "not-performed")
        self.assertFalse(receipt["production_admission"])
        for name, item in receipt["artifacts"].items():
            self.assertEqual(item["sha256"], hps.digest(directory / name))

    def reset_fixture(self, parameters=None, output_edges=None, output_role="reset_n"):
        expected = {"ACTIVE_LOW_RESET": "1", "SYNCHRONOUS_EDGES": "none", "NUM_RESET_OUTPUTS": "1", "USE_RESET_REQUEST": "0"}
        expected.update(parameters or {})
        if output_edges is None:
            output_edges = expected["SYNCHRONOUS_EDGES"].upper()
        source = self.root / "child/ip/reset.ip"
        source.parent.mkdir(parents=True, exist_ok=True)
        source.write_bytes(self.fixture.hps.component_xml(tuple(expected.items())))
        module = ET.Element("module", {"path": "reset", "kind": "altera_reset_bridge", "version": "19.2.0"})
        for name, value in (("logicalView", "ip/reset.ip"), ("componentDefinition", "<componentDefinition><boundary><interfaces>" +
            ''.join(f'<interface><name>{name}</name><ports><port><role>{role}</role><direction>{direction}</direction><width>1</width></port></ports>'
                    f'<parameters><parameterValueMap><entry><key>synchronousEdges</key><value>{edges}</value></entry></parameterValueMap></parameters></interface>'
                    for name, direction, role, edges in (("in_reset", "Input", "reset_n", expected["SYNCHRONOUS_EDGES"].upper()),
                                                        ("out_reset", "Output", output_role, output_edges))) +
            "</interfaces></boundary></componentDefinition>")):
            ET.SubElement(ET.SubElement(module, "parameter", {"name": name}), "value").text = value
        return module

    def test_actual_logical_view_parameters_and_derived_reset_polarity_edges_are_guarded(self):
        hps = self.fixture.hps.BUILD
        self.assertEqual(B.verify_reset_bridge(self.root, self.reset_fixture(), hps)["parameters"]["ACTIVE_LOW_RESET"], "1")
        deassert = self.reset_fixture({"SYNCHRONOUS_EDGES": "deassert"}, output_edges="DEASSERT")
        self.assertEqual(B.verify_reset_bridge(self.root, deassert, hps, "DEASSERT")["parameters"]["SYNCHRONOUS_EDGES"], "deassert")
        for name, value in (("ACTIVE_LOW_RESET", "0"), ("SYNCHRONOUS_EDGES", "deassert"),
                            ("NUM_RESET_OUTPUTS", "2"), ("USE_RESET_REQUEST", "1")):
            with self.subTest(name=name), self.assertRaisesRegex(ValueError, "parameters differ"):
                B.verify_reset_bridge(self.root, self.reset_fixture({name: value}), hps)
        with self.assertRaisesRegex(ValueError, "synchronization differs"):
            B.verify_reset_bridge(self.root, self.reset_fixture(output_edges="DEASSERT"), hps)
        with self.assertRaisesRegex(ValueError, "synchronization differs"):
            B.verify_reset_bridge(self.root, self.reset_fixture({"SYNCHRONOUS_EDGES": "deassert"}, output_edges="NONE"), hps, "DEASSERT")
        with self.assertRaisesRegex(ValueError, "polarity differs"):
            B.verify_reset_bridge(self.root, self.reset_fixture(output_role="reset"), hps)
        module = self.reset_fixture()
        module.set("version", "19.1.0")
        with self.assertRaisesRegex(ValueError, "version/kind"):
            B.verify_reset_bridge(self.root, module, hps)

    def test_logical_view_resolution_rejects_duplicate_files_and_escaped_paths(self):
        module = self.reset_fixture()
        duplicate = self.root / "other/ip/reset.ip"
        duplicate.parent.mkdir(parents=True)
        duplicate.write_bytes((self.root / "child/ip/reset.ip").read_bytes())
        with self.assertRaisesRegex(ValueError, "missing or ambiguous"):
            B.referenced_parameters(self.root, module, self.fixture.hps.BUILD)
        module.find("parameter[@name='logicalView']/value").text = "../reset.ip"
        with self.assertRaisesRegex(ValueError, "invalid generated"):
            B.referenced_parameters(self.root, module, self.fixture.hps.BUILD)

    def test_generated_crossing_capacities_match_integration_and_refuse_old_window(self):
        # Execute the actual integration Tcl, then feed its selected values
        # through real IP-XACT parsing and the generated-project verifier.
        script = '''
foreach command {add_instance add_connection add_interface set_interface_property set_connection_parameter_value} {
    proc $command {args} {}
}
proc set_instance_parameter_value {instance name value} {
    if {$instance in {fes_ctrl_cdc fes_mem_cdc}} {
        puts "$instance $name $value"
    }
}
'''
        result = subprocess.run(["tclsh"], input=script + (B.HERE / "integrate.tcl").read_text(),
                                text=True, capture_output=True, check=True, timeout=10)
        parameters = {"fes_ctrl_cdc": {}, "fes_mem_cdc": {}}
        for line in result.stdout.splitlines():
            instance, key, value = line.split()
            parameters[instance][key] = value
        self.assertEqual(parameters["fes_ctrl_cdc"]["MAX_BURST_SIZE"], "1")
        self.assertEqual(parameters["fes_ctrl_cdc"]["RESPONSE_FIFO_DEPTH"], "4")
        self.assertEqual(parameters["fes_mem_cdc"]["MAX_BURST_SIZE"], "64")
        self.assertEqual(parameters["fes_mem_cdc"]["RESPONSE_FIFO_DEPTH"], "512")
        self.assertTrue(all(p["COMMAND_FIFO_DEPTH"] == "4" for p in parameters.values()))
        modules = {}
        for name, values in parameters.items():
            path = self.root / (name + ".ip")
            path.write_bytes(self.fixture.hps.component_xml(tuple(values.items())))
            module = ET.Element("module", {"kind": "mm_ccb", "version": "19.4.1"})
            ET.SubElement(ET.SubElement(module, "parameter", {"name": "logicalView"}), "value").text = path.name
            modules["subsys_periph." + name] = module
        checked = B.verify_clock_crossings(self.root, modules, self.fixture.hps.BUILD)
        self.assertEqual(checked["fes_mem_cdc"]["parameters"],
                         {key: value for key, value in parameters["fes_mem_cdc"].items() if key != "ADDRESS_UNITS"})
        memory = self.root / "fes_mem_cdc.ip"
        for key, value in (("MAX_BURST_SIZE", "16"), ("RESPONSE_FIFO_DEPTH", "256"),
                           ("COMMAND_FIFO_DEPTH", "16"), ("ENABLE_RESPONSE", "0")):
            changed = parameters["fes_mem_cdc"] | {key: value}
            memory.write_bytes(self.fixture.hps.component_xml(tuple(changed.items())))
            with self.subTest(key=key), self.assertRaisesRegex(ValueError, "parameters differ: fes_mem_cdc"):
                B.verify_clock_crossings(self.root, modules, self.fixture.hps.BUILD)

    def test_interconnect_memory_port_requires_full_seven_bit_burstcount(self):
        helper = B.load(B.HERE / "interconnect_sim.py", "scanout_interconnect_port_tests")
        master = {"address": "[31:0]", "burstcount": "[6:0]", "read": "", "byteenable": "[15:0]",
                  "waitrequest": "", "readdata": "[127:0]", "readdatavalid": "", "response": "[1:0]"}
        # The memory port is checked before unrelated control/AXI ports.
        def peripheral(width):
            ports = [f'{"input" if name in {"waitrequest", "readdata", "readdatavalid", "response"} else "output"} wire '
                     f'{width if name == "burstcount" else size} fes_scanout_mem_{name}'
                     for name, size in master.items()]
            return "module peripheral_subsys (\n" + ",\n".join(ports) + "\n);\nendmodule\n"
        for width in ("[4:0]", "[5:0]"):
            with self.subTest(width=width), self.assertRaisesRegex(ValueError, "scanout memory port mismatch: burstcount"):
                helper.wrapper(peripheral(width), "module memory (\ninput wire unused\n);\nendmodule\n", "memory")
        with self.assertRaisesRegex(ValueError, "control port mismatch"):
            helper.wrapper(peripheral("[6:0]"), "module memory (\ninput wire unused\n);\nendmodule\n", "memory")

    def test_interconnect_requires_generated_standalone_raster_selection(self):
        helper = B.load(B.HERE / "interconnect_sim.py", "scanout_interconnect_endpoint_tests")
        selected = "fes_de25_scanout #(\n .BUILD_ID(BUILD_ID),\n .EXTERNAL_RASTER(0),\n .COMPLETE_FRAME_ACK(0)\n) fes_scanout (\n);"
        helper.guard_endpoint_wrapper(selected)
        for changed in (selected.replace("EXTERNAL_RASTER(0)", "EXTERNAL_RASTER(1)"),
                        selected.replace(",\n .EXTERNAL_RASTER(0)", ""),
                        selected.replace("COMPLETE_FRAME_ACK(0)", "COMPLETE_FRAME_ACK(1)"),
                        selected.replace(",\n .COMPLETE_FRAME_ACK(0)", ""),
                        selected.replace(".COMPLETE_FRAME_ACK(0)", ".COMPLETE_FRAME_ACK(0), .MAX_BURST_BEATS(16)"),
                        selected + "\n" + selected):
            with self.subTest(changed=changed), self.assertRaisesRegex(ValueError, "endpoint wrapper"):
                helper.guard_endpoint_wrapper(changed)

    def test_elaborated_storage_refuses_old_command_width_or_response_capacity(self):
        helper = B.load(B.HERE / "interconnect_sim.py", "scanout_interconnect_storage_tests")
        fixed = {"address_aclr_b": "NONE", "address_reg_b": "CLOCK1",
                 "clock_enable_input_a": "BYPASS", "clock_enable_input_b": "BYPASS",
                 "clock_enable_output_b": "BYPASS", "enable_ecc": "FALSE", "lpm_type": "altera_syncram",
                 "operation_mode": "DUAL_PORT", "outdata_aclr_b": "NONE", "outdata_sclr_b": "NONE",
                 "outdata_reg_b": "UNREGISTERED", "power_up_uninitialized": "TRUE", "ram_block_type": "M20K",
                 "read_during_write_mode_mixed_ports": "DONT_CARE", "width_byteena_a": 1}
        # Small elaboration-format fixture: this tests refusal of stale or
        # different generated storage, not actual vendor generation evidence.
        def fixture(command_width=186, response_depth=512):
            shapes = (("fes_ctrl_cdc", "cmd", 47, 4), ("fes_ctrl_cdc", "rsp", 35, 4),
                      ("fes_mem_cdc", "cmd", command_width, 4), ("fes_mem_cdc", "rsp", 131, response_depth),
                      (None, None, 8, 4))
            modules = [{"name": helper.TOP, "origName": helper.TOP, "topLevel": True, "addr": "(TOP)", "stmtsp": []}]
            by_name = {helper.TOP: modules[0]}
            for index, (bridge, role, width, depth) in enumerate(shapes):
                mod_name = "ram_" + str(index)
                addr = f"(R{index})"
                hierarchy = (f"{helper.TOP}.periph.{bridge}.{bridge}.{role}_fifo."
                             f"my_altera_avalon_dc_fifo_{role}_fifo.altera_syncram_component" if bridge
                             else helper.TOP + ".ram_contract_test")
                parts = hierarchy.split(".")[1:]
                parent = helper.TOP
                for step in parts[:-1]:
                    child_name = f"{parent}_{step}"
                    if child_name not in by_name:
                        child_addr = f"(M_{child_name})"
                        node = {"name": child_name, "origName": child_name, "addr": child_addr, "stmtsp": []}
                        modules.append(node)
                        by_name[child_name] = node
                        by_name[parent]["stmtsp"].append({"type": "CELL", "name": step, "modp": child_addr, "modName": child_name})
                    parent = child_name
                by_name[parent]["stmtsp"].append({"type": "CELL", "name": parts[-1], "modp": addr, "modName": mod_name})
                values = fixed | {"width_a": width, "width_b": width, "widthad_a": depth.bit_length() - 1,
                                  "widthad_b": depth.bit_length() - 1, "numwords_a": depth, "numwords_b": depth}
                stmts = []
                for key, value in values.items():
                    encoded = value.encode() if isinstance(value, str) else value.to_bytes(4, "big")
                    stmts.append({"type": "VAR", "name": key, "isParam": True,
                                  "valuep": [{"type": "CONST", "name": f"{len(encoded) * 8}'h{encoded.hex()}"}]})
                modules.append({"name": mod_name, "origName": "altera_syncram", "addr": addr, "stmtsp": stmts})
            path = self.root / "elaboration.json"
            path.write_text(json.dumps({"modulesp": modules}))
            return path
        checked = helper.guard_elaborated_ram(fixture())
        self.assertEqual(len(checked), 5)
        for width, depth in ((184, 512), (186, 256), (184, 256), (186, 1024)):
            with self.subTest(width=width, depth=depth), self.assertRaisesRegex(ValueError, "RAM parameters differ"):
                helper.guard_elaborated_ram(fixture(width, depth))

    def test_minimal_scanout_removes_cdc_bridges_and_connects_directly(self):
        min_sources = B.capture(None, minimal_scanout=True)
        min_sources.update(self.fixture.sources)
        with mock.patch.object(B, "capture", return_value=min_sources):
            output, _, hps, _ = B.prepare(
                self.fixture.archive, self.root / "prepared-min", None,
                hps_first=True, linux_dma=False, minimal_scanout=True)
        project = output / "combined/hps/project"
        script = (project / "integrate-mailbox.tcl").read_text()
        self.assertIn("add_instance fes_scanout fes_de25_min_scanout 1.0", script)
        self.assertIn("add_connection periph_clk.out_clk fes_scanout.clk_sys", script)
        self.assertIn("add_connection fes_pixel_clk.out_clk fes_scanout.pixel_clk", script)
        self.assertIn("add_connection fes_scanout_guard.avm fes_scanout.avs", script)
        self.assertIn("set_interface_property fes_scanout_mem EXPORT_OF fes_scanout.avm", script)
        self.assertNotIn("add_instance fes_ctrl_cdc", script)
        self.assertNotIn("add_instance fes_mem_cdc", script)
        sdc = (project / "fes_mailbox/clocks.sdc").read_text()
        self.assertNotIn("clock_fault_meta", sdc)
        self.assertIn("wr_gray_sys", sdc)
        self.assertIn("_min_scanout_logical_regs", sdc)
        self.assertIn("~DUPLICATE[0-9]*$", sdc)
        inputs = json.loads((project.parent / "inputs.json").read_text())
        self.assertTrue(inputs["scanout"]["minimal_scanout"])
        for name, value in inputs["scanout"]["source_sha256"].items():
            self.assertEqual(hps.digest(project / "fes_mailbox" / name), value)

    def test_canonical_minimal_scanout_reset_timing_verifies_six_files(self):
        min_sources = B.capture(None, minimal_scanout=True)
        min_sources.update(self.fixture.sources)
        with mock.patch.object(B, "capture", return_value=min_sources):
            output, _, _, _ = B.prepare(
                self.fixture.archive, self.root / "prepared-min-canon", None,
                hps_first=True, linux_dma=False, minimal_scanout=True)
        directory = output / "combined/hps"
        inputs = json.loads((directory / "inputs.json").read_text())
        inputs["f2sdram_master_profile"] = "scanout-only"
        inputs["scanout"].update(build_identity_scheme="canonical-functional-record-v2",
                                 reset_timing=B.TIMED_RESET_RELEASE, managed_fabric=B.MANAGED_FABRIC)
        (directory / "inputs.json").write_text(json.dumps(inputs))
        vendor = gzip.decompress((B.HERE.parents[2] /
            "tests/fixtures/de25_reset_controller.sdc.gz").read_bytes())
        for i in range(6):
            p = directory / f"project/generated-{i}/altera_reset_controller.sdc"
            p.parent.mkdir(parents=True, exist_ok=True)
            p.write_bytes(vendor)
        record = B.repair_generated_reset_timing(directory)
        self.assertEqual(len(record["files"]), 6)
        self.assertEqual(B.verify_generated_reset_timing(directory), record)
        sdc = directory / "project/fes_mailbox/clocks.sdc"
        original_sdc = sdc.read_bytes()
        try:
            sdc.write_text(original_sdc.decode() + "\n# clock_fault_meta\n")
            with self.assertRaisesRegex(ValueError, "SDC"):
                B.verify_generated_reset_timing(directory)
        finally:
            sdc.write_bytes(original_sdc)


if __name__ == "__main__": unittest.main()


class LinuxDmaTests(unittest.TestCase):
    def setUp(self):
        self.helper = B.load(B.HERE / "linux_dma.py", "scanout_linux_dma_tests")
        self.definition = (B.HERE / "generated/fes_de25_scanout.vh").read_text()
        self.source = "# vendor prefix\n" + "".join(
            f"add_interface_port axi4_man man_{c}user {c}user Output 8\n"
            + r"output wire \[7:0\]   man_" + c + "user,\n"
            + f"assign man_{c}user = 8'hE0;\n" for c in ("ar", "aw")) + "".join(
            f"set_interface_property {interface} {field} 1\n"
            for interface, fields in (("axi4_man", ("readIssuingCapability", "writeIssuingCapability", "combinedIssuingCapability")),
                                      ("axi4_sub", ("readAcceptanceCapability", "writeAcceptanceCapability", "combinedAcceptanceCapability")))
            for field in fields) + "# vendor suffix\n"
        self.window_channels = (
            "assign sub_rid     = man_rid;\nassign sub_arready = man_arready;\n"
            "assign sub_rvalid  = man_rvalid;\nassign man_rready   = sub_rready;\n"
            "assign man_arvalid  = sub_arvalid;\nassign man_arid     = sub_arid;\n"
            "assign man_awid     = sub_awid;\n"
        )

    @unittest.skipUnless(shutil.which("tclsh"), "requires Tcl")
    def test_generated_configuration_disables_f2h_and_h2f_only_for_canonical_menu(self):
        hps = B.load(B.HERE.parent / "hps/build.py", "scanout_configuration_hps_test")
        prefix = '''set width 256
set h2f 128
set smmu 0
set f2sdram 256
set adapter 256
set removed {}
proc load_system {name} {}
proc load_component {name} {}
proc save_system {name} {}
proc save_component {} {}
proc get_component_parameter_value {name} {
    switch $name {f2s_data_width {return $::width} H2F_Width {return $::h2f} f2sdram_SMMU {return [expr {$::smmu ? 1 : 0}]} f2sdram_data_width {return $::f2sdram} DATA_WIDTH {return $::adapter}}
    error "unexpected parameter $name"
}
proc set_component_parameter_value {name value} {
    switch $name {f2s_data_width {set ::width $value} H2F_Width {set ::h2f $value} f2sdram_SMMU {set ::smmu $value} f2sdram_data_width {set ::f2sdram $value} DATA_WIDTH {set ::adapter $value} default {error "unexpected parameter $name"}}
}
proc get_component_interface_port_property {interface port property} {return 25}
proc get_interface_property {name property} {
    return [dict get {fpga2hps agilex_hps.fpga2hps fpga2hps_clk agilex_hps.fpga2hps_clock fpga2hps_rst agilex_hps.fpga2hps_reset hps2fpga agilex_hps.hps2fpga hps2fpga_clk agilex_hps.hps2fpga_axi_clock hps2fpga_rst agilex_hps.hps2fpga_axi_reset hps_f2sdram_master hps_f2sdram.master} $name]
}
proc remove_interface {name} {lappend ::removed $name}
proc remove_instance {name} {}
'''
        with tempfile.TemporaryDirectory() as name:
            project = Path(name)
            adapter = project / self.helper.ADAPTER
            adapter.parent.mkdir(parents=True)
            for managed, window in ((False, False), (True, False), (True, True)):
                adapter.write_text(self.source + (self.window_channels if window else ""))
                script, profile, changes = self.helper.configure(project, self.definition, hps,
                                                                managed_fabric=managed, window=window)
                result = subprocess.run(["tclsh"], input=prefix + "\nif {[catch {\n" + script +
                    "\n} message]} {puts $message; exit 4}\nputs \"$width|$h2f|$smmu|$removed\"\nputs \"$f2sdram|$adapter\"\n",
                    text=True, capture_output=True, timeout=10)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                control, memory = result.stdout.strip().splitlines()
                self.assertEqual(control,
                    "0|0|true|fpga2hps fpga2hps_clk fpga2hps_rst hps2fpga hps2fpga_clk hps2fpga_rst hps_f2sdram_master" if managed
                    else "256|128|true|hps_f2sdram_master")
                self.assertEqual(memory, "128|128" if window else "256|256")
                self.assertEqual(profile.get("data_bits"), 128 if window else None)
                self.assertEqual(changes.get(self.helper.ADAPTER_IP),
                                 {"DATA_WIDTH": {"before": "256", "after": "128"}} if window else None)
                self.assertEqual("f2s_data_width" in changes[self.helper.HPS_IP], managed)
                self.assertEqual(changes[self.helper.HPS_IP].get("H2F_Width"),
                                 {"before": "128", "after": "0"} if managed else None)
                if managed:
                    result = subprocess.run(["tclsh"], input=prefix.replace("set width 256", "set width 128") +
                        "\nif {[catch {\n" + script + "\n} message]} {puts $message; exit 4}\n",
                        text=True, capture_output=True, timeout=10)
                    self.assertEqual(result.returncode, 4)
                    self.assertIn("vendor F2H data width changed", result.stdout)
                    result = subprocess.run(["tclsh"], input=prefix.replace("set h2f 128", "set h2f 64") +
                        "\nif {[catch {\n" + script + "\n} message]} {puts $message; exit 4}\n",
                        text=True, capture_output=True, timeout=10)
                    self.assertEqual(result.returncode, 4)
                    self.assertIn("vendor H2F data width changed", result.stdout)
                    result = subprocess.run(["tclsh"], input=prefix.replace("hps2fpga agilex_hps.hps2fpga ", "hps2fpga other.master ") +
                        "\nif {[catch {\n" + script + "\n} message]} {puts $message; exit 4}\n",
                        text=True, capture_output=True, timeout=10)
                    self.assertEqual(result.returncode, 4)
                    self.assertIn("vendor bridge export changed: hps2fpga", result.stdout)

    def test_exact_packing_preserves_vendor_attributes_and_nonsecure_context(self):
        data, profile = self.helper.retarget_adapter(self.source.encode(), self.definition)
        text = data.decode()
        self.assertEqual(profile["stream_id"], 13)
        self.assertFalse(profile["secure"])
        self.assertEqual(profile["read_transactions"], 16)
        self.assertEqual(text.count("Capability 16\n"), 4)
        self.assertEqual(text.count("25'h0001ae0"), 2)
        # Independently decode the raw HPS port, rather than using generated
        # shift constants to check the same packing expression against itself.
        words = re.findall(r"assign man_(?:ar|aw)user = 25'h([0-9a-f]+);", text)
        self.assertEqual(len(words), 2)
        for encoded in words:
            word = int(encoded, 16)
            self.assertEqual((word >> 9) & 0xffff, 13)
            self.assertEqual((word >> 8) & 1, 0)
            self.assertEqual(word & 0xff, 0xe0)
        # The previous CSR-derived encoding actually selects secure stream 6.
        self.assertEqual((0x0000de0 >> 9) & 0xffff, 6)
        self.assertEqual((0x0000de0 >> 8) & 1, 1)
        self.assertEqual(text.count("Output 25"), 2)
        self.assertEqual(text.count(r"\[24:0\]"), 2)
        self.assertTrue(text.startswith("# vendor prefix\n") and text.endswith("# vendor suffix\n"))
        self.assertEqual(profile["kernel_binding"], "not-admitted")

    def test_changed_vendor_ports_attributes_or_duplicate_assignment_are_refused(self):
        for source in (self.source.replace("8'hE0", "8'h00", 1),
                       self.source.replace("Output 8", "Output 16", 1),
                       self.source + "assign man_aruser = 8'hE0;\n",
                       self.source.replace("readIssuingCapability 1", "readIssuingCapability 2"),
                       self.source + "set_interface_property axi4_sub readAcceptanceCapability 1\n"):
            with self.assertRaises(ValueError):
                self.helper.retarget_adapter(source.encode(), self.definition)

    def test_window_adapter_orders_reads_without_changing_scanout_only(self):
        source = self.source + self.window_channels
        scanout, scanout_profile = self.helper.retarget_adapter(source.encode(), self.definition)
        window, window_profile = self.helper.retarget_adapter(source.encode(), self.definition, window=True)

        self.assertIn(self.window_channels.encode(), scanout)
        self.assertNotIn("write_transactions", scanout_profile)
        self.assertIn(b"set_interface_property axi4_man writeIssuingCapability 1\n", scanout)
        self.assertIn(b"set_interface_property axi4_sub writeAcceptanceCapability 1\n", scanout)
        self.assertEqual(window_profile["write_transactions"], 16)
        self.assertIn(b"set_interface_property axi4_man writeIssuingCapability 16\n", window)
        self.assertIn(b"set_interface_property axi4_sub writeAcceptanceCapability 16\n", window)
        self.assertIn(b"assign man_arid     = 5'd0;", window)
        self.assertIn(rb"assign sub_rid     = read_id_fifo\[read_head\];", window)
        self.assertIn(b'wire read_finished = man_rvalid && man_rready && man_rlast;', window)
        self.assertIn(b'read_count != 5\'d16', window)
        self.assertIn(b'assign man_awid     = sub_awid;', window)
        with self.assertRaisesRegex(ValueError, 'vendor F2SDRAM read channel changed'):
            self.helper.retarget_adapter(source.replace('man_arid     = sub_arid', 'man_arid     = 0').encode(),
                                         self.definition, window=True)
        for field in ('writeIssuingCapability 1', 'writeAcceptanceCapability 1'):
            with self.assertRaisesRegex(ValueError, 'vendor AXI transaction capability changed'):
                self.helper.retarget_adapter(source.replace(field, field.replace(' 1', ' 2')).encode(),
                                             self.definition, window=True)

    def test_reserved_sid_and_changed_layout_are_refused(self):
        for definition in (self.definition.replace("SMMU_STREAM_ID 32'h0000000d", "SMMU_STREAM_ID 32'h0000000a"),
                           self.definition.replace("SMMU_SID_SHIFT 32'h00000009", "SMMU_SID_SHIFT 32'h00000008"),
                           self.definition.replace("SMMU_SECURE_BIT 32'h00000008", "SMMU_SECURE_BIT 32'h00000018")):
            with self.assertRaises(ValueError):
                self.helper.retarget_adapter(self.source.encode(), definition)

    def test_isolation_removes_only_probe_and_memory_debug_path_and_refuses_source_drift(self):
        hps_script = (B.HERE.parent / "hps/integrate.tcl").read_text()
        script = hps_script.replace("@PROBE_BASE@", "0x10100").replace("@TOP_SYSTEM@", "top.qsys")
        derived = self.helper.isolate_script(script, "save_system top.qsys\n")
        self.assertNotIn("fes_ddr_probe", derived)
        self.assertNotIn("fes_probe_mem", derived)
        self.assertIn("remove_instance ext_hps_f2sdram_master", derived)
        self.assertIn("add_instance fes_mailbox fes_de25_mailbox 1.0", derived)
        for changed in (script.replace("fes_de25_ddr_probe 1.0", "fes_de25_ddr_probe 1X0"),
                        script.replace("baseAddress 0x10100", "baseAddress arbitrary"),
                        script + "save_system top.qsys\n"):
            with self.assertRaises(ValueError): self.helper.isolate_script(changed, "save_system top.qsys\n")

    def test_linux_dma_requires_hps_first_before_output_creation(self):
        with tempfile.TemporaryDirectory() as temp:
            output = Path(temp) / "no-output"
            with self.assertRaisesRegex(ValueError, "requires explicit HPS-first"):
                B.prepare(Path(temp) / "missing.zip", output, linux_dma=True)
            self.assertFalse(output.exists())
