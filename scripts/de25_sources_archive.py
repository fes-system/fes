#!/usr/bin/env python3
"""Pack the source code that belongs to one DE25 card image.

  de25_sources_archive.py --factory DIR --cache DIR --repositories DIR --output FILE.tar

DIR of --factory is a `build.py managed-factory` output. The archive holds the
sources and licence texts of every Buildroot package and of the compiler, the
Linux, U-Boot and Trusted Firmware-A sources, the sources of the free firmware
in the kit software, and FES at every commit the image's own programs came from,
also the FPGA design in the boot flash contents that an image can install.
It downloads what the caches lack. It uploads nothing.
"""
import argparse
import csv
import gzip
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import tomllib

ROOT = Path(__file__).resolve().parents[1]
TOP = 'fes-de25-sources'
FES = 'https://github.com/fes-system/fes'
KERNEL = 'https://github.com/terasic/linux-socfpga'
UBOOT = 'https://github.com/terasic/u-boot-socfpga'
UBOOT_REVISION = 'd0f8813fd6bf8191d49c8b8d2035ffd2ae10c413'  # its banner: 2025.01-gd0f8813fd6bf
TFA = 'https://github.com/terasic/arm-trusted-firmware'
REVISION = re.compile('[0-9a-f]{40}')
SOURCES_NAME = 'fes-de25-sources.tar'
INTERNAL_TOOLCHAIN = ('BR2_TOOLCHAIN_BUILDROOT_', 'BR2_GCC_VERSION_', 'BR2_KERNEL_HEADERS_')
MANIFEST_COLUMNS = {'PACKAGE', 'VERSION', 'LICENSE', 'LICENSE FILES', 'SOURCE ARCHIVE'}

NOTICE = '''# Source code of the FES DE25-Nano card image

This archive belongs to the image built from FES commit `{image}`
(root file system SHA-256 `{rootfs}`).

- `buildroot/legal-info/` has the licence texts, exact source archives and
  patches of every package in the image, and `manifest.csv` lists them. It also
  has the compiler that built the image: gcc, glibc, binutils and the Linux
  headers. gcc's licence texts are inside its source archive, which is also the
  source of the image's libgcc, libstdc++ and libatomic.
- `buildroot/{buildroot}` is Buildroot itself, and
  `buildroot/config` is the configuration that built the image.
- `linux/` is the kernel source, {kernel_url} at
  `{kernel}`, and the configuration that built the kernel. FES's changes to it
  are in the FES archive for commit `{kernel_fes}`, under
  `image/kernel/`. `scripts/de25_kernel_platform.py` there applies them and builds it.
- `u-boot/` is {uboot_url} at
  `{uboot}`. The card and the boot flash carry Terasic's build of it.
- `trusted-firmware/` is {tfa_url} at
  `{tfa}`. FES's change to it is
  `image/de25-nano/pr-isolation-fix/agilex5-pr-skip-isolation.patch`.
- `bundled/` has the sources of the free firmware, disk and sound font that the
  kit software carries: EmuTOS, FreeDOS and TimGM6mb.
- `fes/` is FES, {fes_url}, at every commit the
  image's own programs, drivers and FPGA design were built from:
{fes}

The licences of the Go modules and other libraries built into the kit software
are in `share/licenses/THIRD_PARTY_NOTICES.txt` of that software. The Realtek
Bluetooth firmware exists only as a binary. Its licence allows passing it on and
is beside it in the image.
'''


def digest(path):
    with Path(path).open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def internal_toolchain(managed, headless):
    """The image's configuration with the compiler built from source.

    The image uses a ready-made copy of the compiler that the headless image
    builds. Buildroot's legal-info skips a ready-made compiler.
    """
    kept = [line for line in managed.splitlines() if 'BR2_TOOLCHAIN_EXTERNAL' not in line]
    compiler = [line for line in headless.splitlines() if line.startswith(INTERNAL_TOOLCHAIN)]
    if len(compiler) != 4:
        raise ValueError('headless image no longer selects one Buildroot compiler')
    return '\n'.join(kept + compiler) + '\n'


