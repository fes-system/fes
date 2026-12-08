#!/usr/bin/env python3
"""The DDR port 0 latency probe on the DE25 pc386 machine, in simulation.

system_tb (cores/fes-pc386/sim) on pc386_de25_sim as sim.py builds the 486SX,
with ddrlat.py's change to the derived pc386_system: pc386_ddrlat_cpu in the
CPU's place, its window 2^--window-log2 clocks. The bench launches the machine
on a blank disk as the runtime does, waits for --windows records, stops it,
and writes the disk the probe wrote and its own count of every latency it saw
at the probe's port. This decodes the disk with scripts/de25_ddrlat_decode.py
(the decoder a kit run uses) and requires each record's histograms to be the
bench's, bin for bin; and, for one read in flight, the first-beat histogram to
be the one the bench counted at the arbiter's port 0, GUARD_CLOCKS later.
Host-only: no kit, package or routed result, and no Quartus.

    python3 boards/de25nano/pc386/ddrlat_sim.py [--jobs N] [--windows N]
"""
from pathlib import Path
import argparse
import importlib.util
import json
import subprocess
import sys

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
REPOSITORY = ROOT.parents[1]
sys.path.insert(0, str(ROOT))
sys.path.insert(0, str(HERE))
from scripts import sim_fes_pc386 as sim  # noqa: E402
import ddrlat  # noqa: E402
import sim as de25  # noqa: E402

# fes_hps_ddr_guard between the probe and the arbiter: one command register and
# two response registers.
GUARD_CLOCKS = 3
DISK_BYTES = 8 << 20
ROM_WORDS = 6144          # pc386_rom's 96 KiB, which the probe never reads


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def testbench(args, build) -> Path:
    """system_tb on pc386_de25_sim with the probe for a CPU, at the 486SX's DE25 rates."""
    output = sim.OUTPUT
    output.mkdir(parents=True, exist_ok=True)
    rom = output / 'filled-rom.hex'
    rom.write_text(('a5' * 16 + '\n') * ROM_WORDS)
    parameters = {**build.machine_parameters(ddrlat.MODEL), 'ROM_HEX': f'"{rom}"', 'I486': f"1'b{de25.I486}",
                  'VBE': f"1'b{build.VBE}", 'X87_PRESENT': 0}
    swap = de25.derived_sources(output / 'derived' / 'rtl', ddrlat.MODEL)
    system = swap[ROOT / 'cores/fes-pc386/rtl/pc386_system.sv']
    system.write_bytes(ddrlat.retarget_cpu(system.read_bytes())[0])
    guard = output / 'derived' / 'rtl' / de25.COMMON_GUARD.name
    guard.write_bytes(de25.derive.retarget_window_guard(de25.COMMON_GUARD.read_bytes())[0])
    disk = ROOT / 'cores/fes-pc386/rtl/pc386_disk.sv'
    rtl = (tuple(swap.get(path, path) for path in sim.SYSTEM_RTL if path != disk) + de25.DE25_RTL
           + (guard, ROOT / ddrlat.RTL, sim.CORE / 'sim/ddrlat_probe.vlt'))
    sim.verilate(args.verilator, 'system', 'pc386_de25_sim', rtl, sim.CORE / 'sim/system_tb.cpp', [], args.jobs,
                 parameters, include=(HERE / 'generated',),
                 flags=('-Wno-TIMESCALEMOD', '-Wno-SYNCASYNCNET', '-Wno-UNUSEDPARAM', f'-I{HERE / "generated"}', '--prefix',
                        'Vpc386_system', '-CFLAGS', '-DFES_PC386_DE25 -DFES_PC386_DDRLAT'),
                 defines=('FES_PC386_DE25', f'PC386_DDRLAT_WINDOW_LOG2={args.window_log2}'))
    return output / 'system' / 'obj' / 'Vpc386_system'


def shifted(bins, clocks):
    """A 0..254 and overflow histogram of the same samples, each `clocks` later."""
    result = [0] * 256
    for value, count in enumerate(bins):
        result[min(value + clocks, 255)] += count
    return result


