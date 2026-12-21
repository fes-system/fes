// SPDX-License-Identifier: MIT
// Observe retirement, fetch and x87 state in the production CPU/AT memory path.
module at_span_probe(
    input wire clk, reset, pair_enable,
    output wire [31:0] pc, eflags, debug_data, retire_pc0, retire_pc1,
    output wire [1:0] retire_count, stop_reason,
    output wire retire_fxch,                // the two retired are an x87 instruction and its folded FXCH
    output wire stopped, flat_active, fp_busy, mmio_valid, io_valid,
    output wire [31:0] guest_eip, fetch_eip, cr0, cr3, fetch_phys, data_address,
    output wire fetch_translation_hit,
    output wire [4:0] fetch_bytes, decode_bytes, decode_need,
    // A transfer completes as its owner sees it: a held request's reply, or
    // an integer load answered from decode as it reaches execute.
    output wire data_valid, data_done, data_write,
    output wire data_pair,                  // the reply answers two transfers in one line
    // Integer execute holds a packet waiting for a transfer, or is empty for
    // the reason in execute_gap (pcp5_uv's gap_t).
    output wire execute_waits, execute_stores, execute_empty,
    output wire [2:0] execute_gap,
    // An integer load leaves decode ahead of its packet; execute reads its
    // answer: used, void behind an older store, or no hit.
    output wire early_sent, early_used, early_stale, early_missed,
    output wire store_detached,             // an acknowledged store has yet to reach the bus or its resident line
    // A CPU store completes, on the bus or in its resident line (see pcp5_boot_probe).
    output wire store_event,
    output wire [27:0] store_line,
    output wire [15:0] store_be,
    output wire [127:0] store_wdata,
    output wire page_walk, page_walk_launch, page_walk_fetch,
    output wire x87_wait, x87_prepare, early_read_hit,
    input wire [2:0] debug_reg,
    output wire [15:0] fp_control, fp_status,
    output wire [7:0] fp_valid,
    output wire [79:0] fp_value,
    output wire av_read,av_write,
    output wire [27:0] av_address,
    output wire [15:0] av_be,
    output wire [7:0] av_burst,
    output wire [127:0] av_wdata,
    input wire av_wait,av_rvalid,
    input wire [127:0] av_rdata
);
    pcp5_boot_probe boot (
        .clk,.reset,.pair_enable,.fetch_addr(pc),.eflags,.cr0,.cs(),.flat_active,
        .stopped,.mmio_valid,.retire_count,.stop_reason,.debug_reg,.debug_data,
        .mmio_write(),.mmio_ready(),.mmio_rvalid(),.mmio_addr(),.mmio_be(),.mmio_wdata(),.mmio_rdata(),
        .p1_address(),.p1_burstcount(),.p1_read(),.p1_write(),.p1_writedata(),.p1_byteenable(),
        .p1_waitrequest(1'b1),.p1_readdatavalid(1'b0),.p1_readdata(64'd0),
        .av_read,.av_write,.av_address,.av_be,.av_burst,.av_demand(),.av_wdata,.av_wait,.av_rvalid,.av_rdata,
        .store_event,.store_line,.store_be,.store_wdata,
        .io_valid,.io_write(),.io_accepted(),.io_port(),.io_size(),.io_wdata(),.device_data(),
        .device_access(),.device_write(),.device_word(),.disk_valid(),.device_port(),.device_wdata(),
        .disk_write(),.disk_address(),.disk_ready(1'b0),.disk_rvalid(1'b0),.disk_rdata(64'd0),
        .disk_sectors(32'd11520),.disk_cylinders(16'd40),.disk_heads(5'd16),.disk_spt(6'd18),
        .io_ready(1'b1),.io_rdata(8'hff)
    );
    // Sample these combinational signals before the same edge that advances
    // retirement. The live fetch bytes need not yet be visible to decode.
    assign guest_eip=boot.cpu.eip;
    assign fetch_eip=boot.cpu.fetch_eip;
    assign cr3=boot.cpu.cr3;
    assign fetch_phys=boot.cpu.memory.head;
    assign fetch_translation_hit=boot.cpu.memory.head_valid;
    assign fetch_bytes=boot.cpu.count;
    assign decode_bytes=boot.cpu.engine.fast.insn_count;
    assign decode_need=boot.cpu.engine.fast.fetch_required;
    assign data_valid=boot.cpu.cpu_valid;
    wire held_done=boot.cpu.cpu_valid && boot.cpu.cpu_ready;
    wire integer_done=boot.cpu.engine.fast.integer_pipes.transfer_done;
    // An x87 operand the early port answered completes as it leaves the ring.
    wire x87_early_done=boot.cpu.engine.fast.operand_advance && boot.cpu.engine.fast.operand_memory &&
                        (boot.cpu.engine.fast.oldest_answered ||
                         (boot.cpu.engine.fast.operand_done && boot.cpu.engine.fast.slot_early[boot.cpu.engine.fast.ring_first]));
    // A committed x87 store completes with no reply, as the pipes' do.
    wire x87_commit_done=boot.cpu.engine.fast.store_commit;
    // A load forwarded from the youngest store reads it as it enters the queue.
    wire x87_forward_done=boot.cpu.engine.fast.queue_enter && boot.cpu.engine.fast.head_forward;
    assign data_done=held_done || integer_done || x87_early_done || x87_commit_done || x87_forward_done;
    assign data_write=boot.cpu.cpu_write;
    assign data_pair=integer_done ? boot.cpu.engine.fast.integer_pipes.transfer_two :
                     x87_early_done ? boot.cpu.engine.fast.operand_two : boot.cpu.cpu_pair_done;
    assign execute_waits=boot.cpu.engine.fast.integer_pipes.execute_waits;
    assign execute_stores=boot.cpu.engine.fast.integer_pipes.execute_stores;
    assign execute_empty=!boot.cpu.engine.fast.integer_pipes.x_valid || boot.cpu.engine.fast.integer_pipes.x_wrong;
    assign execute_gap=boot.cpu.engine.fast.integer_pipes.execute_gap;
    assign early_sent=boot.cpu.engine.fast.integer_pipes.early_announce;
    assign early_used=boot.cpu.engine.fast.integer_pipes.early_good;
    assign early_stale=boot.cpu.engine.fast.integer_pipes.early_bad && boot.cpu.engine.fast.integer_pipes.x_stale;
    assign early_missed=boot.cpu.engine.fast.integer_pipes.early_bad && !boot.cpu.engine.fast.integer_pipes.x_stale;
    assign data_address=boot.cpu.cpu_addr;
    assign store_detached=|{boot.cpu.memory.acked_pending,boot.cpu.memory.ram_store_pending};
    assign page_walk_launch=boot.cpu.memory.walk_request && boot.cpu.memory.walk_ready;
    assign page_walk=page_walk_launch || boot.cpu.memory.walk_pending;
    assign page_walk_fetch=page_walk && (page_walk_launch ? boot.cpu.memory.walk_fetch : boot.cpu.memory.walk_is_if);
    assign x87_wait=boot.cpu.engine.fast.fp_active && boot.cpu.engine.fast.supported &&
                    !boot.cpu.engine.fast.ready;
    // Earlier revisions request a decoded x87 operand directly. Later
    // revisions may first latch a bounded operand without making a request.
    assign x87_prepare=boot.cpu.engine.fast.fp_request && boot.cpu.engine.fast.fp_be != 0 &&
                       !boot.cpu.engine.fast.mem_valid;
`ifdef PCP5_SPAN_NO_EARLY_READ
    // Diagnostic overlay on revisions without the grant-edge L1 read path.
    assign early_read_hit=1'b0;
`else
    assign early_read_hit=boot.cpu.memory.ram.early_hit;
`endif
    assign fp_busy=boot.cpu.engine.fast.fp_busy;
    assign retire_fxch=boot.cpu.engine.fast.fp_retired && boot.cpu.engine.fast.fp_retired_two;
    assign retire_pc0=boot.cpu.engine.fast.retire_pc0;
    assign retire_pc1=boot.cpu.engine.fast.retire_pc1;
    assign fp_control=boot.cpu.engine.fast.fp_control;
    assign fp_status=boot.cpu.engine.fast.fp_status;
    assign fp_valid=boot.cpu.engine.fast.floats.valid;
    assign fp_value=boot.cpu.engine.fast.floats.reg_bank[debug_reg] ? boot.cpu.engine.fast.floats.bank_b[debug_reg] : boot.cpu.engine.fast.floats.bank_a[debug_reg];
endmodule
