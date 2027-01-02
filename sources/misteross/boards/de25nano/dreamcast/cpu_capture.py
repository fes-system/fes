"""Compose the fixed-slot Dreamcast writer with the shared DE25 scanout window."""
import hashlib
import json
import re
import shutil
import xml.etree.ElementTree as ET

from boards.de25nano.scanout.shared_resets import checked_file, instance_ports

KEY = "dreamcast_cpu_capture"
POLICY = "fixed-slot-cpu-hdmi-v1"
FIFO_POLICY = "window-generated-read-response-v1"
WRITE_FIFO_KEY = "dreamcast_hps_write_fifo"
WRITE_FIFO_POLICY = "window-write-response-ram-v1"
WRITE_FIFO_NI = ("qsys_top/altera_merlin_axi_slave_ni_19135/synth/"
                 "qsys_top_altera_merlin_axi_slave_ni_19135_ujs2g7a.sv")
WRITE_FIFO_SOURCE_HASHES = {
    WRITE_FIFO_NI: "be457f8cc2949d7710ee9ca1b5308a04aa9f1389d76e37f0538dde34d2d95d5b",
    "qsys_top/altera_merlin_axi_slave_ni_19135/synth/"
    "qsys_top_altera_merlin_axi_slave_ni_altera_avalon_sc_fifo_19135_uxmrrcq.v":
        "6d03d0d03713bdadeb672e4a916845f1773e9c175e857e6835cc8e58844d5887",
    "qsys_top/altera_mm_interconnect_1920/synth/qsys_top_altera_mm_interconnect_1920_mr6h2aa.v":
        "92118ec0844365c7977e21cb590182449670b2b14dc2e01d1ebf1a6826514913",
    "qsys_top/altera_avalon_sc_fifo_1932/synth/qsys_top_altera_avalon_sc_fifo_1932_22gxxgi.v":
        "c564a429fc05dd521d9000ba7c696247266d952ab33103849f7e95dbc38b9881",
}
WRITE_FIFO_COMPILED_SHA256 = "f37bcfa9a7f7c84097575740fbb129417814b9db3874b69ab98cfa0fef233091"
WRITER = "fes_dreamcast_frame_capture_window"
EXPORT = "fes_dreamcast_frame_export"
# Directions at the Dreamcast sidecar. The shared scanout component has the
# opposite directions, and its Win Avalon interface uses byte addresses.
LINK = {
    "hold": ("output", 1), "window_idle": ("output", 1),
    "grant_valid": ("input", 1), "grant_base": ("input", 32),
    "fault_clear": ("input", 1), "fault_port": ("output", 3),
    "fault_no_grant": ("output", 1), "fault_outside": ("output", 1),
    "win_write": ("output", 1), "win_address": ("output", 32),
    "win_burstcount": ("output", 8), "win_writedata": ("output", 128),
    "win_byteenable": ("output", 16), "win_waitrequest": ("input", 1),
    "win_writeresponsevalid": ("input", 1), "win_response": ("input", 2),
}
CSR = {
    "address": ("input", 6), "read": ("input", 1), "write": ("input", 1),
    "byteenable": ("input", 4), "writedata": ("input", 32),
    "readdata": ("output", 32), "readdatavalid": ("output", 1),
    "writeresponsevalid": ("output", 1), "response": ("output", 2),
    "waitrequest": ("output", 1),
}
WIN = {key[4:]: spec for key, spec in LINK.items() if key.startswith("win_")}
WIN_BUS = {**WIN, "burstcount": ("output", 4)}
WIN_PROPERTIES = """
add_interface win avalon start
set_interface_property win associatedClock machine_clk
set_interface_property win associatedReset machine_reset
set_interface_property win addressUnits SYMBOLS
set_interface_property win bitsPerSymbol 8
set_interface_property win burstcountUnits WORDS
set_interface_property win maximumPendingWriteTransactions 1
set_interface_property win waitrequestAllowance 0
set_interface_property win linewrapBursts false
set_interface_property win burstOnBurstBoundariesOnly false
"""
CSR_PROPERTIES = """
add_interface window avalon end
set_interface_property window associatedClock clk_sys
set_interface_property window associatedReset reset
set_interface_property window addressUnits SYMBOLS
set_interface_property window bitsPerSymbol 8
set_interface_property window explicitAddressSpan 64
set_interface_property window maximumPendingReadTransactions 1
set_interface_property window maximumPendingWriteTransactions 1
set_interface_property window minimumResponseLatency 1
set_interface_property window readWaitTime 0
set_interface_property window writeWaitTime 0
set_interface_property window waitrequestAllowance 0
"""


