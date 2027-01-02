#!/usr/bin/env python3
"""Keep the kit software of the DE25 test kits close to main.

``run`` is one pass, meant for a daily timer on Powerboat:

1. Fetch main. Stop if the kits listed in ``ROOT/kits`` already run its software,
   or if only documents and tests changed since.
2. Test it once, on any free registered DE25 kit: the exact-head runner (hil-de25-core.sh)
   builds main's kit software, runs the retained test core on it and restores
   the kit. A commit that fails is not tried again; the next pass takes a newer one.
3. Keep the tested bundle in ``ROOT/releases/<commit>/``.
4. Move each listed kit to that bundle, one at a time, and then its restore record.

Every claim goes through the FIFO queue of ``de25_pool.py``. ``switch`` is the
job that runs under the claim of one kit. It changes nothing on a kit that is off
its record in more than its software, and puts the recorded bundle back if the new
one does not start. The image, the boot files and the flash are never touched.

A kit can also take newer software from its update channel by itself. That puts it
off its record, and the next test finds it so. ``switch`` therefore tells the kit
that only the pool updates it.

A kit is updated only if its short name is in ``ROOT/kits`` (one per line). A kit
that joined the pool by itself belongs to a person, so it is not enough that the
pool knows it.

While the kits cannot be updated, one GitHub issue says so.
"""

from __future__ import annotations

import argparse
import datetime
import fcntl
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import time

import de25_pool as pool
import kit_join


HERE = Path(__file__).resolve().parent
ROOT = Path(os.environ.get("DE25_KIT_UPDATE_DIR") or "/home/deano/fes-hil/de25-kit-software")
REPO = "fes-system/fes"
OWNER = "de25-kit-update"
ISSUE_TITLE = "DE25 test kits: the kit software update is failing"
# Changes that cannot reach a kit. Any other change makes a kit late: a list of what
# kit_software.py reads would go stale without a sign.
IGNORED = (".", ":(exclude)docs", ":(exclude)tests", ":(exclude).github", ":(exclude)*.md")
GATE_SECONDS = 3 * 3600
QUEUE_SECONDS = 6 * 3600
# A failed activation takes the kit up to three minutes, and going back as long again.
SETTLE_SECONDS = 480
POLL_SECONDS = 5
MIN_FREE_BYTES = 30 << 30
STALE_DAYS = 7
RUN_DAYS = 30
SHA_RE = re.compile(r"[0-9a-f]{40}")
KIT_RE = re.compile(r"[A-Z0-9]{2,12}")

# Tenfoot takes no update by itself while this file exists (kitdev.PoolUpdates).
POOL_UPDATES = "touch /media/fat/fogcast/pool-updates && sync"

PROBE = kit_join.PROBE + r"""
part address; ip -4 -o addr show dev eth0
part menu; [ -e %s ] && echo up
part software; api /v1/kit/software
""" % pool.MENU_READY_FILE


class Failed(Exception):
    """Why this pass, or this kit's update, stops."""


class NoTurn(Exception):
    """The queue gave no kit in time. That is not a failure."""


def now() -> str:
    return datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds")


def log(text: str) -> None:
    print(f"{now()} {text}", flush=True)


def write_json(path: Path, value: dict) -> None:
    kit_join._write(path, json.dumps(value, indent=2, sort_keys=True) + "\n")


def git(*words: str) -> str:
    return subprocess.run(["git", "-C", str(ROOT / "fes"), *words], check=True, text=True,
                          stdout=subprocess.PIPE).stdout.strip()


# The job that holds one kit.

def read_kit(short: str, target_id: str) -> dict:
    """The record fields of an idle kit, and what its software supervisor says."""
    parts = kit_join.probe(short, PROBE)
    # J8G and CBL have their ID in agent.toml and no target-id file. The agent knows it in both cases.
    parts["target_id"] = str(kit_join._object(parts, "health").get("target_id"))
    state = kit_join.read_state(parts, target_id)
    address = re.search(r"\binet ([0-9.]+)/", parts.get("address", ""))
    if not address:
        raise kit_join.Unusable("it gave no network address")
    software = kit_join._object(parts, "software")
    return {**state, "address": address.group(1), "menu": parts.get("menu", "").strip() == "up",
            "selected": software.get("selected"), "pending": software.get("pending")}


