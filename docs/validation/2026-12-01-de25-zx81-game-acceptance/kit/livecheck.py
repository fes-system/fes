#!/usr/bin/env python3
"""livecheck.py PLAYDIR: black-frame count of a play op's in-play recording (live.gray, raw 256x192 gray frames
from zxlive.FrameSource, the picture point-sampled from the HDMI capture) with its frame times from play.json.
A frame is black when its peak value is 7 or less (#2453). Prints one JSON object."""
import json, sys
from pathlib import Path
d = Path(sys.argv[1]); raw = (d / 'live.gray').read_bytes(); size = 256 * 192
peaks = [max(raw[i:i + size]) for i in range(0, len(raw) - size + 1, size)]
t = json.loads((d / 'play.json').read_text()).get('rec_t', [])
gaps = [round(b - a, 3) for a, b in zip(t, t[1:])]
print(json.dumps({'frames': len(peaks), 'window_s': [t[0], t[-1]] if t else None, 'black': sum(p <= 7 for p in peaks),
                  'min_peak': min(peaks) if peaks else None, 'max_gap_s': max(gaps) if gaps else None,
                  'mean_fps': round((len(t) - 1) / (t[-1] - t[0]), 2) if len(t) > 1 else None}))
