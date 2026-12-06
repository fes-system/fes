"""Check which Lode Runner results authorize a pass or trigger the sustained run."""
from argparse import Namespace
from contextlib import contextmanager
from datetime import datetime, timezone
import fcntl
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import kit_support
from lode_live import capture_run, cli, routine_acceptance


PASS = {'verdict': 'PASS', 'frozen_control': 'WITHHELD'}
WITHHELD = {'verdict': 'WITHHELD'}


class RoutineAcceptanceTests(unittest.TestCase):
    def run_policy(self, verdicts, *, sustained=False, reused=None):
        with tempfile.TemporaryDirectory() as output:
            args = Namespace(out=Path(output), sustained=sustained)
            launches = []

            def launch(trial):
                n = len(launches) + 1
                launches.append(trial.out.name)
                capture = trial.out / 'capture'
                capture.mkdir()
                flight_id = 'flight-1' if reused == 'flight' else f'flight-{n}'
                generation = 1 if reused == 'generation' else n
                (capture / 'launch.json').write_text(json.dumps({
                    'id': 'library-session', 'flight_id': flight_id,
                    'core_package': {'generation': generation},
                }))
                return [], (104, 15)

            with patch('lode_live.lode_verdict', side_effect=verdicts):
                result = routine_acceptance(args, launch)
            return result, launches

    def test_two_milestones_pass_without_sustained_play(self):
        result, launches = self.run_policy([PASS, PASS])
        self.assertEqual((result['verdict'], result['lane']), ('PASS', 'milestone'))
        self.assertEqual(launches, ['milestone-1', 'milestone-2'])

    def test_incomplete_second_milestone_starts_two_fresh_sustained_runs(self):
        result, launches = self.run_policy([PASS, WITHHELD, PASS, PASS])
        self.assertEqual((result['verdict'], result['lane']), ('PASS', 'sustained'))
        self.assertEqual(launches, ['milestone-1', 'milestone-2', 'sustained-1', 'sustained-2'])
        self.assertEqual(result['cohorts'][0]['attempts'][1]['verdict'], 'WITHHELD')

    def test_sustained_mode_runs_the_full_lane_directly(self):
        result, launches = self.run_policy([PASS, PASS], sustained=True)
        self.assertEqual(result['lane'], 'sustained')
        self.assertEqual(launches, ['sustained-1', 'sustained-2'])

    def test_incomplete_sustained_run_withholds_acceptance(self):
        result, launches = self.run_policy([WITHHELD, WITHHELD, PASS])
        self.assertEqual(result['verdict'], 'INCONCLUSIVE')
        self.assertEqual(launches, ['milestone-1', 'sustained-1', 'sustained-2'])

    def test_failed_or_missing_frozen_control_stops_before_fallback(self):
        for result in ({'verdict': 'PASS'}, {'verdict': 'WITHHELD', 'frozen_control': 'FAIL'}):
            with self.subTest(result=result):
                final, launches = self.run_policy([result])
                self.assertEqual(final['verdict'], 'FAIL')
                self.assertEqual(launches, ['milestone-1'])

    def test_reused_flight_or_generation_is_rejected(self):
        for reused in ('flight', 'generation'):
            with self.subTest(reused=reused), self.assertRaisesRegex(RuntimeError, 'fresh flight'):
                self.run_policy([PASS, PASS], reused=reused)


class KitClaimTests(unittest.TestCase):
    def test_lock_race_keeps_existing_claim_and_returns_retryable_status(self):
        with tempfile.TemporaryDirectory() as output:
            root = Path(output)
            status = root / 'kitA-STATUS.md'
            original = '## KIT A FREE\n'
            status.write_text(original)
            args = Namespace(kit='A')
            with (root / 'kitA.lock').open('a') as lock:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                with patch.multiple(kit_support, STATUS=root, LOCKS=root), self.assertRaises(kit_support.KitBusy):
                    with kit_support.kit_claim(args, 'test'):
                        self.fail('claimed a locked kit')
            self.assertEqual(status.read_text(), original)
        with patch('lode_live.main', side_effect=kit_support.KitBusy('locked')):
            self.assertEqual(cli(), 75)


