#!/usr/bin/env python3
"""Build the FES platform boot selector against the selected FogCast appliance module.

This module is imported as ``platform`` when ``scripts/`` is on ``sys.path``.
Re-export the standard-library ``platform`` API so uuid and other stdlib
importers keep working.
"""
import hashlib
import importlib.util
import os
from pathlib import Path
import re
import subprocess
import tempfile


def _stdlib_platform():
    # ``scripts/`` is first on sys.path when build scripts run directly. Load
    # the stdlib implementation by filename so this module can safely be
    # imported as either ``scripts.platform`` or the top-level ``platform``.
    standard_path = Path(os.__file__).resolve().with_name('platform.py')
    spec = importlib.util.spec_from_file_location('_fes_stdlib_platform', standard_path)
    if spec is None or spec.loader is None:
        raise ImportError(f'cannot load standard-library platform from {standard_path}')
    loaded = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(loaded)
    return loaded


_STDLIB_PLATFORM = _stdlib_platform()


def __getattr__(name):
    return getattr(_STDLIB_PLATFORM, name)


def __dir__():
    return sorted(set(globals()) | set(dir(_STDLIB_PLATFORM)))


__all__ = [name for name in dir(_STDLIB_PLATFORM) if not name.startswith('_')]

try:
    from . import appliance as _appliance
except ImportError:
    _appliance = None


def _appliance_module():
    if _appliance is not None:
        return _appliance
    import appliance
    return appliance


def _digest(path):
    try:
        from .media_inputs import digest
    except ImportError:
        from media_inputs import digest
    return digest(path)

PLATFORM_MODULE = 'github.com/fes-system/fes/platform'
APPLIANCE_MODULE = 'github.com/fes-system/fes/sources/software/appliance'
PACKAGE = './cmd/fes-boot'
BUILD_FLAGS = ('-trimpath', '-buildvcs=false', '-ldflags=-s -w -buildid=')
BUILD_ENV = {
    'CGO_ENABLED': '0',
    'GOARCH': 'arm',
    'GOARM': '7',
    'GOOS': 'linux',
    'GOPROXY': 'off',
    'GOSUMDB': 'off',
    'GOTOOLCHAIN': 'local',
}
RECORD_FIELDS = {
    'appliance_module', 'appliance_module_sha256', 'build_env', 'build_flags',
    'fogcast_revision', 'go_sha256', 'go_version', 'package', 'platform_module', 'platform_sha256',
}
SKIP_TREE_NAMES = frozenset({'go.work', 'go.work.sum'})


def tree_identity(root):
    root = Path(root)
    if not root.is_dir() or root.is_symlink():
        raise ValueError('source tree must be a directory: ' + str(root))
    hasher = hashlib.sha256()
    for path in sorted(root.rglob('*')):
        if path.is_symlink():
            raise ValueError('source tree may not contain symlink: ' + str(path))
        if not path.is_file() or path.name in SKIP_TREE_NAMES:
            continue
        relative = path.relative_to(root).as_posix()
        data = path.read_bytes()
        hasher.update(relative.encode() + b'\0' + len(data).to_bytes(8, 'big') + data)
    return hasher.hexdigest()


def _module_path(go_mod):
    for line in Path(go_mod).read_text().splitlines():
        fields = line.split()
        if len(fields) == 2 and fields[0] == 'module':
            return fields[1]
    return None


def git_revision(repo):
    revision = subprocess.check_output(['git', '-C', str(repo), 'rev-parse', 'HEAD'], text=True).strip()
    if not re.fullmatch('[0-9a-f]{40}', revision):
        raise ValueError('selected FogCast revision is not a full commit')
    return revision


def git_tree_identity(repo, revision, relative):
    listed = subprocess.check_output(
        ['git', '-C', str(repo), 'ls-tree', '-r', '--name-only', revision, '--', relative], text=True
    )
    names = [name for name in listed.splitlines() if name and Path(name).name not in SKIP_TREE_NAMES]
    if not names:
        raise ValueError('bootstrap assembly revision lacks ' + relative + ' source')
    prefix = relative.rstrip('/') + '/'
    hasher = hashlib.sha256()
    for name in sorted(names):
        data = subprocess.check_output(['git', '-C', str(repo), 'show', f'{revision}:{name}'], stderr=subprocess.DEVNULL)
        key = name[len(prefix):] if name.startswith(prefix) else name
        hasher.update(key.encode() + b'\0' + len(data).to_bytes(8, 'big') + data)
    return hasher.hexdigest()


