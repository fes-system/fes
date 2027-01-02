// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68EC020: bus controller.
//
// One bus cycle is three clocks, S0 to S5, and more while neither DSACK nor
// BERR answers. S0, S2 and S4 start at clk_en_p, S1, S3 and S5 at clk_en_n. A
// transfer takes as many cycles as the port width and the alignment ask for.
//
// The execution unit goes before the prefetch. A write is handed over and runs
// by itself; its bus error is kept in wr_fault until the execution unit looks.
module m68020_bus
    import m68020_pkg::*;
(
    input  logic        clk, rst, clk_en_p, clk_en_n,
    // Execution unit. Taken at a clk_en_p with avail high.
    input  logic        req, we, lock,
    input  logic        iack,           // AVEC counts as an answer
    input  logic [31:0] addr,
    input  logic [2:0]  nbytes,         // 1 to 4
    input  logic [31:0] wdata,          // right aligned
    input  logic [31:0] part,           // bytes that a read has already, right aligned
    input  logic [2:0]  fc,
    output logic        avail,
    input  logic        keep_going,     // also after a write that failed; otherwise nothing follows it
    output logic        done, err,      // a read ends at this clk_en_p
    output logic        extra,          // the read runs longer than three clocks
    output logic [31:0] rdata,          // right aligned
    output logic        autovec,        // AVEC ended the last cycle
    output logic        writing,        // a write is still on its way
    output logic [31:0] now_addr,       // the cycle that ends with done: its address and the bytes that were left
    output logic [2:0]  now_left,
    output logic [31:0] now_part,       // and those that it had read
    output logic        wr_fault,
    input  logic        wr_fault_clear,
    output logic [31:0] f_addr, f_data,
    output logic [2:0]  f_fc, f_left,
    // Prefetch: always one aligned long word.
    input  logic        if_req,
    input  logic [31:0] if_addr,
    input  logic [2:0]  if_fc,
    output logic        if_avail, if_done, if_err,
    // Pins.
    output logic [31:0] a,
    output logic [2:0]  pin_fc,
    output logic [1:0]  siz,
    output logic        as_n, ds_n, rw, rmc_n,
    output logic [31:0] d_out,
    output logic        d_oe, bus_oe,
    input  logic [31:0] d_in,
    input  logic [1:0]  dsack_n,
    input  logic        berr_n, halt_n, br_n, avec_n,
    output logic        bg_n
);
    typedef enum logic [1:0] {B_IDLE, B_ADDR, B_WAIT, B_DATA} state_t;
    state_t      state;
    logic        is_if, is_we, is_iack, fault, retry, hold_lock, granted;
    logic [2:0]  left;                  // bytes to go
    logic [31:0] w, acc, din_q;
    logic [1:0]  ack_q;
    logic [2:0]  clocks;

    // Bytes that this cycle moved, from the port's width and the address.
    logic [2:0] room, moved;
    always_comb begin
        case (ack_q)
            2'b00:   room = 3'd4 - {1'b0, a[1:0]};
            2'b01:   room = 3'd2 - {2'b00, a[0]};       // 16 bits: DSACK1 only
            default: room = 3'd1;
        endcase
        moved = left < room ? left : room;
    end
    // A read's bytes come in from the lanes of the port.
    logic [31:0] aligned, merged;
    always_comb begin
        case (ack_q)
            2'b00:   aligned = din_q << {a[1:0], 3'b000};
            2'b01:   aligned = din_q << {a[0], 3'b000};
            default: aligned = din_q;
        endcase
        case (moved)
            3'd1:    merged = {acc[23:0], aligned[31:24]};
            3'd2:    merged = {acc[15:0], aligned[31:16]};
            3'd3:    merged = {acc[7:0], aligned[31:8]};
            default: merged = aligned;
        endcase
    end

    wire ends = state == B_DATA && clk_en_p;
    wire last = left == moved || fault;
    wire finish = ends && last && !retry;
    // The next cycle may follow at once, unless HALT or another master is in the way.
    wire open = (state == B_IDLE || (state == B_DATA && last && !retry)) && halt_n && !granted &&
                (br_n || hold_lock);
    assign avail    = open && (keep_going || !(wr_fault || (state == B_DATA && fault && is_we)));
    assign if_avail = open && !req && !hold_lock;
    assign done     = finish && !is_if && !is_we;
    assign err      = fault;
    assign now_addr = a;
    assign now_left = left;
    assign now_part = acc;
    assign if_done  = finish && is_if;
    assign if_err   = fault;
    assign rdata    = merged;
    assign extra    = clocks > 3'd3;
    assign writing  = state != B_IDLE && is_we && !(finish && !fault);    // then wr_fault takes over
    assign bg_n     = !granted;
    assign bus_oe   = !granted;
    assign siz      = left[1:0];                        // 4 bytes: 00

    // Write data on the lanes: every port width finds its bytes.
    logic [31:0] lj;                                    // left aligned
    always_comb begin
        case (left)
            3'd1:    lj = {4{w[7:0]}};
            3'd2:    lj = {2{w[15:0]}};
            3'd3:    lj = {w[23:0], w[7:0]};
            default: lj = w;
        endcase
        case (a[1:0])
            2'd0:    d_out = lj;
            2'd1:    d_out = {lj[31:24], lj[31:8]};
            2'd2:    d_out = {2{lj[31:16]}};
            default: d_out = {4{lj[31:24]}};
        endcase
    end
    always_ff @(posedge clk)
        if (rst) begin
            state <= B_IDLE; {is_if, is_we, is_iack, fault, retry, hold_lock, granted, wr_fault, autovec} <= '0;
            left <= '0; w <= '0; acc <= '0; din_q <= '0; ack_q <= '1; clocks <= '0;
            a <= '0; pin_fc <= '0; f_addr <= '0; f_data <= '0; f_fc <= '0; f_left <= '0; {as_n, ds_n, rw, rmc_n} <= '1; d_oe <= 1'b0;
        end else begin
            if (wr_fault_clear && clk_en_p) wr_fault <= 1'b0;
            if (clk_en_n) begin
                case (state)
                    B_ADDR: begin as_n <= 1'b0; ds_n <= is_we; d_oe <= is_we; end           // S1
                    B_WAIT: begin                                                          // S3
                        ds_n <= 1'b0;
                        ack_q <= is_iack && !avec_n ? 2'b10 : dsack_n;
                        autovec <= is_iack && !avec_n;
                        fault <= !berr_n && halt_n; retry <= !berr_n && !halt_n;
                    end
                    B_DATA: begin                                                          // S5
                        as_n <= 1'b1; ds_n <= 1'b1; din_q <= d_in;
                        if (!berr_n) begin fault <= halt_n; retry <= !halt_n; end
                    end
                    default: ;
                endcase
            end
            if (clk_en_p) begin
                if (clocks != '1) clocks <= clocks + 3'd1;
                granted <= !br_n && (granted || state == B_IDLE) && !hold_lock;
                case (state)
                    B_ADDR: state <= B_WAIT;
                    B_WAIT: if (ack_q != 2'b11 || fault || retry) state <= B_DATA;
                    B_DATA: begin
                        state <= B_IDLE; d_oe <= 1'b0; ack_q <= 2'b11;
                        if (retry) begin                      // the same cycle again
                            if (berr_n && halt_n) begin state <= B_ADDR; retry <= 1'b0; end
                            else state <= B_DATA;
                        end else if (!last) begin
                            state <= B_ADDR; a <= a + {29'd0, moved}; left <= left - moved; acc <= merged;
                        end else if (fault && is_we) begin
                            wr_fault <= 1'b1; f_addr <= a; f_data <= w; f_fc <= pin_fc; f_left <= left;
                        end
                    end
                    default: ;
                endcase
                if (open && (req ? avail : if_req && !hold_lock)) begin
                    state <= B_ADDR; is_if <= !req; is_we <= req && we; is_iack <= req && iack; fault <= 1'b0; clocks <= 3'd1;
                    a <= req ? addr : if_addr; left <= req ? nbytes : 3'd4; w <= wdata; acc <= part;
                    pin_fc <= req ? fc : if_fc; rw <= !(req && we);
                    rmc_n <= !(req && lock);
                end else if (open && !hold_lock) begin rmc_n <= 1'b1; rw <= 1'b1; end
                // Between the read and the write of a locked pair nobody else gets in.
                hold_lock <= lock && (hold_lock || (avail && req));
            end
        end
endmodule
