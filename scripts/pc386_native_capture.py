#!/usr/bin/env python3
"""Save native pc386 frames as PNG or a timestamp-paced FFV1 recording."""

import argparse
from contextlib import contextmanager
from dataclasses import dataclass
from fractions import Fraction
import json
import math
import os
from pathlib import Path
import signal
import struct
import subprocess
import sys
import tempfile
import zlib


HEADER = struct.Struct("<4sHHQQ")
CRC32 = struct.Struct("<I")
NS = 1_000_000_000
AUDIO_RATE = 48_000
AUDIO_BLOCK = 256
DE10_CLOCK = Fraction(61_440_000)
SOURCE_CLOCKS = {
    "de10": DE10_CLOCK,
    "de25-486sx": Fraction(4_700_000_000, 39),
    "de25-486dx": Fraction(376_000_000, 3),
    # Keep in sync with pcp5/clocks.py's package profile (C0=48).
    "de25-pcp5": Fraction(9_400_000_000, 144),
}


def source_tick(pts_ns, clock):
    # The reader floors FPGA ticks to ns. Round back up to recover them.
    divisor = NS * clock.denominator
    return (pts_ns * clock.numerator + divisor - 1) // divisor


@dataclass
class Frame:
    width: int
    height: int
    sequence: int
    pts_ns: int
    bgrx: bytes


