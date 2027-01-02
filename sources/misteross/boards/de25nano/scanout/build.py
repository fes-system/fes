#!/usr/bin/env python3
"""Build the disabled-by-default DE25 allocated-buffer scanout diagnostic."""
from __future__ import annotations
import argparse
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import types
import xml.etree.ElementTree as ET
import zipfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[4]
BOARD = "sources/misteross/boards/de25nano/"
MINIMAL_LOCAL = ("fes_de25_min_scanout.v", "fes_de25_min_scanout_hw.tcl", "integrate_min.tcl", "clocks_min.sdc")
LOCAL = ("build.py", "linux_dma.py", "shared_resets.py", *MINIMAL_LOCAL,
         "fes_de25_scanout_board.v", "fes_de25_scanout_guard.v", "fes_de25_scanout_guard_hw.tcl",
         "generated/fes_de25_scanout.vh", "generated/fes_de25_scanout.h")
DREAMCAST_MINIMAL_SDC = "clocks_min_dreamcast.sdc"
HDMI_CONFIG = "fes_de25_scanout_hdmi_config.v"
EDID_LOCAL = ("fes_de25_edid_reader.v", "clocks_edid.sdc")
TIMED_RESET_RELEASE = "timed-system-reset-release-v3"
MANAGED_FABRIC = "managed-scanout-initiators-v4"
SHARED_FIFO_RESETS = "shared-fifo-reset-release-v2"
RESET_SDC_SHA256 = "8834ac8de6421bc2c052c2ac8d7a71127477590111c6daab3bf9c8623501d769"
TIMED_RESET_INSTANCES = ("soc_inst|rst_controller", "soc_inst|subsys_periph|rst_controller",
                         "soc_inst|rst_controller_002")


def sha(data): return hashlib.sha256(data).hexdigest()


def identity():
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
    dirty = subprocess.check_output(["git", "status", "--porcelain", "--untracked-files=normal"], cwd=ROOT, text=True)
    return {"base_revision" if dirty else "fes_revision": revision,
            "source_classification": "working-copy-diagnostic" if dirty else "committed"}


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def capture(revision=None, *, minimal_scanout=True, dreamcast_minimal_sdc=False, edid=False, mode_1080p=False):
    if minimal_scanout is not True:
        raise ValueError("non-minimal scanout has been retired; minimal_scanout must be True")
    if type(mode_1080p) is not bool:
        raise ValueError("1080p mode selection must be boolean")
    def read(path):
        return (ROOT / path).read_bytes() if revision is None else subprocess.check_output(
            ["git", "show", revision + ":" + path], cwd=ROOT)
    path = BOARD + "combined/build.py"
    # Execute only the selected helper bytes to obtain its declared closure;
    # its imports have no project/tool actions. Later helpers run retained files.
    source = read(path)
    helper = types.ModuleType("scanout_selected_combined")
    helper.__file__ = str(ROOT / path)
    exec(compile(source, helper.__file__, "exec"), helper.__dict__)
    sources = helper.capture(revision)
    if sources[path] != source:
        raise ValueError("combined producer changed during capture")
    names = LOCAL + ((DREAMCAST_MINIMAL_SDC,) if dreamcast_minimal_sdc else ()) + (EDID_LOCAL if edid else ())
    sources.update({BOARD + "scanout/" + name: read(BOARD + "scanout/" + name) for name in names})
    return sources


def replace_once(source, before, after):
    if source.count(before) != 1:
        raise ValueError("scanout preparation target changed: " + before[:100])
    return source.replace(before, after)


def timed_reset_release(inputs):
    scanout = inputs["scanout"]
    canonical = scanout["build_identity_scheme"] == "canonical-functional-record-v2"
    # A diagnostic build's identity is a source profile. It carries the same
    # reset timing and must meet the same profile; no package accepts it.
    mode = (scanout["build_identity_scheme"] in ("canonical-standard-computer-v2",
                                                 "standard-board-integration-source-profile") and
            inputs.get("standard_zx81", {}).get("expansion_socket") is False)
    standard = (mode and
                inputs.get("standard_zx81", {}).get("scope") == "standard-core-board-integration" and
                inputs["standard_zx81"].get("runtime_admission") == "not-qualified")
    dreamcast_capture = (scanout.get("minimal_scanout") is True
                         and inputs.get("dreamcast", {}).get("dreamcast_cpu_capture") == "fixed-slot-cpu-hdmi-v1")
    policy = scanout.get("reset_timing")
    if canonical or standard:
        if (policy != TIMED_RESET_RELEASE or scanout["hps_initialization"] != "HPS FIRST" or
                inputs.get("f2sdram_master_profile") not in
                    (("scanout-only",) if canonical and not dreamcast_capture else ("scanout-only", "scanout+window")) or
                scanout.get("managed_fabric") != MANAGED_FABRIC):
            raise ValueError("managed display requires the selected same-clock reset timing profile")
    elif policy is not None or scanout.get("managed_fabric") is not None:
        raise ValueError("same-clock reset timing requires the canonical MENU profile")
    return canonical or standard


def needs_shared_fifo_resets(inputs):
    return "gdrom_integration_sha256" in inputs.get("dreamcast", {})


def timed_vendor_reset_sdc(original):
    if sha(original) != RESET_SDC_SHA256:
        raise ValueError("generated reset SDC differs from reviewed Quartus 26.3 source")
    source = original.decode()
    guard = "[lsearch -exact {" + " ".join(TIMED_RESET_INSTANCES) + "} [get_current_instance]] < 0"
    for pin in ("aclr", "clrn"):
        source = replace_once(source, "if {$" + pin + "_counter > 0} {",
                              "if {$" + pin + "_counter > 0 && " + guard + "} {")
    return source.encode()


def reset_sdc_files(project, *, no_debug=False, extra_reset_sdcs=()):
    files = sorted(project.rglob("altera_reset_controller.sdc"))
    names = {path.relative_to(project).as_posix() for path in files}
    if len(set(extra_reset_sdcs)) != len(extra_reset_sdcs) or not set(extra_reset_sdcs) <= names:
        raise ValueError("explicit additional reset SDC files differ from the generated project")
    if no_debug:
        owners = sorted(path.relative_to(project).parts[0] for path in files)
        if owners != ["hps_subsys", "peripheral_subsys", "qsys_top"]:
            raise ValueError("generated native reset SDC owners differ from the three reviewed subsystems")
    expected_count = 3 if no_debug else 6
    if len(files) != expected_count + len(extra_reset_sdcs) or any(path.is_symlink() for path in files):
        count = "three" if no_debug else "six"
        raise ValueError(f"generated reset SDC inventory differs from the reviewed {count} files")
    for path in files:
        if any(parent.is_symlink() for parent in path.parents if parent.is_relative_to(project)):
            raise ValueError("generated reset SDC must remain inside the private project")
    return files


