"""Per-fit audio clock evidence for each reviewed DE25 board profile.

Stock-reference evidence covers neither independent PCB timing nor hardware acceptance.
"""
import importlib.util
import json
from pathlib import Path
import re

from boards.de25nano.scanout import async_inputs, vendor_reference
from boards.de25nano.producers import review_audio_clocks as fitted
from scripts.fes_build_common import BuildError

MINIMAL_POLICY = 'de25-minimal-stock-audio-clocks-v1'
PORTS = {'HDMI_SCLK', 'HDMI_LRCLK'}
REPORTS = {'clocks.tsv', 'paths.tsv'} | {
    f'{corner}_{clock}_{path}_{bound}.rpt'
    for corner in ('4_slow_fix4_0c', '4_slow_fix4_100c', '4_slow_fix4a_0c', 'MIN_fast_fix4_0c')
    for clock in ('bit_clock', 'word_clock') for path in ('network', 'output') for bound in ('min', 'max')}
# Frozen reviewed implementation. A serializer, wrapper, integration or clock
# change requires another review; source hashes cannot silently follow HEAD.
# The reviewed full-reset export adds only an unused standard-base output and
# its system-reset conduit metadata; audio logic and wiring remain identical.
# The explicit PR recipe adds an opt-in expansion selection to the builder;
# the default internal16K audio sources, wiring and timing source are unchanged.
# PR mode remains ineligible, including when it uses that same builder.
# The OpenROM-only builder refresh preserves all seven audio RTL/SDC sources,
# six integration function ASTs and the actual compiled top byte-for-byte.
# Its source/fitted records are retained under
# /data/fes-de25-main-integration-20261105/audio-openrom-review/.
# The scanout service-window review changes only the wrapper/Tcl master burst
# width and the builder's matching transport checks. Audio RTL, clocks, reset,
# PCM and expansion wiring are unchanged; each new fit still needs its own
# fitted clock/path review.
# The dated policy and fitted records are in docs/validation/
# 2026-11-04-de25-standard-zx81/audio-clock-{reference-proposal.md,fitted-review.json}.
# Current canonical per-fit records are retained under /data/
# fes-de25-main-integration-20261105/main-revalidation-23c-20261111/zx81-qualified/.
# The focused scanout1.3 hotplug source review changes only video-ready
# qualification/conduit checks in the wrapper/Tcl/builder. The audio cone,
# PCM, reset/hold and expansion wiring are unchanged. This source binding
# grants no fitted evidence: all numerical and independent-fit gates remain.
# The board-local source move and exact Quartus lock preserve all seven audio
# payloads and the six integration functions after source-path relocation; see
# docs/validation/2026-11-11-de25-review-repairs/audio-reference-source.json.
# The ZX81-family model review (2026-11-29, approved by Deano) adds only the
# per-model zx81_model.vh define to the QSF and the model's open ROM to the
# MIF. All seven audio RTL/SDC payloads and the compiled top's audio wiring are
# unchanged; of the six integration functions only prepare_standard_board and
# verify_standard_board change, for that define. The exception extends to the
# ZX80, TS1000 and TS1500 packages. Each model's fit still needs its own fitted
# clock/path review; see
# docs/validation/2026-11-29-de25-zx81-family-models/audio-reference-source.json.
# The 2026-11-30 source refresh also records the tape upload cap follow-up:
# ZX80 uses 16383 bytes, ZX81/Timex use 16375, and the required generated
# macro is guarded against an undefined value. A later include-path correction uses `include "fes_computer.vh" so Qsys
# can resolve the header beside the RTL. This does not change audio,
# clocks or compiled audio wiring; the dated record binds these exact RTL
# hashes and the test cross-checks it against SOURCES and the source bytes.
# The per-model RAM review (2026-12-03, approved by Deano) lets each model use
# its stock internal RAM, as fitted.STANDARD_RAM_KIB lists: 1 KiB ZX81 and ZX80,
# 2 KiB TS1000, 16 KiB TS1500. Before, every model used the 16 KiB base. Only
# the machine's builtin RAM block changes; the audio RTL/SDC payloads, clocks,
# PCM and compiled audio wiring are unchanged, and each fit still needs its own
# fitted clock/path review.
# The one-core review (2026-12-25, approved by Deano) replaces the four per-model
# packages with fes.zx81, whose model and memory size are run-time settings.
# It fits 16 KiB of internal RAM (fitted.STANDARD_RAM_KIB), drops the model
# define from the QSF and connects the mailbox's settings words. The audio
# RTL/SDC payloads, clocks, PCM and compiled audio wiring are unchanged; see
# docs/validation/2026-12-25-de25-zx81-one-core/audio-reference-source.json.
# The standard package the exception covers.
STANDARD_CORE = 'fes.zx81'
# Option 2 (minimal scanout + CPU-HDMI FVI1 capture) ZX81-family profile: same
# audio serializer, stock audio PLL, and constant-0 PCM without the legacy
# expansion socket or dual-720p scanout.
MINIMAL_SOURCES = {
    'boards/de25nano/zx81/hps/fes_de25_audio.v': '9f2d1436b75ef1fe489a55ea4139b2f5dcd922072528b6f68d344d851cca6f33',
    'cores/fes-common/rtl/fes_audio_output.v': 'e686a035484907d1690d7e0cd8e91d6ace86146b38bf4d85d4f500690ddfb0dd',
    'cores/fes-common/rtl/fes_audio_i2s.v': '14c24da8c166a623c41bc0ae57fc26c345ed6c419f825f2ba1f4f5057c4435f4',
    'boards/de25nano/zx81/rtl/fes_zx81_min_core.v': 'eaa5daf1fe862a2726191934d71a1eec99df141c737119e674c11fee0ae3b3b1',
    'boards/de25nano/zx81/hps/fes_de25_zx81_min_standard.v': '589b3f93821bc439717065238919762cbf28af5bedb137ec795e8fbdde588d7d',
    'boards/de25nano/zx81/hps/fes_de25_zx81_min_standard_hw.tcl': '61f17f12daeb9f01f77d59476a0badd7a1bccabb542a75f7b91c99b2d59fcdc3',
    'boards/de25nano/zx81/hps/standard-min-clocks.sdc': '7b6f64db6de79aabf8f7801077f45707458d945c1fcf4547caaec02500c54c41',
    'boards/de25nano/zx81/hps/min_build.py': 'bdc2c748f4110dc020ad98825c126f579eb738da8b535472babfa7b0a881dc19',
}
MINIMAL_STAGED_NAMES = {
    'boards/de25nano/zx81/hps/standard-min-clocks.sdc': 'standard-clocks.sdc',
}