def selected_appliance(fogcast):
    fogcast = Path(fogcast)
    nested = fogcast / 'appliance'
    if (nested / 'go.mod').is_file() and not nested.is_symlink():
        if _module_path(nested / 'go.mod') != APPLIANCE_MODULE:
            raise ValueError('selected FogCast appliance module declares an unsupported module path')
        return fogcast, nested
    go_mod = fogcast / 'go.mod'
    if go_mod.is_file() and _module_path(go_mod) == APPLIANCE_MODULE:
        parent = fogcast.parent
        return parent, fogcast
    raise ValueError('selected FogCast appliance module is missing')


def go_floor(platform_dir):
    for line in (Path(platform_dir) / 'go.mod').read_text().splitlines():
        if line.startswith('go '):
            return line.split()[1]
    raise ValueError('platform go.mod lacks a Go version')


def write_workspace(directory, platform_dir, appliance_dir):
    directory = Path(directory)
    directory.mkdir(parents=True, exist_ok=True)
    platform_dir = Path(platform_dir).resolve()
    appliance_dir = Path(appliance_dir).resolve()
    workspace = directory / 'go.work'
    workspace.write_text(
        f'go {go_floor(platform_dir)}\n\n'
        'use (\n'
        f'\t{platform_dir.as_posix()}\n'
        f'\t{appliance_dir.as_posix()}\n'
        ')\n\n'
        f'replace {APPLIANCE_MODULE} v0.0.0 => {appliance_dir.as_posix()}\n'
    )
    return workspace


def arm_build_environment(architecture='armv7'):
    if architecture not in ('armv7', 'aarch64'):
        raise ValueError('unsupported platform architecture')
    selected = dict(BUILD_ENV)
    if architecture == 'aarch64':
        selected.pop('GOARM')
        selected.update(GOARCH='arm64', GOARM64='v8.0')
    return selected


def arm_probe_environment(env):
    probe = dict(env, GOWORK='off', GOPROXY='off')
    for name in ('GOOS', 'GOARCH', 'GOARM', 'GOARM64'):
        probe.pop(name, None)
    return probe


def platform_build_record(platform_sha256, appliance_module_sha256, fogcast_revision, go_version, go_sha256, *, architecture='armv7'):
    return {
        'appliance_module': APPLIANCE_MODULE,
        'appliance_module_sha256': appliance_module_sha256,
        'build_env': arm_build_environment(architecture),
        'build_flags': list(BUILD_FLAGS),
        'fogcast_revision': fogcast_revision,
        'go_sha256': go_sha256,
        'go_version': go_version,
        'package': PACKAGE,
        'platform_module': PLATFORM_MODULE,
        'platform_sha256': platform_sha256,
    }


def _reject_paths(value):
    if isinstance(value, dict):
        for item in value.values():
            _reject_paths(item)
        return
    if isinstance(value, (list, tuple)):
        for item in value:
            _reject_paths(item)
        return
    if isinstance(value, str) and (value.startswith('/') or '/home/' in value or '\\' in value):
        raise ValueError('platform build record may not contain filesystem paths')


def validate_platform_build(record, *, architecture='armv7'):
    if not isinstance(record, dict) or set(record) != RECORD_FIELDS:
        raise ValueError('platform build record has missing or unknown fields')
    if record['platform_module'] != PLATFORM_MODULE or record['appliance_module'] != APPLIANCE_MODULE:
        raise ValueError('platform build record module path is unsupported')
    if record['package'] != PACKAGE or record['build_flags'] != list(BUILD_FLAGS) or record['build_env'] != arm_build_environment(architecture):
        raise ValueError('platform build flags or environment differ from the locked recipe')
    if not isinstance(record['go_version'], str) or not record['go_version'].startswith('go'):
        raise ValueError('invalid Go toolchain version')
    if not re.fullmatch('[0-9a-f]{40}', record['fogcast_revision']):
        raise ValueError('invalid platform FogCast revision')
    for name in ('appliance_module_sha256', 'go_sha256', 'platform_sha256'):
        if not isinstance(record[name], str) or not re.fullmatch('[0-9a-f]{64}', record[name]):
            raise ValueError('invalid platform digest: ' + name)
    _reject_paths(record)
    return record


def verify_identities(fes_root, fogcast, record, *, architecture='armv7'):
    record = validate_platform_build(record, architecture=architecture)
    platform_dir = Path(fes_root) / 'platform'
    if not (platform_dir / 'go.mod').is_file():
        raise ValueError('FES platform module is missing')
    _, appliance_dir = selected_appliance(fogcast)
    if tree_identity(platform_dir) != record['platform_sha256']:
        raise ValueError('bootstrap platform source identity differs from selected FES platform')
    if tree_identity(appliance_dir) != record['appliance_module_sha256']:
        raise ValueError('bootstrap appliance-module identity differs from selected FogCast module')
    return record


