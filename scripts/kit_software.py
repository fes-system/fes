#!/usr/bin/env python3
"""Build a complete software release against a reviewed base image; never deploy."""
import argparse
import ctypes
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import posixpath
import re
import platform
import shutil
import subprocess
import sys
import tarfile
import tempfile
import tomllib

import bundled_firmware
import de25_builder
from environment import build_environment
from recipes import shared_cache_root

ROOT = Path(__file__).resolve().parents[1]
TARGETS = {'de10-nano': ('armv7', 'arm'), 'de25-nano': ('aarch64', 'arm64')}


def software_environment():
    env = build_environment()
    for name in tuple(env):
        if (name.startswith('FES_') and name != 'FES_TARGET_IMAGE_SHARED_CACHE') or name == 'FOGCAST_DIR':
            env.pop(name)
    for name in ("CXX", "CC", "AR", "NM", "CXXFILT", "CFLAGS", "CXXFLAGS", "CPPFLAGS", "LDFLAGS", "LD_PRELOAD", "LD_LIBRARY_PATH", "GNUMAKEFLAGS", "MAKELEVEL", "LDLIBS", "ENABLE_DE25_STATIC",
                 "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
                 "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE"):
        env.pop(name, None)
    return env


def runtime_make_variables(board, de25_static_expansion):
    if board not in TARGETS:
        raise ValueError('unsupported software board')
    if type(de25_static_expansion) is not bool:
        raise ValueError('DE25 static expansion selection must be boolean')
    if de25_static_expansion and board != 'de25-nano':
        raise ValueError('DE25 static expansion requires --board de25-nano')
    return {'ENABLE_DE25_STATIC': int(de25_static_expansion)}


def sha(path):
    with Path(path).open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def run(args, **kwargs):
    return subprocess.check_output([str(x) for x in args], text=True, **kwargs).strip()


def commit_time(revision, env=None):
    """When revision was committed, as RFC 3339 UTC, or None if this checkout lacks it."""
    result = subprocess.run(
        ['git', '-C', str(ROOT), 'show', '--no-patch', '--date=format-local:%Y-%m-%dT%H:%M:%SZ',
         '--format=%cd', '--end-of-options', revision + '^{commit}'],
        env=dict(os.environ if env is None else env, TZ='UTC0'), text=True, capture_output=True)
    return result.stdout.strip() if result.returncode == 0 else None


def record_revision(directory, revision, env=None):
    """Record the FogCast source for image/scripts/kit-software.py to put in a bundle's provenance."""
    (directory / 'kit-software.revision').write_text(revision + '\n')
    committed = directory / 'kit-software.committed'
    committed.unlink(missing_ok=True)
    if value := commit_time(revision, env):
        committed.write_text(value + '\n')


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def build_go(snapshot, version, revision, env, board='de10-nano', *, fogcast_source=None):
    suffix, target_arch = TARGETS[board]
    fogcast = Path(fogcast_source) if fogcast_source is not None else snapshot / 'sources/FogCast'
    destination = fogcast / 'bin'
    destination.mkdir(exist_ok=True)
    flags = ('-s -w -X github.com/fes-system/fes/sources/software/internal/version.Version=' + version +
             ' -X github.com/fes-system/fes/sources/software/internal/version.Revision=' + revision)
    # fogcast-kit is cmd/fogcast-api built under the kit's name: a multi-call
    # binary whose `host` mode is the kit's FogCast host (#863 slice 5).
    for command, architecture, filename in (
        ('mister-agent', target_arch, 'mister-agent-linux-' + suffix),
        ('fogcast-api', target_arch, 'fogcast-kit-linux-' + suffix),
        ('fogcast-tenfoot', target_arch, 'fogcast-tenfoot-linux-' + suffix),
        ('fes-kit-bundle', 'amd64', 'fes-kit-bundle-linux-amd64'),
    ):
        target_env = dict(env, CGO_ENABLED='0', GOOS='linux', GOARCH=architecture)
        target_env.pop('GOARM', None)
        target_env.pop('GOARM64', None)
        if architecture == 'arm':
            target_env['GOARM'] = '7'
        elif architecture == 'arm64':
            target_env['GOARM64'] = 'v8.0'
        run(['go', 'build', '-buildvcs=false', '-trimpath', '-ldflags', flags,
             '-o', destination / filename, './cmd/' + command], cwd=fogcast,
            env=target_env)
    record_revision(destination, revision, env)
    goroot = Path(run(['go', 'env', 'GOROOT'], cwd=fogcast, env=env))
    return {'version': run(['go', 'version'], cwd=fogcast, env=env),
            'go_sha256': sha(goroot / 'bin/go'),
            'compile_sha256': sha(goroot / 'pkg/tool/linux_amd64/compile'),
            'flags': ['-buildvcs=false', '-trimpath', '-ldflags', flags],
            'target': ('linux/arm GOARM=7' if target_arch == 'arm' else 'linux/arm64 GOARM64=v8.0') +
                      ' CGO_ENABLED=0', 'helper': 'linux/amd64 CGO_ENABLED=0'}


