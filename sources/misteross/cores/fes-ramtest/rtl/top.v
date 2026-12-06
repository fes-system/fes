// SPDX-License-Identifier: GPL-2.0-or-later
`include "fes_application.vh"

// RAM tester utility. The host speaks fes.application 1.0 with the gamepad and
// fes.memory.hps-ddr interfaces. The picture is fixed 720p. Memory traffic is
// local to the core; the ABI has no memory opcode.
module top #(
    // The Quartus comparison stamps the same id the package manifest carries,
    // so the kit identity probe accepts the bitstream. The OSS seal overrides
    // this default from the build record.
    parameter [127:0] BUILD_ID = `ifdef QUARTUS `RAMTEST_BUILD_ID `else 128'h00000000000000000000000000000000 `endif,
    // Simulation uses a short span of the same patterns. The sealed core
    // keeps the full SDRAM addon and the whole HPS DDR window.
    // Simulation walks past 64K halfwords so the address pattern's high half
    // is nonzero. 2176 only crossed a row, and the high XOR stayed zero.
    parameter [31:0] SDRAM_WORDS = `ifdef SIM 32'd65552 `else 32'h04000000 `endif,
    // Bytes each DDR port scans. Port 0 takes the first half of the window,
    // ports 1 and 2 a quarter each, so the three cover all of it.
    parameter [31:0] DDR_WIDE_BYTES = `ifdef SIM 32'd4096 `else `FES_APPLICATION_HPS_DDR_WINDOW_BYTES / 2 `endif,
    parameter [31:0] DDR_NARROW_BYTES = `ifdef SIM 32'd4096 `else `FES_APPLICATION_HPS_DDR_WINDOW_BYTES / 4 `endif,
    // Line reads per latency window.
    parameter [15:0] LAT_SAMPLES = `ifdef SIM 16'd256 `else 16'd32768 `endif
) (
    input  wire        FPGA_CLK1_50,
    output wire        HDMI_TX_CLK,
    output wire        HDMI_TX_DE,
    output wire [23:0] HDMI_TX_D,
    output wire        HDMI_TX_HS,
    output wire        HDMI_TX_VS,
    inout  wire        HDMI_I2C_SCL,
    inout  wire        HDMI_I2C_SDA,
    output wire        SDRAM_CLK,
    output wire        SDRAM_CKE,
    output wire        SDRAM_nCS,
    output wire        SDRAM_nRAS,
    output wire        SDRAM_nCAS,
    output wire        SDRAM_nWE,
    output wire        SDRAM_DQML,
    output wire        SDRAM_DQMH,
    output wire [1:0]  SDRAM_BA,
    output wire [12:0] SDRAM_A,
    inout  wire [15:0] SDRAM_DQ
);
    wire hdmi_scl_low;
    wire hdmi_sda_low;

    // Quartus drives the open-drain I2C pins from the hard block. The OSS
    // lane keeps explicit pads and the fixed Cyclone V I2C site.
