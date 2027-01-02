"""Regression coverage for the CPU HDMI storage and MMU profile selection."""
import hashlib
from contextlib import redirect_stderr
from io import StringIO
from itertools import product
import json
from pathlib import Path
import shlex
import subprocess
import tempfile
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import cpu_capture
from scripts.input_identity import identities
from tests.test_dreamcast_no_jtag_loader import managed, records, OPTS, WET


def digest(data):
    return hashlib.sha256(data).hexdigest()


class CaptureFieldTests(unittest.TestCase):
    def test_playable_scanout_keeps_both_raster_modes(self):
        scanout = managed.menu.scanout(managed.ROOT)
        original = (managed.ROOT / "boards/de25nano/scanout/fes_de25_min_scanout.v").read_text()
        compact = cpu_capture.compact_scanout(scanout, original)
        for signal in ("mode_50_sys", "mode_50_pix", "mode_active_sync", "line_end_pix"):
            self.assertEqual([line for line in compact.splitlines() if signal in line],
                             [line for line in original.splitlines() if signal in line])
        latch = "if (pix_ce && frame_end_pix) begin\n                mode_50_pix <= mode_50_sync[1];"
        self.assertIn(latch, compact)
        self.assertIn("GRANT_END_LIMIT", compact)
        with self.assertRaisesRegex(ValueError, "scanout template"):
            cpu_capture.compact_scanout(scanout, original.replace(latch, ""))

    def test_field_source_and_writer(self):
        stub = ("    wire capture_running, pvr_vblank, field_start, capture_busy;\n"
                "    fes_de25_dreamcast_system console (\n"
                "        .pvr_field_number(),\n        .pvr_vblank(pvr_vblank)\n    );\n")
        generated = cpu_capture.connect_capture_field(stub + cpu_capture.capture_rtl(managed.dreamcast.instance))
        cpu_capture.verify_capture_field(generated)
        for original, broken in (("    wire pvr_field_number;\n", ""),
                                 (".pvr_field_number(pvr_field_number)", ".pvr_field_number()"),
                                 (".field_number(pvr_field_number)", ".field_number(pvr_vblank)")):
            with self.subTest(original=original):
                self.assertEqual(generated.count(original), 1)
                with self.assertRaisesRegex(ValueError, "PVR field"):
                    cpu_capture.verify_capture_field(generated.replace(original, broken))


class WriteResponseStorageTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.directory = Path(temporary.name)
        self.project = self.directory / "project"
        self.path = self.project / cpu_capture.WRITE_FIFO_NI
        self.path.parent.mkdir(parents=True)
        self.original = b"""        .FIFO_DEPTH          (WRITE_ACCEPTANCE_CAPABILITY),
        .USE_MEMORY_BLOCKS   (USE_MEMORY_BLOCKS),
    ) write_rsp_fifo (
        .FIFO_DEPTH          (READ_ACCEPTANCE_CAPABILITY),
        .USE_MEMORY_BLOCKS   (USE_MEMORY_BLOCKS),
    ) read_rsp_fifo (
"""
        self.expected = self.original.replace(b".USE_MEMORY_BLOCKS   (USE_MEMORY_BLOCKS),",
                                              b".USE_MEMORY_BLOCKS   (1),", 1)
        self.path.write_bytes(self.original)
        self.parent = self.project / "parent.v"
        self.parent.write_bytes(b"frozen parent")
        (self.directory / "generation.json").write_text("{}")
        for name, value in (
            ("WRITE_FIFO_SOURCE_HASHES", {
                cpu_capture.WRITE_FIFO_NI: digest(self.original),
                "parent.v": digest(b"frozen parent"),
            }),
            ("WRITE_FIFO_COMPILED_SHA256", digest(self.expected)),
        ):
            context = patch.object(cpu_capture, name, value)
            context.start()
            self.addCleanup(context.stop)

    def test_select_and_replay_only_write_memory(self):
        result = cpu_capture.write_response_storage(None, self.directory, apply=True)
        self.assertEqual(self.path.read_bytes(), self.expected)
        self.assertEqual(result["compiled_sha256"], digest(self.expected))
        self.assertEqual(cpu_capture.write_response_storage(None, self.directory), result)
        with self.assertRaises(ValueError):
            cpu_capture.write_response_storage(None, self.directory, apply=True)

    def test_reject_changed_parent_before_mutation(self):
        self.parent.write_bytes(b"changed")
        with self.assertRaisesRegex(ValueError, "generated source differs"):
            cpu_capture.write_response_storage(None, self.directory, apply=True)
        self.assertEqual(self.path.read_bytes(), self.original)

    def test_reject_replaced_compiled_bytes_or_receipt(self):
        cpu_capture.write_response_storage(None, self.directory, apply=True)
        self.path.write_bytes(self.original)
        with self.assertRaisesRegex(ValueError, "source or generation receipt differs"):
            cpu_capture.write_response_storage(None, self.directory)
        self.path.write_bytes(self.expected)
        (self.directory / "generation.json").write_text("{}")
        with self.assertRaisesRegex(ValueError, "source or generation receipt differs"):
            cpu_capture.write_response_storage(None, self.directory)


