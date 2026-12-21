// SPDX-License-Identifier: GPL-2.0-or-later
// Single-port write-only 128-bit HPS DDR window boundary and reset hold for DE25
// raw-frame capture cores (`fes.fabric.de25-hps-window` 1.0).
//
// Zero-based window byte offset {p0_address, 4'b0} is bounded against
// GRANT_BYTES under grant_valid, rebased by adding grant_base[31:12], and sent
// through fes_hps_ddr_guard so a held burst finishes cleanly with byte enables
// cleared before `window_idle` asserts. Outstanding write bursts are capped at
// MAX_OUTSTANDING_WRITES (default 12 < bridge maximumPendingWriteTransactions=16)
// and gated only at burst start.
module fes_de25_hps_window_capture #(
    parameter [31:0] GRANT_BYTES = 32'h10000000,
    parameter integer MAX_OUTSTANDING_WRITES = 12
) (
    input  wire         reset_n,
    input  wire         hold,
    input  wire         grant_valid,
    input  wire [31:0]  grant_base,
    input  wire         fault_clear,
    output wire [2:0]   fault_port,
    output wire         fault_no_grant,
    output wire         fault_outside,
    input  wire         p0_clk,
    output wire         p0_reset,
    output wire         p0_drained,
    input  wire [27:0]  p0_address,
    input  wire [7:0]   p0_burstcount,
    output wire         p0_waitrequest,
    input  wire         p0_write,
    input  wire [127:0] p0_writedata,
    input  wire [15:0]  p0_byteenable,
    output wire [31:0]  win_address,
    output wire [7:0]   win_burstcount,
    output wire         win_read,
    output wire         win_write,
    output wire [127:0] win_writedata,
    output wire [15:0]  win_byteenable,
    input  wire         win_waitrequest,
    input  wire         win_writeresponsevalid,
    output wire         window_idle
);
    (* async_reg = "true" *) reg [1:0] p0_hold_sync = 2'b11;
    (* preserve, dont_merge *) reg p0_local_reset = 1'b1;
    always @(posedge p0_clk or negedge reset_n)
        if (!reset_n) p0_local_reset <= 1'b1;
        else p0_local_reset <= 1'b0;

    always @(posedge p0_clk) p0_hold_sync <= p0_local_reset ? 2'b11 : {p0_hold_sync[0], hold};
    assign p0_reset = p0_local_reset || p0_hold_sync[1];

    wire [27:0] g0_address;
    wire [7:0]  g0_burstcount;
    wire        g0_write;
    wire [127:0] g0_writedata;
    wire [15:0] g0_byteenable;
    wire        g0_waitrequest;
    wire        unused_read_unused, unused_rvalid;
    wire [127:0] unused_rdata;

    fes_hps_ddr_guard #(.DATA_W(128), .ADDR_W(28)) port0 (
        .clk(p0_clk),
`ifdef FES_HPS_DDR_GUARD_RESET
        .reset(p0_local_reset),
`endif
        .hold(p0_reset),
        .drained(p0_drained),
        .address(p0_address),
        .burstcount(p0_burstcount),
        .waitrequest(p0_waitrequest),
        .readdata(unused_rdata),
        .readdatavalid(unused_rvalid),
        .read(1'b0),
        .writedata(p0_writedata),
        .byteenable(p0_byteenable),
        .write(p0_write),
        .m_address(g0_address),
        .m_burstcount(g0_burstcount),
        .m_waitrequest(g0_waitrequest),
        .m_readdata(128'd0),
        .m_readdatavalid(1'b0),
        .m_read(unused_read_unused),
        .m_writedata(g0_writedata),
        .m_byteenable(g0_byteenable),
        .m_write(g0_write)
    );
    wire unused_guard_outs = ^{unused_read_unused, unused_rvalid, unused_rdata};

    // Zero-based byte offset and burst end check.
    wire [32:0] o0 = {1'b0, g0_address, 4'b0000};
    wire [33:0] e0 = {1'b0, o0} + {22'd0, g0_burstcount, 4'b0000};
    wire        g0_ok = !p0_local_reset && grant_valid && !o0[32] && (e0 <= {2'b0, GRANT_BYTES});

    reg [7:0] burst_rem = 8'd0;
    reg [4:0] pending_writes = 5'd0;
    wire      burst_active = (burst_rem != 8'd0);
    wire      stall_new_burst = !burst_active && (pending_writes >= MAX_OUTSTANDING_WRITES[4:0]);

    assign win_read = 1'b0;
    assign win_address = {grant_base[31:12] + o0[31:12], o0[11:0]};
    assign win_burstcount = g0_burstcount;
    assign win_writedata = g0_writedata;
    assign win_byteenable = g0_byteenable;
    assign win_write = g0_write && g0_ok && !stall_new_burst;
    assign g0_waitrequest = win_waitrequest || !g0_ok || stall_new_burst;

    wire unused_base = ^grant_base[11:0];
    wire beat_accepted = win_write && !win_waitrequest;
    wire burst_finishing = beat_accepted && (burst_active ? (burst_rem == 8'd1) : (g0_burstcount == 8'd1));

    always @(posedge p0_clk or negedge reset_n) begin
        if (!reset_n) begin
            burst_rem <= 8'd0;
            pending_writes <= 5'd0;
        end else if (p0_local_reset) begin
            burst_rem <= 8'd0;
            pending_writes <= 5'd0;
        end else begin
            if (beat_accepted) begin
                if (!burst_active) burst_rem <= g0_burstcount - 8'd1;
                else burst_rem <= burst_rem - 8'd1;
            end
            pending_writes <= pending_writes + {4'd0, burst_finishing} - {4'd0, win_writeresponsevalid};
        end
    end

    wire bad0 = g0_write && !g0_ok;
    reg [2:0] port_fault = 3'b000;
    reg       no_grant = 1'b0;
    reg       outside = 1'b0;
    always @(posedge p0_clk or negedge reset_n) begin
        if (!reset_n) begin
            port_fault <= 3'b000;
            no_grant <= 1'b0;
            outside <= 1'b0;
        end else if (fault_clear) begin
            port_fault <= 3'b000;
            no_grant <= 1'b0;
            outside <= 1'b0;
        end else if (port_fault == 3'b000 && bad0) begin
            port_fault <= 3'b001;
            no_grant <= !grant_valid;
            outside <= grant_valid;
        end
    end

    assign fault_port = port_fault;
    assign fault_no_grant = no_grant;
    assign fault_outside = outside;
    assign window_idle = p0_drained && !burst_active && (pending_writes == 5'd0);
endmodule

// HPS reset forces a hold even with the machine clock stopped. Hold resets on
// asynchronous reset and release once grant_valid, execution_held, and
// ports_held all assert cleanly in machine_clk.
module fes_de25_window_reset_hold #(
    parameter integer COPIES = 1
) (
    input  wire              clk,
    input  wire              machine_reset_n,
    input  wire              grant_valid,
    input  wire              execution_held,
    input  wire              ports_held,
    output wire [COPIES-1:0] held
);
    for (genvar n = 0; n < COPIES; n = n + 1) begin : local_hold
        (* preserve, dont_merge *) reg held_reg = 1'b1;
        always @(posedge clk or negedge machine_reset_n)
            if (!machine_reset_n) held_reg <= 1'b1;
            else if (grant_valid && execution_held && ports_held) held_reg <= 1'b0;
        assign held[n] = held_reg;
    end
endmodule
