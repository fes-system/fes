"""Parent format-2 recipe registry and producer dispatch."""
from dataclasses import replace
from pathlib import Path
import os
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))
import recipes
import build
from tests import test_bundle


class ClosureAuditPrivateCacheTest(unittest.TestCase):
    """#611: the closure-audit bypass must never feed the shared artifact cache."""

    def test_audit_mode_refused_with_the_shared_artifact_cache(self):
        shared = recipes.CACHE_ROOT / "core-packages"
        with patch.object(recipes, "ARTIFACT_CACHE_ROOT", shared):
            with self.assertRaisesRegex(ValueError, "FES_SOURCE_CLOSURE_AUDIT=1 is only allowed"):
                recipes.producer_environment({"FES_SOURCE_CLOSURE_AUDIT": "1"})
            # Without the bypass nothing changes.
            recipes.producer_environment({"FES_SOURCE_CLOSURE_AUDIT": "0"})
            recipes.producer_environment({})

    def test_audit_mode_needs_the_nightly_marker(self):
        with tempfile.TemporaryDirectory() as temp:
            private = Path(temp) / "cache"
            private.mkdir()
            with patch.object(recipes, "ARTIFACT_CACHE_ROOT", private):
                with self.assertRaisesRegex(ValueError, "private artifact cache"):
                    recipes.producer_environment({"FES_SOURCE_CLOSURE_AUDIT": "1"})
                (private / recipes.AUDIT_PRIVATE_CACHE_MARKER).write_text("core_key_nightly\n")
                env = recipes.producer_environment({"FES_SOURCE_CLOSURE_AUDIT": "1"})
                self.assertEqual(env["FES_SOURCE_CLOSURE_AUDIT"], "1")

    def test_resolver_refuses_before_building_or_publishing(self):
        import bundle
        shared = recipes.CACHE_ROOT / "core-packages"
        with tempfile.TemporaryDirectory() as temp, \
                patch.object(recipes, "ARTIFACT_CACHE_ROOT", shared), \
                patch.object(bundle, "canonical_package_record", side_effect=AssertionError("producer ran")), \
                patch.object(bundle.artifact_cache, "publish", side_effect=AssertionError("published")):
            with self.assertRaisesRegex(ValueError, "FES_SOURCE_CLOSURE_AUDIT=1 is only allowed"):
                bundle.resolve_core_package(Path(temp), "a" * 40, Path(temp) / "selection.toml",
                                            env={"FES_SOURCE_CLOSURE_AUDIT": "1"})


