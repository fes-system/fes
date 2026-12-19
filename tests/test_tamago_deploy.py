"""Tests for platform/embedded/tamago/deploy.py."""
from __future__ import annotations

import hashlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from pathlib import Path
import struct
import sys
import tempfile
import threading
import unittest

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "platform/embedded/tamago"))
import deploy  # noqa: E402


def make_synthetic_fit(tail: bytes = b"payload") -> bytes:
    totalsize = 56
    hdr = struct.pack(
        ">10I",
        deploy.FDT_MAGIC,
        totalsize,
        40,  # off_dt_struct
        56,  # off_dt_strings
        40,  # off_mem_rsvmap
        17,  # version
        16,  # last_comp_version
        0,   # boot_cpuid_phys
        0,   # size_dt_strings
        16,  # size_dt_struct
    )
    struct_blk = struct.pack(">4I", deploy.FDT_BEGIN_NODE, 0, 2, 9)
    return hdr + struct_blk + tail


class _MockTargetState:
    def __init__(self, expected_token: str, force_bad_sha: bool = False, reboot_trial_mode: str = "none") -> None:
        self.token = expected_token
        self.force_bad_sha = force_bad_sha
        self.reboot_trial_mode = reboot_trial_mode
        self.boot_id = "boot-before-1"
        self.boot_os = {"active": "tamago", "default": "linux", "next": "", "source": "file"}
        self.uploads: list[tuple[bytes, str, bool]] = []
        self.lease_token: str = ""
        self.lease_released: bool = False
        self.logs = "FES_NATIVE_BOOT_CFG_CLEARED next=tamago\nFES_NATIVE_AGENT_READY\n"


def _start_mock_target(state: _MockTargetState) -> tuple[ThreadingHTTPServer, threading.Thread, str]:
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, format, *args):
            return

        def _auth_ok(self) -> bool:
            return self.headers.get("Authorization") == f"Bearer {state.token}"

        def _send_json(self, code: int, obj: dict) -> None:
            raw = json.dumps(obj).encode()
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)

        def do_GET(self) -> None:
            if not self._auth_ok():
                self._send_json(401, {"error": {"code": "unauthorized", "message": "bad token"}})
                return
            if self.path == "/v1/health":
                self._send_json(200, {"ready": True, "api_version": "v1", "boot_id": state.boot_id})
                return
            if self.path == "/v1/boot/os":
                self._send_json(200, state.boot_os)
                return
            if self.path.startswith("/v1/logs"):
                raw = state.logs.encode()
                self.send_response(200)
                self.send_header("Content-Type", "text/plain")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)
                return
            self._send_json(404, {"error": {"code": "not_found", "message": self.path}})

        def do_POST(self) -> None:
            if not self._auth_ok():
                self._send_json(401, {"error": {"code": "unauthorized", "message": "bad token"}})
                return
            if self.path == "/v1/kit/claim":
                n = int(self.headers.get("Content-Length", "0"))
                _ = self.rfile.read(n) if n > 0 else b""
                state.lease_token = "mock-lease-tok"
                state.lease_released = False
                self._send_json(200, {"token": state.lease_token, "status": {"state": "held", "generation": "g1"}})
                return
            if self.path == "/v1/kit/renew":
                if self.headers.get("X-FogCast-Kit-Lease") != state.lease_token or not state.lease_token:
                    self._send_json(403, {"error": {"code": "KIT_LEASE_REQUIRED", "message": "lease required"}})
                    return
                self._send_json(200, {"token": state.lease_token, "status": {"state": "held", "generation": "g1"}})
                return
            if self.path == "/v1/kit/release":
                if self.headers.get("X-FogCast-Kit-Lease") != state.lease_token or not state.lease_token:
                    self._send_json(403, {"error": {"code": "KIT_LEASE_REQUIRED", "message": "lease required"}})
                    return
                state.lease_released = True
                state.lease_token = ""
                self._send_json(200, {"state": "free", "generation": "g2"})
                return
            if not self.path.startswith("/v1/boot/upload"):
                self._send_json(404, {"error": {"code": "not_found", "message": self.path}})
                return
            if not state.lease_token or self.headers.get("X-FogCast-Kit-Lease") != state.lease_token:
                self._send_json(403, {"error": {"code": "KIT_LEASE_REQUIRED", "message": "lease required"}})
                return
            n = int(self.headers.get("Content-Length", "0"))
            body = self.rfile.read(n)
            got_sha = hashlib.sha256(body).hexdigest()
            want_sha = self.headers.get("X-FES-SHA256", "")
            if want_sha and want_sha != got_sha:
                self._send_json(400, {"error": {"code": "sha256_mismatch", "message": "digest mismatch"}})
                return
            reboot = "reboot=1" in self.path or self.headers.get("X-FES-Reboot") == "1"
            state.uploads.append((body, got_sha, reboot))
            resp_sha = ("0" * 64) if state.force_bad_sha else got_sha
            if reboot:
                def _rotate():
                    state.boot_id = "boot-after-2"
                    boot_os = {"active": "tamago", "default": "linux", "next": "", "source": "file"}
                    if state.reboot_trial_mode == "confirmed":
                        boot_os["backup_available"] = True
                        boot_os["trial"] = {"state": "confirmed", "sha256": got_sha}
                    elif state.reboot_trial_mode == "confirmed_mismatch":
                        boot_os["backup_available"] = True
                        boot_os["trial"] = {"state": "confirmed", "sha256": "f" * 64}
                    elif state.reboot_trial_mode == "rolled_back":
                        boot_os["backup_available"] = True
                        boot_os["trial"] = {
                            "state": "rolled_back",
                            "sha256": got_sha,
                            "restored_sha256": "a" * 64,
                        }
                    state.boot_os = boot_os
                threading.Timer(0.15, _rotate).start()
            self._send_json(
                200,
                {
                    "path": "FES/UPLOAD.BIN",
                    "bytes": len(body),
                    "sha256": resp_sha,
                    "verified": True,
                    "rebooting": reboot,
                    "boot_os": {
                        "active": "tamago",
                        "default": "linux",
                        "next": "tamago" if reboot else "",
                        "source": "file",
                    },
                },
            )

    srv = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    th = threading.Thread(target=srv.serve_forever, daemon=True)
    th.start()
    host, port = srv.server_address
    return srv, th, f"http://{host}:{port}"


