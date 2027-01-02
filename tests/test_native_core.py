"""scripts/native_core.py assembles a family repository into a fes tree (ADR 0013)."""
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import tomllib
import unittest
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))

import native_core  # noqa: E402

GIT_ENV = {**os.environ, "GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.invalid",
           "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.invalid"}


def commit_tree(root, files, links=()):
    root.mkdir(parents=True, exist_ok=True)
    subprocess.run(["git", "init", "-q", str(root)], check=True)
    for path, text in files.items():
        target = root / path
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(text)
    for path, dest in links:
        (root / path).parent.mkdir(parents=True, exist_ok=True)
        (root / path).symlink_to(dest)
    subprocess.run(["git", "add", "-A"], cwd=root, check=True)
    subprocess.run(["git", "commit", "-q", "-m", "x"], cwd=root, check=True, env=GIT_ENV)
    return subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=root, text=True).strip()


CONTRACT = """version = 1
family = "demo"
fes_ref = "{ref}"
cores = ["fes.demo"]

[simulations.demo]
full = ["sim-fes-demo"]
smoke = ["sim-fes-demo-smoke"]

[[recipes]]
core_id = "fes.demo"
producer_script = "scripts/build_fes_demo_oss.py"
"""


class NativeCoreTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)
        self.fes_ref = commit_tree(self.root / "fes", {
            "config/core-recipes.toml": 'version = 1\nfamilies = ["sources/misteross/cores/fes-spectrum/fes/core.toml"]\n\n[[recipes]]\ncore_id = "fes.menu"\n',
            "sources/misteross/Makefile": "include $(sort $(wildcard cores/*/core.mk))\n",
            "sources/misteross/cores/fes-common/rtl/z80.sv": "// shared\n",
            "sources/misteross/cores/fes-spectrum/fes/core.toml": "# in-tree family\n",
        })

    def tearDown(self):
        self.tmp.cleanup()

    def family(self, extra=None, contract=None, links=()):
        files = {
            "fes/core.toml": contract if contract is not None else CONTRACT.format(ref=self.fes_ref),
            "fes/core.mk": "sim-fes-demo:\n\t@true\n",
            "README.md": "# demo\n",
            "AGENTS.md": "# rules\n",
            "CLAUDE.md": "@AGENTS.md\n",
            "cores/fes-demo/rtl/demo.sv": "module demo; endmodule\n",
            "boards/de25nano/demo/derive.py": "# derive\n",
            "boards/de25nano/producers/build_demo_package.py": "# producer\n",
            "scripts/build_fes_demo_oss.py": "# oss producer\n",
            "tests/test_demo_build.py": "# test\n",
        }
        files.update(extra or {})
        repo = self.root / f"family-{len(list(self.root.iterdir()))}"
        return repo, commit_tree(repo, files, links)

    def assemble(self, repo, commit, output=None):
        output = output or self.root / "out"
        return native_core.assemble(self.root / "fes", repo, commit, output), output

    def test_assembles_family_into_fes_tree(self):
        repo, commit = self.family()
        record, out = self.assemble(repo, commit)
        tree = out / "sources/misteross"
        self.assertEqual((tree / "cores/fes-demo/rtl/demo.sv").read_text(), "module demo; endmodule\n")
        self.assertTrue((tree / "cores/fes-common/rtl/z80.sv").is_file())
        self.assertIn('fes_ref = "' + self.fes_ref, (tree / "cores/fes-demo/fes/core.toml").read_text())
        self.assertTrue((tree / "cores/fes-demo/core.mk").read_text().startswith("sim-fes-demo:"))
        for name in ("README.md", "AGENTS.md", "CLAUDE.md"):
            self.assertFalse((tree / name).exists())
        self.assertFalse((tree / "fes").exists())
        registry = tomllib.loads((out / "config/core-recipes.toml").read_text())
        self.assertEqual(registry["families"], ["sources/misteross/cores/fes-spectrum/fes/core.toml",
                                                "sources/misteross/cores/fes-demo/fes/core.toml"])
        self.assertEqual(registry["recipes"], [{"core_id": "fes.menu"}])
        rows = native_core.core_family.recipes({"families": registry["families"][1:]}, out)
        self.assertEqual(rows, [{"core_id": "fes.demo", "producer_script": "scripts/build_fes_demo_oss.py"}])
        written = json.loads((out / native_core.RECORD).read_text())
        self.assertEqual({**written, "assembled_commit": record["assembled_commit"]}, record)
        self.assertEqual((record["commit"], record["fes_ref"], record["family"]), (commit, self.fes_ref, "demo"))

    def test_output_is_a_clean_deterministic_checkout(self):
        repo, commit = self.family()
        record, out = self.assemble(repo, commit)
        git = lambda *args, cwd=out: subprocess.check_output(["git", *args], cwd=cwd, text=True).strip()
        self.assertEqual(git("status", "--porcelain", "--untracked-files=all"), "")
        self.assertEqual(git("rev-parse", "HEAD"), record["assembled_commit"])
        self.assertEqual(git("remote", "get-url", "--all", "origin"), str(repo.resolve()))
        self.assertTrue(git("ls-tree", "HEAD", "--", "sources/misteross").startswith("040000 tree "))
        self.assertIn(native_core.RECORD, git("ls-files"))
        self.assertIn(commit, git("log", "-1", "--format=%s"))
        # A relative repository path is the caller's, and the same inputs give the same commit.
        here = os.getcwd()
        os.chdir(repo.parent)
        try:
            again, _ = self.assemble(Path(repo.name), commit, self.root / "out-again")
        finally:
            os.chdir(here)
        self.assertEqual(again["assembled_commit"], record["assembled_commit"])

    def test_assembles_with_multiline_family_registry(self):
        registry = """version = 1
families = [
    "sources/misteross/cores/fes-c64/fes/core.toml",
    "sources/misteross/cores/fes-zx81/fes/core.toml",  # second family
]

[[recipes]]
core_id = "fes.menu"
seeds = [5, 1, 2]
"""
        self.fes_ref = commit_tree(self.root / "fes", {native_core.REGISTRY: registry})
        repo, commit = self.family()
        record, out = self.assemble(repo, commit)
        expected = registry.replace("\n]\n", '\n    "sources/misteross/cores/fes-demo/fes/core.toml",\n]\n')
        self.assertEqual((out / native_core.REGISTRY).read_text(), expected)
        again, _ = self.assemble(repo, commit, self.root / "repeat")
        self.assertEqual(again["assembled_commit"], record["assembled_commit"])

    def test_registry_keeps_existing_inline_form(self):
        path = self.root / "registry.toml"
        demo = "sources/misteross/cores/fes-demo/fes/core.toml"
        c64 = "sources/misteross/cores/fes-c64/fes/core.toml"
        for comma in ("", ","):
            with self.subTest(comma=comma):
                path.write_text(f'families = ["{c64}"{comma}] # keep ] here\n')
                native_core._list_family(path, demo)
                self.assertEqual(path.read_text(), f'families = ["{c64}", "{demo}"] # keep ] here\n')

    def test_registry_keeps_comments_and_rejects_duplicate_families(self):
        path = self.root / "registry.toml"
        demo = "sources/misteross/cores/fes-demo/fes/core.toml"
        c64 = "sources/misteross/cores/fes-c64/fes/core.toml"
        for before in ("", f'    "{c64}"  # ] in comment\n', f'    "{c64}",\n    # suffix\n'):
            with self.subTest(before=before):
                path.write_text(f"version = 1\nfamilies = [\n{before}]\n")
                native_core._list_family(path, demo)
                text = path.read_text()
                self.assertEqual(tomllib.loads(text)["families"], [c64, demo] if before else [demo])
                if "#" in before:
                    self.assertIn(before[before.index("#"):], text)
                with self.assertRaisesRegex(native_core.AssemblyError, "already lists"):
                    native_core._list_family(path, demo)
                self.assertEqual(path.read_text(), text)

    def test_registry_without_families_gains_the_list(self):
        fes = self.root / "fes"
        (fes / "config/core-recipes.toml").write_text('version = 1\n\n[[recipes]]\ncore_id = "fes.menu"\n')
        subprocess.run(["git", "commit", "-qam", "y"], cwd=fes, check=True, env=GIT_ENV)
        self.fes_ref = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=fes, text=True).strip()
        repo, commit = self.family()
        _, out = self.assemble(repo, commit)
        self.assertEqual(tomllib.loads((out / "config/core-recipes.toml").read_text())["families"],
                         ["sources/misteross/cores/fes-demo/fes/core.toml"])

    def test_refusals(self):
        cases = {
            "outside roots": ({"cores/fes-other/rtl/x.sv": "x"}, None, (), "outside the demo family"),
            "shared rtl": ({"cores/fes-common/rtl/new.sv": "x"}, None, (), "outside the demo family"),
            "unnamed script": ({"scripts/helper.py": "x"}, None, (), "outside the demo family"),
            "contract twice": ({"cores/fes-demo/fes/core.toml": "x"}, None, (), "outside the demo family"),
            "no fes_ref": ({}, CONTRACT.replace('fes_ref = "{ref}"\n', ""), (), "must pin fes_ref"),
            "bad contract": ({}, CONTRACT.replace("cores =", "kernels ="), (), "fields must be"),
            "link": ({}, None, (("cores/fes-demo/rtl/link.sv", "demo.sv"),), "links and submodules"),
        }
        for name, (extra, contract, links, message) in cases.items():
            with self.subTest(name):
                if contract is not None:
                    contract = contract.format(ref=self.fes_ref)
                repo, commit = self.family(extra, contract, links)
                with self.assertRaisesRegex(native_core.AssemblyError, message):
                    self.assemble(repo, commit, self.root / f"out-{name.replace(' ', '-')}")

    def test_refuses_paths_fes_already_has(self):
        fes = self.root / "fes"
        (fes / "sources/misteross/cores/fes-demo/rtl").mkdir(parents=True)
        (fes / "sources/misteross/cores/fes-demo/rtl/demo.sv").write_text("// fes copy\n")
        self.fes_ref = commit_tree(fes, {})
        repo, commit = self.family()
        with self.assertRaisesRegex(native_core.AssemblyError, "already has: cores/fes-demo/rtl/demo.sv"):
            self.assemble(repo, commit)
        self.assertFalse((self.root / "out").exists())

    def test_refuses_nonempty_output_and_short_commit(self):
        repo, commit = self.family()
        out = self.root / "busy"
        out.mkdir()
        (out / "x").write_text("x")
        with self.assertRaisesRegex(native_core.AssemblyError, "absent or empty"):
            self.assemble(repo, commit, out)
        with self.assertRaisesRegex(native_core.AssemblyError, "40-hex"):
            self.assemble(repo, commit[:12])

    def test_owned_roots(self):
        for path, expected in (
                ("cores/fes-atari-st/rtl/st.sv", True),
                ("boards/de25nano/atari-st/derive.py", True),
                ("boards/de25nano/producers/build_atari_st_package.py", True),
                ("scripts/build_fes_atari_st_oss.py", True),
                ("tests/test_atari_st_media.py", True),
                ("tests/fixtures/atari_st/disk.json", True),
                ("tests/fixtures/shared.json", False),
                ("scripts/build_fes_atari_stx.py", False),
                ("boards/de25nano/producers/hdmi_pr_shell_personas.py", False),
                ("boards/de25nano/atari-st", False),
                ("Makefile", False)):
            with self.subTest(path):
                self.assertEqual(native_core.owned(path, ("atari-st",)), expected)

    def test_a_family_owns_the_paths_of_its_members(self):
        contract = (CONTRACT.format(ref=self.fes_ref)
                    .replace('cores = ["fes.demo"]', 'members = ["demo-xt", "demo2"]\ncores = ["fes.demo", "fes.demo-xt-dos"]')
                    + '\n[[recipes]]\ncore_id = "fes.demo-xt-dos"\nproducer_script = "scripts/build_fes_demo_xt.py"\n')
        extra = {"cores/fes-demo-xt/rtl/xt.sv": "// xt\n", "cores/fes-demo-xt/fes/options.json": "{}\n",
                 "boards/de25nano/demo2/build.py": "# board\n", "scripts/build_fes_demo_xt.py": "# producer\n"}
        (_, tree) = self.assemble(*self.family(extra, contract))
        for path in extra:
            self.assertTrue((tree / "sources/misteross" / path).is_file(), path)
        with self.assertRaisesRegex(native_core.AssemblyError, "outside the demo family"):
            self.assemble(*self.family(extra), self.root / "no-members")
        with self.assertRaisesRegex(native_core.AssemblyError, "outside the demo family"):
            self.assemble(*self.family({"cores/fes-demo2/fes/core.toml": "x"}, contract), self.root / "second")

    def package(self, repository, revision, core="fes.demo", size=512, rom=True):
        manifest = (f'format = 3\n\n[core]\nid = "{core}"\n\n[source]\nrepository = "{repository}"\n'
                    f'revision = "{revision}"\n' + (f'\n[rom]\nid = "demo"\nsource_size = {size}\n' if rom else "")).encode()
        path = self.root / f"package-{len(list(self.root.iterdir()))}.fcore"
        with tarfile.open(path, "w") as archive:
            entry = tarfile.TarInfo("manifest.toml")
            entry.size = len(manifest)
            archive.addfile(entry, io.BytesIO(manifest))
        return path

    def smoke_rom(self, *args, **fields):
        package = self.package(*args, **fields)
        prefix = str(self.root) + "/family-{family}"
        with tempfile.TemporaryDirectory() as scratch, \
                mock.patch.object(native_core.cores, "NATIVE_REPOSITORY", prefix):
            return native_core.smoke_rom(package, scratch)

    def test_smoke_rom_fills_the_core_rom(self):
        repo, commit = self.family({"cores/fes-demo/fes/smoke.rom": "diag" * 64})
        self.assertEqual(self.smoke_rom(repo, commit, size=256), b"diag" * 64)
        self.assertEqual(self.smoke_rom(repo, commit, size=512), b"diag" * 128)
        with self.assertRaisesRegex(native_core.AssemblyError, "do not fill"):
            self.smoke_rom(repo, commit, size=300)
        with self.assertRaisesRegex(native_core.AssemblyError, "does not list"):
            self.smoke_rom(repo, commit, core="fes.other")
        self.assemble(repo, commit)

    def test_nightly_takes_core_settings_from_the_family_at_its_pin(self):
        import nightly_catalog
        with_options = self.family({"cores/fes-demo/fes/options.json": '{"layout": "demo"}\n'})
        without = self.family()
        spec = self.root / "official.toml"
        spec.write_text('publisher_id = "org.fes.official"\n[[cores]]\ncore_id = "fes.demo"\n')
        cells = {("de10_nano", "fes.demo"): {"archive": "/x"}}
        for (repo, commit), expected in ((with_options, '{"layout": "demo"}\n'), (without, None)):
            registry = self.root / "cores.toml"
            registry.write_text(f'version = 3\n[[cores]]\nfamily = "demo"\norigin = "native"\n'
                                f'repo = "{repo}"\ncommit = "{commit}"\n')
            with self.subTest(expected=expected), tempfile.TemporaryDirectory() as scratch, \
                    mock.patch.object(native_core.cores, "NATIVE_REPOSITORY", str(repo)):
                pinned = nightly_catalog.family_options(scratch, nightly_catalog.cores.natives(registry))
                row = nightly_catalog.nightly_spec(spec, cells, pinned_options=pinned)[0]["cores"][0]
                path = row.get("options_file")
                self.assertEqual(path and Path(path).read_text(), expected)

    def test_a_member_has_its_own_core_settings(self):
        import nightly_catalog
        contract = (CONTRACT.format(ref=self.fes_ref)
                    .replace('cores = ["fes.demo"]', 'members = ["xt"]\ncores = ["fes.demo", "fes.xt-dos"]')
                    + '\n[[recipes]]\ncore_id = "fes.xt-dos"\nproducer_script = "scripts/build_fes_xt.py"\n')
        repo, commit = self.family({"cores/fes-xt/fes/options.json": '{"layout": "xt"}\n'}, contract)
        native = mock.Mock(family="demo", repo=str(repo), commit=commit)
        with tempfile.TemporaryDirectory() as scratch:
            paths = nightly_catalog.family_options(scratch, [native])
            self.assertEqual({core: path.read_text() for core, path in paths.items()},
                             {"fes.xt-dos": '{"layout": "xt"}\n'})

    def test_no_smoke_rom_without_a_file_a_rom_or_a_family(self):
        repo, commit = self.family()
        self.assertIsNone(self.smoke_rom(repo, commit))
        repo, commit = self.family({"cores/fes-demo/fes/smoke.rom": "diag"})
        self.assertIsNone(self.smoke_rom(repo, commit, rom=False))
        self.assertIsNone(self.smoke_rom("https://github.com/fes-system/fes", commit))