class RecipeRegistryTest(unittest.TestCase):
    def test_quartus_recipes_select_their_edition_root(self):
        env = {
            "FES_QUARTUS_LITE_ROOTDIR": "/lite/quartus",
            "FES_QUARTUS_PRO_ROOTDIR": "/pro/quartus",
            "QUARTUS_ROOTDIR": "/ambient/quartus",
        }
        lite = recipes.recipe_for("fes.zx81")
        pro = recipes.recipe_for("fes.menu", board="de25-nano")
        self.assertEqual(recipes.producer_environment(env, lite)["QUARTUS_ROOTDIR"],
                         "/lite/quartus")
        self.assertEqual(recipes.producer_environment(env, pro)["QUARTUS_ROOTDIR"],
                         "/pro/quartus")

    def test_missing_or_empty_edition_root_preserves_ambient_value(self):
        lite = recipes.recipe_for("fes.zx81")
        for edition_root in (None, ""):
            for ambient in ("/ambient/quartus", ""):
                with self.subTest(edition_root=edition_root, ambient=ambient):
                    env = {"QUARTUS_ROOTDIR": ambient}
                    if edition_root is not None:
                        env["FES_QUARTUS_LITE_ROOTDIR"] = edition_root
                    result = recipes.producer_environment(env, lite)
                    self.assertEqual(result["QUARTUS_ROOTDIR"], ambient)
        absent = recipes.producer_environment({"FES_QUARTUS_LITE_ROOTDIR": ""}, lite)
        self.assertNotIn("QUARTUS_ROOTDIR", absent)

    def test_lite_does_not_fall_back_to_pro_root(self):
        env = {"FES_QUARTUS_PRO_ROOTDIR": "/pro/quartus"}
        result = recipes.producer_environment(env, recipes.recipe_for("fes.zx81"))
        self.assertNotIn("QUARTUS_ROOTDIR", result)

    def test_oss_recipe_leaves_quartus_root_untouched(self):
        recipe = recipes.recipe_for("fes.pong")
        for root in (None, "", "/ambient/quartus"):
            with self.subTest(root=root):
                env = {"FES_QUARTUS_LITE_ROOTDIR": "/lite/quartus",
                       "FES_QUARTUS_PRO_ROOTDIR": "/pro/quartus"}
                if root is not None:
                    env["QUARTUS_ROOTDIR"] = root
                result = recipes.producer_environment(env, recipe)
                self.assertEqual(result.get("QUARTUS_ROOTDIR"), root)

    def test_unset_edition_roots_preserve_legacy_environment_for_all_recipes(self):
        # This is the pre-edition-root producer_environment contract: edition
        # host variables remain ordinary caller environment and do not affect
        # the selected QUARTUS_ROOTDIR. Compare full mappings, not just the key.
        for roots in ({}, {"FES_QUARTUS_LITE_ROOTDIR": "",
                           "FES_QUARTUS_PRO_ROOTDIR": ""}):
            caller = {"QUARTUS_ROOTDIR": "/ambient/quartus", "KEEP_ME": "value", **roots}
            for recipe in (r for board in recipes.BOARDS for r in recipes.load_recipes(board=board).values()):
                with self.subTest(core_id=recipe.core_id, board=recipe.board, roots=roots):
                    expected = dict(caller)
                    expected.pop("FES_TOOLCHAIN_CACHE_ROOT", None)
                    expected.pop("FES_TOOLCHAIN_ROOT", None)
                    expected.pop("FES_TOOLCHAIN_GPU_ROUTER", None)
                    expected.pop("FES_TOOLCHAIN_HIP_ARCHITECTURES", None)
                    if recipe.toolchain == "oss":
                        expected["FES_TOOLCHAIN_GPU_ROUTER"] = recipe.gpu_router
                        expected["FES_TOOLCHAIN_HIP_ARCHITECTURES"] = recipe.hip_architectures
                    self.assertEqual(recipes.producer_environment(caller, recipe), expected)

    def test_menu_board_selection_is_explicit_and_has_no_cross_board_fallback(self):
        default = recipes.recipe_for('fes.menu')
        self.assertEqual(default.board, 'de10-nano')
        selected = recipes.recipe_for('fes.menu', board='de25-nano')
        self.assertEqual(selected.producer_module, 'boards.de25nano.producers.build_menu_package')
        self.assertEqual(selected.board, 'de25-nano')
        self.assertEqual(selected.toolchain, 'quartus')
        self.assertEqual(selected.quartus, {'version': '26.3.0', 'edition': 'pro',
                                            'device_family': 'agilex5', 'seeds': [1], 'threads': 2})
        self.assertEqual(selected.front_end, 'quartus-pro')
        self.assertIsNone(selected.pnr)
        with patch.dict(os.environ, {'BOARD': 'de25-nano', 'FES_TARGET_BOARD': 'de25-nano'}):
            self.assertIs(recipes.recipe_for('fes.menu'), default)
        zx81 = recipes.recipe_for('fes.zx81', board='de25-nano')
        self.assertEqual(zx81.producer_module, 'boards.de25nano.producers.build_zx81_package')
        self.assertEqual(zx81.toolchain, 'quartus')
        self.assertEqual(recipes.recipe_for('fes.zx81').board, 'de10-nano')
        for core, name in (('fes.spectrum', 'spectrum'), ('fes.atari-st', 'atari_st'), ('fes.c64', 'c64'),
                           ('fes.pcxt-dos', 'pcxt'), ('fes.pc386', 'pc386')):
            machine = recipes.recipe_for(core, board='de25-nano')
            self.assertEqual(machine.producer_module, f'boards.de25nano.producers.build_{name}_package')
            self.assertEqual((machine.toolchain, machine.board), ('quartus', 'de25-nano'))
            self.assertEqual(recipes.recipe_for(core).board, 'de10-nano')
        self.assertEqual(recipes.recipe_for('fes.pc386', board='de25-nano').front_end, 'yosys')
        for model in ('zx80', 'ts1000', 'ts1500'):
            variant = recipes.recipe_for(f'fes.{model}', board='de25-nano')
            self.assertEqual(variant.producer_module, 'boards.de25nano.producers.build_zx81_package')
            self.assertEqual(variant.producer_arguments, ('--model', model))
            self.assertEqual((variant.toolchain, variant.board), ('quartus', 'de25-nano'))
        for core, board in (('fes.pong', 'de25-nano'), ('fes.menu', 'unknown')):
            with self.subTest(core=core, board=board), self.assertRaises(ValueError):
                recipes.recipe_for(core, board=board)
        env = recipes.producer_environment({'FES_TOOLCHAIN_GPU_ROUTER': 'HIP',
            'FES_TOOLCHAIN_HIP_ARCHITECTURES': 'other', 'QUARTUS_ROOTDIR': '/selected-pro'}, selected)
        self.assertNotIn('FES_TOOLCHAIN_GPU_ROUTER', env)
        self.assertNotIn('FES_TOOLCHAIN_HIP_ARCHITECTURES', env)
        self.assertEqual(env['QUARTUS_ROOTDIR'], '/selected-pro')

    def test_discovery_loads_only_this_modules_own_cases(self):
        # Importing another suite's class for helper access must not let
        # unittest discovery re-run that suite under this module's name.
        def cases(suite):
            for entry in suite:
                if isinstance(entry, unittest.TestSuite):
                    yield from cases(entry)
                else:
                    yield entry
        loaded = unittest.defaultTestLoader.loadTestsFromModule(sys.modules[__name__])
        for case in cases(loaded):
            self.assertEqual(case.__class__.__module__, __name__, case)

    def test_registry_preserves_existing_hip_descriptors(self):
        self.assert_existing_descriptors()

    def test_default_registry_uses_functional_identity(self):
        self.assertTrue(recipes.FORMAT2_RECIPES)
        self.assertEqual({r.identity_version for r in recipes.FORMAT2_RECIPES.values()}, {2})

    def test_riscv_is_registered_on_the_shared_lane_as_package_only(self):
        recipe = recipes.recipe_for("fes.riscv")
        self.assertEqual(recipe.producer_module, "scripts.build_fes_riscv")
        self.assertEqual(recipe.producer_script, "scripts/build_fes_riscv.py")
        self.assertEqual(recipe.authenticate, "_authenticate_tools")
        self.assertEqual(recipe.lock_path, "cores/fes-riscv/toolchain.lock")
        self.assertEqual(recipe.selection_filename, "fes-riscv.package-selection.toml")
        self.assertEqual(recipe.package_dir_env, "FES_RISCV_PACKAGE_DIR")
        self.assertNotIn("fes.riscv", build.selected_packages(
            {"fpga_packages": [{"core_id": "fes.pong"}]}, "native-integration-dev"))

    def test_pcxt_dos_is_quartus_without_dummy_gpu_fields(self):
        recipe = recipes.recipe_for("fes.pcxt-dos")
        self.assertEqual(recipe.producer_module, "scripts.build_fes_pcxt_quartus")
        self.assertEqual(recipe.toolchain, "quartus")
        self.assertEqual(recipe.lock_path, "cores/fes-pcxt/quartus.lock")
        self.assertIsNone(recipe.pnr)
        self.assertIsNone(recipe.gpu_router)
        self.assertIsNone(recipe.hip_architectures)
        self.assertEqual(recipe.quartus["seeds"], [1, 2, 3])
        env = recipes.producer_environment({"FES_TOOLCHAIN_GPU_ROUTER": "HIP"}, recipe)
        self.assertNotIn("FES_TOOLCHAIN_GPU_ROUTER", env)

    def test_hip_recipe_prefers_hipcc_when_both_compilers_exist(self):
        recipe = recipes.recipe_for("fes.pong")
        with patch.object(recipes.shutil, "which", side_effect=lambda name, path=None: "/tool/" + name):
            env = recipes.producer_environment({"PATH": "/tool"}, recipe)
        self.assertEqual(env["FES_TOOLCHAIN_GPU_ROUTER"], "HIP")
        self.assertEqual(env["FES_TOOLCHAIN_HIP_ARCHITECTURES"], "gfx1100;gfx1201")
        self.assertNotIn("FES_TOOLCHAIN_CUDA_ARCHITECTURES", env)

    def test_hip_recipe_selects_cuda_when_hipcc_is_missing(self):
        recipe = recipes.recipe_for("fes.pong")
        def which(name, path=None):
            return "/tool/nvcc" if name == "nvcc" else None
        with patch.object(recipes.shutil, "which", side_effect=which):
            env = recipes.producer_environment({
                "PATH": "/tool", "CUDA_HOME": "/caller/cuda", "CUDAARCHS": "75",
                "FES_TOOLCHAIN_CUDA_ARCHITECTURES": "89",
                "FES_TOOLCHAIN_HIP_ARCHITECTURES": "gfx1030",
            }, recipe)
        self.assertEqual(env["FES_TOOLCHAIN_GPU_ROUTER"], "CUDA")
        self.assertEqual(env["FES_TOOLCHAIN_CUDA_ARCHITECTURES"], "86")
        self.assertEqual(env["FES_TOOLCHAIN_HIP_ARCHITECTURES"], "unused")
        for name in ("CUDA_HOME", "CUDAARCHS"):
            self.assertNotIn(name, env)

    def test_hip_recipe_keeps_hip_when_no_compiler_is_on_path(self):
        recipe = recipes.recipe_for("fes.pong")
        with patch.object(recipes.shutil, "which", return_value=None):
            env = recipes.producer_environment({"PATH": "/empty"}, recipe)
        self.assertEqual(env["FES_TOOLCHAIN_GPU_ROUTER"], "HIP")
        self.assertEqual(env["FES_TOOLCHAIN_HIP_ARCHITECTURES"], "gfx1100;gfx1201")
        self.assertNotIn("FES_TOOLCHAIN_CUDA_ARCHITECTURES", env)

    def test_explicit_cuda_recipe_is_accepted_and_uses_cuda_identity(self):
        recipe = replace(recipes.recipe_for("fes.pong"), gpu_router="CUDA")
        with patch.object(recipes.shutil, "which", return_value=None):
            env = recipes.producer_environment({"PATH": "/empty"}, recipe)
        self.assertEqual(env["FES_TOOLCHAIN_GPU_ROUTER"], "CUDA")
        self.assertEqual(env["FES_TOOLCHAIN_CUDA_ARCHITECTURES"], "86")
        self.assertEqual(env["FES_TOOLCHAIN_HIP_ARCHITECTURES"], "unused")

    def test_c64_ntsc_is_an_explicit_de10_package_selection(self):
        pal = recipes.recipe_for("fes.c64")
        ntsc = recipes.recipe_for("fes.c64-ntsc")
        self.assertEqual(pal.producer_arguments, ("--model", "pal"))
        self.assertEqual(dict(pal.producer_options), {"model": "pal"})
        self.assertEqual(ntsc.producer_arguments, ("--model", "ntsc"))
        self.assertEqual(dict(ntsc.producer_options), {"model": "ntsc"})
        self.assertEqual(ntsc.producer_module, pal.producer_module)
        self.assertEqual(ntsc.lock_path, pal.lock_path)
        self.assertEqual(ntsc.selection_filename, "fes-c64-ntsc.package-selection.toml")
        self.assertEqual(ntsc.package_dir_env, "FES_C64_NTSC_PACKAGE_DIR")
        self.assertEqual(ntsc.package_selection_env, "FES_C64_NTSC_PACKAGE_SELECTION")
        with self.assertRaisesRegex(ValueError, "unknown format-2 recipe"):
            recipes.recipe_for("fes.c64-ntsc", board="de25-nano")

    def test_c64_early_ntsc_is_an_explicit_package(self):
        recipe = recipes.recipe_for("fes.c64-early-ntsc")
        self.assertEqual(recipe.producer_arguments, ("--model", "early-ntsc"))
        self.assertEqual(recipe.pnr["qsf"], "build/fes-c64-early-ntsc-oss/socket.qsf")
        self.assertEqual(recipe.package_dir_env, "FES_C64_EARLY_NTSC_PACKAGE_DIR")

    def test_c64_pal_n_is_an_explicit_package(self):
        recipe = recipes.recipe_for("fes.c64-pal-n")
        self.assertEqual(recipe.producer_arguments, ("--model", "pal-n"))
        self.assertEqual(recipe.pnr["qsf"], "build/fes-c64-pal-n-oss/socket.qsf")
        self.assertEqual(recipe.package_dir_env, "FES_C64_PAL_N_PACKAGE_DIR")

    def test_c64c_regions_select_the_8580_and_distinct_packages(self):
        for region, core_id, stem, qsf in (
            ("pal", "fes.c64c", "C64C", "build/fes-c64-oss-8580/socket.qsf"),
            ("ntsc", "fes.c64c-ntsc", "C64C_NTSC",
             "build/fes-c64-ntsc-oss-8580/socket.qsf"),
        ):
            with self.subTest(region=region):
                recipe = recipes.recipe_for(core_id)
                self.assertEqual(recipe.producer_arguments,
                                 ("--model", region, "--sid-model", "8580"))
                self.assertEqual(dict(recipe.producer_options),
                                 {"model": region, "sid_model": "8580"})
                self.assertEqual(recipe.producer_module, "scripts.build_fes_c64_oss")
                self.assertEqual(recipe.lock_path, "cores/fes-c64/toolchain.lock")
                self.assertEqual(recipe.selection_filename,
                                 f"{core_id.replace('.', '-')}.package-selection.toml")
                self.assertEqual(recipe.package_dir_env, f"FES_{stem}_PACKAGE_DIR")
                self.assertEqual(recipe.package_selection_env,
                                 f"FES_{stem}_PACKAGE_SELECTION")
                self.assertEqual(recipe.pnr["qsf"], qsf)
                with self.assertRaisesRegex(ValueError, "unknown format-2 recipe"):
                    recipes.recipe_for(core_id, board="de25-nano")

    def test_pcxt_diagnostic_package_is_not_registered(self):
        with self.assertRaises(ValueError):
            recipes.recipe_for("fes.pcxt")

    def test_pcxt_dos_recipe_selects_hardware_check_and_kit_preference(self):
        recipe = recipes.recipe_for("fes.pcxt-dos")
        self.assertEqual(recipe.producer_module, "scripts.build_fes_pcxt_quartus")
        self.assertEqual(recipe.quartus_role, "FreeDOS SDRAM floppy package producer")
        self.assertEqual(recipe.producer_arguments, ())
        self.assertEqual(dict(recipe.producer_options), {})
        self.assertEqual(recipe.hil_check, "scripts/pcxt_dos_hil_acceptance.py")
        self.assertEqual(recipe.hil_kits, ("DE10",))
        self.assertEqual(recipe.quartus["seeds"], [1, 2, 3])

    def test_atari_st_registered_producer_has_bounded_selection(self):
        recipe = recipes.recipe_for("fes.atari-st")
        self.assertEqual(recipe.producer_module, "scripts.build_fes_atari_st_oss")
        self.assertEqual(recipe.authenticate, "_authenticate_atari_st_tools")
        self.assertEqual(recipe.lock_path, "cores/fes-atari-st/toolchain.lock")
        self.assertEqual(recipe.selection_filename, "fes-atari-st.package-selection.toml")
        self.assertEqual(recipe.package_dir_env, "FES_ATARI_ST_PACKAGE_DIR")
        self.assertEqual(build.selected_packages(
            {"fpga_packages": [{"core_id": "fes.atari-st"}]}, "native-integration-dev"),
            ("fes.atari-st",))

    def test_ramtest_and_menu_have_their_own_core_locks(self):
        self.assertEqual(recipes.recipe_for("fes.ramtest").lock_path,
                         "cores/fes-ramtest/toolchain.lock")
        self.assertEqual(recipes.recipe_for("fes.menu").lock_path,
                         "cores/fes-menu/toolchain.lock")

    def test_each_recipe_uses_a_classified_schema_and_its_own_lock(self):
        # nextpnr schemas are selected by the executable's exact option set,
        # not by its commit pin. Keep checking each recipe's own lock here and
        # ask the source checkout to validate its flags against every known set.
        import json
        import tomllib
        source = Path(__file__).resolve().parents[1] / "sources/misteross"
        program = (
            "import json\nfrom scripts import pnr_recipe\n"
            "def matching_schemas(core):\n"
            " matches = []\n"
            " for option_names in pnr_recipe._SOURCE_OPTION_SET_SCHEMAS:\n"
            "  try:\n"
            "   schema = pnr_recipe.validate_option_names(core, option_names)\n"
            "  except pnr_recipe.RecipeError:\n"
            "   continue\n"
            "  matches.append(sorted(schema))\n"
            " return matches\n"
            "print(json.dumps({core: [pnr_recipe.nextpnr_pin(core),"
            " sorted(pnr_recipe.recipe_for(core)['flags']), matching_schemas(core)]"
            " for core in json.loads(input())}))\n")
        result = subprocess.run([sys.executable, "-c", program], cwd=source, check=True,
                                input=json.dumps(sorted(k for k, r in recipes.FORMAT2_RECIPES.items() if r.toolchain == "oss")),
                                capture_output=True, text=True, timeout=60)
        selected = json.loads(result.stdout)
        self.assertEqual(set(selected), {k for k, r in recipes.FORMAT2_RECIPES.items() if r.toolchain == "oss"})
        for core_id, (pin, flags, schemas) in selected.items():
            with self.subTest(core=core_id):
                recipe = recipes.recipe_for(core_id)
                lock = tomllib.loads((source / recipe.lock_path).read_text())
                self.assertEqual(pin, lock["tool"]["nextpnr"]["commit"])
                self.assertEqual(sorted(recipe.pnr["flags"]), flags)
                self.assertTrue(schemas)
                self.assertIn(flags, schemas)

    def assert_existing_descriptors(self):
        self.assertTrue(
            {"fes.pong", "fes.zx81", "fes.coleco", "fes.sms", "fes.sg1000", "fes.apple2", "fes.c64", "fes.spectrum", "fes.pcxt-dos"}
            <= recipes.FORMAT2_RECIPES.keys())
        expected = {
            "fes.pong": {
                "producer_script": "scripts/build_fes_pong.py",
                "producer_module": "scripts.build_fes_pong",
                "lock_path": "cores/fes-pong/toolchain.lock",
                "selection_filename": "fes-pong.package-selection.toml",
                "authenticate": "_authenticate_tools",
                "package_dir_env": "FES_PONG_PACKAGE_DIR",
                "package_selection_env": "FES_PONG_PACKAGE_SELECTION",
            },
            "fes.coleco": {
                "producer_script": "scripts/build_fes_coleco_socket_v2.py",
                "producer_module": "scripts.build_fes_coleco_socket_v2",
                "lock_path": "cores/fes-coleco/toolchain.lock",
                "selection_filename": "fes-coleco.package-selection.toml",
                "authenticate": "authenticate_tools",
                "package_dir_env": "FES_COLECO_PACKAGE_DIR",
                "package_selection_env": "FES_COLECO_PACKAGE_SELECTION",
            },
            "fes.sms": {
                "producer_script": "scripts/build_fes_sms_oss.py",
                "producer_module": "scripts.build_fes_sms_oss",
                "lock_path": "cores/fes-sms/toolchain.lock",
                "selection_filename": "fes-sms.package-selection.toml",
                "authenticate": "_authenticate_sms_tools",
                "package_dir_env": "FES_SMS_PACKAGE_DIR",
                "package_selection_env": "FES_SMS_PACKAGE_SELECTION",
            },
            "fes.sg1000": {
                "producer_script": "scripts/build_fes_sg1000_oss.py",
                "producer_module": "scripts.build_fes_sg1000_oss",
                "lock_path": "cores/fes-sg1000/toolchain.lock",
                "selection_filename": "fes-sg1000.package-selection.toml",
                "authenticate": "_authenticate_sg1000_tools",
                "package_dir_env": "FES_SG1000_PACKAGE_DIR",
                "package_selection_env": "FES_SG1000_PACKAGE_SELECTION",
            },
            "fes.apple2": {
                "producer_script": "scripts/build_fes_apple2_oss.py",
                "producer_module": "scripts.build_fes_apple2_oss",
                "lock_path": "cores/fes-apple2/toolchain.lock",
                "selection_filename": "fes-apple2.package-selection.toml",
                "authenticate": "_authenticate_apple2_tools",
                "package_dir_env": "FES_APPLE2_PACKAGE_DIR",
                "package_selection_env": "FES_APPLE2_PACKAGE_SELECTION",
            },
            "fes.c64": {
                "producer_script": "scripts/build_fes_c64_oss.py",
                "producer_module": "scripts.build_fes_c64_oss",
                "lock_path": "cores/fes-c64/toolchain.lock",
                "selection_filename": "fes-c64.package-selection.toml",
                "authenticate": "_authenticate_c64_tools",
                "package_dir_env": "FES_C64_PACKAGE_DIR",
                "package_selection_env": "FES_C64_PACKAGE_SELECTION",
            },
            "fes.spectrum": {
                "producer_script": "scripts/build_fes_spectrum_oss.py",
                "producer_module": "scripts.build_fes_spectrum_oss",
                "lock_path": "cores/fes-spectrum/toolchain.lock",
                "selection_filename": "fes-spectrum.package-selection.toml",
                "authenticate": "_authenticate_spectrum_tools",
                "package_dir_env": "FES_SPECTRUM_PACKAGE_DIR",
                "package_selection_env": "FES_SPECTRUM_PACKAGE_SELECTION",
            },
        }
        for core_id, fields in expected.items():
            recipe = recipes.recipe_for(core_id)
            self.assertEqual(recipe.core_id, core_id)
            self.assertEqual(recipe.producer_script, fields["producer_script"])
            self.assertEqual(recipe.producer_module, fields["producer_module"])
            self.assertEqual(recipe.lock_path, fields["lock_path"])
            self.assertEqual(recipe.authenticate, fields["authenticate"])
            self.assertEqual(recipe.package_dir_env, fields["package_dir_env"])
            self.assertEqual(recipe.package_selection_env, fields["package_selection_env"])
            self.assertEqual(recipe.gpu_router, "HIP")
            self.assertEqual(recipe.hip_architectures, "gfx1100;gfx1201")
            self.assertEqual(recipe.selection_filename, fields["selection_filename"])
            self.assertEqual(recipe.cache_root, recipes.TOOLCHAIN_CACHE_ROOT)
            self.assertEqual(recipe.quartus_role, {
                "fes.pong": "check only when a twin exists",
                "fes.apple2": "no oracle required",
                "fes.c64": "no oracle required",
                "fes.spectrum": "no oracle required"}.get(core_id, "bring-up/check oracle"))
        pong = recipes.recipe_for("fes.pong")
        coleco = recipes.recipe_for("fes.coleco")
        sms = recipes.recipe_for("fes.sms")
        for core_id in ("fes.pong", "fes.coleco", "fes.sms",
                        "fes.sg1000", "fes.apple2", "fes.c64", "fes.spectrum"):
            self.assertEqual(recipes.recipe_for(core_id).lock_path,
                             f"cores/fes-{core_id.removeprefix('fes.')}/toolchain.lock")
        self.assertEqual(len({r.lock_path for r in (pong, coleco, sms)}), 3)
        # The ZX81 family selects its Quartus Lite producer, one row per model;
        # its nextpnr table is advisory (config/advisory-pnr-recipes.toml).
        for model in ("zx81", "zx80", "ts1000", "ts1500"):
            recipe = recipes.recipe_for(f"fes.{model}")
            self.assertEqual(recipe.toolchain, "quartus")
            self.assertEqual(recipe.producer_script, "scripts/build_fes_zx81_quartus.py")
            self.assertEqual(recipe.producer_module, "scripts.build_fes_zx81_quartus")
            self.assertEqual(recipe.authenticate, "authenticate_tools")
            self.assertEqual(recipe.lock_path, "cores/fes-zx81/quartus.lock")
            self.assertEqual(recipe.producer_arguments, ("--model", model))
            self.assertEqual(recipe.quartus["seeds"], [1, 2, 3])
            self.assertEqual(recipe.selection_filename, f"fes-{model}.package-selection.toml")
        self.assertEqual(pong.cache_root, coleco.cache_root)
        self.assertEqual(pong.cache_root, sms.cache_root)
        with self.assertRaisesRegex(ValueError, "unknown format-2 recipe"):
            recipes.recipe_for("fes.unknown")

    def test_profile_rejects_unknown_duplicate_and_malformed_package_selection(self):
        pong = {"fpga_packages": [{"core_id": "fes.pong"}]}
        self.assertEqual(build.selected_packages(pong, "native-integration-dev"), ("fes.pong",))
        self.assertEqual(build.selected_packages(
            {"fpga_packages": [{"core_id": "fes.pong"}, {"core_id": "fes.zx81"}]},
            "native-integration-dev"), ("fes.pong", "fes.zx81"))
        self.assertEqual(build.selected_packages({}, "native-dev"), ())
        self.assertEqual(build.selected_packages(
            {"fpga_packages": [{"core_id": "fes.sms"}]},
            "native-integration-dev"), ("fes.sms",))
        cases = (
            ({"fpga_packages": [{"core_id": "fes.unknown"}]}, "unknown"),
            ({"fpga_packages": [{"core_id": "fes.pong"}, {"core_id": "fes.pong"}]}, "duplicate"),
            ({"fpga_packages": [{"core_id": "fes.pong"}, "fes.zx81"]}, "entries"),
        )
        for profile, needle in cases:
            with self.subTest(profile=profile), self.assertRaisesRegex(ValueError, needle):
                build.selected_packages(profile, "native-integration-dev")



