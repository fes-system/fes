#!/usr/bin/env python3
"""Provision the lockstep oracle for the SCC68070 CPU: Musashi at a pinned revision.

Musashi (https://github.com/kstenerud/Musashi, MIT, Copyright Karl Stenerud)
is an instruction-level 680x0 emulator. The lockstep bench links it as a
black box through m68k.h. Nothing of it is in this repository: this script
clones the pinned revision into the ignored build directory, generates its
opcode tables with its own generator, and compiles it. No network access
occurs unless --download is given.

The checkout is left as fetched. The trace exception is switched on in a
copy of its m68kconf.h, which Musashi takes through its MUSASHI_CNF hook.
"""
import argparse
from pathlib import Path
import re
import subprocess

ROOT = Path(__file__).resolve().parents[1]
REPOSITORY = 'https://github.com/kstenerud/Musashi.git'
REVISION = '313ebf1bd9f4d0d93341eb5ce21fd8a119e9dbdd'
SWITCHES = {'M68K_EMULATE_TRACE': 'M68K_OPT_ON'}
SOURCES = ('m68kcpu.c', 'm68kops.c', 'm68kdasm.c', 'softfloat/softfloat.c')


def run(*command, cwd=None):
    subprocess.run([str(part) for part in command], cwd=cwd, check=True)


def provision(download, compiler='cc'):
    """Return (compiler flags, object files), building the objects if needed."""
    home = ROOT / 'build/oracle' / ('musashi-' + REVISION[:12])
    source = home / 'source'
    objects = [home / (Path(name).stem + '.o') for name in SOURCES]
    config = home / 'fes_m68kconf.h'
    generated = home / 'generated'
    flags = ['-I' + str(source), '-I' + str(generated), '-DMUSASHI_CNF="' + str(config) + '"']
    if all(path.is_file() for path in objects):
        return flags, objects
    if not (source / 'm68k.h').is_file():
        if not download:
            raise SystemExit('the Musashi oracle is not provisioned; rerun with --download')
        home.mkdir(parents=True, exist_ok=True)
        run('git', 'init', '-q', source)
        run('git', 'fetch', '-q', '--depth', '1', REPOSITORY, REVISION, cwd=source)
        run('git', 'checkout', '-q', '--detach', 'FETCH_HEAD', cwd=source)
    head = subprocess.run(['git', 'rev-parse', 'HEAD'], cwd=source, check=True, capture_output=True, text=True)
    if head.stdout.strip() != REVISION:
        raise SystemExit('the Musashi checkout is not at ' + REVISION)
    text = (source / 'm68kconf.h').read_text()
    for name, value in SWITCHES.items():
        text, count = re.subn(r'(#define\s+' + name + r'\s+)M68K_OPT_\w+', r'\g<1>' + value, text)
        if count != 1:
            raise SystemExit('m68kconf.h has no single ' + name + ' switch')
    config.write_text(text)
    # The generator reads m68k_in.c from its working directory and writes
    # m68kops.c and m68kops.h there.
    generated.mkdir(exist_ok=True)
    run(compiler, '-O1', '-o', home / 'm68kmake', source / 'm68kmake.c')
    run(home / 'm68kmake', generated, source / 'm68k_in.c')
    for name, target in zip(SOURCES, objects):
        path = generated / name if name == 'm68kops.c' else source / name
        run(compiler, '-O2', '-w', '-c', *flags, '-o', target, path)
    return flags, objects


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--download', action='store_true', help='fetch the pinned revision if it is absent')
    args = parser.parse_args(argv)
    flags, objects = provision(args.download)
    print(' '.join(flags))
    for path in objects:
        print(path)
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
