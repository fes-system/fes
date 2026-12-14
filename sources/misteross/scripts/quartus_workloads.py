"""Fail-closed Quartus workload classification and measurement records.

Reservations are derived from the command that will execute and, for fits,
the exact tracked source tree. There is deliberately no command-line option
that lets a caller select a workload class.
"""
from __future__ import annotations

import hashlib
import json
import math
import os
from pathlib import Path
import subprocess
import tomllib

# Install Quartus' audit hook before this module handles classified commands.
from scripts import quartus_tools as _quartus_tools  # noqa: F401, E402

ROOT = Path(__file__).resolve().parents[1]
MEASUREMENTS = ROOT / "scripts" / "quartus-workload-measurements.toml"
SCHEMA_VERSION = 1
FULL_CLASS = "full-pro"
IDENTITY_CLASS = "identity-probe"
MEASURED_FIT_CLASS = "measured-fit"
GROWN_CLASS = "observed-growth"
DECLARED_CLASS = "declared"
# Every class a live lease's holder record may carry. quartus_jobs' host probe
# reads the same list, so host choice and admission charge a holder alike.
HOLDER_CLASSES = (IDENTITY_CLASS, MEASURED_FIT_CLASS, GROWN_CLASS, DECLARED_CLASS, FULL_CLASS, "full")
GIB_KIB = 1024 * 1024
MEASUREMENT_LEDGER = b"sources/misteross/scripts/quartus-workload-measurements.toml"


def _full(peak_gib: int, reason: str, workload_class: str = FULL_CLASS) -> dict:
    return {"schema_version": SCHEMA_VERSION, "class": workload_class,
            "reserved_peak_gib": peak_gib,
            "evidence": {"kind": "conservative-fallback", "reason": reason}}


def _command_digest(command: list[str]) -> str:
    payload = json.dumps(command, ensure_ascii=True, separators=(",", ":")).encode()
    return hashlib.sha256(payload).hexdigest()


def _source_tree(repo: Path, revision: str) -> str | None:
    try:
        # A caller-supplied commit does not prove that the files the compiler
        # will read are clean. The ledger contains observations about a source
        # tree, so exclude it from both this check and the input identity.
        dirty = subprocess.run(
            ["git", "-C", str(repo), "status", "--porcelain", "--untracked-files=all",
             "--", "sources/misteross",
             ":(exclude)sources/misteross/scripts/quartus-workload-measurements.toml"],
            text=True, capture_output=True, check=False)
        if dirty.returncode or dirty.stdout.strip():
            return None
        listing = subprocess.check_output(
            ["git", "-C", str(repo), "ls-tree", "-r", "-z", revision,
             "--", "sources/misteross"], stderr=subprocess.DEVNULL)
        if isinstance(listing, str):
            listing = listing.encode()
        entries = listing.split(b"\0")
        build_entries = []
        for entry in entries:
            if not entry:
                continue
            try:
                metadata, path = entry.split(b"\t", 1)
            except ValueError:
                return None
            if path != MEASUREMENT_LEDGER:
                build_entries.append(metadata + b"\t" + path)
        if not build_entries:
            return None
        payload = b"\0".join(sorted(build_entries))
        return hashlib.sha256(payload).hexdigest()
    except (OSError, subprocess.CalledProcessError):
        return None


def _normalized_command(command: list[str]) -> list[str]:
    """Normalize only the dispatcher-owned output/cache substitutions."""
    run_dir = os.environ.get("FES_QUARTUS_RUN_DIR")
    cache = os.environ.get("FES_TOOLCHAIN_CACHE_ROOT")
    result = []
    for arg in command:
        if run_dir:
            arg = arg.replace(run_dir, "{run}")
        if cache:
            arg = arg.replace(cache, "{cache}")
        result.append(arg)
    return result


def _measurement_rows(path: Path = MEASUREMENTS) -> list[dict]:
    try:
        data = tomllib.loads(path.read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, tomllib.TOMLDecodeError):
        return []
    if not isinstance(data, dict):
        return []
    fits = data.get("fit_measurements")
    identities = data.get("identity_measurements")
    return ([row for row in fits if isinstance(row, dict)] if isinstance(fits, list) else []) + (
        [row for row in identities if isinstance(row, dict)] if isinstance(identities, list) else [])