class RecipeDataTest(unittest.TestCase):
    def load_document(self, document, *, board='de10-nano'):
        # Fixture serialization only: the production loader always parses TOML.
        import json
        def encode(value):
            if isinstance(value, dict):
                return "{ " + ", ".join(k + " = " + encode(v) for k, v in value.items()) + " }"
            if isinstance(value, list):
                return "[" + ", ".join(encode(v) for v in value) + "]"
            if isinstance(value, bool):
                return "true" if value else "false"
            if isinstance(value, str):
                return json.dumps(value)
            return str(value)
        text = "version = " + json.dumps(document["version"]) + "\n"
        for key, value in document.items():
            if key not in ("version", "recipes"):
                text += key + " = " + encode(value) + "\n"
        for entry in document["recipes"]:
            text += "\n[[recipes]]\n"
            for key, value in entry.items():
                text += key + " = " + encode(value) + "\n"
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / "recipes.toml"
            path.write_text(text)
            return recipes.load_recipes(path, board=board, cores_path=None)

    def test_board_namespaces_keep_defaults_and_reject_invalid_foreign_entries(self):
        document = self.document()
        self.assertEqual(self.load_document(document), recipes.FORMAT2_RECIPES)
        self.assertEqual(set(self.load_document(document, board='de25-nano')),
                         {'fes.menu', 'fes.zx81', 'fes.zx80', 'fes.ts1000', 'fes.ts1500', 'fes.spectrum',
                          'fes.atari-st', 'fes.c64', 'fes.pcxt-dos', 'fes.ramtest', 'fes.pc386', 'fes.pcp5'})
        variant = next(r for r in document['recipes'] if r.get('board') == 'de25-nano')
        # The same core/selection/environment names on different boards are
        # intentional. Duplicates within either board remain an error.
        document['recipes'].append(dict(variant))
        with self.assertRaisesRegex(ValueError, 'duplicate'):
            self.load_document(document)
        for field, value in (('board', 'unknown'), ('board', False), ('toolchain', 'oss')):
            document = self.document()
            variant = next(r for r in document['recipes'] if r.get('board') == 'de25-nano')
            variant[field] = value
            with self.subTest(field=field, value=value), self.assertRaises(ValueError):
                self.load_document(document)

    def document(self):
        import tomllib
        return tomllib.loads(recipes.REGISTRY_PATH.read_text())

    def test_core_owned_producer_must_match_its_core_and_safe_script_path(self):
        document = self.document()
        row = next(r for r in document['recipes'] if r['core_id'] == 'fes.pc386')
        self.assertEqual(self.load_document(document)['fes.pc386'].producer_module,
                         'cores.fes_pc386.tools.build_pc386_product')
        for module, script in (
                ('cores.fes_pcxt.tools.build_pc386_product', row['producer_script']),
                ('cores.fes_pc386.tools.build_pc386_product', 'cores/fes-pcxt/tools/build_pc386_product.py'),
                ('cores.fes_pc386.tools.build_pc386_product', 'cores/fes-pc386/tools/../build_pc386_product.py'),
                ('cores.fes_pc386.other.build_pc386_product', row['producer_script']),
                ('cores.fes_pc386.tools.build_pc386_product', '/cores/fes-pc386/tools/build_pc386_product.py')):
            bad = self.document()
            selected = next(r for r in bad['recipes'] if r['core_id'] == 'fes.pc386')
            selected['producer_module'], selected['producer_script'] = module, script
            with self.subTest(module=module, script=script), self.assertRaises(ValueError):
                self.load_document(bad)

    def test_a_quartus_row_names_a_front_end_that_fits_its_edition_and_device(self):
        # The front end selects the Quartus edition and device family, and the
        # core's quartus.lock holds the same pair (#1581 S7).
        for front_end, pairs in recipes.FRONT_ENDS.items():
            for edition, family in pairs:
                with self.subTest(front_end=front_end, edition=edition, family=family):
                    document = self.document()
                    row = next(r for r in document['recipes'] if r['core_id'] == 'fes.pcxt-dos')
                    row['front_end'] = front_end
                    row['quartus'] = dict(row['quartus'], edition=edition, device_family=family)
                    self.assertEqual(self.load_document(document)['fes.pcxt-dos'].front_end, front_end)

    def test_a_quartus_row_that_misstates_its_front_end_is_rejected(self):
        cases = (
            {'front_end': 'yosys', 'quartus': {'edition': 'pro', 'device_family': 'cyclonev'}},
            {'front_end': 'yosys', 'quartus': {'edition': 'lite', 'device_family': 'agilex5'}},
            {'front_end': 'quartus-pro', 'quartus': {'edition': 'lite', 'device_family': 'cyclonev'}},
            {'front_end': 'quartus-lite', 'quartus': {'device_family': 'agilex5'}},
            {'front_end': 'quartus-standard', 'quartus': {}},
            {'front_end': 'yosys', 'quartus': {'edition': 'standard'}},
            {'front_end': None, 'quartus': {}},
            # front_end is optional in the schema, so it escapes the generic
            # string check and needs a type guard of its own.
            {'front_end': ['yosys'], 'quartus': {}},
            {'front_end': True, 'quartus': {}},
        )
        for index, case in enumerate(cases):
            with self.subTest(case=index):
                document = self.document()
                row = next(r for r in document['recipes'] if r['core_id'] == 'fes.pcxt-dos')
                if case['front_end'] is None:
                    del row['front_end']
                else:
                    row['front_end'] = case['front_end']
                row['quartus'] = dict(row['quartus'], **case['quartus'])
                with self.assertRaises(ValueError):
                    self.load_document(document)

    def test_an_oss_row_elaborates_with_yosys_by_omission(self):
        document = self.document()
        row = next(r for r in document['recipes'] if r.get('toolchain', 'oss') == 'oss')
        self.assertNotIn('front_end', row)
        self.assertEqual(self.load_document(document)[row['core_id']].front_end, 'yosys')
        row['front_end'] = 'yosys'
        with self.assertRaisesRegex(ValueError, 'cannot name a front end'):
            self.load_document(document)

    def test_fifth_recipe_is_only_data(self):
        document = self.document()
        fifth = dict(document["recipes"][0])
        fifth.update(
            core_id="fes.fixture",
            producer_script="scripts/build_fes_fixture.py",
            producer_module="scripts.build_fes_fixture",
            selection_filename="fes-fixture.package-selection.toml",
            package_dir_env="FES_FIXTURE_PACKAGE_DIR",
            package_selection_env="FES_FIXTURE_PACKAGE_SELECTION",
        )
        document["recipes"].append(fifth)
        loaded = self.load_document(document)
        # In-tree family rows (ADR 0013) follow the registry's own rows.
        self.assertEqual(tuple(core for core in loaded if core != "fes.fixture"), tuple(recipes.FORMAT2_RECIPES))
        self.assertIn("fes.fixture", loaded)
        self.assertEqual(loaded["fes.fixture"], recipes.Format2Recipe(**fifth))
        with patch.object(recipes, "FORMAT2_RECIPES", loaded):
            # The same invariants used for the real registry must accept a
            # data-only extension, without weakening existing descriptor checks.
            RecipeRegistryTest().assert_existing_descriptors()
            self.assertIs(recipes.recipe_for("fes.fixture"), loaded["fes.fixture"])
            env = recipes.producer_environment(
                {"CC": "bad", "MAKEFLAGS": "bad", "KEEP": "yes"},
                recipes.recipe_for("fes.fixture"))
            self.assertNotIn("CC", env)
            self.assertNotIn("MAKEFLAGS", env)
            self.assertEqual(env["FES_TOOLCHAIN_GPU_ROUTER"], "HIP")
            self.assertEqual(env["KEEP"], "yes")

    def test_atari_st_is_the_only_optional_core(self):
        for core_id, recipe in recipes.FORMAT2_RECIPES.items():
            self.assertIs(type(recipe.optional), bool)
            self.assertEqual(recipe.optional, core_id == "fes.atari-st")
        document = self.document()
        atari = next(entry for entry in document["recipes"] if entry["core_id"] == "fes.atari-st")
        atari["optional"] = "true"
        with self.assertRaisesRegex(ValueError, "optional must be a boolean"):
            self.load_document(document)

    def test_unknown_and_each_missing_recipe_field_rejected(self):
        for field in self.document()["recipes"][0].keys() - {"identity_version"}:
            document = self.document()
            del document["recipes"][0][field]
            with self.subTest(missing=field), self.assertRaises(ValueError):
                self.load_document(document)
        for field in ("command", "shell", "cache_root"):
            document = self.document()
            document["recipes"][0][field] = "arbitrary"
            with self.subTest(unknown=field), self.assertRaises(ValueError):
                self.load_document(document)

    def test_identity_version_must_be_explicitly_two(self):
        for value in (None, 1):
            document = self.document()
            if value is None:
                del document["recipes"][0]["identity_version"]
            else:
                document["recipes"][0]["identity_version"] = value
            with self.subTest(value=value), self.assertRaises(ValueError):
                self.load_document(document)

    def test_video_recipe_selects_same_variant_for_record_and_build(self):
        recipe = recipes.recipe_for("fes.coleco")
        self.assertEqual(recipe.producer_arguments, ("--native-video-socket",))
        self.assertEqual(dict(recipe.producer_options), {"native_video": True})
        document = self.document()
        coleco = next(entry for entry in document["recipes"] if entry["core_id"] == "fes.coleco")
        self.assertNotIn("producer_arguments", coleco)
        coleco["producer_arguments"] = ["--video-socket"]
        with self.assertRaisesRegex(ValueError, "disagree"):
            self.load_document(document)
        self.assertEqual(recipe.video_profiles, ("direct", "scanlines"))
        for field, value in (("producer_options", {"execution": "override"}),
                             ("producer_options", {"video_socket": []}),
                             ("producer_arguments", "--video-socket"),
                             ("producer_arguments", ["--root=/other"]),
                             ("producer_arguments", ["--roo=/other"]),
                             ("producer_arguments", ["--package-out=/other"]),
                             ("producer_arguments", ["--cache-ro=/other"]),
                             ("producer_arguments", ["--identity-ver=1"]),
                             ("video_profiles", ["scanlines", "direct"])):
            document = self.document()
            document["recipes"][0][field] = value
            with self.subTest(field=field, value=value), self.assertRaises(ValueError):
                self.load_document(document)

    def test_invalid_field_values_rejected(self):
        cases = {
            "core_id": ["", "pong", "fes.Pong", 1],
            "producer_script": ["/scripts/x.py", "../x.py", "scripts/../x.py",
                                "scripts//x.py", "./scripts/x.py", "scripts/x.py;true",
                                "scripts\\x.py", "scripts/other.py"],
            "lock_path": ["/tmp/lock", "../lock", "cores/./lock", "cores//lock",
                          "cores/../lock", "C:\\lock", "lock\n"],
            "producer_module": ["scripts.x;exec", "scripts..x", ".scripts.x",
                                "scripts.class", "scripts.1x"],
            "authenticate": ["x()", "a.b", "class", "x;true", "1x"],
            "gpu_router": ["OFF", "hip", "cuda", ""],
            "hip_architectures": ["", "gfx1100;$(true)", "gfx1100;;gfx1201"],
            "selection_filename": ["../x.package-selection.toml",
                                   "/x.package-selection.toml", "x.toml"],
            "package_dir_env": ["PATH", "FES_X_PACKAGE_SELECTION", "FES_X;Y_PACKAGE_DIR"],
            "package_selection_env": ["HOME", "FES_X_PACKAGE_DIR"],
            "quartus_role": ["", False, "oracle\ncommand"],
        }
        for field, values in cases.items():
            for value in values:
                document = self.document()
                document["recipes"][0][field] = value
                with self.subTest(field=field, value=value), self.assertRaises(ValueError):
                    self.load_document(document)

        document = self.document()
        document["recipes"][0]["gpu_router"] = "CUDA"
        self.assertEqual(self.load_document(document)[document["recipes"][0]["core_id"]].gpu_router,
                         "CUDA")
        document["recipes"][0]["gpu_router"] = "Metal"
        document["recipes"][0]["pnr"]["backend"] = "Metal"
        loaded = self.load_document(document)[document["recipes"][0]["core_id"]]
        self.assertEqual(loaded.gpu_router, "Metal")
        self.assertEqual(loaded.pnr["backend"], "Metal")
        document["recipes"][0]["pnr"]["backend"] = "CPU"
        with self.assertRaises(ValueError):
            self.load_document(document)
        document = self.document()
        document["recipes"][0]["hil_check"] = "scripts/pcxt_dos_hil_acceptance.py"
        document["recipes"][0]["hil_kits"] = ["DE25", "TRWU8CBL"]
        self.assertEqual(self.load_document(document)[document["recipes"][0]["core_id"]].hil_kits,
                         ("DE25", "TRWU8CBL"))
        document["recipes"][0]["hil_kits"] = ["C"]
        with self.assertRaises(ValueError):
            self.load_document(document)

    def test_duplicate_identifiers_rejected(self):
        for field in ("core_id", "selection_filename", "package_dir_env",
                      "package_selection_env"):
            document = self.document()
            document["recipes"][1][field] = document["recipes"][0][field]
            with self.subTest(field=field), self.assertRaisesRegex(ValueError, "duplicate"):
                self.load_document(document)

    def test_closed_top_level_schema_and_version(self):
        for text in ('version = 2\nrecipes = []', 'version = true\nrecipes = []',
                     'version = "1"\nrecipes = []', 'version = 1',
                     'recipes = []', 'version = 1\nrecipes = {}',
                     'version = 1\nrecipes = ["bad"]',
                     'version = 1\nrecipes = []',
                     'version = 1\nrecipes = []\ncommand = "true"',
                     'version = 1\nversion = 1\nrecipes = []'):
            with tempfile.TemporaryDirectory() as temporary:
                path = Path(temporary) / "bad.toml"
                path.write_text(text)
                with self.subTest(text=text), self.assertRaises(ValueError):
                    recipes.load_recipes(path)

    def test_import_uses_checkout_registry_not_cwd(self):
        with tempfile.TemporaryDirectory() as temporary:
            result = subprocess.run(
                [sys.executable, "-c",
                 "import sys; sys.path.insert(0, sys.argv[1]); import recipes; "
                 "assert recipes.FORMAT2_RECIPES == recipes.load_recipes(recipes.REGISTRY_PATH)",
                 str(recipes.REGISTRY_PATH.parent.parent / "scripts")],
                cwd=temporary, capture_output=True, text=True, timeout=10)
        self.assertEqual(result.returncode, 0, result.stderr)


