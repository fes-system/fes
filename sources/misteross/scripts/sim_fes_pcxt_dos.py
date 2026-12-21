#!/usr/bin/env python3
"""Boot a real 8088 XT BIOS and FreeDOS floppy in host simulation."""
import argparse
import ctypes
import fcntl
import json
import hashlib
import os
import signal
import shutil
import time
from pathlib import Path
import subprocess

import sim_fes_pcxt as sim
import build_pcxt_freedos_image as freedos
import pcxt_bios as bios
import build_fes_xt_bios
import pcxt_acceptance_media as acceptance
import verilator_config as lint

ROOT = sim.ROOT
PR_SET_PDEATHSIG = 1


def die_with_parent(expected_parent_pid):
    """Child pre-exec hook: the simulator gets SIGKILL if this runner dies."""
    if ctypes.CDLL(None, use_errno=True).prctl(PR_SET_PDEATHSIG, signal.SIGKILL, 0, 0, 0):
        raise OSError(ctypes.get_errno(), 'prctl(PR_SET_PDEATHSIG) failed')
    if os.getppid() != expected_parent_pid:
        raise RuntimeError('runner exited before simulator installed parent-death signal')


def check_space(path, scenario, writable=False):
    """Keep long application and writable simulations off nearly full filesystems."""
    if (writable or scenario in ('com', 'game', 'bios-services')) and shutil.disk_usage(path).free < 30 * 1024**3:
        raise ValueError('PC/XT simulation requires at least 30 GiB free')


def run_simulation(cmd, cwd, scenario, *, timeout=3 * 60 * 60, heartbeat=30, grace=5):
    """Run and reap the simulator and its forked comparison processes.

    A process group is owned by this invocation. SIGTERM, SIGINT and SIGHUP
    take the same bounded cleanup path as a timeout or other exception,
    including when the simulator does not exit after TERM. If the runner itself
    is killed outright, the kernel sends the simulator SIGKILL, and the
    simulator's forked control worker sets the same signal for itself.
    """
    proc = None
    interrupted = 0

    def interrupt(signum, _frame):
        # Do not raise during Popen: its child may already exist while the
        # caller has not yet received a process handle to clean up.
        nonlocal interrupted
        interrupted = signum

    previous = {sig: signal.signal(sig, interrupt) for sig in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP)}
    try:
        expected_parent_pid = os.getpid()
        proc = subprocess.Popen(cmd, cwd=cwd, start_new_session=True,
                                preexec_fn=lambda: die_with_parent(expected_parent_pid))
        deadline = time.monotonic() + timeout
        next_heartbeat = time.monotonic() + heartbeat
        while True:
            if interrupted:
                raise SystemExit(128 + interrupted)
            now = time.monotonic()
            if now >= deadline:
                raise TimeoutError('PC/XT simulation exceeded its time limit')
            try:
                status = proc.wait(timeout=min(0.5, max(0.01, deadline - now),
                                               max(0.01, next_heartbeat - now)))
                break
            except subprocess.TimeoutExpired:
                if time.monotonic() >= next_heartbeat:
                    print('PC/XT ' + scenario + ' simulation is running', flush=True)
                    next_heartbeat = time.monotonic() + heartbeat
        if interrupted:
            raise SystemExit(128 + interrupted)
        if status:
            raise subprocess.CalledProcessError(status, cmd)
    except BaseException:
        if proc is not None:
            # Do not allow repeated termination to interrupt cleanup.
            for sig in previous:
                signal.signal(sig, signal.SIG_IGN)
            try:
                os.killpg(proc.pid, signal.SIGTERM)
            except ProcessLookupError:
                pass
            try:
                proc.wait(timeout=grace)
            except subprocess.TimeoutExpired:
                pass
            # A forked game-control child can outlive an exited parent.
            try:
                os.killpg(proc.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            proc.wait(timeout=grace)
        raise
    finally:
        for sig, handler in previous.items():
            signal.signal(sig, handler)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--scenario', choices=('dos', 'com', 'game', 'reboot', 'relaunch', 'bios-services'), default='dos',
                        help='reboot: Ctrl+Alt+Del at the DOS prompt; relaunch: a warm-boot flag left in SDRAM')
    parser.add_argument('--disk', type=Path, help='previously built floppy image for the selected scenario')
    parser.add_argument('--digger-exe', type=Path, help='independently acquired pinned Digger executable (game only)')
    parser.add_argument('--prepare-only', action='store_true', help='verify inputs and compile without running')
    firmware = parser.add_mutually_exclusive_group()
    firmware.add_argument('--bios', type=Path, help='local copy of the BIOS selected by bios.lock')
    firmware.add_argument('--fes-bios', action='store_true', help='assemble and test the original FES XT BIOS')
    parser.add_argument('--font', type=Path, help='external normalized 4096-byte CGA font')
    parser.add_argument('--download', action='store_true', help='fetch pinned BIOS, FreeDOS sources and assembler if absent')
    parser.add_argument('--writable-test', action='store_true', help='exercise guest writes and snapshot/restore')
    parser.add_argument('--verilator', default=os.environ.get('VERILATOR', 'verilator'))
    args = parser.parse_args()
    if args.fes_bios and args.scenario not in ('dos', 'com', 'bios-services'):
        parser.error('FES XT BIOS currently supports DOS, COM and BIOS service test scenarios')
    if args.scenario == 'bios-services' and (not args.fes_bios or args.disk):
        parser.error('BIOS service test requires FES XT BIOS and its generated disk')
    if os.environ.get('FES_TOOLCHAIN_CACHE_ROOT') or os.environ.get('CACHE_ROOT'):
        parser.error('simulation does not use the shared compiler cache')
    parent = ROOT / 'build/sim/fes-pcxt'
    parent.mkdir(parents=True, exist_ok=True)
    # A simulator and its frame checker share a build directory. Serialize the
    # entire run, including publication, so evidence cannot mix across runs.
    suffix = ('-fes-bios' + ('-write' if args.writable_test else '')) if args.fes_bios else ''
    with (parent / ('.dos-' + args.scenario + suffix + '.lock')).open('w') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        run(args)


