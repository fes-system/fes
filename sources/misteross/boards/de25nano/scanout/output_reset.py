"""User-approved review of the independent terminal HDMI output-reset chain.

Only the one source-bound RDC-50003 finding is reviewed. Every local reset
load must still pass recovery/removal in every model; no constraint is added.
"""
import json
from pathlib import Path
import subprocess

from scripts.fes_build_common import BuildError
from boards.de25nano.scanout import video_outputs

HERE = Path(__file__).resolve().parent
POLICY = 'de25-reviewed-terminal-hdmi-output-reset-v1'
CLOCK = video_outputs.CLOCK
STAGES = [f'fes_video_inst|output_release[{i}]' for i in range(2)]
LOADS = {f'fes_video_inst|HDMI_TX_D[{i}]' for i in range(24)} | {
    'fes_video_inst|HDMI_TX_DE', 'fes_video_inst|hdmi_active'}
HEADS = {STAGES[0], 'soc_inst|rst_controller_001|alt_rst_sync_uq1|altera_reset_synchronizer_int_chain[1]'}
SOURCES = {'fes_video_inst|first_lock_seen', 'fes_video_inst|config_reset|sync_regs[1]',
           'fes_video_inst|visible_allow'}
REPORTS = {'reset-inventory.tsv', 'reset-paths.tsv'}
SPLIT_RELEASE = 'first-lock-split-v1'


def separate_scanout_reset(source):
    """Keep the live protocol enable and physical reset on distinct flops."""
    changes = (
        ("    (* preserve, dont_merge *) reg first_lock_seen = 1'b0;",
         "    (* preserve, dont_merge *) reg first_lock_seen = 1'b0;\n"
         "    (* preserve, dont_merge *) reg scanout_release = 1'b0;"),
        ("    assign scanout_reset_n = first_lock_seen;",
         "    // Mirror first-lock acceptance on the same edge. No protocol\n"
         "    // enable is driven from the register that asserts bridge reset.\n"
         "    always @(posedge system_clk or negedge top_reset_n)\n"
         "        if (!top_reset_n) scanout_release <= 1'b0;\n"
         "        else scanout_release <= first_lock_seen ||\n"
         "            (monitor_ready_sync[1] && system_ack == system_epoch_sync[1]);\n"
         "    assign scanout_reset_n = scanout_release;"),
    )
    for before, after in changes:
        if source.count(before) != 1:
            raise ValueError('scanout first-lock reset source changed')
        source = source.replace(before, after)
    return source


def split_release(params):
    from boards.de25nano.scanout import async_inputs as a
    requested = params.get('dreamcast_scanout_reset')
    menu_split = params.get('menu_scanout_reset')
    standard_split = params.get('standard_scanout_reset')
    a.require((requested is not None) + (menu_split is not None) + (standard_split is not None) <= 1,
              'ambiguous split first-lock profile')
    if requested is not None:
        a.require(requested == SPLIT_RELEASE and a.dreamcast_parameters(params) and
                  params.get('dreamcast_aica') == 'fabric-arm-boot-board-sdram-v1',
                  'unknown Dreamcast split first-lock profile')
        return True
    if menu_split is not None:
        a.require(menu_split == SPLIT_RELEASE and params.get('core_id') == 'fes.menu' and
                  params.get('minimal_scanout') is True,
                  'unknown MENU split first-lock profile')
        return True
    if standard_split is not None:
        a.require(standard_split == SPLIT_RELEASE and params.get('standard_core') is True and
                  params.get('minimal_scanout') is True,
                  'unknown standard split first-lock profile')
        return True
    return a.native_upload_shell(params)


def selected(directory):
    fields = json.loads((Path(directory).parent / 'build-inputs.json').read_text())
    policy = fields['parameters'].get('hdmi_output_reset_review_policy')
    if policy is not None and policy != POLICY:
        raise BuildError('unknown DE25 output-reset review policy')
    return policy == POLICY


def findings(drc, bridge=None, *, split_first_lock=False, dreamcast_reset_rows=()):
    from boards.de25nano.scanout import async_inputs as a
    sections = [s for s in drc.split('Status:')[1:] if '; RDC-50003 -' in s]
    a.require(len(sections) == 1, 'missing/ambiguous output-reset RDC detail')
    table = a.rows(sections[0])
    a.require(['Reset Clock Domain', 'Number of Reset Chains', 'Reset Chain Register Heads',
               'Reset Sources', 'Waived'] in table, 'changed output-reset RDC columns')
    rows = [r for r in table if len(r) == 5 and r[0] != 'Reset Clock Domain']
    if bridge:
        # The window bridge's rows are bridge_reset.py's, exactly; set aside
        # only those, so this row is still the one reviewed here.
        from boards.de25nano.scanout import bridge_reset
        admitted = bridge_reset.bridge_rows(rows, bridge)
        rows = [r for r in rows if r not in admitted]
    if dreamcast_reset_rows:
        a.require(not bridge and len(dreamcast_reset_rows) == 2 and
                  all(rows.count(row) == 1 for row in dreamcast_reset_rows),
                  'Dreamcast companion reset rows differ from the fitted report')
        rows = [row for row in rows if row not in dreamcast_reset_rows]
    a.require(len(rows) == 1, 'only one output-reset RDC domain is reviewed')
    clock, count, heads, sources, waived = rows[0]
    # The reset-only register mirrors first-lock on the same edge. The
    # allowed pixel domain and heads stay exact.
    expected_sources = SOURCES
    if split_first_lock:
        expected_sources = SOURCES - {'fes_video_inst|first_lock_seen'} | {'fes_video_inst|scanout_release'}
    a.require(clock == CLOCK and count == '2' and not waived and
              set(heads.split()) == HEADS and len(heads.split()) == len(HEADS) and
              set(sources.split()) == expected_sources and len(sources.split()) == len(expected_sources),
              'output-reset RDC topology/sources changed')
    return {'id': 'RDC-50003', 'violations': 1, 'clock': CLOCK,
            'heads': sorted(HEADS), 'sources': sorted(expected_sources), 'basis': POLICY}


