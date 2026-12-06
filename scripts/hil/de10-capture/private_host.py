#!/usr/bin/env python3
"""Run-owned, loopback FogCast host and normal CLI for the guarded Kit B E2E."""

import hashlib
import http.client
import json
import math
import os
from pathlib import Path
import re
import secrets
import subprocess
import threading
import tomllib
from urllib.parse import urlsplit


ROOT = Path(__file__).resolve().parents[3]
PACKAGE = os.environ.get('FES_PC386_PACKAGE_ID', '')
PACKAGE_SHA = os.environ.get('FES_PC386_ARCHIVE_SHA256', '')
DRIVE_SHA = 'a6977555a58e19040978906948a134dc55a8fd78afb54df489cc82d56cc33e7c'
GEOMETRY = {'cylinders': 260, 'heads': 16, 'sectors_per_track': 63}


def insist(condition, message):
    if not condition:
        raise RuntimeError(message)


def digest(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def safe_code(value):
    err = value.get('error')
    code = err.get('code', '') if isinstance(err, dict) else ''
    return code if re.fullmatch(r'[A-Z_]{1,48}', code) else 'FAILED'


SPOOL_FIELDS = ("bytes_received","bytes_written","receive_ms","spool_ms","read_calls","max_read_gap_ms",
                "max_read_ms","write_calls","max_write_ms","queue_peak_blocks","peak_allocated_blocks",
                "buffer_waits","max_buffer_wait_ms")


def save_spool(line, directory):
    if 'native recording spool' not in line:
        return
    try:
        record = json.loads(line)
        if record.get('msg') != 'native recording spool':
            return
    except (ValueError, AttributeError):
        record = dict(re.findall(r'([a-z_]+)="?([a-zA-Z0-9_.+-]*)"?', line))
    capture = str(record.get('capture_id',''))
    if not re.fullmatch(r'[a-f0-9]{64}',capture):
        return
    numeric={}
    for key in SPOOL_FIELDS:
        value=str(record.get(key,''))
        if value.isdigit():
            numeric[key]=int(value)
        elif key.endswith('_ms'):
            try:
                number=float(value)
            except ValueError:
                continue
            if math.isfinite(number) and number>=0:
                numeric[key]=number
    profile = dict(capture_id=capture,**numeric)
    for key in ('failure_stage',):
        if key in record and record[key] in ('','accept','read','byte_limit','write','close'):
            profile[key] = record[key]
    with (directory/'recording-spool.jsonl').open('a') as f:
        f.write(json.dumps(profile,sort_keys=True)+'\n')


class PrivateHost:
    def __init__(self, run_dir, api_binary, cli_binary, *, owner,
                 source_config=Path.home()/'.config/fogcast/config.toml', target='kit2', recordings=None):
        self.directory = Path(run_dir).resolve()
        self.recordings = Path(recordings or self.directory/'recordings').resolve()
        self.config = self.directory/'config.toml'
        self.api_binary, self.cli_binary = Path(api_binary).resolve(), Path(cli_binary).resolve()
        self.owner, self.target, self.source_config = owner, target, Path(source_config)
        self.target_id = self.game = self.origin = self.proc = None
        self.env = {}
        self._owns_config = False

    def start(self):
        insist(self.target == 'kit2' and self.owner, 'private host requires the selected Kit B claim')
        status = (Path.home()/'kit-status/kitB-STATUS.md').read_text()
        pattern = r'\bKIT B (?:FREE|IN USE|HOLD|HELD|CLAIMED|RESTORE_INCOMPLETE)\b'
        lines = [line for line in status.splitlines() if re.search(pattern, line)]
        claim = r'\bKIT B IN USE:\s*' + re.escape(self.owner) + r'(?:[\s,;)]|$)'
        insist(lines and re.search(claim, lines[-1]), 'current Kit B claim does not match the runner owner')
        with self.source_config.open('rb') as stream:
            pairs = [v for v in tomllib.load(stream).get('targets', []) if v.get('name') == self.target]
        insist(len(pairs) == 1, 'the named target must have one pairing')
        target = pairs[0]
        insist(target.get('enabled') is True and target.get('address') == 'http://fes-kit-b:8182'
                and target.get('agent') and re.fullmatch(r'[0-9a-f-]{36}', target.get('target_id', '')),
                'the configured pairing does not identify the expected Kit B')
        return self._start_configured(target)

    def _start_configured(self, target):
        self.directory.mkdir(mode=0o700)
        self.recordings.mkdir(mode=0o700, exist_ok=True)
        insist(self.recordings.is_dir() and self.recordings.stat().st_mode & 0o077 == 0,
                'the host recording directory must be private')
        for subdir in ('state', 'staging', 'tmp', 'xdg-state', 'xdg-config', 'xdg-cache', 'xdg-data'):
            (self.directory/subdir).mkdir(mode=0o700)
        self.target_id = target['target_id']
        q = json.dumps
        data = '\n'.join([f'selected_target = {q(self.target)}',
                          f'state = {q(str(self.directory/"state"))}',
                          f'staging = {q(str(self.directory/"staging"))}',
                          'request_timeout_seconds = 30', 'upload_timeout_seconds = 420',
                          '[mesh]', 'ensure = false', 'placement = false',
                          '[remote_input]', 'enabled = true', '[[targets]]', 'enabled = true',
                          *(f'{key} = {q(target[key])}' for key in ('target_id', 'name', 'address', 'agent')), ''])
        with os.fdopen(os.open(self.config, os.O_EXCL | os.O_WRONLY | os.O_CREAT, 0o600), 'w') as cfg:
            self._owns_config = True
            cfg.write(data)
        self.env = {key: value for key, value in os.environ.items()
                    if not key.startswith('FOGCAST_') and not key.lower().endswith('_proxy')}
        self.env.update({'FOGCAST_RECORDING_DIR': str(self.recordings),
                         'FOGCAST_RECORDING_ENCODER': str(ROOT/'scripts/pc386_native_capture.py'),
                         'TMPDIR': str(self.directory/'tmp'), 'NO_PROXY': '*',
                         **{'XDG_'+k.upper()+'_HOME': str(self.directory/('xdg-'+k))
                            for k in ('state', 'config', 'cache', 'data')}})
        ready = threading.Event()
        try:
            self.proc = subprocess.Popen([self.api_binary, '--headless', '--config', self.config,
                                          '--listen', '127.0.0.1:0'], cwd=self.directory, env=self.env,
                                         stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                         stderr=subprocess.STDOUT, text=True, errors='replace')
            def watch(stream):
                try:
                    for line in stream:
                        save_spool(line, self.directory)
                        match = re.fullmatch(r'FogCast API listening on (http://127\.0\.0\.1:[0-9]{1,5})\s*', line)
                        if match:
                            self.origin = match.group(1)
                            ready.set()
                finally:
                    stream.close()
                    ready.set()
            threading.Thread(target=watch, args=(self.proc.stdout,), daemon=True).start()
            insist(ready.wait(25) and self.origin and self.proc.poll() is None,
                    'private fogcast-api failed to announce its loopback listener')
            return self.origin
        except BaseException:
            self.close()
            raise

    def cli_result(self, *args, timeout=420):
        insist(self.proc and self.proc.poll() is None and self.origin, 'private host is unavailable')
        try:
            run = subprocess.run([self.cli_binary, '--api', self.origin, '--json', *map(str, args)],
                                 cwd=self.directory, env=self.env, stdin=subprocess.DEVNULL,
                                 capture_output=True, timeout=timeout)
        except subprocess.TimeoutExpired:
            raise RuntimeError('private fogcast CLI timed out') from None
        try:
            value = json.loads(run.stdout)
        except ValueError:
            raise RuntimeError(f'private fogcast CLI returned invalid JSON (exit {run.returncode})') from None
        insist(isinstance(value, dict), 'private fogcast CLI did not return a JSON object')
        return run.returncode, value

    def cli(self, *args, timeout=420):
        rc, value = self.cli_result(*args, timeout=timeout)
        insist(rc == 0, f'fogcast {args[0]} exited {rc} ({safe_code(value)})')
        return value

    def request(self, method, path, body=None, headers=None, timeout=45):
        insist(self.proc and self.proc.poll() is None and self.origin, 'private host is unavailable')
        insist(path.startswith('/api/v1/') and method in ('GET', 'POST', 'PUT', 'DELETE', 'PATCH'),
                'invalid private-host API request')
        connection = http.client.HTTPConnection('127.0.0.1', urlsplit(self.origin).port, timeout=timeout)
        req_headers = {'Accept': 'application/json', **(headers or {})}
        payload = None if body is None else json.dumps(body).encode()
        if payload is not None:
            req_headers['Content-Type'] = 'application/json'
        try:
            connection.request(method, path, payload, req_headers)
            resp = connection.getresponse()
            data = resp.read((4 << 20) + 1)
            insist(len(data) <= 4 << 20, 'oversized private API reply')
            try:
                value = json.loads(data)
            except ValueError:
                raise RuntimeError(f'private API returned invalid JSON (HTTP {resp.status})') from None
            if not 200 <= resp.status < 300:
                raise RuntimeError(f'private API {method} {path} returned HTTP {resp.status} ({safe_code(value)})')
            return value
        finally:
            connection.close()

    def setup(self, package, drive):
        package = Path(package).resolve()
        if isinstance(drive, tuple):
            image, record = drive
            image = Path(image).resolve()
        else:
            image = Path(drive).resolve()
            record = json.loads(image.with_suffix('.json').read_text())
        insist(digest(package) == PACKAGE_SHA, 'unexpected sealed pc386 archive bytes')
        insist(record.get('geometry') == GEOMETRY and record.get('sha256') == DRIVE_SHA,
                'unexpected Wolf3D reference or geometry')
        imported = self.cli('core-install', package)
        insist(imported.get('package_id') == PACKAGE, 'incorrect pc386 host catalog package')
        disk = self.cli('core-hard-disk-install', image)
        insist(disk.get('media_id') == DRIVE_SHA and disk.get('size') == image.stat().st_size,
                'host catalog imported a different disk')
        entry = self.cli('core-entry', 'Wolf3D E2E '+secrets.token_hex(6), PACKAGE, 'hard-disk', DRIVE_SHA)
        insist(entry.get('core_id') == 'fes.pc386' and entry.get('package_id') == PACKAGE
                and entry.get('media_id') == DRIVE_SHA and entry.get('media_role') == 'hard-disk'
                and entry.get('game_id'), 'private game catalog entry has unexpected identity')
        entry = self.cli('core-disk-geometry', entry['game_id'], PACKAGE, DRIVE_SHA, '260/16/63')
        insist(entry.get('disk_geometry') == GEOMETRY, 'private catalog did not store drive geometry')
        self.game = entry['game_id']
        return self.game

    def launch(self):
        insist(self.game, 'prepare a private game entry first')
        session = self.cli('launch', self.game)
        core = session.get('core_package') or {}
        insist(session.get('state') == 'active' and session.get('id') and session.get('target') == self.target
                and session.get('target_id') == self.target_id and session.get('game_id') == self.game
                and session.get('execution') == 'fpga_native' and core.get('package_id') == PACKAGE
                and core.get('core_id') == 'fes.pc386' and core.get('generation', 0) > 0,
                'normal FogCast launcher returned an unexpected session')
        return session

    def status(self):
        return self.cli('status')

    def stop(self):
        value = self.cli('stop')
        insist(value.get('state') == 'idle', 'normal FogCast stop did not reach idle')
        return value

    def close(self):
        if self.proc and self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(20)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait(10)
        if self._owns_config:
            self.config.unlink(missing_ok=True)
            self._owns_config = False
