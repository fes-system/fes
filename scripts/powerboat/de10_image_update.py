#!/usr/bin/env python3
"""Give the DE10 test kits an image with the MENU that the nightly waits for.

A DE10 kit boots its MENU from its image, so the nightly can test a new MENU
package only on an image that holds it. ``run`` is one pass, meant for a daily
timer on Powerboat:

1. Read the farm's record of de10-nano/fes.menu. Stop unless it waits for an
   image, has waited for the same package for some hours, and no nightly runs.
2. Build the image from the commit of the kits' baseline, with that package.
3. Check the image offline. It must keep the kernel and the boot ABI: a change
   of those needs a new card, which is not this job's work.
4. Install it on the kits listed in ``ROOT/kits``, one at a time, and make it the
   shared baseline. If one kit fails, every kit goes back to the old image.

No kit is touched while ``ROOT/kits`` is empty. A kit that differs from the shared
baseline is not restarted. A package that failed on a kit is not tried again.
Before an update may delete a kit's previous image, Powerboat has a checked copy.

``run --build-only`` stops after step 3. ``check`` only reads.

The kit probe, the preflight, the smoke test and the baseline tool are the ones in
``~/lander-hilq`` on Powerboat. While a pass fails, one GitHub issue says so.
"""

from __future__ import annotations

import argparse
import contextlib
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
import tarfile
import tempfile
import time
import tomllib

import kit_hold


HOME = kit_hold.HOME
ROOT = Path(os.environ.get("DE10_IMAGE_UPDATE_DIR") or HOME / "fes-hil/de10-image-update")
LANDER = HOME / "lander-hilq"
CURRENT = LANDER / "current.json"
BASELINES = HOME / "fes-hil/baselines"
RECORD = BASELINES / "current-restore.json"
PROMOTER_LOCK = HOME / "fes-hil/hilq-state/baseline-promote.lock"
SHARED_HOST_LOCK = HOME / "fes-hil/locks/lander-sharedhost.lock"
BUILD_LOCK = HOME / "fes-hil/locks/fes-image-build.lock"
FARM = "fes-build-3090"
REPO = "fes-system/fes"
OWNER = "de10-image-update"
WORK_OWNER = f"owner: {OWNER} (scripts/powerboat/de10_image_update.py)"
ISSUE_TITLE = "DE10 test kits: the image update is failing"
KITS = {"A": {"target": "dev", "video": "/dev/v4l/by-id/fes-shadowcast-hil"},
        "B": {"target": "kit2", "video": "/dev/v4l/by-id/fes-4kpro-hil"}}
SELECTION = "/usr/share/mister-runtime/selections/fes-menu.package.toml"
PACKAGES = "/usr/share/mister-runtime/core-packages"
KIT_RELEASES = "/media/fat/fogcast/releases"
STABLE_HOURS = 12
QUEUE_SECONDS = 4 * 3600
UPDATE_SECONDS = 1800
SETTLE_SECONDS = 900
STEADY_SECONDS = 60
POLL_SECONDS = 10
MIN_FREE_BYTES = 30 << 30
STALE_DAYS = 7
KEEP_DAYS = 30
SHA256_RE = re.compile(r"[0-9a-f]{64}")
COMMIT_RE = re.compile(r"[0-9a-f]{40}")
PREPARED_RE = re.compile(r"(/[A-Za-z0-9._-]+)+/candidates/[0-9a-f]{64}/prepared\.json")
ERRORS = (OSError, ValueError, KeyError, TypeError, subprocess.SubprocessError, tarfile.TarError)

# A nightly holds the store's lock from start to end.
FARM_PROBE = r"""
import fcntl, json, os, time
store = os.path.expanduser("~/.local/share/fes-qualification/store")
with open(store + "/lock") as lock:
    try:
        fcntl.flock(lock, fcntl.LOCK_SH | fcntl.LOCK_NB)
        busy = False
    except BlockingIOError:
        busy = True
cell = json.load(open(store + "/state.json"))["cells"].get("de10-nano/fes.menu")
requests = []
for entry in os.scandir(store + "/requests"):
    try:
        value = json.load(open(entry.path))
        request = value.get("request", value)
        if (request["board"], request["core"]) == ("de10-nano", "fes.menu"):
            requests.append({"at": entry.stat().st_mtime, "package": request["package_id"], "build": request["build"],
                             "inputs": request["inputs"],
                             "prepared": value.get("locations", {}).get("FES_NIGHTLY_PREPARED")})
    except (AttributeError, KeyError, OSError, ValueError):
        pass
print(json.dumps({"now": time.time(), "busy": busy, "cell": cell, "requests": requests}))
"""


class Failed(Exception):
    """Why this pass stops."""


class NotNow(Exception):
    """Nothing to do, or not yet. That is not a failure."""


def now() -> str:
    return datetime.datetime.now().astimezone().isoformat(timespec="seconds")


def log(text: str) -> None:
    print(f"{now()} {text}", flush=True)


def read_json(path: Path) -> dict:
    return json.loads(path.read_text())


def write_json(path: Path, value: dict) -> None:
    temp = path.with_name(f".{path.name}.tmp-{os.getpid()}")
    temp.write_text(json.dumps(value, indent=2, sort_keys=True) + "\n")
    os.replace(temp, path)


