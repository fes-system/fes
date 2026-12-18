"""Regression coverage for the CPU HDMI storage and MMU profile selection."""
import hashlib
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import cpu_capture
from tests.test_dreamcast_no_jtag_loader import managed, records, OPTS, WET


def digest(data):
    return hashlib.sha256(data).hexdigest()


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
    def test_cpu_hdmi_defaults_to_direct_translation_with_ram_write_fifo(self):
        flags = [*OPTS, *WET, "--holly-city", "--minimal-scanout", "--lean-telemetry", "--no-jtag-loader"]
        native = managed.parse_args(["synth", *flags])
        self.assertFalse(native.mmu_off)
        self.assertTrue(native.mmu_cam_m20k)
        selected = managed.parse_args(["synth", *flags, "--cpu-hdmi"])
        self.assertTrue(selected.mmu_off)
        self.assertFalse(selected.mmu_cam_m20k)
        record, wet, _ = records()
        parameters = json.loads(record(**wet, minimal_scanout=True, lean_telemetry=True,
                                       jtag_loader=False, mmu_off=True, mmu_cam_m20k=False,
                                       cpu_hdmi=True))["parameters"]
        self.assertEqual(parameters[managed.dreamcast.MMU_OFF_KEY], managed.dreamcast.MMU_OFF_POLICY)
        self.assertEqual(parameters[cpu_capture.WRITE_FIFO_KEY], cpu_capture.WRITE_FIFO_POLICY)
        self.assertEqual(parameters["dreamcast_hps_read_fifo"], cpu_capture.FIFO_POLICY)
