// Simulation observer for the two locked CL_GetDemoMessage instructions.
// Both U/V slots qualify. An instruction is matched against the fetched
// bytes when its packet issues and reported when that packet retires, which
// a data-store wait in execute can delay.
module quake_pc_probe (
    input logic clk, reset, paged_game, stopped, issue_terminal, executing,
    input logic [15:0] cs,
    input logic [31:0] linear_pc, cr0, cr3, cr4,
    input logic [31:0] eip, fetch_eip, retired_u, retired_v, host_frame,
    input logic [1:0] retired,
    input logic [127:0] bytes, issue_bytes,
    input logic [4:0] count, issue_count
);
    localparam logic [31:0] Gate = 32'h3aad, Message = 32'h3ba2;
    logic [63:0] cycle = 0;
    logic gate_fetched, message_fetched, prior_stop, context_logged;

    function automatic logic signature(input logic [31:0] address,
                                       input logic [47:0] opcode, input int length);
        logic [31:0] distance;
        distance = address - fetch_eip;
        return issue_terminal && address >= fetch_eip && distance < 16 &&
               distance + length <= 32'(issue_count) &&
               ((48'(issue_bytes >> (8 * distance)) ^ opcode) &
                (length == 6 ? 48'hffffffffffff : 48'h00ffffffffff)) == 0;
    endfunction

    function automatic logic committed(input logic [31:0] address);
        return (retired != 0 && retired_u == address) ||
               (retired == 2 && retired_v == address);
    endfunction

    // The host can stop immediately after this clock's active edge.
    always_ff @(negedge clk) begin
        prior_stop <= stopped && !reset;
        if (!reset && stopped && !prior_stop)
            $display("QUAKE-CPU-STOP cs=%04x eip=%08x linear=%08x cr0=%08x cr3=%08x cr4=%08x count=%0d bytes=%032x",
                     cs,eip,linear_pc,cr0,cr3,cr4,count,bytes);
    end

    always_ff @(posedge clk) begin
        cycle <= cycle + 1'b1;
        if (reset) context_logged <= 0;
        else if (paged_game && !context_logged &&
                 ((gate_fetched && committed(Gate)) || (message_fetched && committed(Message)))) begin
            $display("QUAKE-CONTEXT cs=%04x cr0=%08x cr3=%08x cr4=%08x",cs,cr0,cr3,cr4);
            context_logged <= 1;
        end
        if (reset || !paged_game) begin
            gate_fetched <= 0;
            message_fetched <= 0;
        end else begin
            if (gate_fetched && committed(Gate))
                $display("QUAKE-ANCHOR gate %0d %0d", cycle, host_frame);
            if (message_fetched && committed(Message))
                $display("QUAKE-ANCHOR message %0d %0d", cycle, host_frame);
            gate_fetched <= signature(Gate, 48'h0006c98c1589, 6) ||
                            (gate_fetched && executing && !committed(Gate));
            message_fetched <= signature(Message, 48'h0000000001b8, 5) ||
                               (message_fetched && executing && !committed(Message));
        end
    end
endmodule

bind pcp5_at_cpu quake_pc_probe original_quake (
    .clk, .reset(reset || cpu_reset), .stopped, .cs, .linear_pc(pc), .cr0, .cr3, .cr4,
    .paged_game(flat_active && cr0[31] && pc == 32'h10000000 + eip),
    .eip, .fetch_eip, .executing(engine.integer_busy),
    .retired_u(engine.fast.retire_pc0), .retired_v(engine.fast.retire_pc1),
    .retired(retire_count), .host_frame(engine.fast.integer_pipes.gpr[2]), .bytes, .count,
    .issue_terminal(engine.flat_finish), .issue_bytes(engine.fast.insn_bytes), .issue_count(engine.fast.insn_count)
);


// Observe the original DJGPP DPMI detection query and first client service.
// Both matched instructions come from the same loaded DOS stub. The client
// may have changed its selector between them while keeping its segment base.
module quake_dpmi_probe (
    input logic clk, reset, issue, gate_delivered,
    input logic [7:0] vector,
    input logic [15:0] cs, ss, cs_ar, ss_ar, handler_cs,
    input logic [31:0] ip, cs_base, ss_base, eax, ecx, esp, cr0, cr3, cr4,
    input logic [31:0] handler_ip, handler_base, handler_esp,
    input logic [4:0] count,
    input logic [15:0] opcode
);
    logic queried, requested, delivered;
    logic [31:0] stub_base;
    always_ff @(posedge clk) begin
        if (reset) begin
            queried <= 0;
            requested <= 0;
            delivered <= 0;
            stub_base <= 0;
        end else begin
            if (issue && count >= 2 && !cr0[0] && ip == 32'hde && opcode == 16'h2fcd &&
                eax[15:0] == 16'h1687) begin
                queried <= 1;
                stub_base <= cs_base;
            end
            if (!requested && queried && issue && count >= 2 && cr0[31] && cs_base == stub_base &&
                ip == 32'h24c && opcode == 16'h31cd && eax[15:0] == 0 && ecx[15:0] == 1) begin
                requested <= 1;
                $display("QUAKE-DPMI-REQUEST cs=%04x eip=%08x cs_base=%08x cs_ar=%04x ss=%04x ss_base=%08x ss_ar=%04x esp=%08x eax=%08x ecx=%08x cr0=%08x cr3=%08x cr4=%08x",
                         cs,ip,cs_base,cs_ar,ss,ss_base,ss_ar,esp,eax,ecx,cr0,cr3,cr4);
            end
            if (requested && !delivered && gate_delivered && vector == 8'h31 &&
                cs_base == stub_base && ip == 32'h24c) begin
                delivered <= 1;
                $display("QUAKE-DPMI-HANDLER cs=%04x eip=%08x cs_base=%08x esp=%08x",
                         handler_cs,handler_ip,handler_base,handler_esp);
            end
        end
    end
endmodule

bind pcp5_at_cpu quake_dpmi_probe original_dpmi (
    .clk,.reset(reset || cpu_reset),
    .issue(engine.scalar.boundary && engine.scalar.complete && !flat_active),
    .gate_delivered(engine.scalar.event_gate && engine.scalar.gate_done && !engine.scalar.gate_unsupported &&
                    !engine.scalar.gate_fault && !engine.scalar.protected_iret &&
                    !engine.scalar.hardware_interrupt && !engine.scalar.processor_exception),
    .vector(engine.scalar.int_vector),.cs,.ss(engine.scalar.ss_sel),.ip(engine.scalar.ip),
    .cs_base(engine.scalar.cs_base),.ss_base(engine.scalar.ss_base),
    .cs_ar(engine.scalar.cs_ar),.ss_ar(engine.scalar.ss_ar),
    .eax(engine.fast.integer_pipes.gpr[0]),.ecx(engine.fast.integer_pipes.gpr[1]),
    .esp(engine.fast.integer_pipes.gpr[4]),.cr0,.cr3,.cr4,
    .handler_cs(engine.scalar.gate_cs),.handler_ip(engine.scalar.gate_ip),
    .handler_base(engine.scalar.gate_cs_base),.handler_esp(engine.scalar.gate_esp),
    .count(engine.scalar.insn_count),.opcode(engine.scalar.insn_bytes[15:0])
);


// The original ring-zero CWSDPR0 keyboard callback is generated in guest RAM.
// Match the measured vector, linear addresses and opcodes, then wait for
// architectural retirement rather than treating a stopped decode as proof.
module quake_keyboard_probe (
    input logic clk, reset, paged_callback, issue, retired,
    input logic [31:0] linear_pc,
    input logic [7:0] opcode
);
    localparam logic [31:0] Push = 32'h10ee0006, Pop = 32'h10ee004b, Return = 32'h10ee0053;
    logic [31:0] pending;
    logic [63:0] cycle = 0;

    always_ff @(posedge clk) begin
        cycle <= cycle + 1'b1;
        if (reset) pending <= 0;
        else begin
            if (retired) begin
                if ((pending == Push && linear_pc == Push+1) ||
                    (pending == Pop && linear_pc == Pop+1) ||
                    (pending == Return && linear_pc != Return))
                    $display("QUAKE-KEYBOARD %0d %08x",cycle,pending);
                pending <= 0;
            end
            if (paged_callback && issue) begin
                if ((linear_pc == Push && opcode == 8'h60) ||
                    (linear_pc == Pop && opcode == 8'h61) ||
                    (linear_pc == Return && opcode == 8'hcf))
                    pending <= linear_pc;
                else pending <= 0;
            end
        end
    end
endmodule

bind pcp5_at_cpu quake_keyboard_probe original_keyboard (
    .clk,.reset(reset || cpu_reset),
    .paged_callback(!flat_active && cr0[31] && cr0[0] && cs == 16'h00a4 &&
                    engine.scalar.last_vector == 8'h89),
    .issue(engine.scalar.boundary && engine.scalar.complete && !engine.scalar.irq_enter),
    .retired(engine.boot_retire),
    .linear_pc(engine.scalar.cs_base + engine.scalar.ip),
    .opcode(engine.scalar.insn_bytes[7:0])
);
