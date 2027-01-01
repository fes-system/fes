"""SST-1 uses the pilot's mailbox and display and the capture window from PC/XT."""
import re

from boards.de25nano.core_pilot import signoff_bases as pilot
from boards.de25nano.pcxt import signoff_bases as window
from boards.de25nano.scanout.machine_findings import E, PIXEL, advisory, nodes

TABLE = 'boards/de25nano/voodoo/signoff_bases.py'
SOURCES = {
    **pilot.SOURCES, **window.SOURCES,
    'boards/de25nano/voodoo/fes_de25_voodoo.sv':
        'a6b6a247b33910567100e3adbaaebda3e748152de1a024ce1e7bac63aa5593a0',
    'boards/de25nano/voodoo/ia32/fes_ia32_fifo.sv':
        '47a16bb5afc718e1603ec7372ef1987e66546cfefd6f3aa46c6dc00a171d729b',
    'boards/de25nano/voodoo/ia32/fes_ia32_link.sv':
        '9439e9f69df8a39334f5c4b4e9fe5cf6af084e5cfd07acf846935a722fd87164',
    'boards/de25nano/voodoo/ia32/fes_ia32_host.sv':
        '76b2838a82b3bc70a61b2f234728627a4818362c19b83dbd28409666e3a7f463',
    'boards/de25nano/voodoo/ia32/fes_ia32.sv':
        '4e7897d5f065fa804ac5e152e387f63a95ee735b62d678a58200e77a22567641',
    'boards/de25nano/voodoo/ia32/fes_ia32_cache.sv':
        'c20d1d90cfe281b9bf65cfb3f8375b40919751718b2e43035db188f1c2091a50',
    'boards/de25nano/voodoo/ia32/fes_ia32_fetch.sv':
        'b62aacc9f9738da8a1d8c76f60e1b69dca3c561d870cf80e5c8507d0de3be124',
    'boards/de25nano/voodoo/ia32/fes_ia32_float.sv':
        '79231cc8faf7167d80deb02d24e6ab07accd9a9a4257b95c8ca30ce06d1c98d2',
    'boards/de25nano/voodoo/ia32/fes_ia32_real53.sv':
        'ccf1aca8273f62b4a783f588a1a5e16e840479981cabb0d924fa15c5707656e1',
    'cores/fes-common/rtl/i386/fes_x87_round.sv':
        'e642ba79dde9d898ad20259ae6ec5961ed2bfc4001f32ad2c3d3df2a84d70b01',
    'cores/fes-common/rtl/i386/fes_x87_fast.sv':
        '898a6c6b5e4ee58574a7852567d353d97e7fd7ed3e7e8f02fd3542b29f8c9241',
    'cores/fes-common/rtl/i386/fes_x87_core.sv':
        '10748faa01025cee69c530e2a2ae8a5dfa5930eb01555ff3b93cf8934a5f30be',
    'cores/fes-common/rtl/i386/fes_x87_slow.sv':
        '9a486e57ca167d8a81226f6327378e03e2b55916b381ceabca84d9981c9fed31',
    'boards/de25nano/voodoo/fes_sst1_raster.sv':
        '85d6af750af8c424ab1266537df01c07813becd3dba3cd1f73efd4371ce3aab7',
    'boards/de25nano/voodoo/fes_sst1_sdram.sv':
        'f907d52741ce7fcba984f21343529ae05caaf02eee72e3dfc3779e1affeab702',
    pilot.TABLE: 'bd7b2add95c6c7ce578830df9f63d9c026f69273d91e1c7742dd070ecad9befc',
    window.TABLE: '2540a9d0d4c868ef7df0372fe5bb212918ae0ae8423fe01a13a83c37ea3cbd24',
    'boards/de25nano/voodoo/fes_sst1_scanout.sv':
        '77d4aa22c4289f943536f7b2fe34e34d1cd0b8c3e41c2cd43b46446a0b1afe56',
    'boards/de25nano/mister_shell/fpga_ddr.py':
        '0ae171608a14a6e4cc73f4a27614c027667675434f6935585d1b8aa0ca639815',
}
TOGGLE_ASSIGNMENT = ()
DISPLAY = E + re.escape('replay|display|')
RAM = 'soc_inst|subsys_periph|fes_scanout|fes_scanout|ram_pll|fes_tmu_pll_outclk0'
CPU = 'soc_inst|subsys_periph|fes_scanout|fes_scanout|ram_pll|fes_tmu_pll_outclk2'
# TMC-20602 measures placement spread. The ec11adae5 fit reported 10
# checkpoint GPR bits, 32 working GPR bits, 12 fetch controls, 3 sequencer
# bits and 52 retimed datapath registers. Quartus renumbers the copies on
# placement. Match only these groups in the single cpu_clk domain. The
# link synchronizer retains its separate counted basis and SDC checks.
GUEST = E + re.escape('guest|')
PLACED = r'(?:BLOCK_INPUT_MUX_PASSTHROUGH|[RC]\d+)_X\d+_Y\d+_N\d+_I\d+_dff'
COPY = r'(?:~(?:DUPLICATE(?:ENA_dff|_' + PLACED + r')?|ENA_dff|' + PLACED + r'))?'
GPR = r'(?:header\[(?:[4-9]|1[01])\]|processor\|gpr\[[0-7]\])\[(?:[0-9]|[12]\d|3[01])\]'
ISSUE = (r'processor\|(?:state\.(?:ISSUE|EXECUTE)|fetch\|(?:valid|'
         r'insn\.(?:op\[[0-5]\]|src_mem|dst_mem|repeat_string)))')
