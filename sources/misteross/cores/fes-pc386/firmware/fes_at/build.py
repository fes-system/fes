#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-only
"""Assemble the FES AT system and VGA/VESA option ROMs."""
import argparse
import hashlib
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

if __package__:
    from .font import font
else:
    from font import font

SOURCE = Path(__file__).resolve().parent
ROOT = (SOURCE / '../../../..').resolve()
IN_TREE = (ROOT / 'scripts/build_pc386_firmware.py').is_file()
BUILD = ROOT / 'build/firmware/fes-at' if IN_TREE else SOURCE / 'build'
if IN_TREE:
    sys.path.insert(0, str(ROOT))


def assembler(download=False, jobs=4, *, pinned=False):
    if not pinned and (nasm := shutil.which('nasm')):
        return nasm
    if not IN_TREE:
        raise ValueError('Install NASM to assemble the standalone ROM')
    from scripts import test_fes_i386_test386 as toolchain
    return toolchain.nasm(download, jobs)


def build(output=BUILD, download=False, jobs=4, *, pinned=False):
    output.mkdir(parents=True, exist_ok=True)
    target = output / 'fes-at.bin'
    with tempfile.TemporaryDirectory(dir=output) as temp:
        raw = Path(temp) / target.name
        subprocess.run([assembler(download, jobs, pinned=pinned), '-f', 'bin', '-Werror', '-l', output / 'fes-at.lst',
                        '-o', raw, 'bios.asm'], cwd=SOURCE, check=True)
        data = bytearray(raw.read_bytes())
        if len(data) != 65536 or data[-16] != 0xea or data[-2:] != b'\xfc\x00':
            raise ValueError('invalid AT ROM layout')
        data[-1] = -sum(data) & 255
        raw.write_bytes(data)
        raw.replace(target)
    return target


def vga_image(output=BUILD, download=False, jobs=4, *, pinned=False, cpu286=False):
    output.mkdir(parents=True, exist_ok=True)
    target = output / ('fes-vga286.bin' if cpu286 else 'fes-vga.bin')
    with tempfile.TemporaryDirectory(dir=output) as temp:
        raw = Path(temp) / target.name
        for height in (8, 14, 16):
            (raw.parent / f'font{height}.bin').write_bytes(font(height))
        subprocess.run([assembler(download, jobs, pinned=pinned), '-f', 'bin', '-Werror', '-I', str(raw.parent.resolve()) + '/',
                        *(['-DFES_VGA_286'] if cpu286 else []), '-l', output / (target.stem + '.lst'), '-o', raw, 'vga.asm'], cwd=SOURCE, check=True)
        data = bytearray(raw.read_bytes())
        if len(data) != 32768 or data[:3] != bytes.fromhex('55 aa 40') or data[-1]:
            raise ValueError('invalid VGA option ROM layout')
        data[-1] = -sum(data) & 255
        raw.write_bytes(data)
        raw.replace(target)
    return target


def simulation_rom(output=BUILD, download=False, jobs=4, *, pinned=False):
    """Assemble both FES ROMs and their combined FPGA memory image."""
    vga = vga_image(output, download, jobs, pinned=pinned)
    from scripts import build_pc386_firmware as firmware
    bios = build(output, download, jobs, pinned=pinned)
    path = output / 'fes-at.hex'
    path.write_text(firmware.rom_hex({'bios': bios, 'vgabios': vga}))
    return path


def qemu_command(work, rom, disk, cpu='pentium', ram_mib=16):
    """Supply the VGA option ROM by name and map it into ISA memory before POST."""
    vga = work / 'vgabios.bin'
    vga.symlink_to(rom.resolve().with_name('fes-vga.bin'))
    command = ['qemu-system-i386', '-L', str(work), '-nodefaults', '-machine', 'isapc',
               '-cpu', cpu + ',-apic', '-m', f'{ram_mib}M', '-vga', 'std', '-bios', str(rom),
               '-device', f'loader,file={vga},addr=0xc0000,force-raw=on']
    if disk:
        command += ['-drive', f'file={disk},format=raw,if=ide,snapshot=on']
    return command


def probe_image(output, download=False, jobs=4, *, name='probe', cpu_reset=False):
    path = output / (name + '.img')
    flags = ['-DFES_CPU_RESET'] if cpu_reset else []
    subprocess.run([assembler(download, jobs), '-f', 'bin', '-Werror', *flags, '-o', path, SOURCE / (name + '.asm')],
                   check=True)
    return path


def run_probe(binary, output, cpu, clock_hz, args):
    disk = probe_image(output, args.download, args.jobs, cpu_reset=True)
    print(f'FES AT BIOS probe: {cpu}, {clock_hz} Hz, '
          f'ROM SHA-256 {hashlib.sha256((output / "fes-at.hex").read_bytes()).hexdigest()}', flush=True)
    return subprocess.call([binary, '--clock-hz', str(clock_hz), '--disk', disk, '--bios-probe', cpu],
                           cwd=ROOT, timeout=1800)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--vga286', type=Path, help='assemble the 286 VGA option ROM into this directory')
    parser.add_argument('--rom', action='store_true', help='also generate a pc386_rom.sv memory file')
    parser.add_argument('--preview', choices=('gtk', 'sdl', 'curses'), help='boot a temporary disk snapshot in QEMU')
    parser.add_argument('--wfw', action='store_true', help='preview the local wfw-msdos drive instead of FreeDOS')
    parser.add_argument('--download', action='store_true', help='allow pinned tool downloads')
    args = parser.parse_args()
    if args.vga286:
        path = vga_image(args.vga286.resolve(), download=args.download, pinned=True, cpu286=True)
        print(f'{hashlib.sha256(path.read_bytes()).hexdigest()}  {path}', flush=True)
        return
    if args.wfw and not args.preview:
        parser.error('--wfw requires --preview')
    if args.wfw and args.preview == 'curses':
        parser.error('Windows needs a graphical display. Choose gtk or sdl.')
    if not IN_TREE and (args.rom or args.preview):
        parser.error('--rom and --preview require the misteross checkout')
    if args.rom:
        path = simulation_rom(download=args.download, pinned=True)
    else:
        build(download=args.download)
        vga_image(download=args.download)
    for artifact in [BUILD / 'fes-at.bin', BUILD / 'fes-vga.bin'] + ([path] if args.rom else []):
        print(f'{hashlib.sha256(artifact.read_bytes()).hexdigest()}  {artifact}', flush=True)
    if args.preview:
        if args.wfw:
            from scripts import build_pc386_game_drive as drives
            disk, _ = drives.resolve('wfw-msdos')
        else:
            from scripts import build_pc386_freedos_image as freedos
            disk = freedos.image(args.download)
        with tempfile.TemporaryDirectory() as work:
            command = qemu_command(Path(work), BUILD / 'fes-at.bin', disk)
            subprocess.run([*command, '-display', args.preview, '-monitor', 'vc'], check=True)


if __name__ == '__main__':
    main()
