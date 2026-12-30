"""Fitted DS Bank B and 50 MHz reference-domain evidence.

The clock50 calibration reader holds a successful status until configuration
reset. Its level enters the AXI clock through two registers. The EMIF's
controller-ready output is synchronous to that port. The HDMI configuration
release shares clock50 but must have no loads in the calibration controller.
The same reset inventory identifies the live stereo bits. Check each timed
transfer to the audio PLL before comparing the combined scanout CDC table.
"""
import hashlib
import json
from pathlib import Path
import re
import subprocess

from boards.de25nano.scanout import bridge_reset, machine_findings, output_reset, video_outputs
from scripts.fes_build_common import BuildError

HERE = Path(__file__).resolve().parent
POLICY = 'de25-nds-bank-b-v4'
PROJECT = Path('combined/hps/project')
REF = 'fes_video_inst|video_clock|iopll_0_refclk'
BUS = bridge_reset.PERIPHERAL
VIDEO = 'fes_video_inst|'
SDM = ('auto_fab_0|alt_sld_fab_0|alt_sld_fab_0|agilexconfigreset|user_reset|'
       'sdm_gpo_out_user_reset~internal_ctrl_clock.reg')
CONFIG = VIDEO + 'config_reset|sync_regs'
CAL = 'nds_cal_reset|sync_regs'
PORT = 'fpga_ddr|bank|port_reset|sync_regs'
ROOTS = {CONFIG: {SDM, 'fes_top_reset_inst|sync_regs[1]',
                  VIDEO + 'video_clock|iopll_0|tennm_ph2_iopll~pll_ctrl_reg'},
         CAL: {SDM}, PORT: {SDM}}
QUALIFIED = VIDEO + 'qualified_sync'
REMOTE = set(output_reset.STAGES) | {QUALIFIED + '[0]'}
READER = 'fpga_ddr|bank|calibration|'
LEVEL = READER + 'calibrated'
META = 'fpga_ddr|calibrated_sync[0]'
SECOND = 'fpga_ddr|calibrated_sync[1]'
READY = 'fpga_ddr|ready_q'
PORT_PIPELINE = {META, SECOND, READY}
SESSION = 'soc_inst|subsys_periph|fes_scanout|fes_scanout|session|'
BANK = 'fpga_ddr|bank|memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0'
ARCH = BANK + '|emif_arch_top|arch_emif_0.arch0_1ch_per_io.arch_0|'
LOCK_CLEAR = {ARCH + 'lock_sync_inst|' + pin for pin in ('din_s1', 'dreg[0]', 'dreg[1]')}
CAL_IP = BANK + '|emif_arch_top|io0.calip_0|cal_0|cal_arch_0|'
HARD_FROM = ARCH + 'wrapper_fahmc_wide|gen_hmc_c2p_fa.fa_c2p_hmc~hmc_fa_reg'
HARD_TO = ARCH + 'wrapper_hmc_wide|gen_tennm_wide.hmc~hmc_core_reg'
IP_SDC = 'EMIF_Qsys_emif_ddr4a_0_emif_io96b_lpddr4_510_rplrc7y.sdc'
IP_PATH = 'fes_fpga_ddr/ip/EMIF_Qsys/EMIF_Qsys_emif_ddr4a_0/emif_io96b_lpddr4_510/synth/' + IP_SDC
CDC_ROW = [LEVEL, META, REF, BUS, 'Asynchronous transfer', '']
PCM_SOURCE = 'fes_audio_inst|audio|held_sample'
PCM_TARGET = 'fes_audio_inst|audio|pcm'
# Direct DAC output has six constant low bits in each channel. After
# selectable attenuation those bits carry signal too.
PCM_BITS = {20: (*range(6, 16), *range(22, 32)), 32: tuple(range(32))}
PCM_CHECKS = {
    'setup': ('Max Delay Exception', '47: set_max_delay', '10.000'),
    'hold': ('Min Delay Exception', '48: set_min_delay', '0.000'),
    'data': ('Max Delay Exception (Datapath Only)', '45: set_data_delay', '10.000'),
}
REPORTS = {'topology.tsv', 'paths.tsv', 'mode-copies.tsv', *(f'calibration-{i}.rpt' for i in range(4)),
           *(f'pcm-{i}-{kind}.rpt' for i in range(4) for kind in PCM_CHECKS)}
