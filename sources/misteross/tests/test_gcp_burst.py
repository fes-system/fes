"""Unit tests for sources/misteross/scripts/gcp_burst.py."""
from __future__ import annotations

import base64
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

MISTEROSS = Path(__file__).resolve().parents[1]
if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))

from scripts import gcp_burst  # noqa: E402


class GcpBurstConfigTests(unittest.TestCase):
    def test_unconfigured_returns_none(self):
        with tempfile.TemporaryDirectory() as tmp:
            with mock.patch.dict(os.environ, {}, clear=False), \
                    mock.patch.object(gcp_burst, "config_candidates",
                                      return_value=[Path(tmp) / "missing.toml"]):
                os.environ.pop(gcp_burst.DEFAULT_CONFIG_ENV, None)
                self.assertIsNone(gcp_burst.load_config())
                self.assertIsNone(gcp_burst.configured_for_host("fes-gcp-burst"))

    def test_loads_relative_key_file_and_defaults(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            cfg = root / "gcp-burst.toml"
            cfg.write_text(
                'project = "fes-burst-123"\n'
                'zone = "europe-west3-a"\n'
                'instance = "fes-gcp-burst"\n'
                'key_file = "waker.json"\n',
                encoding="utf-8",
            )
            loaded = gcp_burst.load_config(cfg)
            self.assertEqual(loaded.project, "fes-burst-123")
            self.assertEqual(loaded.zone, "europe-west3-a")
            self.assertEqual(loaded.instance, "fes-gcp-burst")
            self.assertEqual(loaded.ssh_host, "fes-gcp-burst")
            self.assertEqual(loaded.key_file, (root / "waker.json").resolve())
            with mock.patch.dict(os.environ, {gcp_burst.DEFAULT_CONFIG_ENV: str(cfg)}):
                self.assertEqual(gcp_burst.configured_for_host("fes-gcp-burst"), loaded)
                self.assertIsNone(gcp_burst.configured_for_host("other-host"))

    def test_rejects_invalid_identifiers(self):
        with tempfile.TemporaryDirectory() as tmp:
            cfg = Path(tmp) / "bad.toml"
            cfg.write_text(
                'project = "bad project"\n'
                'zone = "europe-west3-a"\n'
                'instance = "fes-gcp-burst"\n'
                'key_file = "waker.json"\n',
                encoding="utf-8",
            )
            with self.assertRaises(gcp_burst.BurstError):
                gcp_burst.load_config(cfg)


    def test_rejects_non_finite_and_invalid_wake_timeout(self):
        with tempfile.TemporaryDirectory() as tmp:
            cfg = Path(tmp) / "bad-timeout.toml"
            for raw in ("nan", "inf", "-inf", "0", "-5", "true"):
                cfg.write_text(
                    'project = "fes-burst-123"\n'
                    'zone = "europe-west3-a"\n'
                    'instance = "fes-gcp-burst"\n'
                    'key_file = "waker.json"\n'
                    f'wake_timeout_seconds = {raw}\n',
                    encoding="utf-8",
                )
                with self.subTest(raw=raw), self.assertRaises(gcp_burst.BurstError):
                    gcp_burst.load_config(cfg)


class GcpBurstJwtAndWakeTests(unittest.TestCase):
    @unittest.skipUnless(shutil.which("openssl"), "openssl required for RS256 JWT verification")
    def test_build_jwt_signs_verifiable_rs256_token(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            priv = root / "priv.pem"
            pub = root / "pub.pem"
            subprocess.run(["openssl", "genpkey", "-algorithm", "RSA", "-pkeyopt", "rsa_keygen_bits:2048",
                            "-out", str(priv)], check=True, capture_output=True)
            subprocess.run(["openssl", "rsa", "-in", str(priv), "-pubout", "-out", str(pub)],
                           check=True, capture_output=True)
            account = {
                "client_email": "fes-burst-waker@fes-burst.iam.gserviceaccount.com",
                "private_key": priv.read_text(encoding="utf-8"),
                "private_key_id": "key-1",
                "token_uri": "https://oauth2.googleapis.com/token",
            }
            token = gcp_burst.build_jwt(account, now=1700000000)
            parts = token.split(".")
            self.assertEqual(len(parts), 3)
            claims = json.loads(base64.urlsafe_b64decode(parts[1] + "===").decode("utf-8"))
            self.assertEqual(claims["iss"], account["client_email"])
            self.assertEqual(claims["scope"], gcp_burst.COMPUTE_SCOPE)
            self.assertEqual(claims["exp"] - claims["iat"], 300)

            sig = base64.urlsafe_b64decode(parts[2] + "===")
            sig_path = root / "sig.bin"
            sig_path.write_bytes(sig)
            verify = subprocess.run(
                ["openssl", "dgst", "-sha256", "-verify", str(pub), "-signature", str(sig_path)],
                input=(parts[0] + "." + parts[1]).encode("ascii"),
                capture_output=True,
                check=False,
            )
            self.assertEqual(verify.returncode, 0, verify.stderr.decode())

    def test_ensure_awake_rejects_non_finite_timeout_or_deadline(self):
        base = gcp_burst.BurstConfig(
            project="fes-burst-123",
            zone="europe-west3-a",
            instance="fes-gcp-burst",
            key_file=Path("/nonexistent/waker.json"),
            ssh_host="fes-gcp-burst",
            wake_timeout_seconds=float("nan"),
        )
        with self.assertRaises(gcp_burst.BurstError):
            gcp_burst.ensure_awake(base)
        finite = gcp_burst.BurstConfig(**{**base.__dict__, "wake_timeout_seconds": 30.0})
        with self.assertRaises(gcp_burst.BurstError):
            gcp_burst.ensure_awake(finite, deadline=float("nan"))

    def test_ensure_awake_starts_terminated_vm_and_waits_for_ssh(self):
        config = gcp_burst.BurstConfig(
            project="fes-burst-123",
            zone="europe-west3-a",
            instance="fes-gcp-burst",
            key_file=Path("/nonexistent/waker.json"),
            ssh_host="fes-gcp-burst",
            wake_timeout_seconds=30.0,
        )
        statuses = iter(["STOPPING", "TERMINATED", "STAGING", "RUNNING"])
        ssh_ready = iter([False, True])
        started_calls = []

        with mock.patch.object(gcp_burst, "fetch_access_token", return_value="tok"), \
                mock.patch.object(gcp_burst, "instance_status", side_effect=lambda *a, **k: next(statuses)), \
                mock.patch.object(gcp_burst, "start_instance",
                                  side_effect=lambda *a, **k: started_calls.append(True) or {}), \
                mock.patch.object(gcp_burst, "mark_waking_over_ssh", side_effect=lambda *a, **k: next(ssh_ready)), \
                mock.patch.object(gcp_burst.time, "sleep"):
            outcome = gcp_burst.ensure_awake(config, poll_seconds=0.01)

        self.assertEqual(len(started_calls), 1)
        self.assertTrue(outcome["started"])
        self.assertEqual(outcome["status"], "RUNNING")
        self.assertEqual(outcome["ssh_host"], "fes-gcp-burst")


if __name__ == "__main__":
    unittest.main()
