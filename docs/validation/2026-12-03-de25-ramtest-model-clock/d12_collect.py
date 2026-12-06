"""d12_collect.py OUT.json DIR...: gate M3's figures from d12-ramtest.sh scratch directories.

For each package with A and B builds: both BUILD_IDs, d12_cmp_id.py's verdict and the files it lists,
the core.rbf SHA-256 of A, C and (PC/XT) A2, and B's signoff gates. For every A, A2, B and C build it
also lists the f2sdram slave name that Platform Designer wrote into peripheral_subsys.qsys.
"""
import hashlib
import json
import re
import subprocess
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
QSYS = 'signoff/combined/hps/project/peripheral_subsys/peripheral_subsys.qsys'
SLAVE = re.compile(rb"slave name='parent/subsys_hps\.f2sdram_adapter[._]axi4_sub'")


def rbf(path):
    return hashlib.sha256(path.read_bytes()).hexdigest() if path.is_file() else None


def slave(build):
    qsys = build / QSYS
    return sorted({m.decode() for m in SLAVE.findall(qsys.read_bytes())}) if qsys.is_file() else None


def package(scratch, pkg):
    a, b = scratch / f'A-{pkg}', scratch / f'wt-arm/sources/misteross/build/d12/B-{pkg}'
    ida = json.loads((a / 'build-summary.json').read_text())['build_id']
    idb = json.loads((b / 'build-summary.json').read_text())['build_id']
    cmp = subprocess.run([sys.executable, str(HERE / 'd12_cmp_id.py'), pkg, ida, idb], cwd=scratch,
                         capture_output=True, text=True)
    lines = cmp.stdout.splitlines()
    gates = json.loads((b / 'signoff-timing.json').read_text())
    builds = {'A': a, 'B': b, 'C': scratch / f'C-{pkg}', 'A2': scratch / f'A2-{pkg}'}
    return {'build_id_a': ida, 'build_id_b': idb,
            'inputs_identical': cmp.returncode == 0, 'inputs_summary': lines[0] if lines else cmp.stderr,
            'inputs_differing': [line.strip() for line in lines[1:]],
            'rbf_sha256': {k: rbf(v / 'core.rbf') for k, v in builds.items() if v.is_dir()},
            'f2sdram_slave_name': {k: slave(v) for k, v in builds.items() if v.is_dir()},
            'b_gates': {k: gates[k] for k in ('all_reported_timing_pass', 'package_timing_admission',
                                              'signoff_rules', 'failed_rules', 'unreviewed_failed_rules')}}


def main():
    out, dirs = Path(sys.argv[1]), [Path(d) for d in sys.argv[2:]]
    result = {}
    for scratch in dirs:
        for a in sorted(scratch.glob('A-*')):
            pkg = a.name[2:]
            if a.is_dir() and (scratch / f'wt-arm/sources/misteross/build/d12/B-{pkg}').is_dir():
                result[pkg] = package(scratch, pkg)
    out.write_text(json.dumps(result, indent=1, sort_keys=True) + '\n')


if __name__ == '__main__':
    main()