def repair_generated_reset_timing(directory, *, extra_reset_sdcs=()):
    inputs = json.loads((directory / "inputs.json").read_text())
    if not timed_reset_release(inputs):
        raise ValueError("same-clock reset repair requires canonical MENU")
    write_vendor_reset_timing(directory, extra_reset_sdcs=extra_reset_sdcs)
    return verify_generated_reset_timing(directory, extra_reset_sdcs=extra_reset_sdcs)


def write_vendor_reset_timing(directory, *, no_debug=False, extra_reset_sdcs=()):
    project = directory / "project"
    originals = directory / "reset-timing-originals"
    originals.mkdir(exist_ok=False)
    files = {}
    for path in reset_sdc_files(project, no_debug=no_debug, extra_reset_sdcs=extra_reset_sdcs):
        relative = path.relative_to(project).as_posix()
        original = path.read_bytes()
        changed = timed_vendor_reset_sdc(original)
        retained = originals / relative
        retained.parent.mkdir(parents=True, exist_ok=True)
        retained.write_bytes(original)
        path.write_bytes(changed)
        files[relative] = {"before_sha256": sha(original), "after_sha256": sha(changed)}
    record = {"policy": TIMED_RESET_RELEASE, "clock": "pll_inst|iopll_0_outclk0",
              "timed_instances": list(TIMED_RESET_INSTANCES), "files": files}
    (directory / "reset-timing.json").write_text(json.dumps(record, indent=2, sort_keys=True) + "\n")


def verify_generated_reset_timing(directory, *, extra_reset_sdcs=()):
    inputs = json.loads((directory / "inputs.json").read_text())
    if not timed_reset_release(inputs):
        raise ValueError("same-clock reset verification requires canonical MENU")
    if inputs.get("scanout", {}).get("minimal_scanout") is not True:
        raise ValueError("non-minimal scanout has been retired; minimal_scanout must be True")
    project = directory / "project"
    sdc_name = "scanout/" + (DREAMCAST_MINIMAL_SDC if inputs["scanout"].get("dreamcast_minimal_sdc") is True else "clocks_min.sdc")
    raw = directory.parents[1] / "functional-source" / BOARD / sdc_name
    expected_sdc = raw.read_bytes()
    if ((project / "fes_mailbox/clocks.sdc").read_bytes() != expected_sdc or
            inputs["scanout"]["source_sha256"]["clocks.sdc"] != sha(expected_sdc)):
        raise ValueError("canonical MENU same-clock reset SDC differs from captured source")
    _verify_minimal_clocks_sdc(project)
    return verify_vendor_reset_timing(directory, extra_reset_sdcs=extra_reset_sdcs)


def verify_vendor_reset_timing(directory, *, no_debug=False, extra_reset_sdcs=()):
    record = json.loads((directory / "reset-timing.json").read_text())
    project = directory / "project"
    names = {p.relative_to(project).as_posix() for p in
             reset_sdc_files(project, no_debug=no_debug, extra_reset_sdcs=extra_reset_sdcs)}
    if (set(record) != {"policy", "clock", "timed_instances", "files"} or
            record["policy"] != TIMED_RESET_RELEASE or record["clock"] != "pll_inst|iopll_0_outclk0" or
            record["timed_instances"] != list(TIMED_RESET_INSTANCES) or set(record["files"]) != names):
        raise ValueError("same-clock reset timing receipt differs from the selected profile")
    for name in names:
        original = (directory / "reset-timing-originals" / name).read_bytes()
        changed = timed_vendor_reset_sdc(original)
        if (record["files"][name] != {"before_sha256": sha(original), "after_sha256": sha(changed)} or
                (project / name).read_bytes() != changed):
            raise ValueError("generated same-clock reset constraints changed: " + name)
    return record


def build_identity(sources, hps_first, linux_dma, *, mode_1080p=False):
    # Functional source and selected hardware profile, independent of a docs
    # commit or checkout path. Payload bytes retain their separate RBF digest.
    payload = {"sources": {n: sha(d) for n, d in sources.items()},
        "hps_first": hps_first, "linux_dma": linux_dma}
    if mode_1080p:
        payload["mode_1080p"] = True
    value = sha(json.dumps(payload, sort_keys=True, separators=(",", ":")).encode())[:32]
    if value == "0" * 32:
        raise ValueError("zero scanout build identity")
    return value


def enable_edid_top(top):
    """Build the EDID reader into the board block and join it to the scanout guard."""
    top = replace_once(top, "fes_de25_scanout_board fes_video_inst (\n",
                       "fes_de25_scanout_board #(.EDID(1'b1)) fes_video_inst (\n  .edid_serial(scanout_edid_serial),\n")
    return replace_once(top, "qsys_top soc_inst (\n",
                        "wire scanout_edid_serial;\nqsys_top soc_inst (\n.fes_scanout_edid_serial (scanout_edid_serial),\n")


def enable_1080p_top(top):
    """Connect the 2-bit scanout video mode conduit to the 1080p/720p DDR clock board block."""
    if "fes_de25_scanout_board #(.EDID(1'b1)) fes_video_inst (\n" in top:
        top = replace_once(top, "fes_de25_scanout_board #(.EDID(1'b1)) fes_video_inst (\n",
                           "fes_de25_scanout_board #(.EDID(1'b1), .MODE_1080P(1'b1)) fes_video_inst (\n  .video_mode(scanout_video_mode),\n")
    else:
        top = replace_once(top, "fes_de25_scanout_board fes_video_inst (\n",
                           "fes_de25_scanout_board #(.MODE_1080P(1'b1)) fes_video_inst (\n  .video_mode(scanout_video_mode),\n")
    return replace_once(top, "qsys_top soc_inst (\n",
                        "wire [1:0] scanout_video_mode;\nqsys_top soc_inst (\n.fes_scanout_video_mode_mode (scanout_video_mode),\n")


