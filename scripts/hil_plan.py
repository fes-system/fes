#!/usr/bin/env python3
"""Classify whether a pull request needs a full image for hardware testing."""

import argparse
import importlib
import importlib.util
import json
from pathlib import Path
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
_scripts = _rules.load_sibling('hil_plan_scripts', __package__)
_go = _rules.load_sibling('hil_plan_go', __package__)
_kit_types = _rules.load_sibling('kit_types', __package__)

RULES = _rules.RULES
SHARED_CONSUMERS = _rules.SHARED_CONSUMERS
RANK = _rules.RANK
SHA40 = _rules.SHA40
glob_matches = _rules.glob_matches
classify_path = _rules.classify_path
full_sha = _rules.full_sha
git_commit = _rules.git_commit

CORE_RULES = _scripts.CORE_RULES
MISTEROSS = _scripts.MISTEROSS
SCRIPTS_DIR = _scripts.SCRIPTS_DIR
script_texts = _scripts.script_texts
ScriptModule = _scripts.ScriptModule
script_modules = _scripts.script_modules
script_reads = _scripts.script_reads
core_consumers = _scripts.core_consumers
expansion_input_consumers = _scripts.expansion_input_consumers
unresolved_row = _scripts.unresolved_row
script_importers = _scripts.script_importers
is_script_module = _scripts.is_script_module
expand = _scripts.expand

GO_INVENTORY = _go.GO_INVENTORY
GO_ROOTS = _go.GO_ROOTS
EMBEDDED_ONLY_GO_INPUTS = _go.EMBEDDED_ONLY_GO_INPUTS
GO_SOURCE_SUFFIXES = _go.GO_SOURCE_SUFFIXES
GO_TARGETS = _go.GO_TARGETS
GO_ROLES = _go.GO_ROLES
REQUIRED_GO_ROLES = _go.REQUIRED_GO_ROLES
PLATFORM_GO_COMMANDS = _go.PLATFORM_GO_COMMANDS
read_go_inventory = _go.read_go_inventory
go_input = _go.go_input
matches_embed = _go.matches_embed
go_commands = _go.go_commands
go_import_changes = _go.go_import_changes
go_embed_changes = _go.go_embed_changes


