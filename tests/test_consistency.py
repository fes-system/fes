import importlib.util
from pathlib import Path
import tempfile
import unittest
import os
import shutil
import subprocess
import sys
from unittest.mock import patch

SCRIPT = Path(__file__).resolve().parents[1] / 'scripts/consistency.py'
sys.path.insert(0, str(SCRIPT.parent))
REPORT = b'core_source megadrive_mister\nrepository https://example.org/core\ncommit abc\nrbf_path releases/core.rbf\nrbf_sha256 def\nrbf_size 123\nproject MegaDrive.qpf\n'


class ConsistencyTest(unittest.TestCase):
    def setUp(self):
        self.assertTrue(SCRIPT.exists(), 'consistency checker is not implemented')
        spec = importlib.util.spec_from_file_location('consistency', SCRIPT)
        self.module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(self.module)
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.sources = {name: self.root / name for name in ('FogCast', 'libmister-runtime', 'misteross', 'mister-packages')}
        for path in self.sources.values():
            path.mkdir()
        self.sources['FES'] = self.root
        # The fixture trees hold no runtime or FogCast sources; the table
        # checks have their own test below.
        self.module.TABLE_CHECKS = ()
        for _, _, component, destination in self.module.GENERATED:
            path = self.sources[component] / destination
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(b'generated\n')
        for source, component, destination in self.module.COPIED_TREES:
            canonical = self.sources['mister-packages'] / source
            if not canonical.exists():
                canonical.mkdir(parents=True)
                (canonical / 'fixture').write_bytes(f'{source}\n'.encode())
        for source, component, destination in self.module.COPIED_FILES:
            canonical = self.sources['mister-packages'] / source
            if not canonical.exists():
                canonical.parent.mkdir(parents=True, exist_ok=True)
                canonical.write_bytes(f'{source}\n'.encode())
            copied = self.sources[component] / destination
            copied.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(canonical, copied)
        # Populate canonical single-file fixtures before copying a tree that
        # also contains those files (persistence is shared both ways).
        for source, component, destination in self.module.COPIED_TREES:
            shutil.copytree(self.sources['mister-packages'] / source,
                            self.sources[component] / destination,
                            dirs_exist_ok=True)
        for owner, source, component, destination in self.module.COMPONENT_FIXTURES:
            canonical = self.sources[owner] / source
            canonical.parent.mkdir(parents=True, exist_ok=True)
            canonical.write_bytes(f'{source}\n'.encode())
            copied = self.sources[component] / destination
            copied.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(canonical, copied)
        self.core = self.sources['misteross'] / 'cores.lock'
        self.core.write_text('[core.megadrive]\nrepo="https://example.org/core"\ncommit="abc"\nrbf_path="releases/core.rbf"\nrbf_sha256="def"\nrbf_size=123\nproject="MegaDrive.qpf"\n')
        self.core.write_text(self.core.read_text() + self.core.read_text().replace('[core.megadrive]', '[core.snes]').replace('MegaDrive.qpf', 'SNES.qpf') + self.core.read_text().replace('[core.megadrive]', '[core.nes]').replace('MegaDrive.qpf', 'NES.qpf'))
        self.fog = self.root / 'image/build/native-inputs.toml'
        self.fog.parent.mkdir(parents=True)
        self.fog.write_text('[megadrive_rbf]\nrepository="https://example.org/core"\ncommit="abc"\npath="releases/core.rbf"\nsha256="def"\nsize=123\n')
        self.calls = []
        def run(packages, command, source):
            self.calls.append((command, source))
            if command == 'report':
                for core, project in (('nes', 'NES.qpf'), ('snes', 'SNES.qpf')):
                    if f'/{core}_mister.yaml' in source:
                        return REPORT.replace(b'megadrive_mister', f'{core}_mister'.encode()).replace(b'MegaDrive.qpf', project.encode())
                return REPORT
            return b'generated\n'
        self.mock = patch.object(self.module, '_run', side_effect=run)
        self.mock.start()
        self.addCleanup(self.mock.stop)

    def test_fogcast_core_bundle_fixture_uses_public_package_path(self):
        self.assertIn(
            ('testdata/core-bundle-v2', 'FogCast', 'corepackage/testdata/core-bundle-v2'),
            self.module.COPIED_TREES)
        self.assertNotIn(
            ('testdata/core-bundle-v2', 'FogCast', 'internal/corepackage/testdata/core-bundle-v2'),
            self.module.COPIED_TREES)

    def test_selected_sources_and_validation_coverage(self):
        self.assertEqual(self.module.check(self.root, self.sources), {
            'generated_files': len(self.module.GENERATED), 'source_pin_copies': 0, 'fixture_copies': 48})
        self.assertIn(
            ('testdata/core-bundle-v5', 'misteross', 'tests/fixtures/core-bundle-v5'),
            self.module.COPIED_TREES)
        self.assertIn(
            ('emit-go', 'packages/abi/fes_computer.yaml', 'FogCast',
             'corepackage/internal/generated/fes_computer.go'), self.module.GENERATED)
        self.assertEqual({source for command, source in self.calls if command == 'validate'}, {
            'packages/fabric/fes_fabric_embedded_c64_scope.yaml',
            'packages/fabric/fes_fabric_embedded_mac.yaml',
            'packages/fabric/fes_fabric_embedded_bridges.yaml',
            'packages/fabric/fes_fabric_embedded_sd.yaml',
            'packages/fabric/fes_fabric_embedded_tape.yaml',
            'packages/fabric/fes_fabric_embedded_rom.yaml',
            'packages/fabric/fes_fabric_firmware_upload.yaml',
            'packages/fabric/fes_fabric_embedded_usb.yaml',
            'packages/fabric/fes_fabric_embedded_control.yaml',
            'packages/fabric/fes_fabric_embedded_computer.yaml',
            'packages/fabric/fes_fabric_de25_hps_mailbox.yaml',
            'packages/fabric/fes_fabric_de25_computer.yaml',
            'packages/fabric/fes_fabric_de25_ddr_probe.yaml',
            'packages/fabric/fes_fabric_de25_scanout.yaml', 'packages/fabric/fes_fabric_de25_hps_window.yaml',
            'packages/fabric/fes_fabric_de25_ata_paged.yaml',
            'packages/fabric/fes_fabric_de25_model3_loader.yaml',
            'packages/fabric/fes_fabric_de25_nds_loader.yaml',
            'packages/fabric/fes_fabric_pc386_atapi_cd.yaml',
            'packages/fabric/fes_fabric_de25_save_memory.yaml',
            'packages/fabric/fes_fabric_pc386_mpu401.yaml',
            'packages/fabric/fes_fabric_pc386_net.yaml',
            'packages/fabric/fes_fabric_pc386_serial.yaml',
            'packages/fabric/fes_fabric_de25_computer.yaml',
            'packages/fabric/fes_fabric_de25_ramtest.yaml',
            'packages/fabric/fes_fabric_de25_pr_control.yaml',
            'packages/fabric/fes_fabric_video_native_pixels.yaml',
            'packages/fabric/fes_fabric_video_raster_rgb888.yaml',
            'packages/fabric/fes_fabric_atari_st_bus.yaml',
            'packages/fabric/fes_fabric_pcxt_isa.yaml',
            'packages/fabric/fes_fabric_video_display_plane.yaml',
            'packages/platform/de10_nano.yaml',
            'packages/board/de25_nano.yaml',
            'packages/abi/fes_simple_game.yaml', 'packages/abi/fes_simple_computer.yaml',
            'packages/abi/fes_application.yaml', 'packages/abi/fes_computer.yaml', 'packages/abi/fes_core.yaml', 'packages/abi/fes_mister_shell.yaml',
            'packages/programming/de10_nano.yaml', 'packages/programming/de25_nano.yaml', 'packages/programming/de25_embedded.yaml'})

    def test_pc_floppy_format_tables_agree(self):
        runtime, fogcast = self.sources['libmister-runtime'], self.sources['FogCast']
        (runtime / 'src/native').mkdir(parents=True, exist_ok=True)
        (fogcast / 'protocol').mkdir(parents=True, exist_ok=True)
        (runtime / 'src/native/hardware.cpp').write_text(
            'const Pc386FloppyFormat kPc386FloppyFormats[] = {\n'
            '\t{368640, 40, 2, 9, kDriveB}, {901120, 80, 2, 11, kDrivesAdf}, {1474560, 80, 2, 18, kDriveA},\n'
            '\t{2752512, 84, 2, 32, kDrivesTracks}, {2949120, 80, 2, 36, 0}};\n')
        (runtime / 'src/native/media_data.hpp').write_text(
            'inline bool PcFloppySizeAdmitted(std::size_t bytes) {\n'
            '    for (std::size_t size : {368640u, 901120u, 1474560u, 2752512u, 2949120u})\n')
        go = ('var pcFloppyFormats = []PcFloppyFormat{\n\t{368640, 40, 2, 9, false, true, false, false},\n'
              '\t{901120, 80, 2, 11, false, false, true, false},\n'
              '\t{1474560, 80, 2, 18, true, false, false, false},\n\t{2752512, 84, 2, 32, false, false, false, true},\n'
              '\t{2949120, 80, 2, 36, false, false, false, false},\n}\n')
        (fogcast / 'protocol/pc_floppy.go').write_text(go)
        self.assertEqual(self.module._pc_floppy_formats(self.sources), 5)
        (fogcast / 'protocol/pc_floppy.go').write_text(go.replace('18, true, false, false, false}', '18, true, true, false, false}'))
        with self.assertRaisesRegex(ValueError, 'floppy formats differ'):
            self.module._pc_floppy_formats(self.sources)
        (fogcast / 'protocol/pc_floppy.go').write_text(go)
        (runtime / 'src/native/media_data.hpp').write_text('PcFloppySizeAdmitted { {368640u, 1474560u} }')
        with self.assertRaisesRegex(ValueError, 'floppy sizes'):
            self.module._pc_floppy_formats(self.sources)

    def test_shared_fixture_copy_drift(self):
        fixture_copies = [(component, destination, None)
                          for _, component, destination in self.module.COPIED_TREES]
        fixture_copies += [(component, destination, destination)
                           for _, component, destination in self.module.COPIED_FILES]
        fixture_copies += [(component, destination, destination)
                           for _, _, component, destination in self.module.COMPONENT_FIXTURES]
        for component, destination, file_destination in fixture_copies:
            with self.subTest(destination=destination):
                copied = (self.sources[component] / file_destination if file_destination else
                          next(path for path in (self.sources[component] / destination).rglob('*')
                               if path.is_file()))
                original = copied.read_bytes()
                copied.write_bytes(original + b'drift')
                with self.assertRaisesRegex(ValueError, 'fixture.*differs'):
                    self.module.check(self.root, self.sources)
                copied.write_bytes(original)

    def test_missing_shared_fixture_tree_roots_are_rejected(self):
        source, component, destination = self.module.COPIED_TREES[0]
        for fixture_root in (
            self.sources['mister-packages'] / source,
            self.sources[component] / destination,
        ):
            with self.subTest(fixture_root=fixture_root):
                shutil.rmtree(fixture_root)
                with self.assertRaisesRegex(ValueError, 'fixture.*must be a directory'):
                    self.module.check(self.root, self.sources)
                fixture_root.mkdir(parents=True)
                (fixture_root / 'fixture').write_bytes(f'{source}\n'.encode())

    def test_nondirectory_shared_fixture_tree_roots_are_rejected(self):
        source, component, destination = self.module.COPIED_TREES[0]
        for fixture_root in (
            self.sources['mister-packages'] / source,
            self.sources[component] / destination,
        ):
            with self.subTest(fixture_root=fixture_root):
                shutil.rmtree(fixture_root)
                fixture_root.write_bytes(b'not a fixture tree\n')
                with self.assertRaisesRegex(ValueError, 'fixture.*must be a directory'):
                    self.module.check(self.root, self.sources)
                fixture_root.unlink()
                fixture_root.mkdir(parents=True)
                (fixture_root / 'fixture').write_bytes(f'{source}\n'.encode())

    def test_generated_consumer_drift(self):
        for _, _, component, destination in self.module.GENERATED:
            with self.subTest(destination=destination):
                path = self.sources[component] / destination
                path.write_bytes(b'drift\n')
                with self.assertRaisesRegex(ValueError, 'generated.*differs'):
                    self.module.check(self.root, self.sources)
                path.write_bytes(b'generated\n')



    def test_yaml_validation_failure_propagates(self):
        import subprocess
        with patch.object(self.module, '_run', side_effect=subprocess.CalledProcessError(1, 'validate')):
            with self.assertRaises(subprocess.CalledProcessError):
                self.module.check(self.root, self.sources)

    def test_emitter_ignores_ambient_go_overrides(self):
        with patch.dict(os.environ, {'GOOS': 'windows', 'GOARCH': 'arm',
                                     'GOFLAGS': '-invalid', 'GOWORK': '/wrong'}):
            with patch.object(self.module.subprocess, 'check_output', return_value=b'ok') as call:
                # Call the real subprocess boundary, not setUp's emitter fixture.
                self.mock.stop()
                self.module._run(self.sources['mister-packages'], 'validate', 'fixture')
                env = call.call_args.kwargs.get('env', {})
                self.assertEqual(env.get('GOFLAGS'), '')
                self.assertEqual(env.get('GOWORK'), 'off')
                self.assertNotIn('GOOS', env)
                self.assertNotIn('GOARCH', env)

    def test_bootable_media_docs_and_agent_entrypoints_are_linked(self):
        required = {
            'README.md': 'docs/bootable-media.md',
            'AGENTS.md': 'make verify-media',
            'docs/README.md': 'bootable-media.md',
            'docs/getting-started.md': 'make media',
            'docs/development.md': 'media/current/fes.img',
        }
        repository = Path(__file__).resolve().parents[1]
        for name, needle in required.items():
            self.assertIn(needle, (repository / name).read_text(), name)

    def test_bootable_media_operator_guide_covers_rollback_config_and_installed_hashes(self):
        guide = (Path(__file__).resolve().parents[1] / 'docs/bootable-media.md').read_text()
        required = (
            'make rollback-media GENERATION=', 'make verify-media', 'exclusive media lease',
            'generations/<image-sha256>/<evidence-sha256>', 'two independent',
            'rootfs.sha256', 'kernel.sha256', 'splash.sha256', 'idle.sha256',
            '/media/fat/fogcast/agent.toml',
            'installed rootfs, agent, runtime, kernel, splash, idle artifact',
            'core-packages', 'fes.pong', 'fes.zx81', 'fes.coleco',
        )
        for needle in required:
            self.assertIn(needle, guide, needle)
        for obsolete in ('rootfs_sha256', 'kernel_sha256', 'idle_sha256', 'mv -Tf', 'previous_target='):
            self.assertNotIn(obsolete, guide)

    def test_bootable_media_rollback_uses_leased_cli_entrypoint(self):
        repository = Path(__file__).resolve().parents[1]
        result = subprocess.run(['make', '-n', 'rollback-media', 'GENERATION=' + 'a' * 64 + '/' + 'b' * 64],
                                cwd=repository, capture_output=True, text=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('scripts/media.py rollback', result.stdout)
        self.assertIn('--generation "' + 'a' * 64 + '/' + 'b' * 64 + '"', result.stdout)
        self.assertIn('make rollback-media', (repository / 'AGENTS.md').read_text())
        result = subprocess.run(['make', '-n', 'rollback-media', 'AGENT_CONFIG=/tmp/config'],
                                cwd=repository, capture_output=True, text=True)
        self.assertNotEqual(result.returncode, 0)
