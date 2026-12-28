"""The C64 family's own checks of its fes/core.toml rows (ADR 0013).

This file moves with the family. fes's tests check the registry, recipe and
P&R mechanisms on fixtures and on cores that stay in fes; what is true only of
the C64 is checked here, in fes's tree or in an assembled family tree.
"""
import hashlib
import json
from pathlib import Path
import subprocess
import sys
import tempfile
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



STAGE = """
import json, sys
from pathlib import Path
sys.path.insert(0, sys.argv[1] + "/scripts")
import bundled_firmware as fw
entry, = [e for e in fw.family_firmware(sys.argv[1]) if e["core_id"] == "fes.c64"]
if sys.argv[2] == "entry":
    print(json.dumps(dict(entry, files=fw.open_rom_files(entry, sys.argv[1]), github_raw=fw.GITHUB_RAW)))
elif sys.argv[2] == "image":
    sys.stdout.buffer.write(fw.assemble_family_rom(entry["builder"], sys.argv[1]))
else:
    print(json.dumps(fw.stage_catalog(Path(sys.argv[4]), Path(sys.argv[2]), sys.argv[3], (entry,))))
"""


def bundled_firmware(*args):
    """Run fes's catalog firmware stager (scripts/bundled_firmware.py at the tree's root).

    It runs in its own interpreter: fes's scripts/ and this tree's cores/
    package would otherwise share the module name cores.
    """
    return subprocess.run([sys.executable, "-I", "-c", STAGE, str(FES), *map(str, args)],
                          check=True, capture_output=True, cwd=FES).stdout


class C64OpenRomTest(unittest.TestCase):
    def test_the_open_rom_stages_from_its_declared_sources_only(self):
        entry = json.loads(bundled_firmware("entry"))
        self.assertEqual((entry["id"], entry["rom_id"], entry["size"], entry["version"]),
                         ("fes-open-c64", "c64-firmware", 36864, "1.2"))
        files = entry["files"]
        self.assertIn(entry["builder"], files)
        with tempfile.TemporaryDirectory() as temporary:
            tree = Path(temporary) / "tree"
            for name in files:
                path = tree / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_bytes((FES / name).read_bytes())
            git = ["git", "-C", str(tree), "-c", "user.name=t", "-c", "user.email=t@example.invalid"]
            subprocess.run(git + ["init", "-q"], check=True)
            subprocess.run(git + ["add", "."], check=True)
            subprocess.run(git + ["commit", "-q", "-m", "C64"], check=True)
            commit = subprocess.run(git + ["rev-parse", "HEAD"], check=True,
                                    capture_output=True, text=True).stdout.strip()

            target = Path(temporary) / "catalog"
            staged, = json.loads(bundled_firmware(tree, commit, target))
            obj = target / "fes-open-c64"
            self.assertEqual(json.loads((obj / "manifest.json").read_text()), staged)
            self.assertIn("Disk saves and program tapes", staged["notice"])
            self.assertEqual(staged["licence"], "GPL-3.0-or-later AND MIT")
            licence = (obj / "LICENSE.txt").read_bytes()
            for name in entry["licence_paths"]:
                self.assertIn((FES / name).read_bytes(), licence)
            self.assertLessEqual(len(licence), 65536)
            image = (obj / "c64-firmware.bin").read_bytes()
            self.assertEqual(hashlib.sha256(image).hexdigest(), staged["sha256"])
            self.assertEqual(image, bundled_firmware("image"))
            self.assertEqual(staged["sources"], [
                {"url": f"{entry['github_raw']}/{commit}/{name}",
                 "sha256": hashlib.sha256((FES / name).read_bytes()).hexdigest()} for name in files])
            self.assertEqual(staged["origins"], staged["sources"][:1])
            (tree / "sources/misteross/cores/fes-c64/openrom/drive.asm").write_text("drift")
            with self.assertRaises(subprocess.CalledProcessError) as refused:
                bundled_firmware(tree, commit, Path(temporary) / "other")
            self.assertIn(b"drive.asm differs from", refused.exception.stderr)

if __name__ == "__main__":
    unittest.main()
