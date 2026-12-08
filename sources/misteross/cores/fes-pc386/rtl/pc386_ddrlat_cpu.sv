// SPDX-License-Identifier: MIT
// DIAGNOSTIC ONLY. A read-latency probe for HPS DDR port 0 that stands where
// fes_i386_cpu stands in pc386_system (README-ddrlat.md beside this file). It
// has fes_i386_cpu's parameters and port list, so a build names it in the
// CPU's place and nothing else in the machine changes. It runs no program:
// its ddr_* port carries read-only traffic whose latency it bins, and its
// io_* port writes each window's bins to the ATA disk with WRITE SECTORS, so
// the saved-disk delta carries them off the kit.
//
// Traffic: 128-bit reads at pseudo-random addresses in guest physical
// 1 MiB..16 MiB, the RAM the runtime zeroes at launch and above everything
// pc386_rom answers. A window is 2^WINDOW_LOG2 clocks of one phase, and the
// phases go round: 0 single beats with one read in flight, 1 bursts of four
// beats at 64-byte lines (no burst crosses a line, so none crosses 4 KiB)
// with one in flight, 2 the same with two outstanding. The next read is
// issued three clocks or more after the last was taken.
//
// Counts, in clocks of clk, each a histogram of bins 0..254 and a bin 255 for
// everything longer, with the exact minimum, maximum, sum and sample count:
//   0 first   from the edge that takes the command (read && !waitrequest) to
//             the edge of its first readdatavalid
//   1 gap2    from a burst's first beat to its second (1 = the next clock)
//   2 gap3    second to third
//   3 gap4    third to fourth
//   4 total   from the edge that takes a burst to the edge of its last beat
//   5 stall   edges a command waited under waitrequest before it was taken
// Every beat's data is compared with zero.
//
// After a window no read is issued until every beat owed has returned; then
// the record goes to RECORD_SECTORS sectors at RECORD_LBA + 16 * (window mod
// 2^RECORD_SLOTS_LOG2) and the next window starts. A warm reset (Hold) stops
// new reads and I/O at once, lets the reads in flight finish (trace_mem_idle
// then rises, which the machine's hold waits for) and discards the window.
//
// The status ring shows progress: EIP is the window number, CS is D1xxh with
// the state and phase, the retired count is the records written and the
// vector is the count of records the drive refused.
`ifndef PC386_DDRLAT_WINDOW_LOG2
`define PC386_DDRLAT_WINDOW_LOG2 27   // 134,217,728 clocks: 1.114 s at 120.512821 MHz
`endif

// One histogram: 256 bins of 32 bits in block RAM, a count a clock later than
// its event. Two events in consecutive clocks would read a bin as it is
// written; the generator never makes them, and clash counts any that came.
module pc386_ddrlat_hist (
    input wire clk,
    input wire clear,                  // the stats, and bin clear_address
    input wire [7:0] clear_address,
    input wire event_valid,
    input wire [15:0] event_value,
    input wire dump_read,
    input wire [7:0] dump_address,
    output wire [31:0] dump_data,
    output reg [31:0] count,
    output reg [15:0] minimum, maximum,
    output reg [47:0] sum,
    output reg clash
);
    wire [7:0] event_bin = event_value > 16'd254 ? 8'd255 : event_value[7:0];
    reg lat_bump;
    reg [7:0] lat_bump_bin;
    pc386_ram #(.WIDTH(32), .DEPTH(256)) store (
        .clk(clk), .write(lat_bump || clear), .waddress(lat_bump ? lat_bump_bin : clear_address),
        .wdata(lat_bump ? dump_data + 32'd1 : 32'd0), .wbyteenable(1'b1),
        .read(event_valid || dump_read), .raddress(event_valid ? event_bin : dump_address), .rdata(dump_data)
    );
    always @(posedge clk) begin
        lat_bump <= event_valid;
        if (event_valid) lat_bump_bin <= event_bin;
        if (clear) begin
            count <= 32'd0; minimum <= 16'hffff; maximum <= 16'd0; sum <= 48'd0; clash <= 1'b0;
        end else if (event_valid) begin
            count <= count + 32'd1;
            sum <= sum + {32'd0, event_value};
            if (event_value < minimum) minimum <= event_value;
            if (event_value > maximum) maximum <= event_value;
            if (lat_bump) clash <= 1'b1;
        end
    end
endmodule

module pc386_ddrlat_cpu #(
    parameter logic [31:0] RAM_BASE = 32'h3400_0000, // the HPS address of guest physical 0
    parameter integer GOV_N = 1, GOV_D = 1000,        // 100 kHz as a fraction of clk: the record's clock rate
    parameter bit GOV_REFERENCE_DIAGNOSTIC = 1'b0,
    parameter bit I486 = 1'b0,
    // The fixture's own.
    parameter integer WINDOW_LOG2 = `PC386_DDRLAT_WINDOW_LOG2,
    parameter logic [27:0] RECORD_LBA = 28'd2048,     // 1 MiB into the disk, on a 64 KiB chunk
    parameter integer RECORD_SLOTS_LOG2 = 8           // records before the LBAs come round: 2 MiB
) (
    input  logic             clk,
    input  logic             cold_reset,
    input  logic             reset,
    input  logic [7:0][31:0] init_gpr,
    input  logic [31:0]      init_eflags,
    input  logic [31:0]      init_cr0,
    input  logic [31:0]      init_cr2,
    input  logic [31:0]      init_cr3,
    input  logic [3:0][31:0] init_dr,
    input  logic [31:0]      init_dr6,
    input  logic [31:0]      init_dr7,
    input  logic [31:0]      init_gdtr_base,
    input  logic [15:0]      init_gdtr_limit,
    input  logic [31:0]      init_idtr_base,
    input  logic [15:0]      init_idtr_limit,
    input  logic [31:0]      init_eip,
    input  logic [5:0][15:0] init_sel,
    input  logic [5:0][31:0] init_base,
    input  logic [5:0][31:0] init_limit,
    input  logic [5:0][15:0] init_ar,
    input  logic [15:0]      init_ldtr_sel,
    input  logic [31:0]      init_ldtr_base,
    input  logic [31:0]      init_ldtr_limit,
    input  logic [15:0]      init_ldtr_ar,
    input  logic             init_ldtr_valid,
    input  logic [15:0]      init_tr_sel,
    input  logic [31:0]      init_tr_base,
    input  logic [31:0]      init_tr_limit,
    input  logic [15:0]      init_tr_ar,
    input  logic             a20m,
    input  logic [23:0][1:0] attr_upper,
    input  logic [6:0]       ram_top,
    input  logic             lfb,
    input  logic             queue16,
    input  logic [2:0]       gov_preset,
    input  logic [9:0]       gov_frequency,
    input  logic             gov_turbo,
    // HPS DDR port 0 (fes.memory.hps-ddr), guest physical 0 at RAM_BASE.
    output logic [27:0]      ddr_address,
    output logic [7:0]       ddr_burstcount,
    output logic             ddr_read,
    output logic             ddr_write,
    output logic [127:0]     ddr_writedata,
    output logic [15:0]      ddr_byteenable,
    input  logic             ddr_waitrequest,
    input  logic [127:0]     ddr_readdata,
    input  logic             ddr_readdatavalid,
    output logic             mmio_valid,
    output logic             mmio_write,
    output logic [fes_i386_pkg::PA-3:0] mmio_address,
    output logic [3:0]       mmio_byteenable,
    output logic [31:0]      mmio_wdata,
    input  logic             mmio_ready,
    input  logic             mmio_rvalid,
    input  logic [31:0]      mmio_rdata,
    input  logic             dma_valid,
    input  logic             dma_write,
    input  logic [23:0]      dma_address,
    input  logic [7:0]       dma_wdata,
    output logic             dma_done,
    output logic [7:0]       dma_rdata,
    input  logic             flush_request,
    output logic             flush_done,
    output logic             io_req,
    output logic             io_write,
    output logic [15:0]      io_port,
    output logic [1:0]       io_size,
    output logic [31:0]      io_wdata,
    input  logic             io_ack,
    input  logic [31:0]      io_rdata,
    input  logic             intr,
    input  logic             nmi,
    output logic             inta_req,
    input  logic             inta_ack,
    input  logic [7:0]       inta_vector,
    output logic             trace_retire,
    output logic             trace_exception,
    output logic [7:0]       trace_vector,
    output logic             trace_halt,
    output logic             trace_unimplemented,
    output logic [3:0]       trace_unbuilt,
    output logic             shutdown,
    output logic [15:0]      trace_error,
    output logic             trace_issue,
    output logic             trace_fe_wait,
    output logic             trace_md_wait,
    output logic             trace_fetch,
    output logic [27:0]      trace_fetch_block,
    output logic             trace_dread,
    output logic [31:0]      trace_dread_addr,
    output logic             trace_mem_wait,
    output logic             trace_mem_idle,
    output logic             trace_replay,
    output logic             trace_near_return,
    output logic             trace_return_redirect,
    output logic             trace_smc,
    output logic             trace_smc_open,
    output logic             trace_ex_store,
    output logic             trace_gov_hold,
    output logic [11:0]      trace_gov_debt,
    output logic [12:0]      trace_gov_charge,
    output logic             trace_store,
    output logic [31:0]      trace_store_addr,
    output logic [7:0][7:0]  trace_store_data,
    output logic [7:0]       trace_store_mask,
    output logic [fes_i386_pkg::PA-12:0] trace_store_pg0,
    output logic [fes_i386_pkg::PA-12:0] trace_store_pg1,
    output logic             trace_pw,
    output logic [fes_i386_pkg::PA-1:0] trace_pw_addr,
    output logic [31:0]      trace_pw_data,
    input  logic             x87_present,
    input  logic             x87_f0,
    input  logic             x87_f1,
    output logic             x87_irq13,
    output logic             trace_x87_busy,
    output logic             trace_x87_latched,
    output logic [5:0]       trace_x87_seq,
    output logic [15:0]      arch_x87_cw,
    output logic [15:0]      arch_x87_sw,
    output logic [15:0]      arch_x87_tw,
    output logic [10:0]      arch_x87_opcode,
    output logic [639:0]     arch_x87_regs,
    output logic [31:0]      arch_x87_ip,
    output logic [15:0]      arch_x87_cs,
    output logic [31:0]      arch_x87_dp,
    output logic [15:0]      arch_x87_ds,
    output logic [7:0][31:0] arch_gpr,
    output logic [31:0]      arch_eflags,
    output logic [31:0]      arch_cr0,
    output logic [31:0]      arch_cr2,
    output logic [31:0]      arch_cr3,
    output logic [3:0][31:0] arch_dr,
    output logic [31:0]      arch_dr6,
    output logic [31:0]      arch_dr7,
    output logic [31:0]      arch_gdtr_base,
    output logic [15:0]      arch_gdtr_limit,
    output logic [31:0]      arch_idtr_base,
    output logic [15:0]      arch_idtr_limit,
    output logic [31:0]      arch_eip,
    output logic [5:0][15:0] arch_sel,
    output logic [5:0][31:0] arch_base,
    output logic [5:0][31:0] arch_limit,
    output logic [5:0][15:0] arch_ar,
    output logic [15:0]      arch_ldtr_sel,
    output logic [31:0]      arch_ldtr_base,
    output logic [31:0]      arch_ldtr_limit,
    output logic [15:0]      arch_ldtr_ar,
    output logic             arch_ldtr_valid,
    output logic [15:0]      arch_tr_sel,
    output logic [31:0]      arch_tr_base,
    output logic [31:0]      arch_tr_limit,
    output logic [15:0]      arch_tr_ar,
    output logic [1:0]       arch_cpl
);
    localparam [15:0] FORMAT = 16'd1;
    localparam [15:0] RECORD_SECTORS = 16'd16;       // 8 KiB a record: eight to a 64 KiB chunk
    localparam [15:0] HISTOGRAMS = 16'd6, BINS = 16'd256;
    localparam [6:0] HEADER_WORDS = 7'd96;
    localparam [31:0] GUEST_LOW = 32'h0010_0000, GUEST_HIGH = 32'h0100_0000;
    localparam [31:0] LFSR_SEED = 32'h1d2c_3b4a;

    // ---- The machine's side of a CPU, idle
    assign ddr_write = 1'b0;
    assign ddr_writedata = 128'd0;
    assign ddr_byteenable = 16'hffff;
    assign mmio_valid = 1'b0;
    assign mmio_write = 1'b0;
    assign mmio_address = '0;
    assign mmio_byteenable = 4'd0;
    assign mmio_wdata = 32'd0;
    assign dma_rdata = 8'hff;
    assign inta_req = 1'b0;
    assign trace_exception = 1'b0;
    assign trace_halt = 1'b0;
    assign trace_unimplemented = 1'b0;
    assign trace_unbuilt = 4'd0;
    assign shutdown = 1'b0;
    assign trace_error = 16'd0;
    assign trace_issue = 1'b0;
    assign trace_fe_wait = 1'b0;
    assign trace_md_wait = 1'b0;
    assign trace_fetch = 1'b0;
    assign trace_fetch_block = 28'd0;
    assign trace_dread = 1'b0;
    assign trace_dread_addr = 32'd0;
    assign trace_mem_wait = 1'b0;
    assign trace_replay = 1'b0;
    assign trace_near_return = 1'b0;
    assign trace_return_redirect = 1'b0;
    assign trace_smc = 1'b0;
    assign trace_smc_open = 1'b0;
    assign trace_ex_store = 1'b0;
    assign trace_gov_hold = 1'b0;
    assign trace_gov_debt = 12'd0;
    assign trace_gov_charge = 13'd0;
    assign trace_store = 1'b0;
    assign trace_store_addr = 32'd0;
    assign trace_store_data = 64'd0;
    assign trace_store_mask = 8'd0;
    assign trace_store_pg0 = '0;
    assign trace_store_pg1 = '0;
    assign trace_pw = 1'b0;
    assign trace_pw_addr = '0;
    assign trace_pw_data = 32'd0;
    assign x87_irq13 = 1'b0;
    assign trace_x87_busy = 1'b0;
    assign trace_x87_latched = 1'b0;
    assign trace_x87_seq = 6'd0;
    assign arch_x87_cw = 16'd0;
    assign arch_x87_sw = 16'd0;
    assign arch_x87_tw = 16'd0;
    assign arch_x87_opcode = 11'd0;
    assign arch_x87_regs = 640'd0;
    assign arch_x87_ip = 32'd0;
    assign arch_x87_cs = 16'd0;
    assign arch_x87_dp = 32'd0;
    assign arch_x87_ds = 16'd0;
    assign arch_gpr = 256'd0;
    assign arch_eflags = 32'd2;
    assign arch_cr0 = 32'd0;
    assign arch_cr2 = 32'd0;
    assign arch_cr3 = 32'd0;
    assign arch_dr = 128'd0;
    assign arch_dr6 = 32'd0;
    assign arch_dr7 = 32'd0;
    assign arch_gdtr_base = 32'd0;
    assign arch_gdtr_limit = 16'd0;
    assign arch_idtr_base = 32'd0;
    assign arch_idtr_limit = 16'd0;
    assign arch_base = 192'd0;
    assign arch_limit = 192'd0;
    assign arch_ar = 96'd0;
    assign arch_ldtr_sel = 16'd0;
    assign arch_ldtr_base = 32'd0;
    assign arch_ldtr_limit = 32'd0;
    assign arch_ldtr_ar = 16'd0;
    assign arch_ldtr_valid = 1'b0;
    assign arch_tr_sel = 16'd0;
    assign arch_tr_base = 32'd0;
    assign arch_tr_limit = 32'd0;
    assign arch_tr_ar = 16'd0;
    assign arch_cpl = 2'd0;
    // The machine's FLUSH and any 8237 memory cycle complete at once: there is
    // no cache to empty and no memory behind the DMA port.
    always @(posedge clk) begin
        flush_done <= flush_request && !flush_done;
        dma_done <= dma_valid && !dma_done;
    end

    // ---- State
    localparam [2:0] ST_HOLD = 3'd0, ST_CLEAR = 3'd1, ST_RUN = 3'd2, ST_DRAIN = 3'd3, ST_DUMP = 3'd4;
    reg [2:0] lat_state;
    reg [31:0] lat_window;             // this window's number
    reg [1:0] lat_phase;
    reg [47:0] lat_uptime;             // clocks since the machine's reset
    reg [47:0] lat_start;              // lat_uptime at the window's first clock
    reg [31:0] lat_elapsed;            // clocks of this window, its drain included
    reg [31:0] lat_seed;               // the address generator at the window's start
    reg [7:0] lat_clear;
    reg [2:0] lat_settle;
    reg [31:0] lat_commands, lat_beats, lat_errors, lat_strays, lat_refused, lat_written;
    wire [2:0] burst = lat_phase == 2'd0 ? 3'd1 : 3'd4;
    wire [1:0] outstanding = lat_phase == 2'd2 ? 2'd2 : 2'd1;
    wire window_over = lat_elapsed[WINDOW_LOG2];
    wire sampling = lat_state == ST_RUN || lat_state == ST_DRAIN;

    // ---- The address generator: a 32-bit Galois LFSR, one step a read
    reg [31:0] lat_lfsr;
    wire [31:0] lfsr_next = {1'b0, lat_lfsr[31:1]} ^ (lat_lfsr[0] ? 32'h8020_0003 : 32'd0);
    // A 64-byte line of 16 MiB, moved up to 8-9 MiB when it falls in the first
    // megabyte; a single beat takes any of the line's four.
    wire [17:0] line = {lat_lfsr[23] || lat_lfsr[23:20] == 4'd0, lat_lfsr[22:6]};
    wire [1:0] line_beat = lat_phase == 2'd0 ? lat_lfsr[5:4] : 2'd0;

    // ---- Reads in flight: two slots, in issue order
    reg [1:0] lat_owed;                // commands taken whose last beat has not come
    reg lat_head, lat_tail;
    reg [15:0] lat_age0, lat_age1;     // edges since the slot's command was taken, saturating
    reg [2:0] lat_left0, lat_left1;    // beats still to come
    reg lat_first0, lat_first1;        // no beat yet
    reg [15:0] lat_gap, lat_stall;
    reg [1:0] lat_cool;                // clocks before the next read may be issued
    wire taken = ddr_read && !ddr_waitrequest;
    wire beat = ddr_readdatavalid && lat_owed != 2'd0;
    wire [15:0] head_age = lat_head ? lat_age1 : lat_age0;
    wire [2:0] head_left = lat_head ? lat_left1 : lat_left0;
    wire head_first = lat_head ? lat_first1 : lat_first0;
    wire head_last = head_left == 3'd1;
    wire [2:0] head_index = burst - head_left;       // 0 the first beat
    function automatic [15:0] bump(input [15:0] value);
        bump = value == 16'hffff ? value : value + 16'd1;
    endfunction
    assign trace_mem_idle = !ddr_read && lat_owed == 2'd0;

    // ---- Events, a clock after the edge that made them
    reg lat_ev_first, lat_ev_total, lat_ev_stall;
    reg [2:0] lat_ev_gap;
    reg [15:0] lat_ev_age, lat_ev_gapv, lat_ev_stallv;
    reg lat_beat_seen, lat_beat_nonzero;
    wire clearing = lat_state == ST_CLEAR;
    reg lat_dump_read;
    reg [7:0] lat_dump_address;
    wire [5:0] hist_event = {lat_ev_stall, lat_ev_total, lat_ev_gap, lat_ev_first};
    wire [5:0][15:0] hist_value = {lat_ev_stallv, lat_ev_age, lat_ev_gapv, lat_ev_gapv, lat_ev_gapv, lat_ev_age};
    wire [5:0][31:0] hist_data, hist_count;
    wire [5:0][15:0] hist_minimum, hist_maximum;
    wire [5:0][47:0] hist_sum;
    wire [5:0] hist_clash;
    genvar h;
    generate for (h = 0; h < 6; h = h + 1) begin : lat_hist
        pc386_ddrlat_hist hist (
            .clk(clk), .clear(clearing), .clear_address(lat_clear),
            .event_valid(hist_event[h]), .event_value(hist_value[h]),
            .dump_read(lat_dump_read), .dump_address(lat_dump_address), .dump_data(hist_data[h]),
            .count(hist_count[h]), .minimum(hist_minimum[h]), .maximum(hist_maximum[h]), .sum(hist_sum[h]),
            .clash(hist_clash[h])
        );
    end endgenerate

    // ---- The record's first sector, 96 words: README-ddrlat.md has the layout.
    wire [27:0] record_lba = RECORD_LBA + {16'd0, lat_window[RECORD_SLOTS_LOG2-1:0], 4'd0};
    wire [6*128-1:0] header_stats;
    generate for (h = 0; h < 6; h = h + 1) begin : lat_stats
        assign header_stats[128 * h +: 128] = {16'd0, hist_sum[h], hist_maximum[h], hist_minimum[h], hist_count[h]};
    end endgenerate
    wire [96*16-1:0] header = {
        header_stats,                                          // 60h
        32'd0, 32'd0,                                          // 58h
        lat_strays,                                            // 54h
        GUEST_HIGH, GUEST_LOW,                                 // 4Ch
        lat_seed,                                              // 48h
        4'd0, record_lba,                                      // 44h
        lat_refused,                                           // 40h
        26'd0, hist_clash,                                     // 3Ch
        lat_errors, lat_beats, lat_commands,                   // 30h
        32'(GOV_D), 32'(GOV_N),                                // 28h
        32'd1 << WINDOW_LOG2,                                  // 24h
        lat_elapsed,                                           // 20h
        16'd0, lat_start,                                      // 18h
        6'd0, outstanding, 5'd0, burst,                        // 16h
        14'd0, lat_phase,                                      // 14h
        lat_window,                                            // 10h
        BINS, HISTOGRAMS, RECORD_SECTORS, FORMAT,              // 08h
        64'h3154_414c_4453_4546                                // 00h "FESDLAT1"
    };

    // ---- The ATA writer
    localparam [3:0] A_READY = 4'd0, A_SETUP = 4'd1, A_POLL = 4'd2, A_FETCH = 4'd3, A_WAIT = 4'd4,
                     A_WORD = 4'd5, A_SEND = 4'd6, A_FINAL = 4'd7, A_DONE = 4'd8;
    reg [3:0] lat_ata;
    reg lat_io_busy;                   // a request is out
    reg [2:0] lat_step;
    reg [12:0] lat_index;              // the record's next word
    reg [15:0] lat_word;
    reg [31:0] lat_crc;
    reg [19:0] lat_polls;
    reg lat_failed;
    wire [3:0] index_sector = lat_index[11:8];
    wire [3:0] hist_sector = index_sector - 4'd1;    // sectors 1..12: two a histogram
    wire in_bins = index_sector >= 4'd1 && index_sector <= 4'd12;
    wire [2:0] index_hist = hist_sector[3:1];
    wire [31:0] bins_word = index_hist < 3'd6 ? hist_data[index_hist] : 32'd0;
    // CRC-32 (IEEE 802.3, as zlib's) over the record's bytes, low byte first.
    function automatic [31:0] crc16(input [31:0] crc, input [15:0] data);
        integer n;
        begin
            crc16 = crc;
            for (n = 0; n < 16; n = n + 1)
                crc16 = {1'b0, crc16[31:1]} ^ ((crc16[0] ^ data[n]) ? 32'hedb8_8320 : 32'd0);
        end
    endfunction
    // The task file for WRITE SECTORS, LBA: nIEN, then device, count, address, command.
    reg [15:0] setup_port;
    reg [7:0] setup_data;
    always @* begin
        case (lat_step)
            3'd0: begin setup_port = 16'h03f6; setup_data = 8'h02; end
            3'd1: begin setup_port = 16'h01f6; setup_data = {4'he, record_lba[27:24]}; end
            3'd2: begin setup_port = 16'h01f2; setup_data = RECORD_SECTORS[7:0]; end
            3'd3: begin setup_port = 16'h01f3; setup_data = record_lba[7:0]; end
            3'd4: begin setup_port = 16'h01f4; setup_data = record_lba[15:8]; end
            3'd5: begin setup_port = 16'h01f5; setup_data = record_lba[23:16]; end
            default: begin setup_port = 16'h01f7; setup_data = 8'h30; end
        endcase
    end
    wire [7:0] ata_status = io_rdata[7:0];           // BSY 7, DRDY 6, DRQ 3, ERR 0
    wire polls_out = lat_polls == 20'hfffff;

    assign arch_eip = lat_window;
    assign arch_sel = {64'd0, 8'hd1, 1'b0, lat_state, 2'd0, lat_phase, 16'd0};
    assign trace_vector = lat_refused[7:0];

    always @(posedge clk) begin
        trace_retire <= 1'b0;
        lat_uptime <= lat_uptime + 48'd1;
        lat_dump_read <= 1'b0;

        // The reads in flight run on through every state and a warm reset.
        lat_age0 <= bump(lat_age0);
        lat_age1 <= bump(lat_age1);
        lat_gap <= bump(lat_gap);
        if (lat_cool != 2'd0) lat_cool <= lat_cool - 2'd1;
        lat_ev_first <= 1'b0; lat_ev_total <= 1'b0; lat_ev_stall <= 1'b0; lat_ev_gap <= 3'd0;
        lat_beat_seen <= beat && sampling;
        lat_beat_nonzero <= |ddr_readdata;
        if (lat_beat_seen) begin
            lat_beats <= lat_beats + 32'd1;
            if (lat_beat_nonzero) lat_errors <= lat_errors + 32'd1;
        end
        if (ddr_readdatavalid && lat_owed == 2'd0) lat_strays <= lat_strays + 32'd1;
        if (ddr_read && ddr_waitrequest) lat_stall <= bump(lat_stall);
        if (taken) begin
            ddr_read <= 1'b0;
            lat_cool <= 2'd2;
            lat_tail <= !lat_tail;
            if (lat_tail) begin lat_age1 <= 16'd1; lat_left1 <= burst; lat_first1 <= 1'b1; end
            else begin lat_age0 <= 16'd1; lat_left0 <= burst; lat_first0 <= 1'b1; end
            lat_stall <= 16'd0;
            lat_ev_stall <= sampling;
            lat_ev_stallv <= lat_stall;
            if (sampling) lat_commands <= lat_commands + 32'd1;
        end
        if (beat) begin
            lat_gap <= 16'd1;
            lat_ev_age <= head_age;
            lat_ev_gapv <= lat_gap;
            if (head_first) lat_ev_first <= sampling;
            else lat_ev_gap <= sampling ? 3'd1 << (head_index - 3'd1) : 3'd0;
            if (head_last && burst != 3'd1) lat_ev_total <= sampling;
            if (lat_head) begin lat_left1 <= lat_left1 - 3'd1; lat_first1 <= 1'b0; end
            else begin lat_left0 <= lat_left0 - 3'd1; lat_first0 <= 1'b0; end
            if (head_last) lat_head <= !lat_head;
        end
        lat_owed <= lat_owed + {1'b0, taken} - {1'b0, beat && head_last};

        case (lat_state)
            // Reset, or the wait for it: nothing new until every read is back.
            ST_HOLD: if (!reset && !ddr_read && lat_owed == 2'd0) begin
                lat_state <= ST_CLEAR;
                lat_clear <= 8'd0;
            end
            ST_CLEAR: begin
                lat_clear <= lat_clear + 8'd1;
                lat_commands <= 32'd0; lat_beats <= 32'd0; lat_errors <= 32'd0; lat_strays <= 32'd0;
                lat_elapsed <= 32'd0;
                lat_stall <= 16'd0;
                lat_seed <= lat_lfsr;
                lat_start <= lat_uptime + 48'd1;
                if (lat_clear == 8'd255) lat_state <= ST_RUN;
            end
            ST_RUN: begin
                lat_elapsed <= lat_elapsed + 32'd1;
                if (window_over) begin
                    lat_state <= ST_DRAIN;
                    lat_settle <= 3'd0;
                end else if (!reset && !ddr_read && !taken && lat_cool == 2'd0 &&
                             lat_owed < outstanding) begin
                    ddr_read <= 1'b1;
                    ddr_address <= {RAM_BASE[31:24], line, line_beat};
                    ddr_burstcount <= {5'd0, burst};
                    lat_lfsr <= lfsr_next;
                end
            end
            // Every beat owed, then four clocks for the last counts to land.
            ST_DRAIN: begin
                if (ddr_read || lat_owed != 2'd0) begin
                    lat_elapsed <= lat_elapsed + 32'd1;
                    lat_settle <= 3'd0;
                end else if (lat_settle != 3'd4) lat_settle <= lat_settle + 3'd1;
                else begin
                    lat_state <= ST_DUMP;
                    lat_ata <= A_READY; lat_io_busy <= 1'b0; lat_step <= 3'd0; lat_index <= 13'd0;
                    lat_crc <= 32'hffff_ffff; lat_polls <= 20'd0; lat_failed <= 1'b0;
                end
            end
            ST_DUMP: case (lat_ata)
                // The drive ready for a command: BSY clear and DRDY set.
                A_READY, A_POLL, A_FINAL:
                    if (!lat_io_busy) begin
                        io_req <= 1'b1; io_write <= 1'b0; io_port <= 16'h01f7; io_size <= 2'd0;
                        lat_io_busy <= 1'b1;
                    end else if (io_ack) begin
                        io_req <= 1'b0; lat_io_busy <= 1'b0;
                        lat_polls <= lat_polls + 20'd1;
                        if (ata_status[7] || (lat_ata == A_READY && !ata_status[6])) begin
                            if (polls_out) begin lat_failed <= 1'b1; lat_ata <= A_DONE; end
                        end else if (lat_ata == A_READY) begin
                            lat_ata <= A_SETUP; lat_polls <= 20'd0;
                        end else if (ata_status[0]) begin
                            lat_failed <= 1'b1; lat_ata <= A_DONE;
                        end else if (lat_ata == A_FINAL) lat_ata <= A_DONE;
                        else if (ata_status[3]) begin
                            lat_ata <= A_FETCH; lat_polls <= 20'd0;
                        end else begin
                            // Neither busy nor asking for the sector: the command ended early.
                            lat_failed <= 1'b1; lat_ata <= A_DONE;
                        end
                    end
                A_SETUP:
                    if (!lat_io_busy) begin
                        io_req <= 1'b1; io_write <= 1'b1; io_port <= setup_port; io_size <= 2'd0;
                        io_wdata <= {24'd0, setup_data};
                        lat_io_busy <= 1'b1;
                    end else if (io_ack) begin
                        io_req <= 1'b0; lat_io_busy <= 1'b0;
                        lat_step <= lat_step + 3'd1;
                        if (lat_step == 3'd6) lat_ata <= A_POLL;
                    end
                // A word of the record: its bin's address, the RAM's clock, the word.
                A_FETCH: begin
                    lat_dump_read <= 1'b1;
                    lat_dump_address <= {hist_sector[0], lat_index[7:1]};
                    lat_ata <= A_WAIT;
                end
                A_WAIT: lat_ata <= A_WORD;
                A_WORD: begin
                    if (lat_index[11:0] == 12'd4094) lat_word <= ~lat_crc[15:0];
                    else if (lat_index[11:0] == 12'd4095) lat_word <= ~lat_crc[31:16];
                    else if (lat_index[11:7] == 5'd0 && lat_index[6:0] < HEADER_WORDS)
                        lat_word <= header[16 * lat_index[6:0] +: 16];
                    else if (in_bins) lat_word <= lat_index[0] ? bins_word[31:16] : bins_word[15:0];
                    else lat_word <= 16'd0;
                    lat_ata <= A_SEND;
                end
                A_SEND:
                    if (!lat_io_busy) begin
                        io_req <= 1'b1; io_write <= 1'b1; io_port <= 16'h01f0; io_size <= 2'd1;
                        io_wdata <= {16'd0, lat_word};
                        lat_io_busy <= 1'b1;
                        if (lat_index[11:0] < 12'd4094) lat_crc <= crc16(lat_crc, lat_word);
                    end else if (io_ack) begin
                        io_req <= 1'b0; lat_io_busy <= 1'b0;
                        lat_index <= lat_index + 13'd1;
                        // The next sector's DRQ, or after the last the command's end.
                        if (lat_index[7:0] != 8'd255) lat_ata <= A_FETCH;
                        else if (lat_index[11:8] == 4'd15) lat_ata <= A_FINAL;
                        else lat_ata <= A_POLL;
                    end
                default: begin
                    if (lat_failed) lat_refused <= lat_refused + 32'd1;
                    else begin
                        lat_written <= lat_written + 32'd1;
                        trace_retire <= 1'b1;
                    end
                    lat_window <= lat_window + 32'd1;
                    lat_phase <= lat_phase == 2'd2 ? 2'd0 : lat_phase + 2'd1;
                    lat_state <= ST_CLEAR;
                    lat_clear <= 8'd0;
                end
            endcase
            default: lat_state <= ST_HOLD;
        endcase

        // A warm reset drops the window and the I/O request where they are.
        if (reset) begin
            lat_state <= ST_HOLD;
            io_req <= 1'b0;
            lat_io_busy <= 1'b0;
        end
        if (cold_reset) begin
            lat_state <= ST_HOLD;
            lat_window <= 32'd0; lat_phase <= 2'd0; lat_uptime <= 48'd0; lat_start <= 48'd0;
            lat_elapsed <= 32'd0; lat_seed <= 32'd0; lat_lfsr <= LFSR_SEED; lat_clear <= 8'd0; lat_settle <= 3'd0;
            lat_commands <= 32'd0; lat_beats <= 32'd0; lat_errors <= 32'd0; lat_strays <= 32'd0;
            lat_refused <= 32'd0; lat_written <= 32'd0;
            lat_owed <= 2'd0; lat_head <= 1'b0; lat_tail <= 1'b0;
            lat_age0 <= 16'd0; lat_age1 <= 16'd0; lat_left0 <= 3'd0; lat_left1 <= 3'd0;
            lat_first0 <= 1'b0; lat_first1 <= 1'b0; lat_gap <= 16'd0; lat_stall <= 16'd0; lat_cool <= 2'd0;
            lat_ev_first <= 1'b0; lat_ev_total <= 1'b0; lat_ev_stall <= 1'b0; lat_ev_gap <= 3'd0;
            lat_ev_age <= 16'd0; lat_ev_gapv <= 16'd0; lat_ev_stallv <= 16'd0;
            lat_beat_seen <= 1'b0; lat_beat_nonzero <= 1'b0;
            lat_dump_read <= 1'b0; lat_dump_address <= 8'd0;
            lat_ata <= A_READY; lat_io_busy <= 1'b0; lat_step <= 3'd0; lat_index <= 13'd0; lat_word <= 16'd0;
            lat_crc <= 32'hffff_ffff; lat_polls <= 20'd0; lat_failed <= 1'b0;
            ddr_read <= 1'b0; ddr_address <= 28'd0; ddr_burstcount <= 8'd1;
            io_req <= 1'b0; io_write <= 1'b0; io_port <= 16'd0; io_size <= 2'd0; io_wdata <= 32'd0;
            trace_retire <= 1'b0;
        end
    end
endmodule
