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
    log_path.parent.mkdir(parents=True, exist_ok=True)
    with log_path.open("w") as handle:
        proc = subprocess.run(cmd, cwd=cwd, stdout=handle, stderr=subprocess.STDOUT, check=False)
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


def prepare_minimal_hdmi_pr_project(output: Path, vendor_archive: Path, tools: dict, *, persona_entity: str = "hdmi_pr_persona_idle", persona_params: dict | None = None) -> tuple[Path, dict]:
    scanout = load(BOARD / "scanout/build.py", "explore_scanout")
    head_rev = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
    dirty = subprocess.check_output(["git", "status", "--porcelain", "--untracked-files=normal"], cwd=ROOT, text=True).strip()
    revision = head_rev if not dirty else None
    build_id = sha(f"hdmi-pr-explore-{head_rev}".encode())[:32]
    # Note: scanout.prepare uses git show(revision:...) when revision is given; fall back to working tree only if dirty without package_build_id
    scanout_out = output / "scanout-base"
    if revision is not None:
        scanout_out, _, hps, _ = scanout.prepare(vendor_archive, scanout_out, revision=revision, hps_first=True, linux_dma=True, package_build_id=build_id)
    else:
        scanout_out, _, hps, _ = scanout.prepare(vendor_archive, scanout_out, revision=None, hps_first=True, linux_dma=True)

    project = scanout_out / "combined/hps/project"
    local = project / "fes_link"
    local.mkdir(exist_ok=True)
    for rel in ("fpga/shell.v", "fpga/fes_de25_pr_control_hw.tcl", "generated/fes_de25_pr_control.vh", "clocks.sdc"):
        dst = local / rel.removeprefix("fpga/")
        dst.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(LINK_PROOF / rel, dst)
    shutil.copyfile(HERE / "pr_shell_bus.v", local / "pr_shell_bus.v")
    shutil.copyfile(HERE / "personas.v", local / "personas.v")

    if revision is not None:
        scanout.managed_fabric_helper(project.parent).retire_managed_emif_reference(project)
    else:
        sdc_path = project / "ghrd_timing.sdc"
        dup = 'create_clock -name EMIF_REF_CLOCK -period "166.6666MHz" [get_ports LPDDR4A_REFCLK_p]'
        sdc_path.write_text(sdc_path.read_text().replace(dup, "# retired duplicate EMIF_REF_CLOCK"))

    # Wire fes_pr_control into integrate-mailbox.tcl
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
    script = script.replace(periph_anchor, periph_insert + "\n" + periph_anchor)
    script = script.replace(top_anchor, top_exports + top_anchor)
    (project / "integrate-mailbox.tcl").write_text(script)

    # Wire pr_shell_bus + slot_inst in golden_top.v
    top = (project / "golden_top.v").read_text()
    top_qsys_anchor = "qsys_top soc_inst ("
    if top.count(top_qsys_anchor) != 1 or top.count("endmodule") != 1:
        raise RuntimeError("unexpected golden_top.v anchors")
    top = top.replace(top_qsys_anchor, """wire pr_req, pr_reset, pr_rsp_valid, pr_frozen, pr_running;
wire [7:0] pr_address;
wire [31:0] pr_rsp_data, pr_isolated_data, pr_static_count, pr_retired, pr_last_data;
qsys_top soc_inst (
.fes_pr_slot_req(pr_req), .fes_pr_slot_address(pr_address), .fes_pr_slot_reset(pr_reset),
.fes_pr_slot_rsp_valid(pr_rsp_valid), .fes_pr_slot_rsp_data(pr_rsp_data),
.fes_pr_diagnostic_frozen(pr_frozen), .fes_pr_diagnostic_running(pr_running),
.fes_pr_diagnostic_isolated_data(pr_isolated_data), .fes_pr_diagnostic_static_count(pr_static_count),
.fes_pr_diagnostic_retired(pr_retired), .fes_pr_diagnostic_last_data(pr_last_data),
""")
    param_str = ""
    if persona_params:
        parts = [f".{k}({v})" for k, v in persona_params.items()]
        param_str = "#(" + ", ".join(parts) + ") "
    top = top.replace("endmodule", f"""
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
""")
    (project / "golden_top.v").write_text(top)

    # Update golden_top.qsf
    qsf = (project / "golden_top.qsf").read_text()
    qsf += (
        '\nset_global_assignment -name IP_SEARCH_PATHS "custom_ip/**/*;fes_mailbox;fes_link"\n'
        'set_global_assignment -name VERILOG_FILE fes_link/pr_shell_bus.v\n'
        'set_global_assignment -name VERILOG_FILE fes_link/personas.v\n'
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
        scanout.repair_generated_reset_timing(project.parent)
        reset_helper = scanout.shared_reset_helper(project.parent)
        reset_helper.ORIGINAL_SHA256[reset_helper.PARENT] = sha((project / reset_helper.PARENT).read_bytes())
        reset_helper.apply(project.parent)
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


def cmd_stage_a2(args):
    for r in (args.placement, args.routing):
        if not re.fullmatch(r"(?:X[0-9]+ Y[0-9]+ X[0-9]+ Y[0-9]+(?:\s*;\s*|\s+|$))+", r):
            raise ValueError(f"invalid region format: {r}")
    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=True)
    tools = resolve_quartus(args.quartus_root)
    vendor = resolve_vendor_archive(args.vendor_archive)
    project, meta = prepare_minimal_hdmi_pr_project(output, vendor, tools)

    base_qsf = (project / "golden_top.qsf").read_text()
    # Clean out SDC lines and place them after PR assignments matching link-proof/build.py
    qsf_lines = base_qsf.splitlines()
    sdc_lines = "\n".join(l for l in qsf_lines if l.startswith("set_global_assignment -name SDC_FILE ")) + "\n"
    common = "\n".join(l for l in qsf_lines if not l.startswith("set_global_assignment -name SDC_FILE ")) + "\n"
    common += "set_global_assignment -name ENABLE_PR_POF_ID ON\n"
    partition = (
        'set_instance_assignment -name PARTITION slot0 -to slot_inst\n'
        'set_instance_assignment -name PARTIAL_RECONFIGURATION_PARTITION ON -to slot_inst\n'
    )
    reserved = (
        f'set_instance_assignment -name PLACE_REGION "{args.placement}" -to slot_inst\n'
        f'set_instance_assignment -name ROUTE_REGION "{args.routing}" -to slot_inst\n'
        'set_instance_assignment -name RESERVE_PLACE_REGION ON -to slot_inst\n'
        'set_instance_assignment -name RESERVE_ROUTE_REGION ON -to slot_inst\n'
        'set_instance_assignment -name CORE_ONLY_PLACE_REGION ON -to slot_inst\n'
    )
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
    big_params = (
        f'set_global_assignment -name VERILOG_MACRO "BIG_NUM_M20K_BANKS={args.big_m20ks}"\n'
        f'set_global_assignment -name VERILOG_MACRO "BIG_NUM_DSPS={args.big_dsps}"\n'
        f'set_global_assignment -name VERILOG_MACRO "BIG_NUM_STAGES={args.big_stages}"\n'
    )
    (project / "persona_big.qsf").write_text(
        common + 'set_global_assignment -name REVISION_TYPE PR_IMPL\n' +
        'set_instance_assignment -name QDB_FILE_PARTITION root_partition.qdb -to |\n' +
        partition + big_params +
        'set_instance_assignment -name ENTITY_REBINDING hdmi_pr_persona_big -to slot_inst\n' +
        sdc_lines
    )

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
        compile_log = project / f"stage-a2-{rev}-compile.log"
        run([str(tools["quartus_sh"]), "--flow", "compile", PROJECT, "-c", rev], project, compile_log)
        fit_rpt = project / f"output_files/{rev}.fit.rpt"
        fit_txt = fit_rpt.read_text(errors="replace")
        fit = parse_fit_summary(fit_rpt)
        sta = parse_sta_summary(project / f"output_files/{rev}.sta.rpt")
        slacks = [float(r["slack"]) for r in sta if re.fullmatch(r"-?[0-9.]+", r["slack"])]
        neg_sta = [r for r in sta if r["slack"].startswith("-")]
        logiclock = parse_report_table(fit_txt, "Logic Lock Region Constraints")
        place_logiclock = parse_logiclock_place_info(project / f"output_files/{rev}.fit.place.rpt")
        reuse = parse_report_table(fit_txt, "Partial Reconfiguration and Periphery Reuse Statistics")
        root_reused = None
        if rev != "pr_base":
            root_reused = 'Loading "final" snapshot for partition "root_partition"' in compile_log.read_text(errors="replace")
            if not root_reused:
                raise RuntimeError(f"{rev}: root_partition final snapshot was not reused")

        out_dir = project / "output_files"
        pfg_info = {}
        if rev == "pr_base":
            sof = out_dir / "pr_base.sof"
            if not sof.is_file():
                raise RuntimeError(f"missing {sof}")
            pfg_info["sof"] = inspect_pfg(tools, sof, project, output / f"pfg-{rev}-sof", check_integrity=False)
            base_pof = pfg_info["sof"]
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
                raise RuntimeError(f"{rev}: POF0 identity mismatch vs pr_base: {info} != {base_pof}")
            pfg_info["slot0_rbf"] = info
            slot_pmsf = out_dir / f"{rev}.slot0.pmsf"
            if slot_pmsf.is_file():
                pfg_info["slot0_pmsf_bytes"] = slot_pmsf.stat().st_size

        pr_rbf = sorted(set(out_dir.glob(f"{rev}*.pr_partition.rbf")) | set(out_dir.glob(f"{rev}*.rbf")))
        results["revisions"][rev] = {
            "summary": fit["summary"],
            "entities": fit["entities"],
            "logic_lock_constraints": logiclock,
            "logic_lock_place": place_logiclock,
            "partition_reuse": reuse,
            "root_partition_reused": root_reused,
            "sta_worst_slack": min(slacks, default=None),
            "sta_negative_rows": neg_sta,
            "sta_rows": len(sta),
            "pfg": pfg_info,
            "rbfs": {p.name: p.stat().st_size for p in pr_rbf},
        }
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


def main() -> int:
    p = argparse.ArgumentParser(description=__doc__)
    sub = p.add_subparsers(dest="cmd", required=True)
    for name in ("stage-a1", "stage-a2"):
        sp = sub.add_parser(name)
        sp.add_argument("--output", required=True, type=Path)
        sp.add_argument("--vendor-archive", type=Path)
        sp.add_argument("--quartus-root", type=Path)
        if name == "stage-a2":
            sp.add_argument("--placement", required=True)
            sp.add_argument("--routing", required=True)
            sp.add_argument("--big-m20ks", type=int, default=200)
            sp.add_argument("--big-dsps", type=int, default=24)
            sp.add_argument("--big-stages", type=int, default=180)
    args = p.parse_args()
    if args.cmd == "stage-a1":
        cmd_stage_a1(args)
    else:
        cmd_stage_a2(args)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
