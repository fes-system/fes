#!/usr/bin/env python3
"""Pack an unprovisioned SD card image as a public download.

Takes a finished card image, refuses it if it carries anything that belongs to
one card, and writes a new directory holding NAME.img.gz, NAME.img.gz.sha256,
release.json and README.txt. It uploads nothing and writes no block device.
"""
import argparse
import gzip
import hashlib
import importlib.util
import json
import mmap
from pathlib import Path
import re
import shutil
import struct
import subprocess
import sys
import tempfile

SECTOR = 512
# The second partition tells the boards apart: U-Boot's A2 partition on DE10,
# the ext4 bootstrap on DE25.
BOARD_LAYOUTS = {'de10-nano': [0x0C, 0xA2], 'de25-nano': [0x0B, 0x83]}
# FAT is case-insensitive, so compare lower-case paths.
PRIVATE_FILES = {'fogcast/agent.toml', 'fogcast/launcher.json', 'fogcast/target-id',
                 'fogcast/dev-mode.json', 'fes/agent.jsn', 'fes/agent.tok',
                 'fes/bootseed.bin', 'fes/ssh.json', 'fes/ssh_host.key', 'fes/net.json',
                 'fes/trial.cfg', 'fes/upload.bak', 'fes/upload.new',
                 'fes/fsck.req', 'fes/fsck.log', 'fes/prefs.json'}
PRIVATE_DIRECTORIES = ('fogcast/ssh/',)
BOOT_ENVIRONMENT = 'linux/u-boot.txt'
DUALBOOT_CFG = 'fes/boot.cfg'
DUALBOOT_CFG_MAX_BYTES = 256
DUALBOOT_TRIGGER_FILES = {DUALBOOT_CFG, 'fes/upload.bin', 'fes/linux.itb'}
DUALBOOT_REQUIRED_FILES = {'u-boot.itb', *DUALBOOT_TRIGGER_FILES}
DUALBOOT_OSES = ('fesos', 'linux')
# FesOS reads these before it draws its menu, and stops if one is missing or
# malformed (platform/embedded/fesos/nativefabric/program_startup.go).
FESOS_CORES, FESOS_CATALOG, FESOS_MENU = 'fes/coresel.jsn', 'fes/ui.json', 'fes/menusel.jsn'
FESOS_START_FILES = (FESOS_CORES, FESOS_CATALOG, FESOS_MENU)
FESOS_START_MAX_BYTES = 8192
FESOS_MENU_SCOPE = 'nano-selected-menu-program-v1'
FESOS_MENU_MAX_BYTES = 16384
# The maps in MENU.JSN with every field that FesOS insists on
# (programPlatform, hpsControlMap, menuMemoryMap and menuReadMap in nativefabric).
FESOS_MENU_MAPS = {
    'platform': {'format', 'scope', 'platform', 'device', 'programming_profile', 'abi', 'abi_major', 'abi_minor',
                 'control_abi', 'hps_io_hash', 'pfg_identity', 'hps_parameters_sha256', 'hps_configuration_sha256',
                 'master_inventory_sha256'},
    'control': {'format', 'scope', 'architectural_lw_base', 'bridge_base', 'peripheral_offset', 'span', 'cpu_base',
                'handoff_sha256', 'package_id', 'build_id'},
    'memory': {'format', 'scope', 'package_id', 'build_id', 'cpu_base', 'bus_base', 'bytes', 'arena_base',
               'arena_bytes', 'cpu_attributes', 'lifetime', 'fpga_addressing', 'row_bytes', 'stride', 'rows',
               'frame_bytes', 'pixel_format', 'slots', 'slot_bytes'},
    'access': {'format', 'scope', 'package_id', 'build_id', 'reader_memory_sha256', 'control_map_sha256',
               'adapter_source_sha256', 'adapter_generated_sha256', 'arcache', 'arprot', 'aruser', 'read_bytes',
               'open_mask', 'close_mask'},
}
PACKAGE_READER = Path(__file__).resolve().parents[1] / 'sources/misteross/boards/de25nano/package/core_package.py'
# Matched against the raw image, so a deleted file is found too. A long value is
# a credential anywhere. The agent accepts a token of any length, so next to its
# listen_address any literal value counts; elsewhere that would match program text.
ASSIGNED = rb'token["\']?[ \t]*[=:][ \t]*["\']+'
CREDENTIAL = re.compile(ASSIGNED + rb'[!-~]{16}')
AGENT_TOKEN = re.compile(ASSIGNED + rb'[^%"\'\r\n]')
AGENT_CONFIG = re.compile(rb'listen_address["\']?[ \t]*=[ \t]*["\']')
AGENT_CONFIG_REACH = 4096
README = '''FES {version} for the {board}

1. Write {name} to an SD card of 8 GB or more with Raspberry Pi Imager
   ("Use custom") or balenaEtcher. Both read the .gz file directly. This erases
   the card.
2. Put the card in the board, connect HDMI and Ethernet, and switch it on.
3. The first start sets up the card and takes a little longer.
{first_start}To check the download first, compare its SHA-256 with {name}.sha256.
Source code: https://github.com/fes-system/fes/tree/{revision}
'''
# What only one board's user has to do at the first start. The card has it too.
FIRST_START = {'de10-nano': None, 'de25-nano': Path(__file__).resolve().parents[1] / 'image/de25-nano/START-HERE.txt'}
VERSION = re.compile(r'[0-9A-Za-z][0-9A-Za-z.+-]{0,63}')
REVISION = re.compile(r'[0-9a-f]{40}')


