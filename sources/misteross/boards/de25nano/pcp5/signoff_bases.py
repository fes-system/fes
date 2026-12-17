"""fes.pcp5's reviewed signoff bases (scanout/machine_findings.py is the engine).

The fes.pcp5 board is the standard DE25 pc386 board with the P5 CPU on its AT
motherboard (build.py). Its presenter, pixel reset, status counters, window
control, machine reset, HDMI and audio are the pc386 board's, from the same
derivations, so the reviewed pc386 bases apply unchanged and this table
selects all of them, with pc386's handshake source pins (Deano, 7 Dec 2026,
#38). The P5 adds two Low advisories, both from the exact-head disposition of
the 7c1149083 seed-2 bring-up fit (build 0b32a798480ea5801c8777645f68502c):

- TMC-20602 endpoint tension, bound by hierarchy: the P5 CPU (system|cpu|...),
  the remaining AT motherboard registers (system|... outside pc386's two
  tension bases) and the board shell's window and reset-hold registers.
- FLP-40006 recoverable pipelining on the x87 fast adder.

Each is an advisory: every row of the rule must match exactly one basis, and
the count, which moves from fit to fit, is recorded, not pinned. The timing
gate itself still requires every clock to meet setup, hold, recovery and
removal at every corner.
"""
import importlib.util
from pathlib import Path
import re

from boards.de25nano.scanout.machine_findings import S, E, PIXEL, advisory, nodes


