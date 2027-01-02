#!/usr/bin/env python3
"""Queue-only bounded DE25 pool claim around the lander-watch adapter."""
import argparse
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys

ROOT = Path(__file__).resolve().parent
WAIT_SECONDS = 1800


def run(pool, watch, kit, needs_video, label, pr, head, build, run_dir, wait_seconds=WAIT_SECONDS, *,
        needs_serial=False):
    run_dir = Path(run_dir)
    logs = run_dir / 'logs'
    logs.mkdir(parents=True, exist_ok=True)
    marker = run_dir / 'pool-watch-started'
    # POOL: no kit was free, so take the first suitable one (including joined kits with verified USB-serial when needed).
    which = ['--joined-kits'] if kit == 'POOL' else ['--kit', kit]
    command = [sys.executable, str(pool), *which, '--wait',
               '--wait-timeout', str(wait_seconds), '--owner', f'hilq-pr{pr}-{head[:8]}']
    # 'default' is the pool default: network frame capture on any DE25 kit.
    video = 'network' if needs_video == 'default' else needs_video
    # hilq.py's word for a job without video is 'none', the pool's is 'no'.
    command += ['--needs-video', 'no' if video == 'none' else video]
    if needs_serial:
        command.append('--needs-serial')
    command += ['--run', sys.executable, str(Path(__file__).resolve()), '--claimed',
                str(watch), label, pr, head, build, str(run_dir)]
    env = os.environ.copy()
    env['DE25_RUN_DIR'] = str(run_dir)
    try:
        with (logs / 'pool.log').open('w') as log:
            rc = subprocess.run(command, env=env, stdout=log, stderr=subprocess.STDOUT).returncode
    except OSError as exc:
        rc = 127
        with (logs / 'pool.log').open('a') as log:
            print(f'could not start de25_pool: {exc}', file=log)
    if not marker.exists() and not (run_dir / 'verdict').exists():
        details = (logs / 'pool.log').read_text(errors='replace').strip().splitlines()
        note = details[-1] if details else 'no pool diagnostic'
        with (logs / 'driver.log').open('a') as log:
            print(f'DONE verdict=NOTSTARTED DE25 pool claim failed rc={rc}: {note}', file=log)
        (run_dir / 'verdict').write_text('NOTSTARTED\n')
    return rc


def main():
    if len(sys.argv) > 1 and sys.argv[1] == '--claimed':
        _, _, watch, label, pr, head, build, run_dir = sys.argv
        if label == 'POOL':
            shutil.copyfile(os.environ['DE25_RESTORE_BASELINE'], Path(run_dir, 'baseline.json'))
        # Mark only after the watcher has actually been launched.
        child = subprocess.Popen([watch, label, pr, head, build, run_dir])
        Path(run_dir, 'pool-watch-started').touch()
        return child.wait()
    parser = argparse.ArgumentParser()
    parser.add_argument('--kit', required=True)
    parser.add_argument('--wait-seconds', type=int, default=WAIT_SECONDS)
    parser.add_argument('--needs-video', required=True, choices=('default', 'yes', 'no', 'none', 'network', 'hdmi'))
    parser.add_argument('--needs-serial', action='store_true')
    parser.add_argument('label')
    parser.add_argument('pr')
    parser.add_argument('head')
    parser.add_argument('build')
    parser.add_argument('run_dir')
    args = parser.parse_args()
    if args.wait_seconds < 1: parser.error('wait-seconds must be positive')
    # J8G's runner label is D25. Every other DE25 kit, a joined one too, uses its short serial.
    # POOL stands for any kit, in both places.
    if not re.fullmatch(r'[A-Z0-9]{3}|POOL', args.kit) or args.label != ('D25' if args.kit == 'J8G' else args.kit):
        parser.error('kit and runner label do not match')
    return run(ROOT / 'de25_pool.py', ROOT / 'hil-de25-watch.sh', args.kit,
               args.needs_video, args.label, args.pr, args.head, args.build, args.run_dir, args.wait_seconds,
               needs_serial=args.needs_serial)


if __name__ == '__main__':
    sys.exit(main())
