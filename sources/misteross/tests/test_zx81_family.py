"""The ZX81 family's own checks of its fes/core.toml rows (ADR 0013).

This file moves with the family. fes's tests check the registry and recipe
mechanisms on fixtures and on cores that stay in fes; what is true only of the
ZX81 is checked here, in fes's tree or in an assembled family tree.
"""
from pathlib import Path
import tomllib
import unittest

from scripts import core_family, pnr_recipe
from scripts.source_closure import load_manifest
from tests import test_pnr_recipes
from tests.test_source_closure import check_session_display_closure

FES = Path(__file__).resolve().parents[3]
FAMILY = "sources/misteross/cores/fes-zx81/fes/core.toml"
# The advisory nextpnr row: its lock, recipe, argv and flags.
LOCK_SHA256 = "8352a641e8877c352e4fb565c46d4a823ce39a53a874635ef582d76e73dfea42"
RECIPE_SHA256, ARGV_SHA256 = ("9bc04386391dad1f1991315d44866f283758dfe5fe1d421af5eab848832c8340",
                              "1a99f0e9f4026971913ec926e4836f3ed84f5cd1de3bc55e233beb3c677f0d95")
ARGV_MATRIX_SHA256 = "949fc3d65ea57966453b12b924c229f30974afb83311d95e0d1cdd544d529a16"
FLAGS_SHA256 = "0d8e2411d19f74c2af22177bb9c5836ab7cb0e7713e5931f0eca7b0b11914d7e"


class Zx81FamilyTest(unittest.TestCase):
    def registry(self):
        return tomllib.loads((FES / "config/core-recipes.toml").read_text())

    def rows(self):
        return {row.get("board", "de10-nano"): row for row in core_family.recipes(self.registry(), FES)
                if row["core_id"] == "fes.zx81"}

    def test_rows_come_from_the_family_file(self):
        registry = self.registry()
        self.assertIn(FAMILY, registry["families"])
        self.assertFalse(any(row["core_id"] == "fes.zx81" for row in registry["recipes"]))
        self.assertEqual(sorted(self.rows()), ["de10-nano", "de25-nano"])
        simulations = core_family.simulations(registry, FES)["zx81"]
        self.assertEqual(simulations, {"full": ("sim-fes-zx81",), "smoke": ("sim-fes-zx81-smoke",)})

    def test_recipes_name_the_family_producers_and_locks(self):
        de10, de25 = self.rows()["de10-nano"], self.rows()["de25-nano"]
        self.assertEqual((de10["producer_module"], de10["lock_path"], de10["quartus"]["edition"]),
                         ("scripts.build_fes_zx81_quartus", "cores/fes-zx81/quartus.lock", "lite"))
        self.assertEqual((de25["producer_module"], de25["lock_path"], de25["quartus"]["edition"]),
                         ("boards.de25nano.producers.build_zx81_package", "boards/de25nano/quartus.lock", "pro"))
        for row in (de10, de25):
            self.assertEqual((row["package_dir_env"], row["package_selection_env"]),
                             ("FES_ZX81_PACKAGE_DIR", "FES_ZX81_PACKAGE_SELECTION"))

    def test_advisory_nextpnr_row_lock_and_argv_goldens(self):
        # The package recipe stays Quartus; only pnr_recipe sees the nextpnr row.
        self.assertEqual(self.rows()["de10-nano"]["toolchain"], "quartus")
        advisory = core_family.advisory_recipes(self.registry(), FES)["fes.zx81"]
        self.assertEqual((advisory["producer_module"], advisory["lock_path"]),
                         ("scripts.build_fes_zx81_oss", "cores/fes-zx81/toolchain.lock"))
        test_pnr_recipes.check_lock(self, advisory, LOCK_SHA256, option_count=105)
        test_pnr_recipes.check_goldens(self, "fes.zx81", RECIPE_SHA256, ARGV_SHA256, ARGV_MATRIX_SHA256, FLAGS_SHA256)
        self.assertEqual(pnr_recipe.recipe_for("fes.zx81")["backend"], "HIP")

    def test_nextpnr_producer_captures_the_session_display(self):
        check_session_display_closure(self, load_manifest(), "build_fes_zx81_oss")


if __name__ == "__main__":
    unittest.main()
