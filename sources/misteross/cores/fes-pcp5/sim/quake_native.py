"""Compile a private host-optimized binary from an existing Verilated Quake model."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shlex
import shutil
import subprocess

from quake_disk import sha


def optimize(build, output, jobs):
    source = build/'obj'
    receipt_path = build/'quake-build.json'
    receipt = json.loads(receipt_path.read_text())
    binary_name = 'Vpc386_system'
    if receipt['model']!='pcp5' or sha(source/binary_name)!=receipt['binary_sha256']:
        raise ValueError('portable P5 executable differs from its receipt')
    output.mkdir(parents=True,exist_ok=False)
    target = output/'obj'
    files = {p.name:sha(p) for p in source.iterdir() if p.suffix in ('.cpp','.h','.mk') and p.is_file()}
    shutil.copytree(source,target,ignore=shutil.ignore_patterns('*.o','*.a','*.d','*.gch',binary_name))
    dependencies = (source/'system_tb.d').read_text().replace(chr(92)+'\n',' ')
    external = {Path(item).name: Path(item) for item in shlex.split(dependencies.split(':',1)[1])
                if Path(item).name in ('system_tb.cpp','pc386_ddr_model.h','quake_system.inc')}
    if len(external)!=3:
        raise ValueError('missing original board testbench sources in the dependency file')

    def verify_sources():
        if any(sha(path)!=receipt['source_sha256'][name] for name,path in external.items()):
            raise ValueError('host testbench source differs from the portable model')
        if not files or any(sha(target/name)!=digest for name,digest in files.items()):
            raise ValueError('generated simulator source changed during the host compilation')
    verify_sources()
    argv = ['make','-C',str(target),'-f','Vpc386_system.mk',f'-j{jobs}',
            'OPT_FAST=-O3 -march=native -flto=2','LDFLAGS=-flto=2']
    with (output/'build.log').open('w') as capture:
        subprocess.run(argv,stdout=capture,stderr=subprocess.STDOUT,check=True)
    verify_sources()
    receipt['host_optimization'] = {
        'portable_receipt_sha256':sha(receipt_path),'portable_binary_sha256':receipt['binary_sha256'],
        'generated_sources_sha256':hashlib.sha256(json.dumps(files,sort_keys=True).encode()).hexdigest(),
        'make_argv':argv,'compiler':subprocess.check_output(['g++','--version'],text=True).splitlines()[0],
        'producer_host':os.uname().nodename}
    receipt['binary_sha256'] = sha(target/binary_name)
    (output/'quake-build.json').write_text(json.dumps(receipt,indent=2)+'\n')
    return receipt['binary_sha256']


if __name__=='__main__':
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('build',type=Path,help='portable quake-machine build directory')
    parser.add_argument('out',type=Path,help='new optimized build for this host')
    parser.add_argument('--jobs',type=int,default=2)
    args=parser.parse_args()
    if args.jobs<1:parser.error('--jobs must be positive')
    print(optimize(args.build.resolve(),args.out.resolve(),args.jobs))
