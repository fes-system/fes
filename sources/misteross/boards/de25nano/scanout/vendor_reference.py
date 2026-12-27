"""Bind the user-selected Terasic HDMI board profile to an actual fitted design.

This is reference-design acceptance, not an independently derived PCB timing
model. Raw missing-output-delay findings remain in the compiler evidence.
"""
import hashlib
import json
from pathlib import Path
import re
import zipfile

from boards.de25nano.display import build as display
from boards.de25nano.scanout import hdmi_inputs
from scripts.fes_build_common import BuildError

REPOSITORY = Path(__file__).resolve().parents[5]
POLICY = 'de25-terasic-hdmi-reference-v1'
NDS_AUDIO_POLICY = 'de25-nds-stock-pll-stereo-v1'
NDS_RECIPE = 'boards/de25nano/producers/build_nds_package.py'
ARCHIVE_SHA256 = 'f79f0eff3b0f9d042fdb61ddcf43efec77b0ebc13248eea100b94e47a1189b66'
PREFIX = 'Demonstration/FPGA/HDMI_ASx4/'
MEMBERS = {
    'Demonstration/FPGA/Golden_top/golden_top.qsf': 'de1431e72627743c7fa3ba7d6b8a833c54a28b9a3c0bfa76292126175bcea105',
    PREFIX + 'golden_top.qsf': '73dac113e3914d4b34fb1642525bbf8467e4e339cedcd1e4fcec2b5eed0eda45',
    PREFIX + 'sys_pll.ip': 'ca35f6ecd0034b3e88f51425433d2c6c02a288c863247ac02ad58b69c794df38',
    PREFIX + 'HDMI_I2C/I2C_HDMI_Config.v': 'b9b7c477173fee9b6cb5e3d6a6ba1122c7a0b539f205d807b1d61b22048fd391',
    PREFIX + 'HDMI_I2C/I2C_Controller.v': '4ac2feae20095dc7287dedec70bdeb8949b086ea6ce3c3a33583063e978003ab',
}
# Quartus classifies the forwarded clock separately. The remaining raw output
# findings are 29 HDMI data/control pins and the asynchronous board status LED.
OUTPUTS = {'HDMI_TX_DE', 'HDMI_TX_HS', 'HDMI_TX_VS', 'HDMI_I2C_SCL',
           'HDMI_I2C_SDA', 'LED[7]', *[f'HDMI_TX_D[{n}]' for n in range(24)]}


def require(condition, message):
    if not condition:
        raise BuildError('DE25 Terasic HDMI reference: ' + message)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def pins(text):
    result = {}
    # Keep the existing complete HDMI selector and bind the status LED from
    # the same golden board. An LED has no external synchronous receiver.
    selected = display.pin_assignments(text).splitlines()
    led = [line for line in text.splitlines() if re.fullmatch(
        r'(set_location_assignment\s+PIN_\w+|set_instance_assignment\s+-name IO_STANDARD\s+"[^"]+")\s+-to\s+LED\[7\]\s*', line)]
    require(len(led) == 2 and len({line.split()[0] for line in led}) == 2,
            'status LED pin/standard assignments changed')
    for line in selected + led:
        port = line.rsplit(' ', 1)[1]
        entry = result.setdefault(port, {})
        if line.startswith('set_location_assignment '):
            entry['pin'] = line.split()[1].removeprefix('PIN_')
        else:
            entry['standard'] = line.split('"')[1]
    return result


def lut(text):
    rows = re.findall(r"^\s*(\d+)\s*:\s*LUT_DATA\s*<=\s*16'h([0-9a-fA-F]{4})", text, re.M)
    require(len(rows) == 33 and {int(n) for n, _ in rows} == set(range(33)),
            'expected all 33 transmitter register writes')
    return [v.lower() for _, v in sorted(rows, key=lambda r: int(r[0]))]


