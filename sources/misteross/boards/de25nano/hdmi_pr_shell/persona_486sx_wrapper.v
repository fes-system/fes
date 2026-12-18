// SPDX-License-Identifier: GPL-2.0-or-later
// Real 486SX core wrapper (pc386_system + fes_de25_hps_window + fes_de25_window_arbiter)
// inside the Stage B2 DE25 PR slot.
module hdmi_pr_realcore_slot_486sx (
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
    localparam [31:0]  PERSONA_ID = 32'hc0030003;
    localparam [127:0] PC386_BUILD_ID = 128'h000000000000000000000000c0030003;

    (* preserve, dont_merge *) reg        req_q, reset_q, grant_q;
    (* preserve, dont_merge *) reg [7:0]  addr_q;
    (* preserve, dont_merge *) reg [31:0] gpo_q;
    reg [4:0]  restart_held;
    reg        pipe1_valid;
    reg [7:0]  pipe1_addr;
    reg [31:0] counter;
    reg        display_rsp_valid;

    (* preserve, dont_merge *) reg pix_reset_n_q;

    wire [31:0]  sys_gpi;
    wire         exec_reset, ddr_hold;
    wire [27:0]  sys_video;
    wire signed [15:0] sys_sample;
    wire [383:0] sys_status;
    wire         debug_valid_unused;
    wire [7:0]   debug_byte_unused;
    wire         display_request;
    wire [6:0]   display_opcode;
    wire [7:0]   display_index;
    wire [15:0]  display_argument;

    wire [27:0]  p0_address;
    wire [7:0]   p0_burstcount;
    wire         p0_read, p0_write, p0_waitrequest, p0_readdatavalid;
    wire [127:0] p0_writedata, p0_readdata;
    wire [15:0]  p0_byteenable;
    wire [28:0]  p1_address, p2_address;
    wire [7:0]   p1_burstcount, p2_burstcount, p1_byteenable, p2_byteenable;
    wire         p1_read, p1_write, p1_waitrequest, p1_readdatavalid;
    wire         p2_read, p2_write, p2_waitrequest, p2_readdatavalid;
    wire [63:0]  p1_writedata, p1_readdata, p2_writedata, p2_readdata;

    wire         p0_guard_reset, p1_guard_reset, p2_guard_reset;
    wire         p0_drained, p1_drained, p2_drained;
    wire         fault_no_grant, fault_outside, window_idle;
    wire [2:0]   fault_port;

    wire         window_hold = ddr_hold || restart_held[0];
    wire         p0_reset = p0_guard_reset || restart_held[1];
    wire         p1_reset = p1_guard_reset || restart_held[2];
    wire         p2_reset = p2_guard_reset || restart_held[3];

    /* verilator lint_off PINCONNECTEMPTY */
    pc386_system system (
        .clk(clk),
        .pixel_clk(pixel_clk),
        .pixel_locked(pix_reset_n_q),
        .gpo(gpo_q),
        .build_id(PC386_BUILD_ID),
        .gpi(sys_gpi),
        .exec_reset(exec_reset),
        .ddr_hold(ddr_hold),
        .p0_reset(p0_reset),
        .p1_reset(p1_reset),
        .p2_reset(p2_reset),
        .video(sys_video),
        .sample(sys_sample),
        .status(sys_status),
        .debug_valid(debug_valid_unused),
        .debug_byte(debug_byte_unused),
        .display_request(display_request),
        .display_opcode(display_opcode),
        .display_index(display_index),
        .display_argument(display_argument),
        .display_response_valid(display_rsp_valid),
        .display_response_error(1'b0),
        .display_response_data(16'd0),
        .display_quiesced(1'b1),
        .suppress_presenter(1'b0),
        .compact_index8(1'b0),
        .beacon_valid(1'b0),
        .beacon_word(32'd0),
        .p0_address(p0_address),
        .p0_burstcount(p0_burstcount),
        .p0_read(p0_read),
        .p0_write(p0_write),
        .p0_writedata(p0_writedata),
        .p0_byteenable(p0_byteenable),
        .p0_waitrequest(p0_waitrequest),
        .p0_readdata(p0_readdata),
        .p0_readdatavalid(p0_readdatavalid),
        .p1_address(p1_address),
        .p1_burstcount(p1_burstcount),
        .p1_read(p1_read),
        .p1_write(p1_write),
        .p1_writedata(p1_writedata),
        .p1_byteenable(p1_byteenable),
        .p1_waitrequest(p1_waitrequest),
        .p1_readdata(p1_readdata),
        .p1_readdatavalid(p1_readdatavalid),
        .p2_address(p2_address),
        .p2_burstcount(p2_burstcount),
        .p2_read(p2_read),
        .p2_write(p2_write),
        .p2_writedata(p2_writedata),
        .p2_byteenable(p2_byteenable),
        .p2_waitrequest(p2_waitrequest),
        .p2_readdata(p2_readdata),
        .p2_readdatavalid(p2_readdatavalid)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    wire [31:0]  w0_address, w1_address, w2_address;
    wire [7:0]   w0_burstcount, w1_burstcount, w2_burstcount;
    wire         w0_read, w0_write, w1_read, w1_write, w2_read, w2_write;
    wire [127:0] w0_writedata, w0_readdata;
    wire [15:0]  w0_byteenable;
    wire [63:0]  w1_writedata, w1_readdata, w2_writedata, w2_readdata;
    wire [7:0]   w1_byteenable, w2_byteenable;
    wire         w0_waitrequest, w0_readdatavalid;
    wire         w1_waitrequest, w1_readdatavalid;
    wire         w2_waitrequest, w2_readdatavalid;

    fes_de25_hps_window window (
        .reset_n(!reset_q),
        .hold(window_hold),
        .grant_valid(grant_q),
        .grant_base(32'd0),
        .fault_clear(reset_q),
        .fault_port(fault_port),
        .fault_no_grant(fault_no_grant),
        .fault_outside(fault_outside),
        .p0_clk(clk), .p0_reset(p0_guard_reset), .p0_drained(p0_drained),
        .p0_address(p0_address), .p0_burstcount(p0_burstcount), .p0_waitrequest(p0_waitrequest),
        .p0_readdata(p0_readdata), .p0_readdatavalid(p0_readdatavalid), .p0_read(p0_read),
        .p0_writedata(p0_writedata), .p0_byteenable(p0_byteenable), .p0_write(p0_write),
        .p1_clk(clk), .p1_reset(p1_guard_reset), .p1_drained(p1_drained),
        .p1_address(p1_address), .p1_burstcount(p1_burstcount), .p1_waitrequest(p1_waitrequest),
        .p1_readdata(p1_readdata), .p1_readdatavalid(p1_readdatavalid), .p1_read(p1_read),
        .p1_writedata(p1_writedata), .p1_byteenable(p1_byteenable), .p1_write(p1_write),
        .p2_clk(clk), .p2_reset(p2_guard_reset), .p2_drained(p2_drained),
        .p2_address(p2_address), .p2_burstcount(p2_burstcount), .p2_waitrequest(p2_waitrequest),
        .p2_readdata(p2_readdata), .p2_readdatavalid(p2_readdatavalid), .p2_read(p2_read),
        .p2_writedata(p2_writedata), .p2_byteenable(p2_byteenable), .p2_write(p2_write),
        .m0_address(w0_address), .m0_burstcount(w0_burstcount), .m0_read(w0_read), .m0_write(w0_write),
        .m0_writedata(w0_writedata), .m0_byteenable(w0_byteenable), .m0_waitrequest(w0_waitrequest),
        .m0_readdata(w0_readdata), .m0_readdatavalid(w0_readdatavalid),
        .m1_address(w1_address), .m1_burstcount(w1_burstcount), .m1_read(w1_read), .m1_write(w1_write),
        .m1_writedata(w1_writedata), .m1_byteenable(w1_byteenable), .m1_waitrequest(w1_waitrequest),
        .m1_readdata(w1_readdata), .m1_readdatavalid(w1_readdatavalid),
        .m2_address(w2_address), .m2_burstcount(w2_burstcount), .m2_read(w2_read), .m2_write(w2_write),
        .m2_writedata(w2_writedata), .m2_byteenable(w2_byteenable), .m2_waitrequest(w2_waitrequest),
        .m2_readdata(w2_readdata), .m2_readdatavalid(w2_readdatavalid)
    );

    wire [31:0] arb_address;
    fes_de25_window_arbiter arbiter (
        .clk(clk),
        .reset(reset_q || restart_held[4]),
        .s0_address(w0_address), .s0_burstcount(w0_burstcount), .s0_read(w0_read), .s0_write(w0_write),
        .s0_writedata(w0_writedata), .s0_byteenable(w0_byteenable), .s0_waitrequest(w0_waitrequest),
        .s0_readdata(w0_readdata), .s0_readdatavalid(w0_readdatavalid),
        .s1_address(w1_address), .s1_burstcount(w1_burstcount), .s1_read(w1_read), .s1_write(w1_write),
        .s1_writedata(w1_writedata), .s1_byteenable(w1_byteenable), .s1_waitrequest(w1_waitrequest),
        .s1_readdata(w1_readdata), .s1_readdatavalid(w1_readdatavalid),
        .s2_address(w2_address), .s2_burstcount(w2_burstcount), .s2_read(w2_read), .s2_write(w2_write),
        .s2_writedata(w2_writedata), .s2_byteenable(w2_byteenable), .s2_waitrequest(w2_waitrequest),
        .s2_readdata(w2_readdata), .s2_readdatavalid(w2_readdatavalid),
        .m_address(arb_address), .m_burstcount(win_burstcount), .m_read(win_read), .m_write(win_write),
        .m_writedata(win_writedata), .m_byteenable(win_byteenable), .m_waitrequest(win_waitrequest),
        .m_readdata(win_readdata), .m_readdatavalid(win_readdatavalid),
        .m_writeresponsevalid(win_writeresponsevalid), .idle(window_idle)
    );
    assign win_address = arb_address[27:0];

    wire unused_486 = ^{arb_address[31:28], sys_status[383:64], debug_valid_unused, debug_byte_unused,
                        display_opcode, display_index, display_argument, p0_drained, p1_drained, p2_drained};

    always @(posedge clk) begin
        req_q             <= pr_req;
        reset_q           <= reset;
        grant_q           <= reset ? 1'b0 : win_grant_valid;
        addr_q            <= pr_address;
        gpo_q             <= reset ? 32'd0 : gpo;
        display_rsp_valid <= !reset_q && display_request;

        if (reset_q) begin
            restart_held <= 5'b11111;
            counter      <= 32'd0;
            pipe1_valid  <= 1'b0;
            pipe1_addr   <= 8'd0;
            pr_rsp_valid <= 1'b0;
            pr_rsp_data  <= 32'd0;
            gpi          <= 32'd0;
            audio_sample <= 16'd0;
        end else begin
            if (grant_q && exec_reset && ddr_hold) begin
                restart_held <= 5'b00000;
            end
            pipe1_valid  <= req_q;
            pipe1_addr   <= addr_q;
            pr_rsp_valid <= pipe1_valid;
            if (req_q) counter <= counter + 32'd1;
            if (pipe1_valid) begin
                case (pipe1_addr)
                    8'd0:    pr_rsp_data <= PERSONA_ID;
                    8'd1:    pr_rsp_data <= sys_status[31:0];
                    8'd2:    pr_rsp_data <= sys_status[63:32];
                    8'd3:    pr_rsp_data <= {26'd0, window_idle, fault_no_grant, fault_outside, fault_port};
                    default: pr_rsp_data <= PERSONA_ID ^ counter ^ (unused_486 ? 32'd0 : 32'd0);
                endcase
            end
            gpi          <= sys_gpi;
            audio_sample <= sys_sample;
        end
    end

    always @(posedge pixel_clk) begin
        pix_reset_n_q <= pixel_reset_n;
        if (!pix_reset_n_q) begin
            machine_video <= 28'd0;
            video_active  <= 1'b0;
        end else begin
            machine_video <= sys_video;
            video_active  <= 1'b1;
        end
    end
endmodule
