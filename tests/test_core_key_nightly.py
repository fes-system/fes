import unittest
from scripts.core_key_nightly import (AUDIT_PRIVATE_CACHE_MARKER, decide, functional_manifest_sha256,
                                      run)
from pathlib import Path
import json
import subprocess
import tempfile
import os
import sys


MANIFEST = '''format = 3

[core]
id = "fes.zx81"

[payload]
file = "core.rbf"
sha256 = "%s"

[build]
id = "0123456789abcdef0123456789abcdef"
repository = "https://github.com/fes-system/fes"
revision = "%s"
toolchain = "nextpnr"
'''


def package(sha='a', key='k', manifest='m', rom_map=None):
    result = {'sha256': sha, 'key': key, 'manifest_functional_sha256': manifest}
    if rom_map is not None:
        result['rom_map_sha256'] = rom_map
    return result


class NightlyDecisionTests(unittest.TestCase):
    def test_different_toolchains_require_a_fresh_paired_comparison(self):
        narrow, rebuilt = package(), package()
        narrow['toolchain_id'], rebuilt['toolchain_id'] = 'old', 'new'
        result = decide(narrow, rebuilt, [], [])
        self.assertFalse(result['pass'])
        self.assertIn('toolchain differs', result['reasons'][0])

    def test_native_nightly_keeps_de10_menu_with_either_board_row_order(self):
        script = Path(__file__).resolve().parents[1] / 'scripts/core_key_nightly.py'
        with tempfile.TemporaryDirectory() as temporary:
            repo = Path(temporary) / 'repo'
            (repo / 'config').mkdir(parents=True); (repo / 'profiles').mkdir()
            (repo / 'profiles/native-integration-dev.toml').write_text('fpga_packages = [{core_id="fes.menu"}]\n')
            de10 = '[[recipes]]\ncore_id="fes.menu"\nproducer_module="scripts.build_fes_menu_package"\n'
            de25 = '[[recipes]]\ncore_id="fes.menu"\nboard="de25-nano"\nproducer_module="boards.de25nano.producers.build_menu_package"\n'
            output = Path(temporary) / 'not-built'
            for rows in ((de10, de25), (de25, de10)):
                (repo / 'config/core-recipes.toml').write_text('version=1\n' + '\n'.join(rows))
                result = subprocess.check_output([sys.executable, str(script), '--repo', str(repo),
                    '--out', str(output), '--dry-run'], text=True)
                self.assertEqual(json.loads(result)['plan'], [['fes.menu', 'build_fes_menu_package']])
                self.assertFalse(output.exists())

    def test_private_artifact_cache_keeps_shared_toolchain(self):
        with tempfile.TemporaryDirectory() as temp:
            environment = dict(os.environ, FES_ARTIFACT_CACHE_ROOT=str(Path(temp)/'artifacts'))
            output = subprocess.check_output([sys.executable, '-c',
                'from scripts.recipes import ARTIFACT_CACHE_ROOT, TOOLCHAIN_CACHE_ROOT; '
                'print(ARTIFACT_CACHE_ROOT); print(TOOLCHAIN_CACHE_ROOT)'],
                env=environment, text=True).splitlines()
            self.assertEqual(output[0], str(Path(temp)/'artifacts'))
            self.assertNotIn(temp, output[1])

    def test_private_cache_marker_matches_the_resolver_gate(self):
        output = subprocess.check_output([sys.executable, '-c',
            'from scripts.recipes import AUDIT_PRIVATE_CACHE_MARKER; print(AUDIT_PRIVATE_CACHE_MARKER)'], text=True)
        self.assertEqual(output.strip(), AUDIT_PRIVATE_CACHE_MARKER)

    def test_same_payload_and_covered_reads_pass(self):
        self.assertTrue(decide(package(), package(),
                               [{'event':'read','path':'scripts/a.py'}], ['scripts/a.py'])['pass'])

    def test_different_payload_fails(self):
        self.assertFalse(decide(package(), package(sha='b'), [], ['scripts/a.py'])['pass'])

    def test_different_key_fails(self):
        result = decide(package(), package(key='other'), [], ['scripts/a.py'])
        self.assertEqual(result['reasons'], ['functional key differs'])

    def test_different_sealed_manifest_fails(self):
        result = decide(package(), package(manifest='other'), [], ['scripts/a.py'])
        self.assertEqual(result['reasons'], ['sealed manifest differs outside build provenance'])

    def test_different_or_missing_rom_map_fails(self):
        for narrow, rebuild in ((package(rom_map='r'), package(rom_map='other')),
                                (package(rom_map='r'), package()), (package(), package(rom_map='r'))):
            with self.subTest(narrow=narrow, rebuild=rebuild):
                result = decide(narrow, rebuild, [], ['scripts/a.py'])
                self.assertEqual(result['reasons'], ['sealed ROM map SHA256 differs'])
        self.assertTrue(decide(package(rom_map='r'), package(rom_map='r'), [], [])['pass'])

    def test_functional_manifest_ignores_only_build_provenance(self):
        original = functional_manifest_sha256(MANIFEST % ('a' * 64, '1' * 40))
        # An earlier commit's cached package differs only in build.revision/repository.
        self.assertEqual(functional_manifest_sha256(MANIFEST % ('a' * 64, '2' * 40)), original)
        self.assertEqual(functional_manifest_sha256(
            (MANIFEST % ('a' * 64, '1' * 40)).replace('fes-system/fes', 'DeanoC/misteross')), original)
        for changed in (MANIFEST % ('b' * 64, '1' * 40),
                        (MANIFEST % ('a' * 64, '1' * 40)).replace('format = 3', 'format = 2'),
                        (MANIFEST % ('a' * 64, '1' * 40)).replace('0123456789abcdef', 'fedcba9876543210', 1),
                        (MANIFEST % ('a' * 64, '1' * 40)).replace('nextpnr', 'quartus')):
            with self.subTest(changed=changed):
                self.assertNotEqual(functional_manifest_sha256(changed), original)
        with self.assertRaisesRegex(ValueError, 'build provenance'):
            functional_manifest_sha256((MANIFEST % ('a' * 64, '1' * 40)).replace('revision', 'commit'))

    def test_uncovered_read_fails(self):
        result = decide(package(), package(),
                        [{'event':'read','path':'scripts/b.py'}], ['scripts/a.py'])
        self.assertFalse(result['pass'])
        self.assertEqual(result['uncovered_paths'], ['scripts/b.py'])

    def test_run_with_fake_resolver(self):
        with tempfile.TemporaryDirectory() as temp:
            repo = Path(temp) / 'repo'
            subprocess.run(['git', 'init', '-q', str(repo)], check=True)
            for rebuild_sha, read_path, expected in (
                ('a', 'scripts/a.py', True), ('b', 'scripts/a.py', False),
                ('a', 'scripts/other.py', False)):
                def fake(_repo, _core, _selection, env, force):
                    if force:
                        # The rebuild keeps the narrowed key and only records reads.
                        self.assertEqual(env['FES_SOURCE_CLOSURE_AUDIT'], '1')
                        self.assertNotIn('FES_SOURCE_CLOSURE_BROAD', env)
                        self.assertNotIn('FES_SOURCE_CLOSURE_RECORD_ONLY', env)
                        self.assertNotEqual(env['FES_ARTIFACT_CACHE_ROOT'], os.environ.get('FES_ARTIFACT_CACHE_ROOT'))
                        self.assertTrue((Path(env['FES_ARTIFACT_CACHE_ROOT']) / AUDIT_PRIVATE_CACHE_MARKER).is_file())
                        Path(env['FES_SOURCE_READ_RECORD']).write_text(
                            json.dumps({'event':'read', 'path':read_path}) + '\n')
                    return package(sha=rebuild_sha if force else 'a', key='narrow')
                report = run(repo, Path(temp) / 'reports', [('fes.pong', 'build_fes_pong')],
                             resolver=fake, manifest={'build_fes_pong':['scripts/a.py']})
                self.assertEqual(report['pass'], expected)

    def test_resolver_result_survives_producer_stdout(self):
        # Producers inherit the resolver's stdout; only the result may reach it.
        from scripts.core_key_nightly import _resolve
        with tempfile.TemporaryDirectory() as temp:
            repo = Path(temp) / 'repo'; (repo / 'scripts').mkdir(parents=True)
            (repo / 'scripts/module_sources.py').write_text(
                'def materialize(repo, name, revision, destination):\n    return destination\n')
            (repo / 'scripts/recipes.py').write_text('def recipe_for(core):\n    return core\n')
            (repo / 'scripts/bundle.py').write_text(
                'import subprocess, sys\n'
                'def resolve_core_package(source, revision, selection, force=False, recipe=None):\n'
                '    print("python producer noise")\n'
                '    subprocess.run(["echo", "child producer noise"], check=True)\n'
                '    return {"directory": __import__("pathlib").Path(__file__).parent,\n'
                '            "inputs": {"core_rbf_sha256": "a" * 64, "manifest_sha256": "c" * 64,\n'
                '            "rom_map_sha256": "d" * 64, "selection": {"package_id": "e" * 64},\n'
                '            "source_selection": {"functional_inputs_sha256": "b" * 64}}}\n')
            manifest = MANIFEST % ('a' * 64, '1' * 40)
            (repo / 'scripts/manifest.toml').write_text(manifest)
            subprocess.run(['git', 'init', '-q', str(repo)], check=True)
            subprocess.run(['git', '-C', str(repo), '-c', 'user.name=t', '-c', 'user.email=t@t',
                            'commit', '-q', '--allow-empty', '-m', 'x'], check=True)
            env = dict(os.environ, PYTHONPATH=str(repo))
            self.assertEqual(_resolve(repo, 'fes.pong', Path(temp) / 'sel.toml', env, False),
                             {'sha256': 'a' * 64, 'key': 'b' * 64, 'toolchain_id': None, 'manifest_sha256': 'c' * 64,
                              'rom_map_sha256': 'd' * 64, 'package_id': 'e' * 64,
                              'manifest_functional_sha256': functional_manifest_sha256(manifest)})
