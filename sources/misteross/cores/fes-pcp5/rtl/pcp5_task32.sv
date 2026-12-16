// SPDX-License-Identifier: MIT
// Memory phase of a JMP between 32-bit protected tasks. The caller validates
// and installs the incoming segment caches under the incoming paging context.
// The incoming general registers go to the caller's staging store as they
// are read: load_gpr writes mem_rdata to register load_gpr_index.
module pcp5_task32 (
    input logic clk, reset, start, paging,
    output logic ready, done, fault,
    output logic [4:0] fault_vector,
    output logic [31:0] fault_error,
    input logic [1:0] cpl,
    input logic [31:0] gdtr_base,
    input logic [15:0] gdtr_limit, old_tr, target_tr,
    input logic old_tr_valid, old_tr_is_32,
    input logic [31:0] old_base, old_limit,
    input logic [63:0] target_descriptor,
    input logic [31:0] return_eip, old_flags,
    input logic [5:0][15:0] old_segments,
    output logic [2:0] save_reg,
    input logic [31:0] save_value,
    output logic load_gpr,
    output logic [2:0] load_gpr_index,
    output logic [31:0] new_base, new_limit, new_cr3, new_eip, new_flags,
    output logic [6:0][15:0] new_segments,
    output logic trap_after_switch,
    output logic mem_valid, mem_write, mem_lock,
    output logic [31:0] mem_addr, mem_wdata,
    output logic [3:0] mem_be,
    output logic [6:0] mem_span,
    input logic mem_ready, mem_fault,
    input logic [31:0] mem_rdata, mem_fault_error
);
    typedef enum logic [2:0] {IDLE, PROBE_NEW, GET_OLD_DESC, CLEAR_OLD_BUSY,
                              SAVE_TASK, LOAD_TASK, SET_NEW_BUSY} phase_t;
    phase_t phase;
    logic [4:0] field;
    logic [31:0] old_high;

    wire [7:0] access_byte = target_descriptor[47:40];
    wire [19:0] limit20 = {target_descriptor[51:48],target_descriptor[15:0]};
    wire [15:0] old_offset = {old_tr[15:3],3'b000};
    wire [15:0] new_offset = {target_tr[15:3],3'b000};
    wire [31:0] old_error = {16'd0,old_tr[15:2],2'd0};
    wire [31:0] new_error = {16'd0,target_tr[15:2],2'd0};
    wire [31:0] task_slot = {25'd0,field,2'b00};
    wire [2:0] save_index = field[2:0] - 3'd2;
    wire [2:0] load_index = field[2:0] - 3'd3;
    assign new_base = {target_descriptor[63:56],target_descriptor[39:16]};
    assign new_limit = target_descriptor[55] ? {limit20,12'hfff} : {12'd0,limit20};
    assign save_reg = save_index;
    assign load_gpr = !reset && phase == LOAD_TASK && mem_ready && !mem_fault && field >= 3 && field < 11;
    assign load_gpr_index = load_index;
    assign ready = phase == IDLE && !reset;
    assign mem_valid = phase != IDLE && !reset;
    assign mem_lock = mem_valid;
    assign mem_write = phase inside {CLEAR_OLD_BUSY,SAVE_TASK,SET_NEW_BUSY};
    always_comb begin
        mem_addr = gdtr_base + {16'd0,old_offset} + 32'd4;
        mem_wdata = old_high & ~32'h00000200;
        mem_be = 4'hf;
        mem_span = 0;
        case (phase)
            PROBE_NEW: begin
                mem_addr = new_base;
                mem_span = 7'd104; // Check both ends of the incoming TSS.
            end
            SAVE_TASK: begin
                mem_addr = old_base + 32'h20 + task_slot;
                if (field == 0) mem_span = 7'd62; // Through the last saved selector.
                if (field == 0) mem_wdata = return_eip;
                else if (field == 1) mem_wdata = old_flags;
                else if (field < 10) mem_wdata = save_value;
                else begin
                    mem_be = 4'h3;
                    mem_wdata = {16'd0,old_segments[save_index]};
                end
            end
            LOAD_TASK: begin
                mem_addr = new_base + 32'h1c + task_slot;
                if (field >= 11) mem_be = 4'h3;
            end
            SET_NEW_BUSY: begin
                mem_addr = gdtr_base + {16'd0,new_offset} + 32'd4;
                mem_wdata = target_descriptor[63:32] | 32'h00000200;
            end
            default: ;
        endcase
    end

    task automatic fail(input logic [4:0] vector, input logic [31:0] code);
        fault <= 1;
        fault_vector <= vector;
        fault_error <= code;
        done <= 1;
        phase <= IDLE;
    endtask

    always_ff @(posedge clk) begin
        done <= 0;
        if (reset) begin
            phase <= IDLE;
            fault <= 0;
        end else if (mem_valid && mem_ready && mem_fault) fail(14,mem_fault_error);
        else case (phase)
            IDLE: if (start) begin
                fault <= 0;
                new_cr3 <= 0;
                if (target_tr[15:2]==0 || target_tr[2] || (new_offset|16'd7)>gdtr_limit ||
                    access_byte[4:0]!=5'h09 || access_byte[6:5]<cpl || access_byte[6:5]<target_tr[1:0])
                    fail(13,new_error);
                else if (!access_byte[7]) fail(11,new_error);
                else if (new_limit < 32'h67) fail(10,new_error);
                else if (!old_tr_valid || !old_tr_is_32 || old_tr[15:2]==0 || old_tr[2] || old_limit < 32'h5f ||
                         (old_offset|16'd7)>gdtr_limit) fail(10,old_error);
                else phase <= paging ? PROBE_NEW : GET_OLD_DESC;
            end
            PROBE_NEW: if (mem_ready) phase <= GET_OLD_DESC;
            GET_OLD_DESC: if (mem_ready) begin
                old_high <= mem_rdata;
                phase <= CLEAR_OLD_BUSY;
            end
            CLEAR_OLD_BUSY: if (mem_ready) begin
                field <= 0;
                phase <= SAVE_TASK;
            end
            SAVE_TASK: if (mem_ready) begin
                if (field == 15) begin
                    field <= paging ? 5'd0 : 5'd1;
                    phase <= LOAD_TASK;
                end else field <= field+1'b1;
            end
            LOAD_TASK: if (mem_ready) begin
                if (field == 0) new_cr3 <= mem_rdata;
                else if (field == 1) new_eip <= mem_rdata;
                else if (field == 2) new_flags <= mem_rdata;
                // Fields 3 to 10 are the general registers: load_gpr.
                else if (field >= 11 && field < 18) new_segments[load_index] <= mem_rdata[15:0];
                else if (field >= 18) begin
                    trap_after_switch <= mem_rdata[0];
                    phase <= SET_NEW_BUSY;
                end
                field <= field+1'b1;
            end
            SET_NEW_BUSY: if (mem_ready) begin
                done <= 1;
                phase <= IDLE;
            end
            default: phase <= IDLE;
        endcase
    end
endmodule
