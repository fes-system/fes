#!/usr/bin/env python3
"""zxlive.py: live 256x192 grey frames of a ZX81-family picture, for closed-loop play.

FrameSource runs one ffmpeg process that writes raw 256x192 gray frames to a
pipe. A reader thread keeps the newest frame, its arrival time (monotonic) and
a counter, and can append every frame to a raw recording. The same code reads
EightyOne's display (x11grab, inside the reference container) and Kit D25's
HDMI capture (v4l2, inside the hold driver); only the ffmpeg input differs.

cells(frame, glyphs, rows, cols) decodes chosen cells to character codes
(code c normal, c+128 inverse, -1 unknown) with the threshold fixed at 128.
"""
import subprocess, threading, time

W, H = 256, 192


def x11_cmd(display, x, y, fps=50):
    return ['ffmpeg', '-loglevel', 'error', '-f', 'x11grab', '-framerate', str(fps), '-video_size', f'{W}x{H}',
            '-i', f'{display}+{x},{y}', '-f', 'rawvideo', '-pix_fmt', 'gray', '-']


def v4l2_cmd(device, crop):
    """crop = (w, h, x, y) of the 256x192 picture in the capture, in capture pixels."""
    cw, ch, cx, cy = crop
    return ['ffmpeg', '-loglevel', 'error', '-f', 'v4l2', '-i', device,
            '-vf', f'crop={cw}:{ch}:{cx}:{cy},scale={W}:{H}:flags=neighbor,format=gray',
            '-f', 'rawvideo', '-pix_fmt', 'gray', '-']


class FrameSource:
    def __init__(self, cmd, record=None, window=None, t0=0.0, snap_dir=None, snap_every=0):
        self.p = subprocess.Popen(cmd, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, bufsize=0)
        self.frame, self.t, self.n = None, 0.0, 0
        self.rec = open(record, 'wb') if record else None
        self.rec_times = []
        self.window = (t0 + window[0], t0 + window[1]) if window else None
        self.snap_dir, self.snap_every, self.t0, self.next_snap = snap_dir, snap_every, t0, t0
        self.snaps = []
        self.cv = threading.Condition()
        self.alive = True
        threading.Thread(target=self._run, daemon=True).start()

    def _run(self):
        size = W * H
        buf = b''
        while self.alive:
            chunk = self.p.stdout.read(size - len(buf))
            if not chunk:
                break
            buf += chunk
            if len(buf) < size:
                continue
            now = time.monotonic()
            if self.rec and (not self.window or self.window[0] <= now <= self.window[1]):
                self.rec.write(buf)
                self.rec_times.append(now)
            if self.snap_dir and self.snap_every and now >= self.next_snap:
                name = 'snap-%07.2f.pgm' % (now - self.t0)
                with open(self.snap_dir + '/' + name, 'wb') as f:
                    f.write(b'P5\n256 192\n255\n' + buf)
                self.snaps.append(name)
                self.next_snap = now + self.snap_every
            with self.cv:
                self.frame, self.t, self.n = buf, now, self.n + 1
                self.cv.notify_all()
            buf = b''
        self.alive = False
        with self.cv:
            self.cv.notify_all()

    def next(self, after, timeout=2.0):
        """Wait for a frame newer than counter `after`; return (n, t, frame) or None."""
        end = time.monotonic() + timeout
        with self.cv:
            while self.n <= after and self.alive:
                left = end - time.monotonic()
                if left <= 0:
                    return None
                self.cv.wait(left)
            if self.n <= after:
                return None
            return self.n, self.t, self.frame

    def close(self):
        self.alive = False
        self.p.terminate()
        try:
            self.p.wait(timeout=5)
        except subprocess.TimeoutExpired:
            self.p.kill()
        if self.rec:
            self.rec.close()


def glyph_table(charset):
    g = {}
    for c in range(64):
        rows = charset[c * 8:c * 8 + 8]
        bits = bytes((r >> (7 - b)) & 1 for r in rows for b in range(8))
        g.setdefault(bits, c)
        g.setdefault(bytes(1 - v for v in bits), c + 128)
    return g


def cell_bits(frame, row, col, thr=128):
    base = row * 8 * W + col * 8
    return bytes(1 if frame[base + y * W + x] < thr else 0 for y in range(8) for x in range(8))


def cells(frame, glyphs, rows, cols, thr=128):
    out = []
    for r in rows:
        out.append([glyphs.get(cell_bits(frame, r, c, thr), -1) for c in cols])
    return out


def ink(frame, x0, y0, x1, y1, thr=128):
    """Count of dark pixels in a box (ZX pixel coordinates)."""
    n = 0
    for y in range(y0, y1):
        row = frame[y * W + x0:y * W + x1]
        n += sum(1 for v in row if v < thr)
    return n
