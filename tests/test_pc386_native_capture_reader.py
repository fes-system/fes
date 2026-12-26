# SPDX-License-Identifier: MIT
"""Exercise the target reader with a fixture shaped like the pc386 DDR slots."""
import json
import errno
import mmap
import os
from pathlib import Path
import select
import shutil
import signal
import socket
import struct
import subprocess
import tempfile
import time
import unittest
import zlib


SOURCE = Path(__file__).resolve().parents[1] / 'scripts/pc386_native_capture_reader.c'
SLOT_BYTES = 2 * 1024 * 1024
TRAILER = SLOT_BYTES - 64
AUDIO_BASE = 0x605000
AUDIO_HEAD = AUDIO_BASE + 64 * 1024
CAPTURE_ID = 'abcd1234' * 8


@unittest.skipUnless(shutil.which('cc'), 'C compiler unavailable')
class TestPc386NativeCaptureReader(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        scratch = tempfile.TemporaryDirectory()
        cls.addClassCleanup(scratch.cleanup)
        cls.reader = Path(scratch.name) / 'reader'
        subprocess.run(['cc', '-std=c11', '-O2', '-Wall', '-Wextra', '-Werror', '-pthread',
                        str(SOURCE), '-o', str(cls.reader)], check=True)

    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.fixture = Path(scratch.name) / 'window'
        self.file = self.fixture.open('w+b')
        self.addCleanup(self.file.close)
        self.file.truncate(3 * SLOT_BYTES)
        self.view = mmap.mmap(self.file.fileno(), 0)
        self.addCleanup(self.view.close)

    def enable_audio(self):
        self.view.resize(AUDIO_HEAD + 4096)

    def publish(self, slot, seq, *, width=2, height=2, magic=b'FVC1', corrupt=False,
                rows=(b'abcdefgh', b'ijklmnop')):
        base = slot * SLOT_BYTES
        struct.pack_into('<I', self.view, base + TRAILER, 0)
        for i, row in enumerate(rows):
            start = base + 3200 * i
            self.view[start:start + len(row)] = row
        crc = zlib.crc32(b''.join(rows))
        struct.pack_into('<HHQ4sI', self.view, base + TRAILER + 4,
                         width, height, 61440000 * seq, magic, crc ^ corrupt)
        struct.pack_into('<I', self.view, base + TRAILER, seq)

    def capture(self, *arguments):
        return subprocess.Popen([self.reader, '--single', '--memory-file', self.fixture, *arguments],
                                stdout=subprocess.PIPE, stderr=subprocess.PIPE)

    def publish_audio(self, seq, *, corrupt=False):
        slot = AUDIO_BASE + ((seq - 1) % 64) * 1024
        pcm = struct.pack('<256h', *range(-128, 128))
        struct.pack_into('<I', self.view, slot, 0)
        self.view[slot + 64:slot + 576] = pcm
        struct.pack_into('<4sQIII', self.view, slot + 4, b'PCM1', seq * 327680,
                         0, 48000, zlib.crc32(pcm) ^ corrupt)
        struct.pack_into('<I', self.view, slot, seq)
        struct.pack_into('<I4s', self.view, AUDIO_HEAD, seq, b'PCM1')

    def publish_until_video(self, child):
        # A child still faulting in its queue can sample the latest fixture
        # sequence as its initial token. Keep publishing until it emits video.
        deadline = time.monotonic() + 3
        output = bytearray()
        header = struct.Struct('<4sHHQQ')
        offset = seq = 0
        while time.monotonic() < deadline:
            seq += 1
            self.publish_audio(seq)
            self.publish(0, seq)
            if not select.select([child.stdout], [], [], 0.02)[0]:
                continue
            chunk = os.read(child.stdout.fileno(), 4096)
            if not chunk:
                break
            output.extend(chunk)
            while len(output) - offset >= header.size:
                kind, width, height, _, _ = header.unpack_from(output, offset)
                self.assertIn(kind, (b'FAC1', b'FVC1'))
                size = header.size + (width * 2 if kind == b'FAC1' else width * height * 4)
                if len(output) - offset < size:
                    break
                if kind == b'FVC1':
                    return seq, bytes(output)
                offset += size
        self.fail('reader did not consume a fixture video frame')

    def test_only_fresh_valid_frame_and_packed_active_rows(self):
        self.publish(0, 100)  # DDR can retain an earlier session's token.
        with self.capture() as child:
            try:
                for seq in range(1, 21):
                    if child.poll() is not None:
                        break
                    self.publish(1, seq * 1000, width=801)
                    self.publish(2, seq * 1000, magic=b'OLD!')
                    self.publish(0, seq + 100)
                    time.sleep(0.01)
                output, error = child.communicate(timeout=3)
            finally:
                if child.poll() is None:
                    child.kill()
                    child.communicate()
        self.assertEqual(child.returncode, 0, error)
        magic, width, height, seq, pts = struct.unpack('<4sHHQQ', output[:24])
        self.assertEqual((magic, width, height), (b'FVC1', 2, 2))
        self.assertGreater(seq, 100)
        self.assertEqual(pts, 1_000_000_000 * seq)
        self.assertEqual(output[24:], b'abcdefghijklmnop')

    def test_refuses_a_stale_capture_window(self):
        self.publish(0, 4)
        with self.capture('--capture-id', CAPTURE_ID, '--profile') as child:
            output, error = child.communicate(timeout=5)
        self.assertEqual(child.returncode, 10)
        self.assertEqual(output, b'')
        self.assertIn(b'no fresh complete frame', error)
        profile = json.loads(error.splitlines()[-1])
        self.assertEqual(profile['failure_reason'], 'video_no_publication')
        self.assertEqual(profile['capture_id'], CAPTURE_ID)
        self.assertEqual(profile['status'], 10)
        self.assertEqual(profile['observed_sequence'], 0)

    def test_capture_id_syntax_and_connection_failure(self):
        for capture_id in ('0' * 63, '0' * 65, 'A' * 64, '"' * 64):
            with self.subTest(capture_id=capture_id), self.capture('--capture-id', capture_id) as child:
                output, _ = child.communicate(timeout=1)
                self.assertEqual((child.returncode, output), (2, b''))
        # A bound socket without listen reserves a port that will refuse a connect.
        with socket.socket() as reserved:
            reserved.bind(('127.0.0.1', 0))
            with self.capture('--capture-id', CAPTURE_ID, '--profile', '--tcp-output',
                              '127.0.0.1', str(reserved.getsockname()[1])) as child:
                output, error = child.communicate(timeout=3)
        self.assertEqual((child.returncode, output), (32, b''))
        profile = json.loads(error.splitlines()[-1])
        self.assertEqual(profile['capture_id'], CAPTURE_ID)
        self.assertEqual(profile['failure_reason'], 'transport_connect')
        self.assertEqual(profile['sender_errno'], errno.ECONNREFUSED)
        self.assertEqual(profile['valid_frames'], 0)

    def test_limit_has_room_for_a_continuous_thirty_minute_soak(self):
        command = [self.reader, '--memory-file', self.fixture, '--single', '--seconds']
        rejected = subprocess.run([*command, '1801'], capture_output=True, timeout=1)
        self.assertEqual(rejected.returncode, 2)
        with subprocess.Popen([*command, '1800'], stdout=subprocess.PIPE, stderr=subprocess.PIPE) as child:
            try:
                for seq in range(1, 21):
                    self.publish(0, seq)
                    time.sleep(0.01)
                    if child.poll() is not None:
                        break
                output, error = child.communicate(timeout=3)
            finally:
                if child.poll() is None:
                    child.kill()
                    child.communicate()
        self.assertEqual(child.returncode, 0, error)
        self.assertEqual(output[:4], b'FVC1')

    def test_explicit_queue_geometry_refuses_a_larger_frame(self):
        with self.capture('--video-size', '1', '1', '--queue-frames', '64', '--capture-id', CAPTURE_ID) as child:
            try:
                for seq in range(1, 21):
                    self.publish(0, seq)
                    time.sleep(0.01)
                    if child.poll() is not None:
                        break
                output, error = child.communicate(timeout=3)
            finally:
                if child.poll() is None:
                    child.kill()
                    child.communicate()
        self.assertEqual(child.returncode, 14)
        self.assertEqual(output, b'')
        self.assertIn(b'VGA geometry differs', error)

    def test_outbound_tcp_preserves_the_wire_record(self):
        with socket.socket() as listener:
            listener.bind(('127.0.0.1', 0))
            listener.listen(1)
            listener.settimeout(3)
            cpus = sorted(os.sched_getaffinity(0))
            split = ('--split-cpus', str(cpus[0]), str(cpus[1])) if len(cpus) > 1 else ()
            with self.capture('--tcp-output', '127.0.0.1', str(listener.getsockname()[1]), *split) as child:
                try:
                    with listener.accept()[0] as connection:
                        connection.settimeout(3)
                        for seq in range(1, 21):
                            self.publish(0, seq)
                            time.sleep(0.01)
                            if child.poll() is not None:
                                break
                        with connection.makefile('rb') as wire:
                            record = wire.read()
                    stdout, error = child.communicate(timeout=3)
                finally:
                    if child.poll() is None:
                        child.kill()
                        child.communicate()
        self.assertEqual(child.returncode, 0, error)
        self.assertEqual(stdout, b'')
        self.assertEqual(struct.unpack_from('<4sHH', record), (b'FVC2', 2, 2))
        self.assertEqual(struct.unpack_from('<I', record, 24)[0], zlib.crc32(b'abcdefghijklmnop'))
        self.assertEqual(record[28:], b'abcdefghijklmnop')

    def test_managed_tcp_ticket_and_graceful_stop_on_record_boundary(self):
        self.enable_audio()
        ticket = '12af' * 16
        with socket.socket() as listener:
            listener.bind(('127.0.0.1', 0))
            listener.listen(1)
            listener.settimeout(3)
            address, port = listener.getsockname()
            with subprocess.Popen([self.reader, '--memory-file', self.fixture, '--audio', '--strict',
                                   '--seconds', '25', '--tcp-output', address, str(port),
                                   '--tcp-ticket', ticket, '--capture-id', CAPTURE_ID, '--profile'], stdout=subprocess.PIPE,
                                  stderr=subprocess.PIPE) as child:
                try:
                    with listener.accept()[0] as connection, connection.makefile('rb') as wire:
                        connection.settimeout(3)
                        self.assertEqual(wire.read(65), ticket.encode() + b'\n')
                        for seq in range(1, 21):
                            self.publish_audio(seq)
                            self.publish(0, seq)
                            if select.select([connection], [], [], 0.02)[0]:
                                break
                        counts = {b'FVC2': 0, b'FAC1': 0}
                        while not all(counts.values()):
                            kind, width, height, _, _ = struct.unpack('<4sHHQQ', wire.read(24))
                            self.assertIn(kind, counts)
                            payload = width * height * 4 + 4 if kind == b'FVC2' else width * 2
                            self.assertEqual(len(wire.read(payload)), payload)
                            counts[kind] += 1
                        child.send_signal(signal.SIGUSR1)
                        tail = wire.read()
                        while len(tail) > 24:
                            kind, width, height, _, _ = struct.unpack('<4sHHQQ', tail[:24])
                            self.assertIn(kind, counts)
                            counts[kind] += 1
                            payload = width * height * 4 + 4 if kind == b'FVC2' else width * 2
                            self.assertGreaterEqual(len(tail), 24 + payload)
                            tail = tail[24 + payload:]
                        self.assertEqual(tail, struct.pack('<4sHHQQ', b'FVE1', 0, 0, counts[b'FVC2'], counts[b'FAC1']))
                    stdout, error = child.communicate(timeout=3)
                finally:
                    if child.poll() is None:
                        child.kill()
                        child.communicate()
        self.assertEqual(child.returncode, 0, error)
        self.assertEqual(stdout, b'')
        self.assertNotIn(ticket.encode(), error)
        profile = json.loads(error.splitlines()[-1])
        self.assertEqual(profile['capture_id'], CAPTURE_ID)
        self.assertEqual(profile['failure_reason'], 'none')
        self.assertEqual(profile['audio_blocks'], counts[b'FAC1'])
        self.assertEqual(profile['sent_audio_blocks'], counts[b'FAC1'])
        self.assertEqual(profile['sent_frames'], counts[b'FVC2'])
        self.assertGreaterEqual(profile['tcp']['samples'], 2)
        self.assertGreater(profile['tcp']['info_bytes'], 0)
        self.assertGreater(profile['tcp']['sender_cpu_ns'], 0)
        self.assertGreaterEqual(profile['socket_write']['calls'], sum(counts.values()))
        self.assertIn('calls', profile['socket_writable'])
        timeline = [json.loads(line) for line in error.splitlines()
                    if line.startswith(b'{"profile":"pc386-queue-v1"')]
        self.assertTrue(timeline)
        self.assertEqual(timeline[0]['offset_s'], 0)
        self.assertEqual({row['capture_id'] for row in timeline}, {CAPTURE_ID})
        bins = [sample for row in timeline for sample in row['bins']]
        self.assertEqual(max(row[0] for row in bins), profile['video_queue_peak'])
        self.assertEqual(max(row[1] for row in bins), profile['audio_queue_peak'])
        self.assertEqual(sum(row[2] for row in bins), counts[b'FVC2'])
        self.assertEqual(sum(row[3] for row in bins), profile['video_payload_bytes_sent'])
        self.assertEqual(sum(row[4] for row in bins), counts[b'FAC1'])

    def test_refuses_a_published_frame_with_incomplete_pixels(self):
        with self.capture('--profile') as child:
            try:
                for seq in range(1, 21):
                    self.publish(0, seq, corrupt=True)
                    time.sleep(0.01)
                output, error = child.communicate(timeout=3)
            finally:
                if child.poll() is None:
                    child.kill()
                    child.communicate()
        self.assertNotEqual(child.returncode, 0)
        self.assertEqual(output, b'')
        self.assertIn(b'no fresh complete frame', error)
        profile = json.loads(error.splitlines()[-1])
        self.assertEqual(profile['status'], 1)
        self.assertEqual(profile['failure_reason'], 'video_crc_mismatch')
        self.assertEqual(profile['valid_frames'], 0)
        self.assertGreater(profile['crc_failures'], 0)
        self.assertEqual(profile['video_crc']['calls'], profile['crc_failures'])

    def test_profile_discard_keeps_validation_and_normal_send_stages(self):
        for discard in (False, True):
            with self.subTest(discard=discard):
                with self.capture('--discard-video' if discard else '--profile') as child:
                    try:
                        for seq in range(1, 40):
                            if child.poll() is not None:
                                break
                            self.publish(0, seq)
                            time.sleep(0.01)
                        output, error = child.communicate(timeout=3)
                    finally:
                        if child.poll() is None:
                            child.kill()
                            child.communicate()
                self.assertEqual(child.returncode, 0, error)
                self.assertEqual(len(output), 0 if discard else 40)
                profile = json.loads(error.splitlines()[-1])
                self.assertEqual(profile['profile'], 'pc386-capture-v1')
                self.assertEqual(profile['status'], 0)
                self.assertEqual(profile['discard_video'], discard)
                self.assertEqual(profile['valid_frames'], 1)
                self.assertGreater(profile['valid_fps'], 0)
                self.assertLessEqual(profile['tail_since_last_valid_ns'], profile['wall_ns'])
                self.assertEqual(profile['video_crc']['calls'], 1)
                self.assertEqual(profile['copy_bytes'], 16 * profile['copy_and_token']['calls'])
                self.assertEqual(profile['video_send']['calls'], int(not discard))
                self.assertEqual(profile['video_payload_bytes_sent'], 0 if discard else 16)

    def test_source_rate_keeps_a_completed_frame_while_it_can_catch_up(self):
        command = [self.reader, '--source-rate', '--seconds', '1', '--memory-file', self.fixture]
        row = b'abcdefghijkl'  # Three words also exercise the scalar CRC tail.
        with subprocess.Popen(command, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as child:
            try:
                for seq in range(1, 21):
                    self.publish(0, seq, width=3, height=1, rows=(row,))
                    if select.select([child.stdout], [], [], 0.01)[0]:
                        break
                first = child.stdout.read(24 + len(row))
                _, _, _, sequence, _ = struct.unpack('<4sHHQQ', first[:24])
                self.assertEqual(first[24:], row)
                child.send_signal(signal.SIGSTOP)
                _, stopped = os.waitpid(child.pid, os.WUNTRACED)
                self.assertTrue(os.WIFSTOPPED(stopped))
                self.publish(2, sequence + 1, width=3, height=1, rows=(row,))
                self.publish(1, sequence + 2, width=3, height=1, rows=(row,))
                child.send_signal(signal.SIGCONT)
                output, error = child.communicate(timeout=3)
            finally:
                if child.poll() is None:
                    child.kill()
                    child.communicate()
        self.assertEqual(child.returncode, 0, error)
        records = list(struct.iter_unpack('<4sHHQQ12s', output))
        self.assertEqual([record[3] for record in records][-2:], [sequence + 1, sequence + 2])

    def test_interleaves_pcm_with_video_in_one_stream(self):
        self.enable_audio()
        command = [self.reader, '--audio', '--seconds', '1', '--memory-file', self.fixture]
        with subprocess.Popen(command, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as child:
            try:
                _, first = self.publish_until_video(child)
                remaining, error = child.communicate(timeout=3)
                output = first + remaining
            finally:
                if child.poll() is None:
                    child.kill()
                    child.communicate()
        self.assertEqual(child.returncode, 0, error)
        records = []
        while output:
            kind, width, height, seq, pts = struct.unpack('<4sHHQQ', output[:24])
            size = width * height * 4 if kind == b'FVC1' else width * 2
            data, output = output[24:24 + size], output[24 + size:]
            records.append(kind)
            if kind == b'FAC1':
                self.assertEqual((width, height), (256, 0))
                self.assertEqual(pts, seq * 256 * 1_000_000_000 // 48_000)
                self.assertEqual(struct.unpack('<256h', data), tuple(range(-128, 128)))
            else:
                self.assertEqual(kind, b'FVC1')
                self.assertEqual(data, b'abcdefghijklmnop')
        self.assertIn(b'FVC1', records)
        self.assertIn(b'FAC1', records)

    def test_refuses_unreadable_audio_advertised_before_end(self):
        self.enable_audio()
        command = [self.reader, '--audio', '--seconds', '1', '--memory-file', self.fixture,
                   '--capture-id', CAPTURE_ID, '--profile']
        with subprocess.Popen(command, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as child:
            try:
                seq, _ = self.publish_until_video(child)
                self.publish_audio(seq + 1, corrupt=True)
                _, error = child.communicate(timeout=3)
            finally:
                if child.poll() is None:
                    child.kill()
                    child.communicate()
        self.assertEqual(child.returncode, 16)
        self.assertIn(b'incomplete audio ring', error)
        profile = json.loads(error.splitlines()[-1])
        self.assertEqual(profile['failure_reason'], 'audio_ring')
        self.assertGreater(profile['audio_pending_polls'], 0)

    def start_blocked_sender(self, *options):
        child = subprocess.Popen([self.reader, '--profile', '--seconds', '1', '--source-rate',
                                  '--memory-file', self.fixture, *options], stdout=subprocess.PIPE,
                                 stderr=subprocess.PIPE, bufsize=0)
        def cleanup():
            if child.poll() is None:
                child.kill()
            child.communicate()
        self.addCleanup(cleanup)
        # One payload exceeds the pipe capacity. Reading only its header proves
        # the sender owns that slot while the producer keeps acquiring.
        for seq in range(1, 60):
            self.publish_large(seq)
            if select.select([child.stdout], [], [], 0.015)[0]:
                header = os.read(child.stdout.fileno(), 24)
                self.assertEqual(len(header), 24)
                return child, header
        self.fail('no complete video header')

    def publish_large(self, seq):
        self.publish(seq % 3, seq, width=320, height=400,
                     rows=[struct.pack('<I', seq) * 320] * 400)

    def test_sender_queues_immutable_frames_while_pipe_blocks(self):
        child, first = self.start_blocked_sender()
        seq = struct.unpack('<4sHHQQ', first)[3]
        for i in range(seq + 1, seq + 23):
            self.publish_large(i)
            time.sleep(0.02)
        rest, error = child.communicate(timeout=4)
        self.assertEqual(child.returncode, 0, error)
        profile = json.loads(error.splitlines()[-1])
        self.assertEqual(profile['video_queue_peak'], 16)
        self.assertGreater(profile['queue_video_drops'], 0)
        self.assertEqual(profile['sender_errno'], 0)
        self.assertEqual(profile['valid_frames'], profile['sent_frames'])
        data = first + rest
        size = 320 * 400 * 4
        self.assertEqual(len(data), profile['sent_frames'] * (24 + size))
        previous = 0
        for offset in range(0, len(data), 24 + size):
            magic, w, h, seq, _ = struct.unpack_from('<4sHHQQ', data, offset)
            self.assertEqual((magic, w, h), (b'FVC1', 320, 400))
            self.assertGreater(seq, previous)
            self.assertEqual(data[offset + 24:offset + 24 + size], struct.pack('<I', seq) * (320 * 400))
            previous = seq

    def test_strict_rejects_queue_loss_and_source_gaps_separately(self):
        for failure in ('queue', 'sequence'):
            with self.subTest(failure=failure):
                child, first = self.start_blocked_sender('--strict', '--capture-id', CAPTURE_ID)
                seq = struct.unpack('<4sHHQQ', first)[3]
                if failure == 'sequence':
                    self.publish_large(seq + 2)
                else:
                    for i in range(seq + 1, seq + 23):
                        self.publish_large(i)
                        time.sleep(0.03)
                    # The in-flight pipe write times out after acquisition has
                    # independently detected a full video queue.
                    child.wait(timeout=5)
                _, error = child.communicate(timeout=4)
                self.assertEqual(child.returncode, 20 if failure == 'queue' else 11, error)
                self.assertIn(b'strict video', error)
                profile = json.loads(error.splitlines()[-1])
                self.assertEqual(profile['queue_video_drops'] > 0, failure == 'queue')
                self.assertEqual(profile['sequence_gaps'] > 0, failure == 'sequence')
                self.assertGreater(profile['max_poll_interval_ns'], 0)
                self.assertGreater(profile['max_valid_interval_ns'], 0)
                if failure == 'queue':
                    self.assertEqual(profile['failure_reason'], 'video_queue_overflow')
                    self.assertEqual(profile['sender_errno'], errno.ETIMEDOUT)
                else:
                    self.assertEqual(profile['failure_reason'], 'video_sequence_gap')
                    self.assertEqual((profile['gap_expected'], profile['gap_observed']), (seq + 1, seq + 2))

    def test_sender_timeout_is_bounded_and_profiled(self):
        child, _ = self.start_blocked_sender('--single', '--capture-id', CAPTURE_ID)
        # Do not drain stdout during the flush.
        self.assertEqual(child.wait(timeout=5), 31)
        _, error = child.communicate()
        profile = json.loads(error.splitlines()[-1])
        self.assertEqual(profile['sender_errno'], errno.ETIMEDOUT)
        self.assertEqual(profile['failure_reason'], 'transport_timeout')
        self.assertEqual(profile['valid_frames'], 1)
        self.assertEqual(profile['sent_frames'], 0)

    def test_audio_queue_overflow_while_video_send_is_blocked(self):
        self.enable_audio()
        child, _ = self.start_blocked_sender('--audio', '--strict', '--seconds', '10', '--capture-id', CAPTURE_ID)
        # Keep the 64-slot FPGA ring serviced while filling the independent
        # 256-block sender queue behind its first in-flight video record.
        for i in range(320):
            if child.poll() is not None:
                break
            self.publish_audio(i + 1)
            time.sleep(0.002)
        _, error = child.communicate(timeout=4)
        self.assertEqual(child.returncode, 21, error)
        profile = json.loads(error.splitlines()[-1])
        self.assertEqual(profile['failure_reason'], 'audio_queue_overflow')
        self.assertEqual(profile['audio_blocks'], 256)
        self.assertEqual(profile['queue_audio_overflows'], 1)
        self.assertEqual(profile['queue_video_drops'], 0)

    def test_closed_receiver_reports_send_failure(self):
        child, _ = self.start_blocked_sender('--capture-id', CAPTURE_ID)
        child.stdout.close()
        child.stdout = None
        _, error = child.communicate(timeout=3)
        self.assertEqual(child.returncode, 30, error)
        profile = json.loads(error.splitlines()[-1])
        self.assertEqual(profile['failure_reason'], 'transport_send')
        self.assertEqual(profile['sender_errno'], errno.EPIPE)

    def test_source_clock_converts_de25_model_ticks_and_rejects_unknown(self):
        cases = [
            ('de25-486sx', 390, 47),
            ('de25-486dx', 375, 47),
            ('de25-pcp5', 675, 47),
        ]
        for index, (name, num, den) in enumerate(cases, start=1):
            with self.subTest(clock=name):
                base_seq = index * 10
                self.publish(0, base_seq)
                with self.capture('--source-clock', name) as child:
                    try:
                        time.sleep(0.05)
                        fresh_seq = base_seq + 1
                        self.publish(0, fresh_seq)
                        out, err = child.communicate(timeout=3)
                    finally:
                        if child.poll() is None:
                            child.kill()
                            child.communicate()
                self.assertEqual(child.returncode, 0, err)
                kind, width, height, seq, pts_ns = struct.unpack_from('<4sHHQQ', out, 0)
                self.assertEqual((kind, width, height, seq), (b'FVC1', 2, 2, fresh_seq))
                ticks = 61440000 * fresh_seq
                expected_ns = (ticks // den) * num + (ticks % den) * num // den
                self.assertEqual(pts_ns, expected_ns)
        with self.capture('--source-clock', 'de25-586') as bad:
            _, err = bad.communicate(timeout=3)
        self.assertEqual(bad.returncode, 2, err)