# A machine with its own PLL (Spectrum, Atari ST, C64, PC/XT, pc386): the same
# serializer and PCM crossing behind fes_de25_machine_audio, clocked by the
# machine PLL's second output in place of the stock audio PLL. This is a
# separate policy with its own frozen sources; it borrows no fitted evidence
# from the ZX81.
# Each machine's PLL is frozen with it. The PC/XT's makes the DE10's 100 MHz
# and three SDRAM phases beside the audio master (50 x 30 /122, 12.295082
# MHz); its SDRAM outputs leave beside the reviewed audio wiring. Its DQ
# capture phase (outclk4, +1.5 ns) is in the pinned file; moving it moves the
# pin but not the audio master's request. pc386's models each have their own
# PLL (pc386/model_clocks.py), every one making the shared audio master on
# another VCO divider (50 x 188/3 /255 = 50 x 188/15 /51); its pins are that
# file's, per model, so a pc386 clock is reviewed in pc386's own closure.
# The CD-i's makes its 30 MHz machine clock, the audio master (3060 MHz VCO /249,
# 12.289156 MHz) and the SDRAM controller's 90 MHz and its read capture, all
# from one VCO; its SDRAM outputs leave beside the reviewed audio wiring, and
# its left and right PCM have their own wires, as pc386's do.
MACHINE_POLICY = fitted.MACHINE_POLICY
NDS_AUDIO_POLICY = vendor_reference.NDS_AUDIO_POLICY
# The generated DS SDC and the stock Terasic M58/C236 PLL with only the SCS device retarget.
NDS_SDC = '5d0052863edb52807383b96f3c9ccedec5f94dc5cb0a45f99d07e38f916e38ef'
NDS_PLL = 'cb8aa1bb3910b7b50d86c25c4980a8be7267715c9505e727648056b6b0f28179'
SHARED_PLL = ('boards/de25nano/machine/machine_pll.ip', '52890ca22dea5743d009dc5a10035918b54565cd9886c0c201a8022019a8d4b4')
PCXT_PLL = ('boards/de25nano/pcxt/machine_pll.ip', '926daec94bdc3e30886675f992a53d1f9b3a4a495dfb7bd516e6ae1ded2ce3ca')
CDI_PLL = ('boards/de25nano/cdi/machine_pll.ip', 'a61997111915bf74abef9a61228e6c7af1ada352ab7dc8a1af0ea12efea722cb')
MACHINE_PLLS = {'fes.spectrum': SHARED_PLL, 'fes.spectrum128': SHARED_PLL, 'fes.spectrum-plus3': SHARED_PLL,
                'fes.pentagon': SHARED_PLL, 'fes.atari-st': SHARED_PLL, 'fes.c64': SHARED_PLL,
                'fes.pcxt-dos': PCXT_PLL, 'fes.core-pilot': SHARED_PLL, 'fes.cdi': CDI_PLL}
