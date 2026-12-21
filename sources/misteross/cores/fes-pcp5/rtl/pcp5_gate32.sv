// SPDX-License-Identifier: MIT
// Protected interrupt/trap entry, IRET and far CALL through a 386 call gate,
// including the 386-format ring-0 stack. An IRETD at ring 0 whose EFLAGS image
// has VM set enters a virtual 8086 task; an event taken in one leaves it with
// the task's four data segments stacked above SS:ESP.
// The processor holds the architectural inputs stable until done and
// commits the returned CS, EIP, ESP and flags together. The selector checks
// go to the sequencer's descriptor unit, which is idle while a gate runs.
module pcp5_gate32 (
    input logic clk, reset, start, iret, iret_wide,
    // A far CALL whose selector named a system descriptor. The caller has
    // already read it; eip is the return offset.
    input logic call_gate,
    input logic [63:0] call_descriptor,
    input logic [15:0] call_selector,
    output logic ready, done, fault, unsupported,
    input logic [7:0] vector,
    input logic software, external_event, fault_event, push_error,
    input logic [31:0] error_code,
    input logic [1:0] cpl,
    input logic [31:0] eip, esp, eflags,
    input logic [15:0] cs, ss, tr,
    // The data segments a virtual 8086 task is interrupted with.
    input logic [15:0] es, ds, fs, gs,
    input logic tr_valid, tr_is_32,
    input logic [31:0] tr_base, tr_limit,
    input logic [31:0] ss_base, ss_limit,
    input logic ss_big, ss_expand_down,
    input logic [31:0] idtr_base,
    input logic [15:0] idtr_limit,
    output wire [31:0] next_eip, next_esp, next_flags, next_cs_base, next_cs_limit,
    output wire [15:0] next_cs, next_cs_ar,
    output logic change_stack,
    output wire [15:0] next_ss, next_ss_ar,
    output wire [31:0] next_ss_base, next_ss_limit,
    // v86_return: the returned CS, SS and next_es to next_gs are 8086
    // segments. v86_entry: the event left a virtual 8086 task, whose data
    // segments the handler starts without.
    output logic v86_return,
    output wire v86_entry,
    output wire [15:0] next_es, next_ds, next_fs, next_gs,
    output logic [4:0] fault_vector,
    output wire [31:0] fault_error,
    output logic mem_valid, mem_write, mem_user, mem_lock,
    output logic [31:0] mem_addr, mem_wdata,
    output logic [3:0] mem_be,
    input logic mem_ready, mem_fault,
    input logic [31:0] mem_rdata, mem_fault_error,
    // A request to the descriptor unit (pcp5_descriptor), and its answer.
    // desc_bus marks the clocks its memory requests are the gate's.
    output logic desc_start, desc_check_offset, desc_bus,
    output logic [2:0] desc_operation,
    output logic [15:0] desc_request,
    output logic [1:0] desc_cpl,
    output logic [31:0] desc_target_offset,
    input logic desc_ready, desc_done, desc_fault, desc_mem_valid, desc_mem_write, desc_mem_lock,
    input logic [4:0] desc_fault_vector,
    input logic [31:0] desc_fault_error, desc_mem_addr, desc_mem_wdata, desc_base, desc_limit,
    input logic [15:0] desc_selector, desc_ar,
    input logic [63:0] raw_descriptor,
    input logic [3:0] desc_mem_be
);
    typedef enum logic [4:0] {
        IDLE, IDT_LOW, IDT_HIGH, GATE_CHECK, READ_CS_RAW, CHECK_CS,
        WAIT_CS_RAW, WAIT_CS, PUSH_FRAME, POP_FRAME, RETURN_CHECK, TSS_ESP, TSS_SS, CHECK_SS, WAIT_SS, V86_POP
    } phase_t;
    phase_t phase;
    logic returning, wide_frame, trap_gate, extended_error, calling, from_v86;
    assign v86_entry = from_v86;
    logic [31:0] gate_low, gate_high, target_ip, popped_flags;
    logic [15:0] target_selector;
    logic [3:0] slot;
    logic [31:0] frame_sp;
    logic [15:0] saved_ss, fault_error_q;
    logic [15:0] cs_sel_q, cs_ar_q;
    logic [31:0] cs_base_q, cs_limit_q;
    assign fault_error = {16'd0, fault_error_q};
    assign next_eip = v86_return ? {16'd0, target_ip[15:0]} : target_ip;
    assign next_esp = v86_return ? gate_low : frame_sp;
    assign next_es = gate_high[15:0];
    assign next_ds = gate_high[31:16];
    assign next_fs = cs_base_q[15:0];
    assign next_gs = cs_base_q[31:16];
    assign next_cs = v86_return ? target_selector : cs_sel_q;
    assign next_cs_base = v86_return ? {12'd0, target_selector, 4'd0} : cs_base_q;
    assign next_cs_limit = v86_return ? 32'h0000_ffff : cs_limit_q;
    assign next_cs_ar = v86_return ? 16'h00f3 : cs_ar_q;
    assign next_ss = v86_return ? saved_ss : desc_selector;
    assign next_ss_ar = v86_return ? 16'h00f3 : desc_ar;
    assign next_ss_base = v86_return ? {12'd0, saved_ss, 4'd0} : desc_base;
    assign next_ss_limit = v86_return ? 32'h0000_ffff : desc_limit;
    wire new_stack_write = change_stack && !returning;
    wire [1:0] destination_cpl = change_stack ? (returning ? 2'd3 : 2'd0) : cpl;
    wire [15:0] gate_index = {5'd0,vector,3'b000};
    wire [31:0] idt_error = {21'd0,vector,2'b01,external_event};
    wire [7:0] gate_type = gate_high[15:8];
    wire idt_supported = gate_type[4:0] inside {5'h06,5'h07,5'h0e,5'h0f};
    wire gate_system = gate_type[4:0] inside {5'h05,5'h06,5'h07,5'h0e,5'h0f};

    wire frame_big = new_stack_write ? next_ss_ar[14] : ss_big;
    wire frame_down = new_stack_write ? next_ss_ar[2] : ss_expand_down;
    wire [31:0] frame_limit = new_stack_write ? next_ss_limit : ss_limit;
    wire [31:0] frame_offset = frame_big ? frame_sp : {16'd0,frame_sp[15:0]};
    // Outer IRETD reads the saved SS as a word; ESP follows its descriptor check.
    wire return_ss_word = returning && change_stack && slot==4;
    wire [32:0] frame_last = {1'b0,frame_offset} + (wide_frame && !return_ss_word ? 33'd3 : 33'd1);
    wire frame_in_bounds = !frame_last[32] && (frame_big || frame_last[31:16] == 16'd0);
    wire stack_allowed = frame_in_bounds &&
                         (frame_down ? (frame_offset > frame_limit) : (frame_last <= {1'b0,frame_limit}));
    wire stack_transfer = (phase == PUSH_FRAME || phase == POP_FRAME || phase == V86_POP) && stack_allowed;
    wire descriptor_selected = phase == WAIT_CS_RAW || phase == WAIT_CS || phase == WAIT_SS;
    // A call gate frame has no EFLAGS slot: SS, ESP, CS, EIP on a new
    // stack, or CS, EIP on the caller's stack.
    // A frame that leaves a virtual 8086 task starts with GS, FS, DS and ES.
    wire v86_segment_slot = new_stack_write && from_v86 && slot < 4'd4;
    wire [2:0] event_slot = new_stack_write && from_v86 ? 3'(slot - 4'd4) : slot[2:0];
    wire [2:0] frame_field = new_stack_write ? (calling && event_slot >= 3'd2 ? event_slot - 3'd1 : event_slot - 3'd2) :
                             calling ? event_slot + 3'd1 : event_slot;
    wire [31:0] call_error = {16'd0,call_selector[15:2],2'b00};
    // Check and issue each slot from the registered cursor. On an outer IRET,
    // read SS one slot beyond saved ESP, then step back after the selector read.
    wire [31:0] sp_delta = returning && !return_ss_word ? (wide_frame ? 32'd4 : 32'd2) :
                                                        (wide_frame ? -32'd4 : -32'd2);
    wire [31:0] following_sp = frame_sp + sp_delta;
    wire [31:0] iret_flag_mask = 32'h0025_4dd5 |
        (cpl <= eflags[13:12] ? 32'h200 : 32'd0) | (cpl == 0 ? 32'h0018_3000 : 32'd0);
    wire [31:0] return_flag_mask = wide_frame ? iret_flag_mask : {16'd0,iret_flag_mask[15:0]};
    assign next_flags = returning ? ((eflags & ~return_flag_mask) | (popped_flags & return_flag_mask) | (v86_return ? 32'h0002_0002 : 32'd2)) :
                        calling   ? eflags :
                                    (eflags & ~(trap_gate ? 32'h0003_4100 : 32'h0003_4300));

    assign desc_start = desc_ready && (phase == READ_CS_RAW || phase == CHECK_CS || phase == CHECK_SS);
    assign desc_operation = phase == READ_CS_RAW ? 3'd5 : phase == CHECK_SS ? 3'd1 : 3'd2;
    assign desc_request = phase == CHECK_SS ? saved_ss : returning ? target_selector : {target_selector[15:2],destination_cpl};
    assign desc_cpl = destination_cpl;
    assign desc_check_offset = !change_stack && (phase == CHECK_CS || phase == WAIT_CS);
    assign desc_target_offset = target_ip;
    assign desc_bus = descriptor_selected;

    assign ready = phase == IDLE && !reset;
    assign mem_valid = !reset && (descriptor_selected ? desc_mem_valid :
                       (phase == IDT_LOW || phase == IDT_HIGH || phase == TSS_ESP || phase == TSS_SS || stack_transfer));
    assign mem_write = descriptor_selected ? desc_mem_write : phase == PUSH_FRAME;
    assign mem_user = stack_transfer && !new_stack_write && cpl == 3;
    assign mem_lock = descriptor_selected && desc_mem_lock;
    assign mem_be = descriptor_selected ? desc_mem_be :
                    (phase == TSS_SS || (stack_transfer && (!wide_frame || return_ss_word))) ? 4'h3 : 4'hf;
    // One adder forms the gate's own addresses: a frame slot, a TSS field or
    // an IDT entry. The phase alone picks the base and the offset.
    wire frame_phase = phase == PUSH_FRAME || phase == POP_FRAME || phase == V86_POP;
    wire tss_phase = phase == TSS_ESP || phase == TSS_SS;
    wire [31:0] bus_base = frame_phase ? (new_stack_write ? next_ss_base : ss_base) : tss_phase ? tr_base : idtr_base;
    wire [31:0] bus_offset = frame_phase ? frame_offset : tss_phase ? (phase == TSS_SS ? 32'd8 : 32'd4) :
                             {16'd0,gate_index[15:3],phase == IDT_HIGH,2'b00};
    always_comb begin
        mem_addr = descriptor_selected ? desc_mem_addr : bus_base + bus_offset;
        mem_wdata = desc_mem_wdata;
        if (phase == PUSH_FRAME && v86_segment_slot) begin
            mem_wdata = {16'd0,slot[1] ? (slot[0] ? es : ds) : (slot[0] ? fs : gs)};
        end else if (phase == PUSH_FRAME) begin
            case (frame_field)
                6: mem_wdata = {16'd0,ss};
                7: mem_wdata = esp;
                0: mem_wdata = eflags | (fault_event ? 32'h0001_0000 : 32'd0);
                1: mem_wdata = {16'd0,cs};
                2: mem_wdata = eip;
                default: mem_wdata = error_code;
            endcase
        end
    end

    task automatic finish_fault(input logic [4:0] exception, input logic [31:0] code);
        fault <= 1;
        fault_vector <= exception;
        fault_error_q <= code[15:0];
        done <= 1;
        phase <= IDLE;
    endtask
    task automatic finish_unsupported();
        unsupported <= 1;
        done <= 1;
        phase <= IDLE;
    endtask

    always_ff @(posedge clk) begin
        done <= 0;
        if (reset) begin
            phase <= IDLE;
            fault <= 0;
            unsupported <= 0;
            from_v86 <= 0;
            v86_return <= 0;
        end else if (!descriptor_selected && mem_valid && mem_ready && mem_fault) begin
            finish_fault(14,mem_fault_error);
        end else case (phase)
            IDLE: if (start) begin
                change_stack <= 0;
                frame_sp <= esp;
                returning <= iret;
                from_v86 <= eflags[17] && !iret;
                v86_return <= 0;
                wide_frame <= iret_wide;
                fault <= 0;
                unsupported <= 0;
                slot <= 0;
                calling <= call_gate && !iret;
                if (call_gate && !iret) begin
                    gate_low <= call_descriptor[31:0];
                    gate_high <= call_descriptor[63:32];
                    phase <= GATE_CHECK;
                end
                else if (iret && eflags[14]) finish_unsupported(); // hardware task return
                else if (iret) phase <= POP_FRAME;
                else if ((gate_index | 16'h0007) > idtr_limit) finish_fault(13,idt_error);
                else phase <= IDT_LOW;
            end
            IDT_LOW: if (mem_ready) begin gate_low <= mem_rdata; phase <= IDT_HIGH; end
            IDT_HIGH: if (mem_ready) begin gate_high <= mem_rdata; phase <= GATE_CHECK; end
            GATE_CHECK: if (calling) begin
                // Only the zero-parameter 386 call gate is implemented. CALLs
                // to task gates, TSS descriptors or 286 gates stay at the CALL.
                if (gate_type[4:0] != 5'h0c) finish_unsupported();
                else if (gate_type[6:5] < cpl || gate_type[6:5] < call_selector[1:0]) finish_fault(13,call_error);
                else if (!gate_type[7]) finish_fault(11,call_error);
                else if (gate_high[4:0] != 0) finish_unsupported(); // parameter copy
                else begin
                    target_selector <= gate_low[31:16];
                    wide_frame <= 1;
                    target_ip <= {gate_high[31:16],gate_low[15:0]};
                    trap_gate <= 1;
                    extended_error <= 0;
                    phase <= READ_CS_RAW;
                end
            end else begin
                if (!gate_system || (software && cpl > gate_type[6:5])) finish_fault(13,idt_error);
                else if (!gate_type[7]) finish_fault(11,idt_error);
                else if (!idt_supported) finish_unsupported(); // task gate
                else begin
                    target_selector <= gate_low[31:16];
                    wide_frame <= gate_type[3];
                    target_ip <= {gate_type[3] ? gate_high[31:16] : 16'd0,gate_low[15:0]};
                    trap_gate <= gate_type[0];
                    extended_error <= push_error;
                    phase <= READ_CS_RAW;
                end
            end
            POP_FRAME: begin
                if (!stack_allowed) finish_fault(12,0);
                else if (mem_ready) begin
                    case (slot)
                        0: begin target_ip <= wide_frame ? mem_rdata : {16'd0,mem_rdata[15:0]}; frame_sp <= following_sp; end
                        1: begin target_selector <= mem_rdata[15:0]; frame_sp <= following_sp; end
                        3: if (target_ip>next_cs_limit) finish_fault(13,0);
                        else begin
                            frame_sp <= next_ss_ar[14] ? mem_rdata : {esp[31:16],mem_rdata[15:0]};
                            done <= 1; phase <= IDLE;
                        end
                        4: begin saved_ss <= mem_rdata[15:0]; frame_sp <= following_sp; phase <= CHECK_SS; end
                        default: begin popped_flags <= wide_frame ? mem_rdata : {16'd0,mem_rdata[15:0]}; frame_sp <= following_sp; phase <= RETURN_CHECK; end
                    endcase
                    slot <= slot + 1'b1;
                end
            end
            RETURN_CHECK: begin
                // Only a 32-bit frame holds VM. The rest of a virtual 8086
                // frame follows EFLAGS, and none of its selectors is checked.
                if (cpl == 0 && popped_flags[17]) begin slot <= 0; phase <= V86_POP; end
                else if (target_selector[1:0] > cpl) begin
                    if (wide_frame && cpl==0 && target_selector[1:0]==3) begin
                        change_stack <= 1;
                        phase <= CHECK_CS;
                    end else finish_unsupported();
                end
                else if (target_selector[1:0] < cpl)
                    finish_fault(13,{16'd0,target_selector[15:2],2'd0});
                else phase <= CHECK_CS;
            end
            V86_POP: begin
                if (!stack_allowed) finish_fault(12,0);
                else if (mem_ready) begin
                    case (slot)
                        0: gate_low <= mem_rdata;
                        1: saved_ss <= mem_rdata[15:0];
                        2: gate_high[15:0] <= mem_rdata[15:0];
                        3: gate_high[31:16] <= mem_rdata[15:0];
                        4: cs_base_q[15:0] <= mem_rdata[15:0];
                        default: begin
                            cs_base_q[31:16] <= mem_rdata[15:0];
                            change_stack <= 1;
                            v86_return <= 1;
                            done <= 1;
                            phase <= IDLE;
                        end
                    endcase
                    frame_sp <= following_sp;
                    slot <= slot + 1'b1;
                end
            end
            READ_CS_RAW: if (desc_ready) phase <= WAIT_CS_RAW;
            CHECK_CS: if (desc_ready) phase <= WAIT_CS;
            TSS_ESP: if (mem_ready) begin frame_sp <= mem_rdata; phase <= CHECK_SS; end
            TSS_SS: if (mem_ready) begin saved_ss <= mem_rdata[15:0]; phase <= TSS_ESP; end
            CHECK_SS: if (desc_ready) phase <= WAIT_SS;
            WAIT_SS: if (desc_done) begin
                if (desc_fault) begin
                    // An invalid SS from the TSS raises #TS, while an outer
                    // IRETD uses #GP. A not-present SS raises #SS in either case.
                    finish_fault(!returning && desc_fault_vector==13 ? 5'd10 : desc_fault_vector,
                                 desc_fault_vector==14 ? desc_fault_error :
                                 desc_fault_error | {31'd0,external_event && !returning});
                end else begin
                    if (returning) begin
                        slot <= 3; phase <= POP_FRAME;
                    end else if (target_ip>next_cs_limit) finish_fault(13,0);
                    else begin frame_sp <= following_sp; slot <= 0; phase <= PUSH_FRAME; end
                end
            end
            WAIT_CS_RAW, WAIT_CS: if (desc_done) begin
                if (desc_fault) begin
                    finish_fault(desc_fault_vector,
                                 desc_fault_vector == 14 ? desc_fault_error :
                                 desc_fault_error | {31'd0,external_event && !returning});
                end else if (phase == WAIT_CS_RAW) begin
                    // A virtual 8086 task's events go to ring 0 only.
                    if (from_v86 && !(raw_descriptor[44:42] == 3'b110 && raw_descriptor[46:45] == 0))
                        finish_fault(13,{16'd0,target_selector[15:2],1'b0,external_event});
                    else if (from_v86 && !wide_frame) finish_unsupported(); // 286 gate out of a virtual 8086 task
                    else if (raw_descriptor[44:42] == 3'b110 &&
                        raw_descriptor[46:45] < cpl) begin
                        if (cpl==3 && raw_descriptor[46:45]==0 && wide_frame) begin
                            change_stack <= 1; phase <= CHECK_CS;
                        end else finish_unsupported();
                    end
                    else phase <= CHECK_CS;
                end else begin
                    cs_sel_q <= desc_selector;
                    cs_base_q <= desc_base;
                    cs_limit_q <= desc_limit;
                    cs_ar_q <= desc_ar;
                    if (returning) begin
                        if (change_stack) begin
                            frame_sp <= following_sp;
                            slot <= 4;
                            phase <= POP_FRAME; // Validate SS before reading ESP.
                        end else begin
                            frame_sp <= ss_big ? frame_sp : {esp[31:16],frame_sp[15:0]};
                            done <= 1; phase <= IDLE;
                        end
                    end else if (change_stack) begin
                        if (!tr_valid || tr_limit<32'd11) finish_fault(10,{16'd0,tr[15:2],1'b0,external_event});
                        else if (!tr_is_32) finish_unsupported();
                        else phase <= TSS_SS;
                    end else begin
                        frame_sp <= following_sp;
                        slot <= 0;
                        phase <= PUSH_FRAME;
                    end
                end
            end
            PUSH_FRAME: begin
                if (!stack_allowed) finish_fault(12,{16'd0,(new_stack_write ? next_ss[15:2] : 14'd0),1'b0,external_event});
                else if (mem_ready) begin
                    if (!v86_segment_slot && frame_field == (extended_error ? 3 : 2)) begin
                        frame_sp <= frame_big ? frame_sp : {esp[31:16],frame_sp[15:0]};
                        done <= 1;
                        phase <= IDLE;
                    end else begin
                        frame_sp <= following_sp;
                        slot <= slot + 1'b1;
                    end
                end
            end
            default: phase <= IDLE;
        endcase
    end
endmodule