def sha256(path: Path) -> str:
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def sbin_path() -> str:
    return f"/usr/sbin:/sbin:{os.environ.get('PATH', '')}"


def call(words: list, *, output: Path | None = None, timeout: float = 60, **options) -> str:
    """Run a command and return what it printed. With ``output``, that goes to a file instead."""
    words = [str(word) for word in words]
    if output is None:
        return subprocess.run(words, check=True, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, text=True,
                              timeout=timeout, **options).stdout
    with output.open("a") as stream:
        code = subprocess.run(words, stdin=subprocess.DEVNULL, stdout=stream, stderr=subprocess.STDOUT,
                              timeout=timeout, **options).returncode
    if code:
        raise Failed(f"{Path(words[0]).name} {words[1] if len(words) > 1 else ''} failed; see {output}")
    return ""


def git(*words: str) -> str:
    return call(["git", "-C", ROOT / "fes", *words], timeout=900).strip()


# What the farm waits for.

def read_farm() -> dict:
    return json.loads(subprocess.run(["ssh", "-o", "BatchMode=yes", FARM, "python3", "-"], input=FARM_PROBE, check=True,
                                     text=True, stdout=subprocess.PIPE, timeout=120).stdout)


def wanted(farm: dict) -> dict:
    """The package that the nightly cannot test before the kits have an image with it."""
    pending = (farm["cell"] or {}).get("pending") or {}
    if not pending.get("needs_image"):
        raise NotNow("the nightly does not wait for a DE10 image")
    build = (pending.get("base") or {}).get("build")
    mine = [item for item in farm["requests"]
            if item["prepared"] and (item["build"], item["inputs"]) == (build, pending.get("inputs"))]
    if not mine:
        raise Failed("the nightly waits for a DE10 image, but the farm has no kit request for that MENU")
    newest = max(mine, key=lambda item: item["at"])
    package = newest["package"]
    if not SHA256_RE.fullmatch(package) or not PREPARED_RE.fullmatch(newest["prepared"]):
        raise Failed("the farm's kit request is malformed")
    other = max((item["at"] for item in farm["requests"] if item["package"] != package), default=0)
    since = min((item["at"] for item in farm["requests"] if item["package"] == package and item["at"] > other),
                default=farm["now"])
    # Each nightly writes the request file anew, so its time alone would restart the wait every night.
    seen = ROOT / "wanted.json"
    first = read_json(seen) if seen.is_file() else {}
    if first.get("package") == package and first["since"] > other:
        since = min(since, first["since"])
    return {"package": package, "prepared": newest["prepared"], "since": since}


def remember(want: dict) -> None:
    write_json(ROOT / "wanted.json", {name: want[name] for name in ("package", "since")})


def ready(farm: dict, current: dict, stable_hours: float) -> dict:
    """The wanted package, once it is worth an image."""
    want = wanted(farm)
    package = want["package"]
    if menu_of(baseline_image(current)) == package:
        raise NotNow(f"the baseline image already has MENU {package[:12]}; the next nightly tests it")
    failed = ROOT / "failed-package"
    if failed.is_file() and failed.read_text().strip() == package:
        raise Failed(f"MENU {package[:12]} has already failed on a kit; waiting for a newer one")
    if farm["busy"]:
        raise NotNow("a nightly is running")
    hours = (farm["now"] - want["since"]) / 3600
    if hours < stable_hours:
        raise NotNow(f"MENU {package[:12]} is wanted for {hours:.1f} h; waiting until it is {stable_hours:g} h")
    return want


# Images.

def in_image(image: Path, path: str) -> bytes:
    """A file of an ext4 image. debugfs reports a missing file only in its text, so an empty one is an error."""
    data = subprocess.run(["debugfs", "-R", f"cat {path}", str(image)], check=True, stdin=subprocess.DEVNULL,
                          stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=120,
                          env={**os.environ, "PATH": sbin_path()}).stdout
    if not data:
        raise Failed(f"{image} has no {path}")
    return data


def menu_of(image: Path) -> str:
    return tomllib.loads(in_image(image, SELECTION).decode())["package_id"]


def baseline_image(current: dict) -> Path:
    return Path(current["image_rootfs"])


def baseline_build(current: dict) -> Path:
    """The folder of the build that the kits' present software came from."""
    build = Path(current["built_image_release"]).parents[6]
    if read_json(build / "ks/receipt.json")["bundle"]["id"] != current["kit_sw"]:
        raise Failed(f"{build} did not build the kits' software {current['kit_sw'][:12]}")
    return build


def same_boot(release: Path, current: dict) -> None:
    """An image update cannot replace the kernel or the bootstrap on a card."""
    new, old = read_json(release / "release.json"), read_json(baseline_image(current).with_name("release.json"))
    for field in ("board", "boot_abi", "kernel_sha256"):
        if new[field] != old[field]:
            raise Failed(f"the image needs another {field} than the kits have: that is a card job, not an image update")


def accepted(base: dict, current: dict) -> None:
    """Refuse an image that the kits' present software does not run on."""
    spec = importlib.util.spec_from_file_location("kit_software_assembly", ROOT / "fes/image/scripts/kit-software.py")
    assembly = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(assembly)
    software = read_json(baseline_build(current) / "ks/receipt.json")["bundle"]["manifest"]
    missing = assembly.unmet(software["interfaces"], base["requires"])
    missing += [name for name, version in base["interfaces"].items() if software["interfaces"].get(name) != version]
    missing += [name for name in ("board", "architecture", "base_contract") if software[name] != base[name]]
    if missing:
        raise Failed(f"the kits' software {current['kit_sw'][:12]} does not accept the image: {', '.join(missing)}")


