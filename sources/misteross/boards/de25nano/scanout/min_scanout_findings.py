"""Source-bound review of minimal dual-clock scanout CDC findings (fes_de25_min_scanout).

fes_de25_min_scanout splits clk_sys (100 MHz) and pixel_clk (74.25 MHz) directly
inside the M20K pixel FIFO rather than through Qsys Avalon mm_ccb bridges. Quartus
Design Assistant always flags the two Gray-coded FIFO pointer crossings (CDC-50008),
the four held multi-bit/control CDC paths (CDC-50102: arm_crop_sys and the three
sticky fault-coordinate capture buses), and the two 1-bit held frame-status flags
(CDC-50001: frame_started_ok_pix and frame_underflow_pix). In a fit that leaves
arm_crop_sys unduplicated, Quartus Pro reports the crop crossing under CDC-50002
instead of CDC-50102; exactly one of the two rules carries it (#622, as #625).

This module binds both compiled RTL and SDC bytes to build-inputs.json and requires
the DRC rows to match those exact eight reviewed crossings with zero waivers.
"""
import hashlib
import json
from pathlib import Path
import re

from boards.de25nano.scanout import machine_findings
from scripts.fes_build_common import BuildError

HERE = Path(__file__).resolve().parent
POLICY = 'de25-reviewed-minimal-scanout-cdc-v1'
SYS_CLOCK = 'pll_inst|iopll_0_outclk0'
PIXEL_CLOCK = 'fes_video_inst|video_clock|iopll_0_outclk0'
BASE = 'soc_inst|subsys_periph|fes_scanout|fes_scanout|'
STANDARD_BASE = BASE + 'display|memory|'

GRAY_QUALIFIER = (
    'Dual-clock M20K pixel FIFO pointer crossing in fes_de25_min_scanout.v (clk_sys '
    '100 MHz <-> pixel_clk 74.25 MHz): 13-bit Gray-coded write/read pointers change at '
    'most one bit per source clock and cross two-stage synchronisers (wr_gray_sync0/1, '
    'rd_gray_sync0/1). clocks_min.sdc cuts launch->stage0 D and bounds total net_delay, '
    'data_delay, and max_skew within 8.000 ns (under one 9.9 ns 100 MHz clock).'
)
ARM_CROP_QUALIFIER = (
    'Sys-to-pixel held crop control in fes_de25_min_scanout.v: arm_crop_sys is captured '
    'only on the synchronous clk_sys frame-arm edge that flips frame_arm_toggle_sys, held '
    'steady across the frame-arm toggle round trip, and sampled into armed_crop_pix two '
    'pixel clocks after frame_arm_sync reaches stage 2 (before active raster starts). '
    'clocks_min.sdc bounds net_delay, data_delay, max_skew, and max_delay to 9.500 ns.'
)
ARM_CROP_SINGLE_PATH_QUALIFIER = (
    ARM_CROP_QUALIFIER + ' When the fitter leaves arm_crop_sys unduplicated, Quartus Pro 26.3 '
    'ignores set_max_skew on its one path (Warning 332182) and reports the crossing under '
    'CDC-50002, not CDC-50102; the net_delay, data_delay, and max_delay bounds still hold it. '
    'One rule or the other carries it (#622).'
)
FAULT_META_QUALIFIER = (
    'Pixel-to-sys held fault-coordinate metadata in fes_de25_min_scanout.v: fault_h_pix, '
    'fault_v_pix, and fault_lane_pix are latched on the first underflow in pixel_clk and '
    'stay constant while the sticky fault flag is held across the frame_end_toggle_pix '
    'synchroniser; clk_sys captures *_cap only after frame_end_sync completes two-stage '
    'synchronisation. clocks_min.sdc bounds net_delay, data_delay, max_skew, and max_delay '
    'to 9.500 ns.'
)
FRAME_STATUS_QUALIFIER = (
    'Pixel-to-sys 1-bit held frame-status flag in fes_de25_min_scanout.v: '
    'frame_started_ok_pix and frame_underflow_pix are updated strictly before toggling '
    'frame_started_toggle_pix or frame_end_toggle_pix, held steady across the toggle '
    'synchroniser round trip, and sampled into *_cap on the clk_sys edge edge-detecting '
    'two-stage synchronization. clocks_min.sdc bounds frame_start_ok and frame_end_meta '
    'net_delay, data_delay, max_skew, and max_delay to 9.500 ns.'
)