def review_reports(directory):
    from boards.de25nano.scanout import async_inputs as a
    directory = Path(directory)
    a.require({p.name for p in directory.iterdir()} == REPORTS and
              all(p.is_file() and not p.is_symlink() for p in directory.iterdir()),
              'unexpected/linked output-reset reports')
    inventory = [line.split('\t') for line in (directory / 'reset-inventory.tsv').read_text().splitlines()]
    expected = {('0', STAGES[1])} | {('1', load) for load in LOADS}
    a.require(all(len(row) == 2 for row in inventory) and len(inventory) == len(expected) and
              {tuple(row) for row in inventory} == expected, 'unreviewed output-reset fanout')
    coverage, paths = set(), []
    for line in (directory / 'reset-paths.tsv').read_text().splitlines():
        fields = line.split('\t')
        a.require(len(fields) == 7, 'invalid output-reset timing row')
        model, kind, source, target, slack, launch, latch = fields
        key = model, kind, target
        a.require(model in video_outputs.MODELS and kind in ('recovery', 'removal') and
                  source == STAGES[1] and target in LOADS and launch == latch == CLOCK and
                  key not in coverage, 'changed/duplicate output-reset timing path')
        a.number(slack, 'output-reset ' + kind)
        coverage.add(key); paths.append({'model': model, 'type': kind, 'target': target, 'slack_ns': slack})
    a.require(coverage == {(m, k, n) for m in video_outputs.MODELS
                          for k in ('recovery', 'removal') for n in LOADS},
              'incomplete output-reset timing coverage')
    return {'policy': POLICY, 'loads': sorted(LOADS), 'path_count': len(paths), 'paths': paths}


def bindings(directory, *, retained_source_inputs=None):
    from boards.de25nano.scanout import async_inputs as a
    directory = Path(directory)
    a.require(selected(directory), 'output-reset policy not selected')
    fit = a.bindings(directory, retained_source_inputs=retained_source_inputs)
    params = json.loads((directory.parent / 'build-inputs.json').read_bytes())['parameters']
    board = directory / 'combined/hps/project/fes_mailbox/fes_de25_scanout_board.v'
    reference = (HERE / board.name).read_bytes()
    if split_release(params):
        reference = separate_scanout_reset(reference.decode()).encode()
    a.require(not board.is_symlink() and board.read_bytes() == reference,
              'compiled output-reset board differs from reviewed source')
    return {'fit': fit, 'compiled_board_sha256': a.sha(board)}


def collect(directory, copied_project, output, quartus_sta):
    from boards.de25nano.scanout import async_inputs as a
    output = Path(output); output.mkdir(exist_ok=False)
    reports = output / 'reports'; reports.mkdir()
    command = [str(Path(quartus_sta).resolve()), '-t', str(HERE / 'output_reset.tcl'),
               str(Path(copied_project).resolve()), str(reports.resolve())]
    before = bindings(directory)
    tools = {str(p.resolve()): a.sha(p) for p in (Path(command[0]), HERE / 'output_reset.py', HERE / 'output_reset.tcl')}
    with (output / 'quartus-sta.log').open('wb') as stream:
        subprocess.run(command, stdout=stream, stderr=subprocess.STDOUT, check=True, timeout=240)
    result = review_reports(reports)
    a.require(bindings(directory) == before and all(a.sha(p) == digest for p, digest in tools.items()),
              'output-reset fit/tool/source changed during query')
    receipt = {'bindings': before, 'tools_sha256': tools, 'command': command,
               'reports_sha256': {p.name: a.sha(p) for p in sorted(reports.iterdir())}, 'result': result}
    (output / 'receipt.json').write_text(json.dumps(receipt, indent=2, sort_keys=True) + '\n')


def verify(directory, output, *, dreamcast_reset_rows=(), retained_source_inputs=None):
    from boards.de25nano.scanout import async_inputs as a
    output = Path(output); receipt = json.loads((output / 'receipt.json').read_text())
    a.require(receipt['bindings'] == bindings(directory, retained_source_inputs=retained_source_inputs),
              'output-reset fitted binding changed')
    a.verify_query_sources(receipt['command'], receipt['tools_sha256'], output, 'output_reset',
                           retained_source_inputs)
    reports = output / 'reports'
    a.require(receipt['reports_sha256'] == {p.name: a.sha(p) for p in sorted(reports.iterdir())},
              'output-reset report binding changed')
    result = review_reports(reports)
    a.require(result == receipt['result'], 'output-reset result changed')
    drc = (Path(directory) / 'combined/hps/project/output_files/golden_top.tq.drc.signoff.rpt').read_text()
    from boards.de25nano.scanout import bridge_reset
    params = json.loads((Path(directory).parent / 'build-inputs.json').read_bytes())['parameters']
    return dict(result, finding=findings(drc, bridge=bridge_reset.selected(directory),
                                         split_first_lock=split_release(params),
                                         dreamcast_reset_rows=dreamcast_reset_rows))