def inside(action, jobs):
    """In the builder, with the image's own FES commit at /src."""
    lane = Path('/src/image/de25-nano')
    sys.path.insert(0, str(lane))
    import managed_base
    image = managed_base.image
    lock = image.lock()['buildroot']
    if digest(Path('/cache') / lock['file']) != lock['sha256']:
        raise ValueError('cached Buildroot archive differs from lock')
    source, work = Path('/build/buildroot'), Path('/build/work')
    if not source.exists():
        source.mkdir()
        work.mkdir()
        image.run(['tar', '-xf', Path('/cache') / lock['file'], '--strip-components=1', '-C', source])
    selected = internal_toolchain(managed_base.configuration(), (lane / 'rootfs/defconfig').read_text())
    config = work / 'sources_defconfig'
    config.write_text(selected)
    environment = dict(os.environ, BR2_DL_DIR='/cache/dl', FOGCAST_DIR='/src/sources/FogCast',
                       FES_TARGET_BOARD=image.BOARD)
    command = ['make', '-C', source, f'O={work}', f'BR2_DEFCONFIG={config}', 'BR2_EXTERNAL=/src/image/buildroot']
    image.run([*command, 'defconfig'], env=environment)
    configured = (work / '.config').read_text().splitlines()
    for line in selected.splitlines():
        if line.startswith(('BR2_PACKAGE_', *INTERNAL_TOOLCHAIN)) and '${' not in line and line not in configured:
            raise ValueError('Buildroot dropped a selection: ' + line)
    image.run([*command, 'source' if action == 'fetch' else 'legal-info', f'-j{jobs}'], env=environment)
    if action == 'collect':
        resolve_links(work / 'legal-info', source / 'package')
        shutil.copytree(work / 'legal-info', '/export/legal-info')


def resolve_links(legal_info, recipes):
    """Put the real file in place of each link that Buildroot copied from a recipe.

    A recipe may link to another recipe's patch. legal-info copies the link,
    which then points nowhere.
    """
    for path in sorted(legal_info.rglob('*')):
        if not path.is_symlink() or path.exists():
            continue
        target = os.readlink(path)
        real = {link.resolve(strict=True) for link in recipes.glob(f'*/{path.name}')
                if link.is_symlink() and os.readlink(link) == target}
        if len(real) != 1:
            raise ValueError(f'cannot find the file behind {path.relative_to(legal_info)}')
        path.unlink()
        shutil.copyfile(real.pop(), path)


def _check_relative_entry(value, *, label, allow_slash):
    if not value or '\\' in value or value.startswith('/'):
        raise ValueError(f'{label} has invalid path: {value!r}')
    parts = Path(value).parts
    if not parts or any(part in ('', '.', '..') for part in parts):
        raise ValueError(f'{label} has invalid path: {value!r}')
    if not allow_slash and len(parts) != 1:
        raise ValueError(f'{label} must be a single path segment: {value!r}')


def _parse_manifest_entries(text, *, label, source_dir, license_dir, members):
    """Parse a Buildroot manifest CSV and verify listed source and licence files exist."""
    reader = csv.DictReader(io.StringIO(text))
    if reader.fieldnames is None or not MANIFEST_COLUMNS <= set(reader.fieldnames):
        missing = sorted(MANIFEST_COLUMNS - set(reader.fieldnames or ()))
        raise ValueError(f'{label} lacks required columns: {", ".join(missing)}')
    saved = {}
    for row in reader:
        if all(value is None or not value.strip() for value in row.values() if isinstance(value, str) or value is None):
            continue
        if None in row or any(row[column] is None for column in MANIFEST_COLUMNS):
            raise ValueError(f'{label} has a malformed CSV row')
        package = row['PACKAGE'].strip()
        version = row['VERSION'].strip()
        license_files = row['LICENSE FILES'].strip()
        source_archive = row['SOURCE ARCHIVE'].strip()
        if not package:
            raise ValueError(f'{label} has a row with an empty PACKAGE field')
        package_dir = f'{package}-{version}' if version else package
        _check_relative_entry(package_dir, label=f'{label} package {package}', allow_slash=False)
        if source_archive and source_archive.lower() != 'not saved':
            _check_relative_entry(source_archive, label=f'{label} source archive for {package}', allow_slash=False)
            source_path = f'{source_dir}/{package_dir}/{source_archive}'
            if source_path not in members:
                raise ValueError(f'{label} source archive missing for {package}: {source_path}')
            saved[package] = version
        if license_files and license_files.lower() != 'not saved':
            for entry in license_files.split():
                cleaned = entry.rstrip('/')
                _check_relative_entry(cleaned, label=f'{label} license file for {package}', allow_slash=True)
                license_path = f'{license_dir}/{package_dir}/{cleaned}'
                if license_path not in members and not any(name.startswith(license_path + '/') for name in members):
                    raise ValueError(f'{label} license file missing for {package}: {license_path}')
    return saved


