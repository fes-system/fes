# SPDX-License-Identifier: MIT
"""Exercise the private PC286 regression driver without licensed media."""

import hashlib
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from scripts import pc286_guests as guests


def frame(value):
    return guests.FRAME_HEADER + bytes([value]) * (640 * 480 * 3)


def step(value, key):
    # Two short rows and a disjoint pixel, deliberately away from the origin.
    digest = hashlib.sha256(bytes([value]) * 15).hexdigest()
    return guests.Checkpoint(str(value), ((2, 1, 2, 2), (10, 4, 1, 1)), digest, key)


class GuestTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.disk = self.root / 'private disk'
        self.disk.write_bytes(b'fixture')
        self.model = self.root / 'obj' / 'Vpc286_system_tb'
        self.model.parent.mkdir()

    def test_only_complete_frames_with_exact_regions_match(self):
        check = step(42, 'stop')
        image = bytearray(frame(42))
        self.assertFalse(check.matches(image[:-1]))
        self.assertFalse(check.matches(b'P5' + image[2:]))
        image[-1] = 0
        self.assertTrue(check.matches(image))
        image[len(guests.FRAME_HEADER) + 3 * (640 * 2 + 3)] = 0
        self.assertFalse(check.matches(image))

    def test_wrong_disk_size_or_digest_fails_before_build(self):
        with patch.object(guests.subprocess, 'run') as build, \
                patch.dict(os.environ, PC286_WINDOWS_DISK=str(self.disk)), \
                patch.object(guests.sys, 'argv', ['pc286_guests.py']):
            with self.assertRaises(SystemExit):
                guests.main()
            with patch.object(guests, 'DISK_BYTES', 7), self.assertRaises(SystemExit):
                guests.main()
            build.assert_not_called()

    def run_model(self, behavior, timeout=5):
        self.model.write_text("""#!/usr/bin/env python3
from pathlib import Path
import os, sys, time
disk, frames, limit = sys.argv[1:]
assert Path(disk).read_bytes() == b'fixture'
assert 'PC286_AT_SAVE' not in os.environ
inbox = Path(os.environ['PC286_AT_INBOX'])
frames = Path(frames)
frames.mkdir()
def capture(name, value):
    (frames / (name + '.ppm')).write_bytes(b'P6\\n640 480\\n255\\n' + bytes([value]) * (640*480*3))
def expect(keys):
    while inbox.read_text() != keys:
        time.sleep(0.01)
""" + behavior)
        self.model.chmod(0o700)
        with patch.dict(os.environ, PC286_AT_SAVE='unexpected'), \
                patch.object(guests, 'DISK_BYTES', 7), \
                patch.dict(guests.DISKS, os2=hashlib.sha256(b'fixture').hexdigest()), \
                patch.dict(guests.SCENARIOS, os2=[step(1, '28'), step(2, '51'), step(3, 'stop')]):
            passed = guests.run_guest('os2', self.disk, self.model, self.root, timeout)
        result = json.loads((self.root / 'os2.json').read_text())
        self.assertEqual(passed, result['passed'])
        return result

    REPLAY = r"""
capture('10000000', 1)
expect('28\n')
capture('20000000', 2)
expect('28\n51\n')
capture('30000000', 3)
expect('28\n51\nstop\n')
capture('final', 3)
"""

    def test_replay_drives_inputs_and_checks_clean_exit(self):
        result = self.run_model(self.REPLAY)
        self.assertTrue(result['passed'], result)
        self.assertEqual([e['input'] for e in result['checkpoints']], ['28', '51', 'stop'])

    def test_clean_exit_without_the_desktop_fails(self):
        result = self.run_model("capture('final', 3)")
        self.assertIn('missing', result['error'])

    def test_nonzero_exit_after_matching_frames_fails(self):
        result = self.run_model(self.REPLAY + 'sys.exit(2)')
        self.assertIn('exited 2', result['error'])

    def test_regressed_final_frame_fails(self):
        result = self.run_model(self.REPLAY + "capture('final', 2)")
        self.assertIn('final VGA', result['error'])

    def test_changed_disk_fails(self):
        result = self.run_model(self.REPLAY + "Path(disk).write_bytes(b'changed')")
        self.assertIn('SHA-256', result['error'])

    def test_stalled_guest_is_bounded(self):
        result = self.run_model('time.sleep(30)', timeout=1)
        self.assertIn('exceeded', result['error'])
