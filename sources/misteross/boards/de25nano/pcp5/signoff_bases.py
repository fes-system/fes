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

from boards.de25nano.scanout.machine_findings import S, E, advisory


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


# A high-clock package carries the video-to-machine crossings in dual-clock
# M20K mailboxes (video_mailboxes.py; Deano, 11 Dec 2026, "Yes, replace it").
CLOCKS = _clocks()
MAILBOXES = CLOCKS.video_mailboxes(CLOCKS.PACKAGE_PROFILE)
PC386_FETCH = next(basis for basis in PC386.BASES if basis['name'] == 'presenter-fetch')
MAILBOX_FETCH_TEXT = (
    'Pixel to machine, mailbox packages (fes.pcp5 high-clock profiles): the fetch window {epoch, width, '
    'height, request limit, shown buffer} crosses in machine_presenter_fetch_payload, a 2 x 34 simple '
    'dual-port M20K written on the pixel clock and read on the machine clock (video_mailboxes.py). The '
    'pixel side writes the window into the slot named by the new toggle value on the edge that flips the '
    'toggle, and publishes at most once every eight pixel clocks (fetch_publish_gap), so a slot is '
    'rewritten only two publications later. The toggle crosses the three-stage machine synchroniser '
    '(machine_presenter_request_sync); the machine side reads slot request_sync[1] only when stages 2 and '
    '1 differ, and loads the registers the fetch constraint names from the read data the clock after. '
    'pc386\'s 35 fabric rows (machine_presenter_epoch/width/height/request_limit/'
    'shown_buffer into machine_presenter_f_epoch/f_new_epoch/f_width/f_height/f_limit and '
    'machine_present_buffer: 3, 10, 10, 10 and 2 rows) no longer exist, so this basis admits none: any '
    'fabric fetch row is again a finding. The compiled SDC must still carry the fetch constraint, and the '
    'producer\'s fit gate requires the mailbox placed as a dual-clock M20K (build.py, '
    'video_mailboxes.fit_evidence).')
MAILBOX_FETCH = dict(PC386_FETCH, name='presenter-fetch-mailbox', count=0, qualifier=MAILBOX_FETCH_TEXT)
MAILBOX_REPLY_RAM = advisory('FLP-10000', 'pcp5-display-reply-mailbox', 3, E + re.escape(
    'display|crossing|reply_payload|data_store|auto_generated|altera_syncram_impl1|ALTERA_SYNCRAM'),
    'Area advisory, mailbox packages: the display reply mailbox (reply_payload, 2 x 17, a dual-clock M20K '
    'by construction; video_mailboxes.derive_display_reply) is a small logical RAM alone in a physical '
    'M20K. The pixel_counts and presenter fetch mailboxes are system| RAMs under pc386\'s small-rams basis. '
    'Area is bounded by the fit\'s resource report, not by this rule.')


def table_bases(mailboxes):
    """pc386's bases and the P5's advisories; a mailbox package's fetch basis and reply RAM replace pc386's fetch."""
    if not mailboxes:
        return (*PC386.BASES, P5_HIERARCHY_TENSION, X87_ADDER_PIPELINE)
    return (*(MAILBOX_FETCH if basis is PC386_FETCH else basis for basis in PC386.BASES),
            MAILBOX_REPLY_RAM, P5_HIERARCHY_TENSION, X87_ADDER_PIPELINE)


BASES = table_bases(MAILBOXES)