class CaptureOrderTests(unittest.TestCase):
    @staticmethod
    def session(identifier='session-1', flight='11111111-1111-4111-8111-111111111111'):
        return {'id': identifier, 'flight_id': flight, 'game_id': 'lode-runner',
                'target': 'test-kit', 'target_id': 'target-1',
                'state': 'active', 'core_package': {
                    'core_id': 'fes.c64', 'package_id': 'a' * 64, 'generation': 1,
                }}

    def run_capture(self, *, sustained=False, current=None, startup_ready=False, launch_error=False,
                    stale_stop=False, events=None, stop_requests=None, cleanup_records=None):
        events = [] if events is None else events
        stop_requests = [] if stop_requests is None else stop_requests
        cleanup_records = [] if cleanup_records is None else cleanup_records
        launch_session = self.session()

        class Host:
            def cli(_self, op, *_):
                events.append(op)
                if op == 'launch':
                    if launch_error:
                        raise RuntimeError('launch failed')
                    return launch_session
                return {}

            def api(_self, path, data=None, method=None, **_kwargs):
                if path == '/api/v1/session/input':
                    return {'state': 'attached', 'ready': True, 'session_id': 'input'}
                if path == '/api/v1/session':
                    return current if current is not None else launch_session
                if path == '/api/v1/session/stop':
                    events.append('stop-api')
                    stop_requests.append({'path': path, 'data': data, 'method': method})
                    if stale_stop:
                        raise kit_support.HostAPIError(
                            path, 409, '{"error":{"code":"SESSION_CHANGED","message":"session changed"}}')
                    return {}
                raise AssertionError(f'unexpected host API path: {path}')

        class Controller:
            def release(_self):
                events.append('release')

        @contextmanager
        def recorder(_directory, fps, *_args, **_kwargs):
            events.append(f'capture-{fps}')
            yield Namespace(fps=fps, latest=lambda: 0)

        ready = {'first': 1, 'confirmed': 2} if startup_ready else {'first': None, 'confirmed': None}
        original_save = kit_support.save

        def record_save(path, value):
            if Path(path).name == 'cleanup.json':
                cleanup_records.append(value)
            return original_save(path, value)

        with tempfile.TemporaryDirectory() as output:
            args = Namespace(kit='A', out=Path(output), sustained=sustained, rom=Path('rom'))
            with patch('lode_live.record_frames', recorder), patch('lode_live.kit.require_claim'), \
                    patch('lode_live.kit.wait_free', side_effect=lambda _client: events.append('wait-free')), \
                    patch('lode_live.kit.save', side_effect=record_save), patch('lode_live.C64Input', return_value=Controller()), \
                    patch('lode_live.BasicScreen'), \
                    patch('lode_live.signal_status', return_value={}), patch('lode_live.observe_basic', return_value=ready), \
                    patch('lode_live.first_visible', return_value=2), \
                    patch('lode_live.run_sequence', return_value=([], (104, 15))):
                result = capture_run(Host(), None, None, 'owner', 'game', 'a' * 64, args)
        return events, result

    def test_sustained_capture_opens_after_the_core_takes_the_display_and_cleans_up_same_session(self):
        for sustained, expected in ((False, ['capture-60', 'launch', 'release', 'stop-api', 'wait-free']),
                                    (True, ['launch', 'capture-20', 'release', 'stop-api', 'wait-free'])):
            with self.subTest(sustained=sustained):
                events, (result, offset) = self.run_capture(sustained=sustained)
                self.assertEqual(events, expected)
                self.assertEqual(result['stage'], 'basic_timeout')
                self.assertIsNone(offset)

    def test_cleanup_stop_is_bound_to_launch_receipt_and_stale_rejection_is_not_retried(self):
        events = []
        stop_requests = []
        cleanup_records = []
        with self.assertRaisesRegex(RuntimeError, 'session changed'):
            self.run_capture(startup_ready=True, stale_stop=True, events=events,
                             stop_requests=stop_requests, cleanup_records=cleanup_records)

        self.assertEqual(len(stop_requests), 1)
        stop = stop_requests[0]
        self.assertEqual((stop['path'], stop['method']), ('/api/v1/session/stop', 'POST'))
        body = stop['data']
        self.assertEqual(body['expected_session'], {
            'id': 'session-1', 'flight_id': '11111111-1111-4111-8111-111111111111', 'game_id': 'lode-runner',
            'target': 'test-kit', 'target_id': 'target-1',
            'package_id': 'a' * 64, 'generation': 1,
        })
        self.assertEqual(body['flight_id'], '11111111-1111-4111-8111-111111111111')
        stamp = datetime.fromisoformat(body['client_ts_utc'])
        self.assertEqual(stamp.utcoffset(), timezone.utc.utcoffset(stamp))
        self.assertIsInstance(body['client_mono_ms'], int)
        self.assertGreaterEqual(body['client_mono_ms'], 0)
        self.assertLess(events.index('release'), events.index('stop-api'))
        self.assertEqual(events.count('stop-api'), 1)
        self.assertNotIn('wait-free', events)
        self.assertEqual(cleanup_records[0]['outcome'], 'rejected_stale_session')
        self.assertEqual(cleanup_records[0]['request'], body)

    def test_startup_failure_does_not_stop_a_replacement_session(self):
        replacement = self.session(identifier='replacement', flight='replacement-flight')
        events = []
        with self.assertRaisesRegex(RuntimeError, 'refusing cleanup'):
            self.run_capture(current=replacement, events=events)
        self.assertNotIn('stop-api', events)

    def test_failed_identity_guard_does_not_stop_a_replacement_session(self):
        replacement = self.session(identifier='replacement', flight='replacement-flight')
        events = []
        with self.assertRaisesRegex(RuntimeError, 'refusing cleanup'):
            self.run_capture(current=replacement, startup_ready=True, events=events)
        self.assertNotIn('stop-api', events)

    def test_launch_failure_without_session_receipt_does_not_issue_stop(self):
        events = []
        with self.assertRaisesRegex(RuntimeError, 'launch failed'):
            self.run_capture(launch_error=True, events=events)
        self.assertNotIn('stop-api', events)


if __name__ == '__main__':
    unittest.main()
