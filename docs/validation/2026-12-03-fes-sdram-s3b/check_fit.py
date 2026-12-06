#!/usr/bin/env python3
"""check_fit.py MODEL [PROJECT]: Stage B's check fit for one RAM tester model, then its read-window report.

Run from sources/misteross as one Quartus Pro lease job (quartus_jobs.py run or
remote). Builds the model with build_ramtest_package --compile-only into
build/s3b/check-MODEL, then runs read_window.tcl with quartus_sta on that fit's
project, writing build/s3b/window-MODEL.tsv. The DE25 vendor package is taken
from whichever of the build hosts' locations holds it. Given PROJECT, an
earlier check fit's Quartus project, it skips the fit and runs only the
read-window report on that project. The report is also printed between
WINDOW BEGIN and WINDOW END lines, since a build host may slim the run
directory once the job ends.
"""
import os
import subprocess
import sys
from pathlib import Path

QUARTUS = Path('/data/altera_pro/26.3/quartus')
VENDOR = [Path('/data/fes-vendor/de25/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip'),
          Path('/data/fes-de25-1297-9b36e4729/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip')]
LICENSE = Path.home() / '.altera.quartus/quartus2_lic.dat'
HERE = Path(__file__).resolve().parent


def main():
    model = sys.argv[1]
    env = dict(os.environ, QUARTUS_ROOTDIR=str(QUARTUS), LM_LICENSE_FILE=str(LICENSE))
    if len(sys.argv) > 2:
        project, fit_exit = Path(sys.argv[2]), 0
    else:
        vendor = next(path for path in VENDOR if path.is_file())
        output = Path('build/s3b') / ('check-' + model)
        fit = subprocess.run([sys.executable, '-m', 'boards.de25nano.producers.build_ramtest_package',
                              '--quartus-root', str(QUARTUS), '--vendor-archive', str(vendor),
                              '--license-file', str(LICENSE), '--model', model, '--compile-only',
                              '--output', str(output)], env=env)
        print('FIT EXIT', fit.returncode, flush=True)
        project, fit_exit = output / 'signoff/combined/hps/project', fit.returncode
    window = Path('build/s3b') / ('window-' + model + '.tsv')
    window.parent.mkdir(parents=True, exist_ok=True)
    sta = subprocess.run([str(QUARTUS / 'bin/quartus_sta'), '-t', str(HERE / 'read_window.tcl'),
                          str(project.resolve()), 'golden_top', str(window.resolve())], env=env)
    print('STA EXIT', sta.returncode, flush=True)
    # A build host may slim the run directory once the job ends; the job log keeps the report.
    if window.is_file():
        print('WINDOW BEGIN', flush=True)
        print(window.read_text(), end='', flush=True)
        print('WINDOW END', flush=True)
    return fit_exit or sta.returncode


if __name__ == '__main__':
    sys.exit(main())
