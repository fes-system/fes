// SPDX-License-Identifier: GPL-2.0-or-later
`include "fes_computer.vh"
`include "fes_video_part.vh"
// Real Atari 520ST core wrapper inside the Stage B2 DE25 PR slot
// (`de25-hdmi-pr-shell-v1`). Uses uploaded 192 KiB firmware (fes.fabric.firmware-upload),
// the 256 MiB HPS DDR SMMU window (fes.memory.hps-ddr) for 512 KiB ST RAM + 192 KiB ROM +
// up to 820 KiB writable .st floppy storage, and st_video_adapter #(.NATIVE_LOW_CAPTURE(0))
// direct 720p60 scanout supporting Low/Medium/High ST video modes.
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
    wire [127:0] mem_win_writedata;
    wire [15:0]  mem_win_byteenable;

    // fes_de25_pr_core_bridge already registers all slot_win_* signals on the
    // static side; connect win_* directly so waitrequest never lags a cycle.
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
        .win_waitrequest(win_waitrequest),
        .win_readdata(win_readdata),
        .win_readdatavalid(win_readdatavalid),
        .win_writeresponsevalid(win_writeresponsevalid)
    );

    assign win_address    = mem_win_address;
    assign win_burstcount = mem_win_burstcount;
    assign win_read       = mem_win_read;
    assign win_write      = mem_win_write;
    assign win_writedata  = mem_win_writedata;
    assign win_byteenable = mem_win_byteenable;

    (* preserve, dont_merge *) reg pix_reset_n_q;
    wire [`FES_VIDEO_PART_REQUEST_BITS-1:0]  video_request;
    wire [`FES_VIDEO_PART_RESPONSE_BITS-1:0] video_response;
    wire [31:0] video_debug_underruns, video_debug_frame;

    st_video_adapter #(.NATIVE_LOW_CAPTURE(1'b0)) video_adapter (
        .clk_sys(clk),
        .clk_pixel(pixel_clk),
        .reset_sys(video_cold_reset),
        .reset_pixel(!pix_reset_n_q),
        .hold(video_hold),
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
        .screen_base(screen_base),
        .resolution(resolution),
        .palette(palette),
        .video_req(video_req),
        .video_addr(video_addr),
        .video_ready(video_ready),
        .video_rdata(video_rdata),
        .ram_write_committed(1'b0),
        .ram_write_addr(18'd0),
        .ram_write_data(16'd0),
        .ram_write_lanes(2'd0),
        .video_request(video_request),
        .debug_underruns(video_debug_underruns),
        .debug_frame(video_debug_frame)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    fes_video_part_direct video_part (
        .video_request(video_request),
        .video_response(video_response)
    );

    wire unused_st = ^{firmware_ready_unused, display_opcode, display_index, display_argument,
                       unit0_size, audio_valid};

    always @(posedge clk) begin
        req_q             <= pr_req;
        reset_q           <= reset;
        grant_q           <= win_grant_valid;
        addr_q            <= pr_address;
        gpo_q             <= reset ? 32'd0 : gpo;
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
                if (pipe1_addr == 8'd0) begin
                    pr_rsp_data <= PERSONA_ID;
                end else if (pipe1_addr == 8'd1) begin
                    pr_rsp_data <= {8'd0, st_debug_addr};
                end else if (pipe1_addr == 8'd2) begin
                    pr_rsp_data <= {29'd0, st_debug_halted, st_debug_overlay, st_debug_bus_error};
                end else if (pipe1_addr == 8'd3) begin
                    pr_rsp_data <= video_debug_frame;
                end else if (pipe1_addr == 8'd4) begin
                    pr_rsp_data <= video_debug_underruns;
                end else begin
                    pr_rsp_data <= PERSONA_ID ^ counter ^ (unused_st ? 32'd0 : 32'd0);
                end
            end
            gpi          <= firmware_gpi;
            audio_sample <= core_audio;
        end
    end

    always @(posedge pixel_clk) begin
        pix_reset_n_q <= pixel_reset_n;
        if (!pix_reset_n_q) begin
            machine_video <= 28'd0;
            video_active  <= 1'b0;
        end else begin
            machine_video <= video_response;
            video_active  <= 1'b1;
        end
    end
endmodule