def regular(path):
    path = Path(path)
    if path.is_symlink() or not path.is_file():
        raise ValueError(f'regular non-symlink file required: {path}')
    return path


def partitions(image):
    """Return (type, first sector, sectors) for the image's MBR entries."""
    size = image.stat().st_size
    with image.open('rb') as stream:
        mbr = stream.read(SECTOR)
    if size % SECTOR or len(mbr) != SECTOR or mbr[510:] != b'\x55\xaa':
        raise ValueError('not a whole-card image with an MBR')
    found = []
    for offset in range(446, 510, 16):
        kind, start, count = mbr[offset + 4], *struct.unpack_from('<II', mbr, offset + 8)
        if kind == 0 and count == 0:
            continue
        if start == 0 or count == 0 or (start + count) * SECTOR > size:
            raise ValueError('an MBR partition lies outside the image')
        found.append((kind, start, count))
    return found


def mtools(*arguments):
    result = subprocess.run([str(a) for a in arguments], stdin=subprocess.DEVNULL, capture_output=True,
                            env={'PATH': '/usr/local/bin:/usr/bin:/bin:/opt/homebrew/bin', 'LC_ALL': 'C.UTF-8'})
    if result.returncode:
        raise ValueError(f'{arguments[0]} failed: ' + result.stderr.decode(errors='replace').strip())
    return result.stdout


def parse_dualboot_cfg(content):
    """Validate FES/BOOT.CFG against selector.c's fes_dualboot_parse_cfg contract."""
    if len(content) > DUALBOOT_CFG_MAX_BYTES:
        raise ValueError(f'{DUALBOOT_CFG} exceeds {DUALBOOT_CFG_MAX_BYTES} bytes')
    for byte in content:
        if (byte < 0x20 and byte not in (0x09, 0x0A, 0x0D)) or byte >= 0x7F:
            raise ValueError(f'{DUALBOOT_CFG} contains non-ASCII or control byte')
    text = content.decode('ascii')
    default_os = None
    saw_format = False
    saw_next = False
    for raw_line in text.split('\n'):
        if raw_line.endswith('\r'):
            raw_line = raw_line[:-1]
        line = raw_line.strip(' \t')
        if not line or line.startswith('#'):
            continue
        if '=' not in line:
            raise ValueError(f'{DUALBOOT_CFG} contains malformed line: {line}')
        key, value = (part.strip(' \t') for part in line.split('=', 1))
        if key == 'format':
            if saw_format or value != '1':
                raise ValueError(f'{DUALBOOT_CFG} has invalid format={value}')
            saw_format = True
        elif key == 'next':
            if saw_next:
                raise ValueError(f'{DUALBOOT_CFG} repeats next=')
            if value:
                raise ValueError(f'the image belongs to one card: {DUALBOOT_CFG} contains a next= override')
            saw_next = True
        elif key == 'default':
            if value not in DUALBOOT_OSES:
                raise ValueError(f'{DUALBOOT_CFG} has invalid default={value}')
            if default_os is not None:
                raise ValueError(f'{DUALBOOT_CFG} repeats default=')
            default_os = value
        else:
            raise ValueError(f'{DUALBOOT_CFG} contains unknown key: {key}')
    if not saw_format:
        raise ValueError(f'{DUALBOOT_CFG} is missing format=1')
    if default_os is None:
        raise ValueError(f'{DUALBOOT_CFG} is missing default=')
    return default_os