def runs(state: dict, bundle: str) -> bool:
    return (state["kit_sw"] == state["selected"] == bundle and state["pending"] is None and state["menu"])


def wait_for(short: str, target_id: str, bundle: str) -> dict:
    """The kit's state once it runs this bundle with its Menu up."""
    deadline = time.monotonic() + SETTLE_SECONDS
    seen = "no answer"
    while time.monotonic() < deadline:
        try:
            state = read_kit(short, target_id)
            if runs(state, bundle):
                return state
            seen = f"runs {state['kit_sw'][:12]}, selected {str(state['selected'])[:12]}, menu {state['menu']}"
        except kit_join.Unusable as reason:  # its software restarts meanwhile
            seen = str(reason)
        time.sleep(POLL_SECONDS)
    raise Failed(f"the kit did not settle on {bundle[:12]}: {seen}")


def software(run_dir: Path, short: str, state: dict, target_id: str, *words: str) -> None:
    """Run the fes-software tool of main against this kit."""
    token = subprocess.run([os.environ.get("DE25_KSSH") or str(pool.DEFAULT_KSSH), short,
                            "grep '^token' /media/fat/fogcast/agent.toml | cut -d= -f2 | xargs"],
                           stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, text=True, timeout=30).stdout.strip()
    if not re.fullmatch(r"[A-Za-z0-9._~-]{32,256}", token):
        raise Failed("could not read the kit's API credential")
    with tempfile.TemporaryDirectory() as private:  # mode 0700: the file holds the credential
        config = Path(private) / "config.toml"
        config.write_text(f'selected_target = "de25"\nrequest_timeout_seconds = 5\nupload_timeout_seconds = 60\n\n'
                          f'[[targets]]\nname = "de25"\nenabled = true\n'
                          f'address = "http://{state["address"]}:8182"\ntarget_id = "{target_id}"\n'
                          f'agent = "{token}"\n')
        with (run_dir / "software.log").open("a") as output:
            output.write(f"{now()} fes-software {' '.join(words)}\n")
            output.flush()
            result = subprocess.run(["go", "run", "./cmd/fes-software", "--config", str(config), *words],
                                    cwd=ROOT / "fes/sources/FogCast", stdin=subprocess.DEVNULL, stdout=output,
                                    stderr=subprocess.STDOUT, timeout=1200,
                                    env={**os.environ, "GOFLAGS": "-mod=readonly"})
    if result.returncode:
        raise Failed(f"fes-software {words[1]} failed; see {run_dir / 'software.log'}")


def move_record(path: Path, record: dict, state: dict, release: dict, run_dir: Path) -> None:
    """Point the restore record at the new bundle. The old record stays beside it."""
    if json.loads(path.read_text()) != record:
        raise Failed("the restore record changed during the update")
    stamp = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    backup = path.with_name(f"{path.stem}.before-kitsw-refresh-{release['id'][:8]}-{stamp}{path.suffix}")
    shutil.copy2(path, backup)
    write_json(path, {
        **record, **{key: state[key] for key in kit_join.STATE_KEYS},
        "kit_sw_previous": record["kit_sw"], "kit_sw_source_commit": release["commit"],
        "kit_sw_refresh": {"by": "de25_kit_update.py", "bundle": release["bundle"], "from": record["kit_sw"],
                           "to": release["id"], "source": release["commit"], "evidence": str(run_dir),
                           "parent_record": str(backup)},
        "parent_baseline": str(backup), "verified_at_utc": now(), "verified_restore_evidence": str(run_dir),
    })


