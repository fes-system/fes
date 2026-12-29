import ast
import io
import os
from pathlib import Path
import subprocess
import tempfile
import time
import unittest
from unittest import mock
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parents[1]


class CaptureErrorTest(unittest.TestCase):
    def test_arcade_core_frames_use_raw_even_when_hdmi_is_selected(self):
        shell = (ROOT / 'scripts/powerboat/hil-de25-core.sh').read_text()
        marker = 'python3 - "$SMOKE_DRIVER" <<\'PY\''
        start = shell.index('\n', shell.index(marker)) + 1
        patcher = ast.parse(shell[start:shell.index('\nPY\n', start)])
        assignment = next(node for node in patcher.body if isinstance(node, ast.Assign)
                          and any(isinstance(t, ast.Name) and t.id == 'http_grab_wrapper' for t in node.targets))
        with tempfile.TemporaryDirectory() as tmp:
            physical = mock.Mock(return_value='physical')
            scope = {'grab': physical, 'VID': '/dev/video0', 'ORIGIN': 'http://kit',
                     'FR': Path(tmp), 'os': os, 'time': time, 'subprocess': subprocess, 'log': mock.Mock()}
            exec(ast.literal_eval(assignment.value), scope)
            opener = mock.Mock()
            opener.open.side_effect = OSError('capture unavailable')
            with mock.patch.dict(os.environ, {'C_CORE_ID': 'mister.sprint1'}), \
                    mock.patch.object(urllib.request, 'build_opener', return_value=opener), \
                    mock.patch.object(time, 'sleep'):
                self.assertEqual(scope['grab']('00-home'), 'physical')
                self.assertIsNone(scope['grab']('10-core'))
                self.assertIsNone(scope['grab']('11-core'))
            self.assertEqual(physical.call_count, 1)
            self.assertTrue(opener.open.called)
            for call in opener.open.call_args_list:
                self.assertEqual(call.args[0].full_url, 'http://kit/api/v1/session/frame?source=raw&format=png')

    def test_http_error_body_is_logged_and_bounded(self):
        shell = (ROOT / 'scripts/powerboat/hil-de25-core.sh').read_text()
        marker = 'python3 - "$SMOKE_DRIVER" <<\'PY\''
        start = shell.index('\n', shell.index(marker)) + 1
        patcher = ast.parse(shell[start:shell.index('\nPY\n', start)])
        assignment = next(node for node in patcher.body if isinstance(node, ast.Assign)
                          and any(isinstance(t, ast.Name) and t.id == 'http_grab_wrapper' for t in node.targets))
        wrapper = ast.literal_eval(assignment.value)
        with tempfile.TemporaryDirectory() as tmp:
            log = mock.Mock()
            scope = {'grab': mock.Mock(), 'VID': 'http://localhost/frame', 'ORIGIN': 'http://localhost',
                     'FR': Path(tmp), 'os': os, 'time': time, 'subprocess': subprocess, 'log': log}
            exec(wrapper, scope)
            opener = mock.Mock()
            for status in (500, 409):
                with self.subTest(status=status):
                    log.reset_mock()
                    def fail(*args, **kwargs):
                        raise urllib.error.HTTPError('http://localhost/frame', status, 'failure', None,
                                                     io.BytesIO(b'capture did not complete ' + b'x' * 2000))
                    opener.open.side_effect = fail
                    with mock.patch.object(urllib.request, 'build_opener', return_value=opener), mock.patch.object(time, 'sleep'):
                        self.assertIsNone(scope['grab']('10-core'))
                    self.assertEqual(log.call_count, 7)  # six failures and final capture summary
                    detail = log.call_args_list[0].args
                    self.assertIn(f'HTTP Error {status}', detail[2])
                    self.assertTrue(detail[3].startswith('capture did not complete'))
                    self.assertEqual(len(detail[3]), 1024)


if __name__ == '__main__':
    unittest.main()
