#!/usr/bin/env python3
"""Choose the DE25 package builds for one exact head from the registered recipes.

Powerboat's HILQ seal runs this script from the exact head it is about to
build. It never compiles anything. It only reads `config/core-recipes.toml`
and asks each registered DE25 producer for its selection-only build record,
the same record `tools/identity.py --source` compares, so the producers
themselves decide which source changes move their packages.

Selections:

* `pr`: the Powerboat PR poller always uses this. From the changed paths
  (`--paths-file`), keep only cores whose own core directory or own
  registered producer script changed, and one model per core unless a path
  names a model. Shared and fail-safe paths (core:ALL, core:de25-ALL,
  UNRECOGNISED, shared RTL, scanout, board files, build helpers) do not fan
  out across cores. With no direct core target they select one representative
  smoke core (MENU, or `DE25_PR_SEAL_CORE`). At most `DE25_PR_SEAL_CAP` jobs
  (default 2); a longer list is truncated, logged, and recorded. This never
  expands a shared edit into the fleet.
* `auto` (and `--full` / `full`): the nightly plan. Every registered DE25
  recipe and model whose design identity or toolchain selection differs from
  the merge base (`--base-root`). A recipe or model the base does not have,
  or cannot describe, is selected. When no package input moved (for example
  a DE25 runtime or image change), MENU is built so the kit still runs an
  exact-head package. PR seals do not use this mode.
* `all`: every registered DE25 recipe and model. Nightly and explicit
  full-fleet seals only.
* `<core_id>[@<model>][,...]`: the named recipes. Without `@model`, every
  model the producer offers is built.

A producer with models offers them as `MODELS`, or as its machine's
descriptions (`MACHINE.descriptions`, the producer's own `--model` choices).
Models are separate packages: each has its own build record and BUILD_ID, and
the kit has to run each exact package. Every model of a recipe shares one
source closure, so a source change cannot be attributed to one model; the
identities decide, and in practice they move together.

Only registered DE25 Quartus Pro producers are accepted. Anything else is
refused, never mapped to a fallback.

MiSTer ports (config/cores.toml, ADR 0011) are not planned here: their one
generic producer is built per pinned fork commit by the farm's nightly cell,
which passes each port's producer options. A selection naming a port is
refused with that reason.
"""

from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from scripts.hil_plan_rules import classify_path  # noqa: E402
from scripts.recipes import load_recipes  # noqa: E402
from scripts import cores  # noqa: E402

BOARD = 'de25-nano'
PRODUCER_DIR = 'boards/de25nano/producers/'
# Built when a DE25 change moves no package input, and the one core a PR seal
# builds when the diff does not name a core of its own. MENU is the board's
# boot core, present on every DE25 image, so it is always a valid exact-head run.
FALLBACK_CORE = 'fes.menu'
# A PR seal stops here. The nightly plan has no cap. DE25_PR_SEAL_CAP overrides it.
PR_SEAL_CAP = 2
CAP_BANNER = 'DE25 PR SEAL SCOPE CAPPED'
CORE_ID = re.compile(r'fes\.[a-z0-9][a-z0-9.-]*')
MODEL = re.compile(r'[A-Za-z0-9][A-Za-z0-9_.-]*')
# hil_plan's catch-all for the DE25 tree. A file under a core's own directory
# still targets that core; this rule must not turn the directory into the fleet.
_BLANKET_RULE = 'sources/misteross/boards/de25nano/**'
_BROAD_COMPONENTS = frozenset({'core:ALL', 'core:de25-ALL', 'UNRECOGNISED'})
# Board and core directories whose recipe id is not the directory name.
_BOARD_DIR_ALIASES = {
    'pcxt': 'fes.pcxt-dos',
    'ramtest_managed': 'fes.ramtest',
}
_CORE_DIR_ALIASES = {
    'fes-pcxt': 'fes.pcxt-dos',
}
# A file outside those directories that is one core's own.
_FILE_OWNERS = {
    'boards/de25nano/shared-rtl/fes_cdi_core.sv': 'fes.cdi',
}