class RecipeResolverTest(unittest.TestCase):
    def module(self):
        return test_bundle.BundleTest.module(self)


    def test_each_descriptor_dispatches_its_producer_with_explicit_cache_root(self):
        module = self.module()
        for core_id in ("fes.pong", "fes.sms", "fes.coleco", "fes.sg1000"):
            with self.subTest(core_id=core_id), tempfile.TemporaryDirectory() as temporary:
                source = Path(temporary)
                recipe = recipes.recipe_for(core_id)
                completed = subprocess.CompletedProcess(["python"], 0)
                caller = {
                    "KEEP": "1",
                    "MAKEFLAGS": "s",
                    "CC": "clang",
                    "TOOLCHAIN_ROOT": "/local-tools",
                    "FES_TOOLCHAIN_CACHE_ROOT": "/ambient-cache",
                    "FES_TOOLCHAIN_ROOT": "/ambient-root",
                    "ROCM_PATH": "/opt/rocm/core-7.14",
                    "HIPCC": "/opt/rocm/core-7.14/lib/llvm/bin/clang++",
                    "FES_TOOLCHAIN_GPU_ROUTER": "OFF",
                    "CUDAARCHS": "75",
                    "HIPARCHS": "gfx1030",
                    "FES_TOOLCHAIN_CUDA_ARCHITECTURES": "75",
                }
                with patch.object(module.subprocess, "run", return_value=completed) as run:
                    module._build_package(source, recipe=recipe, env=caller)
                args = [str(part) for part in run.call_args.args[0]]
                env = run.call_args.kwargs["env"]
                self.assertIn(recipe.producer_script, args)
                for argument in recipe.producer_arguments:
                    self.assertIn(argument, args)
                self.assertIn("--cache-root", args)
                self.assertEqual(args[args.index("--cache-root") + 1], str(module.TOOLCHAIN_CACHE_ROOT))
                self.assertNotIn("FES_TOOLCHAIN_CACHE_ROOT", env)
                self.assertNotIn("FES_TOOLCHAIN_ROOT", env)
                self.assertNotIn("MAKEFLAGS", env)
                self.assertNotIn("CC", env)
                self.assertNotIn("TOOLCHAIN_ROOT", env)
                for selector in ("CUDAARCHS", "HIPARCHS", "FES_TOOLCHAIN_CUDA_ARCHITECTURES"):
                    self.assertNotIn(selector, env)
                self.assertEqual(env["FES_TOOLCHAIN_GPU_ROUTER"], "HIP")
                self.assertEqual(env["FES_TOOLCHAIN_HIP_ARCHITECTURES"], "gfx1100;gfx1201")
                self.assertEqual(env["ROCM_PATH"], "/opt/rocm/core-7.14")
                self.assertEqual(env["HIPCC"], "/opt/rocm/core-7.14/lib/llvm/bin/clang++")
                self.assertEqual(env["KEEP"], "1")
                self.assertEqual(caller["FES_TOOLCHAIN_CACHE_ROOT"], "/ambient-cache")
                self.assertNotIn("FES_TOOLCHAIN_CACHE_ROOT", os.environ)

    def test_canonical_record_passes_cache_root_and_keeps_hip_identity(self):
        module = self.module()
        recipe = recipes.recipe_for("fes.sms")
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            payload = b'{"format":2,"repository":"https://github.com/fes-system/fes.git","revision":"cccccccccccccccccccccccccccccccccccccccc","source_inputs":{"x":"y"},"source_path":"sources/misteross"}\n'
            caller = {"ROCM_PATH": "/opt/rocm", "HIPCC": "/opt/rocm/bin/hipcc", "PYTHON": "python3"}
            with patch.object(module, "authenticate_misteross_origin"), \
                 patch.object(module.subprocess, "check_output", return_value=payload) as check:
                module.canonical_package_record(source, env=caller, recipe=recipe)
            args = [str(part) for part in check.call_args.args[0]]
            env = check.call_args.kwargs["env"]
            self.assertIn("--cache-root", args)
            self.assertEqual(args[args.index("--cache-root") + 1], str(module.TOOLCHAIN_CACHE_ROOT))
            self.assertIn(recipe.producer_module, check.call_args.args[0])
            self.assertNotIn("FES_TOOLCHAIN_CACHE_ROOT", env)
            self.assertNotIn("PYTHON", env)
            self.assertEqual(env["FES_TOOLCHAIN_GPU_ROUTER"], "HIP")
            self.assertEqual(env["ROCM_PATH"], "/opt/rocm")
            self.assertEqual(env["HIPCC"], "/opt/rocm/bin/hipcc")

    def test_resolver_uses_descriptor_core_id_and_selection_filename(self):
        module = self.module()
        recipe = recipes.recipe_for("fes.coleco")
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            store = source / "build/packages"
            store.mkdir(parents=True)
            identity = "a" * 64
            record = b'{"format":2,"repository":"https://github.com/fes-system/fes.git","revision":"cccccccccccccccccccccccccccccccccccccccc","source_inputs":{"x":"y"},"source_path":"sources/misteross"}\n'
            sidecar = store / f"{identity}.build-inputs.json"
            sidecar.write_bytes(record)
            sidecar.chmod(0o444)
            package = store / identity
            package.mkdir()
            (package / "manifest.toml").write_bytes(b"manifest")
            (package / "core.rbf").write_bytes(b"payload")
            payload_sha = __import__("hashlib").sha256(b"payload").hexdigest()
            inspected = {
                "package_id": identity,
                "manifest": {"core": {"id": "fes.coleco"},
                             "payload": {"sha256": payload_sha},
                             "build": {"revision": "c" * 40}},
                "manifest_sha256": __import__("hashlib").sha256(b"manifest").hexdigest(),
                "core_rbf_sha256": payload_sha,
            }
            selection_path = source / recipe.selection_filename
            with patch.object(module, "canonical_package_record", return_value=record), \
                 patch.object(module, "_inspect_package_candidate", return_value=inspected), \
                 patch.object(module, "_build_package", side_effect=AssertionError("unexpected build")):
                resolved = module.resolve_core_package(
                    source, "d" * 40, selection_path, recipe=recipe)
            self.assertEqual(resolved["inputs"]["selection"]["core_id"], "fes.coleco")
            self.assertEqual(selection_path.name, "fes-coleco.package-selection.toml")
            self.assertTrue(selection_path.is_file())

    def test_package_miss_builds_selected_producer_once_and_reuse_builds_none(self):
        module = self.module()
        recipe = recipes.recipe_for("fes.zx81")
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            store = source / "build/packages"
            identity = "a" * 64
            record = b'{"format":2,"repository":"https://github.com/fes-system/fes.git","revision":"cccccccccccccccccccccccccccccccccccccccc","source_inputs":{"x":"y"},"source_path":"sources/misteross"}\n'
            payload_sha = __import__("hashlib").sha256(b"payload").hexdigest()
            inspected = {
                "package_id": identity,
                "manifest": {"core": {"id": "fes.zx81"},
                             "payload": {"sha256": payload_sha},
                             "build": {"revision": "c" * 40}},
                "manifest_sha256": __import__("hashlib").sha256(b"manifest").hexdigest(),
                "core_rbf_sha256": payload_sha,
            }

            def build_once(*args, **kwargs):
                store.mkdir(parents=True)
                (store / f"{identity}.build-inputs.json").write_bytes(record)
                (store / f"{identity}.build-inputs.json").chmod(0o444)
                (store / identity).mkdir()
                (store / identity / "manifest.toml").write_bytes(b"manifest")
                (store / identity / "core.rbf").write_bytes(b"payload")

            with patch.object(module, "canonical_package_record", return_value=record), \
                 patch.object(module, "_inspect_package_candidate", return_value=inspected), \
                 patch.object(module, "_build_package", side_effect=build_once) as built:
                module.resolve_core_package(
                    source, "d" * 40, source / recipe.selection_filename, recipe=recipe)
            built.assert_called_once()
            self.assertIs(built.call_args.kwargs["recipe"], recipe)
            with patch.object(module, "canonical_package_record", return_value=record), \
                 patch.object(module, "_inspect_package_candidate", return_value=inspected), \
                 patch.object(module, "_build_package",
                              side_effect=AssertionError("reuse must not build")):
                module.resolve_core_package(
                    source, "d" * 40, source / recipe.selection_filename, recipe=recipe)

    def test_mismatched_package_core_id_is_rejected(self):
        module = self.module()
        recipe = recipes.recipe_for("fes.zx81")
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            store = source / "build/packages"
            store.mkdir(parents=True)
            identity = "a" * 64
            record = b'{"format":2,"repository":"https://github.com/fes-system/fes.git","revision":"cccccccccccccccccccccccccccccccccccccccc","source_inputs":{"x":"y"},"source_path":"sources/misteross"}\n'
            sidecar = store / f"{identity}.build-inputs.json"
            sidecar.write_bytes(record)
            sidecar.chmod(0o444)
            package = store / identity
            package.mkdir()
            (package / "manifest.toml").write_bytes(b"manifest")
            (package / "core.rbf").write_bytes(b"payload")
            payload_sha = __import__("hashlib").sha256(b"payload").hexdigest()
            inspected = {
                "package_id": identity,
                "manifest": {"core": {"id": "fes.pong"},
                             "payload": {"sha256": payload_sha},
                             "build": {"revision": "c" * 40}},
                "manifest_sha256": __import__("hashlib").sha256(b"manifest").hexdigest(),
                "core_rbf_sha256": payload_sha,
            }
            with patch.object(module, "canonical_package_record", return_value=record), \
                 patch.object(module, "_inspect_package_candidate", return_value=inspected), \
                 patch.object(module, "_build_package", side_effect=AssertionError("unexpected build")):
                with self.assertRaisesRegex(ValueError, "fes.zx81"):
                    module.resolve_core_package(
                        source, "d" * 40, source / recipe.selection_filename, recipe=recipe)


