#!/usr/bin/env python3
"""Read one DE25 field inside an existing Dreamcast diagnostic kit claim."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import time

import de25_restore

# The same serial, kssh selector and Ethernet identity as hil-de25-core.sh.
KITS = {
    'TRWU8J8G': ('de25-j8g', 'D25', '02:69:84:5a:00:43'),
    'TRWU8CBL': ('de25-cbl', 'CBL', '02:40:91:cd:2a:a5'),
}
KSSH = '/home/deano/lander-hilq/kits/kssh'
REMOTE = r'''
set -eu
test "$(cat /sys/class/net/eth0/address)" = "$1"
umask 077
dir=$(mktemp -d /tmp/de25-framebuffer.XXXXXX)
trap 'rm -f "$dir/read"; rmdir "$dir"' EXIT
trap 'exit 1' INT TERM
cat > "$dir/read"
test "$(sha256sum "$dir/read" | cut -d" " -f1)" = "$2"
chmod 500 "$dir/read"
"$dir/read" "$3"
'''


def require(ok, message):
    if not ok:
        raise ValueError(message)


def kit_identity(serial):
    """kit_id, kssh name and MAC. Any other kit's come from its restore record, as in hil-de25-core.sh."""
    if serial in KITS:
        return KITS[serial]
    record = json.loads(Path(os.environ['DE25_RESTORE_BASELINE']).read_text())
    require(record['serial'] == serial, 'wrong restore baseline')
    require(re.fullmatch(r'[0-9a-f]{2}(:[0-9a-f]{2}){5}', record['mac']), 'invalid MAC in the restore baseline')
    return record['kit_id'], serial[-3:].upper(), record['mac']


def menu_screen(ocr):
    """Recognize the launcher, including first-run setup in the pale Retro theme.

    A first-run setup step counts when the header's step tabs are read: "SETUP"
    together with at least two of "1 CONTROLS", "2 NETWORK", "3 UPDATE",
    "4 GAMES", "5 SYSTEMS" and "6 READY" (older kit software reads "4 START"
    and "5 READY"). A room error does not.
    """
    text = ' '.join(ocr.lower().split())
    if re.search(r'room failed|script exceeded|callback:|budget .?elapsed|deadline exceeded', text):
        raise ValueError('MENU shows a room error')
    tab_names = (r'1\s*controls', r'2\s*network', r'3\s*update', r'4\s*(?:start|games)',
                 r'5\s*(?:ready|systems)', r'6\s*ready')
    tabs = sum(1 for tab in tab_names if re.search(r'\b' + tab + r'\b', text))
    if re.search(r'\bsetup\b', text) and tabs >= 2:
        return 'setup'
    if re.search(r'\bfes\b', text) and re.search(r'(?im)^\s*home\s*$', ocr):
        return 'home'
    # Home navigation on the Library screen, as the restore check accepts it.
    if re.search(r'(?im)^\s*fes[\s|]+library\s*$', ocr) and re.search(r'\bhome\b', text):
        return 'home'
    # Home reopens on the last tab. OCR can miss the highlighted SYSTEMS
    # label, so match its category rail and controls without naming any core.
    words = set(text.split())
    if ({'fes', 'games', 'settings', 'computers', 'consoles', 'handhelds', 'arcade', 'utilities'} <= words
            and 'get more' in text and 'a open' in text and 'lb/rb tab' in text):
        return 'home'
    # The Games tab of Home has no Home label. On an empty kit the
    # highlighted FES and GAMES text can disappear from the transcript,
    # and OCR can drop the trailing period on "No games here yet.".
    # Accept either the idle empty banner or the unfinished-setup banner.
    if (('play something and it appears here.' in text
         or 'finish setup to tell fes where your games are' in text)
            and 'no games here yet' in text
            and {'systems', 'settings', 'search', 'favourites', 'recent'} <= words):
        return 'home'
    return None


def menu_label(ocr):
    """Classify one MENU transcript for the restore check.

    Returns ``setup``, ``home``, ``room_failed`` or ``absent``.
    ``room_failed`` is not a restored menu.
    """
    try:
        found = menu_screen(ocr)
    except ValueError as error:
        if 'room error' in str(error):
            return 'room_failed'
        raise
    return found or 'absent'


def capture_menu_ocr(serial, reader, prefix):
    """Read one MENU framebuffer and return its OCR text.

    Uses the same ``read_frame`` path and tesseract invocation as
    ``capture_menu``. ``reader`` is the static de25-framebuffer bytes.
    ``prefix`` is a path stem; the frame, log and transcript are written
    beside it.
    """
    read_frame(serial, reader, 'menu', prefix)
    image = prefix.with_suffix('.ppm')
    result = subprocess.run(
        ['tesseract', str(image), 'stdout', '--psm', '11'],
        capture_output=True, text=True, timeout=15, check=True,
        env=dict(os.environ, OMP_THREAD_LIMIT='2'))
    prefix.with_suffix('.txt').write_text(result.stdout)
    return result.stdout


