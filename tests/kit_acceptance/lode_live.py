"""Cold disk Lode Runner Level 2 transition and controls through kit HDMI."""
import argparse
from argparse import Namespace
from contextlib import ExitStack
from datetime import datetime, timezone
from itertools import zip_longest
import json
from pathlib import Path
import random
import secrets
import shutil
import signal
import sys
import time
import tomllib
from urllib.request import Request

from c64_basic import first_visible, observe as observe_basic, signal_status
from c64_basic_screen import BasicScreen
import kit_support as kit
from kit_support import Host, PrivateTarget, record_frames, session_view
from lode_hdmi import DISK_SHA, FILTER, abort_cue, find_offset, pixels, row_at
from lode_video import verify_rows

ROM_SHA = '01173de974d093734d55f6a355382a094c2004bbf56441e8f68ee32c3beb5f94'
PAD = dict(up=100, down=101, left=102, right=103, fire=104)
HID = {**{chr(n): n - 93 for n in range(97, 123)}, 'space': 44, 'enter': 40, 'ctrl': 0xe0, '1': 0x1e, '2': 0x1f, '8': 0x25, ',': 0x36, ']': 0x30, 'shift': 0xe1, 'f1': 0x3a, 'f7': 0x40}
TYPE = {' ': ('space',), '"': ('2', 'shift'), '*': (']',), ',': (',',), '\n': ('enter',)}
SCRIPT = kit.ROOT / 'docs/validation/2026-11-07-c64-game-acceptance/inputs/vice-lode.jsonl'
# Calibrated HDMI delays for the fixed sequence. The archived VICE inputs
# are kept verbatim, including the original seeded play and control presses.
SUSTAINED_WAITS = {'ref-02-attract': 79, 'ref-03-level1': 16, 'ref-06-ctrl-u': 49}


class CueTimeout(Exception):
    pass


class StaleStopRejected(RuntimeError):
    """The host refused cleanup because the foreground session had changed."""

    def __init__(self, record):
        self.record = record
        super().__init__('cleanup stop was rejected because the active session changed')


def bound_stop_request(session):
    core = session.get('core_package', {})
    expected = {
        'id': session.get('id', ''),
        'flight_id': session.get('flight_id', ''),
        'game_id': session.get('game_id', ''),
        'target': session.get('target', ''),
        'target_id': session.get('target_id', ''),
        'package_id': core.get('package_id', ''),
        'generation': core.get('generation', 0),
    }
    if (not expected['id'] or not expected['flight_id'] or not expected['game_id']
            or not expected['target'] or not expected['package_id'] or not expected['generation']):
        raise RuntimeError('launch receipt lacks the complete session identity; refusing unbound stop')
    return {
        'client_ts_utc': datetime.now(timezone.utc).isoformat(),
        'client_mono_ms': time.monotonic_ns() // 1_000_000,
        'flight_id': expected['flight_id'],
        'retain_lease': False,
        'expected_session': expected,
    }


class C64Host(Host):
    def upload(self, path, identity):
        request = Request(self.origin + '/api/v1/core-media', data=path.read_bytes(),
                          headers={'Content-Type': 'application/octet-stream'}, method='POST')
        with self.opener.open(request, timeout=30) as response:
            if json.load(response).get('media_id') != identity:
                raise RuntimeError('private library installed different inputs')

    def entry(self, package_id):
        if self.cli('core-install', self.args.package).get('package_id') != package_id:
            raise RuntimeError('private host installed a different package')
        self.upload(self.args.rom, ROM_SHA)
        self.upload(self.args.disk, DISK_SHA)
        entry = self.cli('core-entry', 'Lode Runner HDMI ' + self.args.out.name,
                         package_id, 'disk', DISK_SHA, 'firmware')
        game = entry['game_id']
        bound = self.api(f'/api/v1/library/core-entries/{game}/rom',
                         dict(package_id=package_id, rom_id='c64-firmware',
                              expected_media_id='', media_id=ROM_SHA), 'PUT')
        if bound.get('media_id') != ROM_SHA:
            raise RuntimeError('firmware link does not match')
        return game


