from __future__ import annotations

from contextlib import redirect_stdout
import fcntl
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time
import unittest
from unittest.mock import patch


ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts/powerboat"))

import de10_image_update as update  # noqa: E402
import kit_hold  # noqa: E402

ACCEPTED = update.accepted  # the tests with fake kits replace it
SOFTWARE, COMMIT = "5" * 64, "c" * 40
OLD_MENU, MENU, OTHER_MENU = "1" * 64, "2" * 64, "3" * 64
OLD_BYTES, NEW_BYTES, OLDER_BYTES = b"old image", b"new image", b"older image"
OLD, NEW, OLDER = (hashlib.sha256(data).hexdigest() for data in (OLD_BYTES, NEW_BYTES, OLDER_BYTES))
BASE = {"board": "de10-nano", "architecture": "armhf", "base_contract": "contract", "interfaces": {"runtime-protocol": "2"},
        "requires": {"menu.fes.api": "1.2"}}
BUNDLE = {**BASE, "interfaces": {"runtime-protocol": "2", "menu.fes.api": "1.4"}}

# Kit X is the file "kit-X.json". Every program appends what it does to "calls".
PROGRAM = f"""#!{sys.executable}
import json, os, sys
from pathlib import Path
root = Path("@ROOT@")
def load(name): return json.loads((root / f"kit-{{name}}.json").read_text())
def save(name, kit): (root / f"kit-{{name}}.json").write_text(json.dumps(kit))
def called(*words):
    with (root / "calls").open("a") as calls: calls.write(" ".join(words) + "\\n")
"""
FES_UPDATE = PROGRAM + """
words = sys.argv[1:]
name = {"dev": "A", "kit2": "B"}[words[words.index("--target") + 1]]
action, kit = words[words.index("--action") + 1], load(name)
if action == "status":
    print("status", json.dumps({**{k: kit[k] for k in ("good", "previous", "boot_id")}, "image_sha256": kit["good"]}))
    sys.exit()
called(action, name)
if action == "update":
    if kit["fail"] == "update": sys.exit("staging failed")
    image = json.load(open(words[words.index("--release") + 1] + "/release.json"))["image_sha256"]
    kit.update(good=image, previous=kit["good"])
else:
    if kit["fail"] == "rollback": sys.exit("refused")
    if kit["fail"] == "busy": sys.exit("BUSY")
    kit.update(good=kit["previous"], previous=kit["good"])
kit["boot_id"] += 1
save(name, kit)
"""
FS = PROGRAM + """
kit = load({"dev": "A", "kit2": "B"}[sys.argv[2]])
print(json.dumps({"active_bundle": kit["software"], "selected": kit["software"]}))
"""
SNAP = PROGRAM + """
name, label, out = sys.argv[1:4]
(Path(out) / f"{label}-kit.txt").write_text(json.dumps(load(name)))
(Path(out) / f"{label}-sw.txt").write_text("")
"""
KSSH = PROGRAM + """
name, command = sys.argv[1:]
if command.startswith("cat /media/fat/fogcast/releases/images/"):
    called("copy", name)
    sys.stdout.write(load(name)["card"])
elif command.startswith("cat /media/fat/fogcast/releases/manifests/"):
    print(json.dumps({"image_sha256": Path(command).stem}))
else:
    print("boot settings")
"""
PREFLIGHT = PROGRAM + """
current, kit = json.load(open(sys.argv[1])), json.load(open(sys.argv[2]))
sys.exit(kit["good"] != current["image_good"] or kit["software"] != current["kit_sw"])
"""
SMOKE = PROGRAM + """
name = os.environ["C_KIT"]
called("smoke", name)
kit = load(name)
sys.exit(kit["fail"] == "smoke" and kit["good"] == "@NEW@")
"""
BASELINE = PROGRAM + """
import fcntl
with (root / "promoter.lock").open("a") as lock:
    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    current = json.loads((root / "lander/current.json").read_text())
    record = json.loads((root / "baselines/current-restore.json").read_text())
    current.update({k: record[k] for k in ("image_good", "image_previous", "promoted_at")})
    current.update(json.loads((root / "extra.json").read_text()))
    if "--dry-run" in sys.argv:
        print(json.dumps(current))
    else:
        called("sync")
        (root / "lander/current.json").write_text(json.dumps(current))
"""
CURL = f"""#!{sys.executable}
print('{{"target": {{"reachable": true, "ready": true}}}}')
"""


