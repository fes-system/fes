from dataclasses import replace
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))
import experimental_cores as experimental
from tests import family_recipes


NES = "https://github.com/fes-system/NES_MiSTer"
OLD, NEW, NEWER = "a" * 40, "b" * 40, "c" * 40
TIMER = Path(__file__).resolve().parents[1] / "scripts/powerboat/systemd/fes-experimental-cores.timer"


setUpModule, tearDownModule = family_recipes.registered(lambda: experimental.recipes)


def target(core="fes.pcxt-dos", commit=NEW, repo="", pinned=OLD):
    recipe = replace(experimental.recipes.recipe_for("fes.pcxt-dos", board="de25-nano"), core_id=core)
    return experimental.Target(recipe, commit, pinned, repo)


def recipe_of(core):
    return experimental.core_ownership.recipe_digest(target(core).recipe)


class WantedTest(unittest.TestCase):
    def wanted(self, target, cell=None, nightly=None):
        return experimental.wanted(target, cell or {}, nightly)

    def test_a_repository_core_builds_when_its_branch_moves(self):
        port = target("mister.nes", repo=NES)
        built = dict(repo=NES, commit=NEW, recipe=recipe_of("mister.nes"))
        self.assertTrue(self.wanted(port))
        self.assertFalse(self.wanted(port, dict(built=built)))
        self.assertTrue(self.wanted(replace(port, commit=NEWER), dict(built=built)))
        # The family left fes for a repository of its own.
        self.assertTrue(self.wanted(port, dict(built=dict(repo="", commit=NEW))))
        self.assertTrue(self.wanted(port, dict(built=dict(built, recipe="another"))))

    def test_nightly_already_has_this_commit(self):
        port = target("mister.nes", repo=NES)
        listed = dict(source=dict(repo=NES, commit=NEW))
        self.assertFalse(self.wanted(port, nightly=listed))
        self.assertTrue(self.wanted(replace(port, commit=NEWER), nightly=listed))
        # A row that names no source stands for the pin.
        self.assertTrue(self.wanted(port, nightly={}))
        self.assertFalse(self.wanted(replace(port, pinned=NEW), nightly={}))

    def test_an_in_tree_core_builds_when_a_file_it_owns_changes(self):
        core = target()
        with patch.object(experimental.core_ownership, "owned_changes",
                          side_effect=lambda recipe, base, head: ["x.v"] if base == OLD else []):
            self.assertTrue(self.wanted(core, dict(built=dict(repo="", commit=OLD))))
            self.assertFalse(self.wanted(core, dict(built=dict(repo="", commit=NEWER))))
            self.assertTrue(self.wanted(core, dict(built=dict(repo="", commit=NEWER, recipe="another"))))
            self.assertTrue(self.wanted(core, nightly={}))

    def test_an_unchanged_success_is_not_built_again(self):
        port = target("mister.nes", repo=NES)
        built = dict(repo=NES, commit=NEW, recipe=recipe_of("mister.nes"))
        self.assertFalse(self.wanted(port, dict(built=built)))

    def test_a_failed_commit_is_not_tried_again_until_the_inputs_change(self):
        port = target("mister.nes", repo=NES)
        failed = dict(tried=dict(repo=NES, commit=NEW, count=1, at=0, transient=False,
                                 recipe=recipe_of("mister.nes")))
        self.assertFalse(self.wanted(port, failed))
        self.assertFalse(self.wanted(port, dict(tried=dict(failed["tried"], count=3))))
        # A new commit, or a changed recipe, starts again.
        self.assertTrue(self.wanted(replace(port, commit=NEWER), failed))
        self.assertTrue(self.wanted(port, dict(tried=dict(failed["tried"], recipe="another"))))

    def test_a_transient_failure_may_be_tried_once_more(self):
        port = target("mister.nes", repo=NES)
        tried = dict(repo=NES, commit=NEW, count=1, at=0, transient=True, recipe=recipe_of("mister.nes"))
        self.assertTrue(self.wanted(port, dict(tried=tried)))
        self.assertFalse(self.wanted(port, dict(tried=dict(tried, count=2))))