# Runs in a fresh interpreter with only one checkout's `sources/misteross` on
# sys.path: the repository's `scripts` package and misteross's `scripts`
# package share a name, and a base checkout's producers must not mix with the
# head's modules.
PROBE = r'''
import hashlib, importlib, json, sys
from pathlib import Path
source = Path(sys.argv[1]).resolve()
sys.path.insert(0, str(source))
from scripts.input_identity import input_role
EXECUTION = {"selection_only": True, "gpu_device": "lease", "toolchain": "quartus"}
def models(module):
    named = getattr(module, "MODELS", None)
    if named is None and getattr(module, "MACHINE", None) is not None:
        named = tuple(module.MACHINE.descriptions)
    named = list(named or ())
    if any(type(name) is not str or not name for name in named) or len(named) != len(set(named)):
        raise ValueError("producer models must be distinct nonempty names")
    return named or [None]
result = {}
for recipe in json.loads(sys.argv[2]):
    entry = {"models": None, "identities": {}, "error": None}
    try:
        if not (source / recipe["producer_script"]).is_file():
            raise LookupError("producer script is not in this checkout")
        module = importlib.import_module(recipe["producer_module"])
        names = models(module)
        repository, revision = module._require_clean_source(source, identity_version=2)
        tools = (module.selection_identities() if hasattr(module, "selection_identities")
                 else {name: "selection-only" for name in (
                     module.MACHINE.tool_set(module.MACHINE.spec(source))
                     if getattr(module, "MACHINE", None) is not None and hasattr(module.MACHINE, "tool_set")
                     else ("quartus", "qsys", "ipgenerate", "pfg"))})
        def package_core_ids(module, recipe_core_id, names):
            named = getattr(module, "MODEL_CORE_IDS", None)
            machine = getattr(module, "MACHINE", None)
            mapping = {}
            for name in names:
                if named is not None:
                    if name is None or name not in named:
                        raise ValueError("producer MODEL_CORE_IDS must name every model")
                    ident = named[name]
                elif machine is not None and hasattr(machine, "core_id_for"):
                    ident = machine.core_id_for(name)
                else:
                    ident = recipe_core_id
                if type(ident) is not str or not ident.startswith("fes."):
                    raise ValueError("package core id must be a fes.* identifier")
                mapping[name or ""] = ident
            return mapping
        for name in names:
            extra = {} if name is None else {"model": name}
            record = json.loads(module.create_build_record(
                source, repository, revision, tools, execution=EXECUTION, identity_version=2, **extra))
            ids = record["identities"]
            parameters = record["parameters"]
            policy = parameters.get("identity_policy", "design-v1")
            fw_gen = {p: v for p, v in sorted(record.get("source_inputs", {}).items())
                      if input_role(p, policy) == "firmware-generator"}
            row = {"design": ids["design"], "toolchain": ids["toolchain"]}
            if "firmware_profile" in parameters:
                row["firmware_profile"] = parameters["firmware_profile"]
            if fw_gen:
                row["firmware_generator"] = hashlib.sha256(
                    json.dumps(fw_gen, sort_keys=True, separators=(",", ":")).encode()
                ).hexdigest()
            entry["identities"][name or ""] = row
        entry["package_core_ids"] = package_core_ids(module, recipe["core_id"], names)
        entry["models"] = names
    except Exception as error:  # reported per recipe; the caller decides
        entry["error"] = type(error).__name__ + ": " + str(error)
    result[recipe["core_id"]] = entry
print(json.dumps(result, sort_keys=True))
'''


class PlanError(ValueError):
    pass


