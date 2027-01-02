"""DE25 machine producers: the record, manifest and notice checks each machine's tests use.

The temporary Git tree and payload below exercise source and manifest
boundaries; they are deliberately unqualified and never stand in for a
compiled package. Each machine's own cases are tested beside that machine.
"""
import inspect
import json
from pathlib import Path
import shutil
import subprocess
import tempfile
import tomllib
import unittest

from boards.de25nano.package.core_package import read_package
from boards.de25nano.package.export_core_package import (
    build_identity, export_package, verify_record_source_at_revision)
from boards.de25nano.producers import build_machine_package as shared

ROOT = Path(__file__).resolve().parents[1]
REPOSITORY = 'https://github.com/fes-system/fes'
SHELL = {'fes.video.fixed-720p60', 'fes.keyboard.hid', 'fes.gamepad.ports', 'fes.audio.pcm-s16-stereo-48k',
         'fes.video.session-display', 'fes.fabric.video.display-plane', 'fes.fabric.de25-scanout',
         'fes.fabric.firmware-upload'}


class MachineProducerFixture(unittest.TestCase):
    """The real captured closure of cls.PRODUCERS, committed as a source module."""
    PRODUCERS = ()

    @classmethod
    def setUpClass(cls):
        cls.temp = tempfile.TemporaryDirectory(prefix='de25-machine-producer-test-')
        cls.addClassCleanup(cls.temp.cleanup)
        cls.root = Path(cls.temp.name) / 'sources/misteross'
        # The real captured closure of every machine, laid out as a source module.
        cls.captured = {}
        for producer in cls.PRODUCERS:
            spec = producer.MACHINE.selected_spec(ROOT, None)
            cls.captured[producer] = spec.board.capture(spec)
        data = {}
        for captured in cls.captured.values():
            data.update({Path(name).relative_to('sources/misteross').as_posix(): value
                         for name, value in captured.items()})
        for name in (*(p.RECIPE for p in cls.PRODUCERS), shared.SHARED, shared.ABI, 'boards/de25nano/build.py',
                     'boards/de25nano/producers/__init__.py', 'boards/de25nano/producers/build_menu_package.py',
                     'boards/de25nano/quartus.lock', 'boards/de25nano/package/core_package.py',
                     'boards/de25nano/package/export_core_package.py', *shared.REVIEW_INPUTS):
            data.setdefault(name, (ROOT / name).read_bytes())
        for root in shared.SOURCE_ROOTS:
            if not Path(root).suffix and not any(name.startswith(root + '/') for name in data):
                data[root + '/fixture.v'] = b'// source closure fixture\n'
        # The repository ignores bytecode caches; a record loads its builders from this tree.
        data['.gitignore'] = b'/build/\n__pycache__/\n'
        for name, value in data.items():
            path = cls.root / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(value)
        for command in (['git', 'init', '-q'], ['git', 'remote', 'add', 'origin', REPOSITORY], ['git', 'add', '.'],
                        ['git', '-c', 'user.name=Test', '-c', 'user.email=test@example.invalid',
                         'commit', '-qm', 'fixture']):
            subprocess.run(command, cwd=cls.root, check=True)
        cls.revision = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=cls.root, text=True).strip()
        cls.tools = {name: 'explicit fixture ' + name for name in ('quartus', 'qsys', 'ipgenerate', 'pfg')}
        cls.execution = {'toolchain': 'quartus', 'fixture': True}

    def record(self, producer, model, tools=None):
        return producer.create_build_record(self.root, REPOSITORY, self.revision,
                                            tools or self.tools, self.execution, self.captured[producer],
                                            model=model)


def check_record(test, producer, model, size, core_id, rom_id, *, guest_memory, machine_clock_hz):
    """A machine record binds its model, memory, clock and firmware delivery; tools don't move its identity."""
    record = test.record(producer, model)
    parameters = verify_record_source_at_revision(test.root, record)['parameters']
    test.assertEqual(parameters['threads'], 8)
    test.assertEqual(parameters['core_id'], core_id)
    test.assertEqual(parameters['rom_id'], rom_id)
    test.assertEqual((parameters['model'], parameters['firmware_bytes']), (model, size))
    test.assertEqual(parameters['firmware_delivery'], 'gp-firmware-upload-v1')
    test.assertEqual(parameters['guest_memory'], guest_memory)
    test.assertEqual(parameters['programming_profile'], 'de25-linux-computer-v1')
    test.assertEqual(parameters['machine_clock_hz'], machine_clock_hz)
    test.assertFalse(parameters['expansion_socket'])
    test.assertEqual(json.loads(record)['recipe'], producer.RECIPE)
    other = test.record(producer, model, dict(test.tools, quartus='changed actual compiler'))
    test.assertEqual(build_identity(record), build_identity(other))
    return build_identity(record)


