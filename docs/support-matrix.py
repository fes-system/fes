#!/usr/bin/env python3
"""Render and check the core support matrix.

`docs/support-matrix.json` is the maintained source. This script renders
`docs/support-matrix.md` and checks the structured fields against the recipe
registry, library standings, bootstrap image, toolchain locks and core
directories. Narrative cells stay in the JSON. Run from the repository root:

    python3 docs/support-matrix.py --check
    python3 docs/support-matrix.py --write
"""

from __future__ import annotations

import argparse
import ast
import json
from pathlib import Path
import re
import subprocess
import tomllib

ROOT_FILES = {
    'recipes': Path('config/core-recipes.toml'),
    'library': Path('config/core-library.toml'),
    'profile': Path('profiles/native-integration-dev.toml'),
    'image_inputs': Path('image/build/native-inputs.toml'),
    'de10_readme': Path('sources/misteross/boards/de10nano/README.md'),
}
DATA = Path('docs/support-matrix.json')
MARKDOWN = Path('docs/support-matrix.md')
CORES = Path('sources/misteross/cores')
DE25 = Path('sources/misteross/boards/de25nano')
SKIP_CORE_DIRS = frozenset({'fes-common'})
DE10_DEVICE = '5CSEBA6U23I7'
POLICY_CITE = 'policy: Deano 2026-10-29'
# The ZX81 family moved to Quartus under the later decision to use Quartus
# wherever nextpnr closure is hard (DeanoC/fes#1873).
ZX81_POLICY_CITE = 'policy: Deano 2026-11-15'
QUARTUS_PRIMARY = 'Quartus (primary, policy)'
DE25_CELL = 'Quartus-only (policy)'
# Forward-plan cell states, in order (docs/plans/forward-plan.md, "The matrix is data").
DE25_STATES = ('none', 'builds', 'sealed', 'kit-accepted', 'released')
# Kit D25 (de25-j8g); DE25 Linux HIL runs only on this board.
DE25_KIT_SERIAL = 'TRWU8J8G'
# Tier 1 cores whose baseline declares a write or save path, so their DE25
# acceptance must show a save round-trip: ZX81-family tape-write, the ST's
# writable floppy, PC/XT disk Save and pc386 `fes.persistence.words`. ZX80,
# C64 and the Spectrum models declare no write interface.
DE25_PERSISTENT = frozenset({'fes.zx81', 'fes.ts1000', 'fes.ts1500', 'fes.atari-st',
                             'fes.pcxt-dos', 'fes.pc386'})
# i386, pc386 and PC/XT. nextpnr on these rows is advisory.
QUARTUS_PRIMARY_IDS = frozenset({'i386', 'fes.pc386', 'fes.pcxt-dos',
                                 'fes.zx81', 'fes.zx80', 'fes.ts1000', 'fes.ts1500'})
BOARDS = frozenset({'de10', 'device', 'none'})
# Human-table feature words. The long `features` string stays in the JSON.
HIGHLIGHTS = {
    'fes.menu': 'HDMI',
    'splash': 'HDMI',
    'fes.pong': 'pad, HDMI',
    'fes.ramtest': 'pad, HDMI',
    'fes.zx81': 'tape, keys, HDMI',
    'fes.zx80': 'tape, keys, HDMI',
    'fes.ts1000': 'tape, keys, HDMI',
    'fes.ts1500': 'tape, keys, HDMI',
    'fes.coleco': 'cart, pad, HDMI',
    'fes.sms': 'cart, keys, HDMI',
    'fes.sg1000': 'cart, pad, HDMI',
    'fes.apple2': 'disk, keys, HDMI',
    'fes.c64': 'disk, keys, HDMI',
    'fes.spectrum': 'tape, keys, HDMI',
    'fes.spectrum128': 'tape, keys, HDMI',
    'fes.spectrum-plus3': 'tape, disk, keys, HDMI',
    'fes.pentagon': 'tape, disk, keys, HDMI',
    'fes.c64-ntsc': 'disk, keys, HDMI',
    'fes.c64-pal-n': 'disk, keys, HDMI',
    'fes.c64-early-ntsc': 'disk, keys, HDMI',
    'fes.c64c': 'disk, keys, HDMI',
    'fes.c64c-ntsc': 'disk, keys, HDMI',
    'fes.atari-st': 'disk, keys, mouse, HDMI',
    'fes.atari-ste': '—',
    'fes.riscv': 'pad, HDMI',
    'sim.pong': '—',
    'fes.pcxt-dos': 'disk, keys, HDMI',
    'fes.pc386': 'disk, keys, mouse, HDMI',
    'pcp5': 'U/V, x87, AT sim',
    'i386': '—',
    'sh4': '—',
    'holly': '—',
    'z80': '—',
    'cpu6502': '—',
    'fx68k': '—',
    'tv80': '—',
    'sdram': '—',
}
# Repo path of the core's own doc, or a shared status page when it has none.
DETAILS = {
    'fes.menu': ('sources/misteross/cores/fes-menu/README.md', 'README'),
    'splash': ('sources/misteross/cores/fes-splash/README.md', 'README'),
    'fes.pong': ('sources/misteross/docs/cores.md', 'cores'),
    'fes.ramtest': ('sources/misteross/cores/fes-ramtest/README.md', 'README'),
    'fes.zx81': ('sources/misteross/docs/cores.md', 'cores'),
    'fes.zx80': ('sources/misteross/docs/cores.md', 'cores'),
    'fes.ts1000': ('sources/misteross/docs/cores.md', 'cores'),
    'fes.ts1500': ('sources/misteross/docs/cores.md', 'cores'),
    'fes.coleco': ('sources/misteross/cores/fes-coleco/README.md', 'README'),
    'fes.sms': ('sources/misteross/cores/fes-sms/README.md', 'README'),
    'fes.sg1000': ('sources/misteross/cores/fes-sg1000/README.md', 'README'),
    'fes.apple2': ('sources/misteross/cores/fes-apple2/README.md', 'README'),
    'fes.c64': ('sources/misteross/cores/fes-c64/README.md', 'README'),
    'fes.c64-ntsc': ('sources/misteross/cores/fes-c64/README.md', 'README'),
    'fes.c64-pal-n': ('sources/misteross/cores/fes-c64/README.md', 'README'),
    'fes.c64-early-ntsc': ('sources/misteross/cores/fes-c64/README.md', 'README'),
    'fes.c64c': ('sources/misteross/cores/fes-c64/README.md', 'README'),
    'fes.c64c-ntsc': ('sources/misteross/cores/fes-c64/README.md', 'README'),
    'fes.spectrum': ('sources/misteross/cores/fes-spectrum/README.md', 'README'),
    'fes.spectrum128': ('sources/misteross/cores/fes-spectrum/README.md', 'README'),
    'fes.spectrum-plus3': ('sources/misteross/cores/fes-spectrum/README.md', 'README'),
    'fes.pentagon': ('sources/misteross/cores/fes-spectrum/README.md', 'README'),
    'fes.atari-st': ('sources/misteross/cores/fes-atari-st/README.md', 'README'),
    'fes.atari-ste': ('sources/misteross/cores/fes-atari-st/README.md', 'README'),
    'fes.riscv': ('sources/misteross/cores/fes-riscv/README.md', 'README'),
    'sim.pong': ('sources/misteross/docs/cores.md', 'cores'),
    'fes.pcxt-dos': ('sources/misteross/cores/fes-pcxt/README.md', 'README'),
    'fes.pc386': ('sources/misteross/cores/fes-pc386/README.md', 'README'),
    'pcp5': ('sources/misteross/cores/fes-pcp5/README.md', 'README'),
    'i386': ('sources/misteross/docs/i386-cpu-design.md', 'design'),
    'sh4': ('sources/misteross/cores/fes-common/rtl/sh4/README.md', 'README'),
    'holly': ('sources/misteross/cores/fes-common/rtl/holly/README.md', 'README'),
    'z80': ('sources/misteross/cores/fes-common/rtl/z80/README.md', 'README'),
    'cpu6502': ('sources/misteross/cores/fes-common/rtl/cpu6502/README.md', 'README'),
    'fx68k': ('sources/misteross/cores/fes-common/rtl/fx68k/README.md', 'README'),
    'tv80': ('docs/core-alignment.md', 'alignment'),
    'sdram': ('sources/misteross/cores/fes-common/rtl/sdram/README.md', 'README'),
}
FORWARD_PLAN = Path('docs/plans/forward-plan.md')
# The ladder, its bars and its tier 1 set are decided in the forward plan.
# These sets mirror that decision; the wording check below fails if it moves.
LADDER_QUOTES = (
    'Tier 1 set on DE10 (decided): ZX81 family, Spectrum family, C64, Atari ST, PC/XT and pc386.',
    'non-blocking for DE10 pc386 tier 1. #1494 stays open;',
    'Coleco, SMS, SG-1000 and Apple II are tier 2 once they meet the port',
    'Pong, RAM Tester and RISC-V are utilities and demos, outside the ladder',
)
# Where the plan names a condition rather than a tier, the id names the
# condition: it does not place the core at a tier the plan never gave it.
LADDER_HEADING = '## Tiers'
# The conditions the pending placements hang on. If the plan stops naming one,
# that placement may have been decided and the rows need re-reading.
LADDER_CONDITIONS = ('once they meet the port',)
QUALITY_TIER_IDS = {
    '1': frozenset({
        'fes.zx81', 'fes.zx80', 'fes.ts1000', 'fes.ts1500',
        'fes.spectrum', 'fes.spectrum128', 'fes.spectrum-plus3', 'fes.pentagon',
        'fes.c64', 'fes.atari-st', 'fes.pcxt-dos', 'fes.pc386',
    }),
    '2-pending': frozenset({'fes.coleco', 'fes.sms', 'fes.sg1000', 'fes.apple2'}),
    'utility': frozenset({'fes.pong', 'fes.ramtest', 'fes.riscv'}),
}
CHECK_LEVELS = frozenset({'full', 'reduced', 'via-consumer', 'none'})
HUMAN_TABLE_ROW_LIMIT = 180
CHECK_PROPOSED = 'proposed'
CHECK_ACCEPTED = 'accepted'
CHECK_STATUSES = frozenset({CHECK_PROPOSED, CHECK_ACCEPTED})
CHECK_HEADINGS = {
    CHECK_PROPOSED: 'Quality tier and checks (proposed)',
    CHECK_ACCEPTED: 'Quality tier and checks',
}
CHECK_NOT_IN_FORCE = 'Proposed, not in force.'
CHECK_IN_FORCE = 'In force.'
# The obligation itself lives in AGENTS.md. While the matrix says accepted,
# that rule has to be there: this is the phrase it is written with.
AGENTS = Path('AGENTS.md')
# Its unique citation finds the bullet. The rule is then compared whole, on
# normalised whitespace: testing for clauses would pass a bullet that keeps
# every clause and appends an exception or a negation to them. Rewording the
# rule in AGENTS.md means updating this constant in the same change, which is
# the point: the matrix cannot say accepted against a rule that moved under it.
AGENTS_RULE_CITE = '(#1863, accepted 2026-11-15)'
AGENTS_RULE = (
    "For a core the support matrix records at `check_level: reduced`, that same closure change owes only the first of those three: its netlist comparison is still measured and recorded exactly as the rule above says, and the RBF reproduction, the timing and seal gate and the HIL are not expected of it. A netlist that is not byte-identical puts that core back under the full rule, as does any change that touches the core's own RTL, programs, toolchain lock or placement recipe, and as does any change that ships it. The levels are derived in `docs/support-matrix.py` from the quality ladder in `docs/plans/forward-plan.md` and are listed in [the support matrix](docs/support-matrix.md): they say which cores a sweep is not about, and they never lower a gate on work being done to a core, which the rule above this one still forbids. (#1863, accepted 2026-11-15)"
)
AS_OF = '2026-10-29'
# Main's first-parent tip at the end of AS_OF. Keep the history snapshot fixed
# so later merges with backdated author dates cannot change the matrix.
AS_OF_COMMIT = '8f06961a9ec899963eda280c96af4d7149feadcb'
WINDOW_START = '2026-08-30'
RECENT_CUTOFF = '2026-10-16'
MEDIA_GENS = frozenset({'live', 'linked-rom', 'old', 'none', 'sim', 'diagnostic'})
TIER_ROLES = frozenset({'firmware', 'shared', 'demo', 'reference', 'bring-up', 'play'})
OVERRIDE_REASON = 'Deano 2026-10-29'
# The rows that decision set a tier for: the overrides in the AS_OF_COMMIT
# matrix. A row added later takes its tier from its role and signals; it cannot
# cite a decision that did not name it.
OVERRIDE_IDS = frozenset({
    'fes.coleco', 'fes.c64-ntsc', 'fes.spectrum', 'fes.spectrum128',
    'fes.spectrum-plus3', 'fes.pentagon', 'fes.atari-st', 'fes.atari-ste',
})
VARIANT_KINDS = frozenset({'model', 'rom'})
ROLE_TIER = {
    'firmware': 'firmware',
    'shared': 'shared',
    'demo': 'demo',
    'reference': 'reference',
    'bring-up': 'bring-up',
}


