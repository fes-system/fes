#!/usr/bin/env python3
"""Self-contained unit tests for FogCast target registration in kit_join.py."""

from __future__ import annotations

import contextlib
import hashlib
import io
import json
import os
from pathlib import Path
import sys
import tempfile
import types
import unittest
from unittest import mock
import urllib.error


def _install_fake_pool() -> types.ModuleType:
    """Install a minimal de25_pool stub so kit_join imports without powerboat files."""
    if "de25_pool" in sys.modules:
        return sys.modules["de25_pool"]
    stub = types.ModuleType("de25_pool")
    stub.DEFAULT_KSSH = Path("/usr/bin/false")
    stub._dir = Path(tempfile.gettempdir())
    stub.baselines_dir = lambda: stub._dir / "baselines"
    stub.kit_status_dir = lambda: stub._dir / "status"
    stub.discover_boards = lambda: {}

    def _build_board(serial: str, status_dir: Path, joined: bool = False) -> dict:
        short = serial[-3:]
        kit_id = f"de25-{short.lower()}"
        return {
            "serial": serial,
            "short": short,
            "kit_id": kit_id,
            "free_marker": f"KIT {short} FREE",
            "status": status_dir / f"{kit_id}.md",
            "restore_baseline": stub.baselines_dir() / f"current-restore-{kit_id}.json",
            "locks": [stub._dir / "locks" / f"{kit_id}.lock"],
        }

    stub._build_board = _build_board
    stub._last_heading = lambda path: (
        [line for line in path.read_text().splitlines() if line.startswith("## ")][-1]
        if path.is_file() and any(line.startswith("## ") for line in path.read_text().splitlines())
        else ""
    )
    stub._heading_free = lambda board, heading: board["free_marker"] in heading
    stub._append_status = lambda path, line: path.write_text(path.read_text() + line)
    sys.modules["de25_pool"] = stub
    return stub


_POOL_STUB = _install_fake_pool()
import kit_join  # noqa: E402


TOKEN_A = "a" * 64
TOKEN_B = "0123456789abcdef" * 4
TARGET_ID_3BD = "33333333-2222-3333-4444-555555555555"
TARGET_ID_OTHER = "11111111-2222-3333-4444-555555555555"


class _FakeResponse:
    def __init__(self, body: bytes) -> None:
        self._body = body

    def read(self) -> bytes:
        return self._body

    def __enter__(self) -> "_FakeResponse":
        return self

    def __exit__(self, *_args) -> bool:
        return False


class _MockFogcastOpener:
    def __init__(self, settings: dict, patch_error: Exception | None = None, get_error: Exception | None = None):
        self.settings = settings
        self.patch_error = patch_error
        self.get_error = get_error
        self.requests: list[tuple[str, str, dict | None]] = []

    def __call__(self, req, timeout=None):
        method = req.get_method()
        body = json.loads(req.data.decode("utf-8")) if req.data else None
        self.requests.append((method, req.full_url, body))
        if method == "GET":
            if self.get_error is not None:
                raise self.get_error
            return _FakeResponse(json.dumps(self.settings).encode("utf-8"))
        if method == "PATCH":
            if self.patch_error is not None:
                raise self.patch_error
            self.settings = {"targets": body["targets"]}
            return _FakeResponse(json.dumps(self.settings).encode("utf-8"))
        raise AssertionError(f"unexpected method {method}")


