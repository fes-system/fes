"""SST-1 uses the pilot's mailbox and display and the capture window from PC/XT."""
import re

from boards.de25nano.core_pilot import signoff_bases as pilot
from boards.de25nano.pcxt import signoff_bases as window
from boards.de25nano.scanout.machine_findings import E, advisory, nodes

TABLE = 'boards/de25nano/voodoo/signoff_bases.py'
SOURCES = {
    **pilot.SOURCES, **window.SOURCES,
    'boards/de25nano/voodoo/fes_de25_voodoo.sv':
        '5e1c7e7f3ea6a0fdce8dca5697dfbadc25e6e75b0250d3b68b08e33830a788a2',
    'boards/de25nano/voodoo/ia32/fes_ia32_fifo.sv':
        '47a16bb5afc718e1603ec7372ef1987e66546cfefd6f3aa46c6dc00a171d729b',
    'boards/de25nano/voodoo/ia32/fes_ia32_link.sv':
        'e8f671b9a11214ede9b722be63065cca326b8be0d55bf46772678b67b9b0d20d',
    'boards/de25nano/voodoo/ia32/fes_ia32_host.sv':
        '3a1bfc0cd8bf9dce89b3cd0246bbc886fae21cd16455f549453418a7abc6ea56',
    'boards/de25nano/voodoo/ia32/fes_ia32.sv':
        '13465a0d589a5b6118bf561f6b693da25e569ba8b215e656c606faa1043ef4cc',
    'boards/de25nano/voodoo/ia32/fes_ia32_cache.sv':
        '4e4068b72d5bc48a82fb7bf7e9cf45bb5beaedb8d769548425375c0adb573554',
    'boards/de25nano/voodoo/ia32/fes_ia32_fetch.sv':
        '92c3908d848e82d2bf75145137c563e9c7b883cb9e87383105d6daed89b23957',
    'boards/de25nano/voodoo/ia32/fes_ia32_float.sv':
        '2abd78800e1ea2419d43ae419abbb2faeed2083d12bb47bd98917a07ef03ef5f',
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
    'cores/fes-common/rtl/i386/fes_x87_pkg.sv':
        'aa2f5d66497645cdd648dbff864843505226e2ac40576c21c3582c9b15b08500',
    'boards/de25nano/voodoo/ia32/fes_ia32_pkg.sv':
        '5d16a2058c399698e9cc50861e4863f56c382647c00c86d57ade3dffd4859853',
    'boards/de25nano/voodoo/ia32/fes_ia32_decode.sv':
        '30561c30a94aac4b9729470ff852e271236f3ca17b85e4ada03fa00d54ed752f',
    'boards/de25nano/voodoo/ia32/fes_ia32_alu.sv':
        '9652cf676648b7e9c53cd20f3f531a6f6e13145f3fccdde64810938ac70da510',
    'boards/de25nano/voodoo/ia32/fes_ia32_divide.sv':
        '17dff7a650e2679493538e57249974b16e38727c346e72a598dff2df7daf3eb6',
    'boards/de25nano/voodoo/ia32/fes_ia32_fdiv53.sv':
        'e6c211346a44170ce85981f31f783690b6ef6422d63f4550eb14613e7a92471a',
    'boards/de25nano/voodoo/ia32/fes_ia32_cd.sv':
        '05f919c3f05f7f4be06f433780126c338e2b38dcc4b486b712f575bbb5560e18',
    'boards/de25nano/voodoo/ia32/fes_ia32_ring.sv':
        'b2b685f63a7853f0b570eae1dfc47c41d74e3b52f45712ae784a49fccb3d6665',
    'boards/de25nano/voodoo/fes_sst1_de25.sv':
        'b4221fb1f3baeab22e5372da498ab71a70a06e83b8fd840a70cfcc8760babf4a',
    'boards/de25nano/voodoo/fes_sst1_raster.sv':
        '3b1d7f28c687a3f526d30584a062cb336699a166902e01ea3978f87288bce16e',
    'boards/de25nano/voodoo/fes_sst1_sdram.sv':
        'f907d52741ce7fcba984f21343529ae05caaf02eee72e3dfc3779e1affeab702',
    pilot.TABLE: 'bd7b2add95c6c7ce578830df9f63d9c026f69273d91e1c7742dd070ecad9befc',
    window.TABLE: '2540a9d0d4c868ef7df0372fe5bb212918ae0ae8423fe01a13a83c37ea3cbd24',
    'boards/de25nano/voodoo/fes_sst1_scanout.sv':
        '0310a32e629745149f1b29f36376844b767799143dbafd54a72db705fe88ef20',
    'boards/de25nano/mister_shell/fpga_ddr.py':
        '0ae171608a14a6e4cc73f4a27614c027667675434f6935585d1b8aa0ca639815',
}
TOGGLE_ASSIGNMENT = ()
RAM = 'soc_inst|subsys_periph|fes_scanout|fes_scanout|ram_pll|fes_tmu_pll_outclk0'
CPU = 'soc_inst|subsys_periph|fes_scanout|fes_scanout|ram_pll|fes_tmu_pll_outclk2'
# TMC-20602 reports the placement spread of a register's loads. With
# identical CPU RTL, de202f3d7, 4342d0b6c, c0b9dccc6 and 8fd6e3940 reported
# 816, 712, 854 and 593 rows. As on the P5, group copies by their source
# function and record their count on each fit. A location in a previous
# placement cannot identify a register in this one. Only the named internal
# cpu_clk paths below qualify. guest_clocks.py also verifies each fitted
# name against its TimeQuest clock. The two CDC directions are checked separately.
GUEST = E + re.escape('guest|')
PROCESSOR = GUEST + re.escape('processor|')
LOCATION = r'_X\d+_Y\d+_N\d+_I\d+_dff'
MUX = r'BLOCK_INPUT_MUX_PASSTHROUGH' + LOCATION
PLACED = r'(?:BLOCK_INPUT_MUX_PASSTHROUGH|[RC]\d+)' + LOCATION
COPY = r'(?:~(?:DUPLICATE(?:ENA_dff|_' + PLACED + r')?|ENA_dff|' + PLACED + r'))?'
REPLICA = r'(?:~(?:DUPLICATE|(?:DUPLICATE)?_Duplicate(?:_\d+)?))?'
RETIMING = r'RTM(?:_\d+)?(?:DUPLICATE)?(?:_Duplicate(?:_\d+)?)?'
RETIMED = r'~' + RETIMING
RETIMED_CELL = RETIMED + r'(?:(?:ENA|SCLR)_dff|_' + PLACED + r')?'
RETIMED_MUX = r'~(?:RTM(?:_\d+)?)?RTMUX(?:MERGE)?(?:_\d+)?_' + PLACED
RETIMED_INPUT = r'(?:' + RETIMED_CELL + r'|' + RETIMED_MUX + r')'
# TOP, map, issue and return fields can each be replicated
# before or after retiming. Keep the RTL name and bit width in their own
# groups. Match the complete register suffix independently of the bit.
X87_FIELD = r'(?:' + COPY + r'|' + REPLICA + r'|' + RETIMED_INPUT + r'|~(?:DUPLICATE)?SCLR_dff)'
X87_MAGNITUDE = r'(?:[0-9]|[1-6]\d|7[0-8])'
SYNTH_COPY = r'\d+(?:xsyn(?:_\d+)?)?'
WORD_BIT = r'\[(?:[0-9]|[12]\d|3[01])\]'
PACKED_BIT = r'\[(?:[0-9]|1\d|2[0-3])\]'
RAM_BIT = r'\[(?:[0-9]|1\d|2[0-4])\]'
LINE_BIT = r'\[(?:[0-9]|1\d)\]'
TAG_IMPL = r'fetch\|g_way\[[0-3]\]\.slots\[0\]\.tag_rtl_rtl_0\|auto_generated\|altera_syncram_impl1\|'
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
RUN_SDC = (
    '    guest_launch {guest|link|active} 1 {guest|link|active_sync[0]} {guest|link|active_sync[1]}',
    '    guest_running {guest|link|active_sync[1]} 1 {guest|link|return_sync[0]} {guest|link|return_sync[1]}',
)
# Quartus names a fitted mux after either its RTL input or a generated
# intermediate. Limit generated names to the CPU subunit and cell type,
# including the full placement suffix. The source digests above bind the
# decoder, arithmetic unit, instruction banks, L1 and x87 implementations.
HOST_SPREAD = (
    ('startup', r'stage\.START~' + PLACED,
     'The START strobe loads checkpoint state into the processor.'),
    ('registers', r'header\[(?:[4-9]|1[01])\]' + WORD_BIT + COPY,
     'Header words 4 to 11 load the eight integer registers.'),
    ('text-limits', r'header\[(?:13|14)\]' + RAM_BIT + COPY,
     'The two 25-bit text limits bound fetches and protect the executable from stores.'),
    ('tick-address', r'header\[15\]' + RAM_BIT + '(?:' + COPY + '|' + REPLICA + ')',
     'The aligned timer address qualifies polled loads and protects the timer word.'),
    # In b7c537f66 the 25 upper-limit input muxes, the timer muxes
    # and add_6~111 share the (47, 34) endpoint centroid.
    ('retimed-limits', r'header(?:(?:\[13\]\[(?:19|2[0-4])\]|\[14\]' + RAM_BIT +
     r'|\[15\]\[(?:1[7-9]|2[0-4])\])~RTMUX_' + MUX + r'|\[15\]' + RAM_BIT + RETIMED + r')',
     'Both executable limits and the timer address feed the retimed protection comparisons.'),
)
PROCESSOR_SPREAD = (
    ('gpr', r'gpr\[[0-7]\]' + WORD_BIT + r'(?:' + COPY + r'|' + REPLICA + r')',
     'The eight working registers feed operand selection, address calculation and speculation.'),
    # c84ca74d4 reported ECX, 639e15a27 reports ESP as well. Fitted
    # register queries show the same 125 MHz cells across all eight
    # registers. The suffix after RTM numbers copies, not register bits.
    ('retimed-gpr', r'gpr\[[0-7]\]' + WORD_BIT + RETIMED_INPUT,
     'Retimed register operands feed the index, base, stack pointer and repeat count.'),
    # f045bd53e placed i1636 beside ECX and result muxes. Their
    # endpoints are centred at (47, 35) with mean distance 15.
    ('integer-return', r'(?:i1636~|result\[0\]~' + SYNTH_COPY + r'_)' + MUX,
     'The integer result and register muxes distribute the value written back to the GPRs.'),
    ('write-port', r'(?:i157[01]~|(?:reg_mask\[31\]~0|reg_number\[2\]~[34])_)' + MUX,
     'The mask and destination index distribute partial GPR writes.'),
    ('execute', r'state\.(?:ISSUE|EXECUTE)' + COPY,
     'The ISSUE and EXECUTE strobes control dispatch and retirement.'),
    # In ca313f061, i6569~96xsyn has six differently numbered
    # retimed copies at the same physical mux. All six use cpu_clk.
    ('datapath', r'(?:(?:i\d+|add_\d+|left' + WORD_BIT + r')~\d+(?:xsyn(?:_\d+)?)?|'
     r'i\d+~xsyn(?:_\d+)?|reg_mask\[(?:7|15|31)\]~1)_' + PLACED + r'(?:IRTM(?:_\d+)?)?',
     'Retimed operand, high mask, adder and synthesized input muxes feed the execution units.'),
    ('decode-mux', r'(?:Decoder_\d+|Select_\d+)~\d+_' + PLACED,
     'Decoder and operand selection muxes feed the execution datapath.'),
    ('access-check', r'(?:checked' + WORD_BIT + r'|checked_size\[[01]\]|checking|checked_write)' + REPLICA,
     'Registered address, width and direction select RAM, BAR or timer.'),
    # f045bd53e places the checked address, over_end, header[13]
    # muxes and add_5 together, each reaching 6050 endpoints.
    ('retimed-access', r'(?:checked' + WORD_BIT + r'|checked_size\[[01]\]|checking)' + RETIMED,
     'Retimed copies of the address, width and check strobe select and protect the memory access.'),
    ('operand-probe', r'(?:(?:probed|expected_sp)' + WORD_BIT + r'(?:' + REPLICA + r'|' + RETIMED_INPUT +
     r')|changed\[[0-7]\]' + COPY + r'|previewed(?:~_Duplicate)?)',
     'Probe address, stack prediction and changed GPR flags validate a speculative L1 lookup.'),
    # d7da3dbf1 reports 5567 endpoints at mean distance 18. The preview inputs
    # at X72 Y35 select the address. The retire inputs at X58 Y35 and the
    # clear on changed[5] determine whether the probe remains valid.
    ('probe-input', r'(?:(?:preview_stack|predicted_sp' + WORD_BIT + r')~\d+_' + MUX +
     r'|fetch\|preview_address' + WORD_BIT + r'~\d+_' + PLACED + r')',
     'Stack operations select the predicted stack pointer in place of the ordinary preview address.'),
    # In eee753b33 the two synthesised preview muxes at (63, 37)
    # and (63, 38) share 6955 endpoints centred at (44, 35).
    ('probe-address', r'fetch\|preview_address\[0\]~\d+xsyn_' + PLACED,
     'The low-bit input muxes belong to the same speculative operand address.'),
    ('probe-retire', r'(?:changed\[[0-7]\]~(?:DUPLICATE)?SCLR_dff|(?:i5701~|retire~\d+xsyn_)' + MUX + r')',
     'Retirement and the synchronous clear on the GPR change flags qualify the next probe.'),
    ('probe-dependencies', r'(?:changed\[[0-7]\]' + RETIMED_MUX + r'|stable_index~' + SYNTH_COPY + r'_' + MUX + r')',
     'The change mask and index dependency check prevent a stale operand from satisfying a load.'),
    ('memory-state', r'state\.(?:(?:LOAD|WRITE)(?:~DUPLICATE)?|LOAD~RTM)',
     'The LOAD and WRITE control flops qualify memory completion.'),
    # In 49d53a97c the four service inputs at (58, 29) have the same
    # 6057 endpoints at mean distance 19. The IDLE and start pair at
    # (66, 30) have 5932 at mean distance 17. Both feed L1 admission.
    ('service-request', r'(?:(?:state\.SERVICE|cd\|state\.(?:FLAGS|COMPLETE))~(?:DUPLICATE_)?|cache_start~2_)' + MUX,
     'Service requests write completion status and saved flags through the data cache.'),
    ('cache-admission', r'(?:cache\|state\.IDLE~|cache_start~2xsyn(?:_\d+)?_)' + MUX,
     'The idle cache accepts a new processor request on start.'),
    # c84ca74d4 has the same 6535 endpoints and total distance
    # 101388 for the R4, R6 and input mux copies of reduce_or_11.
    # a8c647172 places over_end~2 alongside ~1 and ~5 and gives
    # bad_memory~16 the same 6967 endpoints centred at (46, 35).
    # In 6dac6a0e2 the fourth mux and checked[18], [20] and [25]
    # have 6087 endpoints and total distance 113383.
    ('memory-limit', r'(?:over_end~[1-5]_' + MUX + r'|reduce_or_11~(?:[0-9]|1[0-3])(?:xsyn(?:_\d+)?)?_' + PLACED + r')',
     'The last eight bytes of guest RAM and the high address bits qualify the checked access.'),
    # 0d45d4e3e reports 6846 endpoints centred at (46, 36) for
    # LessThan_1 and bad_memory. Both timer muxes below share 6863
    # endpoints at (45, 36) with the six retimed header[15] copies.
    ('protection', r'(?:LessThan_1~1|bad_memory~1[1267])_' + MUX,
     'Address range and overlap comparisons reject out-of-range loads and protected writes.'),
    ('timer-check', r'(?:reduce_nor_24~|Mux_379~0_)' + MUX,
     'The timer address comparison selects the polled load and protects the tick word from stores.'),
    ('status-select', r'read_status~(?:DUPLICATE_)?' + MUX,
     'The CPU status request selects the registered result following the write-back drain.'),
    ('return-data', r'(?:loaded' + WORD_BIT + r'(?:' + COPY + r'|' + REPLICA + r'|' + RETIMED_INPUT +
     r')|result\[0\]~16_C4' + LOCATION + r')',
     'The load and result registers return the fetched operand and integer result.'),
    ('address-mux', r'(?:(?:address|proposed)\[0\]~(?:\d+|(?:\d+)?xsyn(?:_\d+)?)|'
     r'reduce_nor_17~0(?:xsyn(?:_\d+)?)?|reduce_or_10~(?:2xsyn|[4-8]))_' + PLACED,
     'Address, base, displacement and reduction muxes distribute the proposed and issued access.'),
    ('dispatch', r'fetch\|(?:valid|insn\.(?:op\[[0-5]\]|src_mem|dst_mem|repeat_string))' + COPY,
     'The decoded opcode and memory and repeat flags control instruction dispatch.'),
    # The fitted 125 MHz register list for eee753b33 contains copies
    # of dst_mem, and two sets of copies of src_mem. The existing
    # dst_mem~DUPLICATE_Duplicate_2 singleton remains separate.
    ('memory-dispatch', r'fetch\|insn\.(?:dst_mem~RTM|(?:src|dst)_mem~_Duplicate(?:_\d+)?'
     r'|src_mem~DUPLICATE_Duplicate(?:_1\d|_2[01])?)',
     'Copies of the decoded memory operands select the read and write paths at issue.'),
    # In a5f018ea0 the two input muxes have identical load distributions
    # beside the synchronous clear on valid. Limit the generated name to
    # this cell in fetch, where clocked logic uses the CPU clock exclusively.
    ('fetch-redirect', r'fetch\|(?:valid~(?:DUPLICATE)?SCLR_dff|redirect~C4' + LOCATION +
     r'|(?:redirect~|i3947607~1_)' + MUX + r')',
     'A redirect clears the current instruction and selects the next instruction bank lookup.'),
    # f0f112dd6 placed the redirect, bank tag and opcode muxes at (58, 30),
    # (53, 36) and (54, 37). Their endpoints have mean distance 16.
    ('bank-redirect', r'fetch\|(?:redirect~xsyn_' + PLACED + r'|i(?:3456037|3456297)~1_' + MUX + r')',
     'A redirect restarts fetch at the jump target or the saved successor.'),
    # TimeQuest in c1704caee places this input between PC, valid
    # and predicted on one side and checking and SERVICE on the other.
    ('fetch-check', r'fetch\|i3456296~0xsyn_C4' + LOCATION,
     'The fitted fetch control mux feeds instruction checks and memory service.'),
    # In 61c1e18ed pop and i3456037~0 at (62, 37) have 8792
    # endpoints. The adjacent reload and hit pair has 8793.
    # 56f1cad2a places pop~0 alongside i3456037~0 at (59, 38).
    # Both drive 6761 loads and have total distance 112728.
    ('bank-lookup', r'fetch\|(?:pop~0(?:xsyn)?_' + PLACED + r'|(?:reload~|(?:hit~1(?:xsyn)?|i3456037~0)_)' + MUX + r')',
     'A reload, redirect or successful pop advances the bank lookup.'),
    # b7c537f66 places the tag mux, three hit terms and the two
    # index selection cells together at (51, 45), each with 6224 loads.
    # 56f1cad2a uses three terms for index[0] at (53, 40), each
    # with 6319 loads centred at (47, 34).
    ('bank-match', r'fetch\|(?:i(?:117|327|467)~|(?:i(?:108|318|458)~[01]|selected\.index\[0\]~[0-5])_)' + MUX,
     'The tag lookup identifies the matching instruction bank.'),
    ('bank-prediction', r'fetch\|(?:selected\.op\[0\]~(?:3|[0-9]xsyn(?:_\d+)?)|Mux_52~0)_' + MUX,
     'The selected opcode qualifies prediction of a direct branch, jump or call.'),
    # The packed field is 24 bits. expand_op can use the high half as a
    # signed displacement and the low half as a separate literal.
    ('bank-operand', r'fetch\|selected\.(?:data' + PACKED_BIT + r'|format\[[01]\])~' + SYNTH_COPY + r'_' + MUX,
     'The selected data and format determine how expand_op reconstructs the operand pair.'),
    # The enable is on the expanded 32-bit operand. Format 0 sign
    # extends bit 23 and format 3 restores all eight extension bits.
    ('bank-literal', r'fetch\|insn\.literal(?:' + WORD_BIT + r'~(?:DUPLICATE)?ENA_dff|'
     r'\[(?:[4-9]|1[01])\](?:' + COPY + r'|' + REPLICA + r'|~(?:DUPLICATE)?SCLR_dff))',
     'The immediate operand enables and low literal bits drive the decoded instruction.'),
    ('retimed-literal', r'fetch\|insn\.literal\[(?:[4-9]|1[01])\](?:' + RETIMED +
     r'(?:(?:ENA|SCLR)_dff)?|~RTMUX_' + PLACED + r')',
     'Retimed low literal bits, their enables, synchronous clears and input muxes distribute the immediate.'),
    ('retimed-dispatch', r'fetch\|(?:valid~RTM|insn\.op\[[0-5]\]' + RETIMED_CELL + r')',
     'Retimed copies of valid and the six-bit opcode feed issue control.'),
    # d0ce6f60d adds the index to the speculative address. Both register
    # numbers are three bits. expand_op also restores the full displacement.
    ('address-fields', r'fetch\|insn\.(?:(?:base|index)\[[0-2]\]|width\[[01]\]|use_base|use_index|disp' +
     WORD_BIT + r')(?:' + COPY + r'|' + RETIMED_INPUT + r'|~(?:DUPLICATE)?SCLR_dff)',
     'Base, index, displacement and width fields select and bound operand probes.'),
    ('bank-address', r'fetch\|(?:Mux_31|address\[0\])~' + SYNTH_COPY + r'_' + PLACED,
     'The next fetch address and its fitted mux feed the decoded instruction banks.'),
    ('pc-select', r'fetch\|pc\[31\]~0_' + PLACED,
     'The high PC bit participates in the instruction address check.'),
    ('preview', r'fetch\|(?:select\[[0-3]\]|preview\.(?:base\[[0-2]\]|repeat_string|use_base|use_index))~\d+_' + PLACED,
     'Instruction bank hit and decoded base and index controls select the speculative address.'),
    ('preview-source', r'fetch\|preview\.src_mem~0(?:xsyn(?:_\d+)?)?_' + MUX,
     'The preview source flag distinguishes a register push from a memory push.'),
    # Fit 639e15a27 distributes the tag across all four RAMs. The
    # numeric suffix identifies a mux copy, not a lane in compact_t.
    ('bank-tag', TAG_IMPL + r'(?:mux4\|rtl~\d+_|ram_block2a\d+~|address_reg_b\[0\]~(?:DUPLICATE_)?)' + PLACED,
     'Only the four inferred instruction tag memories supply these index and read muxes.'),
    ('cache-line', r'cache\|current' + LINE_BIT + COPY,
     'The folded set index and current line tag select the 32-byte cache entry.'),
    ('cache-line-retiming', r'cache\|(?:current' + LINE_BIT + r'|strobe\[(?:[0-9]|[1-3]\d)\]|offset\[[0-4]\])' + RETIMED_CELL,
     'Retimed copies of the line address, byte offset and split store mask control the two ways.'),
    ('cache-store', r'cache\|(?:strobe\[(?:16|20|3[2-9])\]' + COPY + r'|offset\[[0-4]\]' + COPY +
     r'|second' + COPY + r'|writing~0_' + PLACED + r')',
     'The byte strobes, offset and second line controls steer split writes and select the word.'),
    ('cache-bypass', r'cache\|(?:state\.LOOK' + COPY + r'|bypass_way\[[01]\]|(?:update~|peek~0_)' + PLACED + r')',
     'Lookup, peek and write controls qualify forwarding from the just-written way.'),
    ('cache-forward', r'cache\|(?:bypass|previewed)' + RETIMED,
     'The preview and bypass flags qualify a probe hit and forward the just-written cache entry.'),
    ('cache-state', r'cache\|(?:state\.IDLE~DUPLICATE|state~(?:9|10))_' + PLACED,
     'The L1 state machine admits probes and selects the refill and write-back paths.'),
    ('cache-data', r'cache\|(?:(?:Mux_\d+|i\d+|reduce_nor_3|shift_left_1|add_2)~\d+(?:xsyn)?|i\d+~xsyn)_' + PLACED,
     'Fitted L1 comparison, alignment, increment and data selection muxes distribute cache line access.'),
    # In c1704caee the five retimed copies have 8070 endpoints at
    # (49, 33). The input paths include the valid RAM and current line.
    ('cache-valid-input', r'cache\|i1703040~15_' + MUX + r'IRTM(?:_\d+)?',
     'Retiming the L1 mux input keeps the current line and valid lookup in the CPU domain.'),
    ('cache-comparison', r'cache\|reduce_nor_3~[78]xsyn_\d+_' + MUX,
     'Replicated inputs of the cache comparison share the address distribution.'),
    # In 36a47996d these two input cells at (66, 28), the proposed
    # address and the timer comparator each have 7523 endpoints
    # centred at (46, 34) with a total distance of 117653.
    ('cache-probe', r'cache\|i(?:1702318|1702320|1702324)~' + MUX,
     'These L1 muxes participate in the speculative operand lookup.'),
    ('stack-selection', r'fpu\|top\[[0-2]\]' + X87_FIELD,
     'The x87 TOP bits index the physical register map.'),
    # TimeQuest places DUPLICATE cells on all three name bits,
    # including names[0][0] in 49d53a97c and c84ca74d4.
    ('stack-map', r'fpu\|names\[[0-7]\]\[[0-2]\]' + X87_FIELD,
     'Eight three-bit entries map stack positions to physical x87 registers.'),
    # Only the 53 high significand bits have _Duplicate0 copies. The
    # low eleven bits are still compared by the full precision unit.
    ('x87-operands', r'fpu\|(?:left|right)\[(?:(?:6[4-9]|7[0-9])\]' + COPY +
     r'|(?:1[1-9]|[2-5][0-9]|6[0-3])\]~_Duplicate0(?:DUPLICATE)?(?:_' + PLACED + r')?)',
     'The two x87 operands feed the 53-bit lane, comparison and the full x87 unit.'),
    ('x87-low', r'fpu\|(?:left|right)\[(?:[0-9]|10)\]' + COPY,
     'The low significand bits feed full precision arithmetic, short lane eligibility and comparison.'),
    ('x87-retimed', r'fpu\|(?:left|right)(?:\[(?:[0-9]|10|6[4-9]|7[0-9])\]' + RETIMED_INPUT +
     r'|\[(?:1[1-9]|[2-5][0-9]|6[0-3])\]~_Duplicate0' + RETIMING +
     r'(?:(?:ENA|SCLR)_dff|_' + PLACED + r')?)',
     'The retimed significand and exponent inputs retain the precision split of the operands.'),
    # TOP, names and the two selection muxes in f045bd53e have
    # 6511 endpoints, centroid (43, 36) and total distance 103559.
    # b96abc8c0 places the other stack index inputs alongside names
    # and i3431 at (43, 44) and the numbered RTMUX copy at (40, 43).
    ('stack-index', r'fpu\|(?:i3431~2xsyn|i3462~2xsyn|i3465~5|i3468~0|i3471~xsyn|i3474~3xsyn|i3477~4)_' + MUX,
     'These stack index muxes select the physical register named by TOP and the instruction.'),
    ('stack-mux', r'fpu\|(?:short_head~0|Mux_[0128]~' + SYNTH_COPY + r')_' + PLACED,
     'Fitted x87 input muxes distribute stack and forwarded result selection.'),
    # In 61c1e18ed used, invalid and Mux_2 at (43, 34) share 7468
    # endpoints. The loaded operands and i2271 have 7469 at (43, 35).
    ('stack-occupied', r'fpu\|(?:used\[[0-7]\]' + X87_FIELD + r'|(?:invalid~5|i2271~1(?:xsyn)?)_' + PLACED + r')',
     'The eight x87 register occupancy bits qualify the operand and stack validity checks.'),
    # The operation[1] replica in 56f1cad2a and the mode bits share
    # the centroid (45, 35). ADD through DIV use only bits 0 and 1.
    # c6a75685b placed operation[0] at the input mux and operation[1]
    # at R6. The 7,242 loads of the latter centre on (44, 36).
    ('x87-issue', r'fpu\|(?:operation|precision_mode|round_mode)\[[01]\]' + X87_FIELD,
     'The input request carries the operation, precision and rounding modes to both arithmetic lanes.'),
    # In 0d45d4e3e pending, comparing and both reduce_or_52 inputs
    # have 6324 endpoints centred at (44, 36). The slow and divide
    # busy muxes remain internal to the respective arithmetic units.
    ('x87-dependencies', r'fpu\|(?:(?:pending\[[0-7]\]|comparing)' + REPLICA +
     r'|reduce_or_52~' + SYNTH_COPY + r'_' + PLACED + r')',
     'The eight pending slots and compare strobe interlock dependent instructions and FWAIT.'),
    ('x87-reservation', r'fpu\|(?:arithmetic\|slow_reserved(?:~DUPLICATE)?|arithmetic\|slow\|'
     r'(?:out_valid|busy)~(?:DUPLICATE_)?' + PLACED + r'|normal\|divider\|busy~' + MUX + r')',
     'Reservation, busy and result-valid muxes prevent overlap on a busy iterative lane.'),
    # In c84ca74d4 the i5~0 and reduce_or_13~1 pair shares all
    # 6423 endpoints at (44, 36) with the normal lane's i54~0 mux.
    # In 666e25c93 the narrow, reduction and i4/i5/i54 muxes have
    # 6513 endpoints centred at (44, 36). All 751 guest rows mapped
    # to the 8 ns clock in the TimeQuest register listing.
    # In 36a47996d the input reductions of both operands have
    # 7408 endpoints centred at (45, 35) with the same 8 ns clock.
    ('x87-eligibility', r'fpu\|(?:reduce_or_1[23]~(?:[0-3]|5xsyn(?:_\d+)?)|normal\|(?:'
     r'i[45]~(?:[0-3]|[45]xsyn(?:_\d+)?)|i5~4|narrow~[01]|i23~[01]))_' + PLACED,
     'Operand reductions and normal-lane selection muxes distribute short-lane eligibility.'),
    ('x87-control', r'fpu\|control\[(?:[89]|1[01])\]' + X87_FIELD,
     'Only bits 8 to 11 of the x87 control word select precision and rounding mode.'),
    # The first and source muxes and i2420 have identical endpoint
    # distributions at (27, 41). Both operation bits in f0f112dd6
    # have 6601 endpoints centred at (46, 37).
    # The suffix on normal|i54 numbers synthesized copies. The same
    # input appears at R4 and at the block mux in c6a75685b.
    ('x87-input', r'fpu\|(?:(?:(?:first\[10\]~105|reduce_or_1[45]~[01])_|i2420~)' + MUX +
     r'|normal\|i54~' + SYNTH_COPY + r'_' + PLACED + r')',
     'The first and indexed operands and their reductions select between the normal and full lanes.'),
    # In f045bd53e each first/source pair has the same endpoint count.
    # i2500 and i2582 have 6058 endpoints centred at (43, 37) with
    # mean distance 17, next to the exponent and operation inputs.
    # In b7c537f66 another 22 of these same two muxes have 5904
    # endpoints at (44, 36), including a retimed R4 input and xsyn copies.
    # fd0024098 places i2500~2 through ~13 at (36, 42), with 7,065
    # endpoints and distance 116975 each. The low significand bits feed
    # the full-width comparison even in 53-bit mode. Sign is separate.
    ('x87-selection', r'fpu\|(?:first\[' + X87_MAGNITUDE + r'\]~\d+xsyn(?:_\d+)?|'
     r'source\[0\]~' + SYNTH_COPY + r'|i(?:2500|2582)~' + X87_MAGNITUDE +
     r'(?:xsyn(?:_\d+)?)?)_' + PLACED,
     'The operand selection muxes feed the x87 arithmetic request and magnitude comparison.'),
    ('x87-forward', r'fpu\|rounding\|valid\[2\]~(?:DUPLICATE|(?:DUPLICATE)?_Duplicate_\d+|' + PLACED + r')',
     'Copies of the final rounded valid strobe qualify bypass and register write-back.'),
    ('x87-result', r'fpu\|(?:rounding\|res\.slot\[[0-2]\]|normal\|(?:slot\[[0-2]\]|active\[3\]))' + X87_FIELD,
     'The destination index and short-pipeline valid bit select result forwarding and write-back.'),
)
# ad650ee84. TimeQuest binds these cells individually to outclk2 at
# 8 ns. Keep one optional match per register, including the fitted pin
# for mux copies. Other placements still require an independent review.
PAIRED_PLACEMENT = (
    ('paired-condition', 'Committed flags, saved condition and prediction control wrong-path suppression.', (
        'processor|flags[0]',
        'processor|flags[4]~RTMUX_BLOCK_INPUT_MUX_PASSTHROUGH_X45_Y42_N0_I59_dff',
        'processor|flags[3]~RTMUXMERGE_BLOCK_INPUT_MUX_PASSTHROUGH_X45_Y42_N0_I63_dff',
        'processor|fetch|check_cc[1]~RTMUX_BLOCK_INPUT_MUX_PASSTHROUGH_X45_Y42_N0_I58_dff',
        'processor|flags[1]~RTMUX_BLOCK_INPUT_MUX_PASSTHROUGH_X45_Y42_N0_I56_dff',
        'processor|fetch|check_cc[2]~RTMUX_BLOCK_INPUT_MUX_PASSTHROUGH_X45_Y42_N0_I61_dff',
        'processor|fetch|check_cc[0]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X45_Y42_N0_I77_dff',
        'processor|flags[5]~DUPLICATE_Duplicate',
        'processor|fetch|expected',
        'processor|fetch|check_cc[3]',
        'processor|fetch|verifying',
        'processor|flags[3]~DUPLICATE',
        'processor|fetch|check_cc[2]~_Duplicate_1',
        'processor|fetch|check_cc[1]~_Duplicate_2',
    )),
    ('paired-slot', 'The retimed slot valid bit gates issue after branch verification.', (
        'processor|fetch|slot_valid~RTM_1_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y42_N0_I51_dff',
        'processor|fetch|slot_valid~RTM_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y42_N0_I49_dff',
        'processor|fetch|slot_valid~RTM_2_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y42_N0_I54_dff',
        'processor|fetch|slot_valid~RTM_3_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y42_N0_I52_dff',
        'processor|fetch|slot_valid~RTM_4_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y42_N0_I53_dff',
    )),
    ('checked-store', 'The memory guard prevents invalid cache access.', (
        'processor|bad_memory~3xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X72_Y31_N0_I56_dff',
    )),
    ('byte-enable', 'The cache aligns the store mask and selects the bytes for split writes.', (
        'processor|cache|shift_left_0~2_BLOCK_INPUT_MUX_PASSTHROUGH_X67_Y31_N0_I3_dff',
        'processor|cache|shift_left_0~2_BLOCK_INPUT_MUX_PASSTHROUGH_X61_Y31_N0_I3_dff',
        'processor|cache|shift_left_0~4_BLOCK_INPUT_MUX_PASSTHROUGH_X61_Y31_N0_I2_dff',
        'processor|cache|strobe[36]~SCLR_dff',
        'processor|cache|shift_left_0~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X62_Y31_N0_I23_dff',
    )),
    ('round-valid', 'Stage two qualifies the rounded x87 result.', (
        'processor|fpu|rounding|valid[2]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X40_Y40_N0_I71_dff',
        'processor|fpu|rounding|valid[2]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X44_Y41_N0_I73_dff',
    )),
    ('x87-input', 'This internal x87 input drives 8721 endpoints centred at (40, 36).', (
        'processor|fpu|i5~C4_X40_Y40_N0_I5_dff',
    )),
    ('arithmetic', 'These x87 and normal arithmetic input cells share the endpoint centre at (41, 37).', (
        'processor|fpu|reduce_or_13~4xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X38_Y45_N0_I18_dff',
        'processor|fpu|reduce_or_13~4xsyn_7_BLOCK_INPUT_MUX_PASSTHROUGH_X38_Y45_N0_I23_dff',
        'processor|fpu|reduce_or_16~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X32_Y45_N0_I45_dff',
        'processor|fpu|normal|i23~2_R6_X27_Y45_N0_I16_dff',
        'processor|fpu|normal|i23~2_BLOCK_INPUT_MUX_PASSTHROUGH_X26_Y45_N0_I51_dff',
    )),
    ('reduction', 'These internal reduction muxes each drive 8260 endpoints centred at (42, 36).', (
        'processor|reduce_or_12~4_BLOCK_INPUT_MUX_PASSTHROUGH_X70_Y33_N0_I49_dff',
        'processor|reduce_or_12~6_BLOCK_INPUT_MUX_PASSTHROUGH_X70_Y33_N0_I42_dff',
        'processor|reduce_or_12~11xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X70_Y33_N0_I34_dff',
    )),
    ('status-read', 'The CPU requests ordered BAR reads through the registered link.', (
        'processor|bar_read~R6_X67_Y35_N0_I18_dff',
    )),
    ('forward-type', 'The cache classifies the merged exponent and forwards its normal bit on a hit.', (
        'processor|cache|bypass_type[4]',
        'processor|cache|bypass_type[5]',
        'processor|cache|bypass_type[3]',
        'processor|cache|normal[0]~2xsyn_R6_X58_Y25_N0_I15_dff',
        'processor|cache|normal[0]~3xsyn_R4_X56_Y25_N0_I19_dff',
        'processor|cache|normal[0]~xsyn_R4_X56_Y25_N0_I15_dff',
        'processor|cache|normal[0]~4xsyn_R6_X55_Y25_N0_I15_dff',
        'processor|cache|normal[0]~5xsyn_C4_X55_Y21_N0_I32_dff',
    )),
    ('ack-copy', 'This copy distributes done after answer_sync[1]. Neither synchronizer stage qualifies.', (
        'link|done~DUPLICATE_R6_X66_Y29_N0_I12_dff',
    )),
    # 8a962aa70. Each additional cell has one clock, outclk2 at 8 ns.
    ('overlap-header', 'The initial ZF and SF and the guest timer address feed CPU state and memory checks.', (
        'header[15][3]~RTMUX_BLOCK_INPUT_MUX_PASSTHROUGH_X70_Y33_N0_I61_dff',
        'header[15][4]~RTMUX_BLOCK_INPUT_MUX_PASSTHROUGH_X70_Y33_N0_I63_dff',
        'header[15][2]~RTMUX_BLOCK_INPUT_MUX_PASSTHROUGH_X70_Y33_N0_I59_dff',
        'header[15][5]~RTMUX_BLOCK_INPUT_MUX_PASSTHROUGH_X70_Y33_N0_I72_dff',
        'header[15][6]~RTMUX_BLOCK_INPUT_MUX_PASSTHROUGH_X70_Y33_N0_I74_dff',
        'header[15][7]~RTMUX_BLOCK_INPUT_MUX_PASSTHROUGH_X70_Y33_N0_I5_dff',
        'header[15][0]~RTMUX_BLOCK_INPUT_MUX_PASSTHROUGH_X72_Y33_N0_I46_dff',
        'header[15][1]~RTMUX_BLOCK_INPUT_MUX_PASSTHROUGH_X72_Y33_N0_I45_dff',
        'header[2][6]~BLOCK_INPUT_MUX_PASSTHROUGH_X41_Y32_N0_I35_dff',
        'header[2][7]~BLOCK_INPUT_MUX_PASSTHROUGH_X47_Y32_N0_I39_dff',
    )),
    ('overlap-flags', 'Committed flags, saved branch conditions and predictions control issue and recovery.', (
        'processor|flags[0]~DUPLICATE',
        'processor|flags[3]~DUPLICATEENA_dff',
        'processor|flags[4]~DUPLICATEENA_dff',
        'processor|fetch|pair_taken~BLOCK_INPUT_MUX_PASSTHROUGH_X54_Y32_N0_I68_dff',
        'processor|fetch|pair_cc[0]~BLOCK_INPUT_MUX_PASSTHROUGH_X54_Y32_N0_I60_dff',
        'processor|fetch|pair_cc[3]~BLOCK_INPUT_MUX_PASSTHROUGH_X54_Y32_N0_I52_dff',
        'processor|fetch|pair_cc[1]~BLOCK_INPUT_MUX_PASSTHROUGH_X47_Y32_N0_I20_dff',
        'processor|fetch|check_cc[3]~ENA_dff',
        'processor|fetch|check_cc[0]~ENA_dff',
        'processor|fetch|expected~ENA_dff',
        'processor|fetch|check_cc[1]~ENA_dff',
        'processor|fetch|check_cc[2]',
        'processor|flags[1]~DUPLICATE',
        'processor|flags[5]~DUPLICATE',
    )),
    ('overlap-fetch', 'These fetch cells serve issue, instruction selection and the speculative address lookup.', (
        'processor|fetch|i3444395~0_BLOCK_INPUT_MUX_PASSTHROUGH_X54_Y32_N0_I32_dff',
        'processor|fetch|slot_valid',
        'processor|fetch|preview.width[0]~2_BLOCK_INPUT_MUX_PASSTHROUGH_X62_Y30_N0_I71_dff',
        'processor|fetch|insn.base[2]~_Duplicate_10',
        'processor|fetch|Mux_32~13_BLOCK_INPUT_MUX_PASSTHROUGH_X51_Y45_N0_I34_dff',
        'processor|fetch|Mux_32~15_BLOCK_INPUT_MUX_PASSTHROUGH_X51_Y45_N0_I32_dff',
        'processor|fetch|Mux_32~17_BLOCK_INPUT_MUX_PASSTHROUGH_X51_Y45_N0_I35_dff',
        'processor|fetch|Mux_32~19_BLOCK_INPUT_MUX_PASSTHROUGH_X51_Y45_N0_I39_dff',
        'processor|fetch|pop~1xsyn_3_BLOCK_INPUT_MUX_PASSTHROUGH_X67_Y32_N0_I71_dff',
    )),
    ('overlap-data', 'These register copies serve the cache byte lanes and address stability check.', (
        'processor|cache|strobe[34]~SCLR_dff',
        'processor|cache|shift_left_0~4_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y30_N0_I77_dff',
        'processor|stable_index~7xsyn_C4_X51_Y40_N0_I25_dff',
    )),
    ('overlap-integer', 'Retimed integer additions and reduction logic stay inside the processor.', (
        'processor|reduce_nor_6~BLOCK_INPUT_MUX_PASSTHROUGH_X41_Y32_N0_I36_dff',
        'processor|add_6~46hyper_reg',
        'processor|add_7~116hyper_reg',
    )),
    ('overlap-float', 'The x87 operand and normalization logic runs in the processor domain.', (
        'processor|fpu|i2583~50_BLOCK_INPUT_MUX_PASSTHROUGH_X36_Y45_N0_I60_dff',
        'processor|fpu|i2583~71_BLOCK_INPUT_MUX_PASSTHROUGH_X36_Y45_N0_I58_dff',
        'processor|fpu|i2583~53xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X36_Y45_N0_I61_dff',
        'processor|fpu|i2583~51xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X36_Y45_N0_I59_dff',
        'processor|fpu|i2583~54xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X36_Y45_N0_I56_dff',
        'processor|fpu|i2583~52xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X36_Y45_N0_I63_dff',
        'processor|fpu|normal|i23~2_R6_X33_Y45_N0_I14_dff',
        'processor|fpu|normal|i23~2_R4_X29_Y45_N0_I17_dff',
    )),
    # 2822d8552. Only the exact TMC-20602 placements on outclk2 at 8 ns.
    ('hit-forward-header', 'Initial flags and the timer address feed the CPU state and memory checks.', (
        'header[2][7]~BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y31_N0_I5_dff',
        'header[2][6]~BLOCK_INPUT_MUX_PASSTHROUGH_X51_Y27_N0_I4_dff',
        'header[2][2]~BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y31_N0_I77_dff',
        'header[15][1]~RTMUX_BLOCK_INPUT_MUX_PASSTHROUGH_X73_Y31_N0_I11_dff',
        'header[15][0]~RTMUX_BLOCK_INPUT_MUX_PASSTHROUGH_X73_Y31_N0_I13_dff',
    )),
    ('hit-forward-link', 'The fitted wire cell distributes the second launch synchronizer stage to CPU logic.', (
        'link|active_sync[1]~_wirecell_R6_X52_Y31_N0_I12_dff',
    )),
    ('hit-forward-fetch', 'Prediction, recovery and issue use these fetch and operand selection cells.', (
        'processor|fetch|i3444784~0_C4_X59_Y31_N0_I11_dff',
        'processor|fetch|pair_taken~BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y31_N0_I44_dff',
        'processor|fetch|pair_cc[0]~BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y31_N0_I60_dff',
        'processor|fetch|pair_cc[3]~BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y31_N0_I12_dff',
        'processor|fetch|pair_cc[2]~BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y31_N0_I20_dff',
        'processor|fetch|pair_cc[1]~BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y31_N0_I28_dff',
        'processor|fetch|pop~0xsyn_2_C4_X57_Y33_N0_I17_dff',
        'processor|fetch|reload~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y31_N0_I4_dff',
        'processor|fetch|slot_valid~BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y31_N0_I5_dff',
        'processor|fetch|redirect~3_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y31_N0_I2_dff',
        'processor|fetch|selected.op[0]~1_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y32_N0_I53_dff',
        'processor|fetch|selected.op[0]~9_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y32_N0_I55_dff',
        'processor|fetch|selected.op[0]~11_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y32_N0_I50_dff',
        'processor|fetch|Mux_53~0_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y32_N0_I48_dff',
        'processor|fetch|preview.width[0]~3_BLOCK_INPUT_MUX_PASSTHROUGH_X70_Y28_N0_I36_dff',
        'processor|fetch|Mux_32~33_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y46_N0_I8_dff',
        'processor|fetch|i948~0_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y46_N0_I10_dff',
        'processor|fetch|i947~0_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y46_N0_I50_dff',
        'processor|fetch|Mux_32~51_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y46_N0_I55_dff',
        'processor|fetch|i946~0_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y46_N0_I26_dff',
        'processor|fetch|Mux_32~53_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y46_N0_I24_dff',
        'processor|fetch|i945~0_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y46_N0_I79_dff',
        'processor|fetch|Mux_32~55_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y46_N0_I75_dff',
        'processor|fetch|Mux_32~43_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y46_N0_I23_dff',
        'processor|fetch|i963~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y46_N0_I16_dff',
        'processor|fetch|Mux_32~45_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y46_N0_I50_dff',
        'processor|fetch|i962~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y46_N0_I48_dff',
        'processor|fetch|Mux_32~47_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y46_N0_I19_dff',
        'processor|fetch|i961~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y46_N0_I22_dff',
        'processor|fetch|Mux_32~49_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y46_N0_I54_dff',
        'processor|fetch|i960~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y46_N0_I51_dff',
        'processor|fetch|Mux_32~31_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y46_N0_I11_dff',
        'processor|fetch|i958~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y46_N0_I9_dff',
        'processor|fetch|Mux_32~39_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y46_N0_I58_dff',
        'processor|fetch|i958~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y46_N0_I59_dff',
        'processor|fetch|Mux_32~37_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y46_N0_I75_dff',
        'processor|fetch|i958~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y46_N0_I74_dff',
        'processor|fetch|Mux_32~35_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y45_N0_I3_dff',
        'processor|fetch|i958~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y45_N0_I2_dff',
        'processor|fetch|Mux_32~18_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y46_N0_I54_dff',
        'processor|fetch|i958~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y46_N0_I51_dff',
        'processor|fetch|Mux_32~16_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y46_N0_I27_dff',
        'processor|fetch|i958~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X57_Y46_N0_I30_dff',
        'processor|fetch|Mux_32~12_BLOCK_INPUT_MUX_PASSTHROUGH_X54_Y46_N0_I19_dff',
        'processor|fetch|Mux_32~21_BLOCK_INPUT_MUX_PASSTHROUGH_X54_Y46_N0_I23_dff',
        'processor|fetch|Mux_32~10xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X54_Y46_N0_I18_dff',
    )),
    ('hit-forward-mask', 'Byte and word masks preserve unaffected register lanes at writeback.', (
        'processor|reg_mask[15]~0_BLOCK_INPUT_MUX_PASSTHROUGH_X51_Y36_N0_I44_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X51_Y37_N0_I45_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y37_N0_I61_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X48_Y34_N0_I66_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X47_Y33_N0_I69_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X49_Y34_N0_I72_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X54_Y33_N0_I72_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X48_Y33_N0_I40_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X51_Y31_N0_I36_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X51_Y28_N0_I34_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X49_Y29_N0_I68_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X54_Y31_N0_I32_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X51_Y28_N0_I47_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y29_N0_I36_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X50_Y30_N0_I75_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X51_Y28_N0_I53_dff',
        'processor|reg_mask[15]~0_BLOCK_INPUT_MUX_PASSTHROUGH_X50_Y35_N0_I15_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X50_Y34_N0_I44_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X50_Y35_N0_I48_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X48_Y30_N0_I61_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X54_Y33_N0_I16_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X50_Y31_N0_I39_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y30_N0_I60_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y30_N0_I68_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X47_Y30_N0_I52_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y31_N0_I71_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y31_N0_I61_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X54_Y30_N0_I76_dff',
    )),
    ('hit-forward-cache', 'The cache lane shifters and status control serve the checked memory path.', (
        'processor|read_status~R6_X70_Y31_N0_I1_dff',
        'processor|cache|shift_left_0~3_BLOCK_INPUT_MUX_PASSTHROUGH_X69_Y29_N0_I0_dff',
        'processor|cache|shift_left_0~3_BLOCK_INPUT_MUX_PASSTHROUGH_X69_Y28_N0_I30_dff',
        'processor|cache|shift_left_0~4_BLOCK_INPUT_MUX_PASSTHROUGH_X69_Y28_N0_I29_dff',
    )),
    ('hit-forward-arithmetic', 'CPU arithmetic, operand selection and flag updates feed integer retirement.', (
        'processor|flags[0]~RTM_11',
        'processor|hit_alu|add_0~166_BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y30_N0_I71_dff',
        'processor|logical_hit~BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y30_N0_I66_dff',
        'processor|Select_154~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y30_N0_I26_dff',
        'processor|flags[5]~RTM_Duplicate',
        'processor|set_flags~0_BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y30_N0_I28_dff',
        'processor|flags[0]~RTM',
        'processor|flags[0]~RTM_12_Duplicate',
        'processor|hit_alu|Mux_32~31_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y31_N0_I42_dff',
        'processor|hit_alu|reduce_xnor_0~0_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y31_N0_I33_dff',
        'processor|hit_alu|reduce_xnor_0~1_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y31_N0_I38_dff',
        'processor|alu|reduce_xnor_0~1_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y31_N0_I34_dff',
        'processor|sum_flags[1]~xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y31_N0_I79_dff',
        'processor|flags[4]~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y31_N0_I46_dff',
        'processor|flags[5]~RTM_1',
        'processor|commit_add~BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y30_N0_I41_dff',
        'processor|flags[5]~RTM_Duplicate_34',
        'processor|flags[3]~BLOCK_INPUT_MUX_PASSTHROUGH_X51_Y27_N0_I21_dff',
        'processor|flags[3]~ENA_dff',
        'processor|flags[1]~BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y31_N0_I39_dff',
        'processor|flags[1]~ENA_dff',
        'processor|set_flags~0_BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y30_N0_I43_dff',
        'processor|keep_load~0_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y31_N0_I68_dff',
        'processor|forwarded[0]~7_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y31_N0_I67_dff',
        'processor|hit_alu|Mux_32~3_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y31_N0_I64_dff',
        'processor|add_7~111hyper_reg',
    )),
    # 71921ce81. Only the exact TMC-20602 placements on outclk2 at 8 ns.
    ('sync-flags', 'The integer flags feed condition checks in the issue logic.', (
        'processor|flags[0]~RTM_13',
        'processor|flags[5]~RTM_Duplicate_77',
        'processor|flags[1]',
        'processor|flags[5]~RTM_2',
        'processor|flags[3]',
        'processor|flags[4]~DUPLICATE',
    )),
    ('sync-fetch', 'These fetch cells select instructions and operands and steer redirects.', (
        'processor|fetch|pop~0xsyn_2_C4_X66_Y38_N0_I5_dff',
        'processor|fetch|pair_cc[3]~BLOCK_INPUT_MUX_PASSTHROUGH_X74_Y38_N0_I76_dff',
        'processor|fetch|check_cc[0]',
        'processor|fetch|check_cc[1]',
        'processor|fetch|reload~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X68_Y38_N0_I37_dff',
        'processor|fetch|slot_valid~DUPLICATESCLR_dff',
        'processor|fetch|slot_valid~BLOCK_INPUT_MUX_PASSTHROUGH_X68_Y38_N0_I36_dff',
        'processor|fetch|redirect~3_BLOCK_INPUT_MUX_PASSTHROUGH_X68_Y38_N0_I34_dff',
        'processor|fetch|pc[31]~0xsyn_R6_X67_Y39_N0_I11_dff',
        'processor|fetch|selected.op[0]~1_BLOCK_INPUT_MUX_PASSTHROUGH_X74_Y40_N0_I3_dff',
        'processor|fetch|selected.op[0]~9_BLOCK_INPUT_MUX_PASSTHROUGH_X74_Y40_N0_I2_dff',
        'processor|fetch|selected.op[0]~11_BLOCK_INPUT_MUX_PASSTHROUGH_X74_Y40_N0_I5_dff',
        'processor|fetch|Mux_53~0_BLOCK_INPUT_MUX_PASSTHROUGH_X74_Y40_N0_I4_dff',
        'processor|fetch|selected.index[0]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X68_Y37_N0_I53_dff',
        'processor|fetch|selected.index[0]~3xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X68_Y37_N0_I48_dff',
        'processor|fetch|selected.index[0]~5xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X68_Y37_N0_I55_dff',
        'processor|fetch|Mux_32~51_BLOCK_INPUT_MUX_PASSTHROUGH_X59_Y39_N0_I66_dff',
        'processor|fetch|i958~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X59_Y39_N0_I71_dff',
        'processor|fetch|pop~0xsyn_2_C4_X66_Y42_N0_I4_dff',
        'processor|fetch|Mux_32~0_BLOCK_INPUT_MUX_PASSTHROUGH_X61_Y37_N0_I56_dff',
        'processor|fetch|i958~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X61_Y37_N0_I63_dff',
    )),
    ('sync-mask', 'The writeback mask selects register lanes for partial writes.', (
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X72_Y31_N0_I59_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X71_Y32_N0_I74_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X72_Y27_N0_I64_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X73_Y29_N0_I74_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X70_Y27_N0_I79_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X71_Y27_N0_I36_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X74_Y31_N0_I75_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X74_Y31_N0_I47_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X70_Y32_N0_I5_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X76_Y29_N0_I5_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X76_Y28_N0_I51_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X71_Y28_N0_I62_dff',
        'processor|reg_mask[31]~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X73_Y28_N0_I28_dff',
    )),
    ('sync-cache', 'These cache shifts and strobes align writes to the selected lanes.', (
        'processor|cache|shift_left_0~0xsyn_C4_X81_Y39_N0_I33_dff',
        'processor|cache|shift_left_0~4_BLOCK_INPUT_MUX_PASSTHROUGH_X81_Y39_N0_I49_dff',
        'processor|cache|strobe[38]~DUPLICATESCLR_dff',
        'processor|cache|strobe[35]~DUPLICATESCLR_dff',
        'processor|cache|shift_left_0~7_BLOCK_INPUT_MUX_PASSTHROUGH_X81_Y39_N0_I61_dff',
        'processor|cache|strobe[32]~SCLR_dff',
        'processor|cache|shift_left_0~0_BLOCK_INPUT_MUX_PASSTHROUGH_X81_Y35_N0_I25_dff',
    )),
    ('sync-fpu', 'The x87 unit checks operands and reports invalid operations.', (
        'processor|fpu|reduce_or_12~5_BLOCK_INPUT_MUX_PASSTHROUGH_X40_Y38_N0_I33_dff',
        'processor|fpu|invalid~1xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X59_Y31_N0_I45_dff',
    )),
    ('sync-control', 'These two reduction cells are local to the integer processor.', (
        'processor|reduce_or_12~4_BLOCK_INPUT_MUX_PASSTHROUGH_X81_Y42_N0_I2_dff',
        'processor|reduce_or_12~6_BLOCK_INPUT_MUX_PASSTHROUGH_X84_Y42_N0_I63_dff',
    )),
    # bf9d1e4d6. Exact TMC-20602 cells verified on outclk2 at 8 ns.
    ('operand-flags', 'The checkpoint supplies the initial zero flag and the CPU updates the flags at retirement.', (
        'processor|flags[0]~RTM_1',
        'processor|flags[0]~RTM_5_Duplicate_37',
        'processor|flags[0]~RTM_2',
        'processor|flags[0]~RTM_4',
        'processor|flags[0]~RTM_3_Duplicate_36',
        'header[2][6]~BLOCK_INPUT_MUX_PASSTHROUGH_X50_Y27_N0_I0_dff',
        'processor|hit_alu|reduce_nor_48~21xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X50_Y27_N0_I7_dff',
        'processor|flags[5]',
        'processor|flags[4]',
    )),
    ('operand-fetch', 'The fetch unit selects operands and checks branch conditions and redirects.', (
        'processor|fetch|i3444784~0_BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y33_N0_I58_dff',
        'processor|fetch|pair_taken~BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y33_N0_I4_dff',
        'processor|fetch|pair_cc[0]~BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y33_N0_I44_dff',
        'processor|fetch|pair_cc[3]~BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y33_N0_I5_dff',
        'processor|fetch|check_cc[1]~DUPLICATE',
        'processor|fetch|reload~DUPLICATE_BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y34_N0_I37_dff',
        'processor|fetch|slot_valid~BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y34_N0_I36_dff',
        'processor|fetch|pop~0xsyn_2_BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y34_N0_I38_dff',
        'processor|fetch|pop~0xsyn_3_BLOCK_INPUT_MUX_PASSTHROUGH_X55_Y34_N0_I35_dff',
        'processor|fetch|redirect~xsyn_8_C4_X58_Y38_N0_I13_dff',
        'processor|fetch|selected.op[0]~1_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y33_N0_I2_dff',
        'processor|fetch|selected.op[0]~9_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y33_N0_I4_dff',
        'processor|fetch|selected.op[0]~11_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y33_N0_I3_dff',
        'processor|fetch|Mux_53~0_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y33_N0_I5_dff',
        'processor|fetch|Mux_32~26_BLOCK_INPUT_MUX_PASSTHROUGH_X50_Y45_N0_I24_dff',
        'processor|fetch|Mux_32~45_BLOCK_INPUT_MUX_PASSTHROUGH_X50_Y45_N0_I26_dff',
        'processor|fetch|Mux_32~24xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X50_Y45_N0_I31_dff',
        'processor|fetch|Mux_32~0_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y47_N0_I21_dff',
        'processor|fetch|i958~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y47_N0_I23_dff',
        'processor|fetch|Mux_32~0_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y47_N0_I20_dff',
        'processor|fetch|i958~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X52_Y47_N0_I23_dff',
        'processor|fetch|Mux_32~0_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y47_N0_I71_dff',
        'processor|fetch|i958~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y47_N0_I64_dff',
        'processor|fetch|pop~0xsyn_3_BLOCK_INPUT_MUX_PASSTHROUGH_X63_Y33_N0_I36_dff',
    )),
    ('operand-result', 'The CPU shifts byte results into the selected register lane.', (
        'processor|shifted_result[0]~0_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y29_N0_I58_dff',
        'processor|shifted_result[0]~0xsyn_3_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y29_N0_I63_dff',
        'processor|shifted_result[0]~0_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y29_N0_I35_dff',
        'processor|shifted_result[0]~0xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y29_N0_I32_dff',
        'processor|shifted_result[0]~0xsyn_5_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y29_N0_I34_dff',
    )),
    ('operand-cache', 'The processor checks protected addresses and the cache aligns byte stores.', (
        'processor|bad_memory~9_BLOCK_INPUT_MUX_PASSTHROUGH_X73_Y37_N0_I75_dff',
        'processor|cache|strobe[35]~SCLR_dff',
        'processor|cache|shift_left_0~4xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X61_Y30_N0_I18_dff',
        'processor|cache|shift_left_0~6_BLOCK_INPUT_MUX_PASSTHROUGH_X61_Y30_N0_I48_dff',
    )),
    ('operand-fpu', 'The x87 unit handles normal operands and floating-point exceptions.', (
        'processor|fpu|i2421~BLOCK_INPUT_MUX_PASSTHROUGH_X25_Y28_N0_I47_dff',
        'processor|fpu|normal|i4~2xsyn_8_BLOCK_INPUT_MUX_PASSTHROUGH_X36_Y43_N0_I71_dff',
    )),
    ('operand-control', 'These reduction cells are local to the integer processor.', (
        'processor|reduce_nor_31~1_BLOCK_INPUT_MUX_PASSTHROUGH_X49_Y37_N0_I45_dff',
        'processor|reduce_nor_6~BLOCK_INPUT_MUX_PASSTHROUGH_X50_Y27_N0_I5_dff',
        'processor|reduce_or_12~0_BLOCK_INPUT_MUX_PASSTHROUGH_X71_Y33_N0_I43_dff',
        'processor|reduce_or_12~2_BLOCK_INPUT_MUX_PASSTHROUGH_X71_Y33_N0_I59_dff',
        'processor|reduce_or_12~4_BLOCK_INPUT_MUX_PASSTHROUGH_X71_Y33_N0_I21_dff',
        'processor|reduce_or_12~6_BLOCK_INPUT_MUX_PASSTHROUGH_X71_Y33_N0_I68_dff',
        'processor|reduce_or_12~11xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X71_Y33_N0_I32_dff',
        'processor|reduce_or_12~11xsyn_14_BLOCK_INPUT_MUX_PASSTHROUGH_X71_Y33_N0_I39_dff',
        'processor|reduce_or_11~xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X71_Y33_N0_I72_dff',
    )),
)
BASES = (
    *({'rule': 'TMC-20602', 'name': f'guest-{group}-{i}', 'count': 1, 'minimum': 0, 'sdc': (),
       'qualifier': reason + ' This register remains timed on cpu_clk.',
       'match': {0: GUEST + re.escape(node)}}
      for group, reason, registers in PAIRED_PLACEMENT for i, node in enumerate(registers)),
    *(advisory('TMC-20602', 'guest-' + name, 0, prefix + pattern,
               reason + ' The register and its consumers stay timed on cpu_clk.')
      for prefix, groups in ((GUEST, HOST_SPREAD), (PROCESSOR, PROCESSOR_SPREAD))
      for name, pattern, reason in groups),
    dict(advisory('TMC-20602', 'guest-run-fanout', 0,
                  GUEST + re.escape('link|active_sync[1]~') + MUX,
                  'Fitted input muxes distribute the final run stage to synchronous reset loads. '
                  'Only the final stage fanout is covered. Its launch and return chains retain '
                  'the separate SDC checks and the source register keeps its exact count.'),
         sdc=RUN_SDC),
    *({'rule': 'TMC-20602', 'name': 'guest-' + name, 'count': 1, 'minimum': 0, 'sdc': (),
       'qualifier': reason + ' The register and its consumers stay timed on cpu_clk.',
       'match': {0: GUEST + re.escape(node)}}
      for name, node, reason in (
          ('acknowledged', 'link|done', 'The cache acknowledgement follows the second answer synchronizer.'),
          ('acknowledged-copy', 'link|done~DUPLICATE',
           'The CPU-clocked copy distributes the acknowledgement after the second answer synchronizer.'),
          ('writeback', 'processor|cache|store',
           'The pending write-back selects the victim address and orders BAR traffic. '
           'The link registers the payload before crossing to the machine clock.'),
          ('divide-busy', 'processor|fpu|normal|divider|busy',
           'The normal precision divider holds busy through acceptance of its quotient.'),
          ('writeback-copy', 'processor|cache|store~DUPLICATE',
           'The fitted store copy distributes the write-back decision before the registered memory link.'),
          ('divide-busy-copy', 'processor|fpu|normal|divider|busy~DUPLICATE',
           'The duplicate of the normal precision divider busy bit prevents a new request.'),
          # In 87158f7c2 the Hyper-Register and the input mux for add_6~16
          # each have 6333 endpoints centred at (52, 36) with mean distance 21.
          ('adder-copy', 'processor|add_6~16hyper_reg',
           'This retimed copy of the processor adder feeds the same datapath as the fitted input mux.'),
          ('range-adder', 'processor|add_6~111hyper_reg',
           'This retimed adder feeds the upper address limit check.'),
          ('limit-adder', 'processor|add_5~1hyper_reg',
           'This retimed adder feeds the address range check.'),
          ('limit-adder-copy', 'processor|add_5~46hyper_reg',
           'Another registered segment of the same CPU range adder.'),
          ('bar-request', 'processor|read_status', 'The CPU holds the status request across a pending write-back and until acknowledgement.'),
          ('bar-status', 'processor|read_status~DUPLICATE', 'The status request selects the CPU result of the link.'),
          ('cache-byte-24', 'processor|cache|strobe[24]~DUPLICATEENA_dff',
           'This copy enables byte 24 on the first 32-byte line of a cache write.'),
          ('store-dispatch', 'processor|fetch|insn.dst_mem~DUPLICATE_Duplicate_2',
           'The decoded destination flag steers memory operations.'),
          ('rounded-valid', 'processor|fpu|rounding|valid[2]', 'Stage two marks the final x87 rounding result.'),
          ('request-valid', 'processor|fpu|req_valid', 'The arithmetic request is held until its selected lane is ready.'),
          ('request-valid-copy', 'processor|fpu|req_valid~DUPLICATE',
           'The duplicated x87 request qualifies the same arithmetic issue.'),
      )),
    *({'rule': 'TMC-20602', 'name': 'guest-slow-' + name, 'count': 1, 'minimum': 0, 'sdc': (),
       'qualifier': ('The x87 iterative unit holds its result until consumed and prevents '
                     'a new operation while busy. Both handshakes remain timed on cpu_clk.'),
       'match': {0: GUEST + re.escape('processor|fpu|arithmetic|slow|' + node)}}
      for name, node in (('result', 'out_valid'), ('result-copy', 'out_valid~DUPLICATE'),
                         ('busy', 'busy~DUPLICATE'), ('active', 'busy'))),
    # In 275690f1d the device mux, checked_size, checked_write and the
    # high address bits share 7047 endpoints at (55, 36) with mean distance 21.
    {'rule': 'TMC-20602', 'name': 'guest-device-select', 'count': 1, 'minimum': 0, 'sdc': (),
     'qualifier': ('The device select checks the high address byte of a load or store '
                   'and cancels the RAM lookup for BAR accesses. It stays timed on cpu_clk.'),
     'match': {0: PROCESSOR + r'device~0_' + MUX}},
    # b78843490 binds the three retimed x87 controls below to outclk2
    # at 8 ns. The reduction has the same 6800 endpoints and centroid
    # as the two operands. The pending bits each reach 6312 endpoints.
    *({'rule': 'TMC-20602', 'name': 'guest-x87-' + name, 'count': 1, 'minimum': 0, 'sdc': (),
       'qualifier': reason + ' This retimed register remains timed on cpu_clk.',
       'match': {0: PROCESSOR + re.escape('fpu|' + node)}}
      for name, node, reason in (
          ('operand-reduction', 'reduce_or_13~4xsyn_7_BLOCK_INPUT_MUX_PASSTHROUGH_X37_Y40_N0_I71_dff',
           'The operand reduction distributes short-lane eligibility.'),
          ('pending-zero', 'pending[0]~RTM', 'Slot zero interlocks dependent instructions and FWAIT.'),
          ('pending-four', 'pending[4]~RTM', 'Slot four interlocks dependent instructions and FWAIT.'))),
    # In 984dd9de3 guest-clocks.tsv binds these 36 additional placement
    # rows individually to outclk2 at 8 ns. The header copies are bit 0
    # of the two text bounds, with 6609 or 5923 endpoints per copy.
    # Limit opaque fitted cells to the observed mux and its exact pin.
    *({'rule': 'TMC-20602', 'name': 'guest-' + name, 'count': 1, 'minimum': 0, 'sdc': (),
       'qualifier': reason + ' This register remains timed on cpu_clk.',
       'match': {0: GUEST + re.escape(node)}}
      for name, node, reason in (
          *(('text-low-bit-' + suffix, 'header[13][0]~' + suffix,
             'The lower executable bound protects code bytes from stores.')
            for suffix in ('RTM', *(f'RTM_{i}' for i in
                          (26, 27, 34, 36, 38, 39, 40, 42, 44, 45, 46, 47, 48, 49, 50)),
                          *(f'RTM_{i}_Duplicate' for i in (29, 30, 31, 32, 33, 41, 43)),
                          'RTM_28_Duplicate_237', 'RTM_35_Duplicate_238', 'RTM_37_Duplicate_239')),
          ('text-high-bit', 'header[14][0]~RTM_55', 'The upper executable bound limits fetch and store checks.'),
          ('checked-memory', 'processor|bad_memory~0_BLOCK_INPUT_MUX_PASSTHROUGH_X58_Y34_N0_I0_dff',
           'The memory protection check cancels invalid cache operations.'),
          ('store-mux', 'processor|cache|store~BLOCK_INPUT_MUX_PASSTHROUGH_X68_Y34_N0_I7_dff',
           'Pending write-back orders cache refills and BAR traffic.'),
          ('source-memory', 'processor|fetch|insn.src_mem~RTM', 'The source memory flag selects operand reads.'),
          ('index-copy', 'processor|fetch|insn.index[0]~_Duplicate_9', 'The decoded index selects a GPR.'),
          ('reduction-i2', 'processor|reduce_nor_20~0_BLOCK_INPUT_MUX_PASSTHROUGH_X51_Y37_N0_I2_dff',
           'Internal processor reduction with 6839 endpoints centred at (45, 35).'),
          ('reduction-i9', 'processor|reduce_nor_20~0_BLOCK_INPUT_MUX_PASSTHROUGH_X53_Y33_N0_I9_dff',
           'Internal processor reduction with 6711 endpoints centred at (45, 35).'),
          ('x87-reduction-i42', 'processor|fpu|reduce_or_15~2_BLOCK_INPUT_MUX_PASSTHROUGH_X30_Y34_N0_I42_dff',
           'Internal x87 reduction with 6522 endpoints centred at (44, 37).'),
          *(('x87-i3431-' + pin, 'processor|fpu|i3431~xsyn_BLOCK_INPUT_MUX_PASSTHROUGH_X41_Y43_N0_I' + pin + '_dff',
             'Both x87 mux registers have 6311 endpoints centred at (44, 36).') for pin in ('7', '12')))),
    {'rule': 'TMC-20602', 'name': 'replay-memory-fault', 'count': 1, 'minimum': 0, 'sdc': (),
     'qualifier': ('The original sticky AXI response fault and its admission and drain loads '
                   'in fes_sst1_de25 remain timed on machine_clk.'),
     'match': {0: E + re.escape('replay|card|mem_fault')}},
    {'rule': 'TMC-20602', 'name': 'replay-memory-fault-copy', 'count': 1, 'minimum': 0, 'sdc': (),
     'qualifier': ('The sticky AXI response fault in fes_sst1_de25 gates card admission and drain. '
                   'This duplicate and its consumers stay timed on machine_clk.'),
     'match': {0: E + re.escape('replay|card|mem_fault~DUPLICATE')}},
    # d6a4d6c33 places these two retimed x87 mux registers alongside
    # names at (43, 43), with the same 6008 endpoints. The guest clock
    # report binds each to outclk2 at 8 ns. I57 to gpr[4][6] has 157 ps
    # of setup slack. Review only the two observed placement rows.
    *({'rule': 'TMC-20602', 'name': 'guest-x87-i3459-' + index, 'count': 1,
       'minimum': 0, 'sdc': (),
       'qualifier': ('This retimed x87 selection register distributes the stack selection '
                     'on cpu_clk. Its processor paths remain timed.'),
       'match': {0: PROCESSOR + re.escape('fpu|i3459~' + index +
                                          '_BLOCK_INPUT_MUX_PASSTHROUGH_X43_Y43_N0_I' + pin + '_dff')}}
      for index, pin in (('1', '57'), ('3', '59'))),
    # d6a4d6c33 reports 4731 endpoints. TimeQuest times the final
    # synchronizer output to the DDR calibration gearbox on machine_clk.
    {'rule': 'TMC-20602', 'name': 'machine-reset-distribution', 'count': 1, 'minimum': 0, 'sdc': (),
     'qualifier': ('Only the final synchronized reset output distributes reset on machine_clk. '
                   'This placement review excludes the synchronizer stages and changes no reset timing.'),
     'match': {0: re.escape('soc_inst|subsys_periph|rst_controller_001|alt_rst_sync_uq1|'
                            'altera_reset_synchronizer_int_chain_out')}},
    # 275690f1d placed both at (38, 20). The original reached 4723 endpoints
    # and its copy 3858. Account for the two registers separately.
    *({'rule': 'TMC-20602', 'name': name, 'count': 1, 'minimum': 0, 'sdc': (),
       'qualifier': ('The IDLE state in fes_sst1_raster controls admission of the next '
                     'primitive. The rasterizer and sequencer stay timed on machine_clk.'),
       'match': {0: E + re.escape('replay|card|card|raster|state.IDLE' + suffix)}}
      for name, suffix in (('replay-raster-idle', ''), ('replay-raster-idle-copy', '~DUPLICATE'))),
    {'rule': 'TMC-20602', 'name': 'guest-start', 'count': 1, 'minimum': 0, 'sdc': (),
     'qualifier': ('The 0013cd8cb fit reported the one-cycle START state. It loads the '
                   'initial registers and clears counters in the CPU clock domain. '
                   'Both the launch and the receiving registers remain timed on cpu_clk.'),
     'match': {0: GUEST + re.escape('stage.START')}},
    *(b for b in pilot.BASES if b['name'] != 'held-status-snapshot'),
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
