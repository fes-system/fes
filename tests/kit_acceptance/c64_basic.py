"""Verify C64 BASIC and a harmless command through the native HDMI viewport."""
import shutil
import subprocess
import time

import numpy as np
from PIL import Image

def read_frame(recording, frame):
    with Image.open(recording.file(frame)) as image:
        return np.asarray(image.convert('RGB'))


def first_visible(recording, predicate, frame):
    # The capture keeps running while the host acknowledges the launch.
    # Recover the start of the confirmed cue from those already saved frames.
    while frame > 1 and predicate(read_frame(recording, frame - 1)[:, :, 0]):
        frame -= 1
    return frame


def observe(recording, predicate, seconds, after=0):
    """Return a cue after two matching observations at distinct capture times."""
    deadline = time.monotonic() + seconds
    first = None
    latest = after
    last = after
    sampled = black = 0
    while time.monotonic() < deadline:
        frame = recording.latest()
        if frame > last:
            last = frame
            rgb = read_frame(recording, frame)
            sampled += 1
            black += int(rgb.max() <= 12)
            if predicate(rgb[:, :, 0]):
                if first is None:
                    first = frame
                elif frame - first >= recording.fps // 5:
                    latest = frame
                    break
            else:
                first = None
        time.sleep(.05)
    return dict(first=first if latest > after else None,
                confirmed=latest if latest > after else None,
                last=last, sampled=sampled, black=black)


def signal_status(video):
    if not shutil.which('v4l2-ctl'):
        return {'available': False, 'reason': 'v4l2-ctl missing'}
    try:
        query = subprocess.run(['v4l2-ctl', '-d', video, '--query-dv-timings'],
                               capture_output=True, text=True, timeout=2)
    except (OSError, subprocess.TimeoutExpired) as error:
        return {'available': False, 'reason': str(error)}
    return dict(available=query.returncode == 0, returncode=query.returncode,
                stdout=query.stdout, stderr=query.stderr)
