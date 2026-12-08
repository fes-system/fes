import importlib.util
import os
from pathlib import Path
import shlex
import shutil
import struct
import subprocess
import tempfile
import unittest


SCRIPT = Path(__file__).resolve().parents[1] / "scripts/module_sources.py"
spec = importlib.util.spec_from_file_location("module_sources", SCRIPT)
module_sources = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module_sources)


REPO = Path(__file__).resolve().parents[1]


def selected_go():
    """The go binary FES selects, not whatever is first on PATH.

    The FogCast go.mod pins its toolchain. The probe forces GOTOOLCHAIN=auto
    so an inherited GOTOOLCHAIN=local cannot keep an older system Go. The
    test then runs that binary with GOTOOLCHAIN=local, satisfying the
    fixture's go line with the selected toolchain.
    """
    try:
        root = subprocess.check_output(
            ['go', 'env', 'GOROOT'], cwd=REPO / 'sources/FogCast',
            env=dict(os.environ, GOTOOLCHAIN='auto'),
            text=True, stderr=subprocess.PIPE).strip()
    except (OSError, subprocess.CalledProcessError) as exc:
        raise AssertionError(f'cannot resolve the FogCast Go toolchain: {exc}') from exc
    go = Path(root) / 'bin' / 'go'
    if not go.is_file():
        raise AssertionError(f'selected Go toolchain has no go binary: {go}')
    return str(go)


def git(root, *args):
    return subprocess.check_output(["git", "-C", str(root), *args], text=True,
                                   stderr=subprocess.PIPE).strip()


