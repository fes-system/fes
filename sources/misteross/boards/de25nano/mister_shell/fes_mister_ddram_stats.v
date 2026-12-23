// SPDX-License-Identifier: GPL-3.0-or-later
// KIT TEST ONLY. Where a core's DDRAM time goes, counted in machine_clk at the
// window's DDRAM commands and written over the first seven beats (56 pixels)
// of line 0 of every captured frame, so each raw frame carries its own counts.
// All counts run from reset and wrap; subtract two frames'.
//
// Beats, each four 32-bit words, word 0 first:
//   0: magic 46535441, frame, clocks, word address of the last long VRAM read
//   1-3: for each read class, reads and clocks from a read at the queue's head
//        to its last word. Classes: 0 texture line (one-word read), 1 VRAM of
//        1-3 words, 2 of 4 words, 3 of 5-31 words, 4 of 32 or more (long),
//        5 outside VRAM (sound RAM, memory cards)
//   4: clocks a write is at the queue's head, write words, word address of the
//      last VRAM write, clocks with nothing queued or owed
//   5: texture lines by their place against the one before: one row down, one
//      row up, the same row's next or previous line, one of the last eight
//   6: two to four rows down, a row up or down and a line aside, all others;
//      and, counted apart, those the last step repeated would have reached
module fes_mister_ddram_stats (
    input  wire         clk,
    input  wire         flush,        // what was owed never comes
    input  wire         cmd_valid,
    input  wire         cmd_write,
    input  wire         cmd_line,
    input  wire [28:0]  cmd_addr,
    input  wire [7:0]   cmd_burst,
    input  wire         cmd_pop,
    input  wire         rdata_push,
    input  wire [1:0]   rdata_mask,
    input  wire         frame_done,
    input  wire [9:0]   line_y,
    input  wire [6:0]   line_beat,
    input  wire [127:0] line_in,
    output wire [127:0] line_out
);
    localparam [31:0] MAGIC = 32'h46535441;
    // The core's window is 0x30000000 bytes up; VRAM is its first megabyte.
    wire vram = cmd_addr[24:17] == 8'd0;
    wire [2:0] cmd_class = !vram ? 3'd5 : cmd_line ? 3'd0 : cmd_burst < 8'd4 ? 3'd1 :
                           cmd_burst == 8'd4 ? 3'd2 : cmd_burst < 8'd32 ? 3'd3 : 3'd4;
    reg [31:0] frame = 0, clocks = 0, last_long = 0, last_write = 0;
    reg [31:0] write_clocks = 0, write_words = 0, idle_clocks = 0;
    reg [31:0] reads [0:5];
    reg [31:0] wait_clocks [0:5];
    reg [31:0] down = 0, up = 0, side = 0, recent = 0, near = 0, diagonal = 0, other = 0, stride = 0;
    reg [2:0] owed_class = 0;
    reg [9:0] owed = 0;
    wire head_read = cmd_valid && !cmd_write;
    wire [2:0] class_now = owed != 10'd0 ? owed_class : cmd_class;

    reg [14:0] past [0:7];
    reg past_hit;
    wire [14:0] line = cmd_addr[16:2];
    wire signed [9:0] rows = {1'b0, line[14:6]} - {1'b0, past[0][14:6]};
    wire signed [6:0] columns = {1'b0, line[5:0]} - {1'b0, past[0][5:0]};
    wire [14:0] step = past[0] - past[1];
    integer i;
    initial for (i = 0; i < 8; i = i + 1) past[i] = 15'd0;
    initial for (i = 0; i < 6; i = i + 1) begin reads[i] = 32'd0; wait_clocks[i] = 32'd0; end
    always @* begin
        past_hit = 1'b0;
        for (i = 0; i < 8; i = i + 1) if (past[i] == line) past_hit = 1'b1;
    end

    always @(posedge clk) begin
        clocks <= clocks + 32'd1;
        if (frame_done) frame <= frame + 32'd1;
        owed <= flush ? 10'd0 : owed + (cmd_pop && !cmd_write ? {2'd0, cmd_burst} : 10'd0) -
                (rdata_push ? {9'd0, rdata_mask[0]} + {9'd0, rdata_mask[1]} : 10'd0);
        if (head_read || owed != 10'd0) wait_clocks[class_now] <= wait_clocks[class_now] + 32'd1;
        else if (cmd_valid) write_clocks <= write_clocks + 32'd1;
        else idle_clocks <= idle_clocks + 32'd1;
        if (cmd_pop && cmd_write) begin
            write_words <= write_words + {24'd0, cmd_burst};
            if (vram) last_write <= {3'd0, cmd_addr};
        end
        if (cmd_pop && !cmd_write) begin
            owed_class <= cmd_class;
            reads[cmd_class] <= reads[cmd_class] + 32'd1;
            if (cmd_class == 3'd4) last_long <= {3'd0, cmd_addr};
            if (cmd_class == 3'd0) begin
                past[0] <= line;
                for (i = 1; i < 8; i = i + 1) past[i] <= past[i - 1];
                if (step != 15'd0 && line == past[0] + step && !past_hit) stride <= stride + 32'd1;
                if (past_hit) recent <= recent + 32'd1;
                else if (columns == 0 && rows == 1) down <= down + 32'd1;
                else if (columns == 0 && rows == -1) up <= up + 32'd1;
                else if (rows == 0 && (columns == 1 || columns == -1)) side <= side + 32'd1;
                else if (columns == 0 && rows >= 2 && rows <= 4) near <= near + 32'd1;
                else if ((rows == 1 || rows == -1) && (columns == 1 || columns == -1)) diagonal <= diagonal + 32'd1;
                else other <= other + 32'd1;
            end
        end
    end

    // Held for a whole frame, so its seven beats belong together.
    reg [895:0] held = 896'd0;
    always @(posedge clk)
        if (frame_done)
            held <= {stride, other, diagonal, near,
                     recent, side, up, down,
                     idle_clocks, last_write, write_words, write_clocks,
                     wait_clocks[5], reads[5], wait_clocks[4], reads[4],
                     wait_clocks[3], reads[3], wait_clocks[2], reads[2],
                     wait_clocks[1], reads[1], wait_clocks[0], reads[0],
                     last_long, clocks, frame, MAGIC};
    assign line_out = line_y == 10'd0 && line_beat < 7'd7 ? held[line_beat[2:0] * 128 +: 128] : line_in;
endmodule
