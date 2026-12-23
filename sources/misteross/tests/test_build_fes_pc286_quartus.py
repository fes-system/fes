# SPDX-License-Identifier: MIT
"""The fixed-profile AT signs the same firmware, CPU and interfaces it runs."""

import json
from pathlib import Path
import tempfile
import tomllib
import unittest

from scripts import build_fes_pc286_quartus as producer
from scripts import pc286_diagnostic as project
from scripts.export_core_package import build_identity
from scripts.source_closure import covered


class Pc286Package(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.record = producer.create_build_record(
            producer.ROOT, "https://github.com/fes-system/fes", "1" * 40,
            {"quartus": "fixture", "yosys": "fixture"}, execution={"toolchain": "quartus"})

    def test_record_covers_both_elaborations_and_the_checked_board(self):
        record = json.loads(self.record)
        self.assertEqual(record["parameters"]["guest_clock_hz"], 12000000)
        for path in (*project.STEP_SOURCES, *project.MACHINE, *project.SHELL,
                     "scripts/pc286_pipeline.py", "scripts/pc286_diagnostic.py",
                     "scripts/build_pc286_vgabios.py", "cores/fes-pc286/sim/bootstrap.S",
                     "cores/fes-pc286/firmware/fes_at286/post286.inc",
                     "cores/fes-pc286/firmware/fes_at286/COPYING",
                     "cores/fes-pc286/firmware/fes_at286/vga.lock",
                     "cores/fes-pc386/firmware/fes_at/vga.asm",
                     "cores/fes-pc386/firmware/fes_at/font.py",
                     "cores/fes-pc386/firmware/fes_at/COPYING",
                     "scripts/test_fes_i386_test386.py",
                     "cores/fes-pc286/sim/pc286_lockstep.sv", "cores/fes-pc286/rtl/pc286_pipeline.sv"):
            self.assertTrue(covered(path, record["source_roots"]), path)
            self.assertIn(path, record["source_inputs"])
        self.assertIn("read_slang", project.canonical_elaboration())
        self.assertIn("read_json /dev/stdin", project.canonical_elaboration())
        self.assertNotIn(str(producer.ROOT), project.canonical_elaboration())

    def test_only_the_installable_project_embeds_an_id(self):
        design = build_identity(self.record)
        qsf = project.qsf(build_id=design, seed=3, threads=2)
        self.assertIn("FES_PC286_BUILD_ID=128'h" + design, qsf)
        self.assertIn("GENERATE_RBF_FILE ON", qsf)
        self.assertIn('LAST_QUARTUS_VERSION "17.0.2 Lite Edition"', qsf)
        self.assertIn("SEED 3\n", qsf)
        self.assertNotIn("GENERATE_RBF_FILE ON", project.qsf())
        for bad in ("0" * 32, design[:31], design + "0", "x" * 32):
            with self.assertRaises(ValueError):
                project.qsf(build_id=bad)

    def test_manifest_binds_ata_without_386_settings(self):
        with tempfile.TemporaryDirectory() as work:
            payload = Path(work) / "core.rbf"
            payload.write_bytes(b"fixture")
            fields = tomllib.loads(producer.manifest(self.record, payload).decode())
            self.assertEqual("fes.pc286", fields["core"]["id"])
            self.assertEqual(fields["build"]["id"], build_identity(self.record))
            self.assertEqual(fields["source"]["license"], "GPL-3.0-only")
            self.assertIn(fields["build"]["revision"], fields["source"]["notice"])
            self.assertEqual(fields["abi"], {"id": "fes.computer", "major": 1, "minor": 1})
            self.assertIn("/firmware/fes_at/COPYING", fields["source"]["notice"])
            self.assertIn("/firmware/fes_at286/COPYING", fields["source"]["notice"])
            self.assertEqual({i["id"] for i in fields["interfaces"] if i["required"]},
                             {"fes.video.fixed-720p60", "fes.keyboard.events", "fes.memory.hps-ddr",
                              "fes.video.session-display", "fes.fabric.video.display-plane",
                              "fes.audio.pcm-s16-stereo-48k", "fes.media.ata-disk"})
            selection = json.loads(self.record)
            selection["parameters"]["selection_only"] = True
            with self.assertRaises(producer.board.BuildError):
                producer.manifest(json.dumps(selection).encode(), payload)

    def test_rejects_rom_drift_even_if_source_did_not_change(self):
        with tempfile.TemporaryDirectory() as work:
            root = Path(work)
            rom = root / "build/firmware/pc286/pc286-rom.hex"
            rom.parent.mkdir(parents=True)
            files = {"bios": root / "bios.bin", "vgabios": root / "vgabios.bin", "rom_hex": rom}
            for name, path in files.items():
                path.write_bytes(name.encode())
            record = json.loads(self.record)
            record["parameters"]["firmware"] = json.dumps({k: producer.sha(v) for k, v in files.items()})
            producer.verify_firmware(root, root, json.dumps(record))
            for name, path in files.items():
                path.write_bytes(b"changed")
                with self.assertRaises(producer.board.BuildError):
                    producer.verify_firmware(root, root, json.dumps(record))
                path.write_bytes(name.encode())