def prepare(archive, output=None, revision=None, *, hps_first=False, linux_dma=False,
            package_build_id=None, window=False, minimal_scanout=True, dreamcast_minimal_sdc=False, edid=False,
            coherent_arena=False, mode_1080p=False):
    if type(hps_first) is not bool:
        raise ValueError("HPS-first selection must be boolean")
    if type(dreamcast_minimal_sdc) is not bool:
        raise ValueError("Dreamcast minimal clock selection must be boolean")
    if type(edid) is not bool:
        raise ValueError("EDID selection must be boolean")
    if type(mode_1080p) is not bool:
        raise ValueError("1080p mode selection must be boolean")
    if minimal_scanout is not True:
        raise ValueError("non-minimal scanout has been retired; minimal_scanout must be True")
    if type(window) is not bool or (window and not linux_dma):
        raise ValueError("a window in HPS DDR needs the Linux DMA profile")
    if type(linux_dma) is not bool or (linux_dma and not hps_first):
        raise ValueError("Linux DMA requires explicit HPS-first selection")
    if package_build_id is not None and (not revision or not linux_dma or
            not isinstance(package_build_id, str) or
            not re.fullmatch(r"[0-9a-f]{32}", package_build_id) or package_build_id == "0" * 32):
        raise ValueError("package build identity requires committed Linux-DMA source and nonzero 128-bit ID")
    boot_order = "HPS FIRST" if hps_first else "AFTER INIT_DONE"
    pixel_hz = 148500000 if mode_1080p else 74250000
    alloc_bytes = 16777216 if mode_1080p else 8388608
    # Named only when selected: standard cores substitute a capture without them.
    options = {name: True for name, chosen in (("dreamcast_minimal_sdc", dreamcast_minimal_sdc), ("edid", edid), ("mode_1080p", mode_1080p)) if chosen}
    sources = capture(revision, minimal_scanout=True, **options)
    build_id = package_build_id or build_identity(sources, hps_first, linux_dma, mode_1080p=mode_1080p)
    selected = {"fes_revision": revision, "source_classification": "committed"} if revision else identity()
    if revision is None:
        selected = {"base_revision": selected.get("fes_revision", selected.get("base_revision")),
                    "source_classification": "working-copy-diagnostic"}
    if output is None:
        base = ROOT / "sources/misteross/build/diagnostic/de25nano-scanout"
        base.mkdir(parents=True, exist_ok=True)
        output = Path(tempfile.mkdtemp(prefix="run-", dir=base))
    else:
        output = Path(output).resolve(); output.mkdir(parents=True, exist_ok=False)
    snapshot = output / "functional-source"
    for name, data in sources.items():
        target = snapshot / name; target.parent.mkdir(parents=True, exist_ok=True); target.write_bytes(data)
    combined = load(snapshot / BOARD / "combined/build.py", "scanout_retained_combined")
    combined.identity = lambda: selected.copy()
    upstream, hps, display = combined.prepare(archive, "idle", output / "combined")
    directory = upstream / "hps"; project = directory / "project"
    original_inputs = (directory / "inputs.json").read_bytes()
    (output / "upstream-preparation-inputs.json").write_bytes(original_inputs)
    local = project / "fes_mailbox"
    staged_names = {name: ("scanout_build.py" if name == "build.py" else
                           "scanout_integrate.tcl" if name == "integrate_min.tcl" else
                           "clocks.sdc" if name == "clocks_min.sdc" else name)
                    for name in LOCAL + (EDID_LOCAL if edid else ())}
    for name in staged_names:
        target = local / staged_names[name]; target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(sources[BOARD + "scanout/" + name])
    if dreamcast_minimal_sdc:
        (local / "clocks.sdc").write_bytes(sources[BOARD + "scanout/" + DREAMCAST_MINIMAL_SDC])
    for name in ("video.v", "fes_splash_core.v"):
        (project / "fes_combined" / name).unlink()
    qsf = (project / "golden_top.qsf").read_text()
    (project / "fes_combined" / HDMI_CONFIG).rename(local / HDMI_CONFIG)
    qsf = replace_once(qsf, "set_global_assignment -name VERILOG_FILE fes_combined/" + HDMI_CONFIG + "\n",
                       "set_global_assignment -name VERILOG_FILE fes_mailbox/" + HDMI_CONFIG + "\n")
    for name in ("video.v", "fes_splash_core.v"):
        qsf = replace_once(qsf, "set_global_assignment -name VERILOG_FILE fes_combined/" + name + "\n", "")
    qsf = replace_once(qsf, "set_global_assignment -name SDC_FILE fes_combined/clocks.sdc\n",
                       "set_global_assignment -name SDC_FILE fes_mailbox/clocks.sdc\n")
    (project / "fes_combined/clocks.sdc").unlink()
    qsf += "set_global_assignment -name VERILOG_FILE fes_mailbox/fes_de25_scanout_board.v\n"
    if re.search(r"(?m)^\s*set_global_assignment\s+-name\s+HPS_INITIALIZATION\b", qsf):
        raise ValueError("upstream already selects HPS initialization; review before overriding")
    qsf += f'set_global_assignment -name HPS_INITIALIZATION "{boot_order}"\n'
    if package_build_id is not None:
        if re.search(r"(?m)^\s*set_global_assignment\s+-name\s+SEED\b", qsf):
            raise ValueError("upstream already selects a seed; review before package compilation")
        qsf += "set_global_assignment -name SEED 1\n"
    if edid:
        qsf += ("set_global_assignment -name VERILOG_FILE fes_mailbox/fes_de25_edid_reader.v\n"
                "set_global_assignment -name SDC_FILE fes_mailbox/clocks_edid.sdc\n")
    if mode_1080p:
        qsf += 'set_global_assignment -name VERILOG_MACRO "FES_DE25_MODE_1080P=1"\n'
        ip_tcl = project / "fes_combined/ip_files.tcl"
        ip_tcl.write_text(replace_once(ip_tcl.read_text(),
            "sys_pll              { board_pll sys_pll 74.25 }",
            f"sys_pll              {{ board_pll_1080p sys_pll {float(display.PLL_1080P_PHASE_PS):.1f} }}"))
    (project / "golden_top.qsf").write_text(qsf)
    top = (project / "golden_top.v").read_text()
    top = replace_once(top, "fes_de25_combined_video #(.MENU_PATTERN(1'b0)) fes_video_inst (",
        "fes_de25_scanout_board fes_video_inst (\n"
        "  .system_clk(system_clk_100_internal), .top_reset_n(top_reset_n),\n"
        "  .pixel_clk(scanout_pixel_clk), .scanout_reset_n(scanout_reset_n), .clock_fault(scanout_clock_fault), .display_ready(scanout_display_ready), .stream_ready(scanout_stream_ready),\n"
        "  .video_rgb(scanout_rgb), .video_de(scanout_de), .video_hs(scanout_hs), .video_vs(scanout_vs),")
    top = replace_once(top, "qsys_top soc_inst (", "wire scanout_pixel_clk, scanout_reset_n, scanout_clock_fault, scanout_display_ready, scanout_stream_ready;\n"
        "wire [23:0] scanout_rgb;\nwire scanout_de, scanout_hs, scanout_vs;\nqsys_top soc_inst (\n"
        ".fes_scanout_pixel_clk_clk (scanout_pixel_clk),\n"
        ".fes_scanout_reset_reset_n (scanout_reset_n),\n"
        ".fes_scanout_clock_fault_export (scanout_clock_fault),\n"
        ".fes_scanout_ready_export (scanout_display_ready),\n"
        ".fes_scanout_ready_stream_ready (scanout_stream_ready),\n"
        ".fes_scanout_video_rgb (scanout_rgb), .fes_scanout_video_de (scanout_de),\n"
        ".fes_scanout_video_hs (scanout_hs), .fes_scanout_video_vs (scanout_vs),")
    if edid:
        top = enable_edid_top(top)
    if mode_1080p:
        top = enable_1080p_top(top)
    (project / "golden_top.v").write_text(top)
    definition = sources[BOARD + "scanout/generated/fes_de25_scanout.vh"].decode()
    offset = re.search(r"^`define FES_DE25_SCANOUT_PERIPHERAL_OFFSET 32'h([0-9a-f]{8})$", definition, re.M)
    if not offset: raise ValueError("missing generated scanout register offset")
    addition = sources[BOARD + "scanout/integrate_min.tcl"].decode().replace("@SCANOUT_BASE@", hex(int(offset[1], 16)))
    addition = addition.replace("@SCANOUT_BUILD_ID@", "0x" + build_id)
    if mode_1080p:
        addition = replace_once(addition, "EXPLICIT_CLOCK_RATE 74250000", f"EXPLICIT_CLOCK_RATE {pixel_hz}")
        addition += ("set_instance_parameter_value fes_scanout FIFO_ADDR_BITS 13\n"
                     "set_instance_parameter_value fes_scanout ENABLE_1080P true\n"
                     "add_interface fes_scanout_video_mode conduit end\n"
                     "set_interface_property fes_scanout_video_mode EXPORT_OF fes_scanout.video_mode\n")
    if edid:
        addition += ("set_instance_parameter_value fes_scanout_guard EDID true\n"
                     "add_interface fes_scanout_edid conduit end\n"
                     "set_interface_property fes_scanout_edid EXPORT_OF fes_scanout_guard.edid\n")
    script = (project / "integrate-mailbox.tcl").read_text()
    script = replace_once(script, "save_system $peripheral_system\n\n# Refresh", addition + "\nsave_system $peripheral_system\n\n# Refresh")
    anchor = "set_connection_parameter_value subsys_periph.fes_probe_mem/subsys_hps.f2sdram_adapter_axi4_sub baseAddress 0x0\n"
    script = replace_once(script, anchor, anchor + "add_connection subsys_periph.fes_scanout_mem subsys_hps.f2sdram_adapter_axi4_sub\n"
        "set_connection_parameter_value subsys_periph.fes_scanout_mem/subsys_hps.f2sdram_adapter_axi4_sub baseAddress 0x0\n")
    # A real top-level reset source is required by the inserted memory
    # interconnect. Merely exporting the child sink leaves its adapters without
    # a source identity. Keep the same external common cold/first-lock signal.
    before = "save_system " + hps.tcl_word(project / "qsys_top.qsys") + "\n"
    exports = "add_instance fes_scanout_top_reset altera_reset_bridge 19.2.0\n"
    for name, value in (("ACTIVE_LOW_RESET", "1"), ("SYNCHRONOUS_EDGES", "none"),
                        ("O_SYNCHRONOUS_EDGES", "none"), ("NUM_RESET_OUTPUTS", "1"), ("USE_RESET_REQUEST", "0")):
        exports += "set_instance_parameter_value fes_scanout_top_reset " + name + " " + value + "\n"
    exports += "add_connection fes_scanout_top_reset.out_reset subsys_periph.fes_scanout_pixel_reset\n"
    exports += "add_connection fes_scanout_top_reset.out_reset subsys_periph.fes_scanout_system_reset\n"
    exports += "add_interface fes_scanout_reset reset sink\nset_interface_property fes_scanout_reset EXPORT_OF fes_scanout_top_reset.in_reset\n"
    exports += "add_instance fes_scanout_pixel_clock altera_clock_bridge 19.2.0\n"
    exports += f"set_instance_parameter_value fes_scanout_pixel_clock EXPLICIT_CLOCK_RATE {pixel_hz}\n"
    exports += "add_connection fes_scanout_pixel_clock.out_clk subsys_periph.fes_scanout_pixel_clk\n"
    exports += "add_interface fes_scanout_pixel_clk clock sink\n"
    exports += "set_interface_property fes_scanout_pixel_clk EXPORT_OF fes_scanout_pixel_clock.in_clk\n"
    for name in (("fes_scanout_video", "fes_scanout_clock_fault", "fes_scanout_ready") +
                 (("fes_scanout_edid",) if edid else ()) +
                 (("fes_scanout_video_mode",) if mode_1080p else ())):
        exports += "add_interface " + name + " conduit end\nset_interface_property " + name + " EXPORT_OF subsys_periph." + name + "\n"
    script = replace_once(script, before, exports + before)
    dma_profile, parameter_changes = None, {}
    if linux_dma:
        dma = load(snapshot / BOARD / "scanout/linux_dma.py", "scanout_retained_linux_dma")
        prefix, dma_profile, parameter_changes = dma.configure(project, definition, hps,
                                                               managed_fabric=package_build_id is not None or coherent_arena,
                                                               window=window, coherent_arena=coherent_arena)
        script = dma.isolate_script(script, before)
        if package_build_id is not None or coherent_arena:
            if dma.MANAGED_FABRIC != MANAGED_FABRIC:
                raise ValueError("managed fabric producer policy differs")
            script = dma.isolate_managed_fabric_script(script, before, coherent_arena=coherent_arena)
            dma.retire_managed_jtag_constraints(project)
        script = replace_once(script, "package require -exact qsys 26.3\n", "package require -exact qsys 26.3\n" + prefix)
    (project / "integrate-mailbox.tcl").write_text(script)
    inputs = json.loads(original_inputs)
    inputs.pop("base_revision", None); inputs.update(selected)
    inputs["functional_snapshot_sha256"] = {name: sha(data) for name, data in sources.items()}
    inputs["combined_display"] = {name: value for name, value in inputs["combined_display"].items()
        if name in ("vendor_source_sha256",
                    "pixel_pll_parameters", "pixel_clock_hz", "configuration_release",
                    "warm_reset_ack_n", "debug_paths")}
    if mode_1080p:
        with zipfile.ZipFile(output / "combined/vendor.zip") as vendor_pkg:
            vendor_lock = json.loads((output / "upstream-preparation-inputs.json").read_text())
            # Derive the 2-output 148.5 MHz PLL settings from the locked vendor PLL.
            import tomllib
            disp_lock = tomllib.loads((snapshot / BOARD / "display/vendor.lock.toml").read_text())
            vendor_pll = vendor_pkg.read(disp_lock["archive"]["prefix"] + "sys_pll.ip")
        inputs["combined_display"]["pixel_pll_parameters"] = display.expected_pll_1080p(vendor_pll)
        inputs["combined_display"]["pixel_clock_hz"] = pixel_hz
    inputs["combined_display"].update(mode="allocated-buffer-scanout", ddr_scanout=True, runtime_menu=False)
    inputs["scanout"] = {"build_id": build_id,
        "hdmi_inputs": {"config_sha256": sha((local / HDMI_CONFIG).read_bytes())},
        "build_identity_scheme": "canonical-functional-record-v2" if package_build_id else "diagnostic-source-profile",
        "hps_initialization": boot_order, "peripheral_offset": int(offset[1], 16), "default_enabled": False,
        "pixel_hz": pixel_hz, "system_hz": 100000000,
        **({"dreamcast_minimal_sdc": True} if dreamcast_minimal_sdc else {}),
        **({"edid": True} if edid else {}),
        **({"mode_1080p": True} if mode_1080p else {}),
        "minimal_scanout": True,
        "control_bridge": "100 MHz bounded guard -> direct clk_sys fes_de25_min_scanout",
        "memory_bridge": "direct clk_sys AVM -> f2sdram_adapter",
        "allocation_bytes": alloc_bytes,
        "reset_release": {"assertion": "asynchronous",
            "deassertion": {"pixel": f"synchronous to {pixel_hz} Hz", "peripheral": "synchronous to 100000000 Hz"}},
        "source_sha256": {staged_names[name]: hps.digest(local / staged_names[name]) for name in staged_names},
        "compiled_top_sha256": hps.digest(project / "golden_top.v"), "rendered_integration_sha256": hps.digest(project / "integrate-mailbox.tcl"),
        "clock_loss": "sticky fault/blank/drain when pixel resumes; never reset live bridges",
        "global_reset_ownership": "not-qualified; active-low warm acknowledgement remains inactive1",
        "dma_admission": "not-qualified; SID/firewall/firmware/physical lifetime gates remain"}
    if package_build_id is not None:
        inputs["scanout"]["reset_timing"] = TIMED_RESET_RELEASE
        inputs["scanout"]["managed_fabric"] = MANAGED_FABRIC
    if dma_profile is not None:
        dma_profile["minimal_scanout"] = True
        inputs["scanout"]["linux_dma"] = dma_profile
        inputs["allowed_hps_parameter_changes"] = parameter_changes
        inputs["f2sdram_master_profile"] = dma_profile["master_ownership"]
        inputs["combined_display"]["debug_paths"] = "JTAG F2SDRAM master/window removed; other JTAG/OCM/F2H paths preserved"
        if package_build_id is not None:
            inputs["combined_display"]["debug_paths"] = "JTAG Avalon masters, F2H translator and on-chip memory removed, unused native F2H and H2F disabled; HPS lightweight control and JTAG FPGA configuration preserved"
    (directory / "inputs.json").write_text(json.dumps(inputs, indent=2, sort_keys=True) + "\n")
    (output / "snapshot.json").write_text(json.dumps({**selected, "source_sha256": inputs["functional_snapshot_sha256"],
        "hps_output": "combined/hps", "upstream_preparation_inputs_sha256": sha(original_inputs)}, indent=2, sort_keys=True) + "\n")
    return output, combined, hps, display


