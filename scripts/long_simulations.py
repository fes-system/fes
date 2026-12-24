"""The simulations too long for pull requests and the nightly (Deano, 2026-12-24).

A simulation that takes over an hour runs once, when a change to its core lands
on main (.github/workflows/long-simulations.yml), and not in the nightly. The
nightly reads the result of the last run whose inputs are the ones it is about
to build. A missing or failed result holds back only the cells that need it.

`paths` are what the simulation reads: the workflow starts on a push that
changes one of them, and a result counts until one of them changes. A change to
the targets' own recipes in the Makefile does neither; start the workflow by
hand after one.

    python3 -m scripts.long_simulations --before SHA --after SHA

prints the job rows for the simulations a push changed.
"""
import argparse
from dataclasses import dataclass
import json
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[1]
WORKFLOW = 'long-simulations.yml'


@dataclass(frozen=True)
class LongSimulation:
    targets: tuple
    paths: tuple  # In the repository; a directory ends in '/'.


COMPILER = 'scripts/ci_verilator.sh'


def _misteross(*paths):
    return tuple('sources/misteross/' + path for path in paths)


LONG_SIMULATIONS = {
    # The open ZX81, TS1000 and ZX80 ROMs' full BASIC checks on the machine RTL.
    'zx81-openrom': LongSimulation(
        ('sim-fes-zx81-openrom', 'sim-fes-zx80-openrom'),
        _misteross('cores/fes-zx81/', 'cores/fes-common/rtl/z80/',
                   'scripts/build_zx81_openrom.py', 'scripts/verilator_waivers.py', 'scripts/z80asm.py')
        + ('sources/FogCast/internal/zx81tapes/assets/', COMPILER)),
    # A DOS program on the whole PC/XT.
    'pcxt-com': LongSimulation(
        ('sim-fes-pcxt-com',),
        _misteross('cores/fes-pcxt/', 'cores/fes-common/generated/',
                   'cores/fes-common/vendor/kf8253/', 'cores/fes-common/vendor/kf8259/',
                   'cores/fes-common/rtl/coleco_video_dpram.v', 'cores/fes-common/rtl/fes_computer_mailbox.v',
                   'cores/fes-common/rtl/fes_dma8237.sv', 'cores/fes-common/rtl/fes_video_part_direct.v',
                   'cores/fes-common/rtl/fes_video_part_scanlines.v',
                   'cores/fes-ramtest/rtl/sdram_addon_port.v', 'cores/fes-ramtest/rtl/sdram_cas3_capture.v',
                   'scripts/build_fes_xt_bios.py', 'scripts/build_pcxt_freedos_image.py',
                   'scripts/pcxt_acceptance_media.py', 'scripts/pcxt_bios.py',
                   'scripts/sim_fes_pcxt.py', 'scripts/sim_fes_pcxt_dos.py', 'scripts/verilator_config.py')
        + (COMPILER,)),
}


def unchanged(name, tested, head, root=ROOT):
    """True when tested is in head's history and the simulation's inputs are the same at both."""
    def git(*args):
        return subprocess.run(['git', '-C', str(root), *args], stdout=subprocess.DEVNULL,
                              stderr=subprocess.DEVNULL, check=False).returncode == 0
    return (git('merge-base', '--is-ancestor', tested, head) and
            git('diff', '--quiet', tested, head, '--',
                *LONG_SIMULATIONS[name].paths, ':(exclude,glob)**/*.md'))


def rows(names):
    return [dict(simulation=name, target=target) for name in names for target in LONG_SIMULATIONS[name].targets]


def plan(before, after, root=ROOT):
    """The rows a push needs. All of them when it changed only the workflow or its base is unknown."""
    return rows([name for name in LONG_SIMULATIONS if not unchanged(name, before, after, root)] or LONG_SIMULATIONS)


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--before', help='the push\'s previous head; all simulations without it')
    parser.add_argument('--after', default='HEAD')
    args = parser.parse_args()
    print(json.dumps(plan(args.before, args.after) if args.before else rows(LONG_SIMULATIONS)))


if __name__ == '__main__':
    main()
