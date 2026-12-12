#!/usr/bin/env python3
"""Measure the DE25 AT motherboard with a live CPU boundary in its real board shell.

This is a standalone resource experiment. It has no product recipe and never
exports an RBF. Run fit under scripts/quartus_jobs.py run --edition pro.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
MODULE = HERE.parents[2]
sys.path.insert(0, str(MODULE))
from boards.de25nano.pcp5 import lean
from boards.de25nano.pc386 import build as pc  # noqa: E402
from scripts.quartus_tools import held_quartus_lease  # noqa: E402

MODEL = "486dx"  # Its actual board clock and frontend parameters.
CLASS = "de25-at-shell-live-cpu-boundary-area-diagnostic"
BOOT_CLASS = "de25-lean-at-executable-pcp5-boot-area-diagnostic"
ENGINE = ("pcp5_uv.sv", "pcp5_fp.sv", "pcp5_exec.sv", "pcp5_ram.sv", "pcp5_cached_exec.sv")
FP = tuple("fes_x87_" + part + ".sv" for part in ("pkg", "fast", "slow", "core", "round"))
FP_TRANS = tuple("fes_x87_" + part + ".sv" for part in ("trans_pkg", "trans_rom", "trans"))


def native_fp_sources(engine, read):
    names = FP
    if b"import fes_x87_trans_pkg::" in engine["pcp5_fp.sv"]:
        names += FP_TRANS
    files = {name: read(pc.MISTEROSS + "cores/fes-common/rtl/i386/" + name) for name in names}
    derived = {}
    rom = "fes_x87_trans_rom.sv"
    if rom in files:
        # Native Quartus sources bypass the Cyclone V to Agilex RAM rewrite
        # that the motherboard's Yosys netlist already receives.
        source = files[rom]
        staged, count = pc.fit.retarget_ram_attribute(source.decode())
        files[rom] = staged.encode()
        derived[rom] = {"source_sha256": sha(source), "derived_sha256": sha(files[rom]),
                        "m10k_to_m20k": count}
    return files, derived


def sha(data):
    return hashlib.sha256(data).hexdigest()


def fixture(arm, core):
    boundary = (HERE / "shell_boundary.svh").read_text()
    if arm in ("shell", "lean"):
        return boundary.encode(), {}
    requests = "ddr_address, ddr_burstcount, ddr_read, ddr_write, ddr_writedata, ddr_byteenable,"
    if boundary.count(requests) != 1 or boundary.count("^ shell_responses;") != 1:
        raise ValueError("the registered experimental boundary changed")
    boundary = boundary.replace(requests, "").replace("^ shell_responses;",
                                "^ shell_responses ^ {410'd0, observed};")
    extra = (HERE / "exec_boundary.svh").read_text().replace("PCP5_PAIR", "1'b" + str(int(arm == "paired")))
    boundary = boundary.replace("wire [511:0] shell_responses", extra + "\nwire [511:0] shell_responses")
    # Yosys flattens the motherboard. Quartus compiles the engine in its
    # native SystemVerilog frontend, preserving the same live ports.
    name = b"module pcp5_cached_exec ("
    header, sep, _ = core["pcp5_cached_exec.sv"].partition(b"\n);")
    if not sep or header.count(name) != 1:
        raise ValueError("the pcp5_cached_exec port declaration changed")
    header = header.replace(name, b"(* blackbox *) " + name)
    return boundary.encode(), {"pcp5_cached_exec_decl.sv": header + sep + b"\nendmodule\n"}


def fit_netlist(sources, files, model, cpu, *, elaborate, boundary, declarations=None, lean_shell=False):
    if model != MODEL or cpu is None:
        raise ValueError("the resource control needs the DE25 486DX board")
    # Preserve every device and its rational clock, but omit the DX's 32 KiB
    # physical RAM cache: it belongs in the replacement CPU's memory budget.
    derive = pc.board.module(sources, pc.DERIVE, "pcp5_control_derive")
    path = pc.MISTEROSS + "cores/fes-pc386/rtl/pc386_system.sv"
    drop_presenter = "pc386_presenter.sv" not in files
    system, _ = derive.retarget_system(sources[path], drop_presenter=drop_presenter)
    if system.count(derive.SYSTEM_CPU_BEFORE) != 1:
        raise ValueError("the AT motherboard's CPU boundary changed")
    system = system.replace(derive.SYSTEM_CPU_BEFORE, derive.SYSTEM_CPU_AFTER)
    files = {**files, "pc386_system.sv": system, **(declarations or {})}
    if lean_shell:
        files["pc386_rtc.sv"] = sources[pc.MISTEROSS + "cores/fes-pc386/rtl/pc386_rtc.sv"]
        files = lean.configure(files)
    del files[pc.DX_READ_CACHE]
    header, separator, _ = cpu.partition(b"\n);\n")
    if not separator or header.count(b"module fes_i486dx_cpu #(") != 1:
        raise ValueError("the CPU port declaration changed")
    probe = header + separator + boundary + b"\nendmodule\n"
    netlist, evidence = elaborate(sources, files, model, probe)
    if b"shell_stimulus" not in netlist or b"cpu_x87_core_fast" in netlist:
        raise ValueError("expected the area fixture, without the old execution engine")
    return netlist, evidence


def resources(project):
    reports = project / "output_files"
    summary = (reports / "golden_top.fit.summary").read_text()
    detail = (reports / "golden_top.fit.rpt").read_text()
    if "Fitter Status : Successful" not in summary or "Device : A5EB013BB23BE4SCS" not in summary:
        raise ValueError("incomplete fit or wrong target")
    # The fitter's capacity estimate includes recoverable and unavailable
    # ALMs. Preserve its decimal figure, rather than rounding the summary.
    match = re.search(r"; ALMs needed \[=A-B\+C\]\s*; ([\d,.]+) / (46800) ", detail)
    if not match:
        raise ValueError("missing ALM capacity row in the placed design")
    counts = {"alms": {"used": float(match[1].replace(",", "")), "available": int(match[2])}}
    for name, label in (("m20ks", "Total RAM Blocks"), ("dsps", "Total DSP Blocks"),
                        ("memory_bits", "Total block memory bits")):
        match = re.search(r"^" + label + r" : ([\d,]+) / ([\d,]+) ", summary, re.M)
        if not match:
            raise ValueError("missing fitter resource " + label)
        counts[name] = dict(zip(("used", "available"), (int(n.replace(",", "")) for n in match.groups())))
    return counts


def check_matched_project(control_dir, directory, *, lean_shell=False, engine_iteration=False):
    control = json.loads((control_dir / "inputs.json").read_bytes())
    candidate = json.loads((directory / "inputs.json").read_bytes())
    for key in ("prepared_combined_qsf_sha256", "vendor_archive_sha256", "functional_snapshot_sha256"):
        if control[key] != candidate[key]:
            raise ValueError("candidate board inputs differ from control: " + key)
    # Qsys operates on absolute paths in each private output directory.
    for inputs, folder in ((control, control_dir), (candidate, directory)):
        project = folder / "project"
        script = (project / "integrate-mailbox.tcl").read_bytes()
        name = "rendered_integration_sha256"
        if sha(script) != inputs["scanout"][name] or str(project).encode() not in script:
            raise ValueError("Qsys integration script differs from its preparation record")
        inputs["scanout"][name] = sha(script.replace(str(project).encode(), b"{project}"))
    if control["scanout"] != candidate["scanout"]:
        raise ValueError("candidate board integration differs from control")
    left = control[pc.board.RECORD]["staged_source_sha256"].copy()
    right = candidate[pc.board.RECORD]["staged_source_sha256"].copy()
    netlist = "fes_mailbox/pc386_system.v"
    if engine_iteration:
        changes = [path for path in left if path.startswith("fes_mailbox/") and Path(path).name in ENGINE
                   and left[path] != right.get(path)]
        for path in changes:
            del left[path], right[path]
        # A fresh checkout can change Yosys's single top-level source-location attribute.
        for observed, folder in ((left, control_dir), (right, directory)):
            source = (folder / "project" / netlist).read_bytes()
            if sha(source) != observed[netlist]:
                raise ValueError("engine iteration netlist differs from its staging record")
            norm, count = re.subn(rb'(?m)^(\(\* src = ")[^"\n]+(/sources/misteross/build/de25-pc386/elaboration/pc386_system\.sv:)',
                                  rb'\g<1>{checkout}\2', source)
            if count != 1:
                raise ValueError("unexpected Yosys source-location attribute")
            observed[netlist] = sha(norm)
        if not changes or left != right:
            raise ValueError("engine iteration changed hardware outside its native execution sources")
        return {"changed_engine_sources": sorted(changes), "identical_staged_files": len(left) - 1,
                "normalized_netlist_sha256": left[netlist]}
    if lean_shell:
        base, trimmed = left.pop(netlist), right.pop(netlist)
        if left != right or base == trimmed:
            raise ValueError("lean comparison must change only the AT motherboard netlist")
        return {"identical_staged_files": len(left), "control_netlist_sha256": base,
                "lean_netlist_sha256": trimmed}
    for observed, folder, tie in ((left, control_dir, b"0"), (right, directory, b"1")):
        source = (folder / "project" / netlist).read_bytes()
        selected = b".pair_enable(1'h" + tie + b")"
        if sha(source) != observed[netlist] or source.count(selected) != 1:
            raise ValueError("staged engine lacks its unique expected pair tie")
        observed[netlist] = sha(source.replace(selected, b".pair_enable(COMPARISON)"))
    if left != right:
        raise ValueError("staged hardware/constraints differ beyond the requested tie")
    return {"identical_staged_files": len(left) - 1, "normalized_netlist_sha256": left[netlist]}


def routed_clock_periods(report, machine_hz):
    """Verify the three PLL outputs from the TimeQuest Clocks table."""
    expected_hz = {
        "fes_machine_pll|machine_pll_outclk0": machine_hz,
        "fes_machine_pll|machine_pll_outclk1": 12287582,
        "fes_video_inst|video_clock|iopll_0_outclk0": 74250000,
    }
    periods = {}
    for name, hz in expected_hz.items():
        row = re.search(r"^; " + re.escape(name) + r"\s*; Generated\s*; ([\d.]+)\s*;", report, re.M)
        if not row:
            raise ValueError("missing routed PLL clock: " + name)
        period = float(row[1])
        # TimeQuest displays periods in picosecond increments.
        if abs(period - 1e9 / hz) > 0.002:
            raise ValueError(f"routed PLL clock {name} has unexpected period {period} ns")
        periods[name] = period
    return periods


def timing(project, machine_hz=None):
    directory = project / "output_files"
    summary = (directory / "golden_top.sta.summary").read_text()
    clock = "fes_machine_pll|machine_pll_outclk0"
    rows = re.findall(r"Type\s+: (\w+) '([^']+)'\nSlack : (-?[\d.]+)", summary)
    machine = {kind.lower(): min(float(value) for ty, clk, value in rows if ty == kind and clk == clock)
               for kind in ("Setup", "Hold")}
    fmax_report = (directory / "golden_top.sta.rpt").read_text(errors="replace")
    line = re.search(r"; ([\d.]+) MHz\s*; ([\d.]+) MHz\s*; " + re.escape(clock) + r"\s*;", fmax_report)
    if not line:
        raise ValueError("missing TimeQuest machine-clock Fmax row")
    clock_evidence = {} if machine_hz is None else {"routed_period_ns": routed_clock_periods(fmax_report, machine_hz)}
    return {**clock_evidence, "machine_slack_ns": machine, "restricted_fmax_reported_mhz": float(line[2]),
            "all_summary_rows_nonnegative": all(float(x) >= 0 for x in re.findall(r"^Slack : (-?[\d.]+)", summary, re.M)),
            "sta_summary_sha256": sha(summary.encode())}


def fit_prepared(output, quartus_root, *, observe_clock_parent=False):
    """Run the already staged (possibly transferred) project under the Pro lease."""
    receipt = output / "shell-fit.json"
    record = json.loads(receipt.read_text())
    directory = output / "combined/hps"
    project = directory / "project"
    committed = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=MODULE, text=True).strip()
    if record["classification"] not in (CLASS, BOOT_CLASS) or record["motherboard_revision"] != committed:
        raise ValueError("prepared shell belongs to a different control")
    selected = {**record["engine_sources_sha256"], "pc386_system.v": record["machine_netlist_sha256"]}
    if display_reply_sha := record.get("display_reply_sha256"):
        selected["fes_display_cdc.v"] = display_reply_sha
    staged = json.loads((directory / "inputs.json").read_bytes())[pc.board.RECORD]["staged_source_sha256"]
    for name, expected in staged.items():
        if sha((project / name).read_bytes()) != expected:
            raise ValueError("staged board file differs from its preparation record: " + name)
    for name, expected in selected.items():
        if sha((project / "fes_mailbox" / name).read_bytes()) != expected:
            raise ValueError("staged RTL differs from its receipt: " + name)
    snap = output / "functional-source" / pc.BOARD
    scanout = pc.board.selected_scanout((snap / "scanout/build.py").read_bytes())
    combined = scanout.load(snap / "combined/build.py", "pcp5_selected_combined")
    inner = output / "combined/functional-source" / pc.BOARD
    hps = combined.load(inner / "hps/build.py", "pcp5_selected_hps")
    display = combined.load(inner / "display/build.py", "pcp5_selected_display")
    from boards.de25nano.pcp5 import clocks
    profile = record.get("clock_profile", "performance")
    define = clocks.rtl_define(profile)
    high_clock_macros = re.findall(r'(?m)^\s*set_global_assignment\s+-name\s+VERILOG_MACRO\s+('
                                   + clocks.HIGH_CLOCK_DEFINE + r'(?:=\S+)?)[ \t]*$',
                                   (project / "golden_top.qsf").read_text())
    if record.get("verilog_define") != define or high_clock_macros != ([define + "=1"] if define else []):
        raise ValueError("prepared P5 RTL define differs from its clock profile")
    if observe_clock_parent and profile != "target100":
        raise ValueError("clock-parent observation requires the target100 profile")
    with clocks.select(pc, profile) as clock:
        if record["machine_clock_hz"] != clock["hz"]:
            raise ValueError("prepared clock differs from selected PLL")
        if define and record.get("parent_sha256") != clock["parent_sha256"]:
            raise ValueError("prepared reset parent pin differs from the selected profile; restage the project")
        if not observe_clock_parent and clock["parent_sha256"] is None:
            raise ValueError("target100 needs a reviewed parent pin; use --observe-clock-parent first")
        tool, version = hps.BOARD_BUILD.locate_quartus(quartus_root)
        if observe_clock_parent:
            # Generate normally but stop before sharing any reset pipelines
            # or compiling. This path can only report a proposed new pin.
            combined.generate(output / "combined", hps, display, tool, version)
            parent = clocks.review_generated_parent(project, scanout.shared_reset_helper(directory))
            observed = {"motherboard_revision": committed, "machine_clock_hz": clock["hz"],
                        "profile": profile, "quartus": version, "fit_and_timing": "not-run", **parent}
            observation = output / "clock-parent-observation.json"
            observation.write_text(json.dumps(observed, indent=2) + "\n")
            print(observation.read_text(), flush=True)
            return
        pc.board.generate(pc, output, scanout, combined, hps, display, tool, version)
        hps.compile_project(directory, tool)
        pc.board.verify(pc, output, scanout, hps, display)
    if mailbox_source := record.get("video_mailboxes_sha256"):
        from boards.de25nano.pcp5 import video_mailboxes
        if profile != "target100" or mailbox_source != sha(Path(video_mailboxes.__file__).read_bytes()):
            raise ValueError("prepared video mailbox derivation differs from the selected build")
        ram_report = (project / "output_files/golden_top.fit.rpt").read_text(errors="replace")
        record["video_mailboxes_fitted"] = video_mailboxes.fit_evidence(ram_report, bool(display_reply_sha))
    record.update(fitted_qsf_sha256=sha((project / "golden_top.qsf").read_bytes()),
                  quartus=version, resources=resources(project), timing=timing(project, record["machine_clock_hz"]),
                  fit_summary_sha256=sha((project / "output_files/golden_top.fit.summary").read_bytes()))
    receipt.write_text(json.dumps(record, indent=2) + "\n")
    print(receipt.read_text(), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--vendor-archive", type=Path)
    parser.add_argument("--cache-root", type=Path)
    parser.add_argument("--output", type=Path, required=True, help="new directory for this fit, on build storage")
    parser.add_argument("--quartus-root", default=os.environ.get("QUARTUS_ROOTDIR", ""))
    parser.add_argument("--seed", type=int, default=2)
    parser.add_argument("--arm", choices=("shell", "lean", "scalar", "paired"), default="shell")
    parser.add_argument("--engine-dir", type=Path, default=MODULE / "cores/fes-pcp5/rtl",
                        help="engine sources, the same frozen bytes for scalar and paired")
    parser.add_argument("--scalar-control", type=Path, help="staged scalar output required for a paired comparison")
    parser.add_argument("--full-shell-control", type=Path, help="staged full shell used for the lean comparison")
    parser.add_argument("--previous-scalar-control", type=Path,
                        help="reuse a scalar control ID for a new engine iteration on the same board")
    parser.add_argument("--replay", type=Path, help="reuse a measured diagnostic ID and verify its machine netlist")
    stage = parser.add_mutually_exclusive_group()
    stage.add_argument("--project-only", action="store_true", help="elaborate and stage without invoking Quartus")
    stage.add_argument("--run-prepared", action="store_true", help="fit a staged project without rerunning the frontend")
    stage.add_argument("--observe-clock-parent", action="store_true",
                       help="generate a staged target100 project and review its raw parent without fitting")
    args = parser.parse_args()
    if not args.project_only and not held_quartus_lease("pro"):
        parser.error("run the fit under scripts/quartus_jobs.py run --edition pro")
    if args.run_prepared or args.observe_clock_parent:
        fit_prepared(args.output.resolve(), args.quartus_root, observe_clock_parent=args.observe_clock_parent)
        return
    if args.cache_root is None or args.vendor_archive is None:
        parser.error("staging requires --vendor-archive and --cache-root")
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=MODULE, text=True).strip()
    control_dir = args.previous_scalar_control or args.scalar_control or args.full_shell_control
    if control_dir or args.replay:
        anchor = (control_dir / "shell-fit.json") if control_dir else args.replay
        revision = json.loads(anchor.read_bytes())["motherboard_revision"]
        if not re.fullmatch("[0-9a-f]{40}", revision):
            raise ValueError("control receipt lacks a full Git revision")
    core, fp_derivations = {}, {}
    if args.arm in ("scalar", "paired"):
        engine = {name: (args.engine_dir / name).read_bytes() for name in ENGINE}
        core, fp_derivations = native_fp_sources(
            engine, lambda path: subprocess.check_output(["git", "show", f"{revision}:{path}"], cwd=MODULE))
        core.update(engine)
    boundary, declarations = fixture(args.arm, core)
    record = {"classification": CLASS, "motherboard_revision": revision, "seed": args.seed,
              "arm": args.arm, "engine_sources_sha256": {name: sha(data) for name, data in core.items()},
              "fixture_sha256": sha(boundary), "driver_sha256": sha(Path(__file__).read_bytes()),
              "machine_clock_hz": pc.model_clock(MODEL)["hz"], "hardware_acceptance": False}
    if fp_derivations:
        record["derived_engine_sources"] = fp_derivations
    # Give the generated endpoint its own non-product identity, even if a
    # diagnostic SOF is retained by Quartus. Never reuse a pc386 BUILD_ID.
    build_id = sha(json.dumps(record, sort_keys=True).encode())[:32]
    if args.arm == "lean":
        if args.full_shell_control is None:
            parser.error("--arm lean requires --full-shell-control")
        control = json.loads((args.full_shell_control / "shell-fit.json").read_bytes())
        match = ("classification", "motherboard_revision", "seed", "machine_clock_hz", "fixture_sha256",
                 "engine_sources_sha256")
        if control["arm"] != "shell" or any(control[k] != record[k] for k in match):
            raise ValueError("full shell control uses different sources, fixture, clock or seed")
        record["lean_derivation_sha256"] = sha(Path(lean.__file__).read_bytes())
        build_id = control["build_id"]
    if args.arm == "paired":
        if args.scalar_control is None:
            parser.error("--arm paired requires --scalar-control to keep the synthesized endpoint ID identical")
        control = json.loads((args.scalar_control / "shell-fit.json").read_bytes())
        match = ("classification", "motherboard_revision", "seed", "engine_sources_sha256", "machine_clock_hz")
        if control["arm"] != "scalar" or any(control[k] != record[k] for k in match):
            raise ValueError("scalar control uses different sources, clock or seed")
        build_id = control["build_id"]
    if args.previous_scalar_control:
        if args.arm != "scalar":
            parser.error("--previous-scalar-control is only for staging the scalar control of a revised engine")
        control = json.loads((args.previous_scalar_control / "shell-fit.json").read_bytes())
        match = ("classification", "motherboard_revision", "seed", "machine_clock_hz", "fixture_sha256", "arm")
        if any(control[k] != record[k] for k in match):
            raise ValueError("previous scalar control uses a different fixture, clock, or seed")
        build_id = control["build_id"]
    replay = None
    if args.replay:
        replay = json.loads(args.replay.read_bytes())
        keys = ("classification", "motherboard_revision", "seed", "arm", "engine_sources_sha256",
                "fixture_sha256", "machine_clock_hz")
        if any(replay[k] != record[k] for k in keys) or not re.fullmatch("[0-9a-f]{32}", replay["build_id"]):
            raise ValueError("replay receipt does not describe this diagnostic")
        if args.arm in ("paired", "lean") and replay["build_id"] != build_id:
            raise ValueError("replay receipt and physical control IDs differ")
        build_id = replay["build_id"]
    pc.authenticate_front_end(cache_root=args.cache_root)
    elaborate = pc.machine_netlist
    original_files = pc.component_files

    def component_files(sources, model):
        files, derivation = original_files(sources, model)
        if core:
            component = "fes_de25_pc386_standard_hw.tcl"
            for name, data in core.items():
                files[name] = data
                files[component] += f"\nadd_fileset_file {name} SYSTEM_VERILOG PATH {name}\n".encode()
        return files, derivation

    with patch.object(pc, "component_files", component_files), patch.object(
            pc, "machine_netlist", lambda *a: fit_netlist(*a, elaborate=elaborate, boundary=boundary,
                                                        declarations=declarations, lean_shell=args.arm == "lean")):
        output, *_ = pc.board.prepare(
            pc, args.vendor_archive, args.output, revision, MODEL, package_build_id=build_id, seed=args.seed)
    directory = output / "combined/hps"
    project = directory / "project"
    record.update(build_id=build_id, machine_netlist_sha256=sha((project / "fes_mailbox/pc386_system.v").read_bytes()))
    if args.previous_scalar_control:
        record["previous_scalar_comparison"] = check_matched_project(
            args.previous_scalar_control / "combined/hps", directory, engine_iteration=True)
    if replay and record["machine_netlist_sha256"] != replay["machine_netlist_sha256"]:
        raise ValueError("replay produced a different machine netlist")
    if args.arm == "paired":
        record["scalar_comparison"] = check_matched_project(args.scalar_control / "combined/hps", directory)
    if args.arm == "lean":
        record["full_shell_comparison"] = check_matched_project(args.full_shell_control / "combined/hps", directory,
                                                              lean_shell=True)
    receipt = output / "shell-fit.json"
    receipt.write_text(json.dumps(record, indent=2) + "\n")
    if args.project_only:
        print(receipt, flush=True)
        return
    fit_prepared(output, args.quartus_root)


if __name__ == "__main__":
    main()