class CpuHdmiProfileTests(unittest.TestCase):
    def test_playable_target_is_fixed_and_requires_independent_admission(self):
        flags = [*OPTS, *WET, "--holly-city", "--lean-telemetry", "--no-jtag-loader", "--playable"]
        for action, extra in (("build", []), ("build", ["--package"]), ("synth", ["--stub-serial"]),
                              ("synth", ["--no-user-break"]), ("synth", ["--seed", "5"]),
                              ("synth", ["--gapc-diagnostic"]), ("synth", ["--package"])):
            with self.subTest(action=action, extra=extra), redirect_stderr(StringIO()), self.assertRaises(SystemExit):
                managed.parse_args([action, *flags, "--cpu-hdmi", "--city-preserve-ta-reset", *extra])
        for single in ("--cpu-hdmi", "--city-preserve-ta-reset"):
            with self.subTest(single=single), redirect_stderr(StringIO()), self.assertRaises(SystemExit):
                managed.parse_args(["synth", *flags, single])

    def test_playable_design_cannot_reuse_measurement_or_skip_fitted_review(self):
        record, wet, _ = records()
        options = dict(wet, lean_telemetry=True, jtag_loader=False, mmu_off=True,
                       mmu_cam_m20k=False, cpu_hdmi=True)
        measurement = record(**options)
        raw = record(**options, playable=True)
        self.assertNotEqual(managed.build_identity(raw), managed.build_identity(measurement))
        signoff = managed.signoff
        fields = json.loads(raw)
        self.assertTrue(signoff.record_playable_profile(fields))
        self.assertTrue(signoff.record_audio(fields))
        with self.assertRaises(ValueError):
            signoff.record_wet_profile(fields, diagnostic_only=True)
        with self.assertRaises(ValueError):
            signoff.record_playable_profile(json.loads(measurement))
        marked = json.loads(measurement)
        marked["parameters"][signoff.PLAYABLE_KEY] = signoff.PLAYABLE_PROFILE
        with self.assertRaisesRegex(ValueError, "identities"):
            signoff.record_playable_profile(marked)
        with self.assertRaisesRegex(ValueError, "independent package admission"):
            managed.package_manifest(raw, Path("unused.rbf"), wip=True, live_video=True,
                                     timing={"all_reported_timing_pass": True})
        # Rebuild the hashes on each variant to exercise the profile checks too.
        for key, value in ((signoff.PLAYABLE_KEY, "unknown"), ("diagnostic", True),
                           (managed.dreamcast.STUB_SERIAL_KEY, True), (managed.dreamcast.NO_USER_BREAK_KEY, True),
                           (managed.GAPC_RECORD_KEY, False), (cpu_capture.KEY, "unknown"),
                           (cpu_capture.WRITE_FIFO_KEY, "registers"), ("dreamcast_hps_read_fifo", "ram"),
                           ("minimal_scanout", False), ("holly_clock_hz", 90_000_000),
                           (managed.LOADER_HOST_KEY, "JTAG"), (managed.holly_city.BURST_KEY, "unknown"),
                           ("dreamcast_audio", "unknown"), ("seed", 3)):
            with self.subTest(key=key):
                changed = json.loads(raw)
                changed["parameters"][key] = value
                changed["identities"] = identities(changed)
                with self.assertRaises(ValueError):
                    signoff.record_playable_profile(changed)

    def test_cpu_hdmi_make_targets_select_the_same_checked_seed4_profile(self):
        for action, target in product(("project", "synth"), ("cpu-hdmi", "playable")):
            with self.subTest(action=action, target=target):
                command = subprocess.check_output(
                    ["make", "--no-print-directory", "-n", f"{action}-{target}",
                     "PYTHON=python3", "VENDOR_ARCHIVE=fixture.zip", "BUILD_DIR=unused",
                     "QUARTUS_LICENSE_FILE=fixture.dat"],
                    cwd=managed.dreamcast.HERE, text=True)
                argv = shlex.split(command.replace("\\\n", " "))
                self.assertEqual(argv.count("managed.py"), 1)
                args = managed.parse_args(argv[argv.index("managed.py") + 1:])
                self.assertEqual(args.action, action)
                self.assertEqual(args.seed, 4)
                self.assertEqual(args.wet_wip_profile, managed.WET_WIP_PROFILE)
                self.assertTrue(args.cpu_hdmi and args.mmu_off and args.lean_telemetry and
                                args.holly_city and args.city_preserve_ta_reset and args.no_jtag_loader)
                self.assertEqual(args.playable, target == "playable")
                self.assertFalse(args.package or args.stub_serial or args.no_user_break)
                if action == "synth":
                    self.assertIn("run --edition pro", command)
                    self.assertIn("--cap-minutes", argv)
                    self.assertEqual(args.license_file, Path("fixture.dat"))
                else:
                    self.assertNotIn("quartus_jobs.py", command)

    def test_playable_qsf_excludes_measurement_even_before_ip_generation(self):
        playable, before, after = managed.burst_assignments(True)
        baseline, old_before, old_after = managed.burst_assignments(False)
        self.assertNotEqual(before, old_before)
        self.assertNotEqual(after, old_after)
        self.assertEqual(playable, b"set_global_assignment -name VERILOG_MACRO FES_DC_PLAYABLE=1\n" + baseline)
        prefix = (managed.GAPC_NATIVE_OLD_OPT + "\n").encode()
        for block in (baseline, playable + playable, playable.replace(b"PLAYABLE=1", b"PLAYABLE=0")):
            with self.subTest(block=block), self.assertRaises(ValueError):
                managed.gapc_native_qsf(prefix + block, prefix + block, cpu_hdmi=True, playable=True)

    def test_cpu_hdmi_cannot_use_unreviewed_export(self):
        record, wet, _ = records()
        raw = record(**wet, lean_telemetry=True, jtag_loader=False,
                     mmu_off=True, mmu_cam_m20k=False, cpu_hdmi=True)
        with self.assertRaisesRegex(ValueError, "independent package admission"):
            managed.package_manifest(raw, Path("unused.rbf"), wip=True, live_video=True)

    def test_cpu_hdmi_defaults_to_direct_translation_with_ram_write_fifo(self):
        flags = [*OPTS, *WET, "--holly-city", "--lean-telemetry", "--no-jtag-loader"]
        native = managed.parse_args(["synth", *flags])
        self.assertFalse(native.mmu_off)
        self.assertTrue(native.mmu_cam_m20k)
        selected = managed.parse_args(["synth", *flags, "--cpu-hdmi"])
        self.assertTrue(selected.mmu_off)
        self.assertFalse(selected.mmu_cam_m20k)
        record, wet, _ = records()
        parameters = json.loads(record(**wet, lean_telemetry=True,
                                       jtag_loader=False, mmu_off=True, mmu_cam_m20k=False,
                                       cpu_hdmi=True))["parameters"]
        self.assertEqual(parameters[managed.dreamcast.MMU_OFF_KEY], managed.dreamcast.MMU_OFF_POLICY)
        self.assertEqual(parameters[cpu_capture.WRITE_FIFO_KEY], cpu_capture.WRITE_FIFO_POLICY)
        self.assertEqual(parameters["dreamcast_hps_read_fifo"], cpu_capture.FIFO_POLICY)
