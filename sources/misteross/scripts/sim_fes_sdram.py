#!/usr/bin/env python3
"""Check fes_sdram against timing-checking chip models at every board rate.

Each case builds fes_sdram_bench for one board, part table, clock rate,
CAS latency, burst length, row policy and PHY register depth, then runs the
C++ traffic driver. Pass cases need no timing violation, no data mismatch and
no lost request. Checker cases give the controller wrong timing or a wrong
PHY depth and must be caught. Fault cases damage the chip model and must be
seen as data mismatches. These are digital simulations: they do not establish
fitting, FPGA timing, the external IO window or board operation.
"""
from __future__ import annotations

import argparse
import concurrent.futures
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tomllib

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from scripts.verilator_waivers import lint_config
import importlib.util

ROOT = Path(__file__).resolve().parents[1]
RTL = ROOT / 'cores/fes-common/rtl/sdram'
SIM = ROOT / 'cores/fes-common/sim/sdram'
PARTS = RTL / 'parts.toml'
# The DE25 RAM tester's models: each one's rate, CAS latency and read capture.
MODEL_CLOCKS = ROOT / 'boards/de25nano/ramtest_managed/model_clocks.py'
# The steps a clock is cut into for a DE25 PHY case, so its capture clock can
# sit at the model's phase.
DE25_STEPS = 64
TIMES = ('t_rcd_ps', 't_rp_ps', 't_ras_ps', 't_rc_ps', 't_rrd_ps', 't_wr_ps', 't_rfc_ps',
         't_mrd_ps', 't_mrd_ck', 't_init_ps')


def load_parts(path=PARTS):
    data = tomllib.loads(path.read_text())
    parts = dict(data['parts'])
    for name, composite in data['composites'].items():
        members = [parts[member] for member in composite['of']]
        merged = dict(members[0])
        for key in TIMES:
            merged[key] = max(member[key] for member in members)
        merged['t_ras_max_ps'] = min(member['t_ras_max_ps'] for member in members)
        merged['refi_ps'] = min(member['refi_ps'] for member in members)
        merged['tck_min_ps'] = {cl: max(member['tck_min_ps'][cl] for member in members)
                                for cl in members[0]['tck_min_ps']}
        # Read-data validity: the latest access and the shortest hold.
        if all('t_ac_ps' in member for member in members):
            merged['t_ac_ps'] = {cl: max(member['t_ac_ps'][cl] for member in members)
                                 for cl in members[0]['t_ac_ps']}
            merged['t_oh_ps'] = min(member['t_oh_ps'] for member in members)
        for key in ('geometry', 'init_cke_low', 'init_order', 'emrs', 'refresh_period_ps',
                    'refresh_count'):
            values = {json.dumps(member.get(key), sort_keys=True) for member in members}
            if len(values) != 1:
                raise ValueError(f'{name}: members disagree on {key}')
        parts[name] = merged
    return parts, data['boards']


def cas_for(part, clk_ps):
    for cl in ('2', '3'):
        if clk_ps >= part['tck_min_ps'][cl]:
            return int(cl)
    raise ValueError(f'{clk_ps} ps is faster than the part allows')


def case(name, board, part, clk_ps, burst=1, open_row=1, out_regs=0, in_regs=0, expect='pass',
         fault=0, fault_chip=0, override=None, ops=None, mutate=None, de25_phy=0, window=None):
    # Rates are named by their period in picoseconds, so a datasheet minimum
    # period is reached exactly rather than through rounding.
    return dict(name=name, board=board, part=part, clk_ps=clk_ps, burst=burst,
                open_row=open_row, out_regs=out_regs, in_regs=in_regs, expect=expect,
                fault=fault, fault_chip=fault_chip, override=override or {}, ops=ops,
                mutate=mutate, de25_phy=de25_phy, window=window)