# The Amigas are a native core family (docs/native-core-repos.md): their pins and PLL
# IPs are in fes-amiga and are in this tree only when it is assembled. One file holds
# every model's. Model 3 is a native core family too (fes-model3), owning its own PLL
# and pins (100 MHz machine clock, 12.295 MHz audio master, 150 MHz PPC clock).
AMIGA_CORES = tuple('fes.amiga' + machine + standard for machine in ('', '-500plus', '-600', '-1200', '-1200-030', '-1200-030-fpu', '-cd32')
                    for standard in ('', '-ntsc'))
PER_MODEL_PLLS = {**dict.fromkeys(AMIGA_CORES, 'boards/de25nano/amiga/model_clocks.py'),
                  'fes.model3': 'boards/de25nano/model3/model_clocks.py',
                  'fes.pc386': 'boards/de25nano/pc386/model_clocks.py',
                  'fes.pcp5': 'boards/de25nano/pcp5/clocks.py',
                  'fes.ramtest': 'boards/de25nano/ramtest_managed/model_clocks.py'}
# Every MiSTer port shares the DE25 MiSTer shell's PLL. Its machine clock is
# CLOCK1_50 itself (the core's IOPLL takes it through the core clock network),
# so output 0 is left unconnected and the PLL makes only the audio master.
MISTER_PLL = ('boards/de25nano/mister_shell/machine_pll.ip', 'fe93f13bcf45bfda177d48549edfc5ed31350f5bec8f75c17057d01a15c62905')
# The board writes every machine's PLL IP into its project as this file.
COMPILED_PLL = 'machine_pll.ip'


def model_clock(params):
    """A per-model machine's pins for the record's model (its model_clocks.py entry), or None."""
    if params.get('core_id') not in PER_MODEL_PLLS:
        return None
    path = Path(__file__).resolve().parents[3] / PER_MODEL_PLLS[params['core_id']]
    spec = importlib.util.spec_from_file_location('de25_audio_reference_model_clocks', path)
    clocks = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(clocks)
    return clocks.MODEL_CLOCKS.get(params.get('model'))


def machine_pll(params):
    """The pinned PLL IP (path, SHA-256) of a record's core and model, or None."""
    if params.get('core_id') in MACHINE_PLLS:
        return MACHINE_PLLS[params['core_id']]
    if async_inputs.mister_port(params):
        return MISTER_PLL
    entry = model_clock(params)
    if entry is None:
        return None
    return str(Path(PER_MODEL_PLLS[params['core_id']]).with_name(entry['pll_ip'])), entry['pll_ip_sha256']


def machine_pll_outputs(params):
    """The PLL outputs beside the audio wiring, as machine/board.py writes them: a per-model
    machine's model names its own (none when it names none)."""
    if params.get('core_id') in PER_MODEL_PLLS:
        return (model_clock(params) or {}).get('pll_outputs', '')
    return MACHINE_PLL_OUTPUTS.get(params['core_id'], '')