def fetch_package(want: dict, work: Path) -> Path:
    """The farm's sealed MENU package, unpacked and checked against its receipt."""
    menu, source = work / "menu", os.path.dirname(want["prepared"])
    menu.mkdir()
    for name in ("prepared.json", "core.fcore", "fes-menu.package-selection.toml"):
        call(["scp", "-q", "-o", "BatchMode=yes", f"{FARM}:{source}/{name}", menu / name], timeout=600)
    receipt = read_json(menu / "prepared.json")
    selection = menu / "fes-menu.package-selection.toml"
    package = want["package"]
    if (receipt["package_id"] != package or tomllib.loads(selection.read_text())["package_id"] != package
            or sha256(menu / "core.fcore") != receipt["archive"]["sha256"]
            or sha256(selection) != receipt["selection"]["sha256"]):
        raise Failed("the farm's MENU package differs from its receipt")
    folder = menu / package
    folder.mkdir()
    with tarfile.open(menu / "core.fcore") as archive:
        members = archive.getmembers()
        names = [member.name for member in members]
        if (len(set(names)) != len(names) or not all(member.isreg() for member in members)
                or not {"manifest.toml", "core.rbf"} <= set(names) <= {"manifest.toml", "core.rbf", "rom-map.json"}):
            raise Failed("the farm's MENU package has unexpected files")
        for member in members:
            (folder / member.name).write_bytes(archive.extractfile(member).read())
            (folder / member.name).chmod(0o444)
    folder.chmod(0o555)  # the image build takes only a sealed package
    return folder


def build(want: dict, current: dict, work: Path, logs: Path) -> Path:
    """Build the release of the baseline commit with the wanted MENU. Returns its folder."""
    commit, package = current["runtime_revision"], want["package"]
    if not COMMIT_RE.fullmatch(commit):
        raise Failed("the baseline names no commit")
    donor = baseline_build(current)
    same_boot(Path(current["built_image_release"]), current)
    folder = fetch_package(want, work)
    source = work / "fes"
    git("worktree", "add", "--quiet", "--detach", str(source), commit)
    # The baseline build has fetched the same locked inputs. The build checks them again.
    for name in ("out/work/boot-media", "image/build/cache/target-image"):
        for item in (donor / "wt" / name).iterdir():
            if item.name not in ("native", "dl"):
                (source / name).mkdir(parents=True, exist_ok=True)
                call(["cp", "-a", "--reflink=auto", item, source / name], timeout=900)
    (work / "tmp").mkdir()
    env = {name: value for name, value in os.environ.items()
           if not name.startswith(("GPU_", "GIT_")) and name not in ("IMAGE_PASSES", "REPO", "FES_REQUIRE_ALL_CORES")}
    env.update(PATH=sbin_path(), TMPDIR=str(work / "tmp"), FES_SKIP_OPTIONAL_CORES="1", GIT_TERMINAL_PROMPT="0",
               PYTHONUNBUFFERED="1")
    old, parts = work / "baseline-parts", work / "parts"

    def step(name: str, *words, timeout: float = 3600) -> None:
        log(name)
        call(list(words), output=logs / f"{name}.log", timeout=timeout, cwd=source, env=env)

    tool = [sys.executable, "scripts/image_artifacts.py"]
    step("export", *tool, "export", "--image-output", donor / "wt/out/native-integration-dev", "--output", old)
    step("pack", *tool, "pack", "--bin-dir", old / "bin", "--menu-package", folder,
         "--menu-selection", work / "menu/fes-menu.package-selection.toml", "--fogcast-revision", commit,
         "--runtime-revision", commit, "--notice", old / "licenses/kit-software-notices.txt", "--output", parts)
    with BUILD_LOCK.open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        step("image", "make", "image", f"IMAGE_ARTIFACTS={parts}", timeout=3 * 3600)
        step("host", "make", "host")
        step("verify", "make", "verify", f"IMAGE_ARTIFACTS={parts}", timeout=3 * 3600)
        step("release", "make", "release", f"RELEASE_VERSION=0.2.0-menu-{package[:8]}-{commit[:8]}")
    built = list((source / "out/native-integration-dev/appliance/releases").glob("*/*/release.json"))
    if len(built) != 1:
        raise Failed("the build left no single release")
    return built[0].parent


