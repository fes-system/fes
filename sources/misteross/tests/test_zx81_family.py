"""The ZX81 family's own checks of its fes/core.toml rows (ADR 0013).

This file moves with the family. fes's tests check the registry and recipe
mechanisms on fixtures and on cores that stay in fes; what is true only of the
ZX81 is checked here, in fes's tree or in an assembled family tree.
"""
from pathlib import Path
import tomllib
import unittest

from scripts import core_family

FES = Path(__file__).resolve().parents[3]
FAMILY = "sources/misteross/cores/fes-zx81/fes/core.toml"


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


if __name__ == "__main__":
    unittest.main()