def verify_retained(fes_root, fogcast, record, assembly_revision=None, *, architecture='armv7'):
    record = verify_identities(fes_root, fogcast, record, architecture=architecture)
    fogcast_root, _ = selected_appliance(fogcast)
    if git_revision(fogcast_root) != record['fogcast_revision']:
        raise ValueError('bootstrap FogCast revision differs from selected checkout')
    if assembly_revision is not None:
        if git_tree_identity(fes_root, assembly_revision, 'platform') != record['platform_sha256']:
            raise ValueError('bootstrap assembly revision platform source differs')
    return record


def provision_platform(root, fogcast, env):
    root = Path(root)
    fogcast_root, appliance_dir = selected_appliance(fogcast)
    platform_dir = root / 'platform'
    if not (platform_dir / 'go.mod').is_file() or platform_dir.is_symlink():
        raise ValueError('FES platform module is missing')
    probe_env = dict(env, GOWORK='off')
    with tempfile.TemporaryDirectory(prefix='fes-platform-provision-') as temporary:
        workspace = write_workspace(temporary, platform_dir, appliance_dir)
        goroot = subprocess.check_output(
            ['go', 'env', 'GOROOT'], cwd=platform_dir, env=probe_env, text=True
        ).strip()
        go_bin = Path(goroot) / 'bin' / 'go'
        download_env = dict(env, GOWORK=str(workspace), GOTOOLCHAIN='local')
        if download_env.get('GOPROXY') == 'off':
            download_env.pop('GOPROXY')
        subprocess.run([str(go_bin), 'mod', 'download'], cwd=platform_dir, env=download_env, check=True)
        # platform-test compiles a FogCast fixture (internal/softwareagent) with
        # GOPROXY=off, so FogCast's own modules must be in the cache as well.
        subprocess.run([str(go_bin), 'mod', 'download'], cwd=fogcast_root,
                       env=dict(download_env, GOWORK='off'), check=True)


def test_platform(root, fogcast, env):
    root = Path(root)
    _, appliance_dir = selected_appliance(fogcast)
    platform_dir = root / 'platform'
    if not (platform_dir / 'go.mod').is_file() or platform_dir.is_symlink():
        raise ValueError('FES platform module is missing')
    probe_env = dict(env)
    probe_env.update(GOPROXY='off', GOWORK='off')
    with tempfile.TemporaryDirectory(prefix='fes-platform-test-') as temporary:
        workspace = write_workspace(temporary, platform_dir, appliance_dir)
        goroot = subprocess.check_output(
            ['go', 'env', 'GOROOT'], cwd=platform_dir, env=probe_env, text=True
        ).strip()
        go_bin = Path(goroot) / 'bin' / 'go'
        test_env = dict(probe_env, GOWORK=str(workspace), GOTOOLCHAIN='local', GOSUMDB='off')
        subprocess.run([str(go_bin), 'test', './...'], cwd=platform_dir, env=test_env, check=True)


def build_static_arm(root, fogcast, output, env, *, architecture='armv7'):
    """Compile static ARM fes-boot from FES platform plus the selected appliance module.

    A temporary Go workspace is created only for this invocation. Absolute
    checkout paths stay in that workspace and are not returned in the record.
    """
    selected_env = arm_build_environment(architecture)
    root = Path(root)
    fogcast_root, appliance_dir = selected_appliance(fogcast)
    platform_dir = root / 'platform'
    if not (platform_dir / 'go.mod').is_file() or platform_dir.is_symlink():
        raise ValueError('FES platform module is missing')
    output = Path(output)
    output.parent.mkdir(parents=True, exist_ok=True)
    revision = git_revision(fogcast_root)
    platform_sha = tree_identity(platform_dir)
    appliance_sha = tree_identity(appliance_dir)
    probe_env = arm_probe_environment(env)
    with tempfile.TemporaryDirectory(prefix='fes-platform-work-') as temporary:
        workspace = write_workspace(temporary, platform_dir, appliance_dir)
        goroot = subprocess.check_output(['go', 'env', 'GOROOT'], cwd=platform_dir, env=probe_env, text=True).strip()
        go_bin = Path(goroot) / 'bin' / 'go'
        go_version = subprocess.check_output([str(go_bin), 'env', 'GOVERSION'], cwd=platform_dir, env=probe_env, text=True).strip()
        go_sha = _digest(go_bin)
        build_env = dict(env)
        build_env.pop('GOARM', None)
        build_env.pop('GOARM64', None)
        build_env.update(selected_env)
        build_env['GOWORK'] = str(workspace)
        command = [str(go_bin), 'build', *BUILD_FLAGS, '-o', str(output), PACKAGE]
        subprocess.run(command, cwd=platform_dir, env=build_env, check=True)
        if git_revision(fogcast_root) != revision:
            raise ValueError('selected FogCast revision changed during build')
        if tree_identity(platform_dir) != platform_sha:
            raise ValueError('FES platform source changed during build')
        if tree_identity(appliance_dir) != appliance_sha:
            raise ValueError('FogCast appliance-module source changed during build')
        if subprocess.check_output([str(go_bin), 'env', 'GOVERSION'], cwd=platform_dir, env=build_env, text=True).strip() != go_version:
            raise ValueError('Go toolchain version changed during build')
        if _digest(go_bin) != go_sha:
            raise ValueError('Go toolchain changed during build')
    binary_sha = _appliance_module().validate_static_arm(output, architecture)
    return binary_sha, validate_platform_build(
        platform_build_record(platform_sha, appliance_sha, revision, go_version, go_sha, architecture=architecture),
        architecture=architecture,
    )