def registered(path=None, *, allow_empty=False):
    """Return the registered DE25 Quartus Pro recipes, refusing malformed rows.

    With a path, in-tree family rows come from that registry's checkout.
    """
    recipes = (load_recipes(path, board=BOARD, fes_root=Path(path).resolve().parents[1])
               if path else load_recipes(board=BOARD))
    result = {}
    for core_id, recipe in sorted(recipes.items()):
        if recipe.producer_module == cores.PRODUCER_MODULE:
            continue  # built by the farm's port cell, never by the exact-head seal
        quartus = recipe.quartus or {}
        script = recipe.producer_script
        if (recipe.board != BOARD or recipe.toolchain != 'quartus' or recipe.front_end not in ('quartus-pro', 'yosys')
                or quartus.get('edition') != 'pro' or quartus.get('device_family') != 'agilex5'
                or not script.startswith(PRODUCER_DIR) or not script.endswith('.py')
                or '..' in Path(script).parts or not CORE_ID.fullmatch(core_id)):
            raise PlanError(f'{core_id}: not a DE25 Quartus Pro producer recipe')
        result[core_id] = recipe
    if not result and not allow_empty:
        raise PlanError('no registered DE25 recipes')
    return result


def probe(root, recipes, *, python=sys.executable, timeout=900):
    """Describe each recipe's models and identities in one checkout."""
    source = Path(root).resolve() / 'sources/misteross'
    rows = [{'core_id': r.core_id, 'producer_module': r.producer_module, 'producer_script': r.producer_script}
            for r in recipes.values()]
    env = {key: value for key, value in os.environ.items() if not key.startswith('PYTHON')}
    done = subprocess.run([python, '-I', '-c', PROBE, str(source), json.dumps(rows)], cwd=source, env=env,
                          capture_output=True, text=True, timeout=timeout)
    if done.returncode:
        raise PlanError('producer probe failed in ' + str(root) + ': ' + done.stderr.strip()[-600:])
    return json.loads(done.stdout)


def parse_selection(text, recipes):
    """Return None for auto, else a list of (core_id, model or None)."""
    text = (text or '').strip()
    if text == 'auto':
        return None
    if text == 'all':
        return [(core_id, None) for core_id in recipes]
    chosen = []
    for item in text.split(','):
        core_id, _, model = item.strip().partition('@')
        if core_id.startswith('mister.'):
            raise PlanError(f'{core_id} is a MiSTer port; the farm nightly cell builds ports, not the DE25 seal')
        if not CORE_ID.fullmatch(core_id) or (model and not MODEL.fullmatch(model)) or (_ and not model):
            raise PlanError(f'invalid DE25 selection {item!r}')
        if core_id not in recipes:
            raise PlanError(f'{core_id} is not a registered DE25 Quartus Pro recipe')
        if (core_id, model or None) in chosen:
            raise PlanError(f'{item} is selected twice')
        chosen.append((core_id, model or None))
    if not chosen:
        raise PlanError('empty DE25 selection')
    return chosen


def slug(core_id, model):
    return core_id if model is None else core_id + '-' + model


def package_core_id(module, recipe_core_id, model):
    """The runtime contract id a producer writes for one model of a recipe."""
    named = getattr(module, 'MODEL_CORE_IDS', None)
    machine = getattr(module, 'MACHINE', None)
    if named is not None:
        if model is None or model not in named:
            raise PlanError(f'{recipe_core_id}: producer MODEL_CORE_IDS must name every model')
        ident = named[model]
    elif machine is not None and hasattr(machine, 'core_id_for'):
        ident = machine.core_id_for(model)
    else:
        ident = recipe_core_id
    if type(ident) is not str or not ident.startswith('fes.'):
        raise PlanError(f'{recipe_core_id}: package core id must be a fes.* identifier')
    return ident


def planned_package_core_id(head_entry, core_id, model):
    """Expected package core id from a probe result, defaulting to the recipe id."""
    ident = (head_entry.get('package_core_ids') or {}).get(model or '', core_id)
    if type(ident) is not str or not ident.startswith('fes.'):
        raise PlanError(f'{core_id}: producer did not report a package core id for {model or "-"}')
    return ident


def _norm_path(path):
    return path.replace('\\', '/').lstrip('./')