class NativeRowTest(unittest.TestCase):
    """config/cores.toml native rows (scripts/cores.py)."""
    HEAD = 'version = 3\n'
    ROW = ('[[cores]]\nfamily = "demo"\norigin = "native"\n'
           'repo = "https://github.com/fes-system/fes-demo"\ncommit = "' + "a" * 40 + '"\n')

    def files(self, tmp, rows, families=()):
        registry, recipes = Path(tmp) / "cores.toml", Path(tmp) / "core-recipes.toml"
        registry.write_text(self.HEAD + rows)
        listed = ", ".join(f'"sources/misteross/cores/fes-{f}/fes/core.toml"' for f in families)
        recipes.write_text(f"version = 1\nfamilies = [{listed}]\n")
        return registry, recipes

    def test_native_rows_load_beside_ports(self):
        with tempfile.TemporaryDirectory() as tmp:
            registry, recipes = self.files(tmp, self.ROW, families=("spectrum",))
            self.assertEqual(native_core.cores.natives(registry, recipes),
                             [native_core.cores.Native("demo", "https://github.com/fes-system/fes-demo", "a" * 40)])
            self.assertEqual(native_core.cores.load(registry), [])
            self.assertTrue(native_core.cores.move_pin("https://github.com/fes-system/fes-demo", "b" * 40, registry))
            self.assertEqual(native_core.cores.natives(registry, recipes)[0].commit, "b" * 40)

    def test_native_rows_refused(self):
        with tempfile.TemporaryDirectory() as tmp:
            for bad in (self.ROW.replace("fes-system/fes-demo", "fes-system/fes-other"),
                        self.ROW.replace("fes-system/fes-demo", "someone/fes-demo"),
                        self.ROW.replace('"demo"', '"Demo"').replace("fes-demo", "fes-Demo"),
                        self.ROW.replace("a" * 40, "main"),
                        self.ROW + 'release_scope = "v1"\n',
                        self.ROW.replace('family = "demo"\n', ''),
                        self.ROW + self.ROW):
                registry, recipes = self.files(tmp, bad)
                with self.assertRaises(ValueError, msg=bad):
                    native_core.cores.natives(registry, recipes)
            registry, recipes = self.files(tmp, self.ROW, families=("demo",))
            with self.assertRaisesRegex(ValueError, "still in-tree"):
                native_core.cores.natives(registry, recipes)

    def test_committed_registry_has_no_pinned_in_tree_family(self):
        native_core.cores.natives()

    def test_check_reads_the_family_contract_at_the_pin(self):
        case = NativeCoreTest()
        case.setUp()
        try:
            repo, commit = case.family()
            with tempfile.TemporaryDirectory() as tmp:
                work = Path(tmp) / "w"
                work.mkdir()
                family = native_core.cores.check_native(native_core.cores.Native("demo", str(repo), commit), work)
                self.assertEqual((family["fes_ref"], family["cores"]), (case.fes_ref, ("fes.demo",)))
                other = Path(tmp) / "o"
                other.mkdir()
                with self.assertRaisesRegex(ValueError, "declares family 'demo', not 'other'"):
                    native_core.cores.check_native(native_core.cores.Native("other", str(repo), commit), other)
                outside, commit = case.family({"scripts/shared.py": "# not the family's\n"})
                bad = Path(tmp) / "b"
                bad.mkdir()
                with self.assertRaisesRegex(ValueError, "outside the demo family"):
                    native_core.cores.check_native(native_core.cores.Native("demo", str(outside), commit), bad)
        finally:
            case.tearDown()


