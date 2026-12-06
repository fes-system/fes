#!/usr/bin/env python3
"""audiocheck.py WAV...: the corpus's silent-audio check for a ZX81-family case (the baseline cells have no sound
hardware). Reads the HDMI audio the hold driver recorded (16-bit stereo, 48 kHz) and reports, per file, the length,
the per-second RMS and peak sample (absolute, full scale 32767), and the seconds above the limits. A run passes when
no second exceeds peak PEAK_LIMIT (about -30 dBFS): no tone, click or burst on a silent machine. Prints JSON lines."""
import json, struct, sys, wave
PEAK_LIMIT, RMS_LIMIT = 1000, 300
for path in sys.argv[1:]:
    w = wave.open(path, 'rb'); rate, ch, width = w.getframerate(), w.getnchannels(), w.getsampwidth()
    assert width == 2, 'expected 16-bit audio'
    secs = []
    while True:
        b = w.readframes(rate)
        if not b: break
        s = struct.unpack('<%dh' % (len(b) // 2), b)
        rms = (sum(x * x for x in s) / len(s)) ** 0.5
        secs.append((rms, max(abs(x) for x in s)))
    loud = [i for i, (r, p) in enumerate(secs) if p > PEAK_LIMIT or r > RMS_LIMIT]
    print(json.dumps({'file': path, 'seconds': len(secs), 'rate': rate, 'channels': ch,
                      'max_rms': round(max((r for r, _ in secs), default=0), 1), 'max_peak': max((p for _, p in secs), default=0),
                      'seconds_over_limit': len(loud), 'first_over': loud[:10], 'silent': not loud and len(secs) > 0}))
