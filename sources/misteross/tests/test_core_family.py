"""In-tree native family files, cores/fes-<family>/fes/core.toml (ADR 0013)."""
from pathlib import Path
import tempfile
import tomllib
import unittest

from scripts import core_family

ROOT = Path(__file__).resolve().parents[1]
FES = ROOT.parents[1]
SPECTRUM = "sources/misteross/cores/fes-spectrum/fes/core.toml"


class CoreFamilyTest(unittest.TestCase):
    def registry(self):
        return tomllib.loads((FES / "config/core-recipes.toml").read_text())

    def write(self, root, family, text):
        path = Path(root) / f"sources/misteross/cores/fes-{family}/fes/core.toml"
        path.parent.mkdir(parents=True)
        path.write_text(text)
        return path.relative_to(root).as_posix()

    def test_spectrum_rows_come_from_its_family_file(self):
        registry = self.registry()
        self.assertEqual(registry["families"], [SPECTRUM])
        self.assertFalse(any(row["core_id"] in ("fes.spectrum", "fes.pentagon") for row in registry["recipes"]))
        rows = core_family.recipes(registry, FES)
        self.assertEqual(sorted({(row["core_id"], row.get("board", "de10-nano")) for row in rows}),
                         [("fes.pentagon", "de10-nano"), ("fes.spectrum", "de10-nano"), ("fes.spectrum", "de25-nano"),
                          ("fes.spectrum-plus3", "de10-nano"), ("fes.spectrum128", "de10-nano")])
        self.assertEqual(core_family.simulations(registry, FES),
                         {"spectrum": {"full": ("sim-fes-spectrum",), "smoke": ("sim-fes-spectrum-smoke",)}})
        self.assertEqual(core_family.hdmi_pr_personas(registry, FES),
                         ["boards/de25nano/spectrum/hdmi_pr_persona/persona_spectrum.py"])

    def test_refuses_malformed_files_and_lists(self):
        good = ('version = 1\nfamily = "demo"\ncores = ["fes.demo"]\n'
                '[simulations.demo]\nfull = ["sim-fes-demo"]\n'
                '[[recipes]]\ncore_id = "fes.demo"\n')
        with tempfile.TemporaryDirectory() as root:
            listed = self.write(root, "demo", good)
            self.assertEqual(core_family.recipes({"families": [listed]}, root), [{"core_id": "fes.demo"}])
            for name, text, message in (
                    ("fes_ref", 'fes_ref = "x"\n' + good, "fes_ref must be"),
                    ("field", 'extra = 1\n' + good, "fields must be"),
                    ("persona dir", 'hdmi_pr_personas = ["boards/de25nano/other/hdmi_pr_persona/persona_demo.py"]\n' + good,
                     "hdmi_pr_personas must list"),
                    ("persona name", 'hdmi_pr_personas = ["boards/de25nano/demo/persona_demo.py"]\n' + good,
                     "hdmi_pr_personas must list"),
                    ("family", good.replace('family = "demo"', 'family = "other"'), "belongs in"),
                    ("unlisted", good + '[[recipes]]\ncore_id = "fes.other"\n', "does not list"),
                    ("no recipe", good.replace('["fes.demo"]', '["fes.demo", "fes.demo2"]'), "have no recipe"),
                    ("tier", good.replace("full =", "nightly ="), "needs full")):
                with self.subTest(name):
                    (Path(root) / listed).write_text(text)
                    with self.assertRaisesRegex(core_family.FamilyError, message):
                        core_family.recipes({"families": [listed]}, root)
            for families in (["config/core.toml"], [listed, listed], "x"):
                with self.subTest(families=families), self.assertRaises(core_family.FamilyError):
                    core_family.paths({"families": families}, root)


    def test_de25_table_names_the_family_producer_profile_and_bases(self):
        good = ('version = 1\nfamily = "demo"\ncores = ["fes.demo", "fes.demo2"]\n'
                '[simulations.demo]\nfull = ["sim-fes-demo"]\n'
                '[[recipes]]\ncore_id = "fes.demo"\n[[recipes]]\ncore_id = "fes.demo2"\n')
        de25 = ('[de25]\nproducer = "boards/de25nano/producers/build_demo_package.py"\n'
                'input_profile = "computer"\nsignoff_bases = "boards/de25nano/demo/signoff_bases.py"\n')
        with tempfile.TemporaryDirectory() as root:
            listed = self.write(root, "demo", good + de25)
            (Path(root) / "config").mkdir()
            (Path(root) / "config/core-recipes.toml").write_text(f'version = 1\nfamilies = ["{listed}"]\nrecipes = []\n')
            table = {"producer": "boards/de25nano/producers/build_demo_package.py", "input_profile": "computer",
                     "signoff_bases": "boards/de25nano/demo/signoff_bases.py"}
            self.assertEqual(core_family.de25_cores(root), {"fes.demo": table, "fes.demo2": table})
            (Path(root) / listed).write_text(good)
            self.assertEqual(core_family.de25_cores(root), {})
            for name, text, message in (
                    ("producer", de25.replace("build_demo_package", "build_other_package"), "de25.producer must be"),
                    ("profile", de25.replace('"computer"', '"window"'), "input_profile must be"),
                    ("bases", de25.replace("demo/signoff", "other/signoff"), "signoff_bases must be"),
                    ("missing", '[de25]\ninput_profile = "computer"\n', "needs producer"),
                    ("extra", de25 + 'extra = 1\n', "needs producer")):
                with self.subTest(name):
                    (Path(root) / listed).write_text(good + text)
                    with self.assertRaisesRegex(core_family.FamilyError, message):
                        core_family.de25_cores(root)

    def test_spectrum_review_tables_come_from_its_family_file(self):
        from boards.de25nano.scanout import async_inputs, machine_findings
        for core in ("fes.spectrum", "fes.spectrum128", "fes.spectrum-plus3", "fes.pentagon"):
            self.assertNotIn(core, machine_findings.TABLES)
            self.assertEqual(machine_findings.table_path(core), "boards/de25nano/spectrum/signoff_bases.py")
            self.assertEqual(async_inputs._family_selection(core),
                             ("computer", "boards/de25nano/producers/build_spectrum_package.py"))
        self.assertIsNone(machine_findings.table_path("fes.menu"))
        self.assertIsNone(async_inputs._family_selection("fes.menu"))


if __name__ == "__main__":
    unittest.main()
