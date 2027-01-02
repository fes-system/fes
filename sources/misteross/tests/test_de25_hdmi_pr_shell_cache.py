"""Build-cache tests for the DE25 persistent HDMI+PR shell producer.

These drive the real build() with the Quartus steps (project preparation,
persona staging, compiles, PFG and HPS packaging) replaced by a fake that
counts what it compiles. No Quartus runs.
"""
from __future__ import annotations

import contextlib
import hashlib
import json
import os
import shutil
from pathlib import Path
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest import mock

MISTEROSS = Path(__file__).resolve().parents[1]
if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))

from boards.de25nano.producers import build_hdmi_pr_shell_package as producer  # noqa: E402
from boards.de25nano.producers import hdmi_pr_shell_personas as registry  # noqa: E402
from scripts.fes_build_common import BuildError  # noqa: E402

_REAL_CONTROLLED_ENV = producer.common.controlled_environment

PERSONAS = ('idle', 'pong', 'demo')
SHELL = producer.SHELL_DIR
POF_HASH = 'a' * 64
STATIC_FILE = f'{SHELL}/personas_realcore.v'
PONG_FILE = 'cores/pong/rtl/pong_game.sv'
PONG_WRAPPER = f'{SHELL}/persona_pong_wrapper.v'
DEMO_FILE = 'cores/fes-demo/rtl/demo_machine.sv'
# Inputs the fake compile folds into each persona's RBF bytes.
FAKE_OWNERS = {
    'persona_idle_b2': (),
    'persona_pong_b2': (PONG_FILE, PONG_WRAPPER),
    'persona_demo_b2': (DEMO_FILE,),
    'persona_tool_a_b2': (),
    'persona_tool_b_b2': (),
}


def demo_personas():
    """Patches that add a family's personas: one plain, two staged with a locked toolchain."""
    modules = {pid: SimpleNamespace(
        PERSONA_ID=pid, SHELL_FILES=(), TOOLCHAIN_CACHE=pid != 'demo',
        SPEC={'hardware_id': 0xc00300f0 + n, 'core_id': 'fes.' + pid.replace('_', '-'),
              'revision': f'persona_{pid}_b2', 'entity': 'hdmi_pr_realcore_slot_' + pid},
        source_roots=lambda: {DEMO_FILE}, stage_sources=lambda project, output: '')
        for n, pid in enumerate(('demo', 'tool_a', 'tool_b'))}
    return [
        mock.patch.dict(registry._MODULES, modules),
        mock.patch.dict(registry._MODULE_PATHS, {
            pid: f'boards/de25nano/demo/hdmi_pr_persona/persona_{pid}.py' for pid in modules}),
        mock.patch.dict(producer.PERSONAS, {pid: module.SPEC for pid, module in modules.items()}),
        mock.patch.object(producer, 'PERSONA_ORDER', (*producer.PERSONA_ORDER, *modules)),
        mock.patch.object(producer, 'TOOLCHAIN_CACHE_PERSONAS', frozenset(('tool_a', 'tool_b'))),
    ]


def _digest(text: str) -> str:
    return hashlib.sha256(text.encode()).hexdigest()


class FakeState:
    def __init__(self):
        self.inputs = {
            producer.RECIPE: _digest('recipe'),
            producer.ABI: _digest('abi'),
            producer.QUARTUS_LOCK: _digest('quartus.lock'),
            producer.VENDOR_LOCK: _digest('vendor.lock'),
            STATIC_FILE: _digest('static-rtl'),
            f'{SHELL}/pr_audio_mux.v': _digest('audio-mux'),
            PONG_FILE: _digest('pong-v1'),
            PONG_WRAPPER: _digest('pong-wrapper-v1'),
            DEMO_FILE: _digest('demo-v1'),
            'scripts/build_demo_firmware.py': _digest('demo-fw-tool'),
        }
        self.identities = {k: 'Version 26.3.0 sha256:' + 'b' * 64 for k in ('quartus', 'qsys', 'ipgenerate', 'pfg')}
        # Constant across shell changes on purpose: persona entries must still
        # miss when only the static shell identity moves.
        self.qdb_bytes = b'fake-root-b2-qdb'
        self.slot0_pmsf_bytes = b'fake-pr-base-slot0-pmsf'
        self.static_msf_bytes = b'fake-pr-base-static-msf'
        self.fail_rev = None

    def record(self, personas=PERSONAS) -> bytes:
        params = {name: 'value-' + name for name in producer.STATIC_PARAMETERS}
        params.update(personas=','.join(personas), execution_sha256='9' * 64)
        return (json.dumps({
            'format': 1,
            'source_inputs': dict(sorted(self.inputs.items())),
            'tools': self.identities,
            'parameters': params,
        }, sort_keys=True, separators=(',', ':')) + '\n').encode()


