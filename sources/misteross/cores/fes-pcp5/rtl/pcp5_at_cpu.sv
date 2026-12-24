// SPDX-License-Identifier: MIT
// DE25 guest CPU boundary. Byte I/O uses the AT board's held-request /
// acknowledge interface. A CPU reset drains accepted memory requests; the
// board I/O bridge discards its own orphaned responses. The separate bus
// reset marks a drained or reset external Avalon response epoch.
module pcp5_at_cpu #(
    parameter bit EMS = 0,
    parameter integer RAM_MIB = 32,
`ifdef PCP5_HIGH_CLOCK
    parameter bit FETCH_PIPELINE = 1
`else
    parameter bit FETCH_PIPELINE = 0
`endif
) (
    // flush: write the data cache's modified lines back before a warm reset.
    input logic clk, reset, cpu_reset, hold, flush, pair_enable, a20m, intr,
    output logic idle, inta_req, x87_irq13,
    input logic inta_ack,
    input logic [7:0] inta_vector,
    output logic [7:0] last_vector,
    output logic io_valid, io_write,
    output logic [15:0] io_port,
    output logic [1:0] io_size,
    output logic [31:0] io_wdata,
    input logic io_ready,
    input logic [31:0] io_rdata,
    input logic dma_valid, dma_write,
    input logic [23:0] dma_addr,
    input logic [7:0] dma_wdata,
    output logic dma_done,
    output logic [7:0] dma_rdata,
    output logic mmio_valid, mmio_write,
    output logic [17:0] mmio_addr,
    output logic [31:0] mmio_wdata,
    output logic [3:0] mmio_be,
    input logic mmio_ready, mmio_rvalid,
    input logic [31:0] mmio_rdata,
    output logic [27:0] av_address,
    output logic av_read, av_write,
    output logic [15:0] av_be,
    output logic [7:0] av_burst,            // beats of this read; one for a write
    output logic [127:0] av_wdata,
    input logic av_wait, av_rvalid,
    input logic [127:0] av_rdata,
    input logic [2:0] debug_reg,
    output logic [31:0] pc, eip, cr0, eflags, debug_data,
    output logic [15:0] cs,
    output logic stopped, flat_active,
    output logic [1:0] stop_reason, retire_count
);
    logic [127:0] bytes;
    logic [4:0] count, fetch_required;
    logic fetch_target_valid;
    logic [7:0] fetch_target, guess_target;
    logic guess_valid, guess_holds, guess_read, guess_ready;
    logic [127:0] guess_line;
`ifdef PCP5_HIGH_CLOCK
    logic [4:0] scalar_fetch_low;
    logic [71:0] scalar_meta_bytes;
