#!/usr/bin/env python3
"""Diagnostic explorer for a minimal DE25 HDMI+PR static shell (Phase A).

Never alters production packages or board recipes, and never programs hardware.
"""
from __future__ import annotations

import argparse
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys

QUARTUS_NEEDS_VENDOR = "de25"

HERE = Path(__file__).resolve().parent
LINK_PROOF = HERE.parent
BOARD = LINK_PROOF.parent
SHELL_RTL = BOARD / "hdmi_pr_shell"
MISTEROSS = BOARD.parents[1]
if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))
# Installs the Quartus lease's launch guard for this process.
from scripts.quartus_tools import quartus_lease  # noqa: E402
ROOT = BOARD.parents[3]
PROJECT = "golden_top"
DEVICE = "A5EB013BB23BE4SCS"


def load(path: Path, name: str):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def sha(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def run(cmd: list[str], cwd: Path, log_path: Path) -> None:
    from scripts.qsys_java import launch
    cmd, env = launch(cmd)
    log_path.parent.mkdir(parents=True, exist_ok=True)
    with log_path.open("w") as handle:
        proc = subprocess.run(cmd, cwd=cwd, env=env, stdout=handle, stderr=subprocess.STDOUT, check=False)
    if proc.returncode:
        tail = log_path.read_text(errors="replace").splitlines()[-40:]
        raise RuntimeError(f"command failed ({proc.returncode}): {' '.join(cmd)}\nLog tail:\n" + "\n".join(tail))


def resolve_quartus(explicit: Path | None) -> dict[str, Path]:
    root_dir = Path(explicit or os.environ.get("QUARTUS_ROOTDIR") or "/data/altera_pro/26.3")
    bin_dir = next((p for p in (root_dir / "quartus/bin", root_dir / "bin") if (p / "quartus_sh").is_file()), None)
    if bin_dir is None:
        raise RuntimeError(f"missing quartus_sh under {root_dir}")
    ver = subprocess.run([str(bin_dir / "quartus_sh"), "--version"], text=True,
                         stdout=subprocess.PIPE, stderr=subprocess.STDOUT, check=False)
    version = ver.stdout.strip()
    if ver.returncode or "26.3.0 Build 114" not in version or "SC Pro Edition" not in version:
        raise RuntimeError(f"requires Quartus 26.3.0 Build 114 SC Pro Edition; got {version}")
    tools = {"version": version}
    for name in ("quartus_sh", "quartus_syn", "quartus_fit", "quartus_ipgenerate", "quartus_cdb", "quartus_pfg", "quartus_asm", "quartus_sta"):
        p = bin_dir / name
        if not p.is_file():
            raise RuntimeError(f"missing {name} in {bin_dir}")
        tools[name] = p
    qsys = bin_dir.parents[1] / "qsys/bin/qsys-script"
    if not qsys.is_file():
        qsys = bin_dir.parent / "qsys/bin/qsys-script"
    tools["qsys_script"] = qsys
    return tools


def resolve_vendor_archive(explicit: Path | None) -> Path:
    candidate = explicit or (Path(os.environ["FES_DE25_VENDOR_ARCHIVE"]) if os.environ.get("FES_DE25_VENDOR_ARCHIVE") else None)
    if candidate is None or not candidate.is_file():
        raise RuntimeError("pass --vendor-archive or set FES_DE25_VENDOR_ARCHIVE")
    return candidate.resolve()


def parse_report_table(text: str, title: str) -> list[dict[str, str]]:
    match = re.search(r"^;\s*" + re.escape(title) + r"\s*;\s*$", text, re.MULTILINE)
    if match is None:
        return []
    block = text[match.end():].split("\n\n", 1)[0]
    rows = [[cell.strip() for cell in line.strip().strip(";").split(";")]
            for line in block.splitlines() if line.strip().startswith(";")]
    if len(rows) < 2 or any(len(row) != len(rows[0]) for row in rows):
        return []
    return [dict(zip(rows[0], row)) for row in rows[1:]]


def parse_logiclock_place_info(place_rpt: Path) -> list[dict[str, str]]:
    if not place_rpt.is_file():
        return []
    txt = place_rpt.read_text(errors="replace")
    for title in (
        "Logic Lock Region Resource Usage Summary",
        "Logic Lock Region Statistics",
        "Logic Lock Region Constraints",
        "Fitter Logic Lock Region Summary",
    ):
        rows = parse_report_table(txt, title)
        if rows:
            return rows
    return []


def inspect_pfg(tools: dict[str, Path], target: Path, cwd: Path, prefix: Path, *, check_integrity: bool) -> dict:
    info_log = prefix.with_suffix(".info.log")
    run([str(tools["quartus_pfg"]), "-i", str(target)], cwd, info_log)
    info_txt = info_log.read_text(errors="replace")
    rid = re.findall(r"^POF0 region ID:\s*(0x[0-9A-Fa-f]{8})\s*$", info_txt, re.M)
    rhash = re.findall(r"^POF0 hash:\s*([0-9A-Fa-f]{64})\s*$", info_txt, re.M)
    dev = re.findall(r"^Device name:\s*(\S+)\s*$", info_txt, re.M)
    out = {
        "file": target.name,
        "size_bytes": target.stat().st_size,
        "device": dev[0] if dev else None,
        "region_id": rid[0].lower() if rid else None,
        "hash": rhash[0].lower() if rhash else None,
    }
    if check_integrity:
        int_log = prefix.with_suffix(".integrity.log")
        run([str(tools["quartus_pfg"]), "--check_integrity", str(target)], cwd, int_log)
        int_txt = int_log.read_text(errors="replace")
        status = re.findall(r"^\s*Integrity status:\s*(\S+)\s*$", int_txt, re.M)
        out["integrity"] = status[0] if len(status) == 1 else "MISSING"
    return out


def parse_fit_summary(fit_rpt: Path) -> dict:
    txt = fit_rpt.read_text(errors="replace")
    summary = {}
    m = re.search(r"; Fitter Summary\s*;.*?\n\+[-+]+\+\n(.*?)\n\+[-+]+\+", txt, re.S)
    if m:
        for line in m.group(1).splitlines():
            cols = [c.strip() for c in line.strip(";").split(";")]
            if len(cols) >= 2:
                summary[cols[0]] = cols[1]
    entities = []
    idx = txt.find("; Fitter Resource Utilization by Entity")
    if idx != -1:
        for line in txt[idx:].splitlines()[4:]:
            if line.startswith("+---") and "Hierarchy" not in line:
                break
            cols = [c.strip() for c in line.strip(";").split(";")]
            if len(cols) < 17:
                continue
            full = cols[16]
            depth = 0 if full == "|" else full.count("|") + 1
            if depth <= 3 or "slot_inst" in full or "pr_bus_inst" in full or "fes_pr_control" in full or "fes_scanout" in full:
                alms = cols[1].split()[0]
                regs = cols[7].split()[0]
                m20k = cols[10].split()[0]
                dsp = cols[11].split()[0]
                entities.append({
                    "path": full,
                    "entity": cols[17],
                    "alms": alms,
                    "registers": regs,
                    "m20ks": m20k,
                    "dsps": dsp,
                })
    return {"summary": summary, "entities": entities}


def parse_sta_summary(sta_rpt: Path) -> list[dict]:
    txt = sta_rpt.read_text(errors="replace")
    rows = []
    for kind in ("Setup Summary", "Hold Summary", "Recovery Summary", "Removal Summary"):
        pattern = rf"; Slow .*? {kind}|; Fast .*? {kind}|; {kind}"
        for m in re.finditer(pattern, txt):
            header = txt[m.start():m.start() + 3000].splitlines()
            section_name = header[0].strip("; ")
            for line in header[4:]:
                if line.startswith("+---"):
                    break
                cols = [c.strip() for c in line.strip(";").split(";")]
                if len(cols) >= 3:
                    rows.append({"section": section_name, "clock": cols[0], "slack": cols[1], "tns": cols[2]})
    return rows


def prepare_minimal_hdmi_pr_project(output: Path, vendor_archive: Path, tools: dict, *, persona_entity: str = "hdmi_pr_persona_idle", persona_params: dict | None = None, ddr_bridge: bool = False, realcore_shell: bool = False, build_id_override: str | None = None) -> tuple[Path, dict]:
    scanout = load(BOARD / "scanout/build.py", "explore_scanout")
    head_rev = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
    dirty = subprocess.check_output(["git", "status", "--porcelain", "--untracked-files=normal"], cwd=ROOT, text=True).strip()
    revision = head_rev if not dirty else None
    if build_id_override is not None:
        if re.fullmatch(r"[0-9a-f]{32}", build_id_override) is None:
            raise ValueError(f"invalid build_id_override: {build_id_override!r}")
        build_id = build_id_override
    else:
        build_id = sha(f"hdmi-pr-explore-{head_rev}".encode())[:32]
    # Note: scanout.prepare uses git show(revision:...) when revision is given; fall back to working tree only if dirty without package_build_id
    scanout_out = output / "scanout-base"
    if revision is not None:
        scanout_out, _, hps, _ = scanout.prepare(vendor_archive, scanout_out, revision=revision, hps_first=True, linux_dma=True, package_build_id=build_id, window=ddr_bridge, minimal_scanout=True)
    else:
        scanout_out, _, hps, _ = scanout.prepare(vendor_archive, scanout_out, revision=None, hps_first=True, linux_dma=True, window=ddr_bridge, minimal_scanout=True)

    project = scanout_out / "combined/hps/project"
    local = project / "fes_link"
    local.mkdir(exist_ok=True)
    for rel in ("fpga/shell.v", "fpga/fes_de25_pr_control_hw.tcl", "generated/fes_de25_pr_control.vh", "clocks.sdc"):
        dst = local / rel.removeprefix("fpga/")
        dst.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(LINK_PROOF / rel, dst)
    shutil.copyfile(SHELL_RTL / "pr_shell_bus.v", local / "pr_shell_bus.v")
    if ddr_bridge:
        shutil.copyfile(SHELL_RTL / "fes_de25_pr_core_bridge.v", local / "fes_de25_pr_core_bridge.v")
        shutil.copyfile(SHELL_RTL / "fes_de25_pr_core_bridge_hw.tcl", local / "fes_de25_pr_core_bridge_hw.tcl")
        if realcore_shell:
            shell_path = local / "shell.v"
            shell_old = "else if (opcode == 8'd2 && (state != FROZEN || (argument != PERSONA_A && argument != PERSONA_B)))"
            shell_new = "else if (opcode == 8'd2 && (state != FROZEN || argument == 32'd0))"
            shell_text = shell_path.read_text()
            if shell_text.count(shell_old) != 1:
                raise RuntimeError("unexpected fes_link_shell resume guard in shell.v")
            shell_path.write_text(shell_text.replace(shell_old, shell_new))
            shutil.copyfile(SHELL_RTL / "pr_video_mux.v", local / "pr_video_mux.v")
            shutil.copyfile(SHELL_RTL / "personas_realcore.v", local / "personas_realcore.v")
            shutil.copyfile(SHELL_RTL / "clocks_b2_static.sdc", local / "clocks_b2_static.sdc")
            shutil.copyfile(SHELL_RTL / "persona_idle_b2.sdc", local / "persona_idle_b2.sdc")
            if persona_entity == "hdmi_pr_persona_idle":
                persona_entity = "hdmi_pr_realcore_slot_idle"
        else:
            shutil.copyfile(HERE / "personas_ddr.v", local / "personas_ddr.v")
            if persona_entity == "hdmi_pr_persona_idle":
                persona_entity = "hdmi_pr_ddr_persona_idle"
    else:
        shutil.copyfile(HERE / "personas.v", local / "personas.v")

    if revision is not None:
        load(project / "fes_mailbox/linux_dma.py", "explore_linux_dma").retire_managed_emif_reference(project)
    else:
        sdc_path = project / "ghrd_timing.sdc"
        dup = 'create_clock -name EMIF_REF_CLOCK -period "166.6666MHz" [get_ports LPDDR4A_REFCLK_p]'
        sdc_path.write_text(sdc_path.read_text().replace(dup, "# retired duplicate EMIF_REF_CLOCK"))

    # Wire fes_pr_control (+ optional fes_de25_pr_core_bridge) into integrate-mailbox.tcl
    vh = (local / "generated/fes_de25_pr_control.vh").read_text()
    m = re.search(r"^`define FES_DE25_PR_CONTROL_PERIPHERAL_OFFSET 32'h([0-9a-f]{8})$", vh, re.M)
    if not m:
        raise RuntimeError("missing PR control offset")
    ctrl_offset = hex(int(m.group(1), 16))
    script = (project / "integrate-mailbox.tcl").read_text()
    periph_anchor = "save_system $peripheral_system\n\n# Refresh"
    top_anchor = "save_system " + hps.tcl_word(project / "qsys_top.qsys") + "\n"
    if script.count(periph_anchor) != 1 or script.count(top_anchor) != 1:
        raise RuntimeError("unexpected integrate-mailbox.tcl structure")
    periph_insert = f"""add_instance fes_pr_control fes_de25_pr_control 1.0
add_connection periph_clk.out_clk fes_pr_control.clk
add_connection periph_rst_in.out_reset fes_pr_control.reset
add_connection pb_cpu_0.m0 fes_pr_control.avs
set_connection_parameter_value pb_cpu_0.m0/fes_pr_control.avs baseAddress {ctrl_offset}
add_interface fes_pr_slot conduit end
set_interface_property fes_pr_slot EXPORT_OF fes_pr_control.slot
add_interface fes_pr_diagnostic conduit end
set_interface_property fes_pr_diagnostic EXPORT_OF fes_pr_control.diagnostic
"""
    top_exports = """add_interface fes_pr_slot conduit end
set_interface_property fes_pr_slot EXPORT_OF subsys_periph.fes_pr_slot
add_interface fes_pr_diagnostic conduit end
set_interface_property fes_pr_diagnostic EXPORT_OF subsys_periph.fes_pr_diagnostic
"""
    if ddr_bridge:
        periph_insert += f"""add_instance fes_pr_bridge fes_de25_pr_core_bridge 1.0
set_instance_parameter_value fes_pr_bridge BUILD_ID 0x{build_id}
add_connection periph_clk.out_clk fes_pr_bridge.clk
add_connection periph_rst_in.out_reset fes_pr_bridge.reset
add_connection pb_cpu_0.m0 fes_pr_bridge.computer
set_connection_parameter_value pb_cpu_0.m0/fes_pr_bridge.computer baseAddress 0x10300
add_connection pb_cpu_0.m0 fes_pr_bridge.win_ctrl
set_connection_parameter_value pb_cpu_0.m0/fes_pr_bridge.win_ctrl baseAddress 0x10400
add_interface fes_win_mem avalon start
set_interface_property fes_win_mem EXPORT_OF fes_pr_bridge.win
add_interface fes_pr_bridge_freeze conduit end
set_interface_property fes_pr_bridge_freeze EXPORT_OF fes_pr_bridge.pr_freeze
add_interface fes_pr_bridge_slot conduit end
set_interface_property fes_pr_bridge_slot EXPORT_OF fes_pr_bridge.slot
"""
        top_exports += """add_connection subsys_periph.fes_win_mem subsys_hps.f2sdram_adapter_axi4_sub
set_connection_parameter_value subsys_periph.fes_win_mem/subsys_hps.f2sdram_adapter_axi4_sub baseAddress 0x0
set_domain_assignment {$system} qsys_mm.maxAdditionalLatency 0
add_interface fes_pr_bridge_freeze conduit end
set_interface_property fes_pr_bridge_freeze EXPORT_OF subsys_periph.fes_pr_bridge_freeze
add_interface fes_pr_bridge_slot conduit end
set_interface_property fes_pr_bridge_slot EXPORT_OF subsys_periph.fes_pr_bridge_slot
"""
    script = script.replace(periph_anchor, periph_insert + "\n" + periph_anchor)
    script = script.replace(top_anchor, top_exports + top_anchor)
    (project / "integrate-mailbox.tcl").write_text(script)

    # Wire pr_shell_bus + slot_inst in golden_top.v
    top = (project / "golden_top.v").read_text()
    top_qsys_anchor = "qsys_top soc_inst ("
    if top.count(top_qsys_anchor) != 1 or top.count("endmodule") != 1:
        raise RuntimeError("unexpected golden_top.v anchors")
    ddr_wires = ""
    ddr_soc_ports = ""
    if ddr_bridge:
        ddr_wires = """wire [31:0]  slot_gpo, slot_gpi;
wire [27:0]  slot_win_address;
wire [7:0]   slot_win_burstcount;
wire         slot_win_read, slot_win_write, slot_win_waitrequest, slot_win_readdatavalid, slot_win_writeresponsevalid, slot_grant_valid;
wire [127:0] slot_win_writedata, slot_win_readdata;
wire [15:0]  slot_win_byteenable;
"""
        ddr_soc_ports = """.fes_pr_bridge_freeze_frozen(pr_frozen),
.fes_pr_bridge_slot_slot_gpo(slot_gpo), .fes_pr_bridge_slot_slot_gpi(slot_gpi),
.fes_pr_bridge_slot_slot_win_address(slot_win_address), .fes_pr_bridge_slot_slot_win_burstcount(slot_win_burstcount),
.fes_pr_bridge_slot_slot_win_read(slot_win_read), .fes_pr_bridge_slot_slot_win_write(slot_win_write),
.fes_pr_bridge_slot_slot_win_writedata(slot_win_writedata), .fes_pr_bridge_slot_slot_win_byteenable(slot_win_byteenable),
.fes_pr_bridge_slot_slot_win_waitrequest(slot_win_waitrequest), .fes_pr_bridge_slot_slot_win_readdata(slot_win_readdata),
.fes_pr_bridge_slot_slot_win_readdatavalid(slot_win_readdatavalid), .fes_pr_bridge_slot_slot_win_writeresponsevalid(slot_win_writeresponsevalid),
.fes_pr_bridge_slot_slot_grant_valid(slot_grant_valid),
"""
    top = top.replace(top_qsys_anchor, f"""wire pr_req, pr_reset, pr_rsp_valid, pr_frozen, pr_running;
wire [7:0] pr_address;
wire [31:0] pr_rsp_data, pr_isolated_data, pr_static_count, pr_retired, pr_last_data;
{ddr_wires}qsys_top soc_inst (
.fes_pr_slot_req(pr_req), .fes_pr_slot_address(pr_address), .fes_pr_slot_reset(pr_reset),
.fes_pr_slot_rsp_valid(pr_rsp_valid), .fes_pr_slot_rsp_data(pr_rsp_data),
.fes_pr_diagnostic_frozen(pr_frozen), .fes_pr_diagnostic_running(pr_running),
.fes_pr_diagnostic_isolated_data(pr_isolated_data), .fes_pr_diagnostic_static_count(pr_static_count),
.fes_pr_diagnostic_retired(pr_retired), .fes_pr_diagnostic_last_data(pr_last_data),
{ddr_soc_ports}""")
    param_str = ""
    if persona_params:
        parts = [f".{k}({v})" for k, v in persona_params.items()]
        param_str = "#(" + ", ".join(parts) + ") "
    if realcore_shell:
        vid_anchor = ".video_rgb(scanout_rgb), .video_de(scanout_de), .video_hs(scanout_hs), .video_vs(scanout_vs),"
        if top.count(vid_anchor) != 1:
            raise RuntimeError("unexpected fes_video_inst video port anchor in golden_top.v")
        top = top.replace("fes_de25_scanout_board fes_video_inst (",
                          "wire [23:0] muxed_rgb;\nwire muxed_de, muxed_hs, muxed_vs;\n"
                          "fes_de25_scanout_board fes_video_inst (")
        top = top.replace(vid_anchor, ".video_rgb(muxed_rgb), .video_de(muxed_de), .video_hs(muxed_hs), .video_vs(muxed_vs),")
        slot_inst_rtl = f"""
wire slot_req, slot_rsp_valid, slot_pixel_reset_n, slot_video_active;
wire [7:0] slot_address;
wire [31:0] slot_rsp_data;
wire [27:0] slot_video;
wire [15:0] slot_audio_sample, mux_latched_audio;
wire [127:0] slot_core_req, pr_latched_core_rsp;
fes_hdmi_pr_shell_bus pr_bus_inst (
    .clk(system_clk_100_internal),
    .pr_reset(pr_reset), .pr_frozen(pr_frozen), .pr_running(pr_running),
    .pr_req(pr_req), .pr_address(pr_address), .pr_static_count(pr_static_count),
    .pr_rsp_valid(pr_rsp_valid), .pr_rsp_data(pr_rsp_data),
    .slot_req(slot_req), .slot_address(slot_address), .slot_core_req(slot_core_req),
    .slot_rsp_valid(slot_rsp_valid), .slot_rsp_data(slot_rsp_data), .slot_core_rsp({{4{{pr_static_count ^ {{16'd0, mux_latched_audio}}}}}}),
    .latched_core_rsp(pr_latched_core_rsp)
);
fes_hdmi_pr_video_mux pr_video_mux_inst (
    .clk_sys(system_clk_100_internal),
    .pixel_clk(scanout_pixel_clk),
    .scanout_reset_n(scanout_reset_n),
    .pr_frozen(pr_frozen),
    .scanout_rgb(scanout_rgb),
    .scanout_de(scanout_de),
    .scanout_hs(scanout_hs),
    .scanout_vs(scanout_vs),
    .slot_video(slot_video),
    .slot_video_active(slot_video_active),
    .slot_audio_sample(slot_audio_sample),
    .slot_pixel_reset_n(slot_pixel_reset_n),
    .out_rgb(muxed_rgb),
    .out_de(muxed_de),
    .out_hs(muxed_hs),
    .out_vs(muxed_vs),
    .latched_audio(mux_latched_audio)
);
{persona_entity} {param_str}slot_inst (
    .clk(system_clk_100_internal),
    .reset(pr_reset),
    .pixel_clk(scanout_pixel_clk),
    .pixel_reset_n(slot_pixel_reset_n),
    .pr_req(slot_req),
    .pr_address(slot_address),
    .pr_rsp_valid(slot_rsp_valid),
    .pr_rsp_data(slot_rsp_data),
    .gpo(slot_gpo),
    .gpi(slot_gpi),
    .win_grant_valid(slot_grant_valid),
    .win_address(slot_win_address),
    .win_burstcount(slot_win_burstcount),
    .win_read(slot_win_read),
    .win_write(slot_win_write),
    .win_writedata(slot_win_writedata),
    .win_byteenable(slot_win_byteenable),
    .win_waitrequest(slot_win_waitrequest),
    .win_readdata(slot_win_readdata),
    .win_readdatavalid(slot_win_readdatavalid),
    .win_writeresponsevalid(slot_win_writeresponsevalid),
    .machine_video(slot_video),
    .video_active(slot_video_active),
    .audio_sample(slot_audio_sample)
);
endmodule
"""
    elif ddr_bridge:
        slot_inst_rtl = f"""
wire slot_req, slot_rsp_valid;
wire [7:0] slot_address;
wire [31:0] slot_rsp_data;
wire [127:0] slot_core_req, pr_latched_core_rsp;
fes_hdmi_pr_shell_bus pr_bus_inst (
    .clk(system_clk_100_internal),
    .pr_reset(pr_reset), .pr_frozen(pr_frozen), .pr_running(pr_running),
    .pr_req(pr_req), .pr_address(pr_address), .pr_static_count(pr_static_count),
    .pr_rsp_valid(pr_rsp_valid), .pr_rsp_data(pr_rsp_data),
    .slot_req(slot_req), .slot_address(slot_address), .slot_core_req(slot_core_req),
    .slot_rsp_valid(slot_rsp_valid), .slot_rsp_data(slot_rsp_data), .slot_core_rsp({{4{{pr_static_count}}}}),
    .latched_core_rsp(pr_latched_core_rsp)
);
{persona_entity} {param_str}slot_inst (
    .clk(system_clk_100_internal),
    .reset(pr_reset),
    .pr_req(slot_req),
    .pr_address(slot_address),
    .pr_rsp_valid(slot_rsp_valid),
    .pr_rsp_data(slot_rsp_data),
    .gpo(slot_gpo),
    .gpi(slot_gpi),
    .win_address(slot_win_address),
    .win_burstcount(slot_win_burstcount),
    .win_read(slot_win_read),
    .win_write(slot_win_write),
    .win_writedata(slot_win_writedata),
    .win_byteenable(slot_win_byteenable),
    .win_waitrequest(slot_win_waitrequest),
    .win_readdata(slot_win_readdata),
    .win_readdatavalid(slot_win_readdatavalid),
    .win_writeresponsevalid(slot_win_writeresponsevalid)
);
endmodule
"""
    else:
        slot_inst_rtl = f"""
wire slot_req, slot_rsp_valid;
wire [7:0] slot_address;
wire [31:0] slot_rsp_data;
wire [127:0] slot_core_req, slot_core_rsp, pr_latched_core_rsp;
fes_hdmi_pr_shell_bus pr_bus_inst (
    .clk(system_clk_100_internal),
    .pr_reset(pr_reset), .pr_frozen(pr_frozen), .pr_running(pr_running),
    .pr_req(pr_req), .pr_address(pr_address), .pr_static_count(pr_static_count),
    .pr_rsp_valid(pr_rsp_valid), .pr_rsp_data(pr_rsp_data),
    .slot_req(slot_req), .slot_address(slot_address), .slot_core_req(slot_core_req),
    .slot_rsp_valid(slot_rsp_valid), .slot_rsp_data(slot_rsp_data), .slot_core_rsp(slot_core_rsp),
    .latched_core_rsp(pr_latched_core_rsp)
);
{persona_entity} {param_str}slot_inst (
    .clk(system_clk_100_internal),
    .reset(pr_reset),
    .req(slot_req),
    .address(slot_address),
    .core_req(slot_core_req),
    .rsp_valid(slot_rsp_valid),
    .rsp_data(slot_rsp_data),
    .core_rsp(slot_core_rsp)
);
endmodule
"""
    top = top.replace("endmodule", slot_inst_rtl)
    (project / "golden_top.v").write_text(top)

    # Update golden_top.qsf
    qsf = (project / "golden_top.qsf").read_text()
    if ddr_bridge and realcore_shell:
        extra_files = (
            'set_global_assignment -name VERILOG_FILE fes_link/fes_de25_pr_core_bridge.v\n'
            'set_global_assignment -name VERILOG_FILE fes_link/pr_video_mux.v\n'
            'set_global_assignment -name VERILOG_FILE fes_link/personas_realcore.v\n'
            'set_global_assignment -name SDC_FILE fes_link/clocks_b2_static.sdc\n'
        )
    elif ddr_bridge:
        extra_files = (
            'set_global_assignment -name VERILOG_FILE fes_link/fes_de25_pr_core_bridge.v\n'
            'set_global_assignment -name VERILOG_FILE fes_link/personas_ddr.v\n'
        )
    else:
        extra_files = 'set_global_assignment -name VERILOG_FILE fes_link/personas.v\n'
    qsf += (
        '\nset_global_assignment -name IP_SEARCH_PATHS "custom_ip/**/*;fes_mailbox;fes_link"\n'
        'set_global_assignment -name VERILOG_FILE fes_link/pr_shell_bus.v\n' +
        extra_files +
        'set_global_assignment -name SDC_FILE fes_link/clocks.sdc\n'
        'set_instance_assignment -name NOT_GATE_PUSH_BACK OFF -to "soc_inst|subsys_periph|fes_pr_control|fes_pr_control|slot_reset"\n'
        f'set_global_assignment -name VERILOG_MACRO "FES_DE25_PR_BUILD_ID=128\'h{build_id}"\n'
    )
    (project / "golden_top.qsf").write_text(qsf)

    # Generate Qsys + IP
    run([str(tools["qsys_script"]), "--quartus-project=golden_top",
         "--search-path=custom_ip/**/*,fes_mailbox,fes_link,$", "--script=integrate-mailbox.tcl"],
        project, project / "explore-qsys.log")
    run([str(tools["quartus_ipgenerate"]), "--clear_ip_generation_dirs", PROJECT],
        project, project / "explore-ip-clear.log")
    run([str(tools["quartus_ipgenerate"]), "--generate_project_ip_files", "--synthesis=verilog", PROJECT],
        project, project / "explore-ip-gen.log")
    if revision is not None:
        scanout.write_vendor_reset_timing(project.parent)
    return project, {"build_id": build_id, "revision": head_rev, "dirty": bool(dirty)}


def cmd_stage_a1(args):
    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=True)
    tools = resolve_quartus(args.quartus_root)
    vendor = resolve_vendor_archive(args.vendor_archive)
    project, meta = prepare_minimal_hdmi_pr_project(output, vendor, tools)
    run([str(tools["quartus_sh"]), "--flow", "compile", PROJECT, "-c", PROJECT],
        project, project / "stage-a1-compile.log")
    fit_info = parse_fit_summary(project / "output_files/golden_top.fit.rpt")
    sta_info = parse_sta_summary(project / "output_files/golden_top.sta.rpt")
    die_json = output / "die-map.json"
    run([str(tools["quartus_cdb"]), "-t", str(HERE / "die_map.tcl"),
         str(project), PROJECT, PROJECT, str(die_json)],
        project, project / "stage-a1-die-map.log")
    die_map = json.loads(die_json.read_text())
    summary = {
        "stage": "A1",
        "meta": meta,
        "tools": tools["version"],
        "project": str(project),
        "fitter": fit_info,
        "sta": sta_info,
        "die_map": die_map,
    }
    (output / "stage-a1-summary.json").write_text(json.dumps(summary, indent=2) + "\n")
    lines = [
        f"# DE25 Minimal HDMI+PR Shell (Stage A1) Summary",
        f"- Device: `{DEVICE}`",
        f"- Revision: `{meta['revision']}` (dirty={meta['dirty']})",
        "## Fitter Summary",
    ]
    for k in ("Logic utilization (in ALMs)", "Total dedicated logic registers", "Total block memory bits", "Total RAM Blocks", "Total DSP Blocks", "Total HSSI HPS", "Total PLLs"):
        if k in fit_info["summary"]:
            lines.append(f"- **{k}**: {fit_info['summary'][k]}")
    lines.append("\n## Static Entity Breakdown")
    lines.append("| Hierarchy | ALMs | Registers | M20Ks | DSPs |")
    lines.append("| --- | ---: | ---: | ---: | ---: |")
    for ent in fit_info["entities"]:
        lines.append(f"| `{ent['path']}` | {ent['alms']} | {ent['registers']} | {ent['m20ks']} | {ent['dsps']} |")
    lines.append("\n## Die Map & Bounding Boxes")
    db = die_map["die_bounds"]
    lines.append(f"- Observed die bounds: `X={db['x0']}..{db['x1']}, Y={db['y0']}..{db['y1']}`")
    lines.append(f"- LAB columns ({len(die_map['observed_lab_cols'])}): `{die_map['observed_lab_cols']}`")
    lines.append(f"- M20K columns ({len(die_map['observed_m20k_cols'])}): `{die_map['observed_m20k_cols']}`")
    lines.append(f"- DSP columns ({len(die_map['observed_dsp_cols'])}): `{die_map['observed_dsp_cols']}`")
    lines.append("")
    lines.append("| Group | X range | Y range | Nodes | Kinds |")
    lines.append("| --- | --- | --- | ---: | --- |")
    for g, info in die_map["groups"].items():
        lines.append(f"| `{g}` | `X{info['x0']}..X{info['x1']}` | `Y{info['y0']}..Y{info['y1']}` | {info['nodes']} | `{','.join(info['kinds'])}` |")
    lines.append("\n## Timing Summary (Setup/Hold)")
    for row in sta_info:
        if row["slack"].startswith("-"):
            lines.append(f"- **FAIL** `{row['section']}` `{row['clock']}` slack={row['slack']} tns={row['tns']}")
    worst = min((float(r["slack"]) for r in sta_info if re.fullmatch(r"-?[0-9.]+", r["slack"])), default=None)
    lines.append(f"- Worst reported slack across all STA rows: `{worst} ns` (total rows={len(sta_info)})")
    md_text = "\n".join(lines) + "\n"
    (output / "stage-a1-summary.md").write_text(md_text)
    print(md_text)