class TransientTest(unittest.TestCase):
    def test_infrastructure_faults_are_transient_and_core_failures_are_not(self):
        self.assertTrue(experimental.is_transient(TimeoutError("queue wait")))
        self.assertTrue(experimental.is_transient(ConnectionError("connection refused")))
        self.assertTrue(experimental.is_transient(subprocess.TimeoutExpired("ssh", 30)))
        self.assertTrue(experimental.is_transient(subprocess.CalledProcessError(255, "ssh")))
        self.assertTrue(experimental.is_transient(OSError(28, "No space left on device")))
        self.assertTrue(experimental.is_transient(ValueError("fes-hetzner: 12.0 GiB free, under 30")))
        self.assertFalse(experimental.is_transient(ValueError("timing not met")))
        self.assertFalse(experimental.is_transient(ValueError("seal check failed")))
        self.assertFalse(experimental.is_transient(
            ValueError("timing not met; build log /tmp/x.log connection refused")))
        self.assertFalse(experimental.is_transient(ValueError("producer selected a different core or revision")))
        wrapped = ValueError("build ended with 255; build log /tmp/nes.log")
        wrapped.returncode = 255
        self.assertTrue(experimental.is_transient(wrapped))
        self.assertTrue(experimental.is_transient(
            ValueError("build ended with 255; build log /tmp/nes.log")))
        self.assertTrue(experimental.is_transient(
            ValueError("build ended with 76; build log /tmp/nes.log")))
        self.assertFalse(experimental.is_transient(
            ValueError("build ended with 1; build log /tmp/nes.log")))


class TimerTest(unittest.TestCase):
    def test_the_timer_is_a_fixed_daily_schedule(self):
        text = TIMER.read_text()
        self.assertIn("OnCalendar=*-*-* 00,06,12,18:00:00", text)
        self.assertNotIn("OnUnitInactiveSec", text)
        self.assertNotIn("3min", text)


class HeadRegistryTest(unittest.TestCase):
    def test_pins_move_to_their_branch_heads(self):
        def row(first, origin, repo):
            extra = "" if origin == "native" else 'boards = ["de25-nano"]\nrelease_scope = "v2"\n'
            return f'\n[[cores]]\n{first}\norigin = "{origin}"\nrepo = "{repo}"\ncommit = "{OLD}"\n{extra}'
        family, gone = "https://github.com/fes-system/fes-amiga", "https://github.com/fes-system/GBA_MiSTer"
        asked = []

        def head(repo, branch):
            asked.append((repo, branch))
            if repo == gone:
                raise subprocess.CalledProcessError(128, "git")
            return NEW
        with tempfile.TemporaryDirectory() as tmp, patch.object(experimental, "branch_head", side_effect=head), \
                patch.object(experimental, "say"):
            pinned, output = Path(tmp) / "pinned.toml", Path(tmp) / "heads.toml"
            pinned.write_text("version = 3\n" + row('core_id = "mister.nes"', "mister-port", NES)
                              + row('core_id = "mister.gba"', "mister-port", gone)
                              + row('family = "amiga"', "native", family))
            commits, unread = experimental.head_registry(output, pinned)
            ports, natives = experimental.cores._read(output)
        self.assertEqual({row.repo: row.commit for row in ports + natives}, {NES: NEW, family: NEW, gone: OLD})
        self.assertEqual((commits[NES], unread), (OLD, {gone}))
        self.assertEqual(set(asked), {(NES, "fes"), (gone, "fes"), (family, "main")})


