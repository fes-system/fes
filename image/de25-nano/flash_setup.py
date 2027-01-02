#!/usr/bin/env python3
"""Put the DE25-Nano flash setup into a managed factory image.

  flash_setup.py --module fes_flash_setup.ko --manifest manifest.json
                 --target target.bin --design build.json --kernel KERNEL_DIR --output DIR

DIR is the input for `build.py managed-factory --flash-setup DIR`. The flash
contents are not in this repository, so an image has the setup only if asked.
build.json is the build record of the FPGA design that the contents were made
from. DIR names its FES commit, so a card's source archive can include it.
"""
import argparse
import gzip
import hashlib
import json
from pathlib import Path
import re
import shutil
import sys

LANE = Path(__file__).resolve().parent
sys.path.insert(0, str(LANE))
sys.path.insert(0, str(LANE.parents[1]))
import kernel_modules
from scripts import de25_flash_table as table

MODULE, MANIFEST, CONTENTS, NOTES = FILES = (
    'fes_flash_setup.ko', 'manifest.json', 'flash.bin.gz', 'kernel-notes.sha256')
RECORD = 'bundle.json'
PROGRAM = 'fes-flash-setup'
INIT = LANE / 'managed-init/S39fes-flash-setup'
SHARE = 'usr/share/fes-flash-setup'


def digest(data):
    return hashlib.sha256(data).hexdigest()


def design_revision(record):
    """The FES commit of the FPGA design that the flash contents were made from."""
    revision = record.get('design_fes_revision')
    if not isinstance(revision, str) or not re.fullmatch('[0-9a-f]{40}', revision):
        raise ValueError('flash setup names no source commit of its flash contents')
    return revision


def notes(kernel):
    """The kernel's build ID as `sha256sum -c` reads it: all our kernels have the
    same version name, so only this tells the start script if the driver fits."""
    return f"{kernel['kernel_notes_sha256']}  /sys/kernel/notes\n".encode()


def verify_module(module, manifest, target, kernel):
    """The driver must be built against this very kernel and allow the new contents of
    every block and the factory's of the manifest's blocks."""
    info = kernel_modules.module_info_bytes(module)
    if info['name'] != 'fes_flash_setup' or info['depends'] or info['vermagic'].split(' ', 1)[0] != kernel['release']:
        raise ValueError('flash setup driver is not for the selected kernel')
    if info.get('fes_kernel_notes') != kernel['kernel_notes_sha256']:
        raise ValueError('flash setup driver was built against a kernel with another build ID')
    allowed = [(n, digest(target[n * table.BLOCK:(n + 1) * table.BLOCK])) for n in range(table.SIZE // table.BLOCK)]
    allowed += [(row['block'], row['factory_sha256']) for part in manifest['parts'] for row in part['blocks']]
    known = set()
    for n, expected in allowed:
        if expected not in known and bytes.fromhex(expected) not in module:
            raise ValueError(f'flash setup driver lacks block {n}')
        known.add(expected)


def load(directory, kernel):
    """Check a prepared directory against the kernel record; return its file digests."""
    directory = Path(directory)
    if any((directory / name).is_symlink() or not (directory / name).is_file() for name in (*FILES, RECORD)):
        raise ValueError('flash setup input is incomplete')
    record = json.loads((directory / RECORD).read_text())
    files = {name: digest((directory / name).read_bytes()) for name in FILES}
    revision = design_revision(record)
    if record != {'format': 2, 'design_fes_revision': revision, 'kernel_image_sha256': kernel['files']['Image']['sha256'], 'files': files}:
        raise ValueError('flash setup input differs from its record or the selected kernel')
    if (directory / NOTES).read_bytes() != notes(kernel):
        raise ValueError('flash setup input is for a kernel with another build ID')
    manifest = json.loads((directory / MANIFEST).read_text())
    target = gzip.decompress((directory / CONTENTS).read_bytes())
    if manifest.get('format') != 2 or len(target) != table.SIZE or digest(target) != manifest['target_sha256']:
        raise ValueError('flash setup contents differ from the manifest')
    verify_module((directory / MODULE).read_bytes(), manifest, target, kernel)
    return files


def pack(module, manifest, target, design, kernel, output):
    # A design built from uncommitted sources has no commit in its record.
    revision = design_revision({'design_fes_revision': json.loads(Path(design).read_text()).get('fes_revision')})
    output = Path(output)
    output.mkdir(parents=True)
    shutil.copyfile(module, output / MODULE)
    shutil.copyfile(manifest, output / MANIFEST)
    (output / CONTENTS).write_bytes(gzip.compress(Path(target).read_bytes(), 9, mtime=0))
    (output / NOTES).write_bytes(notes(kernel))
    (output / RECORD).write_text(json.dumps({
        'format': 2, 'design_fes_revision': revision, 'kernel_image_sha256': kernel['files']['Image']['sha256'],
        'files': {name: digest((output / name).read_bytes()) for name in FILES}}, indent=2, sort_keys=True) + '\n')
    return load(output, kernel)


def installed(target, directory, program):
    """Every file of the setup in the image, with its source and mode."""
    return [(Path(target) / 'usr/sbin' / PROGRAM, Path(program), 0o755),
            (Path(target) / 'etc/init.d' / INIT.name, INIT, 0o755),
            *((Path(target) / SHARE / name, Path(directory) / name, 0o644) for name in FILES)]


def install(target, directory, program):
    for path, source, mode in installed(target, directory, program):
        path.parent.mkdir(parents=True, exist_ok=True)
        if path.is_symlink():
            raise ValueError('unsafe flash setup destination: ' + str(path))
        shutil.copyfile(source, path)
        path.chmod(mode)


def verify(target, selected, directory, program_sha256):
    """Return the image's setup files, or refuse. Without a selection there are none."""
    paths = []
    for path, source, mode in installed(target, directory, Path(directory) / PROGRAM):
        if not selected:
            if path.exists() or path.is_symlink():
                raise ValueError('factory contains an unselected flash setup')
            continue
        expected = program_sha256 if path.name == PROGRAM else digest(source.read_bytes())
        if path.is_symlink() or path.stat().st_mode & 0o777 != mode or digest(path.read_bytes()) != expected:
            raise ValueError('factory flash setup differs: ' + path.name)
        paths.append(path)
    return paths


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    for name in ('module', 'manifest', 'target', 'design', 'kernel', 'output'):
        parser.add_argument('--' + name, type=Path, required=True)
    args = parser.parse_args(argv)
    from scripts import de25_owner_image as owner
    print(json.dumps(pack(args.module, args.manifest, args.target, args.design,
                          owner.selected_kernel(args.kernel.resolve()), args.output), indent=2, sort_keys=True))


if __name__ == '__main__':
    main()
