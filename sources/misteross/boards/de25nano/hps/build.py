#!/usr/bin/env python3
"""Prepare/regenerate the locked Terasic HPS mailbox diagnostic; never program it."""
from __future__ import annotations

import argparse
import hashlib
import sys
import importlib.util
import json
import os
from pathlib import Path, PurePosixPath
import re
import shutil
import stat
import subprocess
import tempfile
import tomllib
import xml.etree.ElementTree as ET
import zipfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[4]
DEFAULT_OUTPUT = HERE.parents[2] / "build/diagnostic/de25nano-hps-mailbox"
PROJECT = "golden_top"
DEVICE = "A5EB013BB23BE4SCS"
SPEC = importlib.util.spec_from_file_location("de25_blinky_builder", HERE.parent / "build.py")
BOARD_BUILD = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(BOARD_BUILD)
SOURCES = ("build.py", "vendor.lock.toml", "integrate.tcl", "fes_de25_mailbox.v",
           "fes_de25_mailbox_hw.tcl", "generated/fes_de25_mailbox.vh",
           "generated/fes_de25_mailbox.hpp", "fes_de25_top_reset.v", "fes_de25_top.sdc",
           "fes_de25_ddr_probe.v", "fes_de25_ddr_probe_hw.tcl",
           "generated/fes_de25_ddr_probe.vh", "generated/fes_de25_ddr_probe.hpp")
EXCLUDED_DIRECTORIES = {"output_files", "dni", "db", "incremental_db", "greybox_tmp"}
SOURCE_SUFFIXES = {".qsys", ".ip", ".qpf", ".qsf", ".v", ".sv", ".svh", ".sdc",
                   ".tcl", ".hex", ".mif", ".info", ".sh", ".s", ".md", ".bat"}


def digest(path):
    value = hashlib.sha256()
    with Path(path).open("rb") as source:
        for chunk in iter(lambda: source.read(1 << 20), b""):
            value.update(chunk)
    return value.hexdigest()


def lock(source=None):
    data = tomllib.loads((HERE / "vendor.lock.toml").read_text() if source is None else source.decode())
    if (data.get("format") != 1 or data.get("device") != DEVICE or
            not re.fullmatch(r"[a-f0-9]{64}", data["archive"]["sha256"])):
        raise ValueError("invalid DE25 GHRD source lock")
    return data


def extract_vendor(archive, destination, selected=None):
    data = lock() if selected is None else selected
    archive = Path(archive)
    if not archive.is_file() or archive.is_symlink() or digest(archive) != data["archive"]["sha256"]:
        raise ValueError("vendor resource ZIP must be a regular file matching vendor.lock.toml")
    prefix = data["archive"]["prefix"]
    files = {}
    with zipfile.ZipFile(archive) as source:
        for info in source.infolist():
            if not info.filename.startswith(prefix) or info.is_dir():
                continue
            relative = PurePosixPath(info.filename[len(prefix):])
            if (not relative.parts or relative.is_absolute() or ".." in relative.parts or
                    "\\" in str(relative) or stat.S_IFMT(info.external_attr >> 16) not in (0, stat.S_IFREG)):
                raise ValueError("unsafe GHRD archive member: " + info.filename)
            if any(part in EXCLUDED_DIRECTORIES for part in relative.parts):
                continue
            # IP generation must use this installation rather than the vendor's
            # cached HDL, interface snapshots or generation stamps.
            if relative.suffix not in SOURCE_SUFFIXES or ("ip" in relative.parts and relative.suffix != ".ip"):
                continue
            name = relative.as_posix()
            if name in files:
                raise ValueError("duplicate GHRD archive member: " + name)
            target = destination / name
            target.parent.mkdir(parents=True, exist_ok=True)
            with source.open(info) as stream, target.open("xb") as output:
                shutil.copyfileobj(stream, output)
            files[name] = digest(target)
    for required in ("golden_top.qsf", "golden_top.v", "qsys_top.qsys",
                     "hps_subsys/hps_subsys.qsys", "peripheral_subsys/peripheral_subsys.qsys"):
        if required not in files:
            raise ValueError("vendor GHRD is missing " + required)
    return files


def mailbox_base(definition=None):
    if definition is None:
        definition = (HERE / "generated/fes_de25_mailbox.vh").read_text()
    match = re.search(r"^`define FES_DE25_MAILBOX_PERIPHERAL_OFFSET 32'h([a-f0-9]{8})$",
                      definition, re.M)
    if not match:
        raise ValueError("generated mailbox peripheral offset is missing")
    return int(match.group(1), 16)


def probe_base(definition=None):
    if definition is None:
        definition = (HERE / "generated/fes_de25_ddr_probe.vh").read_text()
    match = re.search(r"^`define FES_DE25_DDR_PROBE_PERIPHERAL_OFFSET 32'h([a-f0-9]{8})$", definition, re.M)
    if not match:
        raise ValueError("generated DDR probe peripheral offset is missing")
    return int(match.group(1), 16)


def tcl_word(value):
    value = str(value)
    for before, after in (("\\", "\\\\"), ("$", "\\$"), ("[", "\\["), ("]", "\\]"),
                          ('"', '\\"'), ("\n", "\\n"), ("\r", "\\r")):
        value = value.replace(before, after)
    return '"' + value + '"'


def source_identity():
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
    dirty = subprocess.check_output(["git", "status", "--porcelain", "--untracked-files=normal"],
                                    cwd=ROOT, text=True)
    if dirty:
        return {"base_revision": revision, "source_classification": "working-copy-diagnostic"}
    return {"fes_revision": revision, "source_classification": "committed"}


