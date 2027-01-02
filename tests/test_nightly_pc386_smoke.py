import importlib.util
import io
import json
from pathlib import Path
import tarfile
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch


SCRIPT = Path(__file__).resolve().parents[1] / "scripts/powerboat/nightly-pc386-smoke.py"
spec = importlib.util.spec_from_file_location("nightly_pc386_smoke", SCRIPT)
checker = importlib.util.module_from_spec(spec)
spec.loader.exec_module(checker)


class FakeHost:
    fail_stop = False

    def __init__(self, smoke):
        self.smoke = smoke
        self.stopped = False
        self.requests = []

    def req(self, path, data=None, timeout=None):
        self.requests.append((path, data))
        if path == "/api/v1/session/stop":
            if self.fail_stop:
                return {"error": 500}
            self.stopped = True
            return {"state": "idle"}
        if path == "/api/v1/session" and self.stopped:
            return {"state": "idle"}
        return {"id": "session-1", "state": "active", "target": "dev", "game_id": "game-1",
                "core_package": {"core_id": "fes.pc386", "package_id": self.smoke.package,
                                 "generation": 3}}

    def input_session(self):
        return "input-1"

    def cli(self, command, *args):
        if command == "core-install":
            value = {"package_id": Path(args[0]).stem}
        elif command == "core-hard-disk-install":
            value = {"media_id": checker.pc386.DISKS["pmode"][0]}
        elif command == "core-entry":
            value = {"game_id": "game-1"}
        elif command == "core-disk-geometry":
            value = {}
        else:
            raise AssertionError(f"unexpected CLI command {command}")
        return 0, value, ""


class FakeSmoke:
    prompt = {"session": "session-1", "generation": 3, "frame": "freedos-01.png"}
    instances = []

    def __init__(self, args, receipt):
        self.args = args
        self.package = "a" * 64
        self.host = FakeHost(self)
        self.launched = False
        self.session = None
        self.__class__.instances.append(self)

    def cli(self, command, package):
        assert command == "core-install" and Path(package).stem == self.package
        return {"package_id": self.package}

    def entry(self, drive, label):
        assert (drive, label) == ("pmode", "freedos")
        return "game-1"

    def wait_for_dos(self, name, timeout):
        assert name == "freedos" and self.session == "input-1"
        if isinstance(self.prompt, Exception):
            raise self.prompt
        return self.prompt


class Pc386NightlySmokeTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        root = Path(temporary.name)
        self.package = root / (("a" * 64) + ".fcore")
        self.head = "b" * 40
        manifest = (f'[core]\nid = "fes.pc386"\n[target]\nplatform = "de10_nano"\n'
                    f'[build]\nrevision = "{self.head}"\n').encode()
        with tarfile.open(self.package, "w") as archive:
            member = tarfile.TarInfo("manifest.toml")
            member.size = len(manifest)
            archive.addfile(member, io.BytesIO(manifest))
        self.out = root / "out"
        self.env = {"C_OUT": str(self.out), "C_PKG": str(self.package), "C_KIT": "A", "C_TARGET": "dev",
                    "C_HEAD": self.head, "C_FOGCAST": "/fixture/fogcast", "C_VID": "/fixture/video",
                    "C_API": "http://127.0.0.1:50123", "C_HOST_HOME": str(root / "hhome")}
        FakeSmoke.instances.clear()
        FakeHost.fail_stop = False
        FakeSmoke.prompt = {"session": "session-1", "generation": 3, "frame": "freedos-01.png"}

    def execute(self):
        with patch.object(checker, "preflight"), patch.object(checker.pc386, "Smoke", FakeSmoke):
            rc = checker.run(self.env)
        return rc, json.loads((self.out / "hil-check.json").read_text())

    def test_exact_package_boot_and_stop_are_bound_to_the_same_session(self):
        rc, result = self.execute()
        self.assertEqual((rc, result["verdict"]), (0, "PASS"))
        self.assertEqual(result["checks"]["freedos_boot"]["generation"], 3)
        self.assertEqual(result["package_id"], self.package.stem)
        self.assertTrue(FakeSmoke.instances[0].host.stopped)

    def test_a_native_package_names_its_assembled_commit(self):
        self.env["C_HEAD"] = "c" * 40
        self.assertEqual(self.execute()[0], 1)
        self.env["FES_NIGHTLY_PACKAGE_REVISION"] = self.head
        self.assertEqual(self.execute()[0], 0)

    def test_check_talks_to_the_private_host_of_this_run(self):
        self.execute()
        self.assertEqual(FakeSmoke.instances[0].args.api, "http://127.0.0.1:50123")
        client = checker.private_host(self.env)
        self.assertEqual(client["HOME"], self.env["C_HOST_HOME"])
        self.assertEqual(client["XDG_CONFIG_HOME"], self.env["C_HOST_HOME"] + "/.config")

    def test_real_smoke_constructor_and_disk_entry_accept_the_checker_arguments(self):
        # Exercise the actual constructor and entry path, not just FakeSmoke's
        # compatible facade. Disk import and the live host remain simulated.
        (self.package.parent / "pmode.img").touch()
        host = FakeHost(SimpleNamespace(package=self.package.stem))
        with patch.object(checker, "preflight"), \
             patch.object(checker, "drives", return_value=self.package.parent), \
             patch.object(checker.pc386, "Host", return_value=host), \
             patch.object(checker.pc386.Smoke, "wait_for_dos", autospec=True,
                          return_value=FakeSmoke.prompt) as wait_for_dos:
            rc = checker.run(self.env)
        result = json.loads((self.out / "hil-check.json").read_text())
        self.assertEqual((rc, result["verdict"]), (0, "PASS"))
        self.assertTrue(host.stopped)
        self.assertEqual(wait_for_dos.call_args.args[0].package, self.package.stem)
        self.assertEqual(result["checks"]["freedos_disk"]["sha256"], checker.pc386.DISKS["pmode"][0])

    def test_missing_prompt_or_changed_session_fails_and_still_stops(self):
        for prompt in (RuntimeError("no FreeDOS prompt"),
                       {"session": "other", "generation": 3, "frame": "other.png"}):
            with self.subTest(prompt=prompt):
                FakeSmoke.prompt = prompt
                rc, result = self.execute()
                self.assertEqual((rc, result["verdict"]), (1, "FAIL"))
                self.assertTrue(FakeSmoke.instances[-1].host.stopped)

    def test_package_revision_is_checked_before_launch(self):
        self.env["C_HEAD"] = "c" * 40
        rc, result = self.execute()
        self.assertEqual((rc, result["verdict"]), (1, "FAIL"))
        self.assertIn("target or revision", result["error"])
        self.assertEqual(FakeSmoke.instances, [])

    def test_failed_stop_is_never_a_pass(self):
        FakeHost.fail_stop = True
        rc, result = self.execute()
        self.assertEqual((rc, result["verdict"]), (1, "FAIL"))
        self.assertIn("stop failed", result["cleanup_error"])