def _arm_build(root, fogcast, env, output_name, package, workspace_prefix, architecture='armv7'):
    """Compile one static platform command for an explicit ARM target."""
    if architecture not in ('armv7', 'aarch64'):
        raise ValueError('unsupported platform architecture')
    root, fogcast = Path(root), Path(fogcast)
    _, appliance_dir = selected_appliance(fogcast)
    platform_dir = root / 'platform'
    if not (platform_dir / 'go.mod').is_file() or platform_dir.is_symlink():
        raise ValueError('FES platform module is missing')
    output = fogcast / 'bin' / output_name
    output.parent.mkdir(parents=True, exist_ok=True)
    before = (tree_identity(platform_dir), tree_identity(appliance_dir))
    with tempfile.TemporaryDirectory(prefix=workspace_prefix) as temporary:
        workspace = write_workspace(temporary, platform_dir, appliance_dir)
        probe_env = arm_probe_environment(env)
        goroot = subprocess.check_output(
            ['go', 'env', 'GOROOT'], cwd=platform_dir, env=probe_env, text=True).strip()
        go_bin = Path(goroot) / 'bin' / 'go'
        build_env = dict(env, GOWORK=str(workspace))
        build_env.pop('GOARM', None)
        build_env.pop('GOARM64', None)
        build_env.update(arm_build_environment(architecture))
        subprocess.run(
            [str(go_bin), 'build', *BUILD_FLAGS, '-o', str(output), package],
            cwd=platform_dir, env=build_env, check=True)
    if before != (tree_identity(platform_dir), tree_identity(appliance_dir)):
        output.unlink(missing_ok=True)
        raise ValueError('platform sources changed during build')
    return _appliance_module().validate_static_arm(output, architecture)


def build_bluetooth(root, fogcast, env, architecture='armv7'):
    """Build the base-image Bluetooth controller agent."""
    return _arm_build(root, fogcast, env, 'fes-bluetooth-linux-' + architecture,
                      './cmd/fes-bluetooth', 'fes-bluetooth-', architecture)


def build_kit_software(root, fogcast, env, architecture='armv7'):
    """Build the base-image software supervisor against selected appliance code."""
    digest = _arm_build(root, fogcast, env, 'fes-kit-software-linux-' + architecture,
                        './cmd/fes-kit-software', 'fes-kit-software-', architecture)
    build_bluetooth(root, fogcast, env, architecture)
    return digest


def build_os_select(root, fogcast, env, architecture='aarch64'):
    """Build the DE25 dual-boot OS switcher CLI binary."""
    return _arm_build(root, fogcast, env, 'fes-os-select-linux-' + architecture,
                      './cmd/fes-os-select', 'fes-os-select-', architecture)


def build_flash_setup(root, fogcast, env, architecture='aarch64'):
    """Build the program that prepares a new DE25's boot flash."""
    return _arm_build(root, fogcast, env, 'fes-flash-setup-linux-' + architecture,
                      './cmd/fes-flash-setup', 'fes-flash-setup-', architecture)


def main(argv=None):
    import argparse

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('command', choices=('provision', 'test'))
    parser.add_argument('--fogcast', required=True, type=Path)
    args = parser.parse_args(argv)
    try:
        from .environment import build_environment
    except ImportError:
        from environment import build_environment
    if args.command == 'provision':
        provision_platform(Path(__file__).resolve().parent.parent, args.fogcast, build_environment())
    elif args.command == 'test':
        test_platform(Path(__file__).resolve().parent.parent, args.fogcast, build_environment())


if __name__ == '__main__':
    main()