def referenced_parameters(project, module, hps):
    # Generic-component SOPCINFO points to the real IP-XACT logical view; it
    # does not duplicate the IP's module parameters as SOPCINFO parameters.
    view = module.findtext("parameter[@name='logicalView']/value")
    if not view or Path(view).is_absolute() or ".." in Path(view).parts or Path(view).suffix != ".ip":
        raise ValueError("invalid generated component logical view")
    matches = [path for path in project.rglob(Path(view).name) if path.is_file() and not path.is_symlink() and
               (path.relative_to(project).as_posix() == view or path.relative_to(project).as_posix().endswith("/" + view))]
    if len(matches) != 1:
        raise ValueError("generated logical view is missing or ambiguous: " + view)
    return hps.module_parameters(matches[0]), {"path": str(matches[0].relative_to(project)), "sha256": hps.digest(matches[0])}


def require_parameters(actual, expected, name):
    normalized = {key: "1" if value == "true" else "0" if value == "false" else value for key, value in actual.items()}
    if any(normalized.get(key) != str(value) for key, value in expected.items()):
        raise ValueError("generated component parameters differ: " + name + " " + str({key: actual.get(key) for key in expected}))
    return {key: actual[key] for key in expected}


def verify_reset_bridge(project, module, hps, synchronous_edges="NONE"):
    if module is None or module.get("kind") != "altera_reset_bridge" or module.get("version") != "19.2.0":
        raise ValueError("generated scanout reset bridge version/kind differs")
    actual, source = referenced_parameters(project, module, hps)
    checked = require_parameters(actual, {"ACTIVE_LOW_RESET": 1,
        "SYNCHRONOUS_EDGES": synchronous_edges.lower(),
        "NUM_RESET_OUTPUTS": 1, "USE_RESET_REQUEST": 0}, module.get("path"))
    definition = ET.fromstring(module.findtext("parameter[@name='componentDefinition']/value"))
    for name, direction in (("in_reset", "Input"), ("out_reset", "Output")):
        points = [item for item in definition.findall("boundary/interfaces/interface") if item.findtext("name") == name]
        if len(points) != 1 or hps.component_ports(module, name) != {"reset_n": (direction, 1)}:
            raise ValueError("generated scanout reset bridge polarity differs")
        edges = points[0].findtext("parameters/parameterValueMap/entry[key='synchronousEdges']/value")
        if edges != synchronous_edges:
            raise ValueError("generated scanout reset bridge synchronization differs")
    # O_SYNCHRONOUS_EDGES is DERIVED (not stored in .ip). Verify the actual
    # elaborated output interface rather than substituting a guessed default.
    checked["O_SYNCHRONOUS_EDGES"] = synchronous_edges.lower() + \
        " (elaborated output synchronousEdges=" + synchronous_edges + ")"
    return {"parameters": checked, "logical_view": source}