def label_tokens(label: str) -> list[str]:
    start = label.find('(')
    end = label.rfind(')')
    if start < 0 or end <= start:
        return []
    return [part.strip() for part in label[start + 1:end].split(',') if part.strip()]


def derive_tier(row: dict) -> str:
    """Tier from role and signals. Catalog standing and overrides are not inputs."""
    role = row['tier_role']
    if role in ROLE_TIER:
        return ROLE_TIER[role]
    rtl = (row.get('signals') or {}).get('last_rtl_change')
    media = (row.get('signals') or {}).get('media_gen')
    if media == 'old' and rtl and rtl >= RECENT_CUTOFF:
        return 'unresolved'
    if rtl and rtl >= RECENT_CUTOFF:
        return 'current'
    if rtl and rtl >= WINDOW_START:
        return 'aging'
    return 'stale'


# A level-two ATX heading as CommonMark defines it: up to three leading
# spaces, then exactly two hashes, then whitespace or the end of the line, and
# optionally a closing hash sequence. `##Tiers` is ordinary text, not a
# heading, and `## Tiers ##` is the closed form of the same heading.
HEADING2 = re.compile(r'^ {0,3}##(?!#)(?:[ \t]+(.*?))?[ \t]*$')
# A section ends at any heading of its own level or above, so a level-two
# section ends at `#` as well as at `##`.
HEADING_UPTO2 = re.compile(r'^ {0,3}#{1,2}(?!#)(?:[ \t]+.*?)?[ \t]*$')
HEADING_CLOSE = re.compile(r'[ \t]+#+$')
# A Setext heading is a paragraph line underlined with `=` or `-`, so the
# heading is the line ABOVE the underline and a section ends before it, not
# after it. Boundary detection has to be permissive like this, because missing
# a boundary folds a later section into this one and fails open. Identifying
# `## Tiers` stays strict ATX on purpose: if the plan were ever rewritten in
# Setext form the heading simply is not found, which fails closed with an
# error naming the section.
SETEXT_UNDERLINE = re.compile(r'^ {0,3}(?:=+|-+)[ \t]*$')
LIST_ITEM = re.compile(r'^ {0,3}[-*+] +')
# A fenced code block holds example Markdown, not Markdown: a `## Tiers` inside
# one is neither a heading to read nor a second heading to complain about. This
# repository's docs are full of fenced examples, so blanking fences keeps a
# legitimate example from failing the build as well as from satisfying it.
FENCE = re.compile(r'^ {0,3}(?P<fence>`{3,}|~{3,})(?P<info>.*)$')


def outside_markdown(lines: list[str]) -> list[str]:
    """Blank fenced blocks and HTML comments, preserving line indices.

    The rule and ladder scanners consume Markdown, not examples or commented
    text. Blanking rather than dropping keeps every index aligned with the
    list-item walk. Fence and comment state are tracked together so fence
    markers inside comments, and comment markers inside fences, stay inert.
    """
    out = []
    fence = None
    comment = False
    for line in lines:
        found = FENCE.match(line)
        if fence is not None:
            # A closing fence is the same character, at least as long, info-free.
            closing = (
                found
                and found.group('fence')[0] == fence[0]
                and len(found.group('fence')) >= len(fence)
                and not found.group('info').strip()
            )
            out.append('')
            if closing:
                fence = None
            continue

        # A backtick fence's info string may not contain a backtick; a tilde
        # fence's may contain anything. Fence openers inside comments are text.
        if not comment and found and not (
            found.group('fence')[0] == '`' and '`' in found.group('info')
        ):
            fence = found.group('fence')
            out.append('')
            continue

        visible = []
        cursor = 0
        while cursor < len(line):
            if comment:
                end = line.find('-->', cursor)
                if end < 0:
                    break
                visible.append(' ')
                cursor = end + 3
                comment = False
                continue
            start = line.find('<!--', cursor)
            if start < 0:
                visible.append(line[cursor:])
                break
            visible.append(line[cursor:start])
            visible.append(' ')
            cursor = start + 4
            comment = True
        out.append(''.join(visible))
    return out


def heading2(line: str) -> str | None:
    """The text of a level-two heading, or None if this is not one."""
    found = HEADING2.match(line)
    if not found:
        return None
    return HEADING_CLOSE.sub('', found.group(1) or '').strip()