def read_frame(serial, reader, source, prefix):
    _, kit, mac = kit_identity(serial)
    digest = hashlib.sha256(reader).hexdigest()
    cmd = f'set -- {mac} {digest} {source}\n' + REMOTE
    result = subprocess.run([KSSH, kit, '-i', cmd], input=reader, capture_output=True, timeout=30)
    prefix.with_suffix('.log').write_bytes(result.stderr)
    result.check_returncode()
    evidence = json.loads(result.stderr)
    require(evidence['source'] == source and re.fullmatch('[a-f0-9]{64}', evidence['package']),
            'wrong capture source or package')
    image = result.stdout
    header = re.match(rb'P6\n([1-9][0-9]{0,3}) ([1-9][0-9]{0,3})\n255\n', image)
    require(header, 'invalid PPM header')
    width, height = map(int, header.groups())
    require(len(image) == header.end() + width * height * 3 and width <= 2048 and height <= 1024,
            'invalid field size')
    if source == 'menu':
        require((width, height) == (1280, 720), 'wrong MENU geometry')
    path = prefix.with_suffix('.ppm')
    path.write_bytes(image)
    return dict(evidence, serial=serial, reader_sha256=digest, frame=path.name,
                sha256=hashlib.sha256(image).hexdigest(), width=width, height=height)


def capture_menu(serial, reader, directory):
    for attempt in range(1, 7):
        if attempt != 1:
            time.sleep(2)
        prefix = directory / f'menu-{attempt}'
        try:
            frame = read_frame(serial, reader, 'menu', prefix)
            result = subprocess.run(['tesseract', str(directory / frame['frame']), 'stdout', '--psm', '11'],
                                    capture_output=True, text=True, timeout=15, check=True,
                                    env=dict(os.environ, OMP_THREAD_LIMIT='2'))
        except subprocess.SubprocessError as error:
            prefix.with_suffix('.error').write_text(str(error))
            # J8G often allows one Share() per menu start. Later shares fail
            # with this line, and sleeping does not make the allocation ready.
            log = prefix.with_suffix('.log')
            detail = log.read_text(errors='replace') if log.exists() else ''
            detail += '\n' + str(error)
            line = next((item for item in detail.splitlines() if 'unready allocation' in item), '')
            if line:
                raise ValueError(line) from error
            continue
        prefix.with_suffix('.txt').write_text(result.stdout)
        screen = menu_screen(result.stdout)
        if screen:
            return dict(frame, screen=screen)
    raise ValueError('no stable setup or Home framebuffer')


def run(args, serial, baseline):
    kit_id, _, _ = kit_identity(serial)
    require(baseline['serial'] == serial and baseline['kit_id'] == kit_id, 'wrong restore baseline')
    root = args.out / serial
    root.mkdir(exist_ok=True, parents=True)
    evidence = Path(tempfile.mkdtemp(prefix=args.phase + '-', dir=root))
    before = root / 'before.json'
    reader = args.reader.read_bytes()
    if args.phase == 'guest':
        frame = read_frame(serial, reader, 'dreamcast', evidence / 'field')
        require(frame['package'] == args.package, 'unexpected Dreamcast package')
        result = {'capture': frame}
    else:
        snapshot = json.loads(args.snapshot.read_text())
        previous = json.loads(before.read_text()) if args.phase == 'restore' else None
        original = previous['snapshot'] if previous else snapshot
        verification = de25_restore.verify(baseline, original, snapshot)
        (evidence / 'native.json').write_text(json.dumps(verification, indent=2))
        require(verification['passed'], 'native restore checks failed')
        frame = capture_menu(serial, reader, evidence)
        if previous:
            for field in ('serial', 'package', 'build', 'reader_sha256', 'screen'):
                require(frame[field] == previous['capture'][field], f'restored MENU {field} changed')
        result = {'capture': frame, 'native': verification, 'snapshot': snapshot}
    result['evidence'] = str(evidence)
    data = json.dumps(result, indent=2) + '\n'
    if args.phase == 'before':
        with before.open('x') as out:
            out.write(data)
    receipt = evidence / 'verified.json'
    receipt.write_text(data)
    return receipt


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('phase', choices=('before', 'guest', 'restore'))
    parser.add_argument('--reader', type=Path, required=True, help='static AArch64 de25-framebuffer')
    parser.add_argument('--out', type=Path, required=True, help='private directory for this claimed run')
    parser.add_argument('--snapshot', type=Path, help='fresh native snapshot for before or restore')
    parser.add_argument('--package', help='expected sealed guest package ID')
    args = parser.parse_args()
    if args.phase == 'guest':
        if not re.fullmatch('[a-f0-9]{64}', args.package or '') or args.snapshot:
            parser.error('guest requires --package only')
    elif args.package or not args.snapshot:
        parser.error('MENU requires --snapshot only')
    serial = os.environ.get('DE25_SERIAL')
    if not serial or not os.environ.get('DE25_RESTORE_BASELINE'):
        parser.error('run inside the selected DE25 claim with DE25_SERIAL and DE25_RESTORE_BASELINE')
    baseline = json.loads(Path(os.environ['DE25_RESTORE_BASELINE']).read_text())
    print(run(args, serial, baseline))


if __name__ == '__main__':
    main()
