// SPDX-License-Identifier: MIT
`include "fes_application.vh"
`include "fes_computer.vh"

// The CRC pass of fes.media.pc-floppy's Commit (mister-packages
// docs/computer-io.md, "PC floppy"), on port 2's floppy master between the
// controller (pc386_fdc) and the port.
//
// While verify[k] is high (drive k's unit is verifying, pc386_floppy_media)
// the pass reads sectors[k] sectors of drive k's image, one 64-beat burst a
// sector, and runs CRC-32/IEEE over them, a word per beat, first byte lowest.
// It then pulses done[k], with match when the CRC is crc[k], and waits for
// verify[k] to fall. A floppy commits while the machine runs, so the pass
// shares the port with the controller: it starts a burst only while the
// controller presents nothing and is owed no beat, and the controller waits
// (waitrequest) while a burst of the pass is asked or owed. The controller
// never reads a verifying drive, which is empty until it is ready.
module pc386_floppy_verify (
    input wire clk, reset,
    input wire [1:0] verify,
    input wire [1:0][12:0] sectors,
    input wire [1:0][31:0] crc,
    output reg [1:0] done,
    output reg match,
    // The controller's image port
    input wire [28:0] fdc_address,
    input wire [7:0] fdc_burstcount,
    input wire fdc_read, fdc_write,
    input wire [63:0] fdc_writedata,
    input wire [7:0] fdc_byteenable,
    output wire fdc_waitrequest, fdc_readdatavalid,
    // Port 2's floppy master (read data on its shared readdata)
    output wire [28:0] port_address,
    output wire [7:0] port_burstcount,
    output wire port_read, port_write,
    output wire [63:0] port_writedata,
    output wire [7:0] port_byteenable,
    input wire port_waitrequest, port_readdatavalid,
    input wire [63:0] readdata
);
    localparam [31:0] IMAGE0 = `FES_APPLICATION_HPS_DDR_WINDOW_BASE + `FES_COMPUTER_PC_FLOPPY_WINDOW_OFFSET;
    localparam [28:0] IMAGE0_WORD = IMAGE0[31:3];
    localparam [28:0] DRIVE_WORDS = 29'(`FES_COMPUTER_PC_FLOPPY_WINDOW_STRIDE / 8);
    localparam [31:0] POLY = `FES_COMPUTER_MEDIA_CRC32_POLYNOMIAL;

    // GF(2) linear 16-bit-per-clock CRC-32/IEEE step over single-beat reads.
    function automatic [31:0] crc32_chunk(input [31:0] value, input [15:0] data);
        integer i;
        reg [31:0] c;
        begin
            c = value ^ {16'd0, data};
            for (i = 0; i < 16; i = i + 1)
                c = c[0] ? ((c >> 1) ^ POLY) : (c >> 1);
            crc32_chunk = c;
        end
    endfunction

    reg passing, drive;                // a pass runs, for drive
    reg [1:0] finished;                // answered; wait for verify to fall
    reg [18:0] word_idx;               // 64-bit words requested / finished
    reg pass_req, pass_owed;           // single-beat read requested / awaiting beat
    reg [1:0] chunks_left;             // remaining 16-bit chunks (3..1) in word_buf
    reg [47:0] word_buf;
    reg [7:0] theirs;                  // the controller's beats still owed
    reg [31:0] state;
    wire [18:0] target_words = {sectors[drive], 6'd0};
    // The pass asks for a word only while the controller is quiet.
    wire controller_quiet = !fdc_read && !fdc_write && theirs == 8'd0;
    wire pass_port = pass_req || pass_owed;

    assign port_address = pass_port ? (IMAGE0_WORD + (drive ? DRIVE_WORDS : 29'd0) + {10'd0, word_idx}) : fdc_address;
    assign port_burstcount = pass_port ? 8'd1 : fdc_burstcount;
    assign port_read = pass_port ? pass_req : fdc_read;
    assign port_write = !pass_port && fdc_write;
    assign port_writedata = fdc_writedata;
    assign port_byteenable = pass_port ? 8'hff : fdc_byteenable;
    assign fdc_waitrequest = pass_port || port_waitrequest;
    assign fdc_readdatavalid = port_readdatavalid && !pass_owed;

    wire pass_taken = pass_req && !port_waitrequest;
    wire fdc_taken = !pass_port && fdc_read && !port_waitrequest;
    wire pass_beat = port_readdatavalid && pass_owed;

    always @(posedge clk) begin
        done <= 2'b00;
        if (reset) begin
            passing <= 0; drive <= 0; finished <= 0; word_idx <= 0;
            pass_req <= 0; pass_owed <= 0; chunks_left <= 0; word_buf <= 0;
            theirs <= 0; state <= 32'hffffffff; match <= 0;
        end else begin
            // The controller's outstanding read beats.
            theirs <= theirs + (fdc_taken ? fdc_burstcount : 8'd0)
                      - {7'd0, port_readdatavalid && !pass_owed && theirs != 8'd0};
            for (int k = 0; k < 2; k++) if (!verify[k]) finished[k] <= 0;
            if (!passing) begin
                if (verify[0] && !finished[0]) begin
                    passing <= 1; drive <= 0;
                end else if (verify[1] && !finished[1]) begin
                    passing <= 1; drive <= 1;
                end
                pass_req <= 0; pass_owed <= 0; chunks_left <= 0;
                word_idx <= 0; state <= 32'hffffffff;
            end else begin
                if (pass_taken) begin
                    pass_req <= 0;
                    pass_owed <= 1;
                    word_idx <= word_idx + 19'd1;
                end
                if (pass_beat) begin
                    pass_owed <= 0;
                    state <= crc32_chunk(state, readdata[15:0]);
                    word_buf <= readdata[63:16];
                    chunks_left <= 2'd3;
                end else if (chunks_left != 2'd0) begin
                    state <= crc32_chunk(state, word_buf[15:0]);
                    word_buf <= {16'd0, word_buf[47:16]};
                    chunks_left <= chunks_left - 2'd1;
                end else if (!pass_req && !pass_owed) begin
                    // Every word processed, or the drive no longer verifying:
                    // answer (or drop) once nothing is owed; otherwise issue next word.
                    if (word_idx == target_words || !verify[drive]) begin
                        if (verify[drive]) begin
                            done[drive] <= 1;
                            match <= ~state == crc[drive];
                            finished[drive] <= 1;
                        end
                        passing <= 0;
                    end else if (controller_quiet) begin
                        pass_req <= 1;
                    end
                end
            end
        end
    end
endmodule