def _load_dualboot_assembler():
    path = Path(__file__).resolve().parents[1] / 'platform/embedded/nano/dualboot_image.py'
    spec = importlib.util.spec_from_file_location('fes_card_download_dualboot_image', path)
    if spec is None or spec.loader is None:
        raise ValueError(f'unable to load dual-boot assembler: {path}')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def inspect_package(content):
    """Return the ID and manifest that the repository's own package reader finds."""
    with tempfile.TemporaryDirectory(prefix='fes-card-package-') as temporary:
        path = Path(temporary) / 'package.fcore'
        path.write_bytes(content)
        result = subprocess.run([sys.executable, '-B', str(PACKAGE_READER), 'inspect', str(path)],
                                stdin=subprocess.DEVNULL, capture_output=True, text=True)
    if result.returncode:
        raise ValueError('not a valid package: ' + result.stderr.strip())
    return json.loads(result.stdout)


def canonical(value):
    """Encode a record as FesOS does before it compares or hashes it."""
    return json.dumps(value, sort_keys=True, separators=(',', ':')).encode() + b'\n'


def menu_record_matches(content, package):
    """Whether FesOS's selectedMenuProgramRecord is complete and bound to its package."""
    try:
        menu = json.loads(content) if len(content) <= FESOS_MENU_MAX_BYTES else None
        if canonical(menu) != content or set(menu) != {'format', 'scope', 'package_id', 'build_id', *FESOS_MENU_MAPS}:
            return False
        if any(set(menu[name]) - {'fabric_stop'} != fields for name, fields in FESOS_MENU_MAPS.items()):
            return False
        manifest = package['manifest']
        target, abi = manifest['target'], manifest['abi']
        return (type(menu['format']) is int and menu['format'] == 1 and menu['scope'] == FESOS_MENU_SCOPE
                and all((part['package_id'], part['build_id']) == (package['package_id'], manifest['build']['id'])
                        for part in (menu, menu['control'], menu['memory'], menu['access']))
                and all(menu['platform'][key] == value for key, value in (
                    ('platform', target['platform']), ('device', target['device']),
                    ('programming_profile', target['programming_profile']),
                    ('abi', abi['id']), ('abi_major', abi['major']), ('abi_minor', abi['minor'])))
                and menu['access']['control_map_sha256'] == hashlib.sha256(canonical(menu['control'])).hexdigest()
                and menu['access']['reader_memory_sha256'] == hashlib.sha256(canonical(menu['memory'])).hexdigest())
    except (ValueError, KeyError, TypeError):
        return False


def fesos_record(name, content, scope, key, limit):
    """Return the list under key in one of FesOS's start records."""
    try:
        record = json.loads(content) if len(content) <= FESOS_START_MAX_BYTES else None
    except ValueError:
        record = None
    if (not isinstance(record, dict) or set(record) != {'format', 'scope', key} or type(record['format']) is not int
            or record['format'] != 1 or record['scope'] != scope or not isinstance(record[key], list)
            or len(record[key]) > limit or not all(isinstance(item, dict) for item in record[key])):
        raise ValueError(f'{name} is not a valid FesOS start file')
    return record[key]


def menu_hardware(record):
    """Return a menu's maps without the IDs and digests that bind them to one package."""
    bound = {'package_id', 'build_id', 'handoff_sha256', 'control_map_sha256', 'reader_memory_sha256'}
    return {name: {key: value for key, value in record[name].items() if key not in bound} for name in FESOS_MENU_MAPS}


