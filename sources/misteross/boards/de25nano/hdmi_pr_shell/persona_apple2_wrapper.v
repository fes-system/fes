// SPDX-License-Identifier: GPL-2.0-or-later
`include "fes_computer.vh"
`include "apple2_bus.vh"
// Real Apple II+ core wrapper inside the Stage B2 DE25 PR slot
// (`de25-hdmi-pr-shell-v1`). Uses uploaded 16 KiB firmware (fes.fabric.firmware-upload),
// an M20K 143,360-byte Disk II store (fes.media.apple2-floppy), and direct
// 720p60 apple2_video via fes_hdmi_pr_video_mux with zero HPS DDR window or board SDRAM dependence.
module hdmi_pr_realcore_slot_apple2 (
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
    localparam [31:0]  PERSONA_ID = 32'hc003000a;
    localparam [127:0] APPLE2_BUILD_ID = 128'h000000000000000000000000c003000a;
    localparam [31:0]  FIRMWARE_BYTES = 32'd16384;

    (* preserve, dont_merge *) reg         req_q, reset_q, grant_q;
    (* preserve, dont_merge *) reg [7:0]   addr_q;
    (* preserve, dont_merge *) reg [31:0]  gpo_q;
    (* preserve, dont_merge *) reg         win_wait_q, win_rvalid_q, win_wresp_q;
    (* preserve, dont_merge *) reg [127:0] win_rdata_q;
    reg         pipe1_valid;
    reg [7:0]   pipe1_addr;
    reg [31:0]  counter;
    reg         display_rsp_valid;

    wire [31:0]  firmware_gpi, mailbox_gpo, mailbox_gpi;
    wire         exec_reset, firmware_ready_unused;
    wire [15:0]  firmware_write_addr, firmware_write_data;
    wire [1:0]   firmware_write_enable;
    wire [143:0] keyboard_rows;
    wire [15:0]  controller_buttons;
    wire [17:0]  media_write_addr;
    wire [15:0]  media_write_data;
    wire [1:0]   media_write_enable, unit0_state;
    wire [31:0]  unit0_size_unused;
    wire         display_request;
    wire [6:0]   display_opcode;
    wire [7:0]   display_index;
    wire [15:0]  display_argument;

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
        .ENABLE_APPLE2_FLOPPY(1),
        .ENABLE_SESSION_DISPLAY(0),
        .ENABLE_HPS_DDR_WINDOW(0),
        .ENABLE_MEDIA_BACKPRESSURE(0),
        .MEDIA_AW(18),
        .UNIT0_MIN(`FES_COMPUTER_APPLE2_FLOPPY_BYTES),
        .UNIT0_MAX(`FES_COMPUTER_APPLE2_FLOPPY_BYTES)
    ) gp_mailbox (
        .clk(clk),
        .reset(reset_q),
        .gpo(mailbox_gpo),
        .build_id(APPLE2_BUILD_ID),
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
        .media_write_ready(1'b1),
        .unit0_state(unit0_state),
        .unit0_size(unit0_size_unused),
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

    wire machine_reset = exec_reset || reset_q;

    wire       key_event, reset_key;
    wire [6:0] key_code;
    wire [1:0] apple_keys;
    apple2_keyboard #(
        .QUIET_CLOCKS(100_000),
        .REPEAT_DELAY_CLOCKS(50_000_000),
        .REPEAT_RATE_CLOCKS(6_666_667)
    ) keyboard (
        .clk(clk),
        .reset(machine_reset),
        .rows(keyboard_rows),
        .key_event(key_event),
        .key_code(key_code),
        .reset_key(reset_key),
        .apple_keys(apple_keys)
    );

    function [7:0] axis;
        input low, high;
        axis = low ? 8'd0 : high ? 8'd255 : 8'd128;
    endfunction
    wire [2:0] buttons = {controller_buttons[12],
                          controller_buttons[5] | apple_keys[1],
                          controller_buttons[4] | apple_keys[0]};
    wire [31:0] paddles = {axis(controller_buttons[8], controller_buttons[9]),
                           axis(controller_buttons[10], controller_buttons[11]),
                           axis(controller_buttons[0], controller_buttons[1]),
                           axis(controller_buttons[2], controller_buttons[3])};

    wire [`A2_BUS_REQ-1:0] slot_request;
    wire [7:0]  slot_devsel;
    wire [7:0]  slot_iosel;
    wire [`A2_BUS_RSP-1:0] disk_response;
    wire        text_mode, mixed_mode, page2, hires_mode;
    wire [15:0] video_addr;
    wire [7:0]  video_data;
    wire        speaker;
    wire signed [15:0] slot_audio, core_audio;
    wire [15:0] debug_pc_addr;
    wire        cpu_cycle;

    apple2_machine #(
        .BUILTIN_ROM_SLOTS(8'b0100_0000),
        .SYSTEM_CLOCK_HZ(100_000_000),
        .CPU_CLOCK_HZ(1_020_484)
    ) machine (
        .clk_sys(clk),
        .reset(machine_reset),
        .reset_key(reset_key),
        .key_event(key_event),
        .key_code(key_code),
        .buttons(buttons),
        .paddles(paddles),
        .cassette_in(1'b0),
        .slot_request(slot_request),
        .slot_devsel(slot_devsel),
        .slot_iosel(slot_iosel),
        .slot_response({`A2_BUS_RSP'd0, disk_response, {5{`A2_BUS_RSP'd0}}, `A2_BUS_RSP'd0}),
        .video_text(text_mode),
        .video_mixed(mixed_mode),
        .video_page2(page2),
        .video_hires(hires_mode),
        .annunciators(),
        .video_clk(pixel_clk),
        .video_addr(video_addr),
        .video_data(video_data),
        .speaker(speaker),
        .cassette_out(),
        .slot_audio(slot_audio),
        .debug_pc_addr(debug_pc_addr),
        .cpu_cycle(cpu_cycle),
        .debug_bus_data(),
        .debug_bus_write(),
        .firmware_write_addr(firmware_write_addr),
        .firmware_write_data(firmware_write_data),
        .firmware_write_enable(firmware_write_enable)
    );

    wire [3:0]  phases;
    wire        motor_on, drive2, bit_ce, read_bit, write_protect;
    wire [17:0] disk_read_addr;
    wire [7:0]  disk_read_data;
    apple2_disk2_card #(
        .MOTOR_OFF_DELAY_CYCLES(1_000_000)
    ) disk_card (
        .clk(clk),
        .request(slot_request),
        .devsel(slot_devsel[6]),
        .response(disk_response),
        .phases(phases),
        .motor_on(motor_on),
        .drive2(drive2),
        .bit_ce(bit_ce),
        .read_bit(read_bit),
        .write_protect(write_protect)
    );

    apple2_pr_disk_store disk_store (
        .clk(clk),
        .write_addr(media_write_addr),
        .write_data(media_write_data),
        .write_enable(media_write_enable),
        .read_addr(disk_read_addr),
        .read_data(disk_read_data)
    );

    apple2_disk2_drive drive (
        .clk(clk),
        .reset(machine_reset),
        .cpu_ce(cpu_cycle),
        .phases(phases),
        .motor_on(motor_on),
        .drive2(drive2),
        .disk_present(unit0_state == 2'(`FES_COMPUTER_MEDIA_STATE_READY)),
        .media_addr(disk_read_addr),
        .media_q(disk_read_data),
        .bit_ce(bit_ce),
        .read_bit(read_bit),
        .write_protect(write_protect),
        .track(),
        .quarter_track()
    );

    apple2_audio audio_mix (
        .clk(clk),
        .reset(machine_reset),
        .cpu_cycle(cpu_cycle),
        .speaker(speaker),
        .slot_audio(slot_audio),
        .sample(core_audio)
    );

    wire [7:0] v_r, v_g, v_b;
    wire       v_de, v_hs, v_vs;
    apple2_video video (
        .pixel_clk(pixel_clk),
        .text_mode(text_mode),
        .mixed_mode(mixed_mode),
        .page2(page2),
        .hires_mode(hires_mode),
        .ram_addr(video_addr),
        .ram_data(video_data),
        .red(v_r),
        .green(v_g),
        .blue(v_b),
        .de(v_de),
        .hsync(v_hs),
        .vsync(v_vs),
        .frame_tick()
    );
    /* verilator lint_on PINCONNECTEMPTY */

    wire unused_apple2 = ^{
        firmware_ready_unused, display_opcode, display_index, display_argument,
        unit0_size_unused, controller_buttons[15:13], controller_buttons[7:6],
        slot_devsel[7], slot_devsel[5:0], slot_iosel
    };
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
                    pr_rsp_data <= {16'd0, debug_pc_addr};
                end else if (pipe1_addr == 8'hfe) begin
                    pr_rsp_data <= win_rdata_fold ^ {28'd0, grant_q, win_wait_q, win_rvalid_q, win_wresp_q};
                end else begin
                    pr_rsp_data <= PERSONA_ID ^ counter ^ (unused_apple2 ? 32'd0 : 32'd0);
                end
            end
            gpi          <= firmware_gpi;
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
            machine_video <= {1'b1, v_vs, v_hs, v_de, v_r, v_g, v_b};
            video_active  <= 1'b1;
        end
    end
endmodule