def check_manifest(test, producer, model, size, core_id, rom_id, interfaces, optional, abi_minor):
    """The manifest is the runtime contract, and the firmware map patches nothing."""
    payload = test.root / 'core.rbf'
    payload.write_bytes(b'unqualified payload fixture')
    test.addCleanup(payload.unlink, missing_ok=True)
    record = test.record(producer, model)
    manifest = tomllib.loads(producer.manifest(record, payload, root=test.root).decode())
    test.assertEqual(manifest['format'], 2)
    test.assertEqual(manifest['core']['id'], core_id)
    test.assertEqual(manifest['target'], {'platform': 'de25_nano', 'device': shared.DEVICE,
                                          'programming_profile': 'de25-linux-computer-v1'})
    test.assertEqual(manifest['abi'], {'id': 'fes.computer', 'major': 1, 'minor': abi_minor})
    test.assertEqual({i['id'] for i in manifest['interfaces']}, SHELL | interfaces)
    test.assertEqual({i['id'] for i in manifest['interfaces'] if not i['required']}, optional)
    versions = {i['id']: (i['major'], i['minor']) for i in manifest['interfaces']}
    test.assertEqual(versions['fes.fabric.de25-scanout'], (1, 3))
    test.assertEqual(versions['fes.fabric.firmware-upload'], (1, 0))
    test.assertEqual(manifest['build']['id'], build_identity(record))
    test.assertEqual(producer.MACHINE.rom_id_for(model), rom_id)
    mapping = json.loads(producer.MACHINE.rom_map(record, payload))
    test.assertEqual(mapping, {'format': 1, 'device': shared.DEVICE,
                               'encoding': 'gp-firmware-upload-v1',
                               'base_sha256': manifest['payload']['sha256'], 'source_size': size})
    return manifest


def check_mono_audio(test, producer, model):
    spec = producer.MACHINE.spec(ROOT)
    top = spec.board.top_after(spec, model)
    test.assertIn('wire [15:0] standard_audio_sample;', top)
    test.assertIn('.left_sample(standard_audio_sample), .right_sample(standard_audio_sample),', top)
    test.assertNotIn('standard_audio_left', top)


def check_source_notice(test, producer, model, required_text):
    """A sealed package links its published sources and carries the producer's notices."""
    store = Path(tempfile.mkdtemp(prefix='de25-notices-store-'))

    def discard():
        subprocess.run(['chmod', '-R', 'u+w', str(store)], check=True)
        shutil.rmtree(store)

    test.addCleanup(discard)
    work = test.root / 'build/notices'
    work.mkdir(parents=True)
    test.addCleanup(shutil.rmtree, test.root / 'build', ignore_errors=True)
    payload = work / 'core.rbf'
    payload.write_bytes(b'unqualified payload fixture')
    record = test.record(producer, model)
    (work / 'build-inputs.json').write_bytes(record)
    mapping = work / 'rom-map.json'
    mapping.write_bytes(producer.MACHINE.rom_map(record, payload))
    directory = export_package(producer.manifest(record, payload, root=test.root), payload, store, rom_map=mapping,
                               rom_id=producer.MACHINE.rom_id_for(model), rom_role='firmware')
    for target in (directory, directory.with_suffix('.fcore')):
        package = read_package(target)
        test.assertEqual(package.fields['format'], 3)
        source = package.fields['source']
        test.assertEqual((source['license'], source['repository'], source['revision']),
                         ('GPL-3.0-or-later', REPOSITORY, test.revision))
        notice = source['notice']
        test.assertLessEqual(len(json.dumps(notice, ensure_ascii=False).encode('utf-8')) - 2,
                             shared.MAX_RUNTIME_NOTICE_BYTES)
        test.assertIn(f'{REPOSITORY}/tree/{test.revision}', notice)
        test.assertIn(f'{REPOSITORY}/archive/{test.revision}.tar.gz', notice)
        test.assertIn(f'{REPOSITORY}/blob/{test.revision}/LICENSE', notice)
        test.assertIn(f'{REPOSITORY}/blob/{test.revision}/sources/misteross/{producer.RECIPE}', notice)
        for _, path in (*producer.SOURCE_NOTICE.licences, *producer.SOURCE_NOTICE.provenance,
                        *producer.SOURCE_NOTICE.provenance_links):
            test.assertIn(f'{REPOSITORY}/blob/{test.revision}/sources/misteross/{path}', notice)
        for snippet in required_text:
            test.assertIn(snippet, notice)
    return record, payload


WINDOW_INTERFACES = {'fes.memory.hps-ddr', 'fes.fabric.de25-hps-window', 'fes.capture.de25-native'}


class MachineBuildTests(unittest.TestCase):
    def test_the_default_fitter_seed_is_one(self):
        self.assertEqual(inspect.signature(shared.Machine.build).parameters['seed'].default, 1)


if __name__ == '__main__':
    unittest.main()