def ends_section(line: str) -> bool:
    """Whether this ATX heading line closes a level-two section."""
    return HEADING_UPTO2.match(line) is not None


def setext_underline(line: str) -> bool:
    """Whether this line underlines the paragraph above it into a heading."""
    return SETEXT_UNDERLINE.match(line) is not None


def take_until_heading(lines: list[str]) -> list[str]:
    """`lines` up to the next heading of level one or two, ATX or Setext.

    A Setext underline makes a heading of the line before it, so that line is
    dropped as well: it is the heading, not part of this section.
    """
    body: list[str] = []
    for line in lines:
        if ends_section(line):
            break
        if setext_underline(line) and body and body[-1].strip():
            body.pop()
            break
        body.append(line)
    return body


def ladder_section(text: str) -> str | None:
    """The forward plan's own Tiers section, flattened.

    The heading has to be that heading exactly and appear once: a section
    renamed `## Tiers (superseded)` beside a new one would otherwise keep
    answering for the ladder.
    """
    lines = outside_markdown(text.splitlines())
    wanted = LADDER_HEADING.removeprefix('## ')
    starts = [i for i, line in enumerate(lines) if heading2(line) == wanted]
    if len(starts) != 1:
        return None
    body = take_until_heading(lines[starts[0] + 1:])
    return ' '.join(' '.join(body).split())


def markdown_list_item(lines: list[str], index: int) -> str | None:
    """The whole list item that line `index` is part of, flattened.

    A bullet may be wrapped over continuation lines, so comparing only the
    physical line holding the citation would reject a formatting-only edit.
    """
    start = index
    while start >= 0 and not LIST_ITEM.match(lines[start]):
        if not lines[start].strip() or ends_section(lines[start]):
            return None
        start -= 1
    if start < 0:
        return None
    item = [LIST_ITEM.sub('', lines[start])]
    for line in lines[start + 1:]:
        if not line.strip() or LIST_ITEM.match(line) or ends_section(line):
            break
        if setext_underline(line):
            # The line before it was a heading, not part of this item.
            item.pop()
            break
        item.append(line)
    return ' '.join(' '.join(item).split())


def derive_check_level(row: dict) -> str:
    """Proposed per-change evidence level. From the role and the quality ladder.

    Shared RTL is checked through the packages that embed it; a row with no
    built artifact has nothing to check; bootstrap firmware always carries its
    own evidence. A known reduced ladder placement carries reduced evidence;
    missing or unknown placements fail closed at full evidence until classified.
    """
    if row['tier_role'] == 'shared':
        return 'via-consumer'
    if row['tier_role'] == 'reference' or row['tier'] == 'bring-up-queued':
        return 'none'
    if row['tier_role'] == 'firmware':
        return 'full'
    quality = row.get('quality_tier')
    if quality == '1':
        return 'full'
    if quality in QUALITY_TIER_IDS:
        return 'reduced'
    return 'full'


def _git(root: Path, *args: str) -> str:
    return subprocess.run(['git', '-C', str(root), *args], check=True,
                          capture_output=True, text=True).stdout


def owned_rtl(root: Path, row: dict) -> tuple[str, str, str] | None:
    """Newest owned-RTL commit in the window for a shared row, as tier_rules defines it.

    Owned: the subject names the core, or the core holds at least half of the
    commit's RTL paths and at least two files. A one-file edit holding less
    than half of another commit's RTL paths is never owned. Returns
    (full sha, author date, subject), or None.
    """
    name = row['id'].removeprefix('fes.').lower()
    log = _git(root, 'log', AS_OF_COMMIT, '--format=%H%x00%as%x00%s', '--', *row['paths'])
    for line in log.splitlines():
        sha, date, subject = line.split('\0', 2)
        if not WINDOW_START <= date <= AS_OF:
            continue
        files = _git(root, 'show', '--format=', '--name-only', sha).split()
        rtl = [path for path in files if '/rtl/' in path]
        mine = [path for path in rtl if any(path.startswith(prefix + '/') for prefix in row['paths'])]
        half = 2 * len(mine) >= len(rtl)
        if len(mine) == 1 and not half:
            continue
        if name in subject.lower() or (half and len(mine) >= 2):
            return sha, date, subject
    return None


def effective_tier(row: dict) -> str:
    """Displayed tier. A recorded override replaces the derived result."""
    override = row.get('tier_override')
    if override:
        return override['tier']
    return derive_tier(row)


def load_json(root: Path):
    return json.loads((root / DATA).read_text())


def cell(text: str) -> str:
    return ' '.join(text.replace('|', '/').split())


def repo_href(path: str) -> str:
    if path.startswith('docs/'):
        return path[len('docs/'):]
    return '../' + path


def de10_cell(row: dict) -> str:
    if row.get('primary_toolchain') == 'quartus' and row['board'] == 'de10':
        return 'Quartus'
    if row['board'] == 'de10':
        return 'OSS'
    return '—'


def de25_core_ids(root: Path) -> set[str]:
    """Registered DE25 recipes and the model IDs exposed by DE25 producers.

    Some development producers (notably pc386) are not yet in the parent
    registry. Machine producer declarations are parsed, not imported, so a
    documentation check never runs build-tool code.
    """
    registered, producers = de25_recipe_ids(root)
    return registered | {core for ids in producers.values() for core in ids}


def de25_registered_ids(root: Path) -> set[str]:
    """DE25 core IDs a registered recipe produces, its producer's models included."""
    registered, producers = de25_recipe_ids(root)
    return registered | {core for base, ids in producers.items() if base in registered for core in ids}


def de25_recipe_ids(root: Path) -> tuple[set[str], dict[str, set[str]]]:
    """Registered DE25 recipe IDs, and each machine producer's base and model IDs."""
    recipes = tomllib.loads((root / ROOT_FILES['recipes']).read_text())['recipes']
    registered = {r['core_id'] for r in recipes if r.get('board') == 'de25-nano'}
    scripts = {r.get('producer_script'): r['core_id'] for r in recipes if r.get('board') == 'de25-nano'}
    producers: dict[str, set[str]] = {}
    for path in (root / DE25 / 'producers').glob('build_*_package.py'):
        tree = ast.parse(path.read_text(), filename=str(path))
        for node in tree.body:
            # A producer without a Machine names each model's core ID in a
            # literal MODEL_CORE_IDS; its base is the recipe that runs it.
            if isinstance(node, ast.Assign) and any(
                isinstance(target, ast.Name) and target.id == 'MODEL_CORE_IDS' for target in node.targets
            ):
                try:
                    models = ast.literal_eval(node.value)
                except ValueError as error:
                    raise ValueError(f'{path}: producer core IDs must be literal') from error
                base = scripts.get(path.relative_to(root / 'sources/misteross').as_posix())
                if base is None or not isinstance(models, dict) or not all(
                    isinstance(name, str) and isinstance(core, str) for name, core in models.items()
                ) or base not in models.values():
                    raise ValueError(f'{path}: malformed producer core IDs')
                producers.setdefault(base, set()).update(models.values())
                continue
            if not isinstance(node, ast.Assign) or not any(
                isinstance(target, ast.Name) and target.id == 'MACHINE' for target in node.targets
            ):
                continue
            call = node.value
            if not isinstance(call, ast.Call) or not isinstance(call.func, ast.Name) or call.func.id != 'Machine':
                raise ValueError(f'{path}: cannot read MACHINE producer declaration')
            args = {arg.arg: arg.value for arg in call.keywords}
            try:
                core_id = ast.literal_eval(args['core_id'])
                models = ast.literal_eval(args['model_core_ids']) if 'model_core_ids' in args else {}
                descriptions = ast.literal_eval(args['descriptions'])
            except (KeyError, ValueError, TypeError) as error:
                raise ValueError(f'{path}: producer core IDs must be literal') from error
            if not isinstance(core_id, str) or not isinstance(descriptions, dict) or not isinstance(models, dict) or not all(
                isinstance(name, str) and isinstance(core, str) for name, core in models.items()
            ) or not models.keys() <= descriptions.keys():
                raise ValueError(f'{path}: malformed producer core IDs')
            producers.setdefault(core_id, set()).update({core_id, *models.values()})
    return registered, producers


def de25_cell(rows: list[dict], core_ids: set[str]) -> str:
    available = [row['id'] for row in rows if row['id'] in core_ids]
    if not available:
        return '—'
    if len(available) == len(rows):
        return 'Quartus'
    return 'Quartus (' + ', '.join(available) + ' only)'


def detail_cell(row: dict) -> str:
    path, title = DETAILS[row['id']]
    return f'[{title}]({repo_href(path)})'


