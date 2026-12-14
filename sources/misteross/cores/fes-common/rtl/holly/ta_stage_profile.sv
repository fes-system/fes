// Simulation-only, sampled before the common system/CPU edge. A partial
// packet reserves the write slot but does not block the rest of that packet.
// A push accepts a CPU word. Only a pop of lane seven releases a packet.
module ta_stage_profile (
    input logic clk, reset, ta_reset, offer, push, pop,
    input logic [1:0] committed,
    input logic [2:0] write_lane, read_lane,
    input logic write_slot, read_slot, selected, pending, decoder_ready,
    input logic list_block, context_block, start_block,
    input logic [4:0] bin_state,
    input logic bin_valid, bin_write, bin_done, scene_valid, bin_owner, select_scene,
    input logic mem_valid, vram_owner, vram_busy, grant_other, cache_hit,
    input logic [2:0] vram_state,
    input logic resumed, safe_to_resume, end_marker
);
    longint unsigned tick;
    // The first blocking gate on the path from the slot to the decoder.
    typedef enum logic [3:0] {EMPTY, ACCEPT, ARBITER, CAPTURE, BIN, LIST,
                             CONTEXT, START, DECODER, OTHER, TA_RESET} sink_t;
    sink_t sink;
    always_comb begin
        if (committed == 0) sink = EMPTY;
        else if (pop) sink = ACCEPT;
        else if (ta_reset) sink = TA_RESET;
        else if (!selected) sink = ARBITER;
        else if (!pending) sink = CAPTURE;
        else if (bin_state != 0) sink = BIN;
        else if (list_block) sink = LIST;
        else if (context_block) sink = CONTEXT;
        else if (start_block) sink = START;
        else if (!decoder_ready) sink = DECODER;
        else sink = OTHER;
    end

    // Distinguish arbitration and the write snoop from external-memory
    // service. The AXI state is only meaningful for an owned transaction.
    typedef enum logic [3:0] {LOCAL, DONE, REQUEST, REGION, SELECT, SNOOP,
                             CONTENDED, ISSUE, SERVICE} memory_t;
    memory_t memory;
    always_comb begin
        if (!bin_valid) memory = LOCAL;
        else if (bin_done) memory = DONE;
        else if (!scene_valid) memory = REQUEST;
        else if (!bin_owner) memory = REGION;
        else if (!select_scene) memory = SELECT;
        else if (!mem_valid) memory = SNOOP;
        else if (vram_busy ? !vram_owner : grant_other) memory = CONTENDED;
        else if (!vram_busy) memory = ISSUE;
        else memory = SERVICE;
    end

    always_ff @(posedge clk) begin
        if (reset) tick <= 0;
        else begin
            tick <= tick + 1;
            if (offer || committed != 0 || write_lane != 0 || bin_state != 0)
                $display("TAQ %0d %0d %0d %0d %0d %0d %0d %0d %0d %s %0d %s %0d %0d %0d %0d %0d %0d",
                         tick, committed, write_slot, write_lane, read_slot, read_lane,
                         offer, push, pop, sink.name(), bin_state, memory.name(),
                         bin_valid && bin_write, vram_state, cache_hit, resumed, safe_to_resume, end_marker);
        end
    end
endmodule

bind fes_de25_dreamcast_system ta_stage_profile ta_profile (
    .clk, .reset(machine.reset), .ta_reset(machine.pvr_soft_reset[0]),
    .offer(machine.sq_ta_valid),
    .push(machine.staged_sq.slot.push), .pop(machine.staged_sq.slot.pop),
    .committed(machine.staged_sq.slot.committed),
    .write_slot(machine.staged_sq.slot.write_slot), .write_lane(machine.staged_sq.slot.write_lane),
    .read_slot(machine.staged_sq.slot.read_slot), .read_lane(machine.staged_sq.slot.read_lane),
    // PVR_SQ is 2. COLLECT and the idle states are zero. Verilator 5.032
    // fails on hierarchical enum constants in this bind.
    .selected(machine.staged_sq.source == 2'd2),
    .pending(machine.renderer.ta_pending), .decoder_ready(machine.renderer.frame.decoder_ready),
    .list_block(machine.renderer.frame.list_pending || machine.renderer.frame.list_init ||
                machine.renderer.frame.continuation || machine.renderer.frame.defer_list_clear),
    .context_block(machine.renderer.frame.state != 0 &&
                   machine.renderer.frame.submit_context == machine.renderer.frame.active_context),
    .start_block(machine.renderer.frame.start_pending && machine.renderer.frame.ta_idle),
    .bin_state(machine.renderer.frame.binning.state),
    .bin_valid(machine.renderer.frame.bin_valid), .bin_write(machine.renderer.frame.bin_write),
    .bin_done(machine.renderer.frame.binning.ready), .scene_valid(machine.renderer.scene_valid),
    .bin_owner(machine.renderer.frame.bin_owner && !machine.renderer.frame.scene_cancelled),
    // The top-level pvr_mem_valid excludes internally routed VRAM.
    .select_scene(machine.renderer.select_scene), .mem_valid(machine.pvr_mem_valid),
    .vram_owner(vram.vram_owner), .vram_busy(vram.state != 0),
    .grant_other(vram.grant_system || vram.grant_wave || vram.loader_valid || !vram.memory_ready),
    .vram_state(vram.state), .cache_hit(vram.video_hit),
    .resumed(machine.renderer.frame.binning.resumed),
    .safe_to_resume(machine.renderer.frame.binning.safe_to_resume),
    .end_marker(machine.renderer.frame.binning.rdata[31:28] == 4'hf)
);
