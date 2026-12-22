"""The opt-in Dreamcast fit whose SH-4 keeps the user break registers and never breaks."""

from contextlib import ExitStack, nullcontext, redirect_stderr
from hashlib import sha256
from io import StringIO
import json
from pathlib import Path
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
KEY, POLICY, MACRO = build.NO_USER_BREAK_KEY, build.NO_USER_BREAK_POLICY, build.NO_USER_BREAK_MACRO
SH4 = build.HERE.parents[2] / "cores/fes-common/rtl/sh4"
NAME = MACRO.partition("VERILOG_MACRO ")[2].partition("=")[0]
# Resolve only the break selector on the burst CPU. The UBC module is unchanged.
REVIEWED = {
    "fes_sh4.sv": "b56b60b3cc6586113a074595d3e24bb5d3ffabd2654f75abc779ff1d87e268b7",
    "fes_sh7091_ubc.sv": "3c3223918b5e407c115a085276271d4d357e5004b8f83b948313f58f67689a5f",
}


def select(text, *, defined):
    """Resolve only this selector's conditionals, keeping every other byte."""
    kept, stack = [], []
    for line in text.splitlines(keepends=True):
        word = line.split()
        if word[:2] in (["`ifdef", NAME], ["`ifndef", NAME]):
            stack.append((word[0] == "`ifdef") == defined)
        elif word and word[0] in ("`ifdef", "`ifndef"):
            stack.append(None)
            kept.append(line) if all(arm is not False for arm in stack) else None
        elif word[:1] == ["`else"] and stack[-1] is not None:
            stack[-1] = not stack[-1]
        elif word[:1] == ["`endif"] and stack.pop() is not None:
            pass
        elif all(arm is not False for arm in stack):
            kept.append(line)
    assert not stack
    return "".join(kept)