class Base(unittest.TestCase):
    def setUp(self) -> None:
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(os.path.realpath(temp.name))
        for name in ("lander/kits", "baselines", "job/releases", "job/runs", "locks", "path", "build/bin", "build/ks"):
            (self.root / name).mkdir(parents=True)
        for path, text in {"build/bin/fes-update": FES_UPDATE, "build/bin/fs": FS, "lander/kits/snap.sh": SNAP,
                           "lander/kits/kssh": KSSH, "lander/hil_preflight.py": PREFLIGHT, "lander/hilsmoke.py": SMOKE,
                           "lander/baseline.py": BASELINE, "path/curl": CURL}.items():
            (self.root / path).write_text(text.replace("@ROOT@", str(self.root)).replace("@NEW@", NEW))
            (self.root / path).chmod(0o755)
        self.write("extra.json", {})
        self.write("build/ks/receipt.json", {"bundle": {"id": SOFTWARE, "manifest": BUNDLE}})
        self.image(OLD, OLD_BYTES)
        self.current = {
            "image_good": OLD, "image_previous": OLDER, "image_rootfs": str(self.root / f"baselines/image-{OLD[:8]}/rootfs.img"),
            "kit_sw": SOFTWARE, "kit_sw_previous": "6" * 64, "kit_sw_by_kit": {"A": [SOFTWARE], "B": [SOFTWARE]},
            "launcher_by_kit": {"A": "la", "B": "lb"}, "fat_idle": "idle", "host_commit": COMMIT,
            "runtime_revision": COMMIT, "promoted_at": "before",
            "built_image_release": str(self.root / "build/wt/out/native-integration-dev/appliance/releases/x/y")}
        self.write("lander/current.json", self.current)
        kits = {}
        for name in "AB":
            self.kit(name)
            (self.root / f"{name}.md").write_text(f"## now KIT {name} FREE — test\n")
            kits[name] = {"status": self.root / f"{name}.md",
                          "locks": (self.root / f"locks/kit{name}", self.root / f"locks/other{name}")}
        # On Powerboat one of kit B's lock paths is a link to another one.
        (self.root / "locks/kitB").touch()
        (self.root / "locks/otherB").symlink_to(self.root / "locks/kitB")
        for item in (
            patch.multiple(update, ROOT=self.root / "job", LANDER=self.root / "lander",
                           CURRENT=self.root / "lander/current.json", BASELINES=self.root / "baselines",
                           RECORD=self.root / "baselines/current-restore.json", PROMOTER_LOCK=self.root / "promoter.lock",
                           SHARED_HOST_LOCK=self.root / "host.lock", BUILD_LOCK=self.root / "build.lock",
                           SETTLE_SECONDS=0.2, STEADY_SECONDS=0, POLL_SECONDS=0.01, QUEUE_SECONDS=0.2,
                           accepted=lambda base, current: None),
            patch.object(kit_hold, "KITS", kits),
            patch.dict(os.environ, {"PATH": f"{self.root / 'path'}:{os.environ['PATH']}"}),
        ):
            item.start()
            self.addCleanup(item.stop)
        self.out = io.StringIO()
        redirect = redirect_stdout(self.out)
        redirect.__enter__()
        self.addCleanup(redirect.__exit__, None, None, None)

    def write(self, path: str, value) -> None:
        (self.root / path).write_text(json.dumps(value))

    def kit(self, name: str, **changes) -> None:
        self.write(f"kit-{name}.json", {"good": OLD, "previous": OLDER, "software": SOFTWARE, "boot_id": 1, "fail": "",
                                        "card": OLDER_BYTES.decode(), **changes})

    def state(self, name: str) -> dict:
        return json.loads((self.root / f"kit-{name}.json").read_text())

    def image(self, image: str, data: bytes) -> Path:
        folder = self.root / f"baselines/image-{image[:8]}"
        folder.mkdir()
        (folder / "rootfs.img").write_bytes(data)
        self.write(f"baselines/image-{image[:8]}/release.json",
                   {"image_sha256": image, "board": "de10-nano", "boot_abi": "v1", "kernel_sha256": "k"})
        return folder

    def calls(self) -> list[str]:
        path = self.root / "calls"
        return path.read_text().splitlines() if path.exists() else []

    def now_current(self) -> dict:
        return json.loads((self.root / "lander/current.json").read_text())