def check_legal_info(manifest_text, host_text, configuration, *, members):
    """Verify target/host manifests list every selected package with saved sources and licence files."""
    target = _parse_manifest_entries(
        manifest_text, label='manifest.csv', source_dir='sources', license_dir='licenses', members=members)
    host = _parse_manifest_entries(
        host_text, label='host-manifest.csv', source_dir='host-sources', license_dir='host-licenses', members=members)
    saved = target | host
    check_package_manifests(saved, configuration)
    return saved


def check_packages(legal_info, configuration):
    """Every package the image selects must be listed, and with its source."""
    legal_info = Path(legal_info)
    members = {path.relative_to(legal_info).as_posix() for path in legal_info.rglob('*') if path.is_file()}
    check_legal_info(
        (legal_info / 'manifest.csv').read_text(),
        (legal_info / 'host-manifest.csv').read_text(),
        configuration,
        members=members,
    )


def check_package_manifests(found, configuration):
    names = {name.upper().replace('-', '_').replace('.', '_') for name in found}
    chosen = re.findall(r'^BR2_PACKAGE_([A-Z0-9_]+)=y$', configuration, re.M)
    # Only a package's own switch has the package's name. Options of a package
    # and Buildroot's internal switches do not, so ask for the known main ones.
    needed = {'BUSYBOX', 'BLUEZ5_UTILS', 'DBUS', 'DROPBEAR', 'UTIL_LINUX', 'NTFS_3G', 'LIBCURL', 'LIBGLIB2',
              'IMLIB2', 'FREETYPE', 'LIBPNG', 'BZIP2', 'LIBZLIB'} & set(chosen)
    missing = sorted((needed | {'GLIBC', 'LINUX_HEADERS', 'HOST_GCC_FINAL', 'HOST_BINUTILS'})
                     - names - {'HOST_' + name for name in names})
    if missing:
        raise ValueError('legal-info lacks: ' + ', '.join(missing))


def verify(archive, *, expected_rootfs_sha256=None, expected_sha256=None):
    """Verify a packed DE25 corresponding-source archive offline."""
    archive = Path(archive)
    if archive.is_symlink() or not archive.is_file():
        raise ValueError(f'source archive must be a regular non-symlink file: {archive}')
    actual_sha = digest(archive)
    if expected_sha256 is not None:
        if not re.fullmatch('[0-9a-f]{64}', expected_sha256) or actual_sha != expected_sha256:
            raise ValueError(f'source archive SHA-256 differs from expected: {actual_sha}')
    if expected_rootfs_sha256 is not None and not re.fullmatch('[0-9a-f]{64}', expected_rootfs_sha256):
        raise ValueError('expected rootfs SHA-256 must be 64 lowercase hex characters')
    prefix = TOP + '/'
    names = {}
    with tarfile.open(archive, 'r:*') as opened:
        for member in opened.getmembers():
            if not member.isfile():
                raise ValueError(f'source archive member is not a regular file: {member.name}')
            if (member.name.startswith('/') or '..' in Path(member.name).parts
                    or not member.name.startswith(prefix)):
                raise ValueError(f'source archive member escapes {TOP}: {member.name}')
            if member.uid != 0 or member.gid != 0 or member.uname != '' or member.gname != '':
                raise ValueError(f'source archive member has non-deterministic ownership: {member.name}')
            if member.name in names:
                raise ValueError(f'source archive has duplicate member: {member.name}')
            names[member.name] = member
        required = (
            f'{prefix}SOURCE.md',
            f'{prefix}buildroot/legal-info/manifest.csv',
            f'{prefix}buildroot/legal-info/host-manifest.csv',
            f'{prefix}buildroot/config',
            f'{prefix}linux/config',
        )
        missing = [item for item in required if item not in names]
        if missing:
            raise ValueError('DE25 source archive lacks: ' + ', '.join(missing))
        for directory, label in (
            (f'{prefix}buildroot/', 'Buildroot tarball'),
            (f'{prefix}linux/', 'Linux kernel source tarball'),
            (f'{prefix}u-boot/', 'U-Boot source tarball'),
            (f'{prefix}trusted-firmware/', 'Trusted Firmware-A source tarball'),
            (f'{prefix}fes/', 'FES source tarball'),
        ):
            if not any(name.startswith(directory) and name.endswith('.tar.gz') for name in names):
                raise ValueError(f'DE25 source archive lacks {label} under {directory}')
        if not any(name.startswith(f'{prefix}bundled/') for name in names):
            raise ValueError('DE25 source archive lacks bundled firmware sources under bundled/')
        source_md = opened.extractfile(names[f'{prefix}SOURCE.md']).read().decode('utf-8')
        if 'github.com/DeanoC/fes' in source_md:
            raise ValueError('DE25 SOURCE.md references retired github.com/DeanoC/fes URL')
        if FES not in source_md:
            raise ValueError(f'DE25 SOURCE.md does not reference {FES}')
        rootfs_match = re.search(r'root file system SHA-256 `([0-9a-f]{64})`', source_md)
        if rootfs_match is None:
            raise ValueError('DE25 SOURCE.md lacks root file system SHA-256')
        rootfs_sha = rootfs_match.group(1)
        if expected_rootfs_sha256 is not None and rootfs_sha != expected_rootfs_sha256:
            raise ValueError(f'DE25 source archive is for rootfs {rootfs_sha}, not {expected_rootfs_sha256}')
        manifest_text = opened.extractfile(names[f'{prefix}buildroot/legal-info/manifest.csv']).read().decode('utf-8')
        host_text = opened.extractfile(names[f'{prefix}buildroot/legal-info/host-manifest.csv']).read().decode('utf-8')
        config_text = opened.extractfile(names[f'{prefix}buildroot/config']).read().decode('utf-8')
        legal_prefix = f'{prefix}buildroot/legal-info/'
        legal_members = {name[len(legal_prefix):] for name in names if name.startswith(legal_prefix)}
        check_legal_info(manifest_text, host_text, config_text, members=legal_members)
    return {
        'file': archive.name,
        'size': archive.stat().st_size,
        'sha256': actual_sha,
        'rootfs_sha256': rootfs_sha,
        'members': len(names),
        'packages_verified': True,
    }


