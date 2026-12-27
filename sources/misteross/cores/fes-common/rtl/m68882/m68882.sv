// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68882: a floating-point coprocessor with the registers, instructions, exceptions and state
// frames of Motorola's MC68882. This file is its side of the dialogue with the processor;
// m68882_engine.sv does the arithmetic. README.md says how to connect it.
module m68882 (
    input  logic        clk,
    input  logic        rst,
    input  logic        cs,              // a bus cycle for this coprocessor; low for a clock between two
    input  logic        rw,              // 1 = read
    input  logic [4:0]  addr,            // the register; stable with rw and wdata while cs is high
    input  logic [31:0] wdata,           // a 32-bit port: the operand's first byte is on bits 31 to 24
    output logic [31:0] rdata,
    output logic        ready            // high from the clock after cs until it falls; rdata is valid
);
    localparam logic [2:0] K_REG = 3'd0, K_MEM = 3'd1, K_CONST = 3'd2, K_STORE = 3'd3, K_CLEAR = 3'd4;
    localparam logic [15:0] IDLE = 16'h1F38, NOT_READY = 16'h0138, INVALID = 16'h0238;
    // Response primitives. CA (come again), PC (pass the program counter), DR (to the processor).
    localparam logic [15:0] CA = 16'h8000, PC = 16'h4000, DR = 16'h2000, IA = 16'h0100, PF = 16'h0002;
    localparam logic [15:0] NULL_ = 16'h0800, BUSY = 16'h2400, TRANSFER = 16'h1000, REGISTER = 16'h0C00, LIST = 16'h0100,
                            PRE = 16'h1C00, MID = 16'h1D00;

    typedef enum logic [3:0] {
        D_IDLE,                          // nothing, or an operation without a dialogue
        D_REFUSED,                       // busy: the processor starts the instruction again
        D_PRE,                           // an exception in place of the instruction
        D_COND,                          // the result of a condition
        D_KREG, D_KDATA,                 // a data register, with the k-factor or the list
        D_CONVERT,                       // a store: the engine works
        D_ASK, D_DATA,                   // the operand
        D_LIST, D_MASK,                  // FMOVEM: the list, its registers
        D_STORED                         // a store is done and may have raised an exception
    } dialogue_t;

    dialogue_t   d;
    logic [15:0] cmd, fpcr;
    logic [31:0] fpsr, fpiar;
    logic [95:0] data;                   // the operand, or a register of FMOVEM
    logic [1:0]  words, at;              // its long words, and the next of them
    logic [2:0]  controls;
    logic [7:0]  list;
    logic [6:0]  kfactor;
    logic        ask_pc, truth, bad_format;
    logic        pending;                // an enabled exception that the processor has not heard of or acknowledged
    logic [7:0]  vector;
    logic        fresh;                  // no instruction since the reset: FSAVE gives a null frame
    logic [79:0] exceptional;
    logic [31:0] operand;                // the operand register, for the frame
    logic        saving, restoring;
    logic [3:0]  slot;
    logic [2:0]  opened;                 // FSAVEs that have the format word and nothing else yet. More than one if a
                                         // bus error came between the two and its handler saves the FPU, too

    // The engine.
    logic        go, stop, busy, done, set_cc, set_quotient, reg_we;
    logic [2:0]  kind, reg_sel;
    logic [3:0]  cc;
    logic [7:0]  quotient;
    logic [6:0]  exc;
    logic [95:0] result;
    logic [79:0] exceptional_e, reg_q, reg_d;
    logic        pick;                   // take reg_q into data
    m68882_engine engine (.clk, .rst(rst || stop), .start(go), .kind, .fmt(cmd[12:10]), .src(cmd[12:10]), .dst(cmd[9:7]), .opmode(cmd[6:0]),
        .operand(data), .kfactor, .prec(fpcr[7:6]), .mode(fpcr[5:4]), .en_snan(fpcr[14]), .en_operr(fpcr[13]), .en_dz(fpcr[10]),
        .busy, .done, .set_cc, .set_quotient, .cc, .quotient, .exc, .result, .exceptional(exceptional_e),
        .reg_sel, .reg_we, .reg_d, .reg_q);
    logic clearing;
    wire  working = busy || done || go || stop || clearing;

    // The first register of a list is that of its highest bit. A list in predecrement mode is written the other way round,
    // because the processor stores it from the highest address down.
    wire predecrement = !cmd[12];
    always_comb begin
        reg_sel = 3'd0;
        for (int i = 0; i < 8; i++) if (list[i]) reg_sel = predecrement ? 3'(i) : 3'(7 - i);
    end
    assign reg_d = {data[95:80], data[63:0]};

    // Exceptions: BSUN SNAN OPERR OVFL UNFL DZ INEX2 INEX1, in the order of their priority.
    wire [7:0] raised = fpsr[15:8] & fpcr[15:8];
    assign vector = raised[7] ? 8'd48 : raised[6] ? 8'd54 : raised[5] ? 8'd52 : raised[4] ? 8'd53 : raised[3] ? 8'd51 : raised[2] ? 8'd50 : 8'd49;
    wire trap = pending && raised != 0;
    wire enabled = fpcr[15:8] != 0;
    function automatic logic [7:0] accrued(input logic [7:0] old, input logic [7:0] e);
        accrued = old | {|e[7:5], e[4], e[3] && e[1], e[2], |{e[4], e[1:0]}, 3'd0};
    endfunction

    // A command.
    function automatic logic known(input logic [6:0] op);
        case (op) inside
            7'h00, 7'h01, 7'h02, 7'h03, 7'h04, 7'h06, 7'h08, 7'h09, 7'h0A, 7'h0C, 7'h0D, 7'h0E, 7'h0F, 7'h10, 7'h11, 7'h12,
            7'h14, 7'h15, 7'h16, 7'h18, 7'h19, 7'h1A, 7'h1C, 7'h1D, 7'h1E, 7'h1F, [7'h20:7'h28], [7'h30:7'h38], 7'h3A: known = 1'b1;
            default: known = 1'b0;
        endcase
    endfunction
    function automatic logic [1:0] long_words(input logic [2:0] f);
        long_words = f == 3'd5 ? 2'd2 : f == 3'd2 || f == 3'd3 || f == 3'd7 ? 2'd3 : 2'd1;
    endfunction
    function automatic logic [15:0] transfer(input logic [2:0] f, input logic out);   // for an operand of this format
        case (f)
            3'd0, 3'd1: transfer = out ? 16'h0104 : 16'h0504;     // data alterable or data
            3'd4:       transfer = out ? 16'h0102 : 16'h0502;
            3'd6:       transfer = out ? 16'h0101 : 16'h0501;
            3'd5:       transfer = out ? 16'h0208 : 16'h0608;     // memory alterable or memory
            default:    transfer = out ? 16'h020C : 16'h060C;
        endcase
        transfer = transfer | TRANSFER;
    endfunction

    // A condition.
    logic condition;
    always_comb begin
        logic cn, cz, cu;
        {cn, cz, cu} = {fpsr[27], fpsr[26], fpsr[24]};
        case (w[3:0])
            4'h0:    condition = 1'b0;
            4'h1:    condition = cz;
            4'h2:    condition = !(cu || cz || cn);
            4'h3:    condition = cz || !(cu || cn);
            4'h4:    condition = cn && !(cu || cz);
            4'h5:    condition = cz || (cn && !cu);
            4'h6:    condition = !(cu || cz);
            4'h7:    condition = !cu;
            4'h8:    condition = cu;
            4'h9:    condition = cu || cz;
            4'hA:    condition = cu || !(cn || cz);
            4'hB:    condition = cu || cz || !cn;
            4'hC:    condition = cu || (cn && !cz);
            4'hD:    condition = cu || cz || cn;
            4'hE:    condition = !cz;
            default: condition = 1'b1;
        endcase
    end

    // The response. A null primitive says if the coprocessor is still working.
    wire [2:0]  class_ = cmd[15:13];
    wire [1:0]  control_count = {1'b0, cmd[12]} + {1'b0, cmd[11]} + {1'b0, cmd[10]};
    wire [15:0] pass = ask_pc ? PC : 16'd0;
    logic [15:0] response;
    logic [7:0]  pre_vector;             // for D_PRE
    always_comb
        case (d)
            D_REFUSED: response = CA | BUSY;
            D_PRE:     response = PRE | pass | {8'd0, pre_vector};
            D_COND:    response = NULL_ | PF | {15'd0, truth};
            D_KREG:    response = CA | pass | REGISTER | {13'd0, cmd[6:4]};
            D_ASK:
                if (class_[2]) response = CA | TRANSFER | (cmd[13] ? DR : 16'd0) | {12'd0, control_count, 2'd0}
                                          | (control_count != 2'd1 ? (cmd[13] ? 16'h0200 : 16'h0600) : cmd[12:10] == 3'b001 ? (cmd[13] ? 16'h0300 : 16'h0700) : cmd[13] ? 16'h0100 : 16'h0500);
                else if (class_[0]) response = CA | DR | pass | transfer(cmd[12:10], 1'b1);
                else response = pass | transfer(cmd[12:10], 1'b0);
            D_LIST:    response = CA | LIST | (cmd[13] ? DR : 16'd0) | 16'd12;
            D_KDATA, D_CONVERT, D_DATA, D_MASK: response = CA | NULL_ | pass;
            D_STORED:  response = trap ? MID | {8'd0, vector} : NULL_ | PF;
            default:   response = NULL_ | pass | (working ? IA : PF);
        endcase

    // The state frame: 14 long words. The processor stores the last one first and loads them in order. The
    // dialogue is in the 32 bytes that belong to the coprocessor's inside, so a handler of a bus error can save it.
    // A bus error can even interrupt FSAVE or FRESTORE. `interrupted` is where, for the handler's frame, and comes last.
    localparam logic [6:0] MARK = 7'h55;
    logic [31:0] frame;
    wire [15:0] interrupted = opened > 3'd1 || saving || restoring ? {MARK, opened - 3'd1, saving, restoring, slot} : 16'hFFFF;
    wire writing = d == D_KDATA || (d == D_DATA && !cmd[13]) || (d == D_MASK && !cmd[13]);
    wire reading = (d == D_DATA || d == D_MASK) && cmd[13];
    wire [3:0] place = opened != 0 ? 4'd13 : slot;
    always_comb
        case (place)
            4'd0:    frame = {cmd, 16'hFFFF};
            4'd1:    frame = {d, words, at, ask_pc, truth, controls, 1'b0, kfactor, 3'd0, list};
            4'd2:    frame = data[95:64];
            4'd3:    frame = data[63:32];
            4'd4:    frame = data[31:0];
            4'd9:    frame = {exceptional[79:64], 16'd0};
            4'd10:   frame = exceptional[63:32];
            4'd11:   frame = exceptional[31:0];
            4'd12:   frame = operand;
            4'd13:   frame = {1'b0, reading ? 3'b110 : writing ? 3'b100 : 3'b111, !pending, 11'h7FF, interrupted};
            default: frame = '0;
        endcase

    // Bus cycles act once, in their first clock. A cycle for the operand register can't come before the
    // engine is ready: the response asked for it.
    logic cs_q;
    wire  first = cs && !cs_q;
    wire  write = first && !rw, read = first && rw;
    wire [15:0] w = addr[1] ? wdata[15:0] : wdata[31:16];
    wire  command = write && addr[4:1] == 4'h5, conditional = write && addr[4:1] == 4'h7;
    wire  moves = w[15:14] == 2'b11 || w[15:14] == 2'b10;       // FMOVEM and control registers report no exception
    wire  legal = w[15:13] == 3'd1 ? 1'b0 : w[15:13] == 3'd0 ? known(w[6:0]) : w[15:13] != 3'd2 || w[12:10] == 3'd7 || known(w[6:0]);

    task automatic start_engine(input logic [2:0] k); go <= 1'b1; kind <= k; endtask
    task automatic refuse(input logic [7:0] v, input logic with_pc); d <= D_PRE; pre_vector <= v; ask_pc <= with_pc; endtask

    always_ff @(posedge clk) begin
        cs_q <= cs; ready <= cs;
        go <= 1'b0; stop <= 1'b0; reg_we <= 1'b0; pick <= 1'b0;
        if (stop) begin clearing <= 1'b1; start_engine(K_CLEAR); end
        if (clearing && done) clearing <= 1'b0;

        // The end of an operation.
        if (done && !clearing && !stop) begin
            fpsr[15:8] <= {1'b0, exc}; fpsr[7:0] <= accrued(fpsr[7:0], {1'b0, exc});
            if (set_cc && kind != K_STORE) fpsr[27:24] <= cc;
            if (set_quotient && kind != K_STORE) fpsr[23:16] <= quotient;
            if (({1'b0, exc} & fpcr[15:8]) != 0) pending <= 1'b1;
            exceptional <= exceptional_e;
            if (kind == K_STORE) begin data <= result; d <= D_ASK; end
        end

        // FMOVEM: the next register.
        if (pick) begin data <= {reg_q[79:64], 16'd0, reg_q[63:0]}; list[predecrement ? reg_sel : 3'd7 - reg_sel] <= 1'b0; end
        if (reg_we) list[predecrement ? reg_sel : 3'd7 - reg_sel] <= 1'b0;

        if (command) begin
            fresh <= 1'b0; {opened, saving, restoring} <= '0;
            if (working) d <= D_REFUSED;
            else if (trap && !moves) refuse(vector, 1'b0);
            else if (!legal) refuse(8'd11, enabled);
            else begin
                cmd <= w; at <= 2'd0; ask_pc <= enabled && !w[15]; d <= D_IDLE;
                if (!moves) pending <= 1'b0;
                words <= long_words(w[12:10]); controls <= w[12:10]; list <= w[7:0]; kfactor <= w[6:0];
                case (w[15:13])
                    3'd0:       start_engine(K_REG);
                    3'd2:       if (w[12:10] == 3'd7) start_engine(K_CONST); else d <= D_ASK;
                    3'd3:       if (w[12:10] == 3'd7) d <= D_KREG; else begin d <= D_CONVERT; start_engine(K_STORE); end
                    3'd4, 3'd5: begin
                        // FPCR, FPSR, FPIAR, in this order. None of them is FPIAR.
                        words <= {1'b0, w[12]} + {1'b0, w[11]} + {1'b0, w[10]}; d <= D_ASK;
                        if (w[12:10] == 3'd0) begin controls <= 3'b001; cmd[10] <= 1'b1; words <= 2'd1; end
                        case (w[12:10])
                            3'b100:  data <= {16'd0, fpcr, 64'd0};
                            3'b010:  data <= {fpsr, 64'd0};
                            3'b110:  data <= {16'd0, fpcr, fpsr, 32'd0};
                            3'b101:  data <= {16'd0, fpcr, fpiar, 32'd0};
                            3'b011:  data <= {fpsr, fpiar, 32'd0};
                            3'b111:  data <= {16'd0, fpcr, fpsr, fpiar};
                            default: data <= {fpiar, 64'd0};
                        endcase
                    end
                    default: begin words <= 2'd3; d <= w[11] ? D_KREG : D_LIST; end
                endcase
            end
        end
        if (conditional) begin
            fresh <= 1'b0; {opened, saving, restoring} <= '0;
            if (working) d <= D_REFUSED;
            else if (trap) refuse(vector, 1'b0);
            else if (w[5]) refuse(8'd11, enabled);
            else begin
                ask_pc <= 1'b0; d <= D_COND; truth <= condition; pending <= 1'b0;
                if (w[4] && fpsr[24]) begin
                    fpsr[15] <= 1'b1; fpsr[7] <= 1'b1;
                    if (fpcr[15]) refuse(8'd48, 1'b1);
                end
            end
        end

        if (write && addr[4:1] == 4'h1) begin                   // control: an acknowledged exception, or an abort
            // The exception itself stays, as on the MC68882: its handler clears it with FSAVE and FRESTORE.
            if (d != D_STORED || w[0]) d <= D_IDLE;
            ask_pc <= 1'b0; {opened, saving, restoring} <= '0;
        end
        if (write && addr[4:2] == 3'h6) begin fpiar <= wdata; ask_pc <= 1'b0; end

        // FSAVE and FRESTORE.
        if (read && addr[4:1] == 4'h2 && !working) opened <= fresh ? 3'd0 : opened + 3'd1;
        if (write && addr[4:1] == 4'h3) begin
            bad_format <= !(w[15:8] == 8'd0 || w == IDLE);
            {opened, saving, restoring} <= '0;
            if (w[15:8] == 8'd0) begin
                stop <= 1'b1; fresh <= 1'b1; pending <= 1'b0; d <= D_IDLE; ask_pc <= 1'b0; fpcr <= '0; fpsr <= '0; fpiar <= '0;
            end else if (w == IDLE) begin
                restoring <= 1'b1; slot <= 4'd0; fresh <= 1'b0; d <= D_IDLE;
            end
        end

        // Operands.
        if (first && addr[4:2] == 3'h4) begin
            operand <= rw ? data[95:64] : wdata;
            if (saving || opened != 0) begin
                saving <= 1'b1; restoring <= 1'b0; opened <= '0; slot <= place - 4'd1; operand <= operand;
                if (place == 0) begin saving <= 1'b0; pending <= 1'b0; d <= D_IDLE; ask_pc <= 1'b0; end
            end else if (restoring) begin
                slot <= slot + 4'd1;
                case (slot)
                    4'd0:    cmd <= w;
                    4'd1:    begin
                        d <= dialogue_t'(wdata[31:28]); {words, at, ask_pc, truth, controls} <= wdata[27:19];
                        kfactor <= wdata[17:11]; list <= wdata[7:0];
                    end
                    4'd2:    data[95:64] <= wdata;
                    4'd3:    data[63:32] <= wdata;
                    4'd4:    data[31:0] <= wdata;
                    4'd9:    exceptional[79:64] <= w;
                    4'd10:   exceptional[63:32] <= wdata;
                    4'd11:   exceptional[31:0] <= wdata;
                    4'd12:   ;
                    4'd13:   begin
                        operand <= operand; pending <= !wdata[27]; restoring <= 1'b0;
                        if (wdata[15:9] == MARK) {opened, saving, restoring, slot} <= wdata[8:0];
                    end
                    default: ;
                endcase
            end else if (d == D_KDATA) begin
                kfactor <= wdata[6:0]; list <= wdata[7:0];
                if (class_ == 3'd3) begin d <= D_CONVERT; start_engine(K_STORE); end else d <= D_LIST;
            end else if (d == D_DATA || d == D_MASK) begin
                at <= at + 2'd1;
                if (rw) data <= data << 32;
                else case (at)
                    2'd0:    data[95:64] <= wdata;
                    2'd1:    data[63:32] <= wdata;
                    default: data[31:0] <= wdata;
                endcase
                if (at + 2'd1 == words) begin
                    at <= 2'd0;
                    if (d == D_MASK) begin
                        if (rw) pick <= list != 0; else reg_we <= 1'b1;
                        if (list == 0 || (!rw && (list & (list - 8'd1)) == 0)) d <= D_IDLE;
                    end else if (class_ == 3'd3) d <= D_STORED;
                    else begin d <= D_IDLE; if (class_ == 3'd2) start_engine(K_MEM); end
                end
                // A control register takes effect at once.
                if (d == D_DATA && class_ == 3'd4) begin
                    if (controls[2]) begin fpcr <= {wdata[15:4], 4'd0}; controls[2] <= 1'b0; end
                    else if (controls[1]) begin fpsr <= {4'd0, wdata[27:3], 3'd0}; controls[1] <= 1'b0; end
                    else fpiar <= wdata;
                end
            end
        end

        // Reading a response gives a request once.
        if (read && addr[4:1] == 4'h0)
            case (d)
                D_KREG:  d <= D_KDATA;
                D_ASK:   d <= D_DATA;
                D_LIST:  d <= D_MASK;
                default: ;
            endcase
        if (read && addr[4:1] == 4'hA) begin
            pick <= cmd[13] && list != 0;
            if (list == 0) d <= D_IDLE;
        end

        if (first) begin
            case (addr[4:1])
                4'h0:       rdata <= {2{response}};
                4'h2:       rdata <= {2{working ? NOT_READY : fresh ? 16'd0 : IDLE}};
                4'h3:       rdata <= {2{bad_format ? INVALID : fresh ? 16'd0 : IDLE}};
                4'h8, 4'h9: rdata <= saving || opened != 0 ? frame : data[95:64];
                4'hA:       rdata <= {2{list, 8'd0}};
                default:    rdata <= '1;
            endcase
        end

        if (rst) begin
            d <= D_IDLE; stop <= 1'b1; go <= 1'b0; clearing <= 1'b0; fresh <= 1'b1; pending <= 1'b0; ask_pc <= 1'b0; {opened, saving, restoring} <= '0;
            fpcr <= '0; fpsr <= '0; fpiar <= '0; cs_q <= 1'b0; ready <= 1'b0; bad_format <= 1'b0; exceptional <= '0;
        end
    end
endmodule