class WantedTest(Base):
    def farm(self, **changes) -> dict:
        now = 1_000_000.0
        request = {"package": MENU, "build": "b", "inputs": "i", "prepared": f"/store/candidates/{'d' * 64}/prepared.json"}
        return {"now": now, "busy": False,
                "cell": {"pending": {"needs_image": True, "base": {"build": "b"}, "inputs": "i"}},
                "requests": [{**request, "at": now - 50 * 3600, "package": OTHER_MENU, "build": "a"},
                             {**request, "at": now - 20 * 3600}, {**request, "at": now - 3600}], **changes}

    def ready(self, farm: dict, menu: str = OLD_MENU) -> dict:
        with patch.object(update, "menu_of", return_value=menu):
            return update.ready(farm, self.current, 12)

    def test_the_wait_counts_from_the_first_request_for_the_package(self) -> None:
        want = self.ready(self.farm())
        self.assertEqual((want["package"], want["since"]), (MENU, 1_000_000.0 - 20 * 3600))

    def test_a_package_that_came_back_starts_a_new_wait(self) -> None:
        farm = self.farm()
        farm["requests"][0]["at"] = farm["now"] - 2 * 3600
        with self.assertRaisesRegex(update.NotNow, "1.0 h"):
            self.ready(farm)

    def test_a_nightly_that_asks_again_does_not_restart_the_wait(self) -> None:
        farm = self.farm()
        farm["requests"] = farm["requests"][2:]
        with self.assertRaisesRegex(update.NotNow, "1.0 h"):
            self.ready(farm)
        update.remember(update.wanted(farm))
        farm["now"] += 24 * 3600
        farm["requests"][0]["at"] += 24 * 3600
        self.assertEqual(self.ready(farm)["since"], 1_000_000.0 - 3600)
        # Another package was wanted in between, so the wait starts again.
        farm["requests"].append({**farm["requests"][0], "package": OTHER_MENU, "at": farm["now"] - 2 * 3600})
        with self.assertRaisesRegex(update.NotNow, "1.0 h"):
            self.ready(farm)

    def test_reasons_to_do_nothing(self) -> None:
        for farm, menu, reason in (
                (self.farm(cell=None), OLD_MENU, "does not wait"),
                (self.farm(cell={"pending": {"needs_image": False}}), OLD_MENU, "does not wait"),
                (self.farm(busy=True), OLD_MENU, "nightly is running"),
                (self.farm(), MENU, "already has")):
            with self.subTest(reason), self.assertRaisesRegex(update.NotNow, reason):
                self.ready(farm, menu)

    def test_a_package_that_failed_is_not_tried_again(self) -> None:
        (self.root / "job/failed-package").write_text(MENU + "\n")
        with self.assertRaisesRegex(update.Failed, "already failed"):
            self.ready(self.farm())

    def test_only_the_request_of_the_pending_build_counts(self) -> None:
        farm = self.farm()
        farm["cell"]["pending"]["inputs"] = "else"
        with self.assertRaisesRegex(update.Failed, "no kit request"):
            self.ready(farm)

    def test_a_path_from_the_farm_must_be_a_candidate(self) -> None:
        farm = self.farm()
        for request in farm["requests"]:
            request["prepared"] = "/store/x; rm -r y/prepared.json"
        with self.assertRaisesRegex(update.Failed, "malformed"):
            self.ready(farm)

    def test_kits_file(self) -> None:
        self.assertEqual(update.listed_kits(), [])
        (self.root / "job/kits").write_text("# none\na  # first\nB\n")
        self.assertEqual(update.listed_kits(), ["A", "B"])
        for text in ("A\nA\n", "J8G\n"):
            (self.root / "job/kits").write_text(text)
            with self.subTest(text), self.assertRaises(update.Failed):
                update.listed_kits()


class LockTest(Base):
    def test_two_names_of_one_lock_file_do_not_block_each_other(self) -> None:
        paths = [self.root / "locks/kitB", self.root / "locks/otherB"]
        locks = update.lock_all(paths)
        self.assertEqual(len(locks), 1)
        self.assertIsNone(update.lock_all(paths))
        locks[0].close()

    def test_a_busy_lock_leaves_the_others_free(self) -> None:
        with (self.root / "locks/kitB").open("a") as busy:
            fcntl.flock(busy, fcntl.LOCK_EX)
            self.assertIsNone(update.lock_all([self.root / "locks/kitA", self.root / "locks/kitB"]))
            with (self.root / "locks/kitA").open("a") as other:
                fcntl.flock(other, fcntl.LOCK_EX | fcntl.LOCK_NB)

    def test_a_held_kit_is_not_claimed(self) -> None:
        (self.root / "B.md").write_text("## now KIT B FREE — x\n## now KIT B HELD (kitB) — owner x\n")
        with self.assertRaisesRegex(update.NotNow, "not free"), update.claim(["A", "B"]):
            pass


