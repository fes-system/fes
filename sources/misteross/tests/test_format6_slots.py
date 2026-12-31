import hashlib
import struct
import sys
import tempfile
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

    def test_format6_appcore_3member_and_reseal(self):
        def build_minimal_elf(name: str, *, has_run=True, has_step=True, has_irq=True, tag=0) -> bytes:
            text_va, ro_va, rw_va = 0x0, 0x1000, 0x2000
            insns = [0xD503201F]  # NOP at offset 0 so pointers are non-zero
            def add_fn(body):
                addr = text_va + len(insns) * 4
                insns.extend(body)
                return addr
            run_a = add_fn([0xD503201F] * tag + [0xD65F03C0]) if has_run else 0
            step_a = add_fn([0x52800000, 0xD65F03C0]) if has_step else 0
            irq_a = add_fn([0xD65F03C0]) if has_irq else 0
            text_bytes = struct.pack(f"<{len(insns)}I", *insns)
            ro_bytes = name.encode("ascii") + b"\0"
            vt = bytearray(48)
            struct.pack_into("<II", vt, 0, 1, 0)
            relocs = []
            for idx, fn in enumerate((0, run_a, step_a, 0, irq_a)):
                if fn:
                    relocs.append((rw_va + 8 + idx * 8, 1027, fn))
            exp_va = rw_va + 48
            exp_bytes = struct.pack("<QQ", 0, 0)
            relocs.append((exp_va, 1027, ro_va))
            relocs.append((exp_va + 8, 1027, rw_va))
            rw_bytes = bytes(vt) + exp_bytes
            rela_bytes = b"".join(struct.pack("<QQq", o, t, a) for o, t, a in relocs)
            shstr = b"\0.text\0.rodata\0.data\0.rela.dyn\0.fes_appcore_exports\0.shstrtab\0"
            off_text, off_ro, off_rw = 0x1000, 0x2000, 0x3000
            out = bytearray(0x4000)
            out[off_text : off_text + len(text_bytes)] = text_bytes
            out[off_ro : off_ro + len(ro_bytes)] = ro_bytes
            out[off_rw : off_rw + len(rw_bytes)] = rw_bytes
            off_rela = len(out)
            out.extend(rela_bytes)
            off_shstr = len(out)
            out.extend(shstr)
            while len(out) % 8:
                out.append(0)
            shoff = len(out)
            shdrs = [
                struct.pack("<IIQQQQIIQQ", 0, 0, 0, 0, 0, 0, 0, 0, 0, 0),
                struct.pack("<IIQQQQIIQQ", 1, 1, 6, text_va, off_text, len(text_bytes), 0, 0, 4, 0),
                struct.pack("<IIQQQQIIQQ", 7, 1, 2, ro_va, off_ro, len(ro_bytes), 0, 0, 1, 0),
                struct.pack("<IIQQQQIIQQ", 15, 1, 3, rw_va, off_rw, len(rw_bytes), 0, 0, 8, 0),
                struct.pack("<IIQQQQIIQQ", 21, 4, 0, 0, off_rela, len(rela_bytes), 0, 0, 8, 24),
                struct.pack("<IIQQQQIIQQ", 31, 1, 3, exp_va, off_rw + 48, 16, 0, 0, 8, 16),
                struct.pack("<IIQQQQIIQQ", 52, 3, 0, 0, off_shstr, len(shstr), 0, 0, 1, 0),
            ]
            out.extend(b"".join(shdrs))
            phdrs = [
                struct.pack("<IIQQQQQQ", 1, 5, off_text, text_va, text_va, len(text_bytes), len(text_bytes), 0x1000),
                struct.pack("<IIQQQQQQ", 1, 4, off_ro, ro_va, ro_va, len(ro_bytes), len(ro_bytes), 0x1000),
                struct.pack("<IIQQQQQQ", 1, 6, off_rw, rw_va, rw_va, len(rw_bytes), len(rw_bytes), 0x1000),
            ]
            ehdr = struct.pack(
                "<16sHHIQQQIHHHHHH",
                b"\x7fELF\x02\x01\x01" + b"\0" * 9,
                3, 183, 1, 0, 64, shoff, 0, 64, 56, 3, 64, 7, 6,
            )
            out[0:64] = ehdr
            out[64 : 64 + 3 * 56] = b"".join(phdrs)
            return bytes(out)

        elf_a = build_minimal_elf("coproc", tag=0)
        elf_b = build_minimal_elf("coproc", tag=2)
        payload = b"payload"
        fields = _base_manifest(6)
        fields["interfaces"].append({"id": "fes.fabric.de25-hps-window", "major": 1, "minor": 0, "required": True})
        fields["interfaces"].append({"id": "fes.fabric.de25-coherent-arena", "major": 1, "minor": 0, "required": True})
        fields["cpu"] = {
            "abi": "fes.appcore.v1",
            "slots": {
                "perf1": {"mode": "exclusive", "routine": "fes.routine.hdmi_scanout"},
                "perf0": {"mode": "exclusive", "routine": "custom:coproc"},
                "eff0": {"mode": "pipeline", "routines": ["fes.routine.usb_input", "fes.routine.audio_fifo"], "max_step_us": 100},
            },
            "binary": {
                "file": "appcore.elf",
                "size": len(elf_a),
                "sha256": hashlib.sha256(elf_a).hexdigest(),
                "scratch_bytes": 65536,
                "shared_bytes": 65536,
                "jit_bytes": 65536,
                "jit_exec_slots": ["perf0"],
            },
            "fpga_coupling": {
                "mmio_aperture": "core-64k",
                "burst_window": True,
                "hps_window_slice": {"offset": 0x02000000, "bytes": 65536},
                "coherent_bytes": 262144,
                "fpga_irqs": [{"line": 5, "target": "perf0", "trigger": "edge", "mode": "vector"}],
            },
        }
        arch_a = std_cp.build_format6_archive(fields, payload, elf_a)
        with tempfile.TemporaryDirectory() as td:
            pa = Path(td) / "a.fcore"
            pb = Path(td) / "b.fcore"
            pa.write_bytes(arch_a)
            for mod in (std_cp, de25_cp):
                pkg_a = mod.read_package(pa)
                self.assertEqual(pkg_a.appcore_bytes, elf_a)
                self.assertEqual(pkg_a.fields["cpu"]["fpga_coupling"]["mmio_aperture"], "core-64k")
            arch_b = std_cp.reseal_format6_appcore(pa, elf_b)
            pb.write_bytes(arch_b)
            pkg_a = std_cp.read_package(pa)
            pkg_b = std_cp.read_package(pb)
            self.assertNotEqual(pkg_a.package_id, pkg_b.package_id)
            self.assertEqual(pkg_a.fields["payload"]["sha256"], pkg_b.fields["payload"]["sha256"])
            self.assertEqual(pkg_a.fields["build"]["id"], pkg_b.fields["build"]["id"])

        # Negative: custom without binary, missing on_irq for vector slot, hps_window without interface.
        bad_no_bin = _base_manifest(6)
        bad_no_bin["cpu"] = {"abi": "fes.appcore.v1", "slots": {"perf0": {"mode": "exclusive", "routine": "custom:coproc"}}}
        with self.assertRaises(std_cp.PackageError):
            std_cp.encode_manifest(bad_no_bin)
        no_irq = build_minimal_elf("coproc", has_irq=False)
        bad_irq_fields = tomllib.loads(std_cp.encode_manifest(fields).decode("utf-8"))
        bad_irq_fields["cpu"]["binary"]["size"] = len(no_irq)
        bad_irq_fields["cpu"]["binary"]["sha256"] = hashlib.sha256(no_irq).hexdigest()
        with self.assertRaises(std_cp.PackageError):
            std_cp.build_format6_archive(bad_irq_fields, payload, no_irq)

        # Negative Phase 3 cross-checks: jit_exec_slots on builtin slot, presenter with hdmi_scanout.
        bad_jit_slot = tomllib.loads(std_cp.encode_manifest(fields).decode("utf-8"))
        bad_jit_slot["cpu"]["binary"]["jit_exec_slots"] = ["eff0"]
        with self.assertRaises(std_cp.PackageError):
            std_cp.encode_manifest(bad_jit_slot)

        # Negative Phase 4 cross-check: coherent_bytes > 0 without fes.fabric.de25-coherent-arena 1.x.
        bad_coh = tomllib.loads(std_cp.encode_manifest(fields).decode("utf-8"))
        bad_coh["interfaces"] = [i for i in bad_coh["interfaces"] if i["id"] != "fes.fabric.de25-coherent-arena"]
        with self.assertRaises(std_cp.PackageError):
            std_cp.encode_manifest(bad_coh)

        bad_presenter = _base_manifest(6)
        bad_presenter["cpu"] = {
            "abi": "fes.appcore.v1",
            "slots": {
                "perf1": {"mode": "exclusive", "routine": "custom:coproc", "scanout_role": "presenter"},
                "perf0": {"mode": "exclusive", "routine": "fes.routine.hdmi_scanout"},
            },
            "binary": {
                "file": "appcore.elf",
                "size": len(elf_a),
                "sha256": hashlib.sha256(elf_a).hexdigest(),
                "scratch_bytes": 4096,
                "shared_bytes": 4096,
            },
        }
        with self.assertRaises(std_cp.PackageError):
            std_cp.encode_manifest(bad_presenter)

        ok_presenter = _base_manifest(6)
        ok_presenter["cpu"] = {
            "abi": "fes.appcore.v1",
            "slots": {
                "perf1": {"mode": "exclusive", "routine": "custom:coproc", "scanout_role": "presenter"},
                "perf0": {"mode": "off"},
                "eff0": {"mode": "pipeline", "routines": ["fes.routine.usb_input", "fes.routine.audio_fifo"]},
            },
            "binary": {
                "file": "appcore.elf",
                "size": len(elf_a),
                "sha256": hashlib.sha256(elf_a).hexdigest(),
                "scratch_bytes": 4096,
                "shared_bytes": 4096,
            },
        }
        self.assertIn(b"scanout_role = \"presenter\"", std_cp.encode_manifest(ok_presenter))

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