class FarmAssemblyTest(unittest.TestCase):
    """The nightly farm assembles each pinned family once and keeps the tree."""

    def test_assembled_tree_is_made_once_and_checked(self):
        import nightly_qualification as nightly
        from unittest import mock
        case = NativeCoreTest()
        case.setUp()
        try:
            repo, commit = case.family()
            store = case.root / "store"
            (store / nightly.ASSEMBLIES).mkdir(parents=True)
            native = native_core.cores.Native("demo", str(repo), commit)
            with mock.patch.object(nightly, "ROOT", case.root / "fes"):
                tree, record = nightly.assembled_tree(store, native)
                self.assertEqual((record["family"], record["fes_ref"]), ("demo", case.fes_ref))
                with mock.patch.object(nightly.native_core, "assemble", side_effect=AssertionError("again")):
                    self.assertEqual(nightly.assembled_tree(store, native), (tree, record))
                (tree / "sources/misteross/cores/fes-demo/rtl/demo.sv").write_text("// edited\n")
                with self.assertRaisesRegex(ValueError, "changed since assembly"):
                    nightly.assembled_tree(store, native)
                other_store = case.root / "store2"
                (other_store / nightly.ASSEMBLIES).mkdir(parents=True)
                other = native_core.cores.Native("other", str(repo), commit)
                with self.assertRaisesRegex(ValueError, "declares family 'demo', not 'other'"):
                    nightly.assembled_tree(other_store, other)
                self.assertEqual(list((other_store / nightly.ASSEMBLIES).iterdir()), [])
        finally:
            case.tearDown()