def split_qsf(base_qsf: str) -> tuple[str, str, str]:
    qsf_lines = base_qsf.splitlines()
    sdc_lines = "\n".join(l for l in qsf_lines if l.startswith("set_global_assignment -name SDC_FILE ")) + "\n"
    common = "\n".join(l for l in qsf_lines if not l.startswith("set_global_assignment -name SDC_FILE ")) + "\n"
    common += "set_global_assignment -name ENABLE_PR_POF_ID ON\n"
    partition = (
        'set_instance_assignment -name PARTITION slot0 -to slot_inst\n'
        'set_instance_assignment -name PARTIAL_RECONFIGURATION_PARTITION ON -to slot_inst\n'
    )
    return common, partition, sdc_lines


def region_qsf(placement: str, routing: str) -> str:
    return (
        f'set_instance_assignment -name PLACE_REGION "{placement}" -to slot_inst\n'
        f'set_instance_assignment -name ROUTE_REGION "{routing}" -to slot_inst\n'
        'set_instance_assignment -name RESERVE_PLACE_REGION ON -to slot_inst\n'
        'set_instance_assignment -name RESERVE_ROUTE_REGION ON -to slot_inst\n'
        'set_instance_assignment -name CORE_ONLY_PLACE_REGION ON -to slot_inst\n'
    )