def logical_pin(name):
    return "fes_dc_capture_" + name.removeprefix("capture_").removeprefix("win_")


def sidecar_ports():
    return {"capture_" + name: (direction, f"[{width - 1}:0]" if width > 1 else "")
            for name, (direction, width) in LINK.items()}


def capture_rtl(instance):
    view = {"clk": "clk", "reset_n": "fabric_reset_n",
            "monitor_tick": "monitor_tick", "monitor_pcm": "monitor_pcm",
            "frame_start": "field_start || capture_retry",
            "fb_enable": "pvr_fb_read_control[0] && !capture_suppress", "scanout_239_enable": "scanout_239_enable",
            "fb_depth": "pvr_fb_read_control[3:2]", "fb_size": "pvr_fb_read_size[29:0]",
            "fb_address": "pvr_fb_read_address", "field_number": "pvr_field_number",
            "scanout_latch": "scanout_latch",
            "capture_busy": "capture_busy", "capture_drop": "", "capture_fault": "capture_write_error",
            "video_fault": "video_copy_fault",
            "memory_read": "video_read", "memory_address": "video_address",
            "memory_beats_after_first": "video_beats_after_first", "memory_ready": "video_ready",
            "memory_fault": "video_fault", "memory_pixels": "video_pixels", "win_read": ""}
    return """    reg previous_vblank;
    wire capture_write_error;
    assign field_start = previous_vblank && !pvr_vblank;
    wire [2:0] capture_guard_fault;
    assign capture_hold = !capture_running || !memory_ready;
    assign capture_fault_port = capture_guard_fault | {2'b0, capture_transfer_fault};
    always @(posedge clk) begin
        if (!fabric_reset_n) begin
            previous_vblank <= 0;
            capture_transfer_fault <= 0;
        end else begin
            previous_vblank <= pvr_vblank;
            if (capture_fault_clear)
                capture_transfer_fault <= 0;
            if (capture_write_error)
                capture_transfer_fault <= 1;
        end
    end
""" + instance(WRITER, "capture_writer", {
        **view, **{name: "capture_" + name for name in LINK if name != "fault_port"},
        "fault_port": "capture_guard_fault",
    })


def _port_tcl(interface, prefix, ports):
    return "".join(f"add_interface_port {interface} {prefix}{name} {name} {direction.title()} {width}\n"
                   for name, (direction, width) in ports.items())


PLAYABLE_SCANOUT_SHA256 = "df81ac9138b074457ba6a80578b749d7001bad374c59ff3bc0b542bae70bc785"


def verify_playable_scanout(project):
    rtl = project / "fes_mailbox" / "fes_de25_min_scanout.v"
    if hashlib.sha256(rtl.read_bytes()).hexdigest() != PLAYABLE_SCANOUT_SHA256:
        raise ValueError("Unexpected playable Dreamcast scanout RTL")