class SimulationMatrixTest(unittest.TestCase):
    def test_rows_name_each_pinned_target_and_refuse_shared_names(self):
        case = NativeCoreTest()
        case.setUp()
        try:
            repo, commit = case.family()
            native = native_core.cores.Native("demo", str(repo), commit)
            rows = native_core.simulation_matrix([native], {"zx81"})
            self.assertEqual(rows, [{"family": "demo", "repo": str(repo), "commit": commit,
                                     "simulation": "demo", "target": "sim-fes-demo"}])
            self.assertEqual([r["target"] for r in native_core.simulation_matrix([native], set(), tier="smoke")],
                             ["sim-fes-demo-smoke"])
            with self.assertRaisesRegex(native_core.AssemblyError, "also declared by fes"):
                native_core.simulation_matrix([native], {"demo"})
            with self.assertRaisesRegex(native_core.AssemblyError, "declares family 'demo'"):
                native_core.simulation_matrix([native_core.cores.Native("other", str(repo), commit)], set())
        finally:
            case.tearDown()

    def test_committed_registry_plans_no_rows_yet(self):
        result = subprocess.run([sys.executable, str(Path(native_core.__file__)), "simulations"],
                                capture_output=True, text=True, check=True)
        self.assertEqual(json.loads(result.stdout), [])