def failures(records, expected, args, clock_hz, decode):
    """Everything in which the probe's records are not the bench's own count."""
    found = []
    by_window = {record['window']: record for record in records}
    counted = {window['window']: window for window in expected['windows']}
    # The bench's holds reset the machine, and the probe with it: window 0's record is the one written
    # after the last of them, and the bench's count for a window is its last.
    if sorted(by_window) != list(range(args.windows)):
        found.append(f'records for windows {sorted(by_window)}, not 0..{args.windows - 1}')
    if not set(by_window) <= set(counted):
        found.append(f'the bench counted windows {sorted(counted)} only')
    phases = {}
    for number, record in sorted(by_window.items()):
        mine = counted.get(number)
        if mine is None:
            continue
        name = f'window {number}'
        phases[record['phase']] = phases.get(record['phase'], 0) + 1
        # The bench plants non-zero memory, so here data errors are expected, and must be the bench's count.
        found += [f'{name}: {fault}' for fault in decode.faults(record) if not fault.startswith('data_errors')]
        if not record['data_errors']:
            found.append(f'{name}: no read met the memory the bench planted')
        shape = {0: (1, 1), 1: (4, 1), 2: (4, 2)}[number % 3]
        if (record['phase'], record['beats_per_read'], record['outstanding']) != (number % 3, *shape):
            found.append(f'{name}: phase {record["phase"]} of {record["beats_per_read"]} beats, '
                         f'{record["outstanding"]} outstanding')
        if mine['beats_per_read'] != record['beats_per_read']:
            found.append(f'{name}: the bench saw bursts of {mine["beats_per_read"]}')
        if decode.clock_hz(record) != clock_hz:
            found.append(f'{name}: the record names {float(decode.clock_hz(record))} Hz')
        if record['window_clocks'] != 1 << args.window_log2 or record['run_clocks'] <= record['window_clocks']:
            found.append(f'{name}: {record["run_clocks"]} clocks of a {record["window_clocks"]} window')
        for field, theirs in (('commands', 'commands'), ('beats', 'beats'), ('data_errors', 'nonzero_beats'),
                              ('stray_beats', 'stray_beats')):
            if record[field] != mine[theirs]:
                found.append(f'{name}: {field} {record[field]}, the bench counted {mine[theirs]}')
        for hist, theirs in mine['histograms'].items():
            ours = record['histograms'][hist]
            for key in ('count', 'sum', 'min', 'max', 'bins'):
                if ours[key] != theirs[key] and not (key == 'sum' and not theirs['count']):
                    found.append(f'{name}: {hist} {key} differs from the bench\'s count')
        if record['histograms']['first']['count'] < 100:
            found.append(f'{name}: only {record["histograms"]["first"]["count"]} reads')
        if record['outstanding'] == 1:
            at_arbiter = mine['w0']['first_from_presentation']['bins']
            if record['histograms']['first']['bins'] != shifted(at_arbiter, GUARD_CLOCKS):
                found.append(f'{name}: first-beat latency is not the arbiter port\'s plus {GUARD_CLOCKS} clocks')
    for phase in (0, 1, 2):
        if phases.get(phase, 0) < 2:
            found.append(f'phase {phase} has {phases.get(phase, 0)} windows, not two')
    return found


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--jobs', type=int, default=4)
    parser.add_argument('--verilator', default='verilator')
    parser.add_argument('--windows', type=int, default=6, help='records to take: two a phase (default 6)')
    parser.add_argument('--window-log2', type=int, default=18, help='the window in simulation, 2^N clocks (default 18)')
    parser.add_argument('--limit-seconds', type=float, default=1.0, help='guest seconds before the bench gives up')
    parser.add_argument('--seed', default='0', help="the DDR model's seed")
    args = parser.parse_args()
    sim.OUTPUT = ROOT / 'build/sim/de25-pc386-ddrlat'
    decode = load(REPOSITORY / 'scripts/de25_ddrlat_decode.py', 'de25_ddrlat_decode')
    build = load(HERE / 'build.py', 'de25_pc386_build')
    clock = build.model_clock(ddrlat.MODEL)
    directory = sim.OUTPUT / 'system'
    try:
        binary = testbench(args, build)
        blank, written, counted = directory / 'blank.img', directory / 'ddrlat-disk.img', directory / 'ddrlat-expected.json'
        blank.write_bytes(bytes(DISK_BYTES))
        for stale in (written, counted):
            stale.unlink(missing_ok=True)
        command = [str(binary), '--disk', str(blank), '--clock-hz', str(round(clock['hz'])), '--limit-seconds',
                   str(args.limit_seconds), '--seed', args.seed, '--ddrlat-windows', str(args.windows),
                   '--ddrlat-image', str(written), '--ddrlat-expected', str(counted)]
        log = directory / 'system.log'
        with log.open('w') as stream:
            run = subprocess.run(command, cwd=directory, stdout=stream, stderr=subprocess.STDOUT, text=True)
        text = log.read_text()
        for line in text.splitlines():
            if line.split(' ', 1)[0] in ('CHECK', 'END', 'DDRLAT', 'MAILBOX') or line.startswith('system_tb'):
                print(line)
        if run.returncode:
            raise sim.SimError(f'system_tb exited {run.returncode}; see {log}')
        records = decode.records([written])
        expected = json.loads(counted.read_text())
    except (sim.SimError, OSError, ValueError) as error:
        print(f'FAIL de25 ddrlat: {error}', file=sys.stderr)
        return 1
    decoded = directory / 'ddrlat.json'
    decoded.write_text(json.dumps({'format': 'fes-ddrlat-v1', 'records': [decode.summary(r) for r in records]},
                                  indent=1, sort_keys=True) + '\n')
    for record in map(decode.summary, records):
        first, stall = record['histograms']['first'], record['histograms']['stall']
        print('WINDOW %d phase %d (%s): %d reads, first beat min %d mean %.2f max %d clocks '
              '(%.1f / %.1f / %.1f ns), stall max %d, data errors %d'
              % (record['window'], record['phase'], record['phase_name'], record['commands'], first['min'],
                 first['mean'], first['max'], first['min_ns'], first['mean_ns'], first['max_ns'], stall['max'],
                 record['data_errors']))
    found = failures(records, expected, args, clock['clock'], decode)
    for failure in found:
        print('FAILURE', failure)
    print('DECODED', decoded)
    print(('FAIL' if found else 'PASS') + ' de25 ddrlat: %d records against the bench\'s own count' % len(records))
    return 1 if found else 0


if __name__ == '__main__':
    sys.exit(main())