def _misteross_rel(path):
    path = _norm_path(path)
    prefix = 'sources/misteross/'
    return path[len(prefix):] if path.startswith(prefix) else path


def _option_map(recipe):
    return dict(recipe.producer_options or ())


def _pins_a_model(recipe):
    if 'model' in _option_map(recipe):
        return True
    return '--model' in (recipe.producer_arguments or ())


def _families(recipes):
    grouped = {}
    for recipe in recipes.values():
        grouped.setdefault(recipe.producer_script, []).append(recipe)
    return grouped


def _primary(group):
    """The one recipe a shared producer stands for in a PR seal.

    Family members that only pass ``--model`` are that primary's models, not
    extra cores. A producer with no unpinned recipe keeps the lowest core id.
    """
    plain = [recipe for recipe in group if not _pins_a_model(recipe)]
    pool = plain or list(group)
    if len(plain) == 1:
        return plain[0]
    return sorted(pool, key=lambda recipe: recipe.core_id)[0]


def _primary_id(recipes, core_id):
    script = recipes[core_id].producer_script
    return _primary(_families(recipes)[script]).core_id


def _owners(recipes):
    """Map a core directory, a board directory, and a producer script or other own file to one core."""
    board, cores, producers = {}, {}, {}
    for group in _families(recipes).values():
        primary = _primary(group)
        producers[primary.producer_script] = primary.core_id
        slug = primary.core_id.removeprefix('fes.')
        board[slug] = primary.core_id
        cores['fes-' + slug] = primary.core_id
    for directory, core_id in _BOARD_DIR_ALIASES.items():
        if core_id in recipes:
            board[directory] = _primary_id(recipes, core_id)
    for directory, core_id in _CORE_DIR_ALIASES.items():
        if core_id in recipes:
            cores[directory] = _primary_id(recipes, core_id)
    files = {path: _primary_id(recipes, core_id) for path, core_id in _FILE_OWNERS.items() if core_id in recipes}
    return board, cores, {**producers, **files}


def _explicit_broad(row):
    """A named fleet or fail-safe class, apart from the DE25 directory catch-all."""
    if row.get('component') not in _BROAD_COMPONENTS:
        return False
    return row.get('rule') != _BLANKET_RULE


def _path_role(path, recipes, owners):
    """Return ('direct', core_id), ('broad', None), or ('ignore', None).

    A core's own directory or own producer is direct even when the HIL
    catch-all would have said ``core:de25-ALL``. An explicit ``core:ALL``,
    ``core:de25-ALL``, or ``UNRECOGNISED`` class stays broad, so shared RTL,
    scanout, board files, and build helpers become one representative core.
    """
    path = _norm_path(path)
    row = classify_path(path)
    if _explicit_broad(row):
        return 'broad', None
    board, cores, files = owners
    rel = _misteross_rel(path)
    if rel in files:
        return 'direct', files[rel]
    parts = path.split('/')
    if len(parts) >= 4 and parts[:3] == ['sources', 'misteross', 'cores']:
        core_id = cores.get(parts[3])
        if core_id:
            return 'direct', core_id
    if len(parts) >= 5 and parts[:4] == ['sources', 'misteross', 'boards', 'de25nano']:
        core_id = board.get(parts[4])
        if core_id:
            return 'direct', core_id
    if row.get('component') in _BROAD_COMPONENTS or row.get('rule') == _BLANKET_RULE:
        return 'broad', None
    if row.get('class') == 'none':
        return 'ignore', None
    return 'broad', None


def _tokens(paths):
    tokens = set()
    for path in paths:
        tokens.update(token for token in re.split(r'[^A-Za-z0-9]+', _norm_path(path).lower()) if token)
    return tokens


def pick_models(offered, paths):
    """One model, or each model a path names. A single-package producer stays unmodelled."""
    offered = list(offered if offered else [None])
    concrete = [model for model in offered if model]
    if not concrete:
        return [None]
    tokens = _tokens(paths)
    named = [model for model in concrete if model.lower() in tokens]
    return named or [concrete[0]]


