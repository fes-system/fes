#!/usr/bin/env python3
"""B1 gate: DE25 image update, rollback and trial-watchdog recovery on Kit D25.

Runs on Powerboat under the Kit D25 ledger claim and both ledger locks. The kit
starts and ends on its recorded baseline image A and bundle. Every reboot goes
through the supported appliance path:

  G1 update   fes-update --action update A->B, reboot, trial, confirm.
  G2 rollback fes-update --action rollback B->A, trial, confirm. The
              post-confirm software refresh must settle on its own (#1469).
  G3 watchdog fes-update --action update A->B, then the client is stopped once
              activation is accepted, so the trial is never confirmed. The
              bootstrap guard runs out, the hardware watchdog resets the board
              and the next boot falls back to Good image A. UART is read
              receive-only and must show the cold reset.

Then the restore is verified with scripts/de25_restore.py and an image-gate
receipt, MENU is checked on HDMI, the baseline record's boot ID is rebased to
the new boot (the previous record is kept beside it) and the kit is released
FREE. Any failed check leaves the claim held and the ledger RESTORE_INCOMPLETE
if the restore itself cannot be verified.
"""

import argparse
import datetime
import fcntl
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request

KSSH = '/home/deano/lander-hilq/kits/kssh'
KS = Path('/home/deano/kit-status')
STATUS = KS / 'de25-TRWU8J8G-STATUS.md'
LOCKS = (KS / 'de25-TRWU8J8G-STATUS.lock', KS / 'de25-TRWU8J8G-STATUS.md.lock')
UART_LOCK = KS / 'de25-TRWU8J8G-UART.lock'
BASELINE = Path('/home/deano/fes-hil/baselines/current-restore-de25.json')
TARGET_ID = 'e2a51a4f-bae2-4041-a4e4-51f6774d4e45'
SERIAL = 'TRWU8J8G'
MAC = '02:8e:2a:b1:d3:bd'
ADDRESS = 'http://192.168.10.119:8182'
VIDEO = '/dev/v4l/by-id/fes-ms2109-hil'
SHA = re.compile(r'^[0-9a-f]{64}$')
# The software refresh after a confirmed image must settle well inside the
# supervisor's own 180 s startup budget plus stability; allow observation slack.
SETTLE_SECONDS = 600
# Guard 180 s + watchdog 30 s + two boots; prior J8G fallback took 268 s.
FALLBACK_SECONDS = 900
# After the G3 cold reset the private host can still report the trial boot
# for a while; the restore snapshot waits for it to follow the kernel.
HOST_SYNC_SECONDS = 180
# A failed step can leave an accepted activation that has not rebooted yet.
# Before the restore is verified the kit must stay on the baseline, with
# nothing staged, for this long.
QUIET_SECONDS = 90