def run(args):
    name = 'dos' if args.scenario == 'dos' else 'dos-' + args.scenario
    if args.fes_bios:
        name += '-fes-bios'
    build = ROOT / 'build/sim/fes-pcxt' / (name + ('-write' if args.writable_test else ''))
    build.mkdir(parents=True, exist_ok=True)
    for name in ('result.json', 'result-pending.json', 'dos.ppm', 'screen.bin', 'screen.txt',
                 'inputs.json', 'bus.log', 'title-before-start.ppm',
                 'start-control.ppm', 'start-key.ppm', 'right-control.ppm', 'right-key.ppm',
                 'saved-floppy.img'):
        (build / name).unlink(missing_ok=True)
    reboot = args.scenario in ('reboot', 'relaunch')
    service_test = args.scenario == 'bios-services'
    if args.writable_test and args.scenario != 'dos':
        raise ValueError('writable test requires the dos scenario')
    check_space(build, args.scenario, args.writable_test)
    firmware_flags = ''
    if args.fes_bios:
        rom, info = build_fes_xt_bios.build(build)
        bios.write_inputs(build, rom.read_bytes(), {'bios': info}, args.font)
        symbols = info['symbols']
        firmware_flags = (f" -DPCXT_FES_BIOS_POST={symbols['post_complete']}"
                          f" -DPCXT_FES_BIOS_BOOT={symbols['boot']}"
                          f" -DPCXT_FES_BIOS_ERROR={symbols['no_boot']}"
                          f" -DPCXT_FES_BIOS_POST_ERROR={symbols['memory_failed']}")
    else:
        bios.fixture_inputs(build, args.bios, args.font, args.download)
    # Validate the exact bytes supplied to the device against the pinned boot
    # code, geometry and all 8086 FreeDOS files, while allowing harmless
    # unallocated-sector differences between image-building tool versions.
    if service_test:
        source = ROOT / 'cores/fes-pcxt/sim/fes_xt_services.S'
        obj = build / 'services.o'
        sector = build / 'services.bin'
        subprocess.run(['as', '--32', '-o', str(obj), str(source)], check=True)
        subprocess.run(['ld', '-m', 'elf_i386', '-Ttext', '0x7c00', '-e', '_start',
                        '--oformat', 'binary', '-o', str(sector), str(obj)], check=True)
        boot_sector = sector.read_bytes()
        if len(boot_sector) != 512 or boot_sector[-2:] != b'\x55\xaa':
            raise ValueError('invalid BIOS service test boot sector')
        disk = boot_sector + b'\xa5\x5a' + bytes(360 * 1024 - 514)
        disk_identity = {'image_sha256': hashlib.sha256(disk).hexdigest(),
                         'files': {'boot_sector_source': hashlib.sha256(source.read_bytes()).hexdigest()}}
    elif args.scenario == 'dos' or reboot:
        disk_path = args.disk.resolve() if args.disk else freedos.image(download=args.download)
        disk = disk_path.read_bytes()
        disk_identity = freedos.validate_selected_image(disk)
    else:
        disk_path = args.disk.resolve() if args.disk else build / 'acceptance-floppy.img'
        if not args.disk:
            acceptance.build(args.scenario, disk_path, args.digger_exe)
        disk = disk_path.read_bytes()
        disk_identity = acceptance.validate(disk, args.scenario)
    (build / 'floppy.img').write_bytes(disk)
    inputs_path = build / 'inputs.json'
    inputs = json.loads(inputs_path.read_text())
    inputs['floppy_sha256'] = disk_identity['image_sha256']
    inputs['floppy_contents'] = disk_identity['files']
    inputs['floppy_bytes'] = len(disk)
    inputs['scenario'] = args.scenario
    try:
        commit = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=ROOT, text=True,
                                         stderr=subprocess.DEVNULL).strip()
        changed = subprocess.check_output(['git', 'diff', '--binary', 'HEAD'], cwd=ROOT,
                                          stderr=subprocess.DEVNULL)
    except (OSError, subprocess.CalledProcessError):
        # Outside a git checkout the run still records the runner, testbench
        # and media hashes below; the source revision is simply unknown.
        commit = changed = None
    inputs['source_commit'] = commit
    inputs['source_tracked_diff_sha256'] = None if changed is None else hashlib.sha256(changed).hexdigest()
    inputs['source_has_tracked_changes'] = None if changed is None else bool(changed)
    inputs['runner_sha256'] = hashlib.sha256(Path(__file__).read_bytes()).hexdigest()
    bench = 'cores/fes-pcxt/sim/' + ('reboot_tb.cpp' if reboot else 'dos_tb.cpp')
    inputs['testbench_sha256'] = hashlib.sha256((ROOT / bench).read_bytes()).hexdigest()
    if args.scenario != 'dos' and not reboot and not service_test:
        inputs['media_builder_sha256'] = hashlib.sha256(Path(acceptance.__file__).read_bytes()).hexdigest()
        inputs['program_source_sha256'] = hashlib.sha256(acceptance.COM_SOURCE.read_bytes()).hexdigest() if args.scenario == 'com' else None
        inputs['program_sha256'] = disk_identity['program_sha256']
        inputs['base_floppy_sha256'] = disk_identity['base_sha256']
    inputs_path.write_text(json.dumps(inputs, indent=2) + '\n')
    for name in sim.CHIP_VENDORS:
        sim.verify_vendor(name)
    sim.cpu_roms(build)
    sources = tuple(p for p in sim.SYSTEM_SOURCES if not p.endswith('/pcxt_boot.sv')) + (
        'cores/fes-common/rtl/fes_computer_mailbox.v',
        'cores/fes-pcxt/rtl/pcxt_hid_keyboard.sv',
        'cores/fes-pcxt/rtl/pcxt_xt_keyboard_bat.sv',
        sim.MEMORY_SOURCES[-1], 'cores/fes-pcxt/sim/bios_top.sv', bench)
    subprocess.run([args.verilator, '--cc', '--exe', '--build', '-j', '4', '-Wall',
        '--timescale-override', '1ns/1ps',
        lint.config(args.verilator, ROOT / 'cores/fes-pcxt/sim/cpu.vlt', build), lint.config(args.verilator, ROOT / 'cores/fes-pcxt/sim/chipset.vlt', build),
        "-GWITH_FLOPPY=1'b1", "-GWITH_RUNTIME_MEDIA=1'b1", "-GWAIT_FOR_MEDIA=1'b1",
        "-GWITH_RUNTIME_KEYBOARD=1'b1", *(["-GWITH_WRITABLE=1'b1"] if args.writable_test or service_test else []), '--top-module', 'bios_top', '--Mdir', str(build), '-I' + str(build),
        '-I' + str(ROOT / 'cores/fes-common/generated'),
        *('-I' + str(sim.vendor_dir(name)) for name in sim.CHIP_VENDORS),
        '-CFLAGS', '-std=c++17 -O2' + firmware_flags + (' -DPCXT_WRITABLE_TEST=1' if args.writable_test else ''), '-I' + str(ROOT / 'cores/fes-pcxt/sim'),
        *(str(ROOT / path) for path in sources)], check=True)
    if args.prepare_only:
        print('Inputs and simulation compilation complete; no simulation run.', flush=True)
        return
    cmd = [str(build / 'Vbios_top'), str(build / 'firmware.bin'), str(build / 'floppy.img'), args.scenario]
    run_simulation(cmd, build, args.scenario)
    if reboot or service_test:
        return
    if args.writable_test:
        verify_snapshot(build)
        return
    if args.scenario == 'game':
        verify_game(build)
        return
    ppm = (build / 'dos.ppm').read_bytes()
    header = b'P6\n1280 720\n255\n'
    if not ppm.startswith(header):
        raise ValueError('DOS image has invalid PPM header')
    font = bytes.fromhex((build / 'font.hex').read_text())
    cells = (build / 'screen.bin').read_bytes()
    rows = [cells[r*160:(r+1)*160:2] for r in range(25)]
    label = b'FES COM PASS' if args.scenario == 'com' else b'FESXT'
    target_rows = [r for r, row in enumerate(rows) if label in row and
                   (args.scenario == 'com' or b'TXT' in row)]
    if len(target_rows) != 1:
        raise ValueError('DOS screen must contain exactly one expected row')
    proof = bios.verify_post_frame(ppm[len(header):], cells, font, label, target_rows[0])
    pending = build / 'result-pending.json'
    result = json.loads(pending.read_text())
    result['frame_check'] = proof
    pending.write_text(json.dumps(result, indent=2) + '\n')
    pending.replace(build / 'result.json')
    print('PASS 720p DOS ' + args.scenario + ' glyphs:', proof, flush=True)