def render(data: dict, de25_ids: set[str]) -> str:
    lines = [
        '<!-- Generated from docs/support-matrix.json by docs/support-matrix.py. Edit the JSON, then run python3 docs/support-matrix.py --write -->',
        '',
        '# Core support matrix',
        '',
        'Short view of cores, boards and toolchains. Locks, evidence, feature notes and the full policy wording stay in [`support-matrix.json`](support-matrix.json). Edit that file, then run `python3 docs/support-matrix.py --write`.',
        '',
        'Package ABI and standing: [core status](core-status.md). Build steps: [misteross cores](../sources/misteross/docs/cores.md).',
        '',
        '## Legend',
        '',
        f'Tiers are derived from role and media signals in the JSON and an owned-RTL activity snapshot as of {AS_OF}. Role, media and dated kit notes may be updated after that snapshot. Catalog standing is recorded and is not a tier. Owned RTL is a commit that changes that core\'s `rtl/` and names the core, or that core holds at least half of the commit\'s RTL files and at least two files. A one-file edit inside another core\'s commit does not count. A recorded override from {OVERRIDE_REASON} replaces the derived tier.',
        '',
        'Coleco is Aging: work toward Current is in progress and still needs work. Spectrum and Atari ST stay Current; their kit HIL pass on the latest RTL is pending and expected soon. C64 NTSC and Atari STE are Bring-up (queued).',
        '',
        '| Tier | Meaning |',
        '| --- | --- |',
    ]
    for tier in data['tiers']:
        lines.append(f"| {cell(tier['label'])} | {cell(tier['meaning'])} |")
    lines += [
        '',
        f'**DE10-Nano** (MiSTer, Cyclone V) **OSS** is Yosys + nextpnr-mistral, the installed toolchain. i386, pc386 and PC/XT are {QUARTUS_PRIMARY} ({POLICY_CITE}), and so is the ZX81 family ({ZX81_POLICY_CITE}, where nextpnr closure is hard). nextpnr builds there are advisory; a miss is filed as a nextpnr issue, not a blocker. A dash means this row has no DE10-Nano bitstream. i386 is a CPU spike with no board shell of its own; the sealed pc386 development package runs on the DE10-Nano.',
        '',
        f'**DE25-Nano** (Agilex 5) follows {DE25_CELL} ({POLICY_CITE}). Quartus marks a registered DE25 recipe or a development producer profile; a dash means neither is present. A group with only some profiles names those core IDs. A producer is not hardware acceptance. Agilex 5 has no OSS reverse-engineering.',
        '',
        '`oss` and `quartus` are the Debian-style labels in [Quartus-built cores](design/quartus-cores.md). Both labelled builds ship only when results differ by the 15% rule. No registered recipe ships both today. Bluetooth and mesh are host services, so they are not columns.',
        '',
        f'ColecoVision still uses the old media handling. Its example arcade room shows an empty-library status when no matching titles are available. Updating it is low priority and is folded into the wider Coleco work, including Adam support ({POLICY_CITE}).',
        '',
        'Atari ST is still the only optional recipe (`FES_SKIP_OPTIONAL_CORES`). That flag is not its tier.',
        '',
        '## Cores',
        '',
        '| Core | Tier | DE10-Nano | DE25-Nano | Features | Details |',
        '| --- | --- | --- | --- | --- | --- |',
    ]
    labels = {tier['id']: tier['label'] for tier in data['tiers']}
    groups = {cid: group for group in data.get('display_groups') or [] for cid in group['ids']}
    emitted = set()
    for row in data['cores']:
        group = groups.get(row['id'])
        if group:
            if group['ids'][0] != row['id'] or row['id'] in emitted:
                continue
            emitted.add(row['id'])
            members = [by for by in data['cores'] if by['id'] in group['ids']]
            lines.append('| ' + ' | '.join((
                cell(group['label']),
                labels[members[0]['tier']],
                de10_cell(members[0]),
                de25_cell(members, de25_ids),
                feature_union(group['ids']),
                detail_cell(members[0]),
            )) + ' |')
            continue
        lines.append('| ' + ' | '.join((
            cell(row.get('display') or row['label']),
            labels[row['tier']],
            de10_cell(row),
            de25_cell([row], de25_ids),
            HIGHLIGHTS[row['id']],
            detail_cell(row),
        )) + ' |')
    lines += [
        '',
        '## Release scope',
        '',
        'The release classifications below remain v1, v2 and held back. Tenfoot Home, first-run setup, the Systems room and the core catalog show the planned v1 and v2 cores by default, including PC/XT and PC 386. Show all cores adds held-back cores for development and HIL. Visibility does not change release scope or quality tier, and it does not mean the exact release package has passed kit HIL.',
        '',
    ]
    for scope, title in RELEASE_SCOPES.items():
        names = [row['label'] for row in data['cores'] if row.get('release') == scope]
        lines.append(f"- **{title}:** {', '.join(names)}")
    lines += render_de25_progress(data)
    lines += render_check_policy(data)
    lines += [
        '',
        '## Open',
        '',
        'These cells are still open. The wording is in [`support-matrix.json`](support-matrix.json).',
        '',
    ]
    for item in data['unverified']:
        lines.append(f"- {item['where']} — {item['cell']}")
    lines += ['', '## Needs Deano', '']
    for item in data.get('needs_deano') or []:
        lines.append(f"- {item}")
    lines.append('')
    return '\n'.join(lines)


def render_de25_progress(data: dict) -> list[str]:
    """Per-cell DE25 state for the tier 1 machines (forward-plan phase 4)."""
    progress = data['de25_tier1']
    labels = {row['id']: row['label'] for row in data['cores']}
    lines = ['', '## DE25 tier 1 progress', '']
    lines += [paragraph for note in progress['note'] for paragraph in (cell(note), '')]
    lines += ['| DE25 state | Meaning |', '| --- | --- |']
    for state in progress['states']:
        lines.append(f"| {state['id']} | {cell(state['meaning'])} |")
    lines += ['', '| Machine | DE25 state | Issues |', '| --- | --- | --- |']
    for machine in progress['machines']:
        by_state: dict[str, list[str]] = {}
        for core_id, state in machine['cells'].items():
            by_state.setdefault(state, []).append(labels[core_id])
        states = '; '.join(
            f"{state['id']}: {', '.join(by_state[state['id']])}"
            for state in progress['states'] if state['id'] in by_state
        )
        issues = ', '.join(f'#{n}' for n in machine['issues']) or '—'
        lines.append(f"| {cell(machine['label'])} | {states} | {issues} |")
    lines.append('')
    for machine in progress['machines']:
        lines.append(
            f"- **{machine['label']}.** Proven on Kit D25: {cell(machine['proven'])} "
            f"Missing for tier 1: {cell(machine['missing'])}"
        )
    return lines


def validate_de25_progress(root: Path, data: dict, by_id: dict) -> list[str]:
    """Every DE25 tier 1 cell is recorded once, and its state matches the producers.

    A cell with no DE25 producer must say none. builds needs a DE25 producer.
    sealed and later need a registered DE25 recipe and the exact package that
    passed the Kit D25 smoke, per an in-repo receipt for that core. kit-accepted
    and released also need a per-core acceptance receipt for the same package,
    since they claim conformance and the corpus.
    """
    progress = data.get('de25_tier1')
    if not progress:
        return ['support-matrix.json has no de25_tier1 block']
    errors = []
    states = [state.get('id') for state in progress.get('states') or []]
    if states != list(DE25_STATES):
        errors.append(f'de25_tier1 states must be {", ".join(DE25_STATES)} in that order')
    if not progress.get('note'):
        errors.append('de25_tier1 has no note')
    try:
        built = de25_core_ids(root)
        registered = de25_registered_ids(root)
    except (OSError, KeyError, ValueError, SyntaxError) as error:
        return errors + [f'DE25 producers are unreadable: {error}']
    tier1 = {row['id'] for row in data['cores'] if row.get('quality_tier') == '1'}
    seen: set[str] = set()
    for machine in progress.get('machines') or []:
        label = machine.get('label') or '<unlabelled>'
        for key in ('proven', 'missing'):
            if not machine.get(key):
                errors.append(f'de25_tier1 {label} has no {key} text')
        if not isinstance(machine.get('issues'), list) or not all(
            isinstance(n, int) for n in machine.get('issues') or []
        ):
            errors.append(f'de25_tier1 {label} issues must be a list of issue numbers')
        for core_id, state in (machine.get('cells') or {}).items():
            if core_id in seen:
                errors.append(f'de25_tier1 records {core_id} twice')
            seen.add(core_id)
            if core_id not in by_id:
                errors.append(f'de25_tier1 {core_id} has no matrix row')
            if state not in DE25_STATES:
                errors.append(f'de25_tier1 {core_id} state {state!r} is not a DE25 state')
                continue
            rank = DE25_STATES.index(state)
            if core_id not in built and state != 'none':
                errors.append(f'de25_tier1 {core_id} says {state} but no DE25 producer builds it')
            if core_id in built and state == 'none':
                errors.append(f'de25_tier1 {core_id} says none but a DE25 producer builds it')
            if rank >= DE25_STATES.index('sealed'):
                if core_id not in registered:
                    errors.append(f'de25_tier1 {core_id} says {state} without a registered DE25 recipe')
                errors += de25_package_errors(
                    root, core_id, state, (machine.get('packages') or {}).get(core_id),
                    acceptance=rank >= DE25_STATES.index('kit-accepted'),
                    release=rank >= DE25_STATES.index('released'))
    for core_id in sorted(tier1 - seen):
        errors.append(f'de25_tier1 has no cell for tier 1 core {core_id}')
    for core_id in sorted(seen - tier1):
        errors.append(f'de25_tier1 records {core_id}, which is not tier 1')
    return errors