def profile(members, *, stereo=None):
    require(set(members) == set(MEMBERS) and
            all(sha(members[n]) == digest for n, digest in MEMBERS.items()),
            'selected vendor files differ from the locked resource package')
    expected = pins(members[PREFIX + 'golden_top.qsf'].decode())
    require(expected == pins(members['Demonstration/FPGA/Golden_top/golden_top.qsf'].decode()),
            'HDMI example differs from the SCS golden pin assignments')
    pll, _ = display.retarget_pll(members[PREFIX + 'sys_pll.ip'])
    derived, _ = hdmi_inputs.derive(members[PREFIX + 'HDMI_I2C/I2C_HDMI_Config.v'],
                                    members[PREFIX + 'HDMI_I2C/I2C_Controller.v'])
    config = 'fes_de25_scanout_hdmi_config.v'
    order = 'reviewed clear-first permutation; all stock values retained'
    transmitter_audio = {}
    if stereo is not None:
        original = sha(derived[config])
        derived[config] = stereo.stereo_config(derived[config])
        transmitter_audio['transmitter_audio'] = {
            'policy': stereo.POLICY, 'original_config_sha256': original,
            'stereo_config_sha256': sha(derived[config])}
        order = 'reviewed clear-first permutation; only Dreamcast stereo rows 6, 16, 17 derived'
    return {'pins': expected, 'pll_parameters': display.pll_parameters(pll),
            'transmitter_lut': lut(derived[config].decode()),
            'transmitter_order': order,
            'derived_hdmi_sha256': {n: sha(data) for n, data in derived.items()},
            **transmitter_audio}


def native_family_computer(core_id):
    """Whether a native family's fes/core.toml [de25] names the core a computer (ADR 0015)."""
    from scripts import core_family
    from scripts.functional_execution import read_execution_data
    try:
        family = core_family.de25_cores(REPOSITORY, reader=read_execution_data).get(core_id)
    except core_family.FamilyError as error:
        raise BuildError('DE25 Terasic HDMI reference: ' + str(error)) from error
    return family is not None and family['input_profile'] == 'computer'


def validate_project(project, expected, core_id, *, standard_core=False):
    project = Path(project)
    require(pins((project / 'golden_top.qsf').read_text()) == expected['pins'],
            'fitted project changed a vendor pin or I/O standard')
    actual_pins = {}
    normalize = lambda value: {'3.3v': '3.3vlvcmos'}.get(
        re.sub(r'[ -]', '', value).lower(), re.sub(r'[ -]', '', value).lower())
    for line in (project / 'output_files/golden_top.pin').read_text().splitlines():
        fields = [v.strip() for v in line.split(':')]
        if len(fields) >= 6 and fields[0] in expected['pins']:
            port = fields[0]
            require(port not in actual_pins, 'duplicate fitted pin ' + port)
            actual_pins[port] = {'pin': fields[1], 'standard': normalize(fields[3])}
    require(actual_pins == {n: {'pin': v['pin'], 'standard': normalize(v['standard'])}
                            for n, v in expected['pins'].items()},
            'actual fitted pin locations/I/O standards differ from Terasic')
    require(type(standard_core) is bool and
            (not standard_core or core_id in ('fes.zx81', 'fes.zx80', 'fes.ts1000', 'fes.ts1500',
                                               'fes.spectrum', 'fes.spectrum128', 'fes.spectrum-plus3',
                                               'fes.pentagon', 'fes.atari-st', 'fes.c64', 'fes.pcxt-dos', 'fes.pc386', 'fes.pcp5',
                                               'fes.ramtest', 'fes.core-pilot', 'fes.cdi') or
                             # Every MiSTer port shares the DE25 MiSTer shell's board (ADR 0011).
                             re.fullmatch(r'mister\.[a-z0-9][a-z0-9-]*', str(core_id)) is not None or
                             # So does every native family's computer; fes doesn't list those it doesn't hold.
                             native_family_computer(core_id)),
            'unsupported standard-core reference selection')
    # The Dreamcast WIP producer keeps the managed MENU board shell and
    # forwarded pixel clock. Only the guest framebuffer source is different.
    shell = 'fes.menu' if standard_core or core_id == 'fes.dreamcast' else core_id
    shells = {
        'fes.menu': ('fes_de25_scanout_board.v', 'pixel_clk', 'fes_combined/sys_pll.ip'),
        'fes.zx81': ('board.v', 'pixel_clk', 'sys_pll.ip'),
    }
    require(shell in shells, 'unsupported DE25 vendor HDMI reference core')
    board_name, pixel, pll_name = shells[shell]
    assigned = re.findall(r'^\s*set_global_assignment\s+-name IP_FILE\s+(\S+)\s*$',
                          (project / 'golden_top.qsf').read_text(), re.M)
    require([name.strip('"') for name in assigned
             if Path(name.strip('"')).name == 'sys_pll.ip'] == [pll_name],
            'project does not select the checked video PLL')
    pll = project / pll_name
    require(display.pll_parameters(pll.read_bytes()) == expected['pll_parameters'],
            'vendor pixel PLL parameters changed')
    board = project / 'fes_mailbox' / board_name
    text = board.read_text()
    clock_expr = (r'~\s*' + pixel) if board_name == 'fes_de25_scanout_board.v' else pixel
    require(len(re.findall(r'assign\s+HDMI_TX_CLK\s*=\s*' + clock_expr + r'\s*;', text)) == 1 and
            len(re.findall(r'\.refclk\s*\(CLOCK0_50\)', text)) == 1 and
            len(re.findall(r'\.outclk_0\s*\(' + pixel + r'\)', text)) == 1,
            'forwarded clock/source differs from the selected vendor profile')
    config = project / 'fes_mailbox/fes_de25_scanout_hdmi_config.v'
    require(lut(config.read_text()) == expected['transmitter_lut'],
            'transmitter values/reviewed clear-first order differ')
    require({name: sha((project / 'fes_mailbox' / name).read_bytes())
             for name in expected['derived_hdmi_sha256']} == expected['derived_hdmi_sha256'],
            'compiled HDMI controller/configuration differs from the checked vendor derivation')
    paths = [project / 'golden_top.qsf', project / 'output_files/golden_top.pin', pll, board, config]
    paths += [project / 'fes_mailbox' / name for name in expected['derived_hdmi_sha256']
              if name != config.name]
    return {'policy': POLICY, 'archive_sha256': ARCHIVE_SHA256,
            'reference': 'Terasic rev-B resource package HDMI_ASx4 and SCS Golden_top',
            'pins': expected['pins'], 'pll_parameters': expected['pll_parameters'],
            'transmitter_lut': expected['transmitter_lut'],
            'transmitter_order': expected['transmitter_order'],
            'derived_hdmi_sha256': expected['derived_hdmi_sha256'],
            'compiled_files_sha256': {p.relative_to(project).as_posix(): sha(p.read_bytes()) for p in paths},
            'independent_pcb_timing_qualified': False,
            'acceptance_basis': ('Terasic board with stock pins and PLL and exact DS stereo derivation'
                                 if expected.get('transmitter_audio', {}).get('policy') == NDS_AUDIO_POLICY else
                                 'User-selected Terasic board setup; stock pins/PLL and exact Dreamcast stereo derivation checked'
                                 if 'transmitter_audio' in expected else
                                 'User-selected stock Terasic Linux/resources board setup; pins/PLL/values retained; functional clear-first order checked'),
            **({'transmitter_audio': expected['transmitter_audio']} if 'transmitter_audio' in expected else {}),
            'hardware_acceptance': False}