`endif
    logic [127:0] insn_head_line, insn_ahead_line;
    logic [5:0] insn_extent;
    logic insn_any, insn_full, insn_locked;
    logic [4:0] insn_held_count;
    logic insn_arriving_head, insn_arriving_ahead, insn_ahead_held;
    logic [127:0] insn_arriving_line;
    logic fetch_mmio, fetch_page_fault, cpu_fault, cpu_valid, cpu_write, cpu_write_intent, cpu_ready, cpu_late_ready, exec_stopped;
    logic cpu_probe;
    logic fetch_class_ready, fetch_executable;
    logic [31:0] cpu_addr, cpu_rdata, cpu_late_rdata, cpu_wdata;
    logic [31:0] cr3, cr4, fault_linear, fetch_base;
    logic [6:0] cpu_span;
    logic [3:0] cpu_be, fault_code;
    logic [1:0] exec_reason;
    logic cpu_user, tlb_flush;
    logic boundary, cpu_inflight, protected_irq_enable, access_wait, irq_shadow, interrupt_stop, inta_pending;
    logic cpu_fetch_hold, speculative;
    logic cpu_announce, cpu_announce_write, cpu_announce_write_intent, cpu_announce_void;
    logic [31:0] cpu_announce_addr;
    logic [3:0] cpu_announce_be, cpu_announce_second;
    logic cpu_announce_pair, cpu_pair_done;
    logic [31:0] cpu_second_rdata, cpu_second_wdata;
    // pc and eip report the oldest instruction not yet retired. Fetch runs
    // ahead of it while a packet occupies integer execute.
    logic [31:0] fetch_pc, fetch_eip;
    // The engine and the memory unit meet through registers in both
    // directions, so no path runs from decode into the cache or from the
    // cache into execute within one clock. Everything the engine sends,
    // announcements included, reaches the memory unit one clock later, and
    // every reply reaches the engine one clock after the memory unit gives
    // it. The engine holds a request until it sees the reply, so the two
    // delayed copies of an answered request are hidden from the memory unit.
    // An early load crosses the same two registers without a handshake: the
    // engine counts the clocks to its answer, which makes them stages of its
    // pipe and no wait. A store sent early comes back as a promise, and the
    // engine then commits it on one clock of the handshake and takes no
    // reply. What it must know to do that, cpu_store_busy and
    // cpu_store_room, crosses the reply register too.
    logic q_valid, q_write, q_write_intent, q_probe, q_commit;
    logic cpu_commit, cpu_store_busy, cpu_store_room, memory_store_busy, memory_store_room;
    logic cpu_early_write, cpu_early_intent, q_early_write, q_early_intent;
    logic [31:0] q_addr, q_wdata, q_second_wdata;
    logic [3:0] q_be;
    logic [6:0] q_span;
    logic q_announce, q_announce_write, q_announce_write_intent, q_announce_void, q_announce_pair;
    logic [31:0] q_announce_addr;
    logic [3:0] q_announce_be, q_announce_second;
    logic [1:0] answered;
    logic cpu_early, cpu_early_dual, cpu_early_hit, cpu_early_pair, cpu_early_void;
    logic [31:0] cpu_early_addr;
    logic [3:0] cpu_early_be, cpu_early_second;
    logic q_early, q_early_dual, memory_early_hit, memory_early_pair, memory_early_void;
    logic [31:0] q_early_addr;
    logic [3:0] q_early_be, q_early_second;
    logic memory_ready, memory_late_ready, memory_fault, memory_inflight, memory_pair_done;
    logic [31:0] memory_rdata, memory_late_rdata, memory_second_rdata, memory_fault_linear;
    logic [3:0] memory_fault_code;
    logic reply_fault;
    logic [31:0] reply_fault_linear;
    logic [3:0] reply_fault_code;
    wire memory_valid = q_valid && answered == 0;
    // The address line gate reaches the memory unit a clock late, so that a
    // change of it voids every promise before the memory unit acts on it:
    // the engine sees the void on the clock the memory unit sees the change.
    // A store committed on the clock before that, or still waiting in the
    // memory unit, holds the change back until it has been taken, so it is
    // translated as it was promised.
    logic memory_a20;
    wire a20_changes = a20m != memory_a20;
    always_ff @(posedge clk)
        if (reset) memory_a20 <= a20m;
        else if (!(cpu_valid && cpu_commit) && !memory_store_busy) memory_a20 <= a20m;
    always_ff @(posedge clk) begin
        if (reset || cpu_reset) begin
            q_valid <= 0;
            q_announce <= 0;
            q_early <= 0;
            cpu_early_hit <= 0;
            cpu_early_void <= 0;
            cpu_store_busy <= 1;
            answered <= 0;
            cpu_ready <= 0;
            cpu_late_ready <= 0;
            cpu_pair_done <= 0;
            reply_fault <= 0;
        end else begin
            q_valid <= cpu_valid;
            q_announce <= cpu_announce;
            q_early <= cpu_early;
            cpu_early_hit <= memory_early_hit;
            cpu_early_void <= memory_early_void || a20_changes;
            cpu_store_busy <= memory_store_busy;
            answered <= {answered[0],memory_ready};
            cpu_ready <= memory_ready;
            cpu_late_ready <= memory_late_ready;
            cpu_pair_done <= memory_pair_done;
            reply_fault <= memory_fault;
        end
        q_write <= cpu_write; q_write_intent <= cpu_write_intent; q_probe <= cpu_probe; q_commit <= cpu_commit;
        q_early_write <= cpu_early_write; q_early_intent <= cpu_early_intent; cpu_store_room <= memory_store_room;
        q_addr <= cpu_addr; q_wdata <= cpu_wdata; q_be <= cpu_be; q_span <= cpu_span;
        q_announce_write <= cpu_announce_write; q_announce_write_intent <= cpu_announce_write_intent;
        q_announce_void <= cpu_announce_void; q_announce_pair <= cpu_announce_pair;
        q_announce_addr <= cpu_announce_addr; q_announce_be <= cpu_announce_be;
        q_announce_second <= cpu_announce_second; q_second_wdata <= cpu_second_wdata;
        q_early_dual <= cpu_early_dual; cpu_early_pair <= memory_early_pair;
        q_early_addr <= cpu_early_addr; q_early_be <= cpu_early_be; q_early_second <= cpu_early_second;
        cpu_rdata <= memory_rdata; cpu_late_rdata <= memory_late_rdata;
        cpu_second_rdata <= memory_second_rdata;
        reply_fault_linear <= memory_fault_linear; reply_fault_code <= memory_fault_code;
    end
`ifndef SYNTHESIS
    // No reply is in flight to hide the one clock of a committed store.
    always_ff @(posedge clk) assert (reset || cpu_reset || !(q_valid && q_commit) || answered == 0);
