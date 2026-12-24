// SPDX-License-Identifier: GPL-3.0-or-later
`include "generated/fes_mister_shell.vh"
// fes.mister-shell 1.12 MMIO: the HPS side of the shell, on the board's
// peripheral clock (clk_sys, 100 MHz), at the board's computer offset.
//
// Offsets and values are fes.mister-shell's (packages/abi/fes_mister_shell.yaml):
//   0x00 ID        ro  0x44324d53 ("D2MS")
//   0x04 VERSION   ro  major << 16 | minor
//   0x08 CONTROL   rw  bit 0 RUN: 0 holds the core in RESET (the default)
//   0x0c GPO       rw  upstream gp_out; a write while GPO_BUSY is dropped
//   0x10 GPI       ro  upstream gp_in (the core magic while gp_out[31] = 0)
//   0x14 STATUS    ro  bit 0 GPO_BUSY, bit 1 VIDEO_READY, bit 2 DISPLAY_BUSY,
//                      bit 3 PICTURE_VALID, bit 4 FAULT, bit 5 FILE_READY,
//                      bit 6 FILE_BUSY (1.6), bit 7 SDRAM_TWO_CHIPS: the
//                      core addresses both board SDRAM chips (1.7)
//   0x18 DISPLAY   rw  write {opcode[30:24], index[23:16], argument[15:0]}
//                      to the session display; dropped while DISPLAY_BUSY
//   0x1c REPLY     ro  bit 31 DISPLAY_BUSY, bit 30 the reply toggle, bit 16
//                      error, [15:0] data of the last display reply
//   0x20 FAULT     rw1c bit 0 GPO write while busy, bit 1 partial write,
//                      bit 2 unknown address, bit 3 DISPLAY write while busy,
//                      bit 4 FILE_DATA or FILE_COMMIT refused (1.6)
//   0x24 PICTURE   ro  [27:16] shown width, [11:0] shown height
//   0x28 UART      ro  bit 31 VALID, bit 30 OVERFLOW, [7:0] the oldest byte
//                      the core sent on UART_TXD; a read with VALID set
//                      takes that byte and clears OVERFLOW (1.2)
//   0x2c FILE_DATA wo  two file data words, [15:0] first, into the bank being
//                      filled; refused unless FILE_READY and the bank has room
//   0x30 FILE_COMMIT wo the filled bank's word count, 1 to the words written;
//                      the shell strobes them into hps_io (fes_mister_file_burst)
//                      while the host holds the file target selected (1.6),
//                      or the user target (1.11)
//   0x34 ASPECT    ro  [30:29] the rotation the core asks for (1.9),
//                      [28:16] its VIDEO_ARX, [12:0] its VIDEO_ARY (1.8)
//   0x38 AUDIO_CAP_CSR rw read {16'h4143, 1'b0, overflow, full, empty, level[11:0]};
//                         write bit 0 clears FIFO and overflow flag (1.10)
//   0x3c AUDIO_CAP_POP ro pop one packed 48 kHz stereo signed-16 frame
//                         {L[15:0], R[15:0]}, or 0 when empty (1.10)
//
// Every access completes in one clock; nothing here can hold the bus. The
// host polls GPO_BUSY before each GPO write, as Main polls the strobe ack.
module fes_mister_transport #(
    parameter [25:0] DIAG_DEAD_CYCLES = 26'd50000000     // SCRATCH
) (
    input  wire        clk,
    input  wire        reset_n,
    input  wire [5:0]  address,
    input  wire        read,
    input  wire        write,
    input  wire [3:0]  byteenable,
    input  wire [31:0] writedata,
    output wire [31:0] readdata,
    output reg         readdatavalid = 1'b0,
    output wire        waitrequest,
    output reg         writeresponsevalid = 1'b0,
    output reg  [1:0]  response = 2'b00,
    // Control.
    output reg         run = 1'b0,
    // GP crossing.
    output wire        gpo_write,
    output wire [31:0] gpo_data,
    input  wire        gpo_busy,
    input  wire [31:0] gpi,
    // Session display commands (this clock).
    output reg         display_request = 1'b0,
    output reg  [6:0]  display_opcode = 7'd0,
    output reg  [7:0]  display_index = 8'd0,
    output reg  [15:0] display_argument = 16'd0,
    input  wire        display_response_valid,
    input  wire        display_response_error,
    input  wire [15:0] display_response_data,
    // Status.
    input  wire        video_ready,
    input  wire        picture_valid,
    input  wire [11:0] picture_width,
    input  wire [11:0] picture_height,
    // The core's VIDEO_ARX and VIDEO_ARY (1.8) and rotation (1.9), from
    // fes_mister_aspect, in this clock.
    input  wire [12:0] aspect_x,
    input  wire [12:0] aspect_y,
    input  wire [1:0]  aspect_rotation,
    // The core's UART_TXD, received (fes_mister_uart_rx).
    input  wire        uart_valid,
    input  wire        uart_overflow,
    input  wire [7:0]  uart_data,
    output wire        uart_pop,
    // File burst (1.6), this clock.
    output wire        file_data_write,
    output wire        file_commit_write,
    input  wire        file_ready,
    input  wire        file_busy,
    input  wire        file_fault,
    // The build's SDRAM_CHIPS is 2 (1.7): a constant of the image.
    input  wire        sdram_two_chips,
    // 48 kHz stereo audio capture FIFO (1.10), this clock.
    input  wire [31:0] audio_cap_csr,
    input  wire [31:0] audio_cap_pop_data,
    output wire        audio_cap_clear,
    output wire        audio_cap_pop,
    input  wire        diag_valid,              // SCRATCH
    input  wire [7:0]  diag_data
);
    // Register offsets, from the contract's 32-bit values.
    localparam [31:0] O_ID = `FES_MISTER_SHELL_ID_OFFSET,
                      O_VERSION = `FES_MISTER_SHELL_VERSION_OFFSET,
                      O_CONTROL = `FES_MISTER_SHELL_CONTROL_OFFSET,
                      O_GPO = `FES_MISTER_SHELL_GPO_OFFSET,
                      O_GPI = `FES_MISTER_SHELL_GPI_OFFSET,
                      O_STATUS = `FES_MISTER_SHELL_STATUS_OFFSET,
                      O_DISPLAY = `FES_MISTER_SHELL_DISPLAY_OFFSET,
                      O_REPLY = `FES_MISTER_SHELL_REPLY_OFFSET,
                      O_FAULT = `FES_MISTER_SHELL_FAULT_OFFSET,
                      O_PICTURE = `FES_MISTER_SHELL_PICTURE_OFFSET,
                      O_UART = `FES_MISTER_SHELL_UART_OFFSET,
                      O_FILE_DATA = `FES_MISTER_SHELL_FILE_DATA_OFFSET,
                      O_FILE_COMMIT = `FES_MISTER_SHELL_FILE_COMMIT_OFFSET,
                      O_ASPECT = `FES_MISTER_SHELL_ASPECT_OFFSET,
                      O_AUDIO_CAP_CSR = `FES_MISTER_SHELL_AUDIO_CAP_CSR_OFFSET,
                      O_AUDIO_CAP_POP = `FES_MISTER_SHELL_AUDIO_CAP_POP_OFFSET;
    localparam [5:0] A_ID = O_ID[5:0],
                     A_VERSION = O_VERSION[5:0],
                     A_CONTROL = O_CONTROL[5:0],
                     A_GPO = O_GPO[5:0],
                     A_GPI = O_GPI[5:0],
                     A_STATUS = O_STATUS[5:0],
                     A_DISPLAY = O_DISPLAY[5:0],
                     A_REPLY = O_REPLY[5:0],
                     A_FAULT = O_FAULT[5:0],
                     A_PICTURE = O_PICTURE[5:0],
                     A_UART = O_UART[5:0],
                     A_FILE_DATA = O_FILE_DATA[5:0],
                     A_FILE_COMMIT = O_FILE_COMMIT[5:0],
                     A_ASPECT = O_ASPECT[5:0],
                     A_AUDIO_CAP_CSR = O_AUDIO_CAP_CSR[5:0],
                     A_AUDIO_CAP_POP = O_AUDIO_CAP_POP[5:0];
    assign waitrequest = 1'b0;

    reg [31:0] readdata_reg = 32'd0;
    reg audio_cap_rd_d1 = 1'b0;
    assign readdata = audio_cap_rd_d1 ? audio_cap_pop_data : readdata_reg;

    reg [31:0] gpo_shadow = 32'd0;
    reg [31:0] display_word = 32'd0;
    reg display_busy = 1'b0;
    reg reply_toggle = 1'b0, reply_error = 1'b0;
    reg [15:0] reply_data = 16'd0;
    reg [4:0] faults = 5'd0;

    // Board-owned HDMI completion and the picture geometry cross as levels.
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] video_ready_sync = 2'b00;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] picture_valid_sync = 2'b00;
    reg [23:0] picture_q = 24'd0;
    always @(posedge clk) begin
        video_ready_sync <= {video_ready_sync[0], video_ready};
        picture_valid_sync <= {picture_valid_sync[0], picture_valid};
        // Geometry changes only while the picture is invalid; sample it once valid.
        if (picture_valid_sync[1]) picture_q <= {picture_width, picture_height};
    end

    // SCRATCH: a core whose clock does not run never takes its first word, and
    // the host only learns that. Half a second later the shell answers in its
    // place: the core magic, then fes_pll_diag's lines in turn as GPI, which the
    // runtime prints when its ten seconds are over: "GPI 0x...", [31:30] the line,
    // [29:18] and [16:0] what it says, [17] the acknowledge, which stays low. The
    // first line has half of the time. 0xc0000000: no line has come yet.
    reg [30:0] diag_word0 = 31'h60000000, diag_word1 = 31'h60000000, diag_word2 = 31'h60000000;
    reg [31:0] diag_shift = 32'd0;
    reg [3:0]  diag_char = 4'd0;
    wire diag_is_hex = (diag_data >= 8'h30 && diag_data <= 8'h39) || (diag_data >= 8'h61 && diag_data <= 8'h66);
    wire [3:0] diag_nibble = diag_data[6] ? diag_data[3:0] + 4'd9 : diag_data[3:0];
    reg [25:0] diag_busy = 26'd0;
    reg [17:0] diag_turn = 18'd0;
    reg diag_host_high = 1'b0;
    wire diag_dead = diag_busy == DIAG_DEAD_CYCLES;
    always @(posedge clk) begin
        diag_turn <= diag_turn + 18'd1;
        if (!gpo_busy) diag_busy <= 26'd0;
        else if (!diag_dead) diag_busy <= diag_busy + 26'd1;
        if (write && byteenable == 4'hf && address == A_GPO) diag_host_high <= writedata[31];
        if (diag_valid) begin
            if (diag_data == 8'h50) diag_char <= 4'd1;
            else if (diag_char == 4'd1 && diag_data == 8'h3d) diag_char <= 4'd2;
            else if (diag_char >= 4'd2 && diag_char <= 4'd9 && diag_is_hex) begin
                diag_shift <= {diag_shift[27:0], diag_nibble};
                diag_char <= diag_char + 4'd1;
            end else begin
                diag_char <= 4'd0;
                if (diag_char == 4'd10 && diag_data == 8'h0a)
                    case (diag_shift[30:29])
                        2'd0: diag_word0 <= diag_shift[30:0];
                        2'd1: diag_word1 <= diag_shift[30:0];
                        default: diag_word2 <= diag_shift[30:0];
                    endcase
            end
        end
    end
    wire [30:0] diag_now = !diag_turn[17] ? diag_word0 : diag_turn[16] ? diag_word2 : diag_word1;
    wire [31:0] diag_gpi = diag_host_high ? {diag_now[30:17], 1'b0, diag_now[16:0]} : `FES_MISTER_SHELL_CORE_MAGIC;

    wire full = byteenable == 4'hf;
    wire gpo_accept = write && full && address == A_GPO && !gpo_busy;
    assign gpo_write = gpo_accept;
    assign gpo_data = writedata;
    assign uart_pop = read && address == A_UART;
    assign file_data_write = write && full && address == A_FILE_DATA;
    assign file_commit_write = write && full && address == A_FILE_COMMIT;
    assign audio_cap_clear = write && full && address == A_AUDIO_CAP_CSR && writedata[0];
    assign audio_cap_pop = read && address == A_AUDIO_CAP_POP;
    wire display_accept = write && full && address == A_DISPLAY && !display_busy;
    wire [31:0] status = {24'd0, sdram_two_chips, file_busy, file_ready, faults != 5'd0, picture_valid_sync[1],
                          display_busy, video_ready_sync[1], gpo_busy && !diag_dead};
    reg [31:0] value;
    reg known;
    always @* begin
        known = 1'b1;
        case (address)
            A_ID:      value = `FES_MISTER_SHELL_IDENTITY;
            A_VERSION: value = `FES_MISTER_SHELL_VERSION;
            A_CONTROL: value = {31'd0, run};
            A_GPO:     value = gpo_shadow;
            A_GPI:     value = diag_dead ? diag_gpi : gpi;
            A_STATUS:  value = status;
            A_DISPLAY: value = display_word;
            A_REPLY:   value = {display_busy, reply_toggle, 13'd0, reply_error, reply_data};
            A_FAULT:   value = {27'd0, faults};
            A_PICTURE: value = {4'd0, picture_q[23:12], 4'd0, picture_q[11:0]};
            A_UART:    value = {uart_valid, uart_overflow, 22'd0, uart_data};
            A_ASPECT:  value = {1'd0, aspect_rotation, aspect_x, 3'd0, aspect_y};
            A_FILE_DATA, A_FILE_COMMIT: value = 32'd0;
            A_AUDIO_CAP_CSR: value = audio_cap_csr;
            A_AUDIO_CAP_POP: value = 32'd0;
            default: begin value = 32'd0; known = 1'b0; end
        endcase
    end

    always @(posedge clk or negedge reset_n) begin
        if (!reset_n) begin
            readdata_reg <= 32'd0;
            audio_cap_rd_d1 <= 1'b0;
            readdatavalid <= 1'b0;
            writeresponsevalid <= 1'b0;
            response <= 2'b00;
            run <= 1'b0;
            display_request <= 1'b0;
            display_busy <= 1'b0;
            faults <= 5'd0;
        end else begin
            readdatavalid <= read;
            audio_cap_rd_d1 <= audio_cap_pop;
            writeresponsevalid <= write;
            response <= 2'b00;
            display_request <= 1'b0;
            if (read) readdata_reg <= value;
            if (write) begin
                if (!full) faults[1] <= 1'b1;
                else if (!known) faults[2] <= 1'b1;
                else case (address)
                    A_CONTROL: run <= writedata[0];
                    A_GPO: if (gpo_busy) faults[0] <= 1'b1; else gpo_shadow <= writedata;
                    A_DISPLAY: if (display_busy) faults[3] <= 1'b1;
                    A_FAULT: faults <= faults & ~writedata[4:0];
                    default: ;
                endcase
            end
            // The burst judges FILE_DATA and FILE_COMMIT; it reports a refusal a clock later.
            if (file_fault) faults[4] <= 1'b1;
            if (display_accept) begin
                display_word <= writedata;
                {display_opcode, display_index, display_argument} <= writedata[30:0];
                display_request <= 1'b1;
                display_busy <= 1'b1;
            end
            if (display_response_valid && display_busy) begin
                display_busy <= 1'b0;
                reply_toggle <= ~reply_toggle;
                reply_error <= display_response_error;
                reply_data <= display_response_data;
            end
        end
    end
endmodule