def fes_revisions(factory):
    """{FES commit: what was built from it} for everything FES put in the image."""
    factory = Path(factory)
    record = json.loads((factory / 'factory.json').read_text())
    artifacts = json.loads((factory / 'artifacts/artifacts.json').read_text())
    found = {}

    def add(revision, what):
        if not isinstance(revision, str) or not REVISION.fullmatch(revision):
            raise ValueError('no source commit recorded for ' + what)
        found.setdefault(revision, []).append(what)
    add(record['fes_revision'], 'image')
    add(json.loads((factory / 'kernel/kernel-build.json').read_text())['fes_revision'], 'Linux kernel')
    add(artifacts['provenance']['fogcast'], 'kit software')
    add(artifacts['provenance']['runtime'], 'runtime')
    manifests = list((factory / 'artifacts/core-packages').glob('*/manifest.toml'))
    if len(manifests) != 1:
        raise ValueError('expected one Menu core package')
    build = tomllib.loads(manifests[0].read_text()).get('build', {})
    if build.get('repository', '').removesuffix('.git') != FES:
        raise ValueError('the Menu core was not built from ' + FES)
    add(build.get('revision'), 'Menu core')
    inputs = json.loads((factory / 'base-inputs.json').read_text())
    if 'flash_setup' in inputs or (factory / 'flash-setup').exists():
        bundle = json.loads((factory / 'flash-setup/bundle.json').read_text())
        add(bundle.get('design_fes_revision'), 'boot flash contents')
    return found


def snapshot(repository, revision, cache, output, local=None):
    """Write one commit as a .tar.gz whose bytes depend only on the commit."""
    if local is None:
        cache = Path(cache) / (repository.rsplit('/', 1)[1] + '.git')
        if not cache.exists():
            subprocess.run(['git', 'init', '-q', '--bare', cache], check=True)
        local = cache
    git = ['git', '-C', local]
    if subprocess.run([*git, 'cat-file', '-e', revision + '^{commit}'], stderr=subprocess.DEVNULL).returncode:
        subprocess.run([*git, 'fetch', '-q', '--depth', '1', repository + '.git', revision], check=True)
    prefix = f"{repository.rsplit('/', 1)[1]}-{revision[:12]}/"
    with (subprocess.Popen([*git, 'archive', '--format=tar', '--prefix=' + prefix, revision],
                           stdout=subprocess.PIPE) as child,
          output.open('xb') as raw, gzip.GzipFile('', 'wb', 6, raw, mtime=0) as packed):
        shutil.copyfileobj(child.stdout, packed, 1 << 20)
    if child.returncode:
        raise ValueError(f'cannot archive {repository} at {revision}')


