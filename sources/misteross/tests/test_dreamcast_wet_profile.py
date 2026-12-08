"""Managed wet DSP selection and staging without vendor or game inputs."""

from contextlib import redirect_stderr
from hashlib import sha256
from io import StringIO
import json
import re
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

    def test_gapc_only_selects_a_private_project(self):
        opts = ["--output", "unused-result", "--vendor-archive", "unused-vendor.zip",
                "--wip", "--native-aica", "--aica-sdram", "--aica-audio"]
        self.assertFalse(managed.parse_args(["project", *opts]).gapc_diagnostic)
        selected = managed.parse_args(["project", *opts, "--gapc-diagnostic"])
        self.assertTrue(selected.gapc_diagnostic and not selected.package)
        for action, extra in (("build", []), ("synth", []), ("project", ["--package"])):
            with self.subTest(action=action, extra=extra), redirect_stderr(StringIO()) as stderr:
                with self.assertRaises(SystemExit) as stopped:
                    managed.parse_args([action, *opts, "--gapc-diagnostic", *extra])
                self.assertEqual(stopped.exception.code, 2)
                self.assertIn("requires project --wip --aica-audio without --package", stderr.getvalue())

    def test_cli_wet_is_opt_in_for_project_and_synth_only(self):
        for action in ("project", "synth"):
            with self.subTest(action=action):
                self.assertFalse(self.invoke(action, ["--aica-audio"]))
                self.assertTrue(self.invoke(action, ["--aica-audio", "--aica-wet-dsp"]))
                self.invoke(action, ["--aica-wet-dsp"], "--aica-wet-dsp requires --aica-audio")
                self.invoke(action, ["--aica-audio", "--aica-wet-dsp", "--package"],
                            "--aica-wet-dsp supports project and synthesis only")
        self.assertFalse(self.invoke("build", ["--aica-audio"]))
        self.invoke("project", ["--aica-audio", "--aica-wave-service"],
                    "--aica-wave-service requires --aica-wet-dsp")
        self.assertTrue(self.invoke("project", ["--aica-audio", "--aica-wet-dsp", "--aica-wave-service"]))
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
            service = record(aica_audio=True, aica_wet_dsp=True, aica_wave_service=True)
            self.assertEqual(service["parameters"]["dreamcast_gdrom_snapshot_storage"],
                             build.GDROM_SNAPSHOT_STORAGE)
            self.assertNotIn("dreamcast_gdrom_snapshot_storage", wet["parameters"])
            snapshot = build.HERE / build.GDROM_SNAPSHOT_RTL
            self.assertEqual(service["source_inputs"][str(snapshot.relative_to(managed.ROOT))],
                             sha256(snapshot.read_bytes()).hexdigest())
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

    def test_wave_service_cdc_targets_the_generated_console(self):
        def instances(rtl, module):
            return re.findall(r"^\s*" + re.escape(module) +
                              r"\s+(?:#\([^\n]*\)\s+)?(\w+)\s*\(", rtl, re.M)

        # Generate the real wrappers with synthetic vendor port declarations.
        wave, _, lookahead, fifo, *_ = build.AICA_SERVICE_RTL
        memory = [f"{build.PREFIX}mem_{i}" for i in range(12)]
        calibration = [f"{build.PREFIX}s0_axi4lite_test_{i}" for i in range(19)]
        vendor = {
            "EMIF_Qsys/EMIF_Qsys_bb.v": "module mock(\n" +
            ",\n".join(f"input wire {name}" for name in memory + calibration) + "\n);",
            "golden_top.v": "\n".join(f".{name}(LPDDR4B_TEST_{i})" for i, name in enumerate(memory)),
        }
        with tempfile.TemporaryDirectory() as temp:
            tree = Path(temp)
            core, extras = build.prepare_system(
                tree, board_loader=True, board_gdrom=True, hps_boot=True, native_aica=True,
                aica_sdram=True, aica_audio=True, aica_wet_dsp=True, aica_wave_service=True,
            )
            build.board_top(tree, core, extras, vendor, managed=True, aica_sdram=True, aica_audio=True)
            console, = instances((tree / (build.PROJECT + ".sv")).read_text(), build.SYSTEM)
            service, = instances((tree / (build.SYSTEM + ".sv")).read_text(), wave)
        service_rtl = (build.HERE / (wave + ".sv")).read_text()
        look, = instances(service_rtl, lookahead)
        bulk, = instances(service_rtl, fifo)
        look_rtl = (build.HERE / (lookahead + ".sv")).read_text()
        base = f"{managed.signoff.GUEST}{console}|{service}|"
        expected = {base + f"{look}|{queue}" for queue in instances(look_rtl, fifo)}
        expected.add(base + bulk)
        self.assertEqual(len(expected), 3)

        sdc = (build.HERE / build.AICA_SERVICE_CONSTRAINTS).read_text()
        pattern, = re.findall(r"\[format \{([^{}]*\|%s)\} \$queue\]", sdc)
        queues, = re.findall(r"foreach queue \{([^{}]+)\}", sdc)
        direct, = re.findall(r"fes_wave_service_gray_group \{([^{}]+)\} \$src \$dst", sdc)
        self.assertEqual({pattern % queue for queue in queues.split()} | {direct}, expected)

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
                    ("service", {"aica_audio": True, "aica_wet_dsp": True, "aica_wave_service": True}),
                    ("gapc", {"aica_audio": True, "aica_wet_dsp": True, "aica_wave_service": True,
                              "gapc_diagnostic": True}),
                ):
                    project = tree / name
                    project.mkdir()
                    build.prepare(project, archive, managed=True, board_gdrom=True, live_video=True,
                                  native_aica=True, aica_sdram=True, hps_boot=True, **options)
                    projects[name] = {file.name: file.read_bytes() for file in project.iterdir()}
                modules = {name + ".sv" for name in build.AICA_SERVICE_RTL} | {build.GDROM_SNAPSHOT_RTL}
                self.assertEqual(set(projects["service"])-set(projects["wet"]), modules)
                self.assertTrue(modules.isdisjoint(projects["wet"]))
                service=projects["service"][build.SYSTEM+".sv"].decode()
                self.assertIn("fes_dreamcast_aica_wave_service wave_service", service)
                self.assertIn(".g2_dma_allow(1'b1)", service)
                self.assertIn(".loader_valid(select_sdram_loader)",service)
                self.assertIn(".audio_muted(aica_service_muted)", service)
                with self.assertRaisesRegex(ValueError, "Wet DSP requires live AICA audio"):
                    build.prepare(tree / "rejected", archive, aica_wet_dsp=True)

        gapc_modules = {name + ".sv" for name in build.GAPC_RTL}
        self.assertEqual(set(projects["gapc"]) - set(projects["service"]), gapc_modules)
        for mode, selected in (("service", False), ("gapc", True)):
            files = projects[mode]
            local_qsf = files[build.PROJECT + ".qsf"].decode()
            self.assertEqual(managed.gapc_qsf(local_qsf, "", selected=selected),
                             [build.GAPC_MACRO] if selected else [])
            with self.assertRaisesRegex(ValueError, "unexpected Dreamcast GAPC macro"):
                managed.gapc_qsf(local_qsf, "", selected=not selected)
            with self.assertRaisesRegex(ValueError, "unexpected Dreamcast GAPC macro"):
                managed.gapc_qsf(local_qsf, build.GAPC_MACRO, selected=selected)
            with self.assertRaisesRegex(ValueError, "unexpected Dreamcast GAPC macro"):
                managed.gapc_qsf(local_qsf + "\n" + build.GAPC_MACRO + "\n", "", selected=selected)
            inputs = json.loads(files["inputs.json"])
            self.assertEqual(inputs.get("gapc_diagnostic"), build.GAPC_PROFILE if selected else None)
            for module in gapc_modules:
                self.assertEqual(inputs["source_sha256"].get(module),
                                 sha256(files[module]).hexdigest() if selected else None)
        service, gapc = (projects[mode][build.SYSTEM + ".sv"] for mode in ("service", "gapc"))
        self.assertEqual(service.split(b");", 1)[0], gapc.split(b");", 1)[0])
        self.assertNotIn(b"fes_dreamcast_gap_related gapc", service)
        self.assertIn(b"fes_dreamcast_gap_related gapc", gapc)

        self.assertEqual(projects["default"], projects["dry"])
        name = build.SYSTEM + ".sv"
        stock, wet = projects["dry"][name].decode(), projects["wet"][name].decode()
        old_instance = "fes_aica_boot #(.MIX_AUDIO(1'b1)) aica"
        new_instance = "fes_aica_boot_wet #(.MIX_AUDIO(1'b1), .WET_DSP(1'b1)) aica"
        self.assertEqual(stock.count(old_instance), 1)
        added = set(build.AICA_SERVICE_PORTS) | {"local_voice_ready", "local_voice_data", "g2_dma_allow", "external_wave_invalidate"}
        no_exported_service = "\n".join(line for line in wet.split("\n") if not
            any(line.startswith("        ." + pin + "(") for pin in added))
        self.assertEqual(no_exported_service, stock.replace(old_instance, new_instance))
        self.assertIn("fes_aica_boot aica", projects["silent"][name].decode())
        for project, files in projects.items():
            selected = project in ("wet", "service", "gapc")
            files_qsf = files[build.PROJECT + ".qsf"].decode().splitlines()
            hashes = json.loads(files["inputs.json"])["source_sha256"]
            service = project in ("service", "gapc")
            macro = build.GDROM_SNAPSHOT_MACRO
            qsf = "\n".join(files_qsf)
            self.assertEqual(files_qsf.count(macro), int(service))
            self.assertEqual(managed.gdrom_snapshot_qsf(qsf, "", selected=service),
                             [macro] if service else [])
            with self.assertRaisesRegex(ValueError, "unexpected Dreamcast GD-ROM profile storage macro"):
                managed.gdrom_snapshot_qsf(qsf, macro, selected=service)
            self.assertEqual(("set_global_assignment -name SYSTEMVERILOG_FILE " + build.GDROM_SNAPSHOT_RTL)
                             in files_qsf, service)
            self.assertEqual(build.GDROM_SNAPSHOT_RTL in hashes, service)
            if service:
                self.assertEqual(hashes[build.GDROM_SNAPSHOT_RTL], sha256(files[build.GDROM_SNAPSHOT_RTL]).hexdigest())
            for source in WET_SOURCES:
                self.assertEqual(source in files, selected, (project, source))
                self.assertEqual(source in hashes, selected, (project, source))
                self.assertEqual(files_qsf.count("set_global_assignment -name SYSTEMVERILOG_FILE " + source),
                                 int(selected), (project, source))
                if selected:
                    self.assertEqual(files[source], (build.RTL / "sh4" / source).read_bytes())
                    self.assertEqual(hashes[source], sha256(files[source]).hexdigest())