# The PLL outputs beside the audio wiring, as machine/board.py writes them.
MACHINE_PLL_OUTPUTS = {'fes.pcxt-dos': ('.outclk_2(machine_sdram_clk_forward), '
                                        '.outclk_3(machine_sdram_clk_handoff), '
                                        '.outclk_4(machine_sdram_clk_capture),'),
                       'fes.cdi': '.outclk_2(machine_sdram_mem_clk), .outclk_3(machine_sdram_cap_clk),'}
MACHINE_SOURCES = {
    'boards/de25nano/shared-rtl/fes_de25_machine_audio.v': 'e6e1335a12acc3160bf188fdb3b6019d434a5ab727527768477dbe5d93ed8310',
    'cores/fes-common/rtl/fes_audio_output.v': 'e686a035484907d1690d7e0cd8e91d6ace86146b38bf4d85d4f500690ddfb0dd',
    'cores/fes-common/rtl/fes_audio_i2s.v': '14c24da8c166a623c41bc0ae57fc26c345ed6c419f825f2ba1f4f5057c4435f4',
}
# Machines, beside every MiSTer port, wired with separate left/right PCM channels into the same unchanged
# fes_de25_machine_audio/fes_audio_output/fes_audio_i2s RTL and PLL IPs.
STEREO_AUDIO_CORES = {'fes.pc386', 'fes.pcp5', 'fes.cdi', 'fes.model3', *AMIGA_CORES}


def require(condition, message):
    if not condition:
        raise BuildError('DE25 approved audio-clock reference: ' + message)


def _verify_stock_audio(directory, record, expected, sources, staged_names, connections,
                        *, require_no_expansion=False):
    params = record['parameters']
    require(params.get('core_id') == STANDARD_CORE and 'model' not in params and
            all(type(params.get(k)) is type(v) and params[k] == v for k, v in expected.items()) and
            fitted.standard_ram(params),
            'requires the selected standard stock-RAM reference profile')
    require(all(record['source_inputs'].get(name) == sha for name, sha in sources.items()),
            'reviewed audio implementation/source changed')
    project = directory / 'combined/hps/project'
    files = {project / 'fes_mailbox' / staged_names.get(name, Path(name).name): digest
             for name, digest in sources.items()
             if not name.endswith(('/build.py', '/min_build.py', '_hw.tcl'))}
    require(all(not p.is_symlink() and async_inputs.sha(p) == digest for p, digest in files.items()),
            'compiled audio implementation differs from the reviewed source')
    top = project / 'golden_top.v'
    require(not top.is_symlink(), 'linked compiled audio wrapper')
    text = ' '.join(top.read_text().split())
    wiring = '''fes_de25_audio fes_audio_inst (
      .CLOCK1_50(CLOCK1_50), .source_clk(system_clk_100_internal),
      .reset_n(top_reset_n), .hold(standard_exec_reset || scanout_clock_fault),
      .left_sample(standard_audio_sample), .right_sample(standard_audio_sample), .locked(),
      .HDMI_MCLK(HDMI_MCLK), .HDMI_SCLK(HDMI_SCLK),
      .HDMI_LRCLK(HDMI_LRCLK), .HDMI_I2S(HDMI_I2S) );'''
    require(text.count(' '.join(wiring.split())) == 1 and
            len(re.findall(r'\bstandard_audio_sample\b', text)) == 4,
            'compiled audio wrapper/constant-PCM wiring changed')
    for connection in connections:
        require(text.count(connection) == 1, 'compiled standard base connection changed')
    if require_no_expansion:
        require('fes_scanout_expansion' not in text, 'minimal standard base unexpectedly wires expansion port')
    files[top] = async_inputs.sha(top)
    return {p.relative_to(project).as_posix(): async_inputs.sha(p) for p in files}


def eligible_minimal(directory, record):
    """Verify Option 2 minimal-scanout stock-RAM constant-PCM audio eligibility."""
    expected = {'programming_profile': 'de25-linux-computer-v1',
                'standard_core': True, 'expansion_socket': False,
                'minimal_scanout': True, 'audio_clock_reference_policy': MINIMAL_POLICY}
    return _verify_stock_audio(
        directory, record, expected, MINIMAL_SOURCES, MINIMAL_STAGED_NAMES,
        ('.fes_scanout_audio_sample(standard_audio_sample)',
         '.fes_scanout_audio_reset(standard_exec_reset)'),
        require_no_expansion=True,
    )


