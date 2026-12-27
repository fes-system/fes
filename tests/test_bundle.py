import importlib.util
import hashlib
import json
from dataclasses import replace
import os
from pathlib import Path
import subprocess
import shlex
import sys
import tempfile
import unittest
from unittest.mock import patch

SCRIPT = Path(__file__).resolve().parents[1] / "scripts/bundle.py"


class BundleTest(unittest.TestCase):
    def module(self):
        self.assertTrue(SCRIPT.exists(), "bundle integration is not implemented")
        spec = importlib.util.spec_from_file_location("bundle", SCRIPT)
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        cache = tempfile.TemporaryDirectory()
        self.addCleanup(cache.cleanup)
        module.ARTIFACT_CACHE_ROOT = Path(cache.name)
        return module

    def test_pcxt_selection_only_records_its_yosys_front_end(self):
        from tests.committed_misteross_fixture import make_snapshot
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            source = make_snapshot(temporary)
            subprocess.run(["git", "-C", source, "remote", "add", "origin",
                            "https://github.com/fes-system/fes.git"], check=True)
            record = json.loads(module.canonical_package_record(
                source, recipe=module.recipe_for("fes.pcxt-dos"), selection_only=True))
            self.assertTrue(record["parameters"]["selection_only"])
            self.assertEqual(record["tools"]["yosys"], "selection-only")

    def test_de25_pc386_selection_only_derives_its_hybrid_tool_set(self):
        from tests.committed_misteross_fixture import make_snapshot
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            source = make_snapshot(temporary)
            subprocess.run(["git", "-C", source, "remote", "add", "origin",
                            "https://github.com/fes-system/fes.git"], check=True)
            record = json.loads(module.canonical_package_record(
                source, recipe=module.recipe_for("fes.pc386", board="de25-nano"), selection_only=True))
            self.assertTrue(record["parameters"]["selection_only"])
            expected_tools = {"quartus", "qsys", "ipgenerate", "pfg", "yosys"}
            self.assertEqual(set(record["tools"]), expected_tools)
            self.assertTrue(all(record["tools"][name] == "selection-only" for name in expected_tools))
            self.assertIn("design", record["identities"])

    def test_de25_pc386_build_prepares_firmware_and_propagates_gpu_router(self):
        module = self.module()
        recipe = module.recipe_for("fes.pc386", board="de25-nano")
        self.assertEqual(module._yosys_quartus_gpu_router({"FES_GPU_ROUTER": "CUDA"}, recipe), "CUDA")
        with self.assertRaisesRegex(ValueError, "HIP or CUDA"):
            module._yosys_quartus_gpu_router({"FES_GPU_ROUTER": "ROCM"}, recipe)
        cuda_env = {"FES_GPU_ROUTER": "CUDA", "CUDA_HOME": "/opt/cuda", "PATH": "/usr/bin"}
        built_env = module.package_build_environment(cuda_env, recipe=recipe)
        self.assertEqual(built_env["CUDA_HOME"], "/opt/cuda")
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary) / "sources/misteross"
            (source / "build/firmware/pc386").mkdir(parents=True)
            (source / "build/firmware/pc386/pc386-rom.hex").write_text("stale\n", encoding="utf-8")
            with patch.object(module.subprocess, "run") as run_mock:
                module._build_package(source, recipe=recipe, env=cuda_env)
            self.assertEqual(len(run_mock.call_args_list), 2)
            fw_cmd, build_cmd = [call.args[0] for call in run_mock.call_args_list]
            self.assertEqual(fw_cmd, [sys.executable, "cores/fes-pc386/firmware/fes_at/build.py",
                                      "--rom", "--download"])
            self.assertIn(recipe.producer_script, build_cmd)
            self.assertIn("--gpu-router", build_cmd)
            self.assertEqual(build_cmd[build_cmd.index("--gpu-router") + 1], "CUDA")

            fake_record = json.dumps({
                "format": 2,
                "parameters": {"identity_policy": "design-v1"},
                "repository": "https://github.com/fes-system/fes.git",
                "revision": "a" * 40,
                "source_inputs": {"boards/de25nano/producers/build_pc386_package.py": "0" * 64},
                "source_path": "sources/misteross",
                "source_roots": ["boards/de25nano"],
                "toolchain": "quartus",
                "tools": {"ipgenerate": "t", "pfg": "t", "qsys": "t", "quartus": "t", "yosys": "t"},
            }, ensure_ascii=False, separators=(",", ":"), sort_keys=True).encode("utf-8") + b"\n"
            with patch.object(module, "authenticate_misteross_origin"), \
                    patch.object(module.artifact_cache, "functional_key", return_value="k"), \
                    patch.object(module.subprocess, "check_output", return_value=fake_record) as check_mock:
                module.canonical_package_record(source, env=cuda_env, recipe=recipe, selection_only=False)
            canon_cmd = check_mock.call_args.args[0]
            self.assertIn("--gpu-router", canon_cmd)
            self.assertEqual(canon_cmd[canon_cmd.index("--gpu-router") + 1], "CUDA")
            self.assertIn("producer.MACHINE.authenticate", canon_cmd[2])

    def test_de10_pc386_selection_and_authentication_name_the_same_router(self):
        """A CUDA-only host selects and authenticates DE10 pc386 with CUDA (no silent HIP default)."""
        module = self.module()
        recipe = module.recipe_for("fes.pc386")
        cuda_env = {"FES_GPU_ROUTER": "CUDA", "PATH": "/usr/bin"}
        self.assertEqual(module._yosys_quartus_gpu_router(cuda_env, recipe), "CUDA")
        self.assertEqual(module._yosys_quartus_gpu_router({"FES_GPU_ROUTER": "OFF", "PATH": "/usr/bin"}, recipe), "OFF")
        with patch.object(module.shutil, "which", return_value=None), \
                patch.object(module.Path, "is_file", return_value=False):
            self.assertEqual(module._yosys_quartus_gpu_router({"PATH": "/usr/bin"}, recipe), "OFF")
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            for selection_only in (True, False):
                payload = json.dumps({
                    "format": 2, "identities": {"yosys": "selection-only"},
                    "parameters": {"selection_only": selection_only},
                    "repository": "https://github.com/fes-system/fes.git", "revision": "c" * 40,
                    "source_inputs": {"x": "y"}, "source_path": "sources/misteross",
                }, separators=(",", ":"), sort_keys=True).encode() + b"\n"
                with patch.object(module, "authenticate_misteross_origin"), \
                        patch.object(module.artifact_cache, "functional_key", return_value="k"), \
                        patch.object(module, "_bounded_pc386_canonical", return_value=payload) as bounded, \
                        patch.object(module.subprocess, "check_output", return_value=payload) as check:
                    module.canonical_package_record(source, env=cuda_env, recipe=recipe,
                                                    selection_only=selection_only)
                command = (check if selection_only else bounded).call_args.args[0]
                self.assertEqual(command[command.index("--gpu-router") + 1], "CUDA")
                self.assertIn('options["gpu_router"] = sys.argv[sys.argv.index("--gpu-router") + 1]', command[2])

    def test_de25_cpu_only_host_uses_off_for_identity_and_build(self):
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            env = {"PATH": temporary}
            for core in ("fes.pc386", "fes.pcp5"):
                recipe = module.recipe_for(core, board="de25-nano")
                with self.subTest(core=core), patch.object(module, "authenticate_misteross_origin"), \
                        patch.object(module.subprocess, "check_output", return_value=b"{}\n") as record, \
                        patch.object(module.artifact_cache, "functional_key", return_value="k"), \
                        patch.object(module.subprocess, "run") as build, \
                        patch.object(module.Path, "is_file", return_value=False):
                    module.canonical_package_record(source, recipe=recipe, env=env)
                    module._build_package(source, recipe=recipe, env=env)
                    for args in (record.call_args.args[0], build.call_args.args[0]):
                        self.assertEqual(args[args.index("--gpu-router") + 1], "OFF")
                self.assertEqual(module._yosys_quartus_gpu_router({"FES_GPU_ROUTER": "OFF"}, recipe), "OFF")

    def test_de25_pcp5_prepares_fes_rom_pair_before_sealing(self):
        module = self.module()
        recipe = module.recipe_for("fes.pcp5", board="de25-nano")
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            with patch.object(module.subprocess, "run") as run_mock:
                module._build_package(source, recipe=recipe, env={})
            firmware, producer = run_mock.call_args_list
            self.assertEqual(firmware.args[0], [sys.executable, "cores/fes-pc386/firmware/fes_at/build.py",
                                                "--rom", "--download"])
            self.assertIn(recipe.producer_script, producer.args[0])

    def test_de10_pc386_build_prepares_fes_at_firmware(self):
        module = self.module()
        recipe = module.recipe_for("fes.pc386")
        cuda_env = {"FES_GPU_ROUTER": "CUDA", "CUDA_HOME": "/opt/cuda", "PATH": "/usr/bin"}
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary) / "sources/misteross"
            source.mkdir(parents=True)
            with patch.object(module.subprocess, "run") as run_mock:
                module._build_package(source, recipe=recipe, env=cuda_env)
            self.assertEqual(len(run_mock.call_args_list), 2)
            fw_cmd, build_cmd = [call.args[0] for call in run_mock.call_args_list]
            self.assertEqual(fw_cmd, [sys.executable, "cores/fes-pc386/firmware/fes_at/build.py",
                                      "--rom", "--download"])
            self.assertIn(recipe.producer_script, build_cmd)
            self.assertIn("--gpu-router", build_cmd)
            self.assertEqual(build_cmd[build_cmd.index("--gpu-router") + 1], "CUDA")

    def test_oss_selection_and_authenticated_records_name_the_same_router(self):
        """A producer that records its router gets the selected one in both records, not its HIP default."""
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            scripts = source / "scripts"
            scripts.mkdir()
            (scripts / "__init__.py").write_text("", encoding="utf-8")
            (scripts / "functional_execution.py").write_text(
                "def execution_environment(home, tools):\n"
                "    return {'HOME': str(home)}\n"
                "def execution_inputs(paths, env, device=0):\n"
                "    return {'toolchain': 'oss'}\n",
                encoding="utf-8",
            )
            (scripts / "oss_router_fixture.py").write_text('''
import json
from pathlib import Path
from types import SimpleNamespace


def _require_clean_source(root, **options):
    return "https://github.com/fes-system/fes.git", "a" * 40


def authenticate_tools(root, *, cache_root=None, gpu_router="HIP"):
    return {"nextpnr": SimpleNamespace(path=Path("/opt/nextpnr/bin/nextpnr"), identity=f"nextpnr-{gpu_router}")}


def create_build_record(root, repository, revision, tools, *, execution=None, identity_version=2,
                        gpu_router="HIP"):
    selection_only = (execution or {}).get("selection_only") is True
    return (json.dumps({"format": 2, "repository": repository, "revision": revision, "identities": tools,
                        "parameters": {"gpu_router": gpu_router, "selection_only": selection_only}},
                       separators=(",", ":"), sort_keys=True) + "\\n").encode("utf-8")
''', encoding="utf-8")
            recipe = replace(module.recipe_for("fes.menu"), producer_script="scripts/oss_router_fixture.py",
                             producer_module="scripts.oss_router_fixture", authenticate="authenticate_tools")
            records = {}
            for selection_only in (True, False):
                with patch.object(module, "authenticate_misteross_origin"), \
                        patch.object(module, "selected_gpu_router", return_value="CUDA"), \
                        patch.object(module.artifact_cache, "functional_key", return_value="k"):
                    records[selection_only] = json.loads(module.canonical_package_record(
                        source, env={"PATH": os.environ["PATH"]}, recipe=recipe, selection_only=selection_only))
            self.assertEqual(records[True]["parameters"], {"gpu_router": "CUDA", "selection_only": True})
            self.assertEqual(records[False]["parameters"], {"gpu_router": "CUDA", "selection_only": False})
            self.assertEqual(records[False]["identities"], {"nextpnr": "nextpnr-CUDA"})

    def test_de25_pc386_canonical_execution_uses_quartus_only_paths(self):
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            scripts = source / "scripts"
            scripts.mkdir()
            (scripts / "__init__.py").write_text("", encoding="utf-8")
            (scripts / "functional_execution.py").write_text(
                "def execution_environment(home, tools):\n"
                "    return {'HOME': str(home)}\n"
                "def execution_inputs(paths, env, device=0):\n"
                "    return {'toolchain': 'quartus'}\n",
                encoding="utf-8",
            )
            (scripts / "de25_machine_fixture.py").write_text('''
import json
from pathlib import Path
from types import SimpleNamespace


class FakeMachine:
    def authenticate(self, root, *, cache_root=None, gpu_router="HIP"):
        return {
            "quartus": SimpleNamespace(path=Path("/opt/quartus/bin/quartus_sh"), identity="q-id"),
            "qsys": SimpleNamespace(path=Path("/opt/quartus/bin/qsys-generate"), identity="qsys-id"),
            "ipgenerate": SimpleNamespace(path=Path("/opt/quartus/bin/qsys-generate"), identity="ip-id"),
            "pfg": SimpleNamespace(path=Path("/opt/quartus/bin/quartus_pfg"), identity="pfg-id"),
            "yosys": SimpleNamespace(path=Path("/opt/yosys-slot/bin/yosys"), identity=f"yosys-{gpu_router}"),
        }


MACHINE = FakeMachine()


def _require_clean_source(root, **options):
    return "https://github.com/fes-system/fes.git", "a" * 40


def _authenticate_tools(root, *, cache_root=None):
    return MACHINE.authenticate(root, cache_root=cache_root)


def execution_environment(home, tools, *, license_file=None):
    return {"HOME": str(home), "PATH": ":".join(sorted({str(p.parent) for p in tools.values()}))}


def execution_inputs(paths, env, _device=0):
    return {"toolchain": "quartus", "path_keys": sorted(paths), "PATH": env["PATH"]}


def create_build_record(root, repository, revision, tools, execution, **options):
    return (json.dumps({
        "format": 2,
        "repository": repository,
        "revision": revision,
        "source_inputs": {"boards/de25nano/producers/build_pc386_package.py": "0" * 64},
        "tools": tools,
        "execution": execution,
    }, ensure_ascii=False, separators=(",", ":"), sort_keys=True) + "\\n").encode("utf-8")
''', encoding="utf-8")
            recipe = replace(
                module.recipe_for("fes.pc386", board="de25-nano"),
                producer_script="scripts/de25_machine_fixture.py",
                producer_module="scripts.de25_machine_fixture",
            )
            quartus_only = {
                "quartus": Path("/opt/quartus/bin/quartus_sh"),
                "qsys": Path("/opt/quartus/bin/qsys-generate"),
                "ipgenerate": Path("/opt/quartus/bin/qsys-generate"),
                "pfg": Path("/opt/quartus/bin/quartus_pfg"),
            }
            for env, expected_router in (
                ({"FES_GPU_ROUTER": "HIP", "PATH": "/usr/bin"}, "HIP"),
                ({"FES_GPU_ROUTER": "CUDA", "PATH": "/usr/bin"}, "CUDA"),
            ):
                with self.subTest(router=expected_router), \
                     patch.object(module, "authenticate_misteross_origin"), \
                     patch.object(module.artifact_cache, "functional_key", return_value="k"):
                    record = module.canonical_package_record(source, env=env, recipe=recipe, selection_only=False)
                parsed = json.loads(record)
                self.assertEqual(set(parsed["tools"]), {"quartus", "qsys", "ipgenerate", "pfg", "yosys"})
                self.assertEqual(parsed["tools"]["yosys"], f"yosys-{expected_router}")
                self.assertEqual(parsed["execution"]["path_keys"], ["ipgenerate", "pfg", "qsys", "quartus"])
                self.assertNotIn("/opt/yosys-slot/bin", parsed["execution"]["PATH"])
                self.assertIn("/opt/quartus/bin", parsed["execution"]["PATH"])
                expected_exec = {
                    "toolchain": "quartus",
                    "path_keys": sorted(quartus_only),
                    "PATH": ":".join(sorted({str(p.parent) for p in quartus_only.values()})),
                }
                expected_record = (json.dumps({
                    "format": 2,
                    "repository": "https://github.com/fes-system/fes.git",
                    "revision": "a" * 40,
                    "source_inputs": {"boards/de25nano/producers/build_pc386_package.py": "0" * 64},
                    "tools": {
                        "quartus": "q-id",
                        "qsys": "qsys-id",
                        "ipgenerate": "ip-id",
                        "pfg": "pfg-id",
                        "yosys": f"yosys-{expected_router}",
                    },
                    "execution": expected_exec,
                }, ensure_ascii=False, separators=(",", ":"), sort_keys=True) + "\n").encode("utf-8")
                self.assertEqual(record, expected_record)

    def test_de25_cached_package_uses_its_source_closed_board_reader(self):
        module = self.module()
        from tests.committed_misteross_fixture import make_snapshot
        source_temp = tempfile.TemporaryDirectory()
        self.addCleanup(source_temp.cleanup)
        source = make_snapshot(source_temp.name)
        # Parser fixture only: no synthesis, timing qualification or deployment.
        program = '''
import json, subprocess, sys
from pathlib import Path
from boards.de25nano.producers import build_menu_package as producer
from boards.de25nano.package.core_package import package_identity
root=Path.cwd(); output=Path(sys.argv[1]); revision=subprocess.check_output(['git','rev-parse','HEAD'],text=True).strip()
record=producer.create_build_record(root,'https://github.com/fes-system/fes',revision,
    {n:'parser-fixture' for n in ('quartus','qsys','ipgenerate','pfg')}, {'toolchain':'quartus'})
payload=output/'fixture.rbf'; payload.write_bytes(b'parser fixture, not FPGA configuration')
manifest=producer.manifest(record,payload); identity=package_identity(manifest,payload.read_bytes())
package=output/identity; package.mkdir()
for name,data in [('manifest.toml',manifest),('core.rbf',payload.read_bytes())]:
    path=package/name; path.write_bytes(data); path.chmod(0o444)
package.chmod(0o555); record_path=output/'build-inputs.json'; record_path.write_bytes(record); record_path.chmod(0o444)
print(json.dumps({'package':str(package),'record':str(record_path)}))
'''
        with tempfile.TemporaryDirectory() as temp:
            built = subprocess.run([sys.executable, '-c', program, temp], cwd=source,
                                   capture_output=True, text=True, timeout=30)
            self.assertEqual(built.returncode, 0, built.stderr)
            artifact = json.loads(built.stdout)
            inspected = module._inspect_package_candidate(source, Path(artifact['package']),
                Path(artifact['record']), recipe=module.recipe_for('fes.menu', board='de25-nano'))
            self.assertEqual(inspected['manifest']['target']['platform'], 'de25_nano')
            with self.assertRaises(ValueError):
                module._inspect_package_candidate(source, Path(artifact['package']),
                    Path(artifact['record']), recipe=module.recipe_for('fes.menu', board='de10-nano'))

    def test_de25_license_selection_matches_real_child_record_and_changes_key(self):
        module = self.module()
        with tempfile.TemporaryDirectory(prefix="fes license ' space ") as temporary:
            source = Path(temporary)
            scripts = source / 'scripts'
            scripts.mkdir()
            (scripts / '__init__.py').write_text('')
            (scripts / 'functional_execution.py').write_text('''
def execution_environment(home, tools):
    return {'HOME': str(home)}
def execution_inputs(paths, env, device=0):
    return {'toolchain': 'quartus', 'license_sha256': None}
''')
            (scripts / 'license_fixture.py').write_text('''
import argparse, hashlib, json, sys, tempfile
from pathlib import Path
from types import SimpleNamespace
sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from scripts.functional_execution import execution_environment as base_environment
def _require_clean_source(root, **options):
    return 'https://github.com/fes-system/fes.git', 'a' * 40
def _authenticate_tools(root, **options):
    return {'quartus': SimpleNamespace(path=Path('/bin/true'), identity='fixture')}
def execution_environment(home, tools, *, license_file=None):
    env = base_environment(home, tools)
    if license_file is not None:
        private = home / 'license.dat'
        private.write_bytes(Path(license_file).read_bytes())
        env['LM_LICENSE_FILE'] = str(private)
    return env
def execution_inputs(paths, env, device=0):
    selected = env.get('LM_LICENSE_FILE')
    return {'toolchain': 'quartus', 'license_sha256':
        hashlib.sha256(Path(selected).read_bytes()).hexdigest() if selected else None}
def create_build_record(root, repository, revision, tools, execution, **options):
    return (json.dumps({'format': 2, 'repository': repository, 'revision': revision,
        'source_inputs': {'rtl/top.v': '1' * 64}, 'execution': execution},
        sort_keys=True, separators=(',', ':')) + '\\n').encode()
if __name__ == '__main__':
    p = argparse.ArgumentParser()
    p.add_argument('--root', type=Path)
    p.add_argument('--package-output')
    p.add_argument('--cache-root')
    p.add_argument('--identity-version')
    p.add_argument('--license-file', type=Path)
    args = p.parse_args()
    with tempfile.TemporaryDirectory() as home:
        env = execution_environment(Path(home), {}, license_file=args.license_file)
        record = create_build_record(args.root, *_require_clean_source(args.root),
            {}, execution_inputs({}, env))
    (args.root / 'built-inputs.json').write_bytes(record)
''')
            recipe = replace(module.recipe_for('fes.menu', board='de25-nano'),
                             producer_script='scripts/license_fixture.py',
                             producer_module='scripts.license_fixture')
            license_file = source / "selected license ' marker.dat"
            environment = dict(os.environ, FES_DE25_QUARTUS_LICENSE_FILE=str(license_file),
                               LM_LICENSE_FILE='unselected-server')
            records = []
            with patch.object(module, 'authenticate_misteross_origin'):
                for content in (b'first private marker\n', b'second private marker\n'):
                    license_file.write_bytes(content)
                    record = module.canonical_package_record(source, environment, recipe)
                    module._build_package(source, recipe, environment)
                    self.assertEqual(record, (source / 'built-inputs.json').read_bytes())
                    self.assertEqual(json.loads(record)['execution']['license_sha256'],
                                     hashlib.sha256(content).hexdigest())
                    self.assertNotIn(content.strip(), record)
                    records.append(record)
                self.assertNotEqual(module.artifact_cache.functional_key(records[0]),
                                    module.artifact_cache.functional_key(records[1]))
                environment.pop('FES_DE25_QUARTUS_LICENSE_FILE')
                record = module.canonical_package_record(source, environment, recipe)
                module._build_package(source, recipe, environment)
                self.assertEqual(record, (source / 'built-inputs.json').read_bytes())
                self.assertIsNone(json.loads(record)['execution']['license_sha256'])
                environment['FES_DE25_QUARTUS_LICENSE_FILE'] = str(license_file)
                other_board = replace(recipe, board='de10-nano')
                record = module.canonical_package_record(source, environment, other_board)
                module._build_package(source, other_board, environment)
                self.assertEqual(record, (source / 'built-inputs.json').read_bytes())
                self.assertIsNone(json.loads(record)['execution']['license_sha256'])

    def test_de25_license_path_requires_explicit_absolute_selection(self):
        module = self.module()
        recipe = module.recipe_for('fes.menu', board='de25-nano')
        with patch.object(module, 'authenticate_misteross_origin'), \
                patch.object(module.subprocess, 'check_output') as child:
            with self.assertRaisesRegex(ValueError, 'must be absolute'):
                module.canonical_package_record(Path('/unused'),
                    {'FES_DE25_QUARTUS_LICENSE_FILE': 'relative.dat'}, recipe)
            child.assert_not_called()

    def test_every_registered_producer_exposes_bundle_clean_source_check(self):
        module = self.module()
        source = Path(__file__).resolve().parents[1] / "sources/misteross"
        recipes = [
            (recipe.core_id, recipe.producer_module, recipe.producer_script, dict(recipe.producer_options))
            for recipe in [*module.FORMAT2_RECIPES.values(),
                           module.recipe_for('fes.menu', board='de25-nano')]
        ]
        probe = '''
import importlib, importlib.util, inspect, json, sys
from pathlib import Path
for core_id, module_name, script, options in json.loads(sys.argv[1]):
    if module_name.startswith('cores.'):
        spec = importlib.util.spec_from_file_location(module_name, Path.cwd() / script)
        producer = importlib.util.module_from_spec(spec)
        sys.modules[module_name] = producer
        spec.loader.exec_module(producer)
    else:
        producer = importlib.import_module(module_name)
    source_check = getattr(producer, "_require_clean_source", None)
    assert callable(source_check), f"{core_id}: {module_name} lacks _require_clean_source"
    inspect.signature(source_check).bind(Path.cwd(), **options, identity_version=2)
'''
        subprocess.run(
            [sys.executable, "-c", probe, json.dumps(recipes)],
            cwd=source, check=True, capture_output=True, text=True, timeout=30)

    def test_missing_compiler_guidance_binds_recipe_and_quotes_paths(self):
        module = self.module()
        with tempfile.TemporaryDirectory(prefix="fes quote ' space ") as temporary:
            source = Path(temporary)
            for core in ('fes.pong', 'fes.sms', 'fes.coleco'):
                recipe = replace(module.recipe_for(core), cache_root=source / "cache with ' quote")
                with patch.object(module, 'authenticate_misteross_origin'), \
                        patch.object(module.subprocess, 'check_output', side_effect=subprocess.CalledProcessError(1, ['producer'])), \
                        patch.object(module.selected_gpu_router.__globals__['shutil'], 'which',
                                     side_effect=lambda name, path=None: '/tool/hipcc' if name == 'hipcc' else None):
                    with self.assertRaises(ValueError) as failure:
                        module.canonical_package_record(source, recipe=recipe)
                message = str(failure.exception)
                command = message.split('slot is missing, run ', 1)[1].split('; then rerun', 1)[0]
                self.assertEqual(shlex.split(command), ['env',
                    'FES_TOOLCHAIN_CACHE_ROOT=' + str(recipe.cache_root),
                    'FES_TOOLCHAIN_LOCKFILE=' + str(source / recipe.lock_path),
                    'FES_TOOLCHAIN_GPU_ROUTER=' + recipe.gpu_router,
                    'FES_TOOLCHAIN_HIP_ARCHITECTURES=' + recipe.hip_architectures,
                    'make', '-C', str(source), 'toolchain'])
                self.assertIn('manual provisioning command inherits', message)

    def test_missing_compiler_guidance_names_cuda_for_cuda_selection(self):
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            recipe = module.recipe_for('fes.pong')
            def which(name, path=None):
                return '/tool/nvcc' if name == 'nvcc' else None
            with patch.object(module, 'authenticate_misteross_origin'), \
                    patch.object(module.subprocess, 'check_output', side_effect=subprocess.CalledProcessError(1, ['producer'])), \
                    patch.object(module.selected_gpu_router.__globals__['shutil'], 'which', side_effect=which):
                with self.assertRaises(ValueError) as failure:
                    module.canonical_package_record(source, recipe=recipe)
            message = str(failure.exception)
            command = message.split('slot is missing, run ', 1)[1].split('; then rerun', 1)[0]
            self.assertEqual(shlex.split(command), ['env',
                'FES_TOOLCHAIN_CACHE_ROOT=' + str(recipe.cache_root),
                'FES_TOOLCHAIN_LOCKFILE=' + str(source / recipe.lock_path),
                'FES_TOOLCHAIN_GPU_ROUTER=CUDA',
                'FES_TOOLCHAIN_CUDA_ARCHITECTURES=86',
                'make', '-C', str(source), 'toolchain'])

    def _which(self, hipcc=False, nvcc=False):
        def which(name, path=None):
            if name == 'hipcc' and hipcc:
                return '/tool/hipcc'
            if name == 'nvcc' and nvcc:
                return '/tool/nvcc'
            return None
        return which

    def test_canonical_record_forwards_cuda_router_to_authenticate(self):
        """Producers default gpu_router to HIP; CUDA must be passed explicitly."""
        module = self.module()
        payload = (
            b'{"format":2,"repository":"https://github.com/fes-system/fes.git",'
            b'"revision":"cccccccccccccccccccccccccccccccccccccccc",'
            b'"source_inputs":{"x":"y"},"source_path":"sources/misteross"}\n'
        )
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            recipe = module.recipe_for('fes.pong')
            with patch.object(module, 'authenticate_misteross_origin'),                     patch.object(module.subprocess, 'check_output', return_value=payload) as run,                     patch.object(module.selected_gpu_router.__globals__['shutil'], 'which',
                                 side_effect=self._which(nvcc=True)):
                module.canonical_package_record(source, recipe=recipe)
            args = [str(part) for part in run.call_args.args[0]]
            self.assertIn('--gpu-router', args)
            self.assertEqual(args[args.index('--gpu-router') + 1], 'CUDA')
            self.assertEqual(run.call_args.kwargs['env']['FES_TOOLCHAIN_GPU_ROUTER'], 'CUDA')
            program = args[args.index('-c') + 1]
            self.assertIn('kwargs["gpu_router"] = sys.argv[sys.argv.index("--gpu-router") + 1]', program)

    def test_canonical_record_hip_path_omits_gpu_router_flag(self):
        """HIP keeps the historical authenticate() shape: no --gpu-router flag."""
        module = self.module()
        payload = (
            b'{"format":2,"repository":"https://github.com/fes-system/fes.git",'
            b'"revision":"cccccccccccccccccccccccccccccccccccccccc",'
            b'"source_inputs":{"x":"y"},"source_path":"sources/misteross"}\n'
        )
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            recipe = module.recipe_for('fes.pong')
            with patch.object(module, 'authenticate_misteross_origin'),                     patch.object(module.subprocess, 'check_output', return_value=payload) as run,                     patch.object(module.selected_gpu_router.__globals__['shutil'], 'which',
                                 side_effect=self._which(hipcc=True, nvcc=True)):
                module.canonical_package_record(source, recipe=recipe)
            args = [str(part) for part in run.call_args.args[0]]
            self.assertNotIn('--gpu-router', args)
            self.assertEqual(run.call_args.kwargs['env']['FES_TOOLCHAIN_GPU_ROUTER'], 'HIP')
            program = args[args.index('-c') + 1]
            self.assertIn('if "--gpu-router" in sys.argv:', program)
            self.assertNotIn('gpu_router="CUDA"', program)
            self.assertNotIn("gpu_router='CUDA'", program)

    def test_unknown_origins_are_rejected_without_forging_provenance(self):
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            subprocess.run(['git', 'init', '-q', source], check=True)
            subprocess.run(['git', '-C', source, 'remote', 'add', 'origin', '/local/source'], check=True)
            for origin in ('/local/source', 'https://github.com/another-owner/misteross.git',
                           'https://github.com/DeanoC/misteross.git.evil',
                           'https://github.com/DeanoC/FogCast.git'):
                with self.subTest(origin=origin):
                    subprocess.run(['git', '-C', source, 'remote', 'set-url', 'origin', origin], check=True)
                    with self.assertRaisesRegex(ValueError, 'exact sources/misteross'):
                        module.authenticate_misteross_origin(source)
                    self.assertEqual(subprocess.check_output(
                        ['git', '-C', source, 'remote', 'get-url', 'origin'], text=True).strip(), origin)

    def test_direct_ssh_checkout_requires_staging_and_is_not_mutated(self):
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            subprocess.run(['git', 'init', '-q', source], check=True)
            origin = 'git@github.com:DeanoC/misteross.git'
            subprocess.run(['git', '-C', source, 'remote', 'add', 'origin', origin], check=True)
            with self.assertRaisesRegex(ValueError, 'exact sources/misteross'):
                module.authenticate_misteross_origin(source)
            self.assertEqual(subprocess.check_output(
                ['git', '-C', source, 'remote', 'get-url', 'origin'], text=True).strip(), origin)

    def test_monorepo_origin_is_preserved_without_claiming_child_repository(self):
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            source = root / 'sources/misteross'
            source.mkdir(parents=True)
            subprocess.run(['git', 'init', '-q', root], check=True)
            origin = module.FES_REPOSITORY.removesuffix('.git')
            subprocess.run(['git', '-C', root, 'remote', 'add', 'origin', origin], check=True)
            module.authenticate_misteross_origin(source)
            self.assertEqual(subprocess.check_output(
                ['git', '-C', root, 'remote', 'get-url', 'origin'], text=True).strip(), origin)

    def test_only_a_committed_family_assembly_can_use_the_family_origin(self):
        module = self.module()
        import native_core
        repo = "https://github.com/fes-system/fes-sample"
        declaration = "cores/fes-sample/fes/core.toml"
        producer = "boards/de25nano/producers/build_sample_package.py"
        name = "boards.de25nano.producers.build_sample_package"
        recipe = replace(module.recipe_for("fes.pc386", board="de25-nano"), core_id="fes.sample",
                         producer_script=producer, producer_module=name)
        pin, base = "d" * 40, "e" * 40
        de10 = replace(recipe, board="de10-nano", producer_script="scripts/build_fes_sample.py",
                       producer_module="scripts.build_fes_sample")
        record = dict(family="sample", repository=repo, commit=pin, fes_ref=base,
                      files=[declaration, producer, de10.producer_script])
        rows = "".join(f'[[recipes]]\ncore_id="{core}"\nboard="de25-nano"\nproducer_script="{producer}"\n'
                       f'producer_module="{name}"\n' for core in ("fes.sample", "fes.sample-ntsc"))
        # A row without a board is a DE10 recipe.
        rows += (f'[[recipes]]\ncore_id="fes.sample"\nproducer_script="{de10.producer_script}"\n'
                 f'producer_module="{de10.producer_module}"\n')
        with tempfile.TemporaryDirectory() as temporary:
            def assembly(directory, record):
                top = Path(temporary) / directory
                source = top / "sources/misteross"
                path = source / declaration
                path.parent.mkdir(parents=True)
                path.write_text(f'version=1\nfamily="sample"\nfes_ref="{base}"\ncores=["fes.sample","fes.sample-ntsc"]\n'
                                f'[de25]\nproducer="{producer}"\ninput_profile="computer"\n'
                                '[simulations.sample]\nfull=["sim-fes-sample"]\n' + rows)
                for owned in (de10.producer_script, producer):
                    script = source / owned
                    script.parent.mkdir(parents=True)
                    script.write_text("# test producer\n")
                if record is not None:
                    (top / native_core.RECORD).write_text(json.dumps(record))
                native_core._commit_output(top, repo, pin, base)
                return top, source, script
            top, source, script = assembly("good", record)
            marker = top / native_core.RECORD
            for core in ("fes.sample", "fes.sample-ntsc"):
                module.authenticate_misteross_origin(source, replace(recipe, core_id=core))
            module.authenticate_misteross_origin(source, de10)
            for other in (None, replace(recipe, core_id="fes.pc386"), replace(recipe, board="de10-nano"),
                          replace(recipe, producer_module="scripts.another")):
                with self.assertRaises(ValueError):
                    module.authenticate_misteross_origin(source, other)
            for number, bad in enumerate((None, dict(record, family="other"), dict(record, commit="1" * 40),
                                          dict(record, fes_ref="1" * 40), dict(record, files=[declaration, de10.producer_script]),
                                          dict(record, repository="https://example.invalid/fes-sample"))):
                with self.subTest(record=bad), self.assertRaises(ValueError):
                    module.authenticate_misteross_origin(assembly(f"bad-{number}", bad)[1], recipe)
            marker.write_text(json.dumps(dict(record, commit="1" * 40)))
            with self.assertRaisesRegex(ValueError, "differs from its commit"):
                module.authenticate_misteross_origin(source, recipe)
            marker.write_text(json.dumps(record))
            script.write_text("# changed producer\n")
            with self.assertRaisesRegex(ValueError, "differs from its commit"):
                module.authenticate_misteross_origin(source, recipe)
            script.write_text("# test producer\n")
            for bad in (module.FES_REPOSITORY, repo + ".git", "https://example.invalid/fes-sample"):
                subprocess.run(["git", "-C", top, "remote", "set-url", "origin", bad], check=True)
                with self.assertRaisesRegex(ValueError, "canonical origin"):
                    module.authenticate_misteross_origin(source, recipe)

    def test_package_resolution_reuses_only_one_matching_validated_candidate(self):
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            store = source / 'build/packages'
            store.mkdir(parents=True)
            identity = 'a' * 64
            record = b'{"format":2,"repository":"https://github.com/fes-system/fes.git","revision":"cccccccccccccccccccccccccccccccccccccccc","source_inputs":{"x":"y"},"source_path":"sources/misteross"}\n'
            sidecar = store / f'{identity}.build-inputs.json'
            sidecar.write_bytes(record)
            sidecar.chmod(0o444)
            package = store / identity
            package.mkdir()
            (package / 'manifest.toml').write_bytes(b'manifest')
            (package / 'core.rbf').write_bytes(b'payload')
            payload_sha = hashlib.sha256(b'payload').hexdigest()
            selection_path = source / 'selection.toml'
            inspected = {
                'package_id': identity,
                'manifest': {'core': {'id': 'fes.pong'},
                             'payload': {'sha256': payload_sha},
                             'build': {'revision': 'c' * 40}},
                'manifest_sha256': hashlib.sha256(b'manifest').hexdigest(),
                'core_rbf_sha256': payload_sha,
            }
            with patch.object(module, 'canonical_package_record', return_value=record), \
                 patch.object(module, '_inspect_package_candidate', return_value=inspected), \
                 patch.object(module, '_build_package', side_effect=AssertionError('unexpected build')):
                resolved = module.resolve_core_package(source, 'd' * 40, selection_path,
                    recipe=module.recipe_for('fes.pong'))
            self.assertEqual(resolved['directory'], package)
            self.assertEqual(resolved['inputs']['selection']['package_id'], identity)
            self.assertEqual(resolved['inputs']['selection']['mister_packages_revision'], 'd' * 40)
            self.assertEqual(resolved['selection_path'], selection_path)
            self.assertEqual(selection_path.stat().st_mode & 0o777, 0o444)

            second = store / (('e' * 64) + '.build-inputs.json')
            second.write_bytes(record)
            second.chmod(0o444)
            (store / ('e' * 64)).mkdir()
            (store / ('e' * 64) / 'manifest.toml').write_bytes(b'manifest')
            (store / ('e' * 64) / 'core.rbf').write_bytes(b'payload')
            with patch.object(module, 'canonical_package_record', return_value=record), \
                 patch.object(module, '_inspect_package_candidate',
                              side_effect=lambda _, package, __, **_kwargs: dict(
                                  inspected, package_id=Path(package).name,
                                  core_rbf_sha256=Path(package).name)):
                with self.assertRaisesRegex(ValueError, 'multiple'):
                    module.resolve_core_package(source, 'd' * 40, selection_path,
                        recipe=module.recipe_for('fes.pong'))

    def test_package_resolution_records_rom_map_digest_for_format_3_and_4(self):
        module = self.module()
        for manifest_format in (3, 4):
            with self.subTest(format=manifest_format), tempfile.TemporaryDirectory() as temporary:
                source = Path(temporary)
                store = source / 'build/packages'
                store.mkdir(parents=True)
                identity = 'a' * 64
                record = b'{"format":2,"repository":"https://github.com/fes-system/fes.git","revision":"cccccccccccccccccccccccccccccccccccccccc","source_inputs":{"x":"y"},"source_path":"sources/misteross"}\n'
                sidecar = store / f'{identity}.build-inputs.json'
                sidecar.write_bytes(record)
                sidecar.chmod(0o444)
                package = store / identity
                package.mkdir()
                (package / 'manifest.toml').write_bytes(b'manifest')
                (package / 'core.rbf').write_bytes(b'payload')
                (package / 'rom-map.json').write_bytes(b'rom-map')
                payload_sha = hashlib.sha256(b'payload').hexdigest()
                rom_map_sha = hashlib.sha256(b'rom-map').hexdigest()
                inspected = {
                    'package_id': identity,
                    'manifest': {'core': {'id': 'fes.coleco'}, 'format': manifest_format,
                                 'payload': {'sha256': payload_sha},
                                 'build': {'revision': 'c' * 40}},
                    'manifest_sha256': hashlib.sha256(b'manifest').hexdigest(),
                    'core_rbf_sha256': payload_sha,
                    'rom_map_sha256': rom_map_sha,
                }
                with patch.object(module, 'canonical_package_record', return_value=record), \
                     patch.object(module, '_inspect_package_candidate', return_value=inspected), \
                     patch.object(module, '_build_package', side_effect=AssertionError('unexpected build')):
                    resolved = module.resolve_core_package(source, 'd' * 40, source / 'selection.toml',
                        recipe=module.recipe_for('fes.coleco'))
                self.assertEqual(resolved['inputs']['rom_map_sha256'], rom_map_sha)

    def test_package_inspection_requires_rom_map_digest_for_format_3_and_4(self):
        module = self.module()
        base = {'package_id': 'a' * 64, 'manifest_sha256': 'b' * 64, 'core_rbf_sha256': 'c' * 64}
        recipe = module.recipe_for('fes.coleco')
        for manifest_format in (3, 4):
            for with_digest in (True, False):
                with self.subTest(format=manifest_format, rom_map_sha256=with_digest), \
                     tempfile.TemporaryDirectory() as temporary:
                    package = Path(temporary) / ('a' * 64)
                    package.mkdir()
                    for name in ('manifest.toml', 'core.rbf', 'rom-map.json'):
                        (package / name).write_bytes(b'x')
                        (package / name).chmod(0o444)
                    package.chmod(0o555)
                    (Path(temporary) / 'record.json').write_bytes(b'{}')
                    (Path(temporary) / 'record.json').chmod(0o444)
                    inspected = dict(base, manifest={'format': manifest_format})
                    if with_digest:
                        inspected['rom_map_sha256'] = 'd' * 64
                    completed = subprocess.CompletedProcess([], 0, stdout=json.dumps(inspected), stderr='')
                    try:
                        with patch.object(module.subprocess, 'run', return_value=completed):
                            call = lambda: module._inspect_package_candidate(
                                Path(temporary), package, Path(temporary) / 'record.json', recipe=recipe)
                            if with_digest:
                                self.assertEqual(call(), inspected)
                            else:
                                with self.assertRaisesRegex(ValueError, 'unexpected result'):
                                    call()
                    finally:
                        package.chmod(0o755)

    def test_format4_inspection_program_reports_rom_map_digest(self):
        module = self.module()
        source = Path(__file__).resolve().parents[1] / 'sources/misteross'
        recipe = module.recipe_for('fes.coleco')
        with tempfile.TemporaryDirectory() as temporary:
            create_package = r'''
import hashlib
import json
import subprocess
import sys
import tomllib
from pathlib import Path
from scripts import build_fes_coleco_socket_v2 as producer
from scripts.core_package import encode_manifest, package_identity
from scripts.export_core_package import build_identity, encode_build_record

source = Path.cwd()
output = Path(sys.argv[1])
output.mkdir(exist_ok=True)
payload = b"synthetic Coleco format-4 inspection fixture"
payload_sha256 = hashlib.sha256(payload).hexdigest()
source_size = 8192 + 16384
first_destination = 32 * 7605
blocks = []
for block_index in range(source_size // 1024):
    words = [
        [first_destination + block_index * 10240 + word * 40 + bit for bit in range(40)]
        for word in range(256)
    ]
    blocks.append({
        "bel": f"M10K.5.{block_index}.0",
        "source_offset": block_index * 1024,
        "word_bits": words,
    })
rom_map = {
    "format": 1,
    "device": "5CSEBA6U23I7",
    "encoding": "m10k-1024x10-v1",
    "base_sha256": payload_sha256,
    "source_size": source_size,
    "blocks": blocks,
}
rom_map_bytes = (json.dumps(rom_map, sort_keys=True, separators=(",", ":")) + "\n").encode()
rom_map_sha256 = hashlib.sha256(rom_map_bytes).hexdigest()
recipe_path = producer.RECIPE
abi_path = producer.factory.ABI_DEFINITION
source_roots = sorted({recipe_path, abi_path})
revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=source, text=True).strip()
source_inputs = {
    path: hashlib.sha256(subprocess.check_output(
        ["git", "show", f"{revision}:sources/misteross/{path}"], cwd=source)).hexdigest()
    for path in source_roots
}
tools = {"mistral": "test fixture", "nextpnr-mistral": "test fixture", "yosys": "test fixture"}
toolchain = "; ".join(f"{name} {tools[name]}" for name in sorted(tools))
record = encode_build_record({
    "format": 2,
    "repository": "https://github.com/fes-system/fes.git",
    "revision": revision,
    "source_path": "sources/misteross",
    "source_roots": source_roots,
    "source_inputs": source_inputs,
    "recipe": recipe_path,
    "recipe_sha256": source_inputs[recipe_path],
    "abi_definition": abi_path,
    "abi_definition_sha256": source_inputs[abi_path],
    "dependencies": {},
    "tools": tools,
    "parameters": {"test_only": True},
})
record_path = output / "build-inputs.json"
record_path.write_bytes(record)
record_path.chmod(0o444)

fixture = source / "tests/fixtures/core-bundle-v4/manifests/valid-basic.toml"
manifest_fields = tomllib.loads(fixture.read_text(encoding="utf-8"))
manifest_fields["core"].update(id="fes.coleco", name="ColecoVision", version="1.5.0")
manifest_fields["payload"].update(size=len(payload), sha256=payload_sha256)
manifest_fields["roms"][0].update(source_size=8192, source_offset=0)
manifest_fields["roms"][1].update(source_size=16384, source_offset=8192)
manifest_fields["rom_map"].update(size=len(rom_map_bytes), sha256=rom_map_sha256)
manifest_fields["build"].update(
    id=build_identity(record),
    repository="https://github.com/fes-system/fes.git",
    revision=revision,
    recipe_sha256=source_inputs[recipe_path],
    toolchain=toolchain,
)
manifest = encode_manifest(manifest_fields)
identity = package_identity(manifest, payload, rom_map_bytes, format_version=4)
package = output / identity
package.mkdir()
for name, data in (("manifest.toml", manifest), ("core.rbf", payload), ("rom-map.json", rom_map_bytes)):
    path = package / name
    path.write_bytes(data)
    path.chmod(0o444)
package.chmod(0o555)
print(json.dumps({"package": str(package), "record": str(record_path), "rom_map_sha256": rom_map_sha256}))
'''
            built = subprocess.run(
                [sys.executable, '-c', create_package, temporary],
                cwd=source, capture_output=True, text=True, timeout=30)
            self.assertEqual(built.returncode, 0, built.stderr)
            artifact = json.loads(built.stdout)
            inspected = module._inspect_package_candidate(
                source, Path(artifact['package']), Path(artifact['record']), recipe=recipe)
            with self.assertRaisesRegex(ValueError, 'independently selected board'):
                module._inspect_package_candidate(source, Path(artifact['package']), Path(artifact['record']),
                    recipe=module.recipe_for('fes.menu', board='de25-nano'))

        self.assertEqual(inspected['manifest']['format'], 4)
        self.assertEqual(inspected['manifest']['core']['id'], 'fes.coleco')
        self.assertEqual(inspected['rom_map_sha256'], artifact['rom_map_sha256'])

    def test_package_resolution_builds_once_when_no_canonical_candidate_exists(self):
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            store = source / 'build/packages'
            identity = 'a' * 64
            record = b'{"format":2,"repository":"https://github.com/fes-system/fes.git","revision":"cccccccccccccccccccccccccccccccccccccccc","source_inputs":{"x":"y"},"source_path":"sources/misteross"}\n'
            inspected = {
                'package_id': identity,
                'manifest': {'core': {'id': 'fes.pong'},
                             'payload': {'sha256': hashlib.sha256(b'payload').hexdigest()},
                             'build': {'revision': 'c' * 40}},
                'manifest_sha256': hashlib.sha256(b'manifest').hexdigest(),
                'core_rbf_sha256': hashlib.sha256(b'payload').hexdigest(),
            }
            def build_once(*_args, **_kwargs):
                store.mkdir(parents=True)
                (store / f'{identity}.build-inputs.json').write_bytes(record)
                (store / f'{identity}.build-inputs.json').chmod(0o444)
                (store / identity).mkdir()
                (store / identity / 'manifest.toml').write_bytes(b'manifest')
                (store / identity / 'core.rbf').write_bytes(b'payload')
            with patch.object(module, 'canonical_package_record', return_value=record), \
                 patch.object(module, '_inspect_package_candidate', return_value=inspected), \
                 patch.object(module, '_build_package', side_effect=build_once) as build_package:
                module.resolve_core_package(source, 'd' * 40, source / 'selection.toml',
                    recipe=module.recipe_for('fes.pong'))
            build_package.assert_called_once()
            self.assertEqual(build_package.call_args.args[0], source)

    def test_package_resolution_rejects_symlinked_store_and_candidate(self):
        module = self.module()
        for link in ('store', 'package'):
            with self.subTest(link=link), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                source = root / 'source'
                ambient = root / 'ambient'
                (source / 'build').mkdir(parents=True)
                ambient.mkdir()
                identity = 'a' * 64
                record = b'{"format":2,"repository":"https://github.com/fes-system/fes.git","revision":"cccccccccccccccccccccccccccccccccccccccc","source_inputs":{"x":"y"},"source_path":"sources/misteross"}\n'
                if link == 'store':
                    store = ambient / 'packages'
                    store.mkdir()
                    (source / 'build/packages').symlink_to(store, target_is_directory=True)
                else:
                    store = source / 'build/packages'
                    store.mkdir()
                sidecar = store / f'{identity}.build-inputs.json'
                sidecar.write_bytes(record)
                sidecar.chmod(0o444)
                ambient_package = ambient / identity
                ambient_package.mkdir(exist_ok=True)
                if link == 'store':
                    package = store / identity
                    package.mkdir()
                else:
                    (store / identity).symlink_to(ambient_package, target_is_directory=True)
                with patch.object(module, 'canonical_package_record', return_value=record), \
                     patch.object(module, '_inspect_package_candidate',
                                  side_effect=AssertionError('symlink reached reader')):
                    with self.assertRaisesRegex(ValueError, 'symlink|contained|store'):
                        module.resolve_core_package(source, 'd' * 40, source / 'selection.toml',
                            recipe=module.recipe_for('fes.pong'))

    def test_working_misteross_module_exposes_shared_toolchain_cache_api(self):
        root = Path(__file__).resolve().parents[1]
        self.module()  # Establish the parent scripts import path.
        from module_sources import describe
        selected = describe(root, 'misteross', require_clean=False)
        source = root / 'sources/misteross'
        self.assertIn(selected['kind'], ('gitlink', 'module'))
        # Inspect working bytes so contributor tests also run before commit.
        # Production source selection separately enforces clean pinned inputs.
        producer = root / 'sources/misteross/scripts/build_fes_sms_oss.py'
        self.assertTrue(producer.is_file())
        self.assertTrue((root / 'sources/misteross/toolchain.lock').is_file())
        text = producer.read_text()
        self.assertIn('PNR = pnr_recipe.recipe_for("fes.sms")', text)
        self.assertIn('PLACER_SEEDS = tuple(PNR["seeds"])', text)
        self.assertRegex(text, r'(?m)^SEED = PLACER_SEEDS\[0\]$')
        module = self.module()
        # Probe this working module's CLI, authentication and lock contract,
        # without building tools or claiming committed-artifact acceptance.
        # The image build authenticates each producer against the shared cache;
        # capture the lock it selects before any slot is resolved.
        probe = '''
import importlib
import inspect
import sys
from pathlib import Path
from scripts import pnr_recipe, toolchain_cache
if sys.argv[1].startswith('cores.'):
    import importlib.util
    spec = importlib.util.spec_from_file_location(sys.argv[1], sys.argv[3])
    producer = importlib.util.module_from_spec(spec)
    sys.modules[sys.argv[1]] = producer
    spec.loader.exec_module(producer)
else:
    producer = importlib.import_module(sys.argv[1])
assert Path(producer.__file__).resolve() == Path(sys.argv[3]).resolve()
authenticate = getattr(producer, sys.argv[2])
inspect.signature(authenticate).bind(
    Path.cwd(), cache_root=Path("unused-cache-probe"))
if sys.argv[6] == "quartus":
    assert producer.LOCK == sys.argv[4]
    assert producer.selected_recipe(Path.cwd())["toolchain"] == "quartus"
    inspect.signature(producer.execution_inputs).bind({}, {}, 0)
    inspect.signature(producer.create_build_record).bind(
        Path.cwd(), "repository", "revision", {}, identity_version=2, execution={})
    raise SystemExit(0)
class Selected(Exception):
    pass
def request_from_environment(root, lock_path=None, **kwargs):
    raise Selected(Path(lock_path).resolve())
toolchain_cache.request_from_environment = request_from_environment
try:
    authenticate(Path.cwd(), cache_root=Path("unused-cache-probe"))
except Selected as selected:
    lock = selected.args[0]
else:
    raise AssertionError("producer did not select a shared toolchain slot")
expected = (Path.cwd() / sys.argv[4]).resolve()
assert lock == expected == pnr_recipe.lock_path(Path.cwd(), sys.argv[5]).resolve(), (lock, expected)
'''
        for recipe in module.FORMAT2_RECIPES.values():
            with self.subTest(core=recipe.core_id):
                self.assertTrue((source / recipe.lock_path).is_file())
                help_text = subprocess.check_output(
                    [sys.executable, str(source / recipe.producer_script), '--help'],
                    cwd=source, text=True, timeout=30)
                self.assertIn('--cache-root', help_text)
                subprocess.run(
                    [sys.executable, '-c', probe, recipe.producer_module, recipe.authenticate,
                     str(source / recipe.producer_script), recipe.lock_path, recipe.core_id, recipe.toolchain],
                    cwd=source, check=True, capture_output=True, text=True, timeout=30)
        common = Path(subprocess.check_output(
            ['git', '-C', root, 'rev-parse', '--path-format=absolute', '--git-common-dir'], text=True).strip())
        self.assertEqual(module.TOOLCHAIN_CACHE_ROOT, common.parent / 'out/cache/misteross-toolchains')
        docs = (root / 'docs/core-packages.md').read_text()
        self.assertIn('work="$PWD/sources/misteross"', docs)
        self.assertIn('from recipes import TOOLCHAIN_CACHE_ROOT', docs)
        self.assertNotIn('git rev-parse :sources/misteross', docs)

        self.assertIn(
            'FES_TOOLCHAIN_CACHE_ROOT="$cache" \\\n  make -C "$work" toolchain-fes', docs)
        # The ZX81 family is Quartus-built: its example provisions only the
        # Mistral ROM database and names the pinned Quartus install.
        self.assertIn(
            'install cores/fes-zx81/quartus.lock pins. Its ROM map reads the pinned\n'
            '# Mistral database, which this target places in the shared cache:\n'
            'FES_TOOLCHAIN_CACHE_ROOT="$cache" \\\n  make -C "$work" toolchain-fes-zx81', docs)
        self.assertNotIn('FES_TOOLCHAIN_LOCKFILE=cores/fes-zx81/toolchain.lock', docs)

    def test_canonical_package_record_forwards_package_environment(self):
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            payload = b'{"format":2,"repository":"https://github.com/fes-system/fes.git","revision":"cccccccccccccccccccccccccccccccccccccccc","source_inputs":{"x":"y"},"source_path":"sources/misteross"}\n'
            caller = {'KEEP': '1', 'PATH': '/bin'}
            sentinel = os.environ.get('FES_TOOLCHAIN_CACHE_ROOT')
            with patch.object(module, 'authenticate_misteross_origin'), \
                 patch.object(module.subprocess, 'check_output', return_value=payload) as check:
                module.canonical_package_record(source, env=caller)
            env = check.call_args.kwargs['env']
            self.assertEqual(env['KEEP'], '1')
            self.assertNotIn('FES_TOOLCHAIN_CACHE_ROOT', env)
            self.assertIn('--cache-root', [str(part) for part in check.call_args.args[0]])
            self.assertEqual(env['FES_TOOLCHAIN_GPU_ROUTER'], 'HIP')
            self.assertNotIn('MAKEFLAGS', env)
            self.assertNotIn('FES_TOOLCHAIN_CACHE_ROOT', caller)
            self.assertEqual(os.environ.get('FES_TOOLCHAIN_CACHE_ROOT'), sentinel)

    def test_selection_only_rejects_unmarked_legacy_producer_record(self):
        module = self.module()
        payload = b'{"format":2,"repository":"https://github.com/fes-system/fes.git","revision":"cccccccccccccccccccccccccccccccccccccccc","source_inputs":{"x":"y"},"source_path":"sources/misteross"}\n'
        with patch.object(module, 'authenticate_misteross_origin'), \
             patch.object(module.subprocess, 'check_output', return_value=payload):
            with self.assertRaisesRegex(ValueError, 'does not support selection-only'):
                module.canonical_package_record(Path('/unused'), selection_only=True)

    def test_package_resolution_forwards_env_to_record_and_build_subprocesses(self):
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            store = source / 'build/packages'
            identity = 'a' * 64
            record = b'{"format":2,"repository":"https://github.com/fes-system/fes.git","revision":"cccccccccccccccccccccccccccccccccccccccc","source_inputs":{"x":"y"},"source_path":"sources/misteross"}\n'
            fields = module.artifact_cache.identity.with_identities(
                dict(json.loads(record), tools={}, parameters={}))
            record = module.artifact_cache.identity.canonical(fields) + b'\n'
            selection = module.artifact_cache.identity.with_identities(
                dict(fields, parameters=dict(fields['parameters'], selection_only=True)))
            selection_record = module.artifact_cache.identity.canonical(selection) + b'\n'
            inspected = {
                'package_id': identity,
                'manifest': {'core': {'id': 'fes.pong'},
                             'payload': {'sha256': hashlib.sha256(b'payload').hexdigest()},
                             'build': {'revision': 'c' * 40}},
                'manifest_sha256': hashlib.sha256(b'manifest').hexdigest(),
                'core_rbf_sha256': hashlib.sha256(b'payload').hexdigest(),
            }
            received = []
            caller = {'KEEP': '1', 'PATH': '/bin'}

            def fake_check_output(args, **kwargs):
                received.append(kwargs.get('env'))
                return selection_record if '--selection-only' in args else record

            def fake_run(args, **kwargs):
                received.append(kwargs.get('env'))
                store.mkdir(parents=True)
                (store / f'{identity}.build-inputs.json').write_bytes(record)
                (store / f'{identity}.build-inputs.json').chmod(0o444)
                (store / identity).mkdir()
                (store / identity / 'manifest.toml').write_bytes(b'manifest')
                (store / identity / 'core.rbf').write_bytes(b'payload')
                return subprocess.CompletedProcess(args, 0)

            with patch.object(module, 'authenticate_misteross_origin'), \
                 patch.object(module.subprocess, 'check_output', side_effect=fake_check_output), \
                 patch.object(module.subprocess, 'run', side_effect=fake_run), \
                 patch.object(module, '_inspect_package_candidate', return_value=inspected):
                module.resolve_core_package(
                    source, 'd' * 40, source / 'selection.toml', env=caller,
                    recipe=module.recipe_for('fes.pong'))
            self.assertEqual(len(received), 3)
            for env in received:
                self.assertEqual(env['KEEP'], '1')
                self.assertNotIn('FES_TOOLCHAIN_CACHE_ROOT', env)
                self.assertEqual(env['FES_TOOLCHAIN_GPU_ROUTER'], 'HIP')
                self.assertNotIn('MAKEFLAGS', env)
            self.assertNotIn('FES_TOOLCHAIN_CACHE_ROOT', caller)

    def test_package_build_environment_strips_shared_lane_overrides(self):
        module = self.module()
        caller = {
            'PATH': '/bin',
            'HOME': '/home/operator',
            'KEEP': '1',
            'LD_LIBRARY_PATH': '/opt/rocm/lib',
            'PKG_CONFIG_PATH': '/opt/rocm/lib/pkgconfig',
            'PYTHON': 'python3',
            'CC': 'clang',
            'CXX': 'clang++',
            'CPPFLAGS': '-I/opt',
            'CFLAGS': '-O0',
            'CXXFLAGS': '-O0',
            'LDFLAGS': '-L/opt',
            'MAKEFLAGS': 's',
            'MFLAGS': '-j2',
            'FES_TOOLCHAIN_GPU_ROUTER': 'OFF',
            'ROCM_PATH': '/opt/rocm/core-7.14',
            'HIPCC': '/opt/rocm/bin/hipcc',
        }
        sentinel = os.environ.get('LD_LIBRARY_PATH')
        mapped = module.package_build_environment(caller)
        self.assertEqual(mapped['PATH'], '/bin')
        self.assertEqual(mapped['HOME'], '/home/operator')
        self.assertEqual(mapped['KEEP'], '1')
        self.assertEqual(mapped['FES_TOOLCHAIN_GPU_ROUTER'], 'HIP')
        self.assertEqual(mapped['FES_TOOLCHAIN_HIP_ARCHITECTURES'], 'gfx1100;gfx1201')
        self.assertEqual(mapped['ROCM_PATH'], '/opt/rocm/core-7.14')
        self.assertEqual(mapped['HIPCC'], '/opt/rocm/bin/hipcc')
        self.assertNotIn('FES_TOOLCHAIN_CACHE_ROOT', mapped)
        for name in ('LD_LIBRARY_PATH', 'PKG_CONFIG_PATH', 'PYTHON', 'CC', 'CXX',
                     'CPPFLAGS', 'CFLAGS', 'CXXFLAGS', 'LDFLAGS', 'MAKEFLAGS', 'MFLAGS'):
            self.assertNotIn(name, mapped)
        self.assertEqual(caller['LD_LIBRARY_PATH'], '/opt/rocm/lib')
        self.assertEqual(caller['MAKEFLAGS'], 's')
        self.assertNotIn('FES_TOOLCHAIN_CACHE_ROOT', caller)
        self.assertEqual(os.environ.get('LD_LIBRARY_PATH'), sentinel)
        with patch.dict('os.environ', {'LD_LIBRARY_PATH': '/opt/rocm/lib', 'CC': 'gcc'}, clear=False):
            from_environ = module.package_build_environment()
            self.assertNotIn('LD_LIBRARY_PATH', from_environ)
            self.assertNotIn('CC', from_environ)
            self.assertNotIn('FES_TOOLCHAIN_CACHE_ROOT', from_environ)
            self.assertEqual(from_environ['FES_TOOLCHAIN_GPU_ROUTER'], 'HIP')
            self.assertEqual(os.environ.get('LD_LIBRARY_PATH'), '/opt/rocm/lib')
            self.assertEqual(os.environ.get('CC'), 'gcc')

    def test_build_fes_pong_opts_into_shared_toolchain_cache_without_mutating_environ(self):
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            completed = subprocess.CompletedProcess(['python'], 0)
            sentinel = os.environ.get('FES_TOOLCHAIN_CACHE_ROOT')
            caller = {'KEEP': '1', 'LD_LIBRARY_PATH': '/opt/rocm/lib', 'MAKEFLAGS': 's'}
            with patch.object(module.subprocess, 'run', return_value=completed) as run:
                module._build_fes_pong(source, env=caller)
            env = run.call_args.kwargs['env']
            args = [str(part) for part in run.call_args.args[0]]
            self.assertEqual(env['KEEP'], '1')
            self.assertNotIn('FES_TOOLCHAIN_CACHE_ROOT', env)
            self.assertIn('--cache-root', args)
            self.assertEqual(args[args.index('--cache-root') + 1], str(module.TOOLCHAIN_CACHE_ROOT))
            self.assertEqual(env['FES_TOOLCHAIN_GPU_ROUTER'], 'HIP')
            self.assertNotIn('LD_LIBRARY_PATH', env)
            self.assertNotIn('MAKEFLAGS', env)
            self.assertNotIn('FES_TOOLCHAIN_CACHE_ROOT', caller)
            self.assertEqual(caller['LD_LIBRARY_PATH'], '/opt/rocm/lib')
            self.assertEqual(os.environ.get('FES_TOOLCHAIN_CACHE_ROOT'), sentinel)
            with patch.object(module.subprocess, 'run', return_value=completed) as run:
                module._build_fes_pong(source)
            self.assertNotIn('FES_TOOLCHAIN_CACHE_ROOT', run.call_args.kwargs['env'])
            self.assertIn('--cache-root', [str(part) for part in run.call_args.args[0]])

    def test_package_producer_launch_forwards_selected_cuda_router(self):
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            recipe = module.recipe_for('fes.pong')
            completed = subprocess.CompletedProcess(['python'], 0)
            with patch.object(module.subprocess, 'run', return_value=completed) as run, \
                    patch.object(module.selected_gpu_router.__globals__['shutil'], 'which',
                                 side_effect=self._which(nvcc=True)):
                module._build_package(source, recipe=recipe, env={'PATH': '/tool'})
            args = [str(part) for part in run.call_args.args[0]]
            self.assertIn('--gpu-router', args)
            self.assertEqual(args[args.index('--gpu-router') + 1], 'CUDA')
            self.assertEqual(run.call_args.kwargs['env']['FES_TOOLCHAIN_GPU_ROUTER'], 'CUDA')

    def test_package_resolution_opts_into_shared_toolchain_cache(self):
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary)
            store = source / 'build/packages'
            identity = 'a' * 64
            record = b'{"format":2,"repository":"https://github.com/fes-system/fes.git","revision":"cccccccccccccccccccccccccccccccccccccccc","source_inputs":{"x":"y"},"source_path":"sources/misteross"}\n'
            inspected = {
                'package_id': identity,
                'manifest': {'core': {'id': 'fes.pong'},
                             'payload': {'sha256': hashlib.sha256(b'payload').hexdigest()},
                             'build': {'revision': 'c' * 40}},
                'manifest_sha256': hashlib.sha256(b'manifest').hexdigest(),
                'core_rbf_sha256': hashlib.sha256(b'payload').hexdigest(),
            }

            def fake_run(args, **kwargs):
                env = kwargs.get('env') or {}
                self.assertNotIn('FES_TOOLCHAIN_CACHE_ROOT', env)
                self.assertEqual(env.get('FES_TOOLCHAIN_GPU_ROUTER'), 'HIP')
                self.assertIn('--cache-root', [str(part) for part in args])
                store.mkdir(parents=True)
                (store / f'{identity}.build-inputs.json').write_bytes(record)
                (store / f'{identity}.build-inputs.json').chmod(0o444)
                (store / identity).mkdir()
                (store / identity / 'manifest.toml').write_bytes(b'manifest')
                (store / identity / 'core.rbf').write_bytes(b'payload')
                return subprocess.CompletedProcess(args, 0)

            with patch.object(module, 'canonical_package_record', return_value=record), \
                 patch.object(module, '_inspect_package_candidate', return_value=inspected), \
                 patch.object(module.subprocess, 'run', side_effect=fake_run) as run:
                module.resolve_core_package(source, 'd' * 40, source / 'selection.toml',
                    recipe=module.recipe_for('fes.pong'))
            run.assert_called()

    def test_package_resolution_rejects_symlinked_source_checkout(self):
        module = self.module()
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            actual = root / 'actual'
            actual.mkdir()
            source = root / 'source'
            source.symlink_to(actual, target_is_directory=True)
            with patch.object(module, 'canonical_package_record',
                              side_effect=AssertionError('symlink reached producer')):
                with self.assertRaisesRegex(ValueError, 'non-symlink'):
                    module.resolve_core_package(source, 'd' * 40, root / 'selection.toml')


