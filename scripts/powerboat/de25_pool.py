#!/usr/bin/env python3
"""Capability-aware physical-board selection and FIFO lease queue for DE25 kits.

DE25 kits of one type are equivalent (Deano, 2026-12-10, fes#133): both J8G and
CBL take any DE25 job and the first free capable one is used. The one difference
is HDMI capture. Both kits share a single physical HDMI switch. Capture defaults
to J8G (Deano, 2026-12-15): CBL has a USB fault, so video jobs and jobs that do
not declare ``needs_video`` go to J8G and wait for it. ``--kit CBL`` with video
is refused while capture is on J8G. Jobs that declare ``needs_video`` = no prefer
CBL, which leaves J8G free for video. Record a moved switch with
DE25_HDMI_SWITCH=CBL or J8G, or a one-word file ``DE25_HDMI_SWITCH`` next to this
module. ``DE25_HDMI_SWITCH=J8G`` still pins capture to J8G. A video job is never
put on the kit that does not have capture.

Callers passing ``--wait`` join a file-backed FIFO ticket queue under
``DE25_QUEUE_DIR`` (default ``/home/deano/fes-hil/locks/de25-queue``). Each waiter
holds an exclusive ``flock`` on its own ticket file, so crashed or ``SIGKILL``ed
waiters are pruned automatically with zero daemon processes.
"""

from __future__ import annotations

import argparse
from contextlib import contextmanager
import datetime
import fcntl
import itertools
import json
import os
from pathlib import Path
import re
import secrets
import signal
import stat
import subprocess
import sys
import tempfile
import threading
import time
from typing import Iterable


BOARDS = {
    "TRWU8J8G": {
        "kit_id": "de25-j8g",
        "serial": "TRWU8J8G",
        "capabilities": frozenset({"serial", "ssh"}),  # hdmi_capture is dynamic: see hdmi_switch()
        "status": Path("/home/deano/kit-status/de25-TRWU8J8G-STATUS.md"),
        "locks": (
            Path("/home/deano/kit-status/de25-TRWU8J8G-STATUS.lock"),
            Path("/home/deano/kit-status/de25-TRWU8J8G-STATUS.md.lock"),
            Path("/home/deano/kit-status/de25-TRWU8J8G-UART.lock"),
            Path("/home/deano/fes-hil/locks/de25-j8g.lock"),
        ),
        "free_marker": "KIT D25 FREE (baseline verified)",
        "free_markers": ("KIT D25 FREE (baseline verified)", "KIT D25 FREE (Linux image verified)"),
        "restore_baseline": "/home/deano/fes-hil/baselines/current-restore-de25.json",
    },
    "TRWU8CBL": {
        "kit_id": "de25-cbl",
        "serial": "TRWU8CBL",
        "capabilities": frozenset({"serial", "ssh"}),  # hdmi_capture is dynamic: see hdmi_switch()
        "status": Path("/home/deano/kit-status/de25-TRWU8CBL-STATUS.md"),
        "locks": (
            Path("/home/deano/kit-status/de25-TRWU8CBL-STATUS.lock"),
            Path("/home/deano/kit-status/de25-TRWU8CBL-STATUS.md.lock"),
            Path("/home/deano/kit-status/de25-TRWU8CBL-UART.lock"),
            Path("/home/deano/fes-hil/locks/de25-cbl.lock"),
        ),
        "free_marker": "KIT D25 FREE (baseline verified)",
        "free_markers": ("KIT D25 FREE (baseline verified)", "KIT D25 FREE (Linux image verified)"),
        "restore_baseline": "/home/deano/fes-hil/baselines/current-restore-de25-TRWU8CBL.json",
    },
}


SWITCH_FILE = Path(__file__).resolve().parent / "DE25_HDMI_SWITCH"
SHORT = {"TRWU8J8G": "J8G", "TRWU8CBL": "CBL"}
DEFAULT_QUEUE_DIR = Path("/home/deano/fes-hil/locks/de25-queue")
DEFAULT_POLL_SECONDS = 2.0
_TICKET_SEQ = itertools.count()

# Deano: J8G is out of dispatch until he says otherwise (Dec 7 2026). Set DE25_ALLOW_J8G=1 only with his OK.
OUT_OF_DISPATCH = set()  # J8G back in dispatch: Deano via Bob 2026-12-08 20:29 Sofia


def queue_dir(override: str | os.PathLike | None = None) -> Path:
    """Directory storing FIFO ticket files and queue.lock."""
    if override is not None:
        return Path(override)
    raw = os.environ.get("DE25_QUEUE_DIR")
    return Path(raw) if raw else DEFAULT_QUEUE_DIR


def _poll_seconds(override: float | None = None) -> float:
    if override is not None:
        return max(0.01, float(override))
    raw = os.environ.get("DE25_QUEUE_POLL_SECONDS")
    if not raw:
        return DEFAULT_POLL_SECONDS
    try:
        return max(0.01, float(raw))
    except ValueError:
        return DEFAULT_POLL_SECONDS


def hdmi_switch() -> str:
    """Serial of the board the shared HDMI capture switch is routed to (default J8G).

    Unset, empty, J8G and TRWU8J8G select J8G. CBL and TRWU8CBL select CBL.
    The environment wins over the switch file. Any other value selects J8G.
    """
    raw = os.environ.get("DE25_HDMI_SWITCH")
    if not raw:
        try:
            raw = SWITCH_FILE.read_text()
        except OSError:
            raw = ""
    if raw.strip().upper() in ("CBL", "TRWU8CBL"):
        return "TRWU8CBL"
    return "TRWU8J8G"


def board_capabilities(name: str, switch: str | None = None) -> frozenset:
    caps = set(BOARDS[name]["capabilities"])
    if name == (switch or hdmi_switch()):
        caps.add("hdmi_capture")
    return frozenset(caps)


def eligible_boards(needs_video: bool | None = None, switch: str | None = None) -> tuple[str, ...]:
    """Return board order for a job; unspecified needs are video jobs."""
    video = True if needs_video is None else bool(needs_video)
    sw = switch or hdmi_switch()
    needed = {"serial", "ssh"} | ({"hdmi_capture"} if video else set())
    names = [n for n in BOARDS if needed <= board_capabilities(n, sw)]
    if not video:  # keep the capture kit free for video jobs
        names.sort(key=lambda n: "hdmi_capture" in board_capabilities(n, sw))
    return tuple(names)