`endif
    assign cpu_fault = reply_fault;
    assign fault_linear = reply_fault ? reply_fault_linear : memory_fault_linear;
    assign fault_code = reply_fault ? reply_fault_code : memory_fault_code;
    assign cpu_inflight = memory_inflight || memory_valid || (q_announce && !q_announce_void) || cpu_ready;
    assign pc = speculative ? fetch_base + eip : fetch_pc;
    // Capture a level at a free architectural boundary. Once acknowledged by
    // the PIC the level may drop before the motherboard returns its vector.
    wire irq_eligible = !hold && !reset && !cpu_reset && !interrupt_stop &&
                        !inta_pending && intr && eflags[9] && !irq_shadow && boundary &&
                        !cpu_inflight && !access_wait;
    wire irq_boundary = irq_eligible && !fetch_mmio && (!FETCH_PIPELINE || fetch_class_ready);
    wire protected_irq = irq_boundary && cr0[0] && !protected_irq_enable;
    wire unhandled_fetch_fault = fetch_page_fault && !protected_irq_enable;
    wire fetch_exception = fetch_page_fault && protected_irq_enable && !hold &&
                           !cpu_inflight && !access_wait && !inta_pending && !irq_boundary;
    assign inta_req = inta_pending && !reset && !cpu_reset;
    wire take_vector = inta_req && inta_ack;
    always_ff @(posedge clk) begin
        if (reset || cpu_reset) begin
            interrupt_stop <= 0;
            inta_pending <= 0;
            access_wait <= 0;
        end else begin
            if (irq_boundary && !protected_irq) inta_pending <= 1;
            if (take_vector) inta_pending <= 0;
            if (protected_irq && !exec_stopped) interrupt_stop <= 1;
            access_wait <= (io_valid && !io_ready) || (cpu_valid && !cpu_ready);
        end
    end
    assign stopped = ((fetch_mmio || unhandled_fetch_fault) && !speculative) ||
                     protected_irq || interrupt_stop || exec_stopped;
    // A registered CPU fault retains its reason if an interrupt arrives on
    // the edge immediately after the fault. Keep live decode out of IRQ admission.
    assign stop_reason = fetch_mmio ? 2'd1 : unhandled_fetch_fault ? 2'd2 : exec_stopped ? exec_reason :
                         protected_irq || interrupt_stop ? 2'd3 : exec_reason;
    logic mem_lock, fetch_invalidate;
    // At a page/context transition, an older packet cannot provide
    // permission for the new head. The existing claim bypass still lets a
    // bus operand already accepted by the machine finish.
    // Block decode for an eligible request in parallel with the fetch
    // check, not after it: a head fetched from MMIO stops the CPU anyway,
    // so whether its decode is blocked changes nothing. PIC acknowledgement
    // still uses the fully qualified architectural boundary.
    wire front_irq = irq_eligible;
    // A boundary exists only once integer execute is empty. Stop decode for
    // an enabled request so a continuous packet stream still presents one.
    wire irq_drain = flat_active && intr && eflags[9] && !irq_shadow && !hold;
    logic code_store_hazard;
    // A committed store is in the write buffer, where code_store_hazard
    // sees it, two clocks after its commit. On the clock of the commit,
    // which is any on which an announced store is in the request register,
    // and the next, nothing is decoded from the lines it may reach: by
    // offset in the page, so through any alias.
    function automatic logic at_head(input logic [7:0] line);
        logic [7:0] ahead = line - fetch_pc[11:4];
        return ahead[7:1] == 0;
    endfunction
    wire store_at_head = (q_announce && q_announce_write && at_head(q_announce_addr[11:4])) ||
                         (q_valid && q_commit && at_head(q_addr[11:4]));
    wire front_block = interrupt_stop || front_irq || irq_drain || inta_pending || code_store_hazard || store_at_head ||
                       (FETCH_PIPELINE && !fetch_executable);
    pcp5_system_exec engine (
`ifdef PCP5_HIGH_CLOCK
        .scalar_fetch_low,.scalar_meta_bytes,
