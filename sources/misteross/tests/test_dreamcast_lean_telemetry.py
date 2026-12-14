"""The opt-in Dreamcast fit without GD-ROM profile, history and trace captures."""

from contextlib import ExitStack, nullcontext, redirect_stderr
from hashlib import sha256
from io import StringIO
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch
from zipfile import ZipFile

from boards.de25nano.dreamcast import build
from boards.de25nano.display import build as display

_missing = object()
_previous_build = sys.modules.get("build", _missing)
sys.modules["build"] = build
try:
    from boards.de25nano.dreamcast import managed
finally:
    if _previous_build is _missing:
        sys.modules.pop("build", None)
    else:
        sys.modules["build"] = _previous_build

OPTS = ["--output", "unused-result", "--vendor-archive", "unused-vendor.zip"]
FITTED = ["--wet-wip-profile", managed.WET_WIP_PROFILE, "--holly-city", "--city-preserve-ta-reset"]
KEY, POLICY, MACRO = build.LEAN_TELEMETRY_KEY, build.LEAN_TELEMETRY_POLICY, build.LEAN_TELEMETRY_MACRO
RTL = build.HERE / "fes_dreamcast_gdrom.sv"


class DreamcastLeanTelemetryTests(unittest.TestCase):
    def test_selector_is_opt_in_on_the_fitted_command_line(self):
        self.assertFalse(managed.parse_args(["build", *OPTS, *FITTED]).lean_telemetry)
        for action in ("project", "synth", "build"):
            args = managed.parse_args([action, *OPTS, *FITTED, "--lean-telemetry"])
            self.assertTrue(args.lean_telemetry and args.holly_city and args.city_preserve_ta_reset)
            self.assertEqual(args.package, action == "build")
            self.assertTrue(all(getattr(args, flag) for flag in managed.WET_WIP_FLAGS))
        with redirect_stderr(StringIO()) as stderr, self.assertRaises(SystemExit):
            managed.parse_args(["project", *OPTS, "--wip", "--lean-telemetry"])
        self.assertIn("requires --wet-wip-profile", stderr.getvalue())

    def test_record_identity_and_package_refusals(self):
        scanout = Mock()
        abi = managed.menu.ABI
        scanout.capture.return_value = {"sources/misteross/" + abi: (managed.ROOT / abi).read_bytes()}
        version = "Version 26.3.0 Build 114 fixture sha256:"
        tools = {name: version + h * 64 for name, h in
                 (("quartus", "0"), ("pfg", "1"), ("qsys", "3"), ("ipgenerate", "4"))}
        flags = {key: True for key in managed.WET_WIP_FLAGS}
        wet = {"wet_wip_profile": managed.WET_WIP_PROFILE, "pfg_native_identity": version + "2" * 64,
               "city_renderer": True, "city_preserve_ta_reset": True}

        def record(**overrides):
            return managed.build_record(scanout, "https://github.com/fes-system/fes.git", "1" * 40,
                                        tools, {"toolchain": "quartus"}, 4, **(flags | overrides))

        sealed = json.loads(record(**wet))
        raw = record(**wet, lean_telemetry=True)
        lean = json.loads(raw)
        self.assertNotIn(KEY, sealed["parameters"])
        self.assertEqual(lean["parameters"], sealed["parameters"] | {KEY: POLICY})
        self.assertEqual(lean["source_inputs"], sealed["source_inputs"])
        self.assertNotEqual(lean["identities"]["design"], sealed["identities"]["design"])
        self.assertNotEqual(managed.build_identity(raw), managed.build_identity(record(**wet)))
        with self.assertRaisesRegex(ValueError, "requires the fixed wet WIP profile"):
            record(lean_telemetry=True)
        self.assertTrue(managed.signoff.record_audio(sealed))
        # Timing evidence reads the audio policy of a lean record; the fitted
        # review and the package export are what refuse it.
        self.assertTrue(managed.signoff.record_audio(lean))
        with self.assertRaisesRegex(ValueError, "lean telemetry records cannot export a package"):
            with patch.object(managed.signoff, "require_wet_admission"):
                managed.package_manifest(raw, None, wip=True, live_video=True)

    def test_board_staging_rejects_other_gdrom_diagnostics(self):
        wet = dict(managed=True, board_gdrom=True, wet_audio_ref=True, lean_telemetry=True)
        for options in ({"managed": False}, {"board_gdrom": False}, {"wet_audio_ref": False},
                        {"gapc_diagnostic": True}, {"gdrom_copy_publish_storage": True},
                        {"aica_live_trace_ram": True}):
            with self.subTest(options=options), self.assertRaisesRegex(ValueError, "lean telemetry requires"):
                build.prepare(Path("unused"), Path("unused.zip"), **(wet | options))
        with self.assertRaisesRegex(ValueError, "lean telemetry requires the fixed wet WIP profile"):
            managed.prepare(None, Path("unused"), None, "1" * 40, 1, lean_telemetry=True)

    def test_board_staging_differs_only_by_the_macro_and_its_record(self):
        # Vendor pin, EMIF and audio steps are stand-ins, as in the wet profile test.
        hps = SimpleNamespace(digest=lambda _: "test-archive", lock=lambda: {"archive": {"sha256": "test-archive"}})
        ramtest = SimpleNamespace(VENDOR_PREFIX="test/", VENDOR_FILES=(), emif_b_ip=lambda _: "test-emif.ip")
        tools = {"de25_ramtest_tools": ramtest, "de25_hps_tools": hps, "de25_display_tools": display}

        def board_top(directory, *_args, **_kwargs):
            (directory / (build.PROJECT + ".sv")).write_text("// Synthetic board boundary\n")
            (directory / "axil_driver_calibration.sv").write_text("// Synthetic calibration boundary\n")
            return {}, {}, {}

        def audio_stage(directory, *_args):
            for name in ("av_pll.ip", *build.audio.RTL):
                (directory / name).write_text("// Synthetic audio boundary\n")

        with tempfile.TemporaryDirectory() as temp:
            archive = Path(temp, "synthetic.zip")
            with ZipFile(archive, "w") as vendor:
                for member in ("golden_top.qsf", "EMIF_Qsys/EMIF_Qsys_bb.v", "agilex_reset_release.ip"):
                    vendor.writestr("test/" + member, "")
            staged = {}
            with patch.object(build, "load", side_effect=lambda _, tool: tools[tool]), \
                    patch.object(build, "board_top", side_effect=board_top), \
                    patch.object(build.audio, "stage", side_effect=audio_stage):
                for name in ("sealed", "lean"):
                    project = Path(temp, name)
                    project.mkdir()
                    build.prepare(project, archive, managed=True, board_gdrom=True, live_video=True,
                                  native_aica=True, aica_sdram=True, hps_boot=True, aica_audio=True,
                                  aica_wet_dsp=True, aica_wave_service=True, wet_audio_ref=True,
                                  lean_telemetry=name == "lean")
                    staged[name] = {file.name: file.read_bytes() for file in project.iterdir() if file.is_file()}
        sealed, lean = staged["sealed"], staged["lean"]
        qsf = build.PROJECT + ".qsf"
        self.assertEqual(sealed.keys(), lean.keys())
        wrapper = build.SYSTEM + ".sv"
        self.assertEqual({name for name in sealed if sealed[name] != lean[name]},
                         {qsf, "inputs.json", wrapper})
        for token in (b"polygon_read", b".mvc_bus(mvc_bus)"):
            self.assertNotIn(token, sealed[wrapper])
            self.assertIn(token, lean[wrapper])
        self.assertIn("fes_dreamcast_aica_trace.sv", lean)
        self.assertEqual(lean["fes_dreamcast_gdrom.sv"], RTL.read_bytes())
        before, after = sealed[qsf].decode().splitlines(), lean[qsf].decode().splitlines()
        self.assertEqual([line for line in after if line != MACRO], before)
        self.assertEqual(after.count(MACRO), 1)
        self.assertEqual(managed.lean_telemetry_qsf(lean[qsf].decode(), "", selected=True), [MACRO])
        self.assertEqual(managed.lean_telemetry_qsf(sealed[qsf].decode(), "", selected=False), [])
        self.assertIn(build.GDROM_SNAPSHOT_MACRO, after)
        old, new = json.loads(sealed["inputs.json"]), json.loads(lean["inputs.json"])
        self.assertNotIn(KEY, old)
        self.assertEqual(new.pop(KEY), POLICY)
        self.assertNotEqual(new["source_sha256"].pop(qsf), old["source_sha256"].pop(qsf))
        self.assertEqual(new["source_sha256"].pop(wrapper), sha256(lean[wrapper]).hexdigest())
        self.assertEqual(old["source_sha256"].pop(wrapper), sha256(sealed[wrapper]).hexdigest())
        self.assertEqual(new, old)

    def test_macro_reaches_both_qsfs_exactly_when_recorded(self):
        self.assertEqual(managed.lean_telemetry_qsf(MACRO + "\n", "", selected=True), [MACRO])
        self.assertEqual(managed.lean_telemetry_qsf("", "", selected=False), [])
        for local, shell, selected in ((MACRO + "\n", "", False), ("", "", True), (MACRO + "\n" + MACRO, "", True),
                                       (MACRO + "=2\n", "", True), (MACRO + "\n", MACRO, True)):
            with self.subTest(local=local, shell=shell), self.assertRaisesRegex(ValueError, "unexpected"):
                managed.lean_telemetry_qsf(local, shell, selected=selected)
        with tempfile.TemporaryDirectory() as temp:
            project = Path(temp, "hps/project")
            local = project / "dreamcast"
            local.mkdir(parents=True)
            inputs = project.parent / "inputs.json"

            def stage(*, record, receipt, board, local_qsf, combined_qsf):
                inputs.write_text(json.dumps({"dreamcast": {
                    **({KEY: POLICY} if receipt else {}),
                    "board_inputs": {KEY: POLICY} if board else {}}}))
                (local / (build.PROJECT + ".qsf")).write_text("fixture\n" + (MACRO + "\n" if local_qsf else ""))
                (project / "golden_top.qsf").write_text("fixture\n" + (MACRO + "\n" if combined_qsf else ""))
                return managed.verify_lean_telemetry_inputs(
                    project, {"parameters": {KEY: POLICY} if record else {}})

            names = ("record", "receipt", "board", "local_qsf", "combined_qsf")
            self.assertTrue(stage(**dict.fromkeys(names, True)))
            self.assertFalse(stage(**dict.fromkeys(names, False)))
            for selected in (False, True):
                for name in names:
                    state = dict.fromkeys(names, selected) | {name: not selected}
                    with self.subTest(state=state), self.assertRaisesRegex(ValueError, "lean telemetry"):
                        stage(**state)
            stage(**dict.fromkeys(names, True))
            inputs.write_text(json.dumps({"dreamcast": {KEY: "other", "board_inputs": {KEY: POLICY}}}))
            with self.assertRaisesRegex(ValueError, "mismatched"):
                managed.verify_lean_telemetry_inputs(project, {"parameters": {KEY: POLICY}})

    def test_fit_stops_after_timing_and_before_any_fitted_review(self):
        for meets_timing in (True, False):
            with self.subTest(meets_timing=meets_timing), tempfile.TemporaryDirectory() as temp, ExitStack() as stack:
                root = Path(temp)
                output = root / "out"
                selected = output / "managed"
                local = selected / "combined/hps/project/dreamcast"
                local.mkdir(parents=True)
                (local.parent / "golden_top.qsf").write_text("fixture\n")
                (local.parent.parent / "inputs.json").write_text(
                    json.dumps({"dreamcast": {"icache_validity_build_id": "identity"}}))
                tools = {"quartus": root / "quartus_sh", "qsys": root / "qsys-script", "pfg": root / "pfg"}
                hps = SimpleNamespace(run_logged=lambda *_, **__: None)
                scanout = SimpleNamespace(generate=lambda *_, **__: None, compile_project=Mock())
                clocks = [{"clock": clock, "type": kind} for clock in
                          ("dreamcast_guest|fabric_pll|machine_pll_outclk0",
                           "dreamcast_guest|fabric_pll|machine_pll_outclk1", "DRAM_CLK")
                          for kind in ("Setup", "Hold")]
                for obj, attr, value in (
                        (managed.menu, "authenticate_tools",
                         (tools, {"quartus": "26.3 sha256:00", "pfg": "26.3 sha256:11"})),
                        (managed.signoff.wet_hps_compat, "pfg_digests", {"launcher": "11", "native": "22"}),
                        (managed.menu, "require_clean_source", ("repository", "1" * 40)),
                        (managed.menu, "execution_environment", {}), (managed.menu, "execution_inputs", {}),
                        (managed.menu, "controlled_environment", nullcontext()),
                        (managed.dreamcast, "quartus_lease", nullcontext()),
                        (managed, "build_record", b'{"parameters": {}, "source_inputs": {}}'),
                        (managed, "build_identity", "identity"),
                        (managed, "prepare", (scanout, selected, None, hps, None, local)),
                        (managed, "verify_wet_wip_inputs", None), (managed, "verify_mmu_cam_inputs", None),
                        (managed, "verify_icache_validity_inputs", None),
                        (managed, "verify_gdrom_copy_publish_inputs", {}),
                        (managed, "verify_holly_reciprocal_inputs", None), (managed, "verify_gdrom_route", None),
                        (managed.holly_city, "verify_generated_ip", {}),
                        (managed.signoff, "verify_project_sources", None),
                        (managed.menu, "timing_evidence",
                         {"all_reported_timing_pass": meets_timing, "timing_checks": clocks})):
                    stack.enter_context(patch.object(obj, attr, return_value=value))
                stack.enter_context(patch.object(managed, "ROOT", root))
                record = managed.build_record
                prepare = managed.prepare
                review = stack.enter_context(patch.object(managed.menu.async_inputs, "collect"))
                collect = stack.enter_context(patch.object(managed.signoff, "collect"))
                export = stack.enter_context(patch.object(managed, "export_package"))
                args = managed.parse_args(["build", "--output", str(output), "--vendor-archive", "vendor.zip",
                                           *FITTED, "--lean-telemetry"])
                message = ("lean telemetry fit met timing but has no fitted review" if meets_timing
                           else "did not meet the clock targets")
                with self.assertRaisesRegex(ValueError, message):
                    managed.build(args, scanout, root / "vendor.zip", output)
                self.assertTrue(record.call_args.kwargs["lean_telemetry"])
                self.assertTrue(prepare.call_args.kwargs["lean_telemetry"])
                self.assertTrue(prepare.call_args.kwargs["city_renderer"])
                scanout.compile_project.assert_called_once()
                self.assertTrue((output / "timing.json").is_file())
                for later in (review, collect, export):
                    later.assert_not_called()

    @unittest.skipUnless(shutil.which("verilator"), "needs Verilator to preprocess the endpoint")
    def test_lean_endpoint_has_no_capture_storage_and_other_profiles_keep_theirs(self):
        def text(*macros):
            return subprocess.run(["verilator", "-E", "-P", *("-D" + macro for macro in macros), str(RTL)],
                                  check=True, capture_output=True, text=True).stdout

        removed = ("altsyncram", "fes_dreamcast_aica_trace", "boot_pending", "boot_snapshot", "c2_snapshot",
                   "profile_", "ta_raster", "vblank_", "retired_raster", "completed", "trace_data")
        lean = text("FES_DC_LEAN_TELEMETRY", "FES_DE25_GDROM_SNAPSHOT_M20K")
        self.assertEqual(lean, text("FES_DC_LEAN_TELEMETRY"))
        for name in removed:
            self.assertNotIn(name, lean)
        for name in ("fes_dreamcast_menu_controller", "scanout_239_mode", "guest_239_active", "dma_staging",
                     "32'h4c544d31", "32'h56425431", "ticks", "frame_seq", "scan_seq", "aica_fault_op"):
            self.assertIn(name, lean)
        sealed = text("FES_DE25_GDROM_SNAPSHOT_M20K")
        for name in (*removed, "32'h50524631", "32'h54415431", "32'h43324431"):
            self.assertIn(name, sealed)
        self.assertNotIn("32'h4c544d31", sealed)


if __name__ == "__main__":
    unittest.main()