def check_release(release: Path, want: dict, current: dict, folder: Path, work: Path, logs: Path) -> dict:
    """Read the finished image back and compare it with what was asked for. Returns its software contract."""
    manifest, image = read_json(release / "release.json"), release / "rootfs.img"
    commit, package = current["runtime_revision"], want["package"]
    if sha256(image) != manifest["image_sha256"]:
        raise Failed("the image differs from its manifest")
    if any(manifest[name] != commit for name in ("fes_revision", "fogcast_revision", "runtime_revision")):
        raise Failed("the image was not built from the baseline commit")
    same_boot(release, current)
    if menu_of(image) != package:
        raise Failed(f"the image does not start MENU {package[:12]}")
    for name in ("manifest.toml", "core.rbf"):
        if in_image(image, f"{PACKAGES}/{package}/{name}") != (folder / name).read_bytes():
            raise Failed(f"the image holds another {name} than the farm's MENU package")
    base = json.loads(in_image(image, "/etc/fes/software-base.json"))
    accepted(base, current)
    tree = work / "rootfs"
    tree.mkdir()
    # debugfs cannot set the owners of the files, and says so for each one.
    subprocess.run(["debugfs", "-R", f'rdump / "{tree}"', str(image)], check=True, stdin=subprocess.DEVNULL,
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=600,
                   env={**os.environ, "PATH": sbin_path()})
    if (tree / f"{PACKAGES}/{package}/core.rbf".lstrip("/")).read_bytes() != (folder / "core.rbf").read_bytes():
        raise Failed("the image could not be unpacked for the secret scan")
    call(["sh", work / "fes/image/scripts/scan-target-image-secrets.sh", tree], output=logs / "secrets.log", timeout=900)
    return base


def make_release(want: dict, current: dict, stamp: str) -> Path:
    """A checked release with the wanted MENU for the kits' present image."""
    package = want["package"]
    kept = ROOT / "releases" / f"{package[:12]}-on-{current['image_good'][:12]}"
    if (kept / "job.json").is_file():
        return kept
    if shutil.disk_usage(ROOT).free < MIN_FREE_BYTES:
        raise Failed("less than 30 GB is free for the build")
    work, logs = ROOT / "work", ROOT / "runs" / f"{stamp}-build-{package[:8]}"
    drop_work(work)
    work.mkdir()
    (work / "OWNER").write_text(f"{WORK_OWNER}\npurpose: one image build, logs in {logs}\n"
                                f"created: {now()[:10]}\nwhen: the pass that made it, or the next one, deletes it\n")
    logs.mkdir(parents=True)
    log(f"building MENU {package[:12]} on main {current['runtime_revision'][:12]}; logs in {logs}")
    try:
        release = build(want, current, work, logs)
        base = check_release(release, want, current, work / "menu" / package, work, logs)
        partial = ROOT / "releases" / f".{kept.name}"
        shutil.rmtree(partial, ignore_errors=True)
        partial.mkdir()
        for name in ("rootfs.img", "release.json", "evidence.json"):
            shutil.copy2(release / name, partial / name)
        write_json(partial / "job.json", {
            "package": package, "commit": current["runtime_revision"], "replaces": current["image_good"],
            "image": read_json(release / "release.json")["image_sha256"], "base": base, "built_at": now(),
            "logs": str(logs)})
        partial.rename(kept)
    finally:
        drop_work(work)
    return kept


def drop_work(work: Path) -> None:
    """Delete this job's own build tree. Some of its folders are read-only. The caller holds the job's lock."""
    if work.exists():
        owner = work / "OWNER"
        if work.is_symlink() or not owner.is_file() or owner.read_text().splitlines()[:1] != [WORK_OWNER]:
            raise Failed(f"{work} is not this job's own folder; nothing was deleted")
        call(["chmod", "-R", "u+w", work], timeout=600)
        for path in work.iterdir():  # OWNER goes last, so that an interrupted deletion can be finished
            if path.is_dir() and not path.is_symlink():
                shutil.rmtree(path)
            elif path != owner:
                path.unlink()
        shutil.rmtree(work)
    git("worktree", "prune")


# The kits.