def compact_scanout(scanout, text):
    """Share submit writes, validate the fixed grant and qualify the snapshot payload."""
    if hashlib.sha256(text.encode()).hexdigest() != "85686f93f74118decbea2d0cdb4c56cdbd4b5bb669ee8c4ce98fde8151fec39c":
        raise ValueError("Unexpected shared Dreamcast scanout template")
    text = scanout.replace_once(text,
        """
    reg [31:0] frozen [0:12];
""",
        """
    reg [31:0] frozen [0:12];
    // Snapshot while unconfigured must read zero even after the next grant.
    // Keep the marker explicit so untouched power-up contents stay observable.
    reg snapshot_unconfigured = 1'b0;
""")
    text = scanout.replace_once(text,
        """
    wire [32:0] staged_end = {1'b0, staged[0]} + {1'b0, staged[2]};
    wire staged_span_8m  = (staged[2] == `FES_DE25_SCANOUT_ALLOCATION_BYTES);
    wire staged_span_16m = ENABLE_1080P && (staged[2] == `FES_DE25_SCANOUT_ALLOCATION_BYTES1080P);
    wire staged_slot1_overflows_8m = ENABLE_1080P && (mode_1080p_req_val || mode_1080p_act_val) &&
        !(configured ? grant_is_16m : staged_span_16m) && staged[6][0];
""",
        """
    localparam [32:0] GRANT_END_LIMIT = 33'h100000000 - {1'b0, `FES_DE25_SCANOUT_ALLOCATION_BYTES};
    wire staged_span_16m = 1'b0;
""")
    text = scanout.replace_once(text,
        """
        (staged_span_8m || staged_span_16m) && !staged_slot1_overflows_8m &&
        (staged_end <= 33'h100000000) &&
""",
        """
        (staged[2] == `FES_DE25_SCANOUT_ALLOCATION_BYTES) && ({1'b0, staged[0]} <= GRANT_END_LIMIT) &&
""")
    text = scanout.replace_once(text,
        """
    wire [15:0] diag_resp_next = (outstanding != 9'd0 && !avm_readdatavalid) ?
""",
        """
    wire diag_resp_waiting = (outstanding != 9'd0) && !avm_readdatavalid;
    wire diag_cmd_waiting = avm_read && avm_waitrequest;
    wire [15:0] diag_resp_next = diag_resp_waiting ?
""")
    text = scanout.replace_once(text,
        """
    wire [15:0] diag_cmd_next = (avm_read && avm_waitrequest) ?
""",
        """
    wire [15:0] diag_cmd_next = diag_cmd_waiting ?
""")
    text = scanout.replace_once(text,
        """
    wire [15:0] diag_resp_eff_max = (diag_resp_next > diag_resp_max) ? diag_resp_next : diag_resp_max;
    wire [15:0] diag_cmd_eff_max  = (diag_cmd_next > diag_cmd_max) ? diag_cmd_next : diag_cmd_max;
""",
        """
    // Compare the old count in parallel with the saturating increment.
    wire [15:0] diag_resp_eff_max = diag_resp_waiting && (diag_resp_gap >= diag_resp_max) ?
        diag_resp_next : diag_resp_max;
    wire [15:0] diag_cmd_eff_max = diag_cmd_waiting && (diag_cmd_age >= diag_cmd_max) ?
        diag_cmd_next : diag_cmd_max;
""")
    text = scanout.replace_once(text,
        """
    wire        will_enable = video_enable || submit_accepted_now;

""",
        """
    wire        will_enable = video_enable || submit_accepted_now;

    wire [31:0] stage_wdata = legal_clear ? 32'd0 : writedata;
""")
    text = scanout.replace_once(text,
        """
            snapshot_serial <= 32'd0;
""",
        """
            snapshot_serial <= 32'd0;
            snapshot_unconfigured <= 1'b0;
""")
    text = scanout.replace_once(text,
        """
                    `FES_DE25_SCANOUT_SNAPSHOT_GENERATION_LO_OFFSET:readdata <= frozen[1];
                    `FES_DE25_SCANOUT_SNAPSHOT_GENERATION_HI_OFFSET:readdata <= frozen[2];
                    `FES_DE25_SCANOUT_SNAPSHOT_ACCEPTED_SEQUENCE_OFFSET: readdata <= frozen[3];
""",
        """
                    `FES_DE25_SCANOUT_SNAPSHOT_GENERATION_LO_OFFSET:readdata <= !snapshot_unconfigured ? frozen[1] : 32'd0;
                    `FES_DE25_SCANOUT_SNAPSHOT_GENERATION_HI_OFFSET:readdata <= !snapshot_unconfigured ? frozen[2] : 32'd0;
                    `FES_DE25_SCANOUT_SNAPSHOT_ACCEPTED_SEQUENCE_OFFSET: readdata <= !snapshot_unconfigured ? frozen[3] : 32'd0;
""")
    text = scanout.replace_once(text,
        """
                    `FES_DE25_SCANOUT_SNAPSHOT_CURRENT_SEQUENCE_OFFSET: readdata <= frozen[5];
""",
        """
                    `FES_DE25_SCANOUT_SNAPSHOT_CURRENT_SEQUENCE_OFFSET: readdata <= !snapshot_unconfigured ? frozen[5] : 32'd0;
""")
    text = scanout.replace_once(text,
        """
                    `FES_DE25_SCANOUT_SNAPSHOT_UNDERFLOWS_OFFSET:   readdata <= frozen[8];
""",
        """
                    `FES_DE25_SCANOUT_SNAPSHOT_UNDERFLOWS_OFFSET:   readdata <= !snapshot_unconfigured ? frozen[8] : 32'd0;
""")
    text = scanout.replace_once(text,
        """
                    `FES_DE25_SCANOUT_SNAPSHOT_GRANT_LO_OFFSET:     readdata <= frozen[10];
""",
        """
                    `FES_DE25_SCANOUT_SNAPSHOT_GRANT_LO_OFFSET:     readdata <= !snapshot_unconfigured ? frozen[10] : 32'd0;
""")
    text = scanout.replace_once(text,
        """
            if (write && stage_write) begin
""",
        """
            for (field = 0; field < 7; field = field + 1)
""")
    text = scanout.replace_once(text,
        """
                    if (byteenable[lane_i]) staged[stage_index][8*lane_i +: 8] <= writedata[8*lane_i +: 8];
            end
""",
        """
                    if (legal_clear || (write && stage_write && field[2:0] == stage_index && byteenable[lane_i]))
                        staged[field][8*lane_i +: 8] <= stage_wdata[8*lane_i +: 8];
""")
    text = scanout.replace_once(text,
        """
                    grant_base <= staged[0];
                    grant_span <= staged[2];
""",
        """
                    grant_base <= {staged[0][31:5],5'd0};
                    grant_span <= `FES_DE25_SCANOUT_ALLOCATION_BYTES;
""")
    text = scanout.replace_once(text,
        """
                grant_base <= 32'd0;
""",
        """
                // Only configured readers consume the grant. Pending can
                // assert only after submit has loaded all three words.
""")
    text = scanout.replace_once(text,
        """
                generation <= 64'd0;
                accepted_sequence <= 32'd0;
""",
        """
""")
    text = scanout.replace_once(text,
        """
                for (field = 0; field < 7; field = field + 1) staged[field] <= 32'd0;
""",
        """
""")
    text = scanout.replace_once(text,
        """
                snapshot_serial <= snapshot_serial + 32'd1;
""",
        """
                snapshot_serial <= snapshot_serial + 32'd1;
                snapshot_unconfigured <= !configured;
""")
    text = scanout.replace_once(text,
        """
                frozen[5]  <= configured ? current_sequence : 32'd0;
""",
        """
                frozen[5]  <= current_sequence;
""")
    text = scanout.replace_once(text,
        """
                frozen[8]  <= configured ? underflows : 32'd0;
""",
        """
                frozen[8]  <= underflows;
""")
    return text


