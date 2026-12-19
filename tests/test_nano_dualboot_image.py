"""Host C unit tests, trampoline ELF checks, and end-to-end dual-boot SD assembly tests."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import struct
import subprocess
import tempfile
import unittest
from unittest import mock

import dualboot_image as builder
import dualboot_image_verify as verifier

ROOT = Path(__file__).resolve().parents[1]
DUALBOOT_DIR = ROOT / "platform/embedded/dualboot"
FIRMWARE_DIR = ROOT / "platform/embedded/firmware"
SECTOR = 512


def _dt_bytes(hex_str):
    return "[" + " ".join(hex_str[i : i + 2] for i in range(0, len(hex_str), 2)) + "]"


def _compile_its(dtc, tmp_dir, name, dts_text):
    dts = tmp_dir / (name + ".dts")
    dtb = tmp_dir / (name + ".itb")
    dts.write_text("/dts-v1/;\n" + dts_text)
    subprocess.run([dtc, "-q", "-I", "dts", "-O", "dtb", "-o", str(dtb), str(dts)], check=True)
    return dtb.read_bytes()


def _create_synthetic_linux_sd_image(path, linux_fit, *, p1_start=2048, p1_sectors=65536, p2_start=70000, p2_sectors=8192):
    total_sectors = p2_start + p2_sectors
    path.write_bytes(b"")
    with path.open("r+b") as f:
        f.truncate(total_sectors * SECTOR)
        mbr = bytearray(SECTOR)
        struct.pack_into("<B3sB3sII", mbr, 446, 0x80, b"\x00\x00\x00", 0x0B, b"\x00\x00\x00", p1_start, p1_sectors)
        struct.pack_into("<B3sB3sII", mbr, 462, 0x00, b"\x00\x00\x00", 0x83, b"\x00\x00\x00", p2_start, p2_sectors)
        mbr[510:512] = b"\x55\xaa"
        f.seek(0)
        f.write(mbr)
        p2_sentinel = (b"LINUX_EXT4_ROOTFS_SENTINEL_V1___" * 16) * p2_sectors
        f.seek(p2_start * SECTOR)
        f.write(p2_sentinel)

    with tempfile.TemporaryDirectory(prefix="fes-mkfat-") as tmp:
        tmp_dir = Path(tmp)
        part = tmp_dir / "p1.img"
        with part.open("wb") as f:
            f.truncate(p1_sectors * SECTOR)
        subprocess.run(["mkfs.fat", "-F", "32", "-n", "FESDATA", str(part)], check=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        subprocess.run(["mmd", "-i", str(part), "::/fogcast", "::/fogcast/releases"], check=True)
        files = {
            "u-boot.itb": linux_fit,
            "boot.scr.uimg": b"boot-script-uimg-fixture",
            "Image": b"linux-kernel-image-fixture",
            "socfpga_agilex5_de25_nano.dtb": b"linux-board-dtb-fixture",
            "idle.rbf": b"idle-rbf-fixture",
            "fogcast/agent.toml": b'target_id = "de25"\n',
            "fogcast/releases/img1.img": b"release-ext4-fixture",
        }
        for idx, (rel, content) in enumerate(sorted(files.items())):
            src = tmp_dir / f"src-{idx}"
            src.write_bytes(content)
            subprocess.run(["mcopy", "-i", str(part), str(src), "::/" + rel], check=True)
        with path.open("r+b") as f:
            f.seek(p1_start * SECTOR)
            f.write(part.read_bytes())
    return bytes((b"LINUX_EXT4_ROOTFS_SENTINEL_V1___" * 16) * p2_sectors)


class DualBootHostAndImageTests(unittest.TestCase):
    def test_host_c_trampoline_and_selector_ubsan(self):
        gcc = shutil.which("gcc") or shutil.which("cc")
        if not gcc:
            self.skipTest("host C compiler absent")
        with tempfile.TemporaryDirectory(prefix="fes-dualboot-c-") as tmp:
            tmp_dir = Path(tmp)
            tramp_bin = tmp_dir / "trampoline_test"
            subprocess.run([
                gcc, "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror",
                "-fsanitize=undefined", "-fno-sanitize-recover=all",
                "-I" + str(DUALBOOT_DIR),
                "-I" + str(DUALBOOT_DIR / "trampoline"),
                "-I" + str(FIRMWARE_DIR),
                str(DUALBOOT_DIR / "trampoline/tests/trampoline_test.c"),
                str(DUALBOOT_DIR / "trampoline/trampoline_core.c"),
                str(DUALBOOT_DIR / "trampoline/trampoline_splash.c"),
                str(FIRMWARE_DIR / "nano_cold.c"),
                "-o", str(tramp_bin),
            ], check=True)
            res = subprocess.run([str(tramp_bin)], check=True, capture_output=True, text=True)
            self.assertIn("trampoline_test: PASS", res.stdout)

            sel_bin = tmp_dir / "selector_test"
            subprocess.run([
                gcc, "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror",
                "-fsanitize=undefined", "-fno-sanitize-recover=all",
                "-I" + str(DUALBOOT_DIR),
                "-I" + str(DUALBOOT_DIR / "uboot"),
                str(DUALBOOT_DIR / "uboot/tests/selector_test.c"),
                str(DUALBOOT_DIR / "uboot/selector.c"),
                "-o", str(sel_bin),
            ], check=True)
            res = subprocess.run([str(sel_bin)], check=True, capture_output=True, text=True)
            self.assertIn("selector_test: PASS", res.stdout)

    def test_trampoline_aarch64_static_non_pie_build(self):
        if not shutil.which("aarch64-linux-gnu-gcc"):
            self.skipTest("aarch64-linux-gnu-gcc absent")
        (ROOT / "out").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / "out", prefix="fes-trampoline-build-") as tmp:
            out = Path(tmp) / "trampoline"
            subprocess.run([
                "python3", str(DUALBOOT_DIR / "trampoline/build.py"), "--output", str(out),
            ], env={**os.environ, "FES_EXPERIMENTAL_DE25_EMBEDDED": "1"}, check=True)
            receipt = json.loads((out / "result.json").read_text())
            self.assertTrue((out / "dualboot-trampoline.bin").is_file())
            self.assertTrue((out / "dualboot-trampoline.elf").is_file())
            self.assertLessEqual(receipt["trampoline_bin_size"], 0xA000)

    def test_dualboot_image_assembly_verify_and_tamper_rejection(self):
        for tool in ("dtc", "mkfs.fat", "fsck.fat", "mcopy", "mmd", "mdir"):
            if not shutil.which(tool):
                self.skipTest(f"required tool absent: {tool}")
        dtc = shutil.which("dtc")

        with tempfile.TemporaryDirectory(prefix="fes-dualboot-sd-test-") as tmp:
            root = Path(tmp)
            linux_fit = _compile_its(dtc, root, "linux", """