def switch(release_dir: Path, run_dir: Path) -> int:
    """Move the claimed kit to a release. The pool reads the outcome from ``run_dir``.

    Exit 0: the kit runs the release. 3: nothing was changed. 1: it went back to its
    recorded bundle, or, with ``restore_verified`` false, needs a recovery.
    """
    if os.environ.get("DE25_POOL_HELD") != "1":
        raise SystemExit("switch runs only under a claim of de25_pool.py")
    serial, path = os.environ["DE25_SERIAL"], Path(os.environ["DE25_RESTORE_BASELINE"])
    short = pool.short_name(serial)
    claim = {"serial": serial, "claim_token": os.environ.get("DE25_CLAIM_TOKEN")}
    run_dir.mkdir(parents=True, exist_ok=True)
    write_json(run_dir / "state.json", {**claim, "mutated": False})
    release = json.loads((release_dir / "release.json").read_text())
    record = json.loads(path.read_text())
    target_id, old, new = record["target_id"], record["kit_sw"], release["id"]
    try:
        before = read_kit(short, target_id)
        seen = before["kit_sw"]  # not the recorded bundle if the kit updated itself
        if not runs(before, seen) or kit_join._differs({**record, "kit_sw": seen}, before, before["native"]):
            raise Failed("the kit is not in its recorded state")
    except (Failed, kit_join.Unusable) as reason:
        log(f"{short}: left as it is: {reason}")
        return 3
    if seen != old:
        log(f"{short}: runs {seen[:12]}, not the recorded {old[:12]}")
    if old == new == seen:
        log(f"{short}: already runs {new[:12]}")
        return 0

    write_json(run_dir / "state.json", {**claim, "mutated": True})
    try:
        kit_join.probe(short, POOL_UPDATES)
        if seen != new:
            software(run_dir, short, before, target_id, "--action", "install", "--bundle", release["bundle"])
            software(run_dir, short, before, target_id, "--action", "activate", "--candidate", new, "--requester", OWNER)
        state = wait_for(short, target_id, new)
        if kit_join._differs({**record, "kit_sw": new}, state, state["native"]):
            raise Failed("more than the software changed on the kit")
        move_record(path, record, state, release, run_dir)
        failure = None
    except (Failed, kit_join.Unusable, OSError, ValueError, subprocess.SubprocessError) as error:
        failure = str(error)
    restored = failure is None
    if failure:
        log(f"{short}: {failure}; going back to {old[:12]}")
        try:
            restored = go_back(run_dir, short, before, record)
        except (Failed, OSError, ValueError, subprocess.SubprocessError) as error:
            log(f"{short}: could not go back: {error}")
    write_json(run_dir / "verdict.json", {**claim, "restore_verified": restored, "failure": failure,
                                          "kit_sw": new if failure is None else old})
    if failure is None:
        log(f"{short}: moved from {old[:12]} to {new[:12]} (main {release['commit'][:12]})")
    return 0 if failure is None else 1


def go_back(run_dir: Path, short: str, before: dict, record: dict) -> bool:
    """Whether the kit is in its recorded state again."""
    target_id, old = record["target_id"], record["kit_sw"]
    try:  # the kit goes back by itself when the new software does not start
        state = read_kit(short, target_id)
    except kit_join.Unusable:
        state = None
    if state is None or not runs(state, old):
        software(run_dir, short, before, target_id, "--action", "activate", "--candidate", old, "--requester", OWNER)
        state = wait_for(short, target_id, old)
    return not kit_join._differs(record, state, state["native"])


# The pass that a timer starts.

def pool_job(run_dir: Path, options: list[str], command: list[str], timeout: float) -> int:
    """Queue for a kit and run a command on it. Its output goes to ``run_dir``.log.

    Without --joined-kits, a job that names no kit never gets one that joined by
    itself: that can be a person's own kit, and it is not in ROOT/kits.
    """
    run_dir.parent.mkdir(parents=True, exist_ok=True)
    with run_dir.with_suffix(".log").open("a") as output:
        return subprocess.run(
            [sys.executable, str(HERE / "de25_pool.py"), "--owner", OWNER, *options,
             "--wait", "--wait-timeout", str(QUEUE_SECONDS), "--run", "--", "timeout", "-k", "60",
             str(int(timeout)), *command],
            stdin=subprocess.DEVNULL, stdout=output, stderr=subprocess.STDOUT,
            env={**os.environ, "DE25_RUN_DIR": str(run_dir)}).returncode