def fes_sources(revision=None):
    paths = {name: HERE / name for name in SOURCES}
    paths["board_build.py"] = HERE.parent / "build.py"
    paths["quartus.lock"] = ROOT / "sources/misteross" / BOARD_BUILD.QUARTUS_LOCK
    if revision is None:
        return {name: path.read_bytes() for name, path in paths.items()}
    if not re.fullmatch(r"[a-f0-9]{40}", revision):
        raise ValueError("selected FES revision must be a complete commit identity")
    return {name: subprocess.check_output(["git", "show", revision + ":" + path.relative_to(ROOT).as_posix()], cwd=ROOT)
            for name, path in paths.items()}


def correct_stale_constraints(project):
    path = project / "ghrd_timing.sdc"
    source = path.read_text()
    if source.count("[get_ports DDR4_REFCLK_p]") != 1:
        raise ValueError("vendor EMIF clock constraint changed; review it before building")
    top = (project / "golden_top.v").read_text()
    if not re.search(r"\.emif_hps_emif_ref_clk_0_clk\s*\(LPDDR4A_REFCLK_p\)", top):
        raise ValueError("vendor top no longer connects the reviewed EMIF reference port")
    parameters = module_parameters(project / "hps_subsys/ip/qsys_top/emif_io96b_hps.ip")
    frequencies = {value for key, value in parameters.items() if key.rsplit("/", 1)[-1] == "PHY_REFCLK_FREQ_MHZ"}
    automatic = {value for key, value in parameters.items() if key.rsplit("/", 1)[-1] == "PHY_REFCLK_FREQ_MHZ_AUTOSET_EN"}
    if frequencies != {"166.6666"} or automatic != {"false"}:
        raise ValueError("vendor EMIF reference frequency changed; review the clock contract")
    # Generated IOPLL SDC already creates its 50 MHz reference clock on this
    # input. A second MAIN_CLOCK is ignored by TimeQuest, not another clock.
    main_clock = "create_clock -name MAIN_CLOCK -period 20 [get_ports CLOCK2_50]"
    pll = module_parameters(project / "ip/pll.ip")
    if (source.splitlines().count(main_clock) != 1 or
            pll.get("gui_reference_clock_frequency") != "50.0" or
            pll.get("gui_output_clock_frequency0") != "100.0" or
            pll.get("gui_use_locked") != "true"):
        raise ValueError("vendor PLL/reference clock contract changed; review it before building")
    # The copied top connects LPDDR4A_REFCLK_p directly to the HPS EMIF
    # reference input; the copied EMIF IP fixes PHY_REFCLK_FREQ_MHZ=166.6666.
    # Keep that frequency. Delete only obsolete exceptions whose names have
    # no matching top/net; never retarget them onto active LED or reset nets.
    source = source.replace("[get_ports DDR4_REFCLK_p]", "[get_ports LPDDR4A_REFCLK_p]")
    source = source.replace("# 50MHz board input clock, 150MHz for EMIF refclk",
                            "# 50MHz board input and pinned 166.6666MHz LPDDR4A EMIF reference")
    lines = source.splitlines()
    removed = [line for line in lines if any(name in line for name in
               ("CPU_RESET_n", "LEDR[*]", "fpga_reset_n_debounced")) and line.startswith("set_false_path")]
    if len(removed) != 4:
        raise ValueError("vendor obsolete constraint set changed; review it before building")
    source = "\n".join(line for line in lines if line not in removed and line != main_clock) + "\n"
    path.write_text(source)
    return {"emif_clock_port": {"before": "DDR4_REFCLK_p", "after": "LPDDR4A_REFCLK_p",
                                "frequency_mhz": "166.6666"}, "removed_unmatched_exceptions": removed,
            "removed_duplicate_reference_clock": main_clock,
            "reference_clock_owner": "generated IOPLL SDC (50 MHz)"}


def repair_top_reset(project):
    """Patch only the reviewed vendor wrapper; preserve generated controllers."""
    path = project / "golden_top.v"
    source = path.read_text()
    replacements = (
        ("wire                   system_reset_n;",
         "wire                   pll_locked;\nwire                   top_reset_n;"),
        ("assign                 system_reset_n = ~ninit_done;",
         "// Configuration and PLL-lock qualification are inside fes_top_reset_inst."),
        (".locked   ()", ".locked   (pll_locked)"),
        (".reset_reset_n                             (system_reset_n)",
         ".reset_reset_n                             (top_reset_n)"),
        (".reset_n                                   (system_reset_n)",
         ".reset_n                                   (top_reset_n)"),
        ("always @(posedge system_clk_100_internal or negedge system_reset_n) begin\n  if (~system_reset_n)",
         "always @(posedge system_clk_100_internal or negedge top_reset_n) begin\n  if (~top_reset_n)"),
        ("// Debounce logic to clean out glitches within 1ms",
         "// Common reset qualifies PLL lock; generated controllers retain their own release.\n"
         "fes_de25_top_reset fes_top_reset_inst (\n"
         "  .clk (system_clk_100_internal),\n"
         "  .ninit_done (ninit_done),\n"
         "  .pll_locked (pll_locked),\n"
         "  .reset_n (top_reset_n)\n);\n\n"
         "// Debounce logic to clean out glitches within 1ms"),
    )
    if source.count(".rst      (ninit_done)") != 1:
        raise ValueError("vendor PLL reset connection changed; review the reset contract")
    for before, after in replacements:
        if source.count(before) != 1:
            raise ValueError("vendor top reset patch target changed: " + before)
        source = source.replace(before, after)
    if "system_reset_n" in source:
        raise ValueError("unreviewed vendor system_reset_n use remains")
    # The active outputs are physical, human-visible LEDs, not a clocked
    # receiver. Check the pinned locations/IO standard before selecting the
    # narrow output-port timing exceptions; do not invent an output delay.
    qsf = (project / "golden_top.qsf").read_text().splitlines()
    pins = {"LED[0]": "DF35", "LED[1]": "DJ32", "LED[2]": "DN22", "LED[7]": "DP30"}
    for port, pin in pins.items():
        for expected in (f"set_location_assignment PIN_{pin} -to {port}",
                         f'set_instance_assignment -name IO_STANDARD "1.1-V" -to {port}'):
            if qsf.count(expected) != 1:
                raise ValueError("vendor LED pin contract changed: " + expected)
    path.write_text(source)
    return {"asynchronous_source": "~ninit_done & pll_locked",
            "pll_reset": "ninit_done (unchanged)",
            "subsystem_reset": "top_reset_n; generated domain controllers unchanged",
            "top_reset": "fes_top_reset_inst: two-stage 100 MHz synchronized release",
            "top_reset_consumers": ["soc_inst.reset_reset_n", "debounce_inst", "heartbeat_count"],
            "asynchronous_led_output_pins": pins,
            "patches": [{"before": before, "after": after} for before, after in replacements]}


