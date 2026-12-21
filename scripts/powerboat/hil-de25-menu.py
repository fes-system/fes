#!/usr/bin/env python3
"""Exact DE25 MENU package smoke through the volatile development-core API."""
from pathlib import Path
import datetime
import hashlib
import json
import os
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

API = PKG = OUT = VIDEO = VIDEO_MODE = FOGCAST = FRAMES = None
OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}))
RESULT = None


def settle_frame(capture, is_ready, timeout=10.0, interval=1.0,
                 clock=time.monotonic, sleep=time.sleep):
    """Retry failed or not-yet-ready captures and retain the last good file."""
    started = clock()
    attempts = 0
    failed_captures = 0
    last_frame = None
    while True:
        attempts += 1
        captured = capture()
        if captured is not None:
            last_frame = captured
        else:
            failed_captures += 1
        elapsed = max(0.0, clock() - started)
        if captured is not None and is_ready(captured):
            result = dict(captured)
            result.update({'settled': True, 'attempts': attempts,
                           'settle_s': round(elapsed, 3),
                           'elapsed_s': round(elapsed, 3), 'timed_out': False})
            return result
        remaining = timeout - elapsed
        if remaining <= 0:
            if captured is None and failed_captures < 6:
                sleep(interval)
                continue
            result = dict(last_frame) if last_frame is not None else None
            if result is not None:
                result.update({'settled': False, 'attempts': attempts,
                               'settle_s': None, 'elapsed_s': round(elapsed, 3),
                               'timed_out': True})
            return result
        sleep(min(interval, remaining))


def core_video_ready(frame, bad_shas, home_shas=()):
    return (bool(frame) and frame.get('settled') is True and
            frame.get('w') == 1920 and frame.get('h') == 1080 and
            frame.get('center_sha') not in set(bad_shas) and
            frame.get('center_sha') not in set(home_shas))


def record(name, ok, detail=''):
    RESULT['checks'][name] = {'ok': bool(ok), 'detail': detail}
    print(f"{datetime.datetime.now().isoformat(timespec='seconds')} {name} {'PASS' if ok else 'FAIL'} {detail}", flush=True)


def request(path, payload=None):
    data = json.dumps(payload).encode() if payload is not None else None
    headers = {'Content-Type': 'application/json'} if data is not None else {}
    req = urllib.request.Request(API + path, data=data, headers=headers)
    try:
        with OPENER.open(req, timeout=90) as response:
            return response.status, json.loads(response.read())
    except urllib.error.HTTPError as error:
        return error.code, json.loads(error.read())


def selected_video_source(api, mode, local_device):
    if mode.strip().lower() in ('network', 'none', 'no'):
        return api.rstrip('/') + '/api/v1/session/frame?source=auto&format=png'
    return local_device


def fetch_network_frame(url, path, timeout, opener=None):
    """Save one PNG from the host frame endpoint, or return False on capture failure."""
    if not url.startswith(('http://', 'https://')):
        return False
    opener = opener or OPENER
    try:
        with opener.open(url, timeout=timeout) as response:
            if response.status != 200 or response.headers.get_content_type() != 'image/png':
                return False
            payload = response.read((8 << 20) + 1)
    except (urllib.error.URLError, TimeoutError, OSError):
        return False
    if len(payload) > (8 << 20) or not payload.startswith(b'\x89PNG\r\n\x1a\n'):
        return False
    path.write_bytes(payload)
    return True


