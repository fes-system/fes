// SPDX-License-Identifier: GPL-2.0-or-later
// FES NMOS 6502. Each RDY edge issues AB/WE/DO and consumes DI from
// the previous enabled bus cycle. Dummy accesses are visible to peripherals.
module cpu6502 #(
    parameter ENABLE_SO = 0,
    parameter ENABLE_SO_CLV_INHIBIT = 0
)(
    input wire clk, reset, RDY, IRQ, NMI, SO,
    input wire [7:0] DI,
    output reg [15:0] AB,
    output reg [7:0] DO,
    output reg WE
);
    // DECODE and the register order are also observed by machine benches.
    localparam [5:0] RESET_LO=0, VECTOR_HI=1, TARGET=2, FETCH=3,
        OPERAND=4, ABS_HI=5, INDEX_FIX=6, POINTER_HI=8,
        INDIRECT=9, EXEC=11, DECODE=12, OLD_WRITE=13,
        NEW_WRITE=14, BRANCH=15, BRANCH_FIX=16, JMP_HI=18,
        PUSH=19, PULL_DUMMY=20, PULL=21, RETURN_LO=22, RETURN_HI=23,
        RTS_DUMMY=24, JSR_DUMMY=25, SAVE_HI=26, SAVE_LO=27,
        JSR_HI=28, SAVE_P=29, VECTOR_LO=30, ZP_INDEX=31, JAM=32,
        JAM_START=33, JAM_LO=34, JAM_REPEAT=35, RESET_STACK=36;
    reg [5:0] state, next_state;
    reg [7:0] A, S, X, Y;
