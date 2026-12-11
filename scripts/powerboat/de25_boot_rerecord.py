#!/usr/bin/env python3
"""Re-record a DE25 restore baseline's boot ID after a legitimate reboot.

The exact-head runners call this when their pre-mutation baseline check fails.
It re-records only when the boot ID is the sole difference from the record:

- the before snapshot names the record's kit, serial and target ID (the runner
  has already checked the network MAC, and the snapshot carries a serial only
  when that MAC matched);
- its read-only native state (kernel, MAC, root/FAT/FESDATA3 mounts) hashes to
  the record's baseline_state_sha256 once its boot_id line is put back to the
  recorded boot ID, so nothing but the boot changed;
- the verifier passed every other before check: image (or the record's card
  receipt, for a card that reports no image), active bundle, agent ready,
  runtime idle with no core running (the MENU), and lease free.

Any other mismatch is refused (exit 1) and the kit stays blocked. On success
the record is backed up beside itself first, as the manual rebase does, then
replaced atomically with the new boot_id and native hash, and the old and new
boot IDs are printed as JSON (exit 0).
"""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import sys
import tempfile

# The pre-check passes the before snapshot as both before and after, so a boot
# change fails these three checks and nothing else.
BOOT_ONLY = {"before_boot_id", "after_boot_id", "native_state_matches_baseline"}
REQUIRED_TRUE = ("before_kit", "before_serial", "before_target_id", "before_image", "before_bundle",
                 "before_ready", "before_runtime_idle", "before_lease_free")


def _native_with_boot(state: dict, boot_id: str) -> str | None:
    text = state.get("native_readonly")
    current = state.get("boot_id")
    if not isinstance(text, str) or not isinstance(current, str) or not current or not boot_id:
        return None
    if hashlib.sha256(text.encode()).hexdigest() != state.get("native_sha256"):
        return None
    lines = text.splitlines(keepends=True)
    boots = [line for line in lines if line.startswith("boot_id=")]
    if len(boots) != 1 or boots[0].rstrip("\r\n") != f"boot_id={current}":
        return None
    return "".join(f"boot_id={boot_id}" + line[len(line.rstrip("\r\n")):] if line.startswith("boot_id=") else line
                   for line in lines)


def eligibility(baseline: dict, before: dict, verification: dict) -> str | None:
    """None when only the boot ID changed; otherwise the reason to stay blocked."""
    checks = verification.get("checks") or {}
    failed = {k for k, v in checks.items() if v is not True}
    if "before_boot_id" not in failed:
        return "boot ID matches the record; the mismatch is elsewhere"
    if not failed <= BOOT_ONLY:
        return "other checks failed: " + ",".join(sorted(failed - BOOT_ONLY))
    missing = [k for k in REQUIRED_TRUE if checks.get(k) is not True]
    if missing:
        return "health/identity checks not proven: " + ",".join(missing)
    for field, key in (("kit", "kit_id"), ("serial", "serial"), ("target_id", "target_id")):
        if not baseline.get(key) or before.get(field) != baseline[key]:
            return f"{field} does not match the record"
    status = before.get("agent_status") or {}
    if status.get("state") != "idle" or status.get("observed_core") not in (None, ""):
        return "kit is not idle at the MENU"
    if before.get("boot_id") == baseline.get("boot_id"):
        return "boot ID matches the record"
    rebuilt = _native_with_boot(before, baseline.get("boot_id") or "")
    if rebuilt is None or hashlib.sha256(rebuilt.encode()).hexdigest() != baseline.get("baseline_state_sha256"):
        return "native state differs from the record beyond the boot ID"
    return None


def rerecord(baseline_path: Path, before: dict, run_id: str, evidence: str, stamp: str | None = None) -> dict:
    if not re.fullmatch(r"[A-Za-z0-9._-]+", run_id):
        raise ValueError("invalid run id")
    baseline = json.loads(baseline_path.read_text())
    stamp = stamp or datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    backup = baseline_path.with_name(f"{baseline_path.stem}.before-boot-rerecord-{run_id}-{stamp}{baseline_path.suffix}")
    if backup.exists():
        raise FileExistsError(f"baseline backup already exists: {backup}")
    updated = dict(baseline)
    updated["boot_id"] = before["boot_id"]
    updated["baseline_state_sha256"] = before["native_sha256"]
    updated["parent_baseline"] = str(backup)
    updated["verified_at_utc"] = datetime.now(timezone.utc).isoformat()
    updated["verified_restore_evidence"] = evidence
    note = (f"automatic boot ID re-record by {run_id}: boot {baseline['boot_id']} -> {before['boot_id']}; "
            "kit, serial, target, image, bundle, idle MENU, lease and native state otherwise unchanged")
    updated["source"] = (str(baseline.get("source", "")).rstrip("; ") + "; " + note).lstrip("; ")
    shutil.copy2(baseline_path, backup)
    fd, temp = tempfile.mkstemp(prefix=f".{baseline_path.name}.", suffix=".tmp", dir=baseline_path.parent)
    try:
        with os.fdopen(fd, "w") as stream:
            json.dump(updated, stream, indent=2, sort_keys=True)
            stream.write("\n")
        shutil.copymode(baseline_path, temp)
        os.replace(temp, baseline_path)
    except BaseException:
        Path(temp).unlink(missing_ok=True)
        raise
    return {"old_boot_id": baseline["boot_id"], "new_boot_id": before["boot_id"], "backup": str(backup)}


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--baseline", required=True)
    parser.add_argument("--before", required=True)
    parser.add_argument("--verification", required=True, help="de25_restore.py result for before vs before")
    parser.add_argument("--run-id", required=True)
    parser.add_argument("--evidence", required=True)
    args = parser.parse_args(argv)
    try:
        baseline_path = Path(args.baseline)
        baseline = json.loads(baseline_path.read_text())
        before = json.loads(Path(args.before).read_text())
        verification = json.loads(Path(args.verification).read_text())
        reason = eligibility(baseline, before, verification)
        if reason:
            print(json.dumps({"rerecorded": False, "reason": reason}))
            return 1
        result = rerecord(baseline_path, before, args.run_id, args.evidence)
    except (OSError, ValueError, KeyError, json.JSONDecodeError) as error:
        print(json.dumps({"rerecorded": False, "reason": f"error: {error}"}))
        return 2
    print(json.dumps({"rerecorded": True, **result}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