class FogcastTargetTests(unittest.TestCase):
    def test_new_target_payload_preserves_existing_without_agent(self) -> None:
        opener = _MockFogcastOpener({
            "targets": [
                {
                    "name": "de25-a",
                    "target_id": TARGET_ID_OTHER,
                    "address": "http://192.0.2.10:8182",
                    "enabled": True,
                    "agent_configured": True,
                },
                {
                    "name": "de25-b",
                    "target_id": "22222222-2222-3333-4444-555555555555",
                    "address": "http://192.0.2.11:8182",
                    "enabled": False,
                    "agent_configured": True,
                },
            ]
        })
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            ok = kit_join.ensure_fogcast_target(
                TARGET_ID_3BD, "de25-3bd", "192.168.10.120", TOKEN_A, opener=opener
            )
        self.assertTrue(ok)
        self.assertEqual([m for m, _, _ in opener.requests], ["GET", "PATCH"])
        patch_targets = opener.requests[1][2]["targets"]
        self.assertEqual(len(patch_targets), 3)
        for existing in patch_targets[:2]:
            self.assertNotIn("agent", existing)
            self.assertNotIn("agent_configured", existing)
        self.assertEqual(patch_targets[1]["enabled"], False)
        self.assertEqual(
            patch_targets[2],
            {
                "name": "de25-3bd",
                "target_id": TARGET_ID_3BD,
                "address": "http://192.168.10.120:8182",
                "enabled": True,
                "agent": TOKEN_A,
            },
        )
        self.assertNotIn(TOKEN_A, out.getvalue())

    def test_noop_when_already_present(self) -> None:
        opener = _MockFogcastOpener({
            "targets": [
                {
                    "name": "de25-3bd",
                    "target_id": TARGET_ID_3BD,
                    "address": "http://192.168.10.120:8182",
                    "enabled": True,
                    "agent_configured": True,
                }
            ]
        })
        ok = kit_join.ensure_fogcast_target(
            TARGET_ID_3BD, "de25-3bd", "192.168.10.120", TOKEN_A, opener=opener
        )
        self.assertTrue(ok)
        self.assertEqual([m for m, _, _ in opener.requests], ["GET"])

    def test_address_update_keeps_existing_tokens_omitted(self) -> None:
        opener = _MockFogcastOpener({
            "targets": [
                {
                    "name": "de25-a",
                    "target_id": TARGET_ID_OTHER,
                    "address": "http://192.0.2.10:8182",
                    "enabled": True,
                    "agent_configured": True,
                },
                {
                    "name": "de25-3bd",
                    "target_id": TARGET_ID_3BD,
                    "address": "http://192.168.10.99:8182",
                    "enabled": True,
                    "agent_configured": True,
                },
            ]
        })
        ok = kit_join.ensure_fogcast_target(
            TARGET_ID_3BD, "de25-3bd", "192.168.10.120", TOKEN_A, opener=opener
        )
        self.assertTrue(ok)
        self.assertEqual([m for m, _, _ in opener.requests], ["GET", "PATCH"])
        patch_targets = opener.requests[1][2]["targets"]
        self.assertEqual(len(patch_targets), 2)
        self.assertNotIn("agent", patch_targets[0])
        self.assertEqual(
            patch_targets[1],
            {
                "name": "de25-3bd",
                "target_id": TARGET_ID_3BD,
                "address": "http://192.168.10.120:8182",
                "enabled": True,
            },
        )

    def test_same_name_different_target_id_updates_in_place(self) -> None:
        opener = _MockFogcastOpener({
            "targets": [
                {
                    "name": "de25-3bd",
                    "target_id": TARGET_ID_OTHER,
                    "address": "http://192.168.10.50:8182",
                    "enabled": True,
                    "agent_configured": True,
                }
            ]
        })
        ok = kit_join.ensure_fogcast_target(
            TARGET_ID_3BD, "de25-3bd", "192.168.10.120", TOKEN_B, opener=opener
        )
        self.assertTrue(ok)
        patch_targets = opener.requests[1][2]["targets"]
        self.assertEqual(len(patch_targets), 1)
        self.assertEqual(
            patch_targets[0],
            {
                "name": "de25-3bd",
                "target_id": TARGET_ID_3BD,
                "address": "http://192.168.10.120:8182",
                "enabled": True,
                "agent": TOKEN_B,
            },
        )

    def test_patch_failure_swallowed_without_leaking_token(self) -> None:
        err = urllib.error.HTTPError(
            kit_join.DEFAULT_FOGCAST_SETTINGS_URL,
            500,
            f"Internal Error {TOKEN_A}",
            hdrs=None,
            fp=None,
        )
        opener = _MockFogcastOpener({"targets": []}, patch_error=err)
        out = io.StringIO()
        err_stream = io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err_stream):
            ok = kit_join.ensure_fogcast_target(
                TARGET_ID_3BD, "de25-3bd", "192.168.10.120", TOKEN_A, opener=opener
            )
        self.assertFalse(ok)
        self.assertEqual(out.getvalue().strip(), "kit_join: fogcast target add failed: HTTP 500")
        self.assertEqual(err_stream.getvalue(), "")
        self.assertNotIn(TOKEN_A, out.getvalue())

    def test_get_connection_failure_swallowed(self) -> None:
        opener = _MockFogcastOpener(
            {"targets": []},
            get_error=urllib.error.URLError(ConnectionRefusedError("Connection refused")),
        )
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            ok = kit_join.ensure_fogcast_target(
                TARGET_ID_3BD, "de25-3bd", "192.168.10.120", TOKEN_A, opener=opener
            )
        self.assertFalse(ok)
        self.assertIn("kit_join: fogcast target add failed:", out.getvalue())
        self.assertNotIn(TOKEN_A, out.getvalue())

    def test_invalid_token_rejected_for_new_target(self) -> None:
        for bad in (None, "", "abc", "A" * 64, "g" * 64):
            opener = _MockFogcastOpener({"targets": []})
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                ok = kit_join.ensure_fogcast_target(
                    TARGET_ID_3BD, "de25-3bd", "192.168.10.120", bad, opener=opener
                )
            self.assertFalse(ok)
            self.assertEqual([m for m, _, _ in opener.requests], ["GET"])
            self.assertIn("missing or invalid agent token", out.getvalue())

    def test_join_and_run_register_target_and_never_leak_token(self) -> None:
        native = "boot_id=boot-1\nkernel=6.6.0\nmac=02:11:22:33:03:bd\nmounts\n"
        parts = {
            "machine": "aarch64\n",
            "dev_mode": json.dumps({"enabled": True}),
            "target_id": TARGET_ID_3BD + "\n",
            "kit_sw": ("c" * 64) + "\n",
            "agent_token": TOKEN_B + "\n",
            "health": json.dumps({
                "ready": True,
                "boot_id": "boot-1",
                "artifacts": {"image_sha256": "d" * 64},
            }),
            "status": json.dumps({"state": "idle"}),
            "lease": json.dumps({"state": "free"}),
            "native": native,
        }
        opener = _MockFogcastOpener(
            {"targets": []},
            patch_error=urllib.error.HTTPError(
                kit_join.DEFAULT_FOGCAST_SETTINGS_URL, 500, "Server Error", None, None
            ),
        )
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            _POOL_STUB._dir = tmp_path
            joined_dir = tmp_path / "joined"
            out = io.StringIO()
            err = io.StringIO()
            with mock.patch.dict(os.environ, {"DE25_JOINED_DIR": str(joined_dir)}), \
                 mock.patch.object(kit_join, "probe", return_value=parts), \
                 mock.patch.object(kit_join.urllib.request, "urlopen", side_effect=opener), \
                 contextlib.redirect_stdout(out), \
                 contextlib.redirect_stderr(err):
                rc = kit_join.run({TARGET_ID_3BD: "192.168.10.120"})

            self.assertEqual(rc, 0)
            stdout_text = out.getvalue()
            stderr_text = err.getvalue()
            self.assertIn("joined the pool", stdout_text)
            self.assertIn("kit_join: fogcast target add failed: HTTP 500", stdout_text)
            self.assertNotIn(TOKEN_B, stdout_text)
            self.assertNotIn(TOKEN_B, stderr_text)

            # Verify token is not stored in any written file (record, status, address).
            for path in tmp_path.rglob("*"):
                if path.is_file():
                    self.assertNotIn(TOKEN_B, path.read_text(), f"token leaked in {path}")

            # Verify baseline_state_sha256 matches native alone (token not part of native).
            record = json.loads((tmp_path / "baselines" / "current-restore-de25-3bd.json").read_text())
            self.assertEqual(record["baseline_state_sha256"], hashlib.sha256(native.encode()).hexdigest())

            # Second pass (refresh) succeeds when FogCast API recovers.
            opener.patch_error = None
            out2 = io.StringIO()
            with mock.patch.dict(os.environ, {"DE25_JOINED_DIR": str(joined_dir)}), \
                 mock.patch.object(kit_join, "probe", return_value=parts), \
                 mock.patch.object(kit_join.urllib.request, "urlopen", side_effect=opener), \
                 contextlib.redirect_stdout(out2):
                rc2 = kit_join.run({TARGET_ID_3BD: "192.168.10.120"})
            self.assertEqual(rc2, 0)
            self.assertNotIn(TOKEN_B, out2.getvalue())
            self.assertEqual(opener.settings["targets"][0]["target_id"], TARGET_ID_3BD)
            self.assertEqual(opener.settings["targets"][0]["name"], "de25-3bd")
            self.assertEqual(opener.settings["targets"][0]["address"], "http://192.168.10.120:8182")


if __name__ == "__main__":
    unittest.main()
