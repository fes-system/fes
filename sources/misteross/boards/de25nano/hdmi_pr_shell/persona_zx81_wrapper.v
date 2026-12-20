// SPDX-License-Identifier: GPL-2.0-or-later
// Real Sinclair ZX81 core wrapper (fes_zx81_min_core + FVI1 raw capture) inside
// the Stage B2 DE25 PR slot (`de25-hdmi-pr-shell-v1`, CPU-HDMI native capture).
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
    output wire [27:0]  win_address,
    output wire [7:0]   win_burstcount,
    output wire         win_read,
    output wire         win_write,
    output wire [127:0] win_writedata,
    output wire [15:0]  win_byteenable,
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

    (* preserve, dont_merge *) reg        req_q, reset_q, grant_q;
    (* preserve, dont_merge *) reg [7:0]  addr_q;
    (* preserve, dont_merge *) reg [31:0] gpo_q;
    reg        pipe1_valid;
    reg [7:0]  pipe1_addr;
    reg [31:0] counter;
    reg        display_rsp_valid;
    reg [63:0] machine_clocks;

    wire [31:0] core_gpi;
    wire        exec_reset;
    wire signed [15:0] core_audio;
    wire        display_request;
    wire [6:0]  display_opcode;
    wire [7:0]  display_index;
    wire [15:0] display_argument;
    wire [15:0] cpu_addr;
    wire        ram_write_enable;
    wire [7:0]  peek_data_unused;

    wire         cap_line_we, cap_frame_done;
    wire [9:0]   cap_line_y, cap_frame_width, cap_frame_height;
    wire [5:0]   cap_line_beat, cap_frame_beats, cap_pal_beat;
    wire [127:0] cap_line_data, cap_pal_data;
    wire [0:0]   cap_frame_meta;

    /* verilator lint_off PINCONNECTEMPTY */
    fes_zx81_min_core #(
        .BUILD_ID(ZX81_BUILD_ID),
        .FIRMWARE_INIT("zx8x.mif"),
        .CLOCK_NUMERATOR(13),
        .CLOCK_DENOMINATOR(200),
        .UNIT0_MAX(32'd16384)
    ) core (
        .clk_sys(clk),
        .reset_hold(reset_q),
        .gpo(gpo_q),
        .gpi(core_gpi),
        .exec_reset(exec_reset),
        .cap_line_we(cap_line_we),
        .cap_line_y(cap_line_y),
        .cap_line_beat(cap_line_beat),
        .cap_line_data(cap_line_data),
        .cap_frame_done(cap_frame_done),
        .cap_frame_width(cap_frame_width),
        .cap_frame_height(cap_frame_height),
        .cap_frame_beats(cap_frame_beats),
        .cap_frame_meta(cap_frame_meta),
        .cap_pal_beat(cap_pal_beat),
        .cap_pal_data(cap_pal_data),
        .audio_sample(core_audio),
        .display_request(display_request),
        .display_opcode(display_opcode),
        .display_index(display_index),
        .display_argument(display_argument),
        .display_response_valid(display_rsp_valid),
        .display_response_error(1'b0),
        .display_response_data(16'd0),
        .display_quiesced(1'b1),
        .peek_addr(16'd0),
        .peek_data(peek_data_unused),
        .cpu_addr(cpu_addr),
        .ram_write_enable(ram_write_enable)
    );

    wire         p0_reset, p0_drained;
    wire [27:0]  p0_address;
    wire [7:0]   p0_burstcount;
    wire         p0_write, p0_waitrequest;
    wire [127:0] p0_writedata;
    wire [15:0]  p0_byteenable;

    fes_de25_raw_capture_dyn #(
        .CAPTURE_BASE(28'h000A0000),
        .SLOT_WORDS(28'h00020000),
        .STRIDE_WORDS(16'd50),
        .PALETTE_WORDS(7'd4),
        .LINE_BEAT_BITS(6),
        .META_BITS(1)
    ) raw_capture (
        .clk(clk),
        .reset(p0_reset),
        .line_we(cap_line_we),
        .line_y(cap_line_y),
        .line_beat(cap_line_beat),
        .line_data(cap_line_data),
        .frame_done(cap_frame_done),
        .frame_width(cap_frame_width),
        .frame_height(cap_frame_height),
        .frame_beats(cap_frame_beats),
        .frame_meta(cap_frame_meta),
        .active_meta(),
        .pal_beat(cap_pal_beat),
        .pal_data(cap_pal_data),
        .beacon_valid(1'b0),
        .beacon_word(32'd0),
        .clocks(machine_clocks),
        .avm_address(p0_address),
        .avm_burstcount(p0_burstcount),
        .avm_write(p0_write),
        .avm_writedata(p0_writedata),
        .avm_byteenable(p0_byteenable),
        .avm_waitrequest(p0_waitrequest)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    wire [31:0] cap_win_address;
    wire [2:0]  fault_port;
    wire        fault_no_grant, fault_outside, window_idle;
    fes_de25_hps_window_capture window (
        .reset_n(!reset_q),
        .hold(exec_reset || reset_q),
        .grant_valid(grant_q),
        .grant_base(32'd0),
        .fault_clear(reset_q),
        .fault_port(fault_port),
        .fault_no_grant(fault_no_grant),
        .fault_outside(fault_outside),
        .p0_clk(clk),
        .p0_reset(p0_reset),
        .p0_drained(p0_drained),
        .p0_address(p0_address),
        .p0_burstcount(p0_burstcount),
        .p0_waitrequest(p0_waitrequest),
        .p0_write(p0_write),
        .p0_writedata(p0_writedata),
        .p0_byteenable(p0_byteenable),
        .win_address(cap_win_address),
        .win_burstcount(win_burstcount),
        .win_read(win_read),
        .win_write(win_write),
        .win_writedata(win_writedata),
        .win_byteenable(win_byteenable),
        .win_waitrequest(win_waitrequest),
        .win_writeresponsevalid(win_writeresponsevalid),
        .window_idle(window_idle)
    );
    assign win_address = cap_win_address[27:0];

    /* verilator lint_off UNUSEDSIGNAL */
    wire unused_zx81 = ^{pixel_reset_n, cap_win_address[31:28], win_readdata, win_readdatavalid,
                         display_opcode, display_index, display_argument,
                         ram_write_enable, peek_data_unused, p0_drained};
    /* verilator lint_on UNUSEDSIGNAL */

    always @(posedge clk) begin
        req_q             <= pr_req;
        reset_q           <= reset;
        grant_q           <= reset ? 1'b0 : win_grant_valid;
        addr_q            <= pr_address;
        gpo_q             <= reset ? 32'd0 : gpo;
        display_rsp_valid <= !reset_q && display_request;

        if (reset_q) begin
            counter        <= 32'd0;
            machine_clocks <= 64'd0;
            pipe1_valid    <= 1'b0;
            pipe1_addr     <= 8'd0;
            pr_rsp_valid   <= 1'b0;
            pr_rsp_data    <= 32'd0;
            gpi            <= 32'd0;
            audio_sample   <= 16'd0;
        end else begin
            machine_clocks <= machine_clocks + 64'd1;
            pipe1_valid    <= req_q;
            pipe1_addr     <= addr_q;
            pr_rsp_valid   <= pipe1_valid;
            if (req_q) counter <= counter + 32'd1;
            if (pipe1_valid) begin
                case (pipe1_addr)
                    8'd0:    pr_rsp_data <= PERSONA_ID;
                    8'd1:    pr_rsp_data <= {16'd0, cpu_addr};
                    8'd2:    pr_rsp_data <= {26'd0, window_idle, fault_no_grant, fault_outside, fault_port};
                    default: pr_rsp_data <= PERSONA_ID ^ counter ^ (unused_zx81 ? 32'd0 : 32'd0);
                endcase
            end
            gpi          <= core_gpi;
            audio_sample <= core_audio;
        end
    end

    always @(posedge pixel_clk) begin
        machine_video <= 28'd0;
        video_active  <= 1'b0;
    end
endmodule
