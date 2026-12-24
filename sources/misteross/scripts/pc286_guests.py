#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Replay private protected-mode desktop fixtures in the full PC286 RTL bench."""

import argparse
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time

DISK_BYTES = 260 * 16 * 63 * 512
FRAME_HEADER = b'P6\n640 480\n255\n'
FRAME_BYTES = len(FRAME_HEADER) + 640 * 480 * 3
TICK_LIMIT = 550_000_000


@dataclass(frozen=True)
class Checkpoint:
    name: str
    regions: tuple  # x, y, width, height in the RTL VGA capture
    digest: str
    key: str  # USB usage in hex, or stop after the final match

    def matches(self, frame):
        if len(frame) != FRAME_BYTES or not frame.startswith(FRAME_HEADER):
            return False
        pixels = memoryview(frame)[len(FRAME_HEADER):]
        h = hashlib.sha256()
        for x, y, width, height in self.regions:
            for row in range(y, y + height):
                start = 3 * (640 * row + x)
                h.update(pixels[start:start + 3 * width])
        return h.hexdigest() == self.digest


# Lock the versions and layouts without distributing installed media or pixels.
# Ignore changing free space, clocks and the file size totals.
DISKS = {
    'windows': 'ec73319fcdfe5f0a75a279d0a50efb8f9ceee6ffdf77eec54210803407d2799f',
    'os2': 'bf659e827a9ff1c2089e42a48b9082d00d845be798e8a6ce6595d8a08a5a8c2d',
}
TREE = ((265, 5, 96, 16), (160, 46, 105, 16), (18, 136, 135, 160))
SCENARIOS = {
    'windows': (
        Checkpoint('Program Manager and selected File Manager', ((250, 52, 130, 18), (82, 116, 68, 48)),
                   'cdd53075359352ad1f27018c49185c0cfae4101daf611f75e2045df9bd871596', '28'),
        Checkpoint('File Manager and Windows directory', ((265, 5, 96, 16), (186, 47, 114, 16), (260, 89, 82, 188)),
                   'e7aef97b0f4d48111290236f53d0b75e34ee74bf250cc7436c96941eac3a1c73', 'stop'),
    ),
    'os2': (
        Checkpoint('Desktop Manager and selected File Manager', ((182, 65, 122, 17), (255, 167, 108, 22)),
                   '975add195fbd639a87874595183bfea5642308a804bc1960f6071120963137ab', '28'),
        Checkpoint('File Manager at drive root', TREE,
                   'dcd4bb8754d87c0482067d4a7d439d9645b5862dca8b6a322c415439800d2b11', '51'),
        Checkpoint('OS2 directory selected', TREE,
                   '5180b08129f7074e87f352625430650d6993d6c3069f6ef257ea318616b45e64', 'stop'),
    ),
}


def verify_disk(guest, disk):
    if not disk.is_file() or disk.stat().st_size != DISK_BYTES:
        raise ValueError(f'{guest}: expected an installed {DISK_BYTES}-byte raw disk')
    digest = hashlib.sha256()
    with disk.open('rb') as src:
        for chunk in iter(lambda: src.read(1 << 20), b''):
            digest.update(chunk)
    if digest.hexdigest() != DISKS[guest]:
        raise ValueError(f'{guest}: wrong disk SHA-256, expected {DISKS[guest]}')