class InstallTest(Base):
    def setUp(self) -> None:
        super().setUp()
        self.release = self.root / "job/releases/new"
        self.release.mkdir()
        (self.release / "rootfs.img").write_bytes(NEW_BYTES)
        self.manifest(kernel_sha256="k")
        self.write("job/releases/new/job.json",
                   {"package": MENU, "commit": COMMIT, "replaces": OLD, "image": NEW, "base": BASE})
        self.write("baselines/current-restore.json", {"image_good": OLD})

    def manifest(self, **changes) -> None:
        self.write("job/releases/new/release.json",
                   {"image_sha256": NEW, "board": "de10-nano", "boot_abi": "v1", **changes})

    def install(self, names=("A", "B")) -> None:
        update.install(self.release, list(names), {"package": MENU}, "stamp")

    def last(self, name: str) -> str:
        return kit_hold.heading_state(kit_hold.headings(self.root / f"{name}.md")[-1])

    def assertBack(self) -> None:
        self.assertEqual([self.state(name)["good"] for name in "AB"], [OLD, OLD])
        self.assertEqual(self.now_current(), self.current)
        self.assertEqual(json.loads((self.root / "baselines/current-restore.json").read_text()), {"image_good": OLD})

    def test_both_kits_then_the_baseline(self) -> None:
        self.install()
        self.assertEqual(self.calls(), ["copy A", "update A", "smoke A", "update B", "smoke B", "sync"])
        self.assertEqual([self.last(name) for name in "AB"], ["FREE", "FREE"])
        current = self.now_current()
        self.assertEqual((current["image_good"], current["image_previous"]), (NEW, OLD))
        record = json.loads((self.root / "baselines/current-restore.json").read_text())
        self.assertEqual((record["promoted_kits"], record["host_commit"]), (["A", "B"], COMMIT))
        for image, data in ((OLDER, OLDER_BYTES), (NEW, NEW_BYTES)):
            self.assertEqual((self.root / f"baselines/image-{image[:8]}/rootfs.img").read_bytes(), data)

    def test_a_failed_kit_stops_the_rest_and_goes_back(self) -> None:
        self.kit("A", fail="smoke")
        with self.assertRaisesRegex(update.Failed, "Every kit is back"):
            self.install()
        self.assertNotIn("update B", self.calls())
        self.assertBack()
        self.assertEqual(self.last("A"), "FREE")
        self.assertEqual((self.root / "job/failed-package").read_text().strip(), MENU)

    def test_a_failure_on_the_second_kit_takes_back_the_first(self) -> None:
        for fail in ("smoke", "update"):
            with self.subTest(fail):
                self.kit("A")
                self.kit("B", fail=fail)
                with self.assertRaisesRegex(update.Failed, "Every kit is back"):
                    self.install()
                self.assertIn("rollback A", self.calls())
                self.assertBack()

    def test_a_kit_that_cannot_go_back_stays_out_of_the_pool(self) -> None:
        for fail in ("rollback", "busy"):
            with self.subTest(fail), patch.object(update, "UPDATE_SECONDS", 1):
                self.doCleanups()
                self.setUp()
                self.kit("A", fail=fail)
                self.kit("B", fail="smoke")
                with self.assertRaisesRegex(update.Failed, "Kit A needs a recovery"):
                    self.install()
                self.assertEqual([self.last(name) for name in "AB"], ["RESTORE_INCOMPLETE", "FREE"])
                self.assertEqual(self.now_current(), self.current)

    def test_a_baseline_tool_that_changes_more_is_refused(self) -> None:
        self.write("extra.json", {"kit_sw": "7" * 64})
        with self.assertRaisesRegex(update.Failed, "more than the image: kit_sw"):
            self.install()
        self.assertNotIn("sync", self.calls())
        self.assertBack()
        self.assertFalse((self.root / "job/failed-package").exists())

    def test_nothing_changes_when_a_condition_does_not_hold(self) -> None:
        def off_baseline():
            self.kit("B", software="8" * 64)

        def damaged_copy():
            self.kit("B", card="damaged")

        def other_kernel():
            self.manifest(kernel_sha256="other")

        def damaged_release():
            (self.release / "rootfs.img").write_bytes(b"damaged")

        for change, names, reason in ((off_baseline, "AB", "kit B differs"), (damaged_copy, "AB", None),
                                      (other_kernel, "AB", "card job"), (damaged_release, "AB", "is damaged"),
                                      (lambda: None, "A", "must list all")):
            with self.subTest(reason):
                self.setUp()
                change()
                if change is damaged_copy:
                    self.kit("A", card="damaged")
                    reason = "copy of image .* is damaged"
                with self.assertRaisesRegex(update.Failed, reason):
                    self.install(names)
                self.assertFalse([line for line in self.calls() if line.startswith(("update", "rollback", "sync"))])
                self.assertEqual([self.last(name) for name in "AB"], ["FREE", "FREE"])

    def test_a_baseline_that_moved_is_not_an_error(self) -> None:
        self.write("lander/current.json", {**self.current, "image_good": "9" * 64})
        with self.assertRaises(update.NotNow):
            self.install()


