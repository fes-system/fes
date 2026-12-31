import hashlib
import struct
import sys
import tomllib
import unittest
from pathlib import Path

MISTEROSS = Path(__file__).resolve().parents[1]
if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))

from boards.de25nano.package import core_package as de25_cp
from scripts import core_package as std_cp
from scripts import mister_port


def _base_manifest(fmt=6):
    return {
        "format": fmt,
        "core": {
            "id": "mister.neogeo",
            "name": "Neo Geo",
            "description": "Neo Geo port",
            "version": "1.0.0",
        },
        "target": {
            "platform": "de25_nano",
            "device": "A5EB013BB23BE4SCS",
            "programming_profile": "de25-mister-shell-v1",
        },
        "payload": {
            "file": "core.rbf",
            "size": 7,
            "sha256": hashlib.sha256(b"payload").hexdigest(),
        },
        "abi": {"id": "fes.mister-shell", "major": 1, "minor": 9},
        "interfaces": [{"id": "fes.gamepad", "major": 1, "minor": 0, "required": True}],
        "build": {
            "id": "a" * 32,
            "repository": "https://github.com/fes-system/fes",
            "revision": "b" * 40,
            "recipe_sha256": "c" * 64,
            "toolchain": "quartus-pro-26.3",
        },
        "media": {
            "slots": [
                {
                    "id": "cart",
                    "kind": "cartridge",
                    "transport": "rom-load",
                    "target_index": 0,
                    "required": True,
                    "hot_swap": False,
                    "writable": False,
                    "extensions": [".neo", ".zip"],
                    "min_bytes": 1024,
                    "max_bytes": 134217728,
                    "format": "neo",
                    "icon": "neogeo-cart",
                },
                {
                    "id": "disk0",
                    "kind": "disk",
                    "transport": "removable",
                    "target_index": 1,
                    "required": False,
                    "hot_swap": True,
                    "writable": True,
                    "extensions": [".dsk"],
                    "min_bytes": 1024,
                    "max_bytes": 2097152,
                },
            ]
        },
        "firmware": {
            "slots": [
                {
                    "id": "neogeo_bios",
                    "required": True,
                    "delivery": "mister-neogeo-pack",
                    "when_extensions": [".neo", ".zip"],
                    "region_keyed": True,
                    "files": [
                        {
                            "role": "system",
                            "target_index": 0,
                            "candidates": ["sp-s2.sp1", "neo-epo.sp1"],
                            "sizes": [131072],
                        },
                        {
                            "role": "lo",
                            "target_index": 1,
                            "candidates": ["000-lo.lo"],
                            "sizes": [65536, 131072],
                        },
                    ],
                }
            ]
        },
    }