def monitor(proc, guest, frames, inbox, timeout, events):
    steps = SCENARIOS[guest]
    deadline = time.monotonic() + timeout
    heartbeat = 0
    last = 0
    while proc.poll() is None:
        now = time.monotonic()
        if now >= deadline:
            raise TimeoutError(f'{guest}: exceeded {timeout}s at {last} ticks')
        if now >= heartbeat:
            print(f'{guest}: {last} ticks, {len(events)}/{len(steps)} checkpoints', flush=True)
            heartbeat = now + 120
        time.sleep(0.25)
        if len(events) == len(steps):
            continue
        # The bench creates each PPM before writing its pixels. Revisit
        # partial frames, but never send two inputs for one snapshot.
        tick = max((int(p.stem) for p in frames.glob('*.ppm') if p.stem.isdecimal()), default=0)
        if tick <= last:
            continue
        path = frames / f'{tick}.ppm'
        if path.stat().st_size != FRAME_BYTES:
            if path.stat().st_size >= len(FRAME_HEADER):
                with path.open('rb') as ppm:
                    if ppm.read(len(FRAME_HEADER)) != FRAME_HEADER:
                        last = tick
            continue
        last = tick
        step = steps[len(events)]
        if step.matches(path.read_bytes()):
            print(f'{guest}: {tick} {step.name} -> {step.key}', flush=True)
            with inbox.open('a') as keys:
                print(step.key, file=keys)
            events.append(dict(ticks=tick, checkpoint=step.name, input=step.key))
    if proc.returncode:
        raise RuntimeError(f'{guest}: simulator exited {proc.returncode}')
    if len(events) != len(steps):
        raise RuntimeError(f'{guest}: missing {steps[len(events)].name}')
    if not steps[-1].matches((frames / 'final.ppm').read_bytes()):
        raise RuntimeError(f'{guest}: final VGA assertion failed')


def run_guest(guest, disk, model, output, timeout):
    frames = output / guest
    inbox = output / f'{guest}.keys'
    events = []
    result = dict(guest=guest, disk_sha256=DISKS[guest], checkpoints=events, passed=False)
    try:
        inbox.touch(exist_ok=False)
        env = dict(os.environ, PC286_AT_INBOX=str(inbox))
        env.pop('PC286_AT_SAVE', None)
        with (output / f'{guest}.log').open('x') as log:
            with subprocess.Popen([model, disk, frames, str(TICK_LIMIT)], cwd=model.parent.parent,
                                  env=env, stdout=log, stderr=subprocess.STDOUT) as proc:
                try:
                    monitor(proc, guest, frames, inbox, timeout, events)
                finally:
                    if proc.poll() is None:
                        proc.kill()
        verify_disk(guest, disk)
        result['passed'] = True
    except (OSError, RuntimeError, ValueError) as exc:
        result['error'] = str(exc)
    (output / f'{guest}.json').write_text(json.dumps(result, indent=2) + '\n')
    print(guest, 'PASS' if result['passed'] else 'FAIL ' + result['error'], flush=True)
    return result['passed']


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--timeout', type=int, default=28800, help='wall seconds per guest')
    args = parser.parse_args()
    if args.timeout <= 0:
        parser.error('timeout must be positive')
    disks = {}
    for guest in SCENARIOS:
        var = 'PC286_' + guest.upper() + '_DISK'
        if not os.getenv(var):
            parser.error(f'set {var} to the private installed disk')
        disk = Path(os.environ[var]).resolve()
        try:
            verify_disk(guest, disk)
        except (OSError, ValueError) as exc:
            parser.error(str(exc))
        disks[guest] = disk
    root = Path(__file__).resolve().parents[1]
    system = root / 'build/sim/fes-pc286-native/protected-system'
    model = system / 'obj/Vpc286_system_tb'
    subprocess.run(['make', 'pc286-protected-system-build', 'PYTHON=' + sys.executable],
                   cwd=root, check=True, timeout=900)
    output = Path(tempfile.mkdtemp(prefix='guests-', dir=system))
    (output / 'OWNER').write_text('owner: pc286_guests.py / FES PC286\npurpose: private simulation evidence\n'
                                  'when: guest regression reviewed\n')
    print(f'Private logs, VGA captures and results in {output}', flush=True)
    with ThreadPoolExecutor(max_workers=2) as pool:
        jobs = [pool.submit(run_guest, guest, disk, model, output, args.timeout)
                for guest, disk in disks.items()]
        results = [job.result() for job in jobs]
        return 0 if all(results) else 1


if __name__ == '__main__':
    sys.exit(main())