def module_parameters(path):
    namespace = {"ip": "http://www.accellera.org/XMLSchema/IPXACT/1685-2014",
                 "altera": "http://www.altera.com/XMLSchema/IPXact2014/extensions"}
    tree = ET.parse(path)
    parameters = {item.get("parameterId"): item.findtext("ip:value", namespaces=namespace) or ""
            for item in tree.findall(".//altera:altera_module_parameters/ip:parameters/ip:parameter", namespace)}
    for module in tree.findall(".//altera:sub_module", namespace):
        prefix = module.get("{" + namespace["altera"] + "}name")
        for item in module.findall("ip:parameters/ip:parameter", namespace):
            parameters["submodule/" + prefix + "/" + item.get("parameterId")] = item.findtext("ip:value", namespaces=namespace) or ""
    return parameters


def peripheral_slave_map(address_map, probe_offset):
    # Source .qsys files do not necessarily materialize address spaces. Use
    # the actual elaborated LW bridge map, including every reachable slave.
    source = ET.fromstring(address_map)
    regions = [{"name": s.get("name"), "base": int(s.get("start"), 0),
                "span": int(s.get("end"), 0) - int(s.get("start"), 0)}
               for s in source.findall("slave")]
    if not regions:
        raise ValueError("vendor peripheral slave map is empty")
    probes = [r for r in regions if r["name"] == "subsys_periph.fes_ddr_probe.avs"]
    if probe_offset is None:
        if probes:
            raise ValueError("scanout-only profile retains the DDR probe slave")
    elif len(probes) != 1 or probes[0]["base"] != probe_offset or probes[0]["span"] != 128:
        raise ValueError("generated DDR probe slave region differs")
    regions.sort(key=lambda r: r["base"])
    for index, region in enumerate(regions):
        end = region["base"] + region["span"]
        if region["span"] <= 0 or region["base"] < 0 or end > 1 << 32:
            raise ValueError("invalid vendor peripheral slave region")
        if index + 1 < len(regions) and end > regions[index + 1]["base"]:
            raise ValueError("overlapping peripheral slave regions: " + region["name"])
    return regions


def prepare_project(archive, output=None, revision=None):
    # Read the selected commit's blobs once. Later working-tree or HEAD changes
    # cannot alter the RTL, vendor lock, helper, offset or integration script.
    sources = fes_sources(revision)
    selected = lock(sources["vendor.lock.toml"])
    offset = mailbox_base(sources["generated/fes_de25_mailbox.vh"].decode())
    probe_offset = probe_base(sources["generated/fes_de25_ddr_probe.vh"].decode())
    helper_lock = re.search(rb'^QUARTUS_LOCK = "([^"]+)"$', sources["board_build.py"], re.M)
    if not helper_lock or helper_lock.group(1).decode() != BOARD_BUILD.QUARTUS_LOCK:
        raise ValueError("selected board builder Quartus lock differs from the invoking compiler helper")
    if sources["quartus.lock"] != (ROOT / "sources/misteross" / BOARD_BUILD.QUARTUS_LOCK).read_bytes():
        raise ValueError("selected board Quartus lock differs from the invoking compiler helper")
    quartus_lock = BOARD_BUILD.quartus_metadata()
    if revision is None:
        identity = source_identity()
        identity = {"base_revision": identity.get("fes_revision", identity.get("base_revision")),
                    "source_classification": "working-copy-diagnostic"}
    else:
        identity = {"fes_revision": revision, "source_classification": "committed"}
    if output is None:
        DEFAULT_OUTPUT.mkdir(parents=True, exist_ok=True)
        output = Path(tempfile.mkdtemp(prefix="run-", dir=DEFAULT_OUTPUT))
    else:
        output = Path(output).resolve()
        output.mkdir(parents=True, exist_ok=False)
    project = output / "project"
    project.mkdir()
    vendor_files = extract_vendor(archive, project, selected)
    (output / "vendor-inputs.json").write_text(json.dumps({
        "archive": selected["archive"], "source_sha256": vendor_files,
    }, indent=2, sort_keys=True) + "\n")
    # Qsys and Quartus operate only on this private copy. Preserve all vendor
    # HPS, EMIF and boot data; compiler-generated products are never imported.
    if f"-name DEVICE {DEVICE}" not in (project / "golden_top.qsf").read_text():
        raise ValueError("vendor GHRD device differs from the selected board")
    constraints = correct_stale_constraints(project)
    reset = repair_top_reset(project)
    local = project / "fes_mailbox"
    local.mkdir()
    for name, data in sources.items():
        target = local / name
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(data)
    integration = (local / "integrate.tcl").read_text().replace("@MAILBOX_BASE@", hex(offset))
    integration = integration.replace("@PROBE_BASE@", hex(probe_offset))
    integration = integration.replace("@PERIPHERAL_SYSTEM@", tcl_word(project / "peripheral_subsys/peripheral_subsys.qsys"))
    integration = integration.replace("@TOP_SYSTEM@", tcl_word(project / "qsys_top.qsys"))
    (project / "integrate-mailbox.tcl").write_text(integration)
    with (project / "golden_top.qsf").open("a") as source:
        source.write('\n# FES diagnostic compiler selection; hardware settings remain vendor-owned.\n'
                     f'set_global_assignment -name LAST_QUARTUS_VERSION "{quartus_lock["qsf_version"]}"\n'
                     'set_global_assignment -name NUM_PARALLEL_PROCESSORS 4\n'
                     'set_global_assignment -name IP_SEARCH_PATHS "custom_ip/**/*;fes_mailbox"\n'
                     'set_global_assignment -name VERILOG_FILE fes_mailbox/fes_de25_top_reset.v\n'
                     'set_global_assignment -name SDC_FILE fes_mailbox/fes_de25_top.sdc\n')
    inputs = {"board": "de25_nano", "device": DEVICE, "diagnostic_only": True,
              **identity,
              "quartus_version": quartus_lock["release"],
              "vendor_archive_sha256": selected["archive"]["sha256"],
              "source_sha256": {name: digest(local / name) for name in sources},
              "mailbox_peripheral_offset": offset,
              "probe_peripheral_offset": probe_offset,
              "peripheral_slave_map": "pending elaborated Platform Designer handoff validation",
              "probe_dma_admission": "descriptor-bounds-only; allocation/translation/lifetime not-qualified",
              "reviewed_constraint_repairs": constraints,
              "reviewed_top_reset_repairs": reset,
              "vendor_hps_emif_parameters": {
                  name: module_parameters(project / name) for name in vendor_files
                  if name.startswith("hps_subsys/") and name.endswith(".ip")},
              "physical_mailbox_address": "not-established",
              "boot_firmware_compatibility": "not-qualified"}
    (output / "inputs.json").write_text(json.dumps(inputs, indent=2, sort_keys=True) + "\n")
    return output


