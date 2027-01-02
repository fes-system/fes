"""The PC family's own checks of its fes/core.toml rows (ADR 0013).

This file moves with the family. fes's tests check the registry and recipe
mechanisms on fixtures and on cores that stay in fes; what is true only of the
PC/XT, 286, 386 and Pentium-class machines is checked here, in fes's tree or
in an assembled family tree.
"""
from pathlib import Path
import sys
import tomllib
import unittest

from scripts import core_family

ROOT = Path(__file__).resolve().parents[1]
FES = ROOT.parents[1]
FAMILY = "sources/misteross/cores/fes-pc/fes/core.toml"
CORES = ("fes.pcxt-dos", "fes.pc286", "fes.pc386", "fes.pcp5")


class PcFamilyTest(unittest.TestCase):
    def setUp(self):
        self.registry = tomllib.loads((FES / "config/core-recipes.toml").read_text())
        self.family = core_family.load(FES / FAMILY)
        self.rows = {(row["core_id"], row.get("board", "de10-nano")): row for row in self.family["recipes"]}

    def test_rows_come_from_the_family_file(self):
        self.assertIn(FAMILY, self.registry["families"])
        self.assertFalse([row for row in self.registry["recipes"] if row["core_id"] in CORES])
        self.assertEqual(self.family["cores"], CORES)
        self.assertEqual(set(self.rows), {
            ("fes.pcxt-dos", "de10-nano"), ("fes.pcxt-dos", "de25-nano"), ("fes.pc286", "de10-nano"),
            ("fes.pc386", "de10-nano"), ("fes.pc386", "de25-nano"), ("fes.pcp5", "de25-nano")})

    def test_producers_read_their_own_row(self):
        sys.path.insert(0, str(ROOT / "cores/fes-pc386/tools"))
        self.addCleanup(sys.path.remove, str(ROOT / "cores/fes-pc386/tools"))
        import build_pc386_product
        from scripts import build_fes_pc286_quartus, build_fes_pcxt_quartus
        for producer, core in ((build_fes_pcxt_quartus, "fes.pcxt-dos"), (build_fes_pc286_quartus, "fes.pc286"),
                               (build_pc386_product, "fes.pc386")):
            with self.subTest(core=core):
                self.assertEqual(producer.REGISTRY, FAMILY)
                self.assertEqual(producer.selected_recipe(ROOT), self.rows[core, "de10-nano"])

    def test_kit_checks_and_locks(self):
        xt, at = self.rows["fes.pcxt-dos", "de10-nano"], self.rows["fes.pc386", "de10-nano"]
        self.assertEqual((xt["hil_check"], xt["hil_kits"]), ("scripts/pcxt_dos_hil_acceptance.py", ["DE10"]))
        self.assertEqual((at["hil_check"], at["hil_kits"]), ("scripts/powerboat/nightly-pc386-smoke.py", ["DE10"]))
        self.assertEqual(at["producer_arguments"], ["--with-lockstep", "--seed", "1"])
        for (core, board), row in self.rows.items():
            with self.subTest(core=core, board=board):
                self.assertTrue((ROOT / row["lock_path"]).is_file())
                self.assertTrue((ROOT / row["producer_script"]).is_file())

    def test_review_tables_come_from_the_family_file(self):
        from boards.de25nano.scanout import async_inputs, machine_findings
        for core, name in (("fes.pcxt-dos", "pcxt"), ("fes.pc386", "pc386"), ("fes.pcp5", "pcp5")):
            with self.subTest(core=core):
                self.assertNotIn(core, machine_findings.TABLES)
                self.assertEqual(machine_findings.table_path(core), f"boards/de25nano/{name}/signoff_bases.py")
                self.assertEqual(async_inputs._family_selection(core),
                                 ("computer", f"boards/de25nano/producers/build_{name}_package.py"))

    def test_every_simulation_target_is_in_the_family_makefile(self):
        makefile = (ROOT / "cores/fes-pc/core.mk").read_text()
        for name, tiers in self.family["simulations"].items():
            for target in {target for targets in tiers.values() for target in targets}:
                with self.subTest(family=name, target=target):
                    self.assertRegex(makefile, rf"(?m)^{target}:")


if __name__ == "__main__":
    unittest.main()
