"""GPJ1 observation port overlays, selected only for private GAPC inputs.

Each overlay binds the unmodified stock source and the deterministic staged
bytes. Keeping the stock leaves intact preserves the existing signoff pins.
"""

from hashlib import sha256

OUTPUT_KEY = "gapc_joined_rtl_sha256"


# basename -> (reviewed stock digest, exact diagnostic digest, edits)
PORTS = {
    "fes_sh4.sv": (
        "4f919b15cfdba8fc38521cfeed259b48fc80791f44d97c211fc74fc3749d988e",
        "6a3cec6c7b66c2233b31d2df71300d637b58ff2f608c4f096c7d61273768ec95",
        (
            ((
                b'    output logic [6:0] trace_gapk_cpu_base,\n'
                b'    output logic trace_gapk_irq_take, trace_gapk_sleep_exit,\n'
                b'`endif\n'
            ), (
                b'    output logic [6:0] trace_gapk_cpu_base,\n'
                b'    output logic [6:0] trace_gapk_cpu_wram,\n'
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
                b'`endif\n'
            )),
        ),
    ),
    "fes_sh4_bram_system.sv": (
        "05eaaf0ef7b69d0249b60d96573b75779745526c9e0e90fb95f6120069e0a306",
        "8d45d957b8c9eedf060dc5b3983fa71954fc69323c7e0b91f54c18afb9b73834",
        (
            ((
                b'    output logic [6:0] trace_gapk_cpu_roles,\n'
                b'    output logic [1:0] trace_gapk_irq_sources,trace_gapk_w1c,\n'
            ), (
                b'    output logic [6:0] trace_gapk_cpu_roles,\n'
                b'    output logic [6:0] trace_gapk_cpu_wram,\n'
                b'    output logic [1:0] trace_gapk_irq_sources,trace_gapk_w1c,\n'
            )),
            ((
                b'`ifdef FES_DC_GAPC_DIAGNOSTIC\n'
                b'        .trace_gapk_cpu_base,.trace_gapk_irq_take,.trace_gapk_sleep_exit,.trace_gapk_bus_phase,\n'
                b"        .trace_gapk_holly_irq_sources(use_holly_irq ? {trace_gapk_vblank,trace_gapk_other} : 2'b0),\n"
            ), (
                b'`ifdef FES_DC_GAPC_DIAGNOSTIC\n'
                b'        .trace_gapk_cpu_base,.trace_gapk_cpu_wram,.trace_gapk_irq_take,.trace_gapk_sleep_exit,.trace_gapk_bus_phase,\n'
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
        "914725412ef76a4cb02ec8745712870d1a3c7f93cf73ffe6aa41a66b76efd261",
        (
            ((
                b'    output logic [6:0] trace_gapk_cpu_base,\n'
                b'    output logic trace_gapk_bus_phase,trace_gapk_irq_take,trace_gapk_sleep_exit,\n'
            ), (
                b'    output logic [6:0] trace_gapk_cpu_base,\n'
                b'    output logic [6:0] trace_gapk_cpu_wram,\n'
                b'    output logic trace_gapk_bus_phase,trace_gapk_irq_take,trace_gapk_sleep_exit,\n'
            )),
            ((
                b'`ifdef FES_DC_GAPC_DIAGNOSTIC\n'
                b'        .trace_gapk_cpu_base,.trace_gapk_irq_take,.trace_gapk_sleep_exit,\n'
                b'`endif\n'
            ), (
                b'`ifdef FES_DC_GAPC_DIAGNOSTIC\n'
                b'        .trace_gapk_cpu_base,.trace_gapk_cpu_wram,.trace_gapk_irq_take,.trace_gapk_sleep_exit,\n'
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
