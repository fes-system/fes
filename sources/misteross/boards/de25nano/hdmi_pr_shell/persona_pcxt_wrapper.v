// SPDX-License-Identifier: GPL-2.0-or-later
`include "fes_computer.vh"
// Real PC/XT DOS core wrapper inside the Stage B2 DE25 PR slot
// (`de25-hdmi-pr-shell-v1`, persona ID 0xc0030008). Uses the 256 MiB HPS DDR
// window (`pcxt_pr_window_memory`) for guest 1 MiB RAM/ROM + 360 KiB floppy
// storage, uploaded 72 KiB BIOS+font firmware (`fes.fabric.firmware-upload`),
// and direct 720p60 dynamic CGA/MDA/Hercules raster via `pcxt_video_dynamic`.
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
    (* preserve, dont_merge *) reg        pix_reset_n_q;

    reg        pipe1_valid;
    reg [7:0]  pipe1_addr;
    reg [31:0] counter;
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
        .ENABLE_SESSION_DISPLAY(0),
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

    wire window_idle;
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

    wire select_mono = (video_card == 2'd1 || video_card == 2'd2);
    wire raw_pixel_ce = display_pixel_ce[select_mono];
    wire raw_source_de = display_de[select_mono];
    wire raw_source_sof = display_sof[select_mono];
    wire raw_source_eol = display_eol[select_mono];
    wire [3:0] raw_rgbi = select_mono ? display_rgbi[7:4] : display_rgbi[3:0];
    wire [1:0] raw_source_mode = !select_mono ? 2'd0 : (hercules_graphics_mode ? 2'd2 : 2'd1);

    wire [31:0] video_request;
    reg  [31:0] video_request_q;
    wire [27:0] video_response;

    pcxt_video_dynamic video (
        .clk_sys(clk),
        .clk_pixel(pixel_clk),
        .reset_sys(machine_cold),
        .reset_pixel(!pix_reset_n_q),
        .hold(video_hold_src),
        .pixel_ce(raw_pixel_ce),
        .source_de(raw_source_de),
        .source_sof(raw_source_sof),
        .source_eol(raw_source_eol),
        .rgbi(raw_rgbi),
        .source_mode(raw_source_mode),
        .mono_tint(mono_tint),
        .video_request(video_request)
    );

    fes_video_part_direct video_part (
        .video_request(video_request_q),
        .video_response(video_response)
    );

    wire unused_pcxt = ^{display_opcode, display_index, display_argument, speaker_valid};

    always @(posedge clk) begin
        req_q             <= pr_req;
        reset_q           <= reset;
        grant_q           <= reset ? 1'b0 : win_grant_valid;
        addr_q            <= pr_address;
        gpo_q             <= reset ? 32'd0 : gpo;
        video_hold_src    <= machine_reset || reset_q;
        display_rsp_valid <= !reset_q && display_request;

        if (reset_q) begin
            counter      <= 32'd0;
            pipe1_valid  <= 1'b0;
            pipe1_addr   <= 8'd0;
            pr_rsp_valid <= 1'b0;
            pr_rsp_data  <= 32'd0;
            gpi          <= 32'd0;
            audio_sample <= 16'd0;
        end else begin
            pipe1_valid  <= req_q;
            pipe1_addr   <= addr_q;
            pr_rsp_valid <= pipe1_valid;
            if (req_q) counter <= counter + 32'd1;
            if (pipe1_valid) begin
                case (pipe1_addr)
                    8'd0:    pr_rsp_data <= PERSONA_ID;
                    8'd1:    pr_rsp_data <= {22'd0, window_idle, initialized, firmware_loaded, disk_loaded,
                                             machine_reset, halted, fault, video_card};
                    default: pr_rsp_data <= PERSONA_ID ^ counter ^ (unused_pcxt ? 32'd0 : 32'd0);
                endcase
            end
            gpi          <= firmware_gpi;
            audio_sample <= (machine_reset || machine_cold || exec_reset) ? 16'd0 : core_audio;
        end
    end

    always @(posedge pixel_clk) begin
        pix_reset_n_q <= pixel_reset_n;
        if (!pix_reset_n_q) begin
            video_request_q <= 32'd0;
            machine_video   <= 28'd0;
            video_active    <= 1'b0;
        end else begin
            video_request_q <= video_request;
            machine_video   <= video_response;
            video_active    <= 1'b1;
        end
    end
endmodule
