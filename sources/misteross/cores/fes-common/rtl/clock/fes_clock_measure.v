// SPDX-License-Identifier: GPL-2.0-or-later
// Gate-windowed frequency counter for measuring an arbitrary asynchronous
// clock (meas_clk) against a known reference clock (ref_clk).
//
// Safe CDC design:
// - meas_clk runs only a free-running 32-bit binary counter with NO async reset.
// - A two-phase toggle handshake samples held_count cleanly into ref_clk once
//   per GATE_CYCLES window; the first sample primes prev_sample and subsequent
//   windows output the exact unsigned wrap-safe cycle difference.
// - If meas_clk is stopped when the next gate window closes, a watchdog sets
//   meas_alive=0 and freq_count=0 without wedging the handshake.
module fes_clock_measure #(
    parameter integer GATE_CYCLES = 100_000_000
) (
    input  wire        ref_clk,
    input  wire        ref_rst_n,
    input  wire        meas_clk,
    output reg  [31:0] freq_count,
    output reg         sample_valid,
    output reg  [7:0]  sample_seq,
    output reg         meas_alive
);
    localparam integer GATE_W = (GATE_CYCLES > 1) ? $clog2(GATE_CYCLES) : 1;
    localparam integer GATE_MINUS1 = GATE_CYCLES - 1;
    localparam [GATE_W-1:0] GATE_LAST = GATE_MINUS1[GATE_W-1:0];

    // -------------------------------------------------------------------------
    // Measured-clock domain (free-running, no reset paths from ref_clk)
    // -------------------------------------------------------------------------
    reg [31:0] meas_cnt = 32'd0;
    (* preserve, dont_merge *) reg [31:0] held_count = 32'd0;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] gate_sync = 2'b00;
    reg gate_prev_meas = 1'b0;
    reg ack_stage_meas = 1'b0;
    (* preserve, dont_merge *) reg ack_toggle_meas = 1'b0;

    always @(posedge meas_clk) begin
        meas_cnt  <= meas_cnt + 32'd1;
        gate_sync <= {gate_sync[0], gate_toggle_ref};
        if (gate_sync[1] != gate_prev_meas) begin
            held_count     <= meas_cnt;
            gate_prev_meas <= gate_sync[1];
            ack_stage_meas <= 1'b1;
        end else begin
            ack_stage_meas <= 1'b0;
        end
        // Delay toggle by 1 meas_clk cycle so held_count is stable on Q before ack leaves.
        if (ack_stage_meas)
            ack_toggle_meas <= ~ack_toggle_meas;
    end

    // -------------------------------------------------------------------------
    // Reference-clock domain
    // -------------------------------------------------------------------------
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] ack_sync = 2'b00;
    reg       ack_prev_ref = 1'b0;
    (* preserve, dont_merge *) reg gate_toggle_ref = 1'b0;
    reg       inflight_ref = 1'b0;
    reg       primed_ref = 1'b0;
    reg [31:0] prev_sample = 32'd0;
    reg [GATE_W-1:0] gate_cnt = {GATE_W{1'b0}};
    reg [31:0] captured = 32'd0;
    reg        capture_pending = 1'b0;

    wire [31:0] delta = captured - prev_sample;

    always @(posedge ref_clk or negedge ref_rst_n) begin
        if (!ref_rst_n) begin
            ack_sync        <= 2'b00;
            ack_prev_ref    <= 1'b0;
            gate_toggle_ref <= 1'b0;
            inflight_ref    <= 1'b0;
            primed_ref      <= 1'b0;
            prev_sample     <= 32'd0;
            gate_cnt        <= {GATE_W{1'b0}};
            captured        <= 32'd0;
            capture_pending <= 1'b0;
            freq_count      <= 32'd0;
            sample_valid    <= 1'b0;
            sample_seq      <= 8'd0;
            meas_alive      <= 1'b0;
        end else begin
            sample_valid    <= 1'b0;
            capture_pending <= 1'b0;
            ack_sync        <= {ack_sync[0], ack_toggle_meas};

            // Stage 1 on ack edge: capture held_count while held stable.
            if (ack_sync[1] != ack_prev_ref) begin
                ack_prev_ref    <= ack_sync[1];
                captured        <= held_count;
                capture_pending <= 1'b1;
                inflight_ref    <= 1'b0;
            end

            // Stage 2: compute delta one cycle after capturing.
            if (capture_pending) begin
                prev_sample <= captured;
                if (!primed_ref) begin
                    primed_ref <= 1'b1;
                end else begin
                    freq_count   <= delta;
                    meas_alive   <= (delta != 32'd0);
                    sample_valid <= 1'b1;
                    sample_seq   <= sample_seq + 8'd1;
                end
            end

            // Periodic gate window trigger + stopped-clock watchdog.
            if (gate_cnt == GATE_LAST) begin
                gate_cnt <= {GATE_W{1'b0}};
                if (!inflight_ref) begin
                    gate_toggle_ref <= ~gate_toggle_ref;
                    inflight_ref    <= 1'b1;
                end else begin
                    // Previous snapshot did not complete within a full gate period.
                    freq_count   <= 32'd0;
                    meas_alive   <= 1'b0;
                    sample_valid <= 1'b1;
                    sample_seq   <= sample_seq + 8'd1;
                    primed_ref   <= 1'b0;
                end
            end else begin
                gate_cnt <= gate_cnt + {{(GATE_W-1){1'b0}}, 1'b1};
            end
        end
    end
endmodule