def plan(paths, texts=None, go_inventories=None, go_graph_changes=None, inventory_errors=None):
    rows = [classify_path(path) for path in paths if path.strip()]
    for row in rows:
        if row['class'] == 'overlay' and row['rule'] in CORE_RULES:
            if texts is None:
                texts = script_texts()
            expand(row, core_consumers(row['path'], texts))
        elif row['path'] == 'sources/misteross/toolchain.lock' and row['class'] == 'overlay':
            if texts is None:
                texts = script_texts()
            expand(row, expansion_input_consumers(row['path'], texts))
        elif row['class'] != 'full' and is_script_module(row['path']):
            # A changed script also changes every producer that imports it.
            if texts is None:
                texts = script_texts()
            expand(row, script_importers(row['path'], texts))
        if row['class'] == 'overlay' and row['rule'] in SHARED_CONSUMERS:
            consumers = (*row.get('consumers', ()), *SHARED_CONSUMERS[row['rule']])
            expand(row, [{'class': 'overlay', 'component': component, 'path': row['path']}
                         for component in consumers])
    possible = [row for row in rows if row['path'].startswith(GO_ROOTS) and
                row['path'] not in EMBEDDED_ONLY_GO_INPUTS]
    commands, unknown = [], []
    if possible:
        inventories = go_inventories if go_inventories is not None else [read_go_inventory()]
        commands, unknown = go_commands(possible, inventories)
        # Embedded files are deployed even when their extension (e.g. README.md)
        # would ordinarily select the documentation-only shortcut.
        for row in possible:
            if row['class'] != 'none':
                continue
            consumers = [command for command in commands
                         if row['path'] in command['embedded_paths'] or
                         (go_input(row) and row['path'].endswith(GO_SOURCE_SUFFIXES) and row['path'] in command['paths'])]
            if any(command['role'] in ('kit', 'kit-and-host') for command in consumers):
                row.update({'class': 'overlay', 'component': 'kit-go+host',
                            'rule': row['rule'] + ' <- Go source or embedded asset'})
            elif any(command['role'] == 'host' for command in consumers):
                row.update({'class': 'overlay', 'component': 'host:fogcast',
                            'rule': row['rule'] + ' <- Go source or embedded asset'})
    worst = max((row['class'] for row in rows), key=lambda item: RANK[item], default='none')
    components = sorted({component for row in rows
                         if row['class'] == 'overlay' and row['component']
                         for component in (row['component'], *row.get('consumers', ()))})
    if worst == 'full':
        decision = 'FULL_IMAGE'
    elif worst == 'overlay':
        decision = 'OVERLAY ' + ' '.join(components)
    else:
        decision = 'NO_DEPLOY_CHANGE'
    result = {'rows': rows, 'class': worst, 'components': components,
              'decision': decision}
    # Each deploying row picks a kit type. DE25 is a de25 path, a de25 core,
    # the DE25 Linux image, or bare-metal FesOS. Anything else is DE10.
    # A row that names both families (shared RTL with DE10 and DE25 consumers)
    # keeps both. kit_targets also lists the historical individual names
    # (A, B, D25) so readers that match those strings still see them.
    def de25_component(component):
        return (component == 'fesos' or component == 'de25-nano-linux'
                or component.startswith('core:de25-'))

    types = set()
    for row in rows:
        if row['class'] == 'none':
            continue
        row_components = [component for component in (row['component'], *row.get('consumers', ()))
                          if component] if row['class'] == 'overlay' else []
        if 'de25' in row['path'].lower():
            types.add('DE25')
            continue
        de25_components = [component for component in row_components if de25_component(component)]
        other = [component for component in row_components if not de25_component(component)]
        if de25_components:
            types.add('DE25')
        if not row_components or other:
            types.add('DE10')
    result['kit_types'] = sorted(types)
    result['kit_targets'] = _kit_types.target_names(types)
    relevant = [row for row in rows if go_input(row) and
                row['path'] not in EMBEDDED_ONLY_GO_INPUTS]
    if relevant or commands or inventory_errors:
        required = [command for command in commands
                    if command['role'] in ('image', 'host-tool', 'builder')]
        advisory = [command for command in commands
                    if command['role'] in ('standalone', 'simulation')]
        # Path-only callers cannot compare source headers. A missing/new Go
        # package or changed import/build constraints needs the CI graph guard.
        unverified = ([row['path'] for row in relevant if row['path'].endswith('.go')] +
                      [path for command in commands if command['role'] not in ('standalone', 'simulation')
                       for path in command['embedded_paths']]
                      if go_graph_changes is None else go_graph_changes)
        unverified = sorted(set(unverified + unknown + (inventory_errors or []) +
                            [row['path'] for row in relevant if row['path'].endswith(('/go.mod', '/go.sum'))]))
        result['command_evidence'] = required
        result['advisory_commands'] = advisory
        result['go_graph_unverified'] = unverified
        if required or unverified:
            result['deployment_class'] = worst
            result['deployment_decision'] = decision
            result['class'] = 'analysis'
            result['decision'] = 'COMMAND_EVIDENCE_REQUIRED'
    return result


def repo_paths(repo, base, head):
    base = git_commit(repo, base)
    head = git_commit(repo, head)
    result = subprocess.run(['git', '-C', str(repo), 'diff', '--name-only',
                             '--no-renames', base, head],
                            text=True, capture_output=True, check=True)
    return result.stdout.splitlines()


def optional_commit(repo, rev):
    """Return a commit SHA, or None when rev does not resolve."""
    result = subprocess.run(['git', '-C', str(repo), 'rev-parse', '--verify', '--quiet',
                             '--end-of-options', rev + '^{commit}'],
                            text=True, capture_output=True)
    if result.returncode:
        return None
    return result.stdout.strip()


def pull_request_base(repo, head):
    """Return a recoverable PR base, preferring origin/main over local main.

    Local main is a fallback when origin/main is unavailable or disconnected
    from head. If the preferred ref already contains head, there is no separate
    PR range to recover; callers then classify the image commit through head.
    """
    head = git_commit(repo, head)

    def merge_base(ref):
        result = subprocess.run(['git', '-C', str(repo), 'merge-base', ref, head],
                                text=True, capture_output=True)
        if result.returncode or not result.stdout.strip():
            return None
        return result.stdout.strip()

    remote_main = optional_commit(repo, 'origin/main')
    if remote_main is not None:
        base = merge_base(remote_main)
        if base == head:
            # When origin/main already contains the supplied PR head, that is
            # not a separate PR range; use the caller's image-to-head fallback.
            return None
        if base is not None:
            return base

    local_main = optional_commit(repo, 'main')
    if local_main is None:
        return None
    base = merge_base(local_main)
    return None if base is None or base == head else base


