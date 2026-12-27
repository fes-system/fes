#!/usr/bin/env python3
"""Nightly DE25 bare-metal FesOS qualification and catalog history admission.

Detects when origin/main has FesOS-affecting changes since the newest
`de25-nano.fesos` entry in nightly catalog history (ADR 0012), builds
exact-main `UPLOAD.BIN` with `build-de25-fesos.sh`, runs Contract 5
verification on a serial-attached DE25 kit via `de25_pool.py --needs-serial`
and `hil-de25-fesos.sh`, generates the `fes.os-image` descriptor, and admits
the verified payload into `~/.local/share/fes-catalog/nightly/os-images`.
"""
from __future__ import annotations

import argparse
import datetime
import fcntl
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys


ROOT = Path(__file__).resolve().parents[2]
SIBLING_DIR = Path(__file__).resolve().parent
def _default_repo() -> Path:
    env_repo = os.environ.get("FES_REPO")
    if env_repo and (Path(env_repo) / "scripts/nightly_catalog.py").is_file():
        return Path(env_repo)
    for candidate in (Path("/home/deano/fes-system-main"), Path("/home/deano/fes")):
        if (candidate / "scripts/nightly_catalog.py").is_file():
            return candidate
    return Path("/home/deano/fes")


DEFAULT_REPO = _default_repo()
DEFAULT_HISTORY = Path.home() / ".local/share/fes-catalog/nightly"
DEFAULT_WORK_DIR = Path("/home/deano/fes-hil/nightly-fesos")
DEFAULT_LOCK = Path("/home/deano/fes-hil/hilq-state/nightly-fesos.lock")
MIN_FREE_GIB = 30
MAX_FAILS_PER_HEAD = 2
DEFAULT_VERSION_PREFIX = "0.2.0"
DEFAULT_WAIT_SECONDS = 8 * 3600
PLATFORM = "de25-nano.fesos"
OS_IMAGE_HISTORY = "os-images"
OS_IMAGE_ENTRIES = "entries.json"
OWNER_PREFIX = "owner: nightly-fesos / FES /"
BUILD_OWNER_PREFIX = "owner: hilq / FES /"
CONTRACT5_SURFACES = (
    "load_bitstream",
    "map_granted_memory",
    "scan_out_frame",
    "read_input",
    "mount_data",
    "select_boot_slot",
    "kick_watchdog",
    "bring_up_network",
)
_NON_DEPLOYED = re.compile(r"(^docs/|\.md$|^tests?/|/_test\.|_test\.(?:go|py|c|cc|cpp|sv|v)$|/test_)", re.I)
_HEX40 = re.compile(r"^[0-9a-f]{40}$")


def utc_now() -> str:
    return datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def file_sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def _load_affected_module(repo_root: Path):
    affected_path = repo_root / "scripts/affected.py"
    if not affected_path.is_file():
        return None
    scripts_dir = str(repo_root / "scripts")
    added = False
    if scripts_dir not in sys.path:
        sys.path.insert(0, scripts_dir)
        added = True
    try:
        spec = importlib.util.spec_from_file_location("_nightly_fesos_affected", affected_path)
        if spec is None or spec.loader is None:
            return None
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        return mod
    except Exception:  # noqa: BLE001
        return None
    finally:
        if added and scripts_dir in sys.path:
            sys.path.remove(scripts_dir)


def is_fesos_trigger(path: str, repo_root: Path | None = None) -> bool:
    """True when a repo-relative path can affect bare-metal DE25 FesOS."""
    if not path or _NON_DEPLOYED.search(path):
        return False
    if path.startswith("platform/embedded/"):
        return True
    root = repo_root if repo_root is not None else ROOT
    mod = _load_affected_module(root)
    if mod is None or not hasattr(mod, "fesos_input"):
        return False
    try:
        return bool(mod.fesos_input(path))
    except Exception:  # noqa: BLE001
        return False