def _pair_nums(text: str) -> tuple[float, float] | tuple[None, None]:
    m = re.search(r"([0-9]+(?:\.[0-9]+)?)\s*/\s*([0-9]+(?:\.[0-9]+)?)", text or "")
    return (float(m.group(1)), float(m.group(2))) if m else (None, None)


def parse_reuse_capacities(reuse: list[dict[str, str]]) -> dict:
    in_excl = False
    out = {}
    for row in reuse:
        stat = row.get("Statistic", "")
        if stat == "Exclude Partial Reconfigurable Sub-blocks":
            in_excl = True
            continue
        if not in_excl:
            continue
        root_val = row.get("root_partition", "")
        slot_val = row.get("slot0", "")
        if stat == "ALMs needed [=A-B+C]":
            out["root_static_alms_used"], out["root_static_alms_cap"] = _pair_nums(root_val)
            out["slot0_alms_used"], out["slot0_alms_cap"] = _pair_nums(slot_val)
        elif stat == "M20Ks":
            out["root_static_m20ks_used"], out["root_static_m20ks_cap"] = _pair_nums(root_val)
            out["slot0_m20ks_used"], out["slot0_m20ks_cap"] = _pair_nums(slot_val)
        elif stat == "DSP Blocks needed [=A-B]":
            _, out["root_static_dsps_cap"] = _pair_nums(root_val)
            out["slot0_dsps_used"], out["slot0_dsps_cap"] = _pair_nums(slot_val)
        elif stat == "Total Preserved Core Logic":
            out["total_preserved_core_logic"] = root_val
    return out


def compile_and_analyze_rev(
    tools: dict,
    project: Path,
    output: Path,
    rev: str,
    *,
    is_base: bool,
    base_pof: dict | None,
    log_prefix: str,
) -> dict:
    compile_log = project / f"{log_prefix}-{rev}-compile.log"
    run([str(tools["quartus_sh"]), "--flow", "compile", PROJECT, "-c", rev], project, compile_log)
    log_txt = compile_log.read_text(errors="replace")
    crit_warns_msgs = re.findall(r"^Critical Warning \((\d+)\):", log_txt, re.M)
    crit_warns = len(crit_warns_msgs)
    crit_warn_counts: dict[str, int] = {}
    for code in crit_warns_msgs:
        crit_warn_counts[code] = crit_warn_counts.get(code, 0) + 1

    fit_rpt = project / f"output_files/{rev}.fit.rpt"
    fit_txt = fit_rpt.read_text(errors="replace")
    fit = parse_fit_summary(fit_rpt)
    sta = parse_sta_summary(project / f"output_files/{rev}.sta.rpt")
    slacks = [float(r["slack"]) for r in sta if re.fullmatch(r"-?[0-9.]+", r["slack"])]
    neg_sta = [r for r in sta if r["slack"].startswith("-")]
    logiclock = parse_report_table(fit_txt, "Logic Lock Region Constraints")
    place_logiclock = parse_logiclock_place_info(project / f"output_files/{rev}.fit.place.rpt")
    reuse = parse_report_table(fit_txt, "Partial Reconfiguration and Periphery Reuse Statistics")
    caps = parse_reuse_capacities(reuse)

    root_reused = None
    if not is_base:
        root_reused = 'Loading "final" snapshot for partition "root_partition"' in log_txt
        if not root_reused:
            raise RuntimeError(f"{rev}: root_partition final snapshot was not reused")

    out_dir = project / "output_files"
    pfg_info = {}
    if is_base:
        sof = out_dir / f"{rev}.sof"
        if not sof.is_file():
            raise RuntimeError(f"missing {sof}")
        pfg_info["sof"] = inspect_pfg(tools, sof, project, output / f"pfg-{rev}-sof", check_integrity=False)
    else:
        slot_rbf = out_dir / f"{rev}.slot0.rbf"
        if not slot_rbf.is_file():
            candidates = sorted(out_dir.glob(f"{rev}*.rbf"))
            if not candidates:
                raise RuntimeError(f"{rev}: missing .slot0.rbf in {out_dir}")
            slot_rbf = candidates[0]
        info = inspect_pfg(tools, slot_rbf, project, output / f"pfg-{rev}-slot0", check_integrity=True)
        if info["integrity"] != "OK":
            raise RuntimeError(f"{rev}: quartus_pfg --check_integrity failed: {info}")
        if base_pof and (info["region_id"] != base_pof["region_id"] or info["hash"] != base_pof["hash"]):
            raise RuntimeError(f"{rev}: POF0 identity mismatch vs base: {info} != {base_pof}")
        pfg_info["slot0_rbf"] = info
        slot_pmsf = out_dir / f"{rev}.slot0.pmsf"
        if slot_pmsf.is_file():
            pfg_info["slot0_pmsf_bytes"] = slot_pmsf.stat().st_size

    pr_rbf = sorted(set(out_dir.glob(f"{rev}*.pr_partition.rbf")) | set(out_dir.glob(f"{rev}*.rbf")))
    return {
        "status": "pass",
        "critical_warnings": crit_warns,
        "critical_warning_counts": crit_warn_counts,
        "summary": fit["summary"],
        "entities": fit["entities"],
        "logic_lock_constraints": logiclock,
        "logic_lock_place": place_logiclock,
        "capacities": caps,
        "partition_reuse": reuse,
        "root_partition_reused": root_reused,
        "sta_worst_slack": min(slacks, default=None),
        "sta_negative_rows": neg_sta,
        "sta_rows": len(sta),
        "pfg": pfg_info,
        "rbfs": {p.name: p.stat().st_size for p in pr_rbf},
    }


def write_big_qsf(project: Path, rev: str, qdb: str, common: str, partition: str, sdc_lines: str, m20ks: int, dsps: int, stages: int) -> None:
    big_params = (
        f'set_global_assignment -name VERILOG_MACRO "BIG_NUM_M20K_BANKS={m20ks}"\n'
        f'set_global_assignment -name VERILOG_MACRO "BIG_NUM_DSPS={dsps}"\n'
        f'set_global_assignment -name VERILOG_MACRO "BIG_NUM_STAGES={stages}"\n'
    )
    (project / f"{rev}.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
        f'set_instance_assignment -name QDB_FILE_PARTITION {qdb} -to |\n' +
        partition + big_params +
        'set_instance_assignment -name ENTITY_REBINDING hdmi_pr_persona_big -to slot_inst\n' +
        sdc_lines
    )