class Format6SlotsTests(unittest.TestCase):
    def test_format6_encode_roundtrip_and_identity(self):
        for mod in (de25_cp, std_cp):
            with self.subTest(module=mod.__name__):
                fields = _base_manifest(6)
                encoded = mod.encode_manifest(fields)
                parsed = tomllib.loads(encoded.decode("utf-8"))
                self.assertEqual(parsed["format"], 6)
                self.assertEqual(parsed["media"], fields["media"])
                self.assertEqual(parsed["firmware"], fields["firmware"])

                payload = b"payload"
                want = hashlib.sha256(b"FES-CORE-PACKAGE-6\n")
                want.update(struct.pack("<Q", len(encoded)))
                want.update(encoded)
                want.update(struct.pack("<Q", len(payload)))
                want.update(payload)
                self.assertEqual(mod.package_identity(encoded, payload, format_version=6), want.hexdigest())

                with self.assertRaises(mod.PackageError):
                    mod.encode_manifest(_base_manifest(2))

    def test_a_firmware_slot_can_be_a_snes_chip(self):
        for mod in (de25_cp, std_cp):
            with self.subTest(module=mod.__name__):
                fields = _base_manifest(6)
                for delivery in ("mister-snes-chip", "mister-snes-chip-optional"):
                    fields["firmware"]["slots"][0]["delivery"] = delivery
                    parsed = tomllib.loads(mod.encode_manifest(fields).decode("utf-8"))
                    self.assertEqual(parsed["firmware"], fields["firmware"])
                fields["firmware"]["slots"][0]["delivery"] = "mister-other-chip"
                with self.assertRaises(mod.PackageError):
                    mod.encode_manifest(fields)

    def test_format6_cpu_slots_roundtrip_and_rejections(self):
        for mod in (de25_cp, std_cp):
            with self.subTest(module=mod.__name__):
                fields = _base_manifest(6)
                fields["cpu"] = {
                    "abi": "fes.appcore.v1",
                    "slots": {
                        "perf0": {"mode": "off"},
                        "eff0": {
                            "mode": "pipeline",
                            "routines": ["fes.routine.usb_input", "fes.routine.ata_paged", "fes.routine.audio_fifo"],
                            "max_step_us": 250,
                        },
                    },
                }
                encoded = mod.encode_manifest(fields)
                parsed = tomllib.loads(encoded.decode("utf-8"))
                self.assertEqual(parsed["cpu"], fields["cpu"])

                # Format 2 with [cpu] must fail.
                f2 = _base_manifest(2)
                f2["cpu"] = fields["cpu"]
                with self.assertRaises(mod.PackageError):
                    mod.encode_manifest(f2)

                # DE10 with [cpu] must fail.
                de10 = _base_manifest(6)
                de10["target"] = {"platform": "de10_nano", "device": "5CSEBA6U23I7", "programming_profile": "de10-linux-v1"}
                de10["cpu"] = {"abi": "fes.appcore.v1"}
                with self.assertRaises(mod.PackageError):
                    mod.encode_manifest(de10)

                # Empty slots, duplicate routine, helper in pipeline, orphaned helper, bad step_us.
                bad_cpus = [
                    {"abi": "fes.appcore.v2"},
                    {"abi": "fes.appcore.v1", "slots": {}},
                    {"abi": "fes.appcore.v1", "slots": {"perf0": {"mode": "exclusive", "routine": "fes.routine.hdmi_scanout"}}},
                    {"abi": "fes.appcore.v1", "slots": {"eff0": {"mode": "pipeline", "routines": ["fes.routine.hdmi_helper"]}}},
                    {"abi": "fes.appcore.v1", "slots": {"perf1": {"mode": "off"}, "perf0": {"mode": "exclusive", "routine": "fes.routine.hdmi_helper"}}},
                    {"abi": "fes.appcore.v1", "slots": {"eff0": {"mode": "pipeline", "routines": ["fes.routine.usb_input"], "max_step_us": 5}}},
                ]
                for bad in bad_cpus:
                    bad_fields = _base_manifest(6)
                    bad_fields["cpu"] = bad
                    with self.assertRaises(mod.PackageError, msg=repr(bad)):
                        mod.encode_manifest(bad_fields)

    def test_port_toml_accepts_media_and_firmware(self):
        raw = """
version = 1
core_id = "mister.neogeo"
project = "NeoGeo"
system = "neogeo"
label = "Neo Geo"
core_class = "arcade"
standing = "supported"
upstream_repo = "https://github.com/MiSTer-devel/NeoGeo_MiSTer"

[[interfaces]]
id = "fes.mister-shell"
major = 1
minor = 9

[media_profile]
extensions = [".neo", ".zip"]

[[media.slots]]
id = "cart"
kind = "cartridge"
transport = "rom-load"
target_index = 0
required = true
hot_swap = false
writable = false
extensions = [".neo", ".zip"]
min_bytes = 1024
max_bytes = 134217728
icon = "neogeo-cart"

[[firmware.slots]]
id = "neogeo_bios"
required = true
delivery = "mister-neogeo-pack"

[[firmware.slots.files]]
role = "system"
target_index = 0
candidates = ["sp-s2.sp1", "neo-epo.sp1"]
sizes = [131072]

[[firmware.slots.files]]
role = "lo"
target_index = 1
candidates = ["000-lo.lo"]
sizes = [65536, 131072]
"""
        meta = mister_port.parse_metadata(raw.encode("utf-8"), core_id="mister.neogeo")
        self.assertEqual(len(meta["media"]["slots"]), 1)
        self.assertEqual(len(meta["firmware"]["slots"][0]["files"]), 2)


if __name__ == "__main__":
    unittest.main()