class C64Input:
    def __init__(self, host, recording, ledger, owner, out):
        self.host, self.recording, self.ledger, self.owner, self.out = host, recording, ledger, owner, out
        self.held = set()

    def wait(self, seconds):
        time.sleep(seconds)

    def stick(self, name, down):
        self.send('stick:' + name, down, player=0, device=1, kind=1, code=PAD[name])

    def send(self, name, down, *, player, device, kind, code):
        kit.require_claim(self.ledger, self.host.args.kit, self.owner)
        frame = self.recording.latest()
        if down:
            self.held.add(name)
        value = self.host.api('/api/v1/session/input/event', {'event': {
            'Player': player, 'Device': device, 'Kind': kind,
            'Action': int(down), 'Code': code, 'Value': 0,
        }}, timeout=8)
        if value.get('ok') is not True:
            raise RuntimeError(f'input {name} was rejected')
        if not down:
            self.held.discard(name)
        with (self.out / 'inputs.jsonl').open('a') as log:
            log.write(json.dumps(dict(frame=frame, action=name, down=down, player=player,
                                      ack_frame=self.recording.latest(), time=time.monotonic())) + '\n')

    def release(self):
        for name in sorted(self.held):
            if name.startswith('stick:'):
                self.stick(name.split(':', 1)[1], False)
            else:
                self.key(name, False)

    def key(self, name, down):
        self.send(name, down, player=0, device=0, kind=0, code=0x1000 + HID[name])

    def tap(self, name, modifiers=(), hold=.08):
        for key in modifiers:
            self.key(key, True)
        self.key(name, True)
        self.wait(hold)
        self.key(name, False)
        for key in reversed(modifiers):
            self.key(key, False)
        self.wait(.09)

    def type(self, text):
        for char in text:
            name, *modifiers = TYPE.get(char, (char.lower(),))
            self.tap(name, modifiers)


def wait_screen(recording, offset, seconds, predicate):
    deadline = time.monotonic() + seconds
    previous = 0
    seen = None
    while time.monotonic() < deadline:
        frame = recording.latest()
        if frame == previous:
            time.sleep(.1)
            continue
        previous = frame
        rgb = pixels(recording.file(frame))
        placement = offset if offset is not None else find_offset(rgb)
        row = row_at(rgb, placement, frame / recording.fps, frame) if placement is not None else None
        if row and predicate(row):
            if seen is not None and seen[0] == placement and row["t"] - seen[1] >= 1.05:
                return placement, row
            if seen is None or seen[0] != placement:
                seen = placement, row['t']
        else:
            seen = None
        time.sleep(.13)
    raise CueTimeout('C64 HUD did not reach the expected screen')