def de25_managed_sdk(root, directory):
    """Authenticate a reusable managed SDK against its actual Git producer."""
    present = {name for name in ('base.json', 'factory.json', 'image.json')
               if (directory / name).exists() or (directory / name).is_symlink()}
    if present not in ({'base.json'}, {'factory.json'}):
        raise ValueError('DE25 managed SDK has ambiguous image receipts')
    receipt = directory / next(iter(present))
    if receipt.is_symlink() or not receipt.is_file():
        raise ValueError('DE25 managed SDK requires a regular managed receipt')
    record = json.loads(receipt.read_text())
    producer = record.get('fes_revision', '')
    if not re.fullmatch('[0-9a-f]{40}', producer):
        raise ValueError('DE25 managed SDK producer is invalid')
    try:
        actual = run(['git', '-C', root, 'rev-parse', '--verify', '--end-of-options', producer + '^{commit}'])
    except subprocess.CalledProcessError as error:
        raise ValueError('DE25 managed SDK producer commit is unavailable') from error
    if actual != producer:
        raise ValueError('DE25 managed SDK producer commit differs')
    managed = load(Path(root) / 'image/de25-nano/managed_base.py', 'kit_de25_managed_image')
    if receipt.name == 'factory.json':
        sys.path.insert(0, str(Path(root) / 'image/de25-nano'))
        managed = load(Path(root) / 'image/de25-nano/managed_factory.py', 'kit_de25_factory_image')
        # A private source clone may share imported current-policy modules with
        # its caller. Require identical complete recipe inputs before using them.
        if managed.recipe_key(root) != managed.recipe_key(managed.ROOT):
            raise ValueError('DE25 factory SDK verifier differs from selected source')
    with tempfile.TemporaryDirectory(prefix='fes-de25-sdk-source-') as temporary:
        source, archive = Path(temporary) / 'producer', Path(temporary) / 'source.tar'
        source.mkdir()
        # Read trusted repository objects as data; never execute old source.
        run(['git', '-C', root, 'archive', '--format=tar', '--output', archive,
             producer, 'image', 'scripts'])
        run(['tar', '-xf', archive, '-C', source, '--no-same-owner'])
        record = managed.verify_receipt(directory, producer_root=source)
    return receipt, record


def de25_sdk(root, directory):
    """Select authenticated headless or managed AArch64 SDK artifacts."""
    directory = Path(directory)
    present = {name for name in ('base.json', 'factory.json', 'image.json')
               if (directory / name).exists() or (directory / name).is_symlink()}
    if len(present) != 1:
        raise ValueError('DE25 SDK directory has missing or ambiguous image receipts')
    managed = 'image.json' not in present
    if managed:
        receipt, record = de25_managed_sdk(root, directory)
        profile = 'managed-base' if receipt.name == 'base.json' else 'managed-factory'
        key = ('managed-' if profile == 'managed-base' else 'factory-') + record['recipe_sha256']
        required = {'BR2_TOOLCHAIN_EXTERNAL_CUSTOM_GLIBC=y', 'BR2_TOOLCHAIN_EXTERNAL_CXX=y'}
    else:
        profile = 'headless'
        lane = load(Path(root) / 'image/de25-nano/build.py', 'kit_de25_image')
        receipt = directory / 'image.json'
        if receipt.is_symlink() or not receipt.is_file() or receipt.stat().st_size > 1024 * 1024:
            raise ValueError('DE25 SDK requires a regular bounded image receipt')
        record = json.loads(receipt.read_text())
        if (record.get('format') != 1 or record.get('board') != 'de25-nano' or
                record.get('architecture') != 'aarch64' or
                not re.fullmatch('[0-9a-f]{64}', record.get('recipe_sha256', '')) or
                record.get('rootfs_key') != lane.rootfs_key(root) or
                not re.fullmatch('[0-9a-f]{40}', record.get('fes_revision', '')) or
                not re.fullmatch('sha256:[0-9a-f]{64}', record.get('builder_image', ''))):
            raise ValueError('DE25 SDK receipt differs from the selected image recipe')
        # The SDK's compiler, libraries and container policy must still match
        # the consumer. Authenticate the broader image recipe against its real
        # Git producer: later factory-only edits must not relabel that SDK or
        # require rebuilding the identical compiler. Never execute old source.
        producer = record['fes_revision']
        try:
            actual = run(['git', '-C', root, 'rev-parse', '--verify', '--end-of-options', producer + '^{commit}'])
        except subprocess.CalledProcessError as error:
            raise ValueError('DE25 SDK receipt differs: producer commit is unavailable') from error
        if actual != producer:
            raise ValueError('DE25 SDK receipt differs: producer commit is invalid')
        with tempfile.TemporaryDirectory(prefix='fes-de25-headless-sdk-source-') as temporary:
            source, archive = Path(temporary) / 'producer', Path(temporary) / 'source.tar'
            source.mkdir()
            run(['git', '-C', root, 'archive', '--format=tar', '--output', archive, producer, 'image'])
            run(['tar', '-xf', archive, '-C', source, '--no-same-owner'])
            if (record['recipe_sha256'] != lane.recipe_key(source) or
                    record['rootfs_key'] != lane.rootfs_key(source)):
                raise ValueError('DE25 SDK receipt differs from its recorded image producer')
        key = record['rootfs_key']
        required = {'BR2_TOOLCHAIN_BUILDROOT_GLIBC=y', 'BR2_TOOLCHAIN_BUILDROOT_CXX=y'}
    for name in ('aarch64-sdk.tar.gz', 'buildroot.config'):
        path = directory / name
        expected = record.get('files', {}).get(name, '')
        if (path.is_symlink() or not path.is_file() or not re.fullmatch('[0-9a-f]{64}', expected)
                or sha(path) != expected):
            raise ValueError('DE25 SDK input differs from its receipt: ' + name)
    options = set((directory / 'buildroot.config').read_text().splitlines())
    if not {'BR2_aarch64=y', 'BR2_cortex_a53=y', *required} <= options or 'BR2_arm=y' in options:
        raise ValueError('DE25 SDK configuration is not the selected AArch64 C++ target')
    # Validate before extraction into the private container workspace. A link
    # cannot escape the single SDK root, and special device entries are invalid.
    with tarfile.open(directory / 'aarch64-sdk.tar.gz') as archive:
        members = archive.getmembers()
        roots = {p.name.split('/', 1)[0] for p in members}
        if len(roots) != 1 or not members:
            raise ValueError('DE25 SDK must have one archive root')
        archive_root = next(iter(roots))
        for member in members:
            if (member.name.startswith('/') or '..' in Path(member.name).parts or
                    not (member.isdir() or member.isfile() or member.issym() or member.islnk())):
                raise ValueError('unsafe DE25 SDK archive member')
            if member.issym() or member.islnk():
                target = posixpath.normpath(posixpath.join(posixpath.dirname(member.name), member.linkname)
                                           if member.issym() else member.linkname)
                if member.linkname.startswith('/') or not (target == archive_root or target.startswith(archive_root + '/')):
                    raise ValueError('unsafe DE25 SDK archive link')
        if archive_root + '/bin/aarch64-buildroot-linux-gnu-g++' not in {p.name for p in members}:
            raise ValueError('DE25 SDK lacks its AArch64 C++ compiler')
    return {'key': key, 'archive_sha256': record['files']['aarch64-sdk.tar.gz'],
            'image_receipt_sha256': sha(receipt), 'producer_revision': record['fes_revision'],
            'builder_image': record['builder_image'], 'profile': profile, 'archive_root': archive_root,
            **({'base_rootfs_sha256': record['files']['rootfs.ext4'],
                'kernel_image_sha256': record['files']['kernel/Image']} if managed else {})}