def eligible(directory):
    directory = Path(directory)
    record = json.loads((directory.parent / 'build-inputs.json').read_text())
    if vendor_reference.nds_audio(record):
        return eligible_nds(directory, record)
    if fitted.machine(record):
        return eligible_machine(directory, record)
    return eligible_minimal(directory, record)


def eligible_nds(directory, record):
    """The machine serializer on the stock M58/C236 PLL, with a 100 MHz PCM source."""
    project = directory / 'combined/hps/project'
    require(all(record['source_inputs'].get(name) == digest for name, digest in MACHINE_SOURCES.items()),
            'reviewed DS audio sources changed')
    files = {Path(name).name: digest for name, digest in MACHINE_SOURCES.items()}
    files['nds-clocks.sdc'] = NDS_SDC
    qsf = project / 'golden_top.qsf'
    assignments = [' '.join(line.split()) for line in qsf.read_text().splitlines()]
    result = {}
    for name, digest in files.items():
        path = project / 'fes_mailbox' / name
        kind = 'SDC_FILE' if name.endswith('.sdc') else 'VERILOG_FILE'
        require(path.is_file() and not path.is_symlink() and async_inputs.sha(path) == digest and
                assignments.count(f'set_global_assignment -name {kind} fes_mailbox/{name}') == 1,
                'changed or unselected DS audio source: ' + name)
        result['fes_mailbox/' + name] = digest
    # stock_audio() separately checks the complete retargeted PLL against the vendor archive.
    pll = project / 'fes_mailbox/av_pll.ip'
    top = project / 'golden_top.v'
    require(not any(p.is_symlink() for p in (top, pll, qsf)) and
            pll.is_file() and async_inputs.sha(pll) == NDS_PLL and
            [s for s in assignments if 'av_pll.ip' in s or 'machine_pll.ip' in s] ==
            ['set_global_assignment -name IP_FILE fes_mailbox/av_pll.ip'],
            'DS requires only the stock audio PLL')
    text = ' '.join(re.sub(r'/\*.*?\*/|//[^\n]*', '', top.read_text(), flags=re.S).split())
    wiring = """wire [15:0] nds_audio_left, nds_audio_right;
    wire nds_audio_reset, nds_audio_clk, nds_audio_locked;
    av_pll fes_audio_pll (
      .refclk(CLOCK1_50), .rst(!top_reset_n), .outclk_0(nds_audio_clk), .locked(nds_audio_locked)
    );
    fes_de25_machine_audio fes_audio_inst (
      .source_clk(system_clk_100_internal), .audio_clk(nds_audio_clk), .locked(nds_audio_locked),
      .hold(nds_audio_reset), .fault(scanout_clock_fault),
      .left_sample(nds_audio_left), .right_sample(nds_audio_right),
      .HDMI_MCLK(HDMI_MCLK), .HDMI_SCLK(HDMI_SCLK),
      .HDMI_LRCLK(HDMI_LRCLK), .HDMI_I2S(HDMI_I2S)
    );"""
    conduit = """qsys_top soc_inst (
      .fes_scanout_audio_left(nds_audio_left), .fes_scanout_audio_right(nds_audio_right),
      .fes_scanout_audio_reset(nds_audio_reset),"""
    require(all(text.count(' '.join(fragment.split())) == 1 for fragment in (wiring, conduit)) and
            all(text.count('nds_audio_' + role) == 3 for role in ('left', 'right', 'reset', 'clk', 'locked')),
            'DS audio wiring changed')
    return {**result, 'golden_top.v': async_inputs.sha(top), 'fes_mailbox/av_pll.ip': async_inputs.sha(pll)}