class Kit:
    """One DE10 kit, as the client programs of the baseline build see it."""

    def __init__(self, name: str, current: dict, run_dir: Path) -> None:
        self.name, self.current, self.out = name, current, run_dir / name
        self.target, self.bin = KITS[name]["target"], baseline_build(current) / "bin"
        self.software = current["kit_sw"]
        self.ledger = kit_hold.KITS[name]["status"]
        self.out.mkdir(parents=True, exist_ok=True)

    def say(self, text: str) -> None:
        log(f"kit {self.name}: {text}")

    def note(self, state: str, text: str) -> None:
        with self.ledger.open("a") as ledger:
            ledger.write(f"\n## {now()} KIT {self.name} {state} — {OWNER}: {text}\n")
            ledger.flush()
            os.fsync(ledger.fileno())

    def status(self, program: str) -> dict:
        """What fes-update or fs says about the kit; empty when the kit does not answer."""
        try:
            text = call([self.bin / program, "--target", self.target, "--action", "status"], timeout=75,
                        stderr=subprocess.DEVNULL)
            return json.loads(text[text.index("{"):])
        except ERRORS:
            return {}

    def on_image(self, image: str) -> bool:
        state = self.status("fes-update")
        return (state.get("image_sha256") == state.get("good") == image
                and not any(state.get(name) for name in ("trial", "pending", "trial_image", "corrupt")))

    def on_software(self) -> bool:
        state = self.status("fs")
        if (state.get("storage_error") or state.get("pending")
                or not state.get("active_bundle") == state.get("selected") == self.software):
            return False
        try:
            target = json.loads(call(["curl", "--noproxy", "*", "-s", "-m", "5",
                                      "http://127.0.0.1:8787/api/v1/health"], timeout=10))["target"]
            return bool(target["reachable"] and target["ready"])
        except ERRORS:
            return False

    def boot_settings(self) -> str:
        return call([LANDER / "kits/kssh", self.name, "cat /media/fat/linux/u-boot.txt; "
                     "grep -o 'usb-storage.quirks=[^ ]*' /proc/cmdline || true"], timeout=40)

    def preflight(self, label: str) -> bool:
        """The kit queue's own check that the kit is idle and as the shared baseline says."""
        output = self.out / f"{label}.log"
        try:
            call([LANDER / "kits/snap.sh", self.name, label, self.out, self.bin / "fs"], output=output, timeout=120)
            call([sys.executable, LANDER / "hil_preflight.py", CURRENT, self.out / f"{label}-kit.txt",
                  self.out / f"{label}-sw.txt", self.name, self.current["launcher_by_kit"][self.name],
                  self.current["fat_idle"], self.out / f"{label}-observed.json"], output=output, timeout=60)
        except (Failed, *ERRORS):
            return False
        return True

    def smoke(self, label: str) -> bool:
        env = {**os.environ, "C_KIT": self.name, "C_TARGET": self.target, "C_VID": KITS[self.name]["video"],
               "C_HEAD": self.current["host_commit"], "C_BUNDLE": self.software, "C_OUT": str(self.out / label),
               "PATH": sbin_path()}
        for name in ("C_API", "C_GAME"):
            env.pop(name, None)
        try:
            call([sys.executable, LANDER / "hilsmoke.py"], output=self.out / f"{label}.log", timeout=1200, env=env)
        except (Failed, *ERRORS):
            return False
        return True

    def works(self, image: str, label: str) -> bool:
        """The kit runs this image and its software, stays so, and passes the smoke test."""
        if not wait(lambda: self.on_image(image), SETTLE_SECONDS) or not wait(self.on_software, SETTLE_SECONDS):
            return False
        time.sleep(STEADY_SECONDS)  # a smoke test right after a restart once failed for no other reason
        return wait(self.on_software, SETTLE_SECONDS) and self.smoke(label)

    def update(self, release: Path, job: dict) -> None:
        """Move the kit to the new image. fes-update checks the trial and confirms it."""
        old, new = job["replaces"], job["image"]
        before, settings = self.status("fes-update"), self.boot_settings()
        self.say(f"updating from {old[:12]} to {new[:12]}")
        call([self.bin / "fes-update", "--target", self.target, "--action", "update", "--release", release],
             output=self.out / "update.log", timeout=UPDATE_SECONDS)
        if not wait(lambda: self.on_image(new), SETTLE_SECONDS):
            raise Failed(f"kit {self.name} did not settle on the new image; see {self.out}")
        state = self.status("fes-update")
        if state.get("previous") != old or state.get("boot_id") == before.get("boot_id"):
            raise Failed(f"kit {self.name} has no way back to {old[:12]} after the update")
        if not self.works(new, "smoke"):
            raise Failed(f"kit {self.name} failed its smoke test on the new image; see {self.out}")
        if self.boot_settings() != settings:
            raise Failed(f"the boot settings of kit {self.name} changed")
        self.say("passed")

    def go_back(self, job: dict) -> bool:
        """Whether the kit runs the old image again and matches the baseline.

        A kit that does not answer is left to its own watchdog.
        """
        old, new = job["replaces"], job["image"]
        if not wait(lambda: self.on_image(old) or self.on_image(new), SETTLE_SECONDS):
            self.say("does not answer with a settled image")
            return False
        deadline = time.monotonic() + UPDATE_SECONDS
        while self.on_image(new):
            if time.monotonic() > deadline:
                self.say("stayed on the new image")
                return False
            result = subprocess.run([str(self.bin / "fes-update"), "--target", self.target, "--action", "rollback"],
                                    stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=UPDATE_SECONDS)
            with (self.out / "rollback.log").open("a") as output:
                output.write(f"{now()} exit {result.returncode}\n{result.stdout}{result.stderr}")
            if result.returncode and "BUSY" not in result.stderr:
                self.say("refused the way back")
                return False
            if result.returncode:
                time.sleep(3 * POLL_SECONDS)
        return self.works(old, "restore-smoke") and self.preflight("restored")


def wait(condition, seconds: float) -> bool:
    deadline = time.monotonic() + seconds
    while True:
        if condition():
            return True
        if time.monotonic() > deadline:
            return False
        time.sleep(POLL_SECONDS)