def pinned_kernel(tree):
    """The kernel source pin, bound to the kernel the boot media install."""
    lock = tomllib.loads((tree / 'image/build/target-image.sources.lock.toml').read_text())
    kernel = lock['kernel']
    if not re.fullmatch('[0-9a-f]{40}', kernel['commit']) or not re.fullmatch('[0-9A-Za-z.+-]+', kernel['release']):
        raise ValueError('invalid pinned kernel in source lock')
    # A base image carries no kernel. Every card boots the boot-media kernel and
    # appliance releases must keep it, so the module can only target that kernel.
    # The source lock pairs the kernel source with that upstream image.
    boot = tomllib.loads((tree / 'boot-media.lock.toml').read_text())['kernel']['sha256']
    if not re.fullmatch('[0-9a-f]{64}', boot) or lock['image_creator']['kernel_sha256'] != boot:
        raise ValueError('pinned kernel source is not paired with the boot-media kernel')
    return {'kernel_commit': kernel['commit'], 'kernel_release': kernel['release'], 'kernel_sha256': boot}


def prepare_kernel_module(root, snapshot, env):
    """Stage the pinned kernel tree for the container's fes-window build."""
    image = snapshot / 'image'
    kernel = pinned_kernel(snapshot)
    commit = kernel['kernel_commit']
    # kit-sdk publishes the SDK to the shared cache, but fetches source into the
    # worktree cache. Prefer a shared kernel repo when present; otherwise use
    # the worktree repo. Both paths are checked against the source lock below.
    shared = env.get('FES_TARGET_IMAGE_SHARED_CACHE')
    local_bare = Path(root) / 'image/build/cache/target-image/linux-kernel.git'
    shared_bare = Path(shared) / 'linux-kernel.git' if shared else None
    bare = shared_bare if shared_bare and shared_bare.exists() else local_bare
    # The provenance verify-target-image-source-cache.sh requires: the fetch pin
    # names the locked commit, and that commit object is present.
    pinned = subprocess.run(['git', '--git-dir', str(bare), 'rev-parse', '--verify', '--quiet',
                             'refs/target-image/pinned'], capture_output=True, text=True, env=env,
                            check=False).stdout.strip()
    if pinned != commit:
        raise ValueError(f'{bare} pin is {pinned or "missing"}, expected {commit}; '
                         'point refs/target-image/pinned at it, as fetch-target-image-sources.sh does')
    present = subprocess.run(['git', '--git-dir', str(bare), 'cat-file', '-e', commit + '^{commit}'],
                             capture_output=True, env=env, check=False)
    if present.returncode != 0:
        raise ValueError(f'pinned kernel commit {commit} missing from {bare}; fetch it into that bare repository')
    source = image / 'build/software/kernel-source'
    source.mkdir(parents=True)
    archive = subprocess.Popen(['git', '--git-dir', str(bare), 'archive', commit],
                               stdout=subprocess.PIPE, env=env)
    extract = subprocess.run(['tar', '-x', '-C', str(source)], stdin=archive.stdout, env=env, check=False)
    archive.stdout.close()
    if archive.wait() != 0 or extract.returncode != 0:
        raise ValueError('could not extract the pinned kernel source')
    return kernel