def eligible_machine(directory, record):
    params = record['parameters']
    expected = {'standard_core': True,
                'expansion_socket': False, 'audio_clock_reference_policy': MACHINE_POLICY}
    pll = machine_pll(params)
    require(pll is not None and
            (params.get('programming_profile') in ('de25-linux-computer-v1', 'de25-core-v2') or async_inputs.native_upload_shell(params) or
             async_inputs.mister_port(params)) and
            all(type(params.get(k)) is type(v) and params[k] == v for k, v in expected.items()),
            'requires a standard machine-PLL profile')
    sources = {**MACHINE_SOURCES, pll[0]: pll[1]}
    require(all(record['source_inputs'].get(name) == sha for name, sha in sources.items()),
            'reviewed machine audio implementation/source changed')
    # The PLL pins of a per-model machine are in its own closure: the record must hold the file.
    if params['core_id'] in PER_MODEL_PLLS:
        pins = PER_MODEL_PLLS[params['core_id']]
        require(record['source_inputs'].get(pins) == async_inputs.sha(Path(__file__).resolve().parents[3] / pins),
                'the per-model PLL pins are not the ones the record captured')
    project = directory / 'combined/hps/project'
    files = {project / 'fes_mailbox' / (COMPILED_PLL if name == pll[0] else Path(name).name): digest
             for name, digest in sources.items()}
    require(all(not p.is_symlink() and async_inputs.sha(p) == digest for p, digest in files.items()),
            'compiled machine audio implementation differs from the reviewed source')
    top = project / 'golden_top.v'
    require(not top.is_symlink(), 'linked compiled audio wrapper')
    text = ' '.join(top.read_text().split())
    port = async_inputs.mister_port(params)
    require(not port or text.count('assign machine_clk = CLOCK1_50;') == 1, 'MiSTer shell machine clock changed')
    stereo = port or params.get('core_id') in STEREO_AUDIO_CORES
    samples = ('.left_sample(standard_audio_left), .right_sample(standard_audio_right),'
               if stereo else '.left_sample(standard_audio_sample), .right_sample(standard_audio_sample),')
    wiring = '''machine_pll fes_machine_pll (
      .refclk(CLOCK1_50), .rst(!top_reset_n), ''' + ('.outclk_0()' if port else '.outclk_0(machine_clk)') + ''', .outclk_1(machine_audio_clk),
      ''' + machine_pll_outputs(params) + '''
      .locked(machine_pll_locked) );
      fes_de25_machine_audio fes_audio_inst (
      .source_clk(machine_clk), .audio_clk(machine_audio_clk), .locked(machine_pll_locked),
      .hold(standard_exec_reset), .fault(scanout_clock_fault),
      ''' + samples + '''
      .HDMI_MCLK(HDMI_MCLK), .HDMI_SCLK(HDMI_SCLK),
      .HDMI_LRCLK(HDMI_LRCLK), .HDMI_I2S(HDMI_I2S) );'''
    require(text.count(' '.join(wiring.split())) == 1, 'compiled machine audio wrapper wiring changed')
    files[top] = async_inputs.sha(top)
    return {p.relative_to(project).as_posix(): async_inputs.sha(p) for p in files}


def output_findings(drc, *, timed_video=False):
    sections = [s for s in re.split(r'(?m)^Status:\s*', drc)[1:]
                if re.search(r'^; TMC-20012 - [^;]+;', s, re.M)]
    require(len(sections) == 1, 'missing/ambiguous output finding detail')
    rows = [[c.strip() for c in line.split(';')[1:-1]]
            for line in sections[0].splitlines() if line.startswith(';')]
    require(['Port', 'Reason', 'Waived'] in rows, 'missing output finding columns')
    rows = [r for r in rows if len(r) == 3 and r[0] != 'Port']
    expected = vendor_reference.OUTPUTS | PORTS
    if timed_video:
        from boards.de25nano.scanout.video_outputs import PORTS as video_ports
        expected -= video_ports
    require(len(rows) == len(expected) and {r[0] for r in rows} == expected and
            all(r[1] == 'No output delay was set on the output port.' and not r[2] for r in rows),
            'only the selected vendor outputs and the two approved audio clocks are covered')
    return sorted(expected)


def policy(directory):
    record = json.loads((Path(directory).parent / 'build-inputs.json').read_text())
    if vendor_reference.nds_audio(record):
        return NDS_AUDIO_POLICY
    return MACHINE_POLICY if fitted.machine(record) else MINIMAL_POLICY