def choose_board(needs_video: bool | None = None,
                 available: Iterable[str] | None = None,
                 switch: str | None = None) -> str | None:
    """Choose the first free capable board; both DE25 kits are otherwise equivalent."""
    free = set(available) if available is not None else set(BOARDS)
    return next((name for name in eligible_boards(needs_video, switch) if name in free), None)


def refusal(needs_video: bool | None, available: Iterable[str],
            switch: str | None = None) -> str:
    """Why a video job gets no board although another DE25 kit is free ('' if none)."""
    video = True if needs_video is None else bool(needs_video)
    sw = switch or hdmi_switch()
    free = set(available)
    if not video or choose_board(needs_video, free, sw) is not None:
        return ""
    other = next((n for n in free if n != sw), None)
    if other is None:
        return ""
    return (f"video job waits: HDMI capture is on {SHORT[sw]} (busy); {SHORT[other]} is free but has no capture. "
            f"Deano must flip the shared HDMI switch to {SHORT[other]}, then set DE25_HDMI_SWITCH={SHORT[other]} "
            f"(or write it to {SWITCH_FILE}); nothing flips it automatically")


def _lock_held(path: Path) -> bool:
    """Read /proc/locks without acquiring a kit lock or disturbing its holder."""
    if not path.exists():
        return False
    st = path.stat()
    wanted = (os.major(st.st_dev), os.minor(st.st_dev), st.st_ino)
    try:
        rows = Path("/proc/locks").read_text().splitlines()
    except OSError:
        return False
    for row in rows:
        if "->" in row.split():
            continue
        for token in row.split():
            parts = token.split(":")
            if len(parts) != 3:
                continue
            try:
                key = (int(parts[0], 16), int(parts[1], 16), int(parts[2]))
            except ValueError:
                continue
            if key == wanted:
                return True
    return False


def _heading_free(board: dict, heading: str) -> bool:
    """True if the last ledger heading is any accepted FREE marker for the board."""
    if not heading:
        return False
    # Bob 2026-12-10: a deliberate HELD keep-out (kit_hold.py) is never free, like a claim.
    state = re.search(r"\bKIT \S+ (FREE|IN USE|HELD|HOLD|RESTORE_INCOMPLETE|CLAIMED)\b", heading)
    if state and state.group(1) in ("HELD", "HOLD"):
        return False
    return any(m in heading for m in board.get("free_markers", (board["free_marker"],)))


def available_boards() -> tuple[str, ...]:
    """Return currently FREE boards with the required locks unheld."""
    result = []
    for name, board in BOARDS.items():
        if name in OUT_OF_DISPATCH:
            continue
        try:
            headings = [line for line in board["status"].read_text().splitlines()
                        if line.startswith("## ")]
        except OSError:
            continue
        if not headings or not _heading_free(board, headings[-1]):
            continue
        if any(_lock_held(lock) for lock in board["locks"]):
            continue
        result.append(name)
    return tuple(result)


def check() -> dict:
    """Policy checks with synthetic availability and switch, independent of live claims."""
    both = ("TRWU8J8G", "TRWU8CBL")
    j8g, cbl = "TRWU8J8G", "TRWU8CBL"
    checks = {
        "video_picks_j8g": choose_board(True, both, j8g) == j8g,
        "undeclared_defaults_to_video": choose_board(None, both, j8g) == j8g,
        "nonvideo_prefers_kit_without_capture": choose_board(False, both, j8g) == cbl,
        "nonvideo_uses_j8g_when_cbl_busy": choose_board(False, (j8g,), j8g) == j8g,
        "nonvideo_uses_cbl_when_j8g_busy": choose_board(False, (cbl,), j8g) == cbl,
        "video_never_uses_cbl_while_switch_on_j8g": choose_board(True, (cbl,), j8g) is None,
        "undeclared_never_uses_cbl_while_switch_on_j8g": choose_board(None, (cbl,), j8g) is None,
        "video_kit_cbl_refused": _ticket_candidates(True, "CBL", j8g) == (),
        "undeclared_kit_cbl_refused": _ticket_candidates(None, "CBL", j8g) == (),
        "nonvideo_kit_cbl_allowed": _ticket_candidates(False, "CBL", j8g) == (cbl,),
        "refusal_names_hdmi_switch": "flip the shared HDMI switch" in refusal(True, (cbl,), j8g),
        "no_refusal_when_capture_kit_free": refusal(True, both, j8g) == "",
        "cbl_switch_video_picks_cbl": choose_board(True, both, cbl) == cbl,
        "cbl_switch_video_never_uses_j8g": choose_board(True, (j8g,), cbl) is None,
        "cbl_switch_nonvideo_prefers_j8g": choose_board(False, both, cbl) == j8g,
    }
    return {"passed": all(checks.values()), "checks": checks}


def _last_heading(path: Path) -> str:
    headings = [line for line in path.read_text().splitlines() if line.startswith("## ")]
    return headings[-1] if headings else ""


def _append_status(path: Path, text: str) -> None:
    current = path.read_text()
    fd, tmp = tempfile.mkstemp(prefix="." + path.name + ".", suffix=".tmp", dir=path.parent)
    try:
        with os.fdopen(fd, "w") as stream:
            stream.write(current + text)
            stream.flush()
            os.fsync(stream.fileno())
        os.chmod(tmp, path.stat().st_mode & 0o7777)
        os.replace(tmp, path)
        dfd = os.open(path.parent, os.O_RDONLY)
        try:
            os.fsync(dfd)
        finally:
            os.close(dfd)
    finally:
        try:
            os.unlink(tmp)
        except FileNotFoundError:
            pass


def _foreign_claim_token(doc: dict, claim_token: str | None) -> bool:
    """True when ``doc`` carries a non-empty ``claim_token`` from another invocation."""
    if not isinstance(claim_token, str) or not claim_token.strip():
        return False
    tok = doc.get("claim_token")
    return isinstance(tok, str) and bool(tok.strip()) and tok.strip() != claim_token.strip()