def endpoint_build_identity(project, endpoint, hps, expected):
    if not isinstance(expected, str) or not re.fullmatch(r"[0-9a-f]{32}", expected) or expected == "0" * 32:
        raise ValueError("invalid selected scanout build identity")
    actual = endpoint.findtext("parameter[@name='BUILD_ID']/value")
    logical = None
    if actual is None:
        parameters, logical = referenced_parameters(project, endpoint, hps)
        actual = parameters.get("BUILD_ID")
    text = str(actual).strip()
    if re.fullmatch(r"128'[hH][0-9a-fA-F]{1,32}", text):
        number = int(text[5:], 16)
    elif re.fullmatch(r"0[xX][0-9a-fA-F]{1,32}", text):
        number = int(text[2:], 16)
    elif re.fullmatch(r"[0-9]+", text):
        number = int(text, 10)
    else:
        raise ValueError("unsupported generated scanout build identity")
    if not 0 < number < (1 << 128) or number != int(expected, 16):
        raise ValueError("generated scanout build identity differs")
    return {"build_id": expected, "parameter": actual, "logical_view": logical}


def _verify_minimal_clocks_sdc(project):
    raw = (project / "fes_mailbox/clocks.sdc").read_text()
    for required in ("wr_gray", "rd_gray", "frame_end_toggle_pix", "drain_req_toggle_sys",
                     "drain_ack_toggle_pix", "frame_arm_toggle_sys", "mode_50_sys", "mode_50_pix"):
        if required not in raw:
            raise ValueError("minimal scanout clocks.sdc missing CDC target: " + required)
    if "clock_fault_meta" in raw:
        raise ValueError("minimal scanout clocks.sdc unexpectedly retains clock_fault_meta")


