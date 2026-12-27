"""Fail when a tracked Markdown file links to a repository path that does not exist.

Inline link destinations (including balanced parentheses) and reference
definitions are checked when they are relative file targets; URLs and in-page
anchors are not. Fenced code blocks are ignored. CI runs this for every change,
including documentation-only changes that select no test lane.

It also fails when the public overview, docs/what-fes-is-today.md, does not
list exactly the registered native cores and pinned MiSTer ports.
"""
import argparse
from pathlib import Path
import re
import subprocess
import sys
import tomllib

# One level of balanced parentheses is allowed inside a destination.
LINK = re.compile(r'\[[^\]]*\]\(\s*((?:[^()\s]|\([^()\s]*\))+)(?:\s+"[^"]*")?\s*\)')
REFERENCE = re.compile(r'^ {0,3}\[[^\]]+\]:\s*(\S+)', re.M)
FENCE = re.compile(r'^\s*(`{3,}|~{3,})')
SCHEME = re.compile(r'^[A-Za-z][A-Za-z0-9+.-]*:')
# Byte-pinned copies whose links resolve at their source location.
VERBATIM_COPIES = frozenset({
    # mister-packages docs/media-stream.md; sha256 asserted by test_build_fes_sms.
    'sources/misteross/docs/contracts/media-stream-1.0.md',
})
VALIDATION_ROOTS = (
    'docs/validation/',
    'sources/misteross/docs/validation/',
)


def _is_archived_validation_payload(root_resolved, source_name, target_path):
    """Return True when a validation markdown file links to an archived non-md payload."""
    if not source_name.startswith(VALIDATION_ROOTS):
        return False
    try:
        rel_target = target_path.resolve().relative_to(root_resolved).as_posix()
    except ValueError:
        return False
    return rel_target.startswith(VALIDATION_ROOTS) and not rel_target.endswith('.md')


def without_fences(text):
    """Blank fenced code but keep newlines so line numbers stay exact.

    A fence may be indented (list items) and closes only on the same character
    repeated at least as many times with nothing else on the line.
    """
    lines = text.split('\n')
    opener = None
    for index, line in enumerate(lines):
        match = FENCE.match(line)
        if opener is None:
            if match:
                opener = match.group(1)
                lines[index] = ''
        else:
            if (match and match.group(1)[0] == opener[0]
                    and len(match.group(1)) >= len(opener)
                    and not line.strip()[len(match.group(1)):].strip()):
                opener = None
            lines[index] = ''
    return '\n'.join(lines)


def broken_links(root):
    root_resolved = root.resolve()
    files = subprocess.check_output(['git', '-C', str(root), 'ls-files', '-z', '*.md'])
    broken = []
    for name in sorted(p.decode() for p in files.split(b'\0') if p):
        path = root / name
        if name in VERBATIM_COPIES or not path.is_file():
            continue
        text = without_fences(path.read_text(errors='replace'))
        matches = [*LINK.finditer(text), *REFERENCE.finditer(text)]
        for match in sorted(matches, key=lambda m: m.start()):
            target = match.group(1).strip('<>')
            if SCHEME.match(target) or target.startswith('#'):
                continue
            relative = target.split('#', 1)[0].split('?', 1)[0]
            if not relative:
                continue
            base = root if relative.startswith('/') else path.parent
            target_path = base / relative.lstrip('/')
            if not target_path.exists():
                if _is_archived_validation_payload(root_resolved, name, target_path):
                    continue
                line = text.count('\n', 0, match.start()) + 1
                broken.append(f'{name}:{line}: {target}')
    return broken


OVERVIEW = Path('docs/what-fes-is-today.md')
CORE_ROW = re.compile(r'^\| `((?:fes|mister)\.[a-z0-9-]+)` \|(.*)\|\s*$', re.M)


def overview_errors(root):
    """Compare the overview's core tables with the recipe registry and the port pins."""
    overview = root / OVERVIEW
    if not overview.is_file():
        return []
    rows = {}
    moved = set()
    errors = []
    for core_id, rest in CORE_ROW.findall(without_fences(overview.read_text())):
        if core_id in rows:
            errors.append(f'{core_id} is listed twice')
        rows[core_id] = rest.rsplit('|', 1)[-1].strip()
        # A family that left the tree has no recipe here, but the page still lists it.
        if 'built from fes-' in rest:
            moved.add(core_id)

    def compare(prefix, expected, source):
        listed = {core_id for core_id in rows if core_id.startswith(prefix)}
        errors.extend(f'{core_id} is in {source} but not listed' for core_id in sorted(expected - listed))
        errors.extend(f'{core_id} is listed but not in {source}' for core_id in sorted(listed - expected))

    recipes = root / 'config' / 'core-recipes.toml'
    if recipes.is_file():
        registry = tomllib.loads(recipes.read_text())
        native = {row['core_id'] for row in registry['recipes']}
        # An in-tree family keeps its rows in its own fes/core.toml (ADR 0013).
        for family in registry.get('families', []):
            native |= {row['core_id'] for row in tomllib.loads((root / family).read_text())['recipes']}
        compare('fes.', native | moved, 'config/core-recipes.toml')
    pins = root / 'config' / 'cores.toml'
    if pins.is_file():
        ports = {row['core_id']: row['release_scope']
                 for row in tomllib.loads(pins.read_text()).get('cores', [])
                 if row['origin'] == 'mister-port'}
        compare('mister.', set(ports), 'config/cores.toml')
        errors.extend(f'{core_id} is {scope} in config/cores.toml but listed as {rows[core_id]}'
                      for core_id, scope in sorted(ports.items())
                      if core_id in rows and rows[core_id] != scope)
    return errors


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root', type=Path, default=Path.cwd())
    args = parser.parse_args()
    broken = broken_links(args.root.resolve())
    if broken:
        parser.exit(1, 'broken relative Markdown links:\n' + '\n'.join(broken) + '\n')
    root = args.root.resolve()
    outdated = overview_errors(root)
    if outdated:
        parser.exit(1, f'{OVERVIEW} is out of date:\n' + '\n'.join(outdated) + '\n')
    data = root / 'docs' / 'support-matrix.json'
    if data.is_file():
        completed = subprocess.run(
            [sys.executable, str(root / 'docs' / 'support-matrix.py'), '--check', '--root', str(root)],
            check=False,
        )
        if completed.returncode != 0:
            parser.exit(completed.returncode)
    print('doc links: ok')


if __name__ == '__main__':
    main()
