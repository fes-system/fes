"""Auto-discovering persona registry and source ownership for the DE25 HDMI PR shell.

Personas come from hdmi_pr_personas/persona_*.py and from the modules each
native family names in its fes/core.toml ``hdmi_pr_personas`` list (ADR 0013:
persona files move with their family). Every persona is still built in the one
sealed shell project.
"""
from __future__ import annotations

import importlib.util
from pathlib import Path
import sys

_MISTEROSS = str(Path(__file__).resolve().parents[3])
if _MISTEROSS not in sys.path:
    sys.path.insert(0, _MISTEROSS)

import tomllib

from scripts import core_family
from scripts.fes_build_common import BuildError

SHELL_DIR = 'boards/de25nano/hdmi_pr_shell'
PERSONA_MODULES_DIR = 'boards/de25nano/producers/hdmi_pr_personas'
_PERSONAS_DIR = Path(__file__).resolve().parent / 'hdmi_pr_personas'
_FES_ROOT = Path(_MISTEROSS).parents[1]
_REGISTRY = 'config/core-recipes.toml'
_SPEC_KEYS = frozenset(('hardware_id', 'core_id', 'revision', 'entity'))
_OPTIONAL_SPEC_KEYS = frozenset(('capture',))
_CAPTURE_MODES = frozenset(('', 'de25-native', 'pc386-native'))

_IDLE_SPEC = {
    'hardware_id': 0xc0030001,
    'core_id': 'fes.menu',
    'revision': 'persona_idle_b2',
    'entity': 'hdmi_pr_realcore_slot_idle',
}


def _load_module(path: Path, name: str):
    spec = importlib.util.spec_from_file_location(name, path)
    if spec is None or spec.loader is None:
        raise BuildError(f'cannot load HDMI+PR persona module: {path}')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def _family_persona_modules() -> list[str]:
    """Persona modules the native families list, as paths from sources/misteross."""
    try:
        registry = tomllib.loads((_FES_ROOT / _REGISTRY).read_text(encoding='utf-8'))
        return core_family.hdmi_pr_personas(registry, _FES_ROOT)
    except (OSError, UnicodeDecodeError, tomllib.TOMLDecodeError, core_family.FamilyError) as error:
        raise BuildError(f'cannot read family HDMI+PR personas: {error}') from error