def verify_handoff(project, hps, *, split_first_lock=False):
    inputs = json.loads((project.parent / "inputs.json").read_text())
    if inputs.get("scanout", {}).get("minimal_scanout") is not True:
        raise ValueError("non-minimal scanout has been retired; minimal_scanout must be True")
    _verify_minimal_clocks_sdc(project)
    pixel_hz = int(inputs["scanout"].get("pixel_hz", 74250000))
    if pixel_hz not in (74250000, 148500000) or (pixel_hz == 148500000) != (inputs["scanout"].get("mode_1080p") is True):
        raise ValueError("generated scanout pixel_hz differs from mode_1080p selection")
    reset_synchronizers = {"pixel_clock": f"{pixel_hz} Hz", "system_clock": "100000000 Hz",
                           "mode": "minimal-dual-clock-m20k-fifo"}
    tree = ET.parse(project / "qsys_top/qsys_top.sopcinfo")
    modules = {m.get("path"): m for m in tree.findall("module")}
    endpoint = modules.get("subsys_periph.fes_scanout")
    if endpoint is None or endpoint.get("kind") != "fes_de25_min_scanout" or endpoint.get("version") != "1.0":
        raise ValueError("generated scanout endpoint differs")
    if hps.component_ports(endpoint, "ready") != {"export": ("Input", 1), "stream_ready": ("Input", 1)}:
        raise ValueError("generated scanout display readiness conduit differs")
    build_id = inputs["scanout"]["build_id"]
    build_identity = endpoint_build_identity(project, endpoint, hps, build_id)
    expected_master = {"address": ("Output", 32), "burstcount": ("Output", 7), "read": ("Output", 1),
        "byteenable": ("Output", 16), "waitrequest": ("Input", 1), "readdata": ("Input", 128),
        "readdatavalid": ("Input", 1), "response": ("Input", 2)}
    if hps.component_ports(endpoint, "avm") != expected_master:
        raise ValueError("generated scanout read-only response-aware master differs")
    control_ports = hps.component_ports(endpoint, "avs")
    if (control_ports.get("address") != ("Input", 7) or control_ports.get("readdata") != ("Output", 32) or
            control_ports.get("writeresponsevalid") != ("Output", 1) or control_ports.get("response") != ("Output", 2)):
        raise ValueError("generated scanout CSR completion/width differs")
    connections = {(c.get("kind"), c.get("start"), c.get("end")): c for c in tree.findall("connection")}
    for cdc_name in ("subsys_periph.fes_ctrl_cdc", "subsys_periph.fes_mem_cdc"):
        if cdc_name in modules:
            raise ValueError("minimal scanout retains removed CDC bridge: " + cdc_name)
    routes = (("subsys_periph_pb_cpu_0.m0", "subsys_periph_fes_scanout_guard.avs"),
              ("subsys_periph_fes_scanout_guard.avm", "subsys_periph_fes_scanout.avs"),
              ("subsys_periph_fes_scanout.avm", "subsys_hps_f2sdram_adapter.axi4_sub"))
    definition = (project / "fes_mailbox/generated/fes_de25_scanout.vh").read_text()
    offset = int(re.search(r"^`define FES_DE25_SCANOUT_PERIPHERAL_OFFSET 32'h([0-9a-f]{8})$", definition, re.M)[1], 16)
    for index, (start, end) in enumerate(routes):
        item = connections.get(("avalon", start, end))
        if item is None or int(item.findtext("parameter[@name='baseAddress']/value"), 0) != (offset if index == 0 else 0):
            raise ValueError("generated scanout control/memory route differs: " + start)
    pixel_clock_bridge = modules.get("fes_scanout_pixel_clock")
    if (pixel_clock_bridge is None or pixel_clock_bridge.get("kind") != "altera_clock_bridge" or
            ("clock", "fes_scanout_pixel_clock.out_clk", "subsys_periph_fes_pixel_clk.in_clk") not in connections):
        raise ValueError("generated top-level scanout clock bridge differs")
    clocks = (("subsys_periph_periph_clk.out_clk", "fes_scanout_guard.clk", 100000000),
              ("subsys_periph_periph_clk.out_clk", "fes_scanout.clk_sys", 100000000),
              ("subsys_periph_fes_pixel_clk.out_clk", "fes_scanout.pixel_clk", pixel_hz),
              ("subsys_periph_fes_pixel_clk.out_clk", "fes_scanout_pixel_reset.clk", pixel_hz),
              ("subsys_periph_periph_clk.out_clk", "fes_scanout_system_reset.clk", 100000000))
    for start, end, rate in clocks:
        item = connections.get(("clock", start, "subsys_periph_" + end))
        if item is None or item.findtext("parameter[@name='clockRateSysInfo']/value") != str(rate):
            raise ValueError("generated scanout clock differs: " + end)
    reset_routes = (
        ("subsys_periph_periph_rst_in.out_reset", "subsys_periph_fes_scanout_guard.reset"),
        ("subsys_periph_fes_scanout_system_reset.out_reset", "subsys_periph_fes_scanout.reset"),
        ("subsys_periph_fes_scanout_pixel_reset.out_reset", "subsys_periph_fes_scanout.pixel_reset"))
    for start, end in reset_routes:
        if ("reset", start, end) not in connections:
            raise ValueError("generated scanout domain reset differs: " + end)
    reset_source = modules.get("fes_scanout_top_reset")
    top_reset_routes = (
        ("reset", "fes_scanout_top_reset.out_reset", "subsys_periph_fes_scanout_pixel_reset.in_reset"),
        ("reset", "fes_scanout_top_reset.out_reset", "subsys_periph_fes_scanout_system_reset.in_reset"))
    if (reset_source is None or reset_source.get("kind") != "altera_reset_bridge" or
            any(route not in connections for route in top_reset_routes)):
        raise ValueError("generated top scanout interconnect reset source differs")
    reset_bridges = {
        "fes_scanout_top_reset": verify_reset_bridge(project, reset_source, hps),
        "subsys_periph.fes_scanout_pixel_reset": verify_reset_bridge(
            project, modules.get("subsys_periph.fes_scanout_pixel_reset"), hps, "DEASSERT"),
        "subsys_periph.fes_scanout_system_reset": verify_reset_bridge(
            project, modules.get("subsys_periph.fes_scanout_system_reset"), hps, "DEASSERT")}
    bridge_parameters = {}
    guard = modules.get("subsys_periph.fes_scanout_guard")
    if guard is None or guard.get("kind") != "fes_de25_scanout_guard" or guard.get("version") != "1.0":
        raise ValueError("generated scanout system-clock guard differs")
    for interface, direction, address_bits in (("avs", "Input", 8), ("avm", "Output", 7)):
        actual_ports = hps.component_ports(guard, interface)
        reverse = "Output" if direction == "Input" else "Input"
        expected_ports = {"address": (direction, address_bits), "read": (direction, 1),
            "write": (direction, 1), "byteenable": (direction, 4), "writedata": (direction, 32),
            "waitrequest": (reverse, 1), "readdata": (reverse, 32), "readdatavalid": (reverse, 1),
            "writeresponsevalid": (reverse, 1), "response": (reverse, 2)}
        if actual_ports != expected_ports:
            raise ValueError("generated scanout guard ports differ: " + interface)
    if inputs["scanout"].get("mode_1080p") is True:
        if hps.component_ports(endpoint, "video_mode") != {"mode": ("Output", 2)}:
            raise ValueError("generated scanout lacks the 1080p video_mode conduit")
        ep_params, _ = referenced_parameters(project, endpoint, hps)
        require_parameters(ep_params, {"FIFO_ADDR_BITS": 13, "ENABLE_1080P": 1}, "subsys_periph.fes_scanout")
    if inputs["scanout"].get("edid") is True:
        if hps.component_ports(guard, "edid") != {"serial": ("Input", 1)}:
            raise ValueError("generated scanout guard lacks the EDID link")
        parameters, _ = referenced_parameters(project, guard, hps)
        require_parameters(parameters, {"EDID": 1}, "subsys_periph.fes_scanout_guard")
    # The inherited handoff check already validates all elaborated LW regions
    # pairwise for overlap. Require the actual scanout leaf region too.
    _, probe = hps.verify_memory_handoff(project, inputs)
    regions = [r for r in probe["peripheral_slave_map"] if r["name"] == "subsys_periph.fes_scanout_guard.avs"]
    if len(regions) != 1 or regions[0]["base"] != offset or regions[0]["span"] != 256:
        raise ValueError("generated scanout LW leaf region differs")
    top_clock_desc = ("148.5 MHz clock bridge drives the nested pixel-clock sink"
                      if pixel_hz == 148500000 else "74.25 MHz clock bridge drives the nested pixel-clock sink")
    return {"instance": "subsys_periph.fes_scanout", "build_identity": build_identity, "peripheral_offset": offset,
        "pixel_hz": pixel_hz, "memory_hz": 100000000, "bridge_parameters": bridge_parameters,
        "read_only_master_ports": expected_master, "csr_write_completion": True, "control_guard": "100 MHz bounded, sticky poison, no cancellation or drain inference",
        "peripheral_slave_map": probe["peripheral_slave_map"], "ddr_scanout": True,
        "top_reset_source": "fes_scanout_top_reset.out_reset -> pixel and 100 MHz reset bridge inputs",
        "reset_bridges": reset_bridges,
        "reset_synchronizers": reset_synchronizers,
        "top_pixel_clock_bridge": top_clock_desc,
        "runtime_admission": "not-qualified", "global_reset_ownership": "not-qualified"}