def de25_package_errors(root: Path, core_id: str, state: str, package, *,
                        acceptance: bool = False, release: bool = False) -> list[str]:
    """sealed and later name the exact package that passed on Kit D25.

    The package SHA-256 comes with an in-repo JSON smoke receipt (`evidence`)
    for that core, that package and Kit D25 with a PASS verdict, so neither a
    rebuilt package nor another core's receipt can stand in for it. With
    `acceptance`, an `acceptance` receipt for the same core and package must
    also record conformance and corpus PASS, and persistence PASS for a core
    that declares a save path. With `release`, a `release` receipt for the
    same core and package must name the DE25 release tag and the DE10 tag it
    was cut from, and they must be the same tag.
    """
    if not isinstance(package, dict):
        return [f'de25_tier1 {core_id} says {state} without the package that ran on Kit D25']
    sha = package.get('sha256')
    if not isinstance(sha, str) or len(sha) != 64 or any(c not in '0123456789abcdef' for c in sha):
        return [f'de25_tier1 {core_id} package sha256 is not a lowercase SHA-256']
    expected = {'kit_serial': DE25_KIT_SERIAL, 'core_id': core_id, 'package_sha256': sha, 'verdict': 'PASS'}
    errors = de25_receipt_errors(root, core_id, 'smoke', package.get('evidence'), expected)
    if acceptance:
        accepted = {**expected, 'conformance': 'PASS', 'corpus': 'PASS'}
        if core_id in DE25_PERSISTENT:
            accepted['persistence'] = 'PASS'
        errors += de25_receipt_errors(root, core_id, 'acceptance', package.get('acceptance'), accepted)
    if release:
        record = package.get('release')
        released = {'core_id': core_id, 'package_sha256': sha, 'board': 'de25-nano'}
        errors += de25_receipt_errors(root, core_id, 'release', record, released)
        receipt = de25_receipt(root, record)
        if isinstance(receipt, dict):
            tag = receipt.get('tag')
            if not isinstance(tag, str) or not tag or receipt.get('de10_tag') != tag:
                errors.append(f'de25_tier1 {core_id} release receipt {record} does not name one tag shared with DE10')
    return errors


def de25_receipt(root: Path, record):
    """The parsed in-repo receipt, or None when it is not one."""
    try:
        path = (root / record).resolve()
        if Path(record).is_absolute() or not path.is_relative_to(root.resolve()):
            return None
        return json.loads(path.read_text())
    except (TypeError, OSError, ValueError):
        return None


def de25_receipt_errors(root: Path, core_id: str, kind: str, record, expected: dict) -> list[str]:
    """A committed JSON receipt under the repository whose fields match `expected`."""
    if not isinstance(record, str) or not record.endswith('.json'):
        return [f'de25_tier1 {core_id} {kind} receipt is missing or not JSON: {record}']
    base = root.resolve()
    path = (root / record).resolve()
    if Path(record).is_absolute() or not path.is_relative_to(base):
        return [f'de25_tier1 {core_id} {kind} receipt is outside the repository: {record}']
    if not path.is_file():
        return [f'de25_tier1 {core_id} {kind} receipt is missing or not JSON: {record}']
    try:
        receipt = json.loads(path.read_text())
    except ValueError as error:
        return [f'de25_tier1 {core_id} {kind} receipt {record} is unreadable: {error}']
    if not isinstance(receipt, dict):
        return [f'de25_tier1 {core_id} {kind} receipt {record} is not an object']
    return [
        f'de25_tier1 {core_id} {kind} receipt {record} has {key} {receipt.get(key)!r}, expected {value!r}'
        for key, value in expected.items() if receipt.get(key) != value
    ]


def render_check_policy(data: dict) -> list[str]:
    """The quality ladder and the proposed per-change evidence level."""
    policy = data['check_policy']
    heading = CHECK_HEADINGS[policy['status']]
    lines = ['', f'## {heading}', '']
    lines += [paragraph for note in policy['note'] for paragraph in (cell(note), '')]
    lines += [
        '| Quality tier | Meaning |',
        '| --- | --- |',
    ]
    for item in policy['quality_tiers']:
        lines.append(f"| {cell(item['label'])} | {cell(item['meaning'])} |")
    lines += ['', '| Checks | Expected evidence |', '| --- | --- |']
    for item in policy['levels']:
        lines += table_entry_rows(item['label'], item['meaning'])
    lines.append('')
    for item in policy['quality_tiers']:
        names = [row['label'] for row in data['cores'] if row.get('quality_tier') == item['id']]
        lines.append(f"- **{item['label']}:** {', '.join(names) or 'none'}")
    lines.append('')
    for item in policy['levels']:
        names = [row['label'] for row in data['cores'] if row.get('check_level') == item['id']]
        lines.append(f"- **{item['label']} checks:** {', '.join(names) or 'none'}")
    return lines


def table_entry_rows(label: str, meaning: str) -> list[str]:
    """Keep long table meanings readable without exceeding the row limit."""
    label = cell(label)
    meaning = cell(meaning)

    def row(row_label: str, text: str) -> str:
        return f'| {row_label} | {text} |'

    if len(row(label, meaning)) <= HUMAN_TABLE_ROW_LIMIT:
        return [row(label, meaning)]

    chunks: list[str] = []
    sentences = re.split(r'(?<=[.!?])\s+(?=[A-Z`])', meaning)
    for sentence in sentences:
        current_label = label if not chunks else ''
        if len(row(current_label, sentence)) <= HUMAN_TABLE_ROW_LIMIT:
            if chunks and len(row('', chunks[-1] + ' ' + sentence)) <= HUMAN_TABLE_ROW_LIMIT:
                chunks[-1] += ' ' + sentence
            else:
                chunks.append(sentence)
            continue

        for word in sentence.split():
            current_label = label if not chunks else ''
            if chunks and len(row(current_label, chunks[-1] + ' ' + word)) <= HUMAN_TABLE_ROW_LIMIT:
                chunks[-1] += ' ' + word
            elif len(row(current_label, word)) <= HUMAN_TABLE_ROW_LIMIT:
                chunks.append(word)
            else:
                raise ValueError(f'table entry word is too long for row: {word!r}')

    return [row(label if index == 0 else '', chunk) for index, chunk in enumerate(chunks)]


def feature_union(ids: list[str]) -> str:
    """Group feature cell. A feature that only some models have is marked (some);
    the row's JSON features text says which."""
    order = ('tape', 'disk', 'cart', 'pad', 'keys', 'mouse', 'HDMI', 'sim')
    holders = {}
    for core_id in ids:
        for word in HIGHLIGHTS[core_id].split(', '):
            if word != '—':
                holders[word] = holders.get(word, 0) + 1
    chosen = [word if holders[word] == len(ids) else word + ' (some)'
              for word in order if word in holders]
    return ', '.join(chosen) if chosen else '—'


# The tool that elaborates a core's logic, and the Quartus edition and device
# family pairs it permits. scripts/recipes.py holds the same table for the registry.
FRONT_ENDS = {'yosys': (('lite', 'cyclonev'), ('pro', 'agilex5')),
              'quartus-lite': (('lite', 'cyclonev'),),
              'quartus-pro': (('pro', 'agilex5'),)}


def _pins(path: Path) -> dict:
    data = tomllib.loads(path.read_text())
    tools = data['tool']
    return {name: tools[name]['commit'][:8] for name in ('yosys', 'mistral', 'nextpnr')}


RELEASE_SCOPES = {'v1': 'v1', 'v2': 'v2', 'held-back': 'Held back'}


def release_row(row: dict) -> bool:
    """A package row other than the idle menu records its release scope."""
    return row['id'].startswith('fes.') and row['id'] != 'fes.menu'


