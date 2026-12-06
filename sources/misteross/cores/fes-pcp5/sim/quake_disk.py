"""Prepare a private DOSBench disk for a P5 timedemo. The input disk is read-only."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[5]
sys.path.insert(0, str(ROOT/'scripts'))
import de25_quake_benchmark as bench

BASE = 'e69a4cb6462a79c47f55adef11d41c652481017dd541ae980cf27beed5e4823c'
BOOT = 'ebe980026a3fe6fd771a4a3303c9de052248b149dd82b0f4189623f4579a8b7e'
RING0 = 'f94bf7a4ecb9748a12b9e12ff43deb182116000ef116590638841332214ae1a4'
REFERENCE = ROOT/'docs/validation/2026-12-02-pcp5-boot-reference/receipt.json'
GUEST = '/MARKS/QUAKES/'
HZ = 61437908


def sha(path):
    with Path(path).open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def drive(image):
    return f'{image}@@32256'


def read(image, guest):
    return subprocess.check_output(['mtype', '-b', '-i', drive(image), '::' + guest])


def put(image, source, guest):
    subprocess.run(['mcopy', '-o', '-m', '-i', drive(image), source, '::' + guest], check=True)


def startup(host):
    commands = ['@ECHO OFF', r'CD \MARKS\QUAKES', 'SET BLASTER=A220 I5 D1 T3',
                'QMARK DOS', host+' -p -s-', 'IF ERRORLEVEL 1 GOTO FAIL',
                'QMARK DPMI', 'QUAKE -condebug -nocdaudio +exec mode0.cfg +timedemo demo1',
                'QMARK EXIT', 'GOTO END', ':FAIL', 'QMARK DPMIERROR', ':END']
    return ('\r\n'.join(commands)+'\r\n').encode('ascii')


def verify(disk, media):
    reference = json.loads(REFERENCE.read_text())['quake']
    host = media['dpmi_host']
    expected_hosts = {'CWSDPR0': RING0, 'CWSDPMI': reference['cwsdpmi_sha256']}
    if (media['base_sha256']!=BASE or media['system_disk_sha256'] not in (BOOT,BASE)
            or media['clock_hz']!=HZ or sha(disk)!=media['boot_sha256']
            or media['guest']!=reference['fixture'] or bench.fixture_inputs(disk)!=reference['fixture']
            or host not in expected_hosts or media['dpmi_sha256']!=expected_hosts[host]
            or bench.digest(read(disk,GUEST+host+'.EXE'))!=expected_hosts[host]
            or read(disk,'/AUTOEXEC.BAT')!=startup(host)
            or bench.digest(read(disk,'/FDCONFIG.SYS'))!=media['dos_config_sha256']
            or bench.digest(read(disk,'/KERNEL.SYS'))!=media['kernel_sha256']):
        raise ValueError('guest files, disk identity, or startup differs from the benchmark')


def fixture(base, out, kernel_disk=None, ring0=None, boot_base=None):
    selected_boot = kernel_disk or boot_base
    if sha(base) != BASE or (selected_boot and sha(selected_boot) != BOOT) or (ring0 and sha(ring0) != RING0):
        raise ValueError('a source disk or DPMI host differs from the locked fixture')
    reference = json.loads(REFERENCE.read_text())['quake']
    expected = reference['fixture']
    if bench.fixture_inputs(base) != expected:
        raise ValueError('DOSBench game inputs differ from the measured reference')
    out.mkdir(parents=True, exist_ok=False)
    disk = out/'boot.img'
    shutil.copyfile(boot_base or base, disk)
    if boot_base:
        # Quake needs more DOS file handles than the small boot control.
        # At FILES=20 it reads PAK0 but fails to open MODE0.CFG and demo1.
        before = read(disk,'/FDCONFIG.SYS')
        if before.splitlines().count(b'FILES=20') != 1:
            raise ValueError('unrecognized FreeDOS boot-control configuration')
        config = out/'FDCONFIG.SYS'
        config.write_bytes(before.replace(b'FILES=20',b'FILES=30',1))
        os.utime(config,(946728000,946728000))
        put(disk,config,'/FDCONFIG.SYS')
        if read(disk,'/FDCONFIG.SYS')!=config.read_bytes():
            raise ValueError('FreeDOS handle-table setting failed readback')
        # Keep this disk's boot sectors, kernel, command processor and DOS
        # configuration together. Copy the original Quake directory, including
        # its DPMI host and configuration, into the empty FAT16 space.
        with tempfile.TemporaryDirectory(dir=out) as tmp:
            subprocess.run(['mcopy','-s','-m','-i',drive(base),'::/MARKS/QUAKES',tmp],check=True)
            subprocess.run(['mmd','-i',drive(disk),'::/MARKS'],check=True)
            subprocess.run(['mcopy','-s','-m','-i',drive(disk),str(Path(tmp)/'QUAKES'),'::/MARKS'],check=True)
    # Only the private boot disk is changed. Preserve the FAT-format timestamps of
    # its existing entries and fix timestamps on new control files.
    host = 'CWSDPR0' if ring0 else 'CWSDPMI'
    if ring0:
        put(disk, ring0, GUEST + 'CWSDPR0.EXE')
    if kernel_disk:
        kernel = out/'KERNEL.SYS'
        kernel.write_bytes(read(kernel_disk, '/KERNEL.SYS'))
        os.utime(kernel, (946728000, 946728000))
        put(disk, kernel, '/KERNEL.SYS')
    # The guest reports its own DOS checkpoints through the normal debug port
    # (a COM program with INT 21h termination). Quake prints its console to disk.
    marker = out/'QMARK.COM'
    marker.write_bytes(bytes.fromhex('be810031c98a0e8000bae900e306ac ee e2fc b00a ee b8004c cd21'.replace(' ','')))
    os.utime(marker, (946728000, 946728000))
    put(disk, marker, GUEST + marker.name)
    autoexec = out/'AUTOEXEC.BAT'
    autoexec.write_bytes(startup(host))
    os.utime(autoexec, (946728000, 946728000))
    put(disk, autoexec, '/AUTOEXEC.BAT')
    host_bytes = read(disk, GUEST + host + '.EXE')
    if bench.digest(host_bytes) != (RING0 if ring0 else reference['cwsdpmi_sha256']):
        raise ValueError('guest DPMI bytes differ')
    if bench.fixture_inputs(disk) != expected or read(disk, '/AUTOEXEC.BAT') != autoexec.read_bytes():
        raise ValueError('prepared DOSBench readback differs')
    if read(disk,'/KERNEL.SYS') != read(selected_boot or base, '/KERNEL.SYS') or read(disk,GUEST + marker.name)!=marker.read_bytes():
        raise ValueError('kernel or boot marker readback differs')
    record = {'base_sha256': sha(base), 'boot_sha256': sha(disk), 'system_disk_sha256': BOOT if boot_base else BASE,
              'kernel_source_disk_sha256': BOOT if selected_boot else BASE,
              'kernel_bytes': len(read(disk,'/KERNEL.SYS')), 'kernel_sha256': bench.digest(read(disk,'/KERNEL.SYS')),
              'dpmi_host': host, 'dpmi_sha256': bench.digest(host_bytes), 'guest': expected,
              'autoexec_sha256': sha(autoexec), 'marker_sha256': sha(marker), 'clock_hz': HZ, 'geometry': [65 if boot_base else 80,16,63]}
    record['dos_config_sha256'] = bench.digest(read(disk,'/FDCONFIG.SYS'))
    (out/'fixture.json').write_text(json.dumps(record, indent=2) + '\n')
    disk.chmod(0o444)
    return record


if __name__ == '__main__':
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('bench', type=Path)
    parser.add_argument('out', type=Path)
    system=parser.add_mutually_exclusive_group()
    system.add_argument('--boot-base',type=Path,help='keep the locked FreeDOS boot stack and copy the game tree onto it')
    system.add_argument('--kernel-disk', type=Path, help='select KERNEL.SYS from the locked FreeDOS boot image')
    parser.add_argument('--ring0', type=Path, help='original DOSBench MTRRLFBE/CWSDPR0.EXE')
    a=parser.parse_args()
    print(json.dumps(fixture(a.bench,a.out,a.kernel_disk,a.ring0,a.boot_base), indent=2))