def classify(command: list[str], edition: str, full_peak_gib: int, *,
             repo: Path | None = None, revision: str = "HEAD",
             declared_peak_gib: int | None = None) -> dict:
    """Return a verified reservation; malformed, unknown and stale inputs use full peak.

    declared_peak_gib is the caller's own figure for a small job (quartus_jobs
    --peak-gib). It may only lower the reservation: at or above the full peak
    the full peak applies. A job that grows past it is charged what it uses,
    up to the full peak (quartus_jobs' observed-growth check)."""
    fallback = _full(full_peak_gib, "workload has no matching verified measurement")
    if edition != "pro":
        return _full(full_peak_gib, "non-Pro edition uses its configured peak", "full")
    if not command or any(not isinstance(arg, str) for arg in command):
        return _full(full_peak_gib, "empty or malformed command")
    if declared_peak_gib is not None:
        if isinstance(declared_peak_gib, bool) or not isinstance(declared_peak_gib, int) or declared_peak_gib < 1:
            return _full(full_peak_gib, "malformed declared peak")
        if declared_peak_gib >= full_peak_gib:
            return _full(full_peak_gib, "declared peak at or above the full peak")
        return {"schema_version": SCHEMA_VERSION, "class": DECLARED_CLASS,
                "reserved_peak_gib": declared_peak_gib,
                "evidence": {"kind": "caller-declared", "declared_peak_gib": declared_peak_gib}}

    # Identity probes are intentionally an exact, direct invocation. Shells,
    # scripts, extra arguments and compile/fit modes cannot inherit this class.
    if len(command) == 2 and Path(command[0]).name in {
            "quartus_sh", "quartus_map", "quartus_fit"} and command[1] == "--version":
        identity = next((row for row in _measurement_rows()
                         if isinstance(row, dict) and row.get("id") == "quartus-pro-identity-v1"), None)
        if identity:
            measured = identity.get("measured_peak_kib")
            headroom = identity.get("headroom_kib")
            if (isinstance(measured, int) and not isinstance(measured, bool) and measured > 0
                    and isinstance(headroom, int) and not isinstance(headroom, bool) and headroom >= 0
                    and identity.get("command_sha256") == _command_digest(["quartus_sh", "--version"])):
                peak = math.ceil((measured + headroom) / GIB_KIB)
                if 0 < peak < full_peak_gib:
                    return {"schema_version": SCHEMA_VERSION, "class": IDENTITY_CLASS,
                            "reserved_peak_gib": peak,
                            "evidence": {"kind": "recorded-rss-measurement", "id": identity["id"],
                                         "measured_peak_kib": measured, "headroom_kib": headroom,
                                         "measurement": identity.get("source")}}

    project = Path(repo) if repo is not None else ROOT.parents[1]
    tree = _source_tree(project, revision)
    normalized = _normalized_command(command)
    digest = _command_digest(normalized)
    if tree:
        for row in _measurement_rows():
            if not isinstance(row, dict) or row.get("edition") != "pro":
                continue
            measured, headroom = row.get("measured_peak_kib"), row.get("headroom_kib")
            if (row.get("source_tree") != tree or row.get("command_sha256") != digest
                    or not isinstance(measured, int) or isinstance(measured, bool) or measured <= 0
                    or not isinstance(headroom, int) or isinstance(headroom, bool) or headroom < 0):
                continue
            peak = math.ceil((measured + headroom) / GIB_KIB)
            # A measurement at or above the configured full peak is recorded
            # for audit but cannot lower or otherwise replace that allowance.
            if 0 < peak < full_peak_gib:
                return {"schema_version": SCHEMA_VERSION, "class": MEASURED_FIT_CLASS,
                        "reserved_peak_gib": peak,
                        "evidence": {"kind": "recorded-fit-measurement", "id": row.get("id"),
                                     "source_tree": tree, "command_sha256": digest,
                                     "measured_peak_kib": measured, "headroom_kib": headroom,
                                     "measurement": row.get("source")}}
    return fallback


def valid_holder_metadata(data: object, *, pid: int, start_time: str,
                          full_peak_gib: int) -> int | None:
    """Read an active version-1 class record, otherwise let callers charge full peak."""
    if not isinstance(data, dict) or data.get("schema_version") != SCHEMA_VERSION:
        return None
    if data.get("pid") != pid or not start_time or data.get("start_time") != start_time:
        return None
    job_class = data.get("class")
    if job_class not in HOLDER_CLASSES:
        return None
    peak = data.get("reserved_peak_gib")
    if isinstance(peak, bool) or not isinstance(peak, int) or not 1 <= peak <= full_peak_gib:
        return None
    if job_class in {FULL_CLASS, "full"} and peak != full_peak_gib:
        return None
    evidence = data.get("evidence")
    if not isinstance(evidence, dict) or not evidence.get("kind"):
        return None
    return peak
