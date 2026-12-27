"""The Atari ST family's own checks of its fes/core.toml rows (ADR 0013).

This file moves with the family. fes's tests check the registry, recipe and
P&R mechanisms on fixtures and on cores that stay in fes; what is true only of
the Atari ST is checked here, in fes's tree or in an assembled family tree.
"""
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tomllib
import unittest
import unittest.mock

from scripts import core_family, pnr_recipe
from tests import test_pnr_recipes

ROOT = Path(__file__).resolve().parents[1]
FES = ROOT.parents[1]

FAMILY = "sources/misteross/cores/fes-atari-st/fes/core.toml"
LOCK_SHA256 = "25188e8604ef6d7df4f3805eed967ff87bf796a52273b4042e1bd64fad6c423a"
RECIPE_SHA256, ARGV_SHA256 = ("024942708300607968eb887324d48912d50c96634fe7ea0cd1a74d16776dbfd0",
                              "31597590be7e868a81521a62ceaa190e7af72dfffc106b9c5898646ea56e040a")
ARGV_MATRIX_SHA256 = "36c86eaedd189ac95d79f18c08cd140d6def21d83613e863d6dae20567ab6d84"


class AtariStFamilyTest(unittest.TestCase):
    def registry(self):
        return tomllib.loads((FES / "config/core-recipes.toml").read_text())

    def rows(self):
        return {row.get("board", "de10-nano"): row for row in core_family.recipes(self.registry(), FES)
                if row["core_id"] == "fes.atari-st"}

    def test_rows_come_from_the_family_file(self):
        registry = self.registry()
        self.assertIn(FAMILY, registry["families"])
        self.assertFalse(any(row["core_id"] == "fes.atari-st" for row in registry["recipes"]))
        self.assertEqual(sorted(self.rows()), ["de10-nano", "de25-nano"])
        self.assertEqual(core_family.simulations(registry, FES)["atari-st"],
                         {"full": ("sim-fes-atari-st",), "smoke": ("sim-fes-atari-st-smoke",)})
        self.assertIn("boards/de25nano/atari-st/hdmi_pr_persona/persona_atari_st.py",
                      core_family.hdmi_pr_personas(registry, FES))

    def test_review_tables_come_from_the_family_file(self):
        from boards.de25nano.scanout import async_inputs, machine_findings
        self.assertNotIn("fes.atari-st", machine_findings.TABLES)
        self.assertEqual(machine_findings.table_path("fes.atari-st"), "boards/de25nano/atari-st/signoff_bases.py")
        self.assertEqual(async_inputs._family_selection("fes.atari-st"),
                         ("computer", "boards/de25nano/producers/build_atari_st_package.py"))

    def test_recipes_name_the_family_producers_and_lock(self):
        de10, de25 = self.rows()["de10-nano"], self.rows()["de25-nano"]
        self.assertEqual((de10["producer_script"], de10["producer_module"]),
                         ("scripts/build_fes_atari_st_oss.py", "scripts.build_fes_atari_st_oss"))
        self.assertEqual(de10["authenticate"], "_authenticate_atari_st_tools")
        self.assertEqual(de10["lock_path"], "cores/fes-atari-st/toolchain.lock")
        self.assertEqual(de10["selection_filename"], "fes-atari-st.package-selection.toml")
        self.assertEqual((de10["package_dir_env"], de10["package_selection_env"]),
                         ("FES_ATARI_ST_PACKAGE_DIR", "FES_ATARI_ST_PACKAGE_SELECTION"))
        self.assertEqual(de10["video_profiles"], ["direct", "scanlines"])
        # A missed fit leaves the core out of an image instead of failing it.
        self.assertIs(de10["optional"], True)
        self.assertEqual(de25["producer_module"], "boards.de25nano.producers.build_atari_st_package")
        self.assertEqual(de25["toolchain"], "quartus")

    def test_pnr_recipe_lock_and_argv_goldens(self):
        test_pnr_recipes.check_lock(self, self.rows()["de10-nano"], LOCK_SHA256, option_count=105)
        test_pnr_recipes.check_goldens(self, "fes.atari-st", RECIPE_SHA256, ARGV_SHA256, ARGV_MATRIX_SHA256)
        self.assertEqual(pnr_recipe.recipe_for("fes.atari-st")["backend"], "HIP")

    def test_toolchain_target_selects_the_family_lock(self):
        result = subprocess.run(["make", "-n", "toolchain-fes-atari-st"], cwd=ROOT, text=True,
                                capture_output=True, check=False)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(str(ROOT / "cores/fes-atari-st/toolchain.lock"), result.stdout)

    def test_cuda_lane_uses_the_shared_configuration(self):
        from scripts import build_fes_atari_st_oss, fes_build_common
        with unittest.mock.patch.dict(os.environ, {}, clear=False):
            os.environ.pop("FES_TOOLCHAIN_CUDA_ARCHITECTURES", None)
            self.assertEqual(build_fes_atari_st_oss.gpu_choice("CUDA"),
                             ("cuda", "unused", fes_build_common.FES_CUDA_TOOLCHAIN_CONFIGURATION))

    def test_simulations_fetch_the_emutos_that_fes_bundles(self):
        from scripts import fetch_atari_st_emutos as sim
        spec = importlib.util.spec_from_file_location("fes_bundled_firmware", FES / "scripts/bundled_firmware.py")
        bundled = importlib.util.module_from_spec(spec)
        # fes's scripts/cores.py must not stay loaded in place of the cores/ directory here.
        with unittest.mock.patch.dict(sys.modules), \
                unittest.mock.patch.object(sys, "path", [str(FES / "scripts"), *sys.path]):
            sys.modules.pop("cores", None)
            spec.loader.exec_module(bundled)
        emutos = next(entry for entry in bundled.FIRMWARE if entry["core_id"] == "fes.atari-st")
        archive = bundled.ARCHIVES["emutos-192k"]
        self.assertEqual((archive["url"], archive["sha256"]), (sim.URL, sim.ARCHIVE_SHA256))
        self.assertEqual(emutos["sha256"], sim.ROM_SHA256)
        self.assertIn(sim.SOURCE_COMMIT, emutos["notice"])

    def test_source_closure_lives_beside_the_family(self):
        own = json.loads((ROOT / "cores/fes-atari-st/source_closures.json").read_text())
        self.assertEqual(set(own), {"build_fes_atari_st_oss"})
        shared = json.loads((ROOT / "scripts/source_closures.json").read_text())
        self.assertNotIn("build_fes_atari_st_oss", shared)


if __name__ == "__main__":
    unittest.main()