def cmd_stage_a2(args):
    for r in (args.placement, args.routing):
        if not re.fullmatch(r"(?:X[0-9]+ Y[0-9]+ X[0-9]+ Y[0-9]+(?:\s*;\s*|\s+|$))+", r):
            raise ValueError(f"invalid region format: {r}")
    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=True)
    tools = resolve_quartus(args.quartus_root)
    vendor = resolve_vendor_archive(args.vendor_archive)
    project, meta = prepare_minimal_hdmi_pr_project(output, vendor, tools)

    common, partition, sdc_lines = split_qsf((project / "golden_top.qsf").read_text())
    reserved = region_qsf(args.placement, args.routing)
    (project / f"{PROJECT}.qpf").write_text(
        'QUARTUS_VERSION = "26.3"\n'
        'PROJECT_REVISION = "pr_base"\n'
        'PROJECT_REVISION = "persona_idle"\n'
        'PROJECT_REVISION = "persona_big"\n'
    )
    (project / "pr_base.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_BASE\n' +
        partition + reserved +
        'set_instance_assignment -name EXPORT_PARTITION_SNAPSHOT_FINAL root_partition.qdb -to |\n' +
        sdc_lines
    )
    (project / "persona_idle.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
        'set_instance_assignment -name QDB_FILE_PARTITION root_partition.qdb -to |\n' +
        partition + sdc_lines
    )
    write_big_qsf(project, "persona_big", "root_partition.qdb", common, partition, sdc_lines,
                  args.big_m20ks, args.big_dsps, args.big_stages)

    results = {
        "stage": "A2",
        "meta": meta,
        "tools": tools["version"],
        "project": str(project),
        "placement": args.placement,
        "routing": args.routing,
        "big_config": {"m20k_banks": args.big_m20ks, "dsps": args.big_dsps, "stages": args.big_stages},
        "revisions": {},
    }
    base_pof = None
    for rev in ("pr_base", "persona_idle", "persona_big"):
        res = compile_and_analyze_rev(tools, project, output, rev,
                                      is_base=(rev == "pr_base"), base_pof=base_pof, log_prefix="stage-a2")
        if rev == "pr_base":
            base_pof = res["pfg"]["sof"]
        results["revisions"][rev] = res
    (output / "stage-a2-summary.json").write_text(json.dumps(results, indent=2) + "\n")

    lines = [
        "# DE25 Minimal HDMI+PR Shell (Stage A2) Summary",
        f"- Device: `{DEVICE}`",
        f"- Revision: `{meta['revision']}` (dirty={meta['dirty']})",
        f"- Placement region (`slot_inst`): `{args.placement}`",
        f"- Routing region (`slot_inst`): `{args.routing}`",
        f"- Big persona config: `M20K={args.big_m20ks}`, `DSPs={args.big_dsps}`, `stages={args.big_stages}`",
        "",
    ]
    for rev in ("pr_base", "persona_idle", "persona_big"):
        r = results["revisions"][rev]
        s = r["summary"]
        lines.append(f"## Revision `{rev}`")
        for k in ("Logic utilization (in ALMs)", "Total dedicated logic registers", "Total RAM Blocks", "Total DSP Blocks", "Total PLLs"):
            if k in s:
                lines.append(f"- **{k}**: {s[k]}")
        slot_ents = [e for e in r["entities"] if e["path"] == "slot_inst" or e["path"].endswith("|slot_inst")]
        if slot_ents:
            se = slot_ents[0]
            lines.append(f"- **`slot_inst` usage**: ALMs={se['alms']}, Regs={se['registers']}, M20Ks={se['m20ks']}, DSPs={se['dsps']}")
        if r["root_partition_reused"] is not None:
            lines.append(f"- **`root_partition` final snapshot reused**: `{r['root_partition_reused']}`")
        lines.append(f"- **STA worst slack**: `{r['sta_worst_slack']} ns` (negative rows={len(r['sta_negative_rows'])}/{r['sta_rows']})")
        if "slot0_rbf" in r["pfg"]:
            p = r["pfg"]["slot0_rbf"]
            lines.append(f"- **`{p['file']}`**: `{p['size_bytes']}` bytes ({p['size_bytes']/1024/1024:.2f} MiB), integrity=`{p['integrity']}`, POF0=`{p['region_id']}`")
        elif "sof" in r["pfg"]:
            p = r["pfg"]["sof"]
            lines.append(f"- **`{p['file']}`**: `{p['size_bytes']}` bytes, POF0=`{p['region_id']}`, hash=`{p['hash']}`")
        if r["logic_lock_constraints"]:
            lines.append(f"- **Logic Lock Constraints**: `{json.dumps(r['logic_lock_constraints'])}`")
        if r["logic_lock_place"]:
            lines.append(f"- **Logic Lock Place Stats**: `{json.dumps(r['logic_lock_place'])}`")
        if r["partition_reuse"]:
            lines.append(f"- **Partition Reuse**: `{json.dumps(r['partition_reuse'])}`")
        lines.append("")
    md_text = "\n".join(lines) + "\n"
    (output / "stage-a2-summary.md").write_text(md_text)
    print(md_text)


def cmd_probe_expand(args):
    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=True)
    tools = resolve_quartus(args.quartus_root)
    vendor = resolve_vendor_archive(args.vendor_archive)
    project, meta = prepare_minimal_hdmi_pr_project(output, vendor, tools)

    common, partition, sdc_lines = split_qsf((project / "golden_top.qsf").read_text())
    candidates = [
        ("rect83", "X2 Y5 X100 Y49", "X1 Y4 X101 Y50"),
        ("rect86", "X2 Y5 X104 Y50", "X1 Y4 X105 Y51"),
        ("lshape88", "X2 Y5 X100 Y49; X101 Y5 X118 Y18", "X1 Y4 X101 Y50; X100 Y4 X119 Y19"),
    ]
    qpf_revs = [f"probe_{name}" for name, _, _ in candidates] + ["best_idle", "best_big"]
    (project / f"{PROJECT}.qpf").write_text(
        'QUARTUS_VERSION = "26.3"\n' + "".join(f'PROJECT_REVISION = "{r}"\n' for r in qpf_revs)
    )

    sweep = {}
    for name, placement, routing in candidates:
        rev = f"probe_{name}"
        qdb = f"root_{name}.qdb"
        (project / f"{rev}.qsf").write_text(
            common + 'set_global_assignment -name REVISION_TYPE PR_BASE\n' +
            partition + region_qsf(placement, routing) +
            f'set_instance_assignment -name EXPORT_PARTITION_SNAPSHOT_FINAL {qdb} -to |\n' +
            sdc_lines
        )
        try:
            res = compile_and_analyze_rev(tools, project, output, rev, is_base=True, base_pof=None, log_prefix="probe")
            res.update({"placement": placement, "routing": routing, "qdb": qdb})
            sweep[name] = res
        except RuntimeError as exc:
            err_lines = [l for l in str(exc).splitlines() if "Error (" in l or "Critical Warning (" in l]
            if not err_lines:
                err_lines = str(exc).splitlines()[-15:]
            sweep[name] = {
                "status": "fail",
                "placement": placement,
                "routing": routing,
                "error_excerpt": "\n".join(err_lines[:20]),
            }

    passing = [
        (name, info) for name, info in sweep.items()
        if info.get("status") == "pass" and len(info.get("sta_negative_rows", [])) == 0
    ]
    clean = [(name, info) for name, info in passing if info.get("critical_warnings", 0) == 0]
    pool = clean or passing
    if not pool:
        summary = {"stage": "probe-expand", "meta": meta, "sweep": sweep, "best": None}
        (output / "probe-expand-summary.json").write_text(json.dumps(summary, indent=2) + "\n")
        raise RuntimeError("all probe-expand candidates failed:\n" + json.dumps(sweep, indent=2))

    best_name, best_info = max(pool, key=lambda kv: kv[1].get("capacities", {}).get("slot0_alms_cap") or 0.0)
    caps = best_info["capacities"]
    slot_alms_cap = caps.get("slot0_alms_cap") or 35640.0
    slot_m20ks_cap = caps.get("slot0_m20ks_cap") or 250.0
    big_stages = max(180, min(265, int(slot_alms_cap * 0.85 / 136)))
    big_m20ks = max(200, min(335, int(slot_m20ks_cap * 0.85 / 0.8)))
    big_dsps = 64

    best_qdb = best_info["qdb"]
    best_pof = best_info["pfg"]["sof"]
    (project / "best_idle.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
        f'set_instance_assignment -name QDB_FILE_PARTITION {best_qdb} -to |\n' +
        partition + sdc_lines
    )
    write_big_qsf(project, "best_big", best_qdb, common, partition, sdc_lines, big_m20ks, big_dsps, big_stages)

    best_impls = {}
    for rev in ("best_idle", "best_big"):
        try:
            best_impls[rev] = compile_and_analyze_rev(
                tools, project, output, rev, is_base=False, base_pof=best_pof, log_prefix="probe"
            )
        except RuntimeError as exc:
            best_impls[rev] = {"status": "fail", "error_excerpt": "\n".join(str(exc).splitlines()[-20:])}

    summary = {
        "stage": "probe-expand",
        "meta": meta,
        "tools": tools["version"],
        "project": str(project),
        "sweep": sweep,
        "best_candidate": best_name,
        "big_config": {"m20k_banks": big_m20ks, "dsps": big_dsps, "stages": big_stages},
        "best_impls": best_impls,
    }
    (output / "probe-expand-summary.json").write_text(json.dumps(summary, indent=2) + "\n")

    lines = [
        "# DE25 Expanded PR Floorplan Sweep Summary",
        f"- Device: `{DEVICE}` (`46,800` ALMs, `358` M20Ks, `188` DSPs)",
        f"- Revision: `{meta['revision']}`",
        "",
        "## Candidate PR Base Sweep",
        "| Candidate | Placement | Routing | Status | `slot0` ALMs Cap | `slot0` M20Ks Cap | `slot0` DSPs Cap | Static ALMs (Used/Cap) | Static M20Ks | STA Worst | Crit Warns |",
        "| --- | --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |",
    ]
    for name, _, _ in candidates:
        info = sweep[name]
        if info["status"] != "pass":
            lines.append(f"| `{name}` | `{info['placement']}` | `{info['routing']}` | **FAIL** | - | - | - | - | - | - | - |")
            continue
        c = info["capacities"]
        sa = f"{c.get('root_static_alms_used')}/{c.get('root_static_alms_cap')}"
        sm = f"{c.get('root_static_m20ks_used')}/{c.get('root_static_m20ks_cap')}"
        lines.append(
            f"| `{name}` | `{info['placement']}` | `{info['routing']}` | PASS | "
            f"{c.get('slot0_alms_cap')} | {c.get('slot0_m20ks_cap')} | {c.get('slot0_dsps_cap')} | "
            f"{sa} | {sm} | {info['sta_worst_slack']} ns | {info['critical_warnings']} |"
        )
    lines.append("")
    for name, _, _ in candidates:
        if sweep[name]["status"] != "pass":
            lines.append(f"### Failure diagnostic (`{name}`)")
            lines.append("```")
            lines.append(sweep[name]["error_excerpt"])
            lines.append("```")
            lines.append("")

    lines.append(f"## Winning Slot (`{best_name}`) PR Implementation Stress Test")
    lines.append(f"- Auto-sized `best_big` config: `M20K_BANKS={big_m20ks}`, `DSPs={big_dsps}`, `stages={big_stages}`")
    for rev in ("best_idle", "best_big"):
        r = best_impls[rev]
        if r.get("status") != "pass":
            lines.append(f"- **`{rev}`**: **FAIL**\n```\n{r.get('error_excerpt')}\n```")
            continue
        c = r["capacities"]
        p = r["pfg"]["slot0_rbf"]
        lines.append(
            f"- **`{rev}`**: ALMs=`{c.get('slot0_alms_used')}/{c.get('slot0_alms_cap')}`, "
            f"M20Ks=`{c.get('slot0_m20ks_used')}/{c.get('slot0_m20ks_cap')}`, "
            f"DSPs=`{c.get('slot0_dsps_used')}/{c.get('slot0_dsps_cap')}`, "
            f"Preserved=`{c.get('total_preserved_core_logic')}`, "
            f"STA worst=`{r['sta_worst_slack']} ns` (neg={len(r['sta_negative_rows'])}), "
            f"CritWarns=`{r['critical_warnings']}`, "
            f"`{p['file']}`=`{p['size_bytes']}` B ({p['size_bytes']/1024/1024:.2f} MiB, `{p['integrity']}`)"
        )
    md_text = "\n".join(lines) + "\n"
    (output / "probe-expand-summary.md").write_text(md_text)
    print(md_text)