def collect(directory, quartus_sta, archive):
    directory = Path(directory).resolve()
    before = eligible(directory)
    output = directory.with_name(directory.name + '-audio-clock-review')
    fitted.collect_selected(directory, output, quartus_sta, archive)
    require(eligible(directory) == before, 'compiled audio sources changed during collection')
    selected = {'policy': policy(directory), 'compiled_files_sha256': before,
                'archive': str(Path(archive).resolve())}
    (output / 'approved-reference.json').write_text(json.dumps(selected, indent=2, sort_keys=True) + '\n')
    verify(directory, output)
    return output


def verify(directory, review):
    directory, review = Path(directory), Path(review)
    selected = json.loads((review / 'approved-reference.json').read_text())
    selected_policy = policy(directory)
    machine_pll = selected_policy == MACHINE_POLICY
    nds = selected_policy == NDS_AUDIO_POLICY
    require(selected['policy'] == selected_policy and selected['compiled_files_sha256'] == eligible(directory),
            'selected policy or compiled audio sources changed')
    receipt = json.loads((review / 'receipt.json').read_text())
    require(receipt['bindings'] == async_inputs.bindings(directory), 'fit/RBF/database binding changed')
    require(receipt['source_revision'] == json.loads((directory.parent / 'build-inputs.json').read_text())['revision'],
            'source revision changed')
    command = receipt['command']
    require(len(command) == (6 if machine_pll or nds else 5) and Path(command[0]).name == 'quartus_sta' and command[1:] == [
                '-t', str(fitted.TCL.resolve()),
                str(review.resolve() / 'project-inputs/combined/hps/project'),
                str(review.resolve() / 'reports'), *fitted.master_argument(machine_pll, nds)] and set(receipt['tools_sha256']) == {
                    command[0], str(fitted.TCL.resolve()), str(Path(fitted.__file__).resolve())},
            'missing or changed fitted-observation invocation/tool inventory')
    require(all(async_inputs.sha(p) == digest for p, digest in receipt['tools_sha256'].items()),
            'observation tool/source changed')
    reports = review / 'reports'
    require({p.name for p in reports.iterdir()} == REPORTS,
            'missing or unexpected fitted report')
    require(receipt['reports_sha256'] == {p.name: async_inputs.sha(p) for p in sorted(reports.iterdir())},
            'fitted clock/path reports changed')
    inputs = json.loads((directory / 'combined/hps/inputs.json').read_text()) if machine_pll else None
    observations = fitted.observations(reports, machine_pll=machine_pll, nds=nds,
                                       master_mhz=fitted.machine_master_mhz(inputs) if machine_pll else None)
    require(all(receipt[k] == value for k, value in observations.items()), 'clock/path observations changed')
    require(all(fitted.number(row[k]) > 0 for row in observations['conditional_pin_budgets']
                for k in ('setup_budget_before_unmodeled_skew_and_jitter_ns',
                          'hold_budget_before_unmodeled_skew_and_jitter_ns')),
            'nonpositive conditional receiver budget')
    project = directory / 'combined/hps/project'
    staged_pll = inputs['standard_zx81']['machine_pll']['sha256'] if machine_pll else None
    require(receipt['stock_audio'] == fitted.stock_audio(project, selected['archive'], machine_pll=staged_pll),
            'stock pins, voltage or complete PLL changed')
    require(receipt['vendor_hdmi_reference'] == vendor_reference.verify(directory, review / 'vendor-reference'),
            'receiver mode or stock reference changed')
    from boards.de25nano.scanout import video_outputs
    timed_video = video_outputs.selected(directory)
    if timed_video:
        video_outputs.verify(directory, directory.with_name(directory.name + '-async-input-review') / 'video-outputs')
    ports = output_findings((project / 'output_files/golden_top.tq.drc.signoff.rpt').read_text(), timed_video=timed_video)
    return {'policy': selected_policy, 'ports': ports, 'receipt_sha256': async_inputs.sha(review / 'receipt.json'),
            'approved_reference_sha256': async_inputs.sha(review / 'approved-reference.json'),
            'conditional_pin_budgets': observations['conditional_pin_budgets'],
            'fitted_corner_count': observations['fitted_corner_count'],
            'fitted_path_count': observations['fitted_path_count'],
            'independent_pcb_timing_qualified': False, 'hardware_acceptance': False}