def job_name(core_id, model):
    return core_id if not model else f'{core_id}@{model}'


def resolve_cap(cap=None):
    """PR seal job cap. ``DE25_PR_SEAL_CAP`` overrides the default of 2."""
    if cap is None:
        raw = os.environ.get('DE25_PR_SEAL_CAP', '').strip()
        cap = int(raw) if raw else PR_SEAL_CAP
    cap = int(cap)
    if cap < 1:
        raise PlanError('PR seal cap must be at least 1')
    return cap


def resolve_representative(recipes, name=None):
    """MENU, unless ``DE25_PR_SEAL_CORE`` (or ``name``) names another registered core."""
    chosen = name or os.environ.get('DE25_PR_SEAL_CORE', '').strip() or FALLBACK_CORE
    if chosen not in recipes:
        raise PlanError(f'{chosen} is not a registered DE25 recipe; cannot use it as the PR smoke core')
    return _primary_id(recipes, chosen)


def pr_probe_ids(paths, recipes, representative):
    """Cores a PR seal has to describe: the direct targets, or the one smoke core."""
    owners = _owners(recipes)
    direct = set()
    for path in paths or []:
        path = _norm_path(path)
        if not path or path.startswith('#'):
            continue
        role, core_id = _path_role(path, recipes, owners)
        if role == 'direct':
            direct.add(core_id)
    return direct or {representative}


def pr_selection(paths, recipes, models, *, cap=None, representative=None):
    """Choose the PR seal from changed paths. Never the whole fleet.

    ``models`` maps a core id to the models its producer offers (``None`` is a
    single-package producer). ``cap`` truncates and is recorded; it does not
    add cores. Returns a dict with ``selection`` as ``(core_id, model)`` pairs.
    """
    if not recipes:
        raise PlanError('no registered DE25 recipes')
    limit = resolve_cap(cap)
    smoke = resolve_representative(recipes, representative)
    owners = _owners(recipes)
    direct_paths = {}
    saw_broad = False
    for path in paths or []:
        path = _norm_path(path)
        if not path or path.startswith('#'):
            continue
        role, core_id = _path_role(path, recipes, owners)
        if role == 'direct':
            direct_paths.setdefault(core_id, []).append(path)
        elif role == 'broad':
            saw_broad = True
    chosen = []
    reasons = {}
    if direct_paths:
        for core_id in sorted(direct_paths):
            if core_id not in models:
                raise PlanError(f'{core_id}: PR scope has no model list (probe the recipe)')
            for model in pick_models(models[core_id], direct_paths[core_id]):
                chosen.append((core_id, model))
            reasons[core_id] = 'PR scope: directly targeted core'
    else:
        if smoke not in models:
            raise PlanError(f'{smoke}: PR scope has no model list (probe the recipe)')
        model = pick_models(models[smoke], [])[0]
        chosen.append((smoke, model))
        why = 'shared or untargeted change' if saw_broad or not paths else 'no direct core target'
        reasons[smoke] = f'PR scope: representative smoke core ({why})'
    capped = len(chosen) > limit
    dropped = chosen[limit:] if capped else []
    kept = chosen[:limit] if capped else chosen
    dropped_names = [job_name(core_id, model) for core_id, model in dropped]
    kept_names = [job_name(core_id, model) for core_id, model in kept]
    note = ''
    if capped:
        note = (
            f'{CAP_BANNER}: cap={limit} kept={",".join(kept_names) or "-"} '
            f'dropped={",".join(dropped_names) or "-"}. '
            'Full-fleet cross-core seals belong to the nightly, not this PR.')
        print(note, file=sys.stderr)
    return {
        'selection': kept,
        'capped': capped,
        'cap': limit,
        'dropped': dropped_names,
        'jobs': kept_names,
        'representative': smoke,
        'reasons': {core_id: reasons[core_id] for core_id, _ in kept if core_id in reasons},
        'note': note,
        'broad': saw_broad and not direct_paths,
    }