def integrate(dc, scanout, hps, project, top, *, playable=False):
    """Reuse the standard Win route and extend the staged minimal scanout component."""
    board = dc.load(dc.HERE.parent / "machine/board.py", "dc_capture_board")
    directory = project / "fes_mailbox"
    controller = "fes_de25_hps_window_control.v"
    header_path = "generated/fes_de25_hps_window.vh"
    shared = dc.HERE.parent / "shared-rtl"
    shutil.copyfile(shared / controller, directory / controller)
    header = (shared / header_path).read_bytes()
    (directory / header_path).write_bytes(header)
    offset = board.window_offset({board.BOARD + "shared-rtl/" + header_path: header})
    # The writer uses the existing Dreamcast sidecar's 100 MHz clock/reset.
    # On the HPS side use the standard board scanout reset as the bridge peer.
    window = board.window_script(offset).replace("fes_machine_clk.out_clk", "fes_gdrom_clock.out_clk")
    window = scanout.replace_once(window,
        "add_connection fes_scanout_system_reset.out_reset fes_scanout.machine_reset",
        "add_connection fes_gdrom_reset.out_reset fes_scanout.machine_reset")
    window = scanout.replace_once(window,
        "add_connection fes_scanout_system_reset.out_reset fes_win_cdc.s0_reset",
        "add_connection fes_gdrom_reset.out_reset fes_win_cdc.s0_reset")
    window = scanout.replace_once(window, "MAX_BURST_SIZE 128 COMMAND_FIFO_DEPTH 4 RESPONSE_FIFO_DEPTH 512",
                                  "MAX_BURST_SIZE 8 COMMAND_FIFO_DEPTH 4 RESPONSE_FIFO_DEPTH 16")
    child = ("add_connection fes_gdrom_clock.out_clk fes_scanout.machine_clk\n" + window +
             "add_interface fes_dc_capture conduit end\n"
             "set_interface_property fes_dc_capture EXPORT_OF fes_scanout.capture\n")
    parent = (board.WINDOW_TOP + "add_interface fes_dc_capture conduit end\n"
              "set_interface_property fes_dc_capture EXPORT_OF subsys_periph.fes_dc_capture\n")
    script = project / "integrate-mailbox.tcl"
    text = scanout.replace_once(script.read_text(), "save_system $peripheral_system\n\n# Refresh",
                                child + "save_system $peripheral_system\n\n# Refresh")
    anchor = "save_system " + hps.tcl_word(project / "qsys_top.qsys") + "\n"
    script.write_text(scanout.replace_once(text, anchor, parent + anchor))

    tcl = directory / "fes_de25_min_scanout_hw.tcl"
    facing = {name: ("input" if direction == "output" else "output", width)
              for name, (direction, width) in LINK.items()}
    conduit = {name: spec for name, spec in facing.items() if not name.startswith("win_")}
    tcl.write_text(tcl.read_text() + f"""
add_fileset_file {controller} VERILOG PATH {controller}
add_fileset_file {header_path} VERILOG_INCLUDE PATH {header_path}
add_interface machine_clk clock sink
add_interface_port machine_clk machine_clk clk Input 1
add_interface machine_reset reset sink
set_interface_property machine_reset associatedClock machine_clk
set_interface_property machine_reset synchronousEdges DEASSERT
add_interface_port machine_reset machine_reset_n reset_n Input 1
add_interface capture conduit end
set_interface_property capture associatedClock machine_clk
set_interface_property capture associatedReset machine_reset
""" + CSR_PROPERTIES + _port_tcl("window", "window_", CSR) +
        WIN_PROPERTIES + _port_tcl("win", "win_", WIN_BUS) + _port_tcl("capture", "capture_", conduit) +
        _port_tcl("capture", "capture_win_", {name: facing["win_" + name] for name in WIN}))
    rtl = directory / "fes_de25_min_scanout.v"
    signals = {
        "machine_clk": ("input", 1), "machine_reset_n": ("input", 1),
        **{"window_" + name: spec for name, spec in CSR.items()},
        **{"win_" + name: spec for name, spec in WIN_BUS.items()},
        **{"capture_" + name: spec for name, spec in facing.items()},
    }
    declarations = "".join(",\n    " + dc.declare(name, direction, f"[{width - 1}:0]" if width > 1 else "")
                           for name, (direction, width) in signals.items())
    text = rtl.read_text()
    if playable:
        text = compact_scanout(scanout, text)
    text = scanout.replace_once(text, "output wire [31:0]  scanout_errors\n);",
                                "output wire [31:0]  scanout_errors" + declarations + "\n);")
    controller_rtl = dc.instance("fes_de25_hps_window_control", "window_control", {
        "clk_sys": "clk_sys", "reset_n": "reset_n", "machine_clk": "machine_clk",
        "machine_reset_n": "machine_reset_n", "machine_drained": "capture_window_idle",
        "machine_held": "capture_hold", **{name: "window_" + name for name in CSR},
        **{name: "capture_" + name for name in conduit if name not in {"hold", "window_idle"}},
    })
    for name, (direction, _) in WIN.items():
        avm, sidecar = "win_" + name, "capture_win_" + name
        dst, src = (avm, sidecar) if direction == "output" else (sidecar, avm)
        if name == "burstcount":
            src += "[3:0]"
        controller_rtl += f"    assign {dst} = {src};\n"
    rtl.write_text(scanout.replace_once(text, "\nendmodule", "\n" + controller_rtl + "endmodule"))
    if playable:
        verify_playable_scanout(project)
    top = board.connect_window_reset(top)
    nets = "".join(dc.wire(name, spec) for name, spec in sidecar_ports().items())
    ports = "".join(f"    .{logical_pin(name)}({name}),\n"
                    for name in sidecar_ports())
    return scanout.replace_once(top, "qsys_top soc_inst (\n", nets + "qsys_top soc_inst (\n" + ports)