def pack(tree, output, epoch):
    """Pack a directory of regular files, in a fixed order and with fixed metadata."""
    output = Path(output)
    partial = output.with_name(output.name + '.partial')
    try:
        # Not compressed: nearly all of it is compressed source archives.
        with tarfile.open(partial, 'w', format=tarfile.PAX_FORMAT) as archive:
            for path in sorted(tree.rglob('*')):
                if path.is_symlink() or not (path.is_file() or path.is_dir()):
                    raise ValueError(f'not a regular file: {path}')
                if path.is_dir():
                    continue
                item = tarfile.TarInfo(f'{TOP}/{path.relative_to(tree).as_posix()}')
                item.size, item.mtime = path.stat().st_size, epoch
                item.uid = item.gid = 0
                item.uname = item.gname = ''
                item.mode = 0o755 if path.stat().st_mode & 0o111 else 0o644
                with path.open('rb') as stream:
                    archive.addfile(item, stream)
        partial.replace(output)
    finally:
        partial.unlink(missing_ok=True)


def load(path, name):
    sys.path.insert(0, str(path.parent))
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def collect(source, factory, cache, tree, runtime, jobs):
    """Run Buildroot's legal-info for the image, in the builder that made it."""
    base = load(source / 'image/de25-nano/managed_base.py', 'de25_sources_base')
    cache.mkdir(parents=True, exist_ok=True)
    volume = f'fes-de25-sources-{os.getpid()}'
    try:
        with base.image.build_lock(cache):
            base.image.download_buildroot(cache)
            builder = base.owner.dep.locked_builder(runtime, base.sdk_lock(), volume)
            for action, network in (('fetch', 'bridge'), ('collect', 'none')):
                base.image.run([
                    runtime, 'run', '--rm', '--platform', 'linux/amd64', '--network', network,
                    '--user', f'{os.getuid()}:{os.getgid()}', '--ulimit', 'core=0:0', '--ulimit', 'nofile=65536:65536',
                    '--volume', f'{source}:/src:ro', '--volume', f'{Path(__file__).resolve()}:/tool/de25_sources_archive.py:ro',
                    '--mount', f'type=volume,src={volume},dst=/build,volume-nocopy',
                    '--volume', f'{cache}:/cache', '--volume', f'{tree / "buildroot"}:/export',
                    '--env', 'LC_ALL=C', '--env', 'TZ=UTC', builder, 'python3',
                    '/tool/de25_sources_archive.py', '--inside', action, '--jobs', jobs])
            lock = base.image.lock()
            shutil.copyfile(cache / lock['buildroot']['file'], tree / 'buildroot' / lock['buildroot']['file'])
    finally:
        subprocess.run([runtime, 'volume', 'rm', '-f', volume], stdout=subprocess.DEVNULL)
    configuration = (factory / 'buildroot.config').read_text()
    check_packages(tree / 'buildroot/legal-info', configuration)
    (tree / 'buildroot/config').write_text(configuration)
    return lock