# Compiled paths, including the derived board wrapper that checks AXI-Lite
# RRESP and connects the port reset to EMIF independently of guest reset.
PINNED = {
    'fes_fpga_ddr/nds_emif.sv': '0d2c8f8247717b0905730f8e57a86cfc7579883797e9ebf7c8d3b6ea60a1de95',
    'fes_fpga_ddr/nds_emif_board.v': '1265b5968a4ba7245082bd009f6d451911dc33051a489f8c2aae13d528815198',
    'fes_fpga_ddr/fes_mister_lpddr_calibration.v': 'f9cd325706d911a88dab832a6fafd03b4f070a283452a84e8357a60ec0531800',
    'fes_mailbox/fes_de25_top_reset.v': '02b156aa9c08bbe5e1e4244f6c068fcfba84ea96f4132624d14de4034e79ce8a',
    'fes_mailbox/fes_de25_scanout_board.v': '2e14ffb7a5dc7e38b70a4f1cd3a28c2451b8420eb8c0fec2d174125740d8e74e',
    'fes_mailbox/nds-clocks.sdc': '5d0052863edb52807383b96f3c9ccedec5f94dc5cb0a45f99d07e38f916e38ef',
    'fes_mailbox/clocks.sdc': '1f91823522dbe396ca2090de205347a54a1dc11dcfdb07568779b45a47844adb',
    IP_PATH: '43611a9c8df379bcc12a1e74c06d3f12d0422fdbe88a2bef7617a3fb08602af9',
}


def require(ok, why):
    if not ok:
        raise BuildError('DS Bank B: ' + why)


def require_timing(standard):
    """Numerical DS clocks in addition to the common DE25 summaries."""
    from boards.de25nano.producers.review_audio_clocks import NDS_MASTER
    expected = {(kind, clock) for kind in ('Setup', 'Hold', 'Recovery', 'Removal')
                for clock in (NDS_MASTER, REF)}
    expected.update(('Setup Data Delay', clock) for clock in (NDS_MASTER, BUS, video_outputs.CLOCK))
    expected.update(('Minimum Pulse Width', clock) for clock in
                    (NDS_MASTER, REF, BUS, video_outputs.CLOCK, BANK + '_0_phy_clk_0',
                     'de25_i2s_bit_clock', 'de25_i2s_word_clock',
                     'de25_i2s_bit_clock_output', 'de25_i2s_word_clock_output'))
    # The forwarded bit clock has a setup check only. The bank's internal
    # PHY hold check is separate from the constrained calibration transfer.
    expected.update({('Setup', 'de25_i2s_bit_clock_output'), ('Hold', BANK + '_0_phy_clk_0')})
    missing = expected - standard
    require(not missing, 'missing numerical clock checks ' + str(sorted(missing)))


def compiled_source(directory):
    from boards.de25nano.scanout import async_inputs as a
    require(bridge_reset.selected(directory) == bridge_reset.NDS_POLICY, 'wrong memory or clock profile')
    project = Path(directory) / PROJECT
    require(not (project / 'golden_top.qsf').is_symlink(), 'linked project assignments')
    inputs = json.loads((project.parent / 'inputs.json').read_bytes())
    profile = inputs['standard_zx81']
    memory = profile['fpga_ddr']
    require(profile['core'] == 'fes.nds' and memory['clock_hz'] == 100000000 and
            profile['standard_sdc_sha256'] == PINNED['fes_mailbox/nds-clocks.sdc'], 'changed project')
    assignments = [' '.join(x.split()) for x in (project / 'golden_top.qsf').read_text().splitlines()]
    result = {}
    for name, digest in {**PINNED, 'golden_top.v': inputs['scanout']['compiled_top_sha256']}.items():
        path = project / name
        require(path.is_file() and not path.is_symlink() and path.resolve().is_relative_to(project.resolve())
                and a.sha(path) == digest, 'changed ' + name)
        if name not in {IP_PATH, 'golden_top.v'}:
            hashes = memory['source_sha256'] if name.startswith('fes_fpga_ddr/') else profile['staged_source_sha256']
            require(hashes.get(name) == digest, 'unbound ' + name)
            if name != 'fes_mailbox/clocks.sdc':  # sourced by nds-clocks.sdc
                kind = {'.sv': 'SYSTEMVERILOG_FILE', '.v': 'VERILOG_FILE', '.sdc': 'SDC_FILE'}[path.suffix]
                require(assignments.count(f'set_global_assignment -name {kind} {name}') == 1, 'unselected ' + name)
        result[name] = digest
    top = ' '.join(re.sub(r'/\*.*?\*/|//[^\n]*', '', (project / 'golden_top.v').read_text(), flags=re.S).split())
    require(top.count("fes_de25_top_reset nds_cal_reset ( .clk(CLOCK0_50), .ninit_done(ninit_done), "
                      ".pll_locked(1'b1), .reset_n(cal_reset_n) ); nds_emif fpga_ddr ( "
                      ".clock50(CLOCK0_50), .cal_reset_n(cal_reset_n), .ninit_done(ninit_done),") == 1 and
            top.count('.ddram_clk(fpga_ddr_clk)') == top.count('.fes_scanout_fpga_ddr_clk(fpga_ddr_clk)') == 1 and
            top.count('.axi_reset(fpga_ddr_axi_reset)') == top.count('.fes_scanout_fpga_ddr_axi_reset(fpga_ddr_axi_reset)') == 1,
            'changed Bank B reset or clock wiring')
    return result