def cmd_stage_b1(args):
    placement = args.placement
    routing = args.routing
    for r in (placement, routing):
        if not re.fullmatch(r"(?:X[0-9]+ Y[0-9]+ X[0-9]+ Y[0-9]+(?:\s*;\s*|\s+|$))+", r):
            raise ValueError(f"invalid region format: {r}")
    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=True)
    tools = resolve_quartus(args.quartus_root)
    vendor = resolve_vendor_archive(args.vendor_archive)
    project, meta = prepare_minimal_hdmi_pr_project(output, vendor, tools, ddr_bridge=True)

    common, partition, sdc_lines = split_qsf((project / "golden_top.qsf").read_text())
    reserved = region_qsf(placement, routing)
    revs = ("pr_base_b1", "persona_idle_ddr", "persona_486sx_ddr")
    (project / f"{PROJECT}.qpf").write_text(
        'QUARTUS_VERSION = "26.3"\n' + "".join(f'PROJECT_REVISION = "{r}"\n' for r in revs)
    )
    (project / "pr_base_b1.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_BASE\n' +
        partition + reserved +
        'set_instance_assignment -name EXPORT_PARTITION_SNAPSHOT_FINAL root_b1.qdb -to |\n' +
        sdc_lines
    )
    (project / "persona_idle_ddr.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
        'set_instance_assignment -name QDB_FILE_PARTITION root_b1.qdb -to |\n' +
        partition + sdc_lines
    )
    big_params = (
        f'set_global_assignment -name VERILOG_MACRO "DDR_NUM_M20K_BANKS={args.big_m20ks}"\n'
        f'set_global_assignment -name VERILOG_MACRO "DDR_NUM_DSPS={args.big_dsps}"\n'
        f'set_global_assignment -name VERILOG_MACRO "DDR_NUM_STAGES={args.big_stages}"\n'
    )
    (project / "persona_486sx_ddr.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
        'set_instance_assignment -name QDB_FILE_PARTITION root_b1.qdb -to |\n' +
        partition + big_params +
        'set_instance_assignment -name ENTITY_REBINDING hdmi_pr_ddr_persona_486sx -to slot_inst\n' +
        sdc_lines
    )

    results = {
        "stage": "B1",
        "meta": meta,
        "tools": tools["version"],
        "project": str(project),
        "placement": placement,
        "routing": routing,
        "big_config": {"m20k_banks": args.big_m20ks, "dsps": args.big_dsps, "stages": args.big_stages},
        "revisions": {},
    }
    base_pof = None
    for rev in revs:
        res = compile_and_analyze_rev(tools, project, output, rev,
                                      is_base=(rev == "pr_base_b1"), base_pof=base_pof, log_prefix="stage-b1")
        if rev == "pr_base_b1":
            base_pof = res["pfg"]["sof"]
        results["revisions"][rev] = res
    (output / "stage-b1-summary.json").write_text(json.dumps(results, indent=2) + "\n")

    lines = [
        "# DE25 Minimal HDMI + PR + 128-bit F2SDRAM Shell (Stage B1) Summary",
        f"- Device: `{DEVICE}` (`46,800` ALMs, `358` M20Ks, `188` DSPs)",
        f"- Revision: `{meta['revision']}` (dirty={meta['dirty']})",
        f"- Placement region (`slot_inst`): `{placement}`",
        f"- Routing region (`slot_inst`): `{routing}`",
        f"- `persona_486sx_ddr` config: `M20K_BANKS={args.big_m20ks}`, `DSPs={args.big_dsps}`, `stages={args.big_stages}`",
        "",
    ]
    for rev in revs:
        r = results["revisions"][rev]
        c = r["capacities"]
        lines.append(f"## Revision `{rev}`")
        lines.append(
            f"- **Static Shell (excl. PR)**: ALMs=`{c.get('root_static_alms_used')}/{c.get('root_static_alms_cap')}`, "
            f"M20Ks=`{c.get('root_static_m20ks_used')}/{c.get('root_static_m20ks_cap')}`"
        )
        lines.append(
            f"- **`slot0` PR Slot**: ALMs=`{c.get('slot0_alms_used')}/{c.get('slot0_alms_cap')}`, "
            f"M20Ks=`{c.get('slot0_m20ks_used')}/{c.get('slot0_m20ks_cap')}`, "
            f"DSPs=`{c.get('slot0_dsps_used')}/{c.get('slot0_dsps_cap')}`"
        )
        if r["root_partition_reused"] is not None:
            lines.append(f"- **`root_partition` final snapshot reused**: `{r['root_partition_reused']}` (preserved=`{c.get('total_preserved_core_logic')}`)")
        lines.append(f"- **STA worst slack**: `{r['sta_worst_slack']} ns` (neg={len(r['sta_negative_rows'])}/{r['sta_rows']}, CritWarns=`{r['critical_warnings']}`)")
        if "slot0_rbf" in r["pfg"]:
            p = r["pfg"]["slot0_rbf"]
            lines.append(f"- **`{p['file']}`**: `{p['size_bytes']}` B ({p['size_bytes']/1024/1024:.2f} MiB), integrity=`{p['integrity']}`, POF0=`{p['region_id']}`")
        elif "sof" in r["pfg"]:
            p = r["pfg"]["sof"]
            lines.append(f"- **`{p['file']}`**: `{p['size_bytes']}` B, POF0=`{p['region_id']}`, hash=`{p['hash']}`")
        lines.append("")
    md_text = "\n".join(lines) + "\n"
    (output / "stage-b1-summary.md").write_text(md_text)
    print(md_text)