def image_gap(repo, image, pr_base):
    """Describe commits between the booted image and the pull-request base."""
    image = git_commit(repo, image)
    pr_base = git_commit(repo, pr_base)
    if image == pr_base:
        return None
    count = subprocess.run(['git', '-C', str(repo), 'rev-list', '--count',
                            image + '..' + pr_base],
                           text=True, capture_output=True, check=True)
    ancestor = subprocess.run(['git', '-C', str(repo), 'merge-base', '--is-ancestor',
                               image, pr_base],
                              text=True, capture_output=True)
    commits = int(count.stdout.strip() or '0')
    paths = repo_paths(repo, image, pr_base)
    if commits == 0 and not paths:
        return None
    return {'base_image_commit': image, 'pr_base': pr_base, 'commits': commits,
            'relation': 'behind' if ancestor.returncode == 0 else 'diverged',
            'paths': paths}


def show(plan_data, as_json=False):
    if as_json:
        print(json.dumps(plan_data, indent=2))
        return
    gap = plan_data.get('image_gap')
    if gap:
        if gap['relation'] == 'behind':
            print(f"WARNING: kit image {gap['base_image_commit']} is {gap['commits']} "
                  f"commit(s) behind PR base {gap['pr_base']}; these paths differ "
                  f"and are not part of the decision:")
        else:
            print(f"WARNING: kit image {gap['base_image_commit']} has diverged from "
                  f"PR base {gap['pr_base']}; these paths differ and are not part of the decision:")
        for path in gap['paths']:
            print('  ' + path)
    for row in plan_data['rows']:
        print(f"{row['class']:7} {row['component'] or '-':22} "
              f"{row['path']} [{row['rule']}]")
    if plan_data.get('deployment_decision'):
        print('DEPLOYMENT: ' + plan_data['deployment_decision'])
    for command in plan_data.get('command_evidence', []):
        print(f"REQUIRE: {command['command']} ({command['role']}) "
              f"targets={','.join(command['targets'])}")
    for command in plan_data.get('advisory_commands', []):
        print(f"OPTIONAL: {command['command']} ({command['role']}) "
              f"targets={','.join(command['targets'])}")
    for path in plan_data.get('go_graph_unverified', []):
        print('VERIFY GO GRAPH: ' + path)
    if plan_data.get('kit_types'):
        print('KITS: ' + ' '.join(plan_data['kit_types']))
    print('DECISION: ' + plan_data['decision'])


def parser():
    root = argparse.ArgumentParser(description=__doc__)
    sub = root.add_subparsers(dest='command', required=True)
    classify = sub.add_parser('classify')
    classify.add_argument('--repo')
    classify.add_argument('--base-image-commit')
    classify.add_argument('--head')
    classify.add_argument('--paths-file')
    classify.add_argument('--strict', action='store_true',
                          help='classify --base-image-commit through --head, including commits before the PR base')
    classify.add_argument('--json', action='store_true')
    return root


def main(argv=None):
    args = parser().parse_args(argv)
    try:
        texts = None
        gap = None
        if args.paths_file:
            paths = Path(args.paths_file).read_text().splitlines()
        elif args.repo and args.base_image_commit and args.head:
            head = git_commit(args.repo, args.head)
            image = git_commit(args.repo, args.base_image_commit)
            base = image
            if not args.strict:
                pr_base = pull_request_base(args.repo, head)
                if pr_base is not None:
                    base = pr_base
                    gap = image_gap(args.repo, image, pr_base)
            paths = repo_paths(args.repo, base, head)
            texts = script_texts(args.repo, head)
        else:
            raise ValueError('provide --paths-file or all of --repo, --base-image-commit, --head')
        inventories = None
        graph_changes = None
        rows = [classify_path(path) for path in paths if path.strip()]
        possible = [row['path'] for row in rows if row['path'].startswith(GO_ROOTS)]
        relevant = [row['path'] for row in rows if go_input(row)]
        inventory_errors = []
        if possible and args.repo and args.base_image_commit and args.head and not args.paths_file:
            inventories = []
            for revision in (base, head):
                try:
                    inventories.append(read_go_inventory(args.repo, revision))
                except ValueError as error:
                    inventory_errors.append(str(error))
            graph_changes = go_import_changes(args.repo, base, head, relevant)
            if len(inventories) == 2:
                graph_changes += go_embed_changes(args.repo, base, head, possible, inventories)
        data = plan(paths, texts, inventories, graph_changes, inventory_errors)
        if gap:
            data['image_gap'] = gap
        show(data, args.json)
        return 3 if data['decision'] == 'COMMAND_EVIDENCE_REQUIRED' else 0
    except (ValueError, OSError, subprocess.CalledProcessError) as error:
        print(str(error), file=sys.stderr)
        return 2


if __name__ == '__main__':
    sys.exit(main())