def replace_once(text, before, after):
    if text.count(before) != 1:
        raise ValueError("Dreamcast capture derivation source differs: " + before)
    return text.replace(before, after, 1)


CAPTURE_PORTS = """,
    output wire capture_running,
    input wire capture_start, capture_interrupted,
    output wire capture_suppress, capture_retry
);"""

# Observe writes before the memory adapter can combine or retire them.
# A field request still expires its predecessor even when held for rendering.
CAPTURE_HISTORY = """
    wire skip_repeat, defer_capture, retry_capture, expire_capture;
    assign capture_running = running;
    // A disabled field request expires an open source without opening another.
    assign capture_suppress = skip_repeat || defer_capture || expire_capture;
    assign capture_retry = retry_capture || expire_capture;
    fes_dreamcast_field_history field_history (
        .clk(clk),
        .reset(reset || !running || !memory_ready || holly_scene_fault || loader_valid || pvr_soft_reset[1]),
        .interrupted(capture_interrupted),
        .fb_address(pvr_fb_read_address), .fb_size(pvr_fb_read_size[29:0]),
        .fb_depth(pvr_fb_read_control[3:2]), .fb_enable(pvr_fb_read_control[0]),
        .field_number(pvr_field_number), .scanout_latch(scanout_latch),
        .scaler(pvr_scaler_control[18:0]), .start_render(trace_render[0]),
        .frame_done(holly_frame_done),
        .writing(core_pvr_mem_valid && core_pvr_mem_write && select_vram),
        .writer(framebuffer_write), .linear(core_pvr_mem_address[24]),
        .address(core_pvr_mem_address[22:2]),
        .field_start(capture_start), .vblank(pvr_vblank),
        .defer_capture, .retry_capture, .skip_repeat, .expire_capture
    );
"""


