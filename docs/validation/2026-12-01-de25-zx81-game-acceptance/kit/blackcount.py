#!/usr/bin/env python3
"""blackcount.py DIR...: count black HDMI frames: frames whose peak luma (ffmpeg gray) is 7 or less, the
peak <= 7 rule used on #2453 and #2481.

PNG grabs count one frame each, skipping the restore and before-claim grabs. Each .mkv capture is decoded frame by
frame. The 20 s videos are 60 fps encodes of the 30 fps MS2109 capture, so one captured frame counts twice.
Uses only ffmpeg and the standard library. Prints one JSON object per DIR."""
import json, pathlib, subprocess, sys

PEAK = 7

def frames(path):
    p = subprocess.run(['ffmpeg', '-v', 'error', '-i', str(path), '-f', 'rawvideo', '-pix_fmt', 'gray', '-'],
                       check=True, stdout=subprocess.PIPE)
    probe = subprocess.run(['ffprobe', '-v', 'error', '-select_streams', 'v:0', '-show_entries',
                            'stream=width,height', '-of', 'csv=p=0', str(path)], check=True,
                           stdout=subprocess.PIPE, text=True).stdout.split(',')
    size = int(probe[0]) * int(probe[1])
    data = p.stdout
    return [max(data[i:i + size]) for i in range(0, len(data) - size + 1, size)]

def main():
    for d in sys.argv[1:]:
        d = pathlib.Path(d)
        out = {'dir': str(d), 'grabs': 0, 'black_grabs': [], 'videos': {}}
        for png in sorted(d.rglob('*.png')):
            if 'restore' in png.name or png.name == 'hdmi-before.png':
                continue
            out['grabs'] += 1
            if frames(png)[0] <= PEAK:
                out['black_grabs'].append(str(png.relative_to(d)))
        for mkv in sorted(d.rglob('*.mkv')):
            peaks = frames(mkv)
            out['videos'][str(mkv.relative_to(d))] = {'frames': len(peaks), 'black': sum(p <= PEAK for p in peaks)}
        print(json.dumps(out))

if __name__ == '__main__':
    main()