def _has_matching_claim_token(doc: dict, claim_token: str | None) -> bool:
    """True when ``doc`` carries a ``claim_token`` equal to ``claim_token``."""
    if not isinstance(claim_token, str) or not claim_token.strip():
        return False
    tok = doc.get("claim_token")
    return isinstance(tok, str) and bool(tok.strip()) and tok.strip() == claim_token.strip()


def _read_claim_token_file(path: Path) -> tuple[str | None, str]:
    """Read a claim-token file fail-closed: missing -> (None, ''), unreadable/empty -> error."""
    try:
        st = os.lstat(path)
    except FileNotFoundError:
        return None, ""
    except OSError:
        return None, f"{path.name} unreadable"
    if not stat.S_ISREG(st.st_mode):
        return None, f"{path.name} unreadable"
    try:
        text = path.read_text(encoding="utf-8").strip()
    except (OSError, UnicodeDecodeError):
        return None, f"{path.name} unreadable"
    if not text:
        return None, f"{path.name} unreadable"
    return text, ""


def _snapshot_run_dir(run_dir: Path | None) -> dict[str, bool]:
    """Record whether verdict.json / state.json already exist before the job runs."""
    if run_dir is None:
        return {"verdict": False, "state": False}
    snap: dict[str, bool] = {}
    for key, fname in (("verdict", "verdict.json"), ("state", "state.json")):
        try:
            os.lstat(run_dir / fname)
            snap[key] = True
        except FileNotFoundError:
            snap[key] = False
        except OSError:
            snap[key] = True
    return snap


def _unverified_mutation(board: dict, run_dir: Path | str | None, *,
                         claim_token: str | None = None,
                         pre_existing_verdict: bool = False) -> str:
    """Why a run directory shows a kit change without a verified restore ('' if none)."""
    if not run_dir:
        return ""
    state_path = Path(run_dir) / "state.json"
    try:
        os.lstat(state_path)
    except FileNotFoundError:
        return ""
    except OSError:
        return "state.json unreadable"
    state = _read_json(state_path)
    if state is None:
        return "state.json unreadable"
    if state.get("mutated") is not True:
        return ""
    if _verified_restore(board, run_dir, claim_token=claim_token,
                         pre_existing_verdict=pre_existing_verdict):
        return ""
    verdict = _read_json(Path(run_dir) / "verdict.json")
    if verdict is None:
        return "state.json mutated=true and no verdict.json"
    if _foreign_claim_token(verdict, claim_token) or (
        pre_existing_verdict and not _has_matching_claim_token(verdict, claim_token)
    ):
        return "state.json mutated=true and verdict.json is stale"
    if verdict.get("restore_verified") is not True:
        return "state.json mutated=true and restore_verified is not true"
    if "head_match" in verdict and verdict["head_match"] is not True:
        return "state.json mutated=true and head_match is not true"
    return "state.json mutated=true and verdict.json does not match this kit"


def _read_json(path: Path) -> dict | None:
    try:
        data = json.loads(path.read_text())
    except (OSError, ValueError):
        return None
    return data if isinstance(data, dict) else None


def _explicitly_unmutated(run_dir: Path | str | None, *,
                          claim_token: str | None = None,
                          pre_existing_state: bool = False) -> bool:
    """True only when ``state.json`` explicitly records ``mutated: false`` for this claim."""
    if not run_dir:
        return False
    state = _read_json(Path(run_dir) / "state.json")
    if not isinstance(state, dict) or state.get("mutated") is not False:
        return False
    if _foreign_claim_token(state, claim_token):
        return False
    if pre_existing_state and not _has_matching_claim_token(state, claim_token):
        return False
    return True


def _kit_tokens(board: dict) -> set[str]:
    serial = board["serial"]
    return {serial, board["kit_id"], SHORT[serial]}


def _verdict_matches_kit(board: dict, verdict: dict) -> bool:
    """True when every kit identity the verdict names is this board.

    A verdict with ``restore_verified`` and no kit identity does not match:
    a reused run directory must not free the wrong kit.
    """
    named = []
    for key in ("serial", "kit", "kit_id", "board"):
        value = verdict.get(key)
        if isinstance(value, str) and value.strip():
            named.append(value.strip())
    if not named:
        return False
    accept = _kit_tokens(board)
    return all(value in accept for value in named)


def _verified_restore(board: dict, run_dir: Path | str | None, *,
                      claim_token: str | None = None,
                      pre_existing_verdict: bool = False) -> bool:
    """True when ``verdict.json`` says this kit's restore was verified for this claim."""
    if not run_dir:
        return False
    verdict = _read_json(Path(run_dir) / "verdict.json")
    if not verdict or verdict.get("restore_verified") is not True:
        return False
    if _foreign_claim_token(verdict, claim_token):
        return False
    if pre_existing_verdict and not _has_matching_claim_token(verdict, claim_token):
        return False
    if "head_match" in verdict and verdict["head_match"] is not True:
        return False
    return _verdict_matches_kit(board, verdict)


def _never_claimed_or_mutated(run_dir: Path | str | None) -> bool:
    """True when the job left no claim and no mutation.

    A missing run directory or a missing ``state.json`` recorded nothing, so
    the job never claimed or mutated the kit. An unreadable ``state.json`` is
    not that proof. ``claimed: true`` or ``mutated: true`` did touch it.
    """
    if not run_dir:
        return True
    path = Path(run_dir) / "state.json"
    try:
        os.lstat(path)
    except FileNotFoundError:
        return True
    except OSError:
        return False
    state = _read_json(path)
    if state is None:
        return False
    return state.get("claimed") is not True and state.get("mutated") is not True


def _free_line(board: dict, end: str, note: str = "") -> str:
    line = f"\n## {board['free_marker']} \u2014 {board['kit_id']}; de25-pool-run ended {end}"
    if note:
        return f"{line}; {note}.\n"
    return f"{line}.\n"


_MENU_READY_RE = re.compile(r"FES_MENU_READY seq=([1-9][0-9]*) package=([A-Za-z0-9._:-]+)")


def _menu_display(doc: object) -> dict | None:
    """Mirror scripts/de25_menu_ready.py:_menu."""
    if not isinstance(doc, dict):
        return None
    menu = doc.get("menu_display")
    if isinstance(menu, dict):
        return menu
    if "available" in doc and "live" in doc:
        return doc
    return None


