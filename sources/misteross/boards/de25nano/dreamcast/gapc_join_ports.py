"""GPJ1-window observation port overlays, selected only for private GAPC inputs.

Each overlay binds the unmodified stock source and the deterministic staged
bytes. Keeping the stock leaves intact preserves the existing signoff pins.
"""

from hashlib import sha256

OUTPUT_KEY = "gapc_joined_rtl_sha256"


# basename -> (reviewed stock digest, exact diagnostic digest, edits)
PORTS = {
    "fes_sh4.sv": (
        "4f919b15cfdba8fc38521cfeed259b48fc80791f44d97c211fc74fc3749d988e",
        "c937d48b70efa7ce3929d8b9cec18d342ee330733d91200d850b78f122e3c936",
        (
            ((
                b'    output logic [6:0] trace_gapk_cpu_base,\n'
                b'    output logic trace_gapk_irq_take, trace_gapk_sleep_exit,\n'
                b'`endif\n'
            ), (
                b'    output logic [6:0] trace_gapk_cpu_base,\n'
                b'    output logic [6:0] trace_gapk_cpu_wram,\n'
                b'    output logic [3:0] trace_gapk_cpu_detail,\n'
                b'    output logic [1:0] trace_gapk_data_wait, trace_gapk_ifill,\n'
                b'    output logic trace_gapk_irq_take, trace_gapk_sleep_exit,\n'
                b'`endif\n'
            )),
            ((
                b');\n'
                b'\n'
                b'`endif\n'
            ), (
                b');\n'
                b'\n'
                b'    // Sample the same BUS_IDLE winner as the functional bus registers. A\n'
                b'    // write strobe alone cannot distinguish dirty victims from other stores.\n'
                b'    logic gap_wram_victim, gap_wram_first, gap_bus_token;\n'
                b'    logic [2:0] gap_wram_kind;\n'
                b'    always_ff @(posedge clk) begin\n'
                b"        if (core_reset) {gap_wram_victim,gap_wram_first,gap_bus_token}<='0;\n"
                b'        else if (bus_state==BUS_IDLE) begin\n'
                b'            gap_wram_victim<=!sq_request && data_bus_request && data_bus_writeback;\n'
                b'            gap_wram_first<=0;\n'
                b'            if (sq_request || data_bus_request || (fetch_read && fetch_read_ready))\n'
                b'                gap_bus_token<=!gap_bus_token;\n'
                b'        end else if (bus_state==BUS_REPLY && mem_rvalid && mem_read_line && !mem_r_last)\n'
                b'            gap_wram_first<=1;\n'
                b'    end\n'
                b'    always_comb begin\n'
                b'        gap_wram_kind=0;\n'
                b"        if (!core_reset && bus_state!=BUS_IDLE && mem_addr[28:26]==3'b011) begin\n"
                b'            if (bus_sq) gap_wram_kind=4;\n'
                b'            else if (bus_fetch) gap_wram_kind=1;\n'
                b'            else if (mem_wstrb==0) gap_wram_kind=2;\n'
                b"            else gap_wram_kind=gap_wram_victim ? 3'd3 : 3'd4;\n"
                b'        end\n'
                b'    end\n'
                b'    assign trace_gapk_cpu_wram={\n'
                b'        !core_reset && bus_state!=BUS_IDLE && bus_sq,\n'
                b'        !core_reset && !ubc_trap && (in_stage(stage,DECODE) || in_stage(stage,EXECUTE)),\n'
                b'        gap_wram_first, gap_bus_token, gap_wram_kind\n'
                b'    };\n'
                b'\n'
                b'    // Decode the architectural PC before COMMIT advances it. The join\n'
                b'    // consumes this saved class only when the original retire role wins.\n'
                b'    logic [1:0] gap_pc_kind, gap_retire_kind;\n'
                b'    gapc_callback_pc gap_pc(.pc,.pr,.kind(gap_pc_kind));\n'
                b'    always_ff @(posedge clk)\n'
                b'        if (in_stage(stage,EXECUTE)) gap_retire_kind<=gap_pc_kind;\n'
                b'    // The executing IR, not retired_pc or the next fetched word, owns FP_WAIT.\n'
                b'    logic [3:0] gap_fp_code, gap_fp_instruction, gap_core_state;\n'
                b'    gapc_sh4_fp_opcode gapc_fp(.ir,.code(gap_fp_code));\n'
                b'    always_ff @(posedge clk) begin\n'
                b"        if (core_reset) gap_fp_instruction<=4'd15;\n"
                b'        else if (in_stage(stage,EXECUTE)) gap_fp_instruction<=gap_fp_code;\n'
                b'    end\n'
                b"    always_comb case (1'b1)\n"
                b"        in_stage(stage,ISSUE): gap_core_state=fetch_consume ? 4'd0 :\n"
                b"            (fetch_tlb_pending || (fetch_mapped && !fetch_tlb_valid)) ? 4'd1 : 4'd2;\n"
                b"        in_stage(stage,DATA_TRANSLATE): gap_core_state=3;\n"
                b"        in_stage(stage,DATA_TLB_WAIT): gap_core_state=4;\n"
                b"        in_stage(stage,DATA_REQ), in_stage(stage,BYTE_MODIFY): gap_core_state=5;\n"
                b"        in_stage(stage,DATA_WAIT): gap_core_state=\n"
                b"            (bus_state inside {BUS_SEND,BUS_REPLY}) && !bus_fetch && !bus_sq ? 4'd7 :\n"
                b"            data_bus_request ? 4'd14 : 4'd6;\n"
                b"        in_stage(stage,INTEGER_RESULT): gap_core_state=8;\n"
                b"        in_stage(stage,MUL_PRODUCTS), in_stage(stage,MUL_SUM), in_stage(stage,MUL_RESULT),\n"
                b"        in_stage(stage,MAC_READ), in_stage(stage,MAC_LOW), in_stage(stage,MAC_HIGH): gap_core_state=9;\n"
                b"        in_stage(stage,FP_LHS), in_stage(stage,FP_ADDEND), in_stage(stage,FP_START),\n"
                b"        in_stage(stage,FP_VECTOR_LHS), in_stage(stage,FP_VECTOR_RHS): gap_core_state=10;\n"
                b"        in_stage(stage,FP_WAIT), in_stage(stage,FP_CHECK), in_stage(stage,FP_RETIRE),\n"
                b"        in_stage(stage,FP_VECTOR_WRITE), in_stage(stage,FP_RESULT),\n"
                b"        in_stage(stage,FP_SECOND): gap_core_state=11;\n"
                b"        in_stage(stage,SQ_ACCESS), in_stage(stage,SQ_WORD), in_stage(stage,SQ_SEND): gap_core_state=12;\n"
                b"        in_stage(stage,EXCEPTION), in_stage(stage,UBC_REG), in_stage(stage,UBC_FINISH): gap_core_state=13;\n"
                b"        default: gap_core_state=15;\n"
                b'    endcase\n'
                b"    assign trace_gapk_cpu_detail=trace_gapk_cpu_base[6] ? {2'b0,gap_retire_kind} :\n"
                b'                                trace_gapk_cpu_base[4] ? gap_fp_instruction : gap_core_state;\n'
                b'    // The joined observer qualifies this phase with the original internal DATA_WAIT winner.\n'
                b'    logic gap_refill_handoff;\n'
                b"    assign trace_gapk_data_wait = !data_wait_ubc && !data_wait_ic_array && gap_refill_handoff ? 2'd1 :\n"
                b"                                 !data_wait_ubc && data_reply_valid ? 2'd0 : 2'd2;\n"
                b'\n'
                b'`endif\n'
            )),
            ((b'    fes_sh4_icache icache (\n'), (
                b'    fes_sh4_icache icache (\n'
                b'`ifdef FES_DC_GAPC_DIAGNOSTIC\n'
                b'        .trace_gapk_ifill,\n'
                b'`endif\n'
            )),
            ((b'        .complete(data_complete), .rdata(data_read_word),\n'), (
                b'`ifdef FES_DC_GAPC_DIAGNOSTIC\n'
                b'        .trace_gapk_refill_handoff(gap_refill_handoff),\n'
                b'`endif\n'
                b'        .complete(data_complete), .rdata(data_read_word),\n'
            )),
        ),
    ),
    "fes_sh4_icache.sv": (
        "6b31b45a61db98ec28d86ed1394a1934435de1cc3df41caea7ba5ee812003a44",
        "9b030793ce7616bc79639634cfecf4f3dd0b9b531de83b1e34e55096f768bce4",
        (
            ((b'    output logic        instruction_valid,\n'), (
                b'`ifdef FES_DC_GAPC_DIAGNOSTIC\n'
                b'    output logic [1:0]  trace_gapk_ifill,\n'
                b'`endif\n'
                b'    output logic        instruction_valid,\n'
            )),
            ((b'    assign instruction_valid = state == PRESENT;\n'), (
                b'    assign instruction_valid = state == PRESENT;\n'
                b'`ifdef FES_DC_GAPC_DIAGNOSTIC\n'
                b'    // One fill from first accepted read to word seven or the first flush.\n'
                b'    // A canceled REPLY can still drain in DISCARD. Never count that twice.\n'
                b'    always_comb begin\n'
                b'        trace_gapk_ifill=0;\n'
                b'        if (!reset && use_cache) begin\n'
                b'            if (read_valid && read_ready && fill_word==0) trace_gapk_ifill=1;\n'
                b'            else if (last_fill) trace_gapk_ifill=2;\n'
                b'            else if (flush && (state==REPLY || (state==REQUEST && fill_word!=0)))\n'
                b'                trace_gapk_ifill=3;\n'
                b'        end\n'
                b'    end\n'
                b'`endif\n'
            )),
        ),
    ),
    "fes_sh4_dcache.sv": (
        "e063f93aca04fd09308b782d712126f2c865d4e7d93e19f8a419cd069be07ce1",
        "0cd62e2555ffd2b1b702749409149aa4c124c6656d9def6595db6e4207a5b6e0",
        (
            ((b'    output logic        complete,\n'), (
                b'`ifdef FES_DC_GAPC_DIAGNOSTIC\n'
                b'    output logic        trace_gapk_refill_handoff,\n'
                b'`endif\n'
                b'    output logic        complete,\n'
            )),
            ((b"    assign last_refill = refill && line_word == 3'd7;\n"), (
                b"    assign last_refill = refill && line_word == 3'd7;\n"
                b'`ifdef FES_DC_GAPC_DIAGNOSTIC\n'
                b'    // The accepted last word belongs to the bus. Tag only the following\n'
                b'    // local UPDATE (copy-back store miss) and DONE until the CPU consumes it.\n'
                b'    always_ff @(posedge clk) begin\n'
                b"        if (reset || invalidate_all || complete) trace_gapk_refill_handoff <= 1'b0;\n"
                b"        else if (last_refill) trace_gapk_refill_handoff <= 1'b1;\n"
                b'    end\n'
                b'`endif\n'
            )),
        ),
    ),
    "fes_sh4_bram_system.sv": (
        "05eaaf0ef7b69d0249b60d96573b75779745526c9e0e90fb95f6120069e0a306",
        "b315fa41f7783be489b8d799b4d1457a94894a3387987a78c6d77b6e1b1af0ae",
        (
            ((
                b'    output logic [6:0] trace_gapk_cpu_roles,\n'
                b'    output logic [1:0] trace_gapk_irq_sources,trace_gapk_w1c,\n'
            ), (
                b'    output logic [6:0] trace_gapk_cpu_roles,\n'
                b'    output logic [6:0] trace_gapk_cpu_wram,\n'
                b'    output logic [3:0] trace_gapk_cpu_detail,\n'
                b'    output logic [1:0] trace_gapk_data_wait, trace_gapk_ifill,\n'
                b'    output logic [1:0] trace_gapk_irq_sources,trace_gapk_w1c,\n'
            )),
            ((
                b'`ifdef FES_DC_GAPC_DIAGNOSTIC\n'
                b'        .trace_gapk_cpu_base,.trace_gapk_irq_take,.trace_gapk_sleep_exit,.trace_gapk_bus_phase,\n'
                b"        .trace_gapk_holly_irq_sources(use_holly_irq ? {trace_gapk_vblank,trace_gapk_other} : 2'b0),\n"
            ), (
                b'`ifdef FES_DC_GAPC_DIAGNOSTIC\n'
                b'        .trace_gapk_cpu_base,.trace_gapk_cpu_wram,.trace_gapk_cpu_detail,.trace_gapk_data_wait,.trace_gapk_ifill,\n'
                b'        .trace_gapk_irq_take,.trace_gapk_sleep_exit,.trace_gapk_bus_phase,\n'
                b"        .trace_gapk_holly_irq_sources(use_holly_irq ? {trace_gapk_vblank,trace_gapk_other} : 2'b0),\n"
            )),
            ((
                b'    assign trace_gapk_abort = trace_gap_cpu_abort || (|pvr_soft_reset);\n'
            ), (
                b'    gapc_abort_role gapc_abort (.cpu_abort(trace_gap_cpu_abort), .pvr_soft_reset,\n'
                b'                                .abort(trace_gapk_abort));\n'
            )),
        ),
    ),
    "fes_sh7091.sv": (
        "682f1159003a8b6bdb5aac33e74c4b47f8f35202e89b89025b03e6eb3aa605f7",
        "a213c71daca0e051d21d0f2e65687b5529327a0760223f1f01d756b2399c4102",
        (
            ((
                b'    output logic [6:0] trace_gapk_cpu_base,\n'
                b'    output logic trace_gapk_bus_phase,trace_gapk_irq_take,trace_gapk_sleep_exit,\n'
            ), (
                b'    output logic [6:0] trace_gapk_cpu_base,\n'
                b'    output logic [6:0] trace_gapk_cpu_wram,\n'
                b'    output logic [3:0] trace_gapk_cpu_detail,\n'
                b'    output logic [1:0] trace_gapk_data_wait, trace_gapk_ifill,\n'
                b'    output logic trace_gapk_bus_phase,trace_gapk_irq_take,trace_gapk_sleep_exit,\n'
            )),
            ((
                b'`ifdef FES_DC_GAPC_DIAGNOSTIC\n'
                b'        .trace_gapk_cpu_base,.trace_gapk_irq_take,.trace_gapk_sleep_exit,\n'
                b'`endif\n'
            ), (
                b'`ifdef FES_DC_GAPC_DIAGNOSTIC\n'
                b'        .trace_gapk_cpu_base,.trace_gapk_cpu_wram,.trace_gapk_cpu_detail,.trace_gapk_data_wait,.trace_gapk_ifill,\n'
                b'        .trace_gapk_irq_take,.trace_gapk_sleep_exit,\n'
                b'`endif\n'
            )),
        ),
    ),
    "fes_dreamcast_vram_axi.sv": (
        "a1a71fd69dc42e85ff8952ddf86b08f1834768d4d3cc6756d692afeb77eb5f67",
        "1f51220a257b287390fc4f978307e457f694d5f9cc017b3ab73e1a489de7b16c",
        (
            ((
                b'    input  logic sys_cpu_owner,\n'
                b'    output logic [2:0] trace_wram_phase,\n'
                b'    output logic [6:0] trace_wram_events,\n'
            ), (
                b'    input  logic sys_cpu_owner,\n'
                b'    input  logic [3:0] sys_cpu_wram_tag,\n'
                b'    output logic [2:0] trace_wram_phase,\n'
                b'    output logic [3:0] trace_wram_tag,\n'
                b'    output logic [9:0] trace_wram_context,\n'
                b'    output logic [6:0] trace_wram_events,\n'
            )),
            ((
                b'    logic wm_first_seen, wm_wide_done, wm_word_seen, wm_poison;\n'
                b'    wire wm_offer = sys_valid && sys_ram && sys_cpu_owner;\n'
            ), (
                b'    logic wm_first_seen, wm_wide_done, wm_word_seen, wm_poison;\n'
                b'    logic [3:0] wm_tag;\n'
                b'    wire wm_offer = sys_valid && sys_ram && sys_cpu_owner;\n'
            )),
            ((
                b'    assign trace_wram_write = !reset && (wm_active ? wm_write : wm_offer && |sys_mask);\n'
                b"    assign trace_wram_events = reset ? 7'd0 :\n"
            ), (
                b'    assign trace_wram_write = !reset && (wm_grant ? selected_write :\n'
                b'                                          wm_active ? wm_write : wm_offer && |sys_mask);\n'
                b'    // External SEND is CPU-owned at pregrant. An accepted owner holds this\n'
                b'    // token through the terminal response, including the logical refill.\n'
                b'    // A poisoned slot hides its phase, not its owner in the failure log.\n'
                b"    assign trace_wram_tag = trace_wram_phase==WM_IDLE && !wm_bad ? 4'b0 :\n"
                b'                            wm_grant || !wm_active ? sys_cpu_wram_tag : wm_tag;\n'
                b'    assign trace_wram_context = {state, !reset && (wm_active || wm_offer),\n'
                b"        wm_b && axi_bresp!=0, wm_r && !axi_rlast, wm_r && axi_rresp!=0,\n"
                b'        wm_grant && sys_address[1:0]!=0, wm_active && !memory_ready, wm_active && wm_poison};\n'
                b"    assign trace_wram_events = reset ? 7'd0 :\n"
            )),
            ((
                b"            {wm_active,wm_write,wm_addr_seen,wm_last_w_seen,wm_first_seen,wm_wide_done,wm_word_seen,wm_poison} <= '0;\n"
                b'        end else if (wm_grant) begin\n'
            ), (
                b"            {wm_active,wm_write,wm_addr_seen,wm_last_w_seen,wm_first_seen,wm_wide_done,wm_word_seen,wm_poison} <= '0;\n"
                b'            wm_tag <= 0;\n'
                b'        end else if (wm_grant) begin\n'
            )),
            ((
                b'            wm_poison <= wm_bad;\n'
                b'            wm_write <= selected_write;\n'
            ), (
                b'            wm_poison <= wm_bad;\n'
                b'            wm_tag <= sys_cpu_wram_tag;\n'
                b'            wm_write <= selected_write;\n'
            )),
        ),
    ),
}


def expected_sha256(name, stock_sha256):
    stock, derived, _ = PORTS[name]
    if stock_sha256 != stock:
        raise ValueError(f"unreviewed GPJ1 source: {name}")
    return derived


def derive(name, source):
    expected = expected_sha256(name, sha256(source).hexdigest())
    for old, new in PORTS[name][2]:
        if source.count(old) != 1:
            raise ValueError(f"changed GPJ1 derivation anchor: {name}")
        source = source.replace(old, new, 1)
    if sha256(source).hexdigest() != expected:
        raise ValueError(f"changed GPJ1 derivation output: {name}")
    return source