def _discover_personas():
    modules: dict[str, object] = {}
    module_paths: dict[str, str] = {}
    seen_hw_ids = {_IDLE_SPEC['hardware_id']: 'idle'}
    seen_revs = {_IDLE_SPEC['revision']: 'idle'}

    if not _PERSONAS_DIR.is_dir():
        raise BuildError(f'missing HDMI+PR persona directory: {_PERSONAS_DIR}')

    candidates = [(f'{PERSONA_MODULES_DIR}/{path.name}', path)
                  for path in sorted(_PERSONAS_DIR.glob('persona_*.py'))]
    candidates += [(rel, Path(_MISTEROSS) / rel) for rel in _family_persona_modules()]
    for rel, path in candidates:
        if not path.is_file():
            raise BuildError(f'missing HDMI+PR persona module: {rel}')
        pid = path.stem[len('persona_'):]
        mod = _load_module(path, f'de25_hdmi_pr_persona_{pid}')
        declared_id = getattr(mod, 'PERSONA_ID', None)
        if not isinstance(declared_id, str) or declared_id != pid or declared_id == 'idle':
            raise BuildError(f'{path.name}: PERSONA_ID must match filename stem {pid!r} and cannot be "idle"')
        if declared_id in modules:
            raise BuildError(f'duplicate HDMI+PR persona id: {declared_id}')

        spec = getattr(mod, 'SPEC', None)
        if not isinstance(spec, dict) or not (_SPEC_KEYS <= set(spec) <= (_SPEC_KEYS | _OPTIONAL_SPEC_KEYS)):
            raise BuildError(
                f'{path.name}: SPEC must define keys {sorted(_SPEC_KEYS)} '
                f'(optional: {sorted(_OPTIONAL_SPEC_KEYS)})'
            )
        capture = spec.get('capture', '')
        if not isinstance(capture, str) or capture not in _CAPTURE_MODES:
            raise BuildError(
                f'{path.name}: invalid capture {capture!r}; expected one of {sorted(_CAPTURE_MODES)}'
            )
        if 'capture' in spec and not capture:
            raise BuildError(f'{path.name}: capture must be omitted or non-empty')
        hw_id = spec['hardware_id']
        if type(hw_id) is not int or hw_id in seen_hw_ids:
            raise BuildError(f'{path.name}: invalid or duplicate hardware_id {hw_id!r}')
        rev = spec['revision']
        if not isinstance(rev, str) or not rev or rev in seen_revs:
            raise BuildError(f'{path.name}: invalid or duplicate revision {rev!r}')

        shell_files = getattr(mod, 'SHELL_FILES', None)
        if not isinstance(shell_files, (tuple, list)) or not all(isinstance(f, str) and f for f in shell_files):
            raise BuildError(f'{path.name}: SHELL_FILES must be a tuple/list of filenames')
        if not callable(getattr(mod, 'source_roots', None)) or not callable(getattr(mod, 'stage_sources', None)):
            raise BuildError(f'{path.name}: must define callable source_roots() and stage_sources()')

        seen_hw_ids[hw_id] = declared_id
        seen_revs[rev] = declared_id
        modules[declared_id] = mod
        module_paths[declared_id] = rel

    ordered_non_idle = sorted(modules.values(), key=lambda m: (m.SPEC['hardware_id'], m.PERSONA_ID))
    personas = {'idle': dict(_IDLE_SPEC)}
    for mod in ordered_non_idle:
        personas[mod.PERSONA_ID] = dict(mod.SPEC)
    persona_order = tuple(personas)

    owners_by_file: dict[str, list[str]] = {}
    file_order: list[str] = []
    for mod in ordered_non_idle:
        for fname in mod.SHELL_FILES:
            if fname not in owners_by_file:
                owners_by_file[fname] = []
                file_order.append(fname)
            owners_by_file[fname].append(mod.PERSONA_ID)

    grouped_files: dict[str, list[str]] = {}
    group_order: list[str] = []
    for fname in file_order:
        key = '+'.join(owners_by_file[fname])
        if key not in grouped_files:
            grouped_files[key] = []
            group_order.append(key)
        grouped_files[key].append(fname)

    persona_shell_files = {key: tuple(grouped_files[key]) for key in group_order}
    return modules, module_paths, personas, persona_order, persona_shell_files


_MODULES, _MODULE_PATHS, PERSONAS, PERSONA_ORDER, PERSONA_SHELL_FILES = _discover_personas()
# Slot parts that only personas instantiate, whichever families are in the tree:
# a shell built without the PC family must have the static identity its personas join.
PERSONA_SLOT_PARTS = ('fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v', 'fes_pr_window_capture_arbiter.v')
PERSONA_ONLY_PATHS = frozenset(
    f'{SHELL_DIR}/{name}' for names in (PERSONA_SLOT_PARTS, *PERSONA_SHELL_FILES.values()) for name in names
)

# Personas whose staging runs locked Yosys from FES_TOOLCHAIN_CACHE_ROOT say so
# with TOOLCHAIN_CACHE = True.
TOOLCHAIN_CACHE_PERSONAS = frozenset(pid for pid, mod in _MODULES.items() if getattr(mod, 'TOOLCHAIN_CACHE', False))


def persona_module(pid: str):
    """Return the loaded per-persona module for a non-idle persona."""
    if pid not in _MODULES:
        raise KeyError(pid)
    return _MODULES[pid]


def iter_persona_modules():
    """Yield loaded per-persona modules in PERSONA_ORDER order (excluding idle)."""
    for pid in PERSONA_ORDER:
        if pid != 'idle':
            yield _MODULES[pid]


def persona_source_roots(pid: str) -> set[str]:
    """Return the source roots one persona adds to the shell; the idle slot adds none."""
    if pid not in PERSONAS:
        raise BuildError('unknown HDMI+PR persona: ' + str(pid))
    if pid == 'idle':
        return set()
    mod = _MODULES.get(pid)
    if mod is None:
        raise BuildError('HDMI+PR persona has no declared source roots: ' + pid)
    roots = set(mod.source_roots())
    if not roots:
        # Without roots its cache key would bind only the persona tooling.
        raise BuildError('HDMI+PR persona has no declared source roots: ' + pid)
    roots.add(f'{PERSONA_MODULES_DIR}/_common.py')
    roots.add(_MODULE_PATHS[pid])
    return roots