class FakeHps:
    def linux_configuration_artifacts(self, work, quartus_sh, sof, *, hps_initialization):
        (Path(work) / 'linux-boot.core.rbf').write_bytes(b'shell-core:' + Path(sof).read_bytes())


class FakeExplore:
    def __init__(self, state: FakeState):
        self.state = state
        self.compiled: list[str] = []
        self.staged: list[str] = []
        self.staged_env: dict[str, dict[str, str]] = {}
        self.prepared = 0

    def resolve_quartus(self, _path):
        return {'quartus_sh': Path('/fake/quartus_sh'), 'quartus_pfg': Path('/fake/quartus_pfg')}

    def load(self, _path, _name):
        return FakeHps()

    def prepare_minimal_hdmi_pr_project(self, output, _vendor, _tools, **_kw):
        self.prepared += 1
        project = Path(output) / 'project'
        (project / 'software/u-boot/spl').mkdir(parents=True)
        (project / 'output_files').mkdir()
        (project / 'golden_top.qsf').write_text('# fake qsf\n')
        (project / 'software/u-boot/spl/u-boot-spl-dtb.hex').write_text(':00000001FF\n')
        return project, {}

    def _stage(self, pid):
        def stage(project, _output):
            self.staged.append(pid)
            self.staged_env[pid] = dict(os.environ)
            return f'# staged {pid}\n'
        return stage

    def __getattr__(self, name):
        if name.startswith('stage_') and name.endswith('_sources'):
            return self._stage(name[len('stage_'):-len('_sources')])
        raise AttributeError(name)

    def split_qsf(self, _text):
        return '', '', ''

    def region_qsf(self, _placement, _routing):
        return ''

    def compile_and_analyze_rev(self, _tools, project, _output, rev, *, is_base, base_pof, log_prefix):
        self.compiled.append(rev)
        out = Path(project) / 'output_files'
        row = {
            'status': 'pass',
            'sta_rows': 120,
            'sta_worst_slack': 0.125 if rev != self.state.fail_rev else -0.5,
            'sta_negative_rows': [] if rev != self.state.fail_rev else [{'slack': '-0.500'}],
            'critical_warnings': 0,
            'rbfs': {},
        }
        if is_base:
            (Path(project) / 'root_b2.qdb').write_bytes(self.state.qdb_bytes)
            static = producer.static_shell_for_record(MISTEROSS, self.state.record())
            (out / 'pr_base_b2.slot0.pmsf').write_bytes(self.state.slot0_pmsf_bytes)
            (out / 'pr_base_b2.static.msf').write_bytes(self.state.static_msf_bytes)
            (out / 'pr_base_b2.sof').write_bytes(b'sof:' + producer._canonical_json(static))
            row['pfg'] = {'sof': {'region_id': producer.EXPECTED_REGION_ID, 'hash': POF_HASH, 'device': producer.DEVICE}}
            return row
        if not (Path(project) / f'{rev}.qsf').is_file():
            raise AssertionError(f'{rev} compiled without its QSF')
        for _, rel in producer.STATIC_BASE_OUTPUTS:
            base_file = Path(project) / rel
            if not base_file.is_file() or not base_file.read_bytes():
                raise AssertionError(f'{rev} missing required PR assembler baseline {rel}')
        qdb = (Path(project) / 'root_b2.qdb').read_bytes()
        owned = {path: self.state.inputs[path] for path in FAKE_OWNERS[rev]}
        (out / f'{rev}.slot0.rbf').write_bytes(
            f'{rev}:{hashlib.sha256(qdb).hexdigest()}:{json.dumps(owned, sort_keys=True)}'.encode())
        row['root_partition_reused'] = True
        row['pfg'] = {'slot0_rbf': {'integrity': 'OK', 'device': producer.DEVICE,
                                    'region_id': base_pof['region_id'], 'hash': base_pof['hash']}}
        return row

    def inspect_pfg(self, _tools, target, _cwd, _prefix, *, check_integrity):
        return {'file': Path(target).name, 'integrity': 'OK', 'device': producer.DEVICE,
                'region_id': producer.EXPECTED_REGION_ID, 'hash': POF_HASH}


class HdmiPrShellCacheTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix='hdmi-pr-cache-test-')
        self.addCleanup(self.temp.cleanup)
        self.work = Path(self.temp.name)
        self.cache_dir = self.work / 'cache'
        self.state = FakeState()
        self.runs = 0
        self.explore = None

        def fake_record(root, repository, revision, identities, execution, *, personas, placement, routing):
            return self.state.record(personas)

        patches = [
            mock.patch.object(producer, '_require_clean_source',
                              lambda root, pinned_inputs=None: ('https://example.invalid/fes.git', '1' * 40)),
            mock.patch.object(producer, 'create_build_record', fake_record),
            mock.patch.object(producer, '_load_explore', lambda root: self.explore),
            mock.patch.object(producer, 'quartus_lease', lambda *a, **k: contextlib.nullcontext()),
            mock.patch.object(producer.common, 'scanout', lambda root: object()),
            mock.patch.object(producer.common, 'authenticate_tools',
                              lambda builder, root: ({'quartus': Path('/fake/bin/quartus')}, self.state.identities)),
            mock.patch.object(producer.common, 'execution_environment', lambda home, paths, license_file=None: {}),
            mock.patch.object(producer.common, 'execution_inputs',
                              lambda paths, env: {'toolchain': 'quartus', 'installations': {'/': 'a' * 64}}),
            mock.patch.object(producer.common, 'controlled_environment', lambda env: contextlib.nullcontext()),
        ]
        for patch in (*patches, *demo_personas()):
            patch.start()
            self.addCleanup(patch.stop)

    def run_build(self, *, use_cache=True, personas=PERSONAS, toolchain_cache_root=None):
        self.runs += 1
        self.explore = FakeExplore(self.state)
        bundle = producer.build(
            MISTEROSS, quartus_root='/fake', vendor_archive=self.work / 'vendor.zip',
            output=self.work / f'out-{self.runs}', package_output=self.work / f'bundle-{self.runs}',
            personas=personas, toolchain_cache_root=toolchain_cache_root,
            cache_dir=self.cache_dir, use_cache=use_cache,
        )
        summary = json.loads((self.work / f'out-{self.runs}' / 'build-summary.json').read_text())
        producer.verify_bundle(bundle)
        return bundle, summary, self.explore

    @staticmethod
    def files(bundle: Path) -> dict[str, bytes]:
        return {p.name: p.read_bytes() for p in sorted(bundle.iterdir())}

    def cache_files(self) -> dict[str, bytes]:
        return {str(p.relative_to(self.cache_dir)): p.read_bytes()
                for p in sorted(self.cache_dir.rglob('*')) if p.is_file()}

    def replace_entry(self, kind: str, key: str, mutate) -> None:
        path = self.cache_dir / kind / f'{key}.json'
        doc = json.loads(path.read_text())
        mutate(doc)
        tmp = path.with_suffix('.tmp')
        tmp.write_text(json.dumps(doc))
        os.replace(tmp, path)

    def corrupt_blob(self, digest: str) -> None:
        path = self.cache_dir / 'blobs' / digest
        os.chmod(path, 0o644)
        path.write_bytes(b'X' + path.read_bytes()[1:])

    ALL_REVS = ['pr_base_b2', 'persona_idle_b2', 'persona_pong_b2', 'persona_demo_b2']

    def test_unchanged_rebuild_compiles_nothing_and_matches_a_fresh_build(self):
        fresh, fresh_summary, explore = self.run_build(use_cache=False)
        self.assertEqual(explore.compiled, self.ALL_REVS)
        self.assertFalse(fresh_summary['cache']['enabled'])
        self.assertFalse(self.cache_dir.exists())

        first, summary, explore = self.run_build()
        self.assertEqual(explore.compiled, self.ALL_REVS)
        self.assertEqual(summary['compiled_revisions'], self.ALL_REVS)
        self.assertEqual(summary['cache']['static']['source'], 'compiled')

        again, summary, explore = self.run_build()
        self.assertEqual(explore.compiled, [])
        self.assertEqual(explore.prepared, 0)
        self.assertEqual(explore.staged, [])
        self.assertEqual(summary['compiled_revisions'], [])
        self.assertEqual(summary['cache']['static']['source'], 'cache')
        self.assertEqual({pid: e['source'] for pid, e in summary['cache']['personas'].items()},
                         {pid: 'cache' for pid in PERSONAS})
        self.assertEqual(summary['root_qdb_sha256'], fresh_summary['root_qdb_sha256'])
        # Same inputs: the cached bundle equals the fresh one byte for byte,
        # timing sign-off evidence included.
        self.assertEqual(self.files(again), self.files(fresh))
        self.assertEqual(self.files(first), self.files(fresh))

    def test_bypass_compiles_everything_and_leaves_the_cache_alone(self):
        self.run_build()
        before = self.cache_files()
        bundle, summary, explore = self.run_build(use_cache=False)
        self.assertEqual(explore.compiled, self.ALL_REVS)
        self.assertFalse(summary['cache']['enabled'])
        self.assertEqual(summary['cache']['static']['source'], 'compiled')
        self.assertEqual(self.cache_files(), before)

    def test_persona_only_change_rebuilds_only_that_persona(self):
        first, first_summary, _ = self.run_build()
        self.state.inputs[PONG_FILE] = _digest('pong-v2')
        bundle, summary, explore = self.run_build()
        self.assertEqual(explore.compiled, ['persona_pong_b2'])
        self.assertEqual(explore.staged, ['pong'])
        self.assertEqual(summary['cache']['static']['source'], 'cache')
        self.assertEqual(summary['cache']['personas']['pong']['source'], 'compiled')
        self.assertEqual(summary['cache']['personas']['idle']['source'], 'cache')
        self.assertEqual(summary['cache']['personas']['demo']['source'], 'cache')
        self.assertEqual(summary['control_build_id'], first_summary['control_build_id'])
        self.assertNotEqual(summary['build_id'], first_summary['build_id'])
        old, new = self.files(first), self.files(bundle)
        self.assertNotEqual(new['persona_pong.rbf'], old['persona_pong.rbf'])
        for name in ('shell.core.rbf', 'persona_idle.rbf', 'persona_demo.rbf'):
            self.assertEqual(new[name], old[name], name)

        # The persona-only wrapper is a persona input too.
        self.state.inputs[PONG_WRAPPER] = _digest('pong-wrapper-v2')
        _, _, explore = self.run_build()
        self.assertEqual(explore.compiled, ['persona_pong_b2'])

        # The mixed bundle equals a fresh build of the same inputs.
        mixed = self.files(self.run_build()[0])
        fresh = self.files(self.run_build(use_cache=False)[0])
        self.assertEqual(mixed, fresh)

    def test_shell_change_invalidates_static_snapshot_and_every_persona(self):
        _, first_summary, _ = self.run_build()
        self.state.inputs[STATIC_FILE] = _digest('static-rtl-v2')
        _, summary, explore = self.run_build()
        self.assertEqual(explore.compiled, self.ALL_REVS)
        self.assertNotEqual(summary['control_build_id'], first_summary['control_build_id'])
        # The fake root_b2.qdb bytes did not move, so the persona keys only
        # moved because they bind the static key.
        self.assertEqual(summary['root_qdb_sha256'], first_summary['root_qdb_sha256'])
        self.assertEqual(summary['cache']['static']['source'], 'compiled')
        for pid in PERSONAS:
            self.assertEqual(summary['cache']['personas'][pid]['source'], 'compiled')
            self.assertNotEqual(summary['cache']['personas'][pid]['key'],
                                first_summary['cache']['personas'][pid]['key'])

        # A tool identity change is a shell change too.
        self.state.identities = dict(self.state.identities, quartus='Version 26.4.0 sha256:' + 'c' * 64)
        _, _, explore = self.run_build()
        self.assertEqual(explore.compiled, self.ALL_REVS)

    def test_persona_entry_against_another_root_qdb_is_rejected(self):
        _, summary, _ = self.run_build()
        key = summary['cache']['personas']['demo']['key']
        other_root = 'f' * 64

        def other_root_qdb(doc):
            doc['material']['root_qdb_sha256'] = other_root
        self.replace_entry('persona', key, other_root_qdb)
        bundle, summary, explore = self.run_build()
        self.assertEqual(explore.compiled, ['persona_demo_b2'])
        self.assertIn('root_qdb_sha256', summary['cache']['personas']['demo']['rejected'])
        self.assertEqual(summary['cache']['personas']['demo']['source'], 'compiled')
        manifest = producer.verify_bundle(bundle)
        for entry in manifest['personas']:
            self.assertEqual(entry['selection']['root_qdb_sha256'], summary['root_qdb_sha256'])

        # A lookup under another root is a different key and never finds it.
        cache = producer.BuildCache(self.cache_dir)
        material = json.loads((self.cache_dir / 'persona' / f'{key}.json').read_text())['material']
        moved = dict(material, root_qdb_sha256=other_root)
        self.assertIsNone(producer.load_persona_entry(
            cache, producer.persona_cache_key(moved), moved, (producer.EXPECTED_REGION_ID, POF_HASH)))

    def test_corrupt_cached_persona_rbf_is_rejected_and_repaired(self):
        _, summary, _ = self.run_build()
        self.corrupt_blob(summary['parts_sha256']['persona_pong.rbf'])
        bundle, again, explore = self.run_build()
        self.assertEqual(explore.compiled, ['persona_pong_b2'])
        self.assertIn('corrupt', again['cache']['personas']['pong']['rejected'])
        self.assertEqual(again['parts_sha256'], summary['parts_sha256'])
        _, _, explore = self.run_build()
        self.assertEqual(explore.compiled, [])

    def test_corrupt_static_blobs_are_rejected(self):
        _, summary, _ = self.run_build()
        self.corrupt_blob(summary['parts_sha256']['shell.core.rbf'])
        _, again, explore = self.run_build()
        self.assertIn('corrupt', again['cache']['static']['rejected'])
        # The rebuilt root_b2.qdb has the same bytes and static key, so the
        # personas compiled against it are still reused.
        self.assertEqual(explore.compiled, ['pr_base_b2'])

        self.corrupt_blob(summary['root_qdb_sha256'])
        _, again, explore = self.run_build()
        self.assertIn('corrupt', again['cache']['static']['rejected'])
        self.assertEqual(explore.compiled, ['pr_base_b2'])

        static_doc = json.loads(
            (self.cache_dir / 'static' / f"{again['cache']['static']['key']}.json").read_text()
        )
        for field, _ in producer.STATIC_BASE_OUTPUTS:
            with self.subTest(field=field):
                self.corrupt_blob(static_doc[field]['sha256'])
                _, again, explore = self.run_build()
                self.assertIn('corrupt', again['cache']['static']['rejected'])
                self.assertEqual(explore.compiled, ['pr_base_b2'])

        _, _, explore = self.run_build()
        self.assertEqual(explore.compiled, [])

    def test_incremental_persona_addition_reuses_static_with_base_assembler_files(self):
        self.run_build(personas=('idle', 'pong'))
        bundle, summary, explore = self.run_build(personas=('idle', 'pong', 'demo'))
        self.assertEqual(explore.compiled, ['persona_demo_b2'])
        self.assertEqual(explore.staged, ['demo'])
        self.assertEqual(summary['cache']['static']['source'], 'cache')
        self.assertEqual(summary['cache']['personas']['idle']['source'], 'cache')
        self.assertEqual(summary['cache']['personas']['pong']['source'], 'cache')
        self.assertEqual(summary['cache']['personas']['demo']['source'], 'compiled')
        fresh = self.run_build(use_cache=False, personas=('idle', 'pong', 'demo'))[0]
        self.assertEqual(self.files(bundle), self.files(fresh))

    def test_cached_evidence_must_still_pass_sign_off(self):
        _, summary, _ = self.run_build()

        def negative_slack(doc):
            doc['row']['sta_worst_slack'] = -0.01
        self.replace_entry('persona', summary['cache']['personas']['idle']['key'], negative_slack)

        def bad_integrity(doc):
            doc['shell_pfg']['integrity'] = 'FAILED'
        self.replace_entry('static', summary['cache']['static']['key'], bad_integrity)
        _, again, explore = self.run_build()
        self.assertIn('sign-off', again['cache']['personas']['idle']['rejected'])
        self.assertIn('integrity', again['cache']['static']['rejected'])
        self.assertEqual(explore.compiled, ['pr_base_b2', 'persona_idle_b2'])

    def test_failed_build_caches_nothing(self):
        self.state.fail_rev = 'persona_demo_b2'
        self.explore = FakeExplore(self.state)
        with self.assertRaisesRegex(BuildError, 'persona_demo_b2 failed STA'):
            producer.build(MISTEROSS, quartus_root='/fake', vendor_archive=self.work / 'vendor.zip',
                           output=self.work / 'failed', package_output=self.work / 'failed-bundle',
                           personas=PERSONAS, cache_dir=self.cache_dir)
        self.assertEqual([p for p in self.cache_dir.rglob('*') if p.is_file()], [])

    def test_cache_dir_must_stay_outside_source_tree_and_toolchain_cache(self):
        top = Path(subprocess.check_output(['git', 'rev-parse', '--show-toplevel'],
                                           cwd=MISTEROSS, text=True).strip())
        with self.assertRaisesRegex(BuildError, 'outside the source tree'):
            producer.resolve_cache_dir(MISTEROSS, top / 'build/hdmi-cache')
        toolchain = self.work / 'toolchains'
        for clash in (toolchain, toolchain / 'hdmi', self.work):
            with self.subTest(cache=clash), self.assertRaisesRegex(BuildError, 'toolchain-cache-root'):
                producer.resolve_cache_dir(MISTEROSS, clash, toolchain_cache_root=toolchain)
        with mock.patch.dict(os.environ, {producer.CACHE_ENV: str(self.work / 'from-env')}):
            self.assertEqual(producer.resolve_cache_dir(MISTEROSS), (self.work / 'from-env').resolve())
            self.assertEqual(producer.resolve_cache_dir(MISTEROSS, self.work / 'flag'), (self.work / 'flag').resolve())
        with mock.patch.dict(os.environ, {'XDG_CACHE_HOME': str(self.work / 'xdg')}):
            os.environ.pop(producer.CACHE_ENV, None)
            self.assertEqual(producer.resolve_cache_dir(MISTEROSS),
                             (self.work / 'xdg/fes/de25-hdmi-pr-shell').resolve())

    def test_tool_a_only_build_forwards_toolchain_cache_root(self):
        toolchain = self.work / 'toolchains'
        toolchain.mkdir()
        execution_env_seen = {}

        def record_execution_inputs(paths, env):
            execution_env_seen.update(env)
            return {'toolchain': 'quartus', 'installations': {'/': 'a' * 64}}

        clean_outer = dict(os.environ)
        clean_outer.pop('FES_TOOLCHAIN_CACHE_ROOT', None)
        with mock.patch.dict(os.environ, clean_outer, clear=True), \
                mock.patch.object(producer.common, 'controlled_environment', _REAL_CONTROLLED_ENV), \
                mock.patch.object(producer.common, 'execution_inputs', record_execution_inputs):
            _, _, explore = self.run_build(personas=('idle', 'tool_a'), toolchain_cache_root=toolchain)
            self.assertEqual(explore.staged, ['tool_a'])
            self.assertEqual(
                explore.staged_env['tool_a'].get('FES_TOOLCHAIN_CACHE_ROOT'),
                str(toolchain.resolve()),
            )
            self.assertNotIn('FES_TOOLCHAIN_CACHE_ROOT', execution_env_seen)

            _, _, pong_explore = self.run_build(personas=('idle', 'pong'), toolchain_cache_root=None)
            self.assertEqual(pong_explore.staged, ['pong'])
            self.assertNotIn('FES_TOOLCHAIN_CACHE_ROOT', pong_explore.staged_env['pong'])

    def test_toolchain_cache_is_required_by_each_persona_that_names_it(self):
        missing = self.work / 'missing-toolchains'
        not_a_dir = self.work / 'toolchain-file'
        not_a_dir.write_text('not a directory\n')
        cases = (
            (('idle', 'tool_a'), r'tool_a persona requires --toolchain-cache-root or FES_TOOLCHAIN_CACHE_ROOT'),
            (('idle', 'tool_b'), r'tool_b persona requires --toolchain-cache-root or FES_TOOLCHAIN_CACHE_ROOT'),
            (('idle', 'tool_a', 'tool_b'),
             r'tool_a, tool_b personas require --toolchain-cache-root or FES_TOOLCHAIN_CACHE_ROOT'),
        )
        for personas, expected in cases:
            for bad_root in (None, missing, not_a_dir):
                with self.subTest(personas=personas, toolchain_cache_root=bad_root):
                    self.runs += 1
                    self.explore = FakeExplore(self.state)
                    with self.assertRaisesRegex(BuildError, expected):
                        producer.build(
                            MISTEROSS, quartus_root='/fake', vendor_archive=self.work / 'vendor.zip',
                            output=self.work / f'bad-{self.runs}', package_output=self.work / f'bad-bundle-{self.runs}',
                            personas=personas, toolchain_cache_root=bad_root, cache_dir=self.cache_dir,
                        )


