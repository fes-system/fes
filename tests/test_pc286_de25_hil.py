"""Exercise the PC286 DE25 acceptance driver without touching a kit."""
import importlib.util
import json
from pathlib import Path
from types import SimpleNamespace
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
SPEC = importlib.util.spec_from_file_location('pc286_de25_hil', ROOT / 'scripts/powerboat/verify_pc286_pr_shell.py')
MODULE = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(MODULE)


class Pc286DE25AcceptanceTests(unittest.TestCase):
    def test_marker_allows_observed_ocr_edits_but_not_unrelated_text(self):
        marker = 'pc286ae0ee826'
        self.assertTrue(MODULE.screen_contains_marker(r'C:\>echo pe28bae0ee826>FES286.TXT', marker))
        self.assertTrue(MODULE.screen_contains_marker('pe2865d234?fc', 'pc2865d2347fc'))
        self.assertTrue(MODULE.screen_contains_marker('ecape2868b1f2a2adfee286', 'pc2868b1f2a2a'))
        self.assertTrue(MODULE.screen_contains_marker('pe286d9b2f838', 'pc286d9b2f838'))
        self.assertFalse(MODULE.screen_contains_marker(r'C:\> another unrelated value', marker))
        self.assertFalse(MODULE.screen_contains_marker('pc286xxxee826', marker))
        self.assertFalse(MODULE.screen_contains_marker('pc286ae\n0ee826', marker))
        self.assertFalse(MODULE.screen_contains_marker('short', 'short'))

    def test_half_size_ocr_can_recognize_a_marker_missed_at_capture_size(self):
        with tempfile.TemporaryDirectory() as td:
            frame = Path(td) / 'screen.png'
            frame.write_bytes(b'capture')
            calls = []

            def run(command, **_kwargs):
                calls.append(command)
                if command[0] == 'ffmpeg':
                    Path(command[-1]).write_bytes(b'scaled')
                    return SimpleNamespace(returncode=0, stdout=b'', stderr=b'')
                text = b'pe286d9b2f838' if command[1].endswith('-half.png') else b'unreadable'
                return SimpleNamespace(returncode=0, stdout=text, stderr=b'')

            with patch.object(MODULE.subprocess, 'run', run):
                text = MODULE.ocr_frame(frame)
            self.assertTrue(MODULE.screen_contains_marker(text, 'pc286d9b2f838'))
            self.assertEqual(sum(call[0] == 'ffmpeg' for call in calls), 2)

    def test_guest_startup_error_is_distinct_from_a_command_prompt(self):
        self.assertEqual(MODULE.guest_startup_error('Bad or missing Command Interpreter'), 'a missing command interpreter')
        self.assertEqual(MODULE.guest_startup_error('No bootable disk. Select a bootable ATA image and restart.'), 'no bootable disk')
        self.assertFalse(MODULE.guest_startup_error('C:\\>'))

    def test_idle_prompt_rejects_the_echoed_startup_command(self):
        for text in (r'C:\>C:\DOS\SMARTDRV.EXE /X', r'C:N>C:NDOSNSMARTDRY. EXE /X',
                     r'C:\>type fes286.txt'):
            with self.subTest(text=text):
                self.assertFalse(MODULE.dos_prompt_ready(text))
        for text in (r'C:\>', r'C\>', r'Ci\>', r'C:N>', 'C:\\>_'):
            with self.subTest(text=text):
                self.assertTrue(MODULE.dos_prompt_ready(text))

    def test_prompt_can_be_read_by_sparse_text_ocr(self):
        with tempfile.TemporaryDirectory() as td:
            frame = Path(td) / 'screen.png'
            frame.write_bytes(b'capture')

            def run(command, **_kwargs):
                if command[0] == 'ffmpeg':
                    Path(command[-1]).write_bytes(b'scaled')
                    return SimpleNamespace(returncode=0, stdout=b'', stderr=b'')
                text = b'C\\>' if command[1].endswith('-prompt.png') and command[-2:] == ['--psm', '12'] else b'Cs)'
                return SimpleNamespace(returncode=0, stdout=text, stderr=b'')

            with patch.object(MODULE.subprocess, 'run', run):
                self.assertTrue(MODULE.dos_prompt_ready(MODULE.ocr_frame(frame)))

    def test_restore_snapshot_waits_for_a_stable_free_lease(self):
        with tempfile.TemporaryDirectory() as td:
            runner = object.__new__(MODULE.Pc286Runner)
            runner.D = Path(td)
            (runner.D / 'kit').mkdir()
            states = iter(('maintenance', 'free', 'maintenance', 'free', 'free', 'free'))
            recorded = []

            def snapshot(_runner, name, _token, tries):
                recorded.append(name)
                p = runner.D / 'kit' / f'snapshot-{name}.json'
                p.write_text(json.dumps({'lease': {'state': next(states)}}))
                return p

            with patch.object(MODULE.base.Runner, 'snapshot', snapshot), patch.object(MODULE.time, 'sleep', lambda _: None):
                final = runner.snapshot('post-1', 'token')
            self.assertEqual(len(recorded), 6)
            self.assertEqual(json.loads(final.read_text())['lease']['state'], 'free')
            self.assertTrue((runner.D / 'kit/snapshot-post-1-lease-01.json').exists())

    def test_restore_snapshot_fails_closed_when_lease_stays_held(self):
        with tempfile.TemporaryDirectory() as td:
            runner = object.__new__(MODULE.Pc286Runner)
            runner.D = Path(td)
            (runner.D / 'kit').mkdir()

            def snapshot(_runner, name, _token, tries):
                p = runner.D / 'kit' / f'snapshot-{name}.json'
                p.write_text(json.dumps({'lease': {'state': 'maintenance'}}))
                return p

            with patch.object(MODULE.base.Runner, 'snapshot', snapshot), patch.object(MODULE.time, 'sleep', lambda _: None), patch.object(MODULE.time, 'monotonic', side_effect=(0, 1, 2, 181)):
                with self.assertRaisesRegex(RuntimeError, 'did not remain free'):
                    runner.snapshot('post-2', 'token')
            self.assertFalse((runner.D / 'kit/snapshot-post-2.json').exists())

    def test_preflight_validates_existing_stage_with_busybox_tools(self):
        with tempfile.TemporaryDirectory() as td:
            d = Path(td)
            (d / 'kit').mkdir()
            (d / 'disk').write_bytes(b'disk')
            runner = object.__new__(MODULE.Pc286Runner)
            runner.D, runner.disk, runner.disk_sha = d, d / 'disk', 'b' * 64
            calls = []

            def ssh(command, timeout):
                calls.append(command)
                if 'ls -a' in command:
                    return '.\n..\n' + runner.disk_sha + '.img\n'
                self.assertIn('wc -c < ', command)
                self.assertNotIn('stat ', command)
                return '4\n' + runner.disk_sha + '  staged.img\n'

            runner.kssh_text = ssh
            self.assertTrue(runner.storage_preflight())
            self.assertEqual(len(calls), 2)
            recorded = json.loads((d / 'kit/staging-preflight.json').read_text())
            self.assertTrue(recorded['disk_already_staged'])

    def test_preflight_refuses_a_mismatched_existing_stage(self):
        with tempfile.TemporaryDirectory() as td:
            d = Path(td)
            (d / 'kit').mkdir()
            (d / 'disk').write_bytes(b'disk')
            runner = object.__new__(MODULE.Pc286Runner)
            runner.D, runner.disk, runner.disk_sha = d, d / 'disk', 'b' * 64
            runner.kssh_text = lambda command, timeout: (
                runner.disk_sha + '.img\n' if 'ls -a' in command else '4\n' + 'c' * 64 + '  staged.img\n'
            )
            with self.assertRaisesRegex(RuntimeError, 'existing staged disk differs'):
                runner.storage_preflight()

    def test_guest_save_and_relaunch_use_current_display_frame(self):
        self._exercise_guest_save(network_only=False)

    def test_network_diagnostic_uses_display_without_physical_capture(self):
        self._exercise_guest_save(network_only=True)

    def _exercise_guest_save(self, network_only):
        with tempfile.TemporaryDirectory() as td:
            d = Path(td)
            (d / 'kit').mkdir()
            (d / 'shell').write_bytes(b'shell')
            (d / 'disk').write_bytes(b'disk')
            runner = object.__new__(MODULE.Pc286Runner)
            runner.D, runner.shell, runner.disk = d, d / 'shell', d / 'disk'
            runner.disk_sha = 'b' * 64
            runner.game, runner.marker, runner.already_staged = 'pc286-mock', 'pc286abc12345', True
            runner.network_only = network_only
            runner.claim_lease = lambda *a: 'lease'
            runner.stop_lease_renewal = lambda: None
            runner.log = lambda *a: None
            state = {'screen': 'C:\\>', 'line': '', 'file': '', 'switches': 0, 'pending': 0,
                     'stops': 0, 'rejected_old_generation': False, 'status_requests': 0,
                     'startup_seen': False, 'startup_done': False}
            package = 'a' * 64

            def respond(value):
                return 200, {}, json.dumps(value).encode()

            def http(_url, _token, method, path, body=None, headers=None, timeout=None):
                if path == '/v1/hdmi-pr-shells' and method == 'POST':
                    return respond({'bundle': {'package_id': package, 'personas': ['pc286']}, 'created': True})
                if path.startswith('/v1/hdmi-pr-shells/') and method == 'DELETE':
                    return 204, {}, b''
                if path == '/v1/status':
                    return respond({'core_package': {'persistence_mode': 'persistent', 'core_id': 'fes.pc286',
                                                      'package_id': package, 'generation': state['switches']}})
                if path == '/v1/session/cpu-hdmi':
                    assert headers['X-FogCast-Package-ID'] == package
                    assert headers['X-FogCast-Core-Generation'] == str(state['switches'])
                    state['status_requests'] += 1
                    return respond({'state': 'running', 'frames_presented': 1})
                if path == '/v1/development/reboot':
                    return respond({'state': 'idle'})
                if path == '/v1/session/hdmi-pr-shell':
                    action = json.loads(body)['action']
                    if action == 'start':
                        return respond({'active': True, 'poisoned': False})
                    if action == 'switch':
                        state['switches'] += 1
                        if state['switches'] == 2:
                            state['pending'] = 3
                        return respond({'core_running': True, 'active_core_id': 'fes.pc286', 'poisoned': False})
                    if action == 'stop_to_idle':
                        state['stops'] += 1
                        return respond({'core_running': False, 'active_persona': 'idle', 'poisoned': False})
                    if action == 'shutdown':
                        return respond({'active': False, 'poisoned': False})
                if path == '/v1/development/input/keyboard':
                    if state['switches'] == 2 and not state['startup_done']:
                        raise AssertionError('input sent before DOS startup finished')
                    key = json.loads(body)
                    k = key['key']
                    if k == 'enter':
                        line, state['line'] = state['line'], ''
                        if line.startswith('echo '):
                            state['file'] = line[5:].split('>', 1)[0]
                            state['screen'] = 'C:\\>' + line + '\nC:\\>'
                        elif line == 'cls':
                            state['screen'] = 'C:\\>'
                        elif line == 'type fes286.txt':
                            state['screen'] = 'C:\\>' + line + '\n' + state['file'] + '\nC:\\>'
                        else:
                            raise AssertionError('unexpected command ' + line)
                    else:
                        state['line'] += ' ' if k == 'space' else ('>' if k == 'period' and key.get('modifiers') == 2 else k)
                    return respond({})
                wanted_source = 'display' if network_only else 'auto'
                if path == f'/v1/display/frame?source={wanted_source}&format=png':
                    generation = state['switches']
                    if state['pending']:
                        state['pending'] -= 1
                        if state['pending'] == 2:
                            state['rejected_old_generation'] = runner.marker in state['screen']
                            generation -= 1
                        elif state['pending'] == 1:
                            state['screen'] = 'C:\\>C:\\DOS\\SMARTDRV.EXE /X'
                            state['startup_seen'] = True
                        elif state['pending'] == 0:
                            state['screen'] = 'C:\\>'
                            state['startup_done'] = True
                    # The accepted source is a displayed frame. A raw-only
                    # capture can race even while scanout is working.
                    meta = {'x-fes-core-id': 'fes.pc286', 'x-fes-package-id': package,
                            'x-fes-core-generation': str(generation), 'x-fes-frame-source': 'display',
                            'x-fes-frame-sequence': '42'}
                    return 200, meta, b'\x89PNG\r\n\x1a\nmock'
                raise AssertionError((method, path))

            runner.http_req = http

            def run(command, **_kwargs):
                if command[0] == 'ffmpeg':
                    Path(command[-1]).write_bytes(b'scaled')
                    return SimpleNamespace(returncode=0, stderr=b'', stdout=b'')
                if command[0] == 'tesseract':
                    if state['pending'] == 2:
                        raise AssertionError('stale generation was sent to OCR')
                    if 'tessedit_char_whitelist=0123456789abcdefp' in command:
                        state['marker_ocr'] = state.get('marker_ocr', 0) + 1
                    return SimpleNamespace(returncode=0, stderr=b'', stdout=state['screen'].encode())
                raise AssertionError(command)

            def grab(_video, path):
                self.assertFalse(network_only, 'network diagnostic opened a physical capture')
                path.write_bytes(b'fake')
                return True

            with patch.object(MODULE.time, 'sleep', lambda _: None), patch.object(MODULE.subprocess, 'run', run), patch.object(MODULE, 'grab', grab):
                result = runner.exercise_fesos_http('http://mock', 'token', None, None)
            self.assertEqual((state['switches'], state['stops']), (2, 2))
            self.assertTrue(state['rejected_old_generation'])
            self.assertTrue(state['startup_seen'])
            self.assertGreaterEqual(state['status_requests'], 2)
            self.assertGreater(state.get('marker_ocr', 0), 0)
            if network_only:
                self.assertNotIn('physical_hdmi', result['checks'])
                self.assertEqual(result['checks']['video_scope'], 'network-display')
            else:
                self.assertTrue(result['checks']['physical_hdmi'])
                self.assertEqual(result['checks']['video_scope'], 'physical-hdmi')
            self.assertEqual(result['checks']['launch_2']['screen_marker'], runner.marker)
            files = list((d / 'kit').glob('*-metadata.json'))
            self.assertTrue(files)
            self.assertEqual(json.loads(files[0].read_text())['x-fes-frame-source'], 'display')


if __name__ == '__main__':
    unittest.main()