`ifdef FES_SIMULATION
    wire [7:0] AXYS [0:3];
    assign AXYS[0] = A;
    assign AXYS[1] = S;
    assign AXYS[2] = X;
    assign AXYS[3] = Y;
`endif
    reg [15:0] PC, address, next_pc, next_address;
    reg [7:0] op, low, modified;
    reg N,V,D,I,Z,C;
    reg previous_nmi, pending_nmi, poll_nmi, poll_irq, hardware_entry;
    reg previous_so;
    // Drive BYTE READY is published after Phi2. CLV wins through the
    // first publication after the following opcode enters decode.
    reg [2:0] inhibit_so;
    wire nmi_edge = NMI && !previous_nmi;
    wire take_interrupt = poll_nmi || poll_irq;
    // The status push is the last cycle that can redirect IRQ or BRK.
    // Keep an independent second NMI pending if already entering NMI.
    wire redirect_nmi = state == SAVE_P && address == 16'hfffe &&
                        (pending_nmi || nmi_edge);
    wire clv = state == DECODE && DI == 8'hb8 && !take_interrupt;
    wire [7:0] status = {N,V,1'b1,!hardware_entry,D,I,Z,C};
    wire [15:0] stack = {8'h01,S};
    wire [15:0] increment = PC + 16'd1;
    wire [15:0] relative = PC + {{8{DI[7]}},DI};

    // Regular opcode matrix: aaa selects the operation, bbb the mode.
    // Group 11 combines a memory modification with a group 01 ALU op.
    wire [2:0] family = op[7:5];
    wire [2:0] mode = op[4:2];
    // AHX, TAS, SHY and SHX gate the register byte with the original
    // high byte plus one. On page carry the data also drives A15..8.
    wire masked_store = op == 8'h93 || op == 8'h9b || op == 8'h9c ||
                        op == 8'h9e || op == 8'h9f;
    wire [7:0] masked_source = op == 8'h9c ? Y : op == 8'h9e ? X : A & X;
    wire [7:0] masked_byte = masked_source & (DI + 8'd1);
    reg [7:0] masked_latch;
    wire store = family == 4 && (op[1:0] != 0 || op == 8'h84 ||
                                 op == 8'h8c || op == 8'h94 || op == 8'h9c);
    wire rmw = op[1] && family != 4 && family != 5;
    wire use_y = (mode == 6) || (op[1] && (family == 4 || family == 5));
    wire [7:0] index_byte = use_y ? Y : X;
    wire [8:0] indexed = {1'b0,low} + {1'b0,(state == INDIRECT ? Y : index_byte)};
    wire [15:0] effective = {DI + {7'd0,indexed[8]},indexed[7:0]};
    wire [7:0] store_data = masked_store ? masked_latch :
                            op[1:0] == 3 ? A & X :
                            op[1] ? X : op[0] ? A : Y;
    // ARR sets N/Z/V from the rotated byte before decimal correction.
    wire [7:0] and_byte = A & DI;
    wire [7:0] rotated = {C,and_byte[7:1]};
    wire adjust_low = and_byte[3:0] >= 5;
    wire adjust_high = and_byte[7:4] >= 5;
    wire [7:0] decimal_arr = {rotated[7:4] + (adjust_high ? 4'd6 : 4'd0),
                              rotated[3:0] + (adjust_low ? 4'd6 : 4'd0)};
    // ANE and LXA use the deterministic mask of the NMOS reference set.
    wire [7:0] unstable_immediate = (A | 8'hee) & DI;

    wire [3:0] branch_flags = {N,V,C,Z};
    wire branch_taken = branch_flags[3-op[7:6]] == op[5];

    function [7:0] change;
        input [2:0] kind;
        input [7:0] value;
        input carry;
        begin
            case (kind)
                0: change = {value[6:0],1'b0};
                1: change = {value[6:0],carry};
                2: change = {1'b0,value[7:1]};
                3: change = {carry,value[7:1]};
                6: change = value - 8'd1;
                default: change = value + 8'd1;
            endcase
        end
    endfunction
    wire [7:0] changed = change(family, DI, C);
    wire [7:0] operand = state == NEW_WRITE ? modified : DI;
    wire [7:0] sum;
    wire sum_n, sum_v, sum_z, sum_c;
    cpu6502_alu arithmetic(.a(A), .b(operand), .carry(C), .subtract(family == 7),
        .decimal_mode(D), .result(sum), .n(sum_n), .v(sum_v), .z(sum_z), .c(sum_c));

    // The address for an unindexed zero-page or absolute access is
    // available with its last operand byte. Indexed writes always spend
    // the correction cycle, even if the high byte is unchanged.
    task access_memory;
        input [15:0] location;
        begin
            AB = location;
            next_address = location;
            WE = store;
            DO = store_data;
            next_state = store ? FETCH : rmw ? OLD_WRITE : EXEC;
        end
    endtask
    always @* begin
        next_pc = PC;
        next_address = address;
        AB = PC;
        WE = 0;
        DO = 0;
        next_state = FETCH;
        case (state)
            // Reset performs the three interrupt stack cycles as reads.
            RESET_STACK: begin
                AB = {8'h01,S};
                next_state = S == 8'hfe ? RESET_LO : RESET_STACK;
            end
            RESET_LO: begin AB = 16'hfffc; next_address = 16'hfffd; next_state = VECTOR_HI; end
            VECTOR_HI: begin AB = address; next_state = TARGET; end
            TARGET: begin AB = {DI,low}; next_pc = {DI,low} + 1'b1; next_state = DECODE; end
            FETCH, EXEC: begin next_pc = increment; next_state = DECODE; end
            DECODE: begin
                if (take_interrupt || DI == 0) begin
                    next_pc = take_interrupt ? PC - 16'd1 : increment;
                    next_address = poll_nmi ? 16'hfffa : 16'hfffe;
                    next_state = SAVE_HI;
                end else if (DI == 8'h08 || DI == 8'h48) next_state = PUSH;
                else if (DI == 8'h28 || DI == 8'h68 || DI == 8'h40 || DI == 8'h60)
                    next_state = PULL_DUMMY;
                else if (DI == 8'h20) begin next_pc = increment; next_state = JSR_DUMMY; end
                else if (DI[3:0] == 2 && (!DI[7] || DI[4])) next_state = JAM_START;
                else if (DI[3:0] == 8 || DI[3:0] == 10) next_state = FETCH;
                else begin
                    next_pc = increment;
                    if (DI[4:0] == 5'h10) next_state = BRANCH;
                    else if (DI[4:0] == 9 || DI[4:0] == 11 ||
                             (DI[4:2] == 0 && !DI[0])) next_state = EXEC;
                    else next_state = OPERAND;
                end
            end
            OPERAND: case (mode)
                0,5: begin AB = {8'd0,DI}; next_state = ZP_INDEX; end
                1: access_memory({8'd0,DI});
                4: begin AB = {8'd0,DI}; next_state = POINTER_HI; next_address = {8'd0,DI}; end
                default: begin next_pc = increment; next_state = ABS_HI; end
            endcase
            ZP_INDEX: begin
                if (mode == 0) begin
                    AB = {8'd0,low + X}; next_address = {8'd0,low + X}; next_state = POINTER_HI;
                end else access_memory({8'd0,low + index_byte});
            end
            POINTER_HI: begin AB = {8'd0,address[7:0]+8'd1}; next_state = INDIRECT; end
            ABS_HI, INDIRECT: begin
                if (op == 8'h4c) begin
                    AB = {DI,low}; next_pc = {DI,low} + 1'b1; next_state = DECODE;
                end else if (op == 8'h6c) begin
                    AB = {DI,low}; next_address = {DI,low}; next_state = JMP_HI;
                end else if (mode == 3 || mode == 0) access_memory({DI,low});
                else begin
                    AB = {DI,indexed[7:0]};
                    next_address = masked_store && indexed[8] ?
                                   {masked_byte,indexed[7:0]} : effective;
                    next_state = (indexed[8] || store || rmw) ? INDEX_FIX : EXEC;
                end
            end
            INDEX_FIX: access_memory(address);
            JMP_HI: begin AB = {address[15:8],address[7:0]+8'd1}; next_state = TARGET; end
            OLD_WRITE: begin AB = address; WE = 1; DO = DI; next_state = NEW_WRITE; end
            NEW_WRITE: begin AB = address; WE = 1; DO = modified; end
            BRANCH: begin
                if (!branch_taken) begin next_pc = increment; next_state = DECODE; end
                else begin
                    next_pc = relative;
                    next_address = {PC[15:8],relative[7:0]};
                    if (PC[15:8] != relative[15:8]) next_state = BRANCH_FIX;
                end
            end
            BRANCH_FIX: AB = address;
            PUSH: begin AB = stack; WE = 1; DO = op[6] ? A : status; end
            PULL_DUMMY: begin AB = stack; next_state = PULL; end
            PULL: begin
                AB = stack;
                case (op)
                    8'h40: next_state = RETURN_LO;
                    8'h60: next_state = RETURN_HI;
                    default: next_state = EXEC;
                endcase
            end
            RETURN_LO: begin AB = stack; next_state = RETURN_HI; end
            RETURN_HI: begin AB = stack; next_state = op == 8'h60 ? RTS_DUMMY : TARGET; end
            RTS_DUMMY: begin AB = {DI,low}; next_pc = {DI,low} + 1'b1; end
            JSR_DUMMY: begin AB = stack; next_state = SAVE_HI; end
            SAVE_HI: begin AB = stack; DO = PC[15:8]; WE = 1; next_state = SAVE_LO; end
            SAVE_LO: begin
                AB = stack; DO = PC[7:0]; WE = 1;
                next_state = op == 8'h20 ? JSR_HI : SAVE_P;
            end
            JSR_HI: next_state = TARGET;
            SAVE_P: begin
                AB = stack; DO = status; WE = 1;
                if (redirect_nmi) next_address = 16'hfffa;
                next_state = VECTOR_LO;
            end
            VECTOR_LO: begin AB = address; next_address = address + 1'b1; next_state = VECTOR_HI; end
            JAM_START: begin AB = 16'hffff; next_state = JAM_LO; end
            JAM_LO: begin AB = 16'hfffe; next_state = JAM_REPEAT; end
            JAM_REPEAT: begin AB = 16'hfffe; next_state = JAM; end
            default: begin AB = 16'hffff; next_state = JAM; end
        endcase
    end

    task flags;
        input [7:0] value;
        begin N <= value[7]; Z <= value == 0; end
    endtask
    task load_reg;
        input [1:0] dest;
        input [7:0] value;
        begin
            case (dest)
                2: X <= value;
                3: Y <= value;
                default: A <= value;
            endcase
            flags(value);
        end
    endtask
    task compare;
        input [7:0] lhs, rhs;
        begin flags(lhs-rhs); C <= lhs >= rhs; end
    endtask
    task restore_status;
        input [7:0] value;
        begin {N,V,D,I,Z,C} <= {value[7:6],value[3:0]}; end
    endtask

    // Poll on the last bus cycle before the next opcode fetch. A taken
    // branch only polls again if it must correct the target page.
    always @(posedge clk) begin
        previous_nmi <= NMI;
        previous_so <= SO;
        if (reset) begin
            state <= RESET_STACK;
            PC <= 0;
            A <= 0;
            S <= 0;
            X <= 0;
            Y <= 0;
            {N,V,D,I,Z,C} <= 6'b000100;
            pending_nmi <= 0;
            poll_nmi <= 0;
            poll_irq <= 0;
            hardware_entry <= 0;
            inhibit_so <= 0;
        end else begin
            if (nmi_edge) pending_nmi <= 1;
            if (ENABLE_SO && previous_so && !SO && inhibit_so == 0) V <= 1;
            if (RDY) begin
                if (redirect_nmi) pending_nmi <= 0;
                state <= next_state;
                PC <= next_pc;
                address <= next_address;
                inhibit_so <= {inhibit_so[1:0], ENABLE_SO_CLV_INHIBIT && clv};
                if (state != BRANCH && state != FETCH && state != EXEC &&
                    state != TARGET && !(state == ABS_HI && op == 8'h4c)) begin
                    // Edges after vector selection wait for the first
                    // handler instruction's poll, avoiding an extra frame.
                    poll_nmi <= state != VECTOR_HI && (pending_nmi || nmi_edge);
                    poll_irq <= IRQ && !I;
                end
                case (state)
                    RESET_STACK: S <= S - 1'b1;
                    VECTOR_HI, OPERAND, POINTER_HI, JMP_HI, JSR_DUMMY, RETURN_HI: low <= DI;
                    DECODE: begin
                        op <= take_interrupt ? 8'd0 : DI;
                        hardware_entry <= take_interrupt;
                        if (poll_nmi) pending_nmi <= nmi_edge;
                        if (!take_interrupt) case (DI)
                            8'h18,8'h38: C <= DI[5];
                            8'h58,8'h78: I <= DI[5];
                            8'hd8,8'hf8: D <= DI[5];
                            8'hb8: V <= 0;
                            8'h88: load_reg(3,Y-8'd1);
                            8'hc8: load_reg(3,Y+8'd1);
                            8'hca: load_reg(2,X-8'd1);
                            8'he8: load_reg(2,X+8'd1);
                            8'h8a: load_reg(0,X);
                            8'h98: load_reg(0,Y);
                            8'ha8: load_reg(3,A);
                            8'haa: load_reg(2,A);
                            8'hba: load_reg(2,S);
                            8'h9a: S <= X;
                            8'h0a,8'h2a,8'h4a,8'h6a: begin
                                load_reg(0,change(DI[7:5],A,C));
                                C <= DI[6] ? A[0] : A[7];
                            end
                            default: ;
                        endcase
                    end
                    PUSH, SAVE_HI, SAVE_LO, SAVE_P: begin
                        S <= S - 8'd1;
                        if (state == SAVE_P) I <= 1;
                    end
                    PULL_DUMMY: S <= S + 8'd1;
                    PULL: if (op == 8'h40 || op == 8'h60) S <= S + 8'd1;
                    RETURN_LO: begin restore_status(DI); S <= S + 8'd1; end
                    ABS_HI, INDIRECT: begin
                        if (masked_store) masked_latch <= masked_byte;
                        if (op == 8'h9b) S <= A & X;
                    end
                    OLD_WRITE: begin
                        modified <= changed;
                        if (family < 4) C <= family[1] ? DI[0] : DI[7];
                    end
                    EXEC, NEW_WRITE: begin
                        if (state == NEW_WRITE && !op[0]) flags(modified);
                        else if (op[0] && (op[4:0] != 5'h0b || op == 8'heb) &&
                                 op != 8'hbb) begin
                            case (family)
                                0: load_reg(0,A | operand);
                                1: load_reg(0,A & operand);
                                2: load_reg(0,A ^ operand);
                                3,7: begin
                                    A <= sum;
                                    {N,V,Z,C} <= {sum_n,sum_v,sum_z,sum_c};
                                end
                                5: begin
                                    load_reg(0,operand);
                                    if (op[1]) X <= operand;
                                end
                                6: compare(A,operand);
                                default: ;
                            endcase
                        end else case (op)
                            8'h28: restore_status(DI);
                            8'h68: load_reg(0,DI);
                            8'h24,8'h2c: begin N <= DI[7]; V <= DI[6]; Z <= (A & DI) == 0; end
                            8'ha0,8'ha4,8'hac,8'hb4,8'hbc: load_reg(3,DI);
                            8'ha2,8'ha6,8'hae,8'hb6,8'hbe: load_reg(2,DI);
                            8'hc0,8'hc4,8'hcc: compare(Y,DI);
                            8'he0,8'he4,8'hec: compare(X,DI);
                            8'h6b: begin
                                A <= D ? decimal_arr : rotated;
                                flags(rotated);
                                V <= rotated[6] ^ rotated[5];
                                C <= D ? adjust_high : rotated[6];
                            end
                            8'h8b: load_reg(0,unstable_immediate & X);
                            8'hab: begin load_reg(0,unstable_immediate); X <= unstable_immediate; end
                            8'hbb: begin load_reg(0,S & DI); X <= S & DI; S <= S & DI; end
                            8'hcb: begin load_reg(2,(A & X)-DI); C <= (A & X) >= DI; end
                            8'h0b,8'h2b: begin load_reg(0,A & DI); C <= A[7] & DI[7]; end
                            8'h4b: begin load_reg(0,(A & DI)>>1); C <= A[0] & DI[0]; end
                            default: ;
                        endcase
                    end
                    default: ;
                endcase
            end
        end
    end
endmodule