def de25_models(path=MODEL_CLOCKS):
    spec = importlib.util.spec_from_file_location('sim_fes_sdram_model_clocks', path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module.MODEL_CLOCKS


def de25_phy(entry, **override):
    """A DE25 PHY case's overrides for one RAM tester model: its CAS latency and read capture."""
    return {'CAS': entry['cas'], 'READ_SAMPLE_PS': entry['read_sample_ps'],
            'CAPTURE_PS': entry['capture_ps'], **override}


def cases(tier):
    out = []
    # Rate sweep: every board rate the part tables allow, both row policies.
    sweep = [
        ('de10-addon', 'de10-addon', (20000, 10000, 7500, 7000)),
        ('de10-addon', 'etron-em63b165ts-6', (6000,)),
        ('de25-board', 'de25-board', (20000, 10000, 7500)),
        ('de25-board', 'issi-is42vm16320g-6', (6000,)),
        ('de25-board', 'issi-is42vm16320g-5', (8000, 5000)),
    ]
    for board, part, periods in sweep:
        for clk_ps in periods:
            for open_row in (1, 0):
                if tier == 'smoke' and (open_row == 0 or clk_ps not in (10000, 7500, 7000, 5000)):
                    continue
                policy = {'BANK_LOW': 0 if open_row else 1}
                tag = f'{board}-{part}-{1e6 / clk_ps:.1f}mhz-{"open" if open_row else "close"}'
                out.append(case(tag + '-bl1', board, part, clk_ps, open_row=open_row,
                                out_regs=1, in_regs=1, override=policy))
                if tier == 'full':
                    out.append(case(tag + '-bl4', board, part, clk_ps, burst=4,
                                    open_row=open_row, out_regs=1, in_regs=2, override=policy))
    # The real DE25 board PHY (fes_sdram_de25) at each managed RAM tester
    # model's rate, CAS latency and read capture: the chips run on its inverted
    # forwarded clock and it captures on its capture clock.
    for model, entry in de25_models().items():
        if 'sweep' in entry:
            # A sweep model has no fixed read sample; the sweep cases below
            # and ramtest_managed/sim.py's sweep bench cover its PHY.
            continue
        for open_row in (1, 0):
            for burst in (1, 4):
                if tier == 'smoke' and (open_row == 0 or burst != 1):
                    continue
                out.append(case(f'de25-phy-{model}-{"open" if open_row else "close"}-bl{burst}',
                                'de25-board', 'de25-board', entry['clk_ps'], burst=burst,
                                open_row=open_row, de25_phy=1,
                                override=de25_phy(entry, BANK_LOW=0 if open_row else 1)))
    # The sweep PHY (fes_sdram_de25_sweep) at 100 MHz, CAS 2, against a word
    # held for one clock centred 17.5 ns after the chip edge that launches it:
    # 32.5 ns, 3 clocks and a quarter, after the READ's edge. Samples inside
    # that clock, on each phase path (early fall, rise, late fall) and both
    # whole-clock settings, read every word; samples outside it read the
    # neighbouring word.
    for steps, expect in ((180, 'pass'), (196, 'pass'), (208, 'pass'), (216, 'pass'),
                          (232, 'pass'), (236, 'pass'), (170, 'mismatch'), (246, 'mismatch')):
        clock, phase = divmod(steps, DE25_STEPS)
        if tier == 'smoke' and steps not in (180, 208, 232, 246):
            continue
        out.append(case(f'de25-sweep-s{steps}-{expect}', 'de25-board', 'de25-board', 10000,
                        de25_phy=2, expect=expect, ops=None if expect == 'pass' else 2000,
                        override={'CAS': 2, 'READ_SAMPLE_PS': 17500, 'SWEEP_PHASE': phase,
                                  'SWEEP_CLOCK': clock}))
    # PHY depth and burst corners at the common DE10 rate.
    for burst, out_regs, in_regs in ((1, 0, 0), (2, 0, 1), (8, 2, 1)):
        if tier == 'smoke' and burst != 8:
            continue
        out.append(case(f'de10-phy-bl{burst}-o{out_regs}-i{in_regs}', 'de10-addon', 'de10-addon',
                        10000, burst=burst, out_regs=out_regs, in_regs=in_regs))
    # The checker catches a controller that breaks the rules.
    checker = [
        ('trcd', {'T_RCD_PS': 1000}),
        ('trp', {'T_RP_PS': 1000}),
        ('tras', {'T_RAS_PS': 1000}),
        ('trfc', {'T_RFC_PS': 1000}),
        ('refi', {'T_REFI_PS': 40000000}),
        ('twr', {'T_WR_PS': 1000}),
        ('broadcast', {'CS_BROADCAST': 1}),
    ]
    for tag, override in checker:
        if tier == 'smoke' and tag not in ('trcd', 'refi', 'broadcast'):
            continue
        # tWR binds after a burst's last beat. At BL1 the scheduler's
        # two-clock command spacing already puts a write's precharge two
        # clocks after it, the part's tWR at this rate, so a short tWR could
        # not show there.
        out.append(case(f'checker-{tag}', 'de10-addon', 'de10-addon', 7000,
                        burst=4 if tag == 'twr' else 1, out_regs=1,
                        in_regs=1, expect='violation', override=override, ops=4000))
    # The addon's shared DQM pins corrupt data unless the controller knows.
    out.append(case('checker-shared-dqm', 'de10-addon', 'de10-addon', 7000, burst=4, out_regs=1,
                    in_regs=1, expect='mismatch', override={'DQM_ON_ADDR': 0}, ops=4000))
    # A head row compare taken from the wrong row, when q0 takes q1 or when a
    # request fills the empty head, reads or writes another row of the bank:
    # the bench must reach both.
    take_q1 = 'col_apply && q1_v ? q1_a[COLB + BANK_W +: ROW_W] :'
    fill = 'col_apply || !q0_v ? req_addr[COLB + BANK_W +: ROW_W] : q0_row;'
    # The traffic fills an empty head on a row miss rarely, so that case runs
    # longer.
    for tag, mutate, ops in (('q1', (take_q1, 'col_apply && q1_v ? q0_row :', 1), 4000),
                             ('fill', (fill, 'col_apply ? req_addr[COLB + BANK_W +: ROW_W] : q0_row;', 1),
                              40000)):
        out.append(case(f'checker-stale-row-{tag}', 'de10-addon', 'de10-addon', 10000, out_regs=1,
                        in_regs=1, expect='mismatch', ops=ops, mutate=mutate))
    out.append(case('checker-phy-depth', 'de25-board', 'de25-board', 10000, out_regs=1, in_regs=1,
                    expect='mismatch', override={'PHY_ERR': 1}, ops=2000))
    # The DE25 PHY told it takes read data a clock late, at each model.
    depth = 'localparam integer PHY_READ_EXTRA = NEXT_EDGE + (FALL_STAGE ? 1 : 0) - CAS - 1;'
    for model, entry in de25_models().items():
        if 'sweep' in entry:
            continue
        out.append(case(f'checker-de25-phy-depth-{model}', 'de25-board', 'de25-board',
                        entry['clk_ps'], de25_phy=1, expect='mismatch', ops=2000,
                        override=de25_phy(entry),
                        mutate=(depth, depth.replace(' - 1;', ';'), 1, 'fes_sdram_de25.v')))
    # The refresh window: owed refreshes start only while refresh_allow is
    # high (a quarter of the time here), or once REFRESH_POSTPONE are owed,
    # and the chip still sees its refresh rate. With the window never open
    # every refresh is a postponed one. With the window's gate taken out of
    # the controller, refreshes start outside it.
    sdram = de25_models()['sdram']
    windowed = de25_phy(sdram, BANK_LOW=0, REFRESH_WINDOW=1, REFRESH_POSTPONE=8)
    for tag, window in (('quarter', (64, 16)), ('shut', (64, 0))):
        out.append(case(f'de25-phy-refresh-window-{tag}', 'de25-board', 'de25-board', sdram['clk_ps'],
                        de25_phy=1, override=windowed, window=window))
    gate = '(owed != 0 && !q0_v && (REFRESH_WINDOW == 0 || refresh_allow));'
    out.append(case('checker-refresh-window', 'de25-board', 'de25-board', sdram['clk_ps'],
                    de25_phy=1, expect='outside', ops=4000, override=windowed, window=(64, 16),
                    mutate=(gate, '(owed != 0 && !q0_v);', 1)))
    # Chip faults are seen as data errors.
    for fault in range(1, 10):
        if tier == 'smoke' and fault not in (2, 3):
            continue
        out.append(case(f'fault-{fault}', 'de10-addon', 'de10-addon', 10000, out_regs=1, in_regs=1,
                        expect='mismatch', fault=fault, fault_chip=1, ops=2000))
    return out


def parameters(spec, parts, boards):
    board = boards[spec['board']]
    part = parts[spec['part']]
    clk = spec['clk_ps']
    cas = cas_for(part, clk)
    geometry = part['geometry']
    emrs = part.get('emrs')
    params = {
        'CLK_PS': clk, 'CAS': cas, 'BURST': spec['burst'], 'OPEN_ROW': spec['open_row'],
        'ROW_W': geometry['row_w'], 'COL_W': geometry['col_w'], 'BANK_W': geometry['bank_w'],
        'CS_COUNT': board['cs_count'], 'CS_BROADCAST': board['cs_broadcast'],
        'ENCODED_CS': board['encoded_cs'], 'DQM_ON_ADDR': board['dqm_on_addr'],
        'SHARED_DQM': board['dqm_on_addr'], 'OUT_REGS': spec['out_regs'],
        'IN_REGS': spec['in_regs'], 'DE25_PHY': spec['de25_phy'],
        'T_RCD_PS': part['t_rcd_ps'], 'T_RP_PS': part['t_rp_ps'], 'T_RAS_PS': part['t_ras_ps'],
        'T_RC_PS': part['t_rc_ps'], 'T_RRD_PS': part['t_rrd_ps'], 'T_WR_PS': part['t_wr_ps'],
        'T_RFC_PS': part['t_rfc_ps'], 'T_MRD_PS': part['t_mrd_ps'], 'T_MRD_CK': part['t_mrd_ck'],
        'T_REFI_PS': part['refi_ps'], 'T_INIT_PS': part['t_init_ps'],
        'INIT_CKE_LOW': part['init_cke_low'],
        'EMRS': 1 if emrs else 0, 'EMRS_BA': emrs['ba'] if emrs else 2,
        'EMRS_VALUE': emrs['value'] if emrs else 0,
        'M_T_RCD_PS': part['t_rcd_ps'], 'M_T_RP_PS': part['t_rp_ps'],
        'M_T_RAS_PS': part['t_ras_ps'], 'M_T_RAS_MAX_PS': part['t_ras_max_ps'],
        'M_T_RC_PS': part['t_rc_ps'], 'M_T_RRD_PS': part['t_rrd_ps'],
        'M_T_WR_PS': part['t_wr_ps'], 'M_T_RFC_PS': part['t_rfc_ps'],
        'M_T_MRD_PS': part['t_mrd_ps'], 'M_T_MRD_CK': part['t_mrd_ck'],
        'M_T_INIT_PS': part['t_init_ps'],
        'M_T_REFI_PS': part['refresh_period_ps'] // part['refresh_count'],
        'M_INIT_ORDER': part['init_order'],
    }
    params.update(spec['override'])
    burst_w = {1: 0, 2: 1, 4: 2, 8: 3}[spec['burst']]
    addr_w = (1 if board['cs_count'] > 1 else 0) + geometry['row_w'] + geometry['bank_w'] + \
        geometry['col_w'] - burst_w
    refi_cycles = part['refi_ps'] // clk
    defines = {'BURST': spec['burst'], 'ADDR_W': addr_w, 'CS_COUNT': board['cs_count'],
               'DE25_PHY': spec['de25_phy'],
               'REFI_CYCLES': refi_cycles, 'CLK_KHZ': 10**9 // clk}
    if spec['de25_phy']:
        # The capture clock rises at the step nearest its phase after clk.
        params['STEPS'] = DE25_STEPS
        if spec['de25_phy'] == 2:
            cap_step = params['SWEEP_PHASE']
        else:
            cap_step = round(params.get('CAPTURE_PS', clk // 2) * DE25_STEPS / clk) % DE25_STEPS
        defines.update(STEPS=DE25_STEPS, CAP_STEP=cap_step or DE25_STEPS)
    return params, defines


def run(spec, verilator, parts, boards, output_root):
    try:
        params, defines = parameters(spec, parts, boards)
    except ValueError as error:
        return spec, False, str(error), {}
    output = output_root / spec['name']
    output.mkdir(parents=True, exist_ok=True)
    cflags = '-std=c++17 -O2 ' + ' '.join(f'-D{k}={v}' for k, v in defines.items())
    rtl = {name: RTL / name for name in ('fes_sdram.v', 'fes_sdram_de25.v', 'fes_sdram_de25_sweep.v')}
    if spec['mutate']:
        old, new, count, *target = spec['mutate']
        target = target[0] if target else 'fes_sdram.v'
        text = rtl[target].read_text()
        if text.count(old) != count:
            return spec, False, f'cannot construct the negative control: {old!r}', {}
        # Keep the copy's path ending fes-common/rtl/sdram/<name>, so the lint
        # waivers that name the controller apply to it.
        rtl[target] = output / 'fes-common' / 'rtl' / 'sdram' / target
        rtl[target].parent.mkdir(parents=True, exist_ok=True)
        rtl[target].write_text(text.replace(old, new))
    build = subprocess.run([
        verilator, *lint_config(verilator),
        *((str(SIM / 'verilator.vlt'),) if lint_config(verilator) else ()),
        '--cc', '--exe', '--build', '-j', '2',
        '--top-module', 'fes_sdram_bench', '-Wall', '-Wno-WIDTHEXPAND', '-Wno-WIDTHTRUNC',
        '-Wno-BLKSEQ', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM', '-Wno-DECLFILENAME',
        '-Wno-VARHIDDEN',
        '--Mdir', str(output), '-CFLAGS', cflags,
        *(f'-G{k}={v}' for k, v in params.items()),
        *map(str, rtl.values()), str(SIM / 'fes_sdram_chip.v'), str(SIM / 'fes_sdram_bench.v'),
        str(SIM / 'fes_sdram_tb.cpp'),
    ], cwd=ROOT, capture_output=True, text=True)
    if build.returncode:
        return spec, False, build.stdout + build.stderr, {}
    plus = [f'+expect={spec["expect"]}', f'+fault={spec["fault"]}',
            f'+fault_chip={spec["fault_chip"]}']
    if spec['ops']:
        plus.append(f'+ops={spec["ops"]}')
    if spec['window']:
        plus += [f'+window_period={spec["window"][0]}', f'+window_len={spec["window"][1]}']
    executable = str(output / 'Vfes_sdram_bench')
    reset_text = ''
    if spec['de25_phy'] and spec['expect'] == 'pass':
        for phase in ('high', 'low'):
            reset_result = subprocess.run([executable, *plus, f'+reset_test={phase}'], cwd=output,
                                          capture_output=True, text=True)
            phase_text = reset_result.stdout + reset_result.stderr
            reset_text += f'RESET TEST phase={phase}\n{phase_text}'
            if reset_result.returncode:
                return spec, False, reset_text, {}
    result = subprocess.run([executable, *plus], cwd=output, capture_output=True, text=True)
    text = reset_text + result.stdout + result.stderr
    match = re.search(r'^RESULT (.*)$', text, re.M)
    fields = dict(item.split('=', 1) for item in match.group(1).split()) if match else {}
    fields.update(cas=params['CAS'], clk_ps=params['CLK_PS'])
    return spec, result.returncode == 0, text, fields


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--verilator', default=os.environ.get('VERILATOR', 'verilator'))
    parser.add_argument('--tier', choices=('smoke', 'full'), default='full')
    parser.add_argument('--case', action='append', help='run only cases whose name contains this')
    parser.add_argument('--jobs', type=int, default=max(1, min(8, (os.cpu_count() or 2) // 2)))
    args = parser.parse_args()
    if os.environ.get('FES_TOOLCHAIN_CACHE_ROOT') or os.environ.get('CACHE_ROOT'):
        parser.error('simulation does not use the shared compiler cache')
    parts, boards = load_parts()
    selected = [spec for spec in cases(args.tier)
                if not args.case or any(text in spec['name'] for text in args.case)]
    if not selected:
        parser.error('no case selected')
    output_root = ROOT / 'build/sim/fes-sdram'
    output_root.mkdir(parents=True, exist_ok=True)
    failures = []
    summary = []
    with concurrent.futures.ThreadPoolExecutor(args.jobs) as pool:
        futures = [pool.submit(run, spec, args.verilator, parts, boards, output_root)
                   for spec in selected]
        for future in concurrent.futures.as_completed(futures):
            spec, ok, text, fields = future.result()
            line = (f'{"PASS" if ok else "FAIL"} {spec["name"]} expect={spec["expect"]} '
                    f'CL{fields.get("cas", "?")} '
                    f'seq_read={fields.get("seq_read_mbs", "-")}MB/s '
                    f'seq_write={fields.get("seq_write_mbs", "-")}MB/s '
                    f'random_read={fields.get("random_read_mbs", "-")}MB/s '
                    f'violations={fields.get("violations", "-")} '
                    f'mismatches={fields.get("mismatches", "-")}')
            print(line, flush=True)
            summary.append(dict(spec, ok=ok, **fields))
            if not ok:
                failures.append(spec['name'])
                print(text[-4000:], flush=True)
    summary.sort(key=lambda row: row['name'])
    (output_root / f'summary-{args.tier}.json').write_text(json.dumps(summary, indent=1) + '\n')
    if failures:
        print('FAILED:', ' '.join(sorted(failures)))
        return 1
    print(f'fes_sdram: {len(summary)} cases passed')
    return 0


if __name__ == '__main__':
    sys.exit(main())