def latest_fesos_entry(history_dir: Path) -> dict | None:
    """Return the newest non-dropped `de25-nano.fesos` entry from nightly history."""
    entries_path = history_dir / OS_IMAGE_HISTORY / OS_IMAGE_ENTRIES
    if not entries_path.is_file():
        return None
    entries = json.loads(entries_path.read_text(encoding="utf-8"))
    matches = [
        e for e in entries
        if isinstance(e, dict) and e.get("platform") == PLATFORM and not e.get("dropped")
    ]
    if not matches:
        return None
    matches.sort(key=lambda e: (str(e.get("published_at") or ""), str(e.get("image_sha256") or "")))
    return matches[-1]


def load_state(work_dir: Path) -> dict:
    path = work_dir / "state.json"
    if not path.is_file():
        return {}
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return {}
    return data if isinstance(data, dict) else {}


def save_state(work_dir: Path, state: dict) -> None:
    work_dir.mkdir(parents=True, exist_ok=True)
    path = work_dir / "state.json"
    tmp = path.with_suffix(".tmp")
    tmp.write_text(json.dumps(state, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    os.replace(tmp, path)


def ensure_owner(work_dir: Path) -> None:
    """Require an existing nightly-fesos OWNER file, or create work_dir with one."""
    owner_path = work_dir / "OWNER"
    if work_dir.exists():
        if not owner_path.is_file() or not owner_path.read_text(encoding="utf-8").startswith(OWNER_PREFIX):
            raise RuntimeError(f"work directory is not owned by nightly-fesos: {work_dir}")
        return
    work_dir.mkdir(parents=True, exist_ok=True)
    owner_path.write_text(
        f"{OWNER_PREFIX} automated qualification\n"
        "purpose: nightly DE25 FesOS build, Contract 5 HIL, and ADR 0012 catalog admission\n"
        f"created: {datetime.date.today().isoformat()}\n"
        "when: nightly qualification retention permits cleanup\n"
        "keep: state.json, runs/*/verdict.json, runs/*/os-image-evidence.json, runs/*/fesos-descriptor.json, runs/*/logs/, hilq/builds/*/logs/\n",
        encoding="utf-8",
    )


def _git(repo: Path, *args: str, check: bool = True) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["git", "-C", str(repo), *args],
        capture_output=True,
        text=True,
        check=check,
    )


def _resolve_head(repo: Path, head: str | None, *, fetch: bool) -> str:
    if fetch:
        _git(repo, "fetch", "-q", "origin", "main")
    if head is None:
        resolved = _git(repo, "rev-parse", "origin/main").stdout.strip()
    else:
        resolved = head.strip()
        if not _HEX40.fullmatch(resolved):
            raise ValueError(f"invalid --head {head!r}; expected 40-char lowercase hex SHA")
        if fetch:
            anc = _git(repo, "merge-base", "--is-ancestor", resolved, "origin/main", check=False)
            if anc.returncode != 0:
                raise ValueError(f"requested head {resolved} is not an ancestor of origin/main")
    if not _HEX40.fullmatch(resolved):
        raise ValueError(f"resolved invalid head SHA: {resolved!r}")
    return resolved


def plan_qualification(
    repo: Path,
    history: Path,
    work_dir: Path,
    *,
    head: str | None = None,
    fetch: bool = True,
    force: bool = False,
    version_prefix: str = DEFAULT_VERSION_PREFIX,
    version: str | None = None,
) -> dict:
    """Decide whether `head` needs a nightly FesOS build and Contract 5 HIL."""
    target_head = _resolve_head(repo, head, fetch=fetch)
    target_version = version or f"{version_prefix}-nightly-{target_head[:8]}"
    latest = latest_fesos_entry(history)
    state = load_state(work_dir)
    last_rev = str(latest.get("fes_revision") or "") if latest else ""

    if not force and latest:
        if last_rev == target_head:
            return {
                "action": "skip",
                "head": target_head,
                "version": target_version,
                "last_revision": last_rev,
                "reason": f"head {target_head[:8]} already in nightly os-images history",
            }
        if latest.get("version") == target_version:
            return {
                "action": "skip",
                "head": target_head,
                "version": target_version,
                "last_revision": last_rev,
                "reason": f"version {target_version} already in nightly os-images history",
            }

    if (
        not force
        and state.get("failed_head") == target_head
        and int(state.get("failed_count", 0)) >= MAX_FAILS_PER_HEAD
    ):
        return {
            "action": "skip",
            "head": target_head,
            "version": target_version,
            "last_revision": last_rev or None,
            "failed_count": int(state["failed_count"]),
            "reason": (
                f"latched after {state['failed_count']} failed attempts on {target_head[:8]}; "
                "investigate or pass --force"
            ),
        }

    changed_paths: list[str] = []
    if last_rev:
        anc = _git(repo, "merge-base", "--is-ancestor", last_rev, target_head, check=False)
        if anc.returncode == 0:
            diff_files = _git(repo, "diff", "--name-only", last_rev, target_head).stdout.splitlines()
            changed_paths = [p for p in diff_files if is_fesos_trigger(p, repo)]
            if not force and not changed_paths:
                return {
                    "action": "skip",
                    "head": target_head,
                    "version": target_version,
                    "last_revision": last_rev,
                    "changed_paths": [],
                    "reason": f"no FesOS-affecting paths changed since {last_rev[:8]}",
                }
        reason = (
            f"forced qualification on {target_head[:8]}"
            if force
            else f"{len(changed_paths)} FesOS-affecting path(s) changed since {last_rev[:8]}"
            if anc.returncode == 0
            else f"previous revision {last_rev[:8]} is not an ancestor of {target_head[:8]}"
        )
    else:
        reason = (
            f"forced qualification on {target_head[:8]}"
            if force
            else f"no {PLATFORM} entry in nightly os-images history yet"
        )

    return {
        "action": "qualify",
        "head": target_head,
        "version": target_version,
        "last_revision": last_rev or None,
        "changed_paths": changed_paths,
        "reason": reason,
    }


def validate_fesos_verdict(verdict_path: Path, expected_head: str, expected_image_sha256: str) -> dict:
    """Strictly verify a PASS Contract 5 verdict.json bound to head and UPLOAD.BIN digest."""
    if not verdict_path.is_file():
        raise ValueError(f"missing verdict.json at {verdict_path}")
    data = json.loads(verdict_path.read_text(encoding="utf-8"))
    if not isinstance(data, dict):
        raise ValueError("verdict.json is not a JSON object")
    if data.get("verdict") != "PASS":
        raise ValueError(f"verdict is {data.get('verdict')!r}, expected 'PASS'")
    if data.get("restore_verified") is not True:
        raise ValueError("restore_verified is not true")
    if data.get("dirty") is not False:
        raise ValueError("tested tree is dirty")
    if data.get("head") != expected_head:
        raise ValueError(f"verdict head {data.get('head')!r} != {expected_head!r}")
    images = data.get("images")
    if not isinstance(images, dict) or images.get("u-boot.itb") != expected_image_sha256:
        raise ValueError("verdict images['u-boot.itb'] does not match built UPLOAD.BIN SHA-256")
    if not str(data.get("kit") or "").strip() or not str(data.get("serial") or "").strip():
        raise ValueError("verdict is missing kit/serial identity")
    score = data.get("score")
    if not isinstance(score, dict) or score.get("passed") is not True:
        raise ValueError("verdict score.passed is not true")
    c5 = score.get("contract5")
    if not isinstance(c5, dict) or c5.get("all_passed") is not True:
        raise ValueError("verdict score.contract5.all_passed is not true")
    surfaces = c5.get("surfaces")
    if not isinstance(surfaces, dict):
        raise ValueError("verdict score.contract5.surfaces is missing")
    missing_or_failed = [
        name for name in CONTRACT5_SURFACES
        if not isinstance(surfaces.get(name), dict) or surfaces[name].get("passed") is not True
    ]
    if missing_or_failed:
        raise ValueError("Contract 5 surface(s) did not pass: " + ", ".join(missing_or_failed))
    return data


def write_descriptor(
    payload_path: Path,
    version: str,
    head: str,
    output_path: Path,
    *,
    repo: Path,
    publisher_bin: str | None = None,
) -> dict:
    """Create and validate an ADR 0012 `fes.os-image` descriptor for UPLOAD.BIN."""
    cmd = (
        [publisher_bin]
        if publisher_bin
        else ["go", "run", "./cmd/fes-catalog-publish"]
    ) + [
        "os-image",
        "--fesos-fit",
        str(payload_path),
        "--version",
        version,
        "--fes-revision",
        head,
        "--output",
        str(output_path),
    ]
    env = dict(os.environ)
    env["GOWORK"] = "off"
    env.setdefault("GOMODCACHE", str(Path.home() / "go/pkg/mod"))
    subprocess.run(cmd, cwd=repo / "sources/FogCast", env=env, check=True)
    desc = json.loads(output_path.read_text(encoding="utf-8"))
    expected_sha = file_sha256(payload_path)
    if (
        desc.get("format") != "fes.os-image"
        or desc.get("platform") != PLATFORM
        or desc.get("fes_revision") != head
        or desc.get("version") != version
        or desc.get("payload", {}).get("sha256") != expected_sha
    ):
        raise ValueError(f"generated descriptor does not match {PLATFORM} {version} ({head[:8]})")
    return desc


def write_evidence(
    verdict: dict,
    verdict_path: Path,
    image_sha256: str,
    version: str,
    output_path: Path,
) -> Path:
    """Write the passing kit-test evidence JSON consumed by nightly_catalog.add_os_image."""
    evidence = {
        "result": "PASS",
        "platform": PLATFORM,
        "image_sha256": image_sha256,
        "fes_revision": verdict["head"],
        "version": version,
        "kit": verdict["kit"],
        "serial": verdict["serial"],
        "restore_verified": True,
        "contract5_all_passed": True,
        "verdict_path": str(verdict_path),
        "verdict_sha256": file_sha256(verdict_path),
        "started_at": verdict.get("started_at", ""),
        "finished_at": verdict.get("finished_at", ""),
    }
    output_path.write_text(json.dumps(evidence, indent=2) + "\n", encoding="utf-8")
    return output_path


def admit_to_history(
    descriptor_path: Path,
    payload_path: Path,
    evidence_path: Path,
    history_dir: Path,
    *,
    repo: Path | None = None,
) -> dict:
    """Admit a verified `de25-nano.fesos` image into nightly catalog history."""
    repo_root = repo if repo is not None else ROOT
    scripts_dir = repo_root / "scripts"
    if not (scripts_dir / "nightly_catalog.py").is_file():
        scripts_dir = ROOT / "scripts"
    added = False
    if str(scripts_dir) not in sys.path:
        sys.path.insert(0, str(scripts_dir))
        added = True
    try:
        import nightly_catalog

        return nightly_catalog.add_os_image(
            descriptor_path,
            payload_path,
            evidence_path,
            history_dir / OS_IMAGE_HISTORY,
        )
    finally:
        if added and str(scripts_dir) in sys.path:
            sys.path.remove(str(scripts_dir))


def cleanup_build_artifacts(build_dir: Path) -> None:
    """Delete large build outputs in a hilq-owned build directory while keeping logs/metadata."""
    owner_path = build_dir / "OWNER"
    if not owner_path.is_file() or not owner_path.read_text(encoding="utf-8").startswith(BUILD_OWNER_PREFIX):
        return
    artifact = build_dir / "UPLOAD.BIN"
    if artifact.exists():
        artifact.unlink()
    for sub in ("tmp", "wt"):
        path = build_dir / sub
        if path.is_dir():
            for root, dirs, files in os.walk(path):
                for name in dirs:
                    try:
                        os.chmod(os.path.join(root, name), 0o755)
                    except OSError:
                        pass
                for name in files:
                    try:
                        os.chmod(os.path.join(root, name), 0o644)
                    except OSError:
                        pass
            shutil.rmtree(path, ignore_errors=True)


def _record_failure(work_dir: Path, state: dict, head: str, reason: str) -> int:
    count = int(state.get("failed_count", 0)) + 1 if state.get("failed_head") == head else 1
    state.update(
        failed_head=head,
        failed_count=count,
        last_failure_at=utc_now(),
        last_failure_reason=reason[:400],
    )
    save_state(work_dir, state)
    return count


def run_qualification(
    repo: Path,
    history: Path,
    work_dir: Path,
    lock_path: Path,
    *,
    head: str | None = None,
    fetch: bool = True,
    force: bool = False,
    version_prefix: str = DEFAULT_VERSION_PREFIX,
    version: str | None = None,
    wait_seconds: int = DEFAULT_WAIT_SECONDS,
    publisher_bin: str | None = None,
    no_admit: bool = False,
    keep_artifact: bool = False,
) -> tuple[int, dict]:
    """Run one single-flight nightly DE25 FesOS build, Contract 5 HIL, and history admission."""
    lock_path.parent.mkdir(parents=True, exist_ok=True)
    with lock_path.open("a+") as lock_file:
        try:
            fcntl.flock(lock_file, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return 0, {"status": "AUTO_WAIT", "reason": "nightly-fesos lock busy"}

        ensure_owner(work_dir)
        free_bytes = shutil.disk_usage(work_dir).free
        if free_bytes < MIN_FREE_GIB * (1 << 30):
            return 1, {
                "status": "FAIL",
                "reason": f"disk below {MIN_FREE_GIB} GiB ({free_bytes / (1 << 30):.1f} GiB free)",
            }

        plan = plan_qualification(
            repo,
            history,
            work_dir,
            head=head,
            fetch=fetch,
            force=force,
            version_prefix=version_prefix,
            version=version,
        )
        if plan["action"] == "skip":
            return 0, {"status": "SKIP", **plan}

        target_head = plan["head"]
        target_version = plan["version"]
        state = load_state(work_dir)
        hilq_home = work_dir / "hilq"
        build_dir = hilq_home / f"builds/nightly-{target_head[:8]}"
        stamp = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%d-%H%M%S")
        run_dir = work_dir / "runs" / f"{target_head[:8]}-{stamp}"
        run_dir.mkdir(parents=True, exist_ok=True)

        build_sh = SIBLING_DIR / "build-de25-fesos.sh"
        pool_py = SIBLING_DIR / "de25_pool.py"
        hil_sh = SIBLING_DIR / "hil-de25-fesos.sh"
        verify_py = SIBLING_DIR / "verify_fesos_2b.py"

        build_env = dict(os.environ, HILQ_HOME=str(hilq_home), HILQ_FES_REPO=str(repo))
        build_proc = subprocess.run(["bash", str(build_sh), "nightly", target_head], env=build_env, check=False)
        result_file = build_dir / "build.result"
        result_line = result_file.read_text(encoding="utf-8").strip() if result_file.is_file() else ""
        if build_proc.returncode != 0 or not result_line.startswith("DONE "):
            reason = f"FesOS build failed (rc={build_proc.returncode}, result={result_line!r})"
            count = _record_failure(work_dir, state, target_head, reason)
            return 1, {"status": "FAIL", "head": target_head, "failed_count": count, "reason": reason}

        artifact_path = build_dir / "UPLOAD.BIN"
        meta_path = build_dir / "fesos-build.json"
        if not artifact_path.is_file() or not meta_path.is_file():
            reason = "build reported DONE but UPLOAD.BIN or fesos-build.json is missing"
            count = _record_failure(work_dir, state, target_head, reason)
            return 1, {"status": "FAIL", "head": target_head, "failed_count": count, "reason": reason}
        meta = json.loads(meta_path.read_text(encoding="utf-8"))
        image_sha256 = file_sha256(artifact_path)
        if meta.get("head") != target_head or meta.get("sha256") != image_sha256:
            reason = "fesos-build.json metadata does not match target head or UPLOAD.BIN SHA-256"
            count = _record_failure(work_dir, state, target_head, reason)
            return 1, {"status": "FAIL", "head": target_head, "failed_count": count, "reason": reason}

        pool_cmd = [
            sys.executable,
            str(pool_py),
            "--owner",
            f"nightly-fesos-{target_head[:8]}",
            "--needs-video",
            "no",
            "--needs-serial",
            "--wait",
            "--wait-timeout",
            str(wait_seconds),
            "--run",
            "--",
            sys.executable,
            str(Path(__file__).resolve()),
            "--claimed",
            str(hil_sh),
            str(verify_py),
            "nightly",
            target_head,
            str(build_dir),
            str(run_dir),
        ]
        pool_env = dict(os.environ, DE25_RUN_DIR=str(run_dir))
        pool_proc = subprocess.run(pool_cmd, env=pool_env, check=False)

        verdict_txt = (run_dir / "verdict").read_text(encoding="utf-8").strip() if (run_dir / "verdict").is_file() else ""
        verdict_json = run_dir / "verdict.json"
        if verdict_txt == "NOTSTARTED" or (pool_proc.returncode in (3, 124) and not verdict_json.is_file()):
            return 3, {
                "status": "NOTSTARTED",
                "head": target_head,
                "version": target_version,
                "run_dir": str(run_dir),
                "pool_rc": pool_proc.returncode,
                "reason": f"DE25 FesOS HIL did not start (rc={pool_proc.returncode}, verdict={verdict_txt!r})",
            }

        if pool_proc.returncode != 0 or verdict_txt != "PASS":
            reason = f"DE25 FesOS HIL failed (rc={pool_proc.returncode}, verdict={verdict_txt!r})"
            count = _record_failure(work_dir, state, target_head, reason)
            return 1, {
                "status": "FAIL",
                "head": target_head,
                "version": target_version,
                "run_dir": str(run_dir),
                "failed_count": count,
                "reason": reason,
            }

        try:
            verdict = validate_fesos_verdict(verdict_json, target_head, image_sha256)
        except ValueError as exc:
            reason = f"verdict validation failed: {exc}"
            count = _record_failure(work_dir, state, target_head, reason)
            return 1, {
                "status": "FAIL",
                "head": target_head,
                "version": target_version,
                "run_dir": str(run_dir),
                "failed_count": count,
                "reason": reason,
            }

        descriptor_path = run_dir / "fesos-descriptor.json"
        evidence_path = run_dir / "os-image-evidence.json"
        write_descriptor(
            artifact_path,
            target_version,
            target_head,
            descriptor_path,
            repo=repo,
            publisher_bin=publisher_bin,
        )
        write_evidence(verdict, verdict_json, image_sha256, target_version, evidence_path)

        admitted = None
        if not no_admit:
            admitted = admit_to_history(descriptor_path, artifact_path, evidence_path, history, repo=repo)

        if not keep_artifact:
            cleanup_build_artifacts(build_dir)

        state.pop("failed_head", None)
        state.pop("failed_count", None)
        state.pop("last_failure_at", None)
        state.pop("last_failure_reason", None)
        state["last_qualified"] = {
            "head": target_head,
            "version": target_version,
            "image_sha256": image_sha256,
            "kit": verdict["kit"],
            "serial": verdict["serial"],
            "verdict_path": str(verdict_json),
            "descriptor_path": str(descriptor_path),
            "evidence_path": str(evidence_path),
            "admitted": admitted,
            "qualified_at": utc_now(),
        }
        save_state(work_dir, state)
        return 0, {
            "status": "PASS",
            "head": target_head,
            "version": target_version,
            "image_sha256": image_sha256,
            "kit": verdict["kit"],
            "serial": verdict["serial"],
            "run_dir": str(run_dir),
            "verdict_path": str(verdict_json),
            "descriptor_path": str(descriptor_path),
            "evidence_path": str(evidence_path),
            "admitted": admitted,
        }


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    for name in ("plan", "run"):
        cmd = sub.add_parser(name)
        cmd.add_argument("--repo", type=Path, default=DEFAULT_REPO)
        cmd.add_argument("--history", type=Path, default=DEFAULT_HISTORY)
        cmd.add_argument("--work-dir", type=Path, default=DEFAULT_WORK_DIR)
        cmd.add_argument("--lock", type=Path, default=DEFAULT_LOCK)
        cmd.add_argument("--head", default=None)
        cmd.add_argument("--no-fetch", action="store_true")
        cmd.add_argument("--force", action="store_true")
        cmd.add_argument("--version-prefix", default=DEFAULT_VERSION_PREFIX)
        cmd.add_argument("--version", default=None)
        if name == "run":
            cmd.add_argument("--wait-seconds", type=int, default=DEFAULT_WAIT_SECONDS)
            cmd.add_argument("--publisher", default=None)
            cmd.add_argument("--no-admit", action="store_true")
            cmd.add_argument("--keep-artifact", action="store_true")
    return parser


def main(argv: list[str] | None = None) -> int:
    raw_argv = list(sys.argv[1:] if argv is None else argv)
    if raw_argv[:1] == ["--claimed"]:
        if len(raw_argv) != 7:
            raise ValueError("--claimed requires: HIL_SH VERIFY_PY PR HEAD BUILD RUN")
        _, hil_sh, verify_py, pr_arg, head_arg, build_arg, run_arg = raw_argv
        serial = os.environ.get("DE25_SERIAL", "").strip()
        if not serial:
            raise ValueError("--claimed requires DE25_SERIAL from de25_pool.py")
        kit = "D25" if serial == "TRWU8J8G" else serial[-3:].upper()
        env = dict(os.environ, DE25_RUN_DIR=run_arg, FESOS_VERIFY_PY=verify_py)
        return subprocess.run(
            ["bash", hil_sh, kit, pr_arg, head_arg, build_arg, run_arg],
            env=env,
            check=False,
        ).returncode
    args = build_parser().parse_args(raw_argv)
    if args.command == "plan":
        result = plan_qualification(
            args.repo.resolve(),
            args.history.resolve(),
            args.work_dir.resolve(),
            head=args.head,
            fetch=not args.no_fetch,
            force=args.force,
            version_prefix=args.version_prefix,
            version=args.version,
        )
        print(json.dumps(result, indent=2))
        return 0
    rc, result = run_qualification(
        args.repo.resolve(),
        args.history.resolve(),
        args.work_dir.resolve(),
        args.lock.resolve(),
        head=args.head,
        fetch=not args.no_fetch,
        force=args.force,
        version_prefix=args.version_prefix,
        version=args.version,
        wait_seconds=args.wait_seconds,
        publisher_bin=args.publisher,
        no_admit=args.no_admit,
        keep_artifact=args.keep_artifact,
    )
    print(json.dumps(result, indent=2))
    return rc


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (KeyError, ValueError, RuntimeError, OSError, subprocess.SubprocessError) as exc:
        print(f"nightly-fesos: {exc}", file=sys.stderr)
        raise SystemExit(1)
