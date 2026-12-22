#!/usr/bin/env python3
"""Boot, save, and relaunch PC286 in the FesOS DE25 PR shell under the kit pool.

Use a 64/16/63 DOS image with a FAT volume at LBA 63. The test preserves the
base image, uses a unique game identity, and verifies the saved delta after
the standard serial-bound restore. The supplied fcore is a runner fixture;
the PC286 shell is the core under test.
"""
import argparse
import importlib.util
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import sys
import time

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'scripts'))
from de25_conformance import grab
spec = importlib.util.spec_from_file_location('fesos_2b', ROOT / 'scripts/powerboat/verify_fesos_2b.py')
base = importlib.util.module_from_spec(spec)
spec.loader.exec_module(base)


def ocr_frame(path):
    """Read the DOS screen at its original and half capture resolution."""
    texts = []
    for psm in ('6', '11'):
        ocr = subprocess.run(['tesseract', str(path), 'stdout', '--psm', psm], capture_output=True, timeout=30)
        texts.append(ocr.stdout.decode(errors='replace'))
    # Keep ordinary OCR for prompts and errors; a restricted alphabet can
    # distinguish short hexadecimal markers in the DOS font.
    ocr = subprocess.run(['tesseract', str(path), 'stdout', '--psm', '6', '-c',
                          'tessedit_char_whitelist=0123456789abcdefp'],
                         capture_output=True, timeout=30)
    texts.append(ocr.stdout.decode(errors='replace'))
    # The physical capture can make individual characters too large for
    # Tesseract. Keep the scaled image alongside the evidence frame.
    half = path.with_name(path.stem + '-half.png')
    scaled = subprocess.run(['ffmpeg', '-nostdin', '-loglevel', 'error', '-y', '-i', str(path),
                             '-vf', 'scale=iw/2:ih/2:flags=area', str(half)],
                            capture_output=True, timeout=30)
    if scaled.returncode == 0 and half.is_file():
        ocr = subprocess.run(['tesseract', str(half), 'stdout', '--psm', '6'], capture_output=True, timeout=30)
        texts.append(ocr.stdout.decode(errors='replace'))
    # Sparse-text OCR at double size recognizes an otherwise isolated DOS
    # prompt, including the blinking cursor, in the kit's displayed frame.
    prompt = path.with_name(path.stem + '-prompt.png')
    scaled = subprocess.run(['ffmpeg', '-nostdin', '-loglevel', 'error', '-y', '-i', str(path),
                             '-vf', 'scale=iw*2:ih*2:flags=neighbor', str(prompt)],
                            capture_output=True, timeout=30)
    if scaled.returncode == 0 and prompt.is_file():
        ocr = subprocess.run(['tesseract', str(prompt), 'stdout', '--psm', '12'], capture_output=True, timeout=30)
        texts.append(ocr.stdout.decode(errors='replace'))
    return '\n'.join(texts)


def screen_contains_marker(text, marker):
    """Allow two OCR edits on one line; disk readback checks the exact bytes."""
    expected = re.sub(r'[^a-z0-9]', '', marker.lower())
    if len(expected) < 12:
        return False
    for line in text.splitlines():
        actual = re.sub(r'[^a-z0-9]', '', line.lower())
        # Edit distance to any substring of this line. OCR can drop a glyph
        # altogether as well as confuse it with another character.
        previous = list(range(len(expected) + 1))
        for char in actual:
            current = [0]
            for i, wanted in enumerate(expected, 1):
                current.append(min(current[-1] + 1, previous[i] + 1,
                                   previous[i - 1] + (char != wanted)))
            if current[-1] <= 2:
                return True
            previous = current
    return False


def guest_startup_error(text):
    if re.search(r'(?i)bad\s+or\s+missing\s+command\s+interpreter', text):
        return 'a missing command interpreter'
    if re.search(r'(?i)no\s+bootable\s+disk', text):
        return 'no bootable disk'
    return ''


def dos_prompt_ready(text):
    """Require an empty prompt, not the prompt prefix of a startup command."""
    return bool(re.search(r"(?im)^[ \t]*c(?:[:i1l'][ \t]*)?(?:[\\/n}\]][ \t]*)?[>_\-][ \t]*_?[ \t]*$", text))


