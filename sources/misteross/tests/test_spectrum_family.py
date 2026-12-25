"""The Spectrum family's own checks of its fes/core.toml rows (ADR 0013).

This file moves with the family. fes's tests check the registry, recipe and
P&R mechanisms on fixtures and on cores that stay in fes; what is true only of
the Spectrum is checked here, in fes's tree or in an assembled family tree.
"""
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import shutil
import subprocess
import tomllib
import unittest
import unittest.mock

from scripts import core_family, pnr_recipe
from boards.de25nano.producers import build_spectrum_package
from tests import (test_build_de25_machine_package, test_de25_async_inputs, test_de25_machine_constraints, test_de25_machine_findings,
                   test_de25nano_machines, test_pnr_recipes, test_source_closure)

ROOT = Path(__file__).resolve().parents[1]
FES = ROOT.parents[1]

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
        rows = {row.get("board", "de10-nano"): row for row in core_family.recipes(self.registry(), FES)
                if row["core_id"] == "fes.spectrum"}
        de10 = rows["de10-nano"]
        self.assertEqual((de10["producer_script"], de10["producer_module"]),
                         ("scripts/build_fes_spectrum_oss.py", "scripts.build_fes_spectrum_oss"))
        self.assertEqual(de10["lock_path"], "cores/fes-spectrum/toolchain.lock")
        self.assertEqual(de10["selection_filename"], "fes-spectrum.package-selection.toml")
        self.assertEqual(de10["authenticate"], "_authenticate_spectrum_tools")
        self.assertEqual((de10["package_dir_env"], de10["package_selection_env"]),
                         ("FES_SPECTRUM_PACKAGE_DIR", "FES_SPECTRUM_PACKAGE_SELECTION"))
        self.assertEqual((de10["gpu_router"], de10["hip_architectures"]), ("HIP", "gfx1100;gfx1201"))
        self.assertEqual(de10["quartus_role"], "no oracle required")
        de25 = rows["de25-nano"]
        self.assertEqual(de25["producer_module"], "boards.de25nano.producers.build_spectrum_package")
        self.assertEqual(de25["toolchain"], "quartus")

    def test_pnr_recipe_lock_and_argv_goldens(self):
        registry = self.registry()
        entry = next(row for row in core_family.recipes(registry, FES)
                     if row["core_id"] == "fes.spectrum" and row.get("toolchain", "oss") == "oss")
        test_pnr_recipes.check_lock(self, entry, LOCK_SHA256)
        test_pnr_recipes.check_goldens(self, "fes.spectrum", RECIPE_SHA256, ARGV_SHA256, ARGV_MATRIX_SHA256)
        self.assertEqual(pnr_recipe.recipe_for("fes.spectrum")["backend"], "HIP")

    def test_signoff_table_reviews_the_min_scanout_frame_status_rows(self):
        test_de25_machine_findings.check_min_scanout_frame_status(
            self, "fes.spectrum", "spectrum/spectrum-clocks.sdc")


class SpectrumAsyncInputTest(unittest.TestCase):
    setUp = test_de25_async_inputs.AsyncInputBindingTests.setUp

    def test_binds_to_the_spectrum_computer_recipe(self):
        record = json.dumps({'format': 1, 'recipe':
            'boards/de25nano/producers/build_spectrum_package.py', 'revision': 'a' * 40,
            'parameters': {'core_id': 'fes.spectrum'}}).encode()
        identity = hashlib.sha256(record).hexdigest()[:32]
        (self.root / 'build-inputs.json').write_bytes(record)
        (self.hps / 'inputs.json').write_text(json.dumps({
            'fes_revision': 'a' * 40, 'computer': {'build_id': identity}}))

        result = test_de25_async_inputs.async_inputs.bindings(self.fit)

        self.assertEqual(result['build_record_sha256'], hashlib.sha256(record).hexdigest())


BOARD = ROOT / "boards/de25nano"
_board_spec = importlib.util.spec_from_file_location("de25_spectrum_family_board", BOARD / "machine/board.py")
board = importlib.util.module_from_spec(_board_spec)
_board_spec.loader.exec_module(board)
SpectrumDerivations = test_de25nano_machines.suite("de25_spectrum_build_tests", "spectrum")


class SpectrumMachineTest(unittest.TestCase):
    """The Spectrum's DE25 machine against the shared DE25 machine rules."""

    @unittest.skipUnless(shutil.which("tclsh"), "Tcl required")
    def test_sdc_gp_endpoint_patterns_are_literal(self):
        test_de25_machine_constraints.check_sdc(self, BOARD / "spectrum/spectrum-clocks.sdc")

    def test_uses_the_window_and_no_response_fifo_storage(self):
        source = (BOARD / "spectrum/build.py").read_text()
        self.assertIn("\nWINDOW = True\n", source)
        self.assertNotIn("RESPONSE_FIFO_STORAGE", source)
        self.assertTrue(board.has_window(board.load(BOARD / "spectrum/build.py", "de25_spectrum_window"), "48"))

    def test_transport_slice_matches_the_shared_slice(self):
        lanes = {}
        for name, path in (("spectrum", "spectrum/derive.py"), ("shared", "machine/transport.py")):
            spec = importlib.util.spec_from_file_location(f"de25_{name}_transport", BOARD / path)
            lanes[name] = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(lanes[name])
        source = (BOARD / "zx81-hps/fes_de25_computer.v").read_bytes()
        self.assertEqual(lanes["spectrum"].transport(source), lanes["shared"].transport(source))

    @unittest.skipUnless(test_de25nano_machines.TOOLS, "requires Verilator and C++")
    def test_models_on_the_standard_shell(self):
        test_de25nano_machines.MachineSimulationTests.simulate(self, "spectrum", 1800)


