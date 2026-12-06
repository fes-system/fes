#!/usr/bin/env python3
"""prod_build.py MODEL: Stage B's production build of one RAM tester model (B2, B3).

Run from sources/misteross as one Quartus Pro lease job (quartus_jobs.py
remote). Runs build_ramtest_package for the model, as Stage A's A4 did, into
build/s3b/prod-MODEL with its package in build/s3b/package-MODEL. A build host
may slim the run directory once the job ends, keeping only its package/ tree
and reports, so the package is copied to $FES_QUARTUS_RUN_DIR/package and each
build-summary.json and signoff-timing.json is printed between JSON BEGIN and
JSON END lines.
"""
import os
import shutil
import subprocess
import sys
from pathlib import Path

QUARTUS = Path('/data/altera_pro/26.3/quartus')
VENDOR = [Path('/data/fes-vendor/de25/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip'),
          Path('/data/fes-de25-1297-9b36e4729/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip')]
LICENSE = Path.home() / '.altera.quartus/quartus2_lic.dat'


def main():
    model = sys.argv[1]
    vendor = next(path for path in VENDOR if path.is_file())
    output = Path('build/s3b') / ('prod-' + model)
    package = Path('build/s3b') / ('package-' + model)
    env = dict(os.environ, QUARTUS_ROOTDIR=str(QUARTUS), LM_LICENSE_FILE=str(LICENSE))
    build = subprocess.run([sys.executable, '-m', 'boards.de25nano.producers.build_ramtest_package',
                            '--quartus-root', str(QUARTUS), '--vendor-archive', str(vendor),
                            '--license-file', str(LICENSE), '--model', model,
                            '--output', str(output), '--package-output', str(package)], env=env)
    print('BUILD EXIT', build.returncode, flush=True)
    for name in ('build-summary.json', 'signoff-timing.json'):
        for path in sorted(output.rglob(name)):
            print('JSON BEGIN', path, flush=True)
            print(path.read_text(), end='', flush=True)
            print('\nJSON END', flush=True)
    run = os.environ.get('FES_QUARTUS_RUN_DIR')
    if run and package.is_dir():
        shutil.copytree(package, Path(run) / 'package', dirs_exist_ok=True)
        print('PACKAGE COPIED', Path(run) / 'package', flush=True)
    return build.returncode


if __name__ == '__main__':
    sys.exit(main())