def run_logged(argv, directory, log, env=None):
    misteross = HERE.parents[2]
    if str(misteross) not in sys.path:
        sys.path.insert(0, str(misteross))
    from scripts.qsys_java import launch
    argv, env = launch(argv, env)
    print("+ " + " ".join(map(str, argv)), flush=True)
    with Path(log).open("w") as stream:
        result = subprocess.run(list(map(str, argv)), cwd=directory, stdout=stream,
                                stderr=subprocess.STDOUT, check=False, env=env)
    if result.returncode:
        raise ValueError(f"command failed ({result.returncode}); retained {log}")


def verify_mailbox_handoff(project):
    offset = mailbox_base((project / "fes_mailbox/generated/fes_de25_mailbox.vh").read_text())
    path = project / "qsys_top/qsys_top.sopcinfo"
    tree = ET.parse(path)
    modules = [item for item in tree.findall("module")
               if item.get("path") == "subsys_periph.fes_mailbox"]
    if len(modules) != 1 or modules[0].get("kind") != "fes_de25_mailbox" or modules[0].get("version") != "1.0":
        raise ValueError("generated top system lacks the selected mailbox instance")
    connections = {(item.get("kind"), item.get("start"), item.get("end")): item
                   for item in tree.findall("connection")}
    required = (("avalon", "subsys_hps_agilex_hps.lwhps2fpga", "subsys_periph_pb_cpu_0.s0"),
                ("avalon", "subsys_periph_pb_cpu_0.m0", "subsys_periph_fes_mailbox.avs"),
                ("clock", "subsys_periph_periph_clk.out_clk", "subsys_periph_fes_mailbox.clk"),
                ("reset", "subsys_periph_periph_rst_in.out_reset", "subsys_periph_fes_mailbox.reset"))
    if any(identity not in connections for identity in required):
        raise ValueError("generated mailbox bridge/clock/reset connectivity differs")
    base = connections[required[1]].findtext("parameter[@name='baseAddress']/value")
    rate = connections[required[2]].findtext("parameter[@name='clockRateSysInfo']/value")
    if int(base, 0) != offset or rate != "100000000":
        raise ValueError("generated mailbox offset or vendor clock rate differs")
    return {"mailbox_instance": modules[0].get("path"), "peripheral_offset": offset,
            "clock_hz": int(rate), "physical_mailbox_address": "not-established",
            "top_system_handoff": str(path.relative_to(project)), "sha256": digest(path)}


def component_ports(module, interface):
    data = module.findtext("parameter[@name='componentDefinition']/value")
    if not data:
        raise ValueError("generated component lacks interface definition: " + module.get("path", ""))
    definition = ET.fromstring(data)
    points = [item for item in definition.findall("boundary/interfaces/interface") if item.findtext("name") == interface]
    if len(points) != 1:
        raise ValueError("generated component interface changed: " + interface)
    return {p.findtext("role"): (p.findtext("direction"), int(p.findtext("width"))) for p in points[0].findall("ports/port")}


