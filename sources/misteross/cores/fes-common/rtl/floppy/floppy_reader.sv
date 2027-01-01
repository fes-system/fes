// SPDX-License-Identifier: GPL-3.0-or-later
// What a floppy controller does with the cells of an MFM track: it finds the sync marks
// and address marks, compares sector IDs, checks the CRC and passes the bytes on. A
// controller (a WD1772 or an 8272 for example) adds its registers, the head's
// movements and the status bits around it.
//
//   ID      the next ID field: its six bytes after the mark, with the CRC
//   FIND    an ID field of cylinder want_c with a good CRC; no bytes
//   SECTOR  the data of sector want_r of cylinder want_c; no CRC bytes
//   TRACK   every byte from one index hole to the next; a sync mark aligns them
//
// Give the operation with start; it ends with done, or silently with cancel.
// A search gives up at the fifth index hole.
module floppy_reader (
    input  logic       clk, rst,
    input  logic       cell_end, cell_bit,   // from floppy_separator
    input  logic       index,                // high over the index hole
    input  logic       start, cancel,
    input  logic [1:0] op,
    input  logic [7:0] want_c, want_r,
    output logic       busy, done,
    output logic       byte_valid,           // one clock
    output logic [7:0] byte_data,
    // At done. The ID registers hold the last ID field with the mark and a whole CRC.
    output logic       not_found, crc_error, deleted,
    output logic [7:0] id_c, id_h, id_r, id_n
);
    localparam logic [1:0] ID = 2'd0, FIND = 2'd1, TRACK = 2'd3;      // 2: SECTOR
    enum logic [2:0] {IDLE, HOLE, SEARCH, IDS, GAP, DATA, CRC, ALL} state;
    logic [1:0]  op_q;
    logic [14:0] cells;
    logic [3:0]  n;                          // cells of the byte so far
    logic [1:0]  marks;                      // sync marks in a row, up to 3
    logic [15:0] crc;
    logic [10:0] count;
    logic [2:0]  holes;
    logic        index_q;
    wire         hole  = index && !index_q;
    wire  [15:0] next  = {cells, cell_bit};
    wire  [7:0]  value = {next[14], next[12], next[10], next[8], next[6], next[4], next[2], next[0]};
    // An $A1 or a $C2 with a clock bit missing.
    wire         sync_a1 = next == 16'h4489, sync_c2 = next == 16'h5224;
    // A controller looks for no sync inside of a field that it reads.
    wire         looks = state == SEARCH || state == ALL || (state == GAP && count >= 11'd448);
    wire         sync  = looks && (sync_a1 || (state == ALL && sync_c2));
    wire         whole = n == 4'd15;

    function automatic logic [15:0] crc_byte(input logic [15:0] old, input logic [7:0] data);
        logic [15:0] c;
        c = old ^ {data, 8'd0};
        for (int i = 0; i < 8; i++) c = {c[14:0], 1'b0} ^ (c[15] ? 16'h1021 : 16'd0);
        return c;
    endfunction
    localparam logic [15:0] AFTER_SYNC = 16'hcdb4;                // $A1 three times
    wire [15:0] crc_next = crc_byte(crc, value);

    assign busy = state != IDLE;
    always_ff @(posedge clk) begin
        index_q <= index;
        done <= 1'b0; byte_valid <= 1'b0;
        if (cell_end) begin
            cells <= next[14:0]; n <= n + 4'd1;
            if (sync) begin
                n <= '0;
                marks <= marks == 0 || !whole || !sync_a1 ? 2'(sync_a1) : marks == 2'd3 ? 2'd3 : marks + 2'd1;
            end else if (whole) marks <= '0;
            if (sync || whole) byte_data <= value;
            if (whole && !sync) crc <= crc_next;

            case (state)
                // The byte after three sync marks says what follows.
                SEARCH: if (whole && !sync && marks == 2'd3 && value[7:2] == 6'h3f) begin
                    state <= IDS; count <= '0; crc <= crc_byte(AFTER_SYNC, value);
                end
                IDS: if (whole) begin
                    count <= count + 11'd1;
                    byte_valid <= op_q == ID;
                    case (count[2:0])
                        3'd0: id_c <= value;
                        3'd1: id_h <= value;
                        3'd2: id_r <= value;
                        3'd3: id_n <= value;
                        default: ;
                    endcase
                    if (count[2:0] == 3'd5) begin
                        state <= SEARCH; count <= '0;
                        if (op_q == ID) begin
                            state <= IDLE; done <= 1'b1; crc_error <= crc_next != 0;
                        end else if (id_c == want_c && (op_q == FIND || id_r == want_r)) begin
                            crc_error <= crc_next != 0;
                            if (crc_next == 0) begin
                                state <= op_q == FIND ? IDLE : GAP; done <= op_q == FIND;
                            end
                        end
                    end
                end
                // The first sync mark of the data ends 28 to 43 bytes after the ID.
                GAP: begin
                    count <= count + 11'd1;                       // in cells
                    if (whole && !sync && marks == 2'd3) begin
                        state <= value[7:2] == 6'h3e ? DATA : SEARCH;
                        deleted <= !value[1]; crc <= crc_byte(AFTER_SYNC, value);
                        count <= 11'd128 << id_n[1:0];
                    end else if (count == 11'd751) state <= SEARCH;
                end
                DATA: if (whole) begin
                    byte_valid <= 1'b1; count <= count - 11'd1;
                    if (count == 11'd1) state <= CRC;
                end
                CRC: if (whole) begin
                    count <= 11'd1;
                    if (count == 11'd1) begin
                        state <= IDLE; done <= 1'b1; crc_error <= crc_next != 0;
                    end
                end
                ALL: byte_valid <= sync || whole;
                default: ;
            endcase
        end
        if (hole) begin
            if (state == HOLE) begin state <= ALL; n <= '0; end
            if (state == ALL) begin state <= IDLE; done <= 1'b1; end
            if (state == SEARCH || state == IDS || state == GAP) begin
                holes <= holes + 3'd1;
                if (holes == 3'd4) begin state <= IDLE; done <= 1'b1; not_found <= 1'b1; end
            end
        end
        if (start) begin
            state <= op == TRACK ? HOLE : SEARCH; op_q <= op;
            {not_found, crc_error, deleted, holes, marks} <= '0;
        end
        if (rst || cancel) begin state <= IDLE; done <= 1'b0; byte_valid <= 1'b0; end
        if (rst) {cells, n, marks, crc, count, holes, op_q, byte_data, not_found, crc_error, deleted,
                  id_c, id_h, id_r, id_n} <= '0;
    end
endmodule