def prepare_de25_coherent_module(root, snapshot, cache, env):
    """Stage the DE25 managed kernel source/config/symvers for fes_de25_coherent.ko."""
    kdir = Path(cache) / 'kernel'
    meta_path = kdir / 'kernel-build.json'
    kconfig = kdir / 'kernel.config'
    symvers = kdir / 'vmlinux.symvers'
    if not (meta_path.is_file() and kconfig.is_file() and symvers.is_file()):
        return None
    meta = json.loads(meta_path.read_text())
    revision = meta.get('kernel', {}).get('revision', '')
    release = meta.get('release', '')
    if not re.fullmatch('[0-9a-f]{40}', revision) or not re.fullmatch('[0-9A-Za-z.+-]+', release):
        raise ValueError('invalid DE25 kernel metadata in kernel-build.json')
    shared = env.get('FES_DE25_KERNEL_GIT_CACHE', '/data/fes-out/cache/de25-linux-kernel.git')
    bare = Path(shared)
    if not bare.exists():
        raise ValueError('DE25 kernel git cache missing: ' + str(bare))
    source = snapshot / 'image/build/software/de25-kernel-source'
    source.mkdir(parents=True, exist_ok=True)
    archive = snapshot / 'image/build/software/de25-kernel.tar'
    run(['git', '-C', bare, 'archive', '--format=tar', '--output', archive, revision], env=env)
    run(['tar', '-xf', archive, '-C', source, '--no-same-owner'], env=env)
    archive.unlink()
    patch = snapshot / 'image/kernel/de25-platform/permanent-suppliers.patch'
    if patch.is_file():
        run(['patch', '--batch', '--forward', '--fuzz=0', '-p1', '-d', source, '-i', patch], env=env)
    meta_out = snapshot / 'image/build/software/de25-kernel-meta'
    meta_out.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(kconfig, meta_out / 'kernel.config')
    shutil.copyfile(symvers, meta_out / 'vmlinux.symvers')
    return {'kernel_revision': revision, 'kernel_release': release,
            'kernel_config_sha256': sha(kconfig), 'vmlinux_symvers_sha256': sha(symvers)}


def runtime_script(revision, driver, board='de10-nano', sdk_sha=None, *, base_factory=True,
                   de25_static_expansion=False, coherent_driver=None):
    # Interpolated values are validated identities; all paths are fixed inside
    # the private snapshot. The selected board never comes from the environment.
    variables = runtime_make_variables(board, de25_static_expansion)
    if not re.fullmatch('[0-9a-f]{40}', revision):
        raise ValueError('invalid runtime revision')
    if board == 'de10-nano':
        if not driver or not re.fullmatch('[0-9A-Za-z.+-]+', driver['kernel_release']):
            raise ValueError('invalid pinned kernel release')
        setup = '''python3 /work/scripts/toolchain_cache.py extract /work/build/software/sdk
prefix=/work/build/software/sdk/host/bin/arm-buildroot-linux-gnueabihf
# fes-window builds before SDK relocation; see build-fes-window.sh.
/work/scripts/build-fes-window.sh /work/build/software/kernel-source /work/build/software/fes-window-build \\
 /work/build/software/fes-window "$prefix-" /work/build/software/sdk/host ''' + driver['kernel_release'] + '\n'
        board_identity = ''
    elif board == 'de25-nano':
        if driver is not None or not isinstance(sdk_sha, str) or not re.fullmatch('[0-9a-f]{64}', sdk_sha):
            raise ValueError('DE25 requires its verified SDK and no window driver')
        setup = '''mkdir -p /work/build/software/sdk/host
printf '%s  %s\\n' ''' + sdk_sha + ''' /work/build/software/aarch64-sdk.tar.gz | sha256sum -c -
tar -xzf /work/build/software/aarch64-sdk.tar.gz --strip-components=1 -C /work/build/software/sdk/host
prefix=/work/build/software/sdk/host/bin/aarch64-buildroot-linux-gnu
'''
        if coherent_driver is not None:
            rel = coherent_driver.get('kernel_release', '')
            if not re.fullmatch('[0-9A-Za-z.+-]+', rel):
                raise ValueError('invalid DE25 coherent driver kernel release')
            setup += (
                '# fes_de25_coherent.ko builds before SDK relocation; see build-fes-de25-coherent.sh.\n'
                '/work/scripts/build-fes-de25-coherent.sh /work/build/software/de25-kernel-source '
                '/work/build/software/de25-kernel-meta/kernel.config '
                '/work/build/software/de25-kernel-meta/vmlinux.symvers '
                '/work/build/software/fes-de25-coherent-build '
                '/work/build/software/fes-de25-coherent "$prefix-" /work/build/software/sdk/host ' + rel + '\n'
            )
        board_identity = "debugfs -R 'dump /etc/fes-board /work/build/software/base/etc/fes-board' /work/build/software/base.img\n"
    else:
        raise ValueError('unsupported software board')
    capture_reader = '''"$prefix-gcc" -std=c11 -O2 -Wall -Wextra -Werror -pthread -static -s \\
 /work/build/software/capture/scripts/pc386_native_capture_reader.c \\
 -o /work/build/software/pc386-native-capture-reader
'''
    return '''set -eu
export SOURCE_DATE_EPOCH=1751459412
''' + setup + '''/work/build/software/sdk/host/relocate-sdk.sh
''' + ('test "$("$prefix-g++" -dumpmachine)" = aarch64-buildroot-linux-gnu\n' if board == 'de25-nano' else '') + '''make -C /work/build/software/runtime -j2 all \\
 CXX="$prefix-g++" AR="$prefix-ar" NM="$prefix-nm" CXXFILT="$prefix-c++filt" \\
 MISTER_RUNTIME_VERSION=git-''' + revision + ' ' + ' '.join(f'{k}={v}' for k, v in variables.items()) + '''
"$prefix-strip" --strip-unneeded /work/build/software/runtime/build/mister-runtime
''' + capture_reader + '''mkdir -p /work/build/software/base/etc /work/build/software/base/usr/share/fes /work/build/software/base/usr
# Only base ABI and immutable factory trees are required. Avoid device inodes.
debugfs -R 'rdump /lib /work/build/software/base' /work/build/software/base.img
debugfs -R 'rdump /usr/lib /work/build/software/base/usr' /work/build/software/base.img
debugfs -R 'rdump /etc/fes /work/build/software/base/etc' /work/build/software/base.img
''' + ("debugfs -R 'rdump /usr/share/fes/software /work/build/software/base/usr/share/fes' /work/build/software/base.img\n"
       if base_factory else '') + board_identity