def output_findings(drc, *, timed_video=False, dreamcast_stereo=False):
    require(not dreamcast_stereo or timed_video, 'Dreamcast stereo requires fitted HDMI video timing')
    sections = [s for s in re.split(r'(?m)^Status:\s*', drc)[1:]
                if re.search(r'^; TMC-20012 - [^;]+;', s, re.M)]
    require(len(sections) == 1, 'missing/ambiguous output finding detail')
    if dreamcast_stereo:
        lines = [line.strip() for line in sections[0].splitlines() if line.lstrip().startswith(';')]
        require(all(line.endswith(';') for line in lines), 'malformed Dreamcast output finding row')
        rows = [[cell.strip() for cell in line.split(';')[1:-1]] for line in lines]
        titles = [row for row in rows if len(row) == 1 and row[0].startswith('TMC-20012 - ')]
        header = ['Port', 'Reason', 'Waived']
        require(len(titles) == 1 and rows[:2] == [titles[0], header] and
                all(len(row) == 3 and row != header for row in rows[2:]),
                'malformed Dreamcast output finding table')
        rows = rows[2:]
    else:
        rows = [[c.strip() for c in line.split(';')[1:-1]] for line in sections[0].splitlines() if line.startswith(';')]
        require(['Port', 'Reason', 'Waived'] in rows, 'missing output finding columns')
        rows = [r for r in rows if len(r) == 3 and r[0] != 'Port']
    from boards.de25nano.scanout.video_outputs import PORTS
    expected = OUTPUTS - PORTS if timed_video else OUTPUTS
    if dreamcast_stereo:
        # Its source-synchronous I2S and LRCLK are timed as data. The
        # returned vendor DRC row is only for the forwarded SCLK itself.
        expected = expected | {'HDMI_SCLK'}
    require(len(rows) == len(expected) and {r[0] for r in rows} == expected and
            all(r[1] == 'No output delay was set on the output port.' and not r[2] for r in rows),
            'only the selected vendor-reference output findings are covered')
    return sorted(expected)


