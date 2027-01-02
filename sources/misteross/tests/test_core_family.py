"""In-tree native family files, cores/fes-<family>/fes/core.toml (ADR 0013)."""
from pathlib import Path
import tempfile
import unittest

from scripts import core_family


class CoreFamilyTest(unittest.TestCase):
    def write(self, root, family, text):
        path = Path(root) / f"sources/misteross/cores/fes-{family}/fes/core.toml"
        path.parent.mkdir(parents=True)
        path.write_text(text)
        return path.relative_to(root).as_posix()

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
                    ("advisory board", good.replace('core_id = "fes.demo"\n', 'core_id = "fes.demo"\ntoolchain = "quartus"\n') +
                     '[[advisory_recipes]]\ncore_id = "fes.demo"\nboard = "de25-nano"\n', "without a board"),
                    ("advisory twice", good.replace('core_id = "fes.demo"\n', 'core_id = "fes.demo"\ntoolchain = "quartus"\n') +
                     '[[advisory_recipes]]\ncore_id = "fes.demo"\n' * 2, "one for each core"),
                    ("advisory without Quartus", good + '[[advisory_recipes]]\ncore_id = "fes.demo"\n',
                     "need a DE10 Quartus recipe"),
                    ("tier", good.replace("full =", "nightly ="), "needs full")):
                with self.subTest(name):
                    (Path(root) / listed).write_text(text)
                    with self.assertRaisesRegex(core_family.FamilyError, message):
                        core_family.recipes({"families": [listed]}, root)
            for families in (["config/core.toml"], [listed, listed], "x"):
                with self.subTest(families=families), self.assertRaises(core_family.FamilyError):
                    core_family.paths({"families": families}, root)


    def test_advisory_rows_stay_out_of_the_recipes(self):
        text = ('version = 1\nfamily = "demo"\ncores = ["fes.demo"]\n[simulations.demo]\nfull = ["sim-fes-demo"]\n'
                '[[recipes]]\ncore_id = "fes.demo"\ntoolchain = "quartus"\n'
                '[[advisory_recipes]]\ncore_id = "fes.demo"\ngpu_router = "HIP"\n')
        with tempfile.TemporaryDirectory() as root:
            registry = {"families": [self.write(root, "demo", text)]}
            self.assertEqual(core_family.recipes(registry, root), [{"core_id": "fes.demo", "toolchain": "quartus"}])
            self.assertEqual(core_family.advisory_recipes(registry, root),
                             {"fes.demo": {"core_id": "fes.demo", "gpu_router": "HIP"}})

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

    def test_members_widen_personas_and_de25_tables(self):
        head = 'version = 1\nfamily = "pc"\nmembers = ["xt", "at"]\ncores = ["fes.xt-dos", "fes.at", "fes.other"]\n'
        body = ('[simulations.xt]\nfull = ["sim-fes-xt"]\n'
                + "".join(f'[[recipes]]\ncore_id = "{core}"\n' for core in ("fes.xt-dos", "fes.at", "fes.other")))
        personas = 'hdmi_pr_personas = ["boards/de25nano/xt/hdmi_pr_persona/persona_xt.py"]\n'
        table = ('[de25."fes.{core}"]\nproducer = "boards/de25nano/producers/build_{name}_package.py"\n'
                 'input_profile = "{profile}"\nsignoff_bases = "boards/de25nano/{name}/signoff_bases.py"\n')
        xt = table.format(core="xt-dos", name="xt", profile="computer")
        at = table.format(core="at", name="at", profile="scanout")
        path = Path("cores/fes-pc/fes/core.toml")
        family = core_family.load(path, (head + personas + body + xt + at).encode())
        self.assertEqual(family["names"], ("pc", "xt", "at"))
        self.assertEqual({core: (row["producer"], row["input_profile"]) for core, row in family["de25"].items()}, {
            "fes.xt-dos": ("boards/de25nano/producers/build_xt_package.py", "computer"),
            "fes.at": ("boards/de25nano/producers/build_at_package.py", "scanout")})
        self.assertEqual([core_family.core_name(core, family["names"]) for core in family["cores"]], ["xt", "at", "pc"])
        for name, text, message in (
                ("twice", head.replace('"at"]\n', '"xt"]\n') + body, "members must list"),
                ("itself", head.replace('"at"]\n', '"pc"]\n') + body, "members must list"),
                ("shared", head.replace('"at"]\n', '"common"]\n') + body, "members must list"),
                ("not a list", head.replace('["xt", "at"]', '"xt"') + body, "members must list"),
                ("persona", head + personas.replace("/xt/", "/st/") + body, "hdmi_pr_personas must list"),
                ("core", head + body + xt.replace("fes.xt-dos", "fes.st"), "does not list"),
                ("producer", head + body + xt.replace("build_xt", "build_st"), "producer must be")):
            with self.subTest(name), self.assertRaisesRegex(core_family.FamilyError, message):
                core_family.load(path, text.encode())


if __name__ == "__main__":
    unittest.main()
