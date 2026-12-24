"""Expand selected core families into independent, complete simulation jobs.

Two tiers: pull requests and the merge queue run the "smoke" tier (pushes to
main plan no simulations; see affected.py --no-simulations), where the slow families run a short boot/frames target instead of their
full suite. Manual runs and the nightly regression run the "full" tier, so
full sims (including the coleco -oss board twins) run nightly only. Simulations
of over an hour are in neither tier; see long_simulations.py.
"""
from scripts.affected import CORES
import tomllib
from scripts.cores import core_family, ROOT

COLECO_SCENARIOS = ('graphics', 'stream', 'interactive', 'controllers', 'vdp-io', 'sprites')
TARGETS = {
    'application': ('sim-fes-application',),
    'pong': ('sim-fes-pong',),
    'zx81': ('sim-fes-zx81',),
    'coleco': tuple(
        'sim-fes-coleco-' + scenario + suffix
        for suffix in ('', '-oss')
        for scenario in ('unit', *('board-' + name for name in COLECO_SCENARIOS))
    ) + ('sim-fes-coleco-expansion', 'sim-fes-coleco-diagnostic', 'sim-fes-video-parts') + tuple(
        'sim-fes-coleco-sgm-' + name for name in
        ('socket', 'shell-ram', 'ay', 'module', 'audio', 'integrated', 'probe')),
    'sms': ('sim-fes-sms sim-fes-sms-oss',),
    'sg1000': ('sim-fes-sg1000 sim-fes-sg1000-oss sim-fes-sg1000-rom-link sim-fes-sg1000-gp-audio',),
    'apple2': ('sim-fes-apple2',),
    # Four independent groups that together are exactly sim-fes-c64.
    'c64': ('sim-fes-c64-cpu-group', 'sim-fes-c64-video-a-group',
            'sim-fes-c64-video-b-group', 'sim-fes-c64-system-group'),
    'menu': ('sim-fes-menu',),
    'z80': ('sim-fes-z80',),
    'atari-st': ('sim-fes-atari-st',),
    'ramtest': ('sim-fes-ramtest',),
    'riscv': ('sim-fes-riscv',),
    'sh4': ('sim-fes-sh4',),
    'pcxt': ('sim-fes-pcxt', 'sim-fes-pcxt-fdc', 'sim-fes-pcxt-write',
             'sim-fes-pcxt-media', 'sim-fes-pcxt-mailbox', 'sim-fes-pcxt-dos',
             'sim-fes-pcxt-video', 'sim-fes-pcxt-fes-bios-services'),
    'pc286': ('sim-fes-pc286-native', 'sim-fes-pc286-speaker', 'sim-fes-pc286-fes-vga'),
    'pc386': ('sim-fes-pc386', 'sim-fes-pc386-fesenv', 'sim-fes-pc386-mem', 'sim-fes-pc386-a20',
              'sim-fes-pc386-c2xx', 'sim-fes-pc386-wait', 'sim-fes-pc386-scroll',
              'sim-fes-pc386-speaker', 'sim-fes-pc386-cpu-profile', 'sim-fes-pc386-vbe'),
    'pcp5': ('sim-fes-pcp5',),
    'de25-x87': ('sim-fes-de25-x87',),
    'de25-ramtest': ('sim-fes-de25-ramtest',),
    'de25-clktest': ('sim-fes-de25-clktest',),
    'clock': ('sim-fes-clock',),
    'sdram': ('sim-fes-sdram',),
    # The proof with the native client, then the committed two-client receipt
    # against every file it records. A stale receipt holds back the cells that
    # depend on this family, not every core.
    'de25-combined': ('sim-fes-de25-combined', 'check-fes-de25-combined-receipt'),
}

# Slow families' PR-tier targets (each about 2.5 minutes or less on a runner).
# Families not listed are already fast and run the same target in both tiers.
SMOKE_TARGETS = {
    # Refreshing the receipt needs the DE25 SDK, so only the full tier checks it.
    'de25-combined': ('sim-fes-de25-combined',),
    'sdram': ('sim-fes-sdram-smoke',),
    'zx81': ('sim-fes-zx81-smoke',),
    'c64': ('sim-fes-c64-smoke',),
    'atari-st': ('sim-fes-atari-st-smoke',),
    'pcxt': ('sim-fes-pcxt-smoke', 'sim-fes-pcxt-machine', 'sim-fes-pcxt-fdc', 'sim-fes-pcxt-write',
             'sim-fes-pcxt-media', 'sim-fes-pcxt-mailbox'),
    'pc386': ('sim-fes-pc386', 'sim-fes-pc386-scroll', 'sim-fes-pc386-vbe'),
    # Default and OSS unit benches, one board scenario, the diagnostic and the
    # integrated SGM bench; the other board scenarios and -oss twins are full.
    'coleco': ('sim-fes-coleco-unit', 'sim-fes-coleco-unit-oss', 'sim-fes-coleco-board-graphics',
               'sim-fes-coleco-diagnostic', 'sim-fes-coleco-sgm-integrated'),
}
# In-tree native families declare their own simulations (ADR 0013).
for _name, _tiers in core_family.simulations(
        tomllib.loads((ROOT / 'config/core-recipes.toml').read_text()), ROOT).items():
    if _name in TARGETS:
        raise ValueError(f'simulation family {_name} is declared by both ci_simulations and its core family')
    TARGETS[_name] = _tiers['full']
    if 'smoke' in _tiers:
        SMOKE_TARGETS[_name] = _tiers['smoke']
# A smoke-tier run escalates a core to its full suite when the change touches
# that core's design-v2 evidence: files that leave its BUILD_ID, so a sealed
# package may be reused. Deano's 22 Nov 2026 reuse rule for fes.pcxt-dos
# (#2096) needs the pcxt simulation targets, including sim-fes-pcxt-dos, to pass
# on the new configuration.
FULL_TIER_INPUTS = {
    'pcxt': ('sources/misteross/cores/fes-pcxt/sim/',),
}
TIERS = ('smoke', 'full')
SMOKE_EVENTS = ('pull_request', 'merge_group', 'push')


def tier_for_event(event):
    return 'smoke' if event in SMOKE_EVENTS else 'full'


def full_tier_cores(cores, paths):
    """The selected cores whose evidence the changed paths touch, in order."""
    return [core for core in cores
            if any(path.startswith(FULL_TIER_INPUTS.get(core, ())) for path in paths)]


def simulation_matrix(cores, tier='full', full=()):
    if tier not in TIERS:
        raise ValueError('Expected a simulation tier: ' + ', '.join(TIERS))
    if not isinstance(cores, list) or any(not isinstance(core, str) for core in cores):
        raise ValueError('Expected a list of core names')
    if len(cores) != len(set(cores)) or not set(cores) <= set(CORES):
        raise ValueError('Expected unique known cores')
    if not set(full) <= set(cores):
        raise ValueError('Full-tier cores must be selected cores')
    return {'include': [{'core': core, 'target': target}
                        for core in cores
                        for target in (SMOKE_TARGETS.get(core) if tier == 'smoke' and core not in full
                                       else None) or TARGETS[core]]}