def _pc386():
    path = Path(__file__).resolve().parents[1] / 'pc386/signoff_bases.py'
    spec = importlib.util.spec_from_file_location('de25_pcp5_pc386_signoff_bases', path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


PC386 = _pc386()
TABLE = 'boards/de25nano/pcp5/signoff_bases.py'
# The shared RTL pc386's arguments rest on, pinned as pc386 pins it: the
# presenter, machine, AT core and window control the P5 board stages through
# the same derivations.
SOURCES = dict(PC386.SOURCES)
TOGGLE_ASSIGNMENT = PC386.TOGGLE_ASSIGNMENT
CPU_CONTROL_TENSION = PC386.CPU_CONTROL_TENSION
RETIMED_CONTROL_TENSION = PC386.RETIMED_CONTROL_TENSION
BIU_RESET_FIT_PROOF = PC386.BIU_RESET_FIT_PROOF

P5_TENSION = ('Placement advisory, fes.pcp5 (#38): registers with many endpoints spread across the device, '
              'with every clock meeting setup, hold, recovery and removal at every corner, which the gate '
              'requires separately. The rows are bound by hierarchy, not by name, because the set moves from fit '
              'to fit (9,857 rows on 9a128f8f3, 9,359 on bc4b33330 and 4,673 on 7c1149083 with the same staged '
              'netlist as bc4b33330). They are: the P5 CPU (system|cpu|..., its U/V integer and x87 engine, '
              'scalar sequencer, L1, TLB and AT memory interface; 4,577 rows at 7c1149083); the other AT '
              'motherboard registers that pc386\'s cpu-control and retimed-machine-control bases do not admit '
              '(31 rows); and the DE25 board shell\'s HPS window and reset-hold registers (window|..., '
              'reset_hold|...; 6 rows: the port 0 local reset and its hold synchroniser, reset pipe, drain and '
              'skid state). pc386\'s two tension bases keep their own rows, and the retimed rows keep their '
              'live fitted proof.')
PC386_TENSION_NODES = '(?:%s|%s)' % (CPU_CONTROL_TENSION['match'][0], RETIMED_CONTROL_TENSION['match'][0])
P5_TENSION_NODES = (r'(?!' + PC386_TENSION_NODES + r'\Z)(?:' + S + r'[^\s;]+|'
                    + E + r'(?:window|reset_hold)\|[^\s;]+)')
P5_HIERARCHY_TENSION = advisory('TMC-20602', 'pcp5-hierarchy-tension', 0, P5_TENSION_NODES, P5_TENSION)

X87_ADDER = ('Area advisory, fes.pcp5 (#38): Quartus suggests removing one pipeline stage from a register bus '
             'in the P5\'s x87 fast adder (cpu|engine|fast|floats|arithmetic|fast|..., at 7c1149083 '
             's1.meta.value, 80 bits, 15.457 ns of slack in a 16.276 ns period). The stage is part of the x87 '
             'pipeline\'s defined latency; removing it is an RTL design choice, and no timing or function '
             'depends on this hint. Area is bounded by the fit\'s resource report, not by this rule.')
X87_ADDER_PIPELINE = advisory('FLP-40006', 'pcp5-x87-adder-pipeline', 0,
                              S + re.escape('cpu|engine|fast|floats|arithmetic|fast|') + r'[^\s;]+', X87_ADDER)

# Every TMC-20602 basis, for the retimed proof's selection of its own rows.
TENSION_BASES = (CPU_CONTROL_TENSION, RETIMED_CONTROL_TENSION, P5_HIERARCHY_TENSION)


def _clocks():
    path = Path(__file__).resolve().parent / 'clocks.py'
    spec = importlib.util.spec_from_file_location('de25_pcp5_signoff_clocks', path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


# A high-clock package carries the display reply across in a dual-clock M20K
# mailbox (video_mailboxes.py; Deano, 11 Dec 2026, "Yes, replace it"). The
# presenter's fetch and status-count mailboxes went with the presenter (#201).
CLOCKS = _clocks()
MAILBOXES = CLOCKS.video_mailboxes(CLOCKS.PACKAGE_PROFILE)
MAILBOX_REPLY_RAM = advisory('FLP-10000', 'pcp5-display-reply-mailbox', 3, E + re.escape(
    'display|crossing|reply_payload|data_store|auto_generated|altera_syncram_impl1|ALTERA_SYNCRAM'),
    'Area advisory, mailbox packages: the display reply mailbox (reply_payload, 2 x 17, a dual-clock M20K '
    'by construction; video_mailboxes.derive_display_reply) is a small logical RAM alone in a physical '
    'M20K. Area is bounded by the fit\'s resource report, not by this rule.')
# The minimal scanout's two pixel-to-sys frame-status flags, as the other
# fes_de25_min_scanout.v boards review them (mister_shell/signoff_bases.py).
# The fitter reports them in some fits and treats them as synchronised in
# others (08636994 seed 11 reported frame_underflow alone); each is reviewed
# for 0 or 1 rows, and clocks_min.sdc's frame_start_ok and frame_end_meta
# groups bound both (Deano, 17 Dec 2026, "yes").
MIN_SCANOUT_FRAME_STATUS = (
    'Pixel to sys 1-bit held frame-status flag in fes_de25_min_scanout.v: '
    'frame_started_ok_pix and frame_underflow_pix are updated strictly before toggling '
    'frame_started_toggle_pix or frame_end_toggle_pix, held steady across the toggle '
    'synchroniser round trip, and sampled into *_cap on the clk_sys edge edge-detecting '
    'two-stage synchronisation. clocks_min.sdc bounds frame_start_ok and frame_end_meta '
    'net, data, skew and max delay to 9.500 ns.')
MIN_SCANOUT_STATUS = tuple(
    {'rule': 'CDC-50001', 'name': 'min-scanout-' + name, 'count': 1, 'minimum': 0, 'sdc': PC386.MIN_SCANOUT_SDC,
     'qualifier': MIN_SCANOUT_FRAME_STATUS,
     'match': {0: nodes(PC386.MIN_SCANOUT_MEM + flag + '_pix'), 1: nodes(PC386.MIN_SCANOUT_MEM + flag + '_cap'),
               2: re.escape(PIXEL), 3: re.escape(PC386.SYS)}}
    for name, flag in (('frame-started-ok', 'frame_started_ok'), ('frame-underflow', 'frame_underflow')))
P5_BASES = ((MAILBOX_REPLY_RAM,) if MAILBOXES else ()) + MIN_SCANOUT_STATUS + (P5_HIERARCHY_TENSION,
                                                                                X87_ADDER_PIPELINE)
BASES = (*PC386.BASES, *P5_BASES)
BASES_NO_PRESENTER = (*PC386.BASES_NO_PRESENTER, *P5_BASES)


def toggle_assignment(record: dict) -> tuple[str, ...]:
    """Return the SDC toggle assignment list for this build record."""
    return PC386.toggle_assignment(record)


def select_bases(record: dict) -> tuple[dict, ...]:
    """Return the timing signoff basis table matching this build record."""
    if record.get('parameters', {}).get('presenter_removed'):
        return BASES_NO_PRESENTER
    return BASES
