// SPDX-License-Identifier: GPL-2.0-or-later
// Optional DE25 adapter for the FES MiSTer shell. The combined build uses GPLv3.
module emu (
    `include "sys/emu_ports.vh"
);
    localparam CONF_STR = {
        "PCE;;",
        "F0,PCE,HuCard or System Card;",
        "F1,SGX,SuperGrafx;",
        "S0,ISO,Data disc;",
        "O1,Console,Japan,USA;",
        "O2,SuperGrafx,Auto,Force;",
        "R0,Reset;",
        "J,I,II,Select,Run;",
        "jn,A,B,Select,Start;"
    };
    wire clk;
    pll clock_gen (.refclk(CLK_50M), .rst(1'b0), .locked(), .outclk_0(clk));

    // This fixed PLL runs from configuration and is never reset or retuned.
    // The FES shell holds RESET through host startup, RUN and the DDR grant.
    // Synchronize this one request into clk. The PLL status signal belongs
    // to the reference domain and is not a second execution request.
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    logic [2:0] reset_sync = 3'b111;
    always_ff @(posedge clk)
        reset_sync <= {reset_sync[1:0],RESET};
    wire hard_reset = reset_sync[2];

    wire [127:0] status;
    wire [31:0] joy;
    wire [1:0] buttons;
    wire download, load_wr, load_wait, loaded;
    wire [15:0] index, load_word;
    wire [26:0] load_addr;
    wire [63:0] img_size;
    wire img_mounted;
    wire [31:0] sd_lba [1];
    wire [5:0] sd_blk_cnt [1];
    wire [15:0] sd_buff_din [1];
    wire sd_rd, sd_ack, sd_wr;
    wire [12:0] sd_addr;
    wire [15:0] sd_data;
    assign sd_blk_cnt[0] = 0;
    assign sd_buff_din[0] = 0;

    hps_io #(.CONF_STR(CONF_STR), .WIDE(1)) host (
        .clk_sys(clk), .HPS_BUS, .status, .buttons, .joystick_0(joy),
        .ioctl_download(download), .ioctl_wr(load_wr), .ioctl_addr(load_addr),
        .ioctl_index(index), .ioctl_dout(load_word), .ioctl_wait(load_wait),
        .ioctl_upload_req(1'b0), .ioctl_din(16'd0), .ioctl_upload_index(8'd0),
        .img_mounted, .img_size, .sd_lba, .sd_blk_cnt, .sd_rd, .sd_wr(1'b0),
        .sd_buff_din, .sd_ack, .sd_buff_addr(sd_addr), .sd_buff_dout(sd_data),
        .sd_buff_wr(sd_wr), .status_in(128'd0), .status_set(1'b0), .status_menumask(16'd0),
        .new_vmode(1'b0), .video_rotated(1'b0), .info_req(1'b0), .info(8'd0)
    );

    wire [21:0] rom_addr, rom_size;
    wire [7:0] rom_data;
    wire rom_req, rom_ready;
    pce_cart cart (
        .clk, .reset(hard_reset), .download, .load_wr, .load_addr, .load_word,
        .load_wait, .loaded, .size(rom_size), .addr(rom_addr), .req(rom_req),
        .ready(rom_ready), .data(rom_data),
        .busy(DDRAM_BUSY), .read_valid(DDRAM_DOUT_READY), .read_data(DDRAM_DOUT),
        .rd(DDRAM_RD), .wr(DDRAM_WE), .ddr_addr(DDRAM_ADDR),
        .write_data(DDRAM_DIN), .byte_en(DDRAM_BE)
    );
    assign DDRAM_CLK = clk;
    assign DDRAM_BURSTCNT = 8'd1;

    logic sgx, tick;
    // Switch the RAM map and region straps only across a console reset.
    wire [1:0] selected_mode = {sgx || status[2], status[1]};
    logic [1:0] mode;
    logic [20:0] sectors;
    logic [11:0] clear_addr;
    always_ff @(posedge clk) begin
        if (hard_reset) begin
            tick <= 0;
            sgx <= 0;
            mode <= 0;
            sectors <= 0;
            clear_addr <= 0;
        end else begin
            tick <= !tick;
            mode <= selected_mode;
            if (download) begin
                sgx <= index[5:0] == 1;
                clear_addr <= 0;
            end else if (!clear_addr[11]) clear_addr <= clear_addr + 1'b1;
            // Retain a disc mounted before the first System Card. Detach
            // the old one when replacing that card so its RAM cannot mask
            // the high ROM banks of the next cartridge.
            if (img_mounted)
                sectors <= img_size[63:32] == 0 && img_size[10:0] == 0 ? img_size[31:11] : 0;
            else if (download && loaded)
                sectors <= 0;
        end
    end
    wire reset = hard_reset || buttons[1] || status[0] || !loaded || download ||
                 !clear_addr[11] || img_mounted || mode != selected_mode;
    wire [7:0] pad = {joy[1],joy[2],joy[0],joy[3],joy[7:4]};
    wire [20:0] toc_lba, lba;
    wire [6:0] toc_track;
    wire [7:0] sector_data;
    wire toc_we, request, audio_sector, sector_ready, sector_valid;
    pce_iso disc (
        .clk, .hard_reset, .reset, .sectors, .toc_we, .toc_track, .toc_lba,
        .request, .audio_sector, .lba, .sector_data, .sector_valid, .sector_ready,
        .sd_lba(sd_lba[0]), .sd_rd, .sd_ack, .sd_wr, .sd_addr(sd_addr[7:0]), .sd_data
    );

    wire [8:0] grb;
    pce_console #(.SINGLE_READ_VRAM(1'b1)) machine (
        .clk, .reset, .ce(tick), .sgx(mode[1]), .cd(sectors != 0),
        .usa(mode[0]), .pad, .rom_addr, .rom_data, .rom_size, .rom_req, .rom_ready,
        .save_addr(clear_addr[10:0]), .save_we(!clear_addr[11]), .save_in(8'd0),
        .save_out(), .save_written(), .toc_we, .toc_data(1'b1), .toc_track, .toc_lba,
        .request, .audio_sector, .lba, .sector_data, .sector_valid, .sector_ready,
        .pixel_ce(CE_PIXEL), .hsync(VGA_HS), .vsync(VGA_VS), .de(VGA_DE),
        .grb, .audio_l(AUDIO_L), .audio_r(AUDIO_R)
    );
    assign CLK_VIDEO = clk;
    assign VGA_R = {grb[5:3],grb[5:3],grb[5:4]};
    assign VGA_G = {grb[8:6],grb[8:6],grb[8:7]};
    assign VGA_B = {grb[2:0],grb[2:0],grb[2:1]};
    assign VIDEO_ARX = 13'd4;
    assign VIDEO_ARY = 13'd3;
    assign AUDIO_S = 1'b1;
    assign AUDIO_MIX = 2'b00;
    assign LED_USER = download || request;
    assign {LED_POWER,LED_DISK,BUTTONS,VGA_F1,VGA_SL,VGA_SCALER,VGA_DISABLE} = '0;
    assign {HDMI_FREEZE,HDMI_BLACKOUT,HDMI_BOB_DEINT} = '0;
    assign ADC_BUS = 'z;
    assign {SD_SCK,SD_MOSI,SD_CS} = 'z;
    assign {UART_RTS,UART_TXD,UART_DTR} = '0;
    assign USER_OUT = '1;
    assign {SDRAM_CLK,SDRAM_CKE,SDRAM_A,SDRAM_BA,SDRAM_DQ,SDRAM_DQML,SDRAM_DQMH,
            SDRAM_nCS,SDRAM_nCAS,SDRAM_nRAS,SDRAM_nWE} = 'z;
endmodule