class Pc286Runner(base.Runner):
    def __init__(self, *args, shell, disk, disk_sha, network_only=False, **kwargs):
        super().__init__(*args, **kwargs)
        self.shell, self.disk, self.disk_sha = shell, disk, disk_sha
        self.network_only = network_only
        self.game = 'pc286-de25-hil-' + secrets.token_hex(6)
        self.marker = 'pc286' + secrets.token_hex(4)
        (self.D / 'kit' / 'pc286-identity.json').write_text(json.dumps({
            'game_id': self.game, 'marker': self.marker, 'disk_sha256': self.disk_sha,
        }, indent=2) + '\n')

    def snapshot(self, name, tok, tries=12):
        if not name.startswith('post-'):
            return super().snapshot(name, tok, tries=tries)
        # A booting Linux supervisor can take a short maintenance lease after
        # its first free report. Save all observations and wait for stable
        # free samples; the serial-bound restore verifier still checks every
        # identity, bundle, idle-state, and lease condition on both snapshots.
        deadline = time.monotonic() + 180
        consecutive = 0
        attempt = 0
        while time.monotonic() < deadline:
            attempt += 1
            observed = super().snapshot(f'{name}-lease-{attempt:02d}', tok, tries=tries)
            status = json.loads(observed.read_text())
            if (status.get('lease') or {}).get('state') == 'free':
                consecutive += 1
                if consecutive >= 3:
                    final = self.D / 'kit' / f'snapshot-{name}.json'
                    shutil.copyfile(observed, final)
                    return final
            else:
                consecutive = 0
            time.sleep(3)
        raise RuntimeError(f'{name}: Linux lease did not remain free')

    def storage_preflight(self):
        # Staging can evict old images or incomplete uploads. Refuse before
        # the boot trial if it would replace another person's staged data.
        text = self.kssh_text("if test -d /run/fogcast/fesdata3/staged-disk-images; then ls -a /run/fogcast/fesdata3/staged-disk-images; fi", timeout=30)
        entries = [s for s in text.splitlines() if s not in ('.', '..')]
        if any(s.startswith('.stage-') for s in entries):
            raise RuntimeError('existing incomplete disk stage; preserve it')
        disk_present = self.disk_sha + '.img' in entries
        if disk_present:
            path = '/run/fogcast/fesdata3/staged-disk-images/' + self.disk_sha + '.img'
            proof = self.kssh_text(f"test -f {path} && test ! -L {path} && wc -c < {path} && sha256sum {path}", timeout=60).splitlines()
            if len(proof) != 2 or proof[0].strip() != str(self.disk.stat().st_size) or proof[1].split()[0] != self.disk_sha:
                raise RuntimeError('existing staged disk differs; preserve it')
        images = [s for s in entries if re.fullmatch(r'[0-9a-f]{64}\.img', s)]
        if not disk_present and len(images) >= 4:
            raise RuntimeError('staging would evict an existing kit disk')
        (self.D / 'kit' / 'staging-preflight.json').write_text(json.dumps({'entries': entries, 'disk_already_staged': disk_present}, indent=2) + '\n')
        return disk_present

    def write_verdict(self, restore_verified, **kwargs):
        images = dict(kwargs['images'])
        with self.shell.open('rb') as shell:
            images['pc286-shell.fhshell'] = base.hashlib.file_digest(shell, 'sha256').hexdigest()
        images['pc286-disk-base'] = self.disk_sha
        kwargs['images'] = images
        super().write_verdict(restore_verified, **kwargs)
        verdict_path = self.D / 'verdict.json'
        verdict = json.loads(verdict_path.read_text())
        verdict['harness'] = str(Path(__file__).resolve())
        verdict['video_scope'] = 'network-display' if self.network_only else 'physical-hdmi'
        if verdict.get('verdict') == 'PASS':
            verdict['verdict'] = 'PENDING_READBACK'
        verdict_path.write_text(json.dumps(verdict, indent=2) + '\n')

    def exercise_fesos_http(self, url, tok, _fcore, _package, **_kwargs):
        lease = self.claim_lease(url, tok, 'pc286-de25-hil')
        headers = {'X-FogCast-Kit-Lease': lease}
        checks = {}
        created = False
        shell_started = False
        pkg = ''
        current_generation = None

        def req(method, path, body=None, ctype=None, timeout=30, extra=None, expected=(200,)):
            hdr = dict(headers)
            if ctype:
                hdr['Content-Type'] = ctype
            if extra:
                hdr.update(extra)
            status, _, raw = self.http_req(url, tok, method, path, body=body, headers=hdr, timeout=timeout)
            if status not in expected:
                raise RuntimeError(f'{method} {path}: HTTP {status}: {raw[:500]!r}')
            return json.loads(raw) if raw else {}

        def action(data, timeout=180):
            return req('POST', '/v1/session/hdmi-pr-shell', json.dumps(data).encode(), 'application/json', timeout)

        def tap(key, modifiers=0):
            req('POST', '/v1/development/input/keyboard', json.dumps({'action': 'tap', 'key': key, 'modifiers': modifiers, 'hold_ms': 100}).encode(), 'application/json', 20)
            time.sleep(.17)

        def type_text(text):
            for char in text:
                if char == '\n':
                    tap('enter')
                elif char == ' ':
                    tap('space')
                elif char == '>':
                    tap('period', 2)
                else:
                    tap(char.lower())

        def display_status(name):
            try:
                binding = {'X-FogCast-Package-ID': pkg, 'X-FogCast-Core-Generation': str(current_generation)}
                info = req('POST', '/v1/session/cpu-hdmi', b'{"action":"status"}', 'application/json', extra=binding)
                (self.D / 'kit' / (name + '-cpu-hdmi.json')).write_text(json.dumps(info, indent=2) + '\n')
            except Exception as exc:
                self.log(f'CPU-HDMI status unavailable: {exc}')

        def frame(name, physical=False):
            path = self.D / 'kit' / (name + '.png')
            if physical:
                if not grab('/dev/v4l/by-id/fes-ms2109-hil', path):
                    raise RuntimeError('physical HDMI capture failed')
            else:
                source = 'display' if self.network_only else 'auto'
                status, meta, raw = self.http_req(url, tok, 'GET', f'/v1/display/frame?source={source}&format=png', timeout=30)
                if status != 200 or not raw.startswith(b'\x89PNG\r\n\x1a\n'):
                    raise RuntimeError(f'guest frame unavailable: HTTP {status}: {raw[:100]!r}')
                # Refuse MENU, old sessions, and unproven scanout slots. Auto
                # may return either the raw capture or the displayed frame.
                expected = {'x-fes-core-id': 'fes.pc286', 'x-fes-package-id': pkg,
                            'x-fes-core-generation': str(current_generation)}
                if any(meta.get(k) != v for k, v in expected.items()):
                    raise RuntimeError(f'guest frame identity mismatch: {meta}')
                allowed_sources = ('display',) if self.network_only else ('raw', 'display')
                if meta.get('x-fes-frame-source') not in allowed_sources or not meta.get('x-fes-frame-sequence', '').isdigit() or int(meta['x-fes-frame-sequence']) == 0:
                    raise RuntimeError(f'guest frame has no published source sequence: {meta}')
                (self.D / 'kit' / (name + '-metadata.json')).write_text(json.dumps(meta, indent=2) + '\n')
                path.write_bytes(raw)
            text = ocr_frame(path)
            (self.D / 'kit' / (name + '.txt')).write_text(text)
            return text

        def wait_screen(name, predicate, timeout=240):
            until = time.monotonic() + timeout
            n = 0
            while time.monotonic() < until:
                n += 1
                try:
                    text = frame(f'{name}-{n:02d}')
                except (OSError, RuntimeError, subprocess.TimeoutExpired) as exc:
                    self.log(f'frame {name} pending: {exc}')
                else:
                    error = guest_startup_error(text)
                    if error:
                        raise RuntimeError(f'{name}: guest reported {error}')
                    if predicate(text):
                        return text
                time.sleep(6)
            display_status(name)
            raise RuntimeError(f'{name}: expected guest screen was not observed')

        try:
            # Admission policy stays intact: an unsigned bundle, if not
            # accepted by the kit's configured policy, fails this test.
            result = req('POST', '/v1/hdmi-pr-shells', self.shell.read_bytes(), 'application/octet-stream', 240, expected=(200, 201))
            pkg = result['bundle']['package_id']
            created = bool(result.get('created'))
            if not re.fullmatch('[0-9a-f]{64}', pkg) or 'pc286' not in result['bundle']['personas']:
                raise RuntimeError('installed shell does not contain PC286')
            checks['shell_package'] = {'package_id': pkg, 'created': created}
            if not self.already_staged:
                staged = req('POST', '/v1/library/disk-images', self.disk.read_bytes(), 'application/octet-stream', 600, {'X-FogCast-Disk-Image': self.disk_sha})
                if not staged.get('staged'):
                    raise RuntimeError('disk staging did not report staged')
            start = action({'action': 'start', 'package_id': pkg}, 240)
            shell_started = True
            if not start.get('active') or start.get('poisoned'):
                raise RuntimeError('shell did not start cleanly')
            disk = {'sha256': self.disk_sha, 'size': self.disk.stat().st_size, 'geometry': {'cylinders': 64, 'heads': 16, 'sectors_per_track': 63}}
            switch = {'action': 'switch', 'persona': 'pc286', 'game_id': self.game, 'ata_disk': disk}
            for launch in (1, 2):
                running = action(switch, 240)
                if not running.get('core_running') or running.get('active_core_id') != 'fes.pc286' or running.get('poisoned'):
                    raise RuntimeError(f'launch {launch} did not run PC286: {running}')
                status = req('GET', '/v1/status')
                cp = status.get('core_package') or {}
                if cp.get('persistence_mode') != 'persistent':
                    raise RuntimeError(f'launch {launch} did not bind persistent disk: {cp}')
                current_generation = cp.get('generation')
                if cp.get('core_id') != 'fes.pc286' or cp.get('package_id') != pkg or not isinstance(current_generation, int) or current_generation <= 0:
                    raise RuntimeError(f'launch {launch} has no matching session identity: {cp}')
                display_status(f'launch-{launch}')
                # On relaunch, reject the previous guest frame until its marker
                # disappears and a new DOS prompt has actually been observed.
                contains_marker = lambda t: screen_contains_marker(t, self.marker)
                wait_screen(f'launch-{launch}-dos', lambda t: dos_prompt_ready(t) and (launch == 1 or not contains_marker(t)))
                if launch == 1:
                    type_text('echo ' + self.marker + '>fes286.txt\n')
                    time.sleep(5)
                    wait_screen('write-prompt', lambda t: dos_prompt_ready(t) and contains_marker(t), 60)
                # Clear the command that contained the marker: observing it
                # afterward must come from TYPE, not the echoed ECHO command.
                type_text('cls\n')
                wait_screen(f'launch-{launch}-clear', lambda t: dos_prompt_ready(t) and not contains_marker(t), 60)
                type_text('type fes286.txt\n')
                observed = wait_screen(f'launch-{launch}-marker', contains_marker, 90)
                checks[f'launch_{launch}'] = {'screen_marker': self.marker, 'persistent': True, 'ocr': observed[-1200:]}
                if launch == 2 and not self.network_only:
                    physical = frame('physical-hdmi-marker', True)
                    if not contains_marker(physical):
                        raise RuntimeError('physical HDMI capture did not show the saved marker')
                    checks['physical_hdmi'] = True
                stopped = action({'action': 'stop_to_idle'}, 180)
                if stopped.get('poisoned') or stopped.get('core_running') or stopped.get('active_persona') != 'idle':
                    raise RuntimeError(f'launch {launch} failed clean stop: {stopped}')
            shutdown = action({'action': 'shutdown'}, 180)
            shell_started = False
            if shutdown.get('active') or shutdown.get('poisoned'):
                raise RuntimeError('shell shutdown did not finish')
            if created:
                req('DELETE', '/v1/hdmi-pr-shells/' + pkg, timeout=60, expected=(200, 204))
                created = False
            checks['video_scope'] = 'network-display' if self.network_only else 'physical-hdmi'
            checks['shutdown'] = True
            reboot = req('POST', '/v1/development/reboot', None, timeout=20)
            if reboot.get('state') != 'idle':
                raise RuntimeError('FesOS reboot request did not return idle')
            self.stop_lease_renewal()
            self._lease_token = ''
            return {'checks': checks, 'game_id': self.game, 'disk_sha256': self.disk_sha, 'marker': self.marker}
        finally:
            # The parent runner performs the serial-bound Linux return and
            # baseline verification even when any of the assertions fails.
            if shell_started:
                try:
                    action({'action': 'shutdown'}, 90)
                    shell_started = False
                except Exception as exc:
                    self.log(f'shell shutdown before restore failed: {exc}')
            if created and not shell_started and pkg:
                try:
                    req('DELETE', '/v1/hdmi-pr-shells/' + pkg, timeout=60, expected=(200, 204))
                except Exception as exc:
                    self.log(f'temporary shell removal failed: {exc}')

    def verify_saved_disk(self):
        # Read only this run's delta from the restored kit and reconstruct the
        # guest disk in private evidence storage. Never alter the staged base.
        identity = 'fes-media-data-v1\0fes.pc286\0' + self.game + '\0' + '0' + '\0' + self.disk_sha
        key = 'ATA_' + base.hashlib.sha256(identity.encode()).hexdigest()[:16]
        directory = '/run/fogcast/fesdata3/saves/' + key
        listing = self.kssh_text('ls -1 ' + directory, timeout=30)
        names = [name for name in listing.splitlines() if re.fullmatch(r'C[0-9A-F]{8}\.BIN', name)]
        if not names or 'COMMIT.JSN' not in listing.splitlines():
            raise RuntimeError('saved disk delta or commit record is missing')
        reconstructed = self.D / 'kit' / 'reconstructed-dos.img'
        shutil.copyfile(self.disk, reconstructed)
        with reconstructed.open('r+b') as out:
            for name in names:
                index = int(name[1:9], 16)
                data = self.kssh_bytes('cat ' + directory + '/' + name, timeout=60)
                offset = index * 65536
                if len(data) != 65536 or offset + len(data) > self.disk.stat().st_size:
                    raise RuntimeError('invalid saved disk chunk')
                out.seek(offset)
                out.write(data)
        check = subprocess.run(['mtype', '-i', str(reconstructed) + '@@32256', '::/FES286.TXT'], capture_output=True, timeout=30)
        if check.returncode or check.stdout.strip().lower() != self.marker.encode().lower():
            raise RuntimeError('reconstructed disk did not contain the exact guest marker')
        (self.D / 'kit' / 'disk-readback.json').write_text(json.dumps({'game': self.game, 'base_sha256': self.disk_sha, 'delta_key': key, 'chunks': names, 'marker': self.marker}, indent=2) + '\n')

    def run(self):
        if os.environ.get('DE25_POOL_HELD') != '1' or self.profile['serial'] != os.environ.get('DE25_SERIAL'):
            raise RuntimeError('DE25 pool claim is required')
        expected_mode = 'network' if self.network_only else 'hdmi'
        if os.environ.get('DE25_VIDEO_MODE') != expected_mode:
            raise RuntimeError(f'this run requires a {expected_mode} video pool claim')
        try:
            self.already_staged = self.storage_preflight()
        except Exception as exc:
            # This preflight only reads the kit and runs before the standard
            # runner claims or mutates it. Tell the pool that explicitly.
            self.log(f'Preflight stopped before mutation: {exc}')
            (self.D / 'verdict').write_text('NOTSTARTED\n')
            return 3
        rc = super().run()
        if rc == 0:
            verdict = self.D / 'verdict.json'
            data = json.loads(verdict.read_text())
            try:
                self.verify_saved_disk()
                data['verdict'] = 'PASS'
                data['pc286_disk_readback'] = 'PASS'
            except Exception as exc:
                self.log(f'Guest disk readback failed: {exc}')
                data['verdict'] = 'FAIL'
                data['score']['passed'] = False
                data['pc286_disk_readback_error'] = str(exc)
                rc = 2
            verdict.write_text(json.dumps(data, indent=2) + '\n')
        return rc


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--artifact', type=Path, required=True)
    ap.add_argument('--fcore', type=Path, required=True)
    ap.add_argument('--shell', type=Path, required=True)
    ap.add_argument('--disk', type=Path, required=True)
    ap.add_argument('--run-dir', type=Path, required=True)
    ap.add_argument('--pr', required=True)
    ap.add_argument('--network-only', action='store_true', help='diagnostic displayed-frame check without physical HDMI capture')
    a = ap.parse_args()
    if a.run_dir.exists() and any(a.run_dir.iterdir()):
        raise SystemExit('run directory must be empty')
    if not all(p.is_file() for p in (a.artifact, a.fcore, a.shell, a.disk)):
        raise SystemExit('missing input artifact')
    if a.disk.stat().st_size != 64 * 16 * 63 * 512:
        raise SystemExit('DOS disk geometry differs')
    with a.disk.open('rb') as f:
        digest = base.hashlib.file_digest(f, 'sha256').hexdigest()
    profile = base.select_kit_profile(os.environ.get('DE25_SERIAL'))
    runner = Pc286Runner(a.run_dir, a.artifact, a.fcore, profile=profile, pr=a.pr, shell=a.shell, disk=a.disk, disk_sha=digest, network_only=a.network_only)
    try:
        return runner.run()
    finally:
        runner.stop_host()
        runner.uart_close()

if __name__ == '__main__':
    sys.exit(main())
