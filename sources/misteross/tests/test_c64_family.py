"""The C64 family's own checks of its fes/core.toml rows (ADR 0013).

This file moves with the family. fes's tests check the registry, recipe and
P&R mechanisms on fixtures and on cores that stay in fes; what is true only of
the C64 is checked here, in fes's tree or in an assembled family tree.
"""
from pathlib import Path
import tomllib
import unittest

from scripts import core_family, pnr_recipe
from tests import test_pnr_recipes

ROOT = Path(__file__).resolve().parents[1]
FES = ROOT.parents[1]

FAMILY = "sources/misteross/cores/fes-c64/fes/core.toml"
LOCK_SHA256 = "ed100d5bfdbcea7d2dd85494f3d71570c32900abe13db7804a9b3a0c3cc2ac3a"
RECIPE_SHA256, ARGV_SHA256 = ("7317b2660f68c16673ffbf1e83149c0de83f338bbb658826671dc5ce6e5f09d0",
                              "c2e4c7f95f2446a45d13cefa0d82d878caeebd11158a2f0117a276af5ba55843")
ARGV_MATRIX_SHA256 = "07b695c4e8ae689f23ec6bf0acbea36ace49909e556e361ead96df6fdeadd186"


class C64FamilyTest(unittest.TestCase):
    def registry(self):
        return tomllib.loads((FES / "config/core-recipes.toml").read_text())

    def rows(self):
        return {row.get("board", "de10-nano"): row for row in core_family.recipes(self.registry(), FES)
                if row["core_id"] == "fes.c64"}

    def test_rows_come_from_the_family_file(self):
        registry = self.registry()
        self.assertIn(FAMILY, registry["families"])
        self.assertFalse(any(row["core_id"] == "fes.c64" for row in registry["recipes"]))
        self.assertEqual(sorted(self.rows()), ["de10-nano", "de25-nano"])
        self.assertEqual(core_family.simulations(registry, FES)["c64"]["smoke"], ("sim-fes-c64-smoke",))

    def test_recipes_name_the_family_producers_and_lock(self):
        de10, de25 = self.rows()["de10-nano"], self.rows()["de25-nano"]
        self.assertEqual((de10["producer_script"], de10["producer_module"]),
                         ("scripts/build_fes_c64_oss.py", "scripts.build_fes_c64_oss"))
        self.assertEqual(de10["authenticate"], "_authenticate_c64_tools")
        self.assertEqual(de10["lock_path"], "cores/fes-c64/toolchain.lock")
        self.assertEqual((de10["package_dir_env"], de10["package_selection_env"]),
                         ("FES_C64_PACKAGE_DIR", "FES_C64_PACKAGE_SELECTION"))
        self.assertEqual(de25["producer_module"], "boards.de25nano.producers.build_c64_package")
        self.assertEqual(de25["toolchain"], "quartus")

    def test_pnr_recipe_lock_and_argv_goldens(self):
        test_pnr_recipes.check_lock(self, self.rows()["de10-nano"], LOCK_SHA256, option_count=134)
        test_pnr_recipes.check_goldens(self, "fes.c64", RECIPE_SHA256, ARGV_SHA256, ARGV_MATRIX_SHA256)
        recipe = pnr_recipe.recipe_for("fes.c64")
        self.assertEqual(recipe["backend"], "HIP")
        self.assertFalse(recipe["timing_allow_fail"])


if __name__ == "__main__":
    unittest.main()
