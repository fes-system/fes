"""Tests for deterministic DE25-Nano U-Boot splash boot script generation."""
from __future__ import annotations

import hashlib
import json
from pathlib import Path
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


if __name__ == "__main__":
    unittest.main()
