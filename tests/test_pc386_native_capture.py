from fractions import Fraction
import json
from pathlib import Path
import shutil
import struct
import subprocess
import sys
import tempfile
import unittest
import zlib


SCRIPT = Path(__file__).resolve().parents[1] / "scripts/pc386_native_capture.py"


def frame(sequence, pts_ns, rgb, width=12, height=12):
    bgrx = bytes((*reversed(rgb), 0))
    return struct.pack("<4sHHQQ", b"FVC1", width, height, sequence, pts_ns) + bgrx * width * height


def audio(sequence, pts_ns, value):
    return struct.pack("<4sHHQQ", b"FAC1", 256, 0, sequence, pts_ns) + struct.pack("<h", value) * 256


@unittest.skipUnless(shutil.which("ffmpeg") and shutil.which("ffprobe"), "ffmpeg and ffprobe required")
class Pc386NativeCaptureTests(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.directory = Path(directory.name)

    def run_tool(self, *arguments, data=None):
        return subprocess.run([sys.executable, SCRIPT, *arguments], input=data,
                              capture_output=True, timeout=10)

    def decoded_pixels(self, path):
        return subprocess.check_output(["ffmpeg", "-v", "error", "-i", path, "-f", "rawvideo",
                                        "-pix_fmt", "rgb24", "pipe:1"], timeout=10)

    def test_single_native_png_from_source(self):
        width, height = 13, 3
        red = (221, 87, 34)
        path = self.directory / "input.fvc"
        path.write_bytes(frame(0, 10**12, red, width, height))
        output = self.directory / "screenshot.png"
        result = self.run_tool("screenshot", output, "--source", "cat", path)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads(result.stdout), {"width": width, "height": height,
                                                    "sequence": 0, "pts_ns": 10**12})
        self.assertEqual(self.decoded_pixels(output), bytes(red) * width * height)

    def test_recording_uses_source_time_and_preserves_rgb_and_aspect(self):
        # 50 Hz ticks at 0, 20, 40, 60 ms. The 2 ms update is superseded by the
        # 5 ms one before a tick; that frame is held for the next two ticks.
        origin = 1_000_000_000_000
        colours = [(210, 11, 7), (0, 255, 0), (12, 23, 245), (251, 247, 6)]
        stream = b"".join(frame(seq, origin + ms * 1_000_000, rgb) for seq, ms, rgb in
                          zip([11, 12, 14, 18], [0, 2, 5, 60], colours))
        output = self.directory / "game.mkv"
        result = self.run_tool("record", output, "--fps", "50", data=stream)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads(result.stdout), {
            "width": 12, "height": 12, "fps": 50, "first_pts_ns": origin,
            "last_pts_ns": origin + 60_000_000, "source_frames": 4, "sequence_gaps": 4,
            "cfr_dropped": 1, "cfr_repeated": 1, "output_frames": 4,
        })
        streams = json.loads(subprocess.check_output(
            ["ffprobe", "-v", "error", "-show_streams", "-of", "json", output], timeout=10))["streams"]
        self.assertEqual(len(streams), 1)
        video = streams[0]
        self.assertEqual((video["codec_name"], video["width"], video["height"],
                          video["display_aspect_ratio"], video["avg_frame_rate"]),
                         ("ffv1", 12, 12, "4:3", "50/1"))
        expected = b"".join(bytes(colours[i]) * 12 * 12 for i in (0, 2, 2, 3))
        self.assertEqual(self.decoded_pixels(output), expected)

    def test_native_rate_keeps_every_frame_and_aligns_pcm(self):
        frames = 32
        origin = 61_440_000
        colours = [(i, 255 - i, i * 7) for i in range(frames)]
        colours[2] = colours[1]  # Identical pixels still occupy two guest ticks.
        stamps = [((origin + (i * 882_769_920 + 17) // 1007) * 10**9) // 61_440_000
                  for i in range(frames)]
        source = b"".join(frame(120 + i, stamps[i], colours[i]) for i in range(frames))
        source += b"".join(audio(i + 1, stamps[0] + i * 256 * 10**9 // 48_000, 321)
                           for i in range(90))
        output = self.directory / "native.mkv"
        result = self.run_tool("record", output, "--native-rate", "125875/1796", "--audio", data=source)
        self.assertEqual(result.returncode, 0, result.stderr)
        profile = json.loads(result.stdout)
        self.assertEqual(profile["fps"], "125875/1796")
        self.assertEqual((profile["source_frames"], profile["output_frames"],
                          profile["cfr_dropped"], profile["cfr_repeated"],
                          profile["audio_source_samples_used"]), (32, 32, 0, 0, 21916))
        self.assertEqual(self.decoded_pixels(output), b"".join(bytes(rgb) * 144 for rgb in colours))

    def test_de25_exact_clock_accepts_fractional_48khz_pcm_and_rejects_drift(self):
        cases = [
            ("de25-486sx", Fraction(4_700_000_000, 39), 390, 47),
            ("de25-486dx", Fraction(2_350_000_000, 21), 420, 47),
            ("de25-pcp5", Fraction(9_400_000_000, 153), 765, 47),
        ]
        rate = Fraction(125875, 1796)
        for name, clock, ns_num, ns_den in cases:
            with self.subTest(source_clock=name):
                def pts(period, index, shift):
                    ticks = 1_000_000 + int(index * period + shift)
                    return ticks * ns_num // ns_den

                picture = b"".join(frame(i + 1, pts(clock / rate, i, Fraction(1, 3)), (i, 0, 0)) for i in range(32))
                sound = [audio(i + 1, pts(clock * 256 / 48_000, i, Fraction(3, 5)), 321) for i in range(87)]
                out = self.directory / f"{name}-exact.mkv"
                flags = ("--native-rate", "125875/1796", "--source-clock", name, "--audio")
                result = self.run_tool("record", out, *flags, data=picture + b"".join(sound))
                self.assertEqual(result.returncode, 0, result.stderr)
                summary = json.loads(result.stdout)
                self.assertEqual((summary["source_clock_hz"], summary["output_frames"], summary["audio_blocks"]),
                                 (f"{clock.numerator}/{clock.denominator}", 32, len(sound)))
                sound[-1] = audio(len(sound), pts(clock * 256 / 48_000, len(sound) - 1, Fraction(11, 5)), 321)
                failure = self.run_tool("record", self.directory / f"{name}-drift.mkv", *flags,
                                        data=picture + b"".join(sound))
                self.assertNotEqual(failure.returncode, 0)
                self.assertIn(b"48 kHz sample timeline", failure.stderr)

    def test_native_rate_rejects_missing_sequences_and_skipped_source_periods(self):
        output = self.directory / "failed-native.mkv"
        first = frame(8, 1_000_000_000, (9, 3, 8))
        for reason, source in [
            ("native sequence gap", first + frame(10, 1_014_268_115, (0, 0, 0))),
            ("native cadence", first + frame(9, 1_028_536_230, (0, 0, 0))),
        ]:
            with self.subTest(reason=reason):
                result = self.run_tool("record", output, "--native-rate", "125875/1796", data=source)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(reason.encode(), result.stderr)
                self.assertFalse(output.exists())

    def test_native_rate_rejects_off_clock_pcm(self):
        output = self.directory / "failed-audio.mkv"
        origin = 1_000_000_000
        source = (frame(8, origin, (9, 3, 8)) + audio(1, origin, 100) +
                  audio(2, origin + 5_333_350, 100))  # One FPGA tick late.
        result = self.run_tool("record", output, "--native-rate", "125875/1796", "--audio", data=source)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"audio block timestamp", result.stderr)
        self.assertFalse(output.exists())

    def test_native_rate_cannot_pad_over_a_stalled_pcm_source(self):
        output = self.directory / "stalled-audio.mkv"
        source = b"".join(frame(10 + i, ((61_440_000 + i * 882_769_920 // 1007) * 10**9) // 61_440_000,
                                (9, 3, 8)) for i in range(10))
        source += audio(1, 1_000_000_000, 100)
        result = self.run_tool("record", output, "--native-rate", "125875/1796", "--audio", data=source)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"native PCM does not cover the recording", result.stderr)
        self.assertFalse(output.exists())

    def test_errors_do_not_publish_partial_output(self):
        output = self.directory / "previous.mkv"
        output.write_bytes(b"existing capture")
        first = frame(1, 1, (0, 0, 0))
        for reason, data in [
            ("no native frames", b""),
            ("truncated FVC1 frame header", first + b"FVC1"),
            ("truncated FVC1 BGRX payload", first[:-1]),
            ("magic or geometry", frame(1, 1, (0, 0, 0), width=801)),
            ("geometry changed", first + frame(2, 2, (0, 0, 0), width=11)),
            ("non-increasing", first + first),
            ("span exceeds", first + frame(2, 2_000_000_000, (0, 0, 0))),
        ]:
            with self.subTest(reason=reason):
                result = self.run_tool("record", output, "--max-seconds", "1", data=data)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(reason.encode(), result.stderr)
                self.assertEqual(output.read_bytes(), b"existing capture")
        result = self.run_tool("screenshot", output, data=first + first)
        self.assertIn(b"single source frame", result.stderr)
        self.assertEqual(output.read_bytes(), b"existing capture")

    def test_tcp_video_crc_is_checked_before_publication(self):
        origin = 1_000_000_000
        old = frame(3, origin, (125, 99, 52))
        header = b"FVC2" + old[4:24]
        payload = old[24:]
        crc = zlib.crc32(payload)
        path = self.directory / "network.mkv"
        good = self.run_tool("record", path, data=header + struct.pack("<I", crc) + payload)
        self.assertEqual(good.returncode, 0, good.stderr)
        saved = path.read_bytes()
        for expected, data in [("truncated FVC2 CRC", header + b"\x00"),
                               ("FPGA video CRC mismatch", header + struct.pack("<I", crc ^ 1) + payload)]:
            bad = self.run_tool("record", path, data=data)
            self.assertNotEqual(bad.returncode, 0)
            self.assertIn(expected.encode(), bad.stderr)
            self.assertEqual(path.read_bytes(), saved)

    def test_managed_encoding_requires_checksums_and_exact_size(self):
        path = self.directory / "managed.mkv"
        bare = frame(3, 1_000_000_000, (125, 99, 52))
        checked = b"FVC2" + bare[4:24] + struct.pack("<I", zlib.crc32(bare[24:])) + bare[24:]
        for pixels, width, message in [(bare, "12", b"requires FVC2"),
                                       (checked, "17", b"geometry differs")]:
            result = self.run_tool("record", path, "--require-fvc2", "--expect-size", width, "12", data=pixels)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn(message, result.stderr)
            self.assertFalse(path.exists())
        result = self.run_tool("record", path, "--require-fvc2", "--expect-size", "12", "12", data=checked)
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_managed_encoding_refuses_prefix_without_exact_completion(self):
        path = self.directory / "managed.mkv"
        origin = 1_000_000_000
        bare = frame(3, origin, (125, 99, 52))
        checked = b"FVC2" + bare[4:24] + struct.pack("<I", zlib.crc32(bare[24:])) + bare[24:]
        pcm = b"".join(audio(i + 1, origin + i * 256 * 10**9 // 48_000, 321) for i in range(3))
        prefix = checked + pcm
        done = struct.pack("<4sHHQQ", b"FVE1", 0, 0, 1, 3)
        flags = ("--audio", "--native-rate", "125875/1796", "--require-fvc2", "--require-completion")
        for wire, reason in [(prefix, b"missing capture completion"),
                             (prefix + done + b"x", b"unexpected data after capture completion"),
                             (prefix + struct.pack("<4sHHQQ", b"FVE1", 0, 0, 2, 3), b"does not match")]:
            bad = self.run_tool("record", path, *flags, data=wire)
            self.assertNotEqual(bad.returncode, 0)
            self.assertIn(reason, bad.stderr)
            self.assertFalse(path.exists())
        result = self.run_tool("record", path, *flags, data=prefix + done)
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_failed_producer_cannot_publish_valid_prefix(self):
        path = self.directory / "input.fvc"
        path.write_bytes(frame(7, 20, (0, 100, 75)))
        output = self.directory / "failed.mkv"
        command = "import sys; sys.stdout.buffer.write(open(sys.argv[1], 'rb').read()); sys.exit(3)"
        result = self.run_tool("record", output, "--source", sys.executable, "-c", command, path)
        self.assertIn(b"exited with status 3", result.stderr)
        self.assertFalse(output.exists())

    def test_audio_mux_uses_shared_pts_and_trims_or_pads_to_video(self):
        origin = 1_000_000_000
        first = frame(4, origin, (233, 23, 100))
        last = frame(6, origin + 20_000_000, (0, 20, 200))
        for shift, leading, kept_first in [(-2_666_667, 0, 128), (2_000_000, 96, 256)]:
            with self.subTest(shift=shift):
                audio_pts = origin + shift
                # Audio can precede the first video record on the wire and arrive
                # after the last, irrespective of which timestamp is earlier.
                data = (audio(29, audio_pts, -678) + first + last +
                        audio(30, audio_pts + 5_333_333, 1234))
                output = self.directory / "sound.mkv"
                result = self.run_tool("record", output, "--audio", "--fps", "50", data=data)
                self.assertEqual(result.returncode, 0, result.stderr)
                stats = json.loads(result.stdout)
                length = 1920
                real = kept_first + 256
                trailing = length - leading - real
                self.assertEqual((stats["audio_output_samples"], stats["audio_source_samples_used"],
                                  stats["audio_leading_silence"], stats["audio_trailing_silence"]),
                                 (length, real, leading, trailing))
                raw = subprocess.check_output(
                    ["ffmpeg", "-v", "error", "-i", output, "-map", "0:a:0", "-f", "s16le", "pipe:1"])
                self.assertEqual(raw, b"\0\0" * leading + struct.pack("<h", -678) * kept_first +
                                 struct.pack("<h", 1234) * 256 + b"\0\0" * trailing)

    def test_audio_rejects_missing_gapped_or_unaligned_blocks(self):
        video = frame(8, 1_000_000_000, (9, 3, 8))
        sound = audio(2, 1_000_000_000, -898)
        output = self.directory / "bad.mkv"
        for reason, source in [
            ("requires FAC1", video),
            ("sequence gap", video + sound + audio(4, 1_010_666_667, 400)),
            ("sample timeline", video + sound + audio(3, 1_020_000_000, 400)),
            ("do not overlap", video + audio(2, 5_000_000_000, 400)),
            ("truncated FAC1", video + sound[:-1]),
        ]:
            with self.subTest(reason=reason):
                result = self.run_tool("record", output, "--audio", data=source)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(reason.encode(), result.stderr)
                self.assertFalse(output.exists())


if __name__ == "__main__":
    unittest.main()