class TamagoDeployTests(unittest.TestCase):
    def test_validate_fit_bytes(self) -> None:
        self.assertEqual(deploy.MAX_FIT_BYTES, 16 << 20)
        fit = make_synthetic_fit(b"abc")
        deploy.validate_fit_bytes(fit)

        with self.assertRaises(ValueError):
            deploy.validate_fit_bytes(b"too-short")

        with self.assertRaises(ValueError):
            deploy.validate_fit_bytes(fit + (b"\x00" * (deploy.MAX_FIT_BYTES + 1 - len(fit))))

        bad_magic = bytearray(fit)
        bad_magic[:4] = b"\xde\xad\xbe\xef"
        with self.assertRaises(ValueError):
            deploy.validate_fit_bytes(bytes(bad_magic))

        trunc = bytearray(fit)
        struct.pack_into(">I", trunc, 4, len(fit) + 100)
        with self.assertRaises(ValueError):
            deploy.validate_fit_bytes(bytes(trunc))

    def test_stage_only_and_reboot_wait_ready(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            art = Path(tmp) / "u-boot.itb"
            payload = make_synthetic_fit(b"test-tamago-itb-bytes" * 64)
            art.write_bytes(payload)
            tok_file = Path(tmp) / "AGENT.JSN"
            tok_file.write_text(json.dumps({"token": "tok-123"}), encoding="utf-8")

            state = _MockTargetState("tok-123")
            srv, _, url = _start_mock_target(state)
            try:
                res_stage = deploy.deploy(
                    deploy.parse_args(
                        [
                            "--target",
                            url,
                            "--token-file",
                            str(tok_file),
                            "--artifact",
                            str(art),
                            "--no-reboot",
                        ]
                    )
                )
                self.assertEqual(res_stage["bytes"], len(payload))
                self.assertFalse(res_stage["upload"]["rebooting"])
                self.assertEqual(len(state.uploads), 1)
                self.assertFalse(state.uploads[0][2])

                res_boot = deploy.deploy(
                    deploy.parse_args(
                        [
                            "--target",
                            url,
                            "--token",
                            "tok-123",
                            "--artifact",
                            str(art),
                            "--wait-ready",
                            "--wait-timeout",
                            "5",
                            "--tail-logs",
                            "256",
                        ]
                    )
                )
                self.assertTrue(res_boot["upload"]["rebooting"])
                self.assertEqual(res_boot["before_boot_id"], "boot-before-1")
                self.assertEqual(res_boot["after_boot_id"], "boot-after-2")
                self.assertEqual(res_boot["boot_os"]["active"], "tamago")
                self.assertIn("FES_NATIVE_AGENT_READY", res_boot["log_tail"])
            finally:
                srv.shutdown()
                srv.server_close()

    def test_trial_confirmation_and_rollback_detection(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            art = Path(tmp) / "u-boot.itb"
            payload = make_synthetic_fit(b"trial-check-bytes" * 16)
            art.write_bytes(payload)

            for mode, expect_error in (
                ("confirmed", False),
                ("confirmed_mismatch", True),
                ("rolled_back", True),
            ):
                with self.subTest(mode=mode):
                    state = _MockTargetState("tok-trial", reboot_trial_mode=mode)
                    srv, _, url = _start_mock_target(state)
                    try:
                        argv = [
                            "--target", url,
                            "--token", "tok-trial",
                            "--artifact", str(art),
                            "--wait-ready",
                            "--wait-timeout", "5",
                        ]
                        if expect_error:
                            with self.assertRaises(RuntimeError):
                                deploy.deploy(deploy.parse_args(argv))
                        else:
                            res = deploy.deploy(deploy.parse_args(argv))
                            self.assertEqual(res["boot_os"]["trial"]["state"], "confirmed")
                            self.assertTrue(res["boot_os"]["backup_available"])
                    finally:
                        srv.shutdown()
                        srv.server_close()

    def test_error_on_bad_token_or_sha_mismatch(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            art = Path(tmp) / "u-boot.itb"
            art.write_bytes(make_synthetic_fit(b"hello"))

            state = _MockTargetState("good-tok", force_bad_sha=True)
            srv, _, url = _start_mock_target(state)
            try:
                with self.assertRaises(RuntimeError):
                    deploy.deploy(
                        deploy.parse_args(
                            ["--target", url, "--token", "wrong-tok", "--artifact", str(art), "--no-reboot"]
                        )
                    )
                with self.assertRaises(RuntimeError):
                    deploy.deploy(
                        deploy.parse_args(
                            ["--target", url, "--token", "good-tok", "--artifact", str(art), "--no-reboot"]
                        )
                    )
            finally:
                srv.shutdown()
                srv.server_close()

    def test_build_fpgaload_command_usb_and_parity_flags(self) -> None:
        out_dir = Path("/tmp/test-tamago-deploy-out")

        default_cmd = deploy.build_fpgaload_command(
            deploy.parse_args(["--target", "http://127.0.0.1:8182"]),
            out_dir,
        )
        self.assertIn("--tenfoot-uart-only", default_cmd)
        idx = default_cmd.index("--shared-usb-input")
        self.assertEqual(default_cmd[idx + 1], "boot-keyboard")
        self.assertNotIn("--de25-parity-profile", default_cmd)

        parity_cmd = deploy.build_fpgaload_command(
            deploy.parse_args(["--target", "http://127.0.0.1:8182", "--parity-profile", "--pr-shell"]),
            out_dir,
        )
        for flag in (
            "--de25-parity-profile",
            "--initial-tape",
            "--retain-configuration",
            "--paired-ethernet",
            "--network-dhcp",
            "--pr-shell",
            "--sd-shared",
        ):
            self.assertIn(flag, parity_cmd)
        self.assertNotIn("--tenfoot-uart-only", parity_cmd)
        self.assertNotIn("--shared-usb-input", parity_cmd)

        parity_only_args = deploy.parse_args(["--target", "http://127.0.0.1:8182", "--parity-profile"])
        default_bl31_flags = deploy.build_bl31_nano_flags(
            deploy.parse_args(["--target", "http://127.0.0.1:8182"]),
        )
        self.assertNotIn("--nano-pr-shell", default_bl31_flags)
        self.assertNotIn("--nano-shared-sd", default_bl31_flags)
        j_idx = default_bl31_flags.index("--nano-jitter")
        self.assertEqual(default_bl31_flags[j_idx + 1], "seed")
        parity_only_bl31_flags = deploy.build_bl31_nano_flags(parity_only_args)
        self.assertIn("--nano-pr-shell", parity_only_bl31_flags)
        self.assertIn("--nano-shared-sd", parity_only_bl31_flags)
        pj_idx = parity_only_bl31_flags.index("--nano-jitter")
        self.assertEqual(parity_only_bl31_flags[pj_idx + 1], "seed")

        parity_uart_cmd = deploy.build_fpgaload_command(
            deploy.parse_args(
                ["--target", "http://127.0.0.1:8182", "--parity-profile", "--usb-input", "uart-only"]
            ),
            out_dir,
        )
        self.assertIn("--de25-parity-profile", parity_uart_cmd)
        self.assertIn("--tenfoot-uart-only", parity_uart_cmd)


if __name__ == "__main__":
    unittest.main()