def load_module(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class GateError(RuntimeError):
    pass


def now():
    return datetime.datetime.now(datetime.timezone.utc).isoformat()


def watchdog_reset_after_trial(uart):
    """True when a cold reset follows the moment the unconfirmed trial was seen up.

    The activation reboot into B is also a cold reset, so the marker only
    counts in the UART text captured after the trial boot was observed;
    nothing but the guard's watchdog reboots the kit after that.
    """
    return 'Reset state: Cold' in (uart.get('after_trial_text') or '')


class Gate:
    def __init__(self, args):
        self.args = args
        self.out = args.out / 'out'
        self.logs = args.out / 'logs'
        self.out.mkdir(parents=True, exist_ok=True)
        self.logs.mkdir(parents=True, exist_ok=True)
        self.receipt = {'schema': 1, 'gate': 'de25-b1-image-gate', 'kit': 'de25-j8g', 'serial': SERIAL,
                        'target_id': TARGET_ID, 'source_revision': args.revision, 'pr': args.pr,
                        'started_at': now(), 'steps': {}}
        self.lock_fds = []
        self.api = None
        self.home = args.out / 'private-home'
        self.bin = self.home / 'bin'

    # ---- utilities -----------------------------------------------------
    def log(self, message):
        line = f'{now()} {message}'
        print(line, flush=True)
        with (self.logs / 'driver.log').open('a') as handle:
            handle.write(line + '\n')

    def save(self, name, value):
        (self.out / name).write_text(json.dumps(value, indent=2, sort_keys=True) + '\n')

    def kssh(self, command, timeout=30):
        return subprocess.check_output([KSSH, 'D25', command], text=True, timeout=timeout)

    def agent(self, path):
        token = 'T=$(grep "^token" /media/fat/fogcast/agent.toml | cut -d= -f2 | xargs)'
        return json.loads(self.kssh(f'{token}; curl -fsS -m 10 -H "Authorization: Bearer $T" http://127.0.0.1:8182{path}'))

    def tool(self, name, *argv, timeout=1800, stderr=None):
        command = [str(self.bin / name), '--config', str(self.config), *argv]
        result = subprocess.run(command, text=True, capture_output=True, timeout=timeout)
        if stderr is not None:
            (self.logs / stderr).write_text(result.stderr)
        if result.returncode != 0:
            raise GateError(f'{name} {" ".join(argv)} failed: {result.stderr.strip()[-400:]}')
        return json.loads(result.stdout)

    def appliance(self):
        return self.tool('fes-update', '--action', 'status', timeout=120)

    def software(self):
        return self.tool('fes-software', '--action', 'status', timeout=120)

    # ---- preparation (before the claim) -------------------------------
    def prepare(self):
        args = self.args
        release = args.release_b
        manifest = json.loads((release / 'release.json').read_text())
        image_b = manifest.get('image_sha256')
        if not isinstance(image_b, str) or not SHA.fullmatch(image_b):
            raise GateError('image B release.json lacks image_sha256')
        digest = hashlib.sha256()
        with (release / 'rootfs.img').open('rb') as handle:
            for chunk in iter(lambda: handle.read(1 << 20), b''):
                digest.update(chunk)
        if digest.hexdigest() != image_b:
            raise GateError('image B rootfs.img does not match its release.json')
        self.baseline = json.loads(BASELINE.read_text())
        if (self.baseline.get('kit_id'), self.baseline.get('serial'), self.baseline.get('target_id')) != (
                'de25-j8g', SERIAL, TARGET_ID):
            raise GateError('baseline record is not Kit D25')
        self.image_a = self.baseline['image_sha256']
        self.bundle = self.baseline['kit_sw']
        if image_b == self.image_a:
            raise GateError('image B equals the baseline image')
        self.image_b = image_b
        self.receipt.update(image_a=self.image_a, image_b=image_b, bundle=self.bundle,
                            release_b=str(release), release_b_version=manifest.get('version'))
        fogcast = args.source / 'sources/FogCast'
        self.bin.mkdir(parents=True, exist_ok=True)
        env = dict(os.environ, GOFLAGS='-mod=readonly -buildvcs=false')
        for name in ('fogcast-api', 'fes-update', 'fes-software'):
            subprocess.run(['go', 'build', '-buildvcs=false', '-o', str(self.bin / name), './cmd/' + name],
                           cwd=fogcast, env=env, check=True, timeout=900,
                           stdout=(self.logs / 'build.log').open('a'), stderr=subprocess.STDOUT)

    # ---- claim ----------------------------------------------------------
    def claim(self):
        for path in LOCKS:
            fd = os.open(path, os.O_RDWR | os.O_CREAT, 0o664)
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                raise GateError(f'{path.name} is held by another run')
            self.lock_fds.append(fd)
        last = ''
        for line in STATUS.read_text().splitlines():
            if line.startswith('## '):
                last = line
        if 'KIT D25 FREE (baseline verified)' not in last:
            raise GateError(f'ledger is not FREE: {last}')
        with STATUS.open('a') as handle:
            handle.write(f'\n## KIT D25 IN USE (de25-j8g) — owner {self.args.owner}, PR {self.args.pr}, '
                         f'head {self.args.revision}, scope B1 image gate: fes-update update A->B+confirm, '
                         f'rollback B->A+confirm, unconfirmed B trial watchdog fallback to A (Deano approved '
                         f'image/boot changes and baseline boot_id rebase); evidence {self.args.out}; '
                         f'started {now()}.\n')
        self.claimed = True
        self.log('claimed Kit D25')

    def start_api(self):
        identity = self.kssh('cat /sys/class/net/eth0/address').strip()
        if identity != MAC:
            raise GateError(f'network identity {identity} is not J8G')
        token = self.kssh('grep "^token" /media/fat/fogcast/agent.toml | cut -d= -f2 | xargs').strip()
        if not re.fullmatch(r'[A-Za-z0-9._~-]{32,256}', token):
            raise GateError('could not read J8G agent credential')
        config_dir = self.home / '.config/fogcast'
        config_dir.mkdir(parents=True, exist_ok=True)
        self.config = config_dir / 'config.toml'
        self.config.write_text('selected_target = "de25"\nrequest_timeout_seconds = 5\n'
                               'upload_timeout_seconds = 60\n\n[[targets]]\nname = "de25"\n'
                               f'enabled = true\naddress = "{ADDRESS}"\ntarget_id = "{TARGET_ID}"\n'
                               f'agent = "{token}"\n')
        self.config.chmod(0o600)
        env = dict(os.environ, HOME=str(self.home), XDG_CONFIG_HOME=str(self.home / '.config'),
                   XDG_DATA_HOME=str(self.home / '.local/share'))
        self.api_url = 'http://127.0.0.1:19790'
        self.api = subprocess.Popen([str(self.bin / 'fogcast-api'), '--config', str(self.config),
                                     '--listen', '127.0.0.1:19790', '--headless'], env=env,
                                    stdout=(self.logs / 'private-host.log').open('w'), stderr=subprocess.STDOUT)
        for _ in range(60):
            try:
                self.host_health()
                return
            except OSError:
                time.sleep(1)
        raise GateError('private host did not become ready')

    def host_health(self):
        with urllib.request.urlopen(self.api_url + '/api/v1/health', timeout=15) as response:
            return json.load(response)

    def snapshot(self, name):
        native = self.kssh("printf 'boot_id='; cat /proc/sys/kernel/random/boot_id; printf '\\nkernel='; uname -r; "
                           "printf '\\nmac='; cat /sys/class/net/eth0/address; printf '\\nmounts\\n'; "
                           "awk '$2==\"/\" || $2==\"/media/fat\" || $2==\"/run/fogcast/fesdata3\"' /proc/mounts")
        health = self.host_health()
        conn = (health.get('target') or {}).get('connection') or {}
        mac = native.split('mac=', 1)[-1].splitlines()[0]
        state = {'kit': 'de25-j8g', 'serial': SERIAL if mac == MAC else '', 'target_id': conn.get('target_id'),
                 'boot_id': conn.get('boot_id'), 'host_health': health, 'agent_health': self.agent('/v1/health'),
                 'agent_status': self.agent('/v1/status'), 'lease': self.agent('/v1/kit/lease'),
                 'native_readonly': native, 'native_sha256': hashlib.sha256(native.encode()).hexdigest()}
        self.save(name, state)
        if state['serial'] != SERIAL or state['target_id'] != TARGET_ID:
            raise GateError('J8G identity mismatch in snapshot')
        native_boot = native.split('boot_id=', 1)[1].splitlines()[0]
        if state['boot_id'] != native_boot:
            raise GateError('host and kernel disagree on boot ID')
        return state

    # ---- settle ---------------------------------------------------------
    def settle(self, label, image, started):
        """Wait until image is Good and booted, the bundle is selected and idle.

        A blocked software operation or a recovery-required lease fails at once:
        that is the #1469 fence, and waiting cannot clear it.
        """
        observations = []
        deadline = time.monotonic() + SETTLE_SECONDS
        last_error = 'no observation'
        while time.monotonic() < deadline:
            try:
                update = self.appliance()
                software = self.software()
                lease = self.agent('/v1/kit/lease')
                health = self.agent('/v1/health')
            except (GateError, subprocess.SubprocessError, OSError, json.JSONDecodeError) as error:
                last_error = str(error)
                time.sleep(5)
                continue
            pending = software.get('pending') or {}
            observation = {'at': time.monotonic() - started, 'boot_id': update.get('boot_id'),
                           'image': update.get('image_sha256'), 'good': update.get('good'),
                           'trial': update.get('trial'), 'software_pending': pending.get('phase'),
                           'selected': software.get('selected'), 'active': software.get('active_bundle'),
                           'lease': lease.get('state'), 'ready': health.get('ready')}
            if not observations or {k: v for k, v in observation.items() if k != 'at'} != \
                    {k: v for k, v in observations[-1].items() if k != 'at'}:
                observations.append(observation)
            if pending.get('phase') == 'blocked' or lease.get('state') in ('blocked', 'recovery-required'):
                self.save(f'{label}-observations.json', observations)
                self.save(f'{label}-software-status.json', software)
                raise GateError(f'{label}: software activation fenced ({pending.get("reason") or lease.get("state")})')
            if (update.get('image_sha256') == image and update.get('good') == image and not update.get('trial')
                    and not update.get('pending') and not update.get('corrupt')
                    and not pending and software.get('selected') == self.bundle
                    and software.get('active_bundle') == self.bundle and not software.get('storage_error')
                    and lease.get('state') == 'free' and health.get('ready') is True):
                self.save(f'{label}-observations.json', observations)
                self.save(f'{label}-appliance-status.json', update)
                self.save(f'{label}-software-status.json', software)
                return update, time.monotonic() - started
            last_error = json.dumps(observation)
            time.sleep(5)
        self.save(f'{label}-observations.json', observations)
        raise GateError(f'{label}: did not settle on image {image[:8]} in {SETTLE_SECONDS}s; last {last_error}')

    # ---- steps ------------------------------------------------------------
    def preflight(self):
        status = self.appliance()
        self.save('p0-appliance-status.json', status)
        self.before = self.snapshot('baseline-before.json')
        if (status.get('image_sha256') != self.image_a or status.get('good') != self.image_a or status.get('trial')
                or status.get('pending') or status.get('corrupt')):
            raise GateError('kit is not stable on baseline image A')
        software = self.software()
        self.save('p0-software-status.json', software)
        if software.get('selected') != self.bundle or software.get('pending'):
            raise GateError('kit is not idle on the baseline bundle')
        self.receipt['steps']['p0'] = {'passed': True, 'boot_id': status['boot_id'],
                                       'good': status.get('good'), 'previous': status.get('previous')}

    def g1_update(self):
        before = self.appliance()
        started = time.monotonic()
        result = self.tool('fes-update', '--action', 'update', '--board', 'de25-nano',
                           '--release', str(self.args.release_b), stderr='g1-fes-update.log')
        self.save('g1-fes-update.json', result)
        status, elapsed = self.settle('g1', self.image_b, started)
        if status.get('boot_id') == before.get('boot_id') or status.get('previous') != self.image_a:
            raise GateError('G1: update did not boot B with A retained as previous')
        self.receipt['steps']['g1_update'] = {'passed': True, 'seconds': round(elapsed, 1),
                                              'before_boot_id': before['boot_id'], 'boot_id': status['boot_id'],
                                              'good': status['good'], 'previous': status['previous']}

    def g2_rollback(self):
        before = self.appliance()
        started = time.monotonic()
        result = self.tool('fes-update', '--action', 'rollback', stderr='g2-fes-update.log')
        confirmed = time.monotonic()
        self.save('g2-fes-update.json', result)
        status, elapsed = self.settle('g2', self.image_a, started)
        if status.get('boot_id') == before.get('boot_id') or status.get('previous') != self.image_b:
            raise GateError('G2: rollback did not boot A with B retained as previous')
        self.receipt['steps']['g2_rollback'] = {
            'passed': True, 'seconds': round(elapsed, 1),
            'confirm_to_software_settled_seconds': round(elapsed - (confirmed - started), 1),
            'issue_1469': 'post-confirm software refresh settled without acknowledge',
            'before_boot_id': before['boot_id'], 'boot_id': status['boot_id'],
            'good': status['good'], 'previous': status['previous']}

    def g3_watchdog(self):
        before = self.appliance()
        lock_fd = os.open(UART_LOCK, os.O_RDWR | os.O_CREAT, 0o600)
        try:
            fcntl.flock(lock_fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            os.close(lock_fd)
            raise GateError('J8G UART lock is held')
        uart_json = self.out / 'g3-uart.json'
        serial = load_module(self.args.source / 'scripts/de25_serial_recovery.py', 'de25_serial_recovery')
        try:
            uart_fd, identity = serial.open_j8g(writable=False)
        except Exception:
            fcntl.flock(lock_fd, fcntl.LOCK_UN)
            os.close(lock_fd)
            raise
        chunks, stop = [], threading.Event()

        def read_uart():
            while not stop.is_set():
                chunk = serial.capture(uart_fd, 0.5)
                if chunk:
                    chunks.append(chunk)

        reader = threading.Thread(target=read_uart, daemon=True)
        trial_uart_offset = None
        reader.start()
        try:
            started = time.monotonic()
            client = subprocess.Popen([str(self.bin / 'fes-update'), '--config', str(self.config), '--action', 'update',
                                       '--board', 'de25-nano', '--release', str(self.args.release_b)],
                                      stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True)
            accepted = False
            with (self.logs / 'g3-fes-update.log').open('w') as log:
                for line in client.stderr:
                    log.write(line)
                    log.flush()
                    if 'activation accepted' in line:
                        accepted = True
                        break
                    if re.search(r'activation (rejected|outcome uncertain|response lost)', line):
                        break
                client.send_signal(signal.SIGTERM)
                try:
                    client.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    client.kill()
                    client.wait()
            if not accepted:
                raise GateError('G3: activation of the unconfirmed trial was not cleanly accepted')
            activated = time.monotonic()
            self.log('G3: activation accepted; client stopped, trial will not be confirmed')
            trial = None
            fallback = None
            observations = []
            deadline = activated + FALLBACK_SECONDS
            while time.monotonic() < deadline:
                try:
                    status = self.appliance()
                except (GateError, subprocess.SubprocessError):
                    time.sleep(5)
                    continue
                observation = {'at': round(time.monotonic() - activated, 1), 'boot_id': status.get('boot_id'),
                               'image': status.get('image_sha256'), 'trial': status.get('trial'),
                               'good': status.get('good')}
                if not observations or observation['boot_id'] != observations[-1]['boot_id'] or \
                        observation['trial'] != observations[-1]['trial']:
                    observations.append(observation)
                if status.get('trial') and status.get('image_sha256') == self.image_b and \
                        status.get('boot_id') != before['boot_id']:
                    if trial is None:
                        trial = observation
                        # Everything before this point includes the activation
                        # reboot into B, which is itself a cold reset. Only a
                        # reset after the trial is up can be the watchdog's.
                        trial_uart_offset = sum(len(chunk) for chunk in list(chunks))
                if (trial and status.get('boot_id') not in (before['boot_id'], trial['boot_id'])
                        and status.get('image_sha256') == self.image_a and not status.get('trial')):
                    fallback = observation
                    break
                time.sleep(5)
            self.save('g3-boot-observations.json', observations)
            if trial is None:
                raise GateError('G3: the unconfirmed B trial boot was never observed')
            if fallback is None:
                raise GateError('G3: the kit did not fall back to A after the unconfirmed trial')
        finally:
            stop.set()
            reader.join(timeout=5)
            os.close(uart_fd)
            fcntl.flock(lock_fd, fcntl.LOCK_UN)
            os.close(lock_fd)
            raw = b''.join(chunks)
            self.save('g3-uart.json', {'schema': 1, 'serial': SERIAL, 'receive_only': True, **identity,
                                       'trial_uart_offset': trial_uart_offset,
                                       'text': raw.decode('utf-8', 'replace'),
                                       'after_trial_text': (raw[trial_uart_offset:].decode('utf-8', 'replace')
                                                            if trial_uart_offset is not None else '')})
        status, elapsed = self.settle('g3', self.image_a, started)
        cold = watchdog_reset_after_trial(json.loads(uart_json.read_text()))
        self.receipt['steps']['g3_watchdog'] = {
            'passed': cold, 'seconds': round(elapsed, 1),
            'trial_boot_id': trial['boot_id'], 'fallback_boot_id': status['boot_id'],
            'trial_seen_after_seconds': trial['at'], 'fallback_seen_after_seconds': fallback['at'],
            'uart_cold_reset': cold, 'good': status['good'], 'previous': status.get('previous')}
        if not cold:
            raise GateError('G3: UART did not show a cold reset after the unconfirmed trial was up')

    # ---- restore ----------------------------------------------------------
    def capture_menu(self):
        evidence = Path(tempfile.mkdtemp(prefix='restore-menu.', dir=self.out))
        for attempt in range(1, 13):
            if attempt > 1:
                time.sleep(5)
            frame = evidence / f'{attempt}.png'
            capture = subprocess.run(['timeout', '-k', '3s', '15s', 'ffmpeg', '-nostdin', '-hide_banner', '-loglevel',
                                      'error', '-f', 'v4l2', '-i', VIDEO, '-vf', 'select=gte(n\\,10)',
                                      '-frames:v', '1', '-threads', '1', str(frame)], capture_output=True)
            if capture.returncode != 0 or not frame.exists() or not frame.stat().st_size:
                continue
            ocr = subprocess.run(['timeout', '-k', '3s', '10s', 'tesseract', str(frame), 'stdout', '--psm', '11'],
                                 capture_output=True, text=True)
            text = ocr.stdout
            (evidence / f'{attempt}.txt').write_text(text)
            flat = ' '.join(text.split())
            if re.search(r'\bRoom\s+failed\b', flat, re.I):
                continue
            lines = [line.strip() for line in text.splitlines()]
            if ((re.search(r'\bFES\b', text, re.I) and any(re.fullmatch(r'Home', l, re.I) for l in lines)) or
                    re.search(r'\bWelcome\s+to\s+FES\b', flat, re.I) or
                    (any(re.fullmatch(r'FES[\s|]+Library', l, re.I) for l in lines) and re.search(r'\bHome\b', text, re.I))):
                self.log(f'restored MENU verified in {frame}')
                return True
        return False

    def synced_snapshot(self, name):
        deadline = time.monotonic() + HOST_SYNC_SECONDS
        while True:
            try:
                return self.snapshot(name)
            except GateError as error:
                if 'disagree on boot ID' not in str(error) or time.monotonic() >= deadline:
                    raise
                self.log(f'{name}: host has not followed the kernel boot yet; retrying')
                time.sleep(5)

    def quiesce(self):
        """Wait for the baseline image and bundle, then prove no transition is still staged."""
        status, _ = self.settle('restore', self.image_a, time.monotonic())
        time.sleep(QUIET_SECONDS)
        again = self.appliance()
        if (again.get('boot_id') != status.get('boot_id') or again.get('image_sha256') != self.image_a
                or again.get('good') != self.image_a or again.get('trial') or again.get('pending')
                or again.get('corrupt')):
            self.save('restore-quiesce.json', {'settled': status, 'after_quiet': again})
            raise GateError('kit did not stay quiescent on the baseline image before the restore check')
        return again

    def restore(self):
        self.quiesce()
        after = self.synced_snapshot('baseline-after.json')
        command = [sys.executable, str(self.args.source / 'scripts/de25_restore.py'), '--baseline', str(BASELINE),
                   '--before', str(self.out / 'baseline-before.json'), '--after', str(self.out / 'baseline-after.json')]
        if after['boot_id'] != self.before['boot_id']:
            # The gate rebooted the kit; bind the new boot with an image-gate receipt.
            gate_receipt = {'schema': 1, 'serial': SERIAL, 'command': 'de25-image-gate', 'target_id': TARGET_ID,
                            'before_boot_id': self.before['boot_id'], 'after_boot_id': after['boot_id'],
                            'final_image_sha256': ((after['host_health'].get('target') or {}).get('artifacts') or {})
                            .get('image_sha256'), 'gate_receipt': str(self.out / 'gate-receipt.json')}
            self.save('image-gate-restore-receipt.json', gate_receipt)
            command += ['--serial-recovery', str(self.out / 'image-gate-restore-receipt.json')]
        # Otherwise a step failed before any reboot: ordinary same-boot verification.
        verify = subprocess.run(command, capture_output=True, text=True)
        (self.out / 'restore-verification.json').write_text(verify.stdout)
        if verify.returncode != 0:
            raise GateError('de25_restore verification failed')
        if not self.capture_menu():
            raise GateError('restored MENU not verified on HDMI')
        return after

    def rebase_baseline(self, after):
        stamp = datetime.datetime.now(datetime.timezone.utc).strftime('%Y%m%dT%H%M%SZ')
        backup = BASELINE.with_name(f'current-restore-de25.before-b1-image-gate-{stamp}.json')
        shutil.copy2(BASELINE, backup)
        record = dict(self.baseline)
        record.update(boot_id=after['boot_id'], baseline_state_sha256=after['native_sha256'],
                      parent_baseline=str(backup), verified_at_utc=now(),
                      verified_restore_evidence=str(self.args.out))
        temporary = BASELINE.with_name(BASELINE.name + '.b1gate.tmp')
        temporary.write_text(json.dumps(record, indent=2, sort_keys=True) + '\n')
        os.replace(temporary, BASELINE)
        self.receipt['baseline_rebase'] = {'previous_record': str(backup), 'boot_id': after['boot_id'],
                                           'baseline_state_sha256': after['native_sha256']}

    # ---- run --------------------------------------------------------------
    def run(self):
        self.claimed = False
        self.prepare()
        self.claim()
        gate_error = None
        restored = False
        try:
            self.start_api()
            self.preflight()
            for step in (self.g1_update, self.g2_rollback, self.g3_watchdog):
                self.log(f'start {step.__name__}')
                step()
                self.log(f'pass {step.__name__}')
                self.save('gate-receipt.json', self.receipt)
        except Exception as error:  # record and continue to restore checks
            gate_error = f'{type(error).__name__}: {error}'
            self.log(f'gate failed: {gate_error}')
        try:
            if gate_error is None or self.receipt['steps'].get('p0'):
                after = self.restore()
                self.rebase_baseline(after)
                restored = True
        except Exception as error:
            self.receipt['restore_error'] = f'{type(error).__name__}: {error}'
            self.log(f'restore failed: {error}')
        passed = gate_error is None and restored
        self.receipt.update(gate_error=gate_error, restore_verified=restored, passed=passed, finished_at=now())
        self.save('gate-receipt.json', self.receipt)
        with STATUS.open('a') as handle:
            if restored:
                handle.write(f'\n## KIT D25 FREE (baseline verified) — de25-j8g; B1 image gate '
                             f'{"PASS" if passed else "FAIL"} head={self.args.revision} image={self.image_a} '
                             f'bundle={self.bundle} restore=PASS; baseline boot_id rebased to '
                             f'{self.receipt["baseline_rebase"]["boot_id"]}; released {now()}. '
                             f'Evidence {self.args.out}\n')
            else:
                handle.write(f'\n## KIT D25 RESTORE_INCOMPLETE — B1 image gate head {self.args.revision}; '
                             f'restore not verified. Keep D25 out of dispatch; owner {self.args.owner} '
                             f'holds it. Evidence {self.args.out}\n')
        return 0 if passed else 1

    def close(self):
        if self.api is not None:
            self.api.terminate()
            try:
                self.api.wait(timeout=10)
            except subprocess.TimeoutExpired:
                self.api.kill()
        for fd in self.lock_fds:
            os.close(fd)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--release-b', type=Path, required=True, help='image B release directory')
    parser.add_argument('--source', type=Path, required=True, help='clean FES checkout at --revision')
    parser.add_argument('--revision', required=True)
    parser.add_argument('--out', type=Path, required=True)
    parser.add_argument('--owner', required=True)
    parser.add_argument('--pr', required=True)
    args = parser.parse_args(argv)
    if not re.fullmatch(r'[0-9a-f]{40}', args.revision):
        parser.error('--revision must be a full commit')
    head = subprocess.check_output(['git', '-C', str(args.source), 'rev-parse', 'HEAD'], text=True).strip()
    if head != args.revision:
        parser.error(f'--source is at {head}, not {args.revision}')
    # The gate builds the clients from --source and runs its restore helpers
    # from it, so the receipt's revision must be all of the code in play.
    dirty = subprocess.check_output(['git', '-C', str(args.source), 'status', '--porcelain',
                                     '--untracked-files=all'], text=True)
    if dirty.strip():
        parser.error('--source has uncommitted or untracked changes')
    gate = Gate(args)
    try:
        return gate.run()
    except GateError as error:
        print(f'B1 gate: {error}', file=sys.stderr)
        return 3 if not getattr(gate, 'claimed', False) else 1
    finally:
        gate.close()


if __name__ == '__main__':
    raise SystemExit(main())
