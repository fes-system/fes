// SPDX-License-Identifier: GPL-2.0-or-later
// SCRATCH, never for a release. Switches one HVIO IOPLL through the settings of
// every MiSTer port, in a random order, through fes_pll_reconfig_hvio as a core
// does, and measures each one: the time to its lock, whether the lock holds, and
// the output's rate over MEASURE_EDGES * 4096 of its own periods. It says over
// one serial wire (115200 baud 8N1), a line at a time:
//   H=<0x44 as Quartus configured it, 8><switches so far, 8><first fault, 8>
//     the first fault: [31:24] entry, [23:20] what (1 lock timed out, 2 rate,
//     3 the lock fell, 4 no clock), [19:0] CLK_50M periods counted
//   S=<entry, 2><switches, 5><faults, 3><lock falls, 2><longest time to lock in
//     CLK_50M periods, 5><largest rate error in periods, 2><0x44 in that setting, 4>
// entry = {part, setting}. In part 0 the bridge writes the charge pump current
// for each M, as it ships. In part 1 it leaves the current that belongs to
// setting 0 (M 37), and in part 2 the one of setting 10 (M 302), as a bridge
// does that never writes it. Parts 1 and 2 take PART_SWITCHES each, then part 0
// goes on for good.
module fes_pll_soak #(
    parameter integer CLOCK_HZ = 50_000_000,
    parameter integer BAUD = 115_200,
    parameter integer MEASURE_EDGES = 64,        // rising edges of the probe clock / 4096
    parameter integer TOP_BIT = 11,
    parameter integer SETTLE_CYCLES = 2_000,
    parameter integer DEAD_CYCLES = 1_000_000,
    parameter integer PART_SWITCHES = 2_048,
    parameter integer LINE_CYCLES = 7_500_000,   // from one line's start to the next
    parameter integer READY_RETRY_CYCLES = 50_000,
    parameter integer LOCK_TIMEOUT_CYCLES = 200_000,
    // Expected CLK_50M periods in one measurement, 20 bits for each setting: 2^18 * C * N / M.
    parameter [16*20-1:0] EXPECTED = 320'd0,
    parameter [16*18-1:0] PROFILE_N = 288'd0,
    parameter [16*18-1:0] PROFILE_M = 288'd0,
    parameter [16*18-1:0] PROFILE_C0 = 288'd0
) (
    input  wire clk,
    output wire txd
);
    // ---------------------------------------------- the PLL and its bridge
    wire       probe_clk, hvio_locked;
    wire [8:0] avl_addr;
    wire       avl_rd, avl_wr;
    wire [7:0] avl_wdata, avl_rdata;
    fes_mister_core_pll_soak_hvio u_hvio (
        .refclk(clk), .rst(1'b0), .locked(hvio_locked), .outclk_0(probe_clk),
        .core_avl_clk(clk), .core_avl_read(avl_rd), .core_avl_write(avl_wr), .core_avl_address(avl_addr),
        .core_avl_writedata(avl_wdata), .core_avl_readdata(avl_rdata)
    );
    function [511:0] all_k;
        input dummy;
        integer j;
        for (j = 0; j < 16; j = j + 1) all_k[32*j +: 32] = 32'h5000_0000 + j;
    endfunction
    function [16*126-1:0] all_c;
        input [16*18-1:0] c0;
        integer j;
        for (j = 0; j < 16; j = j + 1) all_c[126*j +: 126] = {108'd0, c0[18*j +: 18]};
    endfunction
    reg         mgmt_write = 1'b0;
    reg  [5:0]  mgmt_address = 6'd0;
    reg  [31:0] mgmt_writedata = 32'd0;
    reg         keep = 1'b0;
    wire        waitrequest, init_done, unmapped_k, lock_timeout, lock_now;
    wire [31:0] charge_seen;
    wire        charge_strobe;
    fes_pll_reconfig_hvio #(
        .PRODUCTION_WORD_ADDR(1'b1), .NUM_OUTPUTS(1), .NUM_PROFILES(16),
        .READY_RETRY_CYCLES(READY_RETRY_CYCLES), .LOCK_TIMEOUT_CYCLES(LOCK_TIMEOUT_CYCLES),
        .PROFILE_K(all_k(1'b0)), .PROFILE_N(PROFILE_N), .PROFILE_M(PROFILE_M),
        .PROFILE_C_MASK({16{7'h01}}), .PROFILE_C(all_c(PROFILE_C0)), .PROFILE_CDIV_DEN({16{16'd1}})
    ) u_reconfig (
        .mgmt_clk(clk), .mgmt_reset(1'b0), .mgmt_waitrequest(waitrequest), .mgmt_read(1'b0), .mgmt_write(mgmt_write),
        .mgmt_readdata(), .mgmt_address(mgmt_address), .mgmt_writedata(mgmt_writedata), .pll_locked(hvio_locked),
        .core_avl_address(avl_addr), .core_avl_read(avl_rd), .core_avl_write(avl_wr), .core_avl_writedata(avl_wdata),
        .core_avl_readdata(avl_rdata), .init_done(init_done), .reconfig_busy(), .active_profile(), .cdiv_enable(),
        .cdiv_pulse_num(), .cdiv_pulse_den(), .reconfig_count(), .unmapped_k(unmapped_k), .lock_timeout(lock_timeout),
        .charge_keep(keep), .charge_seen(charge_seen), .charge_strobe(charge_strobe), .locked_seen(lock_now)
    );

    // --------------------------------------- the output's edges, in this clock
    reg [TOP_BIT:0] count_p = {(TOP_BIT + 1){1'b0}};
    always @(posedge probe_clk) count_p <= count_p + 1'b1;
    (* preserve, dont_merge *) reg top_p = 1'b0;
    always @(posedge probe_clk) top_p <= count_p[TOP_BIT];
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] diag_sync_p = 2'b00;
    reg top_was = 1'b0;
    always @(posedge clk) begin
        diag_sync_p <= {diag_sync_p[0], top_p};
        top_was <= diag_sync_p[1];
    end
    wire edge_p = diag_sync_p[1] && !top_was;

    // ------------------------------------------------------------ one switch
    localparam [3:0] S_INIT = 4'd0, S_PICK = 4'd1, S_K = 4'd2, S_GO = 4'd3, S_WAIT = 4'd4, S_SETTLE = 4'd5, S_FIRST = 4'd6,
                     S_COUNT = 4'd7, S_JUDGE = 4'd8, S_READ = 4'd9, S_WRITE = 4'd10;
    reg [3:0]  state = S_INIT;
    reg [15:0] lfsr = 16'hACE1;
    reg [3:0]  setting = 4'd0;
    reg [1:0]  part = 2'd0;
    reg [15:0] in_part = 16'd0;
    reg [1:0]  homing = 2'd0;
    reg        parts_done = 1'b0;
    reg [31:0] total = 32'd0;
    reg [19:0] timer = 20'd0, to_lock = 20'd0;
    reg [6:0]  edges = 7'd0;
    reg [7:0]  falls = 8'd0;
    reg        dead = 1'b0, timed_out = 1'b0, lock_was = 1'b0;
    reg [31:0] first_charge = 32'd0, first_fault = 32'd0;
    reg        have_first = 1'b0;
    reg [5:0]  entry_before = 6'd0;
    reg [19:0] error = 20'd0;
    reg [3:0]  fault = 4'd0;
    wire [19:0] want = EXPECTED[20*setting +: 20];
    wire [3:0]  other = lfsr[3:0] ^ {lfsr[7:5], 1'b0};

    // Per entry: switches 20, faults 12, lock falls 8, longest time 20, largest error 8. And 0x44 as the next switch found it.
    reg [67:0] stats [0:63];
    reg [15:0] charge [0:63];
    integer i;
    initial for (i = 0; i < 64; i = i + 1) begin
        stats[i] = 68'd0;
        charge[i] = 16'd0;
    end
    reg [67:0] was = 68'd0;
    (* altera_attribute = "-name ALLOW_SYNCH_CTRL_USAGE OFF" *) reg [5:0]  shown = 6'd0;
    reg [67:0] show = 68'd0;
    reg [15:0] show_charge = 16'd0;
    wire [5:0] entry = {part, setting};
    always @(posedge clk) begin
        was <= stats[entry];
        show <= stats[shown];
        show_charge <= charge[shown];
        if (charge_strobe && have_first) charge[entry_before] <= charge_seen[15:0];
        if (state == S_WRITE) stats[entry] <= {
            was[67:48] + 20'd1,
            (fault != 4'd0 && was[47:36] != 12'hfff) ? was[47:36] + 12'd1 : was[47:36],
            ({1'b0, was[35:28]} + {1'b0, falls} > 9'd255) ? 8'hff : was[35:28] + falls,
            to_lock > was[27:8] ? to_lock : was[27:8],
            (|error[19:8] ? 8'hff : error[7:0]) > was[7:0] ? (|error[19:8] ? 8'hff : error[7:0]) : was[7:0]};
    end

    always @(posedge clk) begin
        lfsr <= {lfsr[14:0], lfsr[15] ^ lfsr[13] ^ lfsr[12] ^ lfsr[10]};
        lock_was <= lock_now;
        if (charge_strobe) begin
            if (!have_first) first_charge <= charge_seen;
            have_first <= 1'b1;
        end
        case (state)
            S_INIT: if (init_done) state <= S_PICK;
            // Another setting than the one before, so that N or M changes each time. Parts 1 and 2 begin with a
            // switch to setting 3 and one to their own setting, both with the current written.
            S_PICK: begin
                mgmt_write <= 1'b0;
                if (part != 2'd0 && homing != 2'd2) begin
                    homing <= homing + 2'd1;
                    if (homing == 2'd0) begin
                        if (setting != 4'd3) begin
                            setting <= 4'd3;
                            keep <= 1'b0;
                            state <= S_K;
                        end
                    end else begin
                        setting <= part == 2'd1 ? 4'd0 : 4'd10;
                        keep <= 1'b0;
                        state <= S_K;
                    end
                end else if (other != setting) begin
                    setting <= other;
                    keep <= part != 2'd0;
                    state <= S_K;
                end
            end
            S_K: begin
                mgmt_address <= 6'h07;
                mgmt_writedata <= 32'h5000_0000 + {28'd0, setting};
                mgmt_write <= 1'b1;
                state <= S_GO;
            end
            S_GO: begin
                mgmt_address <= 6'h02;
                mgmt_writedata <= 32'd0;
                timer <= 20'd0;
                state <= S_WAIT;
            end
            S_WAIT: begin
                if (!(&timer)) timer <= timer + 20'd1;
                if (mgmt_write && !waitrequest) begin
                    mgmt_write <= 1'b0;
                    to_lock <= timer;
                    timed_out <= lock_timeout || unmapped_k;
                    timer <= 20'd0;
                    falls <= 8'd0;
                    dead <= 1'b0;
                    edges <= 7'd0;
                    state <= S_SETTLE;
                end
            end
            S_SETTLE: begin
                timer <= timer + 20'd1;
                if (timer >= SETTLE_CYCLES[19:0]) begin
                    timer <= 20'd0;
                    state <= S_FIRST;
                end
            end
            S_FIRST, S_COUNT: begin
                timer <= timer + 20'd1;
                if (lock_was && !lock_now && !(&falls)) falls <= falls + 8'd1;
                if (timer >= DEAD_CYCLES[19:0]) begin
                    dead <= 1'b1;
                    state <= S_JUDGE;
                end else if (edge_p && state == S_FIRST) begin
                    timer <= 20'd1;
                    state <= S_COUNT;
                end else if (edge_p) begin
                    edges <= edges + 7'd1;
                    if (edges == MEASURE_EDGES[6:0] - 7'd1) begin
                        timer <= timer;
                        state <= S_JUDGE;
                    end
                end
            end
            S_JUDGE: begin
                error <= dead ? 20'hfffff : timer > want ? timer - want : want - timer;
                state <= S_READ;
            end
            S_READ: begin
                fault <= timed_out ? 4'd1 : dead ? 4'd4 : falls != 8'd0 ? 4'd3 : error > 20'd3 ? 4'd2 : 4'd0;
                state <= S_WRITE;
            end
            S_WRITE: begin
                total <= total + 32'd1;
                entry_before <= entry;
                if (fault != 4'd0 && first_fault == 32'd0) first_fault <= {2'd0, entry, fault, timer};
                if (!parts_done && in_part == PART_SWITCHES[15:0] - 16'd1) begin
                    in_part <= 16'd0;
                    homing <= 2'd0;
                    part <= part == 2'd2 ? 2'd0 : part + 2'd1;
                    parts_done <= part == 2'd2;
                end else if (!parts_done) in_part <= in_part + 16'd1;
                state <= S_PICK;
            end
            default: state <= S_INIT;
        endcase
    end

    // ---------------------------------------------------------- the report
    // Its registers take every clear through their logic, as hps_io's pcnt does: one net on both a clear and an
    // enable is what LNT-30010 refuses, and sending was one.
    function [7:0] hexc;
        input [3:0] n;
        hexc = n < 4'd10 ? 8'h30 + {4'd0, n} : 8'h57 + {4'd0, n};
    endfunction
    localparam integer DIVISOR = CLOCK_HZ / BAUD;
    localparam [31:0] LAST_TICK = DIVISOR - 1;
    (* altera_attribute = "-name ALLOW_SYNCH_CTRL_USAGE OFF" *) reg [95:0] held = 96'd0;                     // 24 digits, the first one on top
    (* altera_attribute = "-name ALLOW_SYNCH_CTRL_USAGE OFF" *) reg        header = 1'b1, sending = 1'b0, skip = 1'b0;
    (* altera_attribute = "-name ALLOW_SYNCH_CTRL_USAGE OFF" *) reg [4:0]  char = 5'd0;                      // 0 "H" or "S", 1 "=", 2..25 digits, 26 newline
    (* altera_attribute = "-name ALLOW_SYNCH_CTRL_USAGE OFF" *) reg [3:0]  bit_index = 4'd0;                 // 0 start, 1..8 data, 9 stop
    (* altera_attribute = "-name ALLOW_SYNCH_CTRL_USAGE OFF" *) reg [15:0] tick = 16'd0;
    (* altera_attribute = "-name ALLOW_SYNCH_CTRL_USAGE OFF" *) reg [31:0] gap = 32'd0;
    (* altera_attribute = "-name ALLOW_SYNCH_CTRL_USAGE OFF" *) reg [2:0]  fetch = 3'd0;
    (* altera_attribute = "-name ALLOW_SYNCH_CTRL_USAGE OFF" *) reg        line_out = 1'b1;
    assign txd = line_out;
    wire [7:0] now = char == 5'd0 ? (header ? 8'h48 : 8'h53) : char == 5'd1 ? 8'h3d : char == 5'd26 ? 8'h0a : hexc(held[95:92]);
    always @(posedge clk) begin
        gap <= gap + 32'd1;
        if (!sending) begin
            line_out <= 1'b1;
            // shown is steady for a few periods before show is taken; an entry without a switch is passed over.
            if (gap >= LINE_CYCLES || skip) begin
                fetch <= fetch + 3'd1;
                if (fetch == 3'd7) begin
                    fetch <= 3'd0;
                    if (!header && show[67:48] == 20'd0) begin
                        skip <= 1'b1;
                        shown <= shown + 6'd1;
                        header <= shown == 6'd47;
                        if (shown == 6'd47) shown <= 6'd0;
                    end else begin
                        skip <= 1'b0;
                        gap <= 32'd0;
                        held <= header ? {first_charge, total, first_fault}
                                       : {2'd0, shown, show[67:48], show[47:36], show[35:28], show[27:8], show[7:0], show_charge, 4'd0};
                        sending <= 1'b1;
                    end
                end
            end
        end else begin
            line_out <= bit_index == 4'd0 ? 1'b0 : bit_index == 4'd9 ? 1'b1 : now[bit_index[2:0] - 3'd1];
            if (tick < LAST_TICK[15:0]) tick <= tick + 16'd1;
            else begin
                tick <= 16'd0;
                if (bit_index != 4'd9) bit_index <= bit_index + 4'd1;
                else begin
                    bit_index <= 4'd0;
                    if (char >= 5'd2) held <= {held[91:0], 4'd0};
                    if (char != 5'd26) char <= char + 5'd1;
                    else begin
                        char <= 5'd0;
                        sending <= 1'b0;
                        header <= 1'b0;
                        if (!header) begin
                            shown <= shown == 6'd47 ? 6'd0 : shown + 6'd1;
                            header <= shown == 6'd47;
                        end
                    end
                end
            end
        end
    end
endmodule