def build(factory, cache, repositories, output, runtime, jobs):
    factory, output = factory.resolve(), output.resolve()
    if output.exists():
        raise ValueError(f'output already exists: {output}')
    revisions = fes_revisions(factory)
    record = json.loads((factory / 'factory.json').read_text())
    repositories.mkdir(parents=True, exist_ok=True)
    for revision in revisions:
        if subprocess.run(['git', '-C', ROOT, 'cat-file', '-e', revision + '^{commit}'],
                          stderr=subprocess.DEVNULL).returncode:
            subprocess.run(['git', '-C', ROOT, 'fetch', '-q', FES + '.git', revision], check=True)
    with tempfile.TemporaryDirectory(prefix='.de25-sources-', dir=output.parent) as temporary:
        source, tree = Path(temporary) / 'fes', Path(temporary) / 'tree'
        subprocess.run(['git', '-C', ROOT, 'worktree', 'add', '-q', '--detach', source, record['fes_revision']],
                       check=True)
        try:
            for name in ('buildroot', 'linux', 'u-boot', 'trusted-firmware', 'bundled', 'fes'):
                (tree / name).mkdir(parents=True)
            factory_build = load(source / 'image/de25-nano/managed_factory.py', 'de25_sources_factory')
            factory_build.verify_receipt(factory, producer_root=source)
            lock = collect(source, factory, cache.resolve(), tree, runtime, jobs)
            kernel = json.loads((factory / 'kernel/kernel-build.json').read_text())
            tfa = json.loads((source / 'image/de25-nano/pr-isolation-fix/firmware.lock.json').read_text())
            for name, url, revision in (('linux', KERNEL, kernel['kernel']['revision']),
                                        ('u-boot', UBOOT, UBOOT_REVISION),
                                        ('trusted-firmware', TFA, tfa['terasic_revision'])):
                snapshot(url, revision, repositories, tree / name / f"{url.rsplit('/', 1)[1]}-{revision[:12]}.tar.gz")
            shutil.copyfile(factory / 'kernel/kernel.config', tree / 'linux/config')
            bundled = load(source / 'scripts/bundled_firmware.py', 'de25_sources_bundled')
            bundled.fetch_sources(tree / 'bundled', cache.resolve() / 'bundled-firmware')
            for revision in revisions:
                snapshot(FES, revision, None, tree / 'fes' / f'fes-{revision[:12]}.tar.gz', local=ROOT)
            (tree / 'SOURCE.md').write_text(NOTICE.format(
                image=record['fes_revision'], rootfs=record['files']['rootfs.ext4'],
                buildroot=lock['buildroot']['file'], kernel=kernel['kernel']['revision'], kernel_url=KERNEL,
                kernel_fes=kernel['fes_revision'], uboot=UBOOT_REVISION, uboot_url=UBOOT,
                tfa=tfa['terasic_revision'], tfa_url=TFA, fes_url=FES,
                fes='\n'.join(f'  - `{revision}`: {", ".join(what)}' for revision, what in revisions.items())))
            pack(tree, output, lock['source_date_epoch'])
            verified = verify(output, expected_rootfs_sha256=record['files']['rootfs.ext4'])
        finally:
            subprocess.run(['git', '-C', ROOT, 'worktree', 'remove', '--force', source], check=True)
    return {
        **verified,
        'board': 'de25-nano',
        'kernel_revision': kernel['kernel']['revision'],
        'uboot_revision': UBOOT_REVISION,
        'tfa_revision': tfa['terasic_revision'],
        'fes_revisions': revisions,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--factory', type=Path, help='managed-factory output the card was made from')
    parser.add_argument('--cache', type=Path, help='DE25 image build cache')
    parser.add_argument('--repositories', type=Path, help='directory for the kernel, U-Boot and firmware clones')
    parser.add_argument('--output', type=Path, help='new .tar file')
    parser.add_argument('--verify', type=Path, help='verify an existing DE25 source archive offline')
    parser.add_argument('--rootfs-sha256', help='expected rootfs SHA-256 when using --verify')
    parser.add_argument('--sha256', help='expected archive SHA-256 when using --verify')
    parser.add_argument('--container-runtime', default='docker')
    parser.add_argument('--jobs', type=int, default=min(8, os.cpu_count() or 1))
    parser.add_argument('--inside', choices=('fetch', 'collect'), help=argparse.SUPPRESS)
    args = parser.parse_args()
    if args.inside:
        inside(args.inside, args.jobs)
        return
    if args.verify is not None:
        if any((args.factory, args.cache, args.repositories, args.output)):
            parser.error('--verify cannot be combined with packing arguments')
        try:
            result = verify(args.verify, expected_rootfs_sha256=args.rootfs_sha256,
                            expected_sha256=args.sha256)
        except (OSError, ValueError, KeyError, tarfile.TarError) as error:
            parser.exit(1, f'de25 sources archive: {error}\n')
        print(json.dumps(result, indent=2, sort_keys=True))
        return
    if not all((args.factory, args.cache, args.repositories, args.output)):
        parser.error('--factory, --cache, --repositories and --output are required')
    try:
        result = build(args.factory, args.cache, args.repositories, args.output, args.container_runtime, args.jobs)
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError) as error:
        parser.exit(1, f'de25 sources archive: {error}\n')
    print(json.dumps(result, indent=2, sort_keys=True))


if __name__ == '__main__':
    main()
