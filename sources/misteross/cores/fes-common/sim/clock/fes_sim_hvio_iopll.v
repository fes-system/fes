// SPDX-License-Identifier: GPL-2.0-or-later
// Behavioral model and strict protocol checker for the Agilex 5 HVIO I/O PLL
// core_avl_* dynamic reconfiguration interface (production word addressing).
// With ALLOW_FULL_RECONFIG it also checks the order of Altera's Agilex 5 Clocking
// and PLL User Guide (813671, 6.2.2) for N or M changes: calibration statuses
// cleared before the counters are written (error 11), a reset pulse after the
// counters and before recalibration is permitted (error 12), recalibration
// requested only while permitted and out of reset (error 13), and the permit
// withdrawn before the next counter write (error 11).
// lose_at makes one write get lost. From there to the next recalibration request
// that the PLL takes, what the PLL would ignore has no effect and is no error, and
// the bridge may work on a PLL that is not locked.
module fes_sim_hvio_iopll #(
    parameter integer COUNTER_INDEX        = 3,
    parameter [7:0]   INIT_HIGH_CNT        = 8'd42,
    parameter [7:0]   INIT_LOW_CNT         = 8'd41,
    parameter         INIT_ODD             = 1'b1,
    parameter         PRODUCTION_WORD_ADDR = 1'b1,
    parameter         ALLOW_FULL_RECONFIG  = 1'b0,
    parameter         ALLOW_UNLOCKED_INIT  = 1'b0,
    parameter integer RELOCK_CYCLES        = 12,
    // Like the DE25's HVIO, the core_avl interface ignores writes and reads
    // all ones until this many cycles after the first lock.
    parameter integer READY_CYCLES         = 0
) (
    input  wire        core_avl_clk,
    input  wire        rst_n,
    input  wire        locked,
    input  wire [8:0]  core_avl_address,
    input  wire        core_avl_read,
    input  wire        core_avl_write,
    input  wire [7:0]  core_avl_writedata,
    output reg  [7:0]  core_avl_readdata,
    input  wire [15:0] lose_at,      // the write that gets lost, as writes_seen numbers it; 0 = none
    output reg  [15:0] writes_seen,
    output reg         rw_enabled,
    output wire [2:0]  cur_phase_mux,
    output wire [7:0]  cur_counter_preset,
    output wire [31:0] cur_shadow,
    output reg  [31:0] write_count,
    output reg         protocol_error,
    output reg  [3:0]  last_error_code,

    // Full reconfiguration observability (optional when ALLOW_FULL_RECONFIG=1)
    output reg         sim_locked,
    output reg  [31:0] cur_mn_reg,
    output wire [31:0] cur_c0_reg,
    output wire [31:0] cur_c1_reg,
    output wire [31:0] cur_c2_reg,
    output reg  [31:0] recal_en_reg,
    output reg  [31:0] cal_stat_reg,
    output reg  [31:0] pll_rst_reg,
    output reg  [31:0] cal_req_reg,
    output reg  [15:0] reset_count,
    output reg  [15:0] recal_count
);
    function [8:0] hvio_addr;
        input [8:0] byte_off;
        begin
            hvio_addr = PRODUCTION_WORD_ADDR ? (byte_off >> 2) : byte_off;
        end
    endfunction

    localparam [8:0] ADDR_ENABLE_RW = hvio_addr(9'h010);
    // N and M share one word (813671 Table 21). Any other address, 0x3C
    // included, is not a divide register: a write there is error 8.
    localparam [8:0] ADDR_MN        = hvio_addr(9'h040);
    localparam [8:0] ADDR_RECAL_EN  = hvio_addr(9'h048);
    localparam [8:0] ADDR_CAL_STAT  = hvio_addr(9'h058);
    localparam [8:0] ADDR_C0        = hvio_addr(9'h05C);
    localparam [8:0] ADDR_C6        = hvio_addr(9'h074);
    localparam [8:0] ADDR_CK        = hvio_addr(9'h05C + (COUNTER_INDEX[8:0] << 2));
    localparam [8:0] ADDR_PLL_RST   = hvio_addr(9'h080);
    localparam [8:0] ADDR_CAL_REQ   = hvio_addr(9'h088);

    // Include realistic reserved/non-phase bits so shadow preservation is tested.
    localparam [31:0] INITIAL_CK_REG = {
        INIT_ODD,          // [31]
        INIT_LOW_CNT,      // [30:23]
        1'b1,              // [22] reserved test pattern
        3'd0,              // [21:19] phase_mux
        8'd1,              // [18:11] counter_preset
        2'b10,             // [10:9] reserved test pattern
        1'b0,              // [8] bypass
        INIT_HIGH_CNT      // [7:0]
    };
    // M bypass=0 [31], reserved [30:29]=01, M total=21 [28:20], reserved [19:18]=10,
    // N odd=0 [17], low=1 [16:9], bypass=0 [8], high=1 [7:0] (N=2)
    localparam [31:0] INITIAL_MN_REG = 32'h2158_0201;

    reg [31:0] c_regs [0:6];
    integer c_init_i;
    initial begin
        for (c_init_i = 0; c_init_i < 7; c_init_i = c_init_i + 1) begin
            c_regs[c_init_i] = INITIAL_CK_REG;
        end
        cur_mn_reg      = INITIAL_MN_REG;
        cal_stat_reg    = 32'h0020_0080;
    end
    assign cur_shadow         = c_regs[COUNTER_INDEX];
    assign cur_phase_mux      = c_regs[COUNTER_INDEX][21:19];
    assign cur_counter_preset = c_regs[COUNTER_INDEX][18:11];
    assign cur_c0_reg         = c_regs[0];
    assign cur_c1_reg         = c_regs[1];
    assign cur_c2_reg         = c_regs[2];

    reg        active_wr     = 1'b0;
    reg        active_rd     = 1'b0;
    reg [8:0]  latched_addr  = 9'd0;
    reg [3:0]  xfer_cyc      = 4'd0;
    reg [31:0] wr_accum      = 32'd0;
    reg [31:0] rd_latch      = 32'd0;
    reg [7:0]  idle_cyc      = 8'd0;
    reg        seen_xfer     = 1'b0;
    reg        relock_pending = 1'b0;
    reg [7:0]  relock_cnt     = 8'd0;
    reg        internal_unlock = 1'b0;
    reg        mn_written      = 1'b0; // N/M written, reset pulse not yet seen
    reg        mn_reset_done   = 1'b0; // reset pulsed since the N/M write
    reg [15:0] ready_cnt       = 16'd0;
    reg        xfer_dummy      = 1'b0; // this transfer started before the interface was ready
    reg        write_lost      = 1'b0; // a write got lost, and no recalibration was taken since
    localparam [15:0] READY_LIMIT = READY_CYCLES[15:0];
    wire       avl_ready       = ready_cnt == READY_LIMIT; // counts up to the limit and stops

    wire       locked_eff = locked && !internal_unlock;

    wire [8:0] rd_c_diff    = core_avl_address - ADDR_C0;
    wire [8:0] wr_c_diff    = latched_addr - ADDR_C0;
    wire [2:0] rd_c_idx_w   = PRODUCTION_WORD_ADDR ? rd_c_diff[2:0] : rd_c_diff[4:2];
    wire [2:0] wr_c_idx_w   = PRODUCTION_WORD_ADDR ? wr_c_diff[2:0] : wr_c_diff[4:2];
    wire       rd_is_c_addr = PRODUCTION_WORD_ADDR
        ? ((core_avl_address >= ADDR_C0) && (core_avl_address <= ADDR_C6))
        : ((core_avl_address >= 9'h05C) && (core_avl_address <= 9'h074) && (core_avl_address[1:0] == 2'b00));
    wire       wr_is_c_addr = PRODUCTION_WORD_ADDR
        ? ((latched_addr >= ADDR_C0) && (latched_addr <= ADDR_C6))
        : ((latched_addr >= 9'h05C) && (latched_addr <= 9'h074) && (latched_addr[1:0] == 2'b00));

    task automatic flag_error(input [3:0] code);
        begin
            protocol_error  <= 1'b1;
            last_error_code <= code;
        end
    endtask

    always @* begin
        core_avl_readdata = 8'h00;
        if (active_rd) begin
            case (xfer_cyc)
                4'd1: core_avl_readdata = rd_latch[7:0];
                4'd2: core_avl_readdata = rd_latch[15:8];
                4'd3: core_avl_readdata = rd_latch[23:16];
                4'd4: core_avl_readdata = rd_latch[31:24];
                default: core_avl_readdata = 8'h00;
            endcase
        end
    end

    always @(posedge core_avl_clk or negedge rst_n) begin
        if (!rst_n) begin
            for (c_init_i = 0; c_init_i < 7; c_init_i = c_init_i + 1) begin
                c_regs[c_init_i] <= INITIAL_CK_REG;
            end
            cur_mn_reg      <= INITIAL_MN_REG;
            recal_en_reg    <= 32'h0000_0000;
            cal_stat_reg    <= 32'h0020_0080; // sticky cal bits set before clear
            pll_rst_reg     <= 32'h0000_0000;
            cal_req_reg     <= 32'h0000_0000;
            reset_count     <= 16'd0;
            recal_count     <= 16'd0;
            sim_locked      <= 1'b0;
            internal_unlock <= 1'b0;
            relock_pending  <= 1'b0;
            relock_cnt      <= 8'd0;
            mn_written      <= 1'b0;
            mn_reset_done   <= 1'b0;
            ready_cnt       <= 16'd0;
            xfer_dummy      <= 1'b0;
            write_lost      <= 1'b0;
            writes_seen     <= 16'd0;
            rw_enabled      <= 1'b0;
            write_count     <= 32'd0;
            protocol_error  <= 1'b0;
            last_error_code <= 4'd0;
            active_wr       <= 1'b0;
            active_rd       <= 1'b0;
            latched_addr    <= 9'd0;
            xfer_cyc        <= 4'd0;
            wr_accum        <= 32'd0;
            rd_latch        <= 32'd0;
            idle_cyc        <= 8'd0;
            seen_xfer       <= 1'b0;
        end else begin
            sim_locked <= locked_eff;
            if ((locked_eff || ALLOW_UNLOCKED_INIT) && !avl_ready) ready_cnt <= ready_cnt + 16'd1;

            if (relock_pending) begin
                if (relock_cnt >= RELOCK_CYCLES[7:0] - 8'd1) begin
                    relock_pending  <= 1'b0;
                    internal_unlock <= 1'b0;
                    cal_stat_reg    <= cal_stat_reg | 32'h0020_0080; // calibration sets its statuses again
                end else begin
                    relock_cnt <= relock_cnt + 8'd1;
                end
            end

            if (core_avl_read && core_avl_write)
                flag_error(4'd1);

            if (!active_wr && !active_rd) begin
                if (core_avl_write || core_avl_read) begin
                    if (seen_xfer && idle_cyc < 8'd5)
                        flag_error(4'd2);
                    if (!locked_eff && !(ALLOW_FULL_RECONFIG &&
                            (ALLOW_UNLOCKED_INIT || write_lost ||
                             (core_avl_address == ADDR_PLL_RST) ||
                             (core_avl_address == ADDR_RECAL_EN) ||
                             (core_avl_address == ADDR_CAL_REQ))))
                        flag_error(4'd3);
                    latched_addr <= core_avl_address;
                    xfer_dummy   <= !avl_ready;
                    xfer_cyc     <= 4'd1;
                    seen_xfer    <= 1'b1;
                    idle_cyc     <= 8'd0;
                    if (core_avl_write) begin
                        active_wr <= 1'b1;
                        wr_accum  <= {24'd0, core_avl_writedata};
                    end else begin
                        active_rd <= 1'b1;
                        if (!avl_ready)
                            rd_latch <= 32'hFFFF_FFFF;
                        else if (core_avl_address == ADDR_ENABLE_RW)
                            rd_latch <= {31'd0, rw_enabled};
                        else if (ALLOW_FULL_RECONFIG && (core_avl_address == ADDR_MN))
                            rd_latch <= cur_mn_reg;
                        else if (ALLOW_FULL_RECONFIG && (core_avl_address == ADDR_RECAL_EN))
                            rd_latch <= recal_en_reg;
                        else if (ALLOW_FULL_RECONFIG && (core_avl_address == ADDR_CAL_STAT))
                            rd_latch <= cal_stat_reg;
                        else if (ALLOW_FULL_RECONFIG && (core_avl_address == ADDR_PLL_RST))
                            rd_latch <= pll_rst_reg;
                        else if (ALLOW_FULL_RECONFIG && (core_avl_address == ADDR_CAL_REQ))
                            rd_latch <= cal_req_reg;
                        else if (ALLOW_FULL_RECONFIG && rd_is_c_addr)
                            rd_latch <= c_regs[rd_c_idx_w];
                        else if (core_avl_address == ADDR_CK)
                            rd_latch <= c_regs[COUNTER_INDEX];
                        else
                            rd_latch <= 32'd0;
                    end
                end else if (idle_cyc != 8'hFF) begin
                    idle_cyc <= idle_cyc + 8'd1;
                end
            end else if (active_wr) begin
                if (!core_avl_write) begin
                    flag_error(4'd5);
                    active_wr <= 1'b0;
                end else begin
                    if (core_avl_address != latched_addr)
                        flag_error(4'd6);
                    case (xfer_cyc)
                        4'd1: wr_accum[15:8]  <= core_avl_writedata;
                        4'd2: wr_accum[23:16] <= core_avl_writedata;
                        4'd3: wr_accum[31:24] <= core_avl_writedata;
                        4'd4: begin
                            active_wr   <= 1'b0;
                            writes_seen <= writes_seen + 16'd1;
                            if (xfer_dummy) begin
                                // ignored: the interface was not ready yet
                            end else if (writes_seen + 16'd1 == lose_at) begin
                                write_lost <= 1'b1;
                            end else if (latched_addr == ADDR_ENABLE_RW) begin
                                rw_enabled <= wr_accum[0];
                            end else if (write_lost && !rw_enabled) begin
                                // ignored: the enable write is the one that got lost
                            end else if ((latched_addr == ADDR_CK) || (ALLOW_FULL_RECONFIG && wr_is_c_addr)) begin
                                if (!rw_enabled)
                                    flag_error(4'd7);
                                c_regs[ALLOW_FULL_RECONFIG ? wr_c_idx_w : COUNTER_INDEX[2:0]] <= wr_accum;
                                write_count <= write_count + 32'd1;
                            end else if (ALLOW_FULL_RECONFIG && (latched_addr == ADDR_MN)) begin
                                if (!rw_enabled) flag_error(4'd7);
                                if (((cal_stat_reg & 32'h0020_0080) != 32'd0) || recal_en_reg[14]) flag_error(4'd11);
                                mn_written    <= 1'b1;
                                mn_reset_done <= 1'b0;
                                cur_mn_reg  <= wr_accum;
                                write_count <= write_count + 32'd1;
                            end else if (ALLOW_FULL_RECONFIG && (latched_addr == ADDR_RECAL_EN)) begin
                                if (!rw_enabled) flag_error(4'd7);
                                if (wr_accum[14] && !recal_en_reg[14] && mn_written && !mn_reset_done && !write_lost) flag_error(4'd12);
                                recal_en_reg <= wr_accum;
                            end else if (ALLOW_FULL_RECONFIG && (latched_addr == ADDR_CAL_STAT)) begin
                                if (!rw_enabled) flag_error(4'd7);
                                cal_stat_reg <= wr_accum;
                            end else if (ALLOW_FULL_RECONFIG && (latched_addr == ADDR_PLL_RST)) begin
                                if (!rw_enabled) flag_error(4'd7);
                                if (pll_rst_reg[2] && !wr_accum[2] && mn_written) begin
                                    mn_reset_done <= 1'b1;
                                end
                                if (!pll_rst_reg[2] && wr_accum[2]) begin
                                    reset_count     <= reset_count + 16'd1;
                                    internal_unlock <= 1'b1;
                                    relock_pending  <= 1'b0;
                                end
                                pll_rst_reg <= wr_accum;
                            end else if (ALLOW_FULL_RECONFIG && (latched_addr == ADDR_CAL_REQ)) begin
                                if (!rw_enabled) flag_error(4'd7);
                                if (wr_accum[11] && write_lost && (!recal_en_reg[14] || pll_rst_reg[2])) begin
                                    // ignored: not permitted, or still in reset
                                end else if (wr_accum[11]) begin
                                    if (!recal_en_reg[14] || pll_rst_reg[2] || (mn_written && !mn_reset_done && !write_lost)) flag_error(4'd13);
                                    mn_written     <= 1'b0;
                                    mn_reset_done  <= 1'b0;
                                    write_lost     <= 1'b0;
                                    recal_count    <= recal_count + 16'd1;
                                    relock_pending <= 1'b1;
                                    relock_cnt     <= 8'd0;
                                end
                                cal_req_reg <= wr_accum;
                            end else begin
                                flag_error(4'd8);
                            end
                        end
                        default: flag_error(4'd9);
                    endcase
                    xfer_cyc <= xfer_cyc + 4'd1;
                end
            end else if (active_rd) begin
                if (!core_avl_read) begin
                    flag_error(4'd10);
                    active_rd <= 1'b0;
                end else begin
                    if (core_avl_address != latched_addr)
                        flag_error(4'd6);
                    if (xfer_cyc == 4'd4)
                        active_rd <= 1'b0;
                    xfer_cyc <= xfer_cyc + 4'd1;
                end
            end
        end
    end
endmodule