# The 94f572774 fit also placed an unnumbered xsyn mux. The 633046820
# fit identified the high write mask and x87 result distribution.
DATAPATH = (r'processor\|(?:(?:i\d+|add_\d+|left\[\d+\])~\d+(?:xsyn(?:_\d+)?)?|'
            r'i\d+~xsyn_\d+|reg_mask\[31\]~1)_' + PLACED)
FP_RESULT = (r'processor\|fpu\|(?:rounding\|res\.slot\[[0-2]\]|'
             r'normal\|(?:slot\[[0-2]\]|active\[3\]))(?:' + COPY + r'|~DUPLICATE_Duplicate)')
FIFO_SDC = (
    'foreach {source sink} {{wgray[*]} {wr_meta[*]} {rgray[*]} {rd_meta[*]}} {',
    '    set launches [get_registers "$base|guest|fifo|$source"]',
    '    set captures [get_registers "$base|guest|fifo|$sink"]',
    '    set heads [get_pins -compatibility_mode -nocase "$base|guest|fifo|$sink|d"]',
    '    set_false_path -from $launches -to $heads',
    '    set_net_delay -max 7.000 -from $launches -to $captures',
    '    set_data_delay 7.000 -from $launches -to $captures',
    '    set_max_skew 7.000 -from $launches -to $captures',
)
# The de202f3d7 placement distributed the checks for the parallel data
# probe across the CPU and L1. Limit counts by function. The run return
# crossing below is separate from the internal register distribution.
WORD_BIT = r'\[(?:[0-9]|[12]\d|3[01])\]'
RAM_BIT = r'\[(?:[0-9]|1\d|2[0-4])\]'
PROBE_COPY = r'(?:~(?:DUPLICATE|(?:DUPLICATE)?_Duplicate(?:_\d+)?))?'
RUN_SDC = (
    '    guest_launch {guest|link|active} 1 {guest|link|active_sync[0]} {guest|link|active_sync[1]}',
    '    guest_running {guest|link|active_sync[1]} 1 {guest|link|return_sync[0]} {guest|link|return_sync[1]}',
)
PROBE_SPREAD = (
    ('startup', 24, 'The START strobe loads checkpoint state into the processor.',
     r'stage\.START~' + PLACED),
    ('text-limits', 50, 'Header words 13 and 14 bound fetches and protect the executable from stores.',
     r'header\[(?:13|14)\]' + RAM_BIT + r'(?:~DUPLICATE|~(?:DUPLICATE_)?' + PLACED + r')'
     r'|header\[13\]\[(?:1[4578]|2[1-4])\]|header\[14\]\[(?:1[079]|2[0234])\]'),
    ('tick-address', 75, 'The timer address in header word 15 qualifies polled loads and protects the timer.',
     r'header\[15\]' + RAM_BIT + r'~(?:DUPLICATE_)?' + PLACED),
    ('tick-bounds', 2, 'The timer alignment and high address bits feed the header and range checks.',
     r'header\[15\](?:\[1\]~DUPLICATE|\[24\])'),
    ('acknowledged', 1, 'The registered cache acknowledgement follows the second answer synchronizer stage.',
     r'link\|done'),
)
# The 4342d0b6c and c0b9dccc6 placements also spread bank selection,
# L1 state and register write muxes. These are copies inside the same
# clocked datapath. Run synchronizer fanouts are checked separately.
TAG_IMPL = r'\.slots\[0\]\.tag_rtl_rtl_0\|auto_generated\|altera_syncram_impl1\|'
PROCESSOR_SPREAD = (
    ('access-check', 108, 'The registered access, width and direction select RAM, BAR or timer.',
     r'(?:checked' + WORD_BIT + PROBE_COPY + r'|checked_size\[[01]\]|checked_size\[1\]~DUPLICATE|checked_write|'
     r'checking(?:~(?:DUPLICATE(?:_Duplicate_[23])?|_Duplicate(?:_1)?))?)'),
    ('bar-status', 1, 'The registered status request selects the CPU result of the link handshake.',
     r'bar_read~DUPLICATE'),
    ('operand-probe', 78, 'Probe address, stack prediction and changed GPR flags validate a speculative L1 lookup.',
     r'(?:probed' + WORD_BIT + PROBE_COPY + r'|expected_sp' + WORD_BIT + r'|expected_sp\[10\]~_Duplicate|'
     r'changed\[[0-7]\]|(?:changed\[[0-2]\]~|changed\[5\]~DUPLICATE_)' + PLACED + r'|previewed(?:~_Duplicate)?)'),
    ('memory-state', 3, 'The LOAD and WRITE control flops qualify memory completion.',
     r'state\.(?:LOAD|WRITE)(?:~DUPLICATE)?'),
    ('address-mux', 28, 'These fitted low address and reduction muxes distribute the proposed and issued access.',
     r'(?:address\[0\]~(?:15[45]|(?:21[01])?xsyn)|proposed\[0\]~(?:59xsyn|65)|reduce_nor_17~0|'
     r'reduce_or_10~2xsyn)_' + PLACED),
    ('address-input', 7, 'These issued address muxes feed the cache lookup and the registered access check.',
     r'address\[0\]~(?:35|53|66|79|95|111|135)_' + PLACED),
    ('probe-input', 9, 'The base and displacement sums feed the speculative cache index and tag check.',
     r'proposed\[0\]~(?:(?:7|11|15|19|23|25|27|33)xsyn|62)_' + PLACED),
    ('decode-mux', 33, 'These processor-local decoder and operand selection muxes feed the execution datapath.',
     r'(?:Decoder_0~6|Decoder_4~2|Select_85~1|Select_86~0|i6402~xsyn)_' + PLACED),
    ('mask-mux', 2, 'The fitted internal muxes next to the GPR byte mask stay within the execution datapath.',
     r'i1571~BLOCK_INPUT_MUX_PASSTHROUGH_X(?:49_Y31_N0_I79|50_Y30_N0_I77)_dff'),
    ('high-mask', 4, 'These four local copies of the high GPR mask feed the write port.',
     r'reg_mask\[31\]~0_BLOCK_INPUT_MUX_PASSTHROUGH_X(?:49_Y31_N0_I77|55_Y30_N0_I(?:13|20)|50_Y30_N0_I72)_dff'),
    ('destination-mux', 2, 'The byte mask and destination register index steer partial GPR writes.',
     r'(?:reg_mask\[31\]~0_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y32_N0_I45|'
     r'reg_number\[2\]~4_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y32_N0_I47)_dff'),
    ('write-port', 7, 'The fitted GPR write muxes distribute the high byte enable and destination bit two.',
     r'(?:reg_mask\[31\]~0_BLOCK_INPUT_MUX_PASSTHROUGH_X(?:55_Y30_N0_I(?:36|63)|57_Y30_N0_I21|58_Y31_N0_I(?:0|72))|'
     r'reg_number\[2\]~4_BLOCK_INPUT_MUX_PASSTHROUGH_X58_Y31_N0_I(?:2|76))_dff'),
    ('address-fields', 9, 'Base, index enable and width fields select and bound simple operand probes.',
     r'fetch\|insn\.(?:(?:base\[[0-2]\]|width\[[01]\])' + COPY + r'|use_base(?:~DUPLICATE)?|use_index~(?:DUPLICATE)?ENA_dff)'),
    ('preview-select', 3, 'The fourth bank select and index flag qualify the next simple operand.',
     r'fetch\|(?:select\[3\]~4|preview\.use_index~1)_' + PLACED),
    ('repeat-input', 1, 'The preview repeat bit selects string iteration on dispatch.',
     r'fetch\|preview\.repeat_string~1_' + PLACED),
    ('preview-base', 4, 'The decoded base register and enable select the speculative GPR value.',
     r'fetch\|preview\.(?:base\[0\]~[024]|use_base~0)_' + PLACED),
    ('even-select', 6, 'The first and third bank hit signals select the proposed address.',
     r'fetch\|(?:select\[0\]~8|select\[2\]~2)_' + PLACED),
    ('even-tag', 8, 'The first and third decoded instruction RAMs select their read data with these muxes.',
     r'fetch\|g_way\[[02]\]' + TAG_IMPL + r'mux4\|rtl~(?:2[89]|3[01])_' + PLACED),
    ('fourth-tag', 6, 'Index and tag RAM muxes from the fourth instruction bank feed the same lookup.',
     r'fetch\|g_way\[3\]' + TAG_IMPL + r'(?:ram_block2a(?:4[24]|12[24])~|address_reg_b\[0\]~(?:DUPLICATE_)?)' + PLACED),
    ('line-tag', 12, 'Bits 19 to 10 identify the current line in each write-back cache way.',
     r'cache\|current\[1\d\](?:~DUPLICATE)?'),
    ('line-tag-mux', 2, 'Copies of the tag compare inputs select L1 hits.',
     r'cache\|current\[1[08]\]~' + PLACED),
    ('split-store', 11, 'The high byte strobes and second line controls steer split writes and select the word.',
     r'cache\|(?:strobe\[3[2-8]\]~(?:DUPLICATE)?ENA_dff|offset\[2\]~DUPLICATEENA_dff|offset\[1\]~DUPLICATE|'
     r'second|(?:second~|writing~0_)' + PLACED + r')'),
    ('line-bypass', 6, 'The look, peek and write controls qualify forwarding from the just-written way.',
     r'cache\|(?:state\.LOOK(?:~DUPLICATE)?|bypass_way\[[01]\]|(?:update~|peek~0_)' + PLACED + r')'),
    ('line-state', 2, 'The L1 state machine admits probes and selects the refill and write-back paths.',
     r'cache\|(?:state\.IDLE~DUPLICATE|state~10)_' + PLACED),
    ('line-data', 8, 'These fitted L1 muxes feed the cache lookup and data alignment logic.',
     r'cache\|(?:i1701770~[0-35]xsyn|i1702485~1)_' + PLACED),
    ('line-mux', 19, 'L1-local comparison, shift and data selection muxes control access to a cache line.',
     r'cache\|(?:Mux_560~0|i1701770~6|i1702591~[06]|reduce_nor_3~(?:[0-46]|[68]xsyn)|shift_left_1~[0-3])_' + PLACED),
    ('line-address', 6, 'The folded set index and current line tag select the 32-byte cache entry.',
     r'cache\|current(?:\[(?:5|9|11|18|19)\]~DUPLICATEENA_dff|\[6\]~' + PLACED + r')'),
    ('line-byte', 4, 'Word alignment, split-line selection and the byte 16 strobe steer line updates.',
     r'cache\|(?:offset\[0\]|offset\[1\]~DUPLICATEENA_dff|strobe\[16\]~ENA_dff|second~DUPLICATE_' + PLACED + r')'),
    ('line-lookup', 7, 'The LOOK state controls hit, miss and split-line handling.',
     r'cache\|state\.LOOK~(?:DUPLICATE_)?' + PLACED),
    ('line-select', 10, 'These cache-local mux and reduction replicas distribute the L1 access controls.',
     r'cache\|(?:i1702480~[02]|reduce_nor_3~[78])_' + PLACED),
    ('line-add', 7, 'These adder inputs belong to the cache line selection and increment logic.',
     r'cache\|add_2~(?:[1-6]1|76)_' + PLACED),
)
BASES = (
    *({'rule': 'TMC-20602', 'name': 'guest-' + name, 'count': count, 'minimum': 0, 'sdc': (),
       'qualifier': reason + ' The register and its consumers stay timed on cpu_clk.',
       'match': {0: prefix + '(?:' + pattern + ')'}}
      for prefix, groups in ((GUEST, PROBE_SPREAD), (GUEST + re.escape('processor|'), PROCESSOR_SPREAD))
      for name, count, reason, pattern in groups),
    {'rule': 'TMC-20602', 'name': 'guest-run-mux', 'count': 1, 'minimum': 0, 'sdc': RUN_SDC,
     'qualifier': ('This fitted mux distributes the final synchronized run stage to CPU reset consumers. '
                   'The launch and return synchronizer chains retain their separate timing constraints.'),
     'match': {0: GUEST + re.escape('link|active_sync[1]~BLOCK_INPUT_MUX_PASSTHROUGH_X73_Y30_N0_I12_dff')}},
    {'rule': 'TMC-20602', 'name': 'guest-run-fanout', 'count': 2, 'minimum': 0, 'sdc': RUN_SDC,
     'qualifier': ('These two input muxes distribute the final run stage to synchronous CPU reset loads. '
                   'The asynchronous first stage and the return crossing retain their separate checks.'),
     'match': {0: GUEST + re.escape('link|active_sync[1]~BLOCK_INPUT_MUX_PASSTHROUGH_') +
               r'(?:X63_Y28_N0_I4|X61_Y33_N0_I72)_dff'}},
    {'rule': 'TMC-20602', 'name': 'guest-run-lookup', 'count': 3, 'minimum': 0, 'sdc': RUN_SDC,
     'qualifier': ('The c0b9dccc6 fit distributed the final run stage to three synchronous reset muxes. '
                   'Only the synchronous fanout is covered. Both synchronizer paths retain their SDC checks.'),
     'match': {0: GUEST + re.escape('link|active_sync[1]~BLOCK_INPUT_MUX_PASSTHROUGH_') +
               r'(?:X78_Y3[12]_N0_I28|X76_Y34_N0_I37)_dff'}},
    # f8ad63ea5 and b902113d7 each reported one passthrough on i1570.
    # The two locations are alternatives for the same CPU cell.
    {'rule': 'TMC-20602', 'name': 'guest-passthrough', 'count': 1, 'minimum': 0, 'sdc': (),
     'qualifier': ('The fitted input mux is entirely inside fes_ia32, a single cpu_clk '
                   'domain. The register spread affects placement. All paths remain timed.'),
     'match': {0: GUEST + re.escape('processor|i1570~BLOCK_INPUT_MUX_PASSTHROUGH_') +
               r'(?:X61_Y31_N0_I31|X54_Y32_N0_I16)_dff'}},
    # The b902113d7 and b663951a6 fits distributed up to seven high
    # mask copies and seven retimed fetch controls in one placement.
    {'rule': 'TMC-20602', 'name': 'guest-mask-copies', 'count': 7, 'minimum': 0, 'sdc': (),
     'qualifier': ('The high GPR byte enable selects destination bits on cpu_clk. '
                   'These local input mux registers stay inside that clock domain.'),
     'match': {0: GUEST + re.escape('processor|reg_mask[31]~0_BLOCK_INPUT_MUX_PASSTHROUGH_') +
               r'(?:X54_Y32_N0_I21|X53_Y30_N0_I(?:21|69)|X48_Y32_N0_I13|X50_Y32_N0_I(?:44|13|0)|'
               r'X55_Y(?:27_N0_I15|31_N0_I13))_dff'}},
    {'rule': 'TMC-20602', 'name': 'guest-retimed-dispatch', 'count': 7, 'minimum': 0, 'sdc': (),
     'qualifier': ('Retimed copies of fetch valid and opcode bits 2 and 4 feed '
                   'issue control. Fetch and all consumers remain timed on cpu_clk.'),
     'match': {0: GUEST + re.escape('processor|fetch|') +
               r'(?:valid~RTM|insn\.op\[2\]~RTM(?:DUPLICATE)?|insn\.op\[4\]~RTM(?:_[12346]|DUPLICATE)?)'}},
    # In b663951a6 the fitter also retimed ECX and duplicated stack
    # and result selection controls. Keep the limits per CPU function.
    *({'rule': 'TMC-20602', 'name': 'guest-' + name, 'count': count, 'minimum': 0, 'sdc': (),
       'qualifier': reason + ' The register and its consumers stay timed on cpu_clk.',
       'match': {0: GUEST + re.escape('processor|') + pattern}}
      for name, count, reason, pattern in (
          ('retimed-ecx', 14, 'Retimed ECX bits 21, 29 and 30 feed address and operand selection.',
           r'gpr\[1\]\[(?:21|29|30)\]~RTM(?:_\d+)?(?:DUPLICATE)?(?:ENA_dff|_' + PLACED + r')?'),
          ('store-dispatch', 1, 'The decoded destination flag steers memory operations.',
           r'fetch\|insn\.dst_mem~DUPLICATE_Duplicate_2'),
          ('stack-selection', 6, 'The x87 TOP bits index the physical register map.',
           r'fpu\|(?:top\[1\]~RTM(?:_1DUPLICATE)?|top\[2\]~DUPLICATE)_Duplicate(?:_\d+)?'),
          ('rounded-valid', 1, 'Stage two marks the final result of the common x87 rounding pipeline.',
           r'fpu\|rounding\|valid\[2\]'),
          ('short-destination', 2, 'The short x87 pipeline carries the destination alongside the result.',
           r'fpu\|normal\|(?:slot\[1\]~DUPLICATE_Duplicate_4|slot\[2\]~_Duplicate)'),
          ('stack-mux', 5, 'Fitted x87 input muxes distribute the stack and forwarded result selection.',
           r'fpu\|(?:short_head~0_BLOCK_INPUT_MUX_PASSTHROUGH_X38_Y36_N0_I38|'
           r'Mux_0~2xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X38_Y36_N0_I(?:22|74)|'
           r'Mux_1~2xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X38_Y36_N0_I(?:20|37))_dff'),
      )),
    *({'rule': 'TMC-20602', 'name': 'guest-slow-' + name, 'count': 1, 'minimum': 0, 'sdc': (),
       'qualifier': ('The x87 iterative unit holds its result until consumed and prevents '
                     'a new operation while busy. Both handshakes remain timed on cpu_clk.'),
       'match': {0: GUEST + re.escape('processor|fpu|arithmetic|slow|' + node)}}
      for name, node in (('result', 'out_valid'), ('busy', 'busy~DUPLICATE'))),
    {'rule': 'TMC-20602', 'name': 'replay-raster-idle', 'count': 1, 'minimum': 0, 'sdc': (),
     'qualifier': ('The IDLE state in fes_sst1_raster controls admission of the next '
                   'primitive. The rasterizer and sequencer stay timed on machine_clk.'),
     'match': {0: E + re.escape('replay|card|card|raster|state.IDLE') + r'(?:~DUPLICATE)?'}},
    {'rule': 'TMC-20602', 'name': 'guest-start', 'count': 1, 'minimum': 0, 'sdc': (),
     'qualifier': ('The 0013cd8cb fit reported the one-cycle START state. It loads the '
                   'initial registers and clears counters in the CPU clock domain. '
                   'Both the launch and the receiving registers remain timed on cpu_clk.'),
     'match': {0: GUEST + re.escape('stage.START')}},
    *(b for b in pilot.BASES if b['name'] != 'held-status-snapshot'),
    advisory('TMC-20602', 'guest-gpr-distribution', 0, GUEST + GPR + COPY,
             'Checkpoint words 4..11 load the eight integer registers on cpu_clk. Their '
             'values feed operand and address selection on that same clock. All paths stay timed.'),
    advisory('TMC-20602', 'guest-issue-distribution', 0, GUEST + ISSUE + COPY,
             'The valid, opcode, memory and repeat fields and ISSUE/EXECUTE state bits '
             'control instruction dispatch and retirement. Every consumer is on cpu_clk.'),
    advisory('TMC-20602', 'guest-datapath-placement', 0, GUEST + DATAPATH,
             'Retimed operand, write mask, adder and synthesized input mux registers in the CPU datapath. '
             'The fitter spreads their loads across the register file and execution units. '
             'The placement cells are internal to the CPU and remain timed on cpu_clk.'),
    advisory('TMC-20602', 'guest-x87-result-distribution', 0, GUEST + FP_RESULT,
             'The physical destination indices and final short-pipeline valid bit select '
             'the register file write and forward the result to dependent x87 operands. '
             'Both pipelines and every consumer run on cpu_clk and remain timed.'),
    *({'rule': 'CDC-50008', 'name': 'guest-fifo-' + pointer, 'count': 1, 'sdc': FIFO_SDC,
       'qualifier': ('Registered 11-bit Gray pointers advance by at most one entry per source '
                     'clock. Each bit crosses two destination flops. Flight and skew are bounded '
                     'to 7 ns, less than both clock periods. Stale pointers only reduce credits.'),
       'match': {0: re.escape('soc_inst|subsys_periph|fes_scanout|fes_scanout|guest|fifo|' + pointer + '[*]'),
                 1: re.escape('soc_inst|subsys_periph|fes_scanout|fes_scanout|guest|fifo|' + meta + '[*]'),
                 2: re.escape(src), 3: re.escape(dst), 4: '2'}}
      for pointer, meta, src, dst in (('wgray', 'wr_meta', CPU, pilot.MACHINE),
                                      ('rgray', 'rd_meta', pilot.MACHINE, CPU))),
    {'rule': 'TMC-20602', 'name': 'guest-run-distribution', 'count': 1,
     'qualifier': ('Placement advisory on the final CPU run synchronizer. Its synchronous reset '
                   'fans out across the processor. All CPU endpoints remain timed. Only the '
                   'first synchronizer D in each direction is asynchronous.'),
     'sdc': RUN_SDC,
     'match': {0: E + re.escape('guest|link|active_sync[1]')}},
    {'rule': 'FLP-40006', 'name': 'guest-x87-adder-stage', 'count': 1, 'sdc': (),
     'qualifier': ('Area advisory for the first x87 arithmetic result stage. This register '
                   'aligns value and metadata with the scheduled result. Keep the shared latency.'),
     'match': {0: E + re.escape('guest|processor|fpu|arithmetic|fast|s1.meta.value')}},
    *(dict(b, sdc=tuple(line.replace('PC/XT', 'SST-1') for line in b['sdc']))
      for b in window.BASES if b['name'] in ('window-base', 'window-fault-record')),
    {'rule': 'CDC-50001', 'name': 'held-scanline-request', 'count': 9,
     'qualifier': ('The 9-bit request_y stays fixed until the response to the next toggle. '
                   'Two machine-clock synchronizer stages precede the line_y capture. '
                   'Net, data, skew and maximum delay are bounded below one cycle of either clock.'),
     'sdc': ('    row_request {replay|display|request} 1', '    row_complete {replay|display|ack} 1',
             'set_net_delay -max 10.000 -from $row_launch -to $row_latch',
             'set_data_delay 10.000 -from $row_launch -to $row_latch',
             'set_max_skew 10.000 -from $row_launch -to $row_latch',
             'set_max_delay 10.000 -from $row_launch -to $row_latch',
             'set_min_delay 0.000 -from $row_launch -to $row_latch'),
     'match': {0: nodes(DISPLAY + r'request_y\[\d+\]'), 1: nodes(DISPLAY + r'line_y\[\d+\]'),
               2: re.escape(PIXEL), 3: re.escape(pilot.MACHINE)}},
    # Quartus singles out the direction bit because the machine side also
    # uses it to qualify read completion. It is part of the held command.
    {'rule': 'CDC-50001', 'name': 'held-texture-direction', 'count': 1,
     'qualifier': ('payload[305] launches with tag. Only a mismatch between tag_sync[1] and ack '
                   'can load command[305] after two full 100 MHz cycles. The source cannot change '
                   'payload until both BL8 completions and the two-stage acknowledgement return.'),
     'sdc': ('    texture_request {sdram|tag} 1 {sdram|tag_sync[0]} {sdram|tag_sync[1]}',
             '    texture_reply {sdram|ack} 1 {sdram|ack_sync[0]} {sdram|ack_sync[1]}',
             '    texture_request {sdram|payload[*]} {sdram|command[*]} 306',
             '    set_net_delay -max 10.000 -from $launches -to $captures',
             '    set_data_delay 10.000 -from $launches -to $captures',
             '    set_min_delay 0.000 -from $launches -to $captures', *pilot.HELD_SDC),
     'match': {0: nodes(E + re.escape('sdram|payload[305]')),
               1: nodes(E + re.escape('sdram|command[305]')),
               2: re.escape(pilot.MACHINE), 3: re.escape(RAM), 4: 'Asynchronous transfer'}},
    *(dict(pilot.held_ce('held-feed-' + name, re.escape(source + '[*]'),
                         re.escape(sink + '[*]'), clocks, pilot.HELD_SDC + (line,)),
           qualifier='One outstanding access. The source holds the payload across the two-stage '
                     'toggle handshake. voodoo-clocks.sdc bounds net, data, skew and maximum delay to 10 ns.')
      for name, source, sink, clocks, line in (
          ('request', 'feed_request', 'feed_command', (pilot.SYS, pilot.MACHINE),
           '    feed_request {feed_request[*]} {feed_command[*]} 43'),
          ('reply', 'feed_reply', 'feed_result', (pilot.MACHINE, pilot.SYS),
           '    feed_reply {feed_reply[*]} {feed_result[*]} 33'))),
    # Same controller generated from Terasic's reference as the MiSTer
    # shell. Match only the IP constraint on these exact hard-block nodes.
    {'rule': 'TMC-20021', 'name': 'fpga-ddr-controller-min-delay-no-max', 'count': 1, 'sdc': (),
     'qualifier': ('The vendor LPDDR4 block sets its own minimum delay into hmc_core_reg. '
                   'The hard memory controller timing model checks setup.'),
     'match': {0: re.escape('-to [get_registers {fpga_ddr|memory|emif_lpddr4b|emif_qsys_emif_ddr4a_0*arch_0*hmc_core_reg}]'),
               1: re.escape('Min delay for this path exists but no max delay was set.'),
               2: re.escape('EMIF_Qsys_emif_ddr4a_0_emif_io96b_lpddr4_510_rplrc7y.sdc:334 (from IP)')}},
)


def select_bases(record):
    return BASES
