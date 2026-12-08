"""Managed wet DSP selection and staging without vendor or game inputs."""

from contextlib import redirect_stderr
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


# managed.py is also invoked as a script by the board Makefile. Restore
# only its script alias, leaving dependency imports shared by the suite.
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


WET_SOURCES = {
    "aica_dsp_regs.sv", "aica_wet_pcm.sv", "banked_dsp.sv", "fes_aica_attack_divide.sv",
    "fes_aica_boot_wet.sv", "mixs_epoch_ram.sv", "observed_aica_dsp.sv", "wet_voice_mixer.sv",
}
WET_POLICY = "dreamcast_aica_wet_dsp"


class DreamcastWetProfileTests(unittest.TestCase):
    def invoke(self, action, flags, error=None):
        args = ["managed.py", action, "--output", "unused-result", "--vendor-archive", "unused-vendor.zip",
                "--wip", "--native-aica", "--aica-sdram", *flags]
        with patch.object(sys, "argv", args), patch.object(managed.menu, "scanout") as scanout, \
                patch.object(managed, "build") as compile_, patch.object(managed, "prepare") as project, \
                patch.object(managed.subprocess, "check_output", return_value="1" * 40), \
                redirect_stderr(StringIO()) as stderr:
            if error is not None:
                with self.assertRaises(SystemExit) as stopped:
                    managed.main()
                self.assertEqual(stopped.exception.code, 2)
                self.assertIn(error, stderr.getvalue())
                scanout.assert_not_called()
                compile_.assert_not_called()
                project.assert_not_called()
                return
            managed.main()
            scanout.assert_called_once_with(managed.ROOT)
            if action in {"synth", "build"}:
                compile_.assert_called_once()
                project.assert_not_called()
                selected = compile_.call_args.args[0]
                self.assertTrue(selected.aica_audio)
                self.assertEqual(selected.package, action == "build")
                self.assertTrue(selected.gdrom and selected.live_video)
                return selected.aica_wet_dsp
            project.assert_called_once()
            compile_.assert_not_called()
            self.assertTrue(project.call_args.kwargs["aica_audio"])
            self.assertTrue(project.call_args.kwargs["wip"])
            return project.call_args.kwargs["aica_wet_dsp"]

    def test_cli_wet_is_opt_in_for_project_and_synth_only(self):
        for action in ("project", "synth"):
            with self.subTest(action=action):
                self.assertFalse(self.invoke(action, ["--aica-audio"]))
                self.assertTrue(self.invoke(action, ["--aica-audio", "--aica-wet-dsp"]))
                self.invoke(action, ["--aica-wet-dsp"], "--aica-wet-dsp requires --aica-audio")
                self.invoke(action, ["--aica-audio", "--aica-wet-dsp", "--package"],
                            "--aica-wet-dsp supports project and synthesis only")
        self.assertFalse(self.invoke("build", ["--aica-audio"]))
        self.invoke("build", ["--aica-audio", "--aica-wet-dsp"],
                    "--aica-wet-dsp supports project and synthesis only")

    def test_canonical_record_changes_only_wet_source_closure_and_policy(self):
        scanout = Mock()
        scanout.capture.return_value = {}
        # Exercise the real source closure. No toolchain identity, git capture
        # or fitter is needed to test the wet selector's inputs.
        def record(**kwargs):
            return json.loads(managed.build_record(
                scanout, "test-repo", "1" * 40, {}, {}, 1, gdrom=True, live_video=True,
                wip=True, native_aica=True, aica_sdram=True, **kwargs))
        with patch.object(managed.menu, "create_build_record", return_value='{"parameters":{}}'), \
                patch.object(managed, "with_identities", side_effect=lambda fields, **_: fields), \
                patch.object(managed, "encode_build_record", side_effect=json.dumps):
            silent = record()
            dry = record(aica_audio=True)
            self.assertEqual(dry, record(aica_audio=True, aica_wet_dsp=False))
            wet = record(aica_audio=True, aica_wet_dsp=True)
            with self.assertRaisesRegex(ValueError, "requires the diagnostic live AICA audio"):
                record(aica_wet_dsp=True)
        roots = {f"cores/fes-common/rtl/sh4/{source}" for source in WET_SOURCES}
        self.assertTrue(roots.isdisjoint(silent["source_inputs"]) and roots.isdisjoint(dry["source_inputs"]))
        self.assertEqual(set(wet["source_roots"]) - set(dry["source_roots"]), roots)
        self.assertEqual(wet["parameters"].pop(WET_POLICY), "experimental-g2-wet-v1")
        self.assertNotIn(WET_POLICY, silent["parameters"])
        self.assertEqual(wet["parameters"], dry["parameters"])
        for name in roots:
            self.assertEqual(wet["source_inputs"].pop(name), sha256((managed.ROOT / name).read_bytes()).hexdigest())
        self.assertEqual(wet["source_inputs"], dry["source_inputs"])

    def test_generated_rtl_and_staged_files_are_wet_only(self):
        # The unrelated vendor pin/EMIF/HDMI steps are stand-ins. Exercise
        # the real Dreamcast system generator, source copier, QSF, and receipt.
        hps = SimpleNamespace(digest=lambda _: "test-archive",
                              lock=lambda: {"archive": {"sha256": "test-archive"}})
        ramtest = SimpleNamespace(VENDOR_PREFIX="test/", VENDOR_FILES=(),
                                  emif_b_ip=lambda _: "test-emif.ip")
        tools = {"de25_ramtest_tools": ramtest, "de25_hps_tools": hps, "de25_display_tools": display}

        def mock_board_top(directory, *_args, **_kwargs):
            (directory / (build.PROJECT + ".sv")).write_text("// Synthetic board boundary\n")
            (directory / "axil_driver_calibration.sv").write_text("// Synthetic calibration boundary\n")
            return {}, {}, {}

        def mock_audio_stage(directory, *_args):
            for name in ("av_pll.ip", *build.audio.RTL):
                (directory / name).write_text("// Synthetic audio boundary\n")

        with tempfile.TemporaryDirectory() as temp:
            tree = Path(temp)
            archive = tree / "synthetic.zip"
            with ZipFile(archive, "w") as vendor:
                for member in ("golden_top.qsf", "EMIF_Qsys/EMIF_Qsys_bb.v", "agilex_reset_release.ip"):
                    vendor.writestr("test/" + member, "")
            with patch.object(build, "load", side_effect=lambda _, tool: tools[tool]), \
                    patch.object(build, "board_top", side_effect=mock_board_top), \
                    patch.object(build.audio, "stage", side_effect=mock_audio_stage):
                projects = {}
                for name, options in (
                    ("silent", {}), ("default", {"aica_audio": True}),
                    ("dry", {"aica_audio": True, "aica_wet_dsp": False}),
                    ("wet", {"aica_audio": True, "aica_wet_dsp": True}),
                ):
                    project = tree / name
                    project.mkdir()
                    build.prepare(project, archive, managed=True, board_gdrom=True, live_video=True,
                                  native_aica=True, aica_sdram=True, hps_boot=True, **options)
                    projects[name] = {file.name: file.read_bytes() for file in project.iterdir()}
                with self.assertRaisesRegex(ValueError, "Wet DSP requires live AICA audio"):
                    build.prepare(tree / "rejected", archive, aica_wet_dsp=True)

        self.assertEqual(projects["default"], projects["dry"])
        name = build.SYSTEM + ".sv"
        stock, wet = projects["dry"][name].decode(), projects["wet"][name].decode()
        old_instance = "fes_aica_boot #(.MIX_AUDIO(1'b1)) aica"
        new_instance = "fes_aica_boot_wet #(.MIX_AUDIO(1'b1), .WET_DSP(1'b1)) aica"
        self.assertEqual(stock.count(old_instance), 1)
        self.assertEqual(wet, stock.replace(old_instance, new_instance))
        self.assertIn("fes_aica_boot aica", projects["silent"][name].decode())
        for project, files in projects.items():
            selected = project == "wet"
            files_qsf = files[build.PROJECT + ".qsf"].decode().splitlines()
            hashes = json.loads(files["inputs.json"])["source_sha256"]
            for source in WET_SOURCES:
                self.assertEqual(source in files, selected, (project, source))
                self.assertEqual(source in hashes, selected, (project, source))
                self.assertEqual(files_qsf.count("set_global_assignment -name SYSTEMVERILOG_FILE " + source),
                                 int(selected), (project, source))
                if selected:
                    self.assertEqual(files[source], (build.RTL / "sh4" / source).read_bytes())
                    self.assertEqual(hashes[source], sha256(files[source]).hexdigest())
