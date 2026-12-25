"""The Spectrum family's own checks of its fes/core.toml rows (ADR 0013).

This file moves with the family. fes's tests check the registry, recipe and
P&R mechanisms on fixtures and on cores that stay in fes; what is true only of
the Spectrum is checked here, in fes's tree or in an assembled family tree.
"""
from pathlib import Path
import sys
import tomllib
import unittest

from scripts import core_family, pnr_recipe
from tests import test_pnr_recipes

ROOT = Path(__file__).resolve().parents[1]
FES = ROOT.parents[1]
sys.path.insert(0, str(FES / "scripts"))
import recipes  # noqa: E402

FAMILY = "sources/misteross/cores/fes-spectrum/fes/core.toml"
LOCK_SHA256 = "adfc45aebd07d4dbae3591c4ff2c12b72886dfdb458f6727cd19f540d7be3e1d"
RECIPE_SHA256, ARGV_SHA256 = ("09c8a0e75e87113ac9cfd5a05071d62431ce8427b4d7b95c38897d5e95305c29",
                              "df1e8572d39b1baa8febcd96bee550765c2d5451b27baea60682e52a5d87f21d")
ARGV_MATRIX_SHA256 = "e3836e041f0ebefcf4eeff1c8969849321ce5f9ada1ed30e499cc2064febe060"


class SpectrumFamilyTest(unittest.TestCase):
    def registry(self):
        return tomllib.loads((FES / "config/core-recipes.toml").read_text())

    def test_rows_come_from_the_family_file(self):
        registry = self.registry()
        self.assertIn(FAMILY, registry["families"])
        self.assertFalse(any(row["core_id"] == "fes.spectrum" for row in registry["recipes"]))
        rows = [row for row in core_family.recipes(registry, FES) if row["core_id"] == "fes.spectrum"]
        self.assertEqual(sorted(row.get("board", "de10-nano") for row in rows), ["de10-nano", "de25-nano"])
        self.assertEqual(core_family.simulations(registry, FES)["spectrum"],
                         {"full": ("sim-fes-spectrum",), "smoke": ("sim-fes-spectrum-smoke",)})
        self.assertIn("boards/de25nano/spectrum/hdmi_pr_persona/persona_spectrum.py",
                      core_family.hdmi_pr_personas(registry, FES))

    def test_review_tables_come_from_the_family_file(self):
        from boards.de25nano.scanout import async_inputs, machine_findings
        self.assertNotIn("fes.spectrum", machine_findings.TABLES)
        self.assertEqual(machine_findings.table_path("fes.spectrum"), "boards/de25nano/spectrum/signoff_bases.py")
        self.assertEqual(async_inputs._family_selection("fes.spectrum"),
                         ("computer", "boards/de25nano/producers/build_spectrum_package.py"))

    def test_recipes_name_the_family_producers_and_lock(self):
        de10 = recipes.recipe_for("fes.spectrum")
        self.assertEqual((de10.producer_script, de10.producer_module),
                         ("scripts/build_fes_spectrum_oss.py", "scripts.build_fes_spectrum_oss"))
        self.assertEqual(de10.lock_path, "cores/fes-spectrum/toolchain.lock")
        self.assertEqual(de10.selection_filename, "fes-spectrum.package-selection.toml")
        self.assertEqual(de10.authenticate, "_authenticate_spectrum_tools")
        self.assertEqual((de10.package_dir_env, de10.package_selection_env),
                         ("FES_SPECTRUM_PACKAGE_DIR", "FES_SPECTRUM_PACKAGE_SELECTION"))
        self.assertEqual((de10.gpu_router, de10.hip_architectures), ("HIP", "gfx1100;gfx1201"))
        self.assertEqual(de10.quartus_role, "no oracle required")
        self.assertEqual(de10.cache_root, recipes.TOOLCHAIN_CACHE_ROOT)
        de25 = recipes.recipe_for("fes.spectrum", board="de25-nano")
        self.assertEqual(de25.producer_module, "boards.de25nano.producers.build_spectrum_package")
        self.assertEqual((de25.toolchain, de25.board), ("quartus", "de25-nano"))

    def test_pnr_recipe_lock_and_argv_goldens(self):
        registry = self.registry()
        entry = next(row for row in core_family.recipes(registry, FES)
                     if row["core_id"] == "fes.spectrum" and row.get("toolchain", "oss") == "oss")
        test_pnr_recipes.check_lock(self, entry, LOCK_SHA256)
        test_pnr_recipes.check_goldens(self, "fes.spectrum", RECIPE_SHA256, ARGV_SHA256, ARGV_MATRIX_SHA256)
        self.assertEqual(pnr_recipe.recipe_for("fes.spectrum")["backend"], "HIP")


if __name__ == "__main__":
    unittest.main()
