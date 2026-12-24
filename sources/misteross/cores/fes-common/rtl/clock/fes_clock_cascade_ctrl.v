// SPDX-License-Identifier: GPL-2.0-or-later
// Sequencer for two cascaded Agilex 5 integer IOPLLs using core clock routing.
// Releases upstream PLL1 reset, waits for LOCK_SETTLE_CYCLES of stable lock,
// holds settled calibration-status output pll2_permit_cal for CAL_SETTLE_CYCLES
// before releasing PLL2 reset, and tracks lock loss cleanly. Note: Agilex 5
// (tennm_ph2_iopll, Error 20181) requires downstream .permit_cal to wire
// structurally to upstream .locked, so wire .permit_cal(pll1_locked) directly
// in the board wrapper while this sequencer gates pll2_rst and cascade_locked.
module fes_clock_cascade_ctrl #(
    parameter integer LOCK_SETTLE_CYCLES = 64,
    parameter integer CAL_SETTLE_CYCLES  = 64
) (
    input  wire       ref_clk,
    input  wire       rst_n,
    input  wire       pll1_locked,
    input  wire       pll2_locked,
    output reg        pll1_rst,
    output reg        pll2_permit_cal,
    output reg        pll2_rst,
    output reg        cascade_locked,
    output reg  [7:0] lock_loss_count,
    // SCRATCH: one flag per state, and the first PLL's lock in ref_clk.
    output wire [4:0] diag_state,
    output wire       diag_lock1
);
    localparam integer SETTLE_MAX = (LOCK_SETTLE_CYCLES > CAL_SETTLE_CYCLES)
                                  ? LOCK_SETTLE_CYCLES : CAL_SETTLE_CYCLES;
    localparam integer CNT_W = (SETTLE_MAX > 1) ? $clog2(SETTLE_MAX + 1) : 1;

    localparam [2:0] ST_RESET_PLL1     = 3'd0,
                     ST_WAIT_PLL1_LOCK = 3'd1,
                     ST_PERMIT_CAL     = 3'd2,
                     ST_WAIT_PLL2_LOCK = 3'd3,
                     ST_LOCKED         = 3'd4;

    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] rst_sync = 2'b00;
    always @(posedge ref_clk or negedge rst_n) begin
        if (!rst_n) rst_sync <= 2'b00;
        else        rst_sync <= {rst_sync[0], 1'b1};
    end
    wire sync_rst_n = rst_sync[1];

    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] pll1_lock_sync = 2'b00;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] pll2_lock_sync = 2'b00;
    always @(posedge ref_clk or negedge sync_rst_n) begin
        if (!sync_rst_n) begin
            pll1_lock_sync <= 2'b00;
            pll2_lock_sync <= 2'b00;
        end else begin
            pll1_lock_sync <= {pll1_lock_sync[0], pll1_locked};
            pll2_lock_sync <= {pll2_lock_sync[0], pll2_locked};
        end
    end

    wire lock1 = pll1_lock_sync[1];
    wire lock2 = pll2_lock_sync[1];

    reg [2:0]       state = ST_RESET_PLL1;
    reg [CNT_W-1:0] wait_cnt = {CNT_W{1'b0}};
    reg             was_locked = 1'b0;
    assign diag_state = {state == ST_LOCKED, state == ST_WAIT_PLL2_LOCK, state == ST_PERMIT_CAL,
                         state == ST_WAIT_PLL1_LOCK, state == ST_RESET_PLL1};
    assign diag_lock1 = lock1;

    localparam integer LOCK_MINUS1 = LOCK_SETTLE_CYCLES - 1;
    localparam integer CAL_MINUS1  = CAL_SETTLE_CYCLES - 1;
    localparam integer RST_MINUS1  = 3;
    localparam [CNT_W-1:0] LOCK_TARGET = LOCK_MINUS1[CNT_W-1:0];
    localparam [CNT_W-1:0] CAL_TARGET  = CAL_MINUS1[CNT_W-1:0];
    localparam [CNT_W-1:0] RST_TARGET  = RST_MINUS1[CNT_W-1:0];

    always @(posedge ref_clk or negedge sync_rst_n) begin
        if (!sync_rst_n) begin
            state           <= ST_RESET_PLL1;
            wait_cnt        <= {CNT_W{1'b0}};
            pll1_rst        <= 1'b1;
            pll2_permit_cal <= 1'b0;
            pll2_rst        <= 1'b1;
            cascade_locked  <= 1'b0;
            lock_loss_count <= 8'd0;
            was_locked      <= 1'b0;
        end else begin
            case (state)
                ST_RESET_PLL1: begin
                    pll1_rst        <= 1'b1;
                    pll2_permit_cal <= 1'b0;
                    pll2_rst        <= 1'b1;
                    cascade_locked  <= 1'b0;
                    if (wait_cnt == RST_TARGET) begin
                        wait_cnt <= {CNT_W{1'b0}};
                        state    <= ST_WAIT_PLL1_LOCK;
                    end else begin
                        wait_cnt <= wait_cnt + {{(CNT_W-1){1'b0}}, 1'b1};
                    end
                end

                ST_WAIT_PLL1_LOCK: begin
                    pll1_rst        <= 1'b0;
                    pll2_permit_cal <= 1'b0;
                    pll2_rst        <= 1'b1;
                    cascade_locked  <= 1'b0;
                    if (!lock1) begin
                        wait_cnt <= {CNT_W{1'b0}};
                    end else if (wait_cnt == LOCK_TARGET) begin
                        wait_cnt <= {CNT_W{1'b0}};
                        state    <= ST_PERMIT_CAL;
                    end else begin
                        wait_cnt <= wait_cnt + {{(CNT_W-1){1'b0}}, 1'b1};
                    end
                end

                ST_PERMIT_CAL: begin
                    pll1_rst        <= 1'b0;
                    pll2_permit_cal <= 1'b1;
                    pll2_rst        <= 1'b1;
                    cascade_locked  <= 1'b0;
                    if (!lock1) begin
                        wait_cnt <= {CNT_W{1'b0}};
                        state    <= ST_WAIT_PLL1_LOCK;
                    end else if (wait_cnt == CAL_TARGET) begin
                        wait_cnt <= {CNT_W{1'b0}};
                        state    <= ST_WAIT_PLL2_LOCK;
                    end else begin
                        wait_cnt <= wait_cnt + {{(CNT_W-1){1'b0}}, 1'b1};
                    end
                end

                ST_WAIT_PLL2_LOCK: begin
                    pll1_rst        <= 1'b0;
                    pll2_permit_cal <= 1'b1;
                    pll2_rst        <= 1'b0;
                    cascade_locked  <= 1'b0;
                    if (!lock1) begin
                        wait_cnt        <= {CNT_W{1'b0}};
                        pll2_permit_cal <= 1'b0;
                        pll2_rst        <= 1'b1;
                        state           <= ST_WAIT_PLL1_LOCK;
                    end else if (!lock2) begin
                        wait_cnt <= {CNT_W{1'b0}};
                    end else if (wait_cnt == LOCK_TARGET) begin
                        wait_cnt       <= {CNT_W{1'b0}};
                        cascade_locked <= 1'b1;
                        was_locked     <= 1'b1;
                        state          <= ST_LOCKED;
                    end else begin
                        wait_cnt <= wait_cnt + {{(CNT_W-1){1'b0}}, 1'b1};
                    end
                end

                ST_LOCKED: begin
                    pll1_rst <= 1'b0;
                    if (!lock1 || !lock2) begin
                        cascade_locked <= 1'b0;
                        pll2_rst       <= 1'b1;
                        wait_cnt       <= {CNT_W{1'b0}};
                        if (was_locked && lock_loss_count != 8'hFF)
                            lock_loss_count <= lock_loss_count + 8'd1;
                        if (!lock1) begin
                            pll2_permit_cal <= 1'b0;
                            state           <= ST_WAIT_PLL1_LOCK;
                        end else begin
                            pll2_permit_cal <= 1'b1;
                            state           <= ST_PERMIT_CAL;
                        end
                    end else begin
                        pll2_permit_cal <= 1'b1;
                        pll2_rst        <= 1'b0;
                        cascade_locked  <= 1'b1;
                    end
                end

                default: begin
                    state <= ST_RESET_PLL1;
                end
            endcase
        end
    end
endmodule