def test_release(head: str, stamp: str) -> Path:
    """Main's kit software after it passed the exact-head test on a kit."""
    release_dir = ROOT / "releases" / head
    if (release_dir / "release.json").is_file():
        return release_dir
    failed = ROOT / "failed-commit"
    if failed.is_file() and failed.read_text().strip() == head:
        raise Failed(f"main {head[:12]} has already failed its test; waiting for a newer commit")
    if shutil.disk_usage(ROOT).free < MIN_FREE_BYTES:
        raise Failed("less than 30 GB is free for the test build")
    core = ROOT / "test-core"
    package_head = (core / "commit").read_text().strip()
    run_dir = ROOT / "runs" / f"{stamp}-test-{head[:8]}"
    # The runner calls J8G "D25". It builds the software from FES_NIGHTLY_SOFTWARE_HEAD. The kit's own
    # network picture is needed: the capture card shows J8G, whichever kit the queue gave.
    runner = 'k=${DE25_SERIAL: -3}; [ "$k" != J8G ] || k=D25; exec bash "$0" "$k" "$@"'
    test_env = {"FES_NIGHTLY_SOFTWARE_HEAD": head, "DE25_CAPTURE_MODE": "network"}
    os.environ.update(test_env)
    try:
        pool_job(run_dir, ["--needs-video", "network"],
                 ["bash", "-c", runner, str(HERE / "hil-de25-core.sh"), OWNER, package_head, str(core), str(run_dir)],
                 GATE_SECONDS)
    finally:
        for name in test_env:
            del os.environ[name]
    if not run_dir.exists():
        raise NoTurn("no kit was free for the test")
    built = run_dir / "kit-software"
    try:
        verdict = (run_dir / "verdict").read_text().strip() if (run_dir / "verdict").is_file() else "NOTSTARTED"
        if verdict != "PASS":
            if verdict == "FAIL":
                failed.write_text(head + "\n")
            raise Failed(f"the test of main {head[:12]} ended {verdict}; see {run_dir}")
        receipt = json.loads((built / "receipt.json").read_text())
        if receipt["source_commit"] != head or receipt["board"] != "de25-nano":
            raise Failed(f"the tested bundle is not main {head[:12]}")
        partial = ROOT / "releases" / f".{head}"
        shutil.rmtree(partial, ignore_errors=True)
        shutil.copytree(built, partial)
        write_json(partial / "release.json", {"commit": head, "id": receipt["bundle"]["id"],
                                              "bundle": str(release_dir / "bundle.tar"), "test": str(run_dir),
                                              "tested_at_utc": now()})
        partial.rename(release_dir)
    finally:
        # Only the logs and results of a run stay.
        for name in ("kit-software", "private-home", "fes-source"):
            shutil.rmtree(run_dir / name, ignore_errors=True)
    return release_dir


def listed_kits() -> dict[str, dict]:
    """The pool's boards named in ROOT/kits, by short name."""
    names = [line.split("#")[0].strip().upper() for line in (ROOT / "kits").read_text().splitlines()]
    boards = {board["short"]: board for board in pool.discover_boards().values()}
    kits = {}
    for name in filter(None, names):
        if not KIT_RE.fullmatch(name) or name not in boards:
            raise Failed(f"{ROOT / 'kits'} names {name}, which the pool does not know")
        kits[name] = boards[name]
    if not kits:
        raise Failed(f"{ROOT / 'kits'} names no kit")
    return kits


def commit_of(board: dict) -> str:
    return str(json.loads(Path(board["restore_baseline"]).read_text()).get("kit_sw_source_commit"))


def behind(kits: dict[str, dict], head: str) -> list[str]:
    """The kits whose software was built from other sources than main has now."""
    late = []
    for short, board in kits.items():
        commit = commit_of(board)
        if commit == head:
            continue
        if not SHA_RE.fullmatch(commit) or subprocess.run(
                ["git", "-C", str(ROOT / "fes"), "diff", "--quiet", commit, head, "--", *IGNORED],
                stderr=subprocess.DEVNULL).returncode:
            late.append(short)
    return late


def days_old(board: dict) -> float:
    """Days since the commit of the kit's software; endless if git does not know it."""
    try:
        return (time.time() - int(git("show", "-s", "--format=%ct", commit_of(board)))) / 86400
    except (ValueError, subprocess.SubprocessError):
        return float("inf")