def validate(root: Path, data: dict) -> list[str]:
    errors = []
    recipes = {
        row['core_id']: row
        for row in tomllib.loads((root / ROOT_FILES['recipes']).read_text())['recipes']
        if row.get('board', 'de10-nano') == 'de10-nano'
    }
    library = {
        row['core_id']: row['standing']
        for row in tomllib.loads((root / ROOT_FILES['library']).read_text())['cores']
    }
    profile = tomllib.loads((root / ROOT_FILES['profile']).read_text())
    image_ids = {row['core_id'] for row in profile['fpga_packages']}
    image_text = (root / ROOT_FILES['image_inputs']).read_text()
    de10 = (root / ROOT_FILES['de10_readme']).read_text()
    if DE10_DEVICE not in de10:
        errors.append(f'{ROOT_FILES["de10_readme"]} no longer names {DE10_DEVICE}')
    if not (root / 'sources/misteross/boards/de10nano').is_dir():
        errors.append('sources/misteross/boards/de10nano is missing')

    tier_ids = {tier['id'] for tier in data['tiers']}
    rows = data['cores']
    ids = [row['id'] for row in rows]
    if len(ids) != len(set(ids)):
        errors.append('duplicate core ids in support-matrix.json')
    by_id = {row['id']: row for row in rows}

    for core_id, recipe in recipes.items():
        row = by_id.get(core_id)
        if row is None:
            errors.append(f'recipe core {core_id} has no matrix row')
            continue
        if row.get('recipe') is not True:
            errors.append(f'{core_id} is a recipe but the matrix says recipe is false')
        if bool(recipe.get('optional', False)) != bool(row.get('optional')):
            errors.append(f'{core_id} optional flag does not match config/core-recipes.toml')
        if recipe.get('quartus_role') != row.get('quartus_role'):
            errors.append(f'{core_id} quartus_role does not match config/core-recipes.toml')
        if recipe.get('gpu_router') != row.get('recipe_gpu_router'):
            errors.append(f'{core_id} gpu_router does not match config/core-recipes.toml')
        if recipe.get('producer_script') != row.get('producer_script'):
            errors.append(f'{core_id} producer_script does not match config/core-recipes.toml')
        producer = root / 'sources/misteross' / recipe['producer_script']
        if not producer.is_file():
            errors.append(f'{core_id} producer is missing: {producer}')
        lock = root / 'sources/misteross' / recipe['lock_path']
        recorded = row.get('quartus_lock' if recipe.get('toolchain') == 'quartus' else 'oss_lock') or {}
        if recorded.get('path') != str(Path('sources/misteross') / recipe['lock_path']):
            errors.append(f'{core_id} lock path does not match config/core-recipes.toml')
        elif lock.is_file() and recipe.get('toolchain') == 'quartus':
            descriptor = tomllib.loads(lock.read_text()).get('quartus', {})
            if descriptor.get('version') != recipe['quartus']['version']:
                errors.append(f'{core_id} Quartus version differs from its lock')
            # The front end selects the edition and device family, and the lock
            # holds the pair the installed Quartus is authenticated against.
            for field in ('edition', 'device_family'):
                if descriptor.get(field) != recipe['quartus'].get(field):
                    errors.append(f'{core_id} Quartus {field} differs from its lock')
            front_end = recipe.get('front_end')
            pair = (recipe['quartus'].get('edition'), recipe['quartus'].get('device_family'))
            if not isinstance(front_end, str) or pair not in FRONT_ENDS.get(front_end, ()):
                errors.append(f'{core_id} front end does not match its Quartus edition and device family')
        elif lock.is_file():
            pins = _pins(lock)
            for name, pin in pins.items():
                if recorded.get(name) != pin:
                    errors.append(f'{core_id} {name} pin {recorded.get(name)} != lock {pin}')
        else:
            errors.append(f'{core_id} lock file is missing: {lock}')

    for row in rows:
        if release_row(row) and row.get('release') not in RELEASE_SCOPES:
            errors.append(f"{row['id']} release {row.get('release')!r} is not one of {', '.join(RELEASE_SCOPES)}")
        if not release_row(row) and 'release' in row:
            errors.append(f"{row['id']} is not a release package but records release")
        if row['tier'] not in tier_ids:
            errors.append(f"{row['id']} uses unknown tier {row['tier']}")
        if row['board'] not in BOARDS:
            errors.append(f"{row['id']} uses unknown board class {row['board']}")
        if row.get('recipe') is True and row['id'] not in recipes:
            errors.append(f"{row['id']} claims a recipe that is not in config/core-recipes.toml")
        if row.get('recipe') is not True and row['id'] in recipes:
            errors.append(f"{row['id']} is registered but recipe is not true")
        standing = row.get('library_standing')
        if standing != library.get(row['id']):
            errors.append(
                f"{row['id']} library standing {standing!r} != {library.get(row['id'])!r}"
            )
        lock = row.get('oss_lock')
        if lock:
            path = root / lock['path']
            if not path.is_file():
                errors.append(f"{row['id']} lock missing: {lock['path']}")
            else:
                pins = _pins(path)
                for name, pin in pins.items():
                    if lock.get(name) != pin:
                        errors.append(f"{row['id']} {name} pin {lock.get(name)} != {pin}")
        elif not row.get('oss_note'):
            errors.append(f"{row['id']} needs oss_lock or oss_note")
        for path in row.get('paths') or []:
            if not (root / path).exists():
                errors.append(f"{row['id']} path missing: {path}")
        for path in row['evidence']:
            if not (root / path).exists():
                errors.append(f"{row['id']} evidence missing: {path}")
        if not row['evidence']:
            errors.append(f"{row['id']} has no evidence paths")

    claimed_image = {row['id'] for row in rows if row.get('in_bootstrap_image')}
    if claimed_image != image_ids:
        errors.append(f'bootstrap image ids {sorted(image_ids)} != matrix {sorted(claimed_image)}')
    for row in rows:
        pin = row.get('image_pin_path')
        if pin and pin not in image_text:
            errors.append(f"{row['id']} image pin {pin} is not in {ROOT_FILES['image_inputs']}")

    covered = set()
    named_rtl = set()
    rtl_root = 'sources/misteross/cores/fes-common/rtl'
    for row in rows:
        covered.update(row.get('covers') or [])
        for path in row.get('paths') or []:
            relative = Path(path)
            if relative.parent.as_posix() == rtl_root:
                named_rtl.add(relative.name)
    actual = {path.name for path in (root / CORES).iterdir() if path.is_dir()} - SKIP_CORE_DIRS
    missing = actual - covered
    extra = covered - actual
    if missing:
        errors.append('core directories missing from the matrix: ' + ', '.join(sorted(missing)))
    if extra:
        errors.append('matrix covers directories that are not cores: ' + ', '.join(sorted(extra)))
    rtl_dirs = {path.name for path in (root / rtl_root).iterdir() if path.is_dir()}
    if named_rtl != rtl_dirs:
        errors.append(
            'fes-common/rtl directories '
            f'missing {sorted(rtl_dirs - named_rtl)} extra {sorted(named_rtl - rtl_dirs)}'
        )

    for core_id in library:
        if core_id not in by_id:
            errors.append(f'library core {core_id} has no matrix row')

    claimed_primary = {row['id'] for row in rows if row.get('primary_toolchain') == 'quartus'}
    if claimed_primary != QUARTUS_PRIMARY_IDS:
        errors.append(
            'Quartus-primary rows '
            f'{sorted(claimed_primary)} != {sorted(QUARTUS_PRIMARY_IDS)}'
        )
    for core_id in sorted(QUARTUS_PRIMARY_IDS & set(by_id)):
        recorded = by_id[core_id].get('quartus') or ''
        if QUARTUS_PRIMARY not in recorded or not any(cite in recorded for cite in (POLICY_CITE, ZX81_POLICY_CITE)):
            errors.append(f'{core_id} JSON toolchain is missing the Quartus-primary policy')
    ids = {row['id'] for row in rows}
    if set(HIGHLIGHTS) != ids:
        errors.append(
            'highlight keys '
            f'missing {sorted(ids - set(HIGHLIGHTS))} extra {sorted(set(HIGHLIGHTS) - ids)}'
        )
    if set(DETAILS) != ids:
        errors.append(
            'detail keys '
            f'missing {sorted(ids - set(DETAILS))} extra {sorted(set(DETAILS) - ids)}'
        )
    if len(data['tiers']) != len(tier_ids):
        errors.append('duplicate tier ids')
    for row in rows:
        if row.get('tier_role') not in TIER_ROLES:
            errors.append(f"{row['id']} tier_role is missing or unknown")
        sig = row.get('signals') or {}
        if sig.get('as_of') != AS_OF or sig.get('window_start') != WINDOW_START or sig.get('recent_cutoff') != RECENT_CUTOFF:
            errors.append(f"{row['id']} signal window does not match the checker")
        if sig.get('media_gen') not in MEDIA_GENS:
            errors.append(f"{row['id']} media_gen is missing or unknown")
        if sig.get('catalog_weight') != 'weak':
            errors.append(f"{row['id']} catalog standing must stay a weak signal")
        if sig.get('catalog_standing') != row.get('library_standing'):
            errors.append(f"{row['id']} catalog signal does not match library_standing")
        derived = derive_tier(row)
        override = row.get('tier_override')
        if override:
            if override.get('reason') != OVERRIDE_REASON:
                errors.append(f"{row['id']} tier override reason is not {OVERRIDE_REASON}")
            if row['id'] not in OVERRIDE_IDS:
                errors.append(f"{row['id']} has a tier override, but {OVERRIDE_REASON} did not decide its tier")
            if override.get('tier') not in tier_ids:
                errors.append(f"{row['id']} tier override {override.get('tier')} is not a displayed tier")
            if not str(override.get('note') or '').strip():
                errors.append(f"{row['id']} tier override has no note")
            if row.get('tier') != override.get('tier'):
                errors.append(f"{row['id']} tier {row.get('tier')} != override {override.get('tier')}")
        elif row.get('tier') != derived:
            errors.append(f"{row['id']} tier {row.get('tier')} != derived {derived}")
        if derived == 'unresolved' and not override:
            errors.append(f"{row['id']} derives to unresolved and has no override")
        expected = effective_tier(row)
        flipped = dict(row)
        flipped['library_standing'] = 'supported' if row.get('library_standing') != 'supported' else 'experimental'
        flipped_sig = dict(sig)
        flipped_sig['catalog_standing'] = flipped['library_standing']
        flipped['signals'] = flipped_sig
        if derive_tier(flipped) != derived:
            errors.append(f"{row['id']} derived tier changes when catalog standing changes")
        if effective_tier(flipped) != expected:
            errors.append(f"{row['id']} displayed tier changes when catalog standing changes")
        hil = sig.get('hil_note')
        if hil and not (root / hil).is_file():
            errors.append(f"{row['id']} hil note is missing: {hil}")
        image_role = sig.get('image_role')
        if row.get('in_bootstrap_image') and image_role != 'bootstrap':
            errors.append(f"{row['id']} is in the bootstrap image but image_role is {image_role}")
        if not row.get('in_bootstrap_image') and image_role == 'bootstrap':
            errors.append(f"{row['id']} claims the bootstrap image")
    seen_group = []
    for group in data.get('display_groups') or []:
        members = [by_id[cid] for cid in group['ids'] if cid in by_id]
        if len(members) != len(group['ids']):
            errors.append(f"display group {group.get('label')} names an unknown core")
            continue
        tiers = {member['tier'] for member in members}
        boards = {de10_cell(member) for member in members}
        if len(tiers) != 1 or len(boards) != 1:
            errors.append(f"display group {group.get('label')} mixes tiers or DE10 cells")
        tokens = label_tokens(group.get('label') or '')
        named = set()
        for cid in group['ids']:
            if cid in seen_group:
                errors.append(f'{cid} is in two display groups')
            seen_group.append(cid)
            row_variant = by_id[cid].get('variant')
            if not row_variant:
                errors.append(f'{cid} is grouped but has no variant name')
            elif row_variant not in tokens:
                errors.append(f"{cid} variant {row_variant} is not in the group label")
            else:
                named.add(row_variant)
            for item in by_id[cid].get('variants') or []:
                name = item.get('name')
                kind = item.get('kind')
                if kind not in VARIANT_KINDS or not name:
                    errors.append(f'{cid} variant entry needs a name and kind')
                    continue
                named.add(name)
                if kind == 'rom' and name not in tokens:
                    errors.append(f'{cid} ROM variant {name} is not in the group label')
        for token in tokens:
            if token not in named:
                errors.append(f"{group.get('label')} lists {token} without a variant")
    for core_id, highlight in HIGHLIGHTS.items():
        if len(highlight) > 40 or '|' in highlight or '`' in highlight:
            errors.append(f'{core_id} highlight is not a short feature cell')
    for core_id, (path, _title) in DETAILS.items():
        if not (root / path).is_file():
            errors.append(f'{core_id} detail doc is missing: {path}')
    for row in rows:
        if row.get('tier_role') != 'shared' or not row.get('paths'):
            continue
        signals = row.get('signals') or {}
        try:
            owned = owned_rtl(root, row)
        except (OSError, subprocess.CalledProcessError) as error:
            errors.append(f"{row['id']} owned-RTL history is unreadable: {error}")
            continue
        recorded = signals.get('last_rtl_change')
        if owned is None:
            if recorded or signals.get('last_rtl_sha'):
                errors.append(f"{row['id']} records owned RTL {signals.get('last_rtl_sha')} but none qualifies in the window")
        else:
            recorded_sha = signals.get('last_rtl_sha') or ''
            recorded_subject = signals.get('last_rtl_subject')
            if (
                recorded != owned[1]
                or not recorded_sha
                or not owned[0].startswith(recorded_sha)
                or (recorded_subject and recorded_subject != owned[2])
            ):
                errors.append(
                    f"{row['id']} owned RTL is {owned[0]} on {owned[1]} ({owned[2]}), "
                    f"recorded {recorded_sha or '<missing>'} on "
                    f"{recorded or '<missing>'} ({recorded_subject or '<missing>'})"
                )
    try:
        rendered = render(data, de25_core_ids(root))
    except (IndexError, KeyError, TypeError, ValueError, SyntaxError) as error:
        rendered = None
        errors.append(f'human page cannot be rendered: {error}')
    if rendered is not None:
        if rendered.count(DE25_CELL) != 1:
            errors.append('DE25 policy line must appear once in the human page')
        if rendered.count(QUARTUS_PRIMARY) != 1:
            errors.append('Quartus-primary policy line must appear once in the human page')
        for phrase in (
            POLICY_CITE,
            'empty-library status',
            'Bring-up (queued)',
            'Spectrum (48K, 128K, +2, +2A/+3, Pentagon)',
            'C64 (NTSC)',
            'Atari ST (STE)',
        ):
            if phrase not in rendered:
                errors.append(f'human page is missing {phrase!r}')
        if 'Unresolved' in rendered:
            errors.append('human page still shows the Unresolved tier')
    if any(row['id'] == 'fes.spectrum-plus2' for row in rows):
        errors.append('fes.spectrum-plus2 is not a separate core')
    plus2 = next((
        item for item in (by_id.get('fes.spectrum128') or {}).get('variants') or []
        if item.get('name') == '+2'
    ), None)
    if not plus2 or plus2.get('kind') != 'rom':
        errors.append('fes.spectrum128 must record +2 as a ROM variant')
    matrix_text = json.dumps(data)
    for phrase in ('no distinct model', 'no plus2 model', 'has no model', 'Distinct model', 'lacks a model'):
        if (rendered is not None and phrase in rendered) or phrase in matrix_text:
            errors.append(f'support matrix still says {phrase!r}')
    if rendered is not None and ('toolchain.lock' in rendered or '## Evidence' in rendered):
        errors.append('human page still carries locks or an evidence table')
    for row in rows:
        lock = row.get('oss_lock') or {}
        for name in ('yosys', 'nextpnr', 'mistral'):
            pin = lock.get(name)
            if pin and rendered is not None and pin in rendered:
                errors.append(f"{row['id']} {name} pin leaked into the human page")
        if de10_cell(row) == 'Quartus' and row['id'] not in QUARTUS_PRIMARY_IDS:
            errors.append(f"{row['id']} DE10 cell says Quartus without the primary policy")
        if row['id'] in QUARTUS_PRIMARY_IDS and row['board'] == 'de10' and de10_cell(row) != 'Quartus':
            errors.append(f"{row['id']} DE10 cell should say Quartus")
    for item in data.get('unverified') or []:
        detail = item.get('detail') or ''
        if len(detail) > 80 and rendered is not None and detail[:80] in rendered:
            errors.append(f"open cell {item.get('cell')!r} still pastes its long detail")
    if rendered is not None:
        for line in rendered.splitlines():
            if line.startswith('| ') and not line.startswith('| ---') and len(line) > HUMAN_TABLE_ROW_LIMIT:
                errors.append(f'human table row is too long ({len(line)}): {line[:80]}')
    policy = '\n'.join(data.get('policy') or [])
    for phrase in (POLICY_CITE, QUARTUS_PRIMARY, DE25_CELL, 'empty-library status'):
        if phrase not in policy:
            errors.append(f'policy section is missing {phrase!r}')
    errors += validate_check_policy(root, data, by_id, rendered)
    errors += validate_de25_progress(root, data, by_id)
    coleco = by_id.get('fes.coleco') or {}
    coleco_notes = coleco.get('notes') or ''
    for phrase in (POLICY_CITE, 'empty-library status', 'low priority', 'Adam'):
        if phrase not in coleco_notes:
            errors.append(f'fes.coleco notes are missing {phrase!r}')
    return errors