class SpectrumSourceClosureTest(unittest.TestCase):
    def test_closure_lives_beside_the_family(self):
        self.assertNotIn("build_fes_spectrum_oss", json.loads((ROOT / "scripts/source_closures.json").read_text()))
        self.assertIn("build_fes_spectrum_oss", json.loads((ROOT / "cores/fes-spectrum/source_closures.json").read_text()))

    def test_session_display_closure_excludes_the_menu_producer(self):
        test_source_closure.check_session_display_closure(
            self, test_source_closure.load_manifest(), "build_fes_spectrum_oss")


class SpectrumToolchainTest(unittest.TestCase):
    def test_make_target_selects_the_family_lock(self):
        result = subprocess.run(["make", "-n", "toolchain-fes-spectrum"], cwd=ROOT, text=True,
                                capture_output=True, check=False)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(str(ROOT / "cores/fes-spectrum/toolchain.lock"), result.stdout)

    def test_cuda_lane_uses_the_shared_configuration(self):
        from scripts import build_fes_spectrum_oss, fes_build_common
        with unittest.mock.patch.dict(os.environ, {}, clear=False):
            os.environ.pop("FES_TOOLCHAIN_CUDA_ARCHITECTURES", None)
            self.assertEqual(build_fes_spectrum_oss.gpu_choice("CUDA"),
                             ("cuda", "unused", fes_build_common.FES_CUDA_TOOLCHAIN_CONFIGURATION))


SPECTRUM_MEDIA = {
    "fes.media.spectrum-tape", "fes.media.spectrum-disk", "fes.media.spectrum-disk-plus3",
    "fes.media.spectrum-disk-trdos", "fes.media.spectrum-snapshot", "fes.media.spectrum-snapshot-128",
    "fes.media.spectrum-snapshot-plus3", "fes.persistence.words", "fes.machine.model",
}
# A disk controller, declared beside its disk unit, the snapshot classes the
# cassette unit runs, and the native capture are optional.
SPECTRUM_OPTIONAL = {
    "fes.media.spectrum-disk-plus3", "fes.media.spectrum-disk-trdos", "fes.media.spectrum-snapshot",
    "fes.media.spectrum-snapshot-128", "fes.media.spectrum-snapshot-plus3", "fes.capture.de25-native",
}


class SpectrumPackageTest(test_build_de25_machine_package.MachineProducerFixture):
    PRODUCERS = (build_spectrum_package,)

    def test_record_binds_model_memory_clock_and_firmware(self):
        test_build_de25_machine_package.check_record(
            self, build_spectrum_package, "spectrum", 163840, "fes.spectrum", "spectrum-firmware",
            guest_memory="hps-window", machine_clock_hz=52222222)
        changed = dict(self.captured[build_spectrum_package])
        changed["sources/misteross/cores/fes-spectrum/rtl/spectrum_ula.sv"] = b"changed"
        with self.assertRaisesRegex(test_build_de25_machine_package.shared.BuildError, "differs from canonical closure"):
            build_spectrum_package.create_build_record(self.root, test_build_de25_machine_package.REPOSITORY,
                                                       self.revision, self.tools, self.execution, changed)

    def test_manifest_is_the_runtime_contract(self):
        manifest = test_build_de25_machine_package.check_manifest(
            self, build_spectrum_package, "spectrum", 163840, "fes.spectrum", "spectrum-firmware",
            SPECTRUM_MEDIA | test_build_de25_machine_package.WINDOW_INTERFACES, SPECTRUM_OPTIONAL, 1)
        versions = {i["id"]: (i["major"], i["minor"]) for i in manifest["interfaces"]}
        self.assertEqual(versions["fes.media.spectrum-tape"], (2, 0))
        self.assertNotIn("source", manifest)

    def test_audio_is_mono(self):
        test_build_de25_machine_package.check_mono_audio(self, build_spectrum_package, "spectrum")


class SpectrumQuartusVendorTest(unittest.TestCase):
    def test_de25_build_and_producer_declare_the_vendor_archive(self):
        from scripts import quartus_jobs
        for relative in ("boards/de25nano/spectrum/build.py", "boards/de25nano/producers/build_spectrum_package.py"):
            with self.subTest(path=relative):
                self.assertIsNotNone(quartus_jobs._VENDOR_DECL.search((ROOT / relative).read_text(encoding="utf-8")))
                self.assertEqual(quartus_jobs.resolve_vendor_need(None, ["python3", relative]), "de25")


if __name__ == "__main__":
    unittest.main()