/ {
    images {
        atf { data = /incbin/("/dev/null"); };
        uboot { data = /incbin/("/dev/null"); };
        fdt-0 { data = /incbin/("/dev/null"); };
    };
    configurations {
        default = "board-0";
        board-0 {
            firmware = "atf";
            loadables = "uboot";
            fdt = "fdt-0";
        };
    };
};
""")
            selector_fit = _compile_its(dtc, root, "selector", """
/ {
    images {
        atf { data = /incbin/("/dev/null"); };
        uboot { data = /incbin/("/dev/null"); };
        fdt-0 { data = /incbin/("/dev/null"); };
    };
    configurations {
        default = "board-0";
        board-0 {
            firmware = "atf";
            loadables = "uboot";
            fdt = "fdt-0";
            fes,dualboot-selector = <1>;
        };
    };
};
""")
            chain_hex = "33" * 32
            atf_hex = "11" * 32
            entry_hex = "22" * 32
            tamago_fit = _compile_its(dtc, root, "tamago", f"""
/ {{
    images {{
        atf {{ data = /incbin/("/dev/null"); }};
        uboot {{ data = /incbin/("/dev/null"); }};
        fdt-0 {{ data = /incbin/("/dev/null"); }};
        fes-entry {{ data = /incbin/("/dev/null"); }};
    }};
    configurations {{
        default = "board-0";
        board-0 {{
            firmware = "atf";
            loadables = "uboot", "fes-entry";
            fdt = "fdt-0";
            fes,cold-chain = {_dt_bytes(chain_hex)};
            fes,atf-sha256 = {_dt_bytes(atf_hex)};
            fes,atf-size = <0x1000>;
            fes,entry-sha256 = {_dt_bytes(entry_hex)};
            fes,entry-size = <0x2000>;
            fes,firmware-ocram = <0x1>;
        }};
    }};
}};
""")
            selector_dir = root / "selector-build"
            selector_dir.mkdir()
            (selector_dir / "u-boot.itb").write_bytes(selector_fit)
            (selector_dir / "result.json").write_text(json.dumps({
                "dualboot_selector": {"scope": "fes-dualboot-selector-v1", "trampoline_sha256": "aa" * 32, "trampoline_size": 1024},
                "fit_sha256": hashlib.sha256(selector_fit).hexdigest(),
                "fit_size": len(selector_fit),
            }))

            tamago_dir = root / "tamago-build"
            tamago_dir.mkdir()
            (tamago_dir / "u-boot.itb").write_bytes(tamago_fit)
            (tamago_dir / "result.json").write_text(json.dumps({
                "native_handoff": {"startup": {"mode": "autoboot"}},
                "bl31_sha256": atf_hex,
                "fit_sha256": hashlib.sha256(tamago_fit).hexdigest(),
                "fit_size": len(tamago_fit),
            }))

            staging_dir = root / "staging"
            (staging_dir / "FES").mkdir(parents=True)
            (staging_dir / "FES/CORESEL.JSN").write_bytes(b'{"format":1,"scope":"nano-program-selection-v1","programs":[]}\n')
            (staging_dir / "FES/UI.JSON").write_bytes(b'{"format":1,"scope":"nano-tenfoot-catalog-v1","entries":[]}\n')
            (staging_dir / "FES/PREFS.JSON").write_bytes(b'{"home":"library","attract_enabled":false}')

            linux_sd = root / "linux-sd.img"
            p2_sentinel = _create_synthetic_linux_sd_image(linux_sd, linux_fit)
            already_selector_sd = root / "already-selector-sd.img"
            _create_synthetic_linux_sd_image(already_selector_sd, selector_fit)

            # Assembly refuses when FES_EXPERIMENTAL_DE25_EMBEDDED != 1.
            with mock.patch.dict(os.environ, {}, clear=True):
                with self.assertRaisesRegex(ValueError, "FES_EXPERIMENTAL_DE25_EMBEDDED"):
                    builder.assemble(linux_sd, selector_dir, tamago_dir, root / "no-opt-in")

            with mock.patch.dict(os.environ, {"FES_EXPERIMENTAL_DE25_EMBEDDED": "1"}):
                out_dir = root / "out-dualboot"
                manifest = builder.assemble(
                    linux_sd, selector_dir, tamago_dir, out_dir,
                    tamago_staging=staging_dir, default_os="linux",
                )
                self.assertEqual(manifest["status"], "assembled")
                self.assertEqual(manifest["default_os"], "linux")
                sealed_splash = (ROOT / "sources/misteross/sealed/fes-de25-splash.core.rbf").resolve()
                self.assertEqual(
                    manifest["inputs"]["boot_splash_sha256"],
                    builder.sha256_file(sealed_splash),
                )
                self.assertIn("splash.rbf", manifest["dualboot_files"])
                disk = out_dir / builder.IMAGE_NAME
                with disk.open("rb") as f:
                    f.seek(70000 * SECTOR)
                    self.assertEqual(f.read(len(p2_sentinel)), p2_sentinel)

                verified_sha = verifier.verify(
                    linux_sd, selector_dir, tamago_dir, out_dir,
                    tamago_staging=staging_dir, default_os="linux",
                )
                self.assertEqual(verified_sha, manifest["image_sha256"])

                # Opt-out --no-boot-splash omits /splash.rbf cleanly.
                out_nosplash = root / "out-dualboot-nosplash"
                m_nosplash = builder.assemble(
                    linux_sd, selector_dir, tamago_dir, out_nosplash,
                    tamago_staging=staging_dir, default_os="linux", no_boot_splash=True,
                )
                self.assertNotIn("boot_splash_sha256", m_nosplash["inputs"])
                self.assertNotIn("splash.rbf", m_nosplash["dualboot_files"])
                verifier.verify(
                    linux_sd, selector_dir, tamago_dir, out_nosplash,
                    tamago_staging=staging_dir, default_os="linux", no_boot_splash=True,
                )
                with self.assertRaisesRegex(ValueError, "mutually exclusive"):
                    builder.assemble(
                        linux_sd, selector_dir, tamago_dir, root / "conflict-out",
                        boot_splash=sealed_splash, no_boot_splash=True,
                    )

                # Default OS = tamago works too (also verify nested build/u-boot.itb layout from build_terasic_uboot.py).
                selector_nested = root / "selector-nested"
                (selector_nested / "build").mkdir(parents=True)
                (selector_nested / "build" / "u-boot.itb").write_bytes(selector_fit)
                (selector_nested / "result.json").write_text((selector_dir / "result.json").read_text())
                tamago_nested = root / "tamago-nested"
                (tamago_nested / "build").mkdir(parents=True)
                (tamago_nested / "build" / "u-boot.itb").write_bytes(tamago_fit)
                (tamago_nested / "result.json").write_text((tamago_dir / "result.json").read_text())

                out_tamago = root / "out-dualboot-tamago"
                m2 = builder.assemble(linux_sd, selector_nested, tamago_nested, out_tamago, default_os="tamago")
                self.assertEqual(m2["default_os"], "tamago")
                verifier.verify(linux_sd, selector_nested, tamago_nested, out_tamago, default_os="tamago")

                # Ambiguous directory with both build/u-boot.itb and u-boot.itb fails closed.
                ambiguous_sel = root / "selector-ambiguous"
                shutil.copytree(selector_nested, ambiguous_sel)
                (ambiguous_sel / "u-boot.itb").write_bytes(selector_fit)
                with self.assertRaisesRegex(ValueError, "ambiguous U-Boot FIT layout"):
                    builder.assemble(linux_sd, ambiguous_sel, tamago_nested, root / "ambiguous-out")

                # Re-running assemble on already-converted dualboot image or selector FIT fails closed.
                with self.assertRaisesRegex(ValueError, "already contains"):
                    builder.assemble(disk, selector_dir, tamago_dir, root / "re-wrap")
                with self.assertRaisesRegex(ValueError, "selector"):
                    builder.assemble(already_selector_sd, selector_dir, tamago_dir, root / "re-wrap-sel")

                # Staging colliding with protected path fails closed.
                bad_stage = root / "bad-staging"
                (bad_stage / "FES").mkdir(parents=True)
                (bad_stage / "FES/LINUX.ITB").write_bytes(b"overwrite")
                with self.assertRaisesRegex(ValueError, "protected dual-boot"):
                    builder.assemble(linux_sd, selector_dir, tamago_dir, root / "bad-stage-out", tamago_staging=bad_stage)

                # Tampering checks on copied output directories.
                def check_tamper(label, mutator):
                    tampered = root / ("tamper-" + label)
                    shutil.copytree(out_dir, tampered)
                    mutator(tampered)
                    with self.assertRaises(ValueError, msg=f"tamper {label} was not rejected"):
                        verifier.verify(linux_sd, selector_dir, tamago_dir, tampered, tamago_staging=staging_dir, default_os="linux")

                def tamper_p2(d):
                    img = d / builder.IMAGE_NAME
                    with img.open("r+b") as f:
                        f.seek(70000 * SECTOR + 123)
                        orig = f.read(1)
                        f.seek(70000 * SECTOR + 123)
                        f.write(bytes([orig[0] ^ 0xFF]))
                    m = json.loads((d / builder.MANIFEST_NAME).read_text())
                    m["image_sha256"] = builder.sha256_file(img)
                    (d / builder.MANIFEST_NAME).write_text(json.dumps(m))

                def tamper_fat_file(fat_rel):
                    def _mut(d):
                        img = d / builder.IMAGE_NAME
                        fat_spec = f"{img}@@{2048 * SECTOR}"
                        payload = root / ("bad-" + fat_rel.replace("/", "_"))
                        payload.write_bytes(b"corrupted-payload")
                        subprocess.run(["mcopy", "-o", "-i", fat_spec, str(payload), "::/" + fat_rel], check=True)
                    return _mut

                check_tamper("p2-linux", tamper_p2)
                for rel in ("u-boot.itb", "FES/LINUX.ITB", "FES/UPLOAD.BIN", "FES/BOOT.CFG", "splash.rbf", "fogcast/agent.toml"):
                    check_tamper(rel.replace("/", "_"), tamper_fat_file(rel))

                # Explicit --boot-splash overrides default sealed splash cleanly.
                splash_path = root / "linux-boot.core.rbf"
                splash_path.write_bytes(b"SPLASH_RBF_V1___" * 64)
                out_splash = root / "out-dualboot-splash"
                m_splash = builder.assemble(
                    linux_sd, selector_dir, tamago_dir, out_splash,
                    tamago_staging=staging_dir, boot_splash=splash_path,
                )
                self.assertEqual(m_splash["inputs"]["boot_splash_sha256"], builder.sha256_file(splash_path))
                self.assertIn("splash.rbf", m_splash["dualboot_files"])
                verifier.verify(
                    linux_sd, selector_dir, tamago_dir, out_splash,
                    tamago_staging=staging_dir, boot_splash=splash_path,
                )
                # Tampering /splash.rbf on FAT fails verification.
                bad_splash_dir = root / "tamper-splash"
                shutil.copytree(out_splash, bad_splash_dir)
                tamper_fat_file("splash.rbf")(bad_splash_dir)
                with self.assertRaises(ValueError):
                    verifier.verify(
                        linux_sd, selector_dir, tamago_dir, bad_splash_dir,
                        tamago_staging=staging_dir, boot_splash=splash_path,
                    )

                # Invalid splash alignment / collision fails closed.
                unaligned_splash = root / "bad.rbf"
                unaligned_splash.write_bytes(b"12345")
                with self.assertRaisesRegex(ValueError, "32-bit aligned"):
                    builder.assemble(
                        linux_sd, selector_dir, tamago_dir, root / "bad-splash-out",
                        boot_splash=unaligned_splash,
                    )

                linux_with_splash = root / "linux-with-splash.img"
                shutil.copyfile(linux_sd, linux_with_splash)
                subprocess.run([
                    "mcopy", "-o", "-i", f"{linux_with_splash}@@{2048 * SECTOR}",
                    str(splash_path), "::/splash.rbf",
                ], check=True)
                with self.assertRaisesRegex(ValueError, "already contains"):
                    builder.assemble(
                        linux_with_splash, selector_dir, tamago_dir, root / "collide-splash-out",
                        boot_splash=splash_path,
                    )
                # Default assembly preserves an already-present Linux /splash.rbf without colliding.
                out_keep_splash = root / "out-keep-splash"
                m_keep = builder.assemble(linux_with_splash, selector_dir, tamago_dir, out_keep_splash)
                self.assertIn("splash.rbf", m_keep["preserved_linux_files"])
                self.assertNotIn("boot_splash_sha256", m_keep["inputs"])
                verifier.verify(linux_with_splash, selector_dir, tamago_dir, out_keep_splash)


if __name__ == "__main__":
    unittest.main()
