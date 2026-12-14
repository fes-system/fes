#!/usr/bin/env python3
"""Run the misteross producer suites a change needs.

`affected.py` plans `producer_tests`: 'all', or the core families whose own
directories changed plus any edited test modules. A suite belongs to a family
when its file name names the core, or when it (or a script it imports from
`scripts`) names that core's directory. A suite whose name names no core is
shared and always runs, as does every suite of a selected family. Nightly and any
shared input run everything.
"""
import argparse
import json
from pathlib import Path
import os
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from scripts.affected import CORES, CORE_DIRECTORIES, DE25_BOARD_OWNERS, MODULE_ROOTS  # noqa: E402

MISTEROSS = ROOT / MODULE_ROOTS['fpga']
# File-name tokens and the families they name. Shared peripherals name every
# PC family that instantiates them; z80 and fes-common suites stay shared.
NAME_TOKENS = {
    'zx81': ('zx81',), 'zonx': ('zx81', 'atari-st'),
    'pc286': ('pc286',), 'pc386': ('pc386',), 'i386': ('pc386',), 'i486': ('pc386',), 'dev86': ('pc286', 'pc386'),
    'x87': ('de25-x87', 'pc386'), 'pcxt': ('pcxt',), 'pcp5': ('pcp5',),
    'kf8253': ('pcxt', 'pc286', 'pc386', 'pcp5'), 'kf8259': ('pcxt', 'pc286', 'pc386', 'pcp5'),
    'dma8237': ('pcxt', 'pc386', 'pcp5'),
    'coleco': ('coleco',), 'sg1000': ('sg1000',), 'sms': ('sms',), 'c64': ('c64',),
    'spectrum': ('spectrum',), 'apple2': ('apple2',), 'atari_st': ('atari-st',),
    'menu': ('menu',), 'pong': ('pong',), 'riscv': ('riscv',),
    'ramtest': ('ramtest', 'de25-ramtest'), 'dreamcast': ('sh4',), 'sdram': ('sdram',),
}
DIRECTORY_MARKERS = {
    **{name: families for name, families in CORE_DIRECTORIES.items() if name.startswith('fes-')},
    **{'de25nano/' + board: (family,) for board, family in DE25_BOARD_OWNERS.items()},
    **{'de25nano.' + board: (family,) for board, family in DE25_BOARD_OWNERS.items()},
}
SCRIPT_IMPORT = re.compile(
    r'^\s*(?:from scripts import ([\w, ]+)|from scripts\.(\w+)[\w.]* import|import scripts\.(\w+))',
    re.MULTILINE)


def name_families(stem):
    tokens = set(re.split(r'[_\-]', stem))
    return {family for token, families in NAME_TOKENS.items()
            if token in tokens or ('_' in token and token in stem) for family in families}


def text_families(text):
    return {family for marker, families in DIRECTORY_MARKERS.items()
            if re.search(r'(?<![\w-])' + re.escape(marker) + r'(?![\w-])', text)
            for family in families}


def module_families(path):
    """Core families a misteross test module exercises; empty means shared.

    Only a suite whose file name names a core is core-specific. Directory
    markers in it (or a `scripts` module it imports) only add families: a
    multi-machine suite such as test_de25nano_machines can load boards by
    constructed paths, so markers alone never prove a complete inventory.
    """
    families = name_families(path.stem)
    if not families:
        return set()
    text = path.read_text(errors='replace')
    families |= text_families(text)
    for groups in SCRIPT_IMPORT.findall(text):
        for name in (item.strip() for group in groups for item in group.split(',')):
            script = MISTEROSS / 'scripts' / (name + '.py')
            if name and script.is_file():
                families |= name_families(name) | text_families(script.read_text(errors='replace'))
    return families


def selected(module, selection, root=MISTEROSS):
    if selection == 'all' or module in selection['modules']:
        return True
    path = root / 'tests' / (module + '.py')
    if not path.is_file():
        return True
    families = module_families(path)
    return not families or bool(families & set(selection['families']))


def parse_selection(text):
    selection = json.loads(text)
    if selection == 'all':
        return selection
    if (not isinstance(selection, dict) or set(selection) != {'families', 'modules'} or
            not set(selection['families']) <= set(CORES) or
            any(not isinstance(name, str) for name in selection['modules'])):
        raise ValueError('producer selection must be "all" or {families, modules}')
    return selection


def plan(selection, root=MISTEROSS):
    """(selected, omitted) misteross test module names, in name order."""
    modules = sorted(path.stem for path in (root / 'tests').glob('test_*.py'))
    chosen = [module for module in modules if selected(module, selection, root)]
    return chosen, [module for module in modules if module not in chosen]


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--selection', default='"all"',
                        help='JSON: "all" or {"families": [...], "modules": [...]}')
    parser.add_argument('--plan-only', action='store_true')
    args = parser.parse_args(argv)
    try:
        selection = parse_selection(args.selection)
    except (ValueError, TypeError) as error:
        parser.error(str(error))
    chosen, omitted = plan(selection)
    print(json.dumps({'selection': selection, 'selected_modules': len(chosen),
                      'omitted_modules': omitted}, indent=2), flush=True)
    if args.plan_only:
        return 0
    if selection == 'all':
        # Exactly the former command, so new or unusual modules cannot be lost.
        command = [sys.executable, '-m', 'unittest', 'discover', '-s', 'tests', '-p', 'test_*.py', '-v']
    else:
        # Same import roots as discovery from sources/misteross: tests/ and the cwd.
        command = [sys.executable, '-m', 'unittest', '-v', *chosen]
    environment = dict(os.environ)
    if selection != 'all':
        environment['PYTHONPATH'] = os.pathsep.join(
            filter(None, [str(MISTEROSS / 'tests'), environment.get('PYTHONPATH')]))
    return subprocess.run(command, cwd=MISTEROSS, env=environment).returncode


if __name__ == '__main__':
    raise SystemExit(main())