def generate(output, combined, hps, display, tool, version, *, extra_reset_sdcs=(), wet_audio_ref=False):
    combined.generate(output / "combined", hps, display, tool, version)
    directory = output / "combined/hps"
    inputs = json.loads((directory / "inputs.json").read_text())
    if timed_reset_release(inputs):
        repair_generated_reset_timing(directory, extra_reset_sdcs=extra_reset_sdcs)
        if needs_shared_fifo_resets(inputs):
            shared_reset_helper(directory).apply(directory)
    verify_generated(output, hps, extra_reset_sdcs=extra_reset_sdcs, wet_audio_ref=wet_audio_ref)


def verify_generated(output, hps, verifier_revision=None, *, extra_reset_sdcs=(), wet_audio_ref=False):
    directory = output / "combined/hps"
    path = directory / "generation.json"
    generation = json.loads(path.read_text())
    generation["combined_display"]["ddr_scanout"] = True
    inputs = json.loads((directory / "inputs.json").read_text())
    generation["scanout"] = verify_handoff(directory / "project", hps,
                                           split_first_lock=inputs['scanout'].get('split_first_lock', False))
    if timed_reset_release(inputs):
        generation["scanout"]["reset_timing"] = verify_generated_reset_timing(directory, extra_reset_sdcs=extra_reset_sdcs)
        if needs_shared_fifo_resets(inputs):
            generation["scanout"]["shared_fifo_resets"] = shared_reset_helper(directory).verify(directory)
    generation["scanout"]["hdmi_inputs"] = verify_hdmi_inputs(directory / "project", inputs, hps)
    if timed_reset_release(inputs):
        generation["scanout"]["managed_fabric"] = verify_managed_fabric(directory, hps, wet_audio_ref=wet_audio_ref)
    selected = json.loads((directory / "inputs.json").read_text())["scanout"].get("linux_dma")
    if selected is not None:
        helper = load(directory / "project/fes_mailbox/linux_dma.py", "scanout_generated_linux_dma")
        generation["scanout"]["linux_dma"] = helper.verify(directory / "project", hps, selected)
    if verifier_revision is not None:
        if not re.fullmatch(r"[0-9a-f]{40}", verifier_revision):
            raise ValueError("enhanced verifier requires a full committed identity")
        generation["post_generation_verifier"] = {"fes_revision": verifier_revision,
            "build_py_sha256": hps.digest(HERE / "build.py"),
            "producer_revision": json.loads((directory / "inputs.json").read_text())["fes_revision"],
            "scope": "verification only; generated IP, HDL, constraints and producer inputs unchanged"}
    path.write_text(json.dumps(generation, indent=2, sort_keys=True) + "\n")


def managed_fabric_helper(directory):
    inputs = json.loads((directory / "inputs.json").read_text())
    if not timed_reset_release(inputs):
        raise ValueError("managed fabric requires canonical MENU")
    path = directory / "project/fes_mailbox/linux_dma.py"
    if sha(path.read_bytes()) != inputs["scanout"]["source_sha256"]["linux_dma.py"]:
        raise ValueError("managed fabric verifier differs from captured source")
    helper = load(path, "scanout_selected_managed_fabric")
    if helper.MANAGED_FABRIC != MANAGED_FABRIC:
        raise ValueError("managed fabric verifier policy differs")
    return helper


def verify_managed_fabric(project, hps, *, wet_audio_ref=False):
    inputs = json.loads((project / "inputs.json").read_text())
    if inputs.get("scanout", {}).get("minimal_scanout") is not True:
        raise ValueError("non-minimal scanout has been retired; minimal_scanout must be True")
    selected = inputs["scanout"].get("linux_dma") or {}
    options = {"window": selected.get("master_ownership") == "scanout+window",
               "minimal_scanout": True}
    if selected.get("coherent_arena") is True:
        options["coherent_arena"] = True
    if "gdrom_integration_sha256" in inputs.get("dreamcast", {}):
        options["gdrom"] = True
    if wet_audio_ref:
        options["wet_audio_ref"] = True
    return managed_fabric_helper(project).verify_managed_fabric(project / "project", hps, **options)


def shared_reset_helper(directory):
    inputs = json.loads((directory / "inputs.json").read_text())
    if not timed_reset_release(inputs) or inputs["scanout"].get("shared_fifo_resets") != SHARED_FIFO_RESETS:
        raise ValueError("shared FIFO resets require the canonical MENU policy")
    path = directory / "project/fes_mailbox/shared_resets.py"
    if sha(path.read_bytes()) != inputs["scanout"]["source_sha256"]["shared_resets.py"]:
        raise ValueError("shared FIFO reset helper differs from captured source")
    helper = load(path, "scanout_selected_shared_resets")
    if helper.POLICY != SHARED_FIFO_RESETS:
        raise ValueError("shared FIFO reset helper policy differs")
    return helper