def system_with_running(text, replace_once):
    head, body = text.split(");", 1)
    body = replace_once(body, "\nendmodule\n", "\n" + CAPTURE_HISTORY + "endmodule\n")
    return head.rstrip() + CAPTURE_PORTS + body


def original_system(text, replace_once):
    text = replace_once(text, CAPTURE_PORTS, "\n);")
    return replace_once(text, CAPTURE_HISTORY, "")



# The measured AICA setup uses two 50 MHz clocks for tRCD and tRP, and
# four for tRC. Bind the five values that changed in the shared -6 PHY
# defaults locally, as in the deadline and pin-level simulations.
WAVE_PHY = """    fes_sdram_de25 #(.CLK_PS(20000), .BURST(8), .READ_SAMPLE_PS(20000), .CAPTURE_PS(10000),
                     .T_RCD_PS(22500), .T_RP_PS(22500), .T_RAS_PS(45000),
                     .T_RC_PS(67500), .T_RRD_PS(15000)) wave_phy ("""


def check_wave_phy(project):
    top = project / "dreamcast/de25nano_dreamcast.sv"
    text = top.read_text()
    if text.count(WAVE_PHY) != 1 or text.count(" wave_phy (") != 1:
        raise ValueError("Dreamcast CPU HDMI wave SDRAM timing changed")


def connect_capture_field(text):
    """Keep actual field parity even when the writer retries a dropped capture."""
    timing = "    wire capture_running, pvr_vblank, field_start, capture_busy;\n"
    text = replace_once(text, timing, timing + "    wire pvr_field_number;\n")
    return replace_once(text, "        .pvr_field_number(),\n",
                        "        .pvr_field_number(pvr_field_number),\n")


def verify_capture_field(text):
    if (text.count("    wire pvr_field_number;\n") != 1 or
            instance_ports(text, "console").get("pvr_field_number") != "pvr_field_number" or
            instance_ports(text, "capture_writer").get("field_number") != "pvr_field_number"):
        raise ValueError("Dreamcast capture field must come from the PVR field output")