`ifdef QUARTUS
    cyclonev_hps_interface_peripheral_i2c hdmi_i2c (
        .out_clk(hdmi_scl_low),
        .scl(HDMI_I2C_SCL),
        .out_data(hdmi_sda_low),
        .sda(HDMI_I2C_SDA)
    );
    assign HDMI_I2C_SCL = hdmi_scl_low ? 1'b0 : 1'bz;
    assign HDMI_I2C_SDA = hdmi_sda_low ? 1'b0 : 1'bz;
`else
    wire hdmi_scl_in;
    wire hdmi_sda_in;
    MISTRAL_IO hdmi_scl_pad (
        .I(1'b0), .OE(hdmi_scl_low), .O(hdmi_scl_in), .PAD(HDMI_I2C_SCL)
    );
    MISTRAL_IO hdmi_sda_pad (
        .I(1'b0), .OE(hdmi_sda_low), .O(hdmi_sda_in), .PAD(HDMI_I2C_SDA)
    );
    (* BEL = "cyclonev_hps_interface_peripheral_i2c.52.60.0" *)
    cyclonev_hps_interface_peripheral_i2c hdmi_i2c (
        .scl(hdmi_scl_in), .sda(hdmi_sda_in),
        .out_clk(hdmi_scl_low), .out_data(hdmi_sda_low)
    );
`endif

    wire [31:0] fpga_to_hps;
    wire [31:0] hps_to_fpga;
    wire mailbox_reset;
    wire pixel_clk;
    wire [7:0] app_buttons;
    wire [7:0] play_red, play_green, play_blue;
    wire [7:0] video_red, video_green, video_blue;
    wire [9:0] playfield_x, playfield_y;
    wire playfield_active;

    cyclonev_hps_interface_mpu_general_purpose hps_gp (
        .gp_in(fpga_to_hps),
        .gp_out(hps_to_fpga)
    );

    fes_application_gp #(.ENABLE_GAMEPAD(1), .ENABLE_HPS_DDR(1)) endpoint (
        .clk(pixel_clk),
        .gpo(hps_to_fpga),
        .build_id(BUILD_ID),
        .menu_request(), .menu_opcode(), .menu_index(), .menu_argument(),
        .menu_response_valid(1'b0), .menu_response_error(1'b0),
        .menu_response_data(16'd0), .menu_quiesced(1'b1),
        .gpi(fpga_to_hps),
        .exec_reset(mailbox_reset),
        .buttons(app_buttons), .controller_buttons(), .controller_keypad(),
        .media_ready(), .media_size(),
        .media_byte0(), .media_byte1(), .media_byte2(),
        .media_write_addr(), .media_write_data(), .media_write_enable()
    );

    pixel_pll video_clock (
        .refclk(FPGA_CLK1_50),
        .rst(1'b0),
        .outclk_0(pixel_clk)
    );

    wire sdram_start, sdram_write, sdram_done;
    wire [25:0] sdram_addr;
    wire [15:0] sdram_wdata, sdram_rdata;
    wire sdram_pass /* verilator public_flat_rd */;
    wire sdram_fail /* verilator public_flat_rd */;
    wire sdram_stopped /* verilator public_flat_rd */;
    wire [31:0] sdram_errors /* verilator public_flat_rd */;
    wire [2:0] sdram_phase;
    wire sdram_reading;
    wire [31:0] sdram_shown;
    wire [31:0] sdram_fault;
    wire [31:0] sdram_last;
    wire [15:0] sdram_was;
    wire [15:0] sdram_expect, sdram_got;
    wire scan_start, scan_write, scan_pass, scan_fail, scan_stopped;
    // Latency monitor handshakes, per target: P0, P1, P2, SDRAM.
    wire [3:0] lat_start, lat_ready, lat_sample;
    wire [2:0] ddr_lat_drained;
    wire [55:0] lat_first, lat_last;
    wire [25:0] scan_addr;
    wire [15:0] scan_wdata;
    wire [31:0] scan_errors;
    wire byte_start, byte_write;
    wire [25:0] byte_addr;
    wire [15:0] byte_wdata;
    wire [1:0] byte_enable;
    wire byte_pass /* verilator public_flat_rd */;
    wire byte_fail /* verilator public_flat_rd */;
    wire byte_stopped, byte_timeout;
    wire [7:0] byte_completed;
    wire [15:0] byte_checks;
    wire [25:0] byte_fault_addr;
    wire [2:0] byte_fault_step;
    wire [1:0] byte_fault_be;
    wire [15:0] byte_fault_payload, byte_fault_expect, byte_fault_got;
    wire [106:0] byte_status /* verilator public_flat_rd */ = {
        byte_pass, byte_fail, byte_stopped, byte_timeout, byte_completed, byte_checks,
        byte_fault_addr, byte_fault_step, byte_fault_be,
        byte_fault_payload, byte_fault_expect, byte_fault_got
    };
    assign sdram_start = byte_pass ? scan_start : byte_start;
    assign sdram_write = byte_pass ? scan_write : byte_write;
    assign sdram_addr = byte_pass ? scan_addr : byte_addr;
    assign sdram_wdata = byte_pass ? scan_wdata : byte_wdata;
    assign sdram_pass = byte_pass && scan_pass;
    assign sdram_fail = byte_fail || scan_fail;
    assign sdram_stopped = byte_stopped || scan_stopped;
    assign sdram_errors = byte_fail ? 32'd1 : scan_errors;
    reg [1:0] stop_sync = 2'b00;
    reg [1:0] mem_reset_sync = 2'b00;

    // One SDRAM rate per build. The controller's timing is fixed at
    // elaboration, so a rate is a build input, not a run-time switch. The
    // production package is 100 MHz; other rates are sweep diagnostics.
    // Rates are named in whole MHz; CLK_PS is the period rounded down.
    localparam integer RAM_RATE_MHZ = `RAM_MHZ;
    localparam integer RAM_CLK_PS =
        RAM_RATE_MHZ == 50 ? 20000 : RAM_RATE_MHZ == 100 ? 10000 :
        RAM_RATE_MHZ == 120 ? 8333 : RAM_RATE_MHZ == 133 ? 7500 :
        RAM_RATE_MHZ == 143 ? 7000 : RAM_RATE_MHZ == 167 ? 6000 : 0;
    // CAS latency 2 needs a 10 ns period on every reviewed addon part.
    localparam integer RAM_CAS = RAM_CLK_PS >= 10000 ? 2 : 3;
    // 166.7 MHz is inside Etron EM63B165TS-6 only (parts.toml); the other
    // rates use the de10-addon composite, the fes_sdram_de10 defaults.
    localparam [0:0] RAM_ETRON_6 = RAM_RATE_MHZ == 167;
    // Read capture: when the pad samples a word, after the chip edge that
    // launches it (fes_sdram_de10). Timing analysis of the pins with every
    // SDRAM register in its pad (docs/validation/2026-11-30-fes-sdram-pad-
    // capture) puts a zero-flight sample inside the datasheet window at all
    // four corners from 6.740 ns + tAC to the period + 1.518 ns + tOH. Each
    // rate samples at that window's centre plus 0.8 ns, the centre of the
    // declared 0.2-1.4 ns board round trip, snapped to the nearest phase the
    // PLL can make: an eighth of a VCO period, with the VCO at 300 MHz for 50
    // and 100 MHz (0.417 ns) and at three times the rate above that. Quartus
    // refuses a phase off that grid. Only 50 and 100 MHz have a window: 120
    // to 167 MHz are diagnostics that miss it at the corners.
    // tests/test_fes_sdram_de10.py recomputes the table.
    localparam integer RAM_READ_SAMPLE_PS =
        RAM_RATE_MHZ == 50 ? 19167 : RAM_RATE_MHZ == 100 ? 14167 :
        RAM_RATE_MHZ == 120 ? 13194 : RAM_RATE_MHZ == 133 ? 12812 :
        RAM_RATE_MHZ == 143 ? 12542 : RAM_RATE_MHZ == 167 ? 12000 : 0;
    localparam integer RAM_CAPTURE_PS =
        (((2 * RAM_CAS + 1) * RAM_CLK_PS) / 2 + RAM_READ_SAMPLE_PS) % RAM_CLK_PS;
    wire mem_clk, cap_clk, ram_locked;
    ram_pll #(.MHZ(RAM_RATE_MHZ), .CAPTURE_PS(RAM_CAPTURE_PS)) ram_clock (
        .refclk(FPGA_CLK1_50), .rst(1'b0),
        .outclk_mem(mem_clk), .outclk_cap(cap_clk), .locked(ram_locked)
    );
    wire rate_reset = ~ram_locked;
    wire stop_level = |app_buttons;
    // The rate as three characters for the display, fixed at elaboration.
    localparam integer RAM_MHZ_HUNDREDS = RAM_RATE_MHZ / 100;
    localparam integer RAM_MHZ_TENS = (RAM_RATE_MHZ / 10) % 10;
    localparam integer RAM_MHZ_ONES = RAM_RATE_MHZ % 10;
    localparam [7:0] RAM_MHZ_CHAR2 = RAM_MHZ_HUNDREDS == 0 ? 8'h20 : 8'h30 + RAM_MHZ_HUNDREDS[7:0];
    localparam [7:0] RAM_MHZ_CHAR1 = 8'h30 + RAM_MHZ_TENS[7:0];
    localparam [7:0] RAM_MHZ_CHAR0 = 8'h30 + RAM_MHZ_ONES[7:0];
    localparam [23:0] RAM_MHZ_TEXT = {RAM_MHZ_CHAR2, RAM_MHZ_CHAR1, RAM_MHZ_CHAR0};
    wire [23:0] sdram_mhz = RAM_MHZ_TEXT;

    // The pattern counts stay on screen once the scan has finished.
    // The copy waits one cycle so a mismatch on the final word is included.
    wire [191:0] sdram_patterns;
    wire [191:0] pattern_table;
    wire pattern_table_ok;
    always @(posedge mem_clk) begin
        stop_sync <= {stop_sync[0], stop_level};
        mem_reset_sync <= {mem_reset_sync[0], mailbox_reset | rate_reset};
    end
    // Follow the pattern scan. The combined status also rises when the
    // byte-lane preflight fails, before any pattern count exists.
    pattern_latch sdram_pattern_latch (
        .clk(mem_clk), .reset(mem_reset_sync[1]),
        .pass(scan_pass), .fail(scan_fail), .counts(sdram_patterns),
        .latched(pattern_table), .ok(pattern_table_ok)
    );

    // Release the full-span scan only after the byte preflight passes.
    // Register this phase boundary locally so preflight/reset fanout does
    // not sit on the scan state and latency-control paths.
    reg scan_reset = 1'b1;
    always @(posedge mem_clk)
        scan_reset <= mem_reset_sync[1] || !byte_pass;

    // The preflight issues nothing until the controller has finished the
    // chip's power-up sequence (200 us); its acknowledgement timeout starts
    // with each request.
    wire sdram_ready;
    sdram_byte_lane byte_test (
        .clk(mem_clk), .reset(mem_reset_sync[1]), .stop(stop_sync[1]), .ready(sdram_ready),
        .start(byte_start), .write(byte_write), .addr(byte_addr), .wdata(byte_wdata),
        .byte_enable(byte_enable), .done(sdram_done && !byte_pass), .rdata(sdram_rdata),
        .pass(byte_pass), .fail(byte_fail), .stopped(byte_stopped), .timed_out(byte_timeout),
        .completed(byte_completed), .checks(byte_checks), .fault_addr(byte_fault_addr),
        .fault_step(byte_fault_step), .fault_be(byte_fault_be), .fault_payload(byte_fault_payload),
        .fault_expect(byte_fault_expect), .fault_got(byte_fault_got)
    );

    mem_channel #(.ADDR_W(26), .WORDS(SDRAM_WORDS), .BASE(32'd0)) sdram_test (
        .clk(mem_clk), .reset(scan_reset), .stop(stop_sync[1]),
        .start(scan_start), .write(scan_write), .addr(scan_addr), .wdata(scan_wdata),
        .done(sdram_done), .rdata(sdram_rdata),
        .busy(), .pass(scan_pass), .fail(scan_fail), .stopped(scan_stopped),
        .phase(sdram_phase), .reading(sdram_reading), .shown_addr(sdram_shown),
        .fault_addr(sdram_fault), .last_addr(sdram_last), .fault_got(sdram_was),
        .errors(scan_errors), .pattern_errors(sdram_patterns),
        .shown_expect(sdram_expect), .shown_got(sdram_got),
        .lat_start(lat_start[3]), .lat_ready(lat_ready[3]), .lat_sample(lat_sample[3]),
        .lat_first(lat_first[55:42]), .lat_last(lat_last[55:42])
    );

    // The testers hold start until done. One request goes to the controller
    // per start; done is its read data or its write's column command.
    reg sdram_sent = 1'b0;
    wire sdram_req_ready, sdram_rd_valid, sdram_wr_ack;
    wire sdram_req_valid = sdram_start && !sdram_sent;
    always @(posedge mem_clk)
        if (mem_reset_sync[1] || !sdram_start)
            sdram_sent <= 1'b0;
        else if (sdram_req_valid && sdram_req_ready)
            sdram_sent <= 1'b1;
    assign sdram_done = sdram_rd_valid || sdram_wr_ack;

    // Close-page: each access opens its row and auto-precharges. The
    // open-row lookup (one stored row per bank, compared in one clock) does
    // not meet 100 MHz on Cyclone V (Quartus 17.0.2: Fmax 84 MHz), and the
    // tester issues one request at a time, so it gains little from it.
    fes_sdram_de10 #(
        .CLK_PS(RAM_CLK_PS), .CAS(RAM_CAS), .OPEN_ROW(0),
        .T_RCD_PS(RAM_ETRON_6 ? 18000 : 21000), .T_RP_PS(RAM_ETRON_6 ? 18000 : 21000),
        .T_RC_PS(RAM_ETRON_6 ? 60000 : 63000), .T_RRD_PS(RAM_ETRON_6 ? 12000 : 14000),
        .T_WR_PS(RAM_ETRON_6 ? 12000 : 14000), .T_RFC_PS(RAM_ETRON_6 ? 60000 : 63000),
        .T_MRD_PS(RAM_ETRON_6 ? 12000 : 14000),
        .READ_SAMPLE_PS(RAM_READ_SAMPLE_PS), .CAPTURE_PS(RAM_CAPTURE_PS)
    ) sdram (
        .clk(mem_clk), .cap_clk(cap_clk), .reset(mem_reset_sync[1]), .ready(sdram_ready),
        .req_valid(sdram_req_valid), .req_ready(sdram_req_ready), .req_write(sdram_write),
        .req_addr(sdram_addr), .req_wdata(sdram_wdata),
        .req_be(byte_pass ? 2'b11 : byte_enable),
        .rd_valid(sdram_rd_valid), .rd_data(sdram_rdata), .wr_ack(sdram_wr_ack),
        .stop(1'b0), .busy(),
        .SDRAM_CLK(SDRAM_CLK), .SDRAM_CKE(SDRAM_CKE), .SDRAM_nCS(SDRAM_nCS),
        .SDRAM_nRAS(SDRAM_nRAS), .SDRAM_nCAS(SDRAM_nCAS), .SDRAM_nWE(SDRAM_nWE),
        .SDRAM_DQML(SDRAM_DQML), .SDRAM_DQMH(SDRAM_DQMH),
        .SDRAM_BA(SDRAM_BA), .SDRAM_A(SDRAM_A), .SDRAM_DQ(SDRAM_DQ)
    );

    // HPS DDR: the three fes.memory.hps-ddr ports scan the window together
    // on the memory clock. Execution hold and a memory PLL unlock hold them.
    wire ddr0_reset, ddr1_reset, ddr2_reset;
    wire [27:0] ddr0_address;
    wire [28:0] ddr1_address, ddr2_address;
    wire [7:0] ddr0_burst, ddr1_burst, ddr2_burst;
    wire ddr0_wait, ddr1_wait, ddr2_wait;
    wire [127:0] ddr0_rdata, ddr0_wdata;
    wire [63:0] ddr1_rdata, ddr1_wdata, ddr2_rdata, ddr2_wdata;
    wire ddr0_rvalid, ddr1_rvalid, ddr2_rvalid;
    wire ddr0_read, ddr1_read, ddr2_read;
    wire ddr0_write, ddr1_write, ddr2_write;
    wire [15:0] ddr0_be;
    wire [7:0] ddr1_be, ddr2_be;
    wire [297:0] ddr0_status, ddr1_status, ddr2_status;
    wire ddr0_done /* verilator public_flat_rd */;
    wire ddr1_done /* verilator public_flat_rd */;
    wire ddr2_done /* verilator public_flat_rd */;
    wire ddr0_nack /* verilator public_flat_rd */;
    wire ddr1_nack /* verilator public_flat_rd */;
    wire ddr2_nack /* verilator public_flat_rd */;
    wire ddr0_stopped /* verilator public_flat_rd */;
    wire ddr1_stopped /* verilator public_flat_rd */;
    wire ddr2_stopped /* verilator public_flat_rd */;
    wire [31:0] ddr0_errors /* verilator public_flat_rd */;
    wire [31:0] ddr1_errors /* verilator public_flat_rd */;
    wire [31:0] ddr2_errors /* verilator public_flat_rd */;
    localparam integer DDR_MHZ = RAM_RATE_MHZ;
    localparam [31:0] DDR_BASE = `FES_APPLICATION_HPS_DDR_WINDOW_BASE;
    localparam [31:0] DDR1_BASE = DDR_BASE + (`FES_APPLICATION_HPS_DDR_WINDOW_BYTES / 2);
    localparam [31:0] DDR2_BASE = DDR1_BASE + (`FES_APPLICATION_HPS_DDR_WINDOW_BYTES / 4);

    fes_hps_ddr hps_ddr (
        .hold(mailbox_reset | rate_reset),
        .p0_drained(), .p0_clk(mem_clk), .p0_reset(ddr0_reset),
        .p0_address(ddr0_address), .p0_burstcount(ddr0_burst),
        .p0_waitrequest(ddr0_wait), .p0_readdata(ddr0_rdata),
        .p0_readdatavalid(ddr0_rvalid), .p0_read(ddr0_read),
        .p0_writedata(ddr0_wdata), .p0_byteenable(ddr0_be), .p0_write(ddr0_write),
        .p1_drained(), .p1_clk(mem_clk), .p1_reset(ddr1_reset),
        .p1_address(ddr1_address), .p1_burstcount(ddr1_burst),
        .p1_waitrequest(ddr1_wait), .p1_readdata(ddr1_rdata),
        .p1_readdatavalid(ddr1_rvalid), .p1_read(ddr1_read),
        .p1_writedata(ddr1_wdata), .p1_byteenable(ddr1_be), .p1_write(ddr1_write),
        .p2_drained(), .p2_clk(mem_clk), .p2_reset(ddr2_reset),
        .p2_address(ddr2_address), .p2_burstcount(ddr2_burst),
        .p2_waitrequest(ddr2_wait), .p2_readdata(ddr2_rdata),
        .p2_readdatavalid(ddr2_rvalid), .p2_read(ddr2_read),
        .p2_writedata(ddr2_wdata), .p2_byteenable(ddr2_be), .p2_write(ddr2_write)
    );

    wire [191:0] ddr_cycles;
    wire [95:0] ddr_rate_digits /* verilator public_flat_rd */;
    ddr_channel #(.DATA_W(128), .ADDR_W(28), .BASE(DDR_BASE),
                  .BYTES(DDR_WIDE_BYTES)) ddr0_test (
        .clk(mem_clk), .reset(ddr0_reset), .stop(stop_sync[1]),
        .address(ddr0_address), .burstcount(ddr0_burst), .waitrequest(ddr0_wait),
        .readdata(ddr0_rdata), .readdatavalid(ddr0_rvalid), .read(ddr0_read),
        .writedata(ddr0_wdata), .byteenable(ddr0_be), .write(ddr0_write),
        .phase(ddr0_status[297:295]), .reading(ddr0_status[294]),
        .shown_addr(ddr0_status[293:262]), .errors(ddr0_errors),
        .fault_addr(ddr0_status[229:198]), .last_addr(ddr0_status[197:166]),
        .fault_phase(ddr0_status[165:163]), .bad(ddr0_status[162:35]),
        .done(ddr0_done), .nack(ddr0_nack), .stopped(ddr0_stopped),
        .write_cycles(ddr_cycles[31:0]), .read_cycles(ddr_cycles[63:32]),
        .lat_start(lat_start[0]), .lat_ready(lat_ready[0]), .lat_drained(ddr_lat_drained[0]), .lat_sample(lat_sample[0]),
        .lat_first(lat_first[13:0]), .lat_last(lat_last[13:0])
    );
    ddr_channel #(.DATA_W(64), .ADDR_W(29), .BASE(DDR1_BASE),
                  .BYTES(DDR_NARROW_BYTES)) ddr1_test (
        .clk(mem_clk), .reset(ddr1_reset), .stop(stop_sync[1]),
        .address(ddr1_address), .burstcount(ddr1_burst), .waitrequest(ddr1_wait),
        .readdata(ddr1_rdata), .readdatavalid(ddr1_rvalid), .read(ddr1_read),
        .writedata(ddr1_wdata), .byteenable(ddr1_be), .write(ddr1_write),
        .phase(ddr1_status[297:295]), .reading(ddr1_status[294]),
        .shown_addr(ddr1_status[293:262]), .errors(ddr1_errors),
        .fault_addr(ddr1_status[229:198]), .last_addr(ddr1_status[197:166]),
        .fault_phase(ddr1_status[165:163]), .bad(ddr1_status[98:35]),
        .done(ddr1_done), .nack(ddr1_nack), .stopped(ddr1_stopped),
        .write_cycles(ddr_cycles[95:64]), .read_cycles(ddr_cycles[127:96]),
        .lat_start(lat_start[1]), .lat_ready(lat_ready[1]), .lat_drained(ddr_lat_drained[1]), .lat_sample(lat_sample[1]),
        .lat_first(lat_first[27:14]), .lat_last(lat_last[27:14])
    );
    ddr_channel #(.DATA_W(64), .ADDR_W(29), .BASE(DDR2_BASE),
                  .BYTES(DDR_NARROW_BYTES)) ddr2_test (
        .clk(mem_clk), .reset(ddr2_reset), .stop(stop_sync[1]),
        .address(ddr2_address), .burstcount(ddr2_burst), .waitrequest(ddr2_wait),
        .readdata(ddr2_rdata), .readdatavalid(ddr2_rvalid), .read(ddr2_read),
        .writedata(ddr2_wdata), .byteenable(ddr2_be), .write(ddr2_write),
        .phase(ddr2_status[297:295]), .reading(ddr2_status[294]),
        .shown_addr(ddr2_status[293:262]), .errors(ddr2_errors),
        .fault_addr(ddr2_status[229:198]), .last_addr(ddr2_status[197:166]),
        .fault_phase(ddr2_status[165:163]), .bad(ddr2_status[98:35]),
        .done(ddr2_done), .nack(ddr2_nack), .stopped(ddr2_stopped),
        .write_cycles(ddr_cycles[159:128]), .read_cycles(ddr_cycles[191:160]),
        .lat_start(lat_start[2]), .lat_ready(lat_ready[2]), .lat_drained(ddr_lat_drained[2]), .lat_sample(lat_sample[2]),
        .lat_first(lat_first[41:28]), .lat_last(lat_last[41:28])
    );
    ddr_rates #(.WIDE_NUMERATOR({8'd0, DDR_WIDE_BYTES} * DDR_MHZ),
                .NARROW_NUMERATOR({8'd0, DDR_NARROW_BYTES} * DDR_MHZ)) ddr_speed (
        .clk(mem_clk), .cycles(ddr_cycles), .digits(ddr_rate_digits)
    );
    assign ddr0_status[31:0] = {ddr_rate_digits[15:0], ddr_rate_digits[31:16]};
    assign ddr1_status[31:0] = {ddr_rate_digits[47:32], ddr_rate_digits[63:48]};
    assign ddr2_status[31:0] = {ddr_rate_digits[79:64], ddr_rate_digits[95:80]};
    assign ddr0_status[261:230] = ddr0_errors;
    assign ddr1_status[261:230] = ddr1_errors;
    assign ddr2_status[261:230] = ddr2_errors;
    assign ddr0_status[34:32] = {ddr0_done, ddr0_nack, ddr0_stopped};
    assign ddr1_status[34:32] = {ddr1_done, ddr1_nack, ddr1_stopped};
    assign ddr2_status[34:32] = {ddr2_done, ddr2_nack, ddr2_stopped};
    assign ddr1_status[162:99] = 64'd0;
    assign ddr2_status[162:99] = 64'd0;

    // Latency windows start once every scan has ended, and take the
    // memories in turn so that no two ports run at once.
    wire scans_ended = (sdram_pass | sdram_fail | sdram_stopped) &
        (ddr0_done | ddr0_nack | ddr0_stopped) &
        (ddr1_done | ddr1_nack | ddr1_stopped) &
        (ddr2_done | ddr2_nack | ddr2_stopped);
    wire [511:0] lat_results /* verilator public_flat_rd */;
    lat_monitor #(.SAMPLES(LAT_SAMPLES)) latency (
        .clk(mem_clk), .reset(mem_reset_sync[1]),
        .enable(scans_ended), .stop(stop_sync[1]),
        .ready(lat_ready),
        // Wait for a failed latency read to drain before moving to the next
        // target; lat_drained remains high even when stop prevents lat_ready.
        .dead({sdram_fail | sdram_stopped,
               ddr2_nack | ddr2_stopped | (ddr_lat_drained[2] && ddr2_errors != 32'd0),
               ddr1_nack | ddr1_stopped | (ddr_lat_drained[1] && ddr1_errors != 32'd0),
               ddr0_nack | ddr0_stopped | (ddr_lat_drained[0] && ddr0_errors != 32'd0)}),
        .start(lat_start), .sample(lat_sample),
        .first(lat_first), .last(lat_last), .results(lat_results)
    );

    ram_display display (
        .byte_status(byte_status),
        .pixel_clk(pixel_clk),
        .x(playfield_x), .y(playfield_y), .active(playfield_active),
        .sdram_phase(sdram_phase), .sdram_reading(sdram_reading), .sdram_addr(sdram_shown),
        .sdram_fault(sdram_fault), .sdram_last(sdram_last), .sdram_was(sdram_was),
        .sdram_errors(sdram_errors), .sdram_expect(sdram_expect), .sdram_got(sdram_got),
        .sdram_mhz(sdram_mhz),
        .sdram_pass(sdram_pass), .sdram_fail(sdram_fail), .sdram_stopped(sdram_stopped),
        .pattern_table(pattern_table), .pattern_table_ok(pattern_table_ok),
        .ddr0(ddr0_status), .ddr1(ddr1_status), .ddr2(ddr2_status),
        .latency(lat_results),
        .red(play_red), .green(play_green), .blue(play_blue)
    );

    fes_video_720p video (
        .pixel_clk(pixel_clk),
        .game_red(play_red), .game_green(play_green), .game_blue(play_blue),
        .playfield_x(playfield_x), .playfield_y(playfield_y),
        .playfield_active(playfield_active),
        .red(video_red), .green(video_green), .blue(video_blue),
        .de(HDMI_TX_DE), .hsync(HDMI_TX_HS), .vsync(HDMI_TX_VS),
        .frame_tick()
    );

    assign HDMI_TX_CLK = pixel_clk;
    assign HDMI_TX_D = {video_red, video_green, video_blue};
endmodule