def compile_project(output, hps, display, tool, *, extra_reset_sdcs=(), wet_audio_ref=False):
    directory = output / "combined/hps"
    inputs = json.loads((directory / "inputs.json").read_text())
    managed_fabric = None
    if timed_reset_release(inputs):
        verify_generated_reset_timing(directory, extra_reset_sdcs=extra_reset_sdcs)
        if needs_shared_fifo_resets(inputs):
            sharing = shared_reset_helper(directory).verify(directory)
            if json.loads((directory / "generation.json").read_text())["scanout"]["shared_fifo_resets"] != sharing:
                raise ValueError("shared FIFO reset wiring differs from the generated receipt")
        managed_fabric = verify_managed_fabric(directory, hps, wet_audio_ref=wet_audio_ref)
        if json.loads((directory / "generation.json").read_text())["scanout"]["managed_fabric"] != managed_fabric:
            raise ValueError("managed fabric differs from the generated receipt")
    artifact = hps.compile_project(directory, tool)
    if timed_reset_release(inputs):
        checked = verify_generated_reset_timing(directory, extra_reset_sdcs=extra_reset_sdcs)
        if json.loads((directory / "generation.json").read_text())["scanout"]["reset_timing"] != checked:
            raise ValueError("compiled reset timing differs from the generated receipt")
        if needs_shared_fifo_resets(inputs):
            sharing = shared_reset_helper(directory).verify(directory)
            if json.loads((directory / "generation.json").read_text())["scanout"]["shared_fifo_resets"] != sharing:
                raise ValueError("compiled shared FIFO reset wiring differs from the generated receipt")
        managed_fabric = verify_managed_fabric(directory, hps, wet_audio_ref=wet_audio_ref)
        if json.loads((directory / "generation.json").read_text())["scanout"]["managed_fabric"] != managed_fabric:
            raise ValueError("compiled managed fabric differs from the generated receipt")
    verify_hdmi_inputs(directory / "project", inputs, hps)
    expected = inputs["combined_display"]["pixel_pll_parameters"]
    actual = display.pll_parameters((directory / "project/fes_combined/sys_pll.ip").read_bytes())
    record = json.loads((directory / "build.json").read_text())
    record["post_compile_pixel_pll_parameters_unchanged"] = actual == expected
    record["scanout_generation_sha256"] = hps.digest(directory / "generation.json")
    record["scanout"] = {"build_id": inputs["scanout"]["build_id"], "default_enabled": False, "ddr_scanout": True, "runtime_admission": "not-qualified",
                         "f2sdram_master_profile": inputs.get("f2sdram_master_profile", "diagnostic"),
                         "linux_dma": inputs["scanout"].get("linux_dma"),
                         **({"managed_fabric": managed_fabric} if managed_fabric is not None else {})}
    (directory / "build.json").write_text(json.dumps(record, indent=2, sort_keys=True) + "\n")
    if actual != expected:
        raise ValueError("compile changed pixel PLL parameters; retained failed validation receipt")
    if inputs["scanout"]["hps_initialization"] == "HPS FIRST":
        artifacts = hps.linux_configuration_artifacts(directory, tool, artifact,
            hps_initialization=inputs["scanout"]["hps_initialization"])
        record = {"format": 1, "classification": "unadmitted-HPS-first-scanout",
                  "fes_revision": inputs["fes_revision"],
                  "inputs_sha256": hps.digest(directory / "inputs.json"),
                  "generation_sha256": hps.digest(directory / "generation.json"),
                  "f2sdram_master_profile": inputs.get("f2sdram_master_profile", "diagnostic"),
                  "linux_dma": inputs["scanout"].get("linux_dma"),
                  **({"managed_fabric": managed_fabric} if managed_fabric is not None else {}),
                  "scanout_source_sha256": sha(json.dumps(inputs["functional_snapshot_sha256"], sort_keys=True).encode()),
                  "scanout_build_id": inputs["scanout"]["build_id"],
                  **artifacts, "hardware_programming": "not-performed", "boot_compatibility": "not-qualified",
                  "Linux_load_acceptance": "not-qualified", "production_admission": False}
        (directory / "linux-programming.json").write_text(json.dumps(record, indent=2, sort_keys=True) + "\n")
    return artifact


def verify_hdmi_inputs(project, inputs, hps):
    expected = inputs["scanout"]["hdmi_inputs"]
    if hps.digest(project / "fes_mailbox" / HDMI_CONFIG) != expected["config_sha256"]:
        raise ValueError("HDMI setup source changed")
    board = (project / "fes_mailbox/fes_de25_scanout_board.v").read_text()
    board = re.sub(r"\s+", "", re.sub(r"//[^\n]*", "", board))
    if "always@(posedgeCLOCK0_50ornegedgeconfig_reset_n)beginif(!config_reset_n)beginhdmi_sda_sync<=2'b11;hdmi_int_sync<=2'b11;endelsebegin" not in board:
        raise ValueError("HDMI input synchronizers require the 50 MHz reset/clock domain")
    for name, pin in (("hdmi_sda_sync", "HDMI_I2C_SDA"), ("hdmi_int_sync", "HDMI_TX_INT")):
        if name + "<={" + name + "[0]," + pin + "};" not in board:
            raise ValueError("HDMI input first-stage binding changed")
    # The EDID reader holds off HDMI setup while it reads.
    for binding in (".I2C_SDAT_IN(hdmi_sda_sync[1])", ".HDMI_TX_INT(hdmi_int_sync[1]||edid_busy)"):
        if binding not in board:
            raise ValueError("HDMI input controller bypassed synchronizer")
    return {**expected, "input_clock_hz": 50000000, "input_stages": 2,
            "physical_metastability_acceptance": "not-qualified"}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("project", "generate", "build"))
    parser.add_argument("--vendor-archive", type=Path, required=True)
    parser.add_argument("--output", type=Path)
    parser.add_argument("--linux-dma", action="store_true",
                        help="select the unadmitted fixed-SMMU-stream profile; requires --hps-first")
    parser.add_argument("--hps-first", action="store_true",
                        help="capture HPS-first startup and produce explicit Linux phase artifacts")
    parser.add_argument("--quartus-root", default=os.environ.get("QUARTUS_ROOTDIR", ""))
    args = parser.parse_args(argv)
    try:
        selected = identity(); revision = selected.get("fes_revision") if args.action != "project" else None
        if args.action != "project" and not revision: raise ValueError("scanout generation/build requires clean committed source")
        output, combined, hps, display = prepare(args.vendor_archive, args.output, revision, hps_first=args.hps_first,
                                                 linux_dma=args.linux_dma, minimal_scanout=True)
        print("Scanout diagnostic: " + str(output), flush=True)
        if args.action != "project":
            if identity() != selected: raise ValueError("source identity changed before generation")
            tool, version = hps.BOARD_BUILD.locate_quartus(args.quartus_root)
            generate(output, combined, hps, display, tool, version)
            if args.action == "build": print("Diagnostic SOF: " + str(compile_project(output, hps, display, tool)), flush=True)
    except (OSError, ValueError, KeyError, zipfile.BadZipFile, subprocess.CalledProcessError) as error:
        parser.exit(1, "de25-scanout: " + str(error) + "\n")


if __name__ == "__main__": main()