class ReleaseTest(Base):
    def test_farm_package_must_match_its_receipt(self) -> None:
        farm = self.root / "farm"
        farm.mkdir()
        for name in ("manifest.toml", "core.rbf"):
            (farm / name).write_text(name)
        with tarfile.open(farm / "core.fcore", "w") as archive:
            for name in ("manifest.toml", "core.rbf"):
                archive.add(farm / name, name)
        (farm / "fes-menu.package-selection.toml").write_text(f'package_id = "{MENU}"\n')

        def receipt(archive: str) -> None:
            (farm / "prepared.json").write_text(json.dumps({
                "package_id": MENU, "archive": {"sha256": archive},
                "selection": {"sha256": update.sha256(farm / "fes-menu.package-selection.toml")}}))

        def scp(words, **_):
            shutil.copy(farm / words[-2].rsplit("/", 1)[1], words[-1])

        want = {"package": MENU, "prepared": "/store/prepared.json"}
        with patch.object(update, "call", side_effect=scp):
            receipt(update.sha256(farm / "core.fcore"))
            (self.root / "one").mkdir()
            folder = update.fetch_package(want, self.root / "one")
            self.assertEqual((folder / "core.rbf").read_text(), "core.rbf")
            self.assertEqual((folder.stat().st_mode & 0o777, (folder / "core.rbf").stat().st_mode & 0o777), (0o555, 0o444))
            receipt("0" * 64)
            (self.root / "two").mkdir()
            with self.assertRaisesRegex(update.Failed, "differs from its receipt"):
                update.fetch_package(want, self.root / "two")

    @unittest.skipUnless(shutil.which("mke2fs", path=update.sbin_path()), "needs e2fsprogs")
    def test_the_finished_image_is_read_back(self) -> None:
        folder, tree, release = self.root / "package", self.root / "tree", self.root / "release"
        work = self.root / "work"
        for path in (folder, release, work / "fes/image/scripts", tree / "etc/fes", (tree / update.SELECTION[1:]).parent,
                     tree / f"{update.PACKAGES[1:]}/{MENU}"):
            path.mkdir(parents=True)
        shutil.copy(ROOT / "image/scripts/scan-target-image-secrets.sh", work / "fes/image/scripts")
        for name in ("manifest.toml", "core.rbf"):
            (folder / name).write_text(name)
            shutil.copy(folder / name, tree / f"{update.PACKAGES[1:]}/{MENU}")
        (tree / update.SELECTION[1:]).write_text(f'package_id = "{MENU}"\n')
        (tree / "etc/fes/software-base.json").write_text(json.dumps(BASE))

        def check(want: str = MENU, **changes) -> dict:
            image = release / "rootfs.img"
            image.unlink(missing_ok=True)
            shutil.rmtree(work / "rootfs", ignore_errors=True)
            subprocess.run(["mke2fs", "-q", "-t", "ext4", "-d", tree, image, "4M"], check=True, capture_output=True,
                           env={**os.environ, "PATH": update.sbin_path()})
            (release / "release.json").write_text(json.dumps({
                "image_sha256": update.sha256(image), "board": "de10-nano", "boot_abi": "v1", "kernel_sha256": "k",
                **{name: COMMIT for name in ("fes_revision", "fogcast_revision", "runtime_revision")}, **changes}))
            return update.check_release(release, {"package": want}, self.current, folder, work, self.root)

        self.assertEqual(check(), BASE)
        for changes, reason in (({"want": OTHER_MENU}, "does not start"), ({"kernel_sha256": "x"}, "card job"),
                                ({"runtime_revision": "d" * 40}, "baseline commit")):
            with self.subTest(reason), self.assertRaisesRegex(update.Failed, reason):
                check(**changes)
        (tree / "etc/leak").write_text("token = abc\n")
        with self.assertRaisesRegex(update.Failed, "secrets.log"):
            check()

    def test_the_software_must_accept_the_image(self) -> None:
        with patch.multiple(update, ROOT=self.root / "job", baseline_build=lambda current: self.root / "build"):
            (self.root / "job/fes").symlink_to(ROOT)
            ACCEPTED(BASE, self.current)
            for change in ({"requires": {"menu.fes.api": "1.5"}}, {"requires": {"menu.fes.api": "2.0"}},
                           {"base_contract": "other"}, {"interfaces": {"runtime-protocol": "3"}}):
                with self.subTest(change), self.assertRaisesRegex(update.Failed, "does not accept"):
                    ACCEPTED({**BASE, **change}, self.current)


