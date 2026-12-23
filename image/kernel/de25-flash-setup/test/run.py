#!/usr/bin/env python3
"""Build the driver and its test, then run both in virtual machines. No hardware.

  run.py --kernel-tree DIR --kernel-build DIR --cross PREFIX --image Image
         --factory factory.bin --target target.bin --order RANGES --work DIR

The simulated flash and card outlive a cut of the virtual machine's power, so
each cut is followed by a second start that must finish the change.
"""
import argparse
import concurrent.futures
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[3]
sys.path.insert(0, str(ROOT))
from scripts import de25_flash_table as table  # noqa: E402

RAM = 1 << 30
LINUX_RAM = 896 << 20
FLASH_AT = LINUX_RAM + (64 << 20)
FLAGS = '-Wall -Wextra -Werror -Wno-unused-parameter -Wno-sign-compare -Wno-missing-field-initializers -Wno-parentheses'
SPDX = 'obj-m := {}\nccflags-y := ' + FLAGS + '\n'


def cpio(entries):
    out = bytearray()
    for inode, (name, mode, data, device) in enumerate(entries + [('TRAILER!!!', 0, b'', (0, 0))], 1):
        encoded = name.encode() + b'\0'
        out += b'070701' + b''.join(b'%08X' % value for value in (
            inode, mode, 0, 0, 1, 0, len(data), 0, 0, *device, len(encoded), 0)) + encoded
        out += b'\0' * (-len(out) % 4) + data
        out += b'\0' * (-len(out) % 4)
    return bytes(out)


