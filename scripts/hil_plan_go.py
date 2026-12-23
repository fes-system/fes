"""Go command inventory, import header comparison, and embed tracking for HIL planning."""

import fnmatch
import importlib
import importlib.util
import json
import os
from pathlib import Path
import re
import subprocess
import sys

_HERE = Path(__file__).resolve().parent


def _import_rules():
    if __package__:
        return importlib.import_module(f'{__package__}.hil_plan_rules')
    if str(_HERE) in sys.path:
        return importlib.import_module('hil_plan_rules')
    cache_name = '_hil_plan_sibling_hil_plan_rules'
    cached = sys.modules.get(cache_name)
    if cached is not None and getattr(cached, '__file__', None) == str(_HERE / 'hil_plan_rules.py'):
        return cached
    spec = importlib.util.spec_from_file_location(cache_name, _HERE / 'hil_plan_rules.py')
    module = importlib.util.module_from_spec(spec)
    sys.modules[cache_name] = module
    spec.loader.exec_module(module)
    return module


_rules = _import_rules()
git_commit = _rules.git_commit

GO_INVENTORY = 'config/hil-go-consumers.json'
GO_ROOTS = ('sources/FogCast/', 'sources/misteross/expansion/')
# RetainArchive ships on the FesOS kit path (classified overlay/fesos by
# the path rule). Package-level Linux build consumers are broader than that
# call graph, so import reachability must not also mark it as a Linux kit binary.
EMBEDDED_ONLY_GO_INPUTS = frozenset({'sources/FogCast/corepackage/archive.go'})
# Go 1.26 go/build.fileListForExt, plus Go source.
GO_SOURCE_SUFFIXES = ('.go', '.c', '.cc', '.cpp', '.cxx', '.m', '.h', '.hh',
                      '.hpp', '.hxx', '.f', '.F', '.for', '.f90', '.s', '.S',
                      '.sx', '.swig', '.swigcxx', '.syso')
GO_TARGETS = {'linux-amd64', 'linux-amd64-sdl3', 'linux-arm64', 'linux-arm64-sdl3',
              'linux-armv7', 'darwin-arm64', 'darwin-arm64-cgo', 'darwin-arm64-sdl3'}
GO_ROLES = {'kit', 'kit-and-host', 'host', 'image', 'host-tool', 'builder',
            'standalone', 'simulation'}
REQUIRED_GO_ROLES = {
    'fes-kit-data': 'image', 'fes-update': 'host-tool', 'fes-software': 'host-tool',
    'fes-kit-bundle': 'builder', 'target-image-lock': 'builder',
    'fes-parts': 'standalone',
    'mister-agent': 'kit', 'fogcast-api': 'kit-and-host',
    'fogcast-tenfoot': 'kit-and-host', 'fogcast': 'host',
    'fes-spectrum-disk': 'simulation', 'fes-spectrum-restore': 'simulation',
    'fes-boot': 'image', 'fes-kit-software': 'image', 'fes-bluetooth': 'image',
    'fes-os-select': 'image', 'fes-flash-setup': 'standalone',
}
PLATFORM_GO_COMMANDS = {'fes-boot', 'fes-kit-software', 'fes-bluetooth', 'fes-os-select',
                        'fes-flash-setup'}


def read_go_inventory(repo=None, revision=None):
    """Read the inventory from the requested source, never an unrelated checkout."""
    if repo is None:
        text = (Path(__file__).resolve().parents[1] / GO_INVENTORY).read_text()
    else:
        revision = git_commit(repo, revision)
        result = subprocess.run(['git', '-C', str(repo), 'show', revision + ':' + GO_INVENTORY],
                                text=True, capture_output=True)
        if result.returncode:
            raise ValueError(f'Go command inventory missing at {revision}; cannot classify safely')
        text = result.stdout
    try:
        data = json.loads(text)
        commands = data['commands']
        if data['version'] != 1 or not isinstance(commands, dict):
            raise ValueError('unsupported inventory format')
        for name, expected in REQUIRED_GO_ROLES.items():
            if commands[name]['role'] != expected:
                raise ValueError(f'{name} has wrong role')
        for name, entry in commands.items():
            if not re.fullmatch(r'[a-z0-9-]+', name) or entry['role'] not in GO_ROLES:
                raise ValueError(f'invalid command role: {name}')
            targets = []
            if not isinstance(entry['graphs'], list) or not entry['graphs']:
                raise ValueError(f'missing graphs for {name}')
            for group in entry['graphs']:
                if any(not isinstance(group[key], list) for key in ('targets', 'packages', 'embedded', 'embed_patterns')):
                    raise ValueError(f'invalid graph for {name}')
                targets.extend(group['targets'])
                for package in (*group['packages'], *group['embedded'], *group['embed_patterns']):
                    if not isinstance(package, str) or not any(
                            package == root.rstrip('/') or package.startswith(root)
                            for root in (*GO_ROOTS, 'platform/')) or '..' in Path(package).parts:
                        raise ValueError(f'invalid package path for {name}')
            expected_targets = {'linux-armv7'} if name in PLATFORM_GO_COMMANDS else GO_TARGETS
            if len(targets) != len(expected_targets) or set(targets) != expected_targets:
                raise ValueError(f'incomplete targets for {name}')
    except (KeyError, TypeError, json.JSONDecodeError, ValueError) as error:
        raise ValueError(f'invalid Go command inventory: {error}') from error
    return commands


def go_input(row):
    """Exclude docs/tests, but include source and embedded assets in Go modules."""
    path = row['path']
    source = path.endswith(GO_SOURCE_SUFFIXES) and not path.endswith('_test.go')
    return path.startswith(GO_ROOTS) and (row['class'] != 'none' or source)