if __name__ == "__main__":
    unittest.main()


class FunctionalReuseTest(unittest.TestCase):
    def test_new_revision_reuses_original_bytes_and_records_both_sources(self):
        import artifact_cache
        import bundle
        from recipes import recipe_for
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            source = root / 'selected'
            source.mkdir()
            package = root / ('a' * 64)
            package.mkdir()
            (package / 'manifest.toml').write_bytes(b'original manifest')
            (package / 'core.rbf').write_bytes(b'original payload')
            original = {'format': 2, 'repository': 'https://example.invalid/fes',
                        'revision': '1' * 40, 'source_path': 'sources/misteross',
                        'source_inputs': {'rtl/top.v': 'b' * 64}, 'parameters': {'clock': 52}}
            selected = dict(original, revision='2' * 40)
            encoded = lambda fields: (json.dumps(fields, sort_keys=True, separators=(',', ':')) + '\n').encode()
            record_path = root / 'original.build-inputs.json'
            record_path.write_bytes(encoded(original))
            cache = root / 'cache'
            cached = artifact_cache.publish(cache, record_path, package)
            staging = artifact_cache.store_for(cache, encoded(selected)) / '.publish-in-progress'
            staging.mkdir()
            (staging / 'build-inputs.json').write_bytes(encoded(original))
            payload_sha = hashlib.sha256(b'original payload').hexdigest()
            inspected = {'package_id': package.name,
                         'manifest': {'core': {'id': 'fes.pong'}, 'payload': {'sha256': payload_sha},
                                      'build': {'revision': original['revision']}},
                         'manifest_sha256': hashlib.sha256(b'original manifest').hexdigest(),
                         'core_rbf_sha256': payload_sha}
            recipe = recipe_for('fes.pong')
            self.assertEqual(recipe.identity_version, 2)
            with patch.object(bundle, 'ARTIFACT_CACHE_ROOT', cache), \
                 patch.object(bundle, 'canonical_package_record', return_value=encoded(selected)), \
                 patch.object(bundle, '_inspect_package_candidate', return_value=inspected) as inspect, \
                 patch.object(bundle, '_build_package', side_effect=AssertionError('unnecessary FPGA rebuild')):
                result = bundle.resolve_core_package(source, '3' * 40, root / 'selection.toml', recipe=recipe)
            self.assertEqual(result['directory'], cached)
            self.assertEqual(inspect.call_args.args[2].read_bytes(), encoded(original))
            self.assertEqual((cached / 'manifest.toml').read_bytes(), b'original manifest')
            self.assertEqual((cached / 'core.rbf').read_bytes(), b'original payload')
            receipt = json.loads((root / 'selection.provenance.json').read_bytes())
            self.assertEqual(receipt['original_revision'], original['revision'])
            self.assertEqual(receipt['selected_revision'], selected['revision'])
            self.assertEqual(result['inputs']['source_selection'], receipt)
            self.assertEqual(result['inputs']['selection']['misteross_revision'], original['revision'])
            for directory in sorted(cache.rglob('*'), key=lambda p: len(p.parts), reverse=True):
                if directory.is_dir():
                    directory.chmod(0o755)