CDC_50001_HEADER = ['From', 'To', 'From Clock', 'To Clock', 'Reason', 'Waived']
CDC_50002_HEADER = CDC_50001_HEADER


def _crop_single_path_row(prefix):
    return (prefix + 'arm_crop_sys', prefix + 'armed_crop_pix', SYS_CLOCK, PIXEL_CLOCK, 'Asynchronous transfer', '')


def _expected_rows(prefix):
    return (
        (
            (prefix + 'frame_started_ok_pix', prefix + 'frame_started_ok_cap', PIXEL_CLOCK, SYS_CLOCK, 'Asynchronous transfer', ''),
            (prefix + 'frame_underflow_pix', prefix + 'frame_underflow_cap', PIXEL_CLOCK, SYS_CLOCK, 'Asynchronous transfer', ''),
        ),
        (
            (prefix + 'wr_gray_sys[*]', prefix + 'wr_gray_sync0[*]', SYS_CLOCK, PIXEL_CLOCK, '2', ''),
            (prefix + 'rd_gray_pix[*]', prefix + 'rd_gray_sync0[*]', PIXEL_CLOCK, SYS_CLOCK, '2', ''),
        ),
        (
            (prefix + 'arm_crop_sys', prefix + 'armed_crop_pix', SYS_CLOCK, PIXEL_CLOCK, '2', 'CE-Type CDC Bus', '1', ''),
            (prefix + 'fault_h_pix[*]', prefix + 'fault_h_cap[*]', PIXEL_CLOCK, SYS_CLOCK, '2', 'CE-Type CDC Bus', '11', ''),
            (prefix + 'fault_v_pix[*]', prefix + 'fault_v_cap[*]', PIXEL_CLOCK, SYS_CLOCK, '2', 'CE-Type CDC Bus', '10', ''),
            (prefix + 'fault_lane_pix[*]', prefix + 'fault_lane_cap[*]', PIXEL_CLOCK, SYS_CLOCK, '2', 'CE-Type CDC Bus', '2', ''),
        ),
    )


CDC_50001_ROWS, CDC_50008_ROWS, CDC_50102_ROWS = _expected_rows(BASE)
CDC_50008_HEADER = ['Source Nodes', 'Synchronization Nodes', 'From Clock', 'To Clock', 'Chain Length', 'Waived']
CDC_50102_HEADER = [
    'Source Nodes', 'Synchronization Nodes', 'From Clock', 'To Clock',
    'Chain Length', 'CDC Type', 'Transfer Width', 'Waived',
]


def _require(condition, message):
    if not condition:
        raise BuildError('DE25 minimal scanout CDC review: ' + message)


def _sha(data):
    return hashlib.sha256(data).hexdigest()


def _read_record(directory):
    path = Path(directory).parent / 'build-inputs.json'
    if not path.is_file() or path.is_symlink():
        return None
    return json.loads(path.read_text())


def selected(directory):
    record = _read_record(directory)
    if record is None:
        return False
    params = record.get('parameters', {})
    policy = params.get('minimal_scanout_cdc_review_policy')
    _require(policy in (None, POLICY), 'unknown policy ' + str(policy))
    if policy == POLICY:
        _require(params.get('minimal_scanout') is True, 'policy requires minimal_scanout=True')
        return True
    return False


