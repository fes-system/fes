// SPDX-License-Identifier: GPL-2.0-or-later
// Real Sega SG-1000 core wrapper (sg1000_machine + fes_application_gp + FVI1 raw capture)
// inside the Stage B2 DE25 PR slot (`de25-hdmi-pr-shell-v1`, CPU-HDMI native capture).
// Runs at 100 MHz clk with uploaded 16 KiB cartridge staging (fes.media.blob).
module hdmi_pr_realcore_slot_sg1000 (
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
    localparam [31:0]  PERSONA_ID = 32'hc003000c;
    localparam [127:0] SG1000_BUILD_ID = 128'h000000000000000000000000c003000c;

    (* preserve, dont_merge *) reg        req_q, reset_q, grant_q;
    (* preserve, dont_merge *) reg [7:0]  addr_q;
    (* preserve, dont_merge *) reg [31:0] gpo_q;
    reg        pipe1_valid;
    reg [7:0]  pipe1_addr;
    reg [31:0] counter;
    reg        display_rsp_valid;
    reg [15:0] display_rsp_data;
    reg [63:0] machine_clocks;

    wire [31:0] mailbox_gpi;
    wire        exec_reset;
    wire [15:0] controller_buttons;
    wire        media_ready;
    wire [14:0] media_size;
    wire [13:0] media_write_addr;
    wire [15:0] media_write_data;
    wire [1:0]  media_write_enable;
    wire [13:0] media_addr;
    wire [7:0]  media_data;
    wire        display_request;
    wire [6:0]  display_opcode;
    wire [7:0]  display_index;
    wire [15:0] display_argument;

    /* verilator lint_off PINCONNECTEMPTY */
    fes_application_gp #(
        .ENABLE_CONTROLLER_PORTS(1),
        .ENABLE_MEDIA(1),
        .ENABLE_AUDIO(1),
        .ENABLE_HPS_DDR(1),
        .ENABLE_SESSION_DISPLAY(1)
    ) gp_mailbox (
        .clk(clk),
        .reset(reset_q),
        .gpo(gpo_q),
        .build_id(SG1000_BUILD_ID),
        .gpi(mailbox_gpi),
        .exec_reset(exec_reset),
        .buttons(),
        .controller_buttons(controller_buttons),
        .controller_keypad(),
        .media_write_addr(media_write_addr),
        .media_write_data(media_write_data),
        .media_write_enable(media_write_enable),
        .media_ready(media_ready),
        .media_size(media_size),
        .media_byte0(),
        .media_byte1(),
        .media_byte2(),
        .menu_request(display_request),
        .menu_opcode(display_opcode),
        .menu_index(display_index),
        .menu_argument(display_argument),
        .menu_response_valid(display_rsp_valid),
        .menu_response_error(1'b0),
        .menu_quiesced(1'b1),
        .menu_response_data(display_rsp_data)
    );

    coleco_dpram #(.ADDRWIDTH(14), .NUMWORDS(16384)) media_ram (
        .clock(clk),
        .address_a(media_write_enable[0] ? media_write_addr : media_addr),
        .data_a(media_write_data[7:0]),
        .wren_a(media_write_enable[0]),
        .q_a(media_data),
        .address_b(media_write_addr + 14'd1),
        .data_b(media_write_data[15:8]),
        .wren_b(media_write_enable[1]),
        .q_b()
    );

    wire        machine_reset = exec_reset || reset_q;
    wire [7:0]  logical_x, logical_y;
    wire [3:0]  logical_pixel;
    wire        logical_blank;
    wire [15:0] cpu_addr_debug;
    wire signed [15:0] core_audio;

    sg1000_machine machine (
        .clk_sys(clk),
        .reset(machine_reset),
        .controller_buttons(controller_buttons),
        .media_ready(media_ready),
        .media_size(media_size),
        .media_data(media_data),
        .media_addr(media_addr),
        .peek_addr(16'h0000),
        .peek_data(),
        .controller1_value(),
        .controller2_value(),
        .port_dc(),
        .port_dd(),
        .logical_x(logical_x),
        .logical_y(logical_y),
        .logical_pixel(logical_pixel),
        .logical_blank(logical_blank),
        .vdp_status(),
        .cpu_addr_debug(cpu_addr_debug),
        .cpu_halt_n(),
        .psg_sample(core_audio),
        .psg_write_debug(),
        .psg_ce_debug()
    );
    /* verilator lint_on PINCONNECTEMPTY */

    // Fixed TMS9918 16-entry BGRX8888 palette matching coleco_video_720p.v (0x00RRGGBB).
    function automatic [31:0] tms9918_palette_entry(input [3:0] index);
        begin
            case (index)
                4'd2:    tms9918_palette_entry = 32'h0021c842;
                4'd3:    tms9918_palette_entry = 32'h005edc78;
                4'd4:    tms9918_palette_entry = 32'h005455ed;
                4'd5:    tms9918_palette_entry = 32'h007d76fc;
                4'd6:    tms9918_palette_entry = 32'h00d4524d;
                4'd7:    tms9918_palette_entry = 32'h0042ebf5;
                4'd8:    tms9918_palette_entry = 32'h00fc5554;
                4'd9:    tms9918_palette_entry = 32'h00ff7978;
                4'd10:   tms9918_palette_entry = 32'h00d4c154;
                4'd11:   tms9918_palette_entry = 32'h00e6ce80;
                4'd12:   tms9918_palette_entry = 32'h0021b03b;
                4'd13:   tms9918_palette_entry = 32'h00c95bba;
                4'd14:   tms9918_palette_entry = 32'h00cccccc;
                4'd15:   tms9918_palette_entry = 32'h00ffffff;
                default: tms9918_palette_entry = 32'h00000000;
            endcase
        end
    endfunction

    reg         prev_active;
    reg [7:0]   prev_x, prev_y;
    reg [119:0] cap_pack;
    reg         cap_line_we;
    reg [9:0]   cap_line_y;
    reg [5:0]   cap_line_beat;
    reg [127:0] cap_line_data;
    reg         cap_frame_done;
    reg         pending_eof;

    wire pix_step = !logical_blank && (!prev_active || logical_x != prev_x || logical_y != prev_y);

    always @(posedge clk) begin
        if (reset_q) begin
            prev_active    <= 1'b0;
            prev_x         <= 8'd0;
            prev_y         <= 8'd0;
            cap_pack       <= 120'd0;
            cap_line_we    <= 1'b0;
            cap_line_y     <= 10'd0;
            cap_line_beat  <= 6'd0;
            cap_line_data  <= 128'd0;
            cap_frame_done <= 1'b0;
            pending_eof    <= 1'b0;
        end else begin
            cap_line_we    <= 1'b0;
            cap_frame_done <= pending_eof;
            pending_eof    <= 1'b0;
            if (logical_blank) begin
                prev_active <= 1'b0;
            end else if (pix_step) begin
                prev_active <= 1'b1;
                prev_x      <= logical_x;
                prev_y      <= logical_y;
                if (logical_x[3:0] != 4'hF) begin
                    cap_pack[{logical_x[3:0], 3'd0} +: 8] <= {4'd0, logical_pixel};
                end else begin
                    cap_line_we   <= 1'b1;
                    cap_line_y    <= {2'd0, logical_y};
                    cap_line_beat <= {2'd0, logical_x[7:4]};
                    cap_line_data <= {4'd0, logical_pixel, cap_pack};
                end
                if (logical_x == 8'd255 && logical_y == 8'd191) begin
                    pending_eof <= 1'b1;
                end
            end
        end
    end

    wire [5:0] pal_beat;
    wire [127:0] pal_data = {
        tms9918_palette_entry({pal_beat[1:0], 2'd3}),
        tms9918_palette_entry({pal_beat[1:0], 2'd2}),
        tms9918_palette_entry({pal_beat[1:0], 2'd1}),
        tms9918_palette_entry({pal_beat[1:0], 2'd0})
    };

    wire         p0_reset, p0_drained;
    wire [27:0]  p0_address;
    wire [7:0]   p0_burstcount;
    wire         p0_write, p0_waitrequest;
    wire [127:0] p0_writedata;
    wire [15:0]  p0_byteenable;

    fes_de25_raw_capture #(
        .FRAME_WIDTH(256),
        .FRAME_HEIGHT(192),
        .CAPTURE_BASE(28'h000A0000),
        .SLOT_WORDS(28'h00020000),
        .STRIDE_WORDS(16'd50),
        .PALETTE_WORDS(7'd4),
        .LINE_BEAT_BITS(4)
    ) raw_capture (
        .clk(clk),
        .reset(p0_reset),
        .line_we(cap_line_we),
        .line_y(cap_line_y),
        .line_beat(cap_line_beat),
        .line_data(cap_line_data),
        .frame_done(cap_frame_done),
        .pal_beat(pal_beat),
        .pal_data(pal_data),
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

    wire [31:0] cap_win_address;
    wire [2:0]  fault_port;
    wire        fault_no_grant, fault_outside, window_idle;
    fes_de25_hps_window_capture window (
        .reset_n(!reset_q),
        .hold(machine_reset),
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
    wire unused_sg1000 = ^{pixel_reset_n, cap_win_address[31:28], win_readdata, win_readdatavalid,
                           display_opcode, display_index, display_argument, p0_drained};
    /* verilator lint_on UNUSEDSIGNAL */

    always @(posedge clk) begin
        req_q             <= pr_req;
        reset_q           <= reset;
        grant_q           <= reset ? 1'b0 : win_grant_valid;
        addr_q            <= pr_address;
        gpo_q             <= reset ? 32'd0 : gpo;
        display_rsp_valid <= !reset_q && display_request;
        display_rsp_data  <= (!reset_q && display_request &&
                              display_opcode == 7'h12 && display_index == 8'h09)
                             ? 16'h0008 : 16'd0;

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
                    8'd1:    pr_rsp_data <= {16'd0, cpu_addr_debug};
                    8'd2:    pr_rsp_data <= {26'd0, window_idle, fault_no_grant, fault_outside, fault_port};
                    default: pr_rsp_data <= PERSONA_ID ^ counter ^ (unused_sg1000 ? 32'd0 : 32'd0);
                endcase
            end
            gpi          <= mailbox_gpi;
            audio_sample <= core_audio;
        end
    end

    always @(posedge pixel_clk) begin
        machine_video <= 28'd0;
        video_active  <= 1'b0;
    end
endmodule
