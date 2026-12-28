import hashlib
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

LAUNCHER = Path(__file__).resolve().parents[1] / "scripts/powerboat/nightly-kit-launch.py"


class FrozenWorkerTest(unittest.TestCase):
    def test_legacy_worker_loads_validator_and_lazy_import_from_frozen_tree(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for tree in ("ambient", "frozen"):
                scripts = root / tree / "scripts"
                scripts.mkdir(parents=True)
                (scripts / "marker.py").write_text(f"VALUE = {tree!r}\n")
                (scripts / "core_dev_accept.py").write_text(
                    f"def validate():\n    from marker import VALUE\n    return ({tree!r} + '/' + VALUE).encode()\n"
                )
            worker = root / "frozen/scripts/powerboat/nightly-kit-worker.py"
            worker.parent.mkdir()
            worker.write_text(
                f"import sys\nsys.path.insert(0, {str(root / 'ambient/scripts')!r})\n"
                "from core_dev_accept import validate\n"
                "def accept(binding):\n    return validate()\n"
            )
            result = subprocess.check_output(
                [sys.executable, "-I", "-B", "-c",
                 "import runpy, sys\nfrom pathlib import Path\n"
                 "run = runpy.run_path(sys.argv[1])['run_snapshot']\n"
                 "root = Path.cwd()\nrun.__globals__['REPO'] = root / 'ambient'\n"
                 "run(root / 'frozen', root / 'frozen', 'request')", LAUNCHER],
                cwd=root,
            )
            self.assertEqual(result, b"frozen/frozen")

    def test_needs_image_answer_reaches_the_client(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            worker = root / "scripts/powerboat/nightly-kit-worker.py"
            worker.parent.mkdir(parents=True)
            (root / "scripts/core_dev_accept.py").write_text("")
            worker.write_text(
                "NEEDS_IMAGE_EXIT = 5\n"
                "class NeedsImage(Exception): pass\n"
                "def accept(binding): raise NeedsImage('needs image: the kit image boots another MENU')\n"
            )
            result = subprocess.run(
                [sys.executable, "-I", "-B", "-c",
                 "import runpy, sys\nfrom pathlib import Path\n"
                 "run = runpy.run_path(sys.argv[1])['run_snapshot']\n"
                 "run(Path.cwd(), Path.cwd(), 'request')", LAUNCHER],
                cwd=root, stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False,
            )
            self.assertEqual(result.returncode, 5, result.stderr)
            self.assertEqual(result.stdout, b"needs image: the kit image boots another MENU\n")
            self.assertEqual(result.stderr, b"")

    def test_replacement_runs_protected_policy_with_original_validator(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            store = root / ".local/share/fes-qualification"
            store.mkdir(parents=True)
            repo = store / "fes-system"
            env = dict(os.environ, HOME=directory, PATH=f"{root}:{os.environ['PATH']}")
            ssh = root / "ssh"
            ssh.write_text('#!/bin/sh\ncat "$HOME/request.json"\n')
            ssh.chmod(0o755)

            def git(*args):
                return subprocess.check_output(["git", "-C", repo, *args], env=env, text=True).strip()

            repo.mkdir()
            git("init", "-q", "-b", "main")
            git("config", "user.name", "test")
            git("config", "user.email", "test@example.com")
            worker_path = "scripts/powerboat/nightly-kit-worker.py"
            worker = repo / worker_path
            worker.parent.mkdir(parents=True)
            validator = repo / "scripts/core_dev_accept.py"
            validator.write_text("def validate():\n    from marker import VALUE\n    return VALUE\n")
            marker = repo / "scripts/marker.py"
            marker.write_text("VALUE = b'artifact'\n")
            worker.write_text("def accept(binding): return b'old worker'\n")
            git("add", ".")
            git("commit", "-qm", "artifact")
            head = git("rev-parse", "HEAD")
            marker.write_text("VALUE = b'changed'\n")
            worker.write_text("from core_dev_accept import validate\ndef accept(binding): return b'corrected:' + validate()\n")
            git("commit", "-qam", "corrected gate")
            policy = git("rev-parse", "HEAD")
            git("remote", "add", "origin", str(repo))
            request = dict(main=head, policy_main=policy, replaces="a"*64,
                           hil=dict(worker_sha256=hashlib.sha256(worker.read_bytes()).hexdigest()))

            def launch():
                data = (json.dumps(request, sort_keys=True, separators=(",", ":")) + "\n").encode()
                (root / "request.json").write_text(json.dumps(dict(request=request)))
                return subprocess.run([sys.executable, "-I", "-B", LAUNCHER, hashlib.sha256(data).hexdigest()],
                                      env=env, capture_output=True)

            result = launch()
            self.assertEqual((result.returncode, result.stdout), (0, b"corrected:artifact"), result.stderr)
            request["hil"]["worker_sha256"] = "0"*64
            self.assertIn(b"frozen HIL executable mismatch", launch().stderr)
            git("switch", "-qc", "unmerged")
            git("commit", "-q", "--allow-empty", "-m", "unmerged policy")
            request["policy_main"] = git("rev-parse", "HEAD")
            request["hil"]["worker_sha256"] = hashlib.sha256(worker.read_bytes()).hexdigest()
            self.assertNotEqual(launch().returncode, 0)
            # A retained package requalified under a newer policy carries no replaces.
            git("switch", "-q", "main")
            request.pop("replaces")
            request["policy_main"] = policy
            self.assertEqual(launch().stdout, b"corrected:artifact")

    def test_distribution_request_sets_its_pins_before_the_validator_loads(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            store = root / ".local/share/fes-qualification"
            store.mkdir(parents=True)
            repo, pins = store / "fes-system", root / "fes-distribution"
            env = dict(os.environ, HOME=directory, PATH=f"{root}:{os.environ['PATH']}")
            (root / "ssh").write_text('#!/bin/sh\ncat "$HOME/request.json"\n')
            (root / "ssh").chmod(0o755)

            def git(path, *args):
                return subprocess.check_output(["git", "-C", path, *args], env=env, text=True).strip()

            for path in (repo, pins):
                path.mkdir()
                git(path, "init", "-q", "-b", "main")
                git(path, "config", "user.name", "test")
                git(path, "config", "user.email", "test@example.com")
            (pins / "pins.txt").write_text("distribution pins\n")
            git(pins, "add", ".")
            git(pins, "commit", "-qm", "pins")
            worker = repo / "scripts/powerboat/nightly-kit-worker.py"
            worker.parent.mkdir(parents=True)
            # The validator reads FES_DISTRIBUTION when it is imported, as cores.py does.
            (repo / "scripts/core_dev_accept.py").write_text(
                "import os\nfrom pathlib import Path\n"
                "PINS = (Path(os.environ.get('FES_DISTRIBUTION', '/nonexistent')) / 'pins.txt').read_bytes()\n")
            worker.write_text("import core_dev_accept\ndef accept(binding): return core_dev_accept.PINS\n")
            git(repo, "add", ".")
            git(repo, "commit", "-qm", "worker")
            git(repo, "remote", "add", "origin", str(repo))
            request = dict(main=git(repo, "rev-parse", "HEAD"), distribution=git(pins, "rev-parse", "HEAD"), hil={})

            def launch():
                data = (json.dumps(request, sort_keys=True, separators=(",", ":")) + "\n").encode()
                (root / "request.json").write_text(json.dumps(dict(request=request)))
                return subprocess.run(
                    [sys.executable, "-I", "-B", "-c",
                     "import runpy, sys\nmodule = runpy.run_path(sys.argv[1])\n"
                     "module['launch'].__globals__['DISTRIBUTION_URL'] = sys.argv[2]\n"
                     "module['launch'](sys.argv[3])", LAUNCHER, str(pins), hashlib.sha256(data).hexdigest()],
                    env=env, capture_output=True)

            result = launch()
            self.assertEqual((result.returncode, result.stdout), (0, b"distribution pins\n"), result.stderr)
            request["distribution"] = "f" * 40
            self.assertNotEqual(launch().returncode, 0)
            request["distribution"] = "not a commit"
            self.assertIn(b"invalid distribution commit", launch().stderr)

    def test_concurrent_requests_fetch_one_at_a_time(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / ".local/share/fes-qualification").mkdir(parents=True)
            git = root / "git"
            git.write_text('#!/bin/sh\n[ "$3" = fetch ] || exit 9\n'
                           'mkdir "$HOME/fetching" || exit 8\nsleep 0.3\nrmdir "$HOME/fetching"\n'
                           'echo >> "$HOME/fetched"\n')
            git.chmod(0o755)
            env = dict(os.environ, HOME=directory, PATH=f"{root}:{os.environ['PATH']}")
            runs = [subprocess.Popen([sys.executable, "-I", "-B", LAUNCHER, digit * 64], env=env,
                                     stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) for digit in "abc"]
            for run in runs:
                run.wait(timeout=60)
            self.assertEqual((root / "fetched").read_text(), "\n" * 3)