def stage_board(dc, scanout, staging):
    """Select CPU scanout and preserve the measured wave memory timing."""
    one = scanout.replace_once
    top = staging / (dc.PROJECT + ".sv")
    text = top.read_text()
    text = one(text,
               "    fes_sdram_de25 #(.CLK_PS(20000), .BURST(8), .READ_SAMPLE_PS(20000), .CAPTURE_PS(10000)) wave_phy (",
               WAVE_PHY)
    old = dc.ports(text)
    if {name: old[name] for name in dc.LIVE_VIDEO} != dc.LIVE_VIDEO:
        raise ValueError("Dreamcast native scanout ports changed")
    old_ports = {name: spec for name, spec in old.items() if name not in dc.LIVE_VIDEO}
    text = dc.header(dc.PROJECT, old_ports | sidecar_ports()) + text.split(");\n", 1)[1]
    anchor = "    wire scanout_latch, scanout_239_enable;\n"
    text = one(text, anchor, anchor +
               "    wire video_copy_fault;\n    wire monitor_tick;\n    wire [31:0] monitor_pcm;\n"
               "    wire capture_running, pvr_vblank, field_start, capture_busy;\n"
               "    wire capture_suppress, capture_retry;\n    reg capture_transfer_fault;\n")
    text = one(text, "        .rate_overflow(rate_overflow)\n",
               "        .monitor_tick(monitor_tick),\n        .monitor_pcm(monitor_pcm),\n"
               "        .rate_overflow(rate_overflow)\n")
    anchor = "        .scanout_latch(scanout_latch),\n        .scanout_239_enable(scanout_239_enable),\n"
    text = one(text, anchor, anchor +
               "        .capture_running(capture_running),\n"
               "        .capture_interrupted(capture_hold || video_copy_fault ||\n"
               "                             (capture_busy && field_start)),\n"
               "        .capture_start(field_start),\n"
               "        .capture_suppress(capture_suppress),\n"
               "        .capture_retry(capture_retry),\n")
    text = one(text, "        .pvr_vblank(),\n", "        .pvr_vblank(pvr_vblank),\n")
    pattern = r"(?ms)^    fes_dreamcast_scanout scanout \(\n.*?^    \);\n"
    text, count = re.subn(pattern, lambda _: capture_rtl(dc.instance), text)
    if count != 1:
        raise ValueError("Dreamcast expected one native scanout endpoint")
    text = connect_capture_field(text)
    verify_capture_field(text)
    top.write_text(text)
    system = staging / (dc.SYSTEM + ".sv")
    system.write_text(system_with_running(system.read_text(), one))
    boot = staging / (dc.HPS_BOOT + ".sv")
    text = one(boot.read_text(), "    wire vram = cursor[31:23] == 9'h004;\n", "")
    text = one(text, "firmware || vram ||", "firmware ||")
    text = one(text, "if (firmware || vram)", "if (firmware)")
    text = one(text, ", CLAIM = 32'h434c414d,\n                            FRAME_READBACK_ID = 32'h46425231; // FBR1",
               ", CLAIM = 32'h434c414d;")
    boot.write_text(one(text, "owner && cursor == 28 ? FRAME_READBACK_ID : '1", "'1"))
    files = [staging / (name + ".sv") for name in (WRITER, EXPORT)]
    for path in files:
        shutil.copyfile(dc.HERE / path.name, path)
    qsf = staging / (dc.PROJECT + ".qsf")
    qsf.write_text(one(qsf.read_text(), "set_global_assignment -name SYSTEMVERILOG_FILE fes_dreamcast_scanout.sv\n",
                       "".join(f"set_global_assignment -name SYSTEMVERILOG_FILE {path.name}\n" for path in files)))
    receipt = staging / "inputs.json"
    values = json.loads(receipt.read_text())
    values[KEY] = POLICY
    digests = values["source_sha256"]
    del digests["fes_dreamcast_scanout.sv"]
    for path in (top, system, boot, qsf, *files):
        digests[path.name] = hashlib.sha256(path.read_bytes()).hexdigest()
    receipt.write_text(json.dumps(values, indent=2) + "\n")


