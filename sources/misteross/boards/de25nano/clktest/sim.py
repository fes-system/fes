#!/usr/bin/env python3
"""Exercise the DE25 clock-synthesis test video raster and full managed shell."""
from pathlib import Path
import importlib.util
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]


def load():
    spec = importlib.util.spec_from_file_location('de25_clktest_build', HERE / 'build.py')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def run():
    parent = ROOT / 'build/sim/de25-clktest'
    parent.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix='run-', dir=parent))
    builder = load()
    files, _, _ = builder.component_files(builder.capture())
    staged = output / 'component'
    for name, data in files.items():
        path = staged / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)

    waivers = ('UNUSEDSIGNAL', 'UNUSEDPARAM', 'UNOPTFLAT', 'CASEINCOMPLETE', 'CASEOVERLAP', 'WIDTHTRUNC',
               'WIDTHEXPAND', 'SYNCASYNCNET', 'PINCONNECTEMPTY', 'DECLFILENAME', 'IMPLICITSTATIC',
               'VARHIDDEN', 'CASEX', 'BLKSEQ', 'MULTITOP')
    procassinit = subprocess.run(['verilator', '-Wno-PROCASSINIT', '--version'],
                                 stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0
    base = ['verilator', '--cc', '--exe', '--build', '-j', '2', '-Wall',
            *['-Wno-' + w for w in waivers],
            *(['-Wno-PROCASSINIT'] if procassinit else []),
            '-I' + str(staged), '-I' + str(staged / 'generated')]

    cases = (
        ('video', 'fes_de25_clktest_video', [],
         ['fes_de25_clktest_video.v', 'ram_font.v'], 'video_tb.cpp'),
        ('standard', 'fes_de25_clktest_standard',
         ['--public-flat-rw', '-GGATE_CYCLES=10000', '-GSCALE_MUL=10000', '-GTOLERANCE_HZ=15000'],
         sorted(p.name for p in staged.glob('*.v')), 'standard_tb.cpp'),
    )
    for name, top, flags, inputs, bench in cases:
        mdir = output / name
        print('DE25 clktest simulation:', name, flush=True)
        subprocess.run(base + ['--top-module', top, '--Mdir', str(mdir), *flags,
                               *[str(staged / src) for src in inputs], str(HERE / bench)], check=True)
        subprocess.run([str(mdir / ('V' + top))], check=True)
    print('Simulation outputs:', output, flush=True)


if __name__ == '__main__':
    run()