def build_runtime(snapshot, cache, revision, env, driver, board='de10-nano', *,
                  runtime_source=None, base_factory=True,
                  de25_static_expansion=False, coherent_driver=None):
    variables = runtime_make_variables(board, de25_static_expansion)
    image = snapshot / 'image'
    work = image / 'build/software'
    work.mkdir(parents=True, exist_ok=True)
    source = Path(runtime_source) if runtime_source is not None else snapshot / 'sources/libmister-runtime'
    shutil.copytree(source, work / 'runtime')
    # Reuse only the authenticated archive, never a shared relocated SDK.
    if board == 'de25-nano':
        from kit_sdk import ensure_de25
        cached = ensure_de25(snapshot, cache)
        selected = cached['source']
        sdk_key, sdk_sha = selected['key'], selected['archive_sha256']
        local = work / 'aarch64-sdk.tar.gz'
        sdk = load(image / 'scripts/toolchain_cache.py', 'kit_de25_sdk_cache')
        if sdk.copy_archive(Path(cached['directory']), cached['key'], local) != sdk_sha or sha(local) != sdk_sha:
            raise ValueError('DE25 SDK changed while copying')
    else:
        selected = None
        sdk = load(image / 'scripts/toolchain_cache.py', 'kit_sdk')
        sdk_key = sdk.key(image)
        sdk_sha = sdk.validated_sha(cache, sdk_key)
        if sdk_sha is None:
            raise ValueError('compatible cached SDK missing or corrupt; run make kit-sdk')
        local = image / 'build/cache/target-image/toolchains' / sdk_key
        local.mkdir(parents=True)
        shutil.copyfile(cache / 'host.tar', local / 'host.tar')
        shutil.copyfile(cache / 'receipt.json', local / 'receipt.json')
        if sdk.validated_sha(local, sdk_key) != sdk_sha:
            raise ValueError('cached SDK changed while copying')
    # Preserve the helper's include path to the authoritative driver ABI
    # inside the container's private view of this committed snapshot.
    capture = work / 'capture'
    for path in ('scripts/pc386_native_capture_reader.c', 'image/kernel/fes-window/fes_window.h'):
        target = capture / path
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(snapshot / path, target)
    # DE25 consumes the SDK producer's immutable environment, as its managed
    # factory does. A newer userspace Dockerfile must not select a different
    # builder and then reject the otherwise authenticated SDK.
    container_env = dict(env)
    container_env.pop('FES_TARGET_IMAGE_SHARED_CACHE', None)
    container_env.pop('ENABLE_DE25_STATIC', None)
    container_env['TARGET_IMAGE_CONTAINER_RUNTIME'] = env.get('CONTAINER_RUNTIME', 'docker')
    container_env['TARGET_IMAGE_OUTPUT_VOLUME'] = 'fes-kit-software-' + snapshot.parent.name
    lock = tomllib.loads((image / 'build/target-image.sources.lock.toml').read_text())
    context = hashlib.sha256(''.join(sha(image / name) + '\n' for name in (
        'containers/target-image/Dockerfile', 'containers/target-image/create-builder-user.sh',
        'build/target-image-container-packages.sha256', 'build/target-image.sources.lock.toml')).encode()).hexdigest()
    tag = 'fogcast-target-image-build:' + lock['container']['digest'][7:19] + '-' + context[:12] + '-' + str(os.getuid()) + '-' + str(os.getgid())
    builder_id = (de25_builder.resolve(container_env['TARGET_IMAGE_CONTAINER_RUNTIME'],
                                      selected['builder_image'], root=snapshot, env=container_env)
                  if selected else run([container_env['TARGET_IMAGE_CONTAINER_RUNTIME'],
                                        'image', 'inspect', tag, '--format', '{{.Id}}'],
                                       env=container_env))
    if not re.fullmatch('sha256:[0-9a-f]{64}', builder_id):
        raise ValueError('invalid pinned builder identity')
    existing = subprocess.run([container_env['TARGET_IMAGE_CONTAINER_RUNTIME'], 'volume', 'inspect',
                               container_env['TARGET_IMAGE_OUTPUT_VOLUME']],
                              stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)
    if existing.returncode == 0:
        raise ValueError('private build volume already exists; refusing to claim it')
    try:
        if selected:
            run(de25_builder.workspace_command(container_env['TARGET_IMAGE_CONTAINER_RUNTIME'],
                                               builder_id, container_env['TARGET_IMAGE_OUTPUT_VOLUME']),
                env=container_env)
        script = runtime_script(revision, driver, board, sdk_sha, base_factory=base_factory,
                                de25_static_expansion=de25_static_expansion,
                                coherent_driver=coherent_driver)
        if selected:
            # Mount only this invocation's initialized private workspace.
            run([container_env['TARGET_IMAGE_CONTAINER_RUNTIME'], 'run', '--rm',
                 '--platform', 'linux/amd64', '--network', 'none',
                 '--user', f'{os.getuid()}:{os.getgid()}', '--ulimit', 'core=0:0',
                 '--ulimit', 'nofile=65536:65536',
                 '--volume', str(image) + ':/work',
                 '--mount', 'type=volume,src=' + container_env['TARGET_IMAGE_OUTPUT_VOLUME'] +
                 ',dst=/target-image-output,volume-nocopy',
                 '--workdir', '/work', '--env', 'LC_ALL=C', '--env', 'TZ=UTC',
                 builder_id, 'sh', '-c', script], env=container_env)
        else:
            # DE10 retains the wrapper's base/package/UID provenance checks.
            run([image / 'scripts/target-image-container.sh', 'run', 'sh', '-c', script],
                env=container_env)
    finally:
        subprocess.run([container_env['TARGET_IMAGE_CONTAINER_RUNTIME'], 'volume', 'rm',
                        container_env['TARGET_IMAGE_OUTPUT_VOLUME']],
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)
    return {'key': sdk_key, 'archive_sha256': sdk_sha,
            'container_id': selected['builder_image'] if selected else builder_id,
            'runtime_make_variables': variables,
            **({'de25_image_sdk': selected, 'container_execution_reference': builder_id,
                'sdk_archive_cache': {'key': cached['key'], 'archive_sha256': sdk_sha}}
               if selected else {'container_base': lock['container'],
                                  'container_context_sha256': context})}