def rows(directory, name, width):
    with (directory / name).open() as stream:
        for line in stream:
            fields = line.rstrip('\n').split('\t')
            require(len(fields) == width and all(fields), 'malformed row in ' + name)
            yield fields


# Backpressure reaches the loader's Avalon bridge and its response
# accounting. The audio source registers also see the hold. These are
# synchronous endpoints on the peripheral clock, before the I2S CDC.
PORT_CLIENT = re.compile(
    r'(?:fes_audio_inst\|(?:mute|audio\|held_sample)|soc_inst\|subsys_periph\|(?:'
    r'pb_cpu_0\|altera_avalon_mm_bridge_inst\|(?:use_reg|(?:cmd|wr_reg)_(?:address|byteenable|read|write|writedata|waitrequest))|'
    r'mm_interconnect_1\|(?:pb_cpu_0_m0_limiter\|(?:has_pending_responses|pending_response_count)|'
    r'fes_scanout_loader_agent_rsp_fifo\|mem_used)))(?:\[\d+\])?(?:~[A-Za-z0-9_.]+)?')
# The generated Avalon interconnect routes loader waitrequest back to
# pb_cpu_0. Only these retimed router registers saw the port release.
PORT_ROUTER = re.compile(
    r'soc_inst\|subsys_periph\|mm_interconnect_1\|router\|'
    r'(?:reduce_nor_3~0_(?:R4|R6|R12)|i27~0_(?:R12|BLOCK_INPUT_MUX_PASSTHROUGH))'
    r'_X\d+_Y\d+_N\d+_I\d+_dff')

# C4 and R6 both register reduce_nor_3~0 from cmd_address[13:16].
# The C4 copy drives the two other address decoders on the same clock.
ROUTER_DECODE = 'soc_inst|subsys_periph|mm_interconnect_1|router|reduce_nor_3~0_'
# At X67 Y42 one C4 registers the command address comparison and
# feeds all three decoders. This placement has no companion route.
ROUTER_SINGLE = ROUTER_DECODE + 'C4_X67_Y42_N0_I11_dff'
ROUTER_C4 = ROUTER_DECODE + 'C4_X66_Y40_N0_I17_dff'
ROUTER_R6 = ROUTER_DECODE + 'R6_X69_Y45_N0_I7_dff'
# In the other split the same decoder feeds a block input and an R4.
# Both copies must be timed, with no routes from another placement.
ROUTER_SPLIT = {
    ROUTER_DECODE + 'BLOCK_INPUT_MUX_PASSTHROUGH_X83_Y43_N0_I52_dff',
    ROUTER_DECODE + 'R4_X73_Y44_N0_I10_dff',
}

# The fitted bridge retimed wait_rise into one peripheral register.
# Its Q drives only ENA on eight bypassed wr_reg_writedata FFs. Those
# paths end at its D instead of the individual data registers.
PORT_BRIDGE = 'soc_inst|subsys_periph|pb_cpu_0|altera_avalon_mm_bridge_inst|'
PORT_WAIT = PORT_BRIDGE + 'wait_rise~R12_X84_Y39_N0_I0_dff'
PORT_WAIT_BITS = {0, 2, 3, 5, 9, 10, 18, 22}

# Retiming inserted a clocked block input after the final synchronizer.
# It is another timed peripheral load, never a new reset source.
PORT_BLOCK = re.compile(re.escape(PORT + '[1]') + r'~BLOCK_INPUT_MUX_PASSTHROUGH_X\d+_Y\d+_N\d+_I\d+_dff')


# Routed Signal Match cartridge fit. Each enable drives the bypassed lanes
# and the command copies listed here. Bit 21 reaches the command through
# a registered block input. Bit 29 retains its own direct reset path.
PORT_ENABLE_GROUPS = {
    4: ((4, 23), (23,)),
    6: ((2, 6, 18, 24), (2, 6, 24)),
    7: ((5, 7, 27, 31), (7,)),
    8: ((3, 8, 14, 22), (3, 22)),
    9: ((0, 9, 10, 12), (10,)),
    11: ((11, 13, 15, 16), (11, 13, 15)),
    19: ((19, 20, 25, 30), (19, 20, 30)),
    21: ((21,), ()),
    26: ((1, 17, 26, 28), (1, 26, 28)),
}