if __name__ == "__main__":
    unittest.main()


class CacheLocationTest(unittest.TestCase):
    def test_image_verifier_without_git_can_import_recipes(self):
        import recipes
        from unittest.mock import patch
        with patch.dict(os.environ, {}, clear=True), patch.object(recipes.subprocess, 'run', side_effect=FileNotFoundError):
            self.assertEqual(recipes.shared_cache_root(), Path(recipes.__file__).resolve().parents[1] / 'out/cache')

    def test_explicit_cache_location_does_not_require_git(self):
        import recipes
        from unittest.mock import patch
        with patch.dict(os.environ, {'FES_CACHE_ROOT': '/shared/fes-cache'}), patch.object(recipes.subprocess, 'run', side_effect=AssertionError):
            self.assertEqual(recipes.shared_cache_root(), Path('/shared/fes-cache'))


class RamtestToolchainTargetTest(unittest.TestCase):
    def test_toolchain_fes_ramtest_pins_its_core_lock_against_env_overrides(self):
        misteross = Path(__file__).resolve().parents[1] / 'sources/misteross'
        env = dict(os.environ, FES_TOOLCHAIN_LOCKFILE='/elsewhere.lock',
                   FES_TOOLCHAIN_ROOT='/elsewhere-root')
        # Exercise the private-root path; shared-cache mode intentionally omits FES_TOOLCHAIN_ROOT.
        for key in ('MAKEFLAGS', 'FES_TOOLCHAIN_CACHE_ROOT', 'CACHE_ROOT'):
            env.pop(key, None)
        out = subprocess.run(['make', '-n', '-s', 'toolchain-fes-ramtest'], cwd=misteross,
                             env=env, check=True, capture_output=True, text=True).stdout
        self.assertIn(
            f'FES_TOOLCHAIN_LOCKFILE="{misteross}/cores/fes-ramtest/toolchain.lock"', out)
        self.assertIn(f'FES_TOOLCHAIN_ROOT="{misteross}/build/toolchain/fes-ramtest"', out)
        self.assertNotIn('elsewhere', out)