`endif
        .clk,.reset(reset || cpu_reset),.pair_enable(pair_enable && !a20m),.fetch_addr(fetch_pc),.eip(fetch_eip),.commit_eip(eip),.fetch_base,.insn_bytes(bytes),
        .insn_count(count),.insn_head_line,.insn_ahead_line,.insn_extent,.insn_any,.insn_full,.insn_locked,.insn_held_count,
        .insn_arriving_head,.insn_arriving_ahead,.insn_arriving_line,.insn_ahead_held,
        .front_block,.fetch_invalidate,.mem_valid(cpu_valid),.mem_write(cpu_write),.mem_lock,
        .mem_fetch_hold(cpu_fetch_hold),.speculative,
        .mem_write_intent(cpu_write_intent),.mem_probe(cpu_probe),
        .mem_commit(cpu_commit),.mem_store_busy(cpu_store_busy),.mem_store_room(cpu_store_room),
        .mem_early_write(cpu_early_write),.mem_early_intent(cpu_early_intent),
        .mem_addr(cpu_addr),.mem_wdata(cpu_wdata),.mem_be(cpu_be),.mem_span(cpu_span),.fetch_required,.fetch_target_valid,.fetch_target,
        .guess_valid,.guess_holds,.guess_target,.guess_read,.guess_ready,.guess_line,
        .mem_announce(cpu_announce),.mem_announce_write(cpu_announce_write),.mem_announce_write_intent(cpu_announce_write_intent),.mem_announce_void(cpu_announce_void),
        .mem_announce_addr(cpu_announce_addr),.mem_announce_be(cpu_announce_be),
        .mem_announce_pair(cpu_announce_pair),.mem_announce_second(cpu_announce_second),
        .mem_pair_done(cpu_pair_done),.mem_second_rdata(cpu_second_rdata),.mem_second_wdata(cpu_second_wdata),
        .mem_early(cpu_early),
        .mem_early_dual(cpu_early_dual),.mem_early_addr(cpu_early_addr),.mem_early_be(cpu_early_be),
        .mem_early_second(cpu_early_second),.mem_early_hit(cpu_early_hit),.mem_early_pair(cpu_early_pair),
        .mem_early_void(cpu_early_void),
        .mem_ready(cpu_ready),.mem_fault(cpu_fault),.mem_user(cpu_user),.mem_rdata(cpu_rdata),
        .mem_late_ready(cpu_late_ready),.mem_late_rdata(cpu_late_rdata),
        .fetch_exception,.fault_linear,.fault_code,
        .io_valid,.io_write,.io_port,.io_size,.io_wdata,.io_ready,.io_rdata,
        .irq_enter(take_vector),.irq_vector(inta_vector),.irq_shadow,.protected_irq_enable,.x87_irq13,.last_vector,
        .stopped(exec_stopped),.flat_active,.boundary,.stop_reason(exec_reason),.retire_count,
        .debug_reg,.debug_data,.eflags,.cs,.cr0,.cr3,.cr4,.tlb_flush
    );
    pcp5_at_memory #(.EMS(EMS),.RAM_MIB(RAM_MIB),.FETCH_PIPELINE(FETCH_PIPELINE)) memory (
`ifdef PCP5_HIGH_CLOCK
        .scalar_fetch_low,.scalar_meta_bytes,