def _menu_status_hard_failure(doc: object) -> str | None:
    """Hard-failure check mirroring _status_faulted and _scanout_mismatched in scripts/de25_menu_ready.py."""
    menu = _menu_display(doc)
    if menu is None:
        return None
    live = menu.get("live")
    if not isinstance(live, dict):
        return None
    if live.get("faulted") is True:
        return "live.faulted=true"
    if live.get("recovery_abandoned") is True:
        return "live.recovery_abandoned=true"
    if live.get("scanout_frame") == "mismatched":
        return "live.scanout_frame=mismatched"
    return None


def _check_menu_statuses(evidence_dir: Path) -> tuple[bool, str]:
    """Fail-closed hard-failure check on ``<evidence_dir>/statuses.jsonl``."""
    statuses = evidence_dir / "statuses.jsonl"
    if not statuses.is_file():
        return False, f"{evidence_dir.name}/statuses.jsonl missing"
    try:
        raw = statuses.read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError):
        return False, f"{evidence_dir.name}/statuses.jsonl unreadable"
    for line in raw.splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            doc = json.loads(line)
        except ValueError:
            return False, f"{evidence_dir.name}/statuses.jsonl unreadable"
        failure = _menu_status_hard_failure(doc)
        if failure:
            return False, f"{evidence_dir.name}/statuses.jsonl has {failure}"
    return True, ""


def _list_menu_evidence_dirs(run_dir: Path) -> tuple[list[Path] | None, str]:
    """Enumerate ``out/restore-menu.*`` directories fail-closed."""
    out_dir = run_dir / "out"
    try:
        os.lstat(out_dir)
    except FileNotFoundError:
        return [], ""
    except OSError:
        return None, "out/ unreadable"
    try:
        with os.scandir(out_dir) as entries:
            candidates = sorted(
                (entry for entry in entries if entry.name.startswith("restore-menu.")),
                key=lambda entry: entry.name,
            )
    except OSError:
        return None, "out/ unreadable"
    dirs: list[Path] = []
    for entry in candidates:
        try:
            st = os.stat(entry.path)
        except OSError:
            return None, f"{entry.name} unreadable"
        if stat.S_ISDIR(st.st_mode):
            dirs.append(Path(entry.path))
    return dirs, ""


def _check_job_menu_statuses(run_dir: Path, *, claim_token: str | None = None) -> tuple[bool, list[Path], str]:
    """Scan ``out/restore-menu.*`` dirs for hard menu failures, scoped to this claim."""
    evidence_dirs, err = _list_menu_evidence_dirs(run_dir)
    if evidence_dirs is None:
        return False, [], err
    matching_dirs: list[Path] = []
    for evidence_dir in evidence_dirs:
        dir_token, tok_err = _read_claim_token_file(evidence_dir / "claim-token.txt")
        if tok_err:
            return False, [], f"{evidence_dir.name}/{tok_err}"
        if claim_token and dir_token is not None and dir_token != claim_token:
            continue
        ok, detail = _check_menu_statuses(evidence_dir)
        if not ok:
            return False, [], detail
        if claim_token and dir_token == claim_token:
            matching_dirs.append(evidence_dir)
    return True, matching_dirs, ""


def _resolve_job_run_dirs(command=None) -> tuple[Path | None, str]:
    """Resolve explicit job run directories ($DE25_RUN_DIR and --run-dir), failing closed on ambiguity."""
    raw_dirs: list[str] = []
    env_dir = os.environ.get("DE25_RUN_DIR")
    if env_dir:
        if not env_dir.strip():
            return None, "malformed DE25_RUN_DIR"
        raw_dirs.append(env_dir)
    args = [str(a) for a in (command or [])]
    i = 0
    while i < len(args):
        arg = args[i]
        if arg == "--run-dir":
            if i + 1 >= len(args) or not args[i + 1].strip():
                return None, "malformed --run-dir argument"
            raw_dirs.append(args[i + 1])
            i += 2
            continue
        if arg.startswith("--run-dir="):
            val = arg.split("=", 1)[1]
            if not val.strip():
                return None, "malformed --run-dir argument"
            raw_dirs.append(val)
        i += 1
    canonical: dict[tuple[str, str], Path] = {}
    for raw in raw_dirs:
        try:
            resolved = Path(raw).resolve(strict=True)
        except FileNotFoundError:
            normalized = raw.rstrip("/") or raw
            canonical[("missing", normalized)] = Path(raw)
            continue
        except OSError as exc:
            return None, f"run directory {raw!r} unreadable ({exc})"
        if not resolved.is_dir():
            return None, f"run directory {raw!r} is not a directory"
        canonical[("existing", str(resolved))] = resolved
    if len(canonical) > 1:
        return None, f"ambiguous run directories declared ({len(canonical)} distinct paths)"
    if not canonical:
        return None, ""
    return next(iter(canonical.values())), ""


def _verification_kit_error(board: dict, ver: dict, label: str) -> str:
    accept = _kit_tokens(board)
    for key in ("serial", "kit_id"):
        value = ver.get(key)
        if value is not None and value not in accept:
            return f"{label} names another kit ({key}={value})"
    if ver.get("serial") is None and ver.get("kit_id") is None:
        return f"{label} names no kit"
    return ""