class PcmTrack:
    def __init__(self, spool, max_seconds, clock):
        self.spool = spool
        self.max_seconds = max_seconds
        self.clock = clock
        self.first_pts = None
        self.last_pts = None
        self.last_sequence = None
        self.samples = 0

    def append(self, sequence, pts_ns, data):
        if self.first_pts is None:
            self.first_pts = pts_ns
        elif sequence != self.last_sequence + 1 or pts_ns <= self.last_pts:
            raise ValueError("audio block sequence gap or non-increasing timestamp")
        elapsed = pts_ns - self.first_pts
        if elapsed > self.max_seconds * NS:
            raise ValueError("audio timestamp span exceeds --max-seconds")
        index = (elapsed * AUDIO_RATE + NS // 2) // NS
        if self.clock:
            # At the DE10 clock 48 kHz is integral; on the SX the exact
            # fractional enable can vary elapsed time by less than one tick.
            ticks = source_tick(pts_ns, self.clock) - source_tick(self.first_pts, self.clock)
            period = self.clock / AUDIO_RATE
            valid = abs(ticks * period.denominator - self.samples * period.numerator) < period.denominator
        else:
            valid = abs(index - self.samples) <= 1
        if not valid:
            raise ValueError("audio block timestamp disagrees with the 48 kHz sample timeline")
        self.spool.write(data)
        self.samples += AUDIO_BLOCK
        self.last_sequence = sequence
        self.last_pts = pts_ns

    def mux(self, video, destination, summary):
        if self.first_pts is None:
            raise ValueError("--audio requires FAC1 audio blocks")
        samples = Fraction(summary["output_frames"] * AUDIO_RATE) / Fraction(summary["fps"])
        total = int(samples + Fraction(1, 2))
        offset = ((self.first_pts - summary["first_pts_ns"]) * AUDIO_RATE + NS // 2) // NS
        leading_silence = max(0, offset)
        skip = max(0, -offset)
        use = min(self.samples - skip, total - leading_silence)
        if use <= 0:
            raise ValueError("audio and video timelines do not overlap")
        trailing_silence = total - use - leading_silence
        if self.clock:
            # Video and PCM are published at different points in their
            # respective frame/block. Do not mask a stalled audio stream
            # by filling a longer interval with silence.
            edge_samples = math.ceil(Fraction(AUDIO_RATE) / Fraction(summary["fps"])) + AUDIO_BLOCK
            if max(leading_silence, trailing_silence) > edge_samples:
                raise ValueError("native PCM does not cover the recording apart from clip boundaries")
        aligned = destination.with_name("aligned.s16le")
        with aligned.open("wb") as track:
            # Size a zero-filled track, then overlay the overlapping real samples.
            track.truncate(total * 2)
            track.seek(leading_silence * 2)
            self.spool.seek(skip * 2)
            remaining = use * 2
            while remaining:
                chunk = self.spool.read(min(remaining, 65536))
                if not chunk:
                    raise ValueError("incomplete audio spool")
                track.write(chunk)
                remaining -= len(chunk)
        command = [
            "ffmpeg", "-nostdin", "-loglevel", "error", "-y", "-i", video,
            "-f", "s16le", "-ar", str(AUDIO_RATE), "-ac", "1", "-i", aligned,
            "-map", "0:v:0", "-c:v", "copy", "-map", "1:a:0", "-c:a", "pcm_s16le", destination,
        ]
        if subprocess.run(command).returncode:
            raise ValueError("FFmpeg could not mux native audio and video")
        summary.update(audio_blocks=self.samples // AUDIO_BLOCK, audio_first_pts_ns=self.first_pts,
                       audio_last_pts_ns=self.last_pts,
                       audio_output_samples=total, audio_source_samples_used=use,
                       audio_leading_silence=leading_silence, audio_trailing_silence=trailing_silence)


def frames(stream, audio, require_fvc2=False, require_completion=False):
    video_count = 0
    while header := stream.read(HEADER.size):
        if len(header) != HEADER.size:
            raise ValueError("truncated FVC1 frame header")
        magic, width, height, sequence, pts_ns = HEADER.unpack(header)
        if magic == b"FVE1" and require_completion:
            if width or height or sequence != video_count or pts_ns != audio.samples // AUDIO_BLOCK:
                raise ValueError("capture completion does not match the video and PCM counts")
            if stream.read(1):
                raise ValueError("unexpected data after capture completion")
            return
        if magic == b"FAC1":
            if audio is None:
                raise ValueError("FAC1 audio requires record --audio")
            if width != AUDIO_BLOCK or height != 0 or sequence == 0:
                raise ValueError("invalid FAC1 sample count, reserved field or sequence")
            data = stream.read(AUDIO_BLOCK * 2)
            if len(data) != AUDIO_BLOCK * 2:
                raise ValueError("truncated FAC1 PCM payload")
            audio.append(sequence, pts_ns, data)
            continue
        if magic not in (b"FVC1", b"FVC2") or not (1 <= width <= 800 and 1 <= height <= 600):
            raise ValueError("invalid native video magic or geometry")
        if require_fvc2 and magic != b"FVC2":
            raise ValueError("managed recording requires FVC2 video checksums")
        expected_crc = None
        if magic == b"FVC2":
            checksum = stream.read(CRC32.size)
            if len(checksum) != CRC32.size:
                raise ValueError("truncated FVC2 CRC")
            (expected_crc,) = CRC32.unpack(checksum)
        size = width * height * 4
        pixels = stream.read(size)
        if len(pixels) != size:
            raise ValueError(f"truncated {magic.decode('ascii')} BGRX payload")
        if expected_crc is not None and zlib.crc32(pixels) != expected_crc:
            raise ValueError(f"FPGA video CRC mismatch at frame {sequence}")
        video_count += 1
        yield Frame(width, height, sequence, pts_ns, pixels)
    if require_completion:
        raise ValueError("missing capture completion record")


@contextmanager
def pipe(command, *, writing):
    options = {"stdin": subprocess.PIPE} if writing else {"stdout": subprocess.PIPE}
    process = subprocess.Popen(command, **options)
    stream = process.stdin if writing else process.stdout
    try:
        yield stream
        stream.close()
        status = process.wait()
        if status:
            raise ValueError(f"{command[0]} exited with status {status}")
    finally:
        if process.poll() is None:
            process.kill()
        process.wait()
        if not stream.closed:
            try:
                stream.close()
            except BrokenPipeError:
                # The child has been stopped; keep the original capture error.
                pass


@contextmanager
def input_stream(args):
    if args.source is not None:
        if not args.source:
            raise ValueError("--source requires a command")
        with pipe(args.source, writing=False) as stream:
            yield stream
    elif args.input:
        with args.input.open("rb") as stream:
            yield stream
    else:
        yield sys.stdin.buffer


def encode_video(args, records, destination):
    first = next(records, None)
    if first is None:
        raise ValueError("source supplied no native frames")
    if args.expect_size is not None and (first.width, first.height) != tuple(args.expect_size):
        raise ValueError("native geometry differs from --expect-size")
    rate = args.native_rate or args.fps
    command = [
        "ffmpeg", "-nostdin", "-loglevel", "error", "-y", "-f", "rawvideo",
        "-pix_fmt", "bgr0", "-video_size", f"{first.width}x{first.height}",
        "-framerate", str(rate), "-i", "pipe:0", "-an",
    ]
    if args.action == "screenshot":
        if next(records, None) is not None:
            raise ValueError("screenshot requires a single source frame (use --single)")
        command.extend(["-frames:v", "1", "-c:v", "png", "-pix_fmt", "rgb24", "-f", "image2"])
        with pipe([*command, destination], writing=True) as encoder:
            encoder.write(first.bgrx)
        return {"width": first.width, "height": first.height,
                "sequence": first.sequence, "pts_ns": first.pts_ns}

    # Keep the captured pixels. VGA's 4:3 display is described by sample aspect.
    command.extend(["-vf", f"setsar=ratio={4 * first.height}/{3 * first.width}:max=65535",
                    "-c:v", "ffv1", "-pix_fmt", "bgr0", "-f", "matroska"])
    if args.native_rate:
        command.extend(["-fps_mode", "passthrough"])
        first_tick = source_tick(first.pts_ns, args.source_clock)
        period = args.source_clock / args.native_rate
        max_phase = 0
    with pipe([*command, destination], writing=True) as encoder:
        source_count = 1
        skipped_sequence = 0
        unused = 0
        repeated = 0
        output_count = 0
        current = first
        for incoming in records:
            if (incoming.width, incoming.height) != (first.width, first.height):
                raise ValueError("native geometry changed during recording")
            if incoming.sequence <= current.sequence or incoming.pts_ns <= current.pts_ns:
                raise ValueError("non-increasing frame sequence or timestamp")
            elapsed_ns = incoming.pts_ns - first.pts_ns
            if elapsed_ns > args.max_seconds * NS:
                raise ValueError("source timestamp span exceeds --max-seconds")
            if args.native_rate:
                if incoming.sequence != current.sequence + 1:
                    raise ValueError(f"native sequence gap after frame {current.sequence}")
                tick = source_tick(incoming.pts_ns, args.source_clock)
                phase = (tick - first_tick) * period.denominator - source_count * period.numerator
                if abs(phase) >= period.denominator:
                    raise ValueError(f"native cadence disagrees with {rate} Hz at frame {incoming.sequence}")
                max_phase = max(max_phase, abs(phase))
                copies = 1
            else:
                # Present the latest available source frame at each output tick.
                end_tick = (elapsed_ns * args.fps + NS - 1) // NS
                copies = end_tick - output_count
            for _ in range(copies):
                encoder.write(current.bgrx)
            unused += int(copies == 0)
            repeated += max(0, copies - 1)
            output_count += copies
            skipped_sequence += incoming.sequence - current.sequence - 1
            source_count += 1
            current = incoming
        # End on the last acquired frame. Its final display duration is one tick.
        encoder.write(current.bgrx)
    summary = {"width": first.width, "height": first.height, "fps": str(rate) if args.native_rate else rate,
               "first_pts_ns": first.pts_ns, "last_pts_ns": current.pts_ns,
               "source_frames": source_count, "sequence_gaps": skipped_sequence,
               "cfr_dropped": unused, "cfr_repeated": repeated, "output_frames": output_count + 1}
    if args.native_rate:
        summary.update(first_sequence=first.sequence, last_sequence=current.sequence,
                       max_phase_error_ticks=str(Fraction(max_phase, period.denominator)),
                       source_clock_hz=str(args.source_clock))
    return summary


def positive_int(value):
    number = int(value)
    if number < 1:
        raise argparse.ArgumentTypeError("must be positive")
    return number


def native_rate(value):
    try:
        rate = Fraction(value)
    except (ValueError, ZeroDivisionError) as error:
        raise argparse.ArgumentTypeError("specify an exact rate as numerator/denominator") from error
    if not 1 <= rate <= 240 or max(rate.numerator, rate.denominator) >= 1 << 31:
        raise argparse.ArgumentTypeError("native rate must be a representable fraction from 1 to 240 Hz")
    return rate


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["screenshot", "record"])
    parser.add_argument("output", type=Path)
    rate = parser.add_mutually_exclusive_group()
    rate.add_argument("--fps", type=positive_int, default=60,
                      help="resample to this recording rate (default 60)")
    rate.add_argument("--native-rate", type=native_rate,
                      help="require the exact native source rate and save every frame once")
    parser.add_argument("--source-clock", choices=SOURCE_CLOCKS, default="de10",
                        help="FPGA timestamp clock for strict recording (default de10)")
    parser.add_argument("--audio", action="store_true",
                        help="require and mux 48 kHz mono FAC1 audio for a recording")
    parser.add_argument("--require-fvc2", action="store_true", help="reject video records without FPGA checksums")
    parser.add_argument("--require-completion", action="store_true", help="verify the managed sender's final record counts")
    parser.add_argument("--expect-size", nargs=2, type=positive_int, metavar=("WIDTH", "HEIGHT"),
                        help="require the stated video geometry")
    parser.add_argument("--max-seconds", type=positive_int, default=60,
                        help="maximum source timestamp span (default 60 seconds)")
    source = parser.add_mutually_exclusive_group()
    source.add_argument("--input", type=Path, help="saved FVC1/FVC2 stream (default stdin)")
    source.add_argument("--source", nargs=argparse.REMAINDER,
                        help="run this producer, e.g. ssh KIT HELPER --single (place last)")
    args = parser.parse_args()
    args.source_clock = SOURCE_CLOCKS[args.source_clock]
    if args.fps > 240:
        parser.error("--fps must be at most 240")
    if args.audio and args.action != "record":
        parser.error("--audio requires record")
    if args.native_rate and args.action != "record":
        parser.error("--native-rate requires record")
    if args.require_completion and (not args.audio or not args.require_fvc2):
        parser.error("--require-completion requires --audio and --require-fvc2")

    def timed_out(_signum, _frame):
        raise TimeoutError("capture timed out waiting for the source or encoder")

    signal.signal(signal.SIGALRM, timed_out)
    signal.alarm(args.max_seconds + 30)
    try:
        with tempfile.TemporaryDirectory(dir=args.output.parent) as directory:
            output = Path(directory) / ("frame.png" if args.action == "screenshot" else "clip.mkv")
            with input_stream(args) as stream, tempfile.TemporaryFile(dir=directory) as spool:
                audio = PcmTrack(spool, args.max_seconds, args.source_clock if args.native_rate else None) if args.audio else None
                video = output.with_name("video.mkv") if audio else output
                summary = encode_video(args, frames(stream, audio, args.require_fvc2, args.require_completion), video)
                if audio:
                    audio.mux(video, output, summary)
            os.replace(output, args.output)
        print(json.dumps(summary))
    except (ValueError, OSError) as error:
        parser.exit(1, f"{parser.prog}: {error}\n")
    finally:
        signal.alarm(0)


if __name__ == "__main__":
    main()