def plan_pr(recipes, head, paths, **kwargs):
    """PR-scoped jobs. The nightly ``plan(..., selection=None)`` path is not used."""
    models = {}
    for core_id, entry in head.items():
        if entry.get('error'):
            raise PlanError(f'{core_id}: producer cannot describe this head: {entry["error"]}')
        models[core_id] = entry.get('models') or [None]
    scope = pr_selection(paths, recipes, models, **kwargs)
    selected = {core_id for core_id, _ in scope['selection']}
    jobs = plan({core_id: recipes[core_id] for core_id in selected}, head, scope['selection'], None)
    for job in jobs:
        job['reason'] = scope['reasons'].get(job['core_id'], job['reason'])
    return jobs, scope


def write_scope(output_dir, scope):
    """Record the PR decision beside the package list. ``seal.result`` stays DONE lines."""
    lines = [
        'scope=pr',
        f"capped={'yes' if scope['capped'] else 'no'}",
        f"cap={scope['cap']}",
        f"representative={scope['representative']}",
        'jobs=' + ','.join(scope['jobs']),
        'dropped=' + ','.join(scope['dropped']),
    ]
    if scope['capped']:
        lines.append('note=PR seal scope capped; full-fleet seals belong to the nightly')
        lines.append(scope['note'])
    path = Path(output_dir) / 'seal.scope'
    path.write_text('\n'.join(lines) + '\n')
    return path


def record_scope(entry, scope):
    """Stamp a queue entry so a capped PR seal is visible without reading the log."""
    entry['seal_scope'] = {
        'mode': 'pr',
        'capped': bool(scope.get('capped')),
        'cap': scope.get('cap'),
        'jobs': list(scope.get('jobs') or []),
        'dropped': list(scope.get('dropped') or []),
    }
    if scope.get('capped'):
        entry['seal_scope_capped'] = True
    return entry


def read_paths(path):
    text = Path(path).read_text()
    return [line.strip() for line in text.splitlines() if line.strip() and not line.strip().startswith('#')]


