// SPDX-License-Identifier: MIT
// Direct-mapped read cache between the DX firmware ROM and guest RAM port.
// Ports use 16-byte word addresses. The BIU reads an aligned 32-byte line
// for instruction/data refills and page table walks. DMA reads one beat.
module fes_i486dx_read_cache #(
    parameter integer INDEX_BITS = 10, // 1024 lines = 32 KiB
    parameter [31:0] RAM_BASE = 32'h3400_0000,
    parameter integer RAM_MIB = 16,    // power-of-two guest RAM size: 16, 32, or 64 MiB
    parameter integer MAX_BURST = 255,
    parameter bit BANK_HIGH_INDEX = 1'b0,
    parameter bit NEXT_LINE_PREFETCH = 1'b0
) (
    input wire clk, reset, invalidate,
    input wire [27:0] address,
    input wire [7:0] burstcount,
    input wire read, write,
    input wire [127:0] writedata,
    input wire [15:0] byteenable,
    output wire waitrequest,
    output wire [127:0] readdata,
    output wire readdatavalid,
    output wire [27:0] m_address,
    output wire [7:0] m_burstcount,
    output wire m_read, m_write,
    output wire [127:0] m_writedata,
    output wire [15:0] m_byteenable,
    input wire m_waitrequest,
    input wire [127:0] m_readdata,
    input wire m_readdatavalid,
    output wire idle
);
    localparam integer RAM_ADDR_BITS = $clog2(RAM_MIB) + 20;
    localparam integer LINE_BITS = RAM_ADDR_BITS - 5;
    localparam integer LINES = 1 << INDEX_BITS;
    localparam integer TAG_BITS = LINE_BITS - INDEX_BITS;
    localparam [2:0] IDLE = 0, LOOKUP = 1, MEMORY = 2, HIT_LOW = 3, HIT_HIGH = 4;
    reg [2:0] state;
    reg [LINE_BITS-1:0] line_address;
    wire [INDEX_BITS-1:0] line_index = line_address[INDEX_BITS-1:0];
    wire [TAG_BITS-1:0] line_tag = line_address[LINE_BITS-1:INDEX_BITS];
    reg allow_fill;
    reg prefetch_burst;
    // Extra beats after the current beat. The BIU emits one or two only;
    // the generic default covers the entire nonzero Avalon burst range.
    // When NEXT_LINE_PREFETCH is enabled, a cacheable 2-beat miss is widened
    // to a 4-beat burst (demand line + next line within the same 4 KiB page).
    localparam integer EFFECTIVE_MAX_BURST = (NEXT_LINE_PREFETCH && MAX_BURST < 4) ? 4 : MAX_BURST;
    localparam integer COUNT_BITS = EFFECTIVE_MAX_BURST > 1 ? $clog2(EFFECTIVE_MAX_BURST) : 1;
    localparam integer CMP_BITS = COUNT_BITS > 2 ? COUNT_BITS : 2;
    reg [COUNT_BITS-1:0] extra_beats;
    wire more_beats = |extra_beats;
    wire [CMP_BITS-1:0] extra_beats_ext = CMP_BITS'(extra_beats);
    wire in_pf_beats = NEXT_LINE_PREFETCH && prefetch_burst && (extra_beats_ext < CMP_BITS'(2));
    wire beat_hi = (NEXT_LINE_PREFETCH && prefetch_burst) ? !extra_beats[0] : !more_beats;
    wire [LINE_BITS-1:0] pf_line = line_address + LINE_BITS'(1);
    wire [INDEX_BITS-1:0] pf_index = pf_line[INDEX_BITS-1:0];
    wire [TAG_BITS-1:0] pf_tag = pf_line[LINE_BITS-1:INDEX_BITS];
    wire [INDEX_BITS-1:0] fill_index = in_pf_beats ? pf_index : line_index;
    wire [TAG_BITS-1:0] fill_tag = in_pf_beats ? pf_tag : line_tag;

    // Guest RAM spans RAM_MIB starting at RAM_BASE, with VGA, EMS and firmware
    // holes in the first MiB. Keep only that 384 KiB region on the uncached path.
    wire guest = address[27:RAM_ADDR_BITS-4] == RAM_BASE[31:RAM_ADDR_BITS];
    wire upper_memory = address[RAM_ADDR_BITS-5:16] == '0 && address[15:12] >= 4'ha;
    wire line_read = guest && !upper_memory && !address[0] && burstcount == 8'd2;

    reg sweeping;
    reg [INDEX_BITS-1:0] sweep_index;
    reg checking_store;
    reg allow_store_update;
    reg first_store_half;
    wire crosses_line = burstcount > 2 || burstcount == 2 && address[0];
    wire store_cacheable = guest && !upper_memory && !crosses_line;
    wire lookup_start = state == IDLE && read && !write && !more_beats && !checking_store;
    wire [TAG_BITS:0] tag_q;
    wire [127:0] data_q;
    wire hit = allow_fill && !invalidate && tag_q == {1'b1,line_tag};

    assign m_address = address;
    assign m_burstcount = (NEXT_LINE_PREFETCH && state == LOOKUP && prefetch_burst) ? 8'd4 : burstcount;
    assign m_writedata = writedata;
    assign m_byteenable = byteenable;
    assign m_write = !reset && state == IDLE && write && (checking_store || more_beats || !store_cacheable);
    assign m_read = !reset && state == LOOKUP && read && !hit;
    assign waitrequest = reset || !(m_write && !m_waitrequest ||
                                    state == LOOKUP && read && (hit || !m_waitrequest));
    assign readdatavalid = !reset && (state == HIT_LOW || state == HIT_HIGH ||
                                      state == MEMORY && m_readdatavalid && !in_pf_beats);
    assign readdata = (state == HIT_LOW || state == HIT_HIGH) ? data_q : m_readdata;
    assign idle = state == IDLE && !more_beats && !checking_store;

    wire take_write = m_write && !m_waitrequest;
    wire take_fill = !reset && !invalidate && allow_fill && state == MEMORY && m_readdatavalid;
    wire publish = take_fill && ((NEXT_LINE_PREFETCH && prefetch_burst)
                                 ? (extra_beats_ext == CMP_BITS'(2) || !more_beats)
                                 : !more_beats);
    wire first_write = take_write && !more_beats;
    wire sweep_for_write = first_write && crosses_line;
    // Read the tag before accepting the first beat. The upstream Avalon
    // master holds its write data and byte enables until that handshake.
    wire check_store = !reset && state == IDLE && write && store_cacheable &&
                       !more_beats && !checking_store;
    wire matching_store = checking_store && tag_q == {1'b1,line_tag};
    wire update_store = take_write && allow_store_update && !sweeping && !invalidate &&
                        (more_beats || matching_store);
    wire tag_write = sweeping || publish;
    wire [INDEX_BITS-1:0] tag_write_index = sweeping ? sweep_index : fill_index;
    wire [INDEX_BITS:0] data_write_index =
        take_fill ? {fill_index, beat_hi} : {line_index, more_beats || first_store_half};
    wire [127:0] data_write = take_fill ? m_readdata : writedata;
    wire [15:0] data_write_enable =
        {16{take_fill}} | ({16{update_store}} & byteenable);

    // Decoding the high index bit into physical RAM banks does not
    // change the index, tag comparison or number of synchronous reads.
    localparam integer BANK_BITS = BANK_HIGH_INDEX ? 1 : 0;
    localparam integer ROW_BITS = INDEX_BITS - BANK_BITS;
    localparam integer BANK_LINES = 1 << ROW_BITS;
    wire [INDEX_BITS-1:0] tag_read_index = address[INDEX_BITS:1];
    wire [INDEX_BITS:0] data_read_index =
        state == HIT_LOW ? {line_index,1'b1} : {tag_read_index,1'b0};
    wire [TAG_BITS:0] tag_bank_q [0:(1 << BANK_BITS)-1];
    wire [127:0] data_bank_q [0:(1 << BANK_BITS)-1];
    if (BANK_HIGH_INDEX) begin : banked_output
        assign tag_q = tag_bank_q[line_index[INDEX_BITS-1]];
        assign data_q = data_bank_q[line_index[INDEX_BITS-1]];
    end else begin : single_bank_output
        assign tag_q = tag_bank_q[0];
        assign data_q = data_bank_q[0];
    end

    for (genvar bank = 0; bank < (1 << BANK_BITS); bank++) begin : storage
        localparam [INDEX_BITS-1:0] SELECT = INDEX_BITS'(bank);
        localparam [INDEX_BITS:0] DATA_SELECT = (INDEX_BITS+1)'(bank);
        (* ramstyle = "M10K" *) reg [TAG_BITS:0] tags [0:BANK_LINES-1];
        (* ramstyle = "M10K" *) reg [127:0] data [0:2*BANK_LINES-1];
        reg [TAG_BITS:0] tag_out;
        reg [127:0] data_out;
        assign tag_bank_q[bank] = tag_out;
        assign data_bank_q[bank] = data_out;

        // A single synchronous read and byte-enabled write port per bank.
        always @(posedge clk) begin
            if ((lookup_start || check_store) && (tag_read_index >> ROW_BITS) == SELECT)
                tag_out <= tags[tag_read_index[ROW_BITS-1:0]];
            if (tag_write && (tag_write_index >> ROW_BITS) == SELECT)
                tags[tag_write_index[ROW_BITS-1:0]] <= publish ? {1'b1,fill_tag} : '0;
            if ((lookup_start || state == HIT_LOW) && (data_read_index >> (ROW_BITS+1)) == DATA_SELECT)
                data_out <= data[data_read_index[ROW_BITS:0]];
            for (int lane = 0; lane < 16; lane++)
                if (data_write_enable[lane] && (data_write_index >> (ROW_BITS+1)) == DATA_SELECT)
                    data[data_write_index[ROW_BITS:0]][8*lane +: 8] <= data_write[8*lane +: 8];
        end
    end

    // Reset and flush invalidate the RAM using one tag write per clock.
    // Traffic during the sweep can use DDR. The sweep therefore neither
    // delays the platform's flush acknowledgement nor holds its DDR lease.
    always @(posedge clk) begin
        if (reset || invalidate || sweep_for_write) begin
            sweeping <= 1;
            sweep_index <= 0;
        end else if (sweeping) begin
            sweeping <= !(&sweep_index);
            sweep_index <= sweep_index + 1'b1;
        end
        if (reset) begin
            state <= IDLE;
            extra_beats <= '0;
            allow_fill <= 0;
            prefetch_burst <= 0;
            checking_store <= 0;
            allow_store_update <= 0;
            first_store_half <= 0;
        end else begin
            if (check_store) begin
                line_address <= address[LINE_BITS:1];
                first_store_half <= address[0];
                checking_store <= 1;
                allow_store_update <= !sweeping && !invalidate;
            end
            if (first_write) begin
                checking_store <= 0;
                allow_store_update <= update_store;
            end
            if (invalidate) allow_store_update <= 0;
            // A BIU write stays on one line. A generic write that crosses a
            // line sweeps every tag; no intervening reads can allocate while
            // its write beats are still due, even if their gap outlasts sweep.
            if (take_write)
                extra_beats <= (more_beats ? extra_beats : COUNT_BITS'(burstcount)) - 1'b1;
            if (invalidate) allow_fill <= 0;
            case (state)
                IDLE: if (lookup_start) begin
                    line_address <= address[LINE_BITS:1];
                    allow_fill <= line_read && !sweeping && !invalidate;
                    // Keep line and line+1 inside the same 4 KiB page (AXI
                    // boundary, guest RAM, outside upper_memory, same bank).
                    prefetch_burst <= NEXT_LINE_PREFETCH && line_read && !sweeping
                                   && !invalidate && (address[7:1] != 7'h7f);
                    state <= LOOKUP;
                end
                LOOKUP: if (read && !waitrequest) begin
                    if (!hit) extra_beats <= (NEXT_LINE_PREFETCH && prefetch_burst)
                                           ? COUNT_BITS'(3)
                                           : COUNT_BITS'(burstcount - 1'b1);
                    else prefetch_burst <= 1'b0;
                    state <= hit ? HIT_LOW : MEMORY;
                end
                MEMORY: if (m_readdatavalid) begin
                    if (more_beats) extra_beats <= extra_beats - 1'b1;
                    else begin
                        prefetch_burst <= 1'b0;
                        state <= IDLE;
                    end
                end
                HIT_LOW: state <= HIT_HIGH;
                HIT_HIGH: state <= IDLE;
                default: state <= IDLE;
            endcase
        end
    end
endmodule