def _bind_compiled_sources(directory, record, *, nds=False):
    directory = Path(directory)
    mailbox = directory / 'combined/hps/project/fes_mailbox'
    inputs = record.get('source_inputs', {})
    params = record.get('parameters', {})
    digests = {}
    pairs = [
        ('fes_de25_min_scanout.v', 'boards/de25nano/scanout/fes_de25_min_scanout.v', HERE / 'fes_de25_min_scanout.v'),
        ('clocks.sdc', 'boards/de25nano/scanout/clocks_min.sdc', HERE / 'clocks_min.sdc'),
    ]
    std_sdc_text = None
    if nds:
        # The family generates this file. The independently source-bound
        # stereo review checks its only QSF selection and exact bytes.
        from boards.de25nano.scanout import audio_reference
        path = mailbox / 'nds-clocks.sdc'
        _require(path.is_file() and not path.is_symlink() and
                 _sha(path.read_bytes()) == audio_reference.NDS_SDC,
                 'unreviewed DS clock constraints')
        digests[path.name] = audio_reference.NDS_SDC
        std_sdc_text = path.read_text()
        project = json.loads((mailbox.parent.parent / 'inputs.json').read_bytes())
        staged = project['standard_zx81']['staged_source_sha256']
        for name in NDS_DIRECT_DAC:
            path = mailbox / name
            _require(path.is_file() and not path.is_symlink() and path.resolve().is_relative_to(mailbox.resolve()),
                     'missing or linked DS audio source ' + name)
            digest = _sha(path.read_bytes())
            _require(inputs.get('cores/fes-nds/rtl/' + name) == digest == staged.get('fes_mailbox/' + name),
                     'unbound DS audio source ' + name)
            digests[name] = digest
    elif params.get('standard_core') is True:
        pairs.append((
            'standard-clocks.sdc',
            'boards/de25nano/zx81-hps/standard-min-clocks.sdc',
            HERE.parent / 'zx81-hps/standard-min-clocks.sdc',
        ))
    sdc_text = None
    for compiled_name, input_key, reference_path in pairs:
        compiled_path = mailbox / compiled_name
        _require(compiled_path.is_file() and not compiled_path.is_symlink(),
                 'missing or symlinked compiled source: ' + compiled_name)
        _require(not any(parent.is_symlink() for parent in compiled_path.parents if parent.is_relative_to(directory)),
                 'symlinked parent in compiled project: ' + compiled_name)
        compiled_bytes = compiled_path.read_bytes()
        reference_bytes = reference_path.read_bytes()
        _require(compiled_bytes == reference_bytes,
                 'compiled ' + compiled_name + ' differs from reviewed source ' + reference_path.name)
        digest = _sha(compiled_bytes)
        _require(inputs.get(input_key) == digest,
                 'compiled ' + compiled_name + ' differs from build-inputs.json source_inputs')
        digests[compiled_name] = digest
        if compiled_name == 'clocks.sdc':
            sdc_text = compiled_bytes.decode()
        elif compiled_name == 'standard-clocks.sdc':
            std_sdc_text = compiled_bytes.decode()
    if std_sdc_text is not None:
        _require(
            'set fes_de25_min_scanout_base {' + STANDARD_BASE[:-1] + '}' in std_sdc_text and
            'source [file join [file dirname [info script]] clocks.sdc]' in std_sdc_text,
            'compiled standard-clocks.sdc missing minimal scanout base binding',
        )
    for token in (
        'wr_gray {wr_gray_sys[*]} {wr_gray_sync0[*]}',
        'rd_gray {rd_gray_pix[*]} {rd_gray_sync0[*]}',
        'set_false_path -from $src_regs -to $dst_pins',
        'set_net_delay -max 8.000 -from $src_regs -to $dst_regs',
        'set_data_delay 8.000 -from $src_regs -to $dst_regs',
        'set_max_skew 8.000 -from $src_regs -to $dst_regs',
        'arm_crop       {arm_crop_sys} {armed_crop_pix} 1',
        'frame_start_ok {frame_started_ok_pix} {frame_started_ok_cap} 1',
        'frame_end_meta {frame_underflow_pix fault_h_pix[*] fault_v_pix[*] fault_lane_pix[*]}',
        '{frame_underflow_cap fault_h_cap[*] fault_v_cap[*] fault_lane_cap[*]} 24',
        'g_complete_frame_ack|frame_complete_ok_pix',
        'g_complete_frame_ack|frame_complete_ok_cap',
        'set_net_delay -max 9.500 -from $launches -to $captures',
        'set_data_delay 9.500 -from $launches -to $captures',
        'set_max_skew 9.500 -from $launches -to $captures',
        'set_max_delay 9.500 -from $launches -to $captures',
        'set_min_delay 0.000 -from $launches -to $captures',
    ):
        _require(token in sdc_text, 'compiled clocks.sdc missing minimal CDC constraint: ' + token)
    return digests