def verify_generated(dc, scanout, hps, project):
    """Check writer/control pins, both clocks and return path through the generated fabric."""
    verify_capture_field((project / "dreamcast/de25nano_dreamcast.sv").read_text())
    wiring = instance_ports((project / "golden_top.v").read_text(), "soc_inst")
    pins = {logical_pin(name): name for name in sidecar_ports()}
    if {name: net for name, net in wiring.items() if name.startswith("fes_dc_capture_")} != pins:
        raise ValueError("Dreamcast physical-top capture bindings differ")
    system = (project / "qsys_top/synth/qsys_top.v").read_text()
    child = instance_ports(system, "subsys_periph")
    if any(child.get(name) != name for name in pins):
        raise ValueError("Dreamcast capture conduit changed across Qsys")
    tree = ET.parse(project / "qsys_top/qsys_top.sopcinfo")
    modules = {module.get("path"): module for module in tree.findall("module")}
    endpoint = modules["subsys_periph.fes_scanout"]
    bridge = modules["subsys_periph.fes_win_cdc"]
    if endpoint.get("kind") != "fes_de25_min_scanout" or bridge.get("kind") != "mm_ccb":
        raise ValueError("Dreamcast capture window endpoint or bridge differs")
    for interface, expected in (("window", CSR), ("win", WIN_BUS)):
        actual = hps.component_ports(endpoint, interface)
        if actual != {name: (direction.title(), width) for name, (direction, width) in expected.items()}:
            raise ValueError(f"Dreamcast generated capture {interface} ports differ: {actual!r}")
    board = dc.load(dc.HERE.parent / "machine/board.py", "dc_capture_board")
    fields, _ = scanout.referenced_parameters(project, bridge, hps)
    checked = scanout.require_parameters(fields, {**board.WINDOW_BRIDGE,
        "MAX_BURST_SIZE": 8, "RESPONSE_FIFO_DEPTH": 16, "ADDRESS_UNITS": "SYMBOLS"}, "fes_win_cdc")
    expected = {
        ("clock", "subsys_periph_fes_gdrom_clock.out_clk", "subsys_periph_fes_win_cdc.s0_clk"),
        ("clock", "subsys_periph_periph_clk.out_clk", "subsys_periph_fes_win_cdc.m0_clk"),
        ("reset", "subsys_periph_fes_gdrom_reset.out_reset", "subsys_periph_fes_win_cdc.s0_reset"),
        ("reset", "subsys_periph_fes_scanout_system_reset.out_reset", "subsys_periph_fes_win_cdc.m0_reset"),
    }
    routes = {(link.get("kind"), link.get("start"), link.get("end")) for link in tree.findall("connection")}
    if not expected <= routes:
        raise ValueError(f"Dreamcast capture bridge clock/reset routes differ: {sorted(expected - routes)}")
    return {"bridge": checked, "routes": sorted(expected), "latency": board.verify_window_latency(project)}


def write_response_storage(scanout, directory, *, apply=False):
    """Select RAM for the generated write metadata queue and bind the exact transformation.

    The generated FIFO has 16 entries, 301 input bits, and empty latency one.
    Its sibling read queue continues to use the generated register storage.
    """
    project = directory / "project"
    path = checked_file(project, WRITE_FIFO_NI)
    original_path = checked_file(directory, "dreamcast-hps-write-fifo-original.sv")
    original = (path if apply else original_path).read_bytes()
    for name, digest in WRITE_FIFO_SOURCE_HASHES.items():
        data = original if name == WRITE_FIFO_NI else checked_file(project, name).read_bytes()
        if hashlib.sha256(data).hexdigest() != digest:
            raise ValueError(f"Dreamcast HPS write FIFO generated source differs: {name}")
    text = original.decode()
    begin = text.index(".FIFO_DEPTH          (WRITE_ACCEPTANCE_CAPABILITY),")
    end = text.index(") write_rsp_fifo (", begin)
    derived = (text[:begin] + replace_once(
        text[begin:end], ".USE_MEMORY_BLOCKS   (USE_MEMORY_BLOCKS),",
        ".USE_MEMORY_BLOCKS   (1),") + text[end:]).encode()
    if hashlib.sha256(derived).hexdigest() != WRITE_FIFO_COMPILED_SHA256:
        raise ValueError("Dreamcast HPS write FIFO compiled source differs")
    generation_path = checked_file(directory, "generation.json")
    generation = json.loads(generation_path.read_text())
    receipt = {"policy": WRITE_FIFO_POLICY, "instance": "write_rsp_fifo",
               "path": WRITE_FIFO_NI, "source_sha256": WRITE_FIFO_SOURCE_HASHES,
               "compiled_sha256": WRITE_FIFO_COMPILED_SHA256}
    if apply:
        if WRITE_FIFO_KEY in generation:
            raise ValueError("Dreamcast HPS write FIFO already selected")
        with original_path.open("xb") as output:
            output.write(original)
        path.write_bytes(derived)
        generation[WRITE_FIFO_KEY] = receipt
        generation_path.write_text(json.dumps(generation, indent=2, sort_keys=True) + "\n")
    elif path.read_bytes() != derived or generation.get(WRITE_FIFO_KEY) != receipt:
        raise ValueError("Dreamcast HPS write FIFO source or generation receipt differs")
    return receipt