def stage_zx81_sources(project: Path, output: Path) -> str:
    """Assemble ZX81 openROM and copy derived DE25 ZX81 RTL into project/fes_zx81/."""
    dst = project / "fes_zx81"
    dst.mkdir(parents=True, exist_ok=True)
    fw = load(BOARD / "zx81/firmware.py", "explore_zx81_fw")
    zx81_bld = load(BOARD / "zx81/build.py", "explore_zx81_build")
    fw_sources = {name: (ROOT / name).read_bytes() for name in fw.INPUTS}
    fw_files, _ = fw.generate(fw_sources, output / "firmware_zx81", model="zx81")
    for fname, data in fw_files.items():
        (dst / fname).write_bytes(data)
        if fname == "zx8x.mif":
            (project / "zx8x.mif").write_bytes(data)

    for rel in (
        BOARD / "shared-rtl/fes_zx81_core.v",
        BOARD / "shared-rtl/fes_computer_mailbox.v",
        BOARD / "shared-rtl/zx81_machine.sv",
        BOARD / "shared-rtl/zx81_machine_clock.v",
        ROOT / "sources/misteross/cores/fes-zx81/rtl/zx81_keyboard.v",
        ROOT / "sources/misteross/cores/fes-zx81/rtl/zx81_model.vh",
        ROOT / "sources/misteross/cores/fes-zx81/rtl/zx81_bus_pack.vh",
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        BOARD / "zx81-hps/generated/fes_de25_computer.vh",
        ROOT / "sources/misteross/cores/fes-common/rtl/z80/fes_z80_alu.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/z80/fes_z80_engine.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/z80/fes_z80_bus.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/z80/fes_z80_nmos.sv",
    ):
        shutil.copyfile(rel, dst / rel.name)

    shutil.copyfile(BOARD / "zx81-hps/tape_store.v", dst / "zx81_tape_store.v")
    dpram_derived, _ = zx81_bld.retarget_ram((ROOT / "sources/misteross/cores/fes-zx81/rtl/zx81_dpram.v").read_bytes())
    (dst / "zx81_dpram.v").write_bytes(dpram_derived)
    video_derived, _ = zx81_bld.retarget_video((ROOT / "sources/misteross/cores/fes-zx81/rtl/zx81_video_720p.v").read_bytes())
    (dst / "zx81_video_720p.v").write_bytes(video_derived)
    shutil.copyfile(SHELL_RTL / "persona_zx81_wrapper.v", dst / "persona_zx81_wrapper.v")

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_zx81',
        'set_global_assignment -name MIF_FILE fes_zx81/zx8x.mif',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
    ]
    for sv in ("fes_z80_alu.sv", "fes_z80_engine.sv", "fes_z80_bus.sv", "fes_z80_nmos.sv", "zx81_machine.sv", "fes_computer_mailbox.v"):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_zx81/{sv}')
    for v in (
        "zx81_machine_clock.v", "zx81_keyboard.v",
        "zx81_tape_store.v", "zx81_dpram.v", "zx81_video_720p.v",
        "fes_zx81_core.v", "persona_zx81_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name VERILOG_FILE fes_zx81/{v}')
    return "\n".join(qsf_lines) + "\n"


def stage_486sx_sources(project: Path, output: Path) -> str:
    """Elaborate DE25 486SX pc386_system at 100 MHz via locked Yosys SEAL and stage into project/fes_486sx/."""
    from fractions import Fraction
    import math

    misteross_root = ROOT / "sources/misteross"
    if str(misteross_root) not in sys.path:
        sys.path.insert(0, str(misteross_root))
    from scripts import pc386_quartus as sealer
    from scripts import yosys_netlist
    from scripts import fit_i386_device as fit

    rom_hex = misteross_root / sealer.ROM_HEX
    if not rom_hex.is_file():
        subprocess.run([sys.executable, "scripts/build_pc386_firmware.py", "--download"],
                       cwd=misteross_root, check=True)
    sealer.check_rom(misteross_root)

    cache_root = os.environ.get("FES_TOOLCHAIN_CACHE_ROOT")
    if not cache_root:
        raise RuntimeError("stage-b2 requires FES_TOOLCHAIN_CACHE_ROOT for locked pc386 Yosys")
    yosys = yosys_netlist.authenticate(
        misteross_root, cache_root=Path(cache_root), gpu_router="OFF", lock=sealer.LOCK
    )

    pc386_bld = load(BOARD / "pc386/build.py", "explore_pc386_build")
    derive = load(BOARD / "pc386/derive.py", "explore_pc386_derive")
    sources = {path: (ROOT / path).read_bytes() for path in pc386_bld.SOURCES}
    machine_files, _, _ = pc386_bld.elaboration(sources, model="486sx")

    clk_hz = Fraction(100_000_000)
    params_100mhz = {}
    for name, rate in {**sealer.GUEST_RATES, **pc386_bld.VBE_RATES}.items():
        ratio = Fraction(48_000) / clk_hz if name == "AUDIO" else rate / clk_hz
        if ratio.numerator >= 2**31 or ratio.denominator >= 2**31:
            raise ValueError(f"{name} does not fit pc386_system integer parameters at 100 MHz")
        params_100mhz[f"{name}_N"] = ratio.numerator
        params_100mhz[f"{name}_D"] = ratio.denominator
    params_100mhz["ATA_RESET_CLOCKS"] = math.ceil(sealer.ATA_RESET_SECONDS * clk_hz)
    params_100mhz["I486"] = pc386_bld.I486
    params_100mhz["VBE"] = pc386_bld.VBE
    params_100mhz["NATIVE_CAPTURE"] = 1
    pcm_ratio = Fraction(48_000) / clk_hz
    params_100mhz["CAPTURE_AUDIO_N"] = pcm_ratio.numerator
    params_100mhz["CAPTURE_AUDIO_D"] = pcm_ratio.denominator

    work = output / "yosys-486sx-work"
    shutil.rmtree(work, ignore_errors=True)
    work.mkdir(parents=True)
    by_name = {Path(p).name: p for p in sealer.MACHINE_SOURCES}
    swap = {}
    added = []
    for name, data in machine_files.items():
        (work / name).write_bytes(data)
        if name in by_name:
            swap[by_name[name]] = str(work / name)
        else:
            added.append(str(work / name))
    drop = {"cores/fes-pc386/rtl/pc386_disk.sv"} if "pc386_de25_ata_paged.sv" in machine_files else set()
    machine_srcs = tuple(swap.get(p, p) for p in sealer.MACHINE_SOURCES if p not in drop) + tuple(added)
    netlist = work / "pc386_system.v"
    includes = (*sealer.INCLUDE_DIRS, "boards/de25nano/pc386/generated")
    prog = yosys_netlist.program(
        yosys_netlist.SEAL, top=sealer.MACHINE_TOP, sources=machine_srcs,
        includes=includes, parameters=params_100mhz, netlist=netlist.as_posix(),
    )
    yosys_netlist.run(yosys.path, prog, cwd=misteross_root, program_file=work / "machine.ys", log=work / "yosys.log")
    if "implicitly declared" in (work / "yosys.log").read_text(errors="replace"):
        raise RuntimeError("pc386 Yosys reported implicit declarations")
    net_txt, _ = fit.retarget_ram_attribute(netlist.read_bytes().decode())
    net_txt, _ = fit.drop_duplicate_attributes(net_txt)

    dst = project / "fes_486sx"
    dst.mkdir(parents=True, exist_ok=True)
    (dst / "pc386_system.v").write_bytes(net_txt.encode())
    guard_derived, _ = derive.retarget_window_guard(
        (misteross_root / "cores/fes-common/rtl/fes_hps_ddr_guard.v").read_bytes()
    )
    (dst / "fes_hps_ddr_guard.v").write_bytes(guard_derived)
    for src_path in (
        BOARD / "pc386/fes_de25_hps_window.v",
        BOARD / "pc386/fes_de25_window_arbiter.v",
        BOARD / "pc386/fes_de25_window_unpack.v",
        BOARD / "pc386/generated/fes_de25_hps_window.vh",
        misteross_root / "cores/fes-common/generated/fes_application.vh",
        SHELL_RTL / "persona_486sx_wrapper.v",
        SHELL_RTL / "persona_486sx_b2.sdc",
    ):
        shutil.copyfile(src_path, dst / src_path.name)

    qsf_lines = ['set_global_assignment -name SEARCH_PATH fes_486sx']
    for v in (
        "pc386_system.v",
        "fes_hps_ddr_guard.v",
        "fes_de25_hps_window.v",
        "fes_de25_window_arbiter.v",
        "fes_de25_window_unpack.v",
        "persona_486sx_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name VERILOG_FILE fes_486sx/{v}')
    for sync_pat in (
        "machine_presenter_sequence_sync[*]",
        "machine_presenter_request_sync[*]",
        "machine_presenter_loaded_sync[*]",
        "machine_pixel_reset_sync[*]",
    ):
        qsf_lines.append(
            f'set_instance_assignment -name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS -to "slot_inst|system|{sync_pat}"'
        )
    qsf_lines.append('set_instance_assignment -name AUTO_CLOCK_ENABLE_RECOGNITION OFF -to "slot_inst|system|cpu_q16"')
    qsf_lines.append('set_global_assignment -name SDC_FILE fes_486sx/persona_486sx_b2.sdc')
    return "\n".join(qsf_lines) + "\n"


def stage_pong_sources(project: Path, output: Path) -> str:
    """Stage Pong RTL + fes_gp + fes_gp_crossing into project/fes_pong/."""
    dst = project / "fes_pong"
    dst.mkdir(parents=True, exist_ok=True)
    for rel in (
        ROOT / "sources/misteross/cores/pong/rtl/pong_game.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/fes_video_720p.v",
        ROOT / "sources/misteross/cores/fes-pong/rtl/fes_gp.v",
        ROOT / "sources/misteross/cores/fes-pong/generated/fes_gp.vh",
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        BOARD / "shared-rtl/fes_gp_crossing.v",
        SHELL_RTL / "persona_pong_wrapper.v",
        SHELL_RTL / "persona_pong_b2.sdc",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_pong',
        'set_global_assignment -name SYSTEMVERILOG_FILE fes_pong/pong_game.sv',
        'set_global_assignment -name SYSTEMVERILOG_FILE fes_pong/fes_gp.v',
    ]
    for v in (
        "fes_video_720p.v",
        "fes_gp_crossing.v",
        "persona_pong_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name VERILOG_FILE fes_pong/{v}')
    qsf_lines.append('set_global_assignment -name SDC_FILE fes_pong/persona_pong_b2.sdc')
    return "\n".join(qsf_lines) + "\n"


def stage_riscv_sources(project: Path, output: Path) -> str:
    """Verify and stage FES RV32I RTL + padded M20K RAM init hex into project/fes_riscv/."""
    fw_dir = ROOT / "sources/misteross/cores/fes-riscv/firmware"
    subprocess.run([sys.executable, str(fw_dir / "assemble.py"), "--check"], cwd=fw_dir.parent, check=True)

    dst = project / "fes_riscv"
    dst.mkdir(parents=True, exist_ok=True)
    for idx in range(4):
        raw_lines = (fw_dir / f"firmware.lane{idx}.hex").read_text().splitlines()
        if len(raw_lines) > 8192:
            raise RuntimeError(f"RISC-V firmware lane {idx} exceeds 8192 bytes ({len(raw_lines)})")
        padded = "\n".join([*raw_lines, *(["00"] * (8192 - len(raw_lines)))]) + "\n"
        (dst / f"riscv_lane{idx}.hex").write_text(padded)
        (project / f"riscv_lane{idx}.hex").write_text(padded)

    lane_ram_src = (ROOT / "sources/misteross/cores/fes-riscv/rtl/fes_riscv_lane_ram.sv").read_text()
    m10k_attr = '(* ram_style = "m10k_tdp" *)'
    if lane_ram_src.count(m10k_attr) != 1:
        raise RuntimeError("fes_riscv_lane_ram.sv ram_style contract changed")
    (dst / "fes_riscv_lane_ram.sv").write_text(lane_ram_src.replace(m10k_attr, '(* ramstyle = "M20K" *)'))

    for rel in (
        ROOT / "sources/misteross/cores/fes-common/rtl/riscv/fes_rv32_alu.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/riscv/fes_rv32_csr.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/riscv/fes_rv32_cpu.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/fes_video_720p.v",
        ROOT / "sources/misteross/cores/fes-common/rtl/fes_application_gp.v",
        ROOT / "sources/misteross/cores/fes-common/generated/fes_application.vh",
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        ROOT / "sources/misteross/cores/fes-riscv/rtl/fes_riscv_system.sv",
        BOARD / "shared-rtl/fes_gp_crossing.v",
        SHELL_RTL / "persona_riscv_wrapper.v",
        SHELL_RTL / "persona_riscv_b2.sdc",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = ['set_global_assignment -name SEARCH_PATH fes_riscv']
    for sv in (
        "fes_rv32_alu.sv",
        "fes_rv32_csr.sv",
        "fes_rv32_cpu.sv",
        "fes_riscv_lane_ram.sv",
        "fes_riscv_system.sv",
        "fes_application_gp.v",
    ):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_riscv/{sv}')
    for v in (
        "fes_video_720p.v",
        "fes_gp_crossing.v",
        "persona_riscv_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name VERILOG_FILE fes_riscv/{v}')
    qsf_lines.append('set_global_assignment -name SDC_FILE fes_riscv/persona_riscv_b2.sdc')
    return "\n".join(qsf_lines) + "\n"


def retarget_spectrum_ula_100mhz(source: bytes) -> bytes:
    """Retarget ZX Spectrum 48K ULA from 52.224 MHz to exact 3.5 MHz on 100 MHz clk."""
    replacements = (
        (b"    localparam integer PHASE_ADD = (MODEL == 1 || MODEL == 2) ? 11823 : 875;\n",
         b"    localparam integer PHASE_ADD = 7;\n", 1),
        (b"    localparam integer PHASE_MOD = (MODEL == 1 || MODEL == 2) ? 174080 : 13056;\n",
         b"    localparam integer PHASE_MOD = 200;\n", 1),
        (b"    reg [3:0] since_p = 4'd0;\n",
         b"    reg [4:0] since_p = 5'd0;\n", 1),
        (b"    wire slot_end = fast ? since_p == 4'd4 : wrap;\n",
         b"    wire slot_end = fast ? since_p == 5'd4 : wrap;\n", 1),
        (b"            since_p <= 4'd0;\n",
         b"            since_p <= 5'd0;\n", 2),
        (b"                if (since_p == (fast ? 4'd2 : 4'd6)) tick_n <= 1'b1;\n",
         b"                if (since_p == (fast ? 5'd2 : 5'd14)) tick_n <= 1'b1;\n", 1),
        (b"                if (since_p != 4'd15) since_p <= since_p + 4'd1;\n",
         b"                if (since_p != 5'd31) since_p <= since_p + 5'd1;\n", 1),
        (b"            end else if (since_p == 4'd2 && attr_due) begin\n",
         b"            end else if (since_p == 5'd2 && attr_due) begin\n", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"spectrum_ula 100 MHz retarget contract changed near {before!r}")
        out = out.replace(before, after)
    return out


def stage_spectrum_sources(project: Path, output: Path) -> str:
    """Stage derived ZX Spectrum 48K RTL (100 MHz ULA + M20K tape/video) into project/fes_spectrum/."""
    del output
    dst = project / "fes_spectrum"
    dst.mkdir(parents=True, exist_ok=True)
    spec_derive = load(BOARD / "spectrum/derive.py", "explore_spectrum_derive")
    spec_rtl = ROOT / "sources/misteross/cores/fes-spectrum/rtl"

    for name in ("spectrum_machine.sv",):
        derived, _ = spec_derive.retarget_machine((spec_rtl / name).read_bytes())
        (dst / name).write_bytes(derived)
    for name in ("spectrum_ram.v", "spectrum_video.v", "spectrum_tape.v"):
        derived, _ = spec_derive.retarget_ram(name, (spec_rtl / name).read_bytes())
        (dst / name).write_bytes(derived)
    (dst / "spectrum_ula.sv").write_bytes(retarget_spectrum_ula_100mhz((spec_rtl / "spectrum_ula.sv").read_bytes()))

    for rel in (
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        BOARD / "shared-rtl/generated/fes_firmware_upload.vh",
        ROOT / "sources/misteross/cores/fes-common/rtl/z80/fes_z80_alu.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/z80/fes_z80_engine.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/z80/fes_z80_bus.sv",
        ROOT / "sources/misteross/cores/fes-common/rtl/z80/fes_z80_nmos.sv",
        ROOT / "sources/misteross/cores/fes-zx81/expansions/zonx_ay.v",
        BOARD / "shared-rtl/fes_computer_mailbox.v",
        BOARD / "shared-rtl/fes_firmware_upload.v",
        BOARD / "shared-rtl/fes_spectrum_firmware_rom.v",
        spec_rtl / "spectrum_bus.vh",
        spec_rtl / "spectrum_model.vh",
        spec_rtl / "spectrum_contention.sv",
        spec_rtl / "spectrum_snapshot.v",
        spec_rtl / "spectrum_beta.sv",
        spec_rtl / "spectrum_fdd.sv",
        spec_rtl / "spectrum_upd765.sv",
        spec_rtl / "spectrum_keyboard.v",
        spec_rtl / "spectrum_audio.v",
        SHELL_RTL / "spectrum_pr_tape_store.v",
        SHELL_RTL / "fes_pr_computer_mailbox.v",
        SHELL_RTL / "fes_pr_firmware_upload.v",
        SHELL_RTL / "persona_spectrum_wrapper.v",
        SHELL_RTL / "persona_spectrum_b2.sdc",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_spectrum',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
    ]
    for sv in (
        "fes_z80_alu.sv",
        "fes_z80_engine.sv",
        "fes_z80_bus.sv",
        "fes_z80_nmos.sv",
        "spectrum_contention.sv",
        "spectrum_ula.sv",
        "spectrum_beta.sv",
        "spectrum_fdd.sv",
        "spectrum_upd765.sv",
        "spectrum_machine.sv",
        "fes_pr_computer_mailbox.v",
        "fes_pr_firmware_upload.v",
        "fes_spectrum_firmware_rom.v",
        "spectrum_ram.v",
        "spectrum_tape.v",
        "spectrum_snapshot.v",
        "spectrum_keyboard.v",
        "spectrum_audio.v",
        "spectrum_video.v",
        "zonx_ay.v",
    ):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_spectrum/{sv}')
    for v in (
        "spectrum_pr_tape_store.v",
        "persona_spectrum_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name VERILOG_FILE fes_spectrum/{v}')
    qsf_lines.append('set_global_assignment -name SDC_FILE fes_spectrum/persona_spectrum_b2.sdc')
    return "\n".join(qsf_lines) + "\n"


def stage_pcxt_sources(project: Path, output: Path) -> str:
    """Stage Stage B2 PC/XT DOS PR persona RTL (HPS DDR window + dynamic 720p60 CGA/MDA/HGC) into project/fes_pcxt/."""
    del output
    dst = project / "fes_pcxt"
    dst.mkdir(parents=True, exist_ok=True)
    pcxt_derive = load(BOARD / "pcxt/derive.py", "explore_pcxt_derive")
    pcxt_root = ROOT / "sources/misteross/cores/fes-pcxt"
    common_root = ROOT / "sources/misteross/cores/fes-common"

    for name, data in pcxt_derive.control_rom((pcxt_root / "vendor/mcl86/mcl86_ucode.mem").read_bytes()).items():
        (dst / name).write_bytes(data)
        if name.endswith(".mem"):
            (project / name).write_bytes(data)

    common_sv = (
        "vendor/kf8259/KF8259.sv",
        "vendor/kf8259/KF8259_Bus_Control_Logic.sv",
        "vendor/kf8259/KF8259_Control_Logic.sv",
        "vendor/kf8259/KF8259_In_Service.sv",
        "vendor/kf8259/KF8259_Interrupt_Request.sv",
        "vendor/kf8259/KF8259_Priority_Resolver.sv",
        "vendor/kf8253/KF8253.sv",
        "vendor/kf8253/KF8253_Control_Logic.sv",
        "vendor/kf8253/KF8253_Counter.sv",
        "rtl/fes_dma8237.sv",
    )
    machine_sv = (
        "rtl/pcxt_isa_bridge.sv",
        "rtl/pcxt_isa_boundary.sv",
        "rtl/pcxt_isa_endpoint.sv",
        "expansions/pcxt_isa_probe.sv",
        "expansions/pcxt_6845.sv",
        "expansions/pcxt_display_card.sv",
        "expansions/pcxt_cga_card.sv",
        "expansions/pcxt_mda_card.sv",
        "expansions/pcxt_hercules_card.sv",
        "expansions/pcxt_fdc_card.sv",
        "rtl/pcxt_display_bus.sv",
        "vendor/kf8255/KF8255.sv",
        "vendor/kf8255/KF8255_Control_Logic.sv",
        "vendor/kf8255/KF8255_Group.sv",
        "vendor/kf8255/KF8255_Port.sv",
        "vendor/kf8255/KF8255_Port_C.sv",
        "rtl/pcxt_xtio.sv",
        "rtl/pcxt_xt_keyboard.sv",
        "rtl/pcxt_speaker.sv",
        "rtl/pcxt_motherboard.sv",
        "rtl/pcxt_logic_operand1_mux.sv",
        "vendor/mcl86/mcl86_adder.sv",
        "vendor/mcl86/mcl86_eu_core.sv",
        "vendor/mcl86/mcl86_biu_max.sv",
        "vendor/mcl86/mcl86_ucode.sv",
        "vendor/mcl86/i8088.sv",
        "rtl/pcxt_cpu_bus.sv",
        "rtl/pcxt_cpu.sv",
        "rtl/pcxt_machine.sv",
        "rtl/pcxt_machine_settings.sv",
        "rtl/pcxt_disk_loader.sv",
        "rtl/pcxt_sector_writer.sv",
        "rtl/pcxt_media_arbiter.sv",
        "rtl/pcxt_media_writer.sv",
        "rtl/pcxt_media.sv",
        "rtl/pcxt_boot_media_gate.sv",
        "rtl/pcxt_hid_keyboard.sv",
        "rtl/pcxt_xt_keyboard_bat.sv",
        "rtl/pcxt_video_dynamic.sv",
    )
    headers = (
        common_root / "generated/fes_computer.vh",
        common_root / "generated/fes_pcxt_isa.vh",
        common_root / "generated/fes_video_part.vh",
        BOARD / "shared-rtl/generated/fes_firmware_upload.vh",
        pcxt_root / "vendor/kf8255/KF8255_Definitions.svh",
        common_root / "vendor/kf8253/KF8253_Definitions.svh",
        common_root / "vendor/kf8259/KF8259_Common_Package.svh",
    )
    pr_shared_sv = (
        SHELL_RTL / "fes_pr_computer_mailbox.v",
        SHELL_RTL / "fes_pr_firmware_upload.v",
    )
    shared_inc = (
        BOARD / "shared-rtl/fes_computer_mailbox.v",
        BOARD / "shared-rtl/fes_firmware_upload.v",
    )
    shared_v = (
        BOARD / "shared-rtl/fes_pcxt_firmware.v",
        common_root / "rtl/fes_video_part_direct.v",
    )
    slot_v = (
        SHELL_RTL / "pcxt_pr_video_dpram.v",
        SHELL_RTL / "pcxt_pr_window_memory.v",
        SHELL_RTL / "persona_pcxt_wrapper.v",
    )
    for rel in (
        *headers,
        *shared_inc,
        *pr_shared_sv,
        *shared_v,
        *slot_v,
        SHELL_RTL / "persona_pcxt_b2.sdc",
        *(common_root / p for p in common_sv),
        *(pcxt_root / p for p in machine_sv),
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_pcxt',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
    ]
    for sv in (
        *(Path(p).name for p in common_sv),
        *(Path(p).name for p in machine_sv),
        *(p.name for p in pr_shared_sv),
    ):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_pcxt/{sv}')
    for v in (*shared_v, *slot_v):
        qsf_lines.append(f'set_global_assignment -name VERILOG_FILE fes_pcxt/{v.name}')
    qsf_lines.append('set_global_assignment -name SDC_FILE fes_pcxt/persona_pcxt_b2.sdc')
    qsf_lines.append('set_instance_assignment -name MAX_FANOUT 256 -to slot_inst|machine_reset')
    qsf_lines.append('set_instance_assignment -name AUTO_CLOCK_ENABLE_RECOGNITION OFF -to slot_inst|machine|cpu|cpu|u_biu_core')
    return "\n".join(qsf_lines) + "\n"


def retarget_c64_drive_100mhz(source: bytes) -> bytes:
    """Propagate SYSTEM_CLOCK_HZ to c64_drive1541 and drop native opcode-decode taps."""
    replacements = (
        (b"    c64_drive1541 drive (\n",
         b"    c64_drive1541 #(.SYSTEM_CLOCK_HZ(SYSTEM_CLOCK_HZ)) drive (\n", 1),
        (b"    output wire decoded,\n    output wire [15:0] decoded_address,\n", b"", 1),
        (b",\n        .decoded(decoded), .decoded_address(decoded_address)", b"", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"c64_machine PR retarget contract changed near {before!r}")
        out = out.replace(before, after)
    return out


def stage_c64_sources(project: Path, output: Path) -> str:
    """Stage derived C64 PAL RTL (100 MHz machine + M20K D64/frame store) into project/fes_c64/."""
    del output
    dst = project / "fes_c64"
    dst.mkdir(parents=True, exist_ok=True)
    c64_derive = load(BOARD / "c64/derive.py", "explore_c64_derive")
    c64_rtl = ROOT / "sources/misteross/cores/fes-c64/rtl"
    cpu_dir = ROOT / "sources/misteross/cores/fes-common/rtl/cpu6502"

    derived_machine, _ = c64_derive.retarget_machine((c64_rtl / "c64_machine.sv").read_bytes(), native=True)
    (dst / "c64_machine.sv").write_bytes(retarget_c64_drive_100mhz(derived_machine))
    for name in ("c64_ram.v", "c64_color_ram.v"):
        derived, _ = c64_derive.retarget_ram(name, (c64_rtl / name).read_bytes())
        (dst / name).write_bytes(derived)
    derived_medium, _ = c64_derive.retarget_medium((c64_rtl / "c64_d64_medium.sv").read_bytes())
    (dst / "c64_d64_medium.sv").write_bytes(derived_medium)
    derived_frame, _ = c64_derive.retarget_frame_store((c64_rtl / "c64_frame_store.sv").read_bytes(), native=True)
    (dst / "c64_frame_store.sv").write_bytes(derived_frame)

    for rel in (
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        BOARD / "shared-rtl/generated/fes_firmware_upload.vh",
        cpu_dir / "cpu6502.v",
        cpu_dir / "cpu6502_alu.v",
        BOARD / "shared-rtl/fes_computer_mailbox.v",
        BOARD / "shared-rtl/fes_firmware_upload.v",
        BOARD / "shared-rtl/fes_c64_firmware_rom.v",
        c64_rtl / "c64_bus.vh",
        c64_rtl / "c64_timing.vh",
        c64_rtl / "c64_sid_combined_waves.vh",
        c64_rtl / "c64_sid_8580_waves.vh",
        c64_rtl / "c64_sid_svf_tables.vh",
        c64_rtl / "c64_vic_graphics_pixels.sv",
        c64_rtl / "c64_vic_sprite_pixels.sv",
        c64_rtl / "c64_vic_collisions.sv",
        c64_rtl / "c64_vic_fetch.sv",
        c64_rtl / "c64_vic_sprite_fetch.sv",
        c64_rtl / "c64_vic.v",
        c64_rtl / "c64_sid.v",
        c64_rtl / "c64_sid_envelope.sv",
        c64_rtl / "c64_sid_oscillator.sv",
        c64_rtl / "c64_sid_wave_tables.sv",
        c64_rtl / "c64_sid_svf.sv",
        c64_rtl / "c64_cia.v",
        c64_rtl / "c64_drive1541.sv",
        c64_rtl / "c64_via.v",
        c64_rtl / "c64_gcr_read.v",
        c64_rtl / "c64_keyboard.v",
        SHELL_RTL / "c64_pr_disk_store.v",
        SHELL_RTL / "fes_pr_computer_mailbox.v",
        SHELL_RTL / "fes_pr_firmware_upload.v",
        SHELL_RTL / "persona_c64_wrapper.v",
        SHELL_RTL / "persona_c64_b2.sdc",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_c64',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
        'set_instance_assignment -name AUTO_CLOCK_ENABLE_RECOGNITION OFF -to "slot_inst|machine|sid"',
    ]
    for sv in (
        "cpu6502.v",
        "cpu6502_alu.v",
        "c64_vic_graphics_pixels.sv",
        "c64_vic_sprite_pixels.sv",
        "c64_vic_collisions.sv",
        "c64_vic_fetch.sv",
        "c64_vic_sprite_fetch.sv",
        "c64_frame_store.sv",
        "c64_vic.v",
        "c64_sid_envelope.sv",
        "c64_sid_oscillator.sv",
        "c64_sid_wave_tables.sv",
        "c64_sid_svf.sv",
        "c64_sid.v",
        "c64_cia.v",
        "c64_via.v",
        "c64_drive1541.sv",
        "c64_gcr_read.v",
        "c64_d64_medium.sv",
        "c64_keyboard.v",
        "c64_ram.v",
        "c64_color_ram.v",
        "fes_pr_computer_mailbox.v",
        "fes_pr_firmware_upload.v",
        "fes_c64_firmware_rom.v",
        "c64_machine.sv",
        "c64_pr_disk_store.v",
        "persona_c64_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_c64/{sv}')
    qsf_lines.append('set_global_assignment -name SDC_FILE fes_c64/persona_c64_b2.sdc')
    return "\n".join(qsf_lines) + "\n"


def retarget_atari_st_system_100mhz(source: bytes) -> bytes:
    """Parameterize st_system SYSTEM_CLOCK_HZ for 100 MHz PR slot operation."""
    replacements = (
        (b"module st_system #(\n",
         b"module st_system #(\n    parameter integer SYSTEM_CLOCK_HZ = 52_224_000,\n", 1),
        (b"    st_machine #(.CPU_CLOCK_HZ(CPU_CLOCK_HZ),",
         b"    st_machine #(.SYSTEM_CLOCK_HZ(SYSTEM_CLOCK_HZ), .CPU_CLOCK_HZ(CPU_CLOCK_HZ),", 1),
        (b"    st_io #(.CPU_CLOCK_HZ(CPU_CLOCK_HZ),",
         b"    st_io #(.SYSTEM_CLOCK_HZ(SYSTEM_CLOCK_HZ), .CPU_CLOCK_HZ(CPU_CLOCK_HZ),", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"st_system 100 MHz retarget contract changed near {before!r}")
        out = out.replace(before, after)
    return out


def retarget_atari_st_io_100mhz(source: bytes) -> bytes:
    """Propagate SYSTEM_CLOCK_HZ to st_floppy inside st_io."""
    before = b"    st_floppy #(.ENABLE_WRITE(ENABLE_FLOPPY_WRITE)) floppy (\n"
    after = b"    st_floppy #(.ENABLE_WRITE(ENABLE_FLOPPY_WRITE), .SYSTEM_CLOCK_HZ(SYSTEM_CLOCK_HZ)) floppy (\n"
    if source.count(before) != 1:
        raise ValueError("st_io 100 MHz st_floppy retarget contract changed")
    return source.replace(before, after)


def retarget_atari_st_video_adapter_m20k(source: bytes) -> bytes:
    """Force dual-clock M20K inference without rw-check timing arcs for st_video_adapter line caches."""
    before = (
        b"    reg [15:0] cache0 [0:79];\n"
        b"    reg [15:0] cache1 [0:79];\n"
    )
    after = (
        b'    (* ramstyle = "M20K, no_rw_check" *) reg [15:0] cache0 [0:79];\n'
        b'    (* ramstyle = "M20K, no_rw_check" *) reg [15:0] cache1 [0:79];\n'
    )
    if source.count(before) != 1:
        raise ValueError("st_video_adapter M20K retarget contract changed")
    return source.replace(before, after)


def stage_atari_st_sources(project: Path, output: Path) -> str:
    """Stage derived Atari 520ST RTL (100 MHz machine + HPS DDR window + st_video_adapter) into project/fes_atari_st/."""
    del output
    dst = project / "fes_atari_st"
    dst.mkdir(parents=True, exist_ok=True)
    st_derive = load(BOARD / "atari-st/derive.py", "explore_atari_st_derive")
    st_rtl = ROOT / "sources/misteross/cores/fes-atari-st/rtl"
    fx_dir = ROOT / "sources/misteross/cores/fes-common/rtl/fx68k"

    sys_derived, _ = st_derive.retarget_system((st_rtl / "st_system.sv").read_bytes())
    (dst / "st_system.sv").write_bytes(retarget_atari_st_system_100mhz(sys_derived))
    mach_derived, _ = st_derive.retarget_machine((st_rtl / "st_machine.sv").read_bytes())
    (dst / "st_machine.sv").write_bytes(mach_derived)
    io_derived, _ = st_derive.retarget_io((st_rtl / "st_io.sv").read_bytes())
    (dst / "st_io.sv").write_bytes(retarget_atari_st_io_100mhz(io_derived))
    cpu_derived, _ = st_derive.retarget_cpu((fx_dir / "fx68k.sv").read_bytes())
    (dst / "fx68k.sv").write_bytes(cpu_derived)
    (dst / "st_video_adapter.sv").write_bytes(
        retarget_atari_st_video_adapter_m20k((st_rtl / "st_video_adapter.sv").read_bytes())
    )

    # Quartus reads 68000 microcode/nanocode ROM images by bare filename during elaboration.
    for mem_name in ("microrom.mem", "nanorom.mem"):
        shutil.copyfile(fx_dir / mem_name, dst / mem_name)
        shutil.copyfile(fx_dir / mem_name, project / mem_name)

    for rel in (
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        ROOT / "sources/misteross/cores/fes-common/generated/fes_video_part.vh",
        BOARD / "shared-rtl/generated/fes_firmware_upload.vh",
        fx_dir / "fx68kAlu.sv",
        fx_dir / "uaddrPla.sv",
        st_rtl / "st_cpu.sv",
        st_rtl / "st_mfp.sv",
        st_rtl / "st_acia.sv",
        st_rtl / "st_ikbd.sv",
        st_rtl / "st_ym2149.sv",
        st_rtl / "st_ym_filter.sv",
        st_rtl / "st_ym_mixer.sv",
        st_rtl / "st_ym_mix_rom.sv",
        st_rtl / "st_floppy.sv",
        st_rtl / "st_floppy_writer.sv",
        st_rtl / "st_media_writer.sv",
        st_rtl / "st_media_port.sv",
        st_rtl / "st_video.sv",
        ROOT / "sources/misteross/cores/fes-zx81/expansions/zonx_ay.v",
        ROOT / "sources/misteross/cores/fes-common/rtl/fes_video_part_direct.v",
        BOARD / "shared-rtl/fes_computer_mailbox.v",
        BOARD / "shared-rtl/fes_firmware_upload.v",
        BOARD / "shared-rtl/fes_st_rom_sdram.v",
        SHELL_RTL / "fes_pr_computer_mailbox.v",
        SHELL_RTL / "fes_pr_firmware_upload.v",
        SHELL_RTL / "atari_st_pr_window_memory.v",
        SHELL_RTL / "persona_atari_st_wrapper.v",
        SHELL_RTL / "persona_atari_st_b2.sdc",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_atari_st',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
        'set_instance_assignment -name MAX_FANOUT 256 -to "slot_inst|machine_reset"',
        'set_instance_assignment -name ALLOW_SYNCH_CTRL_USAGE OFF -to "slot_inst|system|machine|cpu|cpu|excUnit|alu|row[*]"',
    ]
    for sync_pat in (
        "hold_meta",
        "hold_sync",
        "config_req_meta",
        "config_req_sync",
        "config_ack_meta",
        "config_ack_sync",
        "job_req_meta[*]",
        "job_req_sync[*]",
        "job_done_meta[*]",
        "job_done_sync[*]",
    ):
        qsf_lines.append(
            f'set_instance_assignment -name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS -to "slot_inst|video_adapter|{sync_pat}"'
        )
    for sv in (
        "fx68kAlu.sv",
        "uaddrPla.sv",
        "fx68k.sv",
        "st_cpu.sv",
        "st_mfp.sv",
        "st_acia.sv",
        "st_ikbd.sv",
        "zonx_ay.v",
        "st_ym_mix_rom.sv",
        "st_ym_mixer.sv",
        "st_ym_filter.sv",
        "st_ym2149.sv",
        "st_floppy_writer.sv",
        "st_floppy.sv",
        "st_media_writer.sv",
        "st_media_port.sv",
        "st_io.sv",
        "st_machine.sv",
        "st_system.sv",
        "st_video.sv",
        "st_video_adapter.sv",
        "fes_video_part_direct.v",
        "fes_pr_computer_mailbox.v",
        "fes_pr_firmware_upload.v",
        "fes_st_rom_sdram.v",
        "atari_st_pr_window_memory.v",
        "persona_atari_st_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_atari_st/{sv}')
    qsf_lines.append('set_global_assignment -name SDC_FILE fes_atari_st/persona_atari_st_b2.sdc')
    return "\n".join(qsf_lines) + "\n"


def cmd_stage_b2(args):
    placement = args.placement
    routing = args.routing
    for r in (placement, routing):
        if not re.fullmatch(r"(?:X[0-9]+ Y[0-9]+ X[0-9]+ Y[0-9]+(?:\s*;\s*|\s+|$))+", r):
            raise ValueError(f"invalid region format: {r}")
    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=True)
    tools = resolve_quartus(args.quartus_root)
    vendor = resolve_vendor_archive(args.vendor_archive)
    project, meta = prepare_minimal_hdmi_pr_project(
        output, vendor, tools, ddr_bridge=True, realcore_shell=True
    )

    zx81_qsf = stage_zx81_sources(project, output)
    sx486_qsf = stage_486sx_sources(project, output)
    pong_qsf = stage_pong_sources(project, output)
    riscv_qsf = stage_riscv_sources(project, output)
    spectrum_qsf = stage_spectrum_sources(project, output)
    c64_qsf = stage_c64_sources(project, output)
    pcxt_qsf = stage_pcxt_sources(project, output)
    atari_st_qsf = stage_atari_st_sources(project, output)

    common, partition, sdc_lines = split_qsf((project / "golden_top.qsf").read_text())
    reserved = region_qsf(placement, routing)
    revs = ("pr_base_b2", "persona_idle_b2", "persona_zx81_b2", "persona_486sx_b2", "persona_pong_b2", "persona_riscv_b2", "persona_spectrum_b2", "persona_c64_b2", "persona_pcxt_b2", "persona_atari_st_b2")
    (project / f"{PROJECT}.qpf").write_text(
        'QUARTUS_VERSION = "26.3"\n' + "".join(f'PROJECT_REVISION = "{r}"\n' for r in revs)
    )
    idle_sdc = 'set_global_assignment -name SDC_FILE fes_link/persona_idle_b2.sdc\n'
    (project / "pr_base_b2.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_BASE\n' +
        partition + reserved +
        'set_instance_assignment -name EXPORT_PARTITION_SNAPSHOT_FINAL root_b2.qdb -to |\n' +
        sdc_lines + idle_sdc
    )
    (project / "persona_idle_b2.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
        'set_instance_assignment -name QDB_FILE_PARTITION root_b2.qdb -to |\n' +
        partition + sdc_lines + idle_sdc
    )
    (project / "persona_zx81_b2.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
        'set_instance_assignment -name QDB_FILE_PARTITION root_b2.qdb -to |\n' +
        partition + zx81_qsf +
        'set_instance_assignment -name ENTITY_REBINDING hdmi_pr_realcore_slot_zx81 -to slot_inst\n' +
        sdc_lines
    )
    (project / "persona_486sx_b2.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
        'set_instance_assignment -name QDB_FILE_PARTITION root_b2.qdb -to |\n' +
        partition + sx486_qsf +
        'set_instance_assignment -name ENTITY_REBINDING hdmi_pr_realcore_slot_486sx -to slot_inst\n' +
        sdc_lines
    )
    (project / "persona_pong_b2.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
        'set_instance_assignment -name QDB_FILE_PARTITION root_b2.qdb -to |\n' +
        partition + pong_qsf +
        'set_instance_assignment -name ENTITY_REBINDING hdmi_pr_realcore_slot_pong -to slot_inst\n' +
        sdc_lines
    )
    (project / "persona_riscv_b2.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
        'set_instance_assignment -name QDB_FILE_PARTITION root_b2.qdb -to |\n' +
        partition + riscv_qsf +
        'set_instance_assignment -name ENTITY_REBINDING hdmi_pr_realcore_slot_riscv -to slot_inst\n' +
        sdc_lines
    )
    (project / "persona_spectrum_b2.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
        'set_instance_assignment -name QDB_FILE_PARTITION root_b2.qdb -to |\n' +
        partition + spectrum_qsf +
        'set_instance_assignment -name ENTITY_REBINDING hdmi_pr_realcore_slot_spectrum -to slot_inst\n' +
        sdc_lines
    )
    (project / "persona_c64_b2.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
        'set_instance_assignment -name QDB_FILE_PARTITION root_b2.qdb -to |\n' +
        partition + c64_qsf +
        'set_instance_assignment -name ENTITY_REBINDING hdmi_pr_realcore_slot_c64 -to slot_inst\n' +
        sdc_lines
    )
    (project / "persona_pcxt_b2.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
        'set_instance_assignment -name QDB_FILE_PARTITION root_b2.qdb -to |\n' +
        partition + pcxt_qsf +
        'set_instance_assignment -name ENTITY_REBINDING hdmi_pr_realcore_slot_pcxt -to slot_inst\n' +
        sdc_lines
    )
    (project / "persona_atari_st_b2.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
        'set_instance_assignment -name QDB_FILE_PARTITION root_b2.qdb -to |\n' +
        partition + atari_st_qsf +
        'set_instance_assignment -name ENTITY_REBINDING hdmi_pr_realcore_slot_atari_st -to slot_inst\n' +
        sdc_lines
    )

    results = {
        "stage": "B2",
        "meta": meta,
        "tools": tools["version"],
        "project": str(project),
        "placement": placement,
        "routing": routing,
        "revisions": {},
    }
    base_pof = None
    for rev in revs:
        res = compile_and_analyze_rev(
            tools, project, output, rev, is_base=(rev == "pr_base_b2"), base_pof=base_pof, log_prefix="stage-b2"
        )
        if rev == "pr_base_b2":
            base_pof = res["pfg"]["sof"]
        results["revisions"][rev] = res
    (output / "stage-b2-summary.json").write_text(json.dumps(results, indent=2) + "\n")

    lines = [
        "# DE25 Persistent HDMI + PR + 128-bit F2SDRAM Real Cores (Stage B2) Summary",
        f"- Device: `{DEVICE}` (`46,800` ALMs, `358` M20Ks, `188` DSPs)",
        f"- Revision: `{meta['revision']}` (dirty={meta['dirty']})",
        f"- Placement region (`slot_inst`): `{placement}`",
        f"- Routing region (`slot_inst`): `{routing}`",
        "",
    ]
    for rev in revs:
        r = results["revisions"][rev]
        c = r["capacities"]
        lines.append(f"## Revision `{rev}`")
        lines.append(
            f"- **Static Shell (excl. PR)**: ALMs=`{c.get('root_static_alms_used')}/{c.get('root_static_alms_cap')}`, "
            f"M20Ks=`{c.get('root_static_m20ks_used')}/{c.get('root_static_m20ks_cap')}`"
        )
        lines.append(
            f"- **`slot0` PR Slot**: ALMs=`{c.get('slot0_alms_used')}/{c.get('slot0_alms_cap')}`, "
            f"M20Ks=`{c.get('slot0_m20ks_used')}/{c.get('slot0_m20ks_cap')}`, "
            f"DSPs=`{c.get('slot0_dsps_used')}/{c.get('slot0_dsps_cap')}`"
        )
        if r["root_partition_reused"] is not None:
            lines.append(f"- **`root_partition` final snapshot reused**: `{r['root_partition_reused']}` (preserved=`{c.get('total_preserved_core_logic')}`)")
        lines.append(
            f"- **STA worst slack**: `{r['sta_worst_slack']} ns` (neg={len(r['sta_negative_rows'])}/{r['sta_rows']}, "
            f"CritWarns=`{r['critical_warnings']}`, ids=`{json.dumps(r['critical_warning_counts'])}`)"
        )
        if "slot0_rbf" in r["pfg"]:
            p = r["pfg"]["slot0_rbf"]
            lines.append(f"- **`{p['file']}`**: `{p['size_bytes']}` B ({p['size_bytes']/1024/1024:.2f} MiB), integrity=`{p['integrity']}`, POF0=`{p['region_id']}`")
        elif "sof" in r["pfg"]:
            p = r["pfg"]["sof"]
            lines.append(f"- **`{p['file']}`**: `{p['size_bytes']}` B, POF0=`{p['region_id']}`, hash=`{p['hash']}`")
        lines.append("")
    md_text = "\n".join(lines) + "\n"
    (output / "stage-b2-summary.md").write_text(md_text)
    print(md_text)


def cmd_package_b2(args: argparse.Namespace) -> None:
    """Convert Stage B2 PR outputs into a verified Linux HPS-first deployment bundle."""
    import shutil

    stage_b2_dir = args.stage_b2_dir.resolve()
    src_project = stage_b2_dir / "scanout-base/combined/hps/project"
    if not src_project.is_dir():
        raise FileNotFoundError(f"missing Stage B2 HPS project directory: {src_project}")
    src_qsf = src_project / "golden_top.qsf"
    src_boot = src_project / "software/u-boot/spl/u-boot-spl-dtb.hex"
    src_out = src_project / "output_files"
    src_sof = src_out / "pr_base_b2.sof"
    slot_names = (
        "persona_idle_b2.slot0.rbf",
        "persona_zx81_b2.slot0.rbf",
        "persona_486sx_b2.slot0.rbf",
        "persona_pong_b2.slot0.rbf",
        "persona_riscv_b2.slot0.rbf",
        "persona_spectrum_b2.slot0.rbf",
        "persona_c64_b2.slot0.rbf",
        "persona_pcxt_b2.slot0.rbf",
        "persona_atari_st_b2.slot0.rbf",
    )
    for req in (src_qsf, src_boot, src_sof, *(src_out / n for n in slot_names)):
        if not req.is_file():
            raise FileNotFoundError(f"missing Stage B2 input file: {req}")

    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=True)
    hps_work = output / "hps-work"
    if hps_work.exists():
        shutil.rmtree(hps_work)
    work_proj = hps_work / "project"
    (work_proj / "software/u-boot/spl").mkdir(parents=True, exist_ok=True)
    shutil.copy2(src_qsf, work_proj / "golden_top.qsf")
    shutil.copy2(src_boot, work_proj / "software/u-boot/spl/u-boot-spl-dtb.hex")
    staged_sof = hps_work / "pr_base_b2.sof"
    shutil.copy2(src_sof, staged_sof)

    tools = resolve_quartus(args.quartus_root)
    hps = load(BOARD / "hps/build.py", "explore_hps")
    hps_meta = hps.linux_configuration_artifacts(
        hps_work, tools["quartus_sh"], staged_sof, hps_initialization="HPS FIRST"
    )

    bundle_specs = [("pr_base_b2.core.rbf", "linux-static-base", hps_work / "linux-boot.core.rbf")]
    for name in slot_names:
        bundle_specs.append((name, "pr-slot0-persona", src_out / name))

    artifacts = {}
    pof_ref = None
    for filename, role, src_path in bundle_specs:
        dst_path = output / filename
        shutil.copy2(src_path, dst_path)
        pfg = inspect_pfg(
            tools,
            dst_path,
            output,
            output / f"package-b2-{dst_path.name.replace('.', '_')}",
            check_integrity=True,
        )
        if pfg.get("integrity") != "OK":
            raise RuntimeError(f"integrity check failed for {filename}: {pfg!r}")
        pof = (pfg.get("region_id"), pfg.get("hash"))
        if not pof[0] or not pof[1]:
            raise RuntimeError(f"missing POF0 metadata for {filename}: {pfg!r}")
        if pof_ref is None:
            pof_ref = pof
        elif pof != pof_ref:
            raise RuntimeError(f"POF0 mismatch for {filename}: {pof!r} != {pof_ref!r}")
        artifacts[filename] = {
            "role": role,
            "size_bytes": dst_path.stat().st_size,
            "sha256": sha(dst_path.read_bytes()),
            "device": pfg.get("device"),
            "region_id": pfg["region_id"],
            "hash": pfg["hash"],
            "integrity": pfg["integrity"],
        }

    manifest = {
        "stage": "B2-linux-bundle",
        "stage_b2_dir": str(stage_b2_dir),
        "quartus": tools["version"],
        "hps_initialization": hps_meta["hps_initialization"],
        "bootloader_sha256": hps_meta["bootloader_sha256"],
        "source_sof_sha256": hps_meta["compiled_sof_sha256"],
        "pof0": {"region_id": pof_ref[0], "hash": pof_ref[1]},
        "csr_offsets": {
            "fes_pr_control": "0x10700",
            "fes_pr_bridge_computer": "0x10300",
            "fes_pr_bridge_win_ctrl": "0x10400",
        },
        "artifacts": artifacts,
    }
    (output / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n")
    print(json.dumps(manifest, indent=2))


def main() -> int:
    p = argparse.ArgumentParser(description=__doc__)
    sub = p.add_subparsers(dest="cmd", required=True)
    for name in ("stage-a1", "stage-a2", "probe-expand", "stage-b1", "stage-b2", "package-b2"):
        sp = sub.add_parser(name)
        sp.add_argument("--output", required=True, type=Path)
        sp.add_argument("--quartus-root", type=Path)
        if name == "package-b2":
            sp.add_argument("--stage-b2-dir", required=True, type=Path)
            continue
        sp.add_argument("--vendor-archive", type=Path)
        if name == "stage-a2":
            sp.add_argument("--placement", required=True)
            sp.add_argument("--routing", required=True)
            sp.add_argument("--big-m20ks", type=int, default=200)
            sp.add_argument("--big-dsps", type=int, default=24)
            sp.add_argument("--big-stages", type=int, default=180)
        elif name == "stage-b1":
            sp.add_argument("--placement", default="X2 Y5 X100 Y49")
            sp.add_argument("--routing", default="X1 Y4 X101 Y50")
            sp.add_argument("--big-m20ks", type=int, default=200)
            sp.add_argument("--big-dsps", type=int, default=48)
            sp.add_argument("--big-stages", type=int, default=225)
        elif name == "stage-b2":
            sp.add_argument("--placement", default="X2 Y5 X100 Y49")
            sp.add_argument("--routing", default="X1 Y4 X101 Y50")
    args = p.parse_args()
    with quartus_lease("pro", label=f"de25 hdmi-shell-explore {args.cmd}"):
        if args.cmd == "stage-a1":
            cmd_stage_a1(args)
        elif args.cmd == "stage-a2":
            cmd_stage_a2(args)
        elif args.cmd == "probe-expand":
            cmd_probe_expand(args)
        elif args.cmd == "stage-b1":
            cmd_stage_b1(args)
        elif args.cmd == "stage-b2":
            cmd_stage_b2(args)
        else:
            cmd_package_b2(args)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