def _verify_rule_table(drc, rule, expected_header, expected_rows, qualifiers, *, allow_subset=False):
    header, rows = machine_findings.table(drc, rule)
    _require(header == expected_header, rule + ' detail columns changed')
    _require(all(not r[-1] for r in rows), rule + ' findings must not be waived')
    actual_tuples = [tuple(r) for r in rows]
    actual_set = set(actual_tuples)
    if allow_subset:
        _require(1 <= len(rows) <= len(expected_rows),
                 f'{rule} expected 1..{len(expected_rows)} rows, got {len(rows)}')
        _require(len(actual_set) == len(rows) and actual_set <= set(expected_rows),
                 rule + ' rows differ from reviewed minimal scanout crossings')
        selected_rows = [row for row in expected_rows if row in actual_set]
    else:
        _require(len(rows) == len(expected_rows), f'{rule} expected {len(expected_rows)} rows, got {len(rows)}')
        _require(len(actual_set) == len(expected_rows) and actual_set == set(expected_rows),
                 rule + ' rows differ from reviewed minimal scanout crossings')
        selected_rows = expected_rows
    result = []
    for row in selected_rows:
        entry = {
            'source_nodes': row[0],
            'synchronization_nodes': row[1],
            'from_clock': row[2],
            'to_clock': row[3],
            'qualifier': qualifiers[row[0]],
        }
        if rule not in ('CDC-50001', 'CDC-50002'):
            entry['chain_length'] = int(row[4])
        if rule == 'CDC-50102' and row[0] == NDS_PCM[0]:
            entry['transfer_width'] = int(row[6])
        result.append(entry)
    return result


def _rule_passed_zero_violations(drc, rule):
    """Return True only when the DRC report proves `rule` passed with 0 unwaived rows."""
    sections = [
        s for s in re.split(r'(?m)^Status:\s*', drc)[1:]
        if re.search('^; ' + re.escape(rule) + r' - [^;]+;', s, re.M)
    ]
    if len(sections) != 1:
        return False
    section = sections[0]
    lines = section.splitlines()
    if not lines or lines[0].strip() != 'PASS':
        return False
    if not re.search(r'(?m)^Number of violations:\s*0\s*$', section):
        return False
    data_rows = [
        line for line in lines
        if line.startswith(';') and not line.startswith('; ' + rule + ' - ')
    ]
    if data_rows:
        return False
    summary_rows = re.findall(
        r'^; ' + re.escape(rule) + r' - [^;]+; (?:Critical|High|Medium|Low|Info)\s*;\s*([^;]+?)\s*;\s*([^;]+?)\s*;',
        drc,
        re.M,
    )
    if any(violations != '0' or waived != '0' for violations, waived in summary_rows):
        return False
    return True


def _rule_reports_violations(drc, rule):
    """Whether the DRC summary gives `rule` any violations."""
    counts = re.findall(
        r'^; ' + re.escape(rule) + r' - [^;]+; (?:Critical|High|Medium|Low|Info)\s*;\s*([^;]+?)\s*;',
        drc,
        re.M,
    )
    _require(len(counts) <= 1, 'ambiguous summary for ' + rule)
    return bool(counts) and counts[0] != '0'


# In the DS build the shared scanner, Bank B and the stereo serializer
# report crossings under two of the same rule IDs. Compare their complete
# tables once, including width, direction, synchronizer depth and waivers.
NDS_CAL = ('fpga_ddr|bank|calibration|calibrated', 'fpga_ddr|calibrated_sync[0]',
           'fes_video_inst|video_clock|iopll_0_refclk', SYS_CLOCK, 'Asynchronous transfer', '')
# The original direct DAC alone has six constant bits per channel.
# Any change to either side of the DAC interface requires all 32 bits.
NDS_DIRECT_DAC = {
    'nds_bus.sv': 'd5f78c91451c5ee031e39fa09d8f77bf7f18dcf55e711f31e92b415d8f37a849',
    'nds_audio_mixer.sv': '2fd967021c36e7f3fc94a524abcbf8e61356f24157dd87d93a91b6d7c9a10a07',
}
NDS_PCM = ('fes_audio_inst|audio|held_sample[*]', 'fes_audio_inst|audio|pcm[*]',
           SYS_CLOCK, 'fes_audio_pll|iopll_0_outclk0', '2', 'CE-Type CDC Bus')
NDS_PCM_QUALIFIER = (
    'fes_audio_output holds both channels until a new request has returned through the '
    'two-stage synchronizer. The audio domain samples after the two-stage acknowledge. '
    'The reviewed nds-clocks.sdc bounds flight and skew to 10 ns, below one audio period. '
    'The timed source bits and all four corners must agree with the reported bus width.'
)


