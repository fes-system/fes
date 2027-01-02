"""A stand-in for fes-system/fes-pc's PC/XT files, for tests of fes's kit checks.

The checks read the core's BIOS lock and CGA font from the tree the core came
from. ``installed`` points them at a generated one: the glyphs are 5x7 patterns
that differ for every character, not a real font. The four prompt characters
have the shapes that the captured kit pictures in the tests show.
"""
import hashlib
import json
from pathlib import Path
import tempfile
from unittest import mock

CORE = 'sources/misteross/cores/fes-pcxt'
PROMPT = {'A': '3078ccccfccccc00', ':': '0030300000303000', '\\': 'c06030180c060200', '>': '6030180c18306000'}


def glyph(code):
    if code in (0, 32, 255):
        return bytes(8)
    if chr(code) in PROMPT:
        return bytes.fromhex(PROMPT[chr(code)])
    rows = hashlib.sha256(bytes([code])).digest()[:7]
    return bytes((row & 0xf8) or 0x80 for row in rows) + b'\0'


def write(root):
    core = Path(root) / CORE
    files = {'font': b''.join(map(glyph, range(256))), 'bios': b'BIOS' * 2048}
    (core / 'firmware').mkdir(parents=True)
    (core / 'sim').mkdir()
    lock = {}
    for name, data in files.items():
        (core / 'firmware' / (name + '.bin')).write_bytes(data)
        lock[name] = {'file': f'firmware/{name}.bin', 'size': len(data), 'sha256': hashlib.sha256(data).hexdigest()}
    (core / 'firmware/hardware-dos.json').write_text(json.dumps(lock))
    (core / 'sim/bios.lock').write_text('{}')


def installed(visual):
    """Return setUpModule and tearDownModule for the loaded pcxt_dos_hil_acceptance module."""
    active = []

    def set_up():
        directory = tempfile.TemporaryDirectory()
        write(directory.name)
        patcher = mock.patch.object(visual, 'CORE_TREE', Path(directory.name))
        patcher.start()
        active.append((patcher, directory))

    def tear_down():
        patcher, directory = active.pop()
        patcher.stop()
        directory.cleanup()

    return set_up, tear_down
