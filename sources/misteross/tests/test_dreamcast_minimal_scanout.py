"""Unit tests for Dreamcast --minimal-scanout wiring and GD-ROM shared resets."""
import gzip
import hashlib
import importlib.util
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
DREAMCAST_DIR = ROOT / "boards/de25nano/dreamcast"
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))
if str(DREAMCAST_DIR) not in sys.path:
    sys.path.insert(0, str(DREAMCAST_DIR))

from boards.de25nano.producers import build_menu_package as menu  # noqa: E402
from boards.de25nano.scanout import build as B, output_reset, shared_resets as S  # noqa: E402
import managed  # noqa: E402


def _make_minimal_gdrom_originals():
    """Synthesize a valid minimal+GD-ROM parent plus the five GD-ROM bridge files."""
    fixture = json.loads(gzip.decompress((ROOT / "tests/fixtures/de25_shared_fifo_resets.json.gz").read_bytes()))
    ctrl_prefix = "peripheral_subsys/ip/peripheral_subsys/peripheral_subsys_fes_ctrl_cdc/"
    originals = {}
    for gdrom_rel in S.GDROM_SHA256:
        ctrl_rel = (gdrom_rel.removeprefix(S.GDROM_IP)
                    .replace("st_dc_fifo_1953_phmrs5y.v", "st_dc_fifo_1953_phmrs5y.v")
                    .replace("5zws6ca.v", "gbaclly.v"))
        ctrl_name = ctrl_prefix + ctrl_rel.replace("fes_gdrom_cdc", "fes_ctrl_cdc")
        data = fixture["sources"][ctrl_name].replace("fes_ctrl_cdc", "fes_gdrom_cdc")
        originals[gdrom_rel] = data.encode()
    parent_v = """module peripheral_subsys (
    input wire periph_clk_out_clk_clk,
    input wire rst_controller_reset_out_reset,
    input wire fes_gdrom_clock_out_clk_clk,
    input wire fes_gdrom_reset_out_reset_reset,
    input wire fes_scanout_ready_stream_ready
);
    fes_gdrom_cdc fes_gdrom_cdc (
        .s0_clk (periph_clk_out_clk_clk),
        .s0_reset (rst_controller_reset_out_reset),
        .m0_clk (fes_gdrom_clock_out_clk_clk),
        .m0_reset (~fes_gdrom_reset_out_reset_reset)
    );
    fes_de25_min_scanout fes_scanout (
        .clk_sys (periph_clk_out_clk_clk)
    );
endmodule
"""
    originals[S.PARENT] = parent_v.encode()
    return originals


class DreamcastMinimalScanoutTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="dc-min-scanout-test-")
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)

    def test_pinned_minimal_parent_hash_and_inventory(self):
        self.assertRegex(S.DREAMCAST_GDROM_MINIMAL_PARENT_SHA256, r"^[0-9a-f]{64}$")
        self.assertNotEqual(S.DREAMCAST_GDROM_MINIMAL_PARENT_SHA256, "0" * 64)
        with_gdrom = json.dumps({
            "scanout": {"minimal_scanout": True},
            "dreamcast": {"gdrom_integration_sha256": "a" * 64},
        })
        inv = S.inventory(with_gdrom)
        self.assertEqual(set(inv), {S.PARENT} | set(S.GDROM_SHA256))
        self.assertEqual(inv[S.PARENT], S.DREAMCAST_GDROM_MINIMAL_PARENT_SHA256)
        without_gdrom = json.dumps({"scanout": {"minimal_scanout": True}, "dreamcast": {}})
        with self.assertRaisesRegex(ValueError, "Dreamcast GD-ROM"):
            S.inventory(without_gdrom)

    def test_shared_resets_minimal_dreamcast_gdrom_derives_only_gdrom_bridge(self):
        originals = _make_minimal_gdrom_originals()
        patched_gdrom = {name: hashlib.sha256(data).hexdigest()
                         for name, data in originals.items() if name != S.PARENT}
        patched_parent = hashlib.sha256(originals[S.PARENT]).hexdigest()
        directory = self.root / "shared-reset"
        project = directory / "project"
        for name, data in originals.items():
            path = project / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(data)
        inputs = {
            "scanout": {
                "shared_fifo_resets": S.POLICY,
                "build_identity_scheme": "canonical-functional-record-v2",
                "hps_initialization": "HPS FIRST",
                "minimal_scanout": True,
            },
            "dreamcast": {"gdrom_integration_sha256": "b" * 64},
        }
        (directory / "inputs.json").write_text(json.dumps(inputs))

        with mock.patch.object(S, "DREAMCAST_GDROM_MINIMAL_PARENT_SHA256", patched_parent), \
                mock.patch.object(S, "GDROM_SHA256", patched_gdrom):
            with self.assertRaisesRegex(ValueError, "Dreamcast GD-ROM"):
                S.derive(originals, dreamcast_gdrom=False, minimal_scanout=True)
            result = S.apply(directory)
            self.assertEqual(result, S.verify(directory))
            self.assertEqual(result["receiving_clocks_hz"], [100000000])
            self.assertEqual(set(result["files"]), set(originals))
            parent_text = (project / S.PARENT).read_text()
            self.assertIn("gdrom_periph_reset_sync", parent_text)
            self.assertIn("gdrom_holly_reset_sync", parent_text)
            self.assertNotIn("write_reset_sync", parent_text)
            self.assertNotIn("read_reset_sync", parent_text)

    def test_needs_shared_fifo_resets_helper(self):
        self.assertTrue(B.needs_shared_fifo_resets({"scanout": {}, "dreamcast": {}}))
        self.assertFalse(B.needs_shared_fifo_resets({"scanout": {"minimal_scanout": True}, "dreamcast": {}}))
        self.assertTrue(B.needs_shared_fifo_resets({
            "scanout": {"minimal_scanout": True},
            "dreamcast": {"gdrom_integration_sha256": "c" * 64},
        }))

    def test_build_record_minimal_scanout_captures_minimal_files_and_changes_build_id(self):
        std_sources = B.capture(None, minimal_scanout=False)
        min_sources = B.capture(None, minimal_scanout=True)
        for name in B.MINIMAL_LOCAL:
            self.assertNotIn(B.BOARD + "scanout/" + name, std_sources)
            self.assertIn(B.BOARD + "scanout/" + name, min_sources)

        fake_tools = {"quartus": "26.3 sha256:" + "1" * 64, "qsys": "26.3 sha256:" + "2" * 64,
                      "ipgenerate": "26.3 sha256:" + "3" * 64, "pfg": "26.3 sha256:" + "4" * 64}
        fake_exec = {"toolchain": "quartus", "host": "test", "tools": {}}
        fake_menu = {
            "format": 2, "toolchain": "quartus", "repository": "https://github.com/fes-system/fes",
            "revision": "a" * 40, "source_path": "sources/misteross", "tools": fake_tools,
            "parameters": {"core_id": "fes.menu"},
        }
        fake_closure = (["boards/de25nano/dreamcast"], {"boards/de25nano/dreamcast/managed.py": "d" * 64})

        def run_record(minimal):
            sources = min_sources if minimal else std_sources
            closure = {managed.RECIPE: "d" * 64,
                       **{k: hashlib.sha256(v).hexdigest() for k, v in sources.items()}}
            with mock.patch.object(B, "capture", return_value=sources), \
                    mock.patch.object(managed.menu, "create_build_record", return_value=json.dumps(fake_menu)), \
                    mock.patch.object(managed.menu, "captured_source_closure",
                                      return_value=(["boards/de25nano/dreamcast"], closure)), \
                    mock.patch.object(managed, "with_identities", side_effect=lambda f, **kw: {**f, "identities": {"test": "1"}}), \
                    mock.patch.object(managed, "encode_build_record", side_effect=lambda f: json.dumps(f, sort_keys=True).encode()):
                return managed.build_record(
                    B, "https://github.com/fes-system/fes", "a" * 40, fake_tools, fake_exec, 4,
                    gdrom=True, live_video=True, wip=True, native_aica=True, aica_sdram=True,
                    minimal_scanout=minimal)

        raw_std = run_record(False)
        raw_min = run_record(True)
        rec_std = json.loads(raw_std)
        rec_min = json.loads(raw_min)
        self.assertNotIn("minimal_scanout", rec_std["parameters"])
        self.assertTrue(rec_min["parameters"]["minimal_scanout"])
        self.assertEqual(rec_min["parameters"]["minimal_scanout_cdc_review_policy"], menu.min_scanout_findings.POLICY)
        self.assertNotEqual(hashlib.sha256(raw_std).hexdigest(), hashlib.sha256(raw_min).hexdigest())

    def test_build_record_real_menu_isolates_dreamcast_parameters(self):
        fake_tools = {"quartus": "26.3 sha256:" + "1" * 64, "qsys": "26.3 sha256:" + "2" * 64,
                      "ipgenerate": "26.3 sha256:" + "3" * 64, "pfg": "26.3 sha256:" + "4" * 64}
        fake_exec = {"toolchain": "quartus", "host": "test", "tools": {}}
        cases = (
            (False, True, True, True),
            (True, True, True, True),
            (True, False, False, False),
        )
        for minimal, gdrom, aica_sdram, wip in cases:
            with self.subTest(minimal=minimal, gdrom=gdrom, aica_sdram=aica_sdram, wip=wip):
                captured = B.capture(None, minimal_scanout=minimal)
                with mock.patch.object(B, "capture", return_value=captured):
                    raw = managed.build_record(
                        B, "https://github.com/fes-system/fes", "a" * 40, fake_tools, fake_exec, 4,
                        gdrom=gdrom, live_video=gdrom, wip=wip,
                        native_aica=aica_sdram, aica_sdram=aica_sdram, minimal_scanout=minimal)
                params = json.loads(raw)["parameters"]
                self.assertNotIn("menu_scanout_reset", params)
                if aica_sdram:
                    self.assertTrue(output_reset.split_release(params))
                if minimal:
                    self.assertIs(params.get("minimal_scanout"), True)
                    self.assertEqual(params.get("minimal_scanout_cdc_review_policy"),
                                     menu.min_scanout_findings.POLICY)
                else:
                    self.assertNotIn("minimal_scanout", params)
                    self.assertNotIn("minimal_scanout_cdc_review_policy", params)
                if not minimal or gdrom:
                    self.assertEqual(params.get("fifo_reset_sharing"), menu.SHARED_FIFO_RESETS)
                else:
                    self.assertNotIn("fifo_reset_sharing", params)

    def test_managed_prepare_minimal_scanout_gdrom_and_non_gdrom(self):
        fixture_module = B.load(ROOT / "boards/de25nano/combined/test_build.py", "dc_min_combined_fixture")
        fixture = fixture_module.CombinedBuildTests()
        fixture.setUp()
        self.addCleanup(fixture.doCleanups)

        min_sources = B.capture(None, minimal_scanout=True, dreamcast_minimal_sdc=True)
        min_sources.update(fixture.sources)
        qsf_pins = "\n".join([
            "set_global_assignment -name SEED 1",
            "set_location_assignment PIN_A1 -to HPS_EMIF_CLK",
            "set_global_assignment -name SYSTEMVERILOG_FILE dreamcast_emif.sv",
        ]) + "\n"

        for gdrom in (True, False):
            out = self.root / f"prep-{gdrom}"
            prep_sources = dict(min_sources)

            def fake_dc_prepare(staging, archive, **kwargs):
                (staging / "inputs.json").write_text(json.dumps({"gdrom": gdrom}) + "\n")
                (staging / "prepare-emif.tcl").write_text("EMIF_Qsys.qsys\nloader-jtag.tcl\ndreamcast_emif_b.qsys\n")
                (staging / (managed.dreamcast.PROJECT + ".qsf")).write_text(qsf_pins)
                (staging / "clocks.sdc").write_text(
                    "create_clock -name board_ref50 -period 20.000 [get_ports CLOCK0_50]\n"
                    "foreach dc_reset_chain {fabric_reset calibration_reset} {}\n")
                (staging / "fes_sh4_fsca.hex").write_text("00\n")
                return None, {"HPS_EMIF_CLK": ("input", "")}, ({"gdrom_clk": ("input", ""), "gdrom_reset_n": ("input", ""),
                                                               "gdrom_req": ("output", "")} if gdrom else {})

            orig_prepare = B.prepare

            def fake_scanout_prepare(archive, output_dir, revision, **kwargs):
                self.assertTrue(kwargs["hps_first"])
                self.assertTrue(kwargs["linux_dma"])
                self.assertTrue(kwargs["minimal_scanout"])
                self.assertNotIn("dreamcast_minimal_sdc", kwargs)
                self.assertEqual(kwargs["package_build_id"], "f" * 32)
                output, combined, hps, display = orig_prepare(
                    fixture.archive, output_dir, revision,
                    hps_first=True, linux_dma=False, package_build_id=None, minimal_scanout=True,
                    dreamcast_minimal_sdc=gdrom)
                top_path = output / "combined/hps/project/golden_top.v"
                top = top_path.read_text()
                top_path.write_text("//`define ENABLE_LPDDR4B\n" + top.replace(
                    ".video_rgb(scanout_rgb), .video_de(scanout_de), .video_hs(scanout_hs), .video_vs(scanout_vs),",
                    ".video_rgb(scanout_rgb), .video_de(scanout_de),"))
                qsf_path = output / "combined/hps/project/golden_top.qsf"
                qsf_path.write_text(qsf_path.read_text() +
                                    "set_global_assignment -name SEED 1\n"
                                    "set_instance_assignment -name IO_STANDARD \"1.2 V\" -to HPS_EMIF_CLK\n")
                return output, combined, hps, display

            with mock.patch.object(B, "capture", return_value=prep_sources), \
                    mock.patch.object(managed.dreamcast, "prepare", side_effect=fake_dc_prepare), \
                    mock.patch.object(managed.dreamcast, "instance", return_value="// dreamcast_guest\n"), \
                    mock.patch.object(B, "prepare", side_effect=fake_scanout_prepare):
                _, selected, _, _, _, _ = managed.prepare(
                    B, out, fixture.archive, "e" * 40, seed=4, package_build_id="f" * 32,
                    gdrom=gdrom, live_video=gdrom, wip=False, native_aica=gdrom, aica_sdram=gdrom,
                    minimal_scanout=True)

            inputs = json.loads((selected / "combined/hps/inputs.json").read_text())
            self.assertTrue(inputs["scanout"]["minimal_scanout"])
            self.assertEqual(inputs["scanout"].get("dreamcast_minimal_sdc", False), gdrom)
            clock_source = B.HERE / (B.DREAMCAST_MINIMAL_SDC if gdrom else "clocks_min.sdc")
            self.assertEqual((selected / "combined/hps/project/fes_mailbox/clocks.sdc").read_bytes(),
                             clock_source.read_bytes())
            script = (selected / "combined/hps/project/integrate-mailbox.tcl").read_text()
            self.assertIn("fes_de25_min_scanout", script)
            self.assertNotIn("add_instance fes_ctrl_cdc", script)
            self.assertNotIn("add_instance fes_mem_cdc", script)
            if gdrom:
                self.assertEqual(inputs["scanout"]["shared_fifo_resets"], B.SHARED_FIFO_RESETS)
                self.assertTrue(inputs["scanout"]["split_first_lock"])
                self.assertIn("fes_gdrom_cdc", script)
            else:
                self.assertNotIn("shared_fifo_resets", inputs["scanout"])

    def test_verify_gdrom_route_passes_minimal_scanout_master(self):
        project = self.root / "gdrom-route"
        (project / "qsys_top/synth").mkdir(parents=True)
        (project / "peripheral_subsys/peripheral_subsys/synth").mkdir(parents=True)
        (project / "qsys_top/qsys_top.sopcinfo").write_text(
            "<sopcinfo>"
            '<connection kind="avalon" start="subsys_periph_pb_cpu_0.m0" end="subsys_periph_fes_gdrom_cdc.s0">'
            '<parameter name="baseAddress"><value>0x10400</value></parameter></connection>'
            '<connection kind="avalon" start="subsys_periph_fes_gdrom_cdc.m0" end="subsys_periph_fes_gdrom_port.avs">'
            '<parameter name="baseAddress"><value>0x0</value></parameter></connection>'
            "</sopcinfo>\n"
        )
        (project / "qsys_top/synth/qsys_top.v").write_text(
            "peripheral_subsys subsys_periph (\n"
            "    .fes_scanout_pixel_reset_reset_n (~rst_controller_001_reset_out_reset),\n"
            "    .fes_scanout_system_reset_reset_n (~rst_controller_002_reset_out_reset),\n"
            "    .fes_gdrom_reset_reset_n (fes_gdrom_top_reset_out_reset_reset)\n"
            ");\n"
        )
        sigs = ("address", "read", "write", "byteenable", "writedata", "readdata", "readdatavalid",
                "writeresponsevalid", "waitrequest", "response", "burstcount", "debugaccess")
        (project / "peripheral_subsys/peripheral_subsys/synth/peripheral_subsys.v").write_text(
            "bridge fes_gdrom_cdc (\n" +
            "".join(f"    .m0_{s} (bus_{s}),\n" for s in sigs) +
            ");\nport fes_gdrom_port (\n" +
            "".join(f"    .{s} (bus_{s}),\n" for s in sigs) +
            ");\n"
        )
        hps = mock.Mock()
        hps.verify_scanout_memory_handoff.return_value = {
            "peripheral_slave_map": [{"base": 0x10400, "name": "subsys_periph.fes_gdrom_port.avs", "span": 64}],
        }
        managed.verify_gdrom_route(project, hps, minimal_scanout=True)
        hps.verify_scanout_memory_handoff.assert_called_once_with(
            project, None, scanout_master="subsys_periph_fes_scanout.avm")


if __name__ == "__main__":
    unittest.main()