# Second cartridge placement: four enable registers cover twelve data
# lanes and the remaining twenty lanes retain direct reset paths.
PORT_SPLIT_ENABLE_GROUPS = {
    5: ((5, 22, 27, 29), (5, 22, 27, 29)),
    7: ((7, 8, 16, 26), (16, 26)),
    11: ((11, 18, 19), (11, 18, 19)),
    31: ((31,), ()),
}


def enable_consumers(bit, lanes, duplicates):
    consumers = {f'wr_reg_writedata[{lane}]~.comb' for lane in lanes}
    if bit == 21:
        consumers.add('wr_reg_writedata[21]~BLOCK_INPUT_MUX_PASSTHROUGH_X73_Y48_N0_I3_dff')
    else:
        consumers.update(f'cmd_writedata[{lane}]' for lane in lanes)
    consumers.update(f'cmd_writedata[{lane}]~DUPLICATE' for lane in duplicates)
    return {PORT_BRIDGE + node for node in consumers}


def topology(directory):
    edges = {}
    for role, node, other in rows(directory, 'topology.tsv', 3):
        neighbors = edges.setdefault((role, node), set())
        require(other not in neighbors, 'duplicate topology edge')
        neighbors.add(other)

    def take(role, node):
        values = edges.pop((role, node), None)
        require(values, 'missing ' + role + ' for ' + node)
        return values

    # Both stages must see the same asynchronous source. The release
    # register is the only consumer of the metastability-prone first bit.
    links = {META: (SECOND, BUS), SECOND: (READY, BUS), QUALIFIED + '[0]': (QUALIFIED + '[1]', video_outputs.CLOCK)}
    loads = {}
    for stem, expected in ROOTS.items():
        first, last = stem + '[0]', stem + '[1]'
        require(take('clear', first) == take('clear', last) == expected, 'changed reset sources for ' + stem)
        links[first] = last, BUS if stem == PORT else REF
        loads[last] = take('out', last)
    for source, (target, _) in links.items():
        require(take('out', source) == {target}, 'unexpected first consumer of ' + source)
    # Pipeline clears have their own timed release paths.
    def inputs(node):
        drivers = take('in', node)
        require(PORT + '[1]' in drivers, 'missing synchronous port reset at ' + node)
        return drivers - {PORT + '[1]'}

    require(take('out', LEVEL) - {LEVEL} == {META} and inputs(META) == {LEVEL} and
            inputs(SECOND) == {META}, 'unexpected calibration crossing')
    fanin = inputs(READY)
    controller = fanin - {SECOND}
    require(SECOND in fanin and controller and all(n.startswith(ARCH) for n in controller),
            'missing or non-EMIF controller ready')
    cal, hdmi, port = (loads[s + '[1]'] for s in (CAL, CONFIG, PORT))
    require(LEVEL in cal and any(n.startswith(CAL_IP) for n in cal) and
            all(n.startswith((READER, CAL_IP)) for n in cal), 'nonlocal or missing calibration loads')
    require(REMOTE <= hdmi and VIDEO + 'monitor_ready_source' in hdmi and
            any(n.startswith(VIDEO + 'hdmi_config|') for n in hdmi) and
            all(n.startswith(VIDEO) for n in hdmi), 'nonlocal or missing HDMI loads')
    require(PORT_PIPELINE | LOCK_CLEAR <= port and any(n.startswith(SESSION) for n in port) and
            all(n in PORT_PIPELINE or PORT_CLIENT.fullmatch(n) or PORT_ROUTER.fullmatch(n) or
                n in (PORT_WAIT, ROUTER_C4, ROUTER_SINGLE) or n in ROUTER_SPLIT or PORT_BLOCK.fullmatch(n) or
                n.startswith((SESSION, ARCH)) for n in port),
            'changed AXI reset consumers')
    routes = {n for n in port if n.startswith(ROUTER_DECODE)}
    require(ROUTER_C4 not in routes or ROUTER_R6 in routes, 'missing companion Avalon router register')
    if ROUTER_SINGLE in routes:
        require(routes == {ROUTER_SINGLE}, 'changed standalone Avalon router register')
    if ROUTER_SPLIT & routes:
        require(routes == ROUTER_SPLIT, 'changed Avalon router block input or R4 companion')
    data = PORT_BRIDGE + 'wr_reg_writedata'
    direct = set(range(32)) - PORT_WAIT_BITS if PORT_WAIT in port else range(32)
    if any(n.startswith(data) and n.endswith('~ENA_dff') for n in port):
        observed = {n for n in port if n.startswith(data)}
        for groups in (PORT_ENABLE_GROUPS, PORT_SPLIT_ENABLE_GROUPS):
            lanes = {lane for covered, _ in groups.values() for lane in covered}
            direct_nodes = {f'{data}[{i}]' for i in range(32) if i not in lanes}
            direct_nodes.update(f'{data}[{bit}]~ENA_dff' for bit in groups)
            if PORT_WAIT not in port and observed == direct_nodes:
                break
        else:
            raise BuildError('DS Bank B: changed Avalon write-enable reset paths')
        for bit, (lanes, duplicates) in groups.items():
            require(take('enable', f'{data}[{bit}]~ENA_dff') == enable_consumers(bit, lanes, duplicates),
                    'changed Avalon write-enable fanout')
    else:
        direct_nodes = {f'{data}[{i}]' for i in direct}
    require(not edges, 'unexpected topology edges')
    require(PORT_BRIDGE + 'wr_reg_waitrequest' in port and
            {n for n in port if n.startswith(data)} == direct_nodes,
            'changed Avalon write-data release paths')
    return links, loads, controller