def package(image, payload, output, version, fogcast, revision, env):
    return json.loads(run(['python3', image / 'scripts/kit-software.py',
                          '--base-root', image / 'build/software/base', '--payload', payload,
                          '--output', output, '--version', version, '--fogcast', fogcast,
                          '--runtime-revision', revision], env=env))


def publish_directory(candidate, output):
    # Linux RENAME_NOREPLACE also refuses an empty directory won by another
    # writer, unlike os.rename. Never overwrite any existing release.
    libc = ctypes.CDLL(None, use_errno=True)
    rename = libc.renameat2
    rename.argtypes = [ctypes.c_int, ctypes.c_char_p, ctypes.c_int, ctypes.c_char_p, ctypes.c_uint]
    rename.restype = ctypes.c_int
    if rename(-100, os.fsencode(candidate), -100, os.fsencode(output), 1):
        code = ctypes.get_errno()
        raise OSError(code, os.strerror(code), str(output))
    fd = os.open(output.parent, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def publish(root, base, base_sha, version, output, *, board='de10-nano', de25_image=None,
            de25_static_expansion=False, de25_go_runtime=False):
    if de25_go_runtime and (board != 'de25-nano' or de25_static_expansion):
        raise ValueError('shared Go presenter requires the DE25 full-programming kit profile')
    workflow_sha = sha(Path(__file__))
    if board not in TARGETS or (board == 'de25-nano') != (de25_image is not None):
        raise ValueError('DE25 software requires --board de25-nano and --de25-image together')
    variables = runtime_make_variables(board, de25_static_expansion)
    if platform.system() != 'Linux' or platform.machine() not in ('x86_64', 'amd64'):
        raise ValueError('kit software builder requires Linux amd64')
    root, base, output = Path(root).resolve(), Path(base).resolve(), Path(output).absolute()
    if not re.fullmatch('[A-Za-z0-9][A-Za-z0-9._+-]{0,127}', version):
        raise ValueError('version must be a simple release identifier, maximum 128 characters')
    if not base.is_file():
        raise ValueError('base image must be a regular file')
    if not re.fullmatch('[0-9a-f]{64}', base_sha) or sha(base) != base_sha:
        raise ValueError('base image does not match reviewed SHA-256')
    if output.exists() or output.is_symlink():
        raise ValueError('output already exists; use a new release directory')
    if output == base or base in output.parents:
        raise ValueError('output overlaps base input')
    env = software_environment()
    revision = run(['git', '-C', root, 'rev-parse', 'HEAD'], env=env)
    source_paths = ['sources/FogCast', 'sources/libmister-runtime', 'image']
    if de25_go_runtime:
        source_paths.extend(['platform/linux/de25', 'platform/de25runtime', 'sources/FogCast/appliance', 'sources/misteross/expansion'])
    if run(['git', '-C', root, 'status', '--porcelain', '--untracked-files=all', '--',
            *source_paths], env=env):
        raise ValueError('selected software/image sources have uncommitted changes; commit them first')
    if board == 'de25-nano':
        cache = Path(de25_image).resolve(strict=True)
        de25_sdk(root, cache)
    else:
        sdk = load(root / 'image/scripts/toolchain_cache.py', 'kit_sdk_selection')
        cache = sdk.cache_dir(root / 'image')
        if sdk.validated_sha(cache, sdk.key(root / 'image')) is None:
            raise ValueError('compatible cached SDK missing or corrupt; run make kit-sdk')
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='fes-kit-software-') as scratch, \
         tempfile.TemporaryDirectory(prefix='.kit-software-', dir=output.parent) as publication:
        snapshot = Path(scratch) / 'source'
        run(['git', 'clone', '--quiet', '--shared', '--no-checkout', root, snapshot], env=env)
        run(['git', '-C', snapshot, 'checkout', '--quiet', '--detach', revision], env=env)
        image = snapshot / 'image'
        # Private copy prevents a concurrent source image change during extract.
        (image / 'build/software').mkdir(parents=True)
        shutil.copyfile(base, image / 'build/software/base.img')
        if sha(image / 'build/software/base.img') != base_sha:
            raise ValueError('base image changed while copying')
        go_version = build_go(snapshot, version, revision, env, board)
        driver = prepare_kernel_module(root, snapshot, env) if board == 'de10-nano' else None
        coherent_driver = (prepare_de25_coherent_module(root, snapshot, cache, env)
                           if board == 'de25-nano' else None)
        toolchain = build_runtime(snapshot, cache, revision, env, driver, board,
                                  de25_static_expansion=de25_static_expansion,
                                  coherent_driver=coherent_driver)
        fogcast = snapshot / 'sources/FogCast'
        payload = Path(scratch) / 'payload'
        (payload / 'bin').mkdir(parents=True)
        for name in ('mister-agent', 'fogcast-kit', 'fogcast-tenfoot'):
            shutil.copyfile(fogcast / ('bin/' + name + '-linux-' + TARGETS[board][0]), payload / 'bin' / name)
        if de25_go_runtime:
            # Qualification is an explicit choice on the immutable bundle.
            # Build from the same detached checkout as the host and launcher.
            target_env = dict(env, CGO_ENABLED='0', GOOS='linux', GOARCH='arm64', GOARM64='v8.0')
            run(['go', 'build', '-buildvcs=false', '-trimpath',
                 '-ldflags', '-s -w -X main.managedGoRuntime=1',
                 '-o', payload / 'bin/mister-runtime', './cmd/mister-runtime-de25'],
                cwd=snapshot / 'platform/linux/de25', env=target_env)
        if de25_go_runtime:
            # Qualification is an explicit choice on the immutable bundle.
            # Build from the same detached checkout as the host and launcher.
            target_env = dict(env, CGO_ENABLED='0', GOOS='linux', GOARCH='arm64', GOARM64='v8.0')
            run(['go', 'build', '-buildvcs=false', '-trimpath',
                 '-ldflags', '-s -w -X main.managedGoRuntime=1',
                 '-o', payload / 'bin/mister-runtime', './cmd/mister-runtime-de25'],
                cwd=snapshot / 'platform/linux/de25', env=target_env)
            # The sealed menu selection and the runtime use the same three
            # contracts checked by runtimeadmission.CheckDE25MenuContract.
            menu_interfaces = payload.parent / 'menu.interfaces'
            menu_interfaces.write_bytes((snapshot / 'platform/linux/de25/de25engine/menu.interfaces').read_bytes().replace(b'\n', b'\0') + b'\0')
            run(['aarch64-linux-gnu-objcopy', '--add-section',
                 '.fes_menu_interfaces=' + str(menu_interfaces), payload / 'bin/mister-runtime'], env=env)
        else:
            shutil.copyfile(image / 'build/software/runtime/build/mister-runtime', payload / 'bin/mister-runtime')
        shutil.copyfile(image / 'build/software/pc386-native-capture-reader',
                        payload / 'bin/pc386-native-capture-reader')
        shutil.copytree(image / 'buildroot/board/fogcast-target/native-rootfs-overlay/usr/share/fogcast',
                        payload / 'share/fogcast')
        (payload / 'share/licenses').mkdir()
        shutil.copyfile(fogcast / 'licenses/kit-software-notices.txt', payload / 'share/licenses/THIRD_PARTY_NOTICES.txt')
        shutil.copytree(fogcast / 'licenses/spdx', payload / 'share/licenses/spdx')
        # Bundled firmware ships as separate objects beside the cores; the
        # kit's /usr/share/fogcast/firmware is the host's bundled_dir.
        firmware = [{'id': m['id'], 'sha256': m['sha256'], 'size': m['size']} for m in
                    bundled_firmware.stage(payload / 'share/fogcast/firmware', shared_cache_root() / 'firmware')]
        if coherent_driver is not None:
            coh = payload / 'share/fes-de25-coherent'
            shutil.copytree(image / 'build/software/fes-de25-coherent', coh)
            coherent_driver['version'] = (coh / 'version').read_text().strip()
            if not re.fullmatch('[0-9a-f]{16}', coherent_driver['version']) or sorted(p.name for p in coh.iterdir()) != ['fes_de25_coherent.ko', 'version']:
                raise ValueError('fes_de25_coherent build produced an unexpected driver')
            for path in coh.iterdir():
                path.chmod(0o444)
            coherent_driver['sha256'] = sha(coh / 'fes_de25_coherent.ko')
        if driver is not None:
            # DE10 loads its release's driver; DE25 uses the built-in owner.
            window = payload / 'share/fes-window'
            shutil.copytree(image / 'build/software/fes-window', window)
            driver['version'] = (window / 'version').read_text().strip()
            if not re.fullmatch('[0-9a-f]{16}', driver['version']) or sorted(p.name for p in window.iterdir()) != ['fes_window.ko', 'version']:
                raise ValueError('fes-window build produced an unexpected driver')
            for path in window.iterdir():
                path.chmod(0o444)
            driver['sha256'] = sha(window / 'fes_window.ko')
        for path in (payload / 'bin').iterdir():
            path.chmod(0o555)
        candidate = Path(publication)
        result = package(image, payload, candidate / 'bundle.tar', version, fogcast, revision, env)
        checked = json.loads(run([fogcast / 'bin/fes-kit-bundle-linux-amd64', 'inspect',
                                  '--bundle', candidate / 'bundle.tar'], env=env))
        if checked != result:
            raise ValueError('published bundle inspection differs from pack result')
        if checked['manifest']['board'] != board or checked['manifest']['architecture'] != TARGETS[board][0]:
            raise ValueError('published bundle differs from selected software board')
        factory = json.loads((image / 'build/software/base/usr/share/fes/software/manifest.json').read_text())
        receipt = {'format': 1, 'deployed': False, 'source_commit': revision,
                   'board': board, 'architecture': TARGETS[board][0],
                   'runtime_make_variables': variables,
                   **({'de25_go_runtime': True} if de25_go_runtime else {}),
                   'source_trees': {name: run(['git', '-C', snapshot, 'rev-parse', 'HEAD:' + name], env=env)
                                    for name in source_paths},
                   'base_image_sha256': base_sha, 'base_contract': factory['base_contract'],
                   'base_factory_manifest_sha256': sha(image / 'build/software/base/usr/share/fes/software/manifest.json'),
                   'toolchain': toolchain, 'go_toolchain': go_version,
                   **({'window_driver': driver} if driver is not None else {}),
                   **({'coherent_driver': coherent_driver} if coherent_driver is not None else {}),
                   'bundled_firmware': firmware,
                   'workflow_sha256': workflow_sha, 'bundle': result,
                   'artifacts': {'bundle.tar': {'sha256': sha(candidate / 'bundle.tar'),
                                               'size': (candidate / 'bundle.tar').stat().st_size}}}
        if sha(Path(__file__)) != workflow_sha:
            raise ValueError('workflow recipe changed during build')
        (candidate / 'receipt.json').write_text(json.dumps(receipt, sort_keys=True, indent=2) + '\n')
        for path in candidate.iterdir():
            path.chmod(0o444)
            with path.open('rb') as stream:
                os.fsync(stream.fileno())
        fd = os.open(candidate, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(fd)
        finally:
            os.close(fd)
        publish_directory(candidate, output)
    return receipt


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--base', required=True, type=Path)
    parser.add_argument('--base-sha256', required=True)
    parser.add_argument('--version', required=True)
    parser.add_argument('--output', type=Path)
    parser.add_argument('--board', choices=tuple(TARGETS), default='de10-nano')
    parser.add_argument('--de25-image', type=Path,
                        help='verified DE25 headless-image output containing its AArch64 SDK')
    parser.add_argument('--de25-static-expansion', type=int, choices=(0, 1), default=0,
                        help='build the DE25 static-expansion qualification runtime (default: 0)')
    parser.add_argument('--de25-go-runtime', action='store_true',
                        help='qualify the ADR 0019 Go runtime on DE25 Linux')
    args = parser.parse_args()
    output = args.output or ROOT / 'out/kit-software' / args.version
    receipt = publish(ROOT, args.base, args.base_sha256, args.version, output,
                      board=args.board, de25_image=args.de25_image,
                      de25_static_expansion=bool(args.de25_static_expansion),
                      de25_go_runtime=args.de25_go_runtime)
    print(json.dumps({'output': str(output.absolute()), 'deployed': False, 'bundle': receipt['bundle']['id']}))


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        raise SystemExit('kit-software: ' + str(error))
