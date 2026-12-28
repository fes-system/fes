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


NES = "https://github.com/fes-system/NES_MiSTer"
OLD, NEW, NEWER = "a" * 40, "b" * 40, "c" * 40
HOUR = experimental.RETRY_SECONDS


def target(core="fes.pcxt-dos", commit=NEW, repo="", pinned=OLD):
    recipe = replace(experimental.recipes.recipe_for("fes.pcxt-dos", board="de25-nano"), core_id=core)
    return experimental.Target(recipe, commit, pinned, repo)


class WantedTest(unittest.TestCase):
    def wanted(self, target, cell=None, nightly=None, now=0):
        return experimental.wanted(target, cell or {}, nightly, now)

    def test_a_repository_core_builds_when_its_branch_moves(self):
        port = target("mister.nes", repo=NES)
        built = dict(repo=NES, commit=NEW)
        self.assertTrue(self.wanted(port))
        self.assertFalse(self.wanted(port, dict(built=built)))
        self.assertTrue(self.wanted(replace(port, commit=NEWER), dict(built=built)))
        # The family left fes for a repository of its own.
        self.assertTrue(self.wanted(port, dict(built=dict(repo="", commit=NEW))))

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

    def test_a_failed_commit_is_tried_three_times_an_hour_apart(self):
        port = target("mister.nes", repo=NES)

        def tried(count, at=0):
            return dict(tried=dict(repo=NES, commit=NEW, count=count, at=at))
        self.assertFalse(self.wanted(port, tried(1), now=HOUR - 1))
        self.assertTrue(self.wanted(port, tried(1), now=HOUR))
        self.assertFalse(self.wanted(port, tried(3), now=100 * HOUR))
        # A new commit starts again at once.
        self.assertTrue(self.wanted(replace(port, commit=NEWER), tried(3)))


class SpareSlotsTest(unittest.TestCase):
    def test_one_free_slot_is_left(self):
        for fits, spare in (((1, 2), 2), ((1, 0), 0), ((0, 0), 0)):
            # A free slot on a host that can't take the build doesn't count.
            answer = dict(probes=[dict(free=3, fits=count) for count in fits] + [dict(free=1), dict(error="unreachable")])
            with patch.object(experimental.subprocess, "check_output", return_value=json.dumps(answer)):
                self.assertEqual(experimental.spare_slots(), spare)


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
        self.unpublishable = set()  # Packages the publisher refuses.
        self.live, self.gone, self.down = None, [], False
        self.official = {}
        self.spare = 9  # Quartus slots the job may take without filling the pool.

        def targets(home, sha, registry, commits, unread):
            (home / "assemblies").mkdir(exist_ok=True)
            return dict(self.found), self.unread

        def build_checked(sha, recipe, root, log, seconds, native, pin):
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
                (experimental, "spare_slots", lambda: self.spare),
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
        # A core that stops building keeps its last build in the feed.
        self.source("mister.nes", NEWER)
        self.source("mister.gba", NEWER)
        self.broken = {"mister.nes"}
        self.run_once()
        self.assertEqual(self.live, {"mister.nes": NEW, "mister.gba": NEWER})
        self.assertEqual(len(list((self.home / "builds").iterdir())), 2)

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
        self.run_once(jobs=2)
        self.assertEqual(set(self.live), {"mister.gba", "mister.nes"})
        self.source("mister.gba", NEWER)
        self.run_once(jobs=1)
        self.assertEqual(self.live, {"mister.gba": NEWER, "mister.nes": NEW})
        self.run_once(jobs=1)
        self.assertEqual(set(self.live), {"mister.gba", "mister.nes", "mister.snes"})

    def test_a_failed_commit_waits_behind_the_first_round(self):
        for core in ("mister.gba", "mister.nes"):
            self.source(core)
        self.broken.add("mister.gba")
        self.run_once(jobs=1)
        self.broken.clear()
        with patch.object(experimental, "RETRY_SECONDS", 0):
            self.run_once(jobs=1)
            self.assertEqual(set(self.live), {"mister.nes"})
            self.run_once(jobs=1)
        self.assertEqual(set(self.live), {"mister.gba", "mister.nes"})

    def test_only_a_fresh_push_takes_the_last_free_slot(self):
        for core in ("mister.gba", "mister.nes", "mister.snes"):
            self.source(core)
        self.spare = 0
        self.run_once()
        self.assertIsNone(self.live)
        self.source("mister.snes", NEWER)
        self.run_once()
        self.assertEqual(self.live, {"mister.snes": NEWER})
        self.spare = 1
        self.run_once()
        self.assertEqual(set(self.live), {"mister.gba", "mister.snes"})

    def test_new_cores_take_turns_by_repository(self):
        for core in ("fes.amiga", "fes.amiga-600", "fes.amiga-cd32"):
            self.found[core] = replace(target(core, NEW, "https://github.com/fes-system/fes-amiga"), port=True)
        self.source("mister.nes")
        self.run_once(jobs=2)
        self.assertEqual(set(self.live), {"fes.amiga", "mister.nes"})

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


if __name__ == "__main__":
    unittest.main()
