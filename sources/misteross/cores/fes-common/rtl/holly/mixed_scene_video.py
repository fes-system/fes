"""Verify the mixed-scene pass markers and motion in a kit HDMI clip."""

import argparse
import json
import subprocess
from collections import Counter, defaultdict

WIDTH, HEIGHT, FPS = 160, 120, 5
PHASES = ('floor', 'glass', 'mixed', 'foliage')


def identify(rgb, width, height):
    # Look inside the colored pass marker at guest x=32..160, y=32..72.
    colors = Counter()
    for y in range(height * 42 // 480, height * 62 // 480):
        for x in range(width * 60 // 640, width * 132 // 640):
            pos = 3 * (y * width + x)
            r, g, b = rgb[pos:pos + 3]
            if r > 154 and g < 95 and b < 126:
                colors['floor'] += 1
            if r < 100 and g > 153 and b > 153:
                colors['glass'] += 1
            if r > 153 and g > 135 and b < 100:
                colors['mixed'] += 1
            if r < 105 and g > 150 and b < 105:
                colors['foliage'] += 1
    votes = colors.most_common(1)
    if not votes or votes[0][1] < max(4, width * height // 450):
        return None, None

    # Follow the separate white stripe, which moves every guest frame.
    y = height * 54 // 480
    stripe = [x for x in range(width * 165 // 640, width * 257 // 640)
              if min(rgb[3 * (y * width + x):3 * (y * width + x) + 3]) > 173]
    return votes[0][0], stripe[0] if stripe else None


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--hdmi', required=True)
    parser.add_argument('--foliage', action='store_true')
    args = parser.parse_args()
    cmd = ['ffmpeg', '-v', 'error', '-i', args.hdmi, '-vf',
           f'fps={FPS},scale=1280:720,crop=640:480:320:120,scale={WIDTH}:{HEIGHT}',
           '-f', 'rawvideo', '-pix_fmt', 'rgb24', '-']
    frames, positions = [], defaultdict(set)
    phase_counts = Counter()
    with subprocess.Popen(cmd, stdout=subprocess.PIPE) as decoder:
        for index in range(600):
            rgb = decoder.stdout.read(WIDTH * HEIGHT * 3)
            if not rgb:
                break
            if len(rgb) != WIDTH * HEIGHT * 3:
                raise ValueError('incomplete RGB frame')
            phase, x = identify(rgb, WIDTH, HEIGHT)
            if phase and x is not None:
                phase_counts[phase] += 1
                positions[phase].add(x)
                frames.append({'capture_index': index, 'phase': phase, 'stripe_x': x})
        if decoder.wait():
            raise RuntimeError('HDMI decode failed')
    required = PHASES if args.foliage else PHASES[:3]
    passed = all(phase_counts[p] >= 3 and len(positions[p]) >= 2 for p in required)
    print(json.dumps({'verdict': 'PASS' if passed else 'FAIL', 'phase_counts': phase_counts,
                      'stripe_positions': {p: sorted(x) for p, x in positions.items()},
                      'frames': frames}, indent=2))
    return 0 if passed else 1


if __name__ == '__main__':
    raise SystemExit(main())