def verify_probe_handoff(project, *, maintenance=True):
    offset = probe_base((project / "fes_mailbox/generated/fes_de25_ddr_probe.vh").read_text())
    tree = ET.parse(project / "qsys_top/qsys_top.sopcinfo")
    modules = {m.get("path"): m for m in tree.findall("module")}
    probe = modules.get("subsys_periph.fes_ddr_probe")
    adapter = modules.get("subsys_hps.f2sdram_adapter")
    if probe is None or probe.get("kind") != "fes_de25_ddr_probe" or probe.get("version") != "1.0" or adapter is None:
        raise ValueError("generated DDR probe/adapter instances differ")
    connections = {(c.get("kind"), c.get("start"), c.get("end")): c for c in tree.findall("connection")}
    required = (
        ("avalon", "subsys_periph_pb_cpu_0.m0", "subsys_periph_fes_ddr_probe.avs"),
        ("avalon", "subsys_periph_fes_ddr_probe.avm", "subsys_hps_f2sdram_adapter.axi4_sub"),
        ("avalon", "subsys_hps_f2sdram_adapter.axi4_man", "subsys_hps_agilex_hps.f2sdram"),
        ("clock", "subsys_periph_periph_clk.out_clk", "subsys_periph_fes_ddr_probe.clk"),
        ("reset", "subsys_periph_periph_rst_in.out_reset", "subsys_periph_fes_ddr_probe.reset"))
    debug = ("avalon", "ext_hps_f2sdram_master.expanded_master", "subsys_hps_f2sdram_adapter.axi4_sub")
    if any(key not in connections for key in required) or (debug in connections) != maintenance:
        raise ValueError("generated DDR probe bridge/clock/reset/JTAG path differs")
    def parameter(connection, name):
        return connections[connection].findtext("parameter[@name='" + name + "']/value")
    if (int(parameter(required[0], "baseAddress"), 0) != offset or
            int(parameter(required[1], "baseAddress"), 0) != 0 or
            parameter(required[3], "clockRateSysInfo") != "100000000"):
        raise ValueError("generated DDR probe offset/clock/adapter base differs")
    ports = component_ports(probe, "avm")
    expected = {"address": ("Output", 32), "burstcount": ("Output", 5), "read": ("Output", 1),
                "byteenable": ("Output", 16), "waitrequest": ("Input", 1), "readdata": ("Input", 128),
                "readdatavalid": ("Input", 1), "response": ("Input", 2)}
    if ports != expected:
        raise ValueError("generated DDR probe read-only/response interface differs")
    target = component_ports(adapter, "axi4_sub")
    if target.get("rdata") != ("Output", 256) or target.get("araddr") != ("Input", 32) or target.get("rresp") != ("Output", 2):
        raise ValueError("generated vendor F2SDRAM width/address/response contract differs")
    lw = connections.get(("avalon", "subsys_hps_agilex_hps.lwhps2fpga", "subsys_periph_pb_cpu_0.s0"))
    address_map = lw.findtext("parameter[@name='addressMapSysInfo']/value") if lw is not None else None
    if not address_map:
        raise ValueError("generated DDR probe LW slave map missing")
    slave_map = peripheral_slave_map(address_map, offset)
    return {"instance": probe.get("path"), "peripheral_offset": offset,
            "clock_hz": 100000000, "read_master_data_bits": 128, "dma_address_bits": 32,
            "response_bits": 2, "vendor_f2sdram_data_bits": 256,
            "peripheral_slave_map": slave_map,
            "physical_ddr_address": "not-established", "dma_admission": "not-qualified"}



