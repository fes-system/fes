"""Unit tests for scripts/powerboat/verify_fesos_2b.py."""
from __future__ import annotations

import base64
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import importlib.util
import json
import math
import os
from pathlib import Path
import re
import struct
import sys
import tempfile
import threading
import unittest
from unittest import mock
import urllib.error
import urllib.request
import wave

ROOT = Path(__file__).resolve().parents[1]
POWERBOAT_DIR = ROOT / "scripts/powerboat"
sys.path.insert(0, str(POWERBOAT_DIR))

import de25_pool  # noqa: E402
import verify_fesos_2b as v2b  # noqa: E402


def _mock_fesos_server(
    boot_next: str = "",
    *,
    wdt_advance: bool = True,
    data_partition_available: bool = True,
    bad_frame_png: bool = False,
    frame_source: str = "menu",
    input_available: bool = True,
    input_sticky: bool = False,
) -> tuple[ThreadingHTTPServer, threading.Thread, str, dict]:
    token = "unit-test-token-0123456789abcdef"
    pkg_id = "030f3c26dd3527ab95494faba4898194f8bb6b992b8fb689ed25c95520770f23"
    valid_png = b"\x89PNG\r\n\x1a\n" + b"\x00" * 24
    state = {
        "status": "idle",
        "dev": False,
        "unit0": "empty",
        "gen": 0,
        "lease_token": "",
        "logs": "FES dual-boot: cleared one-shot next in FES/BOOT.CFG\nFES_NATIVE_AGENT_READY\n",
        "post_calls": [],
        "wdt_kicks": 0,
        "diag_calls": 0,
        "kb_keys": [],
        "kb_mods": 0,
    }

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, format, *args):
            return

        def _auth(self) -> bool:
            return self.headers.get("Authorization") == f"Bearer {token}"

        def _json(self, code: int, obj: dict) -> None:
            raw = json.dumps(obj).encode()
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)

        def do_GET(self) -> None:
            if not self._auth():
                self._json(401, {"error": {"code": "unauthorized"}})
                return
            if self.path == "/v1/boot/os":
                self._json(200, {"active": "fesos", "default": "linux", "next": boot_next, "source": "file"})
                return
            if self.path.startswith("/v1/logs"):
                txt = state["logs"]
                if "format=text" in self.path:
                    raw = txt.encode()
                    self.send_response(200)
                    self.send_header("Content-Type", "text/plain")
                    self.send_header("X-Fes-Log-Next-Offset", str(len(raw)))
                    self.send_header("Content-Length", str(len(raw)))
                    self.end_headers()
                    self.wfile.write(raw)
                    return
                self._json(200, {"total_bytes": len(txt), "next_offset": len(txt), "dropped": 0, "text": txt})
                return
            if self.path == "/v1/diagnostics":
                state["diag_calls"] += 1
                if state["diag_calls"] > 1 and wdt_advance:
                    state["wdt_kicks"] += 3
                self._json(
                    200,
                    {
                        "console_log": {"capacity_bytes": 65536, "total_bytes": len(state["logs"])},
                        "http": {"listening": True, "addr": "127.0.0.1:8182", "total_conns": state["diag_calls"]},
                        "storage": {"sectors": 100000, "read_ops": 12, "read_errors": 0, "write_errors": 0},
                        "watchdog": {
                            "started": True,
                            "running": True,
                            "stopped": False,
                            "period_ms": 21474,
                            "interval_ms": 7158,
                            "kicks": state["wdt_kicks"],
                            "check_failures": 0,
                            "kick_failures": 0,
                        },
                        "input": {"mode": "multi"},
                    },
                )
                return
            if self.path == "/v1/storage/data-partition":
                self._json(
                    200,
                    {
                        "available": data_partition_available,
                        "action": "none",
                        "can_expand": False,
                        "partition_index": 3,
                        "current_bytes": 61682483200,
                        "target_bytes": 0,
                        "disk_bytes": 63864569856,
                        "expandable_bytes": 0,
                    },
                )
                return
            if self.path.startswith("/v1/display/frame"):
                raw = b"not-a-png" if bad_frame_png else valid_png
                self.send_response(200)
                self.send_header("Content-Type", "image/png")
                self.send_header("X-FES-Frame-Source", frame_source)
                self.send_header("X-FES-Frame-Width", "1280")
                self.send_header("X-FES-Frame-Height", "720")
                self.send_header("X-FES-Frame-Sequence", "5")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)
                return
            if self.path == "/v1/development/input":
                payload: dict = {
                    "available": input_available,
                    "keyboard_modifiers": state["kb_mods"],
                }
                if state["kb_keys"]:
                    payload["keyboard_keys"] = base64.b64encode(bytes(state["kb_keys"])).decode("ascii")
                self._json(200, payload)
                return
            if self.path == "/v1/capabilities":
                self._json(
                    200,
                    {
                        "platform": "de25_nano",
                        "programming_profiles": [
                            "de25-core-v2",
                            "de25-hdmi-pr-shell-v1",
                            "de25-linux-computer-v1",
                        ],
                        "abis": [{"id": "fes.computer", "interfaces": [{"id": "fes.video.fixed-720p60"}]}],
                    },
                )
                return
            self._json(404, {"error": {"code": "not_found"}})

        def do_POST(self) -> None:
            if not self._auth():
                self._json(401, {"error": {"code": "unauthorized"}})
                return
            n = int(self.headers.get("Content-Length", "0"))
            body = self.rfile.read(n) if n > 0 else b""
            state["post_calls"].append((self.path, self.headers.get("X-FogCast-Kit-Lease", "")))
            if self.path == "/v1/kit/claim":
                state["lease_token"] = "mock-lease-2b"
                self._json(200, {"token": state["lease_token"], "status": {"state": "held", "generation": "g1"}})
                return
            if self.path == "/v1/kit/renew":
                if not state["lease_token"] or self.headers.get("X-FogCast-Kit-Lease") != state["lease_token"]:
                    self._json(403, {"error": {"code": "KIT_LEASE_REQUIRED"}})
                    return
                self._json(200, {"token": state["lease_token"], "status": {"state": "held", "generation": "g1"}})
                return
            if self.path == "/v1/development/core/inspect":
                self._json(200, {"compatible": True, "package_id": pkg_id, "descriptor": {"core": {"id": "fes.zx81"}}})
                return
            if not state["lease_token"] or self.headers.get("X-FogCast-Kit-Lease") != state["lease_token"]:
                self._json(403, {"error": {"code": "KIT_LEASE_REQUIRED"}})
                return
            if self.path == "/v1/session/cpu-hdmi":
                req = json.loads(body)
                if req.get("action") not in ("status", "enable", "disable"):
                    self._json(400, {"error": {"code": "bad_request"}})
                    return
                self._json(409, {"error": {"code": "conflict"}})
                return
            if self.path == "/v1/development/input/keyboard":
                req = json.loads(body)
                if req.get("action") == "press" and req.get("usage"):
                    state["kb_keys"] = [int(req["usage"])]
                payload = {
                    "available": input_available,
                    "keyboard_modifiers": state["kb_mods"],
                }
                if state["kb_keys"]:
                    payload["keyboard_keys"] = base64.b64encode(bytes(state["kb_keys"])).decode("ascii")
                self._json(200, payload)
                return
            if self.path == "/v1/development/input/reset":
                if not input_sticky:
                    state["kb_keys"] = []
                    state["kb_mods"] = 0
                payload = {
                    "available": input_available,
                    "keyboard_modifiers": state["kb_mods"],
                }
                if state["kb_keys"]:
                    payload["keyboard_keys"] = base64.b64encode(bytes(state["kb_keys"])).decode("ascii")
                self._json(200, payload)
                return
            if self.path == "/v1/development/core":
                state["upload"] = (body, self.headers.get("Transfer-Encoding"))
                state["status"] = "active"
                state["dev"] = True
                state["gen"] += 1
                state["logs"] += "loaded fes.zx81\n"
                self._json(
                    200,
                    {
                        "state": "active",
                        "development": True,
                        "core_package": {
                            "package_id": pkg_id,
                            "core_id": "fes.zx81",
                            "persistence_mode": "volatile",
                            "generation": state["gen"],
                        },
                    },
                )
                return
            if self.path == "/v1/development/insert-media":
                state["unit0"] = "ready"
                self._json(200, {"state": "active", "core_package": {"media_units": [{"unit": 0, "state": "ready"}]}})
                return
            if self.path == "/v1/development/eject-media":
                state["unit0"] = "empty"
                self._json(200, {"state": "active", "core_package": {"media_units": [{"unit": 0, "state": "empty"}]}})
                return
            if self.path == "/v1/stop":
                state["status"] = "idle"
                state["logs"] += "stopped\n"
                self._json(200, {"state": "idle"})
                return
            if self.path == "/v1/development/reboot":
                self._json(200, {"state": "idle"})
                return
            if self.path == "/v1/boot/os":
                self._json(200, {"active": "fesos", "default": "linux", "next": "linux", "rebooting": True})
                return
            self._json(404, {"error": {"code": "not_found"}})

    srv = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    t = threading.Thread(target=srv.serve_forever, daemon=True)
    t.start()
    return srv, t, token, state