def check_menu_fits_build(menu, build):
    """Refuse a menu that this FesOS build would reject (preflightMenu in nativefabric)."""
    try:
        compiled = json.loads((build / 'result.json').read_bytes())
        compiled = compiled['native_handoff']['cold_boot_profile']['hps_menu_program']
        expected = menu_hardware({**compiled, 'platform': compiled['platform']['platform']})
    except (KeyError, TypeError, AttributeError) as error:
        raise ValueError('the FesOS build does not record its compiled menu') from error
    if menu_hardware(menu) != expected:
        raise ValueError('the staged menu does not fit this FesOS build')


def check_fesos_start(names, read):
    """Refuse a card on which FesOS would stop before its menu; return the menu's record.

    names holds the card's lower-case paths; read returns the content of one.
    """
    missing = [name for name in FESOS_START_FILES if name not in names]
    if missing:
        raise ValueError('FesOS cannot start from this card: missing ' + ', '.join(missing)
                         + ' (pass its start files with --fesos-staging)')
    selections = {name: fesos_record(name, read(name), 'nano-program-selection-v1', 'programs', 16)
                  for name in (FESOS_CORES, FESOS_MENU)}
    entries = fesos_record(FESOS_CATALOG, read(FESOS_CATALOG), 'nano-tenfoot-catalog-v1', 'entries', 32)
    cores = selections[FESOS_CORES]
    if bool(entries) != bool(cores) or any(
            type(entry.get('program')) is not int or not 0 <= entry['program'] < len(cores) for entry in entries):
        raise ValueError(f'{FESOS_CATALOG} does not match {FESOS_CORES}')
    if len(selections[FESOS_MENU]) != 1:
        raise ValueError(f'{FESOS_MENU} must choose exactly one menu')
    for name, programs in selections.items():
        for program in programs:
            files = {}
            for key in ('path', 'metadata_path'):
                path = program.get(key)
                if not isinstance(path, str) or path.lower() not in names:
                    raise ValueError(f'FesOS cannot start from this card: {name} names a missing file: {path}')
                files[key] = read(path.lower())
            if hashlib.sha256(files['metadata_path']).hexdigest() != program.get('metadata_sha256'):
                raise ValueError(f'{program["metadata_path"]} differs from the digest in {name}')
            package = inspect_package(files['path'])
            if package['package_id'] != program.get('package_id'):
                raise ValueError(f'{program["path"]} is not the package that {name} chooses')
            if name == FESOS_MENU:
                matches = menu_record_matches(files['metadata_path'], package)
            else:
                try:
                    matches = json.loads(files['metadata_path'])['package_id'] == package['package_id']
                except (ValueError, KeyError, TypeError):
                    matches = False
            if not matches:
                raise ValueError(f'{program["metadata_path"]} does not describe {program["path"]}')
            if name == FESOS_MENU:
                menu = json.loads(files['metadata_path'])
    return menu


def check_fat(image, start):
    """Refuse one card's own files; return (SHA-256 map, dual-boot metadata or None)."""
    fat = f'{image}@@{start * SECTOR}'
    listing = mtools('mdir', '-a', '-/', '-b', '-i', fat, '::/').decode('utf-8', 'surrogateescape')
    paths = [line.strip().removeprefix('::/') for line in listing.splitlines() if line.strip()]
    if not paths:
        raise ValueError('the card FAT is empty')
    files = {}
    names = {}
    boot_cfg = None
    for path in paths:
        name = path.lower()
        if name in PRIVATE_FILES or (name.startswith(PRIVATE_DIRECTORIES) and not name.endswith('/')):
            raise ValueError(f'the image belongs to one card: it contains {path}')
        if name.endswith('/'):
            continue
        content = mtools('mcopy', '-i', fat, '::/' + path, '-')
        if name == BOOT_ENVIRONMENT and re.search(rb'(?m)^\s*ethaddr=', content):
            raise ValueError(f'the image belongs to one card: {path} sets an Ethernet address')
        if name == DUALBOOT_CFG:
            boot_cfg = content
        names[name] = path
        files[path] = hashlib.sha256(content).hexdigest()
    dualboot = None
    if names.keys() & DUALBOOT_TRIGGER_FILES:
        missing = sorted(DUALBOOT_REQUIRED_FILES - names.keys())
        if missing:
            raise ValueError('incomplete dual-boot card: missing ' + ', '.join(missing))
        default_os = parse_dualboot_cfg(boot_cfg)
        menu = check_fesos_start(names, lambda name: mtools('mcopy', '-i', fat, '::/' + names[name], '-'))
        dualboot = {'default_os': default_os, 'menu': menu}
    return files, dualboot