def frame(name, attempts=6, capture_timeout=25, settle_visible=True,
          settle_timeout=10.0):
    path = FRAMES / f'{name}.png'
    capture_attempt = 0

    def capture():
        nonlocal capture_attempt
        attempt = capture_attempt
        capture_attempt += 1
        if VIDEO.startswith(('http://', 'https://')):
            if not fetch_network_frame(VIDEO, path, capture_timeout):
                return None
        else:
            args = ['timeout', '-k', '1', str(capture_timeout), 'ffmpeg', '-nostdin', '-loglevel', 'error', '-y', '-f', 'v4l2']
            if attempt % 2:
                args += ['-input_format', 'mjpeg']
            args += ['-i', VIDEO, '-vf', 'select=gte(n\\,15)', '-frames:v', '1', str(path)]
            if subprocess.run(args, stdin=subprocess.DEVNULL, capture_output=True).returncode != 0:
                return None
        if not path.exists() or path.stat().st_size <= 2000:
            return None
        raw = subprocess.run(['ffmpeg', '-nostdin', '-loglevel', 'error', '-i', str(path), '-f', 'rawvideo', '-pix_fmt', 'rgb24', '-'], stdin=subprocess.DEVNULL, capture_output=True).stdout
        count = len(raw) // 3
        if count == 0:
            return None
        width = 1920 if count >= 1920 * 1080 else 1280
        height = count // width
        bright = 0
        total = 0
        digest = hashlib.sha256()
        for y in range(height // 4, 3 * height // 4, 4):
            for x in range(width // 4, 3 * width // 4, 4):
                offset = (y * width + x) * 3
                pixel = raw[offset:offset + 3]
                digest.update(pixel)
                bright += sum(pixel) / 3 > 40
                total += 1
        value = {'path': str(path), 'size': path.stat().st_size, 'width': width,
                 'height': height, 'center_sha': digest.hexdigest()[:16],
                 'bright_fraction': round(bright / max(1, total), 4)}
        return value

    if not settle_visible:
        # Safe-black polling must be able to observe a captured black frame.
        for _ in range(attempts):
            value = capture()
            if value is not None:
                value.update({'settled': True, 'attempts': capture_attempt,
                              'settle_s': 0.0, 'elapsed_s': 0.0, 'timed_out': False})
                (OUT / f'{name}.json').write_text(json.dumps(value, indent=2) + '\n')
                return value
            if capture_attempt < attempts:
                time.sleep(1)
        return None

    bad_shas = {x.strip() for x in os.environ.get('C_BAD_SHAS', 'e6da5040cd854e91').split(',') if x.strip()}
    value = settle_frame(capture, lambda item: item.get('center_sha') not in bad_shas,
                         timeout=settle_timeout, interval=1.0)
    if value is not None:
        (OUT / f'{name}.json').write_text(json.dumps(value, indent=2) + '\n')
    return value


def is_safe_black(value):
    return bool(value) and value.get('width') == 1920 and value.get('height') == 1080 and value.get('bright_fraction') == 0


def safe_black_status(value, package_id):
    """Check the runtime's hardware-acknowledged MENU bootstrap on network-only kits."""
    if not isinstance(value, dict) or value.get('ok') is not True:
        return False, 'runtime status unavailable'
    active = value.get('active_package')
    menu = value.get('menu_display')
    if value.get('state') != 'running_development':
        return False, 'runtime is not running the development package'
    if not isinstance(active, dict) or active.get('package_id') != package_id:
        return False, 'active package identity changed'
    descriptor = active.get('descriptor') or {}
    if (descriptor.get('core') or {}).get('id') != 'fes.menu':
        return False, 'active package is not fes.menu'
    if not isinstance(menu, dict) or menu.get('available') is not True or menu.get('package_id') != package_id:
        return False, 'MENU display is unavailable or belongs to another package'
    if menu.get('displayed_sequence') != 0 or menu.get('underflows') != 0 or menu.get('error') is not None:
        return False, 'MENU is no longer at its confirmed black bootstrap state'
    live = menu.get('live')
    if not isinstance(live, dict):
        return False, 'MENU scanout health has not been measured'
    if (live.get('enabled') is not True or live.get('faulted') is not False or
            live.get('quiesced') is not False or live.get('underflows_total') != 0 or
            live.get('recovery_abandoned') is not False or
            live.get('scanout_frame') not in ('matching', 'unknown')):
        return False, 'live MENU scanout reports a fault or changed frame'
    return True, f'package={package_id} displayed_sequence=0 underflows=0'


def read_runtime_status(status_cmd=None, run=subprocess.run):
    status_cmd = status_cmd or os.environ.get('C_MENU_STATUS_CMD', '')
    if not _executable(status_cmd):
        return None
    try:
        proc = run([status_cmd], capture_output=True, text=True, timeout=5)
    except (OSError, subprocess.SubprocessError, TimeoutError):
        return None
    if proc.returncode != 0:
        return None
    try:
        return json.loads(proc.stdout)
    except json.JSONDecodeError:
        return None


def wait_for_safe_black_status(read_status, package_id, clock, sleep,
                               timeout=10.0, interval=0.25):
    """Wait for two consecutive hardware-status polls at MENU's black sequence zero."""
    started = clock()
    attempts = 0
    consecutive = 0
    last_status = None
    last_detail = 'runtime status unavailable'
    while True:
        attempts += 1
        try:
            last_status = read_status()
        except Exception:
            last_status = None
        ready, last_detail = safe_black_status(last_status, package_id)
        consecutive = consecutive + 1 if ready else 0
        elapsed = max(0.0, clock() - started)
        if consecutive >= 2:
            return {'ok': True, 'status': last_status, 'detail': last_detail,
                    'elapsed_s': round(elapsed, 3), 'attempts': attempts, 'timed_out': False}
        remaining = timeout - elapsed
        if remaining <= 0:
            return {'ok': False, 'status': last_status, 'detail': last_detail,
                    'elapsed_s': round(elapsed, 3), 'attempts': attempts, 'timed_out': True}
        sleep(min(interval, remaining))


def _executable(path):
    return bool(path) and os.access(path, os.X_OK)


# The first present lands about 13s after tenfoot restarts, and the status
# socket can drop while that restart is in progress. One read at activation
# still sees displayed_sequence 0.
MENU_SETTLE_TIMEOUT = 45.0
MENU_SETTLE_INTERVAL = 1.0


def _marker_commands():
    """Status command, serial command, and the judge tool. Empty means unused."""
    status_cmd = os.environ.get('C_MENU_STATUS_CMD', '')
    serial_cmd = os.environ.get('C_MENU_SERIAL_CMD', '')
    tool = os.environ.get('C_MENU_READY_TOOL', '')
    if not _executable(status_cmd):
        status_cmd = ''
    if not _executable(serial_cmd):
        serial_cmd = ''
    return status_cmd, serial_cmd, tool


def refresh_live_boundary(run=subprocess.run):
    """Record a new supervisor-log boundary for the check that is about to start.

    The log is append-only. A marker already in it belongs to an earlier
    activation and must not satisfy this one. A missing command means the
    caller is not using the live reader.
    """
    command = os.environ.get('C_MENU_BOUNDARY_CMD', '')
    if not _executable(command):
        return False
    proc = run([command], capture_output=True, text=True)
    return proc.returncode == 0


def _read_marker_sample(status_cmd, serial_cmd, run):
    """One status line, or None when the socket read failed, plus serial text.

    A non-zero status command is a transient socket loss. It is not a sample
    and it does not end the settle window.
    """
    status_line = None
    if status_cmd:
        proc = run([status_cmd], capture_output=True, text=True)
        if proc.returncode == 0 and proc.stdout.strip():
            status_line = proc.stdout.strip().splitlines()[-1]
    serial_text = ''
    if serial_cmd:
        proc = run([serial_cmd], capture_output=True, text=True)
        if proc.returncode == 0:
            serial_text = proc.stdout
    return status_line, serial_text


def _marker_settled(tool, status_lines, serial_text, run):
    """True when two status polls have settled or the serial marker is present.

    A status sample that was read and is not ready does not block the serial
    line. The menu smoke is waiting for the first present, and that line is
    the fallback while displayed_sequence is still 0.
    """
    with tempfile.TemporaryDirectory(prefix='fes-menu-ready-') as temporary:
        root = Path(temporary)
        statuses = root / 'statuses.jsonl'
        statuses.write_text(''.join(line + '\n' for line in status_lines))
        serial = root / 'serial.txt'
        serial.write_text(serial_text or '')
        judged = run([sys.executable, tool, '--statuses', str(statuses), '--serial', str(serial),
                      '--serial-if-not-ready'], capture_output=True, text=True)
        return judged.returncode == 0


def wait_for_structured_menu(timeout=MENU_SETTLE_TIMEOUT, interval=MENU_SETTLE_INTERVAL,
                             clock=time.monotonic, sleep=time.sleep, run=subprocess.run,
                             refresh_boundary=True):
    """Poll until the menu marker settles, or return False when the window ends.

    None means neither command is configured, so the caller keeps the
    brightness check. A missing judge tool is configured and not ready.
    The fes.menu smoke records the boundary before bundle activation and
    before Stop, then passes ``refresh_boundary=False`` so the wait keeps
    that snapshot. Tenfoot prints ``FES_MENU_READY`` once per process, and
    a snapshot taken after the present cannot see it.
    """
    status_cmd, serial_cmd, tool = _marker_commands()
    if not status_cmd and not serial_cmd:
        return None
    if not tool or not os.path.isfile(tool):
        return False
    if refresh_boundary:
        refresh_live_boundary(run)
    started = clock()
    status_lines = []
    while True:
        status_line, serial_text = _read_marker_sample(status_cmd, serial_cmd, run)
        if status_line:
            status_lines.append(status_line)
        if _marker_settled(tool, status_lines, serial_text, run):
            return True
        remaining = timeout - max(0.0, clock() - started)
        if remaining <= 0:
            return False
        sleep(min(interval, remaining))


def structured_menu_ready(run=subprocess.run):
    """True/False from one status or serial read, or None when neither is configured.

    HDMI pixels stay diagnostic. A missing command path is unconfigured, so a
    runner that has not built the status reader keeps the brightness check.
    The smoke uses wait_for_structured_menu; this one-shot remains for a
    caller that already waited.
    """
    status_cmd, serial_cmd, tool = _marker_commands()
    if not status_cmd and not serial_cmd:
        return None
    if not tool or not os.path.isfile(tool):
        return False
    lines = []
    if status_cmd:
        for _ in range(2):
            status_line, _serial_text = _read_marker_sample(status_cmd, '', run)
            if status_line:
                lines.append(status_line)
    _status_line, serial_text = _read_marker_sample('', serial_cmd, run)
    return _marker_settled(tool, lines, serial_text, run)


def menu_picture_visible(frame):
    return bool(frame) and frame.get('settled') and frame.get('bright_fraction', 0) > 0.01


def menu_up(frame, marker=None):
    """The marker decides when a status or serial command is configured."""
    if marker is None:
        marker = structured_menu_ready()
    if marker is None:
        return menu_picture_visible(frame)
    return bool(marker)


def wait_for_safe_black(capture, clock, sleep, timeout=10.0, interval=0.25):
    """Poll captures until MENU settles to safe black or the wall-clock window expires."""
    started = clock()
    attempts = 0
    last_frame = None
    while True:
        attempts += 1
        captured = capture()
        if captured is not None:
            last_frame = captured
        elapsed = max(0.0, clock() - started)
        if is_safe_black(captured) and elapsed <= timeout:
            return {'ok': True, 'frame': last_frame, 'settle_s': round(elapsed, 3),
                    'elapsed_s': round(elapsed, 3), 'attempts': attempts, 'timed_out': False}
        remaining = timeout - elapsed
        if remaining <= 0:
            return {'ok': False, 'frame': last_frame, 'settle_s': None,
                    'elapsed_s': round(elapsed, 3), 'attempts': attempts, 'timed_out': True}
        sleep(min(interval, remaining))


def configure_runtime():
    """Load kit-specific settings only for an actual script run."""
    global API, PKG, OUT, VIDEO, VIDEO_MODE, FOGCAST, FRAMES, RESULT
    API = os.environ['C_API']
    PKG = Path(os.environ['C_PKG'])
    OUT = Path(os.environ['C_OUT'])
    VIDEO_MODE = os.environ.get('C_VIDEO_MODE', 'auto')
    VIDEO = selected_video_source(API, VIDEO_MODE, os.environ['C_VID'])
    FOGCAST = os.environ.get('C_FOGCAST') or str(Path.home() / '.local/bin/fogcast')
    OUT.mkdir(parents=True, exist_ok=True)
    FRAMES = OUT / 'frames'
    FRAMES.mkdir(parents=True, exist_ok=True)
    RESULT = {'kit': os.environ.get('C_KIT', 'D25'), 'head': os.environ['C_HEAD'], 'package': str(PKG), 'checks': {}}


def run():
    configure_runtime()
    try:
        status, health = request('/api/v1/health')
        record('private_host_ready', status == 200 and health.get('ready') and health.get('target', {}).get('reachable'), str(health.get('host', '')))
        home = frame('00-home')
        # The shell recorded this boundary before bundle activation.
        home_marker = wait_for_structured_menu(refresh_boundary=False)
        record('menu_before_load_visible', menu_up(home, home_marker),
               f'marker={home_marker} frame={home}')
        if not RESULT['checks']['private_host_ready']['ok'] or not RESULT['checks']['menu_before_load_visible']['ok']:
            raise RuntimeError('pre-load menu/host check failed')

        loaded = subprocess.run([FOGCAST, '--api', API, '--json', 'core-load', str(PKG)],
                                capture_output=True, text=True, timeout=240)
        (OUT / 'core-load.out').write_text(loaded.stdout + loaded.stderr)
        record('exact_package_core_load', loaded.returncode == 0, (loaded.stdout + loaded.stderr).strip()[:300])
        if loaded.returncode != 0:
            raise RuntimeError('exact package core-load failed')
        try:
            load_result = json.loads(loaded.stdout)
        except json.JSONDecodeError as error:
            raise RuntimeError(f'core-load did not return JSON: {error}') from error
        package_id = (load_result.get('core_package') or {}).get('package_id')
        record('loaded_exact_package_id', package_id == PKG.stem, str(package_id))

        status, session = request('/api/v1/session')
        core = session.get('core_package') or {}
        active = status == 200 and session.get('state') == 'active' and session.get('execution') == 'fpga_development' and core.get('package_id') == package_id
        record('exact_menu_active', active, json.dumps({'state': session.get('state'), 'execution': session.get('execution'), 'package_id': core.get('package_id')}))
        if VIDEO.startswith(('http://', 'https://')):
            settle = wait_for_safe_black_status(read_runtime_status, package_id,
                                                time.monotonic, time.sleep,
                                                timeout=10.0, interval=0.25)
            active_status = settle['status'] or {}
            detail = (f"runtime_status={settle['detail']}; settle_s={settle['elapsed_s']}; "
                      f"attempts={settle['attempts']}" if settle['ok'] else
                      f"runtime_status={settle['detail']}; timeout after {settle['elapsed_s']}s; "
                      f"attempts={settle['attempts']}")
            value = {'capture': 'runtime_status', 'state': active_status.get('state'),
                     'active_package': active_status.get('active_package'),
                     'menu_display': active_status.get('menu_display'),
                     'settle_s': settle['elapsed_s'], 'attempts': settle['attempts'],
                     'elapsed_s': settle['elapsed_s'], 'timed_out': settle['timed_out']}
        else:
            def capture_loaded():
                return frame('10-menu-loaded', attempts=1, capture_timeout=2, settle_visible=False)

            settle = wait_for_safe_black(capture_loaded, time.monotonic, time.sleep, timeout=10.0, interval=0.25)
            active_frame = settle['frame']
            detail = (f"{active_frame}; settle_s={settle['settle_s']}; attempts={settle['attempts']}" if settle['ok'] else
                      f"{active_frame}; timeout after {settle['elapsed_s']}s; attempts={settle['attempts']}")
            value = dict(active_frame or {})
            value.update({'settle_s': settle['settle_s'], 'attempts': settle['attempts'],
                          'elapsed_s': settle['elapsed_s'], 'timed_out': settle['timed_out']})
        record('loaded_menu_safe_black', settle['ok'], detail)
        # Persist the final frame/status evidence and its settle timing.
        loaded_json = OUT / '10-menu-loaded.json'
        loaded_json.write_text(json.dumps(value, indent=2) + '\n')
    finally:
        try:
            # Tenfoot may present again before Stop returns, and it prints
            # the marker only once. Snapshot the log before the request.
            refresh_live_boundary()
            stop_status, stopped = request('/api/v1/session/stop', {'target': 'de25'})
            (OUT / 'stop.json').write_text(json.dumps(stopped, indent=2) + '\n')
            time.sleep(5)
            session_status, idle = request('/api/v1/session')
            idle_ok = session_status == 200 and idle.get('state') == 'idle'
            record('stop_returns_idle', stop_status == 200 and idle_ok, json.dumps({'stop_status': stop_status, 'state': idle.get('state')}))
            restored = frame('20-menu-after-stop')
            restored_marker = wait_for_structured_menu(refresh_boundary=False)
            record('menu_after_stop_visible', menu_up(restored, restored_marker),
                   f'marker={restored_marker} frame={restored}')
        except Exception as error:
            record('stop_restore', False, repr(error))
        checks = RESULT['checks']
        RESULT['verdict'] = 'PASS' if checks and all(value['ok'] for value in checks.values()) else 'FAIL'
        (OUT / 'menu-result.json').write_text(json.dumps(RESULT, indent=2, sort_keys=True) + '\n')
        print('DE25 MENU ' + RESULT['verdict'], flush=True)
    return 0 if RESULT['verdict'] == 'PASS' else 1


if __name__ == '__main__':
    raise SystemExit(run())
