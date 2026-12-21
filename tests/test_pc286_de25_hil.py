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
        with tempfile.TemporaryDirectory() as td:
            d = Path(td)
            (d / 'kit').mkdir()
            (d / 'shell').write_bytes(b'shell')
            (d / 'disk').write_bytes(b'disk')
            runner = object.__new__(MODULE.Pc286Runner)
            runner.D, runner.shell, runner.disk = d, d / 'shell', d / 'disk'
            runner.disk_sha = 'b' * 64
            runner.game, runner.marker, runner.already_staged = 'pc286-mock', 'pc286abc123', True
            runner.claim_lease = lambda *a: 'lease'
            runner.stop_lease_renewal = lambda: None
            runner.log = lambda *a: None
            state = {'screen': 'C:\\>', 'line': '', 'file': '', 'switches': 0, 'pending': 0,
                     'stops': 0, 'rejected_old_generation': False, 'status_requests': 0}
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
                if path == '/v1/display/frame?source=auto&format=png':
                    generation = state['switches']
                    if state['pending']:
                        state['pending'] -= 1
                        if state['pending'] == 2:
                            state['rejected_old_generation'] = runner.marker in state['screen']
                            generation -= 1
                        elif state['pending'] == 0:
                            state['screen'] = 'C:\\>'
                    # The accepted source is a displayed frame. A raw-only
                    # capture can race even while scanout is working.
                    meta = {'x-fes-core-id': 'fes.pc286', 'x-fes-package-id': package,
                            'x-fes-core-generation': str(generation), 'x-fes-frame-source': 'display',
                            'x-fes-frame-sequence': '42'}
                    return 200, meta, b'\x89PNG\r\n\x1a\nmock'
                raise AssertionError((method, path))

            runner.http_req = http

            def run(command, **_kwargs):
                if command[0] == 'tesseract':
                    if state['pending'] == 2:
                        raise AssertionError('stale generation was sent to OCR')
                    return SimpleNamespace(returncode=0, stderr=b'', stdout=state['screen'].encode())
                raise AssertionError(command)

            def grab(_video, path):
                path.write_bytes(b'fake')
                return True

            with patch.object(MODULE.time, 'sleep', lambda _: None), patch.object(MODULE.subprocess, 'run', run), patch.object(MODULE, 'grab', grab):
                result = runner.exercise_tamago_http('http://mock', 'token', None, None)
            self.assertEqual((state['switches'], state['stops']), (2, 2))
            self.assertTrue(state['rejected_old_generation'])
            self.assertGreaterEqual(state['status_requests'], 2)
            self.assertTrue(result['checks']['physical_hdmi'])
            self.assertEqual(result['checks']['launch_2']['screen_marker'], runner.marker)
            files = list((d / 'kit').glob('*-metadata.json'))
            self.assertTrue(files)
            self.assertEqual(json.loads(files[0].read_text())['x-fes-frame-source'], 'display')


if __name__ == '__main__':
    unittest.main()