`endif
        .clk,.reset(reset || (cpu_reset && idle)),.hold(hold || cpu_reset),.flush(flush || cpu_reset),.a20m(memory_a20),.idle,.cpu_inflight(memory_inflight),.pc(fetch_pc),
        .fetch_eip,.fetch_base,.insn_bytes(bytes),.insn_count(count),.insn_head_line,.insn_ahead_line,.insn_extent,
        .insn_any,.insn_full,.insn_locked,.insn_held_count,
        .insn_arriving_head,.insn_arriving_ahead,.insn_arriving_line,.insn_ahead_held,
        .paging(cr0[31]),.tlb_flush,.fetch_user(cs[1:0]==3),.data_user(cpu_user),
        .write_protect(cr0[16]),.page_size_extensions(cr4[4]),.directory(cr3[31:12]),.fetch_required,.fetch_target_valid,.fetch_target,
        .guess_valid,.guess_holds,.guess_target,.guess_read,.guess_ready,.guess_line,
        .fetch_page_fault,.cpu_fault(memory_fault),.fetch_invalidate,.code_store_hazard,
        .fault_linear(memory_fault_linear),.fault_code(memory_fault_code),
        .fetch_mmio,.fetch_class_ready,.fetch_executable,
        .cpu_valid(memory_valid),.cpu_fetch_hold,.cpu_hold_ready(cpu_ready || cpu_commit),
        .cpu_write(q_write),.cpu_write_intent(q_write_intent),.cpu_probe(q_probe),
        .cpu_commit(memory_valid && q_commit),.cpu_store_busy(memory_store_busy),.cpu_store_room(memory_store_room),
        .cpu_early_write(q_early_write),.cpu_early_intent(q_early_intent),
        .cpu_addr(q_addr),.cpu_wdata(q_wdata),.cpu_be(q_be),.cpu_span(q_span),
        .cpu_ready(memory_ready),.cpu_rdata(memory_rdata),.cpu_late_ready(memory_late_ready),.cpu_late_rdata(memory_late_rdata),
        .cpu_announce(q_announce),.cpu_announce_void(q_announce_void),.cpu_announce_write(q_announce_write),
        .cpu_announce_write_intent(q_announce_write_intent),.cpu_announce_addr(q_announce_addr),.cpu_announce_be(q_announce_be),
        .cpu_announce_pair(q_announce_pair),.cpu_announce_second(q_announce_second),
        .cpu_pair_done(memory_pair_done),.cpu_second_rdata(memory_second_rdata),.cpu_second_wdata(q_second_wdata),
        .cpu_early(q_early),.cpu_early_pair(q_early_dual),
        .cpu_early_addr(q_early_addr),.cpu_early_be(q_early_be),.cpu_early_second(q_early_second),
        .cpu_early_hit(memory_early_hit),.cpu_early_pair_done(memory_early_pair),.cpu_early_void(memory_early_void),
        .dma_valid(dma_valid && !mem_lock),.dma_write,.dma_addr,.dma_wdata,.dma_done,.dma_rdata,
        .mmio_valid,.mmio_write,.mmio_addr,.mmio_wdata,.mmio_be,.mmio_ready,.mmio_rvalid,.mmio_rdata,
        .av_address,.av_read,.av_write,.av_be,.av_burst,.av_wdata,.av_wait,.av_rvalid,.av_rdata
    );
endmodule
