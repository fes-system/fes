// SPDX-License-Identifier: GPL-2.0-or-later
// Real Sinclair ZX81 core wrapper (fes_zx81_core) inside the Stage B2 DE25 PR slot.
module hdmi_pr_realcore_slot_zx81 (
    input  wire         clk,
    input  wire         reset,
    input  wire         pixel_clk,
    input  wire         pixel_reset_n,
    input  wire         pr_req,
    input  wire [7:0]   pr_address,
    output reg          pr_rsp_valid,
    output reg  [31:0]  pr_rsp_data,
    input  wire [31:0]  gpo,
    output reg  [31:0]  gpi,
    input  wire         win_grant_valid,
    output reg  [27:0]  win_address,
    output reg  [7:0]   win_burstcount,
    output reg          win_read,
    output reg          win_write,
    output reg  [127:0] win_writedata,
    output reg  [15:0]  win_byteenable,
    input  wire         win_waitrequest,
    input  wire [127:0] win_readdata,
    input  wire         win_readdatavalid,
    input  wire         win_writeresponsevalid,
    output reg  [27:0]  machine_video,
    output reg          video_active,
    output reg  [15:0]  audio_sample
);
    localparam [31:0]  PERSONA_ID = 32'hc0030002;
    localparam [127:0] ZX81_BUILD_ID = 128'h000000000000000000000000c0030002;

    (* preserve, dont_merge *) reg         req_q, reset_q, grant_q;
    (* preserve, dont_merge *) reg [7:0]   addr_q;
    (* preserve, dont_merge *) reg [31:0]  gpo_q;
    (* preserve, dont_merge *) reg         win_wait_q, win_rvalid_q, win_wresp_q;
    (* preserve, dont_merge *) reg [127:0] win_rdata_q;
    reg         pipe1_valid;
    reg [7:0]   pipe1_addr;
    reg [31:0]  counter;
    reg         display_rsp_valid;

    wire [31:0] core_gpi;
    wire        exec_reset;
    wire [27:0] core_video;
    wire signed [15:0] core_audio;
    wire        display_request;
    wire [6:0]  display_opcode;
    wire [7:0]  display_index;
    wire [15:0] display_argument;
    wire [15:0] cpu_addr;
    wire        ram_write_enable;
    wire [15:0] bus_addr, peek_data_unused;
    wire [7:0]  bus_wdata;
    wire        bus_mreq_n, bus_iorq_n, bus_rd_n, bus_wr_n, bus_m1_n, bus_rfsh_n, bus_cpu_clock;
    wire [10:0] raster_h_unused;
    wire [9:0]  raster_v_unused;

    /* verilator lint_off PINCONNECTEMPTY */
    fes_zx81_core #(
        .BUILD_ID(ZX81_BUILD_ID),
        .EXPANSION_SOCKET(0),
        .HPS_DDR_WINDOW(0),
        .FIRMWARE_INIT("zx8x.mif"),
        .CLOCK_NUMERATOR(13),
        .CLOCK_DENOMINATOR(200),
        .UNIT0_MAX(32'd16384)
    ) core (
        .clk_sys(clk),
        .pixel_clk(pixel_clk),
        .reset_hold(reset_q),
        .gpo(gpo_q),
        .gpi(core_gpi),
        .exec_reset(exec_reset),
        .machine_video(core_video),
        .audio_sample(core_audio),
        .display_request(display_request),
        .display_opcode(display_opcode),
        .display_index(display_index),
        .display_argument(display_argument),
        .display_response_valid(display_rsp_valid),
        .display_response_error(1'b0),
        .display_response_data(16'd0),
        .display_quiesced(1'b1),
        .bus_addr(bus_addr),
        .bus_wdata(bus_wdata),
        .bus_mreq_n(bus_mreq_n),
        .bus_iorq_n(bus_iorq_n),
        .bus_rd_n(bus_rd_n),
        .bus_wr_n(bus_wr_n),
        .bus_m1_n(bus_m1_n),
        .bus_rfsh_n(bus_rfsh_n),
        .bus_cpu_clock(bus_cpu_clock),
        .bus_rdata(8'd0),
        .bus_peek_data(8'd0),
        .bus_dsel(1'b0),
        .bus_romcs(1'b0),
        .bus_wait(1'b0),
        .bus_ram_present(1'b0),
        .peek_addr(16'd0),
        .peek_data(peek_data_unused[7:0]),
        .cpu_addr(cpu_addr),
        .ram_write_enable(ram_write_enable),
        .raster_h(raster_h_unused),
        .raster_v(raster_v_unused)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    wire unused_zx81 = ^{exec_reset, display_opcode, display_index, display_argument,
                         ram_write_enable, bus_addr, bus_wdata, bus_mreq_n, bus_iorq_n,
                         bus_rd_n, bus_wr_n, bus_m1_n, bus_rfsh_n, bus_cpu_clock,
                         peek_data_unused, raster_h_unused, raster_v_unused};
    wire [31:0] win_rdata_fold = win_rdata_q[31:0] ^ win_rdata_q[63:32] ^
                                 win_rdata_q[95:64] ^ win_rdata_q[127:96];

    always @(posedge clk) begin
        req_q             <= pr_req;
        reset_q           <= reset;
        grant_q           <= win_grant_valid;
        addr_q            <= pr_address;
        gpo_q             <= reset ? 32'd0 : gpo;
        win_wait_q        <= win_waitrequest;
        win_rvalid_q      <= win_readdatavalid;
        win_wresp_q       <= win_writeresponsevalid;
        win_rdata_q       <= win_readdata;
        display_rsp_valid <= !reset_q && display_request;

        if (reset_q) begin
            counter        <= 32'd0;
            pipe1_valid    <= 1'b0;
            pipe1_addr     <= 8'd0;
            pr_rsp_valid   <= 1'b0;
            pr_rsp_data    <= 32'd0;
            gpi            <= 32'd0;
            audio_sample   <= 16'd0;
            win_address    <= 28'd0;
            win_burstcount <= 8'd0;
            win_read       <= 1'b0;
            win_write      <= 1'b0;
            win_writedata  <= 128'd0;
            win_byteenable <= 16'd0;
        end else begin
            pipe1_valid  <= req_q;
            pipe1_addr   <= addr_q;
            pr_rsp_valid <= pipe1_valid;
            if (req_q) counter <= counter + 32'd1;
            if (pipe1_valid) begin
                if (pipe1_addr == 8'd0) begin
                    pr_rsp_data <= PERSONA_ID;
                end else if (pipe1_addr == 8'd1) begin
                    pr_rsp_data <= {16'd0, cpu_addr};
                end else if (pipe1_addr == 8'hfe) begin
                    pr_rsp_data <= win_rdata_fold ^ {28'd0, grant_q, win_wait_q, win_rvalid_q, win_wresp_q};
                end else begin
                    pr_rsp_data <= PERSONA_ID ^ counter ^ (unused_zx81 ? 32'd0 : 32'd0);
                end
            end
            gpi          <= core_gpi;
            audio_sample <= core_audio;

            if (req_q && addr_q == 8'hff) begin
                win_address    <= gpo_q[27:0] ^ counter[27:0];
                win_burstcount <= addr_q;
                win_read       <= grant_q && gpo_q[0];
                win_write      <= grant_q && gpo_q[1];
                win_writedata  <= {win_rdata_q[95:0], gpo_q};
                win_byteenable <= gpo_q[15:0] ^ counter[15:0];
            end else begin
                win_read  <= 1'b0;
                win_write <= 1'b0;
            end
        end
    end

    (* preserve, dont_merge *) reg pix_reset_n_q;
    always @(posedge pixel_clk) begin
        pix_reset_n_q <= pixel_reset_n;
        if (!pix_reset_n_q) begin
            machine_video <= 28'd0;
            video_active  <= 1'b0;
        end else begin
            machine_video <= core_video;
            video_active  <= 1'b1;
        end
    end
endmodule