def lock_all(paths) -> list | None:
    """Lock every file, or none. Two names of kit B's locks are one file, which a second flock would refuse."""
    paths = list(dict.fromkeys(os.path.realpath(path) for path in paths))
    held = kit_hold.held_lock_ids()
    # Look first: a lock that is taken and dropped again could make another job's claim fail.
    if any(kit_hold.lock_held(Path(path), held) for path in paths):
        return None
    taken = []
    for path in paths:
        stream = open(path, "a")
        taken.append(stream)
        try:
            fcntl.flock(stream, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            for stream in taken:
                stream.close()
            return None
    return taken


@contextlib.contextmanager
def claim(names: list[str]):
    """Hold the baseline tool, the shared host and all kits, once all of them are free. Interrupts no job.

    Yields the baseline tool's lock, which that tool takes itself when the baseline moves.
    """
    paths = [PROMOTER_LOCK, SHARED_HOST_LOCK, *(path for name in names for path in kit_hold.KITS[name]["locks"])]

    def free() -> bool:
        last = [(kit_hold.headings(kit_hold.KITS[name]["status"]) or [""])[-1] for name in names]
        return all(kit_hold.heading_state(line) == "FREE" for line in last)

    deadline = time.monotonic() + QUEUE_SECONDS
    while True:
        locks = lock_all(paths) if free() else None
        if locks and free():
            break
        for stream in locks or []:
            stream.close()
        if time.monotonic() > deadline:
            raise NotNow(f"kits {', '.join(names)} were not free together in {QUEUE_SECONDS // 3600} hours")
        time.sleep(2 * POLL_SECONDS)
    try:
        yield locks[0]
    finally:
        for stream in locks:
            stream.close()


def keep_image(image: str, rootfs: Path, manifest: Path, why: str) -> Path:
    """A checked copy of an image in the baselines folder, where the baseline tool looks for it."""
    kept = BASELINES / f"image-{image[:8]}"
    if not kept.exists():
        partial = BASELINES / f".image-{image[:8]}.{OWNER}"
        shutil.rmtree(partial, ignore_errors=True)
        partial.mkdir()
        shutil.copyfile(rootfs, partial / "rootfs.img")
        shutil.copyfile(manifest, partial / "release.json")
        for name in ("rootfs.img", "release.json"):
            (partial / name).chmod(0o444)
        (partial / "OWNER").write_text(
            f"{WORK_OWNER}\npurpose: {why}\n"
            f"created: {now()[:10]}\nwhen: {OWNER} deletes it once no baseline record and no kit names it\n")
        partial.rename(kept)
    if sha256(kept / "rootfs.img") != image or read_json(kept / "release.json")["image_sha256"] != image:
        raise Failed(f"{kept} is not image {image[:12]}")
    return kept


def save_previous(kit: Kit) -> None:
    """Copy the image that the update may delete from the card, unless Powerboat has it."""
    image = kit.status("fes-update").get("previous")
    if not image:
        return
    if not SHA256_RE.fullmatch(image):
        raise Failed(f"kit {kit.name} names no valid previous image")
    if (BASELINES / f"image-{image[:8]}").exists():
        keep_image(image, Path(), Path(), "")
        return
    kit.say(f"copying its previous image {image[:12]} to Powerboat")
    with tempfile.TemporaryDirectory(dir=ROOT) as folder:
        for name, path in (("rootfs.img", f"images/{image}.img"), ("release.json", f"manifests/{image}.json")):
            with (Path(folder) / name).open("wb") as stream:
                subprocess.run([str(LANDER / "kits/kssh"), kit.name, f"cat {KIT_RELEASES}/{path}"], check=True,
                               stdin=subprocess.DEVNULL, stdout=stream, timeout=600)
        if sha256(Path(folder) / "rootfs.img") != image:
            raise Failed(f"the copy of image {image[:12]} from kit {kit.name} is damaged")
        keep_image(image, Path(folder) / "rootfs.img", Path(folder) / "release.json",
                   f"copy of DE10 image {image[:12]}, the previous image of kit {kit.name} before an update deleted it")


def install(release: Path, names: list[str], want: dict, stamp: str) -> None:
    """Put a checked release on all kits and make it the shared baseline, or change nothing in the end."""
    job, run_dir = read_json(release / "job.json"), ROOT / "runs" / f"{stamp}-install-{want['package'][:8]}"
    with claim(names) as promoter:
        # The baseline may have moved while the image was built and the kits were busy.
        current = read_json(CURRENT)
        if current["image_good"] != job["replaces"]:
            raise NotNow("the kits got another image meanwhile")
        if sorted(current["kit_sw_by_kit"]) != sorted(names):
            raise Failed(f"the shared baseline covers kits {', '.join(sorted(current['kit_sw_by_kit']))}; "
                         f"{ROOT / 'kits'} must list all of them")
        if any(current["kit_sw_by_kit"][name] != [current["kit_sw"]] for name in names):
            raise Failed("the kits do not all have the baseline's software")
        if sha256(release / "rootfs.img") != job["image"]:
            raise Failed(f"{release} is damaged")
        same_boot(release, current)
        accepted(job["base"], current)
        kits = [Kit(name, current, run_dir) for name in names]
        for kit in kits:
            if not (kit.preflight("before") and kit.on_image(job["replaces"]) and kit.on_software()):
                raise Failed(f"kit {kit.name} differs from the shared baseline, so nothing was changed; see {kit.out}")
        for kit in kits:
            save_previous(kit)
        keep_image(job["image"], release / "rootfs.img", release / "release.json",
                   f"baseline image of the DE10 kits with MENU {job['package'][:12]}")
        touched, tested = [], False
        try:
            for kit in kits:
                touched.append(kit)
                kit.note("IN USE", f"image update {job['replaces'][:8]} to {job['image'][:8]} (MENU {job['package'][:8]}), "
                                   f"software {current['kit_sw'][:8]}. Way back: {job['replaces'][:8]}. Workdir {kit.out}")
                kit.update(release, job)
            tested = True
            move_baseline(job, kits, current, promoter, run_dir)
        except (Failed, *ERRORS) as error:
            if not tested:  # a busy baseline tool says nothing about the package
                (ROOT / "failed-package").write_text(job["package"] + "\n")
            stuck = go_back(touched, job)
            raise Failed(f"{error}. " + (f"Kit {', '.join(stuck)} needs a recovery" if stuck
                                         else "Every kit is back on the old image")) from error
        stuck = []
        for kit in kits:
            if kit.preflight("after"):
                kit.note("FREE", f"image {job['image'][:8]} is the baseline (previous {job['replaces'][:8]}), "
                                 f"software {current['kit_sw'][:8]}; evidence {kit.out}")
            else:
                kit.note("RESTORE_INCOMPLETE", f"does not match the new baseline {job['image'][:8]}; see {kit.out}")
                stuck.append(kit.name)
        if stuck:
            raise Failed(f"kit {', '.join(stuck)} does not match the new baseline; see {run_dir}")
    log(f"MENU {job['package'][:12]} is in the baseline image {job['image'][:12]}")


def go_back(kits: list[Kit], job: dict) -> list[str]:
    """Return every kit to the old image. Gives the names of those that did not get there."""
    stuck = []
    for kit in reversed(kits):
        kit.say(f"going back to {job['replaces'][:12]}")
        try:
            back = kit.go_back(job)
        except (Failed, *ERRORS) as error:
            kit.say(str(error))
            back = False
        if back:
            kit.note("FREE", f"image {job['image'][:8]} taken back, baseline {job['replaces'][:8]} verified; "
                             f"evidence {kit.out}")
        else:
            kit.note("RESTORE_INCOMPLETE", f"image {job['image'][:8]} failed and the way back to "
                                           f"{job['replaces'][:8]} is not verified; see {kit.out}")
            stuck.append(kit.name)
    return stuck


def move_baseline(job: dict, kits: list[Kit], current: dict, promoter, run_dir: Path) -> None:
    """Write the kits' restore record and let the baseline tool adopt it.

    The tool takes its own lock, so this gives it up here. The locks of the kits
    and of the shared host stay, and those stop a promotion.
    """
    if read_json(CURRENT) != current:
        raise Failed("the shared baseline changed during the update")
    backup = None
    if RECORD.exists():
        backup = RECORD.with_name(f"{RECORD.name}.before-{OWNER}-{datetime.datetime.now():%Y%m%dT%H%M%S}")
        shutil.copy2(RECORD, backup)
    record = {
        "image_good": job["image"], "image_previous": job["replaces"], "kit_sw": current["kit_sw"],
        "kit_sw_previous": current["kit_sw_previous"], "kit_sw_by_kit": current["kit_sw_by_kit"],
        "launcher_by_kit": current["launcher_by_kit"], "host_commit": current["runtime_revision"],
        "promoted_at": datetime.datetime.now().astimezone().isoformat(), "promoted_kits": [kit.name for kit in kits],
        "evidence": {kit.name: str(kit.out) for kit in kits},
        "boot_id": {kit.name: kit.status("fes-update").get("boot_id") for kit in kits},
        "source": f"{OWNER}: MENU {job['package'][:12]} on fes {job['commit'][:12]}, smoke PASS on each kit",
        "previous_manifest": str(backup) if backup else None,
    }
    tool = [sys.executable, LANDER / "baseline.py", "sync-restore"]
    write_json(RECORD, record)
    promoter.close()
    try:
        planned = json.loads(call([*tool, "--dry-run"], timeout=300))
        extra = {name for name in {*planned, *current} if planned.get(name) != current.get(name)} - {
            "image_good", "image_previous", "image_rootfs", "promoted_at", "promoted_kits", "promoted_evidence",
            "restore_manifest", "restore_source"}
        if planned["image_good"] != job["image"] or extra:
            raise Failed(f"the baseline tool would change more than the image: {', '.join(sorted(extra))}")

        def adopted() -> bool:  # the tool refuses while a tick of the kit queue runs
            with contextlib.suppress(Failed, subprocess.SubprocessError):
                call(tool, output=run_dir / "sync-restore.log", timeout=300)
            return read_json(CURRENT)["image_good"] == job["image"]

        if not wait(adopted, 300):
            raise Failed(f"the baseline tool did not adopt the image; see {run_dir / 'sync-restore.log'}")
    except (Failed, *ERRORS):
        if read_json(CURRENT)["image_good"] != job["image"]:
            if backup:
                shutil.copy2(backup, RECORD)
            else:
                RECORD.unlink()
            raise


# The pass that a timer starts.

def listed_kits() -> list[str]:
    path = ROOT / "kits"
    lines = path.read_text().splitlines() if path.exists() else []
    names = [name for name in (line.split("#")[0].strip().upper() for line in lines) if name]
    unknown = [name for name in names if name not in KITS]
    if unknown or len(set(names)) != len(names):
        raise Failed(f"{path} must name each DE10 kit at most once: {', '.join(KITS)}")
    return names


def prune(current: dict) -> None:
    """Delete this job's own releases, images, record copies and run logs that nothing names any more."""
    limit = time.time() - KEEP_DAYS * 86400
    for path in BASELINES.glob(f"{RECORD.name}.before-{OWNER}-*"):
        if path.stat().st_mtime < limit:
            path.unlink()
    for path in (ROOT / "releases").iterdir():
        if path.name.startswith(".") or not path.name.endswith(f"-on-{current['image_good'][:12]}"):
            log(f"deleting release {path.name}: it is for an image that the kits no longer have")
            shutil.rmtree(path)
    named = "".join(path.read_text(errors="replace") for path in (
        *BASELINES.glob("current-restore*"), *LANDER.glob("current.json*"), *(ROOT / "releases").glob("*/job.json"),
        *(info["status"] for name, info in kit_hold.KITS.items() if name in KITS)) if path.is_file())
    for path in BASELINES.glob("image-*"):
        owner = path / "OWNER"
        if (owner.is_file() and owner.read_text().startswith(f"owner: {OWNER} ") and owner.stat().st_mtime < limit
                and read_json(path / "release.json")["image_sha256"] not in named):
            log(f"deleting {path}: no record names it")
            shutil.rmtree(path)
    for path in (ROOT / "runs").iterdir():
        if path.stat().st_mtime < limit and str(path) not in named:
            shutil.rmtree(path)


def one_pass(build_only: bool, stable_hours: float) -> None:
    current, farm = read_json(CURRENT), read_farm()
    remember(wanted(farm))
    want = ready(farm, current, stable_hours)
    names = listed_kits()
    git("fetch", "--quiet", "origin", "main")
    git("checkout", "--quiet", "--detach", current["runtime_revision"])
    stamp = datetime.datetime.now().strftime("%Y%m%dT%H%M%S")
    release = make_release(want, current, stamp)
    log(f"release {release} is ready")
    if build_only:
        return
    if not names:
        log(f"{ROOT / 'kits'} lists no kit; nothing is installed")
        return
    if ready(read_farm(), read_json(CURRENT), stable_hours)["package"] != want["package"]:
        raise NotNow("the nightly wants another MENU now")
    try:
        install(release, names, want, stamp)
    except NotNow:
        if time.time() - want["since"] > STALE_DAYS * 86400:
            raise Failed(f"the nightly has waited more than {STALE_DAYS} days, and the kits were never free together")
        raise


def run(build_only: bool, stable_hours: float) -> int:
    for name in ("releases", "runs"):
        (ROOT / name).mkdir(parents=True, exist_ok=True)
    with (ROOT / "lock").open("a") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            log("another pass is running")
            return 0
        problem = None
        try:
            one_pass(build_only, stable_hours)
            prune(read_json(CURRENT))
        except NotNow as reason:
            log(str(reason))
        except (Failed, *ERRORS) as error:
            problem = str(error) or repr(error)
            log(f"FAIL {problem}")
        if not build_only:
            report(problem)
        return 1 if problem else 0


def check(stable_hours: float) -> int:
    """Say what a pass would do. Reads the farm, the baseline and the listed kits, and changes nothing."""
    current, farm = read_json(CURRENT), read_farm()
    log(f"baseline: image {current['image_good'][:12]} with MENU {menu_of(baseline_image(current))[:12]}, "
        f"software {current['kit_sw'][:12]}, main {current['runtime_revision'][:12]}")
    log(f"farm: {'a nightly is running' if farm['busy'] else 'no nightly is running'}")
    names = listed_kits()
    code = 0
    with tempfile.TemporaryDirectory() as folder:
        for name in names:
            same = Kit(name, current, Path(folder)).preflight("check")
            log(f"kit {name}: {'matches' if same else 'differs from'} the baseline"
                f"; {(kit_hold.headings(kit_hold.KITS[name]['status']) or ['no status'])[-1][:100]}")
            code = code if same else 1
    if not names:
        log(f"{ROOT / 'kits'} lists no kit; a pass would only build")
    try:
        want = ready(farm, current, stable_hours)
        log(f"a pass would build an image with MENU {want['package'][:12]}")
    except NotNow as reason:
        log(f"a pass would stop: {reason}")
    except Failed as reason:
        log(f"FAIL a pass would stop: {reason}")
        code = 1
    return code


def report(problem: str | None) -> None:
    """Open one GitHub issue while passes fail, and close it when one succeeds or has nothing to do."""
    def gh(*words: str) -> str:
        return call(["gh", *words, "--repo", REPO])
    try:
        found = [item["number"] for item in json.loads(gh(
            "issue", "list", "--state", "open", "--search", f'in:title "{ISSUE_TITLE}"', "--json", "number,title"))
            if item["title"] == ISSUE_TITLE]
        if problem and not found:
            gh("issue", "create", "--title", ISSUE_TITLE, "--body",
               "The image update on Powerboat (`scripts/powerboat/de10_image_update.py`) stopped, so the nightly cannot "
               f"test the new DE10 MENU.\n\n- {problem}\n\nIt tries again every day, and closes this issue when a pass "
               "succeeds or has nothing to do.")
        elif not problem:
            for number in found:
                gh("issue", "close", str(number), "--comment", "The update works again, or has nothing to do.")
    except ERRORS as error:
        log(f"could not update the GitHub issue: {error}")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest="command", required=True)
    one = commands.add_parser("run", help="one pass")
    one.add_argument("--build-only", action="store_true", help="build and check the image, touch no kit")
    two = commands.add_parser("check", help="say what a pass would do; changes nothing")
    for command in (one, two):
        command.add_argument("--stable-hours", type=float, default=STABLE_HOURS,
                             help="how long the nightly must have wanted the same MENU (default %(default)s)")
    args = parser.parse_args(argv)
    return check(args.stable_hours) if args.command == "check" else run(args.build_only, args.stable_hours)


if __name__ == "__main__":
    sys.exit(main())