def findings(directory, drc, *, bank=None, stereo=None):
    _require(selected(directory), 'minimal scanout CDC review policy not selected')
    record = _read_record(directory)
    nds = record['parameters'].get('core_id') == 'fes.nds'
    if nds:
        from boards.de25nano.scanout import nds_bank, vendor_reference
        _require(vendor_reference.nds_audio(record) and bank and bank.get('policy') == nds_bank.POLICY and
                 tuple(bank.get('calibration_row', ())) == NDS_CAL and stereo and
                 stereo.get('policy') == vendor_reference.NDS_AUDIO_POLICY,
                 'DS requires the fitted calibration and stereo clock reviews')
    else:
        _require(bank is None and stereo is None, 'DS review supplied to another core')
    digests = _bind_compiled_sources(directory, record, nds=nds)
    standard_core = record.get('parameters', {}).get('standard_core') is True
    prefix = STANDARD_BASE if standard_core else BASE
    rows_50001, rows_50008, rows_50102 = _expected_rows(prefix)
    result = []
    if not _rule_passed_zero_violations(drc, 'CDC-50001'):
        single_bit_crossings = _verify_rule_table(
            drc, 'CDC-50001', CDC_50001_HEADER, rows_50001,
            {
                prefix + 'frame_started_ok_pix': FRAME_STATUS_QUALIFIER,
                prefix + 'frame_underflow_pix': FRAME_STATUS_QUALIFIER,
            },
            allow_subset=True,
        )
        result.append({
            'id': 'CDC-50001',
            'violations': len(single_bit_crossings),
            'basis': POLICY,
            'compiled_files_sha256': digests,
            'crossings': single_bit_crossings,
        })
    gray_crossings = _verify_rule_table(
        drc, 'CDC-50008', CDC_50008_HEADER, rows_50008,
        {prefix + 'wr_gray_sys[*]': GRAY_QUALIFIER, prefix + 'rd_gray_pix[*]': GRAY_QUALIFIER},
    )
    # The crop crossing is in exactly one of CDC-50102 and CDC-50002 (#622).
    crop_single_path = _rule_reports_violations(drc, 'CDC-50002')
    _require(not nds or crop_single_path, 'DS calibration crossing missing')
    if crop_single_path:
        single_path_crossings = _verify_rule_table(
            drc, 'CDC-50002', CDC_50002_HEADER,
            (_crop_single_path_row(prefix),) + ((NDS_CAL,) if nds else ()),
            {prefix + 'arm_crop_sys': ARM_CROP_SINGLE_PATH_QUALIFIER,
             **({NDS_CAL[0]: bank['policy']} if nds else {})},
        )
        rows_50102 = rows_50102[1:]
    if nds:
        bits = bank.get('coverage', {}).get('pcm', {}).get('bits', [])
        width = 20 if all(digests[name] == sha for name, sha in NDS_DIRECT_DAC.items()) else 32
        _require(isinstance(bits, list) and all(type(bit) is int for bit in bits) and
                 tuple(bits) == nds_bank.PCM_BITS[width], 'DS requires all timed stereo bits')
        rows_50102 += ((*NDS_PCM, str(len(bits)), ''),)
    held_crossings = _verify_rule_table(
        drc, 'CDC-50102', CDC_50102_HEADER, rows_50102,
        {
            prefix + 'arm_crop_sys': ARM_CROP_QUALIFIER,
            prefix + 'fault_h_pix[*]': FAULT_META_QUALIFIER,
            prefix + 'fault_v_pix[*]': FAULT_META_QUALIFIER,
            prefix + 'fault_lane_pix[*]': FAULT_META_QUALIFIER,
            **({NDS_PCM[0]: NDS_PCM_QUALIFIER} if nds else {}),
        },
    )
    if crop_single_path:
        result.append({
            'id': 'CDC-50002',
            'violations': len(single_path_crossings),
            'basis': POLICY,
            'compiled_files_sha256': digests,
            'crossings': single_path_crossings,
        })
    result.extend([
        {
            'id': 'CDC-50008',
            'violations': len(rows_50008),
            'basis': POLICY,
            'compiled_files_sha256': digests,
            'crossings': gray_crossings,
        },
        {
            'id': 'CDC-50102',
            'violations': len(rows_50102),
            'basis': POLICY,
            'compiled_files_sha256': digests,
            'crossings': held_crossings,
        },
    ])
    return result
