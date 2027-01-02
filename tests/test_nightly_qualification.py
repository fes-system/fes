from dataclasses import replace
from contextlib import redirect_stderr, redirect_stdout
import io
import os
import json
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import threading
import time
import unittest
from unittest.mock import Mock, patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))
import nightly_qualification as nightly


COMPATIBLE = {"abi": {"id": "fes.application", "major": 1, "minor": 0}, "interfaces": [],
              "target": {"platform": "de10_nano", "programming_profile": "fes-gp-v1"}}


def SOURCE_KEY(source, recipe):
    return nightly.acceptance_key("a fixed package build", recipe)


class BuildLogTest(unittest.TestCase):
    """Each build runs the tree's own core_dev and writes to its own log."""

    def build(self, script):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        root = Path(temporary.name)
        (root / "tree/scripts").mkdir(parents=True)
        (root / "tree/scripts/core_dev.py").write_text(
            "import json, pathlib, sys\nout = pathlib.Path(sys.argv[-1])\nout.mkdir()\n" + script)
        self.log = root / "logs/de10-nano-fes.pong.log"
        self.stderr = io.StringIO()
        with redirect_stderr(self.stderr):
            return nightly.build_package("1" * 40, nightly.recipes.recipe_for("fes.pong"), root / "result", self.log,
                                         60, {"tree": root / "tree"})

    def test_local_prepare_uses_private_packages_and_shared_tools(self):
        with patch.dict(os.environ, FES_CACHE_ROOT="/shared", FES_ARTIFACT_CACHE_ROOT="/pr/archives"):
            self.build("import os\n"
                       "assert os.environ['FES_CACHE_ROOT'] == '/shared'\n"
                       "assert pathlib.Path(os.environ['FES_ARTIFACT_CACHE_ROOT']) == out.parent / 'core-packages'\n"
                       "(out / 'prepared.json').write_text('{}')\n")

    def test_output_goes_to_the_log_and_not_the_job(self):
        result = self.build("print('route ok', sys.argv[1:6])\n"
                            "(out / 'prepared.json').write_text(json.dumps({'core_id': 'fes.pong'}))\n")
        self.assertEqual(result, {"core_id": "fes.pong"})
        self.assertIn("route ok ['prepare', '--board', 'de10-nano', '--core', 'fes.pong']", self.log.read_text())
        self.assertEqual(self.stderr.getvalue(), "")

    def test_failure_names_its_reason_and_repeats_the_end_of_the_log(self):
        with self.assertRaisesRegex(ValueError, "recipe failed; build log .*de10-nano-fes.pong.log"):
            self.build("for n in range(200): print('line', n)\nprint('setup slack -0.561', file=sys.stderr)\n"
                       "(out / 'failure.json').write_text(json.dumps({'error': 'selected fes.pong recipe failed'}))\n"
                       "sys.exit(1)\n")
        shown = self.stderr.getvalue()
        self.assertIn("de10-nano/fes.pong build| setup slack -0.561", shown)
        self.assertIn("build| line 199", shown)
        self.assertNotIn("build| line 5\n", shown)
        self.assertIn("line 5\n", self.log.read_text())

    def test_failure_without_a_recorded_reason_gives_the_exit_code(self):
        with self.assertRaisesRegex(ValueError, "build ended with 3") as raised:
            self.build("sys.exit(3)\n")
        self.assertEqual(raised.exception.returncode, 3)

    def test_ssh_style_exit_keeps_the_return_code(self):
        with self.assertRaisesRegex(ValueError, "build ended with 255") as raised:
            self.build("sys.exit(255)\n")
        self.assertEqual(raised.exception.returncode, 255)


class RemoteBuildTest(unittest.TestCase):
    """A DE25 cell is prepared on a Quartus host through quartus_jobs remote."""

    def command(self, core="fes.pcxt-dos", native=None):
        recipe = nightly.recipes.recipe_for(core, board="de25-nano")
        argv = nightly.remote_build("1" * 40, recipe, Path("/store/tmp/result"), 7200, native)
        split = argv.index("--")
        self.assertEqual(argv[split + 1:-1], ["bash", "-c"])
        # Without the producer's own line, which the Quartus lease guard refuses to start here.
        self.assertEqual(subprocess.run(["bash", "-n", "-c", argv[-1].rpartition("\n")[0]]).returncode, 0)
        return argv[:split], argv[-1]

    def test_it_uses_a_local_host_and_copies_the_package_back(self):
        options, script = self.command()
        self.assertNotIn("--burst", options)  # Cloud time needs Deano's word.
        for name, value in (("--host", "auto"), ("--commit", "1" * 40), ("--cap-minutes", "120"),
                            ("--fetch", "/store/tmp/result"), ("--needs-vendor", "de25")):
            self.assertEqual(options[options.index(name) + 1], value)
        self.assertNotIn("--needs-toolchain", options)
        self.assertEqual(options[options.index("--label") + 1], "nightly-fes.pcxt-dos")
        self.assertIn("core_dev.py prepare --board de25-nano --core fes.pcxt-dos --output '{run}/package'", script)
        # Keep the authenticated toolchain and downloads shared.
        run = "/data/projects/fes-quartus/runs/one"
        shown = subprocess.check_output(["bash", "-c", script.replace("{run}", run).split("cd ../..")[0]
                                         + 'echo "$FES_CORE_TOOLCHAIN_ROOT $FES_CACHE_ROOT"'], text=True,
                                        env=dict(os.environ, QUARTUS_ROOTDIR="/q", FES_TOOLCHAIN_CACHE_ROOT="/tools",
                                                 FES_CACHE_ROOT="/shared"))
        self.assertEqual(shown.split(), ["/tools", "/data/projects/fes-quartus/nightly-cache"])
        self.assertNotIn("FES_DISTRIBUTION", script)

    def test_pcp5_cannot_reuse_a_pull_requests_packages_on_the_same_host(self):
        _, script = self.command("fes.pcp5")
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            shared = root / "nightly-cache/core-packages"
            shared.mkdir(parents=True)
            (shared / "pr-package").touch()
            env = dict(os.environ, QUARTUS_ROOTDIR="/q", FES_TOOLCHAIN_CACHE_ROOT="/tools",
                       FES_ARTIFACT_CACHE_ROOT=str(shared))
            for job in ("first", "retry"):
                run = root / "runs" / job
                run.mkdir(parents=True)
                preamble = script.replace("{run}", str(run)).split("cd ../..")[0]
                cache = subprocess.check_output(["bash", "-c", preamble + 'echo "$FES_ARTIFACT_CACHE_ROOT"'],
                                                text=True, env=env)
                self.assertEqual(Path(cache.strip()), run / "core-packages")
                (run / "core-packages").mkdir()
            self.assertTrue((shared / "pr-package").exists())

    def test_a_yosys_front_end_needs_a_host_with_that_toolchain(self):
        options, _ = self.command("fes.pc386")
        self.assertEqual(options[options.index("--needs-toolchain") + 1], "pc386")

    def test_a_native_cell_is_assembled_on_the_host(self):
        _, script = self.command(native=dict(repo="https://github.com/fes-system/fes-demo", commit="c" * 40))
        self.assertIn("native_core.py assemble --repo https://github.com/fes-system/fes-demo --commit "
                      + "c" * 40 + " --output '{run}/assembled'\ncd {run}/assembled\n", script)

    def test_a_pin_is_moved_on_the_host_before_the_build(self):
        recipe = nightly.recipes.recipe_for("fes.pcxt-dos", board="de25-nano")
        script = nightly.remote_build("1" * 40, recipe, Path("/store/tmp/result"), 7200,
                                      pin=("https://github.com/fes-system/NES_MiSTer", "c" * 40))[-1]
        self.assertIn("cores.py pin --repo https://github.com/fes-system/NES_MiSTer --commit " + "c" * 40
                      + "\nexec python3 scripts/core_dev.py prepare", script)

    def test_a_distribution_is_checked_out_at_its_own_commit(self):
        with tempfile.TemporaryDirectory() as directory, \
                patch.object(nightly.cores, "DISTRIBUTION", Path(directory)):
            for args in (["init", "-q"], ["remote", "add", "origin", "https://example.invalid/distribution"],
                         ["-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q",
                          "--allow-empty", "-m", "pins"]):
                subprocess.run(["git", "-C", directory, *args], check=True)
            head = subprocess.check_output(["git", "-C", directory, "rev-parse", "HEAD"], text=True).strip()
            _, script = self.command()
            self.assertIn("https://example.invalid/distribution " + head, script)
            self.assertIn("export FES_DISTRIBUTION={run}/distribution", script)
            (Path(directory) / "cores.toml").write_text("changed")
            with self.assertRaisesRegex(ValueError, "clean distribution"):
                self.command()


class NightlyTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.store = Path(temporary.name)
        self.sha = "1" * 40
        self.release = dict(board="de10-nano", cores=["fes.menu", "fes.pong"], software_sha256="a" * 64)
        self.config = {"releases": {"kit": self.release}}
        self.keys = {core: core for core in self.release["cores"]}
        self.built = []
        self.families = dict.fromkeys(("menu", "application", "pong"), "success")
        quiet_output = redirect_stdout(io.StringIO())
        quiet_output.__enter__()
        self.addCleanup(quiet_output.__exit__, None, None, None)
        quiet = redirect_stderr(io.StringIO())
        quiet.__enter__()
        self.addCleanup(quiet.__exit__, None, None, None)
        self.patch(nightly, "git", side_effect=lambda *args: self.sha if args[0] == "rev-parse" else "")
        self.patch(nightly.subprocess, "run", wraps=subprocess.run,
                   side_effect=lambda argv, **kw: subprocess.CompletedProcess(argv, 0)
                   if argv[0] == "git" else self.fail("unexpected external command"))
        self.patch(nightly.recipes, "load_recipes", side_effect=lambda board: {
            core: nightly.recipes.recipe_for(core) for core in ("fes.menu", "fes.pong")} if board == "de10-nano" else {})
        # Commits (by fixture SHA) that changed something each core owns.
        self.changes = {}
        self.patch(nightly.core_ownership, "owned_changes", side_effect=lambda recipe, built, head, root: [
            "owned@" + change for change in self.changes.get(recipe.core_id, ()) if built < change <= head])
        self.manifest = dict(COMPATIBLE)
        self.patch(nightly, "package_manifest", side_effect=self.package_manifest)
        self.build = self.prepare
        self.patch(nightly, "build_package", side_effect=self.build_package)
        self.natives = []
        self.patch(nightly.cores, "natives", side_effect=lambda: self.natives)

    def package_manifest(self, directory):
        (directory / "core.fcore").stat()  # The real reader opens the archive.
        return self.manifest

    def patch(self, obj, name, **kwargs):
        p = patch.object(obj, name, **kwargs)
        self.addCleanup(p.stop)
        return p.start()

    def build_package(self, sha, recipe, output, log, seconds, native=None, pin=None, label=None):
        main = self.sha
        if native:
            self.sha = native["assembled"]
        try:
            receipt = self.build(recipe.core_id, output, recipe.board)
            return self.bind_native(output, receipt, recipe, native) if native else receipt
        finally:
            self.sha = main

    def bind_native(self, folder, receipt, recipe, native):
        """Make a prepared package say what a family's own tree records, as core_dev does there."""
        manifest = (f'[core]\nid = "{recipe.core_id}"\n'
                    f'[target]\nplatform = "{recipe.board.replace("-", "_")}"\n'
                    f'[build]\nrepository = "{native["repo"]}"\nrevision = "{native["assembled"]}"\n').encode()
        with tarfile.open(folder / "core.fcore", "w") as stream:
            for name, data in {"manifest.toml": manifest, "core.rbf": self.keys[recipe.core_id].encode()}.items():
                info = tarfile.TarInfo(name)
                info.size = len(data)
                stream.addfile(info, io.BytesIO(data))
        archive = (folder / "core.fcore").read_bytes()
        receipt["archive"].update(size=len(archive), sha256=nightly.digest(archive))
        receipt["selection"]["manifest_sha256"] = nightly.digest(manifest)
        sidecar = nightly.encoded(dict(
            format=1, selected_repository=native["repo"], selected_revision=native["assembled"],
            selected_source_path="sources/misteross", original_repository=native["repo"],
            original_revision=native["assembled"], original_source_path="sources/misteross",
            functional_inputs_sha256="f" * 64, original_record_sha256="1" * 64, selected_record_sha256="2" * 64,
            package_id=receipt["package_id"], core_rbf_sha256=receipt["selection"]["payload_sha256"]))
        (folder / "selection.provenance.json").write_bytes(sidecar)
        receipt.update(format=2, source_selection=dict(path="selection.provenance.json", sha256=nightly.digest(sidecar)))
        (folder / "prepared.json").write_bytes(nightly.encoded(receipt))
        return receipt

    def prepare(self, core, folder, board):
        self.built.append((self.sha, core))
        folder.mkdir()
        members = {"manifest.toml": core.encode(), "core.rbf": self.keys[core].encode()}
        archive = folder / "core.fcore"
        with tarfile.open(archive, "w") as stream:
            for name, data in members.items():
                info = tarfile.TarInfo(name)
                info.size = len(data)
                stream.addfile(info, io.BytesIO(data))
        package = nightly.digest(archive.read_bytes())
        payload = nightly.digest(members["core.rbf"])
        selection = (f'format = 2\nkind = "core-package"\ncore_id = "{core}"\npackage_id = "{package}"\n'
                     f'payload_sha256 = "{payload}"\nmisteross_revision = "{self.sha}"\n'
                     f'mister_packages_revision = "{self.sha}"\n').encode()
        (folder / "selection.toml").write_bytes(selection)
        receipt = dict(format=1, core_id=core, package_id=package,
                       archive=dict(path=archive.name, size=archive.stat().st_size, sha256=package),
                       sources=dict.fromkeys(["FogCast", "misteross", "mister-packages", "libmister-runtime"], self.sha),
                       selection=dict(path="selection.toml", sha256=nightly.digest(selection),
                                      manifest_sha256=nightly.digest(members["manifest.toml"]), payload_sha256=payload))
        (folder / "prepared.json").write_bytes(nightly.encoded(receipt))
        return receipt

    def run_batch(self):
        receipt = self.store / "simulation-fixture.json"
        receipt.write_bytes(nightly.encoded(dict(dict(main=self.sha, producers_sha=self.sha,
                                                      families=self.families,
                                                      run_url="https://github.com/fes-system/fes/actions/runs/1/attempts/1"),
                                                 **getattr(self, "receipt_extra", {}))))
        return nightly.batch(self.store, self.sha, self.config, receipt)

    def requests(self):
        return [(p.name, nightly.read(p)["request"]) for p in (self.store / "requests").iterdir()]

    def answer(self, identity, outcome="PASS", kit="B"):
        evidence = self.store / "test-evidence"
        evidence.write_text("synthetic evidence for " + identity)
        verdict = self.store / "test-verdict"
        verdict.write_bytes(nightly.encoded(dict(request_sha256=identity, verdict=outcome, kit=kit,
                                                 restored=True, evidence_sha256=nightly.digest(evidence.read_bytes()))))
        nightly.record_verdict(self.store, verdict, evidence)

    def test_superseded_gate_reuses_only_the_exact_staged_candidate(self):
        self.run_batch()
        binding, original = next((b, r) for b, r in self.requests() if r["core"] == "fes.menu")
        recipe = nightly.recipes.recipe_for("fes.menu")
        args = self.store, self.sha, recipe, original["build"], original["inputs"], None
        builds = list(self.built)
        self.sha = "2" * 40  # Later corrected policy, same staged artifact.
        replacement = nightly.spool(self.store, nightly.stage(*args, replaces=binding))
        request = nightly.read(self.store / "requests" / replacement)["request"]
        self.assertEqual(request, dict(original, replaces=binding, policy_main=self.sha))
        self.assertNotEqual(binding, replacement)
        self.answer(replacement)
        obj = nightly.accept_staged(self.store, nightly.stage(*args, replaces=binding), None)
        self.assertEqual(nightly.read(self.store / "objects" / obj / "qualification.json")["request"], request)
        with self.assertRaisesRegex(ValueError, "candidate missing"):
            nightly.stage(*args[:3], "missing", "missing", None, replaces=binding)
        self.assertEqual(self.built, builds)

    def test_superseded_gate_replaces_a_retained_package_request(self):
        self.run_batch()
        binding, original = next((b, r) for b, r in self.requests() if r["core"] == "fes.menu")
        # Re-spool the staged request as a retained-package request under an older policy.
        retained = dict(original, policy_main="4" * 40)
        binding = nightly.digest(nightly.encoded(retained))
        nightly.write(self.store / "requests" / binding, nightly.encoded(dict(request=retained, locations={})))
        recipe = nightly.recipes.recipe_for("fes.menu")
        args = self.store, original["main"], recipe, original["build"], original["inputs"], None
        self.sha = "2" * 40  # Corrected policy.
        replacement = nightly.spool(self.store, nightly.stage(*args, replaces=binding))
        request = nightly.read(self.store / "requests" / replacement)["request"]
        self.assertEqual(request, dict(original, replaces=binding, policy_main=self.sha))

    def test_reused_package_names_its_recorded_revision(self):
        older = "9" * 40
        self.manifest = dict(COMPATIBLE, build={"revision": older})
        self.patch(nightly, "is_ancestor", side_effect=lambda a, b: (a, b) == (older, self.sha))
        self.run_batch()
        requests = [r for _b, r in self.requests()]
        self.assertTrue(requests)
        for request in requests:
            self.assertEqual((request["main"], request["package_revision"]), (self.sha, older))

    def test_package_revision_outside_the_nightly_main_is_refused(self):
        self.manifest = dict(COMPATIBLE, build={"revision": "9" * 40})
        self.patch(nightly, "is_ancestor", return_value=False)
        self.run_batch()
        self.assertEqual(self.requests(), [])
        cells = nightly.read(self.store / "state.json")["cells"]
        self.assertTrue(all("outside the nightly main" in c["pending"]["error"] for c in cells.values()))

    def test_rejected_package_does_not_poison_a_retry_of_the_same_main(self):
        self.manifest = dict(COMPATIBLE, build={"revision": "9" * 40})
        self.patch(nightly, "is_ancestor", return_value=False)
        self.run_batch()
        self.assertFalse(self.requests())
        self.assertEqual(list((self.store / "candidates").iterdir()), [])
        before = len(self.built)
        self.manifest = dict(COMPATIBLE, build={"revision": self.sha})
        self.run_batch()
        self.assertGreater(len(self.built), before)
        self.assertTrue(self.requests())

    def test_retry_ignores_legacy_pr_candidate_but_keeps_its_evidence(self):
        recipe = nightly.recipes.recipe_for("fes.pong")
        folder = self.store / "candidates"
        folder.mkdir(exist_ok=True)
        old = nightly.candidate_path(self.store, recipe, nightly.build_identity(self.sha, recipe), None)
        self.prepare(recipe.core_id, old, recipe.board)
        original = (old / "core.fcore").read_bytes()
        outside = dict(COMPATIBLE, build={"revision": "9" * 40})
        nightly.package_manifest.side_effect = lambda path: outside if path == old else COMPATIBLE
        self.patch(nightly, "is_ancestor", return_value=False)
        self.built.clear()
        self.run_batch()
        self.assertIn((self.sha, recipe.core_id), self.built)
        self.assertTrue(any(r["core"] == recipe.core_id for _, r in self.requests()))
        self.assertEqual((old / "core.fcore").read_bytes(), original)
        self.built.clear()
        self.run_batch()
        self.assertEqual(self.built, [])

    def test_package_built_at_the_nightly_main_names_no_separate_revision(self):
        self.manifest = dict(COMPATIBLE, build={"revision": self.sha})
        self.run_batch()
        self.assertTrue(all("package_revision" not in r for _b, r in self.requests()))

    def test_fes_nightly_requests_name_no_distribution(self):
        self.run_batch()
        self.assertTrue(self.requests())
        self.assertTrue(all("distribution" not in r for _b, r in self.requests()))

    def test_a_distribution_request_names_the_pins_of_its_candidates_receipt(self):
        self.receipt_extra = dict(
            run_url="https://github.com/fes-system/fes-distribution/actions/runs/2/attempts/1",
            fes_run_url="https://github.com/fes-system/fes/actions/runs/1/attempts/1", distribution="d" * 40)
        # The distribution checkout has moved on since; the receipt's pins built the candidate.
        self.patch(nightly, "distribution_commit", return_value="e" * 40)
        self.run_batch()
        self.assertTrue(self.requests())
        self.assertTrue(all(r["distribution"] == "d" * 40 for _b, r in self.requests()))

    def pin_family(self, commit="c" * 40, assembled="a" * 40, fes_ref="1" * 40):
        """Pin a native family 'demo' whose one core builds in a fake assembled tree."""
        self.natives = [nightly.cores.Native("demo", "https://github.com/fes-system/fes-demo", commit)]
        self.assembled = assembled
        self.keys["fes.demo"] = "demo@" + assembled
        tree = self.store.parent / "assembled-tree"
        self.patch(nightly, "assembled_tree", side_effect=lambda store, native: (tree, dict(
            fes_ref=fes_ref, assembled_commit=self.assembled, repository=native.repo, commit=native.commit)))
        demo = replace(nightly.recipes.recipe_for("fes.pong"), core_id="fes.demo")
        self.patch(nightly, "native_recipes", side_effect=lambda tree, board: {
            "fes.demo": demo} if board == "de10-nano" else {})
        self.patch(nightly.cores.core_family, "load", return_value=dict(
            cores=("fes.demo",), simulations={"demo": {"full": ("sim-fes-demo",)}}))
        self.families["demo"] = "success"
        return demo

    def demo_requests(self):
        return [(i, r) for i, r in self.requests() if r.get("core") == "fes.demo"]

    def test_native_cell_builds_in_its_assembled_tree_and_kit_runs_main(self):
        self.pin_family()
        self.assertEqual(self.run_batch(), 1)
        ((_, request),) = self.demo_requests()
        self.assertEqual(request["main"], self.sha)
        self.assertEqual(request["native"], dict(repo="https://github.com/fes-system/fes-demo", commit="c" * 40,
                                                 fes_ref="1" * 40, assembled="a" * 40))
        self.assertNotIn("package_revision", request)
        self.assertIn(("a" * 40, "fes.demo"), self.built)
        cell = nightly.read(self.store / "state.json")["cells"]["de10-nano/fes.demo"]
        self.assertEqual((cell["pending"]["base"]["built"], cell["pending"]["base"]["native"]["commit"]),
                         ("a" * 40, "c" * 40))

    def test_a_native_recipe_may_name_a_check_that_fes_has(self):
        demo = self.pin_family()
        for check, error in (("scripts/pcxt_dos_hil_acceptance.py", None), ("scripts/gone.py", "no HIL check")):
            self.patch(nightly, "native_recipes", side_effect=lambda tree, board: {
                "fes.demo": replace(demo, hil_check=check)} if board == "de10-nano" else {})
            cells, errors = nightly.native_cells(self.store, self.sha, {board: {} for board in nightly.recipes.BOARDS})
            with self.subTest(check):
                if error:
                    self.assertIn(error, errors["demo"])
                else:
                    self.assertEqual((list(cells), errors), (["de10-nano/fes.demo"], {}))

    def test_native_retry_keeps_the_receipts_main_and_distribution(self):
        self.pin_family()
        self.receipt_extra = dict(
            run_url="https://github.com/fes-system/fes-distribution/actions/runs/2/attempts/1",
            fes_run_url="https://github.com/fes-system/fes/actions/runs/1/attempts/1", distribution="d" * 40)
        self.assertEqual(self.run_batch(), 1)
        ((binding, request),) = self.demo_requests()
        builds = list(self.built)
        # Another night moved both pins while the same package was in the kit queue.
        self.sha = "2" * 40
        self.receipt_extra["distribution"] = "e" * 40
        self.assertEqual(self.run_batch(), 1)
        self.assertEqual(self.built, builds)
        self.assertEqual(self.demo_requests(), [(binding, request)])
        self.answer(binding)
        self.run_batch()
        cell = nightly.read(self.store / "state.json")["cells"]["de10-nano/fes.demo"]
        self.assertEqual(cell["main"], self.sha)
        self.assertNotIn("pending", cell)

    def test_native_retry_uses_the_new_hil_policy_on_the_original_simulation(self):
        demo = self.pin_family()
        self.seed()
        ((binding, request),) = self.demo_requests()
        builds = list(self.built)
        changed = replace(demo, hil_kits=("A",))
        self.patch(nightly, "native_recipes", side_effect=lambda tree, board: {
            "fes.demo": changed} if board == "de10-nano" else {})
        policy, self.sha = "2" * 40, "3" * 40
        self.patch(nightly, "git", side_effect=lambda *args: {"rev-parse": self.sha, "rev-list": policy}.get(args[0], ""))
        self.patch(nightly, "is_ancestor", side_effect=lambda older, newer: older <= newer)
        self.assertEqual(self.run_batch(), 1)
        self.assertEqual(self.built, builds)
        ((_, retry),) = [(b, r) for b, r in self.demo_requests() if b != binding]
        self.assertEqual(retry["hil"]["kits"], ["A"])
        self.assertEqual((retry["main"], retry.get("policy_main")), (request["main"], policy))
        self.assertEqual(retry["simulations_sha256"], request["simulations_sha256"])
        self.assertEqual(retry["native"], request["native"])

    def test_native_retry_rejects_an_invalid_simulation_main_before_spooling(self):
        recipe = self.pin_family()
        self.assertEqual(self.run_batch(), 1)
        ((binding, request),) = self.demo_requests()
        native = request["native"]
        candidate = nightly.candidate_path(self.store, recipe, request["build"], native)
        path = candidate / "simulations.json"
        original = nightly.read(path)
        # A retained receipt must have run on the nightly lineage, at or
        # after the family's FES pin and no later than the current main.
        self.patch(nightly, "is_ancestor", side_effect=lambda older, newer: older <= newer)
        for main, producer in [(None, None), ("bad", "bad"), (self.sha, "2" * 40),
                               ("0" * 40, "0" * 40), ("3" * 40, "3" * 40)]:
            with self.subTest(main=main, producer=producer):
                path.write_bytes(nightly.encoded(dict(original, main=main, producers_sha=producer)))
                with self.assertRaisesRegex(ValueError, "invalid simulation main"):
                    nightly.stage(self.store, "2" * 40, recipe, request["build"], request["inputs"], None,
                                  native=native)
        self.assertEqual(self.demo_requests(), [(binding, request)])

    def test_native_cell_rebuilds_when_its_pin_moves_not_when_main_moves(self):
        self.pin_family()
        self.seed()
        builds = list(self.built)
        self.sha = "2" * 40
        self.changes["fes.demo"] = [self.sha]  # fes main paths are not the family's
        self.assertEqual(self.run_batch(), 0)
        self.assertEqual(self.built, builds)
        self.pin_family(commit="d" * 40, assembled="b" * 40)
        self.sha = "3" * 40
        self.assertEqual(self.run_batch(), 1)
        self.assertEqual(self.built[-1], ("b" * 40, "fes.demo"))
        self.assertTrue(any(r["native"]["commit"] == "d" * 40 for _i, r in self.demo_requests()))

    def test_native_cell_needs_its_family_simulations(self):
        self.pin_family()
        del self.families["demo"]
        self.assertEqual(self.run_batch(), 1)
        self.assertEqual(self.demo_requests(), [])
        cell = nightly.read(self.store / "state.json")["cells"]["de10-nano/fes.demo"]
        self.assertIn("full simulations did not pass for demo", cell["pending"]["error"])

    def test_family_off_the_nightly_main_holds_back_only_its_cells(self):
        self.pin_family(fes_ref="9" * 40)
        self.patch(nightly, "is_ancestor", side_effect=lambda older, newer: older != "9" * 40)
        self.assertEqual(self.run_batch(), 1)
        self.assertEqual(self.demo_requests(), [])
        self.assertEqual({r["core"] for _i, r in self.requests() if "core" in r}, {"fes.menu", "fes.pong"})

    def test_failed_family_keeps_its_object_in_the_release_and_others_go_on(self):
        self.pin_family()
        self.release["cores"].append("fes.demo")
        previous = self.seed()
        demo = nightly.read(self.store / "state.json")["cells"]["de10-nano/fes.demo"]["object"]
        # Tonight the family cannot be assembled, and Pong changed on main.
        self.patch(nightly, "assembled_tree", side_effect=ValueError("fetch failed"))
        self.sha = "2" * 40
        self.changes["fes.pong"] = [self.sha]
        self.keys["fes.pong"] = "new pong"
        self.assertEqual(self.run_batch(), 1)
        self.assertEqual(self.built[-1], ("2" * 40, "fes.pong"))
        for identity, request in self.requests():
            if request.get("main") == self.sha and request.get("core") == "fes.pong":
                self.answer(identity)
        self.run_batch()
        state = nightly.read(self.store / "state.json")
        self.assertEqual(state["cells"]["de10-nano/fes.demo"]["object"], demo)
        latest = next(i for i, r in self.requests() if "release" in r and any(
            p["core"] == "fes.pong" and p["main"] == "2" * 40 for p in r["packages"]))
        self.answer(latest)
        self.run_batch()
        current = nightly.read(self.store / "state.json")["releases"]["kit"]["current"]
        self.assertNotEqual(current, previous)
        packages = {row["core"]: row["object"] for row in nightly.load_lock(self.store, current)["packages"]}
        self.assertEqual(packages["fes.demo"], demo)

    def test_release_naming_an_unknown_core_fails_only_that_release(self):
        self.release["cores"].append("fes.nothing")
        self.assertEqual(self.run_batch(), 1)
        self.assertEqual({r["core"] for _i, r in self.requests() if "core" in r}, {"fes.menu", "fes.pong"})
        track = nightly.read(self.store / "state.json")["releases"]["kit"]
        self.assertIn("fes.nothing", track["pending"]["error"])

    def test_native_core_also_built_from_main_is_refused(self):
        self.pin_family()
        self.patch(nightly, "native_recipes", side_effect=lambda tree, board: {
            "fes.pong": nightly.recipes.recipe_for("fes.pong")} if board == "de10-nano" else {})
        self.patch(nightly.cores.core_family, "load", return_value=dict(
            cores=("fes.pong",), simulations={"demo": {}}))
        registry = {board: nightly.recipes.load_recipes(board=board) for board in nightly.recipes.BOARDS}
        cells, errors = nightly.native_cells(self.store, self.sha, registry)
        self.assertEqual(cells, {})
        self.assertIn("also built from fes main", errors["demo"])

    def seed(self):
        self.assertEqual(self.run_batch(), 1)
        for identity, request in self.requests():
            self.assertEqual(request["main"], self.sha)
            self.answer(identity)
        self.assertEqual(self.run_batch(), 1)
        for identity, request in self.requests():
            if "release" in request:
                self.answer(identity)
        self.assertEqual(self.run_batch(), 0)
        return nightly.read(self.store / "state.json")["releases"]["kit"]["current"]

    def test_release_worker_can_await_matching_kit_and_import_verdict(self):
        self.run_batch()
        request = dict(release=self.release, packages=[])
        runner = nightly.subprocess.run
        runner.side_effect = lambda argv, **kwargs: subprocess.CompletedProcess(argv, 4)
        with self.assertRaises(nightly.AwaitingEvidence):
            nightly.gate(self.store, "/worker", request)
        runner.side_effect = subprocess.TimeoutExpired("/worker", nightly.GATE_SECONDS)
        with self.assertRaises(nightly.AwaitingEvidence):
            nightly.gate(self.store, "/worker", request)
        self.answer(nightly.digest(nightly.encoded(request)))
        runner.reset_mock()
        self.assertEqual(nightly.gate(self.store, "/worker", request)["verdict"], "PASS")
        runner.assert_not_called()

    def farm(self, on_request=lambda request, timeout: None):
        """Configure a kit worker that passes every request after on_request."""
        worker = self.store / "worker"
        worker.write_text("#!/bin/true\n")
        worker.chmod(0o755)
        self.config["accept"] = str(worker)

        def run(argv, **kwargs):
            if argv[0] == "git":
                return subprocess.CompletedProcess(argv, 0)
            self.assertEqual(argv, [str(worker)])
            request = nightly.json.loads(kwargs["input"])
            on_request(request, kwargs["timeout"])
            evidence = ("evidence for " + request["core"]).encode()
            identity = nightly.digest(evidence)
            (self.store / "evidence" / identity).write_bytes(evidence)
            return subprocess.CompletedProcess(argv, 0, stdout=nightly.encoded(dict(
                request_sha256=nightly.digest(kwargs["input"]), verdict="PASS", kit="B", restored=True,
                evidence_sha256=identity)))
        nightly.subprocess.run.side_effect = run

    def cells(self):
        return nightly.read(self.store / "state.json")["cells"]

    def test_next_core_builds_while_the_last_one_is_on_a_kit(self):
        second_built, tested, running = threading.Event(), [], []

        def on_request(request, timeout):
            running.append(request["core"])
            self.assertEqual(len(running), 1)  # DE10 cells take one kit at a time.
            self.assertTrue(second_built.wait(10), "the build waited for the kit")
            tested.append(request["core"])
            running.pop()
        self.farm(on_request)

        def prepare(core, folder, board):
            result = self.prepare(core, folder, board)
            if len(self.built) == 2:
                # The next build starts while the main thread records the first.
                name, deadline = board + "/" + self.built[0][1], time.monotonic() + 10
                while "pending" not in self.cells()[name] and time.monotonic() < deadline:
                    time.sleep(0.01)
                self.assertEqual(self.cells()[name]["pending"]["error"], "kit test in progress")
                second_built.set()
            return result
        self.build = prepare
        self.run_batch()
        self.assertEqual(tested, [core for _, core in self.built])
        self.assertEqual(len(tested), 2)
        for cell in self.cells().values():
            self.assertIn("object", cell)
            self.assertNotIn("pending", cell)

    def test_boards_build_side_by_side_within_their_own_limits(self):
        pong = nightly.recipes.recipe_for("fes.pong")
        self.patch(nightly.recipes, "load_recipes", side_effect=lambda board: {
            core: replace(pong, core_id=core, board=board) for core in ("fes.pong", "fes.menu", "fes.ramtest")})
        self.patch(nightly, "simulation_blocker", return_value=None)
        self.patch(nightly, "stage", side_effect=ValueError("built"))
        lock, running, peak = threading.Lock(), dict.fromkeys(nightly.BUILDS, 0), dict.fromkeys(nightly.BUILDS, 0)
        together = threading.Barrier(sum(nightly.BUILDS.values()))

        def stage(store, sha, recipe, *args, **kwargs):
            with lock:
                running[recipe.board] += 1
                peak[recipe.board] = max(peak[recipe.board], running[recipe.board])
            # One DE10 and two DE25 builds must be running at the same time.
            if (recipe.board, recipe.core_id) in (("de10-nano", "fes.pong"), ("de25-nano", "fes.pong"),
                                                  ("de25-nano", "fes.menu")):
                together.wait(10)
            with lock:
                running[recipe.board] -= 1
            raise ValueError("built")
        nightly.stage.side_effect = stage
        self.assertEqual(self.run_batch(), 1)
        self.assertEqual(peak, nightly.BUILDS)
        self.assertEqual(nightly.stage.call_count, 6)
        self.assertEqual({cell["pending"]["error"] for cell in self.cells().values()}, {"built"})
        self.assertTrue(all("base" in cell["pending"] for cell in self.cells().values()))

    def test_one_failed_kit_test_does_not_hold_the_others(self):
        def on_request(request, timeout):
            if request["core"] == "fes.menu":
                raise subprocess.CalledProcessError(1, "worker")
        self.farm(on_request)
        self.assertEqual(self.run_batch(), 1)
        cells = self.cells()
        self.assertIn("non-zero exit", cells["de10-nano/fes.menu"]["pending"]["error"])
        self.assertIn("base", cells["de10-nano/fes.menu"]["pending"])
        self.assertIn("object", cells["de10-nano/fes.pong"])

    def test_needs_image_skips_the_cell_without_failing_or_qualifying_it(self):
        self.farm()
        passing = nightly.subprocess.run.side_effect

        def run(argv, **kwargs):
            if argv[0] != "git" and nightly.json.loads(kwargs["input"])["core"] == "fes.menu":
                return subprocess.CompletedProcess(argv, 5, stdout=b"needs image: the kit image boots another MENU\n")
            return passing(argv, **kwargs)
        nightly.subprocess.run.side_effect = run
        self.patch(nightly, "publish_releases", return_value=False)
        self.assertEqual(self.run_batch(), 0)
        cells = self.cells()
        menu = cells["de10-nano/fes.menu"]
        self.assertNotIn("object", menu)
        self.assertTrue(menu["pending"]["needs_image"])
        self.assertEqual(menu["pending"]["error"], "needs image: the kit image boots another MENU")
        self.assertIn("base", menu["pending"])
        self.assertIn("object", cells["de10-nano/fes.pong"])
        self.assertFalse(list((self.store / "verdicts").glob("*")))

    def test_late_batch_starts_no_build_and_still_publishes(self):
        clock = self.patch(nightly.time, "monotonic", return_value=0.0)
        self.farm()

        def prepare(core, folder, board):
            clock.return_value = nightly.LAST_BUILD_SECONDS + 1.0
            return self.prepare(core, folder, board)
        self.build = prepare
        publish = self.patch(nightly, "publish_releases", return_value=False)
        self.assertEqual(self.run_batch(), 1)
        self.assertEqual(len(self.built), 1)
        late = next(cell for cell in self.cells().values() if "object" not in cell)
        self.assertIn("no time left tonight to rebuild", late["pending"]["error"])
        publish.assert_called_once()

    def test_kit_test_stops_at_the_batch_deadline(self):
        clock = self.patch(nightly.time, "monotonic", return_value=0.0)
        timeouts = []
        self.farm(lambda request, timeout: timeouts.append(timeout))
        self.run_batch()
        self.assertEqual(timeouts, [nightly.GATE_SECONDS] * 2)
        request = dict(core="fes.pong")
        clock.return_value = 100.0
        nightly.gate(self.store, self.config["accept"], request, deadline=130.0)
        self.assertEqual(timeouts[-1], 30.0)
        with self.assertRaisesRegex(nightly.AwaitingEvidence, "no time left tonight"):
            nightly.gate(self.store, self.config["accept"], request, deadline=100.0)

    def test_batch_failure_retry_and_compatible_fallback(self):
        previous = self.seed()
        self.sha = "2" * 40
        self.keys["fes.pong"] = "changed pong RTL"
        self.changes["fes.pong"] = [self.sha]
        self.assertEqual(self.run_batch(), 1)
        identity = next(i for i, r in self.requests() if r.get("main") == self.sha)
        self.answer(identity, outcome="FAIL")
        self.sha = "3" * 40
        self.assertEqual(self.run_batch(), 1)
        state = nightly.read(self.store / "state.json")
        self.assertEqual(state["cells"]["de10-nano/fes.pong"]["pending"]["main"], self.sha)
        self.assertEqual(state["releases"]["kit"]["current"], previous)
        self.answer(identity)
        self.assertEqual(self.run_batch(), 0)  # Old set still admitted while new tuple awaits evidence.
        latest = next(i for i, r in self.requests() if "release" in r and r["packages"][1]["main"] == "2"*40)
        self.answer(latest, outcome="INCOMPATIBLE")
        self.assertEqual(self.run_batch(), 0)
        self.assertEqual(nightly.read(self.store / "state.json")["releases"]["kit"]["current"], previous)
        self.answer(latest)
        self.assertEqual(self.run_batch(), 0)
        self.assertNotEqual(nightly.read(self.store / "state.json")["releases"]["kit"]["current"], previous)
        self.assertEqual(self.built, [("1"*40,"fes.menu"), ("1"*40,"fes.pong"), ("2"*40,"fes.pong")])

    def test_failing_family_holds_back_only_its_cells(self):
        previous = self.seed()
        self.sha = "2" * 40
        self.keys = {"fes.menu": "new menu", "fes.pong": "new pong"}
        self.changes = {"fes.menu": [self.sha], "fes.pong": [self.sha]}
        self.families["pong"] = "failure"
        self.assertEqual(self.run_batch(), 1)
        for identity, request in self.requests():
            if request.get("main") == self.sha and request.get("core") == "fes.menu":
                self.answer(identity)
        self.assertEqual(self.run_batch(), 1)  # Pong still held back
        cells = nightly.read(self.store / "state.json")["cells"]
        self.assertIn("pong", cells["de10-nano/fes.pong"]["pending"]["error"])
        self.assertEqual(cells["de10-nano/fes.pong"]["main"], "1" * 40)  # previous object kept
        self.assertNotIn("pending", cells["de10-nano/fes.menu"])
        # MENU rebuilt and qualified on its own; Pong was not rebuilt.
        self.assertEqual(self.built[-1], ("2" * 40, "fes.menu"))
        self.assertNotIn(("2" * 40, "fes.pong"), self.built)
        self.assertEqual(nightly.read(self.store / "state.json")["releases"]["kit"]["current"], previous)

    def test_distribution_nightly_receipt_names_fes_nightly_simulations(self):
        fes = "https://github.com/fes-system/fes/actions/runs/1/attempts/1"
        dist = "https://github.com/fes-system/fes-distribution/actions/runs/2/attempts/1"
        self.assertTrue(nightly.simulation_runs_valid(dict(run_url=fes)))
        pins = "d" * 40
        self.assertTrue(nightly.simulation_runs_valid(dict(run_url=dist, fes_run_url=fes, distribution=pins)))
        for bad in (dict(run_url=dist), dict(run_url=dist, fes_run_url=fes), dict(run_url=dist, fes_run_url=dist, distribution=pins),
                    dict(run_url=fes, fes_run_url=fes), dict(run_url=fes, distribution=pins),
                    dict(run_url="https://github.com/someone/fes-distribution/actions/runs/2/attempts/1",
                         fes_run_url=fes, distribution=pins)):
            self.assertFalse(nightly.simulation_runs_valid(bad), bad)

    def test_passing_receipt_is_kept_only_for_the_same_distribution_pins(self):
        fes = "https://github.com/fes-system/fes/actions/runs/1/attempts/1"
        dist = "https://github.com/fes-system/fes-distribution/actions/runs/{}/attempts/1"
        def receipt(n, pins, status):
            path = self.store / f"receipt-{n}.json"
            path.write_bytes(nightly.encoded(dict(main=self.sha, producers_sha=self.sha,
                                                  families=dict(self.families, demo=status), run_url=dist.format(n),
                                                  fes_run_url=fes, distribution=pins)))
            return path
        (self.store / "simulations").mkdir(parents=True, exist_ok=True)
        nightly.record_simulations(self.store, self.sha, receipt(1, "a" * 40, "success"))
        # Same pins: the passing receipt stays.
        kept = nightly.record_simulations(self.store, self.sha, receipt(2, "a" * 40, "failure"))
        self.assertEqual((kept["families"]["demo"], kept["distribution"]), ("success", "a" * 40))
        # Other pins (a moved native family): their own results replace it.
        moved = nightly.record_simulations(self.store, self.sha, receipt(3, "b" * 40, "failure"))
        self.assertEqual((moved["families"]["demo"], moved["distribution"]), ("failure", "b" * 40))

    def test_fresh_passing_receipt_replaces_a_failing_one(self):
        self.families["pong"] = "failure"
        self.run_batch()
        stored = self.store / "simulations" / self.sha
        self.assertEqual(nightly.read(stored)["families"]["pong"], "failure")
        self.families["pong"] = "success"
        self.run_batch()
        self.assertEqual(nightly.read(stored)["families"]["pong"], "success")
        self.families["pong"] = "failure"  # A later flaky run keeps the passing receipt.
        self.run_batch()
        self.assertEqual(nightly.read(stored)["families"]["pong"], "success")

    def test_de10_ramtest_gates_on_its_shared_unit_families(self):
        recipe = nightly.recipes.recipe_for("fes.ramtest", board="de10-nano")
        receipt = dict(families=dict.fromkeys(("ramtest", "sdram", "application", "pong"), "success"))
        self.assertIsNone(nightly.simulation_blocker(receipt, recipe))
        for family in ("application", "pong"):
            failing = dict(receipt, families=dict(receipt["families"], **{family: "failure"}))
            self.assertIn(family, nightly.simulation_blocker(failing, recipe))

    def test_new_software_needs_its_own_admission_and_corruption_fails_closed(self):
        previous = self.seed()
        self.release["software_sha256"] = "b"*64
        self.assertEqual(self.run_batch(), 1)
        track = nightly.read(self.store / "state.json")["releases"]["kit"]
        self.assertIn("pending", track)
        self.assertEqual(track["current"], previous)
        lock = nightly.load_lock(self.store, previous)
        (self.store / lock["packages"][0]["prepared"]).write_bytes(b"damaged")
        self.assertEqual(self.run_batch(), 1)
        self.assertIn("corrupt", nightly.read(self.store / "state.json")["releases"]["kit"]["pending"]["error"])

    def test_release_command_pins_software_and_checks_retained_bytes(self):
        identity = self.seed()
        args = ["nightly", "--store", str(self.store), "select", "--release", "kit",
                "--software-sha256", self.release["software_sha256"]]
        with patch.object(sys, "argv", args), redirect_stdout(io.StringIO()) as output:
            self.assertEqual(nightly.main(), 0)
        self.assertEqual(Path(output.getvalue().strip()), self.store / "sets" / identity)
        with patch.object(sys, "argv", args[:-1] + ["b"*64]):
            with self.assertRaisesRegex(ValueError, "different release"):
                nightly.main()
        lock = nightly.load_lock(self.store, identity)
        (self.store / "evidence" / lock["admission"]["evidence_sha256"]).write_text("tampered")
        with patch.object(sys, "argv", args), self.assertRaises(ValueError):
            nightly.main()

    def test_release_preparation_exposes_verified_menu_for_image_pack(self):
        identity = self.seed()
        menu = nightly.load_lock(self.store, identity)["packages"][0]
        root = (self.store / menu["prepared"]).parent
        receipt = nightly.read(root / "prepared.json")
        self.assertEqual(nightly.digest((root / "menu-package/core.rbf").read_bytes()),
                         receipt["selection"]["payload_sha256"])

    def test_build_identity_is_commit_and_recipe_but_not_acceptance(self):
        recipe = nightly.recipes.recipe_for("fes.menu")
        first = nightly.build_identity("1" * 40, recipe)
        self.assertEqual(first, nightly.build_identity("1" * 40, replace(recipe, hil_kits=("A",))))
        self.assertNotEqual(first, nightly.build_identity("2" * 40, recipe))
        self.assertNotEqual(first, nightly.build_identity("1" * 40, replace(recipe, producer_arguments=("--x",))))

    def test_shared_change_keeps_every_existing_package(self):
        previous = self.seed()
        builds = list(self.built)
        self.sha = "2" * 40  # main moved, but nothing these cores own changed
        self.families["pong"] = "failure"  # and a failing sim cannot hold back a kept package
        self.assertEqual(self.run_batch(), 0)
        self.assertEqual(self.built, builds)
        cells = nightly.read(self.store / "state.json")["cells"]
        self.assertTrue(all(cell["built"] == "1" * 40 and "pending" not in cell for cell in cells.values()))
        self.assertEqual(nightly.read(self.store / "state.json")["releases"]["kit"]["current"], previous)

    def test_owned_change_rebuilds_only_that_core(self):
        self.seed()
        self.sha = "2" * 40
        self.changes["fes.pong"] = [self.sha]
        self.keys["fes.pong"] = "new pong"
        self.assertEqual(self.run_batch(), 1)
        self.assertEqual(self.built[-1], ("2" * 40, "fes.pong"))
        self.assertNotIn(("2" * 40, "fes.menu"), self.built)
        # Still awaiting its kit verdict on the next night: no second rebuild.
        self.sha = "3" * 40
        self.assertEqual(self.run_batch(), 1)
        self.assertNotIn(("3" * 40, "fes.pong"), self.built)

    def test_failed_preparation_is_retried_the_next_night(self):
        self.seed()
        self.sha = "2" * 40
        self.changes["fes.pong"] = [self.sha]
        self.keys["fes.pong"] = "new pong"
        self.build = Mock(side_effect=ValueError("route failed"))
        self.assertEqual(self.run_batch(), 1)
        cell = nightly.read(self.store / "state.json")["cells"]["de10-nano/fes.pong"]
        self.assertIn("route failed", cell["pending"]["error"])
        self.build = self.prepare
        self.sha = "3" * 40
        self.assertEqual(self.run_batch(), 1)  # Prepared again, now awaiting its kit verdict.
        self.assertEqual(self.built[-1], ("3" * 40, "fes.pong"))

    def test_incompatible_contract_major_or_request_rebuilds(self):
        self.seed()
        self.sha = "2" * 40
        older = dict(COMPATIBLE, abi={"id": "fes.application", "major": 0, "minor": 9})
        self.patch(nightly, "package_manifest", side_effect=lambda directory: older if nightly.read(
            directory / "prepared.json")["sources"]["misteross"] == "1" * 40 else COMPATIBLE)
        self.run_batch()
        self.assertIn(("2" * 40, "fes.menu"), self.built)
        self.assertIn(("2" * 40, "fes.pong"), self.built)
        self.sha = "3" * 40
        receipt = self.store / "simulation-fixture.json"
        receipt.write_bytes(nightly.encoded(dict(main=self.sha, producers_sha=self.sha, families=self.families,
                                                 run_url="https://github.com/fes-system/fes/actions/runs/1/attempts/1")))
        nightly.batch(self.store, self.sha, self.config, receipt, {"de10-nano/fes.menu"})
        self.assertIn(("3" * 40, "fes.menu"), self.built)
        self.assertNotIn(("3" * 40, "fes.pong"), self.built)

    def test_new_package_declaring_an_unoffered_interface_fails_before_the_kit(self):
        self.manifest = dict(COMPATIBLE, interfaces=[
            {"id": "fes.expansion.unlisted", "major": 1, "minor": 0, "required": False}])
        self.assertEqual(self.run_batch(), 1)
        self.assertEqual(self.requests(), [])
        cells = nightly.read(self.store / "state.json")["cells"]
        self.assertTrue(all("fes.expansion.unlisted 1.x is no longer offered" in c["pending"]["error"]
                            for c in cells.values()))

    def test_changed_hil_requires_new_kit_verdict_for_identical_archive(self):
        self.seed()
        original = nightly.recipes.recipe_for("fes.pong")
        self.keys["fes.pong"] = "fes.pong"  # keep the test producer's archive identical
        changed = replace(original, hil_kits=("A",), hil_check="scripts/pcxt_dos_hil_acceptance.py")
        self.patch(nightly.recipes, "load_recipes", side_effect=lambda board: {
            "fes.menu": nightly.recipes.recipe_for("fes.menu"), "fes.pong": changed} if board == "de10-nano" else {})
        builds = list(self.built)
        self.sha = "2" * 40  # The acceptance change landed on a later main.
        policy = "4" * 40
        self.patch(nightly, "git", side_effect=lambda *args: {"rev-parse": self.sha, "rev-list": policy}.get(args[0], ""))
        self.patch(nightly, "is_ancestor", side_effect=lambda older, newer: (older, newer) == ("1" * 40, policy))
        self.assertEqual(self.run_batch(), 1)
        binding, request = next((i, r) for i, r in self.requests() if r.get("hil", {}).get("kits") == ["A"])
        # The package inputs did not move, so acceptance reruns on the package
        # already built for them instead of rebuilding it, under today's policy.
        self.assertEqual(self.built, builds)
        self.assertEqual(request["build"], nightly.build_identity("1" * 40, original))
        self.assertEqual((request["main"], request["policy_main"]), ("1" * 40, policy))
        self.assertNotIn("replaces", request)
        self.answer(binding, kit="A")
        self.assertEqual(self.run_batch(), 1)
        pending = nightly.read(self.store / "state.json")["cells"]["de10-nano/fes.pong"]["pending"]
        self.assertIn("missing registered HIL check", pending["error"])

    def test_retry_staged_refuses_a_request_superseded_by_a_newer_build(self):
        self.seed()
        self.sha = "2" * 40
        self.changes["fes.pong"] = ["2" * 40, "3" * 40]
        self.keys["fes.pong"] = "pong at 2"
        self.assertEqual(self.run_batch(), 1)
        older = next(i for i, r in self.requests() if r.get("core") == "fes.pong" and r["main"] == "2" * 40)
        self.sha = "3" * 40
        self.keys["fes.pong"] = "pong at 3"
        self.assertEqual(self.run_batch(), 1)
        self.assertIn(("3" * 40, "fes.pong"), self.built)
        with self.assertRaisesRegex(ValueError, "newer request is pending"):
            nightly.retry_staged(self.store, older, self.config)

    def test_retry_staged_completes_for_a_retained_package(self):
        self.seed()
        original = nightly.recipes.recipe_for("fes.pong")
        changed = replace(original, hil_kits=("A",))
        self.patch(nightly.recipes, "load_recipes", side_effect=lambda board: {
            "fes.menu": nightly.recipes.recipe_for("fes.menu"), "fes.pong": changed} if board == "de10-nano" else {})
        self.sha = "2" * 40
        policy = "4" * 40
        self.patch(nightly, "git", side_effect=lambda *args: {"rev-parse": self.sha, "rev-list": policy}.get(args[0], ""))
        self.patch(nightly, "is_ancestor", side_effect=lambda older, newer: (older, newer) == ("1" * 40, policy))
        self.assertEqual(self.run_batch(), 1)
        binding = next(i for i, r in self.requests() if r.get("hil", {}).get("kits") == ["A"])
        self.assertEqual(nightly.retry_staged(self.store, binding, self.config), 4)
        replacement = next(i for i, r in self.requests() if r.get("replaces") == binding)
        self.answer(replacement, kit="A")
        nightly.retry_staged(self.store, binding, self.config)
        state = nightly.read(self.store / "state.json")
        cell = state["cells"]["de10-nano/fes.pong"]
        self.assertNotIn("pending", cell)
        self.assertEqual(cell["main"], self.sha)  # The staging nightly, not the artifact's main.

    def test_retry_staged_keeps_a_native_cell_on_its_pin(self):
        self.pin_family()
        self.assertEqual(self.run_batch(), 1)
        ((binding, request),) = self.demo_requests()
        self.assertEqual(nightly.retry_staged(self.store, binding, self.config), 4)
        replacement = next(r for _i, r in self.requests() if r.get("replaces") == binding)
        self.assertEqual(replacement["native"], request["native"])
        self.pin_family(commit="d" * 40, assembled="b" * 40)
        with self.assertRaisesRegex(ValueError, "family pin moved"):
            nightly.retry_staged(self.store, binding, self.config)

    def test_policy_revision_is_stable_and_absent_when_unchanged(self):
        hil = dict(check=None, worker_sha256="w", smoke_adapters={"adapter.py": "a"})
        built, later, policy = "1" * 40, "3" * 40, "2" * 40
        self.patch(nightly, "git", side_effect=lambda *args: policy if args[0] == "rev-list" else "")
        self.patch(nightly, "is_ancestor", side_effect=lambda older, newer: (older, newer) == (built, policy))
        self.assertEqual(nightly.policy_revision(built, later, hil), policy)
        self.assertIsNone(nightly.policy_revision(built, built, hil))
        nightly.is_ancestor.side_effect = lambda older, newer: (older, newer) == (policy, built)
        self.assertIsNone(nightly.policy_revision(built, later, hil))  # Executables predate the package.
        self.assertIsNone(nightly.policy_revision(built, later, dict(check=None, kits=["N/A"])))

    def test_policy_revision_follows_the_shared_de25_smoke_steps(self):
        # A corrected step in config/de25-conformance.json must reach a package
        # whose kit test failed on the old one.
        asked = []
        self.patch(nightly, "git", side_effect=lambda *args: asked.append(args) or "2" * 40)
        self.patch(nightly, "is_ancestor", side_effect=lambda older, newer: older < newer)
        for adapter, shared in ((nightly.DE25_CORE_PATH, True), (nightly.DE10_SMOKE_ADAPTER_PATH, False)):
            hil = dict(check=None, smoke_adapters={adapter: "a"})
            with self.subTest(adapter=adapter):
                self.assertEqual(nightly.policy_revision("1" * 40, "3" * 40, hil), "2" * 40)
                self.assertEqual("config/de25-conformance.json" in asked[-1], shared)
        for path in nightly.DE25_SHARED_SMOKE_INPUTS:
            self.assertTrue((nightly.ROOT / path).is_file(), path)

    def test_hil_checker_bytes_and_kit_order_change_input_key(self):
        script = self.store / "registered.py"
        recipe = replace(nightly.recipes.recipe_for("fes.menu"), hil_check=script.name, hil_kits=("B", "A"))
        with patch.object(nightly, "ROOT", self.store), patch.object(nightly.bundle, "canonical_package_record",
                return_value=nightly.encoded({"identities": {"design": "same", "record": "unchanged"}})):
            for path in (nightly.HIL_WORKER_PATH, nightly.DE10_SMOKE_ADAPTER_PATH,
                         nightly.MENU_SMOKE_ADAPTER_PATH):
                target = self.store / path
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_text("old")
            script.write_text("old")
            original = SOURCE_KEY(self.store, recipe)
            self.assertNotEqual(original, SOURCE_KEY(self.store, replace(recipe, hil_kits=("A",))))
            script.write_text("new")
            self.assertNotEqual(original, SOURCE_KEY(self.store, recipe))

    def test_hil_worker_and_smoke_adapter_bytes_change_input_key(self):
        recipe = nightly.recipes.recipe_for("fes.menu")
        paths = (nightly.HIL_WORKER_PATH, nightly.DE10_SMOKE_ADAPTER_PATH,
                 nightly.MENU_SMOKE_ADAPTER_PATH)
        with patch.object(nightly, "ROOT", self.store), patch.object(nightly.bundle, "canonical_package_record",
                return_value=nightly.encoded({"identities": {"design": "same", "record": "unchanged"}})):
            for path in paths:
                target = self.store / path
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_text("old")
            original = SOURCE_KEY(self.store, recipe)
            for path in paths:
                target = self.store / path
                target.write_text("new " + path)
                self.assertNotEqual(original, SOURCE_KEY(self.store, recipe), path)
                target.write_text("old")

    def test_nds_smoke_sources_are_in_the_kit_request(self):
        menu = nightly.recipes.recipe_for("fes.menu", board="de25-nano")
        recipe = replace(menu, core_id="fes.nds")
        paths = (nightly.HIL_WORKER_PATH, nightly.DE25_SMOKE_ADAPTER_PATH,
                 nightly.DE25_WATCH_PATH, nightly.DE25_CORE_PATH, nightly.DE25_MENU_SMOKE_PATH,
                 *nightly.DE25_NDS_SMOKE_INPUTS)
        with patch.object(nightly, "ROOT", self.store):
            for path in paths:
                target = self.store / path
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_text("original")
            hil = nightly.hil_requirements(recipe)
            self.assertEqual(hil["kits"], ["DE25"])
            self.assertIsNone(hil["check"])
            self.assertEqual(set(hil["smoke_adapters"]), set(paths) - {
                nightly.HIL_WORKER_PATH, nightly.DE25_MENU_SMOKE_PATH})
            original = SOURCE_KEY(self.store, recipe)
            other = SOURCE_KEY(self.store, menu)
            for path in nightly.DE25_NDS_SMOKE_INPUTS:
                (self.store / path).write_text("new")
                self.assertNotEqual(original, SOURCE_KEY(self.store, recipe), path)
                self.assertEqual(other, SOURCE_KEY(self.store, menu), path)
                (self.store / path).write_text("original")

    def test_arcade_fixture_sources_bind_only_the_affected_cells(self):
        menu = nightly.recipes.recipe_for("fes.menu", board="de25-nano")
        cores = ("mister.sprint1", "mister.sprint2", "mister.ultratank", "mister.solomonskey", "mister.ninjakun")
        paths = (nightly.HIL_WORKER_PATH, nightly.DE25_SMOKE_ADAPTER_PATH,
                 nightly.DE25_WATCH_PATH, nightly.DE25_CORE_PATH, nightly.DE25_MENU_SMOKE_PATH,
                 *nightly.DE25_ARCADE_SMOKE_INPUTS)
        with patch.object(nightly, "ROOT", self.store):
            for path in paths:
                target = self.store / path
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_text("original")
            others = SOURCE_KEY(self.store, menu)
            originals = {core: SOURCE_KEY(self.store, replace(menu, core_id=core)) for core in cores}
            for path in nightly.DE25_ARCADE_SMOKE_INPUTS:
                (self.store / path).write_text("changed")
                for core in cores:
                    self.assertNotEqual(originals[core], SOURCE_KEY(self.store, replace(menu, core_id=core)), path)
                self.assertEqual(others, SOURCE_KEY(self.store, menu), path)
                (self.store / path).write_text("original")

    def test_rushnattack_fixture_sources_are_bound_to_its_kit_request(self):
        menu = nightly.recipes.recipe_for("fes.menu", board="de25-nano")
        recipe = replace(menu, core_id="mister.rshnatk")
        paths = (nightly.HIL_WORKER_PATH, nightly.DE25_SMOKE_ADAPTER_PATH,
                 nightly.DE25_WATCH_PATH, nightly.DE25_CORE_PATH, nightly.DE25_MENU_SMOKE_PATH,
                 *nightly.DE25_RUSHN_SMOKE_INPUTS)
        with patch.object(nightly, "ROOT", self.store):
            for path in paths:
                target = self.store / path
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_text("original")
            hil = nightly.hil_requirements(recipe)
            self.assertEqual(hil["kits"], ["DE25"])
            self.assertEqual(set(hil["smoke_adapters"]), set(paths) - {
                nightly.HIL_WORKER_PATH, nightly.DE25_MENU_SMOKE_PATH})
            original = SOURCE_KEY(self.store, recipe)
            other = SOURCE_KEY(self.store, menu)
            for path in nightly.DE25_RUSHN_SMOKE_INPUTS:
                (self.store / path).write_text("new")
                self.assertNotEqual(original, SOURCE_KEY(self.store, recipe), path)
                self.assertEqual(other, SOURCE_KEY(self.store, menu), path)
                (self.store / path).write_text("original")

    def test_nds_smoke_uses_the_pinned_family_source(self):
        repo = "https://github.com/fes-system/fes-nds"
        native = dict(repo=repo, commit="c" * 40, assembled="a" * 40)
        manifest = dict(core=dict(id="fes.nds"), source=dict(repository=repo, revision=native["commit"]),
                        build=dict(repository=repo, revision=native["assembled"]))
        self.assertEqual(nightly.check_package_revision(manifest, self.sha, native), native["assembled"])
        for section in ("source", "build"):
            for bad in ({}, dict(manifest[section], revision="b" * 40),
                        dict(manifest[section], repository=repo + "-other")):
                with self.subTest(section=section, bad=bad), self.assertRaises(ValueError):
                    nightly.check_package_revision({**manifest, section: bad}, self.sha, native)

    def test_de25_cells_bind_the_d25_adapter_and_runner(self):
        recipe = nightly.recipes.recipe_for("fes.menu", board="de25-nano")
        paths = (nightly.HIL_WORKER_PATH, nightly.DE25_SMOKE_ADAPTER_PATH,
                 nightly.DE25_WATCH_PATH, nightly.DE25_CORE_PATH, nightly.DE25_MENU_SMOKE_PATH)
        with patch.object(nightly, "ROOT", self.store), patch.object(nightly.bundle, "canonical_package_record",
                return_value=nightly.encoded({"identities": {"design": "same", "record": "unchanged"}})):
            for path in paths:
                target = self.store / path
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_text("old")
            requirements = nightly.hil_requirements(recipe)
            self.assertEqual(set(requirements["smoke_adapters"]),
                             {nightly.DE25_SMOKE_ADAPTER_PATH, nightly.DE25_WATCH_PATH,
                              nightly.DE25_CORE_PATH, nightly.DE25_MENU_SMOKE_PATH})
            core_requirements = nightly.hil_requirements(
                nightly.recipes.recipe_for("fes.pc386", board="de25-nano"))
            self.assertEqual(set(core_requirements["smoke_adapters"]),
                             {nightly.DE25_SMOKE_ADAPTER_PATH, nightly.DE25_WATCH_PATH,
                              nightly.DE25_CORE_PATH})
            self.assertEqual(core_requirements["kits"], ["DE25"])
            self.assertTrue(nightly.kit_matches("TRWU8J8G", core_requirements["kits"]))
            self.assertTrue(nightly.kit_matches("TRWU8CBL", core_requirements["kits"]))
            self.assertFalse(nightly.kit_matches("A", core_requirements["kits"]))
            de10_adapter = self.store / nightly.DE10_SMOKE_ADAPTER_PATH
            de10_adapter.parent.mkdir(parents=True, exist_ok=True)
            de10_adapter.write_text("old")
            de10 = nightly.hil_requirements(nightly.recipes.recipe_for("fes.pong"))
            self.assertEqual(de10["kits"], ["DE10"])
            for path in (nightly.DE10_PC386_CHECK_PATH, *nightly.DE10_PC386_CHECK_INPUTS):
                target = self.store / path
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_text("pc386 checker " + path)
            pc386 = nightly.hil_requirements(nightly.recipes.recipe_for("fes.pc386"))
            self.assertEqual(pc386["kits"], ["DE10"])
            self.assertEqual(pc386["check"], nightly.DE10_PC386_CHECK_PATH)
            self.assertIn(nightly.DE10_SMOKE_ADAPTER_PATH, pc386["smoke_adapters"])
            self.assertTrue(set(nightly.DE10_PC386_CHECK_INPUTS) <= set(pc386["smoke_adapters"]))
            self.assertTrue(nightly.kit_matches("A", de10["kits"]))
            self.assertTrue(nightly.kit_matches("B", de10["kits"]))
            self.assertFalse(nightly.kit_matches("TRWU8CBL", de10["kits"]))
            original = SOURCE_KEY(self.store, recipe)
            for path in paths:
                target = self.store / path
                target.write_text("new " + path)
                self.assertNotEqual(original, SOURCE_KEY(self.store, recipe), path)
                target.write_text("old")

    def test_release_admission_identity_tracks_worker_and_policy_bytes(self):
        paths = (nightly.ADMISSION_WORKER_PATH, *nightly.ADMISSION_POLICY_PATHS)
        with patch.object(nightly, "ROOT", self.store):
            for path in paths:
                target = self.store / path
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_text("old")
            original = nightly.release_admission_identity()
            (self.store / nightly.ADMISSION_WORKER_PATH).write_text("new worker")
            changed_worker = nightly.release_admission_identity()
            self.assertNotEqual(original["worker_sha256"], changed_worker["worker_sha256"])
            self.assertEqual(original["policy_sha256"], changed_worker["policy_sha256"])
            (self.store / nightly.ADMISSION_WORKER_PATH).write_text("old")
            (self.store / "scripts/image_artifacts.py").write_text("new admission policy")
            changed_policy = nightly.release_admission_identity()
            self.assertEqual(original["worker_sha256"], changed_policy["worker_sha256"])
            self.assertNotEqual(original["policy_sha256"], changed_policy["policy_sha256"])

    def test_changed_release_admission_identity_requires_a_new_verdict(self):
        previous = {"worker_sha256": "a" * 64, "policy_sha256": "b" * 64}
        current = {"worker_sha256": "c" * 64, "policy_sha256": "d" * 64}
        with patch.object(nightly, "release_admission_identity", return_value=previous):
            published = self.seed()
        with patch.object(nightly, "release_admission_identity", return_value=current):
            self.assertEqual(self.run_batch(), 1)
            identity, request = next((identity, request) for identity, request in self.requests()
                                     if request.get("release") and request.get("admission_policy") == current)
            self.assertEqual(request["admission_policy"], current)
            self.answer(identity)
            self.assertEqual(self.run_batch(), 0)
        updated = nightly.read(self.store / "state.json")["releases"]["kit"]["current"]
        self.assertNotEqual(published, updated)

    def test_wrong_kit_and_unbound_verdict_do_not_qualify(self):
        self.run_batch()
        for identity, request in self.requests():
            self.answer(identity, kit="TRWU8J8G")
        self.run_batch()
        state = nightly.read(self.store / "state.json")
        self.assertTrue(all("object" not in cell for cell in state["cells"].values()))
        path = next((self.store / "verdicts").iterdir())
        verdict = nightly.read(path)
        verdict["request_sha256"] = "f"*64
        path.write_bytes(nightly.encoded(verdict))
        self.run_batch()
        self.assertTrue(any("different request" in cell["pending"]["error"]
                            for cell in nightly.read(self.store / "state.json")["cells"].values()))
