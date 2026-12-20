// SPDX-License-Identifier: GPL-3.0-or-later
// The FMV board's memories in its region of the player's SDRAM: its ports
// (cdi_fmv_board's mem_*, the decoder's rd_* and wr_*, the window's win_rd_*)
// as one stream of halfword requests to cdi_memory's board port, the reads'
// words back to whoever asked, in order.
//
// The region, in halfwords (cdi_memory puts it in chip 1, after the ROM):
//   h000000-h07FFFF  the extension RAM (hD00000-hDFFFFF)
//   h080000-h0BFFFF  the board's RAM (hE80000-hEFFFFF)
//   h0C0000-h0CFFFF  the board's ROM (hE40000-hE5FFFF), loaded with the system ROM
//   h100000-h2BFFFF  the seven picture stores, h40000 halfwords each (STORE_BASE)
// A processor cycle's byte is the halfword's high byte at an even address,
// as the 68070 has it, and travels in bits 7-0 both ways.
//
// Order, when more than one asks: the processor's cycle (rare, and the
// MCD212's watchdog ends one after a line), then the window's burst (a line
// to fill in a line's time), then the decoder's read burst, then its
// write. A burst once granted is sent a halfword a clock as cdi_memory
// takes them. A processor cycle is acknowledged the clock after its write
// is taken or its word is back. A reset drops what is not yet sent; the
// words of reads already sent still come back to their owner, and a
// processor's read waits for its own word by its place in the order.
module cdi_fmv_memory (
    input  logic        clk,
    input  logic        reset,
    // The board. (The stores' addresses are in the region's 4M halfwords: their top bits are not looked at.)
    /* verilator lint_off UNUSEDSIGNAL */
    input  logic        mem_req,
    input  logic        mem_we,
    input  logic        mem_word,
    input  logic [23:0] mem_addr,
    input  logic [15:0] mem_wdata,
    output logic        mem_ack,
    output logic [15:0] mem_rdata,
    input  logic        rd_req,
    input  logic [23:0] rd_addr,
    input  logic [3:0]  rd_len,
    output logic        rd_ack,
    output logic        rd_valid,
    output logic [15:0] rd_data,
    input  logic        wr_req,
    input  logic [23:0] wr_addr,
    input  logic [15:0] wr_data,
    output logic        wr_ack,
    input  logic        win_rd_req,
    input  logic [23:0] win_rd_addr,
    input  logic [3:0]  win_rd_len,
    output logic        win_rd_ack,
    output logic        win_rd_valid,
    output logic [15:0] win_rd_data,
    /* verilator lint_on UNUSEDSIGNAL */
    // cdi_memory's board port.
    output logic        brd_valid,
    input  logic        brd_ready,
    output logic        brd_we,
    output logic [21:0] brd_addr,
    output logic [1:0]  brd_be,
    output logic [15:0] brd_wdata,
    input  logic        brd_rvalid,
    input  logic [15:0] brd_rdata
);
    localparam logic [1:0] O_CPU = 2'd0, O_WIN = 2'd1, O_DEC = 2'd2;

    // ---- The processor's cycle.
    // (P_REST: the clock after the acknowledge, when the request may still be up for the edge that took it)
    typedef enum logic [1:0] {P_IDLE, P_WAIT, P_ACK, P_REST} pstate_t;
    pstate_t     ps;
    wire  [21:0] cpu_at = mem_addr[23:20] == 4'hD ? {3'b000, mem_addr[19:1]} :
                          mem_addr[23:19] == 5'b11101 ? 22'h080000 + {4'd0, mem_addr[18:1]} :
                                                        22'h0C0000 + {5'd0, mem_addr[17:1]};
    logic [15:0] cpu_word;
    logic [5:0]  cpu_place;                  // its read's place in the order of words back
    assign mem_ack = ps == P_ACK;
    assign mem_rdata = cpu_word;

    // ---- The burst being sent.
    logic        b_on;
    logic [1:0]  b_owner;
    logic [21:0] b_at;
    logic [3:0]  b_left;

    // ---- What is sent this clock.
    wire cpu_go = !reset && ps == P_IDLE && mem_req && !b_on;
    wire win_go = !reset && !cpu_go && !b_on && win_rd_req && win_rd_len != 4'd0;
    wire dec_go = !reset && !cpu_go && !win_go && !b_on && rd_req && rd_len != 4'd0;
    wire wr_go  = !reset && !cpu_go && !win_go && !dec_go && !b_on && wr_req;
    always_comb begin
        brd_valid = 1'b0; brd_we = 1'b0; brd_addr = b_at; brd_be = 2'b11; brd_wdata = wr_data;
        if (b_on) brd_valid = 1'b1;
        else if (cpu_go) begin
            brd_valid = 1'b1; brd_we = mem_we; brd_addr = cpu_at;
            brd_be = mem_word || !mem_we ? 2'b11 : mem_addr[0] ? 2'b01 : 2'b10;
            brd_wdata = mem_word ? mem_wdata : {2{mem_wdata[7:0]}};
        end else if (wr_go) begin
            brd_valid = 1'b1; brd_we = 1'b1; brd_addr = wr_addr[21:0];
        end
        if (reset) brd_valid = 1'b0;
    end
    // A burst is granted at once (its words follow, whenever they come); its first halfword goes the clock after.
    assign win_rd_ack = win_go;
    assign rd_ack = dec_go;
    assign wr_ack = wr_go && brd_ready;
    wire sent = brd_valid && brd_ready;

    // ---- Whose each read's word is, in order.
    localparam int OD = 32;
    logic [1:0] owner [OD];
    // (not cleared by a reset, so the words of reads asked before one still find their owner)
    logic [5:0] o_in = 6'd0, o_out = 6'd0;
    wire  [1:0] o_head = owner[o_out[4:0]];
    assign win_rd_valid = brd_rvalid && o_head == O_WIN;
    assign rd_valid = brd_rvalid && o_head == O_DEC;
    assign win_rd_data = brd_rdata;
    assign rd_data = brd_rdata;

    always_ff @(posedge clk) begin
        if (sent && !brd_we) begin
            owner[o_in[4:0]] <= b_on ? b_owner : O_CPU;
            o_in <= o_in + 6'd1;
        end
        if (brd_rvalid) o_out <= o_out + 6'd1;
        if (win_go) begin b_on <= 1'b1; b_owner <= O_WIN; b_at <= win_rd_addr[21:0]; b_left <= win_rd_len; end
        else if (dec_go) begin b_on <= 1'b1; b_owner <= O_DEC; b_at <= rd_addr[21:0]; b_left <= rd_len; end
        else if (b_on && sent) begin
            b_at <= b_at + 22'd1; b_left <= b_left - 4'd1;
            if (b_left == 4'd1) b_on <= 1'b0;
        end
        unique case (ps)
            P_IDLE: if (cpu_go && brd_ready) begin ps <= mem_we ? P_ACK : P_WAIT; cpu_place <= o_in; end
            P_WAIT: if (brd_rvalid && o_out == cpu_place) begin
                cpu_word <= mem_word ? brd_rdata : {8'h00, mem_addr[0] ? brd_rdata[7:0] : brd_rdata[15:8]};
                ps <= P_ACK;
            end
            P_ACK: ps <= P_REST;
            P_REST: ps <= P_IDLE;
        endcase
        if (reset) begin ps <= P_IDLE; b_on <= 1'b0; cpu_word <= '0; end
    end
endmodule