class DreamcastNoUserBreakTests(unittest.TestCase):
    def test_selector_is_opt_in_on_the_fitted_command_line(self):
        self.assertFalse(managed.parse_args(["build", *OPTS, *FITTED]).no_user_break)
        for action in ("project", "synth", "build"):
            args = managed.parse_args([action, *OPTS, *FITTED, "--no-user-break"])
            self.assertTrue(args.no_user_break and args.holly_city and args.city_preserve_ta_reset)
            self.assertEqual(args.package, action == "build")
            self.assertTrue(all(getattr(args, flag) for flag in managed.WET_WIP_FLAGS))
        with redirect_stderr(StringIO()) as stderr, self.assertRaises(SystemExit):
            managed.parse_args(["project", *OPTS, "--wip", "--no-user-break"])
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
        raw = record(**wet, no_user_break=True)
        variant = json.loads(raw)
        self.assertNotIn(KEY, sealed["parameters"])
        self.assertEqual(variant["parameters"], sealed["parameters"] | {KEY: POLICY})
        self.assertEqual(variant["source_inputs"], sealed["source_inputs"])
        self.assertNotEqual(variant["identities"]["design"], sealed["identities"]["design"])
        self.assertNotEqual(managed.build_identity(raw), managed.build_identity(record(**wet)))
        with self.assertRaisesRegex(ValueError, "requires the fixed wet WIP profile"):
            record(no_user_break=True)
        # Timing evidence reads the audio policy of the record; the fitted
        # review and the package export are what refuse it.
        self.assertTrue(managed.signoff.record_audio(variant))
        with self.assertRaisesRegex(ValueError, "no user break records cannot export a package"):
            with patch.object(managed.signoff, "require_wet_admission"):
                managed.package_manifest(raw, None, wip=True, live_video=True)

    def test_fitted_review_refuses_the_record(self):
        with tempfile.TemporaryDirectory() as temp:
            selected = Path(temp, "managed")
            selected.mkdir()
            Path(temp, "build-inputs.json").write_text(json.dumps({"parameters": {KEY: POLICY}}))
            with patch.object(managed.signoff.a, "managed_dreamcast", return_value=True), \
                    self.assertRaisesRegex(Exception, "no user break has no fitted review"):
                managed.signoff.bindings(selected)

    def test_board_staging_requires_the_wet_managed_profile(self):
        wet = dict(managed=True, board_gdrom=True, wet_audio_ref=True, no_user_break=True)
        for options in ({"managed": False}, {"wet_audio_ref": False}):
            with self.subTest(options=options), self.assertRaisesRegex(ValueError, "no user break requires"):
                build.prepare(Path("unused"), Path("unused.zip"), **(wet | options))
        with self.assertRaisesRegex(ValueError, "no user break requires the fixed wet WIP profile"):
            managed.prepare(None, Path("unused"), None, "1" * 40, 1, no_user_break=True)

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
                for name in ("sealed", "variant"):
                    project = Path(temp, name)
                    project.mkdir()
                    build.prepare(project, archive, managed=True, board_gdrom=True, live_video=True,
                                  native_aica=True, aica_sdram=True, hps_boot=True, aica_audio=True,
                                  aica_wet_dsp=True, aica_wave_service=True, wet_audio_ref=True,
                                  no_user_break=name == "variant")
                    staged[name] = {file.name: file.read_bytes() for file in project.iterdir() if file.is_file()}
        sealed, variant = staged["sealed"], staged["variant"]
        qsf = build.PROJECT + ".qsf"
        self.assertEqual(sealed.keys(), variant.keys())
        self.assertEqual({name for name in sealed if sealed[name] != variant[name]}, {qsf, "inputs.json"})
        for name in ("fes_sh4.sv", "fes_sh7091_ubc.sv"):
            self.assertEqual(variant[name], (SH4 / name).read_bytes())
        before, after = sealed[qsf].decode().splitlines(), variant[qsf].decode().splitlines()
        self.assertEqual([line for line in after if line != MACRO], before)
        self.assertEqual(after.count(MACRO), 1)
        self.assertEqual(managed.no_user_break_qsf(variant[qsf].decode(), "", selected=True), [MACRO])
        self.assertEqual(managed.no_user_break_qsf(sealed[qsf].decode(), "", selected=False), [])
        old, new = json.loads(sealed["inputs.json"]), json.loads(variant["inputs.json"])
        self.assertNotIn(KEY, old)
        self.assertEqual(new.pop(KEY), POLICY)
        self.assertNotEqual(new["source_sha256"].pop(qsf), old["source_sha256"].pop(qsf))
        self.assertEqual(new, old)

    def test_macro_reaches_both_qsfs_exactly_when_recorded(self):
        self.assertEqual(managed.no_user_break_qsf(MACRO + "\n", "", selected=True), [MACRO])
        self.assertEqual(managed.no_user_break_qsf("", "", selected=False), [])
        for local, shell, selected in ((MACRO + "\n", "", False), ("", "", True), (MACRO + "\n" + MACRO, "", True),
                                       (MACRO + "=2\n", "", True), (MACRO + "\n", MACRO, True)):
            with self.subTest(local=local, shell=shell), self.assertRaisesRegex(ValueError, "unexpected"):
                managed.no_user_break_qsf(local, shell, selected=selected)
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
                return managed.verify_no_user_break_inputs(
                    project, {"parameters": {KEY: POLICY} if record else {}})

            names = ("record", "receipt", "board", "local_qsf", "combined_qsf")
            self.assertTrue(stage(**dict.fromkeys(names, True)))
            self.assertFalse(stage(**dict.fromkeys(names, False)))
            for selected in (False, True):
                for name in names:
                    state = dict.fromkeys(names, selected) | {name: not selected}
                    with self.subTest(state=state), self.assertRaisesRegex(ValueError, "no user break"):
                        stage(**state)
            stage(**dict.fromkeys(names, True))
            inputs.write_text(json.dumps({"dreamcast": {KEY: "other", "board_inputs": {KEY: POLICY}}}))
            with self.assertRaisesRegex(ValueError, "mismatched"):
                managed.verify_no_user_break_inputs(project, {"parameters": {KEY: POLICY}})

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
                                           *FITTED, "--no-user-break"])
                message = ("no user break fit met timing but has no fitted review" if meets_timing
                           else "did not meet the clock targets")
                with self.assertRaisesRegex(ValueError, message):
                    managed.build(args, scanout, root / "vendor.zip", output)
                self.assertTrue(record.call_args.kwargs["no_user_break"])
                self.assertTrue(prepare.call_args.kwargs["no_user_break"])
                self.assertTrue(prepare.call_args.kwargs["city_renderer"])
                scanout.compile_project.assert_called_once()
                self.assertTrue((output / "timing.json").is_file())
                for later in (review, collect, export):
                    later.assert_not_called()

    def test_default_sources_are_the_reviewed_bytes(self):
        for name, digest in REVIEWED.items():
            with self.subTest(name=name):
                text = (SH4 / name).read_text()
                self.assertEqual(sha256(select(text, defined=False).encode()).hexdigest(), digest)
                self.assertNotEqual(select(text, defined=True), select(text, defined=False))
        # The staged file is the whole source, pinned for the reviewed profile.
        self.assertEqual(sha256((SH4 / "fes_sh4.sv").read_bytes()).hexdigest(),
                         managed.holly_city.BURST_CPU_HDMI_SOURCES[managed.holly_city.SH4 + "fes_sh4.sv"])
        disabled = select((SH4 / "fes_sh4.sv").read_text(), defined=True)
        self.assertEqual(sha256(disabled.encode()).hexdigest(),
                         "6953f97c988b19b6f26568ddcb414fedafbf58ab40b7b405654877250576311d")

    def test_variant_has_registers_and_no_break_logic(self):
        cpu, ubc = (select((SH4 / name).read_text(), defined=True) for name in REVIEWED)
        for name in ("UBC_FINISH", "ubc_slot_eligible", "ubc_operand_", "ubc_checked", "ubc_pending_matches",
                     "ubc_probe", "ubc_after", "ubc_asid", "ubc_dbr", "12'h1e0", "observed_address",
                     "exception_from_debug <="):
            self.assertNotIn(name, cpu)
        for name in ("UBC_REG", "ubc_selected", "ubc_rvalid", "ubc_rdata", "operand_virtual_addr"):
            self.assertIn(name, cpu)
        for name in ("observed", "retired_matches", "post_matches", "pre_break", "post_break", "enabled",
                     "break_address", "break_data", "data_mask", "sequence_armed", "compare_"):
            self.assertNotIn(name, ubc)
        for name in ("comparand", "break_bus", "matched", "rvalid"):
            self.assertIn(name, ubc)


if __name__ == "__main__":
    unittest.main()