class RunTest(unittest.TestCase):
    """run() with the builds, the signing and the catalog server replaced."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name)
        self.found = {}
        self.unread = set()
        self.broken = set()  # Cores that don't build.
        self.transient = set()  # Cores that fail with a transient error until they leave this set.
        self.unpublishable = set()  # Packages the publisher refuses.
        self.live, self.gone, self.down = None, [], False
        self.official = {}
        self.builds = []

        def targets(home, sha, registry, commits, unread):
            (home / "assemblies").mkdir(exist_ok=True)
            return dict(self.found), self.unread

        def build_checked(sha, recipe, root, log, seconds, native, pin, label=None):
            self.builds.append(recipe.core_id)
            self.assertEqual(label, "experimental-" + recipe.core_id)
            if recipe.core_id in self.transient:
                raise ConnectionError("connection refused")
            if recipe.core_id in self.broken:
                raise ValueError("timing not met")
            root.mkdir()
            commit = self.found[recipe.core_id].commit
            (root / "prepared.json").write_text(json.dumps(dict(package_id=recipe.core_id + commit[0])))
            (root / "core.fcore").write_text(commit)
            (root / "core.fcore").chmod(0o444)

        def sign_feed(spec, tmp, key, channel_key, root_pubkey, output, publisher):
            self.assertEqual((spec["publisher_id"], spec["channel"]), ("org.fes.experimental", "experimental"))
            self.assertLessEqual(set(spec), {"publisher_id", "channel", "cores"})
            rows = {row["core_id"]: Path(row["archive"]).read_text() for row in spec["cores"]}
            self.assertLessEqual({row["release_scope"] for row in spec["cores"]}, {"v2"})
            if self.unpublishable & set(rows.values()):
                raise ValueError("bad row")
            return rows, None

        def upload(feed, host, origin, gone, *, name, keep):
            self.assertEqual((name, keep), ("experimental-cores", 3))
            if self.down:
                raise subprocess.CalledProcessError(255, "ssh")
            self.live, self.gone = feed, gone
            return dict(generation="experimental-cores-gen-1")

        catalog = experimental.catalog
        for owner, name, value in (
                (experimental, "targets", targets), (experimental, "head_registry", lambda path: ({}, set())),
                (experimental, "say", lambda *words: None),
                (experimental, "candidate_arguments",
                 lambda path, provenance, **kwargs: provenance.update(json.loads(path.read_text()))),
                (experimental, "catalog_row",
                 lambda target, official: dict(core_id=target.core, standing="experimental", release_scope="v2")),
                (experimental.nq, "build_checked", build_checked), (catalog, "sign_feed", sign_feed),
                (catalog, "upload", upload), (catalog, "read_live", lambda *args: dict(cores=[])),
                (catalog, "official_spec", lambda path: {}), (catalog, "family_options", lambda *args: {}),
                (catalog, "official_rows", lambda *args: []), (experimental.cores, "natives", lambda *args: [])):
            patcher = patch.object(owner, name, value)
            patcher.start()
            self.addCleanup(patcher.stop)

    def source(self, core, commit=NEW):
        self.found[core] = replace(target(core, commit, NES + core), port=True)

    def run_once(self, **kwargs):
        kwargs.setdefault("force", True)
        feed = experimental.Feed(self.home, "key", "certificate", "root", "host")
        experimental.run(self.home, feed, **kwargs)
        return feed.state["cells"]

    def test_each_core_is_published_by_itself(self):
        self.source("mister.nes")
        self.source("mister.gba")
        self.broken.add("mister.gba")
        cells = self.run_once()
        self.assertEqual(self.live, {"mister.nes": NEW})
        self.assertEqual(cells["mister.gba"]["tried"]["count"], 1)
        self.assertFalse(cells["mister.gba"]["tried"]["transient"])
        # A core that stops building keeps its last build in the feed.
        self.source("mister.nes", NEWER)
        self.source("mister.gba", NEWER)
        self.broken = {"mister.nes"}
        self.run_once()
        self.assertEqual(self.live, {"mister.nes": NEW, "mister.gba": NEWER})
        self.assertEqual(len(list((self.home / "builds").iterdir())), 2)

    def test_a_pass_builds_every_moved_core(self):
        for core in ("mister.gba", "mister.nes", "mister.snes"):
            self.source(core)
        self.run_once(jobs=2)
        self.assertEqual(set(self.live), {"mister.gba", "mister.nes", "mister.snes"})
        self.assertEqual(sorted(self.builds), ["mister.gba", "mister.nes", "mister.snes"])

    def test_an_unchanged_core_is_skipped_on_the_next_pass(self):
        self.source("mister.nes")
        self.run_once()
        self.builds.clear()
        with patch.object(experimental, "build", side_effect=AssertionError("built again")):
            self.run_once()
        self.assertEqual(self.builds, [])
        self.assertEqual(self.live, {"mister.nes": NEW})

    def test_a_failed_commit_is_recorded_and_not_retried(self):
        self.source("mister.nes")
        self.broken.add("mister.nes")
        cells = self.run_once()
        self.assertEqual(cells["mister.nes"]["tried"]["count"], 1)
        self.builds.clear()
        self.broken.clear()
        cells = self.run_once()
        self.assertEqual(self.builds, [])
        self.assertIsNone(self.live)
        self.assertEqual(cells["mister.nes"]["tried"]["count"], 1)
        cells = self.run_once(retry=["mister.nes"])
        self.assertEqual(self.live, {"mister.nes": NEW})

    def test_a_transient_failure_is_retried_once_then_recorded(self):
        self.source("mister.nes")
        self.transient.add("mister.nes")
        cells = self.run_once()
        self.assertEqual(self.builds, ["mister.nes", "mister.nes"])
        self.assertEqual(cells["mister.nes"]["tried"]["count"], 2)
        self.assertTrue(cells["mister.nes"]["tried"]["transient"])
        self.builds.clear()
        cells = self.run_once()
        self.assertEqual(self.builds, [])
        self.assertEqual(cells["mister.nes"]["tried"]["count"], 2)

    def test_a_wrapped_ssh_failure_is_retried_once(self):
        self.source("mister.nes")

        def build_checked(sha, recipe, root, log, seconds, native, pin, label=None):
            self.builds.append(recipe.core_id)
            error = ValueError("build ended with 255; build log " + str(log))
            error.returncode = 255
            raise error

        with patch.object(experimental.nq, "build_checked", build_checked):
            cells = self.run_once()
        self.assertEqual(self.builds, ["mister.nes", "mister.nes"])
        self.assertEqual(cells["mister.nes"]["tried"]["count"], 2)
        self.assertTrue(cells["mister.nes"]["tried"]["transient"])

    def test_a_transient_failure_that_clears_on_retry_is_published(self):
        self.source("mister.nes")
        attempts = {"n": 0}

        def build_checked(sha, recipe, root, log, seconds, native, pin, label=None):
            attempts["n"] += 1
            self.builds.append(recipe.core_id)
            if attempts["n"] == 1:
                raise ConnectionError("connection refused")
            root.mkdir()
            commit = self.found[recipe.core_id].commit
            (root / "prepared.json").write_text(json.dumps(dict(package_id=recipe.core_id + commit[0])))
            (root / "core.fcore").write_text(commit)
            (root / "core.fcore").chmod(0o444)

        with patch.object(experimental.nq, "build_checked", build_checked):
            cells = self.run_once()
        self.assertEqual(self.live, {"mister.nes": NEW})
        self.assertNotIn("tried", cells["mister.nes"])
        self.assertEqual(attempts["n"], 2)

    def test_a_replaced_build_is_deleted(self):
        self.source("mister.nes")
        self.run_once()
        self.source("mister.nes", NEWER)
        self.run_once()
        self.assertEqual(self.live, {"mister.nes": NEWER})
        self.assertEqual([p.name for p in (self.home / "builds").iterdir()],
                         [f"mister.nes-{NEWER[:12]}-mister.nesc"])

    def test_a_package_that_cannot_be_published_leaves_the_feed_alone(self):
        self.source("mister.nes")
        self.run_once()
        self.source("mister.nes", NEWER)
        self.unpublishable.add(NEWER)
        cells = self.run_once()
        self.assertEqual(self.live, {"mister.nes": NEW})
        self.assertEqual((cells["mister.nes"]["built"]["commit"], cells["mister.nes"]["tried"]["error"]),
                         (NEW, "bad row"))

    def test_a_failed_upload_is_sent_by_the_next_run_without_a_build(self):
        self.source("mister.nes")
        self.down = True
        with self.assertRaises(subprocess.CalledProcessError):
            self.run_once()
        self.down = False
        with patch.object(experimental, "build", side_effect=AssertionError("built again")):
            self.run_once()
        self.assertEqual(self.live, {"mister.nes": NEW})

    def test_a_fresh_push_goes_before_the_first_round(self):
        for core in ("mister.gba", "mister.nes", "mister.snes"):
            self.source(core)
        started = []
        real_build = experimental.build

        def track(home, sha, target, row):
            started.append(target.core)
            return real_build(home, sha, target, row)

        with patch.object(experimental, "build", side_effect=track):
            self.run_once(jobs=1)
        self.assertEqual(started[0], "mister.gba")
        self.source("mister.snes", NEWER)
        started.clear()
        with patch.object(experimental, "build", side_effect=track):
            self.run_once(jobs=1)
        self.assertEqual(started, ["mister.snes"])

    def test_new_cores_take_turns_by_repository(self):
        started = []
        real_build = experimental.build

        def track(home, sha, target, row):
            started.append(target.core)
            return real_build(home, sha, target, row)

        for core in ("fes.amiga", "fes.amiga-600", "fes.amiga-cd32"):
            self.found[core] = replace(target(core, NEW, "https://github.com/fes-system/fes-amiga"), port=True)
        self.source("mister.nes")
        with patch.object(experimental, "build", side_effect=track):
            self.run_once(jobs=2)
        self.assertEqual(started[:2], ["fes.amiga", "mister.nes"])
        self.assertEqual(set(self.live), {"fes.amiga", "fes.amiga-600", "fes.amiga-cd32", "mister.nes"})

    def test_a_core_leaves_the_feed_only_when_it_is_no_longer_listed(self):
        self.source("mister.nes")
        self.source("mister.gba")
        self.run_once()
        self.unread = {self.found.pop("mister.gba").repo}
        self.run_once()
        self.assertEqual(set(self.live), {"mister.nes", "mister.gba"})
        self.unread = set()
        self.run_once()
        self.assertEqual((set(self.live), self.gone), ({"mister.nes"}, ["cores/de25_nano/mister.gba"]))
        self.found = {}
        self.run_once()
        self.assertEqual((self.live, self.gone), ({}, ["cores/de25_nano/mister.nes"]))

    def test_a_family_that_cannot_be_read_does_not_stop_the_rest(self):
        self.source("mister.nes")
        self.source("fes.amiga")
        self.run_once()
        self.source("mister.nes", NEWER)
        self.source("fes.amiga", NEWER)
        native = experimental.cores.Native("amiga", self.found["fes.amiga"].repo, NEWER)
        with patch.object(experimental.cores, "natives", lambda *args: [native]), \
                patch.object(experimental.catalog, "family_options", side_effect=ValueError("offline")):
            self.run_once()
        self.assertEqual(self.live, {"mister.nes": NEWER, "fes.amiga": NEW})

    def test_a_pass_inside_the_minimum_gap_does_not_build(self):
        self.source("mister.nes")
        self.run_once()
        self.source("mister.nes", NEWER)
        feed = experimental.Feed(self.home, "key", "certificate", "root", "host")
        experimental.run(self.home, feed, force=False)
        self.assertEqual(self.live, {"mister.nes": NEW})
        experimental.run(self.home, experimental.Feed(self.home, "key", "certificate", "root", "host"),
                         force=True)
        self.assertEqual(self.live, {"mister.nes": NEWER})


if __name__ == "__main__":
    unittest.main()