def calibration_delay(directory):
    """Check the evaluated path, including the effective exception, at every corner."""
    from boards.de25nano.scanout import async_inputs as a
    delays = {}
    for i in range(4):
        text = (directory / f'calibration-{i}.rpt').read_text()
        require(re.search(r'Snapshot:\s*\n\s*final\b', text), 'calibration snapshot is not final')
        props = [row for row in a.rows(text) if len(row) == 2]
        model = a.value(props, 'Worst-Case Operating Conditions')
        require(model in video_outputs.MODELS and model not in delays, 'duplicate or unknown calibration corner')
        for field, expected in {
            'From Node': LEVEL, 'To Node': META, 'Launch Clock': REF, 'Latch Clock': BUS,
            'Max Delay Exception (Datapath Only)': '10.000',
            'SDC Exception': ('nds-clocks.sdc:32: set_data_delay -from [get_registers {' + LEVEL +
                              '}] -to [get_registers {' + META + '}] 10.000'),
        }.items():
            require(a.value(props, field) == expected, 'changed calibration ' + field)
        slack = a.value(props, 'Slack').removesuffix(' (MET)')
        a.number(slack, 'calibration data delay')
        delays[model] = slack
    return delays


def pcm_timing(directory, port, models):
    """Match the timed source registers to the same PCM bits on the audio PLL."""
    from boards.de25nano.producers.review_audio_clocks import NDS_MASTER
    from boards.de25nano.scanout import async_inputs as a

    held = {name for name in port if name.startswith(PCM_SOURCE)}
    bits = PCM_BITS.get(len(held), ())
    require(bits and held == {f'{PCM_SOURCE}[{i}]' for i in bits}, 'unexpected stereo register inventory')
    targets = {f'{PCM_SOURCE}[{i}]': f'{PCM_TARGET}[{i}]' for i in bits}
    worst = {}
    for index, model in enumerate(models):
        for kind, (field, command, bound) in PCM_CHECKS.items():
            text = (directory / f'pcm-{index}-{kind}.rpt').read_text()
            require(re.findall(r'^Snapshot:\s*\n\s*(\S+)', text, re.M) == ['final'],
                    'PCM snapshot is not final')
            paths = re.split(r'^;\s*Path Summary\s*;\s*$', text, flags=re.M)[1:]
            require(len(paths) == len(bits), 'missing or extra stereo paths')
            exception = (f'nds-clocks.sdc:{command} -from [get_registers {{{PCM_SOURCE}[*]}}] '
                         f'-to [get_registers {{{PCM_TARGET}[*]}}] {bound}')
            seen = set()
            for path in paths:
                blocks = re.split(r'^;\s*Statistics\s*;\s*$', path, flags=re.M)
                require(len(blocks) == 2, 'incomplete stereo timing summary')
                props = a.rows(blocks[0])
                source = a.value(props, 'From Node')
                require(source not in seen and targets.get(source) == a.value(props, 'To Node'),
                        'missing, repeated or crossed stereo bit')
                seen.add(source)
                require([row[0] for row in props if row and 'Delay Exception' in row[0]] == [field],
                        'ambiguous stereo delay exception')
                for key, value in {
                    'Launch Clock': BUS, 'Latch Clock': NDS_MASTER, 'Worst-Case Operating Conditions': model,
                    'SDC Exception': exception, field: bound,
                }.items():
                    require(a.value(props, key) == value, 'changed stereo ' + key)
                slack = a.number(a.value(props, 'Slack').removesuffix(' (MET)'), 'stereo ' + kind)
                worst[kind] = min(worst.get(kind, slack), slack)
    return {'bits': list(bits), 'path_count': len(bits) * len(models) * len(PCM_CHECKS),
            'worst_slack_ns': {k: str(v) for k, v in worst.items()}}


