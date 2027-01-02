"""Factory configuration and refusal boundaries; fixtures do not qualify MENU."""
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import tomllib
from types import SimpleNamespace
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'image/de25-nano'))
SPEC = importlib.util.spec_from_file_location('de25_managed_factory', ROOT / 'image/de25-nano/managed_factory.py')
FACTORY = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(FACTORY)


class ManagedFactoryTests(unittest.TestCase):
    def fixture(self, root):
        directory = root / 'artifacts'
        package = directory / 'core-packages' / ('a' * 64)
        package.mkdir(parents=True)
        (package / 'core.rbf').write_bytes(b'unqualified fixture')
        (package / 'manifest.toml').write_text('[build]\nrepository="https://example.invalid/source"\nrevision="' + 'b' * 40 + '"\n')
        manifest = {'provenance': {'runtime': 'c' * 40, 'fogcast': 'd' * 40},
                    'binaries': {'mister-runtime': 'e' * 64}}
        return directory, (manifest, [{'directory': package,
                                      'selection_path': directory / 'fes-menu.package-selection.toml'}])

    def test_factory_enables_selected_runtime_without_changing_base_policy(self):
        key = 'factory-' + '1' * 64
        configured = FACTORY.base.configuration(factory_key=key).splitlines()
        self.assertIn('BR2_PACKAGE_FOGCAST_MISTER_RUNTIME=y', configured)
        self.assertNotIn('# BR2_PACKAGE_FOGCAST_MISTER_RUNTIME is not set', configured)
        self.assertIn('# BR2_TARGET_GENERIC_REMOUNT_ROOTFS_RW is not set', configured)
        self.assertIn('BR2_aarch64=y', configured)
        self.assertIn(str(FACTORY.base.toolchain_path(key)), '\n'.join(configured))
        self.assertIn('# BR2_PACKAGE_FOGCAST_MISTER_RUNTIME is not set', FACTORY.base.configuration())

    def test_factory_key_binds_selected_binaries_kernel_and_source(self):
        fields = {'binaries': {'runtime': 'a' * 64}, 'kernel_image_sha256': 'b' * 64, 'fes_revision': 'c' * 40}
        original = FACTORY.build_key(fields)
        for name in fields:
            changed = dict(fields, **{name: 'changed'})
            self.assertNotEqual(FACTORY.build_key(changed), original)

    def test_factory_verifies_supervised_host_and_menu_requirements(self):
        contract = FACTORY.base.load(ROOT / 'image/scripts/kit-software.py', 'factory_test_contract')
        with tempfile.TemporaryDirectory() as temporary:
            target = Path(temporary)
            (target / 'etc/fes').mkdir(parents=True)
            selection = target / contract.MENU_SELECTION
            selection.parent.mkdir(parents=True)
            selection.write_text('package_id = "' + 'a' * 64 + '"\n')
            package = target / 'usr/share/mister-runtime/core-packages' / ('a' * 64)
            package.mkdir(parents=True)
            (package / 'manifest.toml').write_text(
                '[target]\nplatform = "de25_nano"\n'
                '[[interfaces]]\nid = "fes.video.menu-display"\nmajor = 1\nminor = 0\n')
            actual = {'board': 'de25-nano', 'architecture': 'aarch64',
                      'base_contract': 'fes-kit-base-v2-' + 'b' * 64,
                      'interfaces': dict(contract.INTERFACES)}
            requires = {'menu.fes.video.menu-display': '1.0',
                        'kit-host': '1.0', 'kit-launcher-host': '1.0'}
            recorded = {**actual, 'requires': requires}
            path = target / 'etc/fes/software-base.json'
            executables = [target / 'usr/share/fes/software/bin' / name for name in contract.BINARIES]
            with mock.patch.object(contract, 'base_contract', return_value=actual) as inspect:
                path.write_text(json.dumps(recorded))
                self.assertEqual(FACTORY.verify_software_contract(target, executables, contract), actual)
                inspect.assert_called_once_with(target, executables, board='de25-nano')
                changed = [dict(recorded, requires={key: value for key, value in requires.items()
                                                   if key != missing}) for missing in requires]
                changed += [dict(recorded, requires={**requires, key: value}) for key, value in (
                    ('kit-host', '2.0'), ('kit-launcher-host', '0.0'),
                    ('menu.fes.video.menu-display', '1.1'), ('unknown-host', '1.0'))]
                changed += [{key: value for key, value in recorded.items() if key != 'requires'},
                            dict(recorded, base_contract='fes-kit-base-v2-' + 'c' * 64),
                            dict(recorded, architecture='armv7'), dict(recorded, board='de10-nano')]
                for invalid in changed:
                    with self.subTest(record=invalid):
                        path.write_text(json.dumps(invalid))
                        with self.assertRaisesRegex(ValueError, 'factory base or MENU contract differs'):
                            FACTORY.verify_software_contract(target, executables, contract)

    def base_inputs(self):
        return {'profile': FACTORY.PROFILE, 'fes_revision': 'a' * 40,
                'recipe_sha256': 'b' * 64, 'sdk_sha256': 'c' * 64,
                'kernel_image_sha256': 'd' * 64,
                'artifacts': {'binaries': {'mister-runtime': 'e' * 64}},
                'executables': {'fes-kit-software': 'f' * 64}}

    def test_base_reuse_separates_software_identity_from_compiler_policy(self):
        fields = self.base_inputs(); original = FACTORY.base_key(fields)
        for name, value in (('fes_revision', '1' * 40), ('artifacts', {'new': 'software'}),
                            ('executables', {'new': 'helpers'})):
            with self.subTest(software=name):
                changed = dict(fields, **{name: value})
                self.assertEqual(FACTORY.base_key(changed), original)
                self.assertNotEqual(FACTORY.build_key(changed), FACTORY.build_key(fields))
        for name in ('recipe_sha256', 'sdk_sha256', 'kernel_image_sha256', 'future_base_policy'):
            with self.subTest(policy=name):
                self.assertNotEqual(FACTORY.base_key(dict(fields, **{name: '1' * 64})), original)
        self.assertNotEqual(original, FACTORY.build_key(fields))

    def test_base_reuse_requires_complete_board_recipe_sdk_and_kernel_identity(self):
        fields = self.base_inputs()
        for name in ('profile', 'recipe_sha256', 'sdk_sha256', 'kernel_image_sha256'):
            for value in (None, False, '', 'foreign'):
                with self.subTest(name=name, value=value), self.assertRaises(ValueError):
                    FACTORY.base_key(dict(fields, **{name: value}))

    def test_failed_runtime_refresh_prevents_build_and_image_publication(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary); output = root / 'output'; output.mkdir()
            FACTORY.save(output / FACTORY.INPUTS, self.base_inputs())
            work = root / 'base'; work.mkdir()
            old = output / 'rootfs.ext4'; old.write_bytes(b'prior diagnostic output')
            ordinary_path = Path
            def selected_path(value):
                return output if str(value) == '/export' else ordinary_path(value)
            def run(command, **kwargs):
                if 'mister-runtime-dirclean' in command:
                    raise subprocess.CalledProcessError(1, command)
                self.fail('build or SDK export started after failed runtime invalidation')
            with mock.patch.object(FACTORY, 'Path', side_effect=selected_path), \
                    mock.patch.object(FACTORY, 'prepare_packages', return_value={}), \
                    mock.patch.object(FACTORY.base, 'prepare_sdk'), \
                    mock.patch.object(FACTORY.image, 'prepare_buildroot', return_value=(root, work, ['make'], {})), \
                    mock.patch.object(FACTORY.image, 'run', side_effect=run), \
                    mock.patch.object(FACTORY, 'verify_rootfs') as verify:
                with self.assertRaises(subprocess.CalledProcessError):
                    FACTORY.inside('factory-build', 2)
                verify.assert_not_called()
            self.assertEqual(old.read_bytes(), b'prior diagnostic output')
            self.assertFalse((output / 'factory-verify.json').exists())

    def test_runtime_lock_uses_fpga_producer_and_selected_payload(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary); directory, selected = self.fixture(root)
            with mock.patch.object(FACTORY, 'selected', return_value=selected):
                record = tomllib.loads(FACTORY.runtime_lock(directory))
            self.assertEqual(record['mister_runtime']['commit'], 'c' * 40)
            self.assertEqual(record['idle_rbf']['commit'], 'b' * 40)
            self.assertEqual(record['idle_rbf']['sha256'], FACTORY.image.digest(selected[1][0]['directory'] / 'core.rbf'))
            self.assertEqual(record['idle_rbf']['sha256'], record['splash_rbf']['sha256'])
            (selected[1][0]['directory'] / 'manifest.toml').write_text('[build]\nrevision="missing"\n')
            with mock.patch.object(FACTORY, 'selected', return_value=selected), self.assertRaisesRegex(ValueError, 'sealed build'):
                FACTORY.runtime_lock(directory)

    def test_factory_environment_does_not_inherit_other_package_or_board_modules(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary); directory, selected = self.fixture(root)
            with mock.patch.object(FACTORY, 'selected', return_value=selected), mock.patch.dict(os.environ, {
                'FES_PONG_PACKAGE_DIR': '/unrelated', 'FES_BLUETOOTH_MODULES_REQUIRED': '1',
                'FES_WINDOW_DRIVER_DIR': '/de10', 'NATIVE_RUNTIME_MODE': 'legacy',
            }):
                env = FACTORY.environment(directory, root / 'FogCast', root / 'cache')
            for name in ('FES_PONG_PACKAGE_DIR', 'FES_BLUETOOTH_MODULES_REQUIRED', 'FES_WINDOW_DRIVER_DIR'):
                self.assertNotIn(name, env)
            self.assertEqual(env['FES_TARGET_BOARD'], 'de25-nano')
            self.assertEqual(env['FES_PACKAGE_IDS'], 'fes.menu')
            self.assertEqual(env['NATIVE_RUNTIME_MODE'], 'package-only')
            self.assertEqual(env['FES_PREBUILT_RUNTIME_SHA256'], 'e' * 64)

    def test_selector_failure_prevents_subsequent_runtime_validation(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary); directory, selected = self.fixture(root)
            with mock.patch.object(FACTORY, 'selected', return_value=selected), \
                    mock.patch.object(FACTORY.image, 'run', side_effect=subprocess.CalledProcessError(1, ['selector'])) as run:
                with self.assertRaises(subprocess.CalledProcessError):
                    FACTORY.prepare_packages(directory, root / 'FogCast', root / 'cache')
                self.assertEqual(run.call_count, 1)
                self.assertEqual(run.call_args.args[0][:2], [FACTORY.EXTRA, 'fetch'])

    def test_package_cache_reuse_keeps_matching_idle_and_refuses_changed_payload(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary); directory, selected = self.fixture(root); cache = root / 'cache'
            with mock.patch.object(FACTORY, 'selected', return_value=selected), mock.patch.object(FACTORY.image, 'run'):
                FACTORY.prepare_packages(directory, root / 'FogCast', cache)
                FACTORY.prepare_packages(directory, root / 'FogCast', cache)
                old = (cache / 'idle.rbf').read_bytes()
                (selected[1][0]['directory'] / 'core.rbf').write_bytes(b'changed')
                with self.assertRaisesRegex(ValueError, 'cache idle differs'):
                    FACTORY.prepare_packages(directory, root / 'FogCast', cache)
                self.assertEqual((cache / 'idle.rbf').read_bytes(), old)

    def test_postbuild_does_not_write_success_metadata_after_shared_assembly_failure(self):
        with tempfile.TemporaryDirectory() as temporary:
            target = Path(temporary)
            with mock.patch.object(FACTORY.image, 'run', side_effect=subprocess.CalledProcessError(1, ['factory'])):
                with self.assertRaises(subprocess.CalledProcessError):
                    FACTORY.post_build(target, {'recipe_sha256': FACTORY.recipe_key()})
            self.assertFalse((target / 'usr/share/fes/managed-factory.json').exists())

    def test_missing_factory_inputs_and_verify_overrides_fail_before_any_build(self):
        args = SimpleNamespace(action='managed-factory', kernel=None, sdk=None, flash_setup=None, artifacts=None)
        with mock.patch.object(FACTORY.image, 'snapshot') as snapshot:
            with self.assertRaisesRegex(ValueError, 'requires --kernel'):
                FACTORY.publish(args)
            args.action, args.artifacts = 'verify-factory', Path('/unselected')
            with self.assertRaisesRegex(ValueError, 'recorded inputs'):
                FACTORY.publish(args)
            snapshot.assert_not_called()

    def test_fetch_only_factory_stage_has_network(self):
        with mock.patch.object(FACTORY.image, 'run') as run:
            for action in ('factory-fetch', 'factory-build', 'factory-verify'):
                FACTORY.image.container('/frozen', 'docker', 'builder', 'own-volume',
                                        '/cache', '/output', action, 2, inputs='/inputs')
                command = run.call_args.args[0]
                self.assertEqual(command[command.index('--network') + 1],
                                 'bridge' if action == 'factory-fetch' else 'none')
                self.assertIn('/frozen:/src:ro', command)
                self.assertIn('/inputs:/inputs:ro', command)
                self.assertIn('/output:/export' + (':ro' if action == 'factory-verify' else ''), command)
                self.assertNotIn('--privileged', command)

    def test_verification_cache_separates_recorded_artifact_sets(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary); cache = root / 'cache'
            selections, arguments, snapshots = {}, [], {}
            for name in ('first', 'second'):
                output = root / name
                artifacts, selection = self.fixture(output)
                (selection[1][0]['directory'] / 'core.rbf').write_bytes(name.encode())
                (artifacts / 'artifacts.json').write_text(json.dumps({'fixture': name}))
                (output / 'factory.json').write_bytes(b'unqualified fixture')
                selections[artifacts] = selection
                snapshots[output] = {path.relative_to(output): path.read_bytes()
                                     for path in output.rglob('*') if path.is_file()}
                arguments.append(SimpleNamespace(action='verify-factory', output=output, cache=cache,
                    kernel=None, sdk=None, flash_setup=None, artifacts=None, container_runtime='docker', jobs=2))
            with mock.patch.object(FACTORY, 'verify_receipt'), \
                    mock.patch.object(FACTORY, 'selected', side_effect=lambda path: selections[path]), \
                    mock.patch.object(FACTORY.image, 'snapshot', return_value=('a' * 40, root / 'source')), \
                    mock.patch.object(FACTORY.shutil, 'disk_usage', return_value=SimpleNamespace(free=40*1024**3)), \
                    mock.patch.object(FACTORY.image, 'run'), \
                    mock.patch.object(FACTORY.image_artifacts, 'stage'), \
                    mock.patch.object(FACTORY.base.owner.dep, 'locked_builder', return_value=FACTORY.base.sdk_lock()['builder_image']), \
                    mock.patch.object(FACTORY.image, 'container'):
                for args in arguments:
                    FACTORY.publish(args)
                entries = list((cache / 'package-preflight').glob('*/idle.rbf'))
                self.assertEqual({path.read_bytes() for path in entries}, {b'first', b'second'})
                first = next(path for path in entries if path.read_bytes() == b'first')
                inode = first.stat().st_ino
                FACTORY.publish(arguments[0])
                self.assertEqual(first.stat().st_ino, inode)
                first.chmod(0o600); first.write_bytes(b'corrupt cache')
                with self.assertRaisesRegex(ValueError, 'cache idle differs'):
                    FACTORY.publish(arguments[0])
            for output, expected in snapshots.items():
                self.assertEqual({path.relative_to(output): path.read_bytes()
                                  for path in output.rglob('*') if path.is_file()}, expected)

    def test_verification_preflight_writes_only_the_external_cache(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary); output = root / 'factory'; output.mkdir()
            receipt = output / 'factory.json'; receipt.write_bytes(b'unqualified fixture')
            artifacts = output / 'artifacts'; artifacts.mkdir()
            (artifacts / 'artifacts.json').write_bytes(b'recorded artifact fixture')
            before = (receipt.read_bytes(), receipt.stat().st_ino, receipt.stat().st_mtime_ns)
            args = SimpleNamespace(action='verify-factory', output=output, cache=root/'cache',
                                   kernel=None, sdk=None, flash_setup=None, artifacts=None, container_runtime='docker', jobs=2)
            def preflight(artifacts, fogcast, cache):
                self.assertEqual(artifacts, output/'artifacts')
                self.assertEqual(cache, args.cache/'package-preflight'/FACTORY.image.digest(
                    output/'artifacts/artifacts.json'))
                cache.mkdir(parents=True); (cache/'fixture-cache').write_bytes(b'cache work')
            with mock.patch.object(FACTORY, 'verify_receipt'), \
                    mock.patch.object(FACTORY.image, 'snapshot', return_value=('a'*40, root/'source')), \
                    mock.patch.object(FACTORY.shutil, 'disk_usage', return_value=SimpleNamespace(free=40*1024**3)), \
                    mock.patch.object(FACTORY.image, 'run'), \
                    mock.patch.object(FACTORY.image_artifacts, 'stage'), \
                    mock.patch.object(FACTORY, 'prepare_packages', side_effect=preflight), \
                    mock.patch.object(FACTORY.base.owner.dep, 'locked_builder', return_value=FACTORY.base.sdk_lock()['builder_image']), \
                    mock.patch.object(FACTORY.image, 'container') as container:
                FACTORY.publish(args)
            self.assertEqual({p.name for p in output.iterdir()}, {'factory.json', 'artifacts'})
            self.assertEqual(before, (receipt.read_bytes(), receipt.stat().st_ino, receipt.stat().st_mtime_ns))
            self.assertEqual(container.call_args.args[-2], 'factory-verify')
            for cache in (output, output/'cache', root):
                args.cache = cache
                with mock.patch.object(FACTORY, 'verify_receipt'), mock.patch.object(FACTORY.image, 'snapshot') as snapshot:
                    with self.assertRaisesRegex(ValueError, 'cache overlaps'):
                        FACTORY.publish(args)
                    snapshot.assert_not_called()

    def test_menu_scanout_fifo_depth_gate(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            pkg = root / 'pkg'
            pkg.mkdir()

            def write_manifest(rev):
                (pkg / 'manifest.toml').write_text(f'[build]\nrevision = "{rev}"\n')

            def fake_git(producer_text, rtl_text, tcl_text, rc=0):
                def run(cmd, **kwargs):
                    path = cmd[-1].split(':', 1)[1]
                    text = {
                        FACTORY.MENU_PRODUCER_PATH: producer_text,
                        FACTORY.MIN_SCANOUT_RTL_PATH: rtl_text,
                        FACTORY.MIN_SCANOUT_TCL_PATH: tcl_text,
                    }[path]
                    return subprocess.CompletedProcess(cmd, rc, stdout=text, stderr='missing' if rc else '')
                return run

            good_prod = 'captured = builder.capture(revision, minimal_scanout=True, edid=True)\n'
            write_manifest('1' * 40)
            with mock.patch.object(FACTORY.subprocess, 'run', side_effect=fake_git(
                good_prod,
                '    parameter integer FIFO_ADDR_BITS = 12,\n',
                'add_parameter FIFO_ADDR_BITS INTEGER 12\n',
            )):
                self.assertEqual(
                    FACTORY.verify_menu_scanout_fifo(pkg, repo_root=root),
                    {'revision': '1' * 40, 'fifo_addr_bits': 12, 'fifo_beats': 4096},
                )

            for name, prod, rtl, tcl, rc, msg in (
                ('2048-beat', good_prod, '    parameter integer FIFO_ADDR_BITS = 11,\n',
                 'add_parameter FIFO_ADDR_BITS INTEGER 11\n', 0, 'FIFO_ADDR_BITS=11'),
                ('mismatch', good_prod, '    parameter integer FIFO_ADDR_BITS = 12,\n',
                 'add_parameter FIFO_ADDR_BITS INTEGER 11\n', 0, 'FIFO_ADDR_BITS=12'),
                ('legacy-reader', 'captured = builder.capture(revision)\n',
                 '    parameter integer FIFO_ADDR_BITS = 12,\n',
                 'add_parameter FIFO_ADDR_BITS INTEGER 12\n', 0, 'fes_de25_min_scanout'),
                ('ambiguous', good_prod, '    parameter integer FIFO_ADDR_BITS = 12,\n' * 2,
                 'add_parameter FIFO_ADDR_BITS INTEGER 12\n', 0, 'ambiguous'),
                ('missing-commit', good_prod, '', '', 128, 'cannot verify'),
            ):
                with self.subTest(case=name), mock.patch.object(
                    FACTORY.subprocess, 'run', side_effect=fake_git(prod, rtl, tcl, rc=rc)
                ), self.assertRaisesRegex(ValueError, msg):
                    FACTORY.verify_menu_scanout_fifo(pkg, repo_root=root)

            write_manifest('not-a-sha')
            with self.assertRaisesRegex(ValueError, '40-hex'):
                FACTORY.verify_menu_scanout_fifo(pkg, repo_root=root)

            # publish() refuses a shallow-FIFO MENU before touching output or snapshot.
            write_manifest('2' * 40)
            output = root / 'new-factory'
            args = SimpleNamespace(
                action='managed-factory', kernel=root / 'k', sdk=root / 's',
                artifacts=root / 'a', flash_setup=None, output=output, cache=root / 'c',
            )
            with mock.patch.object(FACTORY, 'selected', return_value=({}, [{'directory': pkg}])), \
                    mock.patch.object(FACTORY.subprocess, 'run', side_effect=fake_git(
                        good_prod,
                        '    parameter integer FIFO_ADDR_BITS = 11,\n',
                        'add_parameter FIFO_ADDR_BITS INTEGER 11\n',
                    )), \
                    mock.patch.object(FACTORY.image, 'snapshot') as snapshot:
                with self.assertRaisesRegex(ValueError, 'FIFO_ADDR_BITS=11'):
                    FACTORY.publish(args)
                snapshot.assert_not_called()
            self.assertFalse(output.exists())

            # Real repository commits when full history is present.
            has_pre829 = subprocess.run(
                ['git', '-C', str(ROOT), 'cat-file', '-e', '3fe886913~1^{commit}'],
                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            ).returncode == 0
            if has_pre829:
                pre_rev = subprocess.check_output(
                    ['git', '-C', str(ROOT), 'rev-parse', '3fe886913~1'], text=True).strip()
                write_manifest(pre_rev)
                with self.assertRaisesRegex(ValueError, 'FIFO_ADDR_BITS=11'):
                    FACTORY.verify_menu_scanout_fifo(pkg)
                for post_rev in (
                    '3fe8869137278637064234487bc50aa2d4df2d23',
                    '907c48045a31b7d13a241bd5c9d98a0606c660b9',
                ):
                    write_manifest(post_rev)
                    self.assertEqual(FACTORY.verify_menu_scanout_fifo(pkg)['fifo_beats'], 4096)


if __name__ == '__main__':
    unittest.main()