class CorePlanTest(unittest.TestCase):
    """What a family repository's CI (.github/workflows/core-ci.yml) runs."""

    def test_plan_lists_smoke_targets_and_family_tests(self):
        case = NativeCoreTest()
        case.setUp()
        try:
            repo, commit = case.family({"tests/test_demo_state.py": "# state\n"})
            plan = native_core.ci_plan(str(repo), commit)
            self.assertEqual(plan, {"family": "demo", "fes_ref": case.fes_ref,
                                    "smoke": [{"simulation": "demo", "target": "sim-fes-demo-smoke"}],
                                    "tests": ["tests.test_demo_build", "tests.test_demo_state"]})
            result = subprocess.run([sys.executable, str(Path(native_core.__file__)), "ci-plan",
                                     "--repo", str(repo), "--commit", commit], capture_output=True, text=True)
            self.assertEqual(json.loads(result.stdout), plan)
            outside, commit = case.family({"scripts/shared.py": "# not the family's\n"})
            with self.assertRaisesRegex(native_core.AssemblyError, "outside the demo family"):
                native_core.ci_plan(str(outside), commit)
        finally:
            case.tearDown()

    def test_ds_tools_in_family_simulations(self):
        # The pinned families' nightly simulations run in fes-distribution.
        import yaml
        workflows = Path(native_core.__file__).resolve().parents[1] / ".github/workflows"
        for filename, job in (("core-ci.yml", "simulation"),):
            with self.subTest(workflow=filename):
                config = yaml.safe_load((workflows / filename).read_text())["jobs"][job]
                self.assertIn("matrix.simulation == 'nds' && 'debian:trixie-slim' || ''", config["container"])
                steps = config["steps"]
                commands = [step.get("run", "") for step in steps]
                install, = (i for i, cmd in enumerate(commands) if "binutils-arm-none-eabi" in cmd)
                self.assertEqual(steps[install]["if"], "matrix.simulation == 'nds'")
                self.assertEqual(install, 0)  # git must be available before checkout
                self.assertIn("apt-get update", commands[install])
                self.assertIn("make -C ", "\n".join(commands[install + 1:]))
                self.assertIn("apt-get install", commands[install])
                for package in ("git", "g++", "python3", "libsdl2-dev", "tcl", "yosys"):
                    self.assertIn(package, commands[install].split())
                self.assertNotIn("verilator", commands[install])
                if job == "simulation":
                    self.assertIn("'trixie' || 'ubuntu24'", str(steps))
                    for step in steps:
                        if "sudo apt-get" in step.get("run", ""):
                            self.assertEqual(step["if"], "matrix.simulation != 'nds'")

    def test_reusable_workflow_assembles_at_fes_ref_and_runs_the_plan(self):
        workflow = (Path(native_core.__file__).resolve().parents[1] / ".github/workflows/core-ci.yml").read_text()
        import yaml
        document = yaml.safe_load(workflow)
        self.assertEqual(set(document[True]), {"workflow_call"})
        self.assertEqual(document[True]["workflow_call"]["inputs"]["tools_ref"]["default"], "core-workflows-v2")
        self.assertEqual(document["permissions"], {"contents": "read"})
        self.assertEqual(set(document["jobs"]), {"plan", "tests", "simulation"})
        self.assertIn("native_core.py ci-plan --repo family", workflow)
        for job in ("tests", "simulation"):
            steps = "\n".join(str(step) for step in document["jobs"][job]["steps"])
            self.assertIn("native_core.py assemble --fes .fes-tools --repo family", steps)
            self.assertIn("'fetch-depth': 0", steps)
        self.assertIn("make -C .fes-assembled/sources/misteross $TARGETS", workflow)
        self.assertIn("hashFiles('.fes-assembled/scripts/ci_verilator.sh')", workflow)
        self.assertNotIn("persist-credentials: true", workflow)
        self.assertEqual(workflow.count("persist-credentials: false"), workflow.count("actions/checkout@"))


if __name__ == "__main__":
    unittest.main()
