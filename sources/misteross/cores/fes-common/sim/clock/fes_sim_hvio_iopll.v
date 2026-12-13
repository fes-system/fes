// SPDX-License-Identifier: GPL-2.0-or-later
// Behavioral model and strict protocol checker for the Agilex 5 HVIO I/O PLL
// core_avl_* dynamic reconfiguration interface (production word addressing).
module fes_sim_hvio_iopll #(
    parameter integer COUNTER_INDEX        = 3,
    parameter [7:0]   INIT_HIGH_CNT        = 8'd42,
    parameter [7:0]   INIT_LOW_CNT         = 8'd41,
    parameter         INIT_ODD             = 1'b1,
    parameter         PRODUCTION_WORD_ADDR = 1'b1
) (
    input  wire        core_avl_clk,
    input  wire        rst_n,
    input  wire        locked,
    input  wire [8:0]  core_avl_address,
    input  wire        core_avl_read,
    input  wire        core_avl_write,
    input  wire [7:0]  core_avl_writedata,
    output reg  [7:0]  core_avl_readdata,
    output reg         rw_enabled,
    output wire [2:0]  cur_phase_mux,
    output wire [7:0]  cur_counter_preset,
    output wire [31:0] cur_shadow,
    output reg  [31:0] write_count,
    output reg         protocol_error,
    output reg  [3:0]  last_error_code
);
    localparam [8:0] BYTE_ENABLE_RW = 9'h010;
    localparam [8:0] BYTE_CK        = 9'h05C + (COUNTER_INDEX[8:0] << 2);
    localparam [8:0] ADDR_ENABLE_RW = PRODUCTION_WORD_ADDR ? (BYTE_ENABLE_RW >> 2) : BYTE_ENABLE_RW;
    localparam [8:0] ADDR_CK        = PRODUCTION_WORD_ADDR ? (BYTE_CK >> 2)        : BYTE_CK;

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

    reg [31:0] ck_reg = INITIAL_CK_REG;
    assign cur_shadow         = ck_reg;
    assign cur_phase_mux      = ck_reg[21:19];
    assign cur_counter_preset = ck_reg[18:11];

    reg        active_wr = 1'b0;
    reg        active_rd = 1'b0;
    reg [8:0]  latched_addr = 9'd0;
    reg [3:0]  xfer_cyc = 4'd0;
    reg [31:0] wr_accum = 32'd0;
    reg [31:0] rd_latch = 32'd0;
    reg [7:0]  idle_cyc = 8'd0;
    reg        seen_xfer = 1'b0;

    task automatic flag_error(input [3:0] code);
        begin
            protocol_error  <= 1'b1;
            last_error_code <= code;
        end
    endtask

    always @* begin
        core_avl_readdata = 8'hAA;
        if (active_rd) begin
            case (xfer_cyc)
                4'd5: core_avl_readdata = rd_latch[7:0];
                4'd6: core_avl_readdata = rd_latch[15:8];
                4'd7: core_avl_readdata = rd_latch[23:16];
                4'd8: core_avl_readdata = rd_latch[31:24];
                4'd9: core_avl_readdata = rd_latch[31:24];
                default: core_avl_readdata = 8'hAA;
            endcase
        end
    end

    always @(posedge core_avl_clk or negedge rst_n) begin
        if (!rst_n) begin
            ck_reg          <= INITIAL_CK_REG;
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
            if (core_avl_read && core_avl_write)
                flag_error(4'd1);

            if (!active_wr && !active_rd) begin
                if (core_avl_write || core_avl_read) begin
                    if (seen_xfer && idle_cyc < 8'd5)
                        flag_error(4'd2);
                    if (!locked)
                        flag_error(4'd3);
                    latched_addr <= core_avl_address;
                    xfer_cyc     <= 4'd1;
                    seen_xfer    <= 1'b1;
                    idle_cyc     <= 8'd0;
                    if (core_avl_write) begin
                        active_wr <= 1'b1;
                        wr_accum  <= 32'd0;
                        if (core_avl_writedata != 8'h00)
                            flag_error(4'd4);
                    end else begin
                        active_rd <= 1'b1;
                        if (core_avl_address == ADDR_CK)
                            rd_latch <= ck_reg;
                        else if (core_avl_address == ADDR_ENABLE_RW)
                            rd_latch <= {31'd0, rw_enabled};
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
                    if (xfer_cyc < 4'd5) begin
                        if (core_avl_writedata != 8'h00)
                            flag_error(4'd4);
                    end else begin
                        case (xfer_cyc)
                            4'd5: wr_accum[7:0]   <= core_avl_writedata;
                            4'd6: wr_accum[15:8]  <= core_avl_writedata;
                            4'd7: wr_accum[23:16] <= core_avl_writedata;
                            4'd8: wr_accum[31:24] <= core_avl_writedata;
                            4'd9: begin
                                if (latched_addr == ADDR_ENABLE_RW) begin
                                    rw_enabled <= wr_accum[0];
                                end else if (latched_addr == ADDR_CK) begin
                                    if (!rw_enabled)
                                        flag_error(4'd7);
                                    ck_reg      <= wr_accum;
                                    write_count <= write_count + 32'd1;
                                end else begin
                                    flag_error(4'd8);
                                end
                                active_wr <= 1'b0;
                            end
                            default: flag_error(4'd9);
                        endcase
                    end
                    xfer_cyc <= xfer_cyc + 4'd1;
                end
            end else if (active_rd) begin
                if (!core_avl_read) begin
                    flag_error(4'd10);
                    active_rd <= 1'b0;
                end else begin
                    if (core_avl_address != latched_addr)
                        flag_error(4'd6);
                    if (xfer_cyc == 4'd9)
                        active_rd <= 1'b0;
                    xfer_cyc <= xfer_cyc + 4'd1;
                end
            end
        end
    end
endmodule