def plan(recipes, head, selection, base=None):
    """Turn probe results into ordered jobs; head errors always fail closed."""
    broken = {core_id: entry['error'] for core_id, entry in head.items() if entry.get('error')}
    jobs = []

    def add(core_id, model, reason):
        recipe = recipes[core_id]
        firmware_profile = head[core_id].get('identities', {}).get(model or '', {}).get('firmware_profile')
        jobs.append({'core_id': core_id, 'model': model, 'slug': slug(core_id, model),
                     'producer_script': recipe.producer_script, 'reason': reason,
                     **({'firmware_profile': firmware_profile} if firmware_profile else {}),
                     'package_core_id': planned_package_core_id(head[core_id], core_id, model)})

    def models_of(core_id):
        if core_id in broken:
            raise PlanError(f'{core_id}: producer cannot describe this head: {broken[core_id]}')
        return head[core_id]['models']

    if selection is None:
        if base is None:
            raise PlanError('auto selection needs the merge-base checkout')
        for core_id in recipes:
            for model in models_of(core_id):
                key = model or ''
                old = base.get(core_id) or {}
                before = (old.get('identities') or {}).get(key)
                after = head[core_id]['identities'][key]
                if old.get('error') or before is None:
                    add(core_id, model, 'new or undescribed at the merge base')
                elif before['design'] != after['design']:
                    add(core_id, model, 'design identity changed')
                elif before['toolchain'] != after['toolchain']:
                    add(core_id, model, 'toolchain selection changed')
                elif before.get('firmware_generator') != after.get('firmware_generator'):
                    add(core_id, model, 'firmware generator changed')
        if not jobs:
            for model in models_of(FALLBACK_CORE):
                add(FALLBACK_CORE, model, 'no DE25 package input changed; exact-head MENU run')
        return jobs
    for core_id, model in selection:
        offered = models_of(core_id)
        if model is not None and model not in offered:
            raise PlanError(f'{core_id} has no model {model}; it offers {", ".join(map(str, offered))}')
        for name in ([model] if model is not None else offered):
            add(core_id, name, 'selected explicitly')
    return jobs


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--select', required=True,
                        help='pr, auto, full, all, or core_id[@model][,...]')
    parser.add_argument('--full', action='store_true',
                        help='nightly identity plan (same as --select auto); does not apply PR scope')
    parser.add_argument('--paths-file', type=Path,
                        help='changed paths, one per line (required for --select pr)')
    parser.add_argument('--cap', type=int, default=None,
                        help='max jobs in a PR seal (default 2, or DE25_PR_SEAL_CAP)')
    parser.add_argument('--queue-entry', type=Path,
                        help='queue JSON to stamp with the PR scope (pr only)')
    parser.add_argument('--base-root', type=Path, help='clean checkout of the merge base (auto only)')
    parser.add_argument('--output-dir', type=Path, required=True,
                        help='writes de25-plan.json and de25-jobs.tsv (slug, producer, model or -, recipe core, package core) here')
    args = parser.parse_args(argv)
    scope = None
    try:
        recipes = registered()
        select = 'auto' if args.full or args.select == 'full' else args.select
        if select == 'pr':
            if args.base_root is not None:
                raise PlanError('--base-root is only for auto selection')
            if args.paths_file is None:
                raise PlanError('pr selection needs --paths-file')
            paths = read_paths(args.paths_file)
            smoke = resolve_representative(recipes)
            wanted = pr_probe_ids(paths, recipes, smoke)
            head = probe(ROOT, {core_id: recipes[core_id] for core_id in sorted(wanted)})
            jobs, scope = plan_pr(recipes, head, paths, cap=args.cap, representative=smoke)
            base = None
            select = 'pr'
        else:
            selection = parse_selection(select, recipes)
            if selection is None and args.base_root is None:
                raise PlanError('auto selection needs --base-root')
            if selection is not None and args.base_root is not None:
                raise PlanError('--base-root is only for auto selection')
            head = probe(ROOT, recipes)
            if selection is None:
                # Producer code can predate its DE25 recipe registration. Compare
                # only recipes the base actually registered, not every head recipe.
                base_recipes = registered(args.base_root / 'config/core-recipes.toml', allow_empty=True)
                base = probe(args.base_root, base_recipes)
            else:
                base = None
            jobs = plan(recipes, head, selection, base)
    except (PlanError, ValueError, OSError, subprocess.SubprocessError) as error:
        parser.exit(1, 'de25-seal-plan: ' + str(error) + '\n')
    args.output_dir.mkdir(parents=True, exist_ok=True)
    record = {'format': 1, 'select': select, 'jobs': jobs, 'head': head, 'base': base}
    if scope is not None:
        record.update(scope=scope['jobs'], cap=scope['cap'], scope_capped=scope['capped'],
                      dropped=scope['dropped'], representative=scope['representative'])
        write_scope(args.output_dir, scope)
        if args.queue_entry is not None and args.queue_entry.is_file():
            entry = json.loads(args.queue_entry.read_text())
            record_scope(entry, scope)
            args.queue_entry.write_text(json.dumps(entry, indent=2, sort_keys=True) + '\n')
    (args.output_dir / 'de25-plan.json').write_text(json.dumps(record, indent=2, sort_keys=True) + '\n')
    (args.output_dir / 'de25-jobs.tsv').write_text(''.join(
        '\t'.join((job['slug'], job['producer_script'], job['model'] or '-', job['core_id'],
                     job['package_core_id'])) + '\n'
        for job in jobs))
    for job in jobs:
        print(f"{job['slug']}: {job['producer_script']}" + (f" --model {job['model']}" if job['model'] else '')
              + f" ({job['reason']})")


if __name__ == '__main__':
    main()