def _release_veto_reason(board: dict, run_dir: Path | None, run_dir_error: str, *,
                         claim_token: str | None = None) -> str:
    """Fail-closed veto across all release paths (menu hard failures, failed verification, bad verdict)."""
    if run_dir_error:
        return run_dir_error
    if run_dir is None:
        return ""
    try:
        st = os.stat(run_dir)
    except FileNotFoundError:
        return ""
    except OSError:
        return "run directory unreadable"
    if not stat.S_ISDIR(st.st_mode):
        return f"run directory {str(run_dir)!r} is not a directory"
    ok, _, detail = _check_job_menu_statuses(run_dir, claim_token=claim_token)
    if not ok:
        return detail
    for rel in ("out/restore-verification.json", "kit/restore-after-rerecord.json", "kit/restore-after.json"):
        path = run_dir / rel
        try:
            os.lstat(path)
        except FileNotFoundError:
            continue
        except OSError:
            return f"{rel} unreadable"
        ver = _read_json(path)
        if ver is None:
            return f"{rel} unreadable"
        if _foreign_claim_token(ver, claim_token):
            continue
        if ver.get("passed") is not True:
            return f"{rel} not passed"
        checks = ver.get("checks")
        if not isinstance(checks, dict) or not checks or not all(v is True for v in checks.values()):
            return f"{rel} checks not all true"
        kit_err = _verification_kit_error(board, ver, rel)
        if kit_err:
            return kit_err
    verdict_path = run_dir / "verdict.json"
    try:
        os.lstat(verdict_path)
        verdict_exists = True
    except FileNotFoundError:
        verdict_exists = False
    except OSError:
        return "verdict.json unreadable"
    if verdict_exists:
        verdict = _read_json(verdict_path)
        if verdict is None:
            return "verdict.json unreadable"
        if not _foreign_claim_token(verdict, claim_token):
            if verdict.get("restore_verified") is False:
                return "verdict.json says restore_verified=false"
            has_kit_field = any(
                isinstance(verdict.get(k), str) and verdict[k].strip()
                for k in ("serial", "kit", "kit_id", "board")
            )
            if verdict.get("restore_verified") is True:
                if "head_match" in verdict and verdict["head_match"] is not True:
                    return "verdict.json head_match is not true"
                if not _verdict_matches_kit(board, verdict):
                    return "verdict.json names another or no kit"
            elif has_kit_field and not _verdict_matches_kit(board, verdict):
                return "verdict.json names another kit"
    return ""


def _restore_evidence(board: dict, run_dir: Path, *,
                      claim_token: str | None = None) -> tuple[bool, str]:
    """LAN-663: True only when this invocation's own evidence proves the kit was restored.

    Requires a non-empty ``claim_token`` and all of: a restore verification
    (``out/restore-verification.json``, ``kit/restore-after-rerecord.json``, or
    ``kit/restore-after.json``) stamped with ``claim_token``, ``passed=true``,
    every check true, ``boot_id_changed=false``, identical ``boot_ids``, and
    naming this kit (any applicable failing or unreadable verification file
    rejects); no hard-failure status sample in any applicable
    ``out/restore-menu.*/statuses.jsonl``; and either a valid kit-bound
    ``de25_pool restore receipt`` stamped with ``claim_token`` or a
    ``FES_MENU_READY`` line for the baseline menu package
    (``out/menu-baseline-package.txt`` with matching
    ``out/menu-baseline-package.claim``) in a post-restore serial capture
    stamped with ``claim_token``. Anything missing, stale, unreadable,
    failing, or contradictory is not verified.
    """
    if not isinstance(claim_token, str) or not claim_token.strip():
        return False, "missing claim token"
    selected_ver: dict | None = None
    for rel in ("out/restore-verification.json", "kit/restore-after-rerecord.json", "kit/restore-after.json"):
        path = run_dir / rel
        try:
            os.lstat(path)
        except FileNotFoundError:
            continue
        except OSError:
            return False, f"{rel} unreadable"
        doc = _read_json(path)
        if doc is None:
            return False, f"{rel} unreadable"
        if _foreign_claim_token(doc, claim_token):
            continue
        if doc.get("passed") is not True:
            return False, f"{rel} not passed"
        checks = doc.get("checks")
        if not isinstance(checks, dict) or not checks or not all(v is True for v in checks.values()):
            return False, f"{rel} checks not all true"
        kit_err = _verification_kit_error(board, doc, rel)
        if kit_err:
            return False, kit_err
        if _has_matching_claim_token(doc, claim_token) and selected_ver is None:
            selected_ver = doc
    if selected_ver is None:
        return False, "no restore verification matching claim_token"
    if selected_ver.get("boot_id_changed") is not False:
        return False, "boot_id changed or not recorded"
    ids = selected_ver.get("boot_ids")
    if not isinstance(ids, dict):
        return False, "boot ids missing"
    boot_vals = [ids.get(k) for k in ("before", "after", "baseline")]
    if not all(isinstance(v, str) and v for v in boot_vals):
        return False, "boot ids incomplete"
    if len(set(boot_vals)) != 1:
        return False, "boot ids differ"
    state = None
    state_path = run_dir / "state.json"
    try:
        os.lstat(state_path)
        state_exists = True
    except FileNotFoundError:
        state_exists = False
    except OSError:
        return False, "state.json unreadable"
    if state_exists:
        state = _read_json(state_path)
        if state is None:
            return False, "state.json unreadable"
    current_verdict = None
    verdict_path = run_dir / "verdict.json"
    try:
        os.lstat(verdict_path)
        verdict_exists = True
    except FileNotFoundError:
        verdict_exists = False
    except OSError:
        return False, "verdict.json unreadable"
    if verdict_exists:
        verdict = _read_json(verdict_path)
        if verdict is None:
            return False, "verdict.json unreadable"
        if not _foreign_claim_token(verdict, claim_token):
            current_verdict = verdict
            if current_verdict.get("restore_verified") is False:
                return False, "verdict.json says restore_verified=false"
            has_kit_field = any(
                isinstance(current_verdict.get(k), str) and current_verdict[k].strip()
                for k in ("serial", "kit", "kit_id", "board")
            )
            if has_kit_field and not _verdict_matches_kit(board, current_verdict):
                return False, "verdict.json names another kit"
    # Keep this mutated-state guard above the restore-receipt early return so a
    # mutated run can never bypass verdict/token/kit-identity validation.
    if state and not _foreign_claim_token(state, claim_token) and state.get("mutated") is True:
        if (
            not current_verdict
            or current_verdict.get("restore_verified") is not True
            or not _has_matching_claim_token(current_verdict, claim_token)
            or not _verdict_matches_kit(board, current_verdict)
        ):
            return False, "mutated run lacks verified kit-bound restore verdict for this claim"
    ok, matching_evidence_dirs, detail = _check_job_menu_statuses(run_dir, claim_token=claim_token)
    if not ok:
        return False, detail
    if current_verdict and current_verdict.get("kind") == "de25_pool restore receipt":
        if not _has_matching_claim_token(current_verdict, claim_token):
            return False, "restore receipt missing matching claim_token"
        if current_verdict.get("restore_verified") is not True or not _verdict_matches_kit(board, current_verdict):
            return False, "restore receipt missing verification or names another kit"
        if "head_match" in current_verdict and current_verdict["head_match"] is not True:
            return False, "restore receipt head mismatch"
        return True, "restore receipt and verification passed, boot_id unchanged"
    base_claim, base_claim_err = _read_claim_token_file(run_dir / "out/menu-baseline-package.claim")
    if base_claim_err:
        return False, base_claim_err
    if base_claim != claim_token:
        return False, "no baseline menu package for this claim"
    base_file = run_dir / "out/menu-baseline-package.txt"
    try:
        os.lstat(base_file)
    except FileNotFoundError:
        return False, "no baseline menu package"
    except OSError:
        return False, "menu-baseline-package.txt unreadable"
    try:
        base_pkg = base_file.read_text(encoding="utf-8").strip()
    except (OSError, UnicodeDecodeError):
        return False, "menu-baseline-package.txt unreadable"
    if not base_pkg:
        return False, "no baseline menu package"
    for evidence_dir in matching_evidence_dirs:
        serial = evidence_dir / "serial.txt"
        if not serial.is_file():
            continue
        try:
            text = serial.read_text(errors="replace")
        except OSError:
            continue
        for _seq, pkg in _MENU_READY_RE.findall(text):
            if pkg == base_pkg:
                return True, f"restore verification passed, boot_id unchanged, {evidence_dir.name} has FES_MENU_READY"
    return False, "no FES_MENU_READY marker after the restore"