def review_reports(directory):
    """Cross-check independent inventories and timing paths, never just counts."""
    from boards.de25nano.scanout import async_inputs as a
    directory = Path(directory)
    require(not directory.is_symlink() and {p.name for p in directory.iterdir()} == REPORTS and
            all(p.is_file() and not p.is_symlink() for p in directory.iterdir()), 'unexpected report inventory')
    links, loads, controller = topology(directory)
    delays = calibration_delay(directory)
    expected = {('link', source, target): (clock, clock) for source, (target, clock) in links.items()}
    for source in controller:
        expected['controller', source, READY] = BUS, BUS
    expected['hard_ip', HARD_FROM, HARD_TO] = BUS, BUS

    coverage, worst = {}, {}
    for model, role, kind, source, target, slack, launch, latch in rows(directory, 'paths.tsv', 8):
        key = role, source, target
        if role == 'release':
            require(source in loads and target in loads[source] and target not in REMOTE,
                    'unaccounted reset endpoint ' + target)
            clock = BUS if source == PORT + '[1]' else REF
            slow = source == CONFIG + '[1]' and target.startswith(VIDEO + 'hdmi_config|')
            require(launch == clock and (latch == clock or (slow and latch == 'adv7513_config')),
                    'wrong reset clock at ' + target)
            asynchronous = kind in ('recovery', 'removal')
            if source == CAL + '[1]' or target == VIDEO + 'monitor_ready_source':
                require(asynchronous, 'expected asynchronous clear at ' + target)
            elif source == PORT + '[1]':
                require(asynchronous == (target in LOCK_CLEAR), 'changed port reset type at ' + target)
        else:
            require(expected.get(key) == (launch, latch), 'unexpected synchronous path ' + target)
            asynchronous = False
        checks = ('recovery', 'removal') if asynchronous else ('setup', 'hold')
        group = key, launch, latch, checks
        covered = coverage.setdefault(group, set())
        require(model in video_outputs.MODELS and kind in checks and (model, kind) not in covered,
                'wrong corner, duplicate or wrong check')
        covered.add((model, kind))
        number = a.number(slack, role + ' ' + kind)
        name = role + '/' + kind
        worst[name] = min(worst.get(name, number), number)

    # clocks_min.sdc targets exactly qualified_sync[0].D and the two
    # output_release clears. The link and output_reset cover the receivers.
    needed = set(expected) | {('release', source, target) for source, targets in loads.items()
                              for target in targets - REMOTE}
    require({g[0] for g in coverage} == needed and
            all(seen == {(m, k) for m in video_outputs.MODELS for k in g[3]} for g, seen in coverage.items()),
            'missing fitted endpoint, check or corner')
    # All transaction flags, the session counter and the complete card
    # size must be in the timed port inventory. Quartus may split a bit
    # across bypassed cells or across separate enable and clear registers.
    synchronous = loads[PORT + '[1]'] - LOCK_CLEAR
    loader = SESSION + 'loader|'
    required = {SESSION + f'clocks[{i}]' for i in range(64)}
    required.update(loader + n for n in ('abandoned', 'bad_read'))
    require(required <= synchronous, 'missing synchronous reset consumer')
    # The fitted discard flag is either direct (optionally duplicated)
    # or bypassed. For a bypass, require the complete measured route set
    # and the independently cleared duplicate. Do not mix placements.
    discard = loader + 'guest|backing|discard'
    copies = {n[len(discard):] for n in synchronous if n.startswith(discard)}
    require(copies in (
        {''}, {'', '~DUPLICATE'},
        {'~DUPLICATE', '~C4_X89_Y11_N0_I10_dff', '~C4_X87_Y7_N0_I48_dff'},
        {'~DUPLICATE', '~C4_X91_Y14_N0_I2_dff', '~R4_X88_Y14_N0_I10_dff',
         '~BLOCK_INPUT_MUX_PASSTHROUGH_X91_Y14_N0_I0_dff'},
    ), 'missing or changed synchronous reset consumer discard')
    # The reset path may end at the D pin of a retimed clear register.
    # Its Q drives SCLR on the corresponding bypassed flag, including
    # both copies when the fitter duplicates the address or data flag.
    for flag, names in (('aw_pending', ('', '~DUPLICATESCLR_dff')),
                        ('w_pending', ('', '~SCLR_dff', '~DUPLICATESCLR_dff'))):
        require(any(loader + flag + suffix in synchronous for suffix in names),
                'missing synchronous reset consumer ' + flag)
    # When Quartus bypasses a size register, the clear and enable FFs
    # feed SCLR and ENA of that same bit. Require precisely the pair
    # observed on the fitted netlist. Reject mixed or extra loads.
    sizes = {n for n in synchronous if n.startswith(loader + 'rom_bytes[')}
    for i in range(30):
        bit = loader + f'rom_bytes[{i}]'
        suffixes = {n[len(bit):] for n in sizes if n.startswith(bit)}
        if any('SCLR' in name or 'ENA' in name for name in suffixes):
            complete = ((i in (13, 14, 26) and suffixes == {'~SCLR_dff', '~ENA_dff'}) or
                        (i in (8, 16) and suffixes == {'~DUPLICATESCLR_dff', '~DUPLICATEENA_dff'}))
        else:
            complete = '' in suffixes or (i != 29 and '~.comb' in suffixes)
        require(complete, 'missing timed ' + bit)
    pcm = pcm_timing(directory, synchronous, delays)
    return {'path_count': sum(map(len, coverage.values())) + len(delays) + pcm['path_count'],
            'pcm': pcm,
            'release_loads': {k: len(v) for k, v in sorted(loads.items())},
            'controller_sources': sorted(controller), 'data_delay_slack_ns': delays,
            'worst_slack_ns': {name: str(value) for name, value in sorted(worst.items())}}


