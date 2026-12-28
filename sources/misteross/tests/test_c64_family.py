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
LOCK_SHA256 = "445890cf747cc36a028418353f972f417620c82d99800646fe8b2b1484898b30"
RECIPE_SHA256, ARGV_SHA256 = ("e1aa288fd4e93210f1297adc09a8ff3ef90820e1b7e0feafef1f699535333192",
                              "86b9d7ef13b01b2ff5c1f2cc2e979d117e8e1470aeaf88ce85483163048b6134")
ARGV_MATRIX_SHA256 = "ed1c7847679e3d9d18654e7e32892c2e585cc1317dd058a865668bb8860223f1"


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
        self.assertEqual(de10["selection_filename"], "fes-c64.package-selection.toml")
        self.assertEqual(de10["quartus_role"], "no oracle required")

    def test_joystick_port_bench_runs_in_the_full_c64_suite(self):
        makefile = (ROOT / "cores/fes-c64/core.mk").read_text()
        group = next(line for line in makefile.splitlines()
                     if line.startswith("sim-fes-c64-system-group:"))
        self.assertIn(" sim-fes-c64-joyports ", group + " ")

    def test_pnr_recipe_lock_and_argv_goldens(self):
        test_pnr_recipes.check_lock(self, self.rows()["de10-nano"], LOCK_SHA256)
        test_pnr_recipes.check_goldens(self, "fes.c64", RECIPE_SHA256, ARGV_SHA256, ARGV_MATRIX_SHA256)
        self.assertEqual(pnr_recipe.recipe_for("fes.c64")["backend"], "HIP")


if __name__ == "__main__":
    unittest.main()
