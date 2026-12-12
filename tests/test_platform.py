"""FES platform builder selects temporary workspace inputs and bindable provenance."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

from scripts import appliance, platform as fes_platform
from scripts.environment import build_environment


ROOT = Path(__file__).resolve().parents[1]
FOGCAST = ROOT / 'sources' / 'FogCast'


def write_tree(root, files):
    root = Path(root)
    for relative, data in files.items():
        path = root / relative
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data if isinstance(data, bytes) else data.encode())
    return root


class PlatformWorkspaceTests(unittest.TestCase):
    def test_scripts_platform_keeps_stdlib_imports_when_loaded_top_level(self):
        script_dir = ROOT / 'scripts'
        code = (
            'import platform, uuid; '
            "assert platform.system(); assert platform.machine(); "
            'assert platform.tree_identity; uuid.uuid4()'
        )
        result = subprocess.run(
            [sys.executable, '-c', code],
            env={**os.environ, 'PYTHONPATH': str(script_dir)},
            capture_output=True,
            text=True,
        )
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_temporary_workspace_uses_platform_and_selected_appliance_module(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            platform_dir = write_tree(root / 'platform', {'go.mod': 'module github.com/fes-system/fes/platform\n\ngo 1.26.5\n'})
            appliance_dir = write_tree(root / 'FogCast' / 'appliance', {
                'go.mod': 'module github.com/fes-system/fes/sources/software/appliance\n\ngo 1.26.5\n',
                'release.go': 'package appliance\n',
            })
            fogcast_cmd = write_tree(root / 'FogCast' / 'cmd' / 'fes-boot', {'main.go': 'package main\n'})
            workspace = fes_platform.write_workspace(root / 'work', platform_dir, appliance_dir)
            text = workspace.read_text()
            self.assertIn(str(platform_dir), text)
            self.assertIn(str(appliance_dir), text)
            self.assertIn('github.com/fes-system/fes/sources/software/appliance v0.0.0 =>', text)
            self.assertNotIn(str(fogcast_cmd), text)
            self.assertNotIn('FogCast/cmd/fes-boot', text)
            self.assertFalse((platform_dir / 'go.work').exists())
            self.assertFalse((ROOT / 'platform' / 'go.work').exists())
            self.assertNotIn('replace github.com/fes-system/fes/sources/software/appliance', (platform_dir / 'go.mod').read_text())

    def test_appliance_module_identity_changes_and_mismatch_is_rejected(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            first = write_tree(root / 'a', {'go.mod': 'module github.com/fes-system/fes/sources/software/appliance\n', 'release.go': 'package appliance\n'})
            second = write_tree(root / 'b', {'go.mod': 'module github.com/fes-system/fes/sources/software/appliance\n', 'release.go': 'package appliance\nfunc Changed() {}\n'})
            self.assertNotEqual(fes_platform.tree_identity(first), fes_platform.tree_identity(second))
            fes = write_tree(root / 'fes' / 'platform', {'go.mod': 'module github.com/fes-system/fes/platform\n'})
            record = fes_platform.platform_build_record(
                fes_platform.tree_identity(fes), fes_platform.tree_identity(first), 'c' * 40, 'go1.26.5', 'd' * 64
            )
            with self.assertRaisesRegex(ValueError, 'appliance.module|module identity'):
                fes_platform.verify_identities(root / 'fes', second, record)

    def test_selected_appliance_requires_an_exact_module_declaration(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / 'go.mod').write_text(
                'module github.com/example/fogcast\n\n'
                'require github.com/fes-system/fes/sources/software/appliance v0.0.0\n'
            )
            with self.assertRaisesRegex(ValueError, 'appliance module'):
                fes_platform.selected_appliance(root)

            nested = root / 'nested'
            (nested / 'appliance').mkdir(parents=True)
            (nested / 'appliance' / 'go.mod').write_text(
                'module github.com/example/not-appliance\n\n'
                'go 1.26.5\n'
            )
            with self.assertRaisesRegex(ValueError, 'appliance module'):
                fes_platform.selected_appliance(nested)

    def test_tree_identity_rejects_symlinked_source_entries(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            target = root / 'target.go'
            target.write_text('package appliance\n')
            (root / 'link.go').symlink_to(target.name)
            with self.assertRaisesRegex(ValueError, 'symlink'):
                fes_platform.tree_identity(root)

    def test_build_record_binds_flags_toolchain_and_omits_paths(self):
        record = fes_platform.platform_build_record(
            platform_sha256='a' * 64,
            appliance_module_sha256='b' * 64,
            fogcast_revision='c' * 40,
            go_version='go1.26.5',
            go_sha256='d' * 64,
        )
        self.assertEqual(record['build_flags'], ['-trimpath', '-buildvcs=false', '-ldflags=-s -w -buildid='])
        self.assertEqual(record['build_env']['GOOS'], 'linux')
        self.assertEqual(record['build_env']['GOARCH'], 'arm')
        self.assertEqual(record['build_env']['GOARM'], '7')
        self.assertEqual(record['build_env']['CGO_ENABLED'], '0')
        self.assertEqual(record['package'], './cmd/fes-boot')
        self.assertEqual(record['go_version'], 'go1.26.5')
        self.assertEqual(record['fogcast_revision'], 'c' * 40)
        encoded = json.dumps(record)
        self.assertNotRegex(encoded, r'(^|["\\s])/home/')
        self.assertNotIn(str(ROOT), encoded)
        self.assertNotIn(str(FOGCAST), encoded)
        fes_platform.validate_platform_build(record)

    def test_bootstrap_identity_invalidates_when_platform_source_changes(self):
        factory = {'format': 1, 'board': 'de10-nano'}
        recipe = {'scripts/appliance.py': '1' * 64}
        first = fes_platform.platform_build_record('a' * 64, 'b' * 64, 'c' * 40, 'go1.26.5', 'd' * 64)
        second = fes_platform.platform_build_record('e' * 64, 'b' * 64, 'c' * 40, 'go1.26.5', 'd' * 64)
        identity = appliance.bootstrap_identity('2' * 64, factory, 'sha256:' + '3' * 64, '4' * 40, recipe, first)
        self.assertNotEqual(identity, appliance.bootstrap_identity('2' * 64, factory, 'sha256:' + '3' * 64, '4' * 40, recipe, second))
        self.assertNotEqual(identity, appliance.bootstrap_identity('2' * 64, factory, 'sha256:' + '3' * 64, '4' * 40, recipe))

    def test_aarch64_bootstrap_provenance_requires_explicit_cpu_selection(self):
        record = fes_platform.platform_build_record('a' * 64, 'b' * 64, 'c' * 40,
                                                    'go1.26.5', 'd' * 64, architecture='aarch64')
        self.assertEqual(record['build_env']['GOARCH'], 'arm64')
        self.assertEqual(record['build_env']['GOARM64'], 'v8.0')
        self.assertNotIn('GOARM', record['build_env'])
        fes_platform.validate_platform_build(record, architecture='aarch64')
        with self.assertRaisesRegex(ValueError, 'environment'):
            fes_platform.validate_platform_build(record)
        de10 = fes_platform.platform_build_record('a' * 64, 'b' * 64, 'c' * 40, 'go1.26.5', 'd' * 64)
        with self.assertRaisesRegex(ValueError, 'environment'):
            fes_platform.validate_platform_build(de10, architecture='aarch64')
        with self.assertRaisesRegex(ValueError, 'architecture'):
            fes_platform.arm_build_environment('other')

    def test_go_toolchain_probe_ignores_inherited_cross_cpu_settings(self):
        ambient = {'GOOS':'other', 'GOARCH':'other', 'GOARM':'bad-arm', 'GOARM64':'bad-arm64', 'GOTOOLCHAIN':'auto'}
        probe = fes_platform.arm_probe_environment(ambient)
        self.assertFalse(set(probe) & {'GOOS', 'GOARCH', 'GOARM', 'GOARM64'})
        self.assertEqual(probe['GOTOOLCHAIN'], 'auto')
        self.assertEqual(probe['GOWORK'], 'off')
        self.assertEqual(ambient['GOARM64'], 'bad-arm64')


class PlatformBuildTests(unittest.TestCase):
    def test_build_static_arm_consumes_selected_module_without_copying(self):
        if not (FOGCAST / 'appliance' / 'go.mod').is_file():
            self.skipTest('selected FogCast checkout is absent')
        env = build_environment()
        with tempfile.TemporaryDirectory(prefix='fes-platform-arm-') as temporary:
            output = Path(temporary) / 'fes-boot'
            with mock.patch('shutil.copytree') as copied:
                digest, record = fes_platform.build_static_arm(ROOT, FOGCAST, output, env)
            copied.assert_not_called()
            self.assertEqual(digest, appliance.validate_static_arm(output))
            self.assertEqual(record['platform_sha256'], fes_platform.tree_identity(ROOT / 'platform'))
            self.assertEqual(record['appliance_module_sha256'], fes_platform.tree_identity(FOGCAST / 'appliance'))
            self.assertEqual(record['fogcast_revision'], subprocess.check_output(['git', '-C', str(FOGCAST), 'rev-parse', 'HEAD'], text=True).strip())
            self.assertEqual(record['package'], './cmd/fes-boot')
            encoded = json.dumps(record)
            self.assertNotIn(str(ROOT), encoded)
            self.assertNotIn(str(FOGCAST), encoded)
            self.assertNotRegex(encoded, r'/home/deano/')
            self.assertFalse((ROOT / 'platform' / 'go.work').exists())
            self.assertNotIn('replace github.com/fes-system/fes/sources/software/appliance', (ROOT / 'platform' / 'go.mod').read_text())

    def test_build_rejects_platform_source_change_after_compile(self):
        if not (FOGCAST / 'appliance' / 'go.mod').is_file():
            self.skipTest('selected FogCast checkout is absent')
        with tempfile.TemporaryDirectory(prefix='fes-platform-mutation-') as temporary:
            root = Path(temporary)
            shutil.copytree(ROOT / 'platform', root / 'platform')
            output = root / 'fes-boot'
            env = build_environment()

            def compile_then_mutate(command, **kwargs):
                if len(command) > 1 and command[1] == 'build':
                    path = root / 'platform' / 'go.mod'
                    path.write_bytes(path.read_bytes() + b'\n')
                    return subprocess.CompletedProcess(command, 0)
                return real_run(command, **kwargs)

            real_run = fes_platform.subprocess.run
            with (
                    mock.patch.object(fes_platform.subprocess, 'run', side_effect=compile_then_mutate),
                    mock.patch.object(appliance, 'validate_static_arm', return_value='a' * 64),
            ):
                with self.assertRaisesRegex(ValueError, 'platform source changed'):
                    fes_platform.build_static_arm(root, FOGCAST, output, env)

class SoftwareSupervisorBuildTests(unittest.TestCase):
    def test_uses_selected_go_toolchain_before_disabling_auto_selection(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            write_tree(root / 'platform', {'go.mod': 'module github.com/fes-system/fes/platform\n\ngo 1.26.5\n'})
            fogcast = write_tree(root / 'sources/FogCast', {'appliance/go.mod': 'module github.com/fes-system/fes/sources/software/appliance\n\ngo 1.26.5\n'})
            with mock.patch.object(fes_platform.subprocess, 'check_output', return_value='/selected/go1.26.5\n') as probe, mock.patch.object(fes_platform.subprocess, 'run') as compile_go, mock.patch.object(appliance, 'validate_static_arm', return_value='a' * 64):
                self.assertEqual(fes_platform.build_kit_software(root, fogcast, {}), 'a' * 64)
            self.assertEqual(probe.call_args.args[0], ['go', 'env', 'GOROOT'])
            packages = [call.args[0][-1] for call in compile_go.call_args_list]
            self.assertEqual(packages, ['./cmd/fes-kit-software', './cmd/fes-bluetooth'])
            self.assertEqual(compile_go.call_args.args[0][0], '/selected/go1.26.5/bin/go')
            self.assertEqual(compile_go.call_args.kwargs['env']['GOTOOLCHAIN'], 'local')

    def test_aarch64_supervisor_and_bluetooth_use_explicit_cpu_and_validator(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            write_tree(root / 'platform', {'go.mod': 'module github.com/fes-system/fes/platform\n\ngo 1.26.5\n'})
            fogcast = write_tree(root / 'sources/FogCast', {'appliance/go.mod': 'module github.com/fes-system/fes/sources/software/appliance\n\ngo 1.26.5\n'})
            with mock.patch.object(fes_platform.subprocess, 'check_output', return_value='/selected/go1.26.5\n'), \
                 mock.patch.object(fes_platform.subprocess, 'run') as compile_go, \
                 mock.patch.object(appliance, 'validate_static_arm', return_value='a' * 64) as validate:
                self.assertEqual(fes_platform.build_kit_software(root, fogcast, {'GOARM': '5'}, 'aarch64'), 'a' * 64)
            self.assertEqual(len(compile_go.call_args_list), 2)
            for call in compile_go.call_args_list:
                self.assertEqual(call.kwargs['env']['GOARCH'], 'arm64')
                self.assertEqual(call.kwargs['env']['GOARM64'], 'v8.0')
                self.assertNotIn('GOARM', call.kwargs['env'])
                self.assertTrue(call.args[0][-2].endswith('-linux-aarch64'))
            self.assertEqual([call.args[1] for call in validate.call_args_list], ['aarch64', 'aarch64'])
            with self.assertRaises(ValueError):
                fes_platform.build_kit_software(root, fogcast, {}, '../escape')

    def test_aarch64_os_select_builds_fes_os_select_binary(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            write_tree(root / 'platform', {'go.mod': 'module github.com/fes-system/fes/platform\n\ngo 1.26.5\n'})
            fogcast = write_tree(root / 'sources/FogCast', {'appliance/go.mod': 'module github.com/fes-system/fes/sources/software/appliance\n\ngo 1.26.5\n'})
            with mock.patch.object(fes_platform.subprocess, 'check_output', return_value='/selected/go1.26.5\n'), \
                 mock.patch.object(fes_platform.subprocess, 'run') as compile_go, \
                 mock.patch.object(appliance, 'validate_static_arm', return_value='b' * 64) as validate:
                self.assertEqual(fes_platform.build_os_select(root, fogcast, {'GOARM': '5'}), 'b' * 64)
            compile_go.assert_called_once()
            call = compile_go.call_args
            self.assertEqual(call.args[0][-1], './cmd/fes-os-select')
            self.assertTrue(call.args[0][-2].endswith('fes-os-select-linux-aarch64'))
            self.assertEqual(call.kwargs['env']['GOARCH'], 'arm64')
            self.assertEqual(call.kwargs['env']['GOARM64'], 'v8.0')
            self.assertNotIn('GOARM', call.kwargs['env'])
            validate.assert_called_once()
            self.assertEqual(validate.call_args.args[1], 'aarch64')
