// SPDX-License-Identifier: GPL-2.0-or-later
`include "fes_computer.vh"
// Real PC/XT DOS core wrapper inside the Stage B2 DE25 PR slot
// (`de25-hdmi-pr-shell-v1`, persona ID 0xc0030008). Uses the 256 MiB HPS DDR
// window (`pcxt_pr_window_memory`) for guest 1 MiB RAM/ROM + 360 KiB floppy
// storage, uploaded 72 KiB BIOS+font firmware (`fes.fabric.firmware-upload`),
// and dynamic raw-frame FVI1 (INDEX8) CGA/MDA/Hercules capture arbitrated with
// guest memory onto `slot_win_*` for Cortex-A76 CPU-HDMI scanout.
module hdmi_pr_realcore_slot_pcxt (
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
    localparam [31:0]  PERSONA_ID     = 32'hc0030008;
    localparam [127:0] PCXT_BUILD_ID  = 128'h000000000000000000000000c0030008;
    localparam [31:0]  FIRMWARE_BYTES = 32'd73728;

    (* preserve, dont_merge *) reg        req_q, reset_q, grant_q;
    (* preserve, dont_merge *) reg [7:0]  addr_q;
    (* preserve, dont_merge *) reg [31:0] gpo_q;
    (* preserve, dont_merge *) reg        video_hold_src;

    reg        pipe1_valid;
    reg [7:0]  pipe1_addr;
    reg [31:0] counter;
    reg [63:0] machine_clocks;
    reg        display_rsp_valid;

    wire [31:0] firmware_gpi, mailbox_gpo, mailbox_gpi;
    wire        exec_reset;
    wire [16:0] firmware_write_addr;
    wire [15:0] firmware_write_data;
    wire [1:0]  firmware_write_enable;
    wire        firmware_write_ready;

    wire        firmware_restart;
    reg         machine_cold;
    always @(posedge clk) machine_cold <= reset_q || firmware_restart;

    /* verilator lint_off PINCONNECTEMPTY */
    fes_firmware_upload_resettable #(.AW(17), .BYTES(FIRMWARE_BYTES)) firmware (
        .clk(clk),
        .reset(reset_q),
        .gpo(gpo_q),
        .gpi(firmware_gpi),
        .mailbox_gpo(mailbox_gpo),
        .mailbox_gpi(mailbox_gpi),
        .exec_reset(exec_reset),
        .ready(),
        .write_addr(firmware_write_addr),
        .write_data(firmware_write_data),
        .write_enable(firmware_write_enable),
        .write_ready(firmware_write_ready)
    );

    wire [143:0] keyboard_rows;
    wire         media_frozen, media_write_busy, media_changed;
    wire         snapshot_read_valid, snapshot_read_ready;
    wire [19:0]  snapshot_read_address;
    wire [7:0]   snapshot_read_data;
    wire         media_present, disk_restart, disk_load_valid, disk_load_ready, disk_load_done, disk_loaded;
    wire [1:0]   media_unit_state;
    wire [18:0]  disk_load_address;
    wire [7:0]   disk_load_data;
    wire [18:0]  source_addr;
    wire [15:0]  source_data;
    wire [1:0]   source_enable;
    wire         source_ready;
    wire [1:0]   video_card, mono_tint;
    wire         display_request;
    wire [6:0]   display_opcode;
    wire [7:0]   display_index;
    wire [15:0]  display_argument;
    wire         storage_request, storage_response_valid, storage_response_error, execution_accepted;
    wire [6:0]   storage_opcode;
    wire [7:0]   storage_index;
    wire [15:0]  storage_argument, storage_response_data;

    fes_computer_mailbox_core_resettable #(
        .ENABLE_PCXT_FLOPPY(1),
        .ENABLE_PCXT_FLOPPY_WRITE(1),
        .ENABLE_KEYBOARD(1),
        .ENABLE_PORTS(1),
        .ENABLE_AUDIO(1),
        .ENABLE_PERSISTENCE(1),
        .ENABLE_PCXT_MACHINE(1),
        .ENABLE_MEDIA_BACKPRESSURE(1),
        .MEDIA_AW(19),
        .ENABLE_SESSION_DISPLAY(1),
        .ENABLE_HPS_DDR_WINDOW(1),
        .UNIT0_MIN(`FES_COMPUTER_PCXT_FLOPPY_BYTES),
        .UNIT0_MAX(`FES_COMPUTER_PCXT_FLOPPY_BYTES)
    ) gp_mailbox (
        .clk(clk),
        .reset(reset_q),
        .gpo(mailbox_gpo),
        .build_id(PCXT_BUILD_ID),
        .gpi(mailbox_gpi),
        .exec_reset(exec_reset),
        .keyboard_rows(keyboard_rows),
        .controller_buttons(),
        .mouse_valid(),
        .mouse_dx(),
        .mouse_dy(),
        .mouse_buttons(),
        .mouse_ready(1'b0),
        .media_write_addr(source_addr),
        .media_write_data(source_data),
        .media_write_enable(source_enable),
        .media_write_unit(),
        .media_write_ready(source_ready),
        .media_write_busy(media_write_busy),
        .media_changed(media_changed),
        .media_reset(machine_cold),
        .media_frozen(media_frozen),
        .media_read_req(snapshot_read_valid),
        .media_read_addr(snapshot_read_address),
        .media_read_ready(snapshot_read_ready),
        .media_read_data(snapshot_read_data),
        .save_ready(1'b0),
        .save_busy(1'b0),
        .save_size(15'd0),
        .unit0_state(media_unit_state),
        .unit0_size(),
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
        .storage_request(storage_request),
        .storage_opcode(storage_opcode),
        .storage_index(storage_index),
        .storage_argument(storage_argument),
        .storage_response_valid(storage_response_valid),
        .storage_response_error(storage_response_error),
        .storage_response_data(storage_response_data),
        .execution_accepted(execution_accepted)
    );

    pcxt_machine_settings machine_settings (
        .clk(clk),
        .exec_reset(exec_reset),
        .execution_accepted(execution_accepted),
        .request(storage_request),
        .opcode(storage_opcode),
        .index(storage_index),
        .argument(storage_argument),
        .response_valid(storage_response_valid),
        .response_error(storage_response_error),
        .response_data(storage_response_data),
        .video_card(video_card),
        .mono_tint(mono_tint)
    );

    pcxt_media media (
        .clk(clk),
        .cold_reset(machine_cold),
        .unit_state(media_unit_state),
        .source_addr(source_addr),
        .source_data(source_data),
        .source_enable(source_enable),
        .source_ready(source_ready),
        .disk_restart(disk_restart),
        .media_present(media_present),
        .disk_loaded(disk_loaded),
        .disk_valid(disk_load_valid),
        .disk_address(disk_load_address),
        .disk_data(disk_load_data),
        .disk_ready(disk_load_ready),
        .disk_done(disk_load_done)
    );

    wire        firmware_valid, firmware_ready, firmware_done;
    wire [15:0] firmware_address;
    wire [7:0]  firmware_data;
    wire [11:0] cga_font_address, mda_font_address;
    wire [7:0]  cga_font_data, mda_font_data;
    fes_pcxt_firmware loader (
        .clk(clk),
        .cold_reset(machine_cold),
        .restart(firmware_restart),
        .write_addr(firmware_write_addr),
        .write_data(firmware_write_data),
        .write_enable(firmware_write_enable),
        .write_ready(firmware_write_ready),
        .firmware_valid(firmware_valid),
        .firmware_address(firmware_address),
        .firmware_data(firmware_data),
        .firmware_ready(firmware_ready),
        .firmware_done(firmware_done),
        .cga_font_address(cga_font_address),
        .mda_font_address(mda_font_address),
        .cga_font_data(cga_font_data),
        .mda_font_data(mda_font_data)
    );

    reg [15:0] next_address;
    reg        loading;
    reg        firmware_loaded;
    reg        machine_reset;
    wire       initialized;
    wire       loader_ready, loader_done;
    wire       loader_valid = firmware_valid && !firmware_loaded && !loading &&
                              firmware_address == next_address;
    assign firmware_ready = loader_ready && !firmware_loaded && !loading &&
                            firmware_address == next_address;
    assign firmware_done = loader_done;

    always @(posedge clk) begin
        if (machine_cold) begin
            firmware_loaded <= 1'b0;
            next_address    <= 16'd0;
            loading         <= 1'b0;
        end else begin
            if (loader_valid && loader_ready) loading <= 1'b1;
            if (loader_done) begin
                loading <= 1'b0;
                if (&next_address) firmware_loaded <= 1'b1;
                else next_address <= next_address + 1'b1;
            end
        end
    end

    wire disk_storage_valid, disk_storage_ready, disk_storage_done;
    pcxt_disk_loader disk_loader (
        .clk(clk),
        .cold_reset(machine_cold),
        .restart(disk_restart),
        .load_valid(disk_load_valid),
        .load_ready(disk_load_ready),
        .load_done(disk_load_done),
        .load_address(disk_load_address),
        .loaded(disk_loaded),
        .storage_valid(disk_storage_valid),
        .storage_ready(disk_storage_ready),
        .storage_done(disk_storage_done)
    );

    wire start_without_media = firmware_loaded && !exec_reset &&
                               {30'd0, media_unit_state} == `FES_COMPUTER_MEDIA_STATE_EMPTY;
    wire boot_media_hold;
    pcxt_boot_media_gate #(.ENABLE(1)) media_gate (
        .clk(clk),
        .cold_reset(machine_cold),
        .media_present(media_present),
        .start_without_media(start_without_media),
        .hold(boot_media_hold)
    );

    wire hold_machine = boot_media_hold || reset_q;
    always @(posedge clk)
        machine_reset <= machine_cold || exec_reset || hold_machine || !firmware_loaded || !initialized;

    wire       fdc_write_busy, fdc_write_valid, fdc_write_ready, fdc_write_error;
    wire [9:0] fdc_write_lba;
    wire [8:0] fdc_write_index;
    wire [7:0] fdc_write_data;
    wire       writer_busy, writer_valid, writer_ready, writer_done;
    wire [18:0] writer_address;
    wire [7:0]  writer_data;
    wire       storage_valid, storage_ready, storage_done;
    wire [18:0] storage_address;
    wire [7:0]  storage_data;
    wire       shared_read_valid, shared_read_ready, shared_read_reset_safe;
    wire [18:0] shared_read_address;
    wire [7:0]  shared_read_data;
    wire       media_read_valid_m, media_read_ready_m;
    wire [18:0] media_read_addr_m;
    wire [7:0]  media_read_data_m;

    assign media_write_busy = fdc_write_busy || writer_busy;

    pcxt_sector_writer writer (
        .clk(clk),
        .cold_reset(machine_cold),
        .sector_valid(fdc_write_valid),
        .sector_lba(fdc_write_lba),
        .sector_index(fdc_write_index),
        .sector_data(fdc_write_data),
        .sector_ready(fdc_write_ready),
        .sector_error(fdc_write_error),
        .busy(writer_busy),
        .media_changed(media_changed),
        .storage_valid(writer_valid),
        .storage_ready(writer_ready),
        .storage_done(writer_done),
        .storage_address(writer_address),
        .storage_data(writer_data)
    );

    pcxt_media_arbiter media_arbiter (
        .clk(clk),
        .cold_reset(machine_cold),
        .machine_reset(machine_reset),
        .host_valid(disk_storage_valid),
        .host_ready(disk_storage_ready),
        .host_done(disk_storage_done),
        .host_address(disk_load_address),
        .host_data(disk_load_data),
        .guest_valid(writer_valid),
        .guest_ready(writer_ready),
        .guest_done(writer_done),
        .guest_address(writer_address),
        .guest_data(writer_data),
        .storage_valid(storage_valid),
        .storage_ready(storage_ready),
        .storage_done(storage_done),
        .storage_address(storage_address),
        .storage_data(storage_data),
        .fdc_valid(media_read_valid_m && !writer_busy),
        .fdc_address(media_read_addr_m),
        .fdc_ready(media_read_ready_m),
        .fdc_data(media_read_data_m),
        .snapshot_valid(snapshot_read_valid && !snapshot_read_address[19]),
        .snapshot_address(snapshot_read_address[18:0]),
        .snapshot_ready(snapshot_read_ready),
        .snapshot_data(snapshot_read_data),
        .read_valid(shared_read_valid),
        .read_reset_safe(shared_read_reset_safe),
        .read_address(shared_read_address),
        .read_ready(shared_read_ready),
        .read_data(shared_read_data)
    );

    wire       keyboard_clock, keyboard_data;
    wire       keyboard_clock_low, keyboard_data_low, keyboard_clear;
    wire       code_valid, code_ready, frontend_reset;
    wire [7:0] code;
    pcxt_hid_keyboard frontend (
        .clk(clk),
        .reset(frontend_reset),
        .rows(keyboard_rows),
        .code_valid(code_valid),
        .code(code),
        .code_ready(code_ready)
    );
    pcxt_xt_keyboard_bat keyboard (
        .clk(clk),
        .reset(machine_reset),
        .code_valid(code_valid),
        .code(code),
        .code_ready(code_ready),
        .frontend_reset(frontend_reset),
        .clock_low(keyboard_clock_low),
        .data_low(keyboard_data_low),
        .keyboard_clear(keyboard_clear),
        .keyboard_clock(keyboard_clock),
        .keyboard_data(keyboard_data)
    );

    wire        memory_valid, memory_ready, memory_done, write_cycle;
    wire [19:0] cpu_address;
    wire [7:0]  cpu_wdata, cpu_rdata;
    wire        halted, speaker_valid, hercules_graphics_mode;
    wire [1:0]  fault;
    wire [1:0]  display_pixel_ce, display_de, display_sof, display_eol;
    wire [7:0]  display_rgbi;
    wire signed [15:0] core_audio;

    pcxt_machine #(
        .DIAGNOSTIC_PROBE(0),
        .SEPARATE_CPU_CLOCK(0),
        .FLOPPY(1),
        .FLOPPY_WRITE(1),
        .HERCULES(1),
        .BOARD_CLOCK_HZ(100000000),
        .SWITCHES(8'h2d)
    ) machine (
        .clk(clk),
        .clk_cpu(clk),
        .reset(machine_reset),
        .video_card(video_card),
        .hercules_graphics_mode(hercules_graphics_mode),
        .memory_valid(memory_valid),
        .media_present(media_present && disk_loaded),
        .cold_reset(machine_cold),
        .media_frozen(media_frozen),
        .media_write_busy(fdc_write_busy),
        .media_write_valid(fdc_write_valid),
        .media_write_lba(fdc_write_lba),
        .media_write_index(fdc_write_index),
        .media_write_data(fdc_write_data),
        .media_write_ready(fdc_write_ready),
        .media_write_error(fdc_write_error),
        .media_read_valid(media_read_valid_m),
        .media_read_addr(media_read_addr_m),
        .media_read_ready(media_read_ready_m),
        .media_read_data(media_read_data_m),
        .memory_ready(memory_ready),
        .memory_done(memory_done),
        .memory_rdata(cpu_rdata),
        .address(cpu_address),
        .wdata(cpu_wdata),
        .write_cycle(write_cycle),
        .fault(fault),
        .guest_ce(),
        .halted(halted),
        .accepted(),
        .completed(),
        .cycle_kind(),
        .cycle_rdata(),
        .keyboard_clock(keyboard_clock),
        .keyboard_data(keyboard_data),
        .keyboard_clock_low(keyboard_clock_low),
        .keyboard_data_low(keyboard_data_low),
        .keyboard_clear(keyboard_clear),
        .cga_font_address(cga_font_address),
        .mda_font_address(mda_font_address),
        .cga_font_data(cga_font_data),
        .mda_font_data(mda_font_data),
        .pixel_ce(display_pixel_ce),
        .de(display_de),
        .hs(),
        .vs(),
        .sof(display_sof),
        .eol(display_eol),
        .rgbi(display_rgbi),
        .dma_owner(),
        .refresh_done(),
        .audio_valid(speaker_valid),
        .audio_sample(core_audio)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    wire         window_idle;
    wire [27:0]  mem_win_address;
    wire [7:0]   mem_win_burstcount;
    wire         mem_win_read, mem_win_write;
    wire [127:0] mem_win_writedata, mem_win_readdata;
    wire [15:0]  mem_win_byteenable;
    wire         mem_win_waitrequest, mem_win_readdatavalid, mem_win_writeresponsevalid;

    pcxt_pr_window_memory memory (
        .clk(clk),
        .cold_reset(machine_cold),
        .reset(machine_reset),
        .win_grant_valid(grant_q),
        .initialized(initialized),
        .window_idle(window_idle),
        .memory_valid(memory_valid),
        .memory_ready(memory_ready),
        .address(cpu_address),
        .wdata(cpu_wdata),
        .write_cycle(write_cycle),
        .memory_done(memory_done),
        .memory_rdata(cpu_rdata),
        .firmware_valid(loader_valid),
        .firmware_ready(loader_ready),
        .firmware_address(firmware_address),
        .firmware_data(firmware_data),
        .firmware_done(loader_done),
        .disk_load_valid(storage_valid),
        .disk_load_ready(storage_ready),
        .disk_load_address(storage_address),
        .disk_load_data(storage_data),
        .disk_load_done(storage_done),
        .media_read_valid(shared_read_valid),
        .media_read_reset_safe(shared_read_reset_safe),
        .media_read_addr(shared_read_address),
        .media_read_ready(shared_read_ready),
        .media_read_data(shared_read_data),
        .win_address(mem_win_address),
        .win_burstcount(mem_win_burstcount),
        .win_read(mem_win_read),
        .win_write(mem_win_write),
        .win_writedata(mem_win_writedata),
        .win_byteenable(mem_win_byteenable),
        .win_waitrequest(mem_win_waitrequest),
        .win_readdata(mem_win_readdata),
        .win_readdatavalid(mem_win_readdatavalid),
        .win_writeresponsevalid(mem_win_writeresponsevalid)
    );

    wire select_mono = (video_card == 2'd1 || video_card == 2'd2);
    wire raw_pixel_ce = display_pixel_ce[select_mono];
    wire raw_source_de = display_de[select_mono];
    wire raw_source_sof = display_sof[select_mono];
    wire raw_source_eol = display_eol[select_mono];
    wire [3:0] raw_rgbi = select_mono ? display_rgbi[7:4] : display_rgbi[3:0];
    wire [1:0] raw_source_mode = !select_mono ? 2'd0 : (hercules_graphics_mode ? 2'd2 : 2'd1);

    function automatic [31:0] pcxt_palette_entry(
        input [3:0] c,
        input [1:0] mode,
        input [1:0] tint
    );
        reg [7:0] r, g, b;
        begin
            if (mode == 2'd0) begin
                r = (c[2] ? 8'hAA : 8'h00) + (c[3] ? 8'h55 : 8'h00);
                g = (c == 4'd6) ? 8'h55 : ((c[1] ? 8'hAA : 8'h00) + (c[3] ? 8'h55 : 8'h00));
                b = (c[0] ? 8'hAA : 8'h00) + (c[3] ? 8'h55 : 8'h00);
                pcxt_palette_entry = {8'h00, r, g, b};
            end else if (c == 4'd0) begin
                pcxt_palette_entry = 32'h00000000;
            end else if (tint == 2'd1) begin
                pcxt_palette_entry = c[3] ? 32'h0055FF55 : 32'h0000AA00;
            end else if (tint == 2'd2) begin
                pcxt_palette_entry = c[3] ? 32'h00FFBB33 : 32'h00CC7700;
            end else begin
                pcxt_palette_entry = c[3] ? 32'h00FFFFFF : 32'h00AAAAAA;
            end
        end
    endfunction

    wire p0_reset, p0_drained;
    reg [1:0]   cap_mode;
    reg [1:0]   cap_tint;
    reg [10:0]  cap_sx;
    reg [9:0]   cap_sy;
    reg         cap_active;
    reg         cap_bad;
    reg [7:0]   cap_beat_pix [0:14];
    reg         cap_line_we;
    reg [9:0]   cap_line_y;
    reg [5:0]   cap_line_beat;
    reg [127:0] cap_line_data;
    reg [9:0]   cap_frame_width;
    reg [9:0]   cap_frame_height;
    reg [5:0]   cap_frame_beats;
    reg [3:0]   cap_frame_meta;
    reg         cap_frame_done;

    wire [1:0]  safe_mode = (raw_source_mode == 2'd3) ? 2'd0 : raw_source_mode;
    wire [1:0]  cur_mode = raw_source_sof ? safe_mode : cap_mode;
    wire [1:0]  cur_tint = raw_source_sof ? mono_tint : cap_tint;
    wire        cur_mono = (cur_mode != 2'd0);
    wire [10:0] cur_width = cur_mono ? 11'd720 : 11'd640;
    wire [9:0]  cur_height = (cur_mode == 2'd2) ? 10'd348 : (cur_mono ? 10'd350 : 10'd200);
    wire [5:0]  cur_beats = cur_mono ? 6'd45 : 6'd40;
    wire [10:0] sx = raw_source_sof ? 11'd0 : cap_sx;
    wire [9:0]  sy = raw_source_sof ? 10'd0 : cap_sy;
    wire        expected_de = (sx < cur_width) && (sy < cur_height);
    wire        running = raw_source_sof ? 1'b1 : cap_active;
    wire        good = raw_source_sof || !cap_bad;

    always @(posedge clk) begin
        cap_line_we    <= 1'b0;
        cap_frame_done <= 1'b0;
        if (reset_q) begin
            cap_mode         <= 2'd0;
            cap_tint         <= 2'd0;
            cap_sx           <= 11'd0;
            cap_sy           <= 10'd0;
            cap_active       <= 1'b0;
            cap_bad          <= 1'b0;
            cap_line_y       <= 10'd0;
            cap_line_beat    <= 6'd0;
            cap_line_data    <= 128'd0;
            cap_frame_width  <= 10'd640;
            cap_frame_height <= 10'd200;
            cap_frame_beats  <= 6'd40;
            cap_frame_meta   <= 4'd0;
        end else if (p0_reset || video_hold_src) begin
            cap_active <= 1'b0;
            cap_bad    <= 1'b0;
        end else if (raw_pixel_ce) begin
            if (raw_source_sof) begin
                cap_active <= 1'b1;
                cap_bad    <= 1'b0;
                cap_mode   <= safe_mode;
                cap_tint   <= mono_tint;
            end
            if (raw_source_eol) begin
                cap_sx <= 11'd0;
                cap_sy <= (sy == 10'd1023) ? sy : (sy + 10'd1);
            end else begin
                cap_sx <= (sx == 11'd2047) ? sx : (sx + 11'd1);
                cap_sy <= sy;
            end
            if (running && good) begin
                if ((raw_source_de != expected_de) || (raw_source_eol && sx < (cur_width - 11'd1))) begin
                    cap_bad    <= 1'b1;
                    cap_active <= 1'b0;
                end else begin
                    if (raw_source_de) begin
                        if (sx[3:0] == 4'd15) begin
                            cap_line_we   <= 1'b1;
                            cap_line_y    <= sy;
                            cap_line_beat <= sx[9:4];
                            cap_line_data <= {
                                {4'd0, raw_rgbi},
                                cap_beat_pix[14], cap_beat_pix[13], cap_beat_pix[12], cap_beat_pix[11],
                                cap_beat_pix[10], cap_beat_pix[9],  cap_beat_pix[8],  cap_beat_pix[7],
                                cap_beat_pix[6],  cap_beat_pix[5],  cap_beat_pix[4],  cap_beat_pix[3],
                                cap_beat_pix[2],  cap_beat_pix[1],  cap_beat_pix[0]
                            };
                            cap_frame_width  <= cur_width[9:0];
                            cap_frame_height <= cur_height;
                            cap_frame_beats  <= cur_beats;
                            cap_frame_meta   <= {cur_mode, cur_tint};
                        end else begin
                            cap_beat_pix[sx[3:0]] <= {4'd0, raw_rgbi};
                        end
                    end
                    if (raw_source_eol && (sy == (cur_height - 10'd1)) &&
                        (sx >= cur_width || (raw_source_de && sx == (cur_width - 11'd1)))) begin
                        cap_frame_done <= 1'b1;
                        cap_active     <= 1'b0;
                    end
                end
            end
        end
    end

    wire [5:0] pal_beat;
    wire [3:0] active_meta;
    wire [1:0] active_mode = active_meta[3:2];
    wire [1:0] active_tint = active_meta[1:0];
    wire [127:0] pal_data = {
        pcxt_palette_entry({pal_beat[1:0], 2'd3}, active_mode, active_tint),
        pcxt_palette_entry({pal_beat[1:0], 2'd2}, active_mode, active_tint),
        pcxt_palette_entry({pal_beat[1:0], 2'd1}, active_mode, active_tint),
        pcxt_palette_entry({pal_beat[1:0], 2'd0}, active_mode, active_tint)
    };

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
        .META_BITS(4)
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
        .active_meta(active_meta),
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

    wire [31:0]  cap_win_address;
    wire [7:0]   cap_win_burstcount;
    wire         cap_win_read_unused, cap_win_write, cap_win_waitrequest, cap_win_writeresponsevalid;
    wire [127:0] cap_win_writedata;
    wire [15:0]  cap_win_byteenable;
    wire [2:0]   cap_fault_port;
    wire         cap_fault_no_grant, cap_fault_outside, cap_window_idle;

    fes_de25_hps_window_capture #(.MAX_OUTSTANDING_WRITES(1)) cap_window (
        .reset_n(!reset_q),
        .hold(video_hold_src),
        .grant_valid(grant_q),
        .grant_base(32'd0),
        .fault_clear(reset_q),
        .fault_port(cap_fault_port),
        .fault_no_grant(cap_fault_no_grant),
        .fault_outside(cap_fault_outside),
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
        .win_burstcount(cap_win_burstcount),
        .win_read(cap_win_read_unused),
        .win_write(cap_win_write),
        .win_writedata(cap_win_writedata),
        .win_byteenable(cap_win_byteenable),
        .win_waitrequest(cap_win_waitrequest),
        .win_writeresponsevalid(cap_win_writeresponsevalid),
        .window_idle(cap_window_idle)
    );

    fes_pr_window_capture_arbiter #(.A_PRIORITY(1'b1)) win_arbiter (
        .clk(clk),
        .reset(reset_q),
        .a_win_address(mem_win_address),
        .a_win_burstcount(mem_win_burstcount),
        .a_win_read(mem_win_read),
        .a_win_write(mem_win_write),
        .a_win_writedata(mem_win_writedata),
        .a_win_byteenable(mem_win_byteenable),
        .a_win_waitrequest(mem_win_waitrequest),
        .a_win_readdata(mem_win_readdata),
        .a_win_readdatavalid(mem_win_readdatavalid),
        .a_win_writeresponsevalid(mem_win_writeresponsevalid),
        .b_win_address(cap_win_address[27:0]),
        .b_win_burstcount(cap_win_burstcount),
        .b_win_write(cap_win_write),
        .b_win_writedata(cap_win_writedata),
        .b_win_byteenable(cap_win_byteenable),
        .b_win_waitrequest(cap_win_waitrequest),
        .b_win_writeresponsevalid(cap_win_writeresponsevalid),
        .win_address(win_address),
        .win_burstcount(win_burstcount),
        .win_read(win_read),
        .win_write(win_write),
        .win_writedata(win_writedata),
        .win_byteenable(win_byteenable),
        .win_waitrequest(win_waitrequest),
        .win_readdata(win_readdata),
        .win_readdatavalid(win_readdatavalid),
        .win_writeresponsevalid(win_writeresponsevalid)
    );

    /* verilator lint_off UNUSEDSIGNAL */
    wire unused_pcxt = ^{pixel_reset_n, display_opcode, display_index, display_argument, speaker_valid,
                         cap_win_address[31:28], cap_win_read_unused, p0_drained,
                         cap_fault_port, cap_fault_no_grant, cap_fault_outside, cap_window_idle};
    /* verilator lint_on UNUSEDSIGNAL */

    always @(posedge clk) begin
        req_q             <= pr_req;
        reset_q           <= reset;
        grant_q           <= reset ? 1'b0 : win_grant_valid;
        addr_q            <= pr_address;
        gpo_q             <= reset ? 32'd0 : gpo;
        video_hold_src    <= machine_reset || reset_q;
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
                    8'd1:    pr_rsp_data <= {22'd0, window_idle, initialized, firmware_loaded, disk_loaded,
                                             machine_reset, halted, fault, video_card};
                    8'd2:    pr_rsp_data <= {26'd0, cap_window_idle, cap_fault_no_grant, cap_fault_outside, cap_fault_port};
                    default: pr_rsp_data <= PERSONA_ID ^ counter ^ (unused_pcxt ? 32'd0 : 32'd0);
                endcase
            end
            gpi          <= firmware_gpi;
            audio_sample <= (machine_reset || machine_cold || exec_reset) ? 16'd0 : core_audio;
        end
    end

    always @(posedge pixel_clk) begin
        machine_video <= 28'd0;
        video_active  <= 1'b0;
    end
endmodule
