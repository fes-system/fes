#!/usr/bin/env python3
"""Build the driver and its test, then run both in virtual machines. No hardware.

  run.py --kernel-tree DIR --kernel-build DIR --cross PREFIX --image Image (with its System.map beside it)
         --rootfs rootfs.tar --factory factory.bin --target target.bin
         --order RANGES --header-last ADDRESS --work DIR

The simulated flash and card outlive a cut of the virtual machine's power, so
each cut is followed by a second start that must finish the change. The start
script and its shell are the image's own.
"""
import argparse
import gzip
import concurrent.futures
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tarfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[3]
sys.path.insert(0, str(ROOT))
sys.path.insert(0, str(ROOT / 'image/de25-nano'))
import flash_setup  # noqa: E402
from scripts import de25_flash_table as table, de25_owner_image  # noqa: E402

RAM = 1 << 30
LINUX_RAM = 896 << 20
FLASH_AT = LINUX_RAM + (64 << 20)
WATCHDOG_AT = FLASH_AT + table.SIZE


MACHINE = ('-cpu', 'cortex-a76', '-smp', '2', '-m', '1G', '-nographic', '-nic', 'none')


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
    manifest = table.make(factory, target, table.parse_order(args.order), args.header_last)
    real, test = work / 'real', work / 'test'
    for directory in (real, test):
        shutil.rmtree(directory, ignore_errors=True)
        directory.mkdir(parents=True)
        shutil.copy(HERE.parent / 'fes_flash_setup.c', directory)
        (directory / 'fes_flash_table.h').write_text(table.header(manifest, target))
        shutil.copy(HERE.parent / 'Kbuild', directory)
    for name in ('fes_flash_stub.c', 'stub_map.h'):
        shutil.copy(HERE / name, test)
    with open(test / 'Kbuild', 'a') as file:
        file.write('obj-m += fes_flash_stub.o\nCFLAGS_fes_flash_stub.o := -Wno-parentheses\n'
                   f'CFLAGS_fes_flash_setup.o := -include {test}/stub_map.h\n')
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
    blocks = [row['block'] for part in manifest['parts'] for row in part['blocks']]
    first = next(n for n in blocks[1:]
                 if all(image[n * table.BLOCK:(n + 1) * table.BLOCK].strip(b'\xff')
                        for image in (factory, target)))
    outside = next(n for n in range(table.SIZE // table.BLOCK)
                   if n not in blocks)
    header = next(part['blocks'][-1]['block'] for part in manifest['parts'] if part['header_last'])
    files = [(name, 0o100755, path.read_bytes(), (0, 0)) for name, path in (
        ('init', init), ('real.ko', real / 'fes_flash_setup.ko'), ('stub.ko', test / 'fes_flash_stub.ko'),
        ('share/fes_flash_setup.ko', test / 'fes_flash_setup.ko'), ('program', program),
        ('S39', ROOT / 'image/de25-nano/managed-init/S39fes-flash-setup'))]
    block = slice(first * table.BLOCK, (first + 1) * table.BLOCK)
    files += [('old.bin', 0o100644, factory[block], (0, 0)), ('new.bin', 0o100644, target[block], (0, 0)),
              ('share/manifest.json', 0o100644, json.dumps(manifest).encode(), (0, 0)),
              ('share/flash.bin.gz', 0o100644, gzip.compress(target, 1), (0, 0)), ('light/brightness', 0o100644, b'', (0, 0)),
              ('light/trigger', 0o100644, b'', (0, 0))]
    kernel = {'release': de25_owner_image.kernel.RELEASE,
              'kernel_notes_sha256': de25_owner_image.kernel_notes(args.image.parent)}
    # The packer takes this driver for the image's kernel only.
    driver = (real / 'fes_flash_setup.ko').read_bytes()
    flash_setup.verify_module(driver, manifest, target, kernel)
    try:
        flash_setup.verify_module(driver, manifest, target, {**kernel, 'kernel_notes_sha256': '0' * 64})
    except ValueError:
        pass
    else:
        raise SystemExit('a driver for another kernel was accepted')
    notes = flash_setup.notes(kernel)
    files.append(('share/' + flash_setup.NOTES, 0o100644, notes, (0, 0)))
    files += [('fes-flash-setup', 0o100755, b'#!/bin/sh\nexec /program -light /light -card /card -manager /card/manager "$@"\n', (0, 0)),
              ('crash/fes-flash-setup', 0o100755, b'#!/bin/sh\nkill -SEGV $$\n', (0, 0)),
              ('hang/fes-flash-setup', 0o100755, b'#!/bin/sh\nwhile :; do sleep 1; done\n', (0, 0))]
    folders = [(name, 0o40755, b'', (0, 0)) for name in (
        'proc', 'sys', 'dev', 'card', 'run', 'share', 'light', 'crash', 'hang', 'usr', 'usr/bin', 'usr/lib')]
    folders += [(name, 0o120777, to, (0, 0)) for name, to in (
        ('bin', b'usr/bin'), ('sbin', b'usr/bin'), ('lib', b'usr/lib'), ('lib64', b'usr/lib'), ('usr/lib64', b'lib'))]
    folders += [(f'usr/bin/{name}', 0o120777, b'busybox', (0, 0))
                for name in ('sh', 'cat', 'echo', 'sleep', 'rm', 'tail', 'killall', 'insmod', 'rmmod', 'sha256sum', 'tee', 'grep')]
    with tarfile.open(args.rootfs) as rootfs:
        for item in rootfs:
            name = Path(item.name).name
            if item.name.removeprefix('./') == 'usr/bin/busybox' or re.fullmatch(r'(ld-linux-aarch64|libc|libm|libresolv)\.so\.\d', name):
                data = rootfs.extractfile(item).read()
                files.append((f'usr/{"bin" if name == "busybox" else "lib"}/{name}', 0o100755, data, (0, 0)))
    # The board's kind of watchdog, for the kernel's own driver: its registers are
    # plain memory that Linux does not use, so it never resets anything.
    dtc, plain = str(args.kernel_build / 'scripts/dtc/dtc'), work / 'plain.dtb'
    subprocess.run(['qemu-system-aarch64', '-M', f'virt,gic-version=3,dumpdtb={plain}', *MACHINE], check=True, stderr=subprocess.DEVNULL)
    text = subprocess.run([dtc, '-q', '-I', 'dtb', '-O', 'dts', str(plain)], check=True, stdout=subprocess.PIPE).stdout.decode()
    at = 0x40000000 + WATCHDOG_AT
    text += f'''/ {{ watchdog@{at:x} {{ compatible = "snps,dw-wdt"; reg = <0 {at:#x} 0 0x1000>; clocks = <&{{/apb-pclk}}>; }}; }};'''
    subprocess.run([dtc, '-q', '-I', 'dts', '-O', 'dtb', '-o', str(work / 'board.dtb')], input=text.encode(), check=True)
    (work / 'initrd').write_bytes(cpio(folders + [('dev/console', 0o20600, b'', (5, 1))] + files))
    return factory, target, manifest, first * table.BLOCK, outside * table.BLOCK, header * table.BLOCK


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

    def allow(self, answer='yes', last='please', replace='no'):
        subprocess.run(['mcopy', '-o', '-i', str(self.card), '-', '::FLASH-SETUP.TXT'],
                       input=f'INSTALL = {answer}\r\nREPLACE = {replace}\r\nLast result: {last}\r\n'.encode(), check=True)

    def start(self, **settings):
        self.runs += 1
        settings = {'part': 'setup', 'flash_at': hex(0x40000000 + FLASH_AT), **settings}
        append = f'console=ttyAMA0 loglevel=4 panic=-1 mem={LINUX_RAM >> 20}M ' + ' '.join(f'{k}={v}' for k, v in settings.items())
        log = subprocess.run([
            'qemu-system-aarch64', '-M', 'virt,gic-version=3,memory-backend=ram', *MACHINE, '-dtb', str(self.args.work / 'board.dtb'),
            '-object', f'memory-backend-file,id=ram,size=1G,mem-path={self.ram},share=on',
            '-drive', f'if=none,id=card,format=raw,file={self.card}', '-device', 'virtio-blk-device,drive=card',
            '-no-reboot', '-kernel', str(self.args.image),
            '-initrd', str(self.args.work / 'initrd'), '-append', append],
            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=600).stdout.decode(errors='replace')
        (self.args.work / f'{self.name}-{self.runs}.log').write_text(log)
        return log

    def watchdog(self, control):
        with open(self.ram, 'r+b') as file:
            file.seek(WATCHDOG_AT)
            file.write(control.to_bytes(4, 'little'))

    def flash(self):
        with open(self.ram, 'rb') as file:
            file.seek(FLASH_AT)
            return file.read(table.SIZE)

    def backup(self, name='factory-flash.bin'):
        return subprocess.run(['mcopy', '-i', str(self.card), f'::fes/{name}', '-'],
                              stdout=subprocess.PIPE, stderr=subprocess.DEVNULL).stdout

    def remove(self):
        self.ram.unlink()
        self.card.unlink()


def clean(log):
    return 'RULES BROKEN 0' in log and 'FAIL' not in log and ', 0 failed' in log


def going_on(log):
    """The normal software started, and the driver was gone before it."""
    return 'NORMAL START, driver gone' in log


def cases(args, factory, target, manifest, inside, outside, header):
    blocks = [row['block'] for part in manifest['parts'] for row in part['blocks']]

    def new(n):
        return target[n * table.BLOCK:(n + 1) * table.BLOCK]

    def steps(part):
        # A block that ends up empty is only erased, every other one is erased and written.
        return sum(2 if new(row['block']).strip(b'\xff') else 1 for row in part['blocks'])
    # Copy 1's first block is made blank once more, before the rest of its part.
    total = sum(map(steps, manifest['parts'])) + 1
    blanked = steps(manifest['parts'][0]) + 1
    written = blanked + steps(manifest['parts'][1])
    erased_last = not new(blocks[-1]).strip(b'\xff')
    head = slice(header, header + table.BLOCK)

    def driver():
        # One block holds something that no table knows.
        machine = Machine(args, 'driver', bytes(foreign))
        log = machine.start(part='driver', block=hex(inside), outside=hex(outside), header=hex(header))
        end = re.search(r'TESTS END: (\d+) run, (\d+) failed', log)
        return machine, bool(end) and end[2] == '0' and int(end[1]) > 30

    def full():
        machine = Machine(args, 'full', factory)
        log = machine.start()
        good = (clean(log) and 'RESULT installed' in log and 'PAGE AT THE END: open' in log
                and machine.flash() == target and machine.backup() == factory)
        machine.allow('no')
        again = machine.start()
        return machine, (good and 'LIGHT: 1' in log and 'quick look' in again and going_on(again)
                         and 'PAGE AT NORMAL START: closed, before: closed' in again and 'PAGE AT THE END: closed' in again
                         and 'switched off and on' not in again and machine.flash() == target)

    def cut(number, point):
        machine = Machine(args, f'cut-{number}-{point}', factory)
        log = machine.start(cut=number, cut_point=point)
        between = machine.flash()
        good = 'STUB: power cut' in log and 'TESTS END' not in log and machine.backup() == factory
        if blanked < number < written - 1:  # copy 1 must not look usable now
            good = good and not between[head].strip(b'\xff')
        # No new yes: the change goes on by itself. If nothing had changed yet,
        # the flash is still the factory's, and that always needs a yes.
        if between == factory:
            machine.allow()
        log = machine.start()
        return machine, (good and between != target and clean(log) and 'RESULT installed' in log
                         and machine.flash() == target)

    def cut_when_done():
        """The power goes off right after the last erase: every block is ours, only the note is missing."""
        machine = Machine(args, 'cut-when-done', factory)
        log = machine.start(cut=total, cut_point=1)
        good = ('STUB: power cut' in log and 'TESTS END' not in log and machine.backup() == factory
                and machine.flash() == target)
        log = machine.start(to_the_end=1)  # no new yes
        return machine, (good and clean(log) and going_on(log) and 'flash: installed' in log
                         and 'starting the change' not in log and machine.flash() == target
                         and 'PAGE AT NORMAL START: closed, before: open' in log)

    def not_ours(name, flash):
        """The processor starts first: nothing is held up. A yes for a new board doesn't count."""
        machine = Machine(args, name, flash)
        log = machine.start(to_the_end=1)
        return machine, (clean(log) and going_on(log) and 'flash: ' not in log and machine.flash() == flash
                         and 'PAGE AT NORMAL START: closed, before: closed' in log)

    def checked_for_nothing():
        """The power went off after the last write: full check with the page, which closes before the normal start."""
        machine = Machine(args, 'checked-for-nothing', target)
        machine.allow('no', 'started, not finished')
        log = machine.start(to_the_end=1)
        return machine, (clean(log) and going_on(log) and 'flash: installed' in log and machine.flash() == target
                         and 'PAGE AT NORMAL START: closed, before: open' in log and 'PAGE AT THE END: closed' in log)

    def not_switched_off():
        """The flash is changed, but the FPGA still started first."""
        machine = Machine(args, 'not-switched-off', target)
        subprocess.run(['mcopy', '-i', str(machine.card), '-', '::manager'], input=b'disabled\0', check=True)
        log = machine.start()
        return machine, (clean(log) and going_on(log) and 'flash: ' not in log and machine.flash() == target
                         and 'power has to be switched off and on' in log and 'PAGE AT THE END: open' in log)

    def unknown(name, flash):
        """The FPGA starts first: the page waits for the button. A yes for a new board doesn't count."""
        machine = Machine(args, name, flash)
        log = machine.start(wait=90)
        return machine, (clean(log) and 'NORMAL START' not in log and 'flash: unknown' in log
                         and 'the yes was for other contents' in log and 'PAGE AT THE END: open' in log
                         and 'starting the change' not in log and machine.flash() == flash)

    def saved(flash):
        return f'flash-{hashlib.sha256(flash).hexdigest()}.bin'

    def replace(name, flash, result='RESULT installed', after=target, **settings):
        """The user's yes on the card replaces unknown contents, once, with a copy of them on the card."""
        machine = Machine(args, 'replace-' + name, flash, 'no')
        machine.allow('no', replace='yes')
        log = machine.start(**settings)
        good = (clean(log) and result in log and 'NORMAL START' not in log
                and machine.flash() == after and machine.backup(saved(flash)) == flash)
        if after == target:
            machine.allow('no')
            again = machine.start()
            good = good and going_on(again) and 'PAGE AT NORMAL START: closed, before: closed' in again
        return machine, good

    def replace_cut(flash, number, point):
        machine = Machine(args, f'replace-cut-{number}-{point}', flash, 'no')
        machine.allow('no', replace='yes')
        log = machine.start(cut=number, cut_point=point)
        between = machine.flash()
        good = 'STUB: power cut' in log and 'TESTS END' not in log and machine.backup(saved(flash)) == flash
        if between == flash:
            machine.allow('no', replace='yes')
        log = machine.start()
        return machine, (good and between != target and clean(log) and 'RESULT installed' in log
                         and machine.flash() == target)

    def broken(name, **settings):
        """Whatever fails, the normal software starts and the flash stays."""
        machine = Machine(args, 'broken-' + name, factory)
        log = machine.start(**settings)
        return machine, clean(log) and 'NORMAL START' in log and machine.flash() == factory

    def other_kernel(name):
        """The driver isn't loaded, and the log on the screen says why."""
        machine, good = broken(name, broken=name)
        log = (args.work / f'{machine.name}-1.log').read_text()
        return machine, good and 'running kernel is not the one of this image' in log and 'flash: ' not in log

    def trial(ticket):
        """The setup is not even started: the bootstrap's watchdog may be running."""
        machine, good = broken('ticket-' + ticket, ticket=ticket)
        log = (args.work / f'{machine.name}-1.log').read_text()
        return machine, good and 'this start is a trial, or its record is missing' in log and 'quick look' not in log

    def watchdog(name, control, **settings):
        """With a watchdog running nothing is written. Without it the change works."""
        machine = Machine(args, name, factory)
        machine.watchdog(control)
        log = machine.start(**settings)
        good = (clean(log) and 'RESULT factory (nothing was written: watchdog0 is running' in log
                and 'NORMAL START' not in log and machine.flash() == factory and machine.backup() == factory)
        machine.watchdog(0)
        machine.allow()
        log = machine.start()
        return machine, good and clean(log) and 'RESULT installed' in log and machine.flash() == target

    def failing(name, result, flash, **settings):
        machine = Machine(args, name, factory)
        log = machine.start(**settings)
        return machine, (clean(log) and result in log and 'NORMAL START' not in log
                         and (flash is None or machine.flash() == flash))

    def waiting():
        machine = Machine(args, 'waiting', factory, 'no')
        log = machine.start(wait=60)
        return machine, clean(log) and 'NORMAL START' not in log and 'flash: factory' in log and machine.flash() == factory

    foreign = bytearray(factory)
    foreign[outside + 5] ^= 1
    # Older FES contents have the new firmware copies and a main image of
    # their own at the usual place; the same with the factory's is FPGA first.
    # So a block that we only erase, such as the factory's main image, stays.
    older = bytearray(factory)
    first_part = {row['block'] for row in manifest['parts'][0]['blocks']}
    for n in blocks:
        if n not in first_part and new(n).strip(b'\xff'):
            older[n * table.BLOCK:(n + 1) * table.BLOCK] = new(n)
    older[0x1f08:0x1f10] = bytes(8)
    fpga_first = bytes(older)
    older[0x20000c:0x200010] = b'HPIO'
    yield 'driver rules', driver
    yield 'whole change, then a normal start', full
    for number in sorted({1, 2, blanked // 2, blanked, blanked + 1, blanked + 2, (blanked + written) // 2,
                          written - 1, written, written + 1, total - 1, total}):
        # The end of a last erase is the end of the change: a case of its own below.
        point = 0 if number == total and erased_last else number // 2 % 2
        yield f'power cut in erase or write {number} of {total}', lambda number=number, point=point: cut(number, point)
    if erased_last:
        yield 'power cut right after the last erase: complete, full check, normal start', cut_when_done
    yield 'factory, no yes: waits', waiting
    yield 'changed, but its end not noted: full check, page closed, normal start', checked_for_nothing
    yield 'changed, only restarted: normal start, page', not_switched_off
    older = bytes(older)
    yield 'one changed bit elsewhere: page waits', lambda: unknown('unknown', bytes(foreign))
    yield 'other FPGA-first contents: page waits', lambda: unknown('fpga-first', fpga_first)
    yield 'older FES contents: normal start', lambda: not_ours('older', older)
    # The quick look takes these for ours: only the full check sees the difference.
    nearly = bytearray(target)
    nearly[outside + 5] ^= 1
    yield 'nearly ours: replaced after a yes', lambda: replace('nearly', bytes(nearly))
    yield 'older FES contents: replaced after a yes', lambda: replace('older', older)
    yield 'other FPGA-first contents: replaced after a yes', lambda: replace('fpga-first', fpga_first)
    # The first changes are the new main image, the last ones the old one's name.
    for number in (1, 2, blanked // 2, blanked // 2 + 1, blanked):
        yield f'power cut in erase or write {number} of a replacement', lambda number=number: replace_cut(older, number, number // 2 % 2)
    yield 'replacement keeps failing: unknown contents back', lambda: replace(
        'restore', older, 'RESULT restored', older, fault=2, fcmd=5, fat=blanked // 4, ftimes=3)
    for path in args.contents:
        yield f'saved contents {path.name}: normal start', lambda path=path: not_ours('saved-' + path.stem, path.read_bytes())
        yield f'saved contents {path.name}: replaced after a yes', lambda path=path: replace('saved-' + path.stem, path.read_bytes())
    for name in ('no-module', 'no-program', 'crash', 'hang', 'no-data', 'no-reply'):
        yield f'{name}: normal start', lambda name=name: broken(name, broken=name)
    for name in ('other-kernel', 'no-build-id', 'no-record'):
        yield f'{name}: driver not loaded, normal start', lambda name=name: other_kernel(name)
    for name in ('trial', 'stale', 'missing'):
        yield f'{name} boot record: no setup, normal start', lambda name=name: trial(name)
    yield 'a watchdog left on: nothing written, later installed', lambda: watchdog('left-on', 1)
    yield 'a watchdog held by a program: nothing written, later installed', lambda: watchdog('held', 0, guard=1)
    yield 'one wrong bit once: written again', lambda: failing('retry', 'RESULT installed', target, fault=6, fcmd=5, fat=9)
    yield 'write keeps failing: old contents back', lambda: failing(
        'restore', 'RESULT restored', factory, fault=2, fcmd=5, fat=total // 4, ftimes=3)
    yield 'no reply: stops', lambda: failing('no-reply', 'RESULT no-reply', None, fault=3, fcmd=5, fat=40)


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    for name in ('kernel-tree', 'kernel-build', 'image', 'factory', 'target', 'work', 'rootfs'):
        parser.add_argument('--' + name, type=Path, required=True)
    parser.add_argument('--cross', required=True)
    parser.add_argument('--order', required=True)
    parser.add_argument('--header-last', type=lambda text: int(text, 0), action='append', required=True)
    parser.add_argument('--contents', type=Path, nargs='*', default=[], help='saved flash contents of FES boards, raw')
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
