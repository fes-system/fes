"""DE25 Spectrum, Atari ST, C64, PC/XT and pc386 producer identity, manifest and firmware binding.

The temporary Git tree and payload below exercise source and manifest
boundaries; they are deliberately unqualified and never stand in for a
compiled package.
"""
import hashlib
import json
from pathlib import Path
import shutil
import subprocess
import tempfile
import tomllib
import unittest
from unittest import mock

from boards.de25nano.package.core_package import PackageError, encode_manifest, read_package, validate_rom_map
from boards.de25nano.package.export_core_package import (
    build_identity, export_package, verify_record_source_at_revision)
from boards.de25nano.producers import build_atari_st_package as atari_st
from boards.de25nano.producers import build_c64_package as c64
from boards.de25nano.producers import build_cdi_package as cdi
from boards.de25nano.producers import build_machine_package as shared
from boards.de25nano.producers import build_pcxt_package as pcxt
from boards.de25nano.producers import build_pc386_package as pc386
from boards.de25nano.producers import build_spectrum_package as spectrum

ROOT = Path(__file__).resolve().parents[1]
REPOSITORY = 'https://github.com/fes-system/fes'
SHELL = {'fes.video.fixed-720p60', 'fes.keyboard.hid', 'fes.gamepad.ports', 'fes.audio.pcm-s16-stereo-48k',
         'fes.video.session-display', 'fes.fabric.video.display-plane', 'fes.fabric.de25-scanout',
         'fes.fabric.firmware-upload'}
CASES = (
    (spectrum, 'spectrum', 163840, 'fes.spectrum', 'spectrum-firmware',
     {'fes.media.spectrum-tape', 'fes.media.spectrum-disk', 'fes.media.spectrum-disk-plus3',
      'fes.media.spectrum-disk-trdos', 'fes.media.spectrum-snapshot', 'fes.media.spectrum-snapshot-128',
      'fes.media.spectrum-snapshot-plus3', 'fes.persistence.words', 'fes.machine.model'}),
    (atari_st, '520st', 196608, 'fes.atari-st', 'atari-st-firmware', {'fes.mouse.relative', 'fes.media.atari-st-floppy',
                                 'fes.media.atari-st-floppy-write', 'fes.media.atari-st-floppy-geometry'}),
    (c64, 'pal', 36864, 'fes.c64', 'c64-firmware', {'fes.media.c64-disk'}),
    (pcxt, 'xt', 73728, 'fes.pcxt-dos', 'pcxt-firmware',
     {'fes.media.pcxt-floppy', 'fes.media.pcxt-floppy-write', 'fes.persistence.words', 'fes.pcxt.machine'}),
)
PRODUCERS = (spectrum, atari_st, c64, pcxt, pc386, cdi)
# The shared machine PLL's clock, or the machine's own; and the fes.computer
# minor its endpoint answers.
MACHINE_CLOCK = {spectrum: 52222222, atari_st: 52222222, c64: 52222222, pcxt: 100000000}
ABI_MINOR = {spectrum: 1, atari_st: 0, c64: 0, pcxt: 1}


class MachineProducerTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.temp = tempfile.TemporaryDirectory(prefix='de25-machine-producer-test-')
        cls.addClassCleanup(cls.temp.cleanup)
        cls.root = Path(cls.temp.name) / 'sources/misteross'
        # The real captured closure of both machines, laid out as a source module.
        cls.captured = {}
        for producer in PRODUCERS:
            spec = producer.MACHINE.selected_spec(ROOT, None)
            cls.captured[producer] = spec.board.capture(spec)
        data = {}
        for captured in cls.captured.values():
            data.update({Path(name).relative_to('sources/misteross').as_posix(): value
                         for name, value in captured.items()})
        for name in (spectrum.RECIPE, atari_st.RECIPE, c64.RECIPE, pcxt.RECIPE, pc386.RECIPE, cdi.RECIPE, shared.SHARED, shared.ABI, 'boards/de25nano/build.py',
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

    def test_record_binds_machine_model_memory_and_firmware_delivery(self):
        identities = set()
        for producer, model, size, core_id, rom_id, _ in CASES:
            with self.subTest(core=producer.MACHINE.core_id, model=model):
                record = self.record(producer, model)
                parameters = verify_record_source_at_revision(self.root, record)['parameters']
                self.assertEqual(parameters['threads'], 8)
                self.assertEqual(parameters['core_id'], core_id)
                self.assertEqual(parameters['rom_id'], rom_id)
                self.assertEqual((parameters['model'], parameters['firmware_bytes']), (model, size))
                self.assertEqual(parameters['firmware_delivery'], 'gp-firmware-upload-v1')
                self.assertEqual(parameters['guest_memory'],
                                 'hps-window' if producer in (spectrum, atari_st, c64, pcxt) else 'board-sdram')
                self.assertEqual(parameters['programming_profile'], 'de25-linux-computer-v1')
                self.assertEqual(parameters['machine_clock_hz'], MACHINE_CLOCK[producer])
                self.assertFalse(parameters['expansion_socket'])
                self.assertEqual(json.loads(record)['recipe'], producer.RECIPE)
                identities.add(build_identity(record))
                other = self.record(producer, model, dict(self.tools, quartus='changed actual compiler'))
                self.assertEqual(build_identity(record), build_identity(other))
        self.assertEqual(len(identities), len(CASES))
        with self.assertRaisesRegex(shared.BuildError, 'no model'):
            self.record(atari_st, '1040st')
        changed = dict(self.captured[spectrum])
        changed['sources/misteross/cores/fes-spectrum/rtl/spectrum_ula.sv'] = b'changed'
        with self.assertRaisesRegex(shared.BuildError, 'differs from canonical closure'):
            spectrum.create_build_record(self.root, REPOSITORY, self.revision,
                                         self.tools, self.execution, changed)

    def test_manifest_is_the_runtime_contract_and_the_map_patches_nothing(self):
        payload = self.root / 'core.rbf'
        payload.write_bytes(b'unqualified payload fixture')
        self.addCleanup(payload.unlink)
        for producer, model, size, core_id, rom_id, media in CASES:
            with self.subTest(core=producer.MACHINE.core_id, model=model):
                record = self.record(producer, model)
                manifest = tomllib.loads(producer.manifest(record, payload).decode())
                self.assertEqual(manifest['format'], 2)
                self.assertEqual(manifest['core']['id'], core_id)
                self.assertEqual(manifest['target'], {'platform': 'de25_nano', 'device': shared.DEVICE,
                                                      'programming_profile': 'de25-linux-computer-v1'})
                self.assertEqual(manifest['abi'], {'id': 'fes.computer', 'major': 1, 'minor': ABI_MINOR[producer]})
                window_ifaces = ({'fes.memory.hps-ddr', 'fes.fabric.de25-hps-window', 'fes.capture.de25-native'}
                                 if producer in (spectrum, atari_st, c64, pcxt) else set())
                self.assertEqual({i['id'] for i in manifest['interfaces']}, SHELL | media | window_ifaces)
                # Only a disk controller, declared beside its disk unit, and the
                # snapshot classes the cassette unit runs are optional.
                self.assertEqual({i['id'] for i in manifest['interfaces'] if not i['required']},
                                 (media & {'fes.media.spectrum-disk-plus3', 'fes.media.spectrum-disk-trdos',
                                           'fes.media.spectrum-snapshot', 'fes.media.spectrum-snapshot-128',
                                           'fes.media.spectrum-snapshot-plus3'}) |
                                 ({'fes.capture.de25-native'} if producer in (spectrum, atari_st, c64, pcxt) else set()))
                versions = {i['id']: (i['major'], i['minor']) for i in manifest['interfaces']}
                self.assertEqual(versions['fes.fabric.de25-scanout'], (1, 3))
                self.assertEqual(versions['fes.fabric.firmware-upload'], (1, 0))
                if producer is spectrum:
                    self.assertEqual(versions['fes.media.spectrum-tape'], (2, 0))
                self.assertEqual(manifest['build']['id'], build_identity(record))
                self.assertEqual(producer.MACHINE.rom_id_for(model), rom_id)
                mapping = json.loads(producer.MACHINE.rom_map(record, payload))
                self.assertEqual(mapping, {'format': 1, 'device': shared.DEVICE,
                                           'encoding': 'gp-firmware-upload-v1',
                                           'base_sha256': manifest['payload']['sha256'], 'source_size': size})

    def test_refuses_before_any_build(self):
        for producer in PRODUCERS:
            with mock.patch.object(producer.MACHINE, 'spec', side_effect=AssertionError('builder ran')):
                with self.assertRaisesRegex(shared.BuildError, 'requires --vendor-archive'):
                    producer.build(quartus_root='', vendor_archive=None)
                with self.assertRaisesRegex(shared.BuildError, 'compile-only cannot select'):
                    producer.build(quartus_root='', vendor_archive=Path('unopened.zip'), compile_only=True,
                                   package_output=Path('packages'))

    def test_export_seals_a_format3_upload_package_and_the_reader_rejects_other_rom_shapes(self):
        work = self.root / 'build/export'
        work.mkdir(parents=True)
        self.addCleanup(shutil.rmtree, self.root / 'build')
        store = Path(tempfile.mkdtemp(prefix='de25-machine-store-'))
        def discard():
            # A published package is sealed read-only.
            subprocess.run(['chmod', '-R', 'u+w', str(store)], check=True)
            shutil.rmtree(store)
        self.addCleanup(discard)
        record = self.record(atari_st, '520st')
        payload = work / 'core.rbf'
        payload.write_bytes(b'unqualified payload fixture')
        (work / 'build-inputs.json').write_bytes(record)
        manifest = atari_st.manifest(record, payload)
        mapping = work / 'rom-map.json'
        mapping.write_bytes(atari_st.MACHINE.rom_map(record, payload))
        directory = export_package(manifest, payload, store, rom_map=mapping,
                                   rom_id=atari_st.MACHINE.rom_id, rom_role='firmware')
        package = read_package(directory)
        self.assertEqual(package.fields['format'], 3)
        self.assertEqual(package.fields['rom'], {'id': 'atari-st-firmware', 'role': 'firmware', 'source_size': 196608,
            'file': 'rom-map.json', 'size': len(mapping.read_bytes()),
            'sha256': package.fields['rom']['sha256']})
        self.assertEqual(package.rom_map_bytes, mapping.read_bytes())
        self.assertEqual(package, read_package(directory.with_suffix('.fcore')))
        fields = package.fields
        good = json.loads(mapping.read_bytes())

        def refused(**changes):
            data = json.dumps({**good, **changes}, separators=(',', ':')).encode()
            bound = {**fields, 'rom': {**fields['rom'], 'size': len(data),
                                       'sha256': hashlib.sha256(data).hexdigest()}}
            with self.assertRaises(PackageError):
                validate_rom_map(data, bound)
        refused(encoding='m10k-1024x10-v1')
        refused(encoding='cpu-csr-v1')
        refused(blocks=[])
        refused(source_size=16384)
        refused(device='5CSEBA6U23I7')
        refused(base_sha256='0' * 64)
        # Without the upload interface, or as a cartridge, a DE25 ROM package is refused.
        for change in (lambda f: f['interfaces'].remove(next(
                           i for i in f['interfaces'] if i['id'] == 'fes.fabric.firmware-upload')),
                       lambda f: f['rom'].update(role='cartridge'),
                       lambda f: next(i for i in f['interfaces']
                                      if i['id'] == 'fes.fabric.firmware-upload').update(required=False)):
            bad = json.loads(json.dumps(fields))
            change(bad)
            with self.assertRaises(PackageError):
                encode_manifest(bad)

    def test_pc386_record_and_manifest_name_the_window_and_the_linked_firmware(self):
        from scripts import pc386_quartus as sealer
        tools = {**self.tools, 'yosys': 'explicit fixture yosys'}
        with self.assertRaisesRegex(shared.BuildError, 'controlled Quartus execution inputs'):
            self.record(pc386, '486sx')  # the record names the front end's Yosys
        record = self.record(pc386, '486sx', tools)
        parameters = verify_record_source_at_revision(self.root, record)['parameters']
        self.assertEqual(parameters['core_id'], 'fes.pc386')
        self.assertNotIn('rom_id', parameters)
        self.assertNotIn('firmware_delivery', parameters)
        self.assertEqual((parameters['f2sdram_master_profile'], parameters['guest_memory'],
                          parameters['window_contract']),
                         ('scanout+window', 'hps-window', 'fes.fabric.de25-hps-window 1.0'))
        self.assertEqual(parameters['f2sdram_data_width'], 128)
        # The 486SX's own machine clock (pc386/model_clocks.py): C0 = 26 on the 3,133.333 MHz VCO.
        self.assertEqual(parameters['machine_clock_hz'], 120512821)
        spec = pc386.MACHINE.spec(ROOT)
        self.assertEqual(json.loads(parameters['guest_rates'])['AUDIO_D'], 32640)
        self.assertEqual(json.loads(parameters['guest_rates']), spec.guest_rates())
        capture = json.loads(parameters['native_capture'])
        self.assertEqual(capture, {'NATIVE_CAPTURE': 1, 'CAPTURE_AUDIO_N': 117, 'CAPTURE_AUDIO_D': 293750})
        self.assertEqual(spec.model_clock('486sx')['clock'] * capture['CAPTURE_AUDIO_N'] /
                         capture['CAPTURE_AUDIO_D'], 48000)
        self.assertEqual(parameters['firmware_profile'], 'fes-at')
        self.assertEqual(json.loads(parameters['firmware']), tomllib.loads((ROOT / spec.FES_BIOS_LOCK).read_text()))
        self.assertIn(spec.FES_BIOS_LOCK, json.loads(record)['source_inputs'])
        self.assertIs(parameters['x87_present'], False)
        # The DE25 machine is the 486SX identity (pc386/build.py I486), set in the record.
        self.assertEqual((parameters['model'], parameters['i486']), ('486sx', 1))
        self.assertEqual(json.loads(record)['tools']['yosys'], 'explicit fixture yosys')
        # The reviewed signoff bases and the handshake sources they cite are in the record.
        from boards.de25nano.scanout import machine_findings
        table = machine_findings.bases()
        self.assertEqual(set(machine_findings.sources(json.loads(record), table)), {*table.SOURCES, table.TABLE})
        self.assertEqual(parameters['signoff_findings_review_policy'], machine_findings.POLICY)
        work = self.root / 'build/pc386'
        work.mkdir(parents=True)
        self.addCleanup(shutil.rmtree, self.root / 'build')
        payload = work / 'core.rbf'
        payload.write_bytes(b'unqualified payload fixture')
        (work / 'build-inputs.json').write_bytes(record)
        manifest = tomllib.loads(pc386.manifest(record, payload).decode())
        self.assertEqual(manifest['format'], 2)
        self.assertIn('FES AT BIOS and Super VGA BIOS', manifest['core']['description'])
        self.assertEqual(manifest['abi'], {'id': 'fes.computer', 'major': 1, 'minor': 1})
        versions = {i['id']: (i['major'], i['minor']) for i in manifest['interfaces']}
        self.assertIn('fes.media.pc-floppy', versions)
        shared_interfaces = set(sealer.INTERFACES)
        self.assertEqual(versions, {**{name: (1, 0) for name in shared_interfaces},
                                    'fes.fabric.de25-ata-paged': (1, 0),
                                    'fes.fabric.de25-hps-window': (1, 0), 'fes.fabric.de25-scanout': (1, 3),
                                    'fes.capture.pc386-native': (1, 0)})
        self.assertEqual([i['id'] for i in manifest['interfaces'] if not i['required']],
                         ['fes.capture.pc386-native'])
        # Format 2: no ROM map, and no ROM metadata.
        store = Path(tempfile.mkdtemp(prefix='de25-pc386-store-'))
        def discard():
            subprocess.run(['chmod', '-R', 'u+w', str(store)], check=True)
            shutil.rmtree(store)
        self.addCleanup(discard)
        package = read_package(export_package(pc386.manifest(record, payload), payload, store))
        self.assertEqual(package.fields['format'], 2)
        source = package.fields['source']
        self.assertEqual((source['license'], source['repository'], source['revision']),
                         ('GPL-3.0-only', REPOSITORY, self.revision))
        self.assertIn(f'{REPOSITORY}/tree/{self.revision}/sources/misteross/{pc386.FIRMWARE}',
                      source['notice'])
        self.assertIn(f'{REPOSITORY}/archive/{self.revision}.tar.gz', source['notice'])
        self.assertLessEqual(len(json.dumps(source['notice'], ensure_ascii=False).encode('utf-8')) - 2, 16384)
        for _, path in pc386.LICENCES:
            self.assertIn(f'{REPOSITORY}/blob/{self.revision}/sources/misteross/{path}', source['notice'])
        for _, path in pc386.INLINE_LICENCES:
            self.assertIn((self.root / path).read_text(), source['notice'])
        self.assertNotIn('rom', package.fields)
        self.assertIsNone(package.rom_map_bytes)

    def test_pc386_models_carry_their_own_machine_clocks(self):
        """Two pc386 models with different clocks, from one spec and one producer: each record, each
        board clock spec, PLL comment, parent digest and set of guest rates is its own model's."""
        import copy

        class TwoClocks(type(pc386.MACHINE)):
            # A second model at the 61.437908 MHz clock (C0 = 51), standing in for #2194's 486dx, with
            # the 486SX's IP and another parent digest: the record and clock spec are what this test
            # checks, not a fit.
            def spec(self, root):
                module = super().spec(root)
                module.MODELS = {**module.MODELS, 'clocktwin': None}
                module.CLOCKS.MODEL_CLOCKS = {**module.CLOCKS.MODEL_CLOCKS, 'clocktwin': {
                    **module.CLOCKS.MODEL_CLOCKS['486sx'], 'c0': 51, 'parent_sha256': 'f' * 64}}
                return module

        machine = copy.copy(pc386.MACHINE)
        machine.__class__ = TwoClocks
        machine.descriptions = {**pc386.MACHINE.descriptions, 'clocktwin': 'fixture'}
        tools = {**self.tools, 'yosys': 'explicit fixture yosys'}
        expected = {'486sx': (120512821, '120.512821', (13, 32640), '/26 '),
                    'clocktwin': (61437908, '61.437908', (1, 1280), '/51 ')}
        spec = machine.spec(ROOT)
        board = spec.board
        self.assertTrue(board.per_model_clocks(spec))
        identities = {}
        for model in ('clocktwin', '486sx', 'clocktwin'):
            with self.subTest(model=model):
                hz, mhz, audio, divider = expected[model]
                record = machine.create_build_record(self.root, REPOSITORY, self.revision, tools, self.execution,
                                                     self.captured[pc386], model=model)
                parameters = json.loads(record)['parameters']
                self.assertEqual((parameters['model'], parameters['machine_clock_hz']), (model, hz))
                rates = json.loads(parameters['guest_rates'])
                self.assertEqual((rates['AUDIO_N'], rates['AUDIO_D']), audio)
                self.assertEqual(spec.guest_rates(model), rates)
                self.assertEqual(board.clocks(spec, model)[0], hz)
                self.assertEqual(board.clocks(spec, model)[2]['gui_output_clock_frequency0'], mhz)
                self.assertIn(divider, board.top_after(spec, model))
                self.assertEqual(spec.model_clock(model)['parent_sha256'],
                                 spec.CLOCKS.MODEL_CLOCKS[model]['parent_sha256'])
                identities.setdefault(model, set()).add(build_identity(record))
        # One identity per model, and the two models' identities differ.
        self.assertEqual({model: len(ids) for model, ids in identities.items()}, {'486sx': 1, 'clocktwin': 1})
        self.assertNotEqual(identities['486sx'], identities['clocktwin'])
        # No model named is the first model; an unknown model has no clock.
        self.assertEqual(board.clocks(spec)[0], 120512821)
        with self.assertRaisesRegex(ValueError, 'no model'):
            spec.model_clock('486dx2')
        # A machine-wide clock spec beside model_clock is refused, not silently preferred.
        spec.MACHINE_HZ = 1
        with self.assertRaisesRegex(ValueError, 'both a per-model and a machine-wide'):
            board.clocks(spec)

    def test_pc386_486dx_record_names_its_cpu_x87_and_clock(self):
        """The 486DX record carries the selected model clock, i486DX CPU and 387."""
        tools = {**self.tools, 'yosys': 'explicit fixture yosys'}
        spec = pc386.MACHINE.spec(ROOT)
        clock = spec.model_clock('486dx')
        records = {model: json.loads(pc386.create_build_record(self.root, REPOSITORY, self.revision, tools, self.execution,
                                                               self.captured[pc386], model=model))['parameters']
                   for model in ('486sx', '486dx')}
        dx = records['486dx']
        self.assertTrue(dx['presenter_removed'])
        self.assertNotIn('loaded_rearm_cycles', dx)
        capture = json.loads(dx['native_capture'])
        self.assertEqual(capture, spec.capture_parameters('486dx'))
        self.assertEqual(capture['NATIVE_CAPTURE'], 1)
        self.assertEqual(clock['clock'] * capture['CAPTURE_AUDIO_N'] / capture['CAPTURE_AUDIO_D'], 48000)
        self.assertEqual((dx['model'], dx['machine_clock_hz'], dx['cpu'], dx['x87_present'], dx['i486']),
                         ('486dx', clock['hz'], 'fes_i486dx_cpu', True, 1))
        work = self.root / 'build/pc386-dx-manifest'
        work.mkdir(parents=True)
        self.addCleanup(shutil.rmtree, self.root / 'build', ignore_errors=True)
        payload = work / 'core.rbf'
        payload.write_bytes(b'unqualified payload fixture')
        self.assertEqual(records['486dx']['firmware_profile'], 'fes-at')
        dx_record = pc386.create_build_record(self.root, REPOSITORY, self.revision, tools, self.execution,
                                              self.captured[pc386], model='486dx')
        (work / 'build-inputs.json').write_bytes(dx_record)
        manifest = tomllib.loads(pc386.manifest(dx_record, payload).decode())
        self.assertEqual([i for i in manifest['interfaces'] if not i['required']],
                         [{'id': 'fes.capture.pc386-native', 'major': 1, 'minor': 0, 'required': False}])
        rates = json.loads(dx['guest_rates'])
        audio = clock['audio']
        self.assertEqual((rates['AUDIO_N'], rates['AUDIO_D']), (audio.numerator, audio.denominator))
        sx = records['486sx']
        self.assertEqual((sx['model'], sx['x87_present'], 'cpu' in sx), ('486sx', False, False))
        self.assertTrue(sx['minimal_scanout'])
        self.assertNotIn('fifo_reset_sharing', sx)
        self.assertTrue(dx['minimal_scanout'])
        self.assertNotIn('fifo_reset_sharing', dx)
        self.assertIn('sources/misteross/boards/de25nano/scanout/fes_de25_min_session_display.v',
                      pc386.MACHINE.spec(ROOT).board.capture(spec))
        self.assertIn('maximumPendingWriteTransactions 16',
                      (ROOT / 'boards/de25nano/pc386/fes_de25_pc386_standard_hw.tcl').read_text())
        for min_machine in (pcxt,):
            rec = json.loads(self.record(min_machine, next(iter(min_machine.MACHINE.descriptions))))['parameters']
            self.assertTrue(rec['minimal_scanout'])
            self.assertNotIn('fifo_reset_sharing', rec)

    def test_fitter_seed_reaches_the_record_and_the_qsf_and_seed_one_changes_nothing(self):
        """--seed: the record carries it and the QSF's one SEED assignment takes it. Seed 1, the
        default, leaves the record and the QSF byte-identical to a build that names no seed."""
        tools = {**self.tools, 'yosys': 'explicit fixture yosys'}
        record = lambda **kw: pc386.create_build_record(self.root, REPOSITORY, self.revision, tools, self.execution,
                                                       self.captured[pc386], model='486sx', **kw)
        unset, one, three = record(), record(seed=1), record(seed=3)
        self.assertEqual(unset, one)
        self.assertEqual(json.loads(unset)['parameters']['seed'], 1)
        self.assertEqual(json.loads(three)['parameters']['seed'], 3)
        self.assertNotEqual(build_identity(unset), build_identity(three))
        for bad in (0, -1, True, '2', 2 ** 31):
            with self.subTest(seed=bad), self.assertRaises(shared.BuildError):
                record(seed=bad)
        spec = pc386.MACHINE.spec(ROOT)
        qsf = 'set_global_assignment -name FAMILY "Agilex 5"\nset_global_assignment -name SEED 1\nx\n'
        self.assertIs(spec.board.seeded_qsf(qsf, 1), qsf)
        self.assertEqual(spec.board.seeded_qsf(qsf, 4), qsf.replace('SEED 1\n', 'SEED 4\n'))
        with self.assertRaises(ValueError):
            spec.board.seeded_qsf(qsf.replace('SEED 1', 'SEED 2'), 3)  # not the scanout's seed-1 line
        with self.assertRaises(ValueError):
            spec.board.seeded_qsf(qsf, 0)
        # The CLI default is seed 1.
        import inspect
        self.assertEqual(inspect.signature(shared.Machine.build).parameters['seed'].default, 1)

    def test_atari_st_and_c64_packages_carry_source_notices_and_provenance(self):
        store = Path(tempfile.mkdtemp(prefix='de25-notices-store-'))

        def discard():
            subprocess.run(['chmod', '-R', 'u+w', str(store)], check=True)
            shutil.rmtree(store)

        self.addCleanup(discard)
        work = self.root / 'build/notices'
        work.mkdir(parents=True)
        self.addCleanup(shutil.rmtree, self.root / 'build', ignore_errors=True)
        payload = work / 'core.rbf'
        payload.write_bytes(b'unqualified payload fixture')

        cases = (
            (atari_st, '520st', (
                'Hatari v2.5.0',
                'Copyright 2012 Paulo Simoes',
            )),
            (c64, 'pal', (
                'verilog-6502 (Arlet Ottens)',
                '(C) Arlet Ottens, <arlet@c-scape.nl>',
                'keep this message, and the copyright notice',
                'reSID-derived SID RTL',
                'VICE 3.10-derived CIA RTL',
            )),
        )
        records = {}
        for producer, model, required_text in cases:
            with self.subTest(core=producer.MACHINE.core_id):
                record = self.record(producer, model)
                records[producer] = record
                inputs = json.loads(record)['source_inputs']
                for path in producer.SOURCE_NOTICE.verified_paths():
                    self.assertIn(path, inputs)
                encoded = producer.manifest(record, payload, root=self.root)
                (work / 'build-inputs.json').write_bytes(record)
                mapping = work / f'{producer.MACHINE.core_id}.rom-map.json'
                mapping.write_bytes(producer.MACHINE.rom_map(record, payload))
                directory = export_package(
                    encoded, payload, store,
                    rom_map=mapping,
                    rom_id=producer.MACHINE.rom_id_for(model),
                    rom_role='firmware',
                )
                for target in (directory, directory.with_suffix('.fcore')):
                    package = read_package(target)
                    self.assertEqual(package.fields['format'], 3)
                    source = package.fields['source']
                    self.assertEqual(
                        (source['license'], source['repository'], source['revision']),
                        ('GPL-3.0-or-later', REPOSITORY, self.revision),
                    )
                    notice = source['notice']
                    self.assertLessEqual(
                        len(json.dumps(notice, ensure_ascii=False).encode('utf-8')) - 2,
                        shared.MAX_RUNTIME_NOTICE_BYTES,
                    )
                    self.assertIn(f'{REPOSITORY}/tree/{self.revision}', notice)
                    self.assertIn(f'{REPOSITORY}/archive/{self.revision}.tar.gz', notice)
                    self.assertIn(f'{REPOSITORY}/blob/{self.revision}/LICENSE', notice)
                    self.assertIn(f'{REPOSITORY}/blob/{self.revision}/sources/misteross/{producer.RECIPE}', notice)
                    for _, path in (
                        *producer.SOURCE_NOTICE.licences,
                        *producer.SOURCE_NOTICE.provenance,
                        *producer.SOURCE_NOTICE.provenance_links,
                    ):
                        self.assertIn(f'{REPOSITORY}/blob/{self.revision}/sources/misteross/{path}', notice)
                    for snippet in required_text:
                        self.assertIn(snippet, notice)

        # Sibling isolation: Atari ST and C64 provenance inputs do not leak into each other.
        st_inputs = json.loads(records[atari_st])['source_inputs']
        c64_inputs = json.loads(records[c64])['source_inputs']
        for path in atari_st.SOURCE_NOTICE.verified_paths():
            self.assertNotIn(path, c64_inputs)
        for path in c64.SOURCE_NOTICE.verified_paths():
            self.assertNotIn(path, st_inputs)
        for unaffected, model in ((spectrum, 'spectrum'), (pcxt, 'xt')):
            manifest = tomllib.loads(unaffected.manifest(self.record(unaffected, model), payload).decode())
            self.assertNotIn('source', manifest)

    def test_an_assembled_native_core_names_its_two_published_sources(self):
        """The commit that native_core.py makes of a family repository and fes is on no server."""
        repository, commit, fes_ref = 'https://github.com/fes-system/fes-example', 'a' * 40, 'b' * 40
        outer = self.root.parents[1] / shared.ASSEMBLY_RECORD
        self.assertFalse(outer.exists())
        self.addCleanup(outer.unlink, missing_ok=True)
        assembled = {'repository': repository, 'commit': commit, 'family': 'example',
                     'fes_ref': fes_ref, 'files': [c64.RECIPE]}
        outer.write_text(json.dumps(assembled))
        fields = json.loads(self.record(c64, 'pal'))
        with self.assertRaisesRegex(shared.BuildError, 'different repositories'):
            c64.MACHINE._source_table(fields, self.root)
        source = c64.MACHINE._source_table({**fields, 'repository': repository}, self.root)
        self.assertEqual((source['repository'], source['revision']), (repository, commit))
        notice = source['notice']
        for link in (f'{repository}/tree/{commit}', f'{repository}/archive/{commit}.tar.gz',
                     f'{REPOSITORY}/tree/{fes_ref}', f'{REPOSITORY}/archive/{fes_ref}.tar.gz',
                     f'{REPOSITORY}/blob/{fes_ref}/LICENSE', f'{repository}/blob/{commit}/{c64.RECIPE}',
                     f'commit {self.revision}.'):
            self.assertIn(link, notice)
        self.assertNotIn(f'/{self.revision}', notice)
        for _, path in (*c64.SOURCE_NOTICE.licences, *c64.SOURCE_NOTICE.provenance_links):
            self.assertIn(f'{REPOSITORY}/blob/{fes_ref}/sources/misteross/{path}', notice)
        # The build record has the HTTPS form of an SSH origin. The assembled commit's message has
        # the origin as given, so the command that makes it again must too.
        ssh = 'git@github.com:fes-system/fes-example.git'
        outer.write_text(json.dumps({**assembled, 'repository': ssh}))
        source = c64.MACHINE._source_table({**fields, 'repository': f'{repository}.git'}, self.root)
        self.assertEqual(source['repository'], repository)
        self.assertEqual(source['notice'], notice.replace(f'--repo {repository} ', f'--repo {ssh} '))

    def test_source_notice_rejects_tampered_input_and_oversized_notice(self):
        import copy

        work = self.root / 'build/notices-errors'
        work.mkdir(parents=True)
        self.addCleanup(shutil.rmtree, self.root / 'build', ignore_errors=True)
        payload = work / 'core.rbf'
        payload.write_bytes(b'unqualified payload fixture')
        record = self.record(atari_st, '520st')

        with tempfile.TemporaryDirectory(prefix='de25-notice-tamper-') as temp:
            tampered = Path(temp) / 'sources/misteross'
            shutil.copytree(self.root, tampered, dirs_exist_ok=True)
            licence_path = tampered / 'cores/fes-atari-st/data/GPL-2.0.txt'
            licence_path.write_text(licence_path.read_text() + '\n# tampered\n')
            with self.assertRaisesRegex(shared.BuildError, 'differs from the build record'):
                atari_st.manifest(record, payload, root=tampered)
            with self.assertRaisesRegex(shared.BuildError, 'differs from the build record'):
                atari_st.MACHINE._build_manifest(record, payload, tampered)

        # Subclasses with a 2-arg manifest override (like Pc386Machine) must keep working in Machine.build().
        pc386_record = self.record(pc386, '486sx', {**self.tools, 'yosys': 'explicit fixture yosys'})
        pc386_manifest = tomllib.loads(pc386.MACHINE._build_manifest(pc386_record, payload, self.root).decode())
        self.assertEqual(pc386_manifest['source']['license'], 'GPL-3.0-only')

        oversized = copy.copy(atari_st.MACHINE)
        oversized.source_notice = shared.SourceNotice(
            license='GPL-3.0-or-later',
            summary=('Oversized test notice',),
            inline_notices=('\\' * (shared.MAX_RUNTIME_NOTICE_BYTES // 2 + 1),),
        )
        with self.assertRaisesRegex(shared.BuildError, 'exceeds the runtime limit'):
            oversized.manifest(record, payload, root=self.root)

    def test_record_excludes_sibling_machine_producers_and_unrelated_generated_files(self):
        """Each machine record binds its own recipe and shared helpers, not sibling producers or test fixtures."""
        extras = {
            'cores/fes-common/generated/computer-exchanges-1.1.json': (ROOT / 'cores/fes-common/generated/computer-exchanges-1.1.json').read_bytes(),
            'cores/fes-common/generated/fes_pcxt_isa.vh': (ROOT / 'cores/fes-common/generated/fes_pcxt_isa.vh').read_bytes(),
        }
        with tempfile.TemporaryDirectory(prefix='de25-machine-isolation-') as temp:
            isolated = Path(temp) / "sources/misteross"
            shutil.copytree(self.root, isolated, dirs_exist_ok=True)
            for name, content in extras.items():
                path = isolated / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_bytes(content)
            subprocess.run(['git', 'add', *extras], cwd=isolated, check=True)
            subprocess.run(['git', '-c', 'user.name=Test', '-c', 'user.email=test@example.invalid',
                            'commit', '-qm', 'add unrelated generated files'], cwd=isolated, check=True)
            revision = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=isolated, text=True).strip()
            all_recipes = {p.RECIPE for p in PRODUCERS}
            for producer in PRODUCERS:
                model = next(iter(producer.MACHINE.descriptions))
                tools = {**self.tools, 'yosys': 'explicit fixture yosys'} if hasattr(producer.MACHINE.spec(ROOT), 'authenticate_front_end') else self.tools
                with self.subTest(recipe=producer.RECIPE):
                    record = producer.create_build_record(isolated, REPOSITORY, revision, tools, self.execution,
                                                          self.captured[producer], model=model)
                    inputs = verify_record_source_at_revision(isolated, record)['source_inputs']
                    for required in (producer.RECIPE, shared.SHARED,
                                     'boards/de25nano/producers/build_menu_package.py',
                                     'boards/de25nano/producers/__init__.py'):
                        self.assertIn(required, inputs)
                    for sibling in all_recipes - {producer.RECIPE}:
                        self.assertNotIn(sibling, inputs)
                    self.assertNotIn('cores/fes-common/generated/computer-exchanges-1.1.json', inputs)
                    if producer is not pcxt:
                        self.assertNotIn('cores/fes-common/generated/fes_pcxt_isa.vh', inputs)

    def test_pc386_and_pcp5_wire_stereo_audio_and_pc386_uses_fes_bios_descriptions(self):
        from boards.de25nano.producers import build_pcp5_package as pcp5
        pc386_spec = pc386.MACHINE.spec(ROOT)
        pcp5_spec = pcp5.MACHINE.spec(ROOT)
        self.assertTrue(pc386_spec.STEREO_AUDIO)
        self.assertTrue(pcp5_spec.STEREO_AUDIO)
        for stereo_spec, model in ((pc386_spec, '486sx'), (pc386_spec, '486dx'), (pcp5_spec, 'pcp5')):
            top = stereo_spec.board.top_after(stereo_spec, model)
            self.assertIn('wire [15:0] standard_audio_left, standard_audio_right;', top)
            self.assertIn('.left_sample(standard_audio_left), .right_sample(standard_audio_right),', top)
            self.assertIn('.fes_scanout_audio_left(standard_audio_left), .fes_scanout_audio_right(standard_audio_right),', top)
            self.assertNotIn('standard_audio_sample', top)
        for mono_producer, model in ((spectrum, 'spectrum'), (pcxt, 'xt')):
            mono_spec = mono_producer.MACHINE.spec(ROOT)
            top = mono_spec.board.top_after(mono_spec, model)
            self.assertIn('wire [15:0] standard_audio_sample;', top)
            self.assertIn('.left_sample(standard_audio_sample), .right_sample(standard_audio_sample),', top)
            self.assertNotIn('standard_audio_left', top)
        tcl = (ROOT / 'boards/de25nano/pc386/fes_de25_pc386_standard_hw.tcl').read_text()
        self.assertIn('add_interface_port audio audio_left left Output 16', tcl)
        self.assertIn('add_interface_port audio audio_right right Output 16', tcl)
        self.assertNotIn('audio_sample', tcl)
        for model, description in pc386.MACHINE.descriptions.items():
            with self.subTest(model=model):
                self.assertIn('the FES AT BIOS and Super VGA BIOS', description)
                self.assertNotIn('Bochs BIOS', description)
                self.assertNotIn('LGPL VGABios', description)

    def test_cdi_declares_exactly_what_its_mailbox_reports(self):
        payload = self.root / 'core.rbf'
        payload.write_bytes(b'unqualified payload fixture')
        self.addCleanup(payload.unlink)
        record = self.record(cdi, 'cdi490')
        parameters = verify_record_source_at_revision(self.root, record)['parameters']
        self.assertEqual((parameters['core_id'], parameters['rom_id'], parameters['model']),
                         ('fes.cdi', 'cdi-firmware', 'cdi490'))
        self.assertEqual((parameters['firmware_delivery'], parameters['firmware_bytes']),
                         ('gp-firmware-upload-v1', 655360))
        self.assertEqual(parameters['guest_memory'], 'hps-window')
        self.assertEqual(parameters['machine_clock_hz'], 30000000)
        manifest = tomllib.loads(cdi.manifest(record, payload).decode())
        self.assertEqual(manifest['abi'], {'id': 'fes.computer', 'major': 1, 'minor': 1})
        interfaces = {i['id']: i for i in manifest['interfaces']}
        self.assertEqual(set(interfaces), {
            'fes.video.fixed-720p60', 'fes.keyboard.hid', 'fes.audio.pcm-s16-stereo-48k', 'fes.video.session-display',
            'fes.fabric.video.display-plane', 'fes.fabric.de25-scanout', 'fes.fabric.firmware-upload',
            'fes.memory.hps-ddr', 'fes.media.atapi-cd', 'fes.fabric.de25-hps-window', 'fes.capture.de25-native'})
        self.assertEqual({name for name, i in interfaces.items() if not i['required']}, {'fes.capture.de25-native'})
        # The runtime admits the package only if its required capability
        # interfaces are exactly the mailbox's: the words the DE25 sim reads.
        masks = {}
        for line in (ROOT / shared.ABI).read_text().splitlines():
            parts = line.split()
            if len(parts) == 3 and parts[1].startswith('FES_COMPUTER_INTERFACE_') and \
                    parts[1].endswith('_CAPABILITY_MASK'):
                name = parts[1][len('FES_COMPUTER_INTERFACE_'):-len('_CAPABILITY_MASK')]
                masks[name] = int(parts[2].split("'h")[1], 16)
        word = 0
        for name, interface in interfaces.items():
            key = name.removeprefix('fes.').replace('.', '_').replace('-', '_').upper()
            if interface['required'] and key in masks:
                word |= masks[key]
        self.assertEqual((word & 0xffff, word >> 16), (0x300b, 0x0200))


if __name__ == '__main__':
    unittest.main()