def agents_rule_errors(text: str) -> list[str]:
    """Check the accepted rule is still in AGENTS.md, whole.

    The citation identifies the one bullet, and every clause of the rule has to
    be in that bullet, so the policy cannot stay accepted while the rule around
    the marker has been weakened or removed.
    """
    lines = outside_markdown(text.splitlines())
    cited = [i for i, line in enumerate(lines) if AGENTS_RULE_CITE in line]
    if not cited:
        return [
            f'{AGENTS} no longer carries the rule cited {AGENTS_RULE_CITE}; the check policy '
            'cannot say accepted while nothing states the obligation'
        ]
    if len(cited) > 1:
        return [f'{AGENTS} states {AGENTS_RULE_CITE} {len(cited)} times; one of them may contradict the other']
    found = markdown_list_item(lines, cited[0])
    if found is None:
        return [f'{AGENTS} rule {AGENTS_RULE_CITE} is not in a list item; the hard rules are a list']
    if found != AGENTS_RULE:
        return [
            f'{AGENTS} rule {AGENTS_RULE_CITE} is not the rule this page was accepted against; '
            're-read it and update AGENTS_RULE in the same change'
        ]
    return []


def validate_check_policy(root: Path, data: dict, by_id: dict, rendered: str | None) -> list[str]:
    """The ladder is a citation and the check level is derived from it.

    The quality tier must match the forward plan's decided sets, and the
    forward plan must still say so in those words. The check level must be
    derived, never hand-set, and while the proposal is unaccepted the rendered
    page must say that it is not in force.
    """
    errors = []
    policy = data.get('check_policy')
    if not policy:
        return ['support-matrix.json has no check_policy block']
    plan = root / FORWARD_PLAN
    if not plan.is_file():
        errors.append(f'{FORWARD_PLAN} is missing, so the quality ladder has no source')
    else:
        raw = plan.read_text()
        flat = ' '.join(' '.join(outside_markdown(raw.splitlines())).split())
        section = ladder_section(raw)
        if section is None:
            errors.append(
                f'{FORWARD_PLAN} does not have exactly one {LADDER_HEADING!r} section to read '
                'the ladder from'
            )
            section = ''
        for quote in LADDER_QUOTES:
            # In the ladder's own section, so a decision recorded elsewhere in
            # the plan cannot satisfy this check, and exactly once in the file,
            # so an appended restatement of the same placement trips it. A
            # superseding decision written in new words cannot be caught by
            # reading text: when a pending row's condition closes, quality_tier
            # has to be re-read by hand. needs_deano says so.
            if quote not in section:
                errors.append(
                    f'{FORWARD_PLAN} no longer says {quote!r} under {LADDER_HEADING!r}; '
                    're-read the ladder before trusting quality_tier'
                )
            if flat.count(quote) > 1:
                errors.append(
                    f'{FORWARD_PLAN} states {quote!r} {flat.count(quote)} times; '
                    'a second statement may supersede the ladder this page cites'
                )
        for condition in LADDER_CONDITIONS:
            if condition not in section:
                errors.append(
                    f'{FORWARD_PLAN} no longer names {condition} under {LADDER_HEADING!r}, '
                    'so a pending quality_tier may have been decided'
                )
    if policy.get('ladder_source') != str(FORWARD_PLAN):
        errors.append(f'check_policy ladder_source must be {FORWARD_PLAN}')
    status = policy.get('status')
    if status not in CHECK_STATUSES:
        errors.append(f'check_policy status {status!r} is not one of {sorted(CHECK_STATUSES)}')
    elif status == CHECK_PROPOSED and policy.get('decided_by'):
        errors.append('check_policy is proposed but records a decided_by')
    elif status == CHECK_ACCEPTED:
        # Accepted means a rule exists in AGENTS.md. Without it the levels on
        # this page would claim an obligation nothing carries.
        if not str(policy.get('decided_by') or '').strip():
            errors.append('check_policy is accepted but does not say who decided it')
        agents = root / AGENTS
        if not agents.is_file():
            errors.append(f'{AGENTS} is missing, so the accepted check policy has no rule')
        else:
            errors += agents_rule_errors(agents.read_text())
    level_ids = [item['id'] for item in policy.get('levels') or []]
    if set(level_ids) != CHECK_LEVELS or len(level_ids) != len(CHECK_LEVELS):
        errors.append(f'check_policy levels {sorted(level_ids)} != {sorted(CHECK_LEVELS)}')
    tier_ids = [item['id'] for item in policy.get('quality_tiers') or []]
    if set(tier_ids) != set(QUALITY_TIER_IDS) or len(tier_ids) != len(QUALITY_TIER_IDS):
        errors.append(f'check_policy quality_tiers {sorted(tier_ids)} != {sorted(QUALITY_TIER_IDS)}')
    for item in (policy.get('levels') or []) + (policy.get('quality_tiers') or []):
        if not str(item.get('label') or '').strip() or not str(item.get('meaning') or '').strip():
            errors.append(f"check_policy entry {item.get('id')!r} needs a label and a meaning")
    if not policy.get('note'):
        errors.append('check_policy needs its note prose')

    for quality, expected in QUALITY_TIER_IDS.items():
        recorded = {cid for cid, row in by_id.items() if row.get('quality_tier') == quality}
        if recorded != set(expected):
            errors.append(
                f'quality_tier {quality} rows {sorted(recorded)} != the forward plan\'s {sorted(expected)}'
            )
    laddered = {cid for ids in QUALITY_TIER_IDS.values() for cid in ids}
    for cid, row in by_id.items():
        quality = row.get('quality_tier')
        if (
            row.get('tier_role') == 'play'
            and row.get('tier') != 'bring-up-queued'
            and quality is None
        ):
            errors.append(f'{cid} is playable but has no quality_tier placement')
        if cid not in laddered and quality is not None:
            errors.append(f'{cid} is not on the forward plan\'s ladder but records quality_tier {quality!r}')
        if 'check_level' not in row:
            errors.append(f'{cid} has no check_level')
            continue
        derived = derive_check_level(row)
        if row['check_level'] != derived:
            errors.append(f"{cid} check_level {row['check_level']!r} != derived {derived!r}")
        if row['check_level'] == 'reduced':
            if not str(row.get('check_note') or '').strip() and quality == 'utility':
                errors.append(f'{cid} is reduced as a utility and needs a check_note')
            if row.get('in_bootstrap_image'):
                errors.append(f'{cid} is in the bootstrap image and cannot be reduced')
            if row.get('release') not in (None, 'held-back'):
                errors.append(f"{cid} is release {row.get('release')!r} and cannot be reduced")
        # The ladder and the proposal must not move the freshness tier.
        shifted = dict(row)
        shifted['quality_tier'] = '1' if quality != '1' else '3'
        shifted['check_level'] = 'full' if row['check_level'] != 'full' else 'reduced'
        if derive_tier(shifted) != derive_tier(row) or effective_tier(shifted) != effective_tier(row):
            errors.append(f'{cid} freshness tier changes when the quality tier or check level changes')
    if rendered is not None:
        heading = CHECK_HEADINGS.get(status)
        if heading and f'## {heading}\n' not in rendered:
            errors.append(f'human page is missing the {heading!r} section')
        if status == CHECK_PROPOSED and CHECK_NOT_IN_FORCE not in rendered:
            errors.append(f'human page must say {CHECK_NOT_IN_FORCE!r} while the check policy is proposed')
        if status == CHECK_ACCEPTED:
            if CHECK_NOT_IN_FORCE in rendered:
                errors.append('human page still calls the accepted check policy a proposal')
            if CHECK_IN_FORCE not in rendered:
                errors.append(f'human page must say {CHECK_IN_FORCE!r} once the check policy is accepted')
    return errors


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root', type=Path, default=Path.cwd())
    group = parser.add_mutually_exclusive_group(required=True)
    group.add_argument('--check', action='store_true')
    group.add_argument('--write', action='store_true')
    args = parser.parse_args()
    root = args.root.resolve()
    data = load_json(root)
    errors = validate(root, data)
    if errors:
        parser.exit(1, 'support matrix:\n' + '\n'.join(errors) + '\n')
    rendered = render(data, de25_core_ids(root))
    target = root / MARKDOWN
    if args.write:
        target.write_text(rendered)
        print(f'wrote {MARKDOWN}')
        return
    current = target.read_text() if target.is_file() else ''
    if current != rendered:
        parser.exit(1, f'{MARKDOWN} is stale; run python3 docs/support-matrix.py --write\n')
    print('support matrix: ok')


if __name__ == '__main__':
    main()