class VerifyFesOS2BTests(unittest.TestCase):
    def test_match_boot_cfg_cleared_accepts_uboot_and_fesos_markers(self) -> None:
        self.assertEqual(
            v2b.match_boot_cfg_cleared("FES dual-boot: attempting fesos\nFES dual-boot: cleared one-shot next in FES/BOOT.CFG\n"),
            "uboot",
        )
        self.assertEqual(
            v2b.match_boot_cfg_cleared("FES dual-boot: attempting fesos\nFES_NATIVE_BOOT_CFG_CLEARED next=fesos\n"),
            "fesos",
        )
        self.assertIsNone(v2b.match_boot_cfg_cleared("FES dual-boot: attempting fesos\nFES_NATIVE_AGENT_READY\n"))

    def test_boot_markers_accept_uboot_or_fesos_clear(self) -> None:
        markers = dict((name, pat) for pat, name, _ in v2b.build_boot_markers("e2a51a4f-bae2-4041-a4e4-51f6774d4e45"))
        cfg_rx = re.compile(markers["cfg_cleared"])
        self.assertIsNotNone(cfg_rx.search("FES dual-boot: cleared one-shot next in FES/BOOT.CFG"))
        self.assertIsNotNone(cfg_rx.search("FES_NATIVE_BOOT_CFG_CLEARED next=fesos"))
        self.assertIsNone(cfg_rx.search("FES dual-boot: attempting fesos"))

    def test_validate_boot_os_and_boot_cfg(self) -> None:
        ok, _ = v2b.validate_boot_os_cleared({"active": "fesos", "default": "linux", "next": ""})
        self.assertTrue(ok)
        self.assertFalse(v2b.validate_boot_os_cleared({"active": "fesos", "next": "fesos"})[0])
        self.assertFalse(v2b.validate_boot_os_cleared({"active": "linux", "next": ""})[0])

        self.assertTrue(v2b.validate_boot_cfg_next_cleared("format=1\ndefault=linux\nnext=\n")[0])
        self.assertFalse(v2b.validate_boot_cfg_next_cleared("format=1\ndefault=linux\nnext=fesos\n")[0])
        self.assertFalse(v2b.validate_boot_cfg_next_cleared("format=1\ndefault=linux\n")[0])

    def test_parse_agent_base_url(self) -> None:
        self.assertEqual(
            v2b.parse_agent_base_url("FES_NATIVE_AGENT_READY target_id=abc addr=192.168.10.207:8182\n"),
            "http://192.168.10.207:8182",
        )
        self.assertEqual(
            v2b.parse_agent_base_url("FES_NATIVE_AGENT_READY target_id=abc addr=192.168.10.3\n"),
            "http://192.168.10.3:8182",
        )
        self.assertIsNone(v2b.parse_agent_base_url("FES_NATIVE_TENFOOT_BEGIN display=fpga-menu\n"))

    def test_verdict_payload_matches_de25_pool_and_provenance(self) -> None:
        for serial in ("TRWU8J8G", "TRWU8CBL"):
            prof = v2b.select_kit_profile(serial)
            verdict = v2b.build_verdict_payload(
                profile=prof,
                restore_verified=True,
                mutated=True,
                repo_root=ROOT,
                pr="514",
                head_sha="a" * 40,
                dirty=False,
                images={"u-boot.itb": "b" * 64},
                started_at="2026-12-18T20:00:00+02:00",
                finished_at="2026-12-18T20:02:00+02:00",
                passed=True,
                harness_path=str(POWERBOAT_DIR / "verify_fesos_2b.py"),
                live_head="a" * 40,
                claim_token="tok-123",
                score={"passed": True},
            )
            board = {"serial": serial, "kit_id": prof["kit_id"]}
            self.assertTrue(de25_pool._verdict_matches_kit(board, verdict))
            self.assertTrue(verdict["head_match"])
            self.assertEqual(verdict["verdict"], "PASS")
            self.assertEqual(verdict["claim_token"], "tok-123")

            standalone = v2b.build_verdict_payload(
                profile=prof,
                restore_verified=True,
                mutated=True,
                repo_root=ROOT,
                pr="",
                head_sha="a" * 40,
                dirty=False,
                images={"u-boot.itb": "b" * 64},
                started_at="2026-12-18T20:00:00+02:00",
                finished_at="2026-12-18T20:02:00+02:00",
                passed=True,
                harness_path=str(POWERBOAT_DIR / "verify_fesos_2b.py"),
                claim_token="tok-123",
            )
            self.assertNotIn("head_match", standalone)
            self.assertNotIn("live_head", standalone)
            self.assertNotIn("pr", standalone)
            with tempfile.TemporaryDirectory() as tmp:
                run_dir = Path(tmp) / "run"
                old_tok = os.environ.get("DE25_CLAIM_TOKEN")
                os.environ["DE25_CLAIM_TOKEN"] = "tok-123"
                try:
                    art = Path(tmp) / "u-boot.itb"
                    fcore = Path(tmp) / "core.fcore"
                    art.write_bytes(b"fit")
                    fcore.write_bytes(b"fcore")
                    runner = v2b.Runner(run_dir, art, fcore, profile=prof)
                    try:
                        self.assertEqual(runner.claim_token, "tok-123")
                        runner.write_state(True)
                        runner.write_verdict(
                            True,
                            head_sha="a" * 40,
                            dirty=False,
                            images={"u-boot.itb": "b" * 64},
                            started_at="2026-12-18T20:00:00+02:00",
                            finished_at="2026-12-18T20:02:00+02:00",
                            passed=True,
                        )
                    finally:
                        runner.logf.close()
                finally:
                    if old_tok is None:
                        os.environ.pop("DE25_CLAIM_TOKEN", None)
                    else:
                        os.environ["DE25_CLAIM_TOKEN"] = old_tok
                self.assertTrue(de25_pool._verified_restore(board, run_dir, claim_token="tok-123"))

    def test_exercise_tamago_http_checks_boot_os_and_routes(self) -> None:
        pkg_id = "030f3c26dd3527ab95494faba4898194f8bb6b992b8fb689ed25c95520770f23"
        srv, thread, token, _ = _mock_fesos_server(boot_next="")
        try:
            with tempfile.TemporaryDirectory() as tmp:
                tmp_path = Path(tmp)
                art = tmp_path / "u-boot.itb"
                fcore = tmp_path / f"{pkg_id}.fcore"
                art.write_bytes(b"fit")
                fcore.write_bytes(b"fcore")
                runner = v2b.Runner(tmp_path / "run", art, fcore, profile=v2b.select_kit_profile("TRWU8CBL"))
                try:
                    res = runner.exercise_fesos_http(f"http://127.0.0.1:{srv.server_port}", token, b"fcore", pkg_id)
                    self.assertEqual(res["checks"]["boot_os"]["next"], "")
                    self.assertEqual(res["checks"]["cpu_hdmi_zx81_reject"], 409)
                    self.assertEqual(res["checks"]["dev_reboot_linux"]["state"], "idle")
                finally:
                    runner.logf.close()
        finally:
            srv.shutdown()
            srv.server_close()
            thread.join(timeout=2)

        # Still fails if GET /v1/boot/os reports uncleared next="fesos".
        srv_bad, thread_bad, token_bad, _ = _mock_fesos_server(boot_next="fesos")
        try:
            with tempfile.TemporaryDirectory() as tmp:
                tmp_path = Path(tmp)
                art = tmp_path / "u-boot.itb"
                fcore = tmp_path / f"{pkg_id}.fcore"
                art.write_bytes(b"fit")
                fcore.write_bytes(b"fcore")
                runner = v2b.Runner(tmp_path / "run", art, fcore, profile=v2b.select_kit_profile("TRWU8CBL"))
                try:
                    with self.assertRaises(AssertionError):
                        runner.exercise_fesos_http(f"http://127.0.0.1:{srv_bad.server_port}", token_bad, b"fcore", pkg_id)
                finally:
                    runner.logf.close()
        finally:
            srv_bad.shutdown()
            srv_bad.server_close()
            thread_bad.join(timeout=2)

    def test_cleanup_return_to_linux_passes_kit_lease(self) -> None:
        # 1. Reuses existing lease token for both POST /v1/stop and POST /v1/boot/os.
        srv, thread, token, state = _mock_fesos_server(boot_next="")
        try:
            state["lease_token"] = "existing-lease-tok"
            with tempfile.TemporaryDirectory() as tmp:
                tmp_path = Path(tmp)
                art = tmp_path / "u-boot.itb"
                fcore = tmp_path / "core.fcore"
                art.write_bytes(b"fit")
                fcore.write_bytes(b"fcore")
                runner = v2b.Runner(tmp_path / "run", art, fcore, profile=v2b.select_kit_profile("TRWU8CBL"))
                try:
                    runner._lease_token = "existing-lease-tok"
                    ok = runner.cleanup_return_to_linux(f"http://127.0.0.1:{srv.server_port}", token)
                    self.assertTrue(ok)
                    self.assertEqual(runner._lease_token, "")
                    self.assertEqual(
                        state["post_calls"],
                        [
                            ("/v1/stop", "existing-lease-tok"),
                            ("/v1/boot/os", "existing-lease-tok"),
                        ],
                    )
                finally:
                    runner.logf.close()
        finally:
            srv.shutdown()
            srv.server_close()
            thread.join(timeout=2)

        # 2. Claims a fresh lease when none is held and passes it to both stop and boot/os.
        srv2, thread2, token2, state2 = _mock_fesos_server(boot_next="")
        try:
            with tempfile.TemporaryDirectory() as tmp:
                tmp_path = Path(tmp)
                art = tmp_path / "u-boot.itb"
                fcore = tmp_path / "core.fcore"
                art.write_bytes(b"fit")
                fcore.write_bytes(b"fcore")
                runner = v2b.Runner(tmp_path / "run", art, fcore, profile=v2b.select_kit_profile("TRWU8CBL"))
                try:
                    self.assertEqual(runner._lease_token, "")
                    ok = runner.cleanup_return_to_linux(f"http://127.0.0.1:{srv2.server_port}", token2)
                    self.assertTrue(ok)
                    self.assertEqual(runner._lease_token, "")
                    self.assertEqual(
                        state2["post_calls"],
                        [
                            ("/v1/kit/claim", ""),
                            ("/v1/stop", "mock-lease-2b"),
                            ("/v1/boot/os", "mock-lease-2b"),
                        ],
                    )
                finally:
                    runner.logf.close()
        finally:
            srv2.shutdown()
            srv2.server_close()
            thread2.join(timeout=2)

    def test_core_upload_paces_one_fixed_length_post_without_pacing_disk_swap(self) -> None:
        srv, thread, token, state = _mock_fesos_server()
        try:
            runner = v2b.Runner.__new__(v2b.Runner)
            runner.opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
            state["lease_token"] = "lease"
            url = f"http://127.0.0.1:{srv.server_port}"
            data = bytes(range(256)) * 16 + b"tail"
            headers = {"Content-Type": "application/octet-stream", "X-FogCast-Kit-Lease": "lease"}
            with mock.patch.object(v2b.time, "sleep") as pause:
                status, _, _ = runner.http_req(url, token, "POST", "/v1/development/core", data, headers)
                self.assertEqual(status, 200)
                self.assertEqual(state["upload"], (data, None))
                self.assertEqual(pause.call_args_list, [mock.call(0.004)] * 3)
                pause.reset_mock()
                runner.http_req(url, token, "POST", "/v1/development/insert-media", data, headers)
                pause.assert_not_called()
            self.assertEqual(state["post_calls"], [
                ("/v1/development/core", "lease"), ("/v1/development/insert-media", "lease"),
            ])
        finally:
            srv.shutdown()
            srv.server_close()
            thread.join(timeout=2)

    def test_partial_core_upload_deadline_does_not_restart_the_post(self) -> None:
        runner = v2b.Runner.__new__(v2b.Runner)
        runner.opener = mock.Mock()
        sent = []

        def send(req, timeout):
            sent.extend(req.data)

        runner.opener.open.side_effect = send
        with mock.patch.object(v2b.time, "monotonic", side_effect=[0, 0, 5]):
            with self.assertRaises(TimeoutError):
                runner.http_req("http://localhost", "tok", "POST", "/v1/development/core",
                                body=b"x" * 4096, timeout=5)
        runner.opener.open.assert_called_once()
        self.assertEqual(sent, [b"x" * 1200])

    def test_http_req_retries_transient_connection_refused(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            runner = v2b.Runner.__new__(v2b.Runner)
            runner.D = Path(tmp)
            runner.logf = open(Path(tmp) / "runner.log", "w", encoding="utf-8")
            try:
                attempts = {"n": 0}

                class _FakeResp:
                    status = 200
                    headers = {"Content-Type": "application/json"}

                    def read(self) -> bytes:
                        return b'{"ok":true}'

                    def __enter__(self) -> "_FakeResp":
                        return self

                    def __exit__(self, *args: object) -> bool:
                        return False

                def _flaky_open(req: object, timeout: float = 30.0) -> _FakeResp:
                    attempts["n"] += 1
                    if attempts["n"] <= 2:
                        raise urllib.error.URLError(ConnectionRefusedError(111, "Connection refused"))
                    return _FakeResp()

                runner.opener = type("Opener", (), {"open": staticmethod(_flaky_open)})()
                with mock.patch.object(v2b.time, "sleep"):
                    st, hdrs, raw = runner.http_req("http://127.0.0.1:8182", "tok", "POST", "/v1/stop")
                self.assertEqual((st, raw, attempts["n"]), (200, b'{"ok":true}', 3))
                self.assertEqual(hdrs.get("content-type"), "application/json")

                timeout_attempts = {"n": 0}

                def _timeout_open(req: object, timeout: float = 30.0) -> _FakeResp:
                    timeout_attempts["n"] += 1
                    raise urllib.error.URLError(TimeoutError("timed out"))

                runner.opener = type("Opener", (), {"open": staticmethod(_timeout_open)})()
                with mock.patch.object(v2b.time, "sleep"):
                    with self.assertRaises(urllib.error.URLError):
                        runner.http_req("http://127.0.0.1:8182", "tok", "POST", "/v1/stop")
                self.assertEqual(timeout_attempts["n"], 1)
            finally:
                runner.logf.close()


def _write_stereo_wav(path: Path, samples: list[int], rate: int = 48000) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    with wave.open(str(path), "wb") as wf:
        wf.setnchannels(2)
        wf.setsampwidth(2)
        wf.setframerate(rate)
        frames = bytearray()
        for s in samples:
            clamped = max(-32768, min(32767, int(s)))
            frames.extend(struct.pack("<hh", clamped, clamped))
        wf.writeframes(bytes(frames))


def _tone_samples(hz: float, amplitude: float, duration_s: float, rate: int = 48000) -> list[int]:
    count = int(duration_s * rate)
    return [int(amplitude * math.sin(2.0 * math.pi * hz * i / rate)) for i in range(count)]


def _click_then_silence_samples(click: int = 14282, duration_s: float = 1.0, rate: int = 48000) -> list[int]:
    samples = [0] * int(duration_s * rate)
    # Single-window MS2109 ALSA startup transient inside window 0 (< 100 ms).
    for i in range(min(130, len(samples))):
        samples[i] = click if i % 2 == 0 else -click
    return samples


class VerifyTamago2BAudioTests(unittest.TestCase):
    def test_audio_wav_skips_window0_startup_click_for_silence(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            wav_path = Path(tmp) / "click.wav"
            _write_stereo_wav(wav_path, _click_then_silence_samples())
            ok_sil, info_sil = v2b.evaluate_hdmi_silence_wav(wav_path)
            self.assertTrue(ok_sil, info_sil)
            self.assertEqual(info_sil["peak_rms"], 0.0)
            self.assertEqual(info_sil["skipped_windows"], 1)

            ok_act, info_act = v2b.evaluate_hdmi_audio_wav(wav_path, min_rms=500.0)
            self.assertFalse(ok_act, info_act)
            self.assertEqual(info_act["peak_rms"], 0.0)

    def test_audio_wav_detects_440hz_tone(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            wav_path = Path(tmp) / "tone440.wav"
            _write_stereo_wav(wav_path, _tone_samples(440.0, 8000.0, 1.5))
            ok, info = v2b.evaluate_hdmi_audio_wav(wav_path, min_rms=500.0, tone_hz=440.0, tolerance=0.05)
            self.assertTrue(ok, info)
            self.assertGreaterEqual(info["held_windows"], 5)
            self.assertIsNotNone(info["median_loud_hz"])
            self.assertAlmostEqual(info["median_loud_hz"], 440.0, delta=22.0)

    def test_audio_wav_opposite_polarity_stereo_not_canceled(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            wav_path = Path(tmp) / "antiphase440.wav"
            left = _tone_samples(440.0, 8000.0, 1.2)
            with wave.open(str(wav_path), "wb") as wf:
                wf.setnchannels(2)
                wf.setsampwidth(2)
                wf.setframerate(48000)
                frames = bytearray()
                for s in left:
                    frames.extend(struct.pack("<hh", s, -s))
                wf.writeframes(bytes(frames))
            ok_act, info_act = v2b.evaluate_hdmi_audio_wav(wav_path, min_rms=500.0, tone_hz=440.0, tolerance=0.05)
            self.assertTrue(ok_act, info_act)
            self.assertGreaterEqual(info_act["held_windows"], 5)
            self.assertAlmostEqual(info_act["median_loud_hz"], 440.0, delta=22.0)
            ok_sil, info_sil = v2b.evaluate_hdmi_silence_wav(wav_path)
            self.assertFalse(ok_sil, info_sil)
            self.assertGreater(info_sil["peak_rms"], 5000.0)

    def test_exercise_tamago_http_with_audio_fcore_passes_and_rejects_silence(self) -> None:
        pkg_id = "030f3c26dd3527ab95494faba4898194f8bb6b992b8fb689ed25c95520770f23"

        def make_recorder(active_samples: list[int], idle_samples: list[int], seen_kits: list[str]):
            class FakeRecorder:
                def __init__(self, evidence: Path, kit: str) -> None:
                    seen_kits.append(kit)
                    self.evidence = Path(evidence)
                    self.path = self.evidence / "hdmi-audio.wav"
                    self.stopped = False

                def start(self) -> None:
                    samples = active_samples if self.evidence.name == "audio-active" else idle_samples
                    _write_stereo_wav(self.path, samples)

                def check(self) -> None:
                    return

                def stop(self) -> None:
                    self.stopped = True

            return FakeRecorder

        # 1. Passing run: 440 Hz tone while active, MS2109 click-then-silence after stop.
        srv, thread, token, _ = _mock_fesos_server(boot_next="")
        seen_kits: list[str] = []
        try:
            with tempfile.TemporaryDirectory() as tmp:
                tmp_path = Path(tmp)
                art = tmp_path / "u-boot.itb"
                fcore = tmp_path / "core.fcore"
                art.write_bytes(b"fit")
                fcore.write_bytes(b"fcore")
                runner = v2b.Runner(
                    tmp_path / "run",
                    art,
                    fcore,
                    profile=v2b.select_kit_profile("TRWU8J8G"),
                    audio_min_rms=500.0,
                    audio_tone_hz=440.0,
                    audio_tolerance=0.05,
                    audio_duration_s=0.0,
                    audio_recorder_cls=make_recorder(
                        _tone_samples(440.0, 8000.0, 1.0),
                        _click_then_silence_samples(),
                        seen_kits,
                    ),
                )
                try:
                    res = runner.exercise_fesos_http(
                        f"http://127.0.0.1:{srv.server_port}",
                        token,
                        b"fcore",
                        pkg_id,
                        audio_fcore_bytes=b"fake-audio-core",
                    )
                    self.assertEqual(seen_kits, ["D25", "D25"])
                    ha = res["checks"]["hdmi_audio"]
                    self.assertEqual(ha["kit_alias"], "D25")
                    self.assertGreaterEqual(ha["active"]["held_windows"], 5)
                    self.assertEqual(ha["idle"]["peak_rms"], 0.0)
                finally:
                    runner.logf.close()
        finally:
            srv.shutdown()
            srv.server_close()
            thread.join(timeout=2)

        # 2. Failing run: pure zeros while active must fail the audio assertion.
        srv2, thread2, token2, _ = _mock_fesos_server(boot_next="")
        seen_kits2: list[str] = []
        try:
            with tempfile.TemporaryDirectory() as tmp:
                tmp_path = Path(tmp)
                art = tmp_path / "u-boot.itb"
                fcore = tmp_path / "core.fcore"
                art.write_bytes(b"fit")
                fcore.write_bytes(b"fcore")
                runner = v2b.Runner(
                    tmp_path / "run",
                    art,
                    fcore,
                    profile=v2b.select_kit_profile("TRWU8J8G"),
                    audio_min_rms=500.0,
                    audio_tone_hz=440.0,
                    audio_duration_s=0.0,
                    audio_recorder_cls=make_recorder([0] * 48000, [0] * 48000, seen_kits2),
                )
                try:
                    with self.assertRaises(AssertionError):
                        runner.exercise_fesos_http(
                            f"http://127.0.0.1:{srv2.server_port}",
                            token2,
                            b"fcore",
                            pkg_id,
                            audio_fcore_bytes=b"fake-audio-core",
                        )
                finally:
                    runner.logf.close()
        finally:
            srv2.shutdown()
            srv2.server_close()
            thread2.join(timeout=2)

    def test_select_kit_profile_from_dynamic_baseline(self) -> None:
        from unittest import mock

        with tempfile.TemporaryDirectory() as tmp:
            bdir = Path(tmp)
            baseline = bdir / "current-restore-de25-TRWU8K04.json"
            baseline.write_text(json.dumps({
                "kit_id": "de25-k04",
                "serial": "TRWU8K04",
                "target_id": "44444444-5555-6666-7777-888888888888",
                "linux_ip": "192.168.10.204",
                "mac": "02:aa:bb:cc:dd:04",
            }), encoding="utf-8")
            with mock.patch.dict(os.environ, {"DE25_BASELINES_DIR": str(bdir)}, clear=False):
                os.environ.pop("DE25_RESTORE_BASELINE", None)
                prof = v2b.select_kit_profile("TRWU8K04")
            self.assertEqual(prof["serial"], "TRWU8K04")
            self.assertEqual(prof["alias"], "K04")
            self.assertEqual(prof["kit_id"], "de25-k04")
            self.assertEqual(prof["linux_ip"], "192.168.10.204")
            self.assertEqual(prof["mac"], "02:aa:bb:cc:dd:04")
            self.assertEqual(prof["record"], baseline)
            with mock.patch.dict(os.environ, {"DE25_BASELINES_DIR": str(bdir)}, clear=False):
                with self.assertRaises(ValueError):
                    v2b.select_kit_profile("TRWU9999")

    def test_audio_mode_auto_and_network_stream(self) -> None:
        from unittest import mock

        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            art = tmp_path / "u-boot.itb"
            fcore = tmp_path / "core.fcore"
            art.write_bytes(b"fit")
            fcore.write_bytes(b"fcore")
            cbl = v2b.Runner(tmp_path / "run-cbl", art, fcore, profile=v2b.select_kit_profile("TRWU8CBL"))
            try:
                self.assertEqual(cbl._effective_audio_mode(), "network")
            finally:
                cbl.logf.close()
            j8g_net = v2b.Runner(tmp_path / "run-j8g", art, fcore, profile=v2b.select_kit_profile("TRWU8J8G"), audio_mode="network")
            try:
                self.assertEqual(j8g_net._effective_audio_mode(), "network")
            finally:
                j8g_net.logf.close()
            with mock.patch.dict(os.environ, {"DE25_VIDEO_MODE": "network"}):
                j8g_env = v2b.Runner(tmp_path / "run-env", art, fcore, profile=v2b.select_kit_profile("TRWU8J8G"), audio_mode="auto")
                try:
                    self.assertEqual(j8g_env._effective_audio_mode(), "network")
                finally:
                    j8g_env.logf.close()
            # J8G owns the default HDMI switch and KIT_CAPTURE mapping.
            clean_env = {k: v for k, v in os.environ.items() if k not in ("DE25_VIDEO_MODE", "DE25_HDMI_SWITCH", "DE25_NO_CAPTURE_KITS", "DE25_CAPTURE_KITS")}
            with mock.patch.dict(os.environ, clean_env, clear=True):
                j8g_hdmi = v2b.Runner(tmp_path / "run-j8g-hdmi", art, fcore, profile=v2b.select_kit_profile("TRWU8J8G"), audio_mode="auto")
                try:
                    self.assertEqual(j8g_hdmi._effective_audio_mode(), "hdmi")
                finally:
                    j8g_hdmi.logf.close()
                # Dynamic third kit (TRWU8K03) must fall back to network audio even with no DE25_VIDEO_MODE,
                # both when the switch is on J8G and when DE25_HDMI_SWITCH=K03 (no KIT_CAPTURE entry).
                bdir = tmp_path / "baselines"
                bdir.mkdir()
                (bdir / "current-restore-de25-TRWU8K03.json").write_text(json.dumps({
                    "kit_id": "de25-k03",
                    "serial": "TRWU8K03",
                    "target_id": "33333333-3333-3333-3333-333333333333",
                    "linux_ip": "192.168.10.203",
                    "mac": "02:aa:bb:cc:dd:03",
                }), encoding="utf-8")
                with mock.patch.dict(os.environ, {"DE25_BASELINES_DIR": str(bdir)}, clear=False):
                    k03_default = v2b.Runner(tmp_path / "run-k03", art, fcore, profile=v2b.select_kit_profile("TRWU8K03"), audio_mode="auto")
                    try:
                        self.assertEqual(k03_default._effective_audio_mode(), "network")
                    finally:
                        k03_default.logf.close()
                with mock.patch.dict(os.environ, {"DE25_BASELINES_DIR": str(bdir), "DE25_HDMI_SWITCH": "K03"}, clear=False):
                    k03_sw = v2b.Runner(tmp_path / "run-k03-sw", art, fcore, profile=v2b.select_kit_profile("TRWU8K03"), audio_mode="auto")
                    try:
                        self.assertEqual(k03_sw._effective_audio_mode(), "network")
                    finally:
                        k03_sw.logf.close()
                # Moving the switch off J8G also forces J8G to network audio.
                with mock.patch.dict(os.environ, {"DE25_HDMI_SWITCH": "CBL", "DE25_NO_CAPTURE_KITS": ""}, clear=False):
                    j8g_moved = v2b.Runner(tmp_path / "run-j8g-moved", art, fcore, profile=v2b.select_kit_profile("TRWU8J8G"), audio_mode="auto")
                    try:
                        self.assertEqual(j8g_moved._effective_audio_mode(), "network")
                    finally:
                        j8g_moved.logf.close()

        # Verify exercise_fesos_http uses NetworkAudioRecorder when audio_mode="network".
        pkg_id = "030f3c26dd3527ab95494faba4898194f8bb6b992b8fb689ed25c95520770f23"
        srv, thread, token, _ = _mock_fesos_server(boot_next="")
        orig_get = srv.RequestHandlerClass.do_GET
        audio_state = {"calls": 0}

        def do_get_with_audio(handler):
            if handler.path.startswith("/v1/audio/stream?format=wav"):
                if handler.headers.get("Authorization") != f"Bearer {token}":
                    handler.send_response(401)
                    handler.end_headers()
                    return
                audio_state["calls"] += 1
                is_active = audio_state["calls"] == 1
                wav_header = struct.pack(
                    "<4sI4s4sIHHIIHH4sI",
                    b"RIFF", 0xFFFFFFFF, b"WAVE",
                    b"fmt ", 16, 1, 2, 48000, 48000 * 4, 4, 16,
                    b"data", 0xFFFFFFFF,
                )
                handler.send_response(200)
                handler.send_header("Content-Type", "audio/wav")
                handler.send_header("X-FES-Audio-Source", "fpga_fifo" if is_active else "silence")
                handler.end_headers()
                samples = _tone_samples(440.0, 8000.0, 0.1) if is_active else [0] * 4800
                chunk = bytearray()
                for s in samples:
                    chunk.extend(struct.pack("<hh", s, s))
                chunk_bytes = bytes(chunk)
                try:
                    handler.wfile.write(wav_header)
                    handler.wfile.flush()
                    import time as _time
                    for _ in range(50):
                        handler.wfile.write(chunk_bytes)
                        handler.wfile.flush()
                        _time.sleep(0.02)
                except (BrokenPipeError, ConnectionResetError, OSError):
                    pass
                return
            orig_get(handler)

        srv.RequestHandlerClass.do_GET = do_get_with_audio
        try:
            with tempfile.TemporaryDirectory() as tmp:
                tmp_path = Path(tmp)
                art = tmp_path / "u-boot.itb"
                fcore = tmp_path / "core.fcore"
                art.write_bytes(b"fit")
                fcore.write_bytes(b"fcore")
                runner = v2b.Runner(
                    tmp_path / "run-net",
                    art,
                    fcore,
                    profile=v2b.select_kit_profile("TRWU8CBL"),
                    audio_min_rms=500.0,
                    audio_tone_hz=440.0,
                    audio_tolerance=0.05,
                    audio_duration_s=0.6,
                    audio_mode="network",
                )
                try:
                    res = runner.exercise_fesos_http(
                        f"http://127.0.0.1:{srv.server_port}",
                        token,
                        b"fcore",
                        pkg_id,
                        audio_fcore_bytes=b"fake-audio-core",
                    )
                    ha = res["checks"]["hdmi_audio"]
                    self.assertEqual(ha["audio_mode"], "network")
                    self.assertEqual(ha["active_source"], "fpga_fifo")
                    self.assertEqual(ha["idle_source"], "silence")
                    self.assertGreaterEqual(ha["active"]["held_windows"], 5)
                    self.assertEqual(ha["idle"]["peak_rms"], 0.0)
                finally:
                    runner.logf.close()
        finally:
            srv.shutdown()
            srv.server_close()
            thread.join(timeout=2)

    def test_core_pilot_fcore_http_checks(self) -> None:
        zx_pkg = "030f3c26dd3527ab95494faba4898194f8bb6b992b8fb689ed25c95520770f23"
        cp_pkg = "1111111111111111111111111111111111111111111111111111111111111111"
        cp_bytes = b"core-pilot-fcore-bytes"
        srv, thread, token, state = _mock_fesos_server(boot_next="")
        orig_get = srv.RequestHandlerClass.do_GET
        orig_post = srv.RequestHandlerClass.do_POST

        def do_get(handler):
            if handler.path == "/v1/status":
                if handler.headers.get("Authorization") != f"Bearer {token}":
                    handler._json(401, {"error": {"code": "unauthorized"}})
                    return
                handler._json(200, {"state": state["status"]})
                return
            orig_get(handler)

        def do_post(handler):
            if handler.headers.get("Authorization") != f"Bearer {token}":
                orig_post(handler)
                return
            if handler.path == "/v1/development/core/inspect":
                n = int(handler.headers.get("Content-Length", "0"))
                body = handler.rfile.read(n) if n > 0 else b""
                if body == cp_bytes:
                    handler._json(
                        200,
                        {
                            "compatible": True,
                            "package_id": cp_pkg,
                            "descriptor": {
                                "format": 6,
                                "abi": {"id": "fes.core", "major": 2, "minor": 0},
                                "core": {"id": "fes.core-pilot"},
                                "media": {
                                    "slots": [
                                        {"target_index": 0, "transport": "rom-load"},
                                        {"target_index": 1, "transport": "removable"},
                                    ]
                                },
                            },
                        },
                    )
                    return
                handler._json(200, {"compatible": True, "package_id": zx_pkg, "descriptor": {"core": {"id": "fes.zx81"}}})
                return
            if handler.path == "/v1/development/core":
                n = int(handler.headers.get("Content-Length", "0"))
                body = handler.rfile.read(n) if n > 0 else b""
                if body == cp_bytes:
                    state["status"] = "active"
                    state["gen"] += 1
                    handler._json(
                        200,
                        {
                            "state": "active",
                            "development": True,
                            "core_package": {
                                "package_id": cp_pkg,
                                "core_id": "fes.core-pilot",
                                "persistence_mode": "volatile",
                                "generation": state["gen"],
                            },
                        },
                    )
                    return
                state["status"] = "active"
                state["gen"] += 1
                state["logs"] += "loaded fes.zx81\n"
                handler._json(
                    200,
                    {
                        "state": "active",
                        "development": True,
                        "core_package": {
                            "package_id": zx_pkg,
                            "core_id": "fes.zx81",
                            "persistence_mode": "volatile",
                            "generation": state["gen"],
                        },
                    },
                )
                return
            if handler.path in ("/v1/development/insert-media", "/v1/development/eject-media"):
                pkg = handler.headers.get("X-FogCast-Package-ID")
                unit = handler.headers.get("X-FogCast-Media-Unit")
                if pkg == cp_pkg and unit == "0":
                    n = int(handler.headers.get("Content-Length", "0"))
                    if n > 0:
                        handler.rfile.read(n)
                    handler._json(409, {"error": {"code": "invalid_state"}})
                    return
                if pkg == cp_pkg and unit == "1":
                    n = int(handler.headers.get("Content-Length", "0"))
                    if n > 0:
                        handler.rfile.read(n)
                    new_state = "ready" if handler.path.endswith("insert-media") else "empty"
                    handler._json(200, {"state": "active", "core_package": {"media_units": [{"unit": 1, "state": new_state}]}})
                    return
            orig_post(handler)

        srv.RequestHandlerClass.do_GET = do_get
        srv.RequestHandlerClass.do_POST = do_post
        try:
            with tempfile.TemporaryDirectory() as tmp:
                tmp_path = Path(tmp)
                art = tmp_path / "u-boot.itb"
                fcore = tmp_path / "core.fcore"
                cp_fcore = tmp_path / "fes.core-pilot.fcore"
                art.write_bytes(b"fit")
                fcore.write_bytes(b"fcore")
                cp_fcore.write_bytes(cp_bytes)
                runner = v2b.Runner(
                    tmp_path / "run-cp",
                    art,
                    fcore,
                    profile=v2b.select_kit_profile("TRWU8J8G"),
                    core_pilot_fcore=cp_fcore,
                )
                try:
                    res = runner.exercise_fesos_http(
                        f"http://127.0.0.1:{srv.server_port}",
                        token,
                        b"fcore",
                        zx_pkg,
                        core_pilot_fcore_bytes=cp_bytes,
                    )
                    cp = res["checks"]["core_pilot"]
                    self.assertEqual(cp["package_id"], cp_pkg)
                    self.assertEqual(cp["format"], 6)
                    self.assertEqual(cp["unit0_live_insert_status"], 409)
                    self.assertEqual(cp["unit0_live_eject_status"], 409)
                    self.assertEqual(cp["unit1_insert_state"], "ready")
                    self.assertEqual(cp["unit1_swap_state"], "ready")
                    self.assertEqual(cp["unit1_eject_state"], "empty")
                    self.assertEqual(cp["stop_state"], "idle")
                finally:
                    runner.logf.close()
        finally:
            srv.shutdown()
            srv.server_close()
            thread.join(timeout=2)

    def test_renew_loop_survives_transient_timeout_and_cleanup_reclaims_expired_lease(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            art = tmp_path / "u-boot.itb"
            fcore = tmp_path / "core.fcore"
            art.write_bytes(b"fit")
            fcore.write_bytes(b"fcore")
            runner = v2b.Runner(tmp_path / "run-lease", art, fcore, profile=v2b.select_kit_profile("TRWU8J8G"))
            try:
                renew_calls = 0
                renew_recovered = threading.Event()
                captured_wait_delays: list[float] = []

                orig_event = v2b.threading.Event

                class _FastStopEvent:
                    def __init__(self) -> None:
                        self._stopped = orig_event()

                    def wait(self, timeout: float | None = None) -> bool:
                        if timeout is not None:
                            captured_wait_delays.append(timeout)
                        return self._stopped.wait(0.01)

                    def set(self) -> None:
                        self._stopped.set()

                    def is_set(self) -> bool:
                        return self._stopped.is_set()

                    def clear(self) -> None:
                        self._stopped.clear()

                def fake_http_req(base_url, tok, method, path, body=None, headers=None, timeout=30.0):
                    nonlocal renew_calls
                    if path == "/v1/kit/claim":
                        tok_val = "fresh-lease" if (headers or {}).get("X-FogCast-Kit-Lease") is None and renew_calls > 0 else "tok-1"
                        return 200, {}, json.dumps({"token": tok_val}).encode()
                    if path == "/v1/kit/renew":
                        renew_calls += 1
                        if renew_calls == 1:
                            raise TimeoutError("simulated MAC pause")
                        if renew_calls == 2:
                            return 503, {}, b"{}"
                        renew_recovered.set()
                        return 200, {}, b"{}"
                    if path == "/v1/stop":
                        return 200, {}, json.dumps({"state": "idle"}).encode()
                    if path == "/v1/boot/os":
                        if (headers or {}).get("X-FogCast-Kit-Lease") == "expired-lease":
                            return 403, {}, json.dumps({"error": {"code": "KIT_LEASE_REQUIRED"}}).encode()
                        return 200, {}, json.dumps({"rebooting": True}).encode()
                    raise AssertionError(f"unexpected path {path}")

                runner.http_req = fake_http_req  # type: ignore[method-assign]
                v2b.threading.Event = _FastStopEvent  # type: ignore[assignment]
                try:
                    runner.claim_lease("http://127.0.0.1:8182", "tok", "test")
                    self.assertTrue(renew_recovered.wait(2.0), "renew loop exited on transient error")
                    runner.stop_lease_renewal()
                finally:
                    v2b.threading.Event = orig_event  # type: ignore[assignment]

                self.assertIn(15.0, captured_wait_delays)
                self.assertIn(3.0, captured_wait_delays)

                runner._lease_token = "expired-lease"
                self.assertTrue(runner.cleanup_return_to_linux("http://127.0.0.1:8182", "tok"))
                self.assertEqual(runner._lease_token, "")
            finally:
                runner.stop_lease_renewal()
                runner.logf.close()

    def test_should_send_ctrl_b_fallback(self) -> None:
        self.assertTrue(v2b.should_send_ctrl_b_fallback(""))
        self.assertTrue(v2b.should_send_ctrl_b_fallback("FES_NATIVE_MENU_STATE frames=42\n"))
        self.assertFalse(v2b.should_send_ctrl_b_fallback("FES_DUALBOOT_TRAMPOLINE next=linux\n"))
        self.assertFalse(v2b.should_send_ctrl_b_fallback("U-Boot 2025.01\n"))
        self.assertFalse(v2b.should_send_ctrl_b_fallback("panic: runtime error\n"))

    def test_ctrl_b_fallback_ignores_initial_uboot_banner(self) -> None:
        # Simulate UART buffer containing initial U-Boot 2025 banner before FesOS
        # became ready, and ensure only post-ready output gates Ctrl-B.
        uart_log = "U-Boot 2025.01 (initial)\nFES_NATIVE_AGENT_READY addr=192.168.10.3:8182\n"
        ready_off = len(uart_log)
        after_ready_idle = uart_log + "FES_NATIVE_MENU_STATE frames=5017\n"
        self.assertFalse(v2b.should_send_ctrl_b_fallback(after_ready_idle))
        self.assertTrue(v2b.should_send_ctrl_b_fallback(after_ready_idle[ready_off:]))
        after_ready_panic = uart_log + "panic: oops\n"
        self.assertFalse(v2b.should_send_ctrl_b_fallback(after_ready_panic[ready_off:]))

    def _run_mock_exercise(self, **server_kwargs) -> dict:
        srv, _, tok, _ = _mock_fesos_server(**server_kwargs)
        try:
            host, port = srv.server_address
            with tempfile.TemporaryDirectory() as tmp:
                run_dir = Path(tmp) / "run"
                runner = v2b.Runner(
                    run_dir,
                    Path(tmp) / "u-boot.itb",
                    Path(tmp) / "030f3c26dd3527ab95494faba4898194f8bb6b992b8fb689ed25c95520770f23.fcore",
                )
                try:
                    return runner.exercise_fesos_http(
                        f"http://{host}:{port}",
                        tok,
                        b"mock-fcore",
                        "030f3c26dd3527ab95494faba4898194f8bb6b992b8fb689ed25c95520770f23",
                    )
                finally:
                    runner.stop_lease_renewal()
                    runner.logf.close()
        finally:
            srv.shutdown()
            srv.server_close()

    def test_contract5_passes_all_eight_surfaces(self) -> None:
        res = self._run_mock_exercise()
        c5 = res["contract5"]
        self.assertTrue(c5["all_passed"])
        self.assertEqual(set(c5["surfaces"]), set(v2b.CONTRACT5_SURFACES))
        for name in v2b.CONTRACT5_SURFACES:
            self.assertTrue(c5["surfaces"][name]["passed"], f"surface {name} failed")

    def test_contract5_watchdog_stall_fails(self) -> None:
        with self.assertRaisesRegex(AssertionError, "watchdog kicks did not advance"):
            self._run_mock_exercise(wdt_advance=False)

    def test_contract5_data_partition_unavailable_fails(self) -> None:
        with self.assertRaisesRegex(AssertionError, "bad data-partition status"):
            self._run_mock_exercise(data_partition_available=False)

    def test_contract5_display_frame_bad_png_or_source_fails(self) -> None:
        with self.assertRaisesRegex(AssertionError, "PNG signature"):
            self._run_mock_exercise(bad_frame_png=True)
        with self.assertRaisesRegex(AssertionError, "bad display frame headers"):
            self._run_mock_exercise(frame_source="raw")

    def test_contract5_dev_input_roundtrip_failure_fails(self) -> None:
        with self.assertRaisesRegex(AssertionError, "development input unavailable"):
            self._run_mock_exercise(input_available=False)
        with self.assertRaisesRegex(AssertionError, "did not clear keyboard state"):
            self._run_mock_exercise(input_sticky=True)

    def test_decode_keyboard_keys_base64(self) -> None:
        self.assertEqual(v2b.decode_keyboard_keys(None), [])
        self.assertEqual(v2b.decode_keyboard_keys(""), [])
        self.assertEqual(v2b.decode_keyboard_keys("Rw=="), [71])
        self.assertEqual(v2b.decode_keyboard_keys("BAU="), [4, 5])
        with self.assertRaisesRegex(AssertionError, "base64 string"):
            v2b.decode_keyboard_keys([71])
        with self.assertRaisesRegex(AssertionError, "invalid base64"):
            v2b.decode_keyboard_keys("not-valid!!!")

    def test_contract5_uart_markers_validation(self) -> None:
        full_uart = "\n".join(
            [
                "FES_NATIVE_HPS_CONTEXT PASS sha256=abc",
                "FES_NATIVE_HPS_IO PASS count=164",
                "FES_NATIVE_PR_SHELL_READY root=FES/PRSHELLS",
                "FES_NATIVE_FESDATA3_MOUNTED label=FESDATA3 block_size=4096 blocks=1000 writable=true",
                "FES_NATIVE_FESDATA3_STORAGE saves=fesdata3/saves",
                "FES_NATIVE_WATCHDOG_ARMED timeout=21.47s",
                "FES_NATIVE_SHARED_USB READY input=multi",
                "FES_NATIVE_NETWORK_DHCP address=192.168.10.3/24",
            ]
        )
        markers = v2b.assert_contract5_uart_markers(full_uart)
        self.assertTrue(all(markers.values()))
        missing_uart = "\n".join(full_uart.splitlines()[:-1])
        with self.assertRaisesRegex(AssertionError, "network_dhcp"):
            v2b.assert_contract5_uart_markers(missing_uart)

    def test_head_override_skips_git_and_notstarted_avoids_head_match_veto(self) -> None:
        prof = v2b.select_kit_profile("TRWU8J8G")
        head = "a" * 40
        verdict = v2b.build_verdict_payload(
            profile=prof,
            restore_verified=True,
            mutated=False,
            repo_root=ROOT,
            pr="1335",
            head_sha=head,
            dirty=False,
            images={"u-boot.itb": "b" * 64},
            started_at="2026-12-26T22:00:00+02:00",
            finished_at="2026-12-26T22:00:05+02:00",
            passed=False,
            harness_path="/tmp/verify_fesos_2b.py",
            live_head="",
            claim_token="tok-ns",
            score={"status": "NOTSTARTED", "reason": "missing UART"},
        )
        self.assertEqual(verdict["verdict"], "NOTSTARTED")
        self.assertTrue(verdict["restore_verified"])
        self.assertFalse(verdict["kit_mutated"])
        self.assertNotIn("head_match", verdict)
        with tempfile.TemporaryDirectory() as tmp:
            run_dir = Path(tmp)
            (run_dir / "verdict.json").write_text(json.dumps(verdict), encoding="utf-8")
            board = {"serial": "TRWU8J8G", "kit_id": "de25-j8g"}
            self.assertEqual(de25_pool._release_veto_reason(board, run_dir, "", claim_token="tok-ns"), "")

            art = run_dir / "UPLOAD.BIN"
            fcore = run_dir / "test.fcore"
            art.write_bytes(b"fit")
            fcore.write_bytes(b"core")
            runner = v2b.Runner(
                run_dir,
                art,
                fcore,
                profile=prof,
                pr="1335",
                kssh="/no/such/kssh",
                head_override=head,
                dirty_override=False,
            )
            with mock.patch.object(v2b.subprocess, "check_output", side_effect=AssertionError("git should not run")):
                rc = runner.run()
            self.assertEqual(rc, 20)
            saved = json.loads((run_dir / "verdict.json").read_text(encoding="utf-8"))
            self.assertEqual(saved["head"], head)
            self.assertEqual(saved["verdict"], "NOTSTARTED")
            self.assertNotIn("head_match", saved)

        with self.assertRaisesRegex(ValueError, "invalid --head"):
            v2b.Runner(Path(tempfile.gettempdir()), Path("a"), Path("b"), profile=prof, head_override="not-a-sha")

    def test_standalone_repo_root_restore_fallback_and_stderr_log(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            fake_repo = root / "repo"
            (fake_repo / "scripts").mkdir(parents=True)
            restore_script = fake_repo / "scripts/de25_restore.py"
            restore_script.write_text("#!/usr/bin/env python3\n", encoding="utf-8")

            with mock.patch.dict(os.environ, {"FES_REPO": str(fake_repo)}):
                self.assertEqual(v2b._resolve_repo_root(), fake_repo)

            sibling_dir = root / "powerboat"
            sibling_dir.mkdir()
            sibling_restore = sibling_dir / "de25_restore.py"
            sibling_restore.write_text("#!/usr/bin/env python3\n", encoding="utf-8")
            with mock.patch.object(v2b, "__file__", str(sibling_dir / "verify_fesos_2b.py")), \
                    mock.patch.object(v2b, "DEFAULT_RESTORE_PY", root / "missing/de25_restore.py"):
                self.assertEqual(v2b.resolve_restore_py(), sibling_restore)

            run_dir = root / "run"
            art = root / "UPLOAD.BIN"
            fcore = root / "test.fcore"
            before = root / "before.json"
            after = root / "after.json"
            art.write_bytes(b"fit")
            fcore.write_bytes(b"core")
            before.write_text("{}\n", encoding="utf-8")
            after.write_text("{}\n", encoding="utf-8")
            runner = v2b.Runner(run_dir, art, fcore, profile=v2b.select_kit_profile("TRWU8J8G"), restore_py=restore_script)
            try:
                fake_proc = mock.Mock(returncode=2, stdout="", stderr="No such file or directory: de25_restore.py\n")
                with mock.patch.object(v2b.subprocess, "run", return_value=fake_proc):
                    ok, frac = runner.run_de25_restore(before, after, "restore-before")
                self.assertFalse(ok)
                self.assertEqual(frac, "0/0")
            finally:
                runner.logf.close()
            log_text = (run_dir / "logs/runner.log").read_text(encoding="utf-8")
            self.assertIn("stderr='No such file or directory: de25_restore.py'", log_text)

    def test_build_boot_markers_accepts_phase1_appcore_selftest_case_count(self) -> None:
        markers = dict((name, pat) for pat, name, _ in v2b.build_boot_markers("target-1"))
        pat = markers["cpuhdmi_selftest"]
        self.assertRegex("FES_NATIVE_CPUHDMI_SELFTEST status=pass cases=7 workers=3 a76=2 duration_us=512000", pat)
        self.assertRegex("FES_NATIVE_CPUHDMI_SELFTEST status=pass cases=12 workers=3 a76=2 duration_us=926720", pat)
        self.assertNotRegex("FES_NATIVE_CPUHDMI_SELFTEST status=pass cases=11 workers=3 a76=2 duration_us=926720", pat)
        self.assertNotRegex("FES_NATIVE_CPUHDMI_SELFTEST status=fail err=mismatch", pat)

    def test_select_kit_profile_resolves_usb_serial_and_env_uart_dev(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            bdir = Path(tmp)
            baseline = bdir / "current-restore-de25-NETDDEE96.json"
            baseline.write_text(json.dumps({
                "serial": "NETDDEE96",
                "kit_id": "de25-e96",
                "target_id": "target-e96",
                "mac": "02:00:00:dd:ee:96",
                "address": "192.168.10.96",
                "usb_serial": "TRWJP4P7",
            }), encoding="utf-8")
            with mock.patch.dict(os.environ, {
                "DE25_BASELINES_DIR": str(bdir),
                "DE25_SERIAL_BY_ID_DIR": "/tmp/by-id",
                "DE25_UART_DEV": "",
            }):
                prof = v2b.select_kit_profile("NETDDEE96")
                self.assertEqual(prof["uart_dev"], "/tmp/by-id/usb-TERASIC_DE25-Nano_TRWJP4P7-if02-port0")
            with mock.patch.dict(os.environ, {
                "DE25_BASELINES_DIR": str(bdir),
                "DE25_UART_DEV": "/tmp/custom/usb-TERASIC_DE25-Nano_TRWJP4P7-if02-port0",
            }):
                prof = v2b.select_kit_profile("NETDDEE96")
                self.assertEqual(prof["uart_dev"], "/tmp/custom/usb-TERASIC_DE25-Nano_TRWJP4P7-if02-port0")

    def test_decode_dc_hybrid_footer_png_rgb_rgba_all_filters_and_palette(self) -> None:
        import struct
        import zlib

        def _chunk(ctype: bytes, data: bytes) -> bytes:
            crc = zlib.crc32(ctype + data) & 0xFFFFFFFF
            return struct.pack(">I", len(data)) + ctype + data + struct.pack(">I", crc)

        def _encode_footer_words() -> list[int]:
            return [
                0x44434859, 2, 1, 1, 1, 0,
                2659565, 4147, 1542007, 465, 0x02325DA5, 120,
                42, 100, 30, 1,
                640, 480, 1, 12,
            ]

        def _filter_row(row: bytes, prev: bytes, ftype: int, bpp: int) -> bytes:
            out = bytearray(len(row))
            if ftype == 0:
                out[:] = row
            elif ftype == 1:
                for i in range(len(row)):
                    left = row[i - bpp] if i >= bpp else 0
                    out[i] = (row[i] - left) & 0xFF
            elif ftype == 2:
                for i in range(len(row)):
                    out[i] = (row[i] - prev[i]) & 0xFF
            elif ftype == 3:
                for i in range(len(row)):
                    left = row[i - bpp] if i >= bpp else 0
                    out[i] = (row[i] - ((left + prev[i]) >> 1)) & 0xFF
            elif ftype == 4:
                for i in range(len(row)):
                    left = row[i - bpp] if i >= bpp else 0
                    up = prev[i]
                    ul = prev[i - bpp] if i >= bpp else 0
                    out[i] = (row[i] - v2b._paeth_predictor(left, up, ul)) & 0xFF
            return bytes([ftype]) + bytes(out)

        def _build_png(w: int, h: int, color_type: int, bit_depth: int, rows: list[bytes], plte: bytes = b"") -> bytes:
            bpp = 3 if color_type == 2 else (4 if color_type == 6 else 1)
            raw = bytearray()
            prev = bytes(len(rows[0]))
            for y, row in enumerate(rows):
                ftype = y % 5
                raw.extend(_filter_row(row, prev, ftype, bpp))
                prev = row
            parts = [
                v2b.PNG_SIGNATURE,
                _chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, bit_depth, color_type, 0, 0, 0)),
            ]
            if plte:
                parts.append(_chunk(b"PLTE", plte))
            parts.append(_chunk(b"IDAT", zlib.compress(bytes(raw), 1)))
            parts.append(_chunk(b"IEND", b""))
            return b"".join(parts)

        words = _encode_footer_words()
        w, h = 1280, 720

        # Test RGB8 (color_type=2) and RGBA8 (color_type=6) across all 5 filters (719 % 5 == 4 -> Paeth).
        for color_type, ch in ((2, 3), (6, 4)):
            footer = bytearray(w * ch)
            for k, val in enumerate(words):
                p0 = (k * 2) * ch
                p1 = (k * 2 + 1) * ch
                footer[p0] = (val >> 24) & 0xFF
                footer[p0 + 1] = (val >> 16) & 0xFF
                footer[p0 + 2] = 0
                footer[p1] = (val >> 8) & 0xFF
                footer[p1 + 1] = 0
                footer[p1 + 2] = val & 0xFF
                if ch == 4:
                    footer[p0 + 3] = 0xFF
                    footer[p1 + 3] = 0xFF
            filler = bytes(w * ch)
            # Non-zero row before last row exercises Up / Average / Paeth filters on row 719.
            prev_row = bytes(((i * 37) & 0xFF) for i in range(w * ch))
            rows = [filler] * (h - 2) + [prev_row, bytes(footer)]
            png_data = _build_png(w, h, color_type, 8, rows)
            dec = v2b.decode_dc_hybrid_footer_png(png_data)
            self.assertIsNotNone(dec)
            self.assertEqual(dec["magic"], "0x44434859")
            self.assertEqual(dec["status"], 2)
            self.assertEqual(dec["ta_csum_got"], "0x02325da5")
            self.assertEqual(dec["disp_w"], 640)
            self.assertEqual(dec["disp_h"], 480)
            self.assertEqual(dec["live_loads"], 1)
            self.assertEqual(dec["live_frames"], 12)

        # Test paletted PLTE (color_type=3) at 8-bit depth.
        palette_list: list[tuple[int, int, int]] = [(0, 0, 0)]
        color_to_idx: dict[tuple[int, int, int], int] = {(0, 0, 0): 0}
        footer_idx = bytearray(w)
        for k, val in enumerate(words):
            for px_i, rgb in (
                (k * 2, ((val >> 24) & 0xFF, (val >> 16) & 0xFF, 0)),
                (k * 2 + 1, ((val >> 8) & 0xFF, 0, val & 0xFF)),
            ):
                if rgb not in color_to_idx:
                    color_to_idx[rgb] = len(palette_list)
                    palette_list.append(rgb)
                footer_idx[px_i] = color_to_idx[rgb]
        plte_bytes = b"".join(bytes(c) for c in palette_list)
        pal_rows = [bytes(w)] * (h - 1) + [bytes(footer_idx)]
        pal_png = _build_png(w, h, 3, 8, pal_rows, plte=plte_bytes)
        dec_pal = v2b.decode_dc_hybrid_footer_png(pal_png)
        self.assertIsNotNone(dec_pal)
        self.assertEqual(dec_pal["disp_w"], 640)
        self.assertEqual(dec_pal["live_frames"], 12)

        # Test 4-bit paletted PLTE.
        p4_list = [(0, 0, 0), (0x44, 0x43, 0), (0x48, 0, 0x59), (0x00, 0x00, 0)]
        p4_bytes = b"".join(bytes(c) for c in p4_list)
        p4_row = bytearray((w + 1) // 2)
        p4_row[0] = (1 << 4) | 2  # px0=1 (0x4443), px1=2 (0x4859) -> magic 0x44434859
        p4_png = _build_png(w, h, 3, 4, [bytes((w + 1) // 2)] * (h - 1) + [bytes(p4_row)], plte=p4_bytes)
        dec_p4 = v2b.decode_dc_hybrid_footer_png(p4_png)
        self.assertIsNotNone(dec_p4)
        self.assertEqual(dec_p4["magic"], "0x44434859")
        self.assertEqual(dec_p4["status"], 0)

        # Invalid / truncated / non-PNG / wrong magic return None.
        self.assertIsNone(v2b.extract_png_last_row_rgb24(b"not a png"))
        self.assertIsNone(v2b.decode_dc_hybrid_footer_png(png_data[:100]))
        bad_png = _build_png(w, h, 2, 8, [bytes(w * 3)] * h)
        self.assertIsNone(v2b.decode_dc_hybrid_footer_png(bad_png))

    def test_dev_reboot_timeout_propagates_without_uart_marker(self) -> None:
        pkg_id = "030f3c26dd3527ab95494faba4898194f8bb6b992b8fb689ed25c95520770f23"
        srv, thread, token, _ = _mock_fesos_server(boot_next="")
        try:
            with tempfile.TemporaryDirectory() as tmp:
                tmp_path = Path(tmp)
                art = tmp_path / "u-boot.itb"
                fcore = tmp_path / f"{pkg_id}.fcore"
                art.write_bytes(b"fit")
                fcore.write_bytes(b"fcore")
                runner = v2b.Runner(tmp_path / "run", art, fcore, profile=v2b.select_kit_profile("TRWU8CBL"))
                orig_http = runner.http_req

                def _timeout_reboot(base_url, tok, method, path, body=None, headers=None, timeout=30.0):
                    if method == "POST" and path == "/v1/development/reboot":
                        raise TimeoutError("timed out")
                    return orig_http(base_url, tok, method, path, body=body, headers=headers, timeout=timeout)

                runner.http_req = _timeout_reboot
                try:
                    with self.assertRaises(TimeoutError):
                        runner.exercise_fesos_http(f"http://127.0.0.1:{srv.server_port}", token, b"fcore", pkg_id)
                finally:
                    runner.logf.close()
        finally:
            srv.shutdown()
            srv.server_close()
            thread.join(timeout=2)

    def test_dev_reboot_timeout_confirmed_by_uart_marker(self) -> None:
        pkg_id = "030f3c26dd3527ab95494faba4898194f8bb6b992b8fb689ed25c95520770f23"
        srv, thread, token, _ = _mock_fesos_server(boot_next="")
        try:
            with tempfile.TemporaryDirectory() as tmp:
                tmp_path = Path(tmp)
                art = tmp_path / "u-boot.itb"
                fcore = tmp_path / f"{pkg_id}.fcore"
                art.write_bytes(b"fit")
                fcore.write_bytes(b"fcore")
                runner = v2b.Runner(tmp_path / "run", art, fcore, profile=v2b.select_kit_profile("TRWU8CBL"))
                runner.uart = {"lock": threading.Lock(), "buf": bytearray(b"BOOT\n")}
                orig_http = runner.http_req

                def _timeout_reboot_with_uart(base_url, tok, method, path, body=None, headers=None, timeout=30.0):
                    if method == "POST" and path == "/v1/development/reboot":
                        with runner.uart["lock"]:
                            runner.uart["buf"].extend(b"FES_NATIVE_DEV_HTTP_REBOOT\n")
                        raise TimeoutError("timed out")
                    return orig_http(base_url, tok, method, path, body=body, headers=headers, timeout=timeout)

                runner.http_req = _timeout_reboot_with_uart
                try:
                    res = runner.exercise_fesos_http(f"http://127.0.0.1:{srv.server_port}", token, b"fcore", pkg_id)
                    rb = res["checks"]["dev_reboot_linux"]
                    self.assertEqual(rb["state"], "idle")
                    self.assertTrue(rb["uart_confirmed"])
                    self.assertIn("TimeoutError", rb["transport_note"])
                finally:
                    runner.logf.close()
        finally:
            srv.shutdown()
            srv.server_close()
            thread.join(timeout=2)


    def test_dreamcast_hybrid_bios_http_checks(self) -> None:
        import io
        import struct
        import zlib
        from unittest import mock

        def _chunk(ctype: bytes, data: bytes) -> bytes:
            crc = zlib.crc32(ctype + data) & 0xFFFFFFFF
            return struct.pack(">I", len(data)) + ctype + data + struct.pack(">I", crc)

        zx_pkg = "030f3c26dd3527ab95494faba4898194f8bb6b992b8fb689ed25c95520770f23"
        dh_pkg = "2222222222222222222222222222222222222222222222222222222222222222"
        dh_bytes = b"dreamcast-hybrid-fcore-bytes"
        bios_bytes = b"B" * (2 * 1024 * 1024)

        def _make_footer_png(
            disp_w: int,
            disp_h: int,
            live_loads: int,
            live_frames: int,
            game_frames: int,
            marker: int,
        ) -> bytes:
            w, h = 1280, 720
            words = [
                0x44434859, 2, 1, 1, 1, 0,
                2500000, 4000, 1500000, 465, 0x02325DA5, 100 + marker,
                game_frames, 10, 30, 1,
                disp_w, disp_h, live_loads, live_frames,
            ]
            footer = bytearray(w * 3)
            for k, val in enumerate(words):
                p0 = (k * 2) * 3
                p1 = (k * 2 + 1) * 3
                footer[p0] = (val >> 24) & 0xFF
                footer[p0 + 1] = (val >> 16) & 0xFF
                footer[p1] = (val >> 8) & 0xFF
                footer[p1 + 2] = val & 0xFF
            top = bytearray(w * 3)
            # Populate visible non-footer center pixels (x in 160..1119) with >= 4 distinct colors.
            for c_i in range(4):
                px = (160 + c_i) * 3
                top[px] = (marker * 37 + c_i * 51) & 0xFF
                top[px + 1] = (marker * 13 + c_i * 67) & 0xFF
                top[px + 2] = (marker * 7 + c_i * 89) & 0xFF
            raw = bytearray()
            raw.extend(b"\x00" + bytes(top))
            for _ in range(h - 2):
                raw.extend(b"\x00" + bytes(w * 3))
            raw.extend(b"\x00" + bytes(footer))
            return (
                v2b.PNG_SIGNATURE
                + _chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0))
                + _chunk(b"IDAT", zlib.compress(bytes(raw), 1))
                + _chunk(b"IEND", b"")
            )

        frame_seq = [
            _make_footer_png(320, 240, 0, 0, 6, 1),    # Breakout f1
            _make_footer_png(320, 240, 0, 0, 12, 2),   # Breakout f2
            _make_footer_png(640, 480, 1, 10, 12, 3),  # BIOS swirl (visible marker=3)
            _make_footer_png(640, 480, 1, 18, 12, 3),  # Footer-only advance (same visible marker=3 -> must skip!)
            _make_footer_png(640, 480, 1, 24, 12, 4),  # Genuine BIOS menu (visible marker=4)
            _make_footer_png(640, 480, 2, 4, 12, 5),   # KOS f1
            _make_footer_png(640, 480, 2, 9, 12, 6),   # KOS f2
            _make_footer_png(320, 240, 2, 0, 14, 7),   # Post-eject Breakout
        ]
        frame_idx = {"i": 0}
        inserted = []

        srv, thread, token, state = _mock_fesos_server(boot_next="")
        orig_get = srv.RequestHandlerClass.do_GET
        orig_post = srv.RequestHandlerClass.do_POST
        dh_active = {"on": False}

        def do_get(handler):
            if handler.path == "/v1/display/frame?source=display&format=png" and dh_active["on"]:
                if handler.headers.get("Authorization") != f"Bearer {token}":
                    handler._json(401, {"error": {"code": "unauthorized"}})
                    return
                idx = min(frame_idx["i"], len(frame_seq) - 1)
                frame_idx["i"] += 1
                data = frame_seq[idx]
                handler.send_response(200)
                handler.send_header("Content-Type", "image/png")
                handler.send_header("Content-Length", str(len(data)))
                handler.end_headers()
                handler.wfile.write(data)
                return
            orig_get(handler)

        def do_post(handler):
            if handler.headers.get("Authorization") != f"Bearer {token}":
                orig_post(handler)
                return
            if handler.path == "/v1/development/core/inspect":
                n = int(handler.headers.get("Content-Length", "0"))
                body = handler.rfile.read(n) if n > 0 else b""
                if body == dh_bytes:
                    handler._json(
                        200,
                        {
                            "compatible": True,
                            "package_id": dh_pkg,
                            "descriptor": {
                                "format": 6,
                                "abi": {"id": "fes.core", "major": 2, "minor": 0},
                                "core": {"id": "fes.dreamcast-hybrid"},
                            },
                        },
                    )
                    return
                handler.rfile = io.BytesIO(body)
                handler.headers.replace_header("Content-Length", str(len(body)))
            elif handler.path == "/v1/development/core":
                n = int(handler.headers.get("Content-Length", "0"))
                body = handler.rfile.read(n) if n > 0 else b""
                if body == dh_bytes:
                    state["gen"] += 1
                    dh_active["on"] = True
                    handler._json(
                        200,
                        {
                            "state": "active",
                            "development": True,
                            "media_units": [{"unit": 0, "state": "empty"}],
                            "core_package": {
                                "package_id": dh_pkg,
                                "core_id": "fes.dreamcast-hybrid",
                                "persistence_mode": "volatile",
                                "generation": state["gen"],
                                "media_units": [{"unit": 0, "state": "empty"}],
                            },
                        },
                    )
                    return
                handler.rfile = io.BytesIO(body)
                handler.headers.replace_header("Content-Length", str(len(body)))
            elif handler.path == "/v1/development/insert-media" and dh_active["on"]:
                n = int(handler.headers.get("Content-Length", "0"))
                body = handler.rfile.read(n) if n > 0 else b""
                inserted.append((handler.headers.get("X-FogCast-Media-Unit"), len(body)))
                handler._json(200, {"state": "active", "core_package": {"media_units": [{"unit": 0, "state": "ready"}]}})
                return
            elif handler.path == "/v1/development/eject-media" and dh_active["on"]:
                handler._json(200, {"state": "active", "core_package": {"media_units": [{"unit": 0, "state": "empty"}]}})
                return
            elif handler.path == "/v1/stop" and dh_active["on"]:
                dh_active["on"] = False
            orig_post(handler)

        srv.RequestHandlerClass.do_GET = do_get
        srv.RequestHandlerClass.do_POST = do_post
        try:
            with tempfile.TemporaryDirectory() as tmp, mock.patch.object(v2b.time, "sleep", return_value=None):
                tmp_path = Path(tmp)
                art = tmp_path / "u-boot.itb"
                fcore = tmp_path / f"{zx_pkg}.fcore"
                dh_fcore = tmp_path / "fes.dreamcast-hybrid.fcore"
                bios_file = tmp_path / "dc_boot.bin"
                art.write_bytes(b"fit")
                fcore.write_bytes(b"fcore")
                dh_fcore.write_bytes(dh_bytes)
                bios_file.write_bytes(bios_bytes)
                run_dir = tmp_path / "run-dh-bios"
                runner = v2b.Runner(
                    run_dir,
                    art,
                    fcore,
                    profile=v2b.select_kit_profile("TRWU8J8G"),
                    dreamcast_hybrid_fcore=dh_fcore,
                    dreamcast_bios=bios_file,
                )
                try:
                    res = runner.exercise_fesos_http(
                        f"http://127.0.0.1:{srv.server_port}",
                        token,
                        b"fcore",
                        zx_pkg,
                        dreamcast_hybrid_fcore_bytes=dh_bytes,
                        dreamcast_bios_bytes=bios_bytes,
                    )
                    m = res["checks"]["dreamcast_hybrid"]["metrics"]
                    self.assertEqual(inserted[0], ("0", 2 * 1024 * 1024))
                    self.assertEqual(inserted[1][0], "0")
                    self.assertGreater(inserted[1][1], 0)
                    bb = m["bios_boot"]
                    self.assertEqual(bb["bios_bytes"], 2 * 1024 * 1024)
                    self.assertEqual(bb["disp_w"], 640)
                    self.assertEqual(bb["disp_h"], 480)
                    self.assertEqual(bb["live_loads"], 1)
                    self.assertEqual(bb["live_frames_swirl"], 18)
                    self.assertEqual(bb["live_frames_menu"], 24)
                    self.assertNotEqual(bb["visible_sha256_swirl"], bb["visible_sha256_menu"])
                    self.assertGreaterEqual(bb["unique_colors_swirl"], 4)
                    self.assertGreaterEqual(bb["unique_colors_menu"], 4)
                    kd = m["kos_demo"]
                    self.assertEqual(kd["live_loads"], 2)
                    self.assertEqual(kd["live_frames_f1"], 4)
                    self.assertEqual(kd["live_frames_f2"], 9)
                    self.assertEqual(kd["eject_disp_w"], 320)
                    for fname in (
                        "dreamcast-hybrid-bios-swirl.png",
                        "dreamcast-hybrid-bios-menu.png",
                        "dreamcast-hybrid-kos-640x480.png",
                        "dreamcast-hybrid-post-eject.png",
                    ):
                        self.assertTrue((run_dir / fname).is_file(), f"missing {fname}")
                finally:
                    runner.logf.close()
        finally:
            srv.shutdown()
            srv.server_close()
            thread.join(timeout=2)

    def test_dreamcast_hybrid_bios_bad_size_rejected(self) -> None:
        import io
        import struct
        import zlib
        from unittest import mock

        def _chunk(ctype: bytes, data: bytes) -> bytes:
            crc = zlib.crc32(ctype + data) & 0xFFFFFFFF
            return struct.pack(">I", len(data)) + ctype + data + struct.pack(">I", crc)

        zx_pkg = "030f3c26dd3527ab95494faba4898194f8bb6b992b8fb689ed25c95520770f23"
        dh_pkg = "2222222222222222222222222222222222222222222222222222222222222222"
        dh_bytes = b"dreamcast-hybrid-fcore-bytes"
        w, h = 1280, 720

        def _make_breakout_png(gf: int, marker: int) -> bytes:
            words = [
                0x44434859, 2, 1, 1, 1, 0,
                2500000, 4000, 1500000, 465, 0x02325DA5, 100 + marker,
                gf, 10, 30, 1,
                320, 240, 0, 0,
            ]
            footer = bytearray(w * 3)
            for k, val in enumerate(words):
                p0 = (k * 2) * 3
                p1 = (k * 2 + 1) * 3
                footer[p0] = (val >> 24) & 0xFF
                footer[p0 + 1] = (val >> 16) & 0xFF
                footer[p1] = (val >> 8) & 0xFF
                footer[p1 + 2] = val & 0xFF
            top = bytes([marker & 0xFF]) + bytes(w * 3 - 1)
            raw = bytearray()
            raw.extend(b"\x00" + top)
            for _ in range(h - 2):
                raw.extend(b"\x00" + bytes(w * 3))
            raw.extend(b"\x00" + bytes(footer))
            return (
                v2b.PNG_SIGNATURE
                + _chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0))
                + _chunk(b"IDAT", zlib.compress(bytes(raw), 1))
                + _chunk(b"IEND", b"")
            )

        frame_seq = [_make_breakout_png(6, 1), _make_breakout_png(12, 2)]
        frame_idx = {"i": 0}
        srv, thread, token, state = _mock_fesos_server(boot_next="")
        orig_get = srv.RequestHandlerClass.do_GET
        orig_post = srv.RequestHandlerClass.do_POST
        dh_active = {"on": False}

        def do_get(handler):
            if handler.path == "/v1/display/frame?source=display&format=png" and dh_active["on"]:
                data = frame_seq[min(frame_idx["i"], len(frame_seq) - 1)]
                frame_idx["i"] += 1
                handler.send_response(200)
                handler.send_header("Content-Type", "image/png")
                handler.send_header("Content-Length", str(len(data)))
                handler.end_headers()
                handler.wfile.write(data)
                return
            orig_get(handler)

        def do_post(handler):
            if handler.headers.get("Authorization") == f"Bearer {token}":
                if handler.path == "/v1/development/core/inspect":
                    n = int(handler.headers.get("Content-Length", "0"))
                    body = handler.rfile.read(n) if n > 0 else b""
                    if body == dh_bytes:
                        handler._json(
                            200,
                            {
                                "compatible": True,
                                "package_id": dh_pkg,
                                "descriptor": {
                                    "format": 6,
                                    "abi": {"id": "fes.core", "major": 2, "minor": 0},
                                    "core": {"id": "fes.dreamcast-hybrid"},
                                },
                            },
                        )
                        return
                    handler.rfile = io.BytesIO(body)
                    handler.headers.replace_header("Content-Length", str(len(body)))
                elif handler.path == "/v1/development/core":
                    n = int(handler.headers.get("Content-Length", "0"))
                    body = handler.rfile.read(n) if n > 0 else b""
                    if body == dh_bytes:
                        state["gen"] += 1
                        dh_active["on"] = True
                        handler._json(
                            200,
                            {
                                "state": "active",
                                "development": True,
                                "media_units": [{"unit": 0, "state": "empty"}],
                                "core_package": {
                                    "package_id": dh_pkg,
                                    "core_id": "fes.dreamcast-hybrid",
                                    "persistence_mode": "volatile",
                                    "generation": state["gen"],
                                    "media_units": [{"unit": 0, "state": "empty"}],
                                },
                            },
                        )
                        return
                    handler.rfile = io.BytesIO(body)
                    handler.headers.replace_header("Content-Length", str(len(body)))
            orig_post(handler)

        srv.RequestHandlerClass.do_GET = do_get
        srv.RequestHandlerClass.do_POST = do_post
        try:
            with tempfile.TemporaryDirectory() as tmp, mock.patch.object(v2b.time, "sleep", return_value=None):
                tmp_path = Path(tmp)
                art = tmp_path / "u-boot.itb"
                fcore = tmp_path / f"{zx_pkg}.fcore"
                art.write_bytes(b"fit")
                fcore.write_bytes(b"fcore")
                runner = v2b.Runner(tmp_path / "run-bad-bios", art, fcore, profile=v2b.select_kit_profile("TRWU8J8G"))
                try:
                    with self.assertRaisesRegex(AssertionError, "must be 2 MiB"):
                        runner.exercise_fesos_http(
                            f"http://127.0.0.1:{srv.server_port}",
                            token,
                            b"fcore",
                            zx_pkg,
                            dreamcast_hybrid_fcore_bytes=dh_bytes,
                            dreamcast_bios_bytes=b"too-short",
                        )
                finally:
                    runner.logf.close()
        finally:
            srv.shutdown()
            srv.server_close()
            thread.join(timeout=2)

    def test_http_req_paces_large_media_uploads_only(self) -> None:
        from unittest import mock

        class _FakeResp:
            status = 200
            headers = {"Content-Type": "application/json"}

            def __enter__(self):
                return self

            def __exit__(self, *args):
                return False

            def read(self) -> bytes:
                return b'{"ok":true}'

        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            art = tmp_path / "u-boot.itb"
            fcore = tmp_path / "core.fcore"
            art.write_bytes(b"fit")
            fcore.write_bytes(b"fcore")
            runner = v2b.Runner(tmp_path / "run-pace", art, fcore, profile=v2b.select_kit_profile("TRWU8J8G"))
            try:
                captured: list = []

                def _fake_open(req, timeout=0.0):
                    captured.append((req, timeout))
                    return _FakeResp()

                with (
                    mock.patch.object(runner.opener, "open", side_effect=_fake_open),
                    mock.patch.object(v2b, "_paced_core_upload", wraps=v2b._paced_core_upload) as spy,
                ):
                    large = b"X" * 20000
                    st, _, _ = runner.http_req(
                        "http://127.0.0.1:1",
                        "tok",
                        "POST",
                        "/v1/development/insert-media",
                        body=large,
                        headers={"Content-Type": "application/octet-stream"},
                        timeout=180.0,
                    )
                    self.assertEqual(st, 200)
                    spy.assert_called_once_with(large, 180.0)
                    self.assertEqual(captured[-1][0].get_header("Content-length"), str(len(large)))
                    self.assertNotIsInstance(captured[-1][0].data, bytes)

                    small = b"Y" * 16384
                    st2, _, _ = runner.http_req(
                        "http://127.0.0.1:1",
                        "tok",
                        "POST",
                        "/v1/development/insert-media",
                        body=small,
                        headers={"Content-Type": "application/octet-stream"},
                        timeout=30.0,
                    )
                    self.assertEqual(st2, 200)
                    self.assertEqual(spy.call_count, 1)
                    self.assertEqual(captured[-1][0].data, small)
            finally:
                runner.logf.close()


if __name__ == "__main__":
    unittest.main()