def _release_text(board: dict, name: str, rc, end: str, command=None, *,
                  claim_token: str | None = None,
                  pre_existing: dict[str, bool] | None = None) -> str:
    """Ledger entry written when a pool job exits. FREE only when nothing is left unrestored.

    A non-zero job rc is not itself a restore failure. ``verdict.json`` with
    ``restore_verified: true`` for this kit releases FREE and records ``job_rc``
    separately. A preflight exit (rc=3) that never claimed or mutated the kit
    is unmutated. A real unverified change stays ``RESTORE_INCOMPLETE``.
    """
    last = _last_heading(board["status"])
    run_dir, run_dir_error = _resolve_job_run_dirs(command)
    veto = _release_veto_reason(board, run_dir, run_dir_error, claim_token=claim_token)
    if _heading_free(board, last):
        if veto:
            return (f"\n## KIT D25 RESTORE_INCOMPLETE \u2014 {board['kit_id']}; de25-pool-run ended {end} rc={rc}; "
                    f"child wrote FREE but restore evidence failed ({veto}). "
                    f"Needs a human restore check before the kit is FREE.\n")
        return ""  # the child runner already verified restore and released FREE
    # LAN-663 (Deano 2026-12-17): a non-zero job rc is not a restore failure when
    # this invocation's own evidence proves the restore (verification all-pass,
    # boot_id unchanged, menu-ready marker after the restore). This also covers a
    # RESTORE_INCOMPLETE the runner wrote itself (for example the restored-MENU
    # check failing on scanout_frame "unknown"). Anything short of that proof
    # keeps the old behaviour.
    if rc not in (0, None) and ("RESTORE_INCOMPLETE" in last or "IN USE" in last):
        if not run_dir_error and run_dir is not None:
            job_ok, job_detail = _restore_evidence(board, run_dir, claim_token=claim_token)
            if job_ok:
                return _free_line(board, end, f"job rc={rc}, restore verified ({job_detail})")
    if "RESTORE_INCOMPLETE" in last:
        return ""  # the runner already marked the kit; never write FREE over it
    pre_verdict = bool((pre_existing or {}).get("verdict"))
    pre_state = bool((pre_existing or {}).get("state"))
    verified = False if veto else _verified_restore(
        board, run_dir, claim_token=claim_token, pre_existing_verdict=pre_verdict,
    )
    preflight = False if veto else (rc == 3 and _never_claimed_or_mutated(run_dir))
    reason = ""
    if veto:
        reason = veto
    elif verified or preflight:
        reason = ""
    elif rc is None:
        reason = "pool interrupted before the child exited"
    elif rc == 75:
        reason = "child exited rc=75 (runner reports no verified restore)"
    elif unverified := _unverified_mutation(
        board, run_dir, claim_token=claim_token, pre_existing_verdict=pre_verdict,
    ):
        reason = unverified
    elif rc != 0 and not _explicitly_unmutated(
        run_dir, claim_token=claim_token, pre_existing_state=pre_state,
    ):
        reason = "child exited non-zero without verified restore or explicit no-mutation state"
    if reason:
        return (f"\n## KIT D25 RESTORE_INCOMPLETE \u2014 {board['kit_id']}; de25-pool-run ended {end} rc={rc}; "
                f"{reason}. Needs a human restore check before the kit is FREE.\n")
    if verified and rc not in (0, None):
        return _free_line(board, end, f"restore_verified=true job_rc={rc}")
    if preflight:
        return _free_line(board, end, "preflight rc=3 before claim or mutation")
    return _free_line(board, end)


@contextmanager
def _queue_mutex(qdir: Path):
    """Short-lived exclusive mutex over FIFO queue metadata."""
    qdir.mkdir(parents=True, exist_ok=True)
    lock_path = qdir / "queue.lock"
    fd = os.open(lock_path, os.O_RDWR | os.O_CREAT, 0o664)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX)
        yield
    finally:
        try:
            fcntl.flock(fd, fcntl.LOCK_UN)
        finally:
            os.close(fd)


def _read_ticket(path: Path) -> dict:
    try:
        data = json.loads(path.read_text())
        if isinstance(data, dict):
            data.setdefault("id", path.stem)
            return data
    except (OSError, ValueError):
        pass
    return {"id": path.stem, "needs_video": None, "only": None}