class ModuleSourcesTest(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name) / "fes"
        self.root.mkdir()
        self.initialize(self.root, "https://example.invalid/fes.git")
        (self.root / ".gitignore").write_text("/out/\n")
        (self.root / "README.md").write_text("parent\n")
        self.module = self.root / "sources/FogCast"
        self.module.mkdir(parents=True)
        (self.module / "README.md").write_text("committed module\n")
        (self.module / "executable").write_text("#!/bin/sh\nexit 0\n")
        (self.module / "executable").chmod(0o755)
        (self.module / "link").symlink_to("README.md")
        self.commit(self.root, "initial")
        self.initial = git(self.root, "rev-parse", "HEAD")
        self.destination = self.root / "out/work/fixture"

    def initialize(self, root, origin=None):
        git(root, "init", "-q")
        git(root, "config", "user.name", "Test")
        git(root, "config", "user.email", "test@example.invalid")
        if origin:
            git(root, "remote", "add", "origin", origin)

    def commit(self, root, message):
        git(root, "add", ".")
        git(root, "commit", "-qm", message)

    def describe(self, **kwargs):
        return module_sources.describe(self.root, "FogCast", **kwargs)

    def materialize(self, revision=None, destination=None):
        return module_sources.materialize(self.root, "FogCast", revision or self.initial,
                                          destination or self.destination)

    def test_tracked_module_has_real_root_provenance(self):
        self.assertEqual(self.describe(), {
            "kind": "module", "repository": "https://example.invalid/fes.git",
            "commit": self.initial, "root_commit": self.initial,
            "path": "sources/FogCast", "tree": git(self.root, "rev-parse", "HEAD:sources/FogCast"),
            "dirty": False,
        })

    def test_ad_hoc_target_agent_binary_is_ignored_and_not_tracked(self):
        path = "sources/FogCast/mister-agent"
        ignored = subprocess.run(
            ["git", "check-ignore", "--quiet", "--no-index", path],
            cwd=REPO, check=False,
        )
        self.assertEqual(ignored.returncode, 0, "ad-hoc target-agent binary must be ignored")
        tracked = git(REPO, "ls-files", "--", path)
        self.assertEqual(tracked, "", "ad-hoc target-agent binary must not be tracked")

    def test_unrelated_parent_changes_do_not_dirty_module_or_enter_snapshot(self):
        (self.root / "README.md").write_text("uncommitted parent\n")
        (self.root / "scratch").write_text("untracked parent\n")
        git(self.root, "add", "README.md")
        before = git(self.root, "status", "--porcelain=v1", "-z")
        self.assertFalse(self.describe()["dirty"])
        result = self.materialize()
        self.assertEqual(result, self.destination / "sources/FogCast")
        self.assertEqual((self.destination / "README.md").read_text(), "parent\n")
        self.assertFalse((self.destination / "scratch").exists())
        self.assertEqual(git(self.root, "status", "--porcelain=v1", "-z"), before)

    @unittest.skipUnless(shutil.which('go'), 'Go required for local module snapshot builds')
    def test_host_and_arm_builds_resolve_committed_sibling_go_module(self):
        expansion = self.root / 'sources/misteross/expansion'
        expansion.mkdir(parents=True)
        (expansion / 'go.mod').write_text('module github.com/fes-system/fes/sources/fpga/expansion\n\ngo 1.23\n')
        library = expansion / 'asset.go'
        library.write_text('package expansion\nconst Identity = "committed"\n')
        (self.module / 'go.mod').write_text(
            'module example.invalid/host\n\ngo 1.23\n'
            'require github.com/fes-system/fes/sources/fpga/expansion v0.0.0\n'
            'replace github.com/fes-system/fes/sources/fpga/expansion => ../misteross/expansion\n')
        (self.module / 'main.go').write_text(
            'package main\nimport "github.com/fes-system/fes/sources/fpga/expansion"\n'
            'func main() { println(expansion.Identity) }\n')
        self.commit(self.root, 'local Go module dependency')
        selected = git(self.root, 'rev-parse', 'HEAD')
        library.write_text('this uncommitted sibling is not valid Go\n')
        module = self.materialize(revision=selected)
        self.assertIn('"committed"', (module.parent / 'misteross/expansion/asset.go').read_text())
        go = selected_go()
        for arch, machine in (('amd64', 62), ('arm', 40)):
            with self.subTest(arch=arch):
                output = self.root / 'out' / ('host-' + arch)
                env = dict(os.environ, GOWORK='off', GOPROXY='off', GOSUMDB='off',
                           CGO_ENABLED='0', GOTOOLCHAIN='local', GOOS='linux', GOARCH=arch, GOARM='7')
                subprocess.run([go, 'build', '-trimpath', '-o', str(output), '.'], cwd=module,
                               env=env, capture_output=True, check=True)
                header = output.read_bytes()[:20]
                self.assertEqual(header[:4], b'\x7fELF')
                self.assertEqual(struct.unpack('<H', header[18:20])[0], machine)
        self.assertEqual(library.read_text(), 'this uncommitted sibling is not valid Go\n')

    @unittest.skipUnless(shutil.which('go'), 'Go required for toolchain selection')
    def test_selected_go_ignores_inherited_gotoolchain_local(self):
        real = shutil.which('go')
        bindir = self.root / 'old-go' / 'bin'
        bindir.mkdir(parents=True)
        fake = bindir / 'go'
        fake.write_text(
            '#!/bin/sh\n'
            'if [ "$1" = env ] && [ "$2" = GOROOT ] && [ "$GOTOOLCHAIN" = local ]; then\n'
            '  cd "$(dirname "$0")/.." && pwd\n'
            '  exit 0\n'
            'fi\n'
            f'exec {shlex.quote(real)} "$@"\n')
        fake.chmod(0o755)
        previous_path = os.environ.get('PATH')
        previous_toolchain = os.environ.get('GOTOOLCHAIN')

        def restore():
            if previous_path is None:
                os.environ.pop('PATH', None)
            else:
                os.environ['PATH'] = previous_path
            if previous_toolchain is None:
                os.environ.pop('GOTOOLCHAIN', None)
            else:
                os.environ['GOTOOLCHAIN'] = previous_toolchain

        self.addCleanup(restore)
        os.environ['PATH'] = str(bindir) + os.pathsep + (previous_path or '')
        os.environ['GOTOOLCHAIN'] = 'local'
        chosen = Path(selected_go())
        self.assertNotEqual(chosen.resolve(), fake.resolve())
        self.assertTrue(chosen.is_file(), chosen)

    def test_module_staged_unstaged_and_untracked_changes_are_rejected(self):
        for kind in ("unstaged", "staged", "untracked"):
            with self.subTest(kind=kind):
                path = self.module / ("extra" if kind == "untracked" else "README.md")
                path.write_text("changed\n")
                if kind == "staged":
                    git(self.root, "add", "sources/FogCast/README.md")
                identity = self.describe(require_clean=False)
                self.assertTrue(identity["dirty"])
                self.assertEqual(identity["commit"], self.initial)
                self.assertEqual(identity["tree"], git(self.root, "rev-parse", "HEAD:sources/FogCast"))
                with self.assertRaisesRegex(ValueError, "dirty"):
                    self.describe()
                with self.assertRaisesRegex(ValueError, "dirty"):
                    self.materialize()
                git(self.root, "reset", "--hard", self.initial)
                if kind == "untracked":
                    path.unlink()

    def test_committed_module_change_selects_new_root_and_historical_bytes(self):
        (self.module / "README.md").write_text("new committed module\n")
        self.commit(self.root, "module update")
        current = git(self.root, "rev-parse", "HEAD")
        self.assertEqual(self.describe()["commit"], current)
        historical = self.describe(revision=self.initial)
        self.assertEqual(historical["commit"], self.initial)
        self.assertEqual(historical["root_commit"], current)
        result = self.materialize()
        self.assertEqual((result / "README.md").read_text(), "committed module\n")
        self.assertEqual(git(result, "rev-parse", "HEAD"), self.initial)
        self.assertEqual(git(result, "rev-parse", "--show-prefix"), "sources/FogCast/")
        self.assertEqual(git(result, "show", "HEAD:sources/FogCast/README.md"), "committed module")

    def test_snapshot_preserves_metadata_modes_links_and_reuses_clean_clone(self):
        result = self.materialize()
        self.assertTrue((self.destination / ".git").is_dir())
        self.assertFalse((result / ".git").exists())
        self.assertFalse((self.destination / ".git/objects/info/alternates").exists())
        self.assertEqual(git(result, "remote", "get-url", "origin"), "https://example.invalid/fes.git")
        self.assertTrue((result / "executable").stat().st_mode & 0o111)
        self.assertEqual(os.readlink(result / "link"), "README.md")
        self.assertEqual(self.materialize(), result)
        moved = self.destination.parent / "moved"
        self.destination.rename(moved)
        self.assertEqual(git(moved / "sources/FogCast", "rev-parse", "HEAD"), self.initial)

    def test_snapshot_hardlinks_source_objects_on_the_same_filesystem(self):
        self.materialize()
        commit = self.initial
        relative = Path("objects") / commit[:2] / commit[2:]
        source, snapshot = self.root / ".git" / relative, self.destination / ".git" / relative
        self.assertTrue(snapshot.is_file())
        self.assertEqual(snapshot.stat().st_ino, source.stat().st_ino)
        self.assertGreater(source.stat().st_nlink, 1)
        self.assertFalse((self.destination / ".git/objects/info/alternates").exists())

    def test_snapshot_copies_objects_when_hardlinking_fails(self):
        # Simulate EXDEV: CI has no reliable second filesystem under out/work.
        real_git, clones = module_sources._git, []

        def cross_device(root, *args, check=True):
            if args and args[0] == "clone":
                clones.append(args)
                if "--no-hardlinks" not in args:
                    Path(args[-1], "partial").write_text("left by failed clone\n")
                    raise ValueError("Git source inspection failed: clone: "
                                     "fatal: failed to create link: Invalid cross-device link")
            return real_git(root, *args, check=check)

        module_sources._git = cross_device
        self.addCleanup(setattr, module_sources, "_git", real_git)
        result = self.materialize()
        self.assertEqual([("--no-hardlinks" in args) for args in clones], [False, True])
        self.assertEqual(git(result, "rev-parse", "HEAD"), self.initial)
        relative = Path("objects") / self.initial[:2] / self.initial[2:]
        source, snapshot = self.root / ".git" / relative, self.destination / ".git" / relative
        self.assertNotEqual(snapshot.stat().st_ino, source.stat().st_ino)
        self.assertFalse((self.destination / "partial").exists())
        self.assertFalse(list(self.destination.parent.glob(".source-*")))

    def test_ssh_origin_is_normalized_once_and_repeated_fpga_staging_is_read_only(self):
        bundle_spec = importlib.util.spec_from_file_location("origin_test_bundle", SCRIPT.with_name("bundle.py"))
        bundle = importlib.util.module_from_spec(bundle_spec)
        bundle_spec.loader.exec_module(bundle)
        producer = self.root / "sources/misteross"
        producer.mkdir()
        (producer / "README.md").write_text("FPGA source\n")
        self.commit(self.root, "producer module")
        revision = git(self.root, "rev-parse", "HEAD")
        for origin in ("git@github.com:fes-system/fes.git", "ssh://git@github.com/fes-system/fes.git",
                       "https://github.com/fes-system/fes"):
            with self.subTest(origin=origin):
                git(self.root, "remote", "set-url", "origin", origin)
                identity = module_sources.describe(self.root, "misteross")
                self.assertEqual(identity["repository"], bundle.FES_REPOSITORY)
                first = module_sources.materialize(self.root, "misteross", revision, self.destination)
                # A pre-migration snapshot may have retained the SSH alias.
                git(self.destination, "remote", "set-url", "origin", origin)
                self.assertEqual(module_sources.materialize(self.root, "misteross", revision, self.destination), first)
                config = (self.destination / ".git/config").read_bytes()
                bundle.authenticate_misteross_origin(first)
                self.assertEqual((self.destination / ".git/config").read_bytes(), config)
                self.assertEqual(module_sources.materialize(self.root, "misteross", revision, self.destination), first)
                bundle.authenticate_misteross_origin(first)
                self.assertEqual(git(first, "remote", "get-url", "origin"), bundle.FES_REPOSITORY)
                self.assertEqual(git(self.root, "remote", "get-url", "origin"), origin)

    def test_origin_normalization_only_recognizes_known_first_party_urls(self):
        for owner, name in (("fes-system", "fes"), *(("DeanoC", component) for component in module_sources.COMPONENTS)):
            expected = f"https://github.com/{owner}/{name}.git"
            for origin in (expected, expected[:-4], f"git@github.com:{owner}/{name}.git",
                           f"ssh://git@github.com/{owner}/{name}.git"):
                self.assertEqual(module_sources.normalize_known_origin(origin), expected)
        # FES's former DeanoC home and components under the new owner are not first-party.
        for origin in (None, "/local/source", "https://example.invalid/fes.git",
                       "https://github.com/fork/fes.git", "https://github.com/DeanoC/unknown.git",
                       "https://github.com/DeanoC/fes.git", "git@github.com:DeanoC/fes.git",
                       "https://github.com/fes-system/FogCast.git",
                       "https://github.com/fes-system/fes.git/", "https://github.com/fes-system/fes.git?x"):
            self.assertEqual(module_sources.normalize_known_origin(origin), origin)

    def test_snapshot_changes_are_rejected_without_cleanup(self):
        result = self.materialize()
        overlay = result / "generated-lock.toml"
        overlay.write_text("intentional overlay\n")
        with self.assertRaisesRegex(ValueError, "snapshot is changed"):
            self.materialize()
        self.assertEqual(overlay.read_text(), "intentional overlay\n")
        overlay.unlink()
        (self.destination / "README.md").write_text("unexpected parent edit\n")
        with self.assertRaisesRegex(ValueError, "snapshot is changed"):
            self.materialize()

    def test_snapshot_wrong_head_or_origin_is_rejected(self):
        self.materialize()
        git(self.destination, "remote", "set-url", "origin", "https://example.invalid/other.git")
        with self.assertRaisesRegex(ValueError, "snapshot is changed"):
            self.materialize()
        git(self.destination, "remote", "set-url", "origin", "https://example.invalid/fes.git")
        git(self.destination, "config", "user.name", "Test")
        git(self.destination, "config", "user.email", "test@example.invalid")
        git(self.destination, "commit", "--allow-empty", "-qm", "different")
        with self.assertRaisesRegex(ValueError, "snapshot is changed"):
            self.materialize()

    def test_destination_must_be_ignored_bounded_and_not_symlinked(self):
        for destination in (self.root / "sources/new", self.root / "out/work", self.root / "out/work/../../../escape"):
            with self.subTest(destination=destination), self.assertRaisesRegex(ValueError, "beneath"):
                self.materialize(destination=destination)
        (self.root / "out").mkdir()
        (self.root / "out/work").symlink_to(self.root / "sources", target_is_directory=True)
        with self.assertRaisesRegex(ValueError, "symlink"):
            self.materialize()
        (self.root / "out/work").unlink()
        (self.root / ".gitignore").write_text("")
        with self.assertRaisesRegex(ValueError, "ignored"):
            self.materialize()

    def test_invalid_name_and_missing_revision(self):
        for name in ("../FogCast", "FogCast/../misteross", "unknown"):
            with self.assertRaisesRegex(ValueError, "unknown"):
                module_sources.describe(self.root, name)
        for revision in ("HEAD", "../x", "0" * 40):
            with self.subTest(revision=revision), self.assertRaisesRegex(ValueError, "revision"):
                self.describe(revision=revision)

    def test_no_origin_is_not_replaced_with_fake_child_origin(self):
        git(self.root, "remote", "remove", "origin")
        self.assertIsNone(self.describe()["repository"])
        self.materialize()
        self.assertEqual(git(self.destination, "remote"), "")

    def test_staged_gitlink_to_module_conversion_needs_a_real_commit(self):
        child, revision = self.add_gitlink()
        # Convert only the index/worktree. HEAD still has a gitlink, so there
        # is no root commit containing the new module yet.
        shutil.rmtree(child / ".git")
        git(self.root, "rm", "--cached", "sources/libmister-runtime")
        git(self.root, "add", "sources/libmister-runtime")
        with self.assertRaisesRegex(ValueError, "tracked module"):
            module_sources.describe(self.root, "libmister-runtime")

    def add_gitlink(self):
        child = self.root / "sources/libmister-runtime"
        child.mkdir()
        self.initialize(child, "https://example.invalid/runtime.git")
        (child / "runtime.cpp").write_text("first\n")
        self.commit(child, "runtime initial")
        revision = git(child, "rev-parse", "HEAD")
        git(self.root, "update-index", "--add", "--cacheinfo", "160000", revision, "sources/libmister-runtime")
        git(self.root, "commit", "-qm", "runtime gitlink")
        return child, revision

    def test_gitlink_staged_pin_and_historical_revision_keep_child_identity(self):
        child, old = self.add_gitlink()
        (child / "runtime.cpp").write_text("second\n")
        self.commit(child, "runtime update")
        new = git(child, "rev-parse", "HEAD")
        with self.assertRaisesRegex(ValueError, "pin"):
            module_sources.describe(self.root, "libmister-runtime")
        git(self.root, "update-index", "--cacheinfo", "160000", new, "sources/libmister-runtime")
        selected = module_sources.describe(self.root, "libmister-runtime")
        self.assertEqual(selected["kind"], "gitlink")
        self.assertEqual(selected["commit"], new)
        self.assertEqual(selected["repository"], "https://example.invalid/runtime.git")
        self.assertEqual(selected["path"], ".")
        result = module_sources.materialize(self.root, "libmister-runtime", old, self.destination)
        self.assertEqual(result, self.destination)
        self.assertEqual(git(result, "rev-parse", "HEAD"), old)
        self.assertEqual((result / "runtime.cpp").read_text(), "first\n")
        self.assertEqual(git(result, "remote", "get-url", "origin"), selected["repository"])
        (child / "extra").write_text("dirty\n")
        with self.assertRaisesRegex(ValueError, "dirty"):
            module_sources.describe(self.root, "libmister-runtime")


if __name__ == "__main__":
    unittest.main()
