"""Verify remaining DE25 and DE10 .fcore producers emit compliant [source] tables."""
import hashlib
import json
from pathlib import Path
import tempfile
import tomllib
import unittest
from unittest.mock import patch

from boards.de25nano.producers import (
    build_appcore_bench_package as de25_appcore_bench,
    build_core_pilot_package as de25_core_pilot,
    build_dreamcast_hybrid_package as de25_dreamcast_hybrid,
    build_machine_package as shared,
    build_menu_package as de25_menu,
    build_pcp5_package as de25_pcp5,
    build_pcxt_package as de25_pcxt,
    build_ramtest_package as de25_ramtest,
)
from scripts import (
    build_fes_menu_package as de10_menu,
    build_fes_pong as de10_pong,
    build_fes_ramtest as de10_ramtest,
    build_fes_ramtest_quartus as de10_ramtest_quartus,
)

ROOT = Path(__file__).resolve().parents[1]
REPO = 'https://github.com/fes-system/fes'
REV = 'a' * 40
RECIPE_SHA = 'b' * 64


def _escaped_len(notice: str) -> int:
    return len(json.dumps(notice, ensure_ascii=False).encode('utf-8')) - 2


def _record_for(producer, model, *, extra_paths=()):
    source_inputs = {}
    for path in extra_paths:
        source_inputs[path] = hashlib.sha256((ROOT / path).read_bytes()).hexdigest()
    parameters = {
        'core_id': producer.MACHINE.core_id_for(model),
        'model': model,
        'programming_profile': producer.MACHINE.programming_profile,
        'guest_memory': producer.MACHINE.guest_memory,
    }
    if producer is de25_pcxt:
        parameters['firmware_delivery'] = 'upload-v1'
        parameters['firmware_bytes'] = 73728
    return json.dumps({
        'format': 2,
        'repository': REPO,
        'revision': REV,
        'recipe': producer.RECIPE,
        'recipe_sha256': RECIPE_SHA,
        'tools': {'quartus': '26.3.0 sha256:' + 'c' * 64},
        'source_inputs': source_inputs,
        'parameters': parameters,
    }).encode('utf-8')


class ProducerSourceNoticesTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(prefix='fes-producer-notices-')
        self.addCleanup(tmp.cleanup)
        self.work = Path(tmp.name)
        self.payload = self.work / 'core.rbf'
        self.payload.write_bytes(b'synthetic-payload')

    def _assert_source_ok(self, manifest_bytes: bytes, *, license_id: str, recipe: str, snippets=()):
        fields = tomllib.loads(manifest_bytes.decode('utf-8'))
        source = fields['source']
        self.assertEqual(source['license'], license_id)
        self.assertEqual(source['repository'], REPO)
        self.assertEqual(source['revision'], REV)
        notice = source['notice']
        self.assertNotIn('DeanoC/fes', notice)
        self.assertIn(f'{REPO}/tree/{REV}', notice)
        self.assertIn(f'{REPO}/archive/{REV}.tar.gz', notice)
        self.assertIn(f'{REPO}/blob/{REV}/sources/misteross/{recipe}', notice)
        self.assertLessEqual(_escaped_len(notice), shared.MAX_RUNTIME_NOTICE_BYTES)
        for snippet in snippets:
            self.assertIn(snippet, notice)

    def test_de25_machine_producers_emit_valid_source_tables(self):
        cases = (
            (de25_pcxt, 'xt', 'GPL-3.0-only', ('MCL86', 'KF8253', 'KF8259', 'KF8255')),
            (de25_pcp5, 'pcp5', 'GPL-3.0-only', ('opl2_fpga', 'KF8253', 'KF8259')),
            (de25_ramtest, 'sdram', 'GPL-2.0-or-later', ('image/licenses/fes.ramtest/COPYING',)),
            (de25_core_pilot, 'default', 'GPL-2.0-or-later', ('image/licenses/fes.ramtest/COPYING',)),
            (de25_appcore_bench, 'default', 'GPL-3.0-or-later', ('image/licenses/fes.ramtest/COPYING',)),
            (de25_dreamcast_hybrid, 'default', 'GPL-3.0-or-later', ('image/licenses/fes.ramtest/COPYING',)),
        )
        for producer, model, license_id, snippets in cases:
            with self.subTest(producer=producer.RECIPE):
                record = _record_for(producer, model, extra_paths=producer.SOURCE_NOTICE.verified_paths())
                with patch.object(shared, 'build_identity', return_value='0' * 32):
                    encoded = producer.manifest(record, self.payload, root=ROOT)
                self._assert_source_ok(encoded, license_id=license_id, recipe=producer.RECIPE, snippets=snippets)

    def test_de25_menu_emits_valid_source_table(self):
        record = json.dumps({
            'repository': REPO,
            'revision': REV,
            'recipe_sha256': RECIPE_SHA,
            'tools': {'quartus': '26.3.0'},
        }).encode('utf-8')
        self._assert_source_ok(
            de25_menu.manifest(record, self.payload),
            license_id='GPL-2.0-or-later',
            recipe=de25_menu.RECIPE,
            snippets=('image/licenses/fes.ramtest/COPYING',),
        )

    def test_de10_producers_emit_valid_source_tables(self):
        menu_root = self.work / 'menu-root'
        (menu_root / de10_menu.OUTPUT).mkdir(parents=True)
        (menu_root / de10_menu.OUTPUT / 'core.rbf').write_bytes(b'synthetic-payload')
        record = json.dumps({
            'recipe_sha256': RECIPE_SHA,
            'tools': {'yosys': 'synthetic'},
        }).encode('utf-8')
        self._assert_source_ok(
            de10_menu.create_manifest(menu_root, REPO, REV, record),
            license_id='GPL-2.0-or-later',
            recipe=de10_menu.RECIPE,
            snippets=('image/licenses/fes.ramtest/COPYING',),
        )
        evidence = {'rbf': {'size': self.payload.stat().st_size, 'sha256': hashlib.sha256(self.payload.read_bytes()).hexdigest()}}
        self._assert_source_ok(
            de10_pong._manifest(record, evidence, REPO, REV, {'yosys': 'synthetic'}),
            license_id='GPL-2.0-or-later',
            recipe='scripts/build_fes_pong.py',
            snippets=('image/licenses/fes.ramtest/COPYING',),
        )
        self._assert_source_ok(
            de10_ramtest.manifest(record, evidence, REPO, REV, {'yosys': 'synthetic'}),
            license_id='GPL-2.0-or-later',
            recipe=de10_ramtest.RECIPE,
            snippets=('image/licenses/fes.ramtest/COPYING',),
        )
        archive = self.work / 'ramtest-quartus.fcore'
        lock = type('Lock', (), {'release': '17.0.2'})()
        with patch.object(de10_ramtest_quartus.subprocess, 'check_output', return_value=REV + '\n'), \
                patch.object(de10_ramtest_quartus, 'read_package') as read_pkg:
            read_pkg.return_value = type('Pkg', (), {'fields': {'build': {'id': de10_ramtest_quartus.BUILD_ID}}})()
            de10_ramtest_quartus.write_package(ROOT, self.payload, archive, lock)
        import tarfile
        with tarfile.open(archive) as tf:
            manifest_bytes = tf.extractfile('manifest.toml').read()
        self._assert_source_ok(
            manifest_bytes,
            license_id='GPL-2.0-or-later',
            recipe='scripts/build_fes_ramtest_quartus.py',
            snippets=('image/licenses/fes.ramtest/COPYING',),
        )


if __name__ == '__main__':
    unittest.main()