def _prune_dead_tickets(qdir: Path, own_id: str | None = None) -> list[dict]:
    """Under queue.lock, remove stale tickets from exited processes and return live tickets sorted FIFO."""
    live: list[dict] = []
    if not qdir.is_dir():
        return live
    for path in sorted(qdir.glob("*.json")):
        if own_id is not None and path.stem == own_id:
            live.append(_read_ticket(path))
            continue
        tfd = -1
        try:
            tfd = os.open(path, os.O_RDONLY)
            fcntl.flock(tfd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except FileNotFoundError:
            continue
        except BlockingIOError:
            live.append(_read_ticket(path))
            continue
        except OSError:
            live.append(_read_ticket(path))
            continue
        finally:
            if tfd >= 0:
                try:
                    fcntl.flock(tfd, fcntl.LOCK_UN)
                except OSError:
                    pass
                os.close(tfd)
        # Lock succeeded -> owner exited or crashed; discard stale ticket.
        try:
            path.unlink()
        except FileNotFoundError:
            pass
    live.sort(key=lambda item: item["id"])
    return live


def _ticket_candidates(needs_video: bool | None, only: str | None, switch: str | None = None) -> tuple[str, ...]:
    names = tuple(n for n in eligible_boards(needs_video, switch) if n not in OUT_OF_DISPATCH)
    if only is not None:
        names = tuple(n for n in names if SHORT[n] == only)
    return names


def _board_reserved_by_earlier(board_name: str, my_id: str | None, tickets: list[dict],
                               switch: str | None = None) -> bool:
    """True when a live queued ticket ahead of ``my_id`` can use ``board_name``."""
    sw = switch or hdmi_switch()
    for ticket in tickets:
        tid = ticket.get("id", "")
        if my_id is not None and tid >= my_id:
            break
        if board_name in _ticket_candidates(ticket.get("needs_video"), ticket.get("only"), sw):
            return True
    return False


def _create_ticket(qdir: Path, needs_video: bool | None, only: str | None,
                   owner: str | None, command: list[str]) -> tuple[str, Path, int]:
    """Create and exclusively flock a monotonic FIFO ticket under queue.lock."""
    pid = os.getpid()
    while True:
        seq = next(_TICKET_SEQ)
        tid = f"{time.time_ns():020d}-{seq:06d}-{pid:07d}"
        path = qdir / f"{tid}.json"
        try:
            fd = os.open(path, os.O_RDWR | os.O_CREAT | os.O_EXCL, 0o664)
        except FileExistsError:
            continue
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            payload = {
                "id": tid,
                "pid": pid,
                "owner": owner,
                "needs_video": needs_video,
                "only": only,
                "created_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds"),
                "command": command[:8],
            }
            os.ftruncate(fd, 0)
            os.write(fd, (json.dumps(payload, sort_keys=True) + "\n").encode())
            os.fsync(fd)
            return tid, path, fd
        except Exception:
            os.close(fd)
            try:
                path.unlink()
            except FileNotFoundError:
                pass
            raise


def _drop_ticket(path: Path | None, fd: int | None) -> None:
    if path is not None:
        try:
            path.unlink()
        except FileNotFoundError:
            pass
    if fd is not None and fd >= 0:
        try:
            fcntl.flock(fd, fcntl.LOCK_UN)
        except OSError:
            pass
        try:
            os.close(fd)
        except OSError:
            pass


def queue_status(qdir_override: str | os.PathLike | None = None) -> dict:
    """Read-only inspection of live queued waiters and current DE25 kit availability."""
    qdir = queue_dir(qdir_override)
    waiters: list[dict] = []
    if qdir.is_dir():
        for path in sorted(qdir.glob("*.json")):
            if _lock_held(path):
                waiters.append(_read_ticket(path))
    free = available_boards()
    sw = hdmi_switch()
    return {
        "queue_dir": str(qdir),
        "hdmi_switch": SHORT[sw],
        "available": free,
        "waiters": waiters,
    }


def _try_acquire_board(names: tuple[str, ...], my_id: str | None, live_tickets: list[dict]):
    """Try to lock the first eligible unreserved FREE board; returns ``(name, board, fds)`` or ``None``."""
    sw = hdmi_switch()
    for name in names:
        if name in OUT_OF_DISPATCH:
            continue
        if _board_reserved_by_earlier(name, my_id, live_tickets, sw):
            continue
        board = BOARDS[name]
        fds: list[int] = []
        claimed = False
        try:
            for lock in board["locks"]:
                lock.parent.mkdir(parents=True, exist_ok=True)
                fd = os.open(lock, os.O_RDWR | os.O_CREAT, 0o664)
                try:
                    fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                except BlockingIOError:
                    os.close(fd)
                    raise
                fds.append(fd)
            if not _heading_free(board, _last_heading(board["status"])):
                continue
            claimed = True
            return name, board, fds
        except BlockingIOError:
            continue
        finally:
            if not claimed:
                for fd in reversed(fds):
                    try:
                        fcntl.flock(fd, fcntl.LOCK_UN)
                        os.close(fd)
                    except OSError:
                        pass
    return None


@contextmanager
def _sigterm_as_system_exit():
    """Let SIGTERM unwind finally blocks when running on the main thread."""
    if threading.current_thread() is not threading.main_thread():
        yield
        return
    previous = signal.getsignal(signal.SIGTERM)
    def _handle(signum, frame):
        raise SystemExit(128 + signum)
    signal.signal(signal.SIGTERM, _handle)
    try:
        yield
    finally:
        signal.signal(signal.SIGTERM, previous)


