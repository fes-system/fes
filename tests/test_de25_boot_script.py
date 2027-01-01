"""Tests for deterministic DE25-Nano U-Boot splash boot script generation."""
from __future__ import annotations

import hashlib
import json
from pathlib import Path
import re
import struct
import subprocess
import sys
import tempfile
import unittest

from scripts import de25_boot_contract as contract
from scripts import de25_boot_script as boot_script


class BootScriptTests(unittest.TestCase):
    def test_build_fit_is_deterministic_and_matches_boot_contract(self):
        first = boot_script.build_fit()
        second = boot_script.build_fit()
        self.assertEqual(first, second)

        nodes, images = contract.fit_images(first)
        self.assertEqual(contract.strings(nodes["/images"]["default"]), ["script"])
        self.assertEqual(images["script"]["type"], "script")
        text = images["script"]["data"].decode("ascii")
        self.assertEqual(text, boot_script.BOOT_SCRIPT_TEXT)

        handoff = contract.inspect_boot_script(
            text, "/dev/mmcblk0p2", allow_boot_splash=True
        )
        self.assertEqual(handoff["root_device"], "/dev/mmcblk0p2")
        self.assertIsNone(handoff["bridge_state"])
        self.assertEqual(
            handoff["boot_splash"],
            {
                "enabled": True,
                "filename": "splash.rbf",
                "load_addr": "${kernel_addr_r}",
                "fpga_device": 0,
            },
        )
        with self.assertRaisesRegex(ValueError, "target condition differs"):
            contract.inspect_boot_script(text, "/dev/mmcblk0p2", allow_boot_splash=False)

    def test_start_order_is_only_accepted_word_for_word(self):
        text = boot_script.BOOT_SCRIPT_TEXT
        manager = contract.NO_MANAGER_IF_FPGA_FIRST
        tree = "        fatload mmc 0:1 ${fdt_addr_r} socfpga_agilex5_de25_nano.dtb;\n"
        for name, changed in {
            "another register": text.replace("0x10d120dc", "0x10d120d8"),
            "another word of the program": text.replace("d4000003", "d4000002"),
            "no question": text.replace(contract.START_ORDER_CHECK, ""),
            "splash for every start": text.replace("${fes_fpga_firmware} = 1a0300", "${fes_fpga_firmware} != 0"),
            "manager always on": text.replace(manager, ""),
            "changed again later": text.replace(tree, tree + "        setenv fes_fpga_firmware 1a0300;\n"),
            "tree changed before it is loaded": text.replace(manager, "").replace(tree, manager + tree),
            "twice": text.replace(manager, manager * 2),
        }.items():
            with self.subTest(name), self.assertRaises(ValueError):
                self.assertNotEqual(changed, text)
                contract.inspect_boot_script(changed, "/dev/mmcblk0p2", allow_boot_splash=True)
        # Cards from before still pass the check of their text.
        before = text.replace(contract.START_ORDER_CHECK, "").replace(manager, "").replace(
            contract.SPLASH_UNLESS_FPGA_FIRST, contract._SPLASH)
        self.assertTrue(contract.inspect_boot_script(
            before, "/dev/mmcblk0p2", allow_boot_splash=True)["boot_splash"]["enabled"])

    def test_question_for_the_firmware(self):
        words = contract.ASK_FIRMWARE
        # One call, INTEL_SIP_SMC_FIRMWARE_VERSION, and an empty answer after the program.
        self.assertEqual(words.count(0xD4000003), 1)
        self.assertEqual(words[2:4], (0x528003E0, 0x72B84000))
        self.assertEqual(words[-2:], (0, 0))
        self.assertIn(f"*0x{contract.ASK_FIRMWARE_ANSWER:x} ", contract.START_ORDER_CHECK)
        # The script writes it in order.
        written = re.findall(r"mw\.q ([0-9a-f]+) ([0-9a-f]{16});", contract.START_ORDER_CHECK)
        self.assertEqual([int(address, 16) for address, _ in written],
                         [contract.ASK_FIRMWARE_ADDRESS + 8 * index for index in range(len(words) // 2)])
        data = b"".join(int(value, 16).to_bytes(8, "little") for _, value in written)
        self.assertEqual(struct.unpack(f"<{len(words)}I", data), words)

    def test_cli_build_and_verify_refuse_existing_and_modified_files(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / "boot.scr.uimg"
            result = subprocess.run(
                [sys.executable, "-m", "scripts.de25_boot_script", "build", "--output", str(output)],
                check=True,
                capture_output=True,
                text=True,
            )
            built = json.loads(result.stdout)
            self.assertEqual(built["size"], output.stat().st_size)
            self.assertEqual(built["sha256"], hashlib.sha256(output.read_bytes()).hexdigest())
            self.assertEqual(built["splash_filename"], "splash.rbf")

            verify = subprocess.run(
                [sys.executable, "-m", "scripts.de25_boot_script", "verify", "--script", str(output)],
                check=True,
                capture_output=True,
                text=True,
            )
            verified = json.loads(verify.stdout)
            self.assertEqual(verified["sha256"], built["sha256"])

            again = subprocess.run(
                [sys.executable, "-m", "scripts.de25_boot_script", "build", "--output", str(output)],
                capture_output=True,
                text=True,
            )
            self.assertNotEqual(again.returncode, 0)
            self.assertIn("already exists", again.stderr)

            tampered = root / "tampered.uimg"
            data = bytearray(output.read_bytes())
            data[-1] ^= 0x01
            tampered.write_bytes(bytes(data))
            bad = subprocess.run(
                [sys.executable, "-m", "scripts.de25_boot_script", "verify", "--script", str(tampered)],
                capture_output=True,
                text=True,
            )
            self.assertNotEqual(bad.returncode, 0)

    def test_validate_splash_file_rejects_missing_symlink_empty_and_oversized(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            with self.assertRaises(FileNotFoundError):
                boot_script.validate_splash_file(root / "missing.rbf")

            empty = root / "empty.rbf"
            empty.write_bytes(b"")
            with self.assertRaisesRegex(ValueError, "outside"):
                boot_script.validate_splash_file(empty)

            valid = root / "valid.rbf"
            valid.write_bytes(b"core-rbf-bytes")
            size, sha = boot_script.validate_splash_file(valid)
            self.assertEqual(size, 14)
            self.assertEqual(sha, hashlib.sha256(b"core-rbf-bytes").hexdigest())

            link = root / "link.rbf"
            link.symlink_to(valid)
            with self.assertRaisesRegex(ValueError, "symlink"):
                boot_script.validate_splash_file(link)

            oversized = root / "huge.rbf"
            with oversized.open("wb") as stream:
                stream.truncate(boot_script.MAX_SPLASH_BYTES + 1)
            with self.assertRaisesRegex(ValueError, "outside"):
                boot_script.validate_splash_file(oversized)

    def test_sealed_splash_matches_committed_summary_and_rejects_tamper(self):
        repo_root = Path(__file__).resolve().parents[1]
        splash_path, summary = boot_script.sealed_splash(repo_root)
        self.assertEqual(splash_path, repo_root / boot_script.SEALED_SPLASH_REL)
        self.assertEqual(summary["board"], "de25_nano")
        self.assertEqual(summary["hps_initialization"], "HPS FIRST")
        self.assertEqual(summary["rbf"]["size"], 1073152)
        self.assertEqual(
            hashlib.sha256(splash_path.read_bytes()).hexdigest(),
            summary["rbf"]["sha256"],
        )

        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            sealed_dir = root / "sources/misteross/sealed"
            sealed_dir.mkdir(parents=True)
            tampered_rbf = sealed_dir / "fes-de25-splash.core.rbf"
            tampered_rbf.write_bytes(b"ABCD" * 4)
            bad_summary = dict(summary, rbf={
                "path": "fes-de25-splash.core.rbf",
                "size": 16,
                "sha256": "0" * 64,
            })
            summary_file = sealed_dir / "fes-de25-splash.build-summary.json"
            summary_file.write_text(json.dumps(bad_summary), encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "digest or size mismatch"):
                boot_script.sealed_splash(root)

            summary_file.unlink()
            link_summary = sealed_dir / "fes-de25-splash.build-summary.json"
            link_summary.symlink_to(repo_root / boot_script.SEALED_SPLASH_SUMMARY_REL)
            with self.assertRaisesRegex(ValueError, "symlink"):
                boot_script.sealed_splash(root)

    def test_bootargs_panic_timeout_accepted_and_extras_rejected(self):
        text = boot_script.BOOT_SCRIPT_TEXT
        self.assertIn('setenv bootargs "console=ttyS0,115200 root=${mmcroot} rw rootwait panic=30";', text)
        self.assertEqual(
            contract.inspect_boot_script(text, "/dev/mmcblk0p2", allow_boot_splash=True)["root_device"],
            "/dev/mmcblk0p2",
        )
        without_panic = text.replace(" rootwait panic=30", " rootwait")
        self.assertEqual(
            contract.inspect_boot_script(without_panic, "/dev/mmcblk0p2", allow_boot_splash=True)["root_device"],
            "/dev/mmcblk0p2",
        )
        for bad in (
            text.replace("panic=30", "panic=0"),
            text.replace("panic=30", "panic=30 init=/bin/sh"),
        ):
            with self.subTest(bad=bad), self.assertRaisesRegex(ValueError, "bootargs differ"):
                contract.inspect_boot_script(bad, "/dev/mmcblk0p2", allow_boot_splash=True)


if __name__ == "__main__":
    unittest.main()
