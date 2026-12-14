// SPDX-License-Identifier: GPL-2.0-or-later
// Agilex 5 HVIO I/O PLL Avalon-MM Dynamic Phase Shift (DPS) controller.
//
// Targets the direct HVIO core_avl_* interface enabled by gui_en_hvio_reconf=true.
// Uses production 32-bit word addressing (byte_offset >> 2) by default and
// honors Agilex 5 HVIO's 5-cycle transfer / 5-cycle idle framing:
//   - Write (5 cycles): bytes [7:0], [15:8], [23:16], [31:24], 0x00 commit.
//   - Read  (5 cycles): cycle 0 returns 0x00, cycles 1..4 return [7:0]..[31:24].
//   1. Wait for pll_locked (2-FF synced).
//   2. Write 32'h0000_0001 to ENABLE_RW (byte 0x10 -> word 0x04).
//   3. Read C_k (byte 0x5C + 4*COUNTER_INDEX -> word 0x17 + COUNTER_INDEX) once
//      to cache reserved/divider bits in shadow_word[31:0].
//   4. On each step_req, splice ONLY Phase Mux Preset [21:19] and Counter Preset
//      [18:11] into shadow_word and write back to C_k (no reset or recalibration),
//      plus a one-time post-step-1 readback into init_rd_raw[79:40].
module fes_dps_hvio_avl #(
    parameter integer COUNTER_INDEX        = 3,
    parameter         PRODUCTION_WORD_ADDR = 1'b1,
    parameter integer IDLE_CYCLES          = 5,
    parameter         C_DIV_MOD            = 1'b0
) (
    input  wire        clk,
    input  wire        rst_n,
    input  wire        pll_locked,
    input  wire        step_req,
    input  wire [2:0]  phase_mux,
    input  wire [7:0]  counter_preset,
    output reg         step_ack,
    output reg         init_done,
    output wire        busy,
    output reg  [31:0] shadow_word,
    (* preserve, dont_merge *) output reg  [31:0] init_shadow_word,
    (* preserve, dont_merge *) output reg  [79:0] init_rd_raw,
    output reg  [8:0]  core_avl_address,
    output reg         core_avl_read,
    output reg         core_avl_write,
    output reg  [7:0]  core_avl_writedata,
    input  wire [7:0]  core_avl_readdata
);
    localparam [8:0] BYTE_ENABLE_RW = 9'h010;
    localparam [8:0] BYTE_CK        = 9'h05C + (COUNTER_INDEX[8:0] << 2);
    localparam [8:0] ADDR_ENABLE_RW = PRODUCTION_WORD_ADDR ? (BYTE_ENABLE_RW >> 2) : BYTE_ENABLE_RW;
    localparam [8:0] ADDR_CK        = PRODUCTION_WORD_ADDR ? (BYTE_CK >> 2)        : BYTE_CK;

    localparam integer IDLE_MINUS1 = IDLE_CYCLES - 1;
    localparam [2:0] IDLE_LAST = IDLE_MINUS1[2:0];

    localparam [2:0] ST_WAIT_LOCK = 3'd0,
                     ST_WR_DATA   = 3'd1,
                     ST_RD_DATA   = 3'd2,
                     ST_IDLE_GAP  = 3'd3,
                     ST_READY     = 3'd4;

    localparam [1:0] PHASE_INIT_EN     = 2'd0,
                     PHASE_INIT_READ   = 2'd1,
                     PHASE_STEP        = 2'd2,
                     PHASE_VERIFY_READ = 2'd3;

    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] lock_sync = 2'b00;
    always @(posedge clk or negedge rst_n) begin
        if (!rst_n) lock_sync <= 2'b00;
        else        lock_sync <= {lock_sync[0], pll_locked};
    end
    wire locked_s = lock_sync[1];

    reg [2:0]  state = ST_WAIT_LOCK;
    reg [1:0]  op_phase = PHASE_INIT_EN;
    reg        verify_rd_done = 1'b0;
    reg [2:0]  cyc = 3'd0;
    reg [31:0] tx_word = 32'd0;
    reg [31:0] rx_word = 32'd0;

    assign busy = !init_done || (state != ST_READY);

    wire [7:0]  next_low_cnt = init_shadow_word[30:23] + counter_preset;
    wire [31:0] next_shadow  = C_DIV_MOD
        ? {init_shadow_word[31], next_low_cnt, init_shadow_word[22:0]}
        : {shadow_word[31:22], phase_mux, counter_preset, shadow_word[10:0]};

    always @(posedge clk or negedge rst_n) begin
        if (!rst_n) begin
            state              <= ST_WAIT_LOCK;
            op_phase           <= PHASE_INIT_EN;
            verify_rd_done     <= 1'b0;
            cyc                <= 3'd0;
            tx_word            <= 32'd0;
            rx_word            <= 32'd0;
            shadow_word        <= 32'd0;
            init_shadow_word   <= 32'd0;
            init_rd_raw        <= 80'd0;
            step_ack           <= 1'b0;
            init_done          <= 1'b0;
            core_avl_address   <= 9'd0;
            core_avl_read      <= 1'b0;
            core_avl_write     <= 1'b0;
            core_avl_writedata <= 8'd0;
        end else begin
            step_ack <= 1'b0;

            if (!locked_s && state != ST_WAIT_LOCK) begin
                state              <= ST_WAIT_LOCK;
                op_phase           <= PHASE_INIT_EN;
                verify_rd_done     <= 1'b0;
                cyc                <= 3'd0;
                init_done          <= 1'b0;
                core_avl_read      <= 1'b0;
                core_avl_write     <= 1'b0;
                core_avl_writedata <= 8'd0;
            end else begin
                case (state)
                    ST_WAIT_LOCK: begin
                        core_avl_read      <= 1'b0;
                        core_avl_write     <= 1'b0;
                        core_avl_writedata <= 8'd0;
                        init_done          <= 1'b0;
                        if (locked_s) begin
                            op_phase           <= PHASE_INIT_EN;
                            verify_rd_done     <= 1'b0;
                            tx_word            <= 32'h0000_0001;
                            core_avl_address   <= ADDR_ENABLE_RW;
                            core_avl_write     <= 1'b1;
                            core_avl_writedata <= 8'h01;
                            cyc                <= 3'd0;
                            state              <= ST_WR_DATA;
                        end
                    end

                    ST_WR_DATA: begin
                        core_avl_write <= 1'b1;
                        if (cyc == 3'd4) begin
                            core_avl_write     <= 1'b0;
                            core_avl_writedata <= 8'd0;
                            cyc                <= 3'd0;
                            state              <= ST_IDLE_GAP;
                        end else begin
                            cyc <= cyc + 3'd1;
                            case (cyc)
                                3'd0: core_avl_writedata <= tx_word[15:8];
                                3'd1: core_avl_writedata <= tx_word[23:16];
                                3'd2: core_avl_writedata <= tx_word[31:24];
                                default: core_avl_writedata <= 8'd0;
                            endcase
                        end
                    end

                    ST_RD_DATA: begin
                        core_avl_read <= 1'b1;
                        // Agilex 5 HVIO core_avl_read is 5 cycles: cyc 0 = 0x00, cyc 1..4 = [7:0]..[31:24].
                        if (op_phase == PHASE_INIT_READ) begin
                            case (cyc)
                                3'd0: init_rd_raw[7:0]   <= core_avl_readdata;
                                3'd1: init_rd_raw[15:8]  <= core_avl_readdata;
                                3'd2: init_rd_raw[23:16] <= core_avl_readdata;
                                3'd3: init_rd_raw[31:24] <= core_avl_readdata;
                                3'd4: init_rd_raw[39:32] <= core_avl_readdata;
                                default: ;
                            endcase
                            case (cyc)
                                3'd1: rx_word[7:0]   <= core_avl_readdata;
                                3'd2: rx_word[15:8]  <= core_avl_readdata;
                                3'd3: rx_word[23:16] <= core_avl_readdata;
                                3'd4: rx_word[31:24] <= core_avl_readdata;
                                default: ;
                            endcase
                        end else if (op_phase == PHASE_VERIFY_READ) begin
                            case (cyc)
                                3'd0: init_rd_raw[47:40] <= core_avl_readdata;
                                3'd1: init_rd_raw[55:48] <= core_avl_readdata;
                                3'd2: init_rd_raw[63:56] <= core_avl_readdata;
                                3'd3: init_rd_raw[71:64] <= core_avl_readdata;
                                3'd4: init_rd_raw[79:72] <= core_avl_readdata;
                                default: ;
                            endcase
                        end
                        if (cyc == 3'd4) begin
                            if (op_phase == PHASE_INIT_READ) begin
                                shadow_word      <= {core_avl_readdata, rx_word[23:0]};
                                init_shadow_word <= {core_avl_readdata, rx_word[23:0]};
                            end
                            core_avl_read <= 1'b0;
                            cyc           <= 3'd0;
                            state         <= ST_IDLE_GAP;
                        end else begin
                            cyc <= cyc + 3'd1;
                        end
                    end

                    ST_IDLE_GAP: begin
                        core_avl_read      <= 1'b0;
                        core_avl_write     <= 1'b0;
                        core_avl_writedata <= 8'd0;
                        if (cyc == IDLE_LAST) begin
                            cyc <= 3'd0;
                            case (op_phase)
                                PHASE_INIT_EN: begin
                                    op_phase         <= PHASE_INIT_READ;
                                    core_avl_address <= ADDR_CK;
                                    core_avl_read    <= 1'b1;
                                    state            <= ST_RD_DATA;
                                end
                                PHASE_INIT_READ: begin
                                    op_phase  <= PHASE_STEP;
                                    init_done <= 1'b1;
                                    state     <= ST_READY;
                                end
                                PHASE_STEP: begin
                                    if (!verify_rd_done && !C_DIV_MOD) begin
                                        op_phase         <= PHASE_VERIFY_READ;
                                        core_avl_address <= ADDR_CK;
                                        core_avl_read    <= 1'b1;
                                        state            <= ST_RD_DATA;
                                    end else begin
                                        step_ack <= 1'b1;
                                        state    <= ST_READY;
                                    end
                                end
                                PHASE_VERIFY_READ: begin
                                    verify_rd_done <= 1'b1;
                                    op_phase       <= PHASE_STEP;
                                    step_ack       <= 1'b1;
                                    state          <= ST_READY;
                                end
                                default: begin
                                    step_ack <= 1'b1;
                                    state    <= ST_READY;
                                end
                            endcase
                        end else begin
                            cyc <= cyc + 3'd1;
                        end
                    end

                    ST_READY: begin
                        core_avl_read      <= 1'b0;
                        core_avl_write     <= 1'b0;
                        core_avl_writedata <= 8'd0;
                        if (step_req && !step_ack) begin
                            shadow_word        <= next_shadow;
                            tx_word            <= next_shadow;
                            core_avl_address   <= ADDR_CK;
                            core_avl_write     <= 1'b1;
                            core_avl_writedata <= next_shadow[7:0];
                            cyc                <= 3'd0;
                            op_phase           <= PHASE_STEP;
                            state              <= ST_WR_DATA;
                        end
                    end

                    default: begin
                        state <= ST_WAIT_LOCK;
                    end
                endcase
            end
        end
    end
endmodule