def run_sequence(recording, controller, args, capture):
    actions = []
    align = args.offset
    if align is None and args.sustained:
        align = (104, 15)
    commands = [json.loads(line) for line in SCRIPT.read_text().splitlines()]
    for op, following in zip_longest(commands, commands[1:], fillvalue={}):
        kind = op['op']
        if args.sustained and kind == 'sleep':
            op = dict(op, s=SUSTAINED_WAITS.get(following.get('name'), op['s']))
        if kind == 'grab':
            continue
        if kind == 'quit' or (kind == 'wander' and not args.sustained):
            break
        # Allow the drive to reach the on-screen attract cue when the disk is slower.
        if not args.sustained and kind == 'joy' and op.get('dirs') == 'F':
            align, row = wait_screen(recording, align, 130, lambda r: (r['score'], r['men'], r['level']) == (2125, 5, 1))
            kit.save(capture / 'alignment.json', {'offset': align, 'attract': row})
            print(f'Attract confirmed at capture frame {row["frame"]} with alignment {align}', flush=True)
        if not args.sustained and kind == 'joydown':
            _, row = wait_screen(recording, align, 20,
                                 lambda r: (r['score'], r['men'], r['level']) == (0, 5, 1)
                                 and r['board'] >= 9800)
            print(f'Level 1 drawn at capture frame {row["frame"]}', flush=True)
        if not args.sustained and kind == 'key' and op['name'] == 'u':
            _, row = wait_screen(recording, align, 20,
                                 abort_cue)
            print(f'Level 1 abort confirmed at capture frame {row["frame"]}', flush=True)
            if args.near_miss:
                op = dict(op, name='q')
        actions.append(dict(op, t=recording.latest() / recording.fps))
        kit.save(capture / 'actions.json', actions)
        if kind == 'sleep':
            controller.wait(op['s'])
        elif kind == 'type':
            controller.type(op['text'])
        elif kind == 'key':
            controller.tap(op['name'], op['mods'], op['hold'])
            if not args.sustained and op['name'] in ('u', 'q'):
                print(f'Ctrl+{op["name"].upper()} sent at capture t={actions[-1]["t"]:.2f}s', flush=True)
                controller.wait(49 if not args.near_miss else 36)
                break
        elif kind in ('joy', 'joydown', 'joyup'):
            if op['port'] != 2:
                raise ValueError('The Lode Runner reference uses controller port 2')
            direction = {'F': 'fire', 'L': 'left'}.get(op.get('dirs', ''))
            if kind == 'joyup':
                controller.stick('left', False)
            else:
                controller.stick(direction, True)
                if kind == 'joy':
                    controller.wait(op['hold'])
                    controller.stick(direction, False)
        elif kind == 'wander':
            play_wander(controller, op)
            actions.append(dict(op='end-wander', t=recording.latest() / recording.fps))
            kit.save(capture / 'actions.json', actions)
        else:
            raise ValueError(f'unexpected VICE action {kind}')
    return actions, align


def play_wander(controller, op):
    rng = random.Random(op['seed'])
    names = dict(U='up', D='down', L='left', R='right', F='fire')
    held = set()
    deadline = time.monotonic() + op['seconds']
    heartbeat = time.monotonic() + 30
    while time.monotonic() < deadline:
        dirs = rng.choice(['U', 'D', 'L', 'R', 'UL', 'UR', 'DL', 'DR', '', 'R', 'L'])
        if rng.random() < .45:
            dirs += 'F'
        wanted = set(dirs)
        for key in sorted(held - wanted):
            controller.stick(names[key], False)
        for key in sorted(wanted - held):
            controller.stick(names[key], True)
        held = wanted
        controller.wait(min(rng.uniform(.15, .7), max(0, deadline - time.monotonic())))
        if time.monotonic() >= heartbeat:
            print(f'Lode Runner sustained play: {max(0, deadline - time.monotonic()):.0f}s remaining', flush=True)
            heartbeat += 30
    for key in sorted(held):
        controller.stick(names[key], False)