# The exact observed rows. Reject other partial delays, omitted checks,
# additional drivers and mixed reset/enable loads.
IP_ROW = ['-to [get_registers {' + BANK + '*arch_0*hmc_core_reg}]',
          'Min delay for this path exists but no max delay was set.', IP_SDC + ':334 (from IP)', '']
HEADERS = {
    'CDC-50002': ['From', 'To', 'From Clock', 'To Clock', 'Reason', 'Waived'],
    'TMC-20021': ['Assignment', 'Reason', 'Location', 'Waived'],
}


def synthesis_report(project):
    path = Path(project) / 'output_files/golden_top.drc.synthesized.rpt'
    require(path.is_file() and not path.is_symlink(), 'missing or linked synthesis DRC')
    return path.read_bytes()


def require_clean_release(drc):
    from boards.de25nano.scanout import min_scanout_findings as checks
    # The loader clears the transaction flags on the same AXI reset
    # as its state. Mixed enable/reset use must now be absent in both
    # reports, including any waived rows. Require summary AND detail.
    summary = re.findall(r'^; LNT-30010 - [^;]+;\s*(\w+)\s*;\s*(\d+)\s*;\s*(\d+)\s*;', drc, re.M)
    require(summary == [('Low', '0', '0')] and checks._rule_passed_zero_violations(drc, 'LNT-30010'),
            'missing, failing or waived LNT-30010')


MODE_LATCH = SESSION + 'loader|dsi_memory'
MODE_COPY = re.compile(re.escape(MODE_LATCH) + r'~(?:DUPLICATE)?_Duplicate(?:_[1-9][0-9]*)?')


def mode_copies(drc, reports):
    """Match placement-only mode replicas to the clock and D pin in CMP."""
    pins = {}
    for node, pin, source in rows(reports, 'mode-copies.tsv', 3):
        require(MODE_COPY.fullmatch(node), 'unexpected mode-copy atom')
        ports = pins.setdefault(node, {})
        require(pin not in ports, 'duplicate mode-copy pin')
        ports[pin] = source
    summary = re.findall(r'^; TMC-20602 - [^;]+;\s*(Critical|High|Medium|Low|Info)\s*;\s*' +
                         machine_findings.COUNT + r'\s*;', drc, re.M)
    if not summary:
        require('; TMC-20602 - ' not in drc, 'missing endpoint-tension summary')
        return []
    require(len(summary) == 1 and summary[0][0] == 'Low', 'changed endpoint-tension severity')
    count = machine_findings.count(summary[0][1])
    if not count:
        return []
    _, detail = machine_findings.table(drc, 'TMC-20602')
    require(len(detail) == count, 'incomplete endpoint-tension detail')
    names = sorted({row[0] for row in detail if MODE_COPY.fullmatch(row[0])})
    for node in names:
        duplicate = node.startswith(MODE_LATCH + '~DUPLICATE_')
        driver = MODE_LATCH + ('~DUPLICATE.comb' if duplicate else '~.comb')
        require(pins.get(node) == {'CLK': 'pll_inst|iopll_0|tennm_ph2_iopll', 'D': driver},
                'missing or changed physical mode-copy pins for ' + node)
    return names