def build(args):
    work, factory, target = args.work, args.factory.read_bytes(), args.target.read_bytes()
    manifest = table.make(factory, target, table.parse_order(args.order))
    real, test = work / 'real', work / 'test'
    for directory in (real, test):
        shutil.rmtree(directory, ignore_errors=True)
        directory.mkdir(parents=True)
        shutil.copy(HERE.parent / 'fes_flash_setup.c', directory)
        (directory / 'fes_flash_table.h').write_text(table.header(manifest, target))
    shutil.copy(HERE.parent / 'Kbuild', real)
    for name in ('fes_flash_stub.c', 'stub_map.h'):
        shutil.copy(HERE / name, test)
    (test / 'Kbuild').write_text(SPDX.format('fes_flash_stub.o fes_flash_setup.o')
                                 + f'CFLAGS_fes_flash_setup.o := -include {test}/stub_map.h\n')
    make = ['make', '-s', '-C', str(args.kernel_tree), f'O={args.kernel_build}', 'ARCH=arm64',
            f'CROSS_COMPILE={args.cross}', 'LOCALVERSION=', 'W=1']
    init = work / 'init'
    program = work / 'fes-flash-setup'
    # The two module builds share the kernel's build directory, so one after the other.
    subprocess.run(make + [f'M={real}', 'modules'], check=True)
    subprocess.run(make + [f'M={test}', 'modules'], check=True)
    subprocess.run([args.cross + 'gcc', '-O2', '-static', '-o', str(init), str(HERE / 'init.c')], check=True)
    if not program.exists():
        subprocess.run(['go', 'build', '-buildvcs=false', '-o', str(program), './cmd/fes-flash-setup'], check=True, cwd=ROOT / 'platform',
                       env={**os.environ, 'GOOS': 'linux', 'GOARCH': 'arm64', 'CGO_ENABLED': '0'})
    # For the driver test: a block that is not empty before or after.
    first = next(row['block'] for row in manifest['blocks']
                 if all(image[row['block'] * table.BLOCK:(row['block'] + 1) * table.BLOCK].strip(b'\xff')
                        for image in (factory, target)))
    outside = next(n for n in range(table.SIZE // table.BLOCK)
                   if n not in {row['block'] for row in manifest['blocks']})
    files = [(name, 0o100755, path.read_bytes(), (0, 0)) for name, path in (
        ('init', init), ('real.ko', real / 'fes_flash_setup.ko'), ('setup.ko', test / 'fes_flash_setup.ko'),
        ('stub.ko', test / 'fes_flash_stub.ko'), ('fes-flash-setup', program))]
    block = slice(first * table.BLOCK, (first + 1) * table.BLOCK)
    files += [('old.bin', 0o100644, factory[block], (0, 0)), ('new.bin', 0o100644, target[block], (0, 0)),
              ('share/manifest.json', 0o100644, json.dumps(manifest).encode(), (0, 0)),
              ('share/flash.bin', 0o100644, target, (0, 0)), ('light/brightness', 0o100644, b'', (0, 0)),
              ('light/trigger', 0o100644, b'', (0, 0))]
    folders = [(name, 0o40755, b'', (0, 0)) for name in ('proc', 'sys', 'dev', 'card', 'share', 'light')]
    (work / 'initrd').write_bytes(cpio(folders + [('dev/console', 0o20600, b'', (5, 1))] + files))
    return factory, target, manifest, first * table.BLOCK, outside * table.BLOCK


class Machine:
    """A simulated board: its flash and its card, in files."""

    def __init__(self, args, name, flash, answer='yes'):
        self.args, self.name, self.runs = args, name, 0
        self.ram, self.card = args.work / f'{name}.ram', args.work / f'{name}.card'
        with open(self.ram, 'wb') as file:
            file.truncate(RAM)
            file.seek(FLASH_AT)
            file.write(flash)
        with open(self.card, 'wb') as file:
            file.truncate(40 << 20)
        subprocess.run([shutil.which('mkfs.vfat') or '/usr/sbin/mkfs.vfat', '-F', '16', str(self.card)], check=True, stdout=subprocess.DEVNULL)
        self.allow(answer)

    def allow(self, answer='yes'):
        subprocess.run(['mcopy', '-o', '-i', str(self.card), '-', '::FLASH-SETUP.TXT'],
                       input=f'INSTALL = {answer}\r\nLast result: please\r\n'.encode(), check=True)

    def start(self, **settings):
        self.runs += 1
        settings = {'part': 'setup', 'flash_at': hex(0x40000000 + FLASH_AT), **settings}
        append = f'console=ttyAMA0 loglevel=4 panic=-1 mem={LINUX_RAM >> 20}M ' + ' '.join(f'{k}={v}' for k, v in settings.items())
        log = subprocess.run([
            'qemu-system-aarch64', '-M', 'virt,gic-version=3,memory-backend=ram', '-cpu', 'cortex-a76', '-smp', '2', '-m', '1G',
            '-object', f'memory-backend-file,id=ram,size=1G,mem-path={self.ram},share=on',
            '-drive', f'if=none,id=card,format=raw,file={self.card}', '-device', 'virtio-blk-device,drive=card',
            '-nographic', '-nic', 'none', '-no-reboot', '-kernel', str(self.args.image),
            '-initrd', str(self.args.work / 'initrd'), '-append', append],
            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=170).stdout.decode(errors='replace')
        (self.args.work / f'{self.name}-{self.runs}.log').write_text(log)
        return log

    def flash(self):
        with open(self.ram, 'rb') as file:
            file.seek(FLASH_AT)
            return file.read(table.SIZE)

    def backup(self):
        return subprocess.run(['mcopy', '-i', str(self.card), '::fes/factory-flash.bin', '-'],
                              stdout=subprocess.PIPE, stderr=subprocess.DEVNULL).stdout

    def remove(self):
        self.ram.unlink()
        self.card.unlink()


def clean(log):
    return 'RULES BROKEN 0' in log and 'FAIL' not in log and ', 0 failed' in log


def cases(args, factory, target, manifest, inside, outside):
    total = 2 * len(manifest['blocks'])

    def driver():
        machine = Machine(args, 'driver', factory)
        log = machine.start(part='driver', block=hex(inside), outside=hex(outside))
        end = re.search(r'TESTS END: (\d+) run, (\d+) failed', log)
        return machine, bool(end) and end[2] == '0' and int(end[1]) > 30

    def full():
        machine = Machine(args, 'full', factory)
        log = machine.start()
        good = clean(log) and 'RESULT installed' in log and machine.flash() == target and machine.backup() == factory
        machine.allow('no')
        again = machine.start()
        return machine, good and 'LIGHT: 1' in log and 'EXIT 0' in again and machine.flash() == target

    def cut(number, point):
        machine = Machine(args, f'cut-{number}-{point}', factory)
        log = machine.start(cut=number, cut_point=point)
        between = machine.flash()
        good = 'STUB: power cut' in log and 'TESTS END' not in log and machine.backup() == factory
        machine.allow()
        log = machine.start()
        return machine, (good and between != target and clean(log) and 'RESULT installed' in log
                         and machine.flash() == target)

    def refused(name, flash, answer, result):
        machine = Machine(args, name, flash, answer)
        log = machine.start()
        return machine, clean(log) and result in log and machine.flash() == flash

    def failing(name, result, flash, **settings):
        machine = Machine(args, name, factory)
        log = machine.start(**settings)
        return machine, clean(log) and result in log and (flash is None or machine.flash() == flash)

    foreign = bytearray(factory)
    foreign[outside + 5] ^= 1
    yield 'driver rules', driver
    yield 'whole change, then a normal start', full
    for number in (1, 2, total // 5, total // 5 + 1, total // 3, total // 2, total - 1, total):
        yield f'power cut in erase or write {number} of {total}', lambda number=number: cut(number, number // 2 % 2)
    yield 'unknown flash', lambda: refused('unknown', bytes(foreign), 'yes', 'RESULT unknown')
    yield 'one wrong bit once: written again', lambda: failing('retry', 'RESULT installed', target, fault=6, fcmd=5, fat=9)
    yield 'write keeps failing: old contents back', lambda: failing(
        'restore', 'RESULT restored', factory, fault=2, fcmd=5, fat=total // 4, ftimes=3)
    yield 'no reply: stops', lambda: failing('no-reply', 'RESULT no-reply', None, fault=3, fcmd=5, fat=40)


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    for name in ('kernel-tree', 'kernel-build', 'image', 'factory', 'target', 'work'):
        parser.add_argument('--' + name, type=Path, required=True)
    parser.add_argument('--cross', required=True)
    parser.add_argument('--order', required=True)
    parser.add_argument('--jobs', type=int, default=4)
    parser.add_argument('--only', default='', help='run the cases whose name matches this expression')
    parser.add_argument('--keep', action='store_true', help='keep the simulated flash and card of each case')
    args = parser.parse_args()
    args.work.mkdir(parents=True, exist_ok=True)
    args.work = args.work.resolve()
    inputs = build(args)
    failed = 0
    with concurrent.futures.ThreadPoolExecutor(args.jobs) as pool:
        waiting = {pool.submit(run): name for name, run in cases(args, *inputs)
                   if re.search(args.only, name)}
        for future in concurrent.futures.as_completed(waiting):
            try:
                machine, good = future.result()
                if not args.keep:
                    machine.remove()
            except Exception as error:  # a broken test machine is a failed test
                good = False
                print(error)
            failed += not good
            print('PASS' if good else 'FAIL', waiting[future], flush=True)
    print(f'{len(waiting)} run, {failed} failed; factory {hashlib.sha256(inputs[0]).hexdigest()[:12]}, target {hashlib.sha256(inputs[1]).hexdigest()[:12]}')
    return bool(failed)


if __name__ == '__main__':
    sys.exit(main())
