"""Kit ownership, isolated FogCast host and continuous HDMI capture."""
from contextlib import ExitStack, contextmanager
from datetime import datetime, timezone
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import signal
import subprocess
import sys
import time
from urllib.error import HTTPError
from urllib.request import ProxyHandler, Request, build_opener

ROOT = Path(__file__).resolve().parents[2]
sys.path[:0] = [str(ROOT / 'scripts'), str(ROOT / 'sources/misteross')]
from package_acceptance_isolated import PrivateTarget, _minimal_config
from scripts import core_package
from scripts import pc386_wfw_kit_acceptance as hw

STATUS = Path.home() / 'kit-status'
LOCKS = Path.home() / 'fes-hil/locks'

def save(path, value):
    path.write_text(json.dumps(value, indent=2) + '\n')

def digest(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()

def latest(status, kit):
    # Both headings and timestamped bullets are used in the shared ledgers.
    # Keep the most recent marker, including unfamiliar/held states.
    marker = re.compile(rf'\bKIT {kit}\s+(?:HIL\s+)?[a-z_]+', re.I)
    for line in reversed(status.read_text().splitlines()):
        if line.startswith(('## ', '- ')):
            entry = marker.search(line)
            if entry:
                return line[entry.start():]
    return ''

def require_claim(status, kit, owner):
    line = latest(status, kit)
    claim = rf'\bKIT {kit}\s+(?:HIL\s+)?IN USE\s*(?:[:—–-]\s*|by\s+)?{re.escape(owner)}(?![\w-])'
    if not re.match(claim, line, re.I):
        raise RuntimeError(f'Kit {kit} status ownership changed. Inspect ledger.')

def status_line(status, kit, state, owner, detail):
    with status.open('a') as stream:
        stream.write(f'\n## {datetime.now(timezone.utc).isoformat()} KIT {kit} {state} — {owner}, '
                     f'PR none, local game smoke. {detail}\n')

class KitBusy(RuntimeError):
    """The runner did not acquire a claim, so another run is safe later."""


@contextmanager
def kit_claim(args, owner):
    status = STATUS / f'kit{args.kit}-STATUS.md'
    with ExitStack() as locks:
        for path in (STATUS / f'kit{args.kit}.lock', LOCKS / f'kit{args.kit}.lock',
                     LOCKS / f'lander-kit{args.kit}.lock'):
            try:
                fcntl.flock(locks.enter_context(path.open('a')), fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError as error:
                raise KitBusy(f'Kit {args.kit} is locked') from error
        with Path(str(status) + '.lock').open('a') as guard:
            fcntl.flock(guard, fcntl.LOCK_EX)
            line = latest(status, args.kit)
            if not re.match(rf'KIT {args.kit}\s+(?:HIL\s+)?FREE\b', line, re.I):
                raise KitBusy(f'Kit {args.kit} occupied: {line[:250]}')
            status_line(status, args.kit, 'IN USE', owner,
                        f'Starting core-only. Restore bundle {args.bundle}, image {args.image}. Evidence {args.out}')
        verified = []
        try:
            yield status, verified
        finally:
            with Path(str(status) + '.lock').open('a') as guard:
                fcntl.flock(guard, fcntl.LOCK_EX)
                require_claim(status, args.kit, owner)
                state = 'FREE' if verified else 'RESTORE_INCOMPLETE'
                status_line(status, args.kit, state, owner,
                            f'Baseline {"verified idle/free" if verified else "requires inspection"}. '
                            f'Bundle {args.bundle} image {args.image}. Evidence {args.out}')

def read_snapshot(client, args, target_id):
    fs = subprocess.run([args.software_status, '--action', 'status'], check=True,
                        capture_output=True, text=True, timeout=30)
    software = json.loads(fs.stdout[fs.stdout.index('{'):])
    command = ('set -e; cat /proc/sys/kernel/random/boot_id; '
               'sha256sum /media/fat/idle.rbf /media/fat/fogcast/launcher.json /media/fat/linux/u-boot.txt; '
               'cat /proc/cmdline; cat /media/fat/fogcast/releases/state.json')
    raw = subprocess.run([args.kit_ssh, command], check=True, capture_output=True,
                         text=True, timeout=30).stdout.splitlines()
    health = client.request('/v1/health')
    if not raw[0] or health.get('boot_id') != raw[0] or health.get('ready') is not True:
        raise RuntimeError('SSH helper and ready target agent must report the same boot ID')
    if target_id and health.get('target_id') != target_id:
        raise RuntimeError('configured kit target identity differs from authenticated agent health')
    api_software = health.get('software')
    if api_software and any(api_software.get(k) != software.get(k)
                            for k in ('active_bundle', 'selected', 'base_identity')):
        raise RuntimeError('target software differs from the software status helper')
    release = json.loads('\n'.join(raw[5:]))
    release = release.get('payload', release)
    return {'target_id': health.get('target_id'), 'boot_id': raw[0], 'hashes': raw[1:4], 'quirk': 'usb-storage.quirks=152d:0583:i' in raw[4],
            'image': {k: release[k] for k in ('good', 'previous', 'pending')},
            'software': {k: software.get(k) for k in ('active_bundle', 'selected', 'pending', 'base_identity')},
            'agent': client.request('/v1/status')['state'], 'lease': client.request('/v1/kit/lease')['state']}

def verify_snapshot(s, args):
    if not (s['agent'] == 'idle' and s['lease'] == 'free' and
            s['image']['good'] == args.image and not s['image']['pending'] and
            s['software']['base_identity'] == args.image and not s['software']['pending'] and
            s['software']['active_bundle'] == s['software']['selected'] == args.bundle and
            (args.kit != 'B' or s['quirk'])):
        raise RuntimeError('Kit baseline mismatch. Inspect snapshot.')

def wait_free(client):
    for _ in range(30):
        if client.request('/v1/kit/lease')['state'] == 'free':
            return
        time.sleep(1)
    raise RuntimeError('target lease still held')


class Host:
    def __init__(self, args):
        self.args = args
        self.origin = f'http://127.0.0.1:{args.port}'
        self.opener = build_opener(ProxyHandler({}))

    def api(self, path, data=None, method=None, timeout=30):
        body = json.dumps(data).encode() if data is not None else None
        request = Request(self.origin + path, body, {'Content-Type': 'application/json'}, method=method)
        try:
            with self.opener.open(request, timeout=timeout) as response:
                return json.load(response)
        except HTTPError as error:
            detail = error.read(2048).decode(errors='replace')
            raise HostAPIError(path, error.code, detail) from error

    def cli(self, *tokens):
        result = subprocess.run([self.args.fogcast, '--api', self.origin, '--json', *map(str, tokens)],
                                capture_output=True, text=True, timeout=150)
        if result.returncode:
            raise RuntimeError(f'{tokens[0]}: {result.stdout[:700]} {result.stderr[:400]}')
        return json.loads(result.stdout) if result.stdout else {}

    @contextmanager
    def start(self, target):
        home = self.args.out / 'private'
        home.mkdir(mode=0o700)
        conf = home / 'config.toml'
        fd = os.open(conf, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(fd, 'w') as stream:
            stream.write(_minimal_config(target))
        env = dict(os.environ, XDG_CONFIG_HOME=str(home / 'config'), XDG_DATA_HOME=str(home / 'data'),
                   XDG_CACHE_HOME=str(home / 'cache'))
        log_path = self.args.out / 'host.log'
        with log_path.open('w') as log:
            process = subprocess.Popen([self.args.api, '--config', conf, '--listen',
                                        f'127.0.0.1:{self.args.port}', '--headless'],
                                       env=env, stdout=log, stderr=log)
            try:
                for _ in range(40):
                    if process.poll() is not None:
                        raise RuntimeError('private FogCast host failed to start')
                    if f'FogCast API listening on {self.origin}' not in log_path.read_text():
                        time.sleep(.25)
                        continue
                    try:
                        self.api('/api/v1/health', timeout=2)
                        break
                    except OSError:
                        time.sleep(.25)
                else:
                    raise TimeoutError('private FogCast host readiness')
                yield
            finally:
                if process.poll() is None:
                    process.terminate()
                try:
                    process.wait(10)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()
                conf.unlink()


class HostAPIError(RuntimeError):
    """An HTTP error from the private FogCast host API."""

    def __init__(self, path, status, detail):
        self.path = path
        self.status = status
        self.detail = detail
        try:
            payload = json.loads(detail)
        except (TypeError, ValueError):
            payload = {}
        error = payload.get('error', {}) if isinstance(payload, dict) else {}
        self.code = error.get('code') if isinstance(error, dict) else None
        super().__init__(f'{path} returned {status}: {detail}')


def session_view(session):
    core = session.get('core_package', {})
    disk = next((unit for unit in core.get('media_units', [])
                 if unit['unit'] == 0 and unit['interface']['id'] == 'fes.media.c64-disk'), {})
    return {
        'session': session.get('id'), 'flight': session.get('flight_id'),
        'target': session.get('target'), 'target_id': session.get('target_id'),
        'state': session.get('state'), 'package': core.get('package_id'),
        'generation': core.get('generation'), 'drive': disk.get('state'),
        'media_name': session.get('media_name'),
    }


def same_active_session(expected, current):
    expected = session_view(expected)
    current = session_view(current)
    required = ('session', 'flight', 'generation')
    identity = ('session', 'flight', 'target', 'target_id', 'package', 'generation')
    return (expected['state'] == current['state'] == 'active'
            and all(expected[key] and current[key] for key in required)
            and all(expected[key] == current[key] for key in identity))


class FrameSequence:
    def __init__(self, directory, process, fps):
        self.directory = directory
        self.process = process
        self.fps = fps
        self.number = 0

    def file(self, n):
        return self.directory / f'{n:06}.png'

    def latest(self):
        if self.process.poll() is not None:
            raise RuntimeError(f'game recording stopped early; see {self.directory}/ffmpeg.log')
        while self.file(self.number + 1).is_file():
            self.number += 1
        return self.number



@contextmanager
def record_frames(directory, fps, input_args, *, max_seconds, frame_filter=None):
    directory = Path(directory)
    directory.mkdir(mode=0o700)
    filters = f'fps={fps}' if frame_filter is None else f'fps={fps},{frame_filter}'
    args = ['ffmpeg', '-hide_banner', '-loglevel', 'error', '-nostdin', *input_args,
            '-an', '-vf', filters, '-t', str(max_seconds), '-threads', '2',
            '-c:v', 'png', '-compression_level', '1', '-f', 'image2',
            '-atomic_writing', '1', str(directory / '%06d.png')]
    with (directory / 'ffmpeg.log').open('x') as log:
        process = subprocess.Popen(args, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=log)
        try:
            yield FrameSequence(directory, process, fps)
        finally:
            if process.poll() is None:
                process.send_signal(signal.SIGINT)
            try:
                process.wait(timeout=10)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
            metadata = {'fps': fps, 'argv': args, 'returncode': process.returncode,
                        'frames': sum(1 for _ in directory.glob('[0-9]*.png'))}
            (directory / 'recording.json').write_text(json.dumps(metadata, indent=2) + '\n')