def review(directory, reports):
    project = Path(directory) / PROJECT
    synthesized = synthesis_report(project)
    require_clean_release(synthesized.decode())
    drc = (project / 'output_files/golden_top.tq.drc.signoff.rpt').read_text()
    require_clean_release(drc)
    coverage = review_reports(reports)
    coverage['mode_copies'] = mode_copies(drc, reports)
    findings = []
    for rule, severity, row in [('CDC-50002', 'High', CDC_ROW), ('TMC-20021', 'Medium', IP_ROW)]:
        summary = re.findall(r'^; ' + rule + r' - [^;]+;\s*' + severity + r'\s*;\s*(\d+)\s*;\s*(\d+)\s*;', drc, re.M)
        header, detail = machine_findings.table(drc, rule)
        require(summary == [(str(len(detail)), '0')] and detail.count(row) == 1 and
                header == HEADERS[rule] and all(len(r) == len(header) and not r[-1] for r in detail),
                'changed or waived ' + rule)
        if rule == 'CDC-50002':
            continue  # Calibration is one row. The scanner owns the other crossing.
        require(detail == [row], 'additional ' + rule + ' finding')
        findings.append({'id': rule, 'basis': POLICY, 'violations': 1, 'row': row})
    return {'policy': POLICY, 'coverage': coverage, 'calibration_row': CDC_ROW, 'findings': findings,
            'synthesis_drc_sha256': hashlib.sha256(synthesized).hexdigest()}


def collect(directory, copied_project, output, quartus_sta):
    from boards.de25nano.scanout import async_inputs as a
    directory, output = Path(directory).resolve(), Path(output).resolve()
    project = Path(copied_project).resolve()
    require(project == output.parent / 'project-inputs' / PROJECT, 'expected private fitted copy')
    before = a.bindings(directory)
    synthesized = synthesis_report(Path(directory) / PROJECT)
    require(synthesized == synthesis_report(project), 'query copy differs from synthesis DRC')
    output.mkdir(exist_ok=False)
    reports = output / 'reports'
    reports.mkdir()
    tool = Path(quartus_sta).resolve()
    command = [str(tool), '-t', str(HERE / 'nds_bank.tcl'), str(project), str(reports)]
    tools = {str(p): a.sha(p) for p in (tool, HERE / 'nds_bank.py', HERE / 'nds_bank.tcl')}
    with (output / 'quartus-sta.log').open('wb') as stream:
        subprocess.run(command, stdout=stream, stderr=subprocess.STDOUT, check=True, timeout=300)
    # Keep the raw query results even if the fitted design has changed.
    sources = compiled_source(directory)
    require(sources == compiled_source(output.parent / 'project-inputs'), 'query copy differs from original')
    result = review(directory, reports)
    require(result['synthesis_drc_sha256'] == hashlib.sha256(synthesized).hexdigest() and
            synthesized == synthesis_report(project), 'synthesis DRC changed during query')
    require(a.bindings(directory) == before and all(a.sha(p) == d for p, d in tools.items()),
            'fit/tool/source changed during query')
    receipt = {'bindings': before, 'compiled_source': sources, 'tools_sha256': tools, 'command': command,
               'reports_sha256': {name: a.sha(reports / name) for name in sorted(REPORTS)}, 'result': result}
    (output / 'receipt.json').write_text(json.dumps(receipt, indent=2, sort_keys=True) + '\n')


def verify(directory, output, *, retained_source_inputs=None):
    from boards.de25nano.scanout import async_inputs as a
    output = Path(output).resolve()
    reports = output / 'reports'
    receipt_file = output / 'receipt.json'
    require(receipt_file.is_file() and not receipt_file.is_symlink(), 'missing or linked receipt')
    receipt = json.loads(receipt_file.read_bytes())
    require(receipt['bindings'] == a.bindings(directory, retained_source_inputs=retained_source_inputs)
            and receipt['compiled_source'] == compiled_source(directory), 'fitted binding changed')
    a.verify_query_sources(receipt['command'], receipt['tools_sha256'], output, 'nds_bank', retained_source_inputs)
    require(receipt['reports_sha256'] == {name: a.sha(reports / name) for name in REPORTS}, 'changed reports')
    result = review(directory, reports)
    require(receipt['result'] == result, 'changed result')
    return dict(result, receipt_sha256=a.sha(receipt_file))