class PersonaInputAttributionTests(unittest.TestCase):
    def test_every_persona_has_roots_and_a_staging_function(self):
        import importlib.util

        staging_path = MISTEROSS / 'boards/de25nano/link-proof/hdmi-shell-explore/persona_staging.py'
        spec = importlib.util.spec_from_file_location('test_de25_persona_staging', staging_path)
        staging = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(staging)

        for pid in producer.PERSONAS:
            if pid == 'idle':
                self.assertEqual(producer.persona_source_roots(pid), set())
                continue
            with self.subTest(persona=pid):
                mod_path = registry._MODULE_PATHS[pid]
                self.assertTrue((MISTEROSS / mod_path).is_file(), f'missing {mod_path}')
                self.assertEqual(Path(mod_path).name, f'persona_{pid}.py')
                stage_fn = getattr(staging, f'stage_{pid}_sources')
                self.assertTrue(callable(stage_fn))
                roots = producer.persona_source_roots(pid)
                self.assertTrue(roots)
                self.assertIn(mod_path, roots)
                self.assertIn('boards/de25nano/producers/hdmi_pr_personas/_common.py', roots)
        unclassified = dict(producer.PERSONAS, c99={'hardware_id': 0, 'core_id': 'fes.c99',
                                                    'revision': 'persona_c99_b2', 'entity': 'x'})
        with mock.patch.object(registry, 'PERSONAS', unclassified), \
                self.assertRaisesRegex(BuildError, 'no declared source roots: c99'):
            producer.persona_source_roots('c99')

    def test_persona_addition_preserves_real_static_and_existing_persona_keys(self):
        # A separate git repository exercises the same tracked-file closure as a
        # clean build, including new per-persona modules discovered automatically.
        with tempfile.TemporaryDirectory() as tmp:
            repo = Path(tmp)
            root = repo / 'sources/misteross'
            shutil.copytree(MISTEROSS, root, ignore=shutil.ignore_patterns('__pycache__', '*.pyc'))
            (repo / 'config').mkdir()
            shutil.copyfile(MISTEROSS.parents[1] / 'config/core-recipes.toml', repo / 'config/core-recipes.toml')
            subprocess.run(['git', 'init', '-q', str(repo)], check=True)
            subprocess.run(['git', 'add', '-f', 'sources/misteross'], cwd=repo, check=True)
            script = """
import json
from pathlib import Path
from boards.de25nano.producers import build_hdmi_pr_shell_package as p
root = Path.cwd()
ids = {k: 'Version 26.3.0 sha256:' + 'b' * 64 for k in ('quartus', 'qsys', 'ipgenerate', 'pfg')}
record = p.create_build_record(root, 'https://github.com/fes-system/fes.git', '1' * 40, ids, {'version': 2, 'toolchain': 'quartus'})
static = p.static_shell_for_record(root, record)
static_key = p.static_cache_key(static, {'quartus': 'fixed'})
inputs = json.loads(record)['source_inputs']
owned = {pid: p.persona_source_inputs(root, inputs, static, pid) for pid in p.PERSONA_ORDER}
assert set(inputs) == set(static['source_inputs']).union(*owned.values())
persona_keys = {
    pid: p.persona_cache_key(p.persona_cache_material(static_key, 'a' * 64, pid, owned[pid]))
    for pid in p.PERSONA_ORDER
}
print(json.dumps({
    'static': static,
    'control_build_id': p.control_build_id_for(static),
    'static_key': static_key,
    'inputs': inputs,
    'owned': owned,
    'persona_keys': persona_keys,
    'personas': list(p.PERSONA_ORDER),
}, sort_keys=True))
"""
            def record():
                return json.loads(subprocess.check_output([sys.executable, '-B', '-c', script], cwd=root, text=True))

            before = record()
            # Adding a new persona drops only new files (no edits to registry/staging/other personas).
            (root / 'boards/de25nano/producers/hdmi_pr_personas/persona_dummy.py').write_text(
                "from pathlib import Path\n"
                "PERSONA_ID = 'dummy'\n"
                "SPEC = {'hardware_id': 0xc00300ff, 'core_id': 'fes.dummy', 'revision': 'persona_dummy_b2', 'entity': 'dummy'}\n"
                "SHELL_FILES = ('persona_dummy_wrapper.v',)\n"
                "def source_roots():\n    return {'cores/dummy/rtl'}\n"
                "def stage_sources(project: Path, output: Path) -> str:\n    return ''\n"
            )
            for name in ('boards/de25nano/hdmi_pr_shell/persona_dummy_wrapper.v', 'cores/dummy/rtl/dummy.v'):
                path = root / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text('// dummy persona\n')
            subprocess.run(['git', 'add', '-f', 'sources/misteross'], cwd=repo, check=True)
            after = record()
            self.assertEqual(before['static'], after['static'])
            self.assertEqual(before['control_build_id'], after['control_build_id'])
            self.assertEqual(before['static_key'], after['static_key'])
            self.assertNotEqual(before['inputs'], after['inputs'])
            self.assertIn(f'{SHELL}/persona_dummy_wrapper.v', after['inputs'])
            self.assertIn('dummy', after['personas'])
            for pid in before['personas']:
                self.assertEqual(after['owned'][pid], before['owned'][pid], pid)
                self.assertEqual(after['persona_keys'][pid], before['persona_keys'][pid], pid)

            # Editing the new persona invalidates only its own cache key.
            dummy_mod = root / 'boards/de25nano/producers/hdmi_pr_personas/persona_dummy.py'
            dummy_mod.write_text(dummy_mod.read_text() + '# dummy edit\n')
            subprocess.run(['git', 'add', '-f', 'sources/misteross'], cwd=repo, check=True)
            edited = record()
            self.assertEqual(edited['static_key'], after['static_key'])
            self.assertNotEqual(edited['persona_keys']['dummy'], after['persona_keys']['dummy'])
            for pid in before['personas']:
                self.assertEqual(edited['persona_keys'][pid], before['persona_keys'][pid], pid)

            # Editing a static RTL file still invalidates static + all personas.
            rtl = root / STATIC_FILE
            rtl.write_text(rtl.read_text() + '\n// static change\n')
            changed = record()
            self.assertNotEqual(after['static'], changed['static'])
            self.assertNotEqual(after['control_build_id'], changed['control_build_id'])
            self.assertNotEqual(after['static_key'], changed['static_key'])
            for pid in after['personas']:
                self.assertNotEqual(after['persona_keys'][pid], changed['persona_keys'][pid], pid)

    def test_every_record_input_is_static_or_owned_by_a_persona(self):
        identities = {k: 'Version 26.3.0 sha256:' + 'b' * 64 for k in ('quartus', 'qsys', 'ipgenerate', 'pfg')}
        rev = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=MISTEROSS, text=True).strip()
        record = producer.create_build_record(MISTEROSS, 'https://github.com/fes-system/fes.git', rev,
                                              identities, {'version': 2, 'toolchain': 'quartus'})
        inputs = json.loads(record)['source_inputs']
        static = producer.static_shell_for_record(MISTEROSS, record)
        owned = {pid: producer.persona_source_inputs(MISTEROSS, inputs, static, pid)
                 for pid in producer.PERSONA_ORDER}
        attributed = set(static['source_inputs']).union(*owned.values())
        self.assertEqual(sorted(set(inputs) - attributed), [])
        for group, files in producer.PERSONA_SHELL_FILES.items():
            owners = set(group.split('+'))
            for name in files:
                for pid in owners:
                    self.assertIn(f'{SHELL}/{name}', owned[pid])
                for other in set(owned) - owners:
                    self.assertNotIn(f'{SHELL}/{name}', owned[other])
        for pid in owned.keys() - {'idle', 'pong'}:
            self.assertNotIn(PONG_FILE, owned[pid])
        self.assertIn(PONG_FILE, owned['pong'])
        for digests in owned.values():
            self.assertFalse(set(digests) & set(static['source_inputs']))

    def test_toolchain_cache_personas_matches_persona_modules(self):
        observed = set()
        for mod in registry.iter_persona_modules():
            source = (MISTEROSS / registry._MODULE_PATHS[mod.PERSONA_ID]).read_text(encoding='utf-8')
            if 'FES_TOOLCHAIN_CACHE_ROOT' in source:
                observed.add(mod.PERSONA_ID)
        self.assertEqual(observed, set(producer.TOOLCHAIN_CACHE_PERSONAS))
        self.assertLessEqual(producer.TOOLCHAIN_CACHE_PERSONAS, set(producer.PERSONAS))


if __name__ == '__main__':
    unittest.main()
