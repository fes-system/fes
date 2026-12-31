"""Exercise the Dreamcast dry audio opt-in without running Quartus."""

from contextlib import ExitStack, nullcontext, redirect_stderr, redirect_stdout
from inspect import signature
from io import StringIO
from pathlib import Path
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import build as dreamcast

# managed.py also runs as a script. Restore only its sibling alias so
# all other imports retain their identity in the shared test interpreter.
_missing = object()
_previous_build = sys.modules.get('build', _missing)
sys.modules['build'] = dreamcast
try:
    from boards.de25nano.dreamcast import managed
finally:
    if _previous_build is _missing:
        sys.modules.pop('build', None)
    else:
        sys.modules['build'] = _previous_build


class ManagedDryAudio(unittest.TestCase):
    def arguments(self, action, stereo=True, extra=()):
        flags = ['--wip', '--native-aica', '--aica-sdram', '--aica-audio'] if stereo else []
        return [action, '--output', 'unused', '--vendor-archive', 'unused', *flags, *extra]

    def test_only_ordinary_build_packages_the_dry_audio_profile(self):
        for action in ('project', 'synth', 'build'):
            with self.subTest(action=action):
                args = managed.parse_args(self.arguments(action))
                self.assertEqual(args.package, action == 'build')
                self.assertTrue(args.gdrom and args.live_video and args.aica_sdram and args.aica_audio)
        self.assertTrue(managed.parse_args(self.arguments('build', False, ['--wip'])).package)
        self.assertFalse(managed.parse_args(self.arguments('build', False)).package)
        with redirect_stderr(StringIO()), self.assertRaises(SystemExit):
            managed.parse_args(self.arguments('synth', extra=['--package']))

    def test_wet_allowed_only_as_project_or_synthesis(self):
        wet = ['--aica-wet-dsp']
        for action in ('project', 'synth'):
            args = managed.parse_args(self.arguments(action, extra=wet))
            self.assertTrue(args.aica_wet_dsp)
            self.assertFalse(args.package)
        for args in (self.arguments('build', extra=wet), self.arguments('synth', extra=wet + ['--package'])):
            with self.subTest(args=args), redirect_stderr(StringIO()), self.assertRaises(SystemExit):
                managed.parse_args(args)
        args = managed.parse_args(self.arguments('synth', extra=wet))
        args.package = True
        with patch.object(managed.menu, 'require_clean_source') as preflight:
            with self.assertRaisesRegex(ValueError, 'wet DSP supports project and synthesis only'):
                managed.build(args, None, None, None)
            preflight.assert_not_called()

    def test_package_recomputes_same_audio_record_and_obeys_admission(self):
        for allowed in (False, True):
            with self.subTest(admitted=allowed), tempfile.TemporaryDirectory() as temp, ExitStack() as stack:
                root = Path(temp)
                output = root / 'out'
                selected = output / 'managed'
                project = selected / 'combined/hps/project'
                local = project / 'dreamcast'
                local.mkdir(parents=True)
                (project.parent / 'linux-boot.core.rbf').write_bytes(b'diagnostic test fixture')
                tools = {'quartus': root / 'quartus_sh', 'qsys': root / 'qsys-script'}
                hps = SimpleNamespace(run_logged=lambda *_, **__: None)
                scanout = SimpleNamespace(generate=lambda *_, **__: None, compile_project=lambda *_, **__: None)
                identity = {'quartus': '26.3 sha256:0000'}
                record = b'{"parameters": {}, "source_inputs": {}}'
                query = {'clock': 'dreamcast_guest|fabric_pll|machine_pll_outclk0'}
                clock_checks = [{'clock': clock, 'type': kind} for clock in
                                (query['clock'], 'dreamcast_guest|fabric_pll|machine_pll_outclk1', 'DRAM_CLK')
                                for kind in ('Setup', 'Hold')]
                baseline = {'all_reported_timing_pass': True, 'timing_checks': clock_checks}
                replacements = ((managed, 'ROOT', root), (managed.dreamcast, 'quartus_lease', lambda *_, **__: nullcontext()))
                for obj, attr, value in replacements:
                    stack.enter_context(patch.object(obj, attr, value))
                for obj, attr, value in (
                    (managed.menu, 'authenticate_tools', (tools, identity)),
                    (managed.menu, 'execution_inputs', {}),
                    (managed.menu, 'controlled_environment', nullcontext()),
                    (managed, 'build_identity', 'identity'),
                    (managed, 'prepare', (scanout, selected, None, hps, None, local)),
                    (managed.dreamcast, 'make_ip', None),
                    (managed, 'verify_mmu_cam_inputs', None),
                    (managed, 'verify_gdrom_copy_publish_inputs', {}),
                    (managed, 'verify_holly_reciprocal_inputs', None),
                    (managed, 'verify_gdrom_route', None), (managed.signoff, 'verify_project_sources', None),
                    (managed.menu.async_inputs, 'collect', 'review'), (managed.signoff, 'collect', None),
                    (managed, 'package_manifest', 'manifest'),
                ):
                    stack.enter_context(patch.object(obj, attr, return_value=value))
                homes = []
                real_environment = managed.menu.execution_environment
                license_file = root / 'selected-license.dat'
                license_file.write_bytes(b'license fixture')

                def execution_environment(home, selected_tools, **kwargs):
                    homes.append(home)
                    env = real_environment(home, selected_tools, **kwargs)
                    self.assertEqual(Path(env['LM_LICENSE_FILE']).read_bytes(), b'license fixture')
                    (home / '.quartus').mkdir()
                    (home / '.quartus/preferences').write_bytes(b'test fixture')
                    return env

                def clean_source(*_args, **_kwargs):
                    self.assertFalse(any(home.exists() for home in homes),
                                     'temporary tool HOME still lives in checkout at source recheck')
                    return 'repository', 'revision'

                stack.enter_context(patch.object(managed.menu, 'execution_environment',
                                                 side_effect=execution_environment))
                stack.enter_context(patch.object(managed.menu, 'require_clean_source',
                                                 side_effect=clean_source))
                record_args = signature(managed.build_record)
                records = stack.enter_context(patch.object(managed, 'build_record', return_value=record))
                export = stack.enter_context(patch.object(managed, 'export_package', return_value='package.rbf'))
                timing = stack.enter_context(patch.object(managed.menu, 'timing_evidence', side_effect=(
                    baseline, {'package_timing_admission': allowed})))
                args = managed.parse_args(self.arguments('build', extra=['--license-file', str(license_file)]))
                if allowed:
                    with redirect_stdout(StringIO()):
                        managed.build(args, scanout, root / 'vendor.zip', output)
                    self.assertEqual(records.call_count, 2)
                    staged, packaged = (record_args.bind(*call.args, **call.kwargs)
                                        for call in records.call_args_list)
                    staged.apply_defaults()
                    packaged.apply_defaults()
                    self.assertEqual(staged.arguments, packaged.arguments)
                    export.assert_called_once()
                else:
                    with self.assertRaisesRegex(ValueError, 'did not admit a package'):
                        managed.build(args, scanout, root / 'vendor.zip', output)
                    export.assert_not_called()
                self.assertEqual(len(homes), 1)
                self.assertFalse(homes[0].exists())
                for call in records.call_args_list:
                    self.assertIs(call.kwargs['aica_audio'], True)
                    self.assertIs(call.kwargs['aica_wet_dsp'], False)
                self.assertEqual(timing.call_args_list[-1].kwargs, {'async_review': 'review'})