def verify_scanout_memory_handoff(project, window_master=None, scanout_master="subsys_periph_fes_mem_cdc.m0"):
    """Require the actual fabric memory masters, not merely a selected SID.

    The scanout's bridge is always one. A machine with a window in HPS DDR
    (fes.fabric.de25-hps-window) adds exactly one more, its own bridge: then
    the ingress is exactly those two, each at base 0.
    """
    tree = ET.parse(project / "qsys_top/qsys_top.sopcinfo")
    modules = {m.get("path"): m for m in tree.findall("module")}
    forbidden = ("subsys_periph.fes_ddr_probe", "ext_hps_f2sdram_master", "subsys_debug.hps_f2sdram")
    if any(path == name or path.startswith(name + ".") for path in modules for name in forbidden) or any(
            m.get("kind") == "fes_de25_ddr_probe" for m in modules.values()):
        raise ValueError("scanout-only profile retains a diagnostic memory master")
    connections = tree.findall("connection")
    ingress = [c for c in connections if c.get("end") == "subsys_hps_f2sdram_adapter.axi4_sub"]
    # The HPS also exposes f2sdram_axi_clock/reset. They are not memory
    # masters; exclude only those exact, correctly typed clock/reset sinks.
    timing_ports = {"subsys_hps_agilex_hps.f2sdram_axi_clock": "clock",
                    "subsys_hps_agilex_hps.f2sdram_axi_reset": "reset"}
    egress = [c for c in connections if (c.get("end") or "").startswith("subsys_hps_agilex_hps.f2sdram")
              and not (c.get("end") in timing_ports and c.get("kind") == timing_ports[c.get("end")])]
    keys = {(c.get("kind"), c.get("start"), c.get("end")): c for c in connections}
    for kind, start, end in (("clock", "clk_100.out_clk", "subsys_hps_f2sdram_adapter.clock"),
                             ("reset", "rst_in.out_reset", "subsys_hps_f2sdram_adapter.reset"),
                             ("clock", "clk_100.out_clk", "subsys_hps_agilex_hps.f2sdram_axi_clock"),
                             ("reset", "rst_in.out_reset", "subsys_hps_agilex_hps.f2sdram_axi_reset")):
        connection = keys.get((kind, start, end))
        if connection is None or (kind == "clock" and
                connection.findtext("parameter[@name='clockRateSysInfo']/value") != "100000000"):
            raise ValueError("scanout-only F2SDRAM clock/reset route differs")
    masters = [scanout_master] + ([window_master] if window_master is not None else [])
    ingress = sorted(ingress, key=lambda c: masters.index(c.get("start")) if c.get("start") in masters else -1)
    expected = [([route], start, "subsys_hps_f2sdram_adapter.axi4_sub") for route, start in zip(ingress, masters)]
    expected.append((egress, "subsys_hps_f2sdram_adapter.axi4_man", "subsys_hps_agilex_hps.f2sdram"))
    if len(ingress) != len(masters):
        raise ValueError("scanout-only F2SDRAM master route differs")
    for routes, start, end in expected:
        if (len(routes) != 1 or routes[0].get("kind") != "avalon" or
                routes[0].get("start") != start or routes[0].get("end") != end or
                int(routes[0].findtext("parameter[@name='baseAddress']/value") or "-1", 0) != 0):
            raise ValueError("scanout-only F2SDRAM master route differs")
    adapter = modules.get("subsys_hps.f2sdram_adapter")
    if adapter is None:
        raise ValueError("scanout-only F2SDRAM adapter missing")
    ports = component_ports(adapter, "axi4_sub")
    data_bits = 128 if window_master is not None else 256
    if any(ports.get(name) != expected for name, expected in {
            "rdata": ("Output", data_bits), "wdata": ("Input", data_bits),
            "wstrb": ("Input", data_bits // 8),
            "araddr": ("Input", 32), "rresp": ("Output", 2)}.items()):
        raise ValueError("scanout-only F2SDRAM adapter ports differ")
    lw = [c for c in connections if c.get("kind") == "avalon" and
          c.get("start") == "subsys_hps_agilex_hps.lwhps2fpga" and
          c.get("end") == "subsys_periph_pb_cpu_0.s0"]
    address_map = lw[0].findtext("parameter[@name='addressMapSysInfo']/value") if len(lw) == 1 else None
    if not address_map:
        raise ValueError("scanout-only LW slave map missing")
    window = {"window_master": window_master} if window_master is not None else {}
    return {"master": ingress[0].get("start"), "master_count": len(masters), **window,
            "f2sdram_data_bits": data_bits,
            "removed_masters": list(forbidden),
            "scope": "scanout and window F2SDRAM paths" if window else "scanout-only F2SDRAM path",
            "peripheral_slave_map": peripheral_slave_map(address_map, None),
            "dma_admission": "not-qualified", "physical_translation": "not-qualified"}


def verify_memory_handoff(project, inputs):
    profile = inputs.get("f2sdram_master_profile", "diagnostic")
    if profile == "bram-computer":
        helper = bram_computer_helper(inputs)
        return "bram_computer_fabric", helper.verify(project, module_parameters, digest)
    if profile == "diagnostic":
        if inputs.get("scanout", {}).get("linux_dma") is not None:
            raise ValueError("Linux DMA requires the scanout-only master profile")
        return "ddr_probe", verify_probe_handoff(project)
    dma = inputs.get("scanout", {}).get("linux_dma", {})
    scanout_master = "subsys_periph_fes_scanout.avm" if inputs.get("scanout", {}).get("minimal_scanout") else "subsys_periph_fes_mem_cdc.m0"
    if profile == "scanout+window" and dma.get("master_ownership") == "scanout+window":
        return "scanout_memory", verify_scanout_memory_handoff(project, dma.get("window_master"), scanout_master=scanout_master)
    if profile != "scanout-only" or dma.get("master_ownership") != "scanout-only":
        raise ValueError("unsupported F2SDRAM master profile")
    return "scanout_memory", verify_scanout_memory_handoff(project, scanout_master=scanout_master)


def bram_computer_helper(inputs):
    computer = inputs.get("computer", {})
    if (computer.get("managed_fabric") != "managed-bram-computer-initiators-v1" or
            computer.get("build_identity_scheme") != "canonical-functional-record-v2" or
            computer.get("hps_initialization") != "HPS FIRST" or
            inputs.get("f2sdram_master_profile") != "bram-computer" or inputs.get("scanout") is not None):
        raise ValueError("unsupported managed BRAM computer profile")
    path = HERE.parent / "zx81-hps/managed_bram.py"
    if digest(path) != computer.get("managed_verifier_sha256"):
        raise ValueError("managed BRAM verifier differs from captured source")
    spec = importlib.util.spec_from_file_location("de25_selected_bram_verifier", path)
    helper = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(helper)
    return helper


def reviewed_hps_parameter_changes(inputs):
    allowed = inputs.get("allowed_hps_parameter_changes", {})
    hps_ip = "hps_subsys/ip/hps_subsys/agilex_hps.ip"
    expected = {hps_ip: {"f2sdram_SMMU": {"before": "false", "after": "true"}}} if allowed else {}
    if inputs.get("f2sdram_master_profile") == "bram-computer":
        helper = bram_computer_helper(inputs)
        expected = {hps_ip: helper.PARAMETERS}
    scanout = inputs.get("scanout", {})
    managed = scanout.get("managed_fabric")
    if managed is not None:
        standard = inputs.get("standard_zx81", {})
        scheme = scanout.get("build_identity_scheme")
        mode = ((scheme in ("standard-board-integration-source-profile", "canonical-standard-computer-v2") and
                 standard.get("expansion_socket") is False) or
                (scheme == "standard-pr-computer-v1" and standard.get("expansion_socket") is True))
        integration = (mode and
            standard.get("scope") == "standard-core-board-integration" and
            standard.get("runtime_admission") == "not-qualified" and
            standard.get("computer_offset") == 0x10300 and
            isinstance(standard.get("build_id"), str) and
            re.fullmatch(r"[0-9a-f]{32}", standard["build_id"]) is not None and
            standard["build_id"] != "0" * 32 and standard["build_id"] == scanout.get("build_id"))
        if (managed != "managed-scanout-initiators-v4" or
                (scanout.get("build_identity_scheme") != "canonical-functional-record-v2" and not integration) or
                scanout.get("hps_initialization") != "HPS FIRST" or
                inputs.get("f2sdram_master_profile") not in ("scanout-only", "scanout+window")):
            raise ValueError("unsupported managed HPS parameter profile")
        expected = {hps_ip: {"f2sdram_SMMU": {"before": "false", "after": "true"},
                             "f2s_data_width": {"before": "256", "after": "0"},
                             "H2F_Width": {"before": "128", "after": "0"}}}
        if inputs.get("f2sdram_master_profile") == "scanout+window":
            adapter_ip = "hps_subsys/ip/hps_subsys/f2sdram_adapter.ip"
            expected[hps_ip]["f2sdram_data_width"] = {"before": "256", "after": "128"}
            expected[adapter_ip] = {"DATA_WIDTH": {"before": "256", "after": "128"}}
    if allowed != expected:
        raise ValueError("unsupported expected HPS/EMIF parameter change")
    return allowed


PARENT_SLAVE = re.compile(r"name='parent/subsys_hps\.([A-Za-z0-9_]+\.[A-Za-z0-9_]+)'")


def canonical_parent_slaves(project):
    """Name HPS-subsystem slaves in the peripheral system's cached address maps by
    their exported interface, as the parent system sees them.

    Platform Designer saves a slave reached through the parent either by the HPS
    subsystem's exported interface (`f2sdram_adapter_axi4_sub`) or by the internal
    path behind it (`f2sdram_adapter.axi4_sub`), and which one varies from run to
    run. The cached string is a synthesis input, so two generations of one design
    could build different interconnects. Returns the rewritten internal paths."""
    exported = {}
    for item in ET.parse(project / "hps_subsys/hps_subsys.qsys").iterfind(".//{*}interface_mapping"):
        attributes = {key.rsplit("}", 1)[-1]: value for key, value in item.attrib.items()}
        if attributes.get("internal") and attributes.get("name"):
            exported[attributes["internal"]] = attributes["name"]
    path = project / "peripheral_subsys/peripheral_subsys.qsys"
    text = path.read_text()
    internal = sorted(set(PARENT_SLAVE.findall(text)))
    for name in internal:
        if name not in exported:
            raise ValueError("peripheral address map names an unexported HPS subsystem slave: " + name)
        text = text.replace(f"name='parent/subsys_hps.{name}'", f"name='parent/subsys_hps.{exported[name]}'")
    if internal:
        path.write_text(text)
    return internal


SUB_IP = re.compile(r'set_global_assignment -library "[^"]+" -name (QIP_FILE|SOURCE_FILE) '
                    r'\[file join \$::quartus\(qip_path\) "([^"]*/synth/ip/[^"]+)\.(qip|sopcinfo)"\]')


def canonical_sub_ip_order(project):
    """List each generated IP's sibling sub-IPs in path order.

    quartus_ipgenerate writes a generated IP's QIP_FILE/SOURCE_FILE pairs for its
    sub-IPs (under synth/ip/) in an order that varies from run to run; the EMIF's
    refclk_gpio and refclk_bridge have been seen both ways round. Synthesis reads
    them in that order, which renumbers the netlist and moves the fit. Only runs of
    adjacent sub-IP pairs are reordered; the IP's own files stay where they are.
    Returns the rewritten files, relative to the project."""
    rewritten = []
    for path in sorted(project.rglob("*.qip")):
        if path.is_symlink() or not path.is_file():
            continue
        lines = path.read_text().splitlines(keepends=True)
        result, index, changed = [], 0, False
        while index < len(lines):
            pairs = []
            while index + 1 < len(lines):
                first, second = SUB_IP.search(lines[index]), SUB_IP.search(lines[index + 1])
                if not (first and second and first[1] == "QIP_FILE" and first[3] == "qip" and
                        second[1] == "SOURCE_FILE" and second[3] == "sopcinfo" and first[2] == second[2]):
                    break
                pairs.append((first[2], lines[index], lines[index + 1]))
                index += 2
            if pairs:
                ordered = sorted(pairs)
                changed |= ordered != pairs
                result.extend(line for _, *pair in ordered for line in pair)
            else:
                result.append(lines[index])
                index += 1
        if changed:
            path.write_text("".join(result))
            rewritten.append(str(path.relative_to(project)))
    return rewritten


def generate_project(output, tool, version):
    project = output / "project"
    install = tool.parents[2]
    qsys = install / "qsys/bin/qsys-script"
    if not qsys.is_file() or not os.access(qsys, os.X_OK):
        raise ValueError("configured Quartus installation has no qsys/bin/qsys-script")
    (output / "quartus-version.txt").write_text(version + "\n")
    run_logged([qsys, "--quartus-project=golden_top", "--search-path=custom_ip/**/*,fes_mailbox,$",
                "--script=integrate-mailbox.tcl"], project, output / "integration.log",
               env=os.environ.copy())
    canonical = {"after_integration": canonical_parent_slaves(project)}
    generator = tool.with_name("quartus_ipgenerate")
    run_logged([generator, "--clear_ip_generation_dirs", PROJECT],
               project, output / "clear-generation.log")
    run_logged([generator, "--generate_project_ip_files", "--synthesis=verilog", PROJECT],
               project, output / "ip-generation.log")
    canonical["after_ip_generation"] = canonical_parent_slaves(project)
    canonical["sub_ip_order"] = canonical_sub_ip_order(project)
    inputs = json.loads((output / "inputs.json").read_text())
    changes = {}
    for name, expected in inputs["vendor_hps_emif_parameters"].items():
        actual = module_parameters(project / name)
        delta = {key: {"before": value, "after": actual.get(key)}
                 for key, value in expected.items() if actual.get(key) != value}
        if delta:
            changes[name] = delta
    allowed = reviewed_hps_parameter_changes(inputs)
    (output / "hps-emif-parameter-review.json").write_text(json.dumps({
        "changed_original_module_parameters": changes,
        "expected_original_module_parameter_changes": allowed,
        "boot_firmware_compatibility": "not-qualified",
    }, indent=2, sort_keys=True) + "\n")
    if changes != allowed:
        raise ValueError("generation changed original HPS/EMIF parameters; retained review report")
    vendor = json.loads((output / "vendor-inputs.json").read_text())
    for name, expected in vendor["source_sha256"].items():
        if name.startswith("software/") and digest(project / name) != expected:
            raise ValueError("generation changed vendor boot data: " + name)
    handoff = verify_mailbox_handoff(project)
    memory_key, memory = verify_memory_handoff(project, inputs)
    handoff[memory_key] = memory
    handoff["canonical_parent_slaves"] = canonical
    (output / "generation.json").write_text(json.dumps(handoff, indent=2, sort_keys=True) + "\n")


def compile_project(output, tool):
    project = output / "project"
    run_logged([tool, "--flow", "compile", PROJECT], project, output / "compile.log")
    artifact = project / "output_files/golden_top.sof"
    if not artifact.is_file() or not artifact.stat().st_size:
        raise ValueError("Quartus produced no nonempty HPS diagnostic SOF")
    files = {str(path.relative_to(project)): digest(path) for path in project.rglob("*")
             if path.is_file() and (path.suffix in (".sdc", ".sopcinfo") or "handoff" in str(path))}
    reports = {str(path.relative_to(project)): digest(path) for path in (project / "output_files").glob("*")
               if path.is_file() and path.suffix in (".rpt", ".summary")}
    record = {"diagnostic_only": True, "board": "de25_nano", "device": DEVICE,
              "fes_revision": json.loads((output / "inputs.json").read_text()).get("fes_revision"),
              "artifact": str(artifact.relative_to(output)), "sha256": digest(artifact),
              "quartus_version": (output / "quartus-version.txt").read_text().strip(),
              "command": [str(tool), "--flow", "compile", PROJECT],
              "inputs_sha256": digest(output / "inputs.json"),
              "report_sha256": reports,
              "generated_handoff_and_sdc_sha256": files,
              "timing_acceptance": "not-qualified", "hardware_acceptance": "not-run",
              "boot_firmware_compatibility": "not-qualified"}
    (output / "build.json").write_text(json.dumps(record, indent=2, sort_keys=True) + "\n")
    return artifact



def linux_configuration_artifacts(directory, tool, artifact, *, hps_initialization):
    """Convert a captured HPS-first design into phase artifacts; never program."""
    project = directory / "project"
    if hps_initialization != "HPS FIRST":
        raise ValueError("Linux core packaging requires captured HPS-first configuration")
    if re.findall(r'^set_global_assignment -name HPS_INITIALIZATION "([^"\n]+)"$',
                  (project / "golden_top.qsf").read_text(), re.M) != ["HPS FIRST"]:
        raise ValueError("project HPS-first assignment differs from captured recipe")
    for name in ("linux-complete.sof", "linux-boot.hps.jic", "linux-boot.core.rbf"):
        path = directory / name
        if path.exists() or path.is_symlink():
            raise ValueError("Linux configuration output already exists: " + name)
    for path in (artifact, project / "software/u-boot/spl/u-boot-spl-dtb.hex"):
        if path.is_symlink() or not path.is_file() or not path.stat().st_size:
            raise ValueError("Linux configuration input must be a nonempty regular file")
    pfg = tool.with_name("quartus_pfg")
    boot = project / "software/u-boot/spl/u-boot-spl-dtb.hex"
    complete = directory / "linux-complete.sof"
    run_logged([pfg, "-c", artifact, complete, "-o", "hps_path=" + str(boot)],
               project, directory / "linux-enrich.log")
    run_logged([pfg, "-c", complete, directory / "linux-boot.jic",
                "-o", "device=MT25QU128", "-o", "flash_loader=A5EB013BB23BE4SCS",
                "-o", "mode=ASX4", "-o", "hps=on"],
               project, directory / "linux-split.log")
    artifacts = {}
    for name, role in (("linux-complete.sof", "volatile-JTAG-recovery-candidate"),
                       ("linux-boot.hps.jic", "HPS-first-QSPI-candidate-not-programmed"),
                       ("linux-boot.core.rbf", "Linux-fabric-configuration-candidate")):
        path = directory / name
        if not path.is_file() or path.is_symlink() or not path.stat().st_size:
            raise ValueError("missing regular nonempty HPS-first artifact: " + name)
        artifacts[name] = {"role": role, "size": path.stat().st_size, "sha256": digest(path)}
    return {"hps_initialization": "HPS FIRST", "bootloader_sha256": digest(boot),
            "compiled_sof_sha256": digest(artifact), "artifacts": artifacts}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("project", "generate", "build"))
    parser.add_argument("--vendor-archive", type=Path, required=True)
    parser.add_argument("--output", type=Path)
    parser.add_argument("--quartus-root", default=os.environ.get("QUARTUS_ROOTDIR", ""))
    args = parser.parse_args(argv)
    try:
        identity = source_identity()
        tool, version = BOARD_BUILD.locate_quartus(args.quartus_root) if args.action != "project" else (None, None)
        if args.action != "project" and identity["source_classification"] != "committed":
            raise ValueError("HPS generation/build requires clean committed source; project permits working-copy inspection")
        revision = identity.get("fes_revision") if args.action != "project" else None
        output = prepare_project(args.vendor_archive, args.output, revision)
        print("Diagnostic project: " + str(output), flush=True)
        if tool is not None:
            if source_identity() != identity:
                raise ValueError("source identity changed while preparing the project; IP generation was not started")
            generate_project(output, tool, version)
        if args.action == "build":
            print("Diagnostic SOF: " + str(compile_project(output, tool)))
        return 0
    except (OSError, ValueError, KeyError, zipfile.BadZipFile, subprocess.CalledProcessError) as error:
        parser.exit(1, "de25-hps: " + str(error) + "\n")


if __name__ == "__main__":
    raise SystemExit(main())
