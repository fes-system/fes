// SPDX-License-Identifier: GPL-2.0-or-later
`include "fes_computer.vh"
// Real Atari 520ST core wrapper inside the Stage B2 DE25 PR slot
// (`de25-hdmi-pr-shell-v1`). Uses uploaded 192 KiB firmware (fes.fabric.firmware-upload),
// the 256 MiB HPS DDR SMMU window (fes.memory.hps-ddr) for 512 KiB ST RAM + 192 KiB ROM +
// up to 820 KiB writable .st floppy storage, and raw-frame FV56 (RGB565) capture
// arbitrated with guest memory onto `slot_win_*` for Cortex-A76 CPU-HDMI scanout.
module hdmi_pr_realcore_slot_atari_st (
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
    localparam [31:0]  PERSONA_ID       = 32'hc0030009;
    localparam [127:0] ATARI_ST_BUILD_ID = 128'h000000000000000000000000c0030009;
    localparam [31:0]  FIRMWARE_BYTES   = 32'd196608;

    (* preserve, dont_merge *) reg         req_q, reset_q, grant_q;
    (* preserve, dont_merge *) reg [7:0]   addr_q;
    (* preserve, dont_merge *) reg [31:0]  gpo_q;
    reg         pipe1_valid;
    reg [7:0]   pipe1_addr;
    reg [31:0]  counter;
    reg [63:0]  machine_clocks;
    reg         display_rsp_valid;

    wire [31:0] firmware_gpi, mailbox_gpo, mailbox_gpi;
    wire        exec_reset, firmware_ready_unused;
    wire [17:0] firmware_write_addr;
    wire [15:0] firmware_write_data;
    wire [1:0]  firmware_write_enable;
    wire        firmware_write_ready;

    wire [143:0] keyboard_rows;
    wire [15:0]  controller_buttons;
    wire         mouse_valid, mouse_ready;
    wire signed [15:0] mouse_dx, mouse_dy;
    wire [1:0]   mouse_buttons;
    wire [19:0]  media_write_addr;
    wire [15:0]  media_write_data;
    wire [1:0]   media_write_enable, unit0_state;
    wire [31:0]  unit0_size;
    wire         media_source_ready, media_frozen, floppy_write_busy, floppy_changed;
    wire         snapshot_req, snapshot_ready;
    wire [19:0]  snapshot_addr;
    wire [7:0]   snapshot_data;
    wire         display_request;
    wire [6:0]   display_opcode;
    wire [7:0]   display_index;
    wire [15:0]  display_argument;

    /* verilator lint_off PINCONNECTEMPTY */
    fes_firmware_upload_resettable #(.AW(18), .BYTES(FIRMWARE_BYTES)) firmware (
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
        .write_ready(firmware_write_ready)
    );

    fes_computer_mailbox_core_resettable #(
        .ENABLE_KEYBOARD(1),
        .ENABLE_PORTS(1),
        .ENABLE_AUDIO(1),
        .ENABLE_MOUSE(1),
        .ENABLE_ATARI_ST_FLOPPY(1),
        .ENABLE_ATARI_ST_FLOPPY_WRITE(1),
        .ENABLE_ATARI_ST_FLOPPY_GEOMETRY(1),
        .ENABLE_MEDIA_BACKPRESSURE(1),
        .MEDIA_AW(20),
        .ENABLE_SESSION_DISPLAY(1),
        .ENABLE_HPS_DDR_WINDOW(1),
        .UNIT0_MIN(`FES_COMPUTER_ATARI_ST_FLOPPY_GEOMETRY_MIN_BYTES),
        .UNIT0_MAX(`FES_COMPUTER_ATARI_ST_FLOPPY_GEOMETRY_MAX_BYTES)
    ) gp_mailbox (
        .clk(clk),
        .reset(reset_q),
        .gpo(mailbox_gpo),
        .build_id(ATARI_ST_BUILD_ID),
        .gpi(mailbox_gpi),
        .exec_reset(exec_reset),
        .keyboard_rows(keyboard_rows),
        .controller_buttons(controller_buttons),
        .mouse_valid(mouse_valid),
        .mouse_dx(mouse_dx),
        .mouse_dy(mouse_dy),
        .mouse_buttons(mouse_buttons),
        .mouse_ready(mouse_ready),
        .media_write_addr(media_write_addr),
        .media_write_data(media_write_data),
        .media_write_enable(media_write_enable),
        .media_write_unit(),
        .media_write_ready(media_source_ready),
        .media_write_busy(floppy_write_busy),
        .media_changed(floppy_changed),
        .media_reset(1'b0),
        .media_frozen(media_frozen),
        .media_read_req(snapshot_req),
        .media_read_addr(snapshot_addr),
        .media_read_ready(snapshot_ready),
        .media_read_data(snapshot_data),
        .save_ready(1'b0),
        .save_busy(1'b0),
        .save_size(15'd0),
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

    wire memory_initialized;

    (* preserve, dont_merge *) reg system_cold_reset;
    (* preserve, dont_merge *) reg video_cold_reset;
    (* preserve, dont_merge *) reg media_cold_reset;
    (* preserve, dont_merge *) reg machine_reset;
    (* preserve, dont_merge *) reg machine_reset_cpu;
    (* preserve, dont_merge *) reg machine_reset_io;
    (* preserve, dont_merge *) reg machine_reset_input;
    (* preserve, dont_merge *) reg machine_reset_sound;
    (* preserve, dont_merge *) reg machine_reset_raster;
    (* preserve, dont_merge *) reg video_hold;

    wire machine_reset_next = exec_reset || reset_q || !memory_initialized;
    always @(posedge clk) begin
        system_cold_reset    <= reset_q;
        video_cold_reset     <= reset_q;
        media_cold_reset     <= reset_q;
        machine_reset        <= machine_reset_next;
        machine_reset_cpu    <= machine_reset_next;
        machine_reset_io     <= machine_reset_next;
        machine_reset_input  <= machine_reset_next;
        machine_reset_sound  <= machine_reset_next;
        machine_reset_raster <= machine_reset_next;
        video_hold           <= machine_reset;
    end

    wire rom_req, rom_ready, ram_req, ram_ready, ram_write;
    wire [17:1] rom_addr;
    wire [18:1] ram_addr;
    wire [15:0] rom_rdata, ram_rdata, ram_wdata;
    wire [1:0]  ram_byte_enable;
    wire        io_reset    = machine_reset_io    || system.machine.cpu.cpu.oReset;
    wire        input_reset = machine_reset_input || system.machine.cpu.cpu.oResetInput;
    wire        sound_reset = machine_reset_sound || system.machine.cpu.cpu.oResetSound;
    wire        raster_reset = machine_reset_raster || system.machine.cpu.cpu.oResetRaster;

    wire        audio_valid, media_req, media_valid;
    wire signed [15:0] core_audio;
    wire [19:0] media_addr;
    wire [7:0]  media_data;
    wire        dma_req, dma_ready, dma_write;
    wire [15:0] dma_rdata;
    wire        floppy_write_req, floppy_write_ready;
    wire [19:1] floppy_write_addr;
    wire [15:0] floppy_write_data;
    wire [23:0] dma_addr;
    wire [15:0] dma_wdata;
    wire [1:0]  dma_byte_enable;
    wire [23:0] screen_base;
    wire [1:0]  resolution;
    wire [143:0] palette;
    wire [7:0]  sync_mode;
    wire        vblank, native_display;
    wire [8:0]  native_line, native_cycle;
    wire        native_pixel_ce, native_short_line, native_blank;
    wire [8:0]  native_word_loss;
    wire [23:0] st_debug_addr;
    wire        st_debug_bus_error, st_debug_overlay, st_debug_halted;
    wire        exp_phi2;

    wire        cpu_req, cpu_rom, cpu_write, cpu_ready;
    wire [18:1] cpu_addr;
    wire [15:0] cpu_wdata, cpu_rdata;
    wire [1:0]  cpu_byte_enable;

    fes_st_rom_sdram rom (
        .rom_req(rom_req),
        .rom_addr(rom_addr),
        .rom_rdata(rom_rdata),
        .rom_ready(rom_ready),
        .ram_req(ram_req),
        .ram_write(ram_write),
        .ram_addr(ram_addr),
        .ram_wdata(ram_wdata),
        .ram_byte_enable(ram_byte_enable),
        .ram_rdata(ram_rdata),
        .ram_ready(ram_ready),
        .firmware_write_addr(firmware_write_addr),
        .firmware_write_data(firmware_write_data),
        .firmware_write_enable(firmware_write_enable),
        .firmware_write_ready(firmware_write_ready),
        .cpu_req(cpu_req),
        .cpu_rom(cpu_rom),
        .cpu_write(cpu_write),
        .cpu_addr(cpu_addr),
        .cpu_wdata(cpu_wdata),
        .cpu_byte_enable(cpu_byte_enable),
        .cpu_ready(cpu_ready),
        .cpu_rdata(cpu_rdata)
    );

    st_system #(
        .SYSTEM_CLOCK_HZ(100_000_000),
        .ENABLE_FLOPPY_WRITE(1),
        .EARLY_RAM_WRITE_COMPLETION(1)
    ) system (
        .clk_sys(clk),
        .reset(machine_reset),
        .cold_reset(system_cold_reset),
        .rom_req(rom_req),
        .rom_addr(rom_addr),
        .rom_rdata(rom_rdata),
        .rom_ready(rom_ready),
        .ram_req(ram_req),
        .ram_addr(ram_addr),
        .ram_wdata(ram_wdata),
        .ram_byte_enable(ram_byte_enable),
        .ram_write(ram_write),
        .ram_rdata(ram_rdata),
        .ram_ready(ram_ready),
        .exp_req(),
        .exp_addr(),
        .exp_wdata(),
        .exp_byte_enable(),
        .exp_write(),
        .exp_fc(),
        .cpu_reset(machine_reset_cpu),
        .io_reset(io_reset),
        .input_reset(input_reset),
        .sound_reset(sound_reset),
        .video_reset(raster_reset),
        .exp_reset(),
        .exp_phi1(),
        .exp_phi2(exp_phi2),
        .exp_present(1'b0),
        .exp_ack(1'b0),
        .exp_berr(1'b0),
        .exp_rdata(16'd0),
        .exp_irq(3'd0),
        .irq_ack(),
        .irq_level(),
        .keyboard(keyboard_rows),
        .controller_buttons(controller_buttons),
        .monochrome(1'b0),
        .mouse_valid(mouse_valid),
        .mouse_dx(mouse_dx),
        .mouse_dy(mouse_dy),
        .mouse_buttons(mouse_buttons),
        .mouse_ready(mouse_ready),
        .audio_pcm(core_audio),
        .audio_valid(audio_valid),
        .media_ready(!reset_q && unit0_state == 2'(`FES_COMPUTER_MEDIA_STATE_READY)),
        .media_size(unit0_size),
        .media_req(media_req),
        .media_addr(media_addr),
        .media_data(media_data),
        .media_valid(media_valid),
        .media_frozen(media_frozen),
        .media_write_req(floppy_write_req),
        .media_write_addr(floppy_write_addr),
        .media_write_data(floppy_write_data),
        .media_write_ready(floppy_write_ready),
        .media_write_busy(floppy_write_busy),
        .media_changed(floppy_changed),
        .dma_req(dma_req),
        .dma_write(dma_write),
        .dma_rdata(dma_rdata),
        .dma_addr(dma_addr),
        .dma_wdata(dma_wdata),
        .dma_byte_enable(dma_byte_enable),
        .dma_ready(dma_ready),
        .screen_base(screen_base),
        .resolution(resolution),
        .palette(palette),
        .sync_mode(sync_mode),
        .debug_addr(st_debug_addr),
        .debug_bus_error(st_debug_bus_error),
        .debug_overlay(st_debug_overlay),
        .debug_halted(st_debug_halted),
        .vblank(vblank),
        .hblank(),
        .native_display(native_display),
        .native_short_line(native_short_line),
        .native_blank(native_blank),
        .native_word_loss(native_word_loss),
        .native_line(native_line),
        .native_cycle(native_cycle),
        .native_pixel_ce(native_pixel_ce)
    );

    wire        media_write_req, media_memory_ready;
    wire [19:1] media_memory_addr;
    wire [15:0] media_memory_wdata;
    wire [1:0]  media_memory_enable;
    st_media_writer writer (
        .clk(clk),
        .cold_reset(media_cold_reset),
        .source_addr(media_write_addr),
        .source_data(media_write_data),
        .source_enable(media_write_enable),
        .source_ready(media_source_ready),
        .memory_req(media_write_req),
        .memory_addr(media_memory_addr),
        .memory_wdata(media_memory_wdata),
        .memory_byte_enable(media_memory_enable),
        .memory_ready(media_memory_ready)
    );

    wire        shared_write_req, shared_write_ready, shared_read_req, shared_read_ready;
    wire [19:1] shared_write_addr;
    wire [19:0] shared_read_addr;
    wire [15:0] shared_write_data;
    wire [1:0]  shared_write_enable, write_ready, read_ready;
    wire [7:0]  shared_read_data;

    st_media_port #(.ADDR_BITS(19)) media_writes (
        .clk(clk),
        .cold_reset(media_cold_reset),
        .source_req({floppy_write_req, media_write_req}),
        .source_addr0(media_memory_addr),
        .source_addr1(floppy_write_addr),
        .source_data0(media_memory_wdata),
        .source_data1(floppy_write_data),
        .source_enable0(media_memory_enable),
        .source_enable1(2'b11),
        .source_ready(write_ready),
        .memory_req(shared_write_req),
        .memory_addr(shared_write_addr),
        .memory_data(shared_write_data),
        .memory_enable(shared_write_enable),
        .memory_ready(shared_write_ready)
    );
    assign media_memory_ready = write_ready[0];
    assign floppy_write_ready = write_ready[1];

    st_media_port #(.ADDR_BITS(20)) media_reads (
        .clk(clk),
        .cold_reset(media_cold_reset),
        .source_req({snapshot_req, media_req}),
        .source_addr0(media_addr),
        .source_addr1(snapshot_addr),
        .source_data0(16'd0),
        .source_data1(16'd0),
        .source_enable0(2'd0),
        .source_enable1(2'd0),
        .source_ready(read_ready),
        .memory_req(shared_read_req),
        .memory_addr(shared_read_addr),
        .memory_data(),
        .memory_enable(),
        .memory_ready(shared_read_ready)
    );
    assign media_valid   = read_ready[0];
    assign snapshot_ready = read_ready[1];
    assign media_data    = shared_read_data;
    assign snapshot_data = shared_read_data;

    wire        video_req, video_ready;
    wire [18:1] video_addr;
    wire [15:0] video_rdata;

    wire [27:0]  mem_win_address;
    wire [7:0]   mem_win_burstcount;
    wire         mem_win_read, mem_win_write;
    wire [127:0] mem_win_writedata, mem_win_readdata;
    wire [15:0]  mem_win_byteenable;
    wire         mem_win_waitrequest, mem_win_readdatavalid, mem_win_writeresponsevalid;

    atari_st_pr_window_memory memory (
        .clk(clk),
        .reset(reset_q),
        .win_grant_valid(grant_q),
        .initialized(memory_initialized),
        .cpu_req(cpu_req),
        .cpu_rom(cpu_rom),
        .cpu_addr(cpu_addr),
        .cpu_write(cpu_write),
        .cpu_wdata(cpu_wdata),
        .cpu_byte_enable(cpu_byte_enable),
        .cpu_ready(cpu_ready),
        .cpu_rdata(cpu_rdata),
        .video_req(video_req),
        .video_addr(video_addr),
        .video_ready(video_ready),
        .video_rdata(video_rdata),
        .dma_req(dma_req),
        .dma_addr(dma_addr),
        .dma_write(dma_write),
        .dma_wdata(dma_wdata),
        .dma_byte_enable(dma_byte_enable),
        .dma_ready(dma_ready),
        .dma_rdata(dma_rdata),
        .media_write_req(shared_write_req),
        .media_write_addr(shared_write_addr),
        .media_write_wdata(shared_write_data),
        .media_write_byte_enable(shared_write_enable),
        .media_write_ready(shared_write_ready),
        .media_read_req(shared_read_req),
        .media_read_addr(shared_read_addr),
        .media_read_ready(shared_read_ready),
        .media_read_rdata(shared_read_data),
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

    wire         low_video_req, low_stream_we, low_stream_pal, low_frame_done;
    wire [18:1]  low_video_addr;
    wire [8:0]   low_stream_x, low_stream_y, low_stream_rgb;
    wire         mh_video_req, med_high_active, mh_line_we, mh_frame_done;
    wire [18:1]  mh_video_addr;
    wire [9:0]   mh_line_y, mh_frame_width, mh_frame_height;
    wire [6:0]   mh_line_beat, mh_frame_beats;
    wire [127:0] mh_line_data;
    wire [1:0]   mh_frame_meta;

    assign video_req  = med_high_active ? mh_video_req  : low_video_req;
    assign video_addr = med_high_active ? mh_video_addr : low_video_addr;

    /* verilator lint_off PINCONNECTEMPTY */
    st_native_low_video low_video (
        .ram_write_committed(1'b0),
        .ram_write_addr(18'd0),
        .ram_write_data(16'd0),
        .ram_write_lanes(2'd0),
        .clk_sys(clk),
        .reset_sys(video_cold_reset),
        .native_vblank(vblank),
        .native_display(native_display),
        .native_short_line(native_short_line),
        .native_blank(native_blank),
        .native_word_loss(native_word_loss),
        .native_line(native_line),
        .native_cycle(native_cycle),
        .native_pixel_ce(native_pixel_ce),
        .native_lookup_ce(exp_phi2),
        .sync_mode(sync_mode),
        .hold(video_hold),
        .screen_base(screen_base),
        .resolution(resolution),
        .palette(palette),
        .memory_req(low_video_req),
        .memory_addr(low_video_addr),
        .memory_ready(med_high_active ? 1'b0 : video_ready),
        .memory_data(video_rdata),
        .stream_we(low_stream_we),
        .stream_x(low_stream_x),
        .stream_y(low_stream_y),
        .stream_rgb(low_stream_rgb),
        .stream_pal(low_stream_pal),
        .stream_frame_done(low_frame_done),
        .debug_frames(),
        .debug_skipped(),
        .debug_underruns()
    );

    fes_st_med_high_capture med_high_video (
        .clk(clk),
        .reset(video_cold_reset),
        .hold(video_hold),
        .native_vblank(vblank),
        .resolution(resolution),
        .screen_base(screen_base),
        .palette(palette),
        .memory_req(mh_video_req),
        .memory_addr(mh_video_addr),
        .memory_ready(med_high_active ? video_ready : 1'b0),
        .memory_data(video_rdata),
        .active(med_high_active),
        .line_we(mh_line_we),
        .line_y(mh_line_y),
        .line_beat(mh_line_beat),
        .line_data(mh_line_data),
        .frame_done(mh_frame_done),
        .frame_width(mh_frame_width),
        .frame_height(mh_frame_height),
        .frame_beats(mh_frame_beats),
        .frame_meta(mh_frame_meta)
    );

    function automatic [15:0] st_rgb9_to_565(input [8:0] c);
        begin
            st_rgb9_to_565 = {c[8:6], c[8:7], c[5:3], c[5:3], c[2:0], c[2:1]};
        end
    endfunction

    reg [15:0]  low_pix [0:6];
    reg         low_line_we;
    reg [9:0]   low_line_y;
    reg [6:0]   low_line_beat;
    reg [127:0] low_line_data;
    reg         low_frame_done_q;
    reg         low_pal_latched;

    reg         cap_line_we;
    reg [9:0]   cap_line_y;
    reg [6:0]   cap_line_beat;
    reg [127:0] cap_line_data;
    reg         cap_frame_done;
    reg [9:0]   cap_frame_width;
    reg [9:0]   cap_frame_height;
    reg [6:0]   cap_frame_beats;
    reg [1:0]   cap_frame_meta;

    always @(posedge clk) begin
        if (reset_q) begin
            low_line_we      <= 1'b0;
            low_line_y       <= 10'd0;
            low_line_beat    <= 7'd0;
            low_line_data    <= 128'd0;
            low_frame_done_q <= 1'b0;
            low_pal_latched  <= 1'b1;
            cap_line_we      <= 1'b0;
            cap_line_y       <= 10'd0;
            cap_line_beat    <= 7'd0;
            cap_line_data    <= 128'd0;
            cap_frame_done   <= 1'b0;
            cap_frame_width  <= 10'd416;
            cap_frame_height <= 10'd276;
            cap_frame_beats  <= 7'd52;
            cap_frame_meta   <= 2'd0;
        end else begin
            low_line_we      <= 1'b0;
            low_frame_done_q <= low_frame_done;
            if (video_cold_reset || video_hold) begin
                low_pal_latched <= 1'b1;
            end else if (low_stream_we) begin
                if (low_stream_y == 9'd0 && low_stream_x == 9'd0)
                    low_pal_latched <= low_stream_pal;
                if (low_stream_x[2:0] == 3'd7) begin
                    low_line_we   <= 1'b1;
                    low_line_y    <= {1'b0, low_stream_y};
                    low_line_beat <= {1'b0, low_stream_x[8:3]};
                    low_line_data <= {
                        st_rgb9_to_565(low_stream_rgb),
                        low_pix[6], low_pix[5], low_pix[4],
                        low_pix[3], low_pix[2], low_pix[1], low_pix[0]
                    };
                end else begin
                    low_pix[low_stream_x[2:0]] <= st_rgb9_to_565(low_stream_rgb);
                end
            end

            cap_frame_done <= mh_frame_done || low_frame_done_q;
            if (med_high_active || mh_frame_done) begin
                cap_line_we      <= mh_line_we;
                cap_line_y       <= mh_line_y;
                cap_line_beat    <= mh_line_beat;
                cap_line_data    <= mh_line_data;
                cap_frame_width  <= mh_frame_width;
                cap_frame_height <= mh_frame_height;
                cap_frame_beats  <= mh_frame_beats;
                cap_frame_meta   <= mh_frame_meta;
            end else begin
                cap_line_we      <= low_line_we;
                cap_line_y       <= low_line_y;
                cap_line_beat    <= low_line_beat;
                cap_line_data    <= low_line_data;
                cap_frame_width  <= 10'd416;
                cap_frame_height <= low_pal_latched ? 10'd276 : 10'd255;
                cap_frame_beats  <= 7'd52;
                cap_frame_meta   <= 2'd0;
            end
        end
    end

    wire         p0_reset, p0_drained;
    wire [27:0]  p0_address;
    wire [7:0]   p0_burstcount;
    wire         p0_write, p0_waitrequest;
    wire [127:0] p0_writedata;
    wire [15:0]  p0_byteenable;

    fes_de25_raw_capture_dyn #(
        .CAPTURE_BASE(28'h000A0000),
        .SLOT_WORDS(28'h00020000),
        .STRIDE_WORDS(16'd100),
        .PALETTE_WORDS(7'd0),
        .LINE_BEAT_BITS(7),
        .META_BITS(2),
        .FORMAT_MAGIC(32'h36355646)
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
        .pal_beat(),
        .pal_data(128'd0),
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

    wire [31:0]  cap_win_address;
    wire [7:0]   cap_win_burstcount;
    wire         cap_win_read_unused, cap_win_write, cap_win_waitrequest, cap_win_writeresponsevalid;
    wire [127:0] cap_win_writedata;
    wire [15:0]  cap_win_byteenable;
    wire [2:0]   cap_fault_port;
    wire         cap_fault_no_grant, cap_fault_outside, cap_window_idle;

    fes_de25_hps_window_capture #(.MAX_OUTSTANDING_WRITES(2)) cap_window (
        .reset_n(!reset_q),
        .hold(video_hold || reset_q),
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
        .a_hold_b(cpu_req),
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
    wire unused_st = ^{pixel_reset_n, firmware_ready_unused, display_opcode, display_index,
                       display_argument, unit0_size, audio_valid,
                       cap_win_address[31:28], cap_win_read_unused, p0_drained};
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
                    8'd1:    pr_rsp_data <= {8'd0, st_debug_addr};
                    8'd2:    pr_rsp_data <= {29'd0, st_debug_halted, st_debug_overlay, st_debug_bus_error};
                    8'd3:    pr_rsp_data <= {26'd0, cap_window_idle, cap_fault_no_grant, cap_fault_outside, cap_fault_port};
                    default: pr_rsp_data <= PERSONA_ID ^ counter ^ (unused_st ? 32'd0 : 32'd0);
                endcase
            end
            gpi          <= firmware_gpi;
            audio_sample <= core_audio;
        end
    end

    always @(posedge pixel_clk) begin
        machine_video <= 28'd0;
        video_active  <= 1'b0;
    end
endmodule