def check_credentials(image):
    with image.open('rb') as stream, mmap.mmap(stream.fileno(), 0, access=mmap.ACCESS_READ) as data:
        def occurrences(word):
            at = data.find(word)
            while at >= 0:
                yield at
                at = data.find(word, at + len(word))
        for at in occurrences(b'token'):
            if CREDENTIAL.match(data[at:at + 512]):
                raise ValueError(f'the image contains a credential at byte {at}')
        for at in occurrences(b'listen_address'):
            if AGENT_CONFIG.match(data[at:at + 128]) and AGENT_TOKEN.search(
                    data[max(0, at - AGENT_CONFIG_REACH):at + AGENT_CONFIG_REACH]):
                raise ValueError(f'the image contains an agent configuration at byte {at}')


def check_image(image, board):
    layout = partitions(image)
    if [kind for kind, _, _ in layout] != BOARD_LAYOUTS[board]:
        raise ValueError(f'partition table is not a new {board} card: a download has no data partition')
    files, dualboot = check_fat(image, layout[0][1])
    check_credentials(image)
    return files, dualboot


def digest(path):
    with Path(path).open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def pack(image, board, version, revision, output, *, level=6,
         selector_uboot_build=None, fesos_uboot_build=None,
         fesos_staging=None, default_os=None,
         boot_splash=None, no_boot_splash=False):
    image, output = regular(image), Path(output).absolute()
    if board not in BOARD_LAYOUTS:
        raise ValueError(f'unknown board: {board}')
    if not VERSION.fullmatch(version) or not REVISION.fullmatch(revision):
        raise ValueError('version or source revision is malformed')
    if output.exists() or output.is_symlink():
        raise ValueError(f'output already exists: {output}')
    dualboot_requested = selector_uboot_build is not None or fesos_uboot_build is not None
    if dualboot_requested:
        if board != 'de25-nano':
            raise ValueError('dual-boot assembly is only supported for de25-nano')
        if selector_uboot_build is None or fesos_uboot_build is None:
            raise ValueError('dual-boot assembly requires both --selector-uboot-build and --fesos-uboot-build')
        if boot_splash is not None and no_boot_splash:
            raise ValueError('--boot-splash and --no-boot-splash are mutually exclusive')
        effective_default_os = 'fesos' if default_os is None else default_os
        if effective_default_os not in DUALBOOT_OSES:
            raise ValueError(f'invalid dual-boot default OS: {effective_default_os}')
    elif any(opt is not None for opt in (fesos_staging, default_os, boot_splash)) or no_boot_splash:
        raise ValueError('dual-boot options require --selector-uboot-build and --fesos-uboot-build')
    if dualboot_requested and fesos_staging is None:
        raise ValueError('a card with FesOS needs its start files: pass --fesos-staging')

    files, dualboot_info = check_image(image, board)
    name = f'fes-{board}-{version}.img.gz'
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='.card-download-', dir=output.parent) as temporary:
        source_image = image
        dualboot_record = None
        if dualboot_requested:
            assembler = _load_dualboot_assembler()
            dualboot_dir = Path(temporary) / 'dualboot'
            manifest = assembler.assemble(
                linux_image=image,
                selector_uboot_build=Path(selector_uboot_build),
                fesos_uboot_build=Path(fesos_uboot_build),
                output=dualboot_dir,
                fesos_staging=Path(fesos_staging) if fesos_staging is not None else None,
                boot_splash=Path(boot_splash) if boot_splash is not None else None,
                no_boot_splash=no_boot_splash,
                default_os=effective_default_os,
            )
            source_image = dualboot_dir / assembler.IMAGE_NAME
            files, dualboot_info = check_image(source_image, board)
            check_menu_fits_build(dualboot_info['menu'], Path(fesos_uboot_build))
            dualboot_record = {
                'default_os': manifest['default_os'],
                'selector_uboot_fit_sha256': manifest['inputs']['selector_uboot_fit_sha256'],
                'fesos_uboot_fit_sha256': manifest['inputs']['fesos_uboot_fit_sha256'],
            }
        elif dualboot_info is not None:
            dualboot_record = {'default_os': dualboot_info['default_os']}

        image_sha256 = digest(source_image)
        bundle = Path(temporary) / 'bundle'
        bundle.mkdir()
        packed = bundle / name
        # No name or time in the header, so equal images give equal downloads.
        with (source_image.open('rb') as source, packed.open('wb') as raw,
              gzip.GzipFile('', 'wb', level, raw, mtime=0) as target):
            shutil.copyfileobj(source, target, 1 << 20)
        # What a user will flash must be exactly what was checked above.
        with gzip.open(packed, 'rb') as stream:
            if hashlib.file_digest(stream, 'sha256').hexdigest() != image_sha256:
                raise ValueError('the image changed while it was packed')
        packed_sha256 = digest(packed)
        (bundle / (name + '.sha256')).write_text(f'{packed_sha256}  {name}\n')
        release = {'format': 1, 'kind': 'fes-card-download', 'board': board, 'version': version,
                   'source_revision': revision,
                   'image': {'size': source_image.stat().st_size, 'sha256': image_sha256},
                   'download': {'file': name, 'size': packed.stat().st_size, 'sha256': packed_sha256},
                   'boot_volume_sha256': files}
        if dualboot_record is not None:
            release['dualboot'] = dualboot_record
        (bundle / 'release.json').write_text(json.dumps(release, indent=2, sort_keys=True) + '\n')
        first_start = f'\n{FIRST_START[board].read_text()}\n' if FIRST_START[board] else '\n'
        (bundle / 'README.txt').write_text(README.format(version=version, board=board, name=name, revision=revision,
                                                         first_start=first_start))
        bundle.rename(output)
    return release


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--image', required=True, type=Path, help='card.img built with --unprovisioned')
    parser.add_argument('--board', required=True, choices=sorted(BOARD_LAYOUTS))
    parser.add_argument('--version', required=True)
    parser.add_argument('--revision', required=True, help='FES commit the image was built from')
    parser.add_argument('--output', required=True, type=Path, help='new directory')
    parser.add_argument('--selector-uboot-build', type=Path, help='DE25 dual-boot selector U-Boot build directory')
    parser.add_argument('--fesos-uboot-build', type=Path, help='DE25 FesOS U-Boot build directory')
    parser.add_argument('--fesos-staging', type=Path,
                        help='directory with the FES/ files FesOS reads at start; required for a card with FesOS')
    parser.add_argument('--default-os', choices=DUALBOOT_OSES, default=None,
                        help='dual-boot default OS (defaults to fesos when assembling dual-boot)')
    splash_group = parser.add_mutually_exclusive_group()
    splash_group.add_argument('--boot-splash', type=Path, help='optional dual-boot splash.rbf override')
    splash_group.add_argument('--no-boot-splash', action='store_true', help='omit default splash.rbf in dual-boot assembly')
    args = parser.parse_args()
    try:
        release = pack(
            args.image, args.board, args.version, args.revision, args.output,
            selector_uboot_build=args.selector_uboot_build,
            fesos_uboot_build=args.fesos_uboot_build,
            fesos_staging=args.fesos_staging,
            default_os=args.default_os,
            boot_splash=args.boot_splash,
            no_boot_splash=args.no_boot_splash,
        )
    except (OSError, ValueError) as error:
        parser.exit(1, f'card download: {error}\n')
    print(args.output / release['download']['file'])


if __name__ == '__main__':
    main()