def matches_embed(path, group):
    if path in group['embedded']:
        return True
    # A pattern may name a directory, in which case Go embeds its descendants.
    # Conservatively include hidden files and broad wildcard matches; the graph
    # guard resolves the actual head's EmbedFiles before any evidence is accepted.
    parts = path.split('/')
    return any(fnmatch.fnmatchcase('/'.join(parts[:end]), pattern)
               for pattern in group['embed_patterns']
               for end in range(1, len(parts) + 1))


def go_commands(rows, inventories):
    """Identify candidate consumers; import reachability is not byte proof."""
    found = {}
    unknown = []
    for row in rows:
        path = row['path']
        if not path.startswith(GO_ROOTS):
            continue
        fogcast_module = path in ('sources/FogCast/go.mod', 'sources/FogCast/go.sum')
        expansion_module = path in ('sources/misteross/expansion/go.mod',
                                    'sources/misteross/expansion/go.sum')
        appliance_module = path in ('sources/FogCast/appliance/go.mod', 'sources/FogCast/appliance/go.sum')
        matched = False
        for inventory in inventories:
            for command, entry in inventory.items():
                embedded_targets = {target for group in entry['graphs'] if matches_embed(path, group)
                                    for target in group['targets']}
                if not go_input(row) and not embedded_targets:
                    continue
                if fogcast_module:
                    targets = {target for group in entry['graphs']
                               if any(package.startswith('sources/FogCast/') and
                                      not (package == 'sources/FogCast/appliance' or
                                           package.startswith('sources/FogCast/appliance/'))
                                      for package in group['packages']) for target in group['targets']}
                elif expansion_module:
                    targets = {target for group in entry['graphs']
                               if any(package == 'sources/misteross/expansion' or
                                      package.startswith('sources/misteross/expansion/')
                                      for package in group['packages']) for target in group['targets']}
                elif appliance_module:
                    targets = {target for group in entry['graphs']
                               if any(package == 'sources/FogCast/appliance' or
                                      package.startswith('sources/FogCast/appliance/')
                                      for package in group['packages']) for target in group['targets']}
                else:
                    directory = path.rsplit('/', 1)[0]
                    targets = {target for group in entry['graphs']
                               if any(directory == package if path.endswith(GO_SOURCE_SUFFIXES)
                                      else path.startswith(package + '/')
                                      for package in group['packages'])
                               for target in group['targets']}
                targets |= embedded_targets
                if not targets:
                    continue
                matched = True
                item = found.setdefault(command, {'command': command, 'role': entry['role'],
                                                   'paths': set(), 'targets': set(), 'embedded_paths': set()})
                if item['role'] != entry['role']:
                    raise ValueError(f'command role changed across revisions: {command}')
                item['paths'].add(path)
                item['targets'].update(targets)
                if embedded_targets:
                    item['embedded_paths'].add(path)
        if go_input(row) and path.endswith(GO_SOURCE_SUFFIXES) and not matched:
            unknown.append(path)
    return ([{'command': item['command'], 'role': item['role'],
              'paths': sorted(item['paths']), 'targets': sorted(item['targets'])}
             | {'embedded_paths': sorted(item['embedded_paths'])}
             for item in sorted(found.values(), key=lambda x: x['command'])], sorted(unknown))


def go_import_changes(repo, base, head, paths):
    """Compare package/import/build-tag headers at both exact revisions."""
    pairs = []
    for path in paths:
        if not path.endswith('.go'):
            continue
        values = []
        for revision in (base, head):
            result = subprocess.run(['git', '-C', str(repo), 'show', revision + ':' + path],
                                    text=True, capture_output=True)
            values.append(result.stdout if result.returncode == 0 else None)
        pairs.append({'path': path, 'before': values[0], 'after': values[1]})
    if not pairs:
        return []
    env = os.environ.copy()
    env.update(GOENV='off', GOWORK='off', GO111MODULE='off', GOPROXY='off',
               GOTOOLCHAIN='local', GOFLAGS='')
    helper = Path(__file__).resolve().with_name('hil_go_imports.go')
    try:
        result = subprocess.run(['go', 'run', str(helper)], input=json.dumps(pairs),
                                text=True, capture_output=True, env=env, timeout=60, check=True)
        changed = json.loads(result.stdout)
        if not isinstance(changed, list) or any(path not in paths for path in changed):
            raise ValueError('invalid Go import comparison output')
        return changed
    except (OSError, subprocess.SubprocessError, json.JSONDecodeError) as error:
        detail = (getattr(error, 'stderr', '') or '').strip()
        raise ValueError(f'Go import graph comparison failed: {error}' +
                         (f'\n{detail}' if detail else '')) from error


def go_embed_changes(repo, base, head, paths, inventories):
    """Detect additions/removals or stale EmbedFiles at either exact revision."""
    changed = []
    for path in paths:
        memberships = []
        uncertain = False
        for revision, inventory in zip((base, head), inventories):
            exact = {name for name, entry in inventory.items()
                     if any(path in group['embedded'] for group in entry['graphs'])}
            potential = any(matches_embed(path, group) for entry in inventory.values()
                            for group in entry['graphs'])
            exists = subprocess.run(['git', '-C', str(repo), 'cat-file', '-e', revision + ':' + path],
                                    stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0
            # A present new file matching a pattern but omitted from EmbedFiles
            # means the inventory may predate it. Deleted paths need no head entry.
            if potential and exists and not exact:
                uncertain = True
            memberships.append(exact)
        if uncertain or memberships[0] != memberships[1]:
            changed.append(path)
    return changed