class PassTest(Base):
    def one(self, build_only: bool = False, **patches) -> int:
        defaults = {"read_farm": lambda: {}, "ready": lambda *_: {"package": MENU, "since": time.time()},
                    "wanted": lambda *_: {"package": MENU, "since": 0},
                    "git": lambda *_: "", "make_release": lambda *_: self.root / "job/releases/new"}
        with patch.multiple(update, **{**defaults, **patches}), \
                patch.object(update, "install") as self.installed, patch.object(update, "report") as self.reported:
            return update.run(build_only, 12)

    def test_nothing_is_installed_without_listed_kits_or_with_build_only(self) -> None:
        self.assertEqual(self.one(), 0)
        self.installed.assert_not_called()
        (self.root / "job/kits").write_text("A\nB\n")
        self.assertEqual(self.one(build_only=True), 0)
        self.installed.assert_not_called()
        self.reported.assert_not_called()
        self.assertEqual(self.one(), 0)
        self.installed.assert_called_once()

    def test_only_a_failure_is_reported_as_one(self) -> None:
        def stop(error):
            def ready(*_):
                raise error
            return ready
        self.assertEqual(self.one(ready=stop(update.NotNow("later"))), 0)
        self.reported.assert_called_once_with(None)
        self.assertEqual(self.one(ready=stop(update.Failed("broken"))), 1)
        self.reported.assert_called_once_with("broken")

    def test_only_its_own_build_folder_is_deleted(self) -> None:
        work = self.root / "job/work"
        with patch.object(update, "git"):
            for owner in (None, "owner: someone else\n", f"note\n{update.WORK_OWNER}\n"):
                work.mkdir(exist_ok=True)
                if owner:
                    (work / "OWNER").write_text(owner)
                with self.subTest(owner), self.assertRaisesRegex(update.Failed, "not this job's own"):
                    update.drop_work(work)
                self.assertTrue(work.is_dir())
            (work / "OWNER").write_text(f"{update.WORK_OWNER}\n")
            update.drop_work(work)
            self.assertFalse(work.exists())

    def test_a_second_pass_leaves_the_first_alone(self) -> None:
        with (self.root / "job/lock").open("a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            self.assertEqual(self.one(), 0)
        self.reported.assert_not_called()

    def test_prune_deletes_only_its_own_unnamed_images(self) -> None:
        old = time.time() - 40 * 86400
        for image, owner in (("a" * 64, update.OWNER), ("b" * 64, update.OWNER), ("d" * 64, "someone else"),
                             ("e" * 64, update.OWNER)):
            folder = self.image(image, b"")
            (folder / "OWNER").write_text(f"owner: {owner} (x)\n")
            if image[0] != "e":
                os.utime(folder / "OWNER", (old, old))
        self.write("baselines/current-restore.json.prev-1", {"image_good": "b" * 64})
        for name in ("m-on-" + OLD[:12], "m-on-" + "f" * 12):
            (self.root / "job/releases" / name).mkdir()
        update.prune(self.current)
        self.assertEqual(sorted(path.name for path in (self.root / "baselines").glob("image-*")),
                         sorted(f"image-{x}" for x in (OLD[:8], "b" * 8, "d" * 8, "e" * 8)))
        self.assertEqual([path.name for path in (self.root / "job/releases").iterdir()], ["m-on-" + OLD[:12]])


if __name__ == "__main__":
    unittest.main()