def run_job(needs_video: bool | None, command: list[str], only: str | None = None, *,
            wait: bool = False, wait_timeout: float = 0.0, owner: str | None = None,
            queue_dir_override: str | os.PathLike | None = None,
            poll_seconds: float | None = None) -> int:
    """Claim the first eligible free board (or wait in FIFO queue when ``wait=True``) and run ``command``."""
    if not command:
        raise ValueError("--run requires a command after --")
    initial_names = _ticket_candidates(needs_video, only)
    if only is not None and not initial_names:
        print(
            f"refused: {only} cannot take this job"
            + (
                f" (HDMI capture is on {SHORT[hdmi_switch()]}; Deano must flip the shared switch to {only} "
                f"and set DE25_HDMI_SWITCH={only})"
                if (needs_video is None or needs_video)
                else ""
            ),
            file=sys.stderr,
        )
        return 4

    qdir = queue_dir(queue_dir_override)
    interval = _poll_seconds(poll_seconds)
    deadline = (time.monotonic() + float(wait_timeout)) if wait and wait_timeout and wait_timeout > 0 else None

    if not wait:
        with _queue_mutex(qdir):
            live_tickets = _prune_dead_tickets(qdir)
            claim = _try_acquire_board(initial_names, None, live_tickets)
        if claim is None:
            print("no free DE25 board satisfies the declared capabilities", file=sys.stderr)
            note = refusal(needs_video, available_boards())
            if note:
                print(note, file=sys.stderr)
            return 3
        return _execute_claimed(claim, needs_video, owner, command)

    ticket_id = None
    ticket_path = None
    ticket_fd = None
    claim = None
    last_status_msg = None
    with _sigterm_as_system_exit():
        try:
            with _queue_mutex(qdir):
                ticket_id, ticket_path, ticket_fd = _create_ticket(qdir, needs_video, only, owner, command)
            while True:
                names = _ticket_candidates(needs_video, only)
                with _queue_mutex(qdir):
                    live_tickets = _prune_dead_tickets(qdir, own_id=ticket_id)
                    claim = _try_acquire_board(names, ticket_id, live_tickets)
                    if claim is not None:
                        _drop_ticket(ticket_path, ticket_fd)
                        ticket_path = None
                        ticket_fd = None
                        break
                    pos = next((idx for idx, item in enumerate(live_tickets, start=1) if item["id"] == ticket_id), 1)
                    total = len(live_tickets)
                if deadline is not None and time.monotonic() >= deadline:
                    print(f"timed out after {wait_timeout}s waiting in DE25 FIFO queue (ticket {ticket_id})",
                          file=sys.stderr)
                    return 124
                note = refusal(needs_video, available_boards())
                msg = f"de25_pool: waiting in FIFO queue ({pos}/{total}, ticket={ticket_id})" + (f": {note}" if note else "")
                if msg != last_status_msg:
                    print(msg, file=sys.stderr, flush=True)
                    last_status_msg = msg
                sleep_for = interval if deadline is None else min(interval, max(0.01, deadline - time.monotonic()))
                time.sleep(sleep_for)
        finally:
            if ticket_path is not None or ticket_fd is not None:
                try:
                    with _queue_mutex(qdir):
                        _drop_ticket(ticket_path, ticket_fd)
                except OSError:
                    _drop_ticket(ticket_path, ticket_fd)

    assert claim is not None
    return _execute_claimed(claim, needs_video, owner, command)


def _execute_claimed(claim: tuple[str, dict, list[int]], needs_video: bool | None,
                     owner: str | None, command: list[str]) -> int:
    name, board, fds = claim
    try:
        stamp = datetime.datetime.now().astimezone().isoformat(timespec="seconds")
        owner_tag = f"; requested_by={owner}" if owner else ""
        _append_status(
            board["status"],
            f"\n## KIT D25 IN USE ({name}) \u2014 owner de25-pool-run; needs_video={needs_video}{owner_tag}; started {stamp}.\n",
        )
        claim_token = f"{board['serial']}-{time.time_ns()}-{os.getpid()}-{secrets.token_hex(8)}"
        pre_run_dir, pre_err = _resolve_job_run_dirs(command)
        pre_existing = {"verdict": True, "state": True} if pre_err else _snapshot_run_dir(pre_run_dir)
        env = os.environ.copy()
        env.update({
            "DE25_KIT_ID": board["kit_id"],
            "DE25_SERIAL": board["serial"],
            "DE25_CAPABILITIES": ",".join(sorted(board_capabilities(name))),
            "DE25_RESTORE_BASELINE": board["restore_baseline"],
            "DE25_POOL_HELD": "1",
            "DE25_CLAIM_TOKEN": claim_token,
        })
        if owner:
            env["DE25_POOL_OWNER"] = owner
        print(json.dumps({
            "selected": name,
            "needs_video": needs_video,
            "owner": owner,
            "capabilities": sorted(board_capabilities(name)),
            "claim_token": claim_token,
            "command": command,
        }), flush=True)
        result = None
        try:
            try:
                result = subprocess.run(command, env=env).returncode
            except OSError as exc:
                print(f"de25_pool: could not start command: {exc}", file=sys.stderr)
                result = 127
        finally:
            end = datetime.datetime.now().astimezone().isoformat(timespec="seconds")
            _append_status(
                board["status"],
                _release_text(board, name, result, end, command,
                              claim_token=claim_token, pre_existing=pre_existing),
            )
        return result
    finally:
        for fd in reversed(fds):
            try:
                fcntl.flock(fd, fcntl.LOCK_UN)
                os.close(fd)
            except OSError:
                pass


def main(argv: list[str] | None = None) -> int:
    raw_argv = list(sys.argv[1:] if argv is None else argv)
    run_cmd: list[str] | None = None
    if "--run" in raw_argv:
        idx = raw_argv.index("--run")
        run_cmd = raw_argv[idx + 1:]
        if run_cmd[:1] == ["--"]:
            run_cmd = run_cmd[1:]
        raw_argv = raw_argv[:idx]

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true", help="run capability routing checks")
    parser.add_argument("--queue", action="store_true", help="inspect live FIFO queue waiters (read-only)")
    parser.add_argument("--needs-video", choices=("yes", "no"), default=None,
                        help="job requirement; omitted means video")
    parser.add_argument("--kit", choices=("J8G", "CBL"), default=None,
                        help="optional: restrict --run to one kit; a video job on CBL is refused while HDMI capture is on J8G")
    parser.add_argument("--wait", action="store_true",
                        help="wait in FIFO queue until an eligible DE25 kit is free")
    parser.add_argument("--wait-timeout", type=float, default=0.0,
                        help="seconds to wait in FIFO queue before returning exit 124 (0 = wait indefinitely)")
    parser.add_argument("--owner", default=None,
                        help="optional owner label recorded in the queue ticket and claim line")
    parser.add_argument("--run", nargs=argparse.REMAINDER,
                        help="claim a board and run the command after --")
    args = parser.parse_args(raw_argv)
    if args.check:
        result = check()
        print(json.dumps(result, indent=2, sort_keys=True))
        return 0 if result["passed"] else 1
    if args.queue:
        print(json.dumps(queue_status(), indent=2, sort_keys=True))
        return 0
    need = None if args.needs_video is None else args.needs_video == "yes"
    if run_cmd is not None:
        return run_job(
            need, run_cmd, args.kit,
            wait=args.wait, wait_timeout=args.wait_timeout, owner=args.owner,
        )
    free = available_boards()
    out = {
        "needs_video": need,
        "hdmi_switch": SHORT[hdmi_switch()],
        "available": free,
        "selected": choose_board(need, free),
    }
    note = refusal(need, free)
    if note:
        out["note"] = note
    print(json.dumps(out, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