def verify_snapshot(build):
    image = str(build / 'saved-floppy.img')
    original = subprocess.run(['mtype', '-i', image, '::FESXT.TXT'], check=True, capture_output=True).stdout
    saved = subprocess.run(['mtype', '-i', image, '::SAVE.TXT'], check=True, capture_output=True).stdout
    if not original or saved != original:
        raise ValueError('DOS copy not present or differs in captured floppy image')
    print('PASS DOS guest copy, SDRAM snapshot and restored image:', len(saved), 'file bytes', flush=True)


# SHA-256 of exact 1280x720 PPM output from the independently reviewed,
# deterministic simulation. The game runner and these hashes came in with
# 3d2e17f84 (#1387). The fixture itself is not redistributed.
GAME_FRAME_SHA256 = {
    'title-before-start': '6f7509b3c08e4dc08be1dec004e1259de90651494a2f7eadf545e5d9c847c7c8',
    'start-control': '04726527ce90309a946bf5a05a8332c138911b1be54c7106ee8cac1d71129c18',
    'start-key': 'b9a3b01486d222ea11f93f43dea34a40b2149a5f404b238608b2c3c6b9ed0121',
    'right-control': '40b7d567b4b6ed8cf7804a77bb3773070cd69571ece77bbc32aecabfda3fa9ff',
    'right-key': '35a22f48b2fb8088e22d75b7509a85acc74767b3a533febdaaf61059bb415b7c',
}


def verify_game(build):
    """Fail closed unless frames match the reviewed title, start and movement."""
    hashes = {}
    for name, expected in GAME_FRAME_SHA256.items():
        data = (build / (name + '.ppm')).read_bytes()
        if not data.startswith(b'P6\n1280 720\n255\n') or len(data) != 16 + 1280 * 720 * 3:
            raise ValueError('invalid game frame: ' + name)
        hashes[name] = hashlib.sha256(data).hexdigest()
        if hashes[name] != expected:
            raise ValueError('game frame differs from reviewed reference: ' + name)
    pending = build / 'result-pending.json'
    result = json.loads(pending.read_text())
    result['classification'] = 'host simulation only; reviewed game-frame reference matched'
    result['frame_sha256'] = hashes
    result['frame_reference_source'] = '3d2e17f84b26b45197e579aff7e43898360650e1'
    pending.write_text(json.dumps(result, indent=2) + '\n')
    pending.replace(build / 'result.json')
    print('PASS Digger title, Enter start and right movement vs reviewed frames', flush=True)


if __name__ == '__main__':
    main()