def nds_audio(record):
    """The DS uses the stock audio PLL and only the three stereo transmitter writes."""
    params = record['parameters']
    if (params.get('core_id') != 'fes.nds' and record.get('recipe') != NDS_RECIPE and
            params.get('audio_clock_reference_policy') != NDS_AUDIO_POLICY):
        return False
    expected = {'core_id': 'fes.nds', 'model': 'nds', 'programming_profile': 'de25-linux-computer-v1',
                'standard_core': True, 'minimal_scanout': True, 'expansion_socket': False,
                'hps_initialization': 'HPS FIRST', 'hdmi_output_policy': POLICY,
                'system_clock_hz': 100000000, 'machine_clock_hz': 100000000,
                'audio_clock_requested_hz': 12288000, 'audio_clock_reference_policy': NDS_AUDIO_POLICY}
    require(record.get('recipe') == NDS_RECIPE and
            not {'dreamcast_audio', 'dreamcast_aica_wet_dsp'} & params.keys() and
            all(type(params.get(k)) is type(v) and params[k] == v for k, v in expected.items()),
            'unsupported DS audio selection')
    from boards.de25nano.dreamcast import audio
    require(record.get('source_inputs', {}).get('boards/de25nano/dreamcast/audio.py') ==
            sha(Path(audio.__file__).read_bytes()) == 'a04a7844a37f3a1b3f68d869b35cceccabc35340c4a2675d7ad2b65a8eeacd59',
            'DS stereo derivation differs from captured or reviewed source')
    return True


def project_reference(directory, members):
    directory = Path(directory)
    record = json.loads((directory.parent / 'build-inputs.json').read_text())
    parameters = record['parameters']
    require(parameters.get('hdmi_output_policy') == POLICY, 'build did not select the vendor board profile')
    stereo = None
    if nds_audio(record):
        from boards.de25nano.dreamcast import audio
        expected = profile(members, stereo=audio)
        expected['transmitter_audio']['policy'] = NDS_AUDIO_POLICY
        expected['transmitter_order'] = 'reviewed clear-first permutation with DS stereo rows 6, 16, 17'
        return validate_project(directory / 'combined/hps/project', expected, 'fes.nds', standard_core=True)
    if 'dreamcast_audio' in parameters:
        from boards.de25nano.dreamcast import audio
        require(parameters['dreamcast_audio'] == audio.POLICY and
                record.get('recipe') == 'boards/de25nano/dreamcast/managed.py' and
                parameters['core_id'] == 'fes.dreamcast' and
                parameters.get('standard_core', False) is False and
                parameters.get('programming_profile') == 'de25-linux-dreamcast-v1' and
                parameters.get('hps_initialization') == 'HPS FIRST' and
                parameters.get('firmware_transport') == 'de25-hps-boot-v1' and
                parameters.get('gdrom_transport') == 'de25-hps-readonly-v1' and
                parameters.get('dreamcast_video') == 'bank-b-rgb565-rgb888-xrgb8888-720p-v3' and
                parameters.get('dreamcast_aica') == 'fabric-arm-boot-board-sdram-v1',
                'unsupported Dreamcast transmitter audio selection')
        derivation = 'boards/de25nano/dreamcast/audio.py'
        require(record.get('source_inputs', {}).get(derivation) == sha(Path(audio.__file__).read_bytes()),
                'Dreamcast stereo derivation differs from captured source')
        stereo = audio
    return validate_project(directory / 'combined/hps/project', profile(members, stereo=stereo),
                            parameters['core_id'], standard_core=parameters.get('standard_core', False))


def collect(directory, destination, archive):
    destination = Path(destination)
    require(not destination.exists(), 'review destination already exists')
    archive = Path(archive)
    with archive.open('rb') as stream:
        require(hashlib.file_digest(stream, 'sha256').hexdigest() == ARCHIVE_SHA256, 'vendor archive changed')
    with zipfile.ZipFile(archive) as package:
        require(all(package.namelist().count(n) == 1 for n in MEMBERS), 'missing/duplicate reference member')
        members = {n: package.read(n) for n in MEMBERS}
    result = project_reference(directory, members)
    destination.mkdir()
    for name, data in members.items():
        path = destination / 'vendor' / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)
    (destination / 'receipt.json').write_text(json.dumps(result, indent=2, sort_keys=True) + '\n')
    return result


def verify(directory, destination):
    destination = Path(destination)
    members = {n: (destination / 'vendor' / n).read_bytes() for n in MEMBERS}
    result = project_reference(directory, members)
    require(result == json.loads((destination / 'receipt.json').read_text()), 'reference or fitted artifact changed')
    return result