def prune() -> None:
    """Delete releases that no restore record names, and old run logs that nothing names.

    A record names its present and its previous bundle.
    """
    records = [path for path in pool.baselines_dir().glob("current-restore-de25*.json")
               if kit_join.RECORD_RE.fullmatch(path.name)]
    named = set()
    for path in records:
        record = json.loads(path.read_text())
        named |= {record.get("kit_sw"), record.get("kit_sw_previous")}
    releases = [path for path in (ROOT / "releases").iterdir() if (path / "release.json").is_file()]
    newest = max(releases, key=lambda path: json.loads((path / "release.json").read_text())["tested_at_utc"],
                 default=None)
    for path in releases:
        if path != newest and json.loads((path / "release.json").read_text())["id"] not in named:
            log(f"deleting the release of {path.name[:12]}: no kit's record names it")
            shutil.rmtree(path)
    # Records, the ledgers of the kits and the releases name the runs that are their evidence.
    evidence = "".join(path.read_text(errors="replace") for path in (
        *records, *pool.kit_status_dir().glob("*de25-*-STATUS.md"), *(ROOT / "releases").glob("*/release.json")))
    for path in (ROOT / "runs").iterdir():
        run_dir = path.with_suffix("") if path.suffix == ".log" else path
        if time.time() - path.stat().st_mtime > RUN_DAYS * 86400 and str(run_dir) not in evidence:
            shutil.rmtree(path) if path.is_dir() else path.unlink()


def run() -> int:
    ROOT.mkdir(parents=True, exist_ok=True)
    with (ROOT / "lock").open("a") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            log("another pass is running")
            return 0
        try:
            problems = one_pass()
        except NoTurn as reason:
            log(f"{reason}; the next pass tries again")
            return 0
        except (Failed, OSError, ValueError, KeyError, subprocess.SubprocessError) as error:
            problems = [str(error) or repr(error)]
        for problem in problems:
            log(f"FAIL {problem}")
        report(problems)
        return 1 if problems else 0


def one_pass() -> list[str]:
    (ROOT / "releases").mkdir(exist_ok=True)
    kits = listed_kits()
    git("fetch", "--quiet", "origin", "main")
    head = git("rev-parse", "FETCH_HEAD")
    late = behind(kits, head)
    if not late:
        log(f"every kit has the software of main {head[:12]}")
        return []
    log(f"main {head[:12]}: {', '.join(late)} behind")
    stamp = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    release_dir = test_release(head, stamp)
    git("checkout", "--quiet", "--detach", head)  # for the fes-software tool
    problems = []
    for short in late:
        run_dir = ROOT / "runs" / f"{stamp}-{short}"
        code = pool_job(run_dir, ["--needs-video", "no", "--kit", short],
                        [sys.executable, str(Path(__file__).resolve()), "switch", "--release", str(release_dir),
                         "--run-dir", str(run_dir)], 3600)
        if code == 124 and not run_dir.exists():
            log(f"{short}: no turn on the kit in {QUEUE_SECONDS // 3600} hours; the next pass tries again")
            if days_old(kits[short]) > STALE_DAYS:
                problems.append(f"{short} has had no turn, and its software is more than {STALE_DAYS} days old")
        elif code:
            problems.append(f"{short} was not updated (exit {code}); see {run_dir}.log")
    prune()
    return problems


def report(problems: list[str]) -> None:
    """Open one GitHub issue while updates fail, and close it when a pass succeeds."""
    def gh(*words: str) -> str:
        return subprocess.run(["gh", *words, "--repo", REPO], check=True, text=True, stdout=subprocess.PIPE,
                              timeout=60).stdout
    try:
        found = [item["number"] for item in json.loads(gh(
            "issue", "list", "--state", "open", "--search", f'in:title "{ISSUE_TITLE}"', "--json", "number,title"))
            if item["title"] == ISSUE_TITLE]
        if problems and not found:
            gh("issue", "create", "--title", ISSUE_TITLE, "--body",
               "The daily update on Powerboat (`scripts/powerboat/de25_kit_update.py`) stopped. The kits keep the "
               "software they had.\n\n" + "\n".join(f"- {problem}" for problem in problems) +
               "\n\nIt tries again every day, and closes this issue when a pass succeeds.")
        elif not problems:
            for number in found:
                gh("issue", "close", str(number), "--comment", "The update works again.")
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        log(f"could not update the GitHub issue: {error}")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("run", help="one pass over the listed kits")
    one = commands.add_parser("switch", help="move the claimed kit; started by run")
    one.add_argument("--release", type=Path, required=True)
    one.add_argument("--run-dir", type=Path, required=True)
    args = parser.parse_args(argv)
    return run() if args.command == "run" else switch(args.release, args.run_dir)


if __name__ == "__main__":
    sys.exit(main())
