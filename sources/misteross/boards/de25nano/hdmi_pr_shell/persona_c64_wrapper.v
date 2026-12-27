// SPDX-License-Identifier: GPL-2.0-or-later
`include "fes_computer.vh"
`include "c64_bus.vh"
// Real Commodore 64 (PAL) core wrapper inside the Stage B2 DE25 PR slot
// (`de25-hdmi-pr-shell-v1`). Uses uploaded 36 KiB firmware (fes.fabric.firmware-upload),
// an M20K 174,848-byte D64 store, and raw-frame FVI1 (INDEX8) HPS DDR capture
// (384x272) for Cortex-A76 CPU-HDMI scaling, CRT filters, and overlay compositing.
module hdmi_pr_realcore_slot_c64 (
    input  wire         clk,
    input  wire         reset,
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
    output reg  [15:0]  audio_left,
    output reg  [15:0]  audio_right
);
    localparam [31:0]  PERSONA_ID = 32'hc0030007;
    localparam [127:0] C64_BUILD_ID = 128'h000000000000000000000000c0030007;
    localparam [31:0]  FIRMWARE_BYTES = 32'd36864;
    localparam [31:0]  DISK_BYTES = `FES_COMPUTER_C64_DISK_BYTES;

    (* preserve, dont_merge *) reg        req_q, reset_q, grant_q;
    (* preserve, dont_merge *) reg [7:0]  addr_q;
    (* preserve, dont_merge *) reg [31:0] gpo_q;
    reg        pipe1_valid;
    reg [7:0]  pipe1_addr;
    reg [31:0] counter;
    reg        display_rsp_valid;
    reg [63:0] machine_clocks;

    wire [31:0] firmware_gpi, mailbox_gpo, mailbox_gpi;
    wire        exec_reset, firmware_ready_unused;
    wire [15:0] firmware_write_addr, firmware_write_data;
    wire [1:0]  firmware_write_enable;
    wire [143:0] keyboard_rows;
    wire [15:0] controller_buttons;
    wire [17:0] media_write_addr;
    wire [15:0] media_write_data;
    wire [1:0]  media_write_enable, unit0_state;
    wire [31:0] unit0_size;
    wire        media_write_ready;
    wire        display_request;
    wire [6:0]  display_opcode;
    wire [7:0]  display_index;
    wire [15:0] display_argument;

    /* verilator lint_off PINCONNECTEMPTY */
    fes_firmware_upload_resettable #(.AW(16), .BYTES(FIRMWARE_BYTES)) firmware (
        .clk(clk),
        .reset(reset_q),
        .gpo(gpo_q),
        .gpi(firmware_gpi),
        .mailbox_gpo(mailbox_gpo),
        .mailbox_gpi(mailbox_gpi),
        .exec_reset(exec_reset),
        .ready(firmware_ready_unused),
        .write_addr(firmware_write_addr),
        .write_data(firmware_write_data),
        .write_enable(firmware_write_enable),
        .write_ready(1'b1)
    );

    fes_computer_mailbox_core_resettable #(
        .ENABLE_KEYBOARD(1),
        .ENABLE_PORTS(1),
        .ENABLE_AUDIO(1),
        .ENABLE_C64_DISK(1),
        .ENABLE_SESSION_DISPLAY(1),
        .ENABLE_HPS_DDR_WINDOW(1),
        .ENABLE_MEDIA_BACKPRESSURE(1),
        .MEDIA_AW(18),
        .UNIT0_MIN(DISK_BYTES),
        .UNIT0_MAX(DISK_BYTES)
    ) gp_mailbox (
        .clk(clk),
        .reset(reset_q),
        .gpo(mailbox_gpo),
        .build_id(C64_BUILD_ID),
        .gpi(mailbox_gpi),
        .exec_reset(exec_reset),
        .keyboard_rows(keyboard_rows),
        .controller_buttons(controller_buttons),
        .mouse_valid(),
        .mouse_dx(),
        .mouse_dy(),
        .mouse_buttons(),
        .mouse_ready(1'b0),
        .media_write_busy(1'b0),
        .media_changed(1'b0),
        .media_reset(1'b0),
        .media_frozen(),
        .media_read_req(),
        .media_read_addr(),
        .media_read_ready(1'b0),
        .media_read_data(8'd0),
        .save_ready(1'b0),
        .save_busy(1'b0),
        .save_size(15'd0),
        .media_write_addr(media_write_addr),
        .media_write_data(media_write_data),
        .media_write_enable(media_write_enable),
        .media_write_unit(),
        .media_write_ready(media_write_ready),
        .unit0_state(unit0_state),
        .unit0_size(unit0_size),
        .unit1_state(),
        .unit1_size(),
        .display_request(display_request),
        .display_opcode(display_opcode),
        .display_index(display_index),
        .display_argument(display_argument),
        .display_response_valid(display_rsp_valid),
        .display_response_error(1'b0),
        .display_response_data(16'd0),
        .display_quiesced(1'b1),
        .storage_request(),
        .storage_opcode(),
        .storage_index(),
        .storage_argument(),
        .storage_response_valid(1'b0),
        .storage_response_error(1'b0),
        .storage_response_data(16'd0),
        .execution_accepted()
    );

    (* preserve, dont_merge *) reg machine_reset;
    always @(posedge clk) machine_reset <= exec_reset || reset_q;

    wire        disk_fetch, disk_fetch_ready;
    wire [17:0] disk_addr;
    wire [7:0]  disk_byte;
    c64_pr_disk_store media_store (
        .clk(clk),
        .reset(reset_q),
        .write_addr(media_write_addr),
        .write_data(media_write_data),
        .write_enable(media_write_enable),
        .write_ready(media_write_ready),
        .fetch(disk_fetch),
        .fetch_addr(disk_addr),
        .fetch_ready(disk_fetch_ready),
        .fetch_data(disk_byte)
    );

    wire        raw_pixel_valid, raw_frame_done;
    wire [8:0]  raw_pixel_x, raw_pixel_y;
    wire [3:0]  raw_pixel_color;
    wire signed [15:0] core_audio;
    wire [7:0]  c64_debug_stage, c64_debug_error, c64_debug_iec;
    wire [15:0] cpu_pc;
    wire [`C64_BUS_REQ-1:0] slot1_unused, slot2_unused;

    c64_machine #(
        .SYSTEM_CLOCK_HZ(100_000_000)
    ) machine (
        .clk_sys(clk),
        .reset(machine_reset),
        .region(2'd0),
        .sid_8580(1'b0),
        .keyboard_rows(keyboard_rows),
        .controller_buttons(controller_buttons),
        // The PR persona has only an on-chip, protected D64 store.
        .media_frozen(1'b1), .media_write_busy(), .media_changed(),
        .guest_addr(), .guest_data(), .guest_write(), .guest_accepted(1'b0),
        .tape_ready(1'b0), .tape_size(25'd0), .tape_fetch(), .tape_addr(),
        .tape_fetch_ready(1'b0), .tape_byte(8'd0),
        .disk_addr(disk_addr),
        .disk_byte(disk_byte),
        .disk_fetch(disk_fetch),
        .disk_fetch_ready(disk_fetch_ready),
        .disk_ready(!reset_q && unit0_state == 2'(`FES_COMPUTER_MEDIA_STATE_READY)),
        .slot1_request(slot1_unused),
        .slot2_request(slot2_unused),
        .slot1_response(`C64_BUS_RSP'd0),
        .slot2_response(`C64_BUS_RSP'd0),
        .video_clk(clk),
        .red(),
        .green(),
        .blue(),
        .de(),
        .hsync(),
        .vsync(),
        .audio_sample(core_audio),
        .debug_stage(c64_debug_stage),
        .debug_error(c64_debug_error),
        .debug_iec(c64_debug_iec),
        .debug_pc(cpu_pc),
        .firmware_write_addr(firmware_write_addr),
        .firmware_write_data(firmware_write_data),
        .firmware_write_enable(firmware_write_enable),
        .raw_pixel_valid(raw_pixel_valid),
        .raw_pixel_x(raw_pixel_x),
        .raw_pixel_y(raw_pixel_y),
        .raw_pixel_color(raw_pixel_color),
        .raw_frame_done(raw_frame_done)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    // Colodore PAL 16-entry BGRX8888 palette matching c64_vic.v (PAL_VIDEO = 1).
    function automatic [31:0] c64_palette_entry(input [3:0] index);
        begin
            case (index)
                4'h0: c64_palette_entry = 32'h00000000;
                4'h1: c64_palette_entry = 32'h00FFFFFF;
                4'h2: c64_palette_entry = 32'h00813338;
                4'h3: c64_palette_entry = 32'h0075CEC8;
                4'h4: c64_palette_entry = 32'h008E3C97;
                4'h5: c64_palette_entry = 32'h0056AC4D;
                4'h6: c64_palette_entry = 32'h002E2C9B;
                4'h7: c64_palette_entry = 32'h00EDF171;
                4'h8: c64_palette_entry = 32'h008E5029;
                4'h9: c64_palette_entry = 32'h00553800;
                4'hA: c64_palette_entry = 32'h00C46C71;
                4'hB: c64_palette_entry = 32'h004A4A4A;
                4'hC: c64_palette_entry = 32'h007B7B7B;
                4'hD: c64_palette_entry = 32'h00A9FF9F;
                4'hE: c64_palette_entry = 32'h00706DEB;
                default: c64_palette_entry = 32'h00B2B2B2;
            endcase
        end
    endfunction

    reg [119:0] cap_pack;
    reg         cap_line_we;
    reg [9:0]   cap_line_y;
    reg [5:0]   cap_line_beat;
    reg [127:0] cap_line_data;
    reg         cap_frame_done;

    always @(posedge clk) begin
        if (reset_q) begin
            cap_pack       <= 120'd0;
            cap_line_we    <= 1'b0;
            cap_line_y     <= 10'd0;
            cap_line_beat  <= 6'd0;
            cap_line_data  <= 128'd0;
            cap_frame_done <= 1'b0;
        end else begin
            cap_line_we    <= 1'b0;
            cap_frame_done <= raw_frame_done;
            if (raw_pixel_valid) begin
                if (raw_pixel_x[3:0] != 4'hF) begin
                    cap_pack[{raw_pixel_x[3:0], 3'd0} +: 8] <= {4'd0, raw_pixel_color};
                end else begin
                    cap_line_we   <= 1'b1;
                    cap_line_y    <= {1'b0, raw_pixel_y};
                    cap_line_beat <= {1'b0, raw_pixel_x[8:4]};
                    cap_line_data <= {4'd0, raw_pixel_color, cap_pack};
                end
            end
        end
    end

    wire [5:0] pal_beat;
    wire [127:0] pal_data = {
        c64_palette_entry({pal_beat[1:0], 2'd3}),
        c64_palette_entry({pal_beat[1:0], 2'd2}),
        c64_palette_entry({pal_beat[1:0], 2'd1}),
        c64_palette_entry({pal_beat[1:0], 2'd0})
    };

    wire         p0_reset, p0_drained;
    wire [27:0]  p0_address;
    wire [7:0]   p0_burstcount;
    wire         p0_write, p0_waitrequest;
    wire [127:0] p0_writedata;
    wire [15:0]  p0_byteenable;

    fes_de25_raw_capture #(
        .FRAME_WIDTH(384),
        .FRAME_HEIGHT(272),
        .CAPTURE_BASE(28'h000A0000),
        .SLOT_WORDS(28'h00020000),
        .STRIDE_WORDS(16'd50),
        .PALETTE_WORDS(7'd4),
        .LINE_BEAT_BITS(5)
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
    wire unused_c64 = ^{cap_win_address[31:28], win_readdata, win_readdatavalid,
                        firmware_ready_unused, display_opcode, display_index, display_argument,
                        unit0_size, slot1_unused, slot2_unused, p0_drained};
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
            audio_left     <= 16'd0;
            audio_right    <= 16'd0;
        end else begin
            machine_clocks <= machine_clocks + 64'd1;
            pipe1_valid    <= req_q;
            pipe1_addr     <= addr_q;
            pr_rsp_valid   <= pipe1_valid;
            if (req_q) counter <= counter + 32'd1;
            if (pipe1_valid) begin
                case (pipe1_addr)
                    8'd0:    pr_rsp_data <= PERSONA_ID;
                    8'd1:    pr_rsp_data <= {16'd0, cpu_pc};
                    8'd2:    pr_rsp_data <= {8'd0, c64_debug_iec, c64_debug_error, c64_debug_stage};
                    8'd3:    pr_rsp_data <= {26'd0, window_idle, fault_no_grant, fault_outside, fault_port};
                    default: pr_rsp_data <= PERSONA_ID ^ counter ^ (unused_c64 ? 32'd0 : 32'd0);
                endcase
            end
            gpi          <= firmware_gpi;
            audio_left   <= core_audio;
            audio_right  <= core_audio;
        end
    end
endmodule
