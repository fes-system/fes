#!/usr/bin/env python3
"""make_plls.py QSYS_BIN OUT [MODEL...]: write each (or each named) RAM tester model's PLL IP with Quartus's ip-deploy.

Run from sources/misteross under the Quartus Pro lease. Each model's IP is the
shared machine PLL's (boards/de25nano/machine/machine_pll.ip) with every gui_*
parameter kept but these, which come from ramtest_managed/build.py's
model_clock(): the number of clocks, output 0's and 1's frequencies, and
output 2, the read-capture clock, at the machine clock's frequency and the
model's capture phase in ps. The module stays machine_pll, which the board top
instantiates. OUT/<pll_ip> is written per model, with ip-deploy's log beside it.
Each IP is also printed base64-encoded between IP BEGIN and IP END lines, with
its sha256, since a build host may slim the run directory once the job ends.
"""
import base64
import hashlib
import importlib.util
import re
import shutil
import subprocess
import sys
from pathlib import Path

ROOT = Path.cwd()
BASE = ROOT / 'boards/de25nano/machine/machine_pll.ip'
PARAMETER = re.compile(r'<ipxact:parameter parameterId="(gui_[^"]+)" type="[^"]+">\s*'
                       r'<ipxact:name>[^<]+</ipxact:name>\s*(?:<ipxact:displayName>[^<]*</ipxact:displayName>\s*)?'
                       r'<ipxact:value>([^<]*)</ipxact:value>')


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def main():
    qsys_bin, out = Path(sys.argv[1]), Path(sys.argv[2]).resolve()
    build = load(ROOT / 'boards/de25nano/ramtest_managed/build.py', 'make_plls_ramtest')
    base = dict(PARAMETER.findall(BASE.read_text()))
    if base.get('gui_number_of_clocks') != '2':
        raise SystemExit('the shared PLL IP is not the two-clock IP this script reads')
    device = re.search(r'<ipxact:parameter parameterId="device" type="string">.*?<ipxact:value>([^<]+)<',
                       BASE.read_text(), re.S).group(1)
    out.mkdir(parents=True, exist_ok=True)
    for model in sys.argv[3:] or build.MODELS:
        clock = build.model_clock(model)
        parameters = dict(base, **clock['pll_parameters'])
        work = out / ('work-' + model)
        shutil.rmtree(work, ignore_errors=True)
        work.mkdir()
        command = [str(qsys_bin / 'ip-deploy'), '--component-name=altera_iopll', '--output-name=machine_pll',
                   f'--output-directory={work}', '--family=Agilex 5', f'--part={device}',
                   *(f'--component-parameter={name}={value}' for name, value in sorted(parameters.items()))]
        log = out / (Path(clock['pll_ip']).stem + '.log')
        result = subprocess.run(command, capture_output=True, text=True)
        log.write_text(' '.join(command) + '\n' + result.stdout + result.stderr)
        if result.returncode:
            raise SystemExit(f'{model}: ip-deploy failed ({log})')
        shutil.copyfile(work / 'machine_pll.ip', out / Path(clock['pll_ip']).name)
        data = (out / Path(clock['pll_ip']).name).read_bytes()
        print('IP BEGIN', Path(clock['pll_ip']).name, hashlib.sha256(data).hexdigest(), flush=True)
        print(base64.encodebytes(data).decode(), end='', flush=True)
        print('IP END', flush=True)


if __name__ == '__main__':
    main()