def replay(capture, actions, offset, *, freeze=None, sustained=False):
    window = json.loads((capture / 'window.json').read_text())
    fps = window['fps']
    recording = capture / 'recording'
    rows = []
    first = max(1, int((actions[0]['t'] - 1) * fps))
    for index in range(first, window['last'] + 1, fps // 2):
        source = min(index, freeze) if freeze is not None else index
        row = row_at(pixels(recording / f'{source:06}.png'), offset, index / fps, index)
        if row:
            rows.append(row)
    return verify_rows(rows, actions, freeze=freeze, transition_only=not sustained)


def capture_quality(capture, result):
    window = json.loads((capture / 'window.json').read_text())
    receipts = [json.loads(line) for line in (capture / 'inputs.jsonl').read_text().splitlines()]
    command = next(row for row in reversed(receipts) if row['action'] in ('u', 'q') and row['down'])
    first = command['frame']
    redraw = result['milestones']['advance']
    last = redraw['frame'] if redraw else window['last']
    repeats = 0
    longest = 0
    run = 0
    previous = None
    for index in range(first, last + 1):
        digest = kit.digest(capture / 'recording' / f'{index:06}.png')
        if digest == previous:
            repeats += 1
            run += 1
        else:
            run = 1
        longest = max(longest, run)
        previous = digest
    return dict(
        acknowledged_events=len(receipts), command=command, from_frame=first, to_frame=last,
        capture_fps=window['fps'], duplicate_frames=repeats, longest_identical_run=longest,
        redraw_seconds=(last - first) / window['fps'] if redraw else None,
    )


def capture_run(host, client, ledger, owner, game, package_id, args):
    capture = args.out / 'capture'
    capture.mkdir()
    video = kit.hw.KITS[args.kit]['video']
    with ExitStack() as capture_context:
        def open_capture(fps, cap):
            return capture_context.enter_context(record_frames(
                capture / 'recording', fps, ['-f', 'v4l2', '-i', video],
                max_seconds=cap, frame_filter=FILTER,
            ))

        recording = None if args.sustained else open_capture(60, 455)
        controller = None
        session = None
        try:
            kit.require_claim(ledger, args.kit, owner)
            launch_frame = recording.latest() if recording else None
            launch_start = time.monotonic()
            session = host.cli('launch', game)
            session_active = time.monotonic()
            kit.save(capture / 'launch.json', session)
            core = session.get('core_package', {})
            if (session.get('state'), core.get('core_id'), core.get('package_id')) != (
                    'active', 'fes.c64', package_id):
                raise RuntimeError('launch selected a different C64 package')
            # Reopen HDMI after the sustained launch takes the display.
            # This keeps stale launcher frames out of the readiness window.
            if recording is None:
                recording = open_capture(20, 1100)
            controller = C64Input(host, recording, ledger, owner, capture)
            active_frame = recording.latest()
            input_state = {}
            for _ in range(30):
                input_state = host.api('/api/v1/session/input', timeout=2)
                if input_state.get('state') == 'attached' and input_state.get('ready') and input_state.get('session_id'):
                    break
                time.sleep(.25)
            input_ready_time = time.monotonic()
            input_ready = (input_state.get('state') == 'attached' and input_state.get('ready')
                           and bool(input_state.get('session_id')))
            basic = BasicScreen.from_firmware(args.rom)
            ready = observe_basic(recording, basic.ready, 20 if args.sustained else 12)
            startup = dict(stage='basic_timeout', generation=core['generation'],
                           active_seconds=session_active - launch_start,
                           launch_frame=launch_frame, active_frame=active_frame, input_ready=input_ready,
                           input_ready_seconds=input_ready_time - launch_start if input_ready else None,
                           capture_fps=recording.fps, basic=ready)
            if ready['first'] is not None:
                ready['first_visible'] = first_visible(recording, basic.ready, ready['first'])
            if ready['confirmed'] is not None and input_ready:
                startup['stage'] = 'basic_ready'
            elif ready['confirmed'] is not None:
                startup['stage'] = 'input_not_ready'
            if startup['stage'] != 'basic_ready':
                startup['capture_signal'] = signal_status(video)
            kit.save(capture / 'startup.json', startup)
            print(f'C64 startup {startup["stage"]} for generation {startup["generation"]}', flush=True)
            if startup['stage'] != 'basic_ready':
                return startup, None
            try:
                actions, offset = run_sequence(recording, controller, args, capture)
            except CueTimeout as error:
                actions, offset = {'stage': 'cue_timeout', 'reason': str(error)}, None
            final_session = host.api('/api/v1/session')
            final = session_view(final_session)
            initial = session_view(session)
            if final != initial or not kit.same_active_session(session, final_session):
                raise RuntimeError('Lode Runner session identity changed during capture')
            kit.save(capture / 'session-final.json', final)
            kit.save(capture / 'window.json', {'last': recording.latest(), 'fps': recording.fps})
        finally:
            if session is not None:
                kit.require_claim(ledger, args.kit, owner)
                current = host.api('/api/v1/session')
                if not kit.same_active_session(session, current):
                    raise RuntimeError('Lode Runner session identity changed; refusing cleanup of the active session')
            try:
                if controller is not None:
                    controller.release()
            finally:
                if session is not None:
                    kit.require_claim(ledger, args.kit, owner)
                    current = host.api('/api/v1/session')
                    if not kit.same_active_session(session, current):
                        raise RuntimeError('Lode Runner session identity changed; refusing to stop the active session')
                    request = bound_stop_request(session)
                    try:
                        host.api('/api/v1/session/stop', request, method='POST')
                    except kit.HostAPIError as error:
                        if error.status != 409 or error.code != 'SESSION_CHANGED':
                            raise
                        record = {
                            'outcome': 'rejected_stale_session',
                            'status': error.status,
                            'code': error.code,
                            'request': request,
                        }
                        kit.save(capture / 'cleanup.json', record)
                        raise StaleStopRejected(record) from error
                    kit.save(capture / 'cleanup.json', {'outcome': 'stopped', 'request': request})
                    kit.wait_free(client)
    return actions, offset


def lode_verdict(args, actions, offset):
    if offset is None:
        result = dict(verdict='INCONCLUSIVE', **actions)
    else:
        capture = args.out / 'capture'
        result = replay(capture, actions, offset, sustained=args.sustained)
        kit.save(args.out / 'capture-quality.json', capture_quality(capture, result))
        if not args.near_miss and result['milestones']['abort']:
            freeze = result['milestones']['abort']['frame']
            frozen = replay(capture, actions, offset, freeze=freeze, sustained=args.sustained)
            kit.save(args.out / 'frozen-verdict.json', frozen)
            result['frozen_control'] = 'WITHHELD' if frozen['verdict'] == 'WITHHELD' else 'FAIL'
    kit.save(args.out / 'verdict.json', result)
    print(json.dumps(result), flush=True)
    return result


def routine_acceptance(args, launch):
    cohorts = []
    observed_flights = set()
    observed_generations = set()
    for sustained in ((True,) if args.sustained else (False, True)):
        lane = 'sustained' if sustained else 'milestone'
        attempts = []
        for number in (1, 2):
            trial = Namespace(**vars(args))
            trial.sustained = sustained
            trial.out = args.out / f'{lane}-{number}'
            trial.out.mkdir(mode=0o700)
            try:
                actions, offset = launch(trial)
            except StaleStopRejected as error:
                return dict(verdict='INCONCLUSIVE', lane=lane, reason=str(error),
                            cleanup=error.record, cohorts=cohorts)
            receipt = json.loads((trial.out / 'capture/launch.json').read_text())
            view = session_view(receipt)
            flight, generation = view['flight'], view['generation']
            # FogCast can reuse the host session ID when replaying the same entry.
            if (not view['session'] or not flight or not generation
                    or flight in observed_flights or generation in observed_generations):
                raise RuntimeError('Lode Runner cold launch did not create a fresh flight and generation')
            observed_flights.add(flight)
            observed_generations.add(generation)
            result = lode_verdict(trial, actions, offset)
            attempts.append(dict(out=trial.out.name, session=view['session'], flight=flight,
                                 generation=generation, verdict=result['verdict']))
            if result.get('frozen_control') == 'FAIL' or (
                    result['verdict'] == 'PASS' and result.get('frozen_control') != 'WITHHELD'):
                return dict(verdict='FAIL', lane=lane, reason='frozen control did not withhold',
                            cohorts=cohorts + [dict(lane=lane, attempts=attempts)])
            if not sustained and result['verdict'] != 'PASS':
                break
        cohorts.append(dict(lane=lane, attempts=attempts))
        if len(attempts) == 2 and all(attempt['verdict'] == 'PASS' for attempt in attempts):
            return dict(verdict='PASS', lane=lane, cohorts=cohorts)
    return dict(verdict='INCONCLUSIVE', lane=cohorts[-1]['lane'], cohorts=cohorts)


def cli():
    try:
        return main()
    except kit.KitBusy as error:
        print(str(error), file=sys.stderr, flush=True)
        return 75


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ('out', 'api', 'fogcast', 'config', 'kit-ssh', 'software-status', 'package', 'rom', 'disk'):
        parser.add_argument('--' + name, type=Path, required=True)
    parser.add_argument('--kit', choices=('A', 'B'), required=True)
    parser.add_argument('--bundle', required=True)
    parser.add_argument('--image', required=True)
    parser.add_argument('--port', type=int, required=True)
    parser.add_argument('--offset', nargs=2, type=int)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('--single', action='store_true', help='record one milestone trial for diagnosis')
    mode.add_argument('--sustained', action='store_true', help='run the full fixed-script campaign directly')
    mode.add_argument('--near-miss', action='store_true')
    args = parser.parse_args()
    if args.offset is not None:
        args.offset = tuple(args.offset)
    args.out = args.out.resolve()
    if shutil.disk_usage(args.out.parent).free < 30 * 1024**3:
        raise RuntimeError('under 30 GiB free')
    if kit.digest(args.rom) != ROM_SHA or kit.digest(args.disk) != DISK_SHA:
        raise RuntimeError('C64 firmware or reference Lode Runner disk hash did not match')
    archive_sha = kit.digest(args.package)
    package = kit.core_package.read_package(args.package)
    if package.fields['core']['id'] != 'fes.c64' or package.fields['target']['platform'] != 'de10_nano':
        raise RuntimeError('expected a DE10 C64 package')
    config = next(row for row in tomllib.loads(args.config.read_text())['targets']
                  if row['name'] == kit.hw.KITS[args.kit]['target'])
    target = PrivateTarget(config['name'], config['address'], config['agent'], config['target_id'],
                           remote_input_enabled=True)
    client = kit.hw.target_client(args.config, target.name)
    owner = 'c64-lode-' + secrets.token_hex(5)
    args.out.mkdir(mode=0o700)
    kit.save(args.out / 'identity.json', {
        'kit': args.kit, 'package': package.package_id, 'archive_sha256': archive_sha,
        'disk': DISK_SHA, 'firmware': ROM_SHA,
    })
    host = C64Host(args)
    with host.start(target), kit.kit_claim(args, owner) as (ledger, verified):
        before = kit.read_snapshot(client, args, target.target_id)
        kit.verify_snapshot(before, args)
        kit.save(args.out / 'before.json', before)
        try:
            game = host.entry(package.package_id)
            def launch(trial):
                return capture_run(host, client, ledger, owner, game, package.package_id, trial)

            if args.single or args.near_miss:
                try:
                    actions, offset = launch(args)
                except StaleStopRejected as error:
                    actions, offset = dict(stage='stale_stop_rejected', reason=str(error),
                                          cleanup=error.record), None
                result = None
            else:
                result = routine_acceptance(args, launch)
        finally:
            after = kit.read_snapshot(client, args, target.target_id)
            kit.save(args.out / 'after.json', after)
            kit.verify_snapshot(after, args)
            if before != after:
                raise RuntimeError('kit baseline changed')
            verified.append(True)
    if result is not None:
        if kit.digest(args.package) != archive_sha:
            raise RuntimeError('C64 package archive changed during acceptance')
        result.update(evidence='kit-hdmi', package=package.package_id,
                      archive_sha256=archive_sha, disk=DISK_SHA,
                      firmware=ROM_SHA, kit=args.kit, bundle=args.bundle, image=args.image)
        kit.save(args.out / 'verdict.json', result)
        print(json.dumps(result), flush=True)
        return int(result['verdict'] != 'PASS')
    result = lode_verdict(args, actions, offset)
    if args.near_miss and offset is not None:
        milestones = result['milestones']
        return int(not (all(milestones[key] for key in ('attract', 'start', 'abort')) and not milestones['advance']))
    return int(result['verdict'] != 'PASS' or result.get('frozen_control') != 'WITHHELD')


if __name__ == '__main__':
    for sig in (signal.SIGTERM, signal.SIGHUP):
        signal.signal(sig, lambda number, _: sys.exit(128 + number))
    sys.exit(cli())
