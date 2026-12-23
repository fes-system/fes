#!/usr/bin/env python3
"""Build an HPS-first pure-FPGA DE25-Nano boot splash (.core.rbf); never program."""
from __future__ import annotations

QUARTUS_NEEDS_VENDOR = "de25"

import argparse
import ast
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import tomllib
import xml.etree.ElementTree as ET
import zipfile

HERE = Path(__file__).resolve().parent
MISTEROSS = HERE.parents[2]
if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))
# Installs the Quartus lease's launch guard for this process.
from scripts import quartus_tools  # noqa: F401, E402
ROOT = MISTEROSS.parents[1]
BOARD = "sources/misteross/boards/de25nano/"
HPS = BOARD + "hps/"
DISPLAY = BOARD + "display/"
SCANOUT = BOARD + "scanout/"
SPLASH = BOARD + "splash/"
HPS_IP = "hps_subsys/ip/hps_subsys/agilex_hps.ip"
POLICY = "de25-hps-first-pure-fpga-splash-v1"

SPLASH_HPS_PARAMETERS = {
    "f2s_data_width": {"before": "256", "after": "0"},
    "H2F_Width": {"before": "128", "after": "0"},
    "f2sdram_SMMU": {"before": "false", "after": "true"},
    "Rst_hps_warm_en": {"before": "false", "after": "true"},
}
MASTERS = {
    "subsys_hps_agilex_hps.lwhps2fpga",
    "subsys_periph_pb_cpu_0.m0",
    "subsys_hps_f2sdram_idle.axi4_man",
}
REMOVED_INSTANCES = (
    "subsys_debug",
    "ace5lite_cache_coherency_translator_0",
    "ocm",
    "ext_hps_f2sdram_master",
    "subsys_periph.fes_ddr_probe",
    "subsys_hps.f2sdram_adapter",
)
REMOVED_KINDS = (
    "altera_jtag_avalon_master",
    "altera_ace5lite_cache_coherency_translator",
    "fes_de25_ddr_probe",
)


def sha(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def identity() -> dict:
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
    dirty = subprocess.check_output(
        ["git", "status", "--porcelain", "--untracked-files=normal"], cwd=ROOT, text=True
    )
    return {
        "base_revision" if dirty else "fes_revision": revision,
        "source_classification": "working-copy-diagnostic" if dirty else "committed",
    }


def capture(revision: str | None = None) -> dict[str, bytes]:
    def read(path: str) -> bytes:
        return (
            (ROOT / path).read_bytes()
            if revision is None
            else subprocess.check_output(["git", "show", revision + ":" + path], cwd=ROOT)
        )

    hps_builder = read(HPS + "build.py")
    declarations = [
        node.value
        for node in ast.parse(hps_builder).body
        if isinstance(node, ast.Assign)
        and any(isinstance(t, ast.Name) and t.id == "SOURCES" for t in node.targets)
    ]
    if len(declarations) != 1:
        raise ValueError("HPS builder source closure declaration changed")
    names = ast.literal_eval(declarations[0])
    if not isinstance(names, tuple) or any(
        not isinstance(name, str) or Path(name).is_absolute() or ".." in Path(name).parts
        for name in names
    ):
        raise ValueError("unsafe HPS source closure")
    paths = (
        {HPS + name for name in names}
        | {
            BOARD + "build.py",
            BOARD + "quartus.lock",
            "sources/misteross/scripts/quartus_tools.py",
            "sources/misteross/scripts/qsys_java.py",
        }
        | {DISPLAY + name for name in ("build.py", "vendor.lock.toml")}
        | {SCANOUT + name for name in ("hdmi_inputs.py", "linux_dma.py")}
        | {
            SPLASH + name
            for name in (
                "build.py",
                "fes_de25_splash_board.v",
                "fes_de25_f2sdram_idle.v",
                "fes_de25_f2sdram_idle_hw.tcl",
                "clocks.sdc",
            )
        }
        | {"sources/misteross/cores/fes-splash/rtl/fes_splash_core.v"}
    )
    return {path: hps_builder if path == HPS + "build.py" else read(path) for path in sorted(paths)}


def load(path: Path, name: str):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def replace_once(text: str, before: str, after: str) -> str:
    if text.count(before) != 1:
        raise ValueError("DE25 splash patch target differs: " + before[:100])
    return text.replace(before, after)


def attach_splash(source: str) -> str:
    anchor = ".ninit_done_ninit_done                     (ninit_done),"
    if source.count(anchor) != 1 or "h2f_warm_reset_handshake" in source:
        raise ValueError("GHRD configuration/warm-reset top connection changed")
    source = source.replace(
        anchor,
        anchor
        + "\n"
        + ".h2f_warm_reset_handshake_reset_req         (),\n"
        + "// Active LOW: never acknowledge an unproven global soft-logic reset.\n"
        + ".h2f_warm_reset_handshake_reset_ack         (1'b1),",
    )
    if source.count("endmodule") != 1:
        raise ValueError("GHRD top module boundary changed")
    instance = """
// HPS-first pure-FPGA boot splash; no DDR scanout, GP mailbox, or fabric-to-HPS masters.
fes_de25_splash_board fes_video_inst (
  .CLOCK0_50(CLOCK0_50), .ninit_done(ninit_done), .top_reset_n(top_reset_n),
  .HDMI_TX_INT(HDMI_TX_INT),
  .HDMI_TX_CLK(HDMI_TX_CLK), .HDMI_TX_DE(HDMI_TX_DE),
  .HDMI_TX_HS(HDMI_TX_HS), .HDMI_TX_VS(HDMI_TX_VS), .HDMI_TX_D(HDMI_TX_D),
  .HDMI_I2C_SCL(HDMI_I2C_SCL), .HDMI_I2C_SDA(HDMI_I2C_SDA),
  .HDMI_MCLK(HDMI_MCLK), .HDMI_SCLK(HDMI_SCLK),
  .HDMI_LRCLK(HDMI_LRCLK), .HDMI_I2S(HDMI_I2S)
);
"""
    return source.replace("endmodule", instance + "\nendmodule")


def verify_i2c_clock(source: bytes) -> None:
    expected = (
        r"parameter\s+CLK_Freq\s*=\s*50000000\s*;",
        r"parameter\s+I2C_Freq\s*=\s*20000\s*;",
        r"if\(\s*mI2C_CLK_DIV\s*<\s*\(CLK_Freq/I2C_Freq\)\s*\)",
        r"mI2C_CLK_DIV\s*<=\s*0\s*;\s*mI2C_CTRL_CLK\s*<=\s*~mI2C_CTRL_CLK",
    )
    decoded = source.decode()
    if any(not re.search(pattern, decoded) for pattern in expected):
        raise ValueError("vendor I2C clock divider contract changed")


def configure_splash_qsys(project: Path, hps, dma) -> None:
    original = hps.module_parameters(project / HPS_IP)
    if any(original.get(name) != values["before"] for name, values in SPLASH_HPS_PARAMETERS.items()):
        raise ValueError("DE25 splash vendor HPS parameters differ")
    child = hps.tcl_word(project / "hps_subsys/hps_subsys.qsys")
    prefix = "load_system " + child + "\nload_component agilex_hps\n"
    for name, values in SPLASH_HPS_PARAMETERS.items():
        if name in ("Rst_hps_warm_en", "f2sdram_SMMU"):
            before = f"[get_component_parameter_value {name}]"
            after = f"![get_component_parameter_value {name}]"
        else:
            expected_before = values["before"]
            before = f"[get_component_parameter_value {name}] != {expected_before}"
            after = f"[get_component_parameter_value {name}] != 0"
        prefix += (
            f'if {{{before}}} {{error "Splash HPS input differs: {name}"}}\n'
            f"set_component_parameter_value {name} {values['after']}\n"
            f'if {{{after}}} {{error "Splash HPS selection differs: {name}"}}\n'
        )
    prefix += "save_component\n"
    # Keep f2sdram enabled (256-bit, f2sdram_SMMU=true) with clk_100/rst_in
    # exported so the fabric matches MENU/QSPI across HPS cold resets (#878),
    # while removing f2sdram_adapter so zero fabric masters connect to f2sdram.
    exports = {
        "fpga2hps": "agilex_hps.fpga2hps",
        "fpga2hps_clk": "agilex_hps.fpga2hps_clock",
        "fpga2hps_rst": "agilex_hps.fpga2hps_reset",
        "hps2fpga": "agilex_hps.hps2fpga",
        "hps2fpga_clk": "agilex_hps.hps2fpga_axi_clock",
        "hps2fpga_rst": "agilex_hps.hps2fpga_axi_reset",
        "f2sdram_adapter_axi4_sub": "f2sdram_adapter.axi4_sub",
        "f2sdram_adapter_clk": "f2sdram_adapter.clock",
        "f2sdram_adapter_rst": "f2sdram_adapter.reset",
    }
    for name, target in exports.items():
        prefix += (
            f'if {{[string compare [get_interface_property {name} EXPORT_OF] "{target}"] != 0}} '
            f'{{error "Splash HPS export differs: {name}"}}\n'
            f"remove_interface {name}\n"
        )
    prefix += (
        "remove_instance f2sdram_adapter\n"
        "add_instance f2sdram_idle fes_de25_f2sdram_idle 1.0\n"
        "add_interface f2sdram_idle_clk clock end\n"
        "set_interface_property f2sdram_idle_clk EXPORT_OF f2sdram_idle.clock\n"
        "add_interface f2sdram_idle_rst reset end\n"
        "set_interface_property f2sdram_idle_rst EXPORT_OF f2sdram_idle.reset\n"
        "add_connection f2sdram_idle.axi4_man agilex_hps.f2sdram\n"
        "set_connection_parameter_value f2sdram_idle.axi4_man/agilex_hps.f2sdram baseAddress 0x0\n"
        "save_system " + child + "\n"
    )

    script_path = project / "integrate-mailbox.tcl"
    script = script_path.read_text()
    top_save = "save_system " + hps.tcl_word(project / "qsys_top.qsys") + "\n"
    script = dma.isolate_script(script, top_save)
    removal = r'''# Pure-FPGA splash removes debug/JTAG masters, F2H translator, and OCM.
# Keep subsys_hps.f2sdram_clk and subsys_hps.f2sdram_rst connected (#878).
foreach instance {subsys_debug ace5lite_cache_coherency_translator_0} {
    if {[lsearch -exact [get_instances] $instance] < 0} {error "Splash removal target differs: $instance"}
    remove_instance $instance
}
foreach connection [get_connections] {
    if {[regexp {subsys_hps\.(fpga2hps|hps2fpga|f2sdram_adapter)} $connection] || [string match "*/ocm.*" $connection]} {
        if {[lsearch -exact {
            clk_100.out_clk/subsys_hps.fpga2hps_clk rst_in.out_reset/subsys_hps.fpga2hps_rst
            clk_100.out_clk/subsys_hps.hps2fpga_clk rst_in.out_reset/subsys_hps.hps2fpga_rst
            clk_100.out_clk/subsys_hps.f2sdram_adapter_clk rst_in.out_reset/subsys_hps.f2sdram_adapter_rst
            subsys_hps.hps2fpga/ocm.axi_s1 clk_100.out_clk/ocm.clk1 rst_in.out_reset/ocm.reset1
        } $connection] < 0} {error "Unexpected splash bridge/memory connection: $connection"}
        remove_connection $connection
    }
}
if {[lsearch -exact [get_instances] ocm] < 0} {error "Splash removal target differs: ocm"}
remove_instance ocm
add_connection clk_100.out_clk subsys_hps.f2sdram_idle_clk
add_connection rst_in.out_reset subsys_hps.f2sdram_idle_rst
'''
    script = replace_once(script, top_save, removal + top_save)
    script = replace_once(
        script,
        "package require -exact qsys 26.3\n",
        "package require -exact qsys 26.3\n" + prefix,
    )
    script_path.write_text(script)


def prepare(archive: Path, output: Path | None = None, revision: str | None = None):
    sources = capture(revision)
    selected = (
        {"fes_revision": revision, "source_classification": "committed"}
        if revision
        else identity()
    )
    if revision is None:
        selected = {
            "base_revision": selected.get("fes_revision", selected.get("base_revision")),
            "source_classification": "working-copy-diagnostic",
        }
    archive = Path(archive)
    if not archive.is_file() or archive.is_symlink():
        raise ValueError("vendor ZIP must be a regular file")
    archive_bytes = archive.read_bytes()
    locks = [tomllib.loads(sources[p + "vendor.lock.toml"].decode()) for p in (HPS, DISPLAY)]
    if any(sha(archive_bytes) != data["archive"]["sha256"] for data in locks):
        raise ValueError("vendor ZIP differs from a selected HPS/display lock")
    if output is None:
        directory = ROOT / "sources/misteross/build/diagnostic/de25nano-splash"
        directory.mkdir(parents=True, exist_ok=True)
        output = Path(tempfile.mkdtemp(prefix="splash-", dir=directory))
    else:
        output = Path(output).resolve()
        output.mkdir(parents=True, exist_ok=False)

    snapshot = output / "functional-source"
    for path, data in sources.items():
        target = snapshot / path
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(data)

    hps = load(snapshot / HPS / "build.py", "de25_splash_hps")
    display = load(snapshot / DISPLAY / "build.py", "de25_splash_display")
    hdmi = load(snapshot / SCANOUT / "hdmi_inputs.py", "de25_splash_hdmi_inputs")
    dma = load(snapshot / SCANOUT / "linux_dma.py", "de25_splash_linux_dma")
    hps.source_identity = lambda: selected.copy()

    retained_archive = output / "vendor.zip"
    retained_archive.write_bytes(archive_bytes)
    hps_output = hps.prepare_project(retained_archive, output / "hps")
    project = hps_output / "project"
    vendor_inputs = json.loads((hps_output / "vendor-inputs.json").read_text())

    with zipfile.ZipFile(io.BytesIO(archive_bytes)) as package:
        prefix = locks[0]["archive"]["prefix"]
        for path, expected in vendor_inputs["source_sha256"].items():
            if sha(package.read(prefix + path)) != expected:
                raise ValueError("GHRD extraction differs from captured archive: " + path)
        prefix = locks[1]["archive"]["prefix"]
        names = (
            "golden_top.qsf",
            "sys_pll.ip",
            "HDMI_I2C/I2C_HDMI_Config.v",
            "HDMI_I2C/I2C_Controller.v",
        )
        if any(package.namelist().count(prefix + name) != 1 for name in names):
            raise ValueError("missing/duplicate vendor display input")
        vendor = {name: package.read(prefix + name) for name in names}

    if display.pin_assignments((project / "golden_top.qsf").read_text()) != display.pin_assignments(
        vendor["golden_top.qsf"].decode()
    ):
        raise ValueError("GHRD and selected display pin/IO assignments differ")

    verify_i2c_clock(vendor["HDMI_I2C/I2C_HDMI_Config.v"])
    pll, pll_repair = display.retarget_pll(vendor["sys_pll.ip"])
    hdmi_files, hdmi_receipt = hdmi.derive(
        vendor["HDMI_I2C/I2C_HDMI_Config.v"], vendor["HDMI_I2C/I2C_Controller.v"]
    )

    configure_splash_qsys(project, hps, dma)
    debug_constraints = dma.retire_managed_jtag_constraints(project)

    local = project / "fes_splash"
    local.mkdir()
    files = {
        "fes_de25_splash_board.v": sources[SPLASH + "fes_de25_splash_board.v"],
        "fes_de25_f2sdram_idle.v": sources[SPLASH + "fes_de25_f2sdram_idle.v"],
        "fes_de25_f2sdram_idle_hw.tcl": sources[SPLASH + "fes_de25_f2sdram_idle_hw.tcl"],
        "fes_splash_core.v": sources["sources/misteross/cores/fes-splash/rtl/fes_splash_core.v"],
        "sys_pll.ip": pll,
        "clocks.sdc": sources[SPLASH + "clocks.sdc"],
        **{name: data for name, data in hdmi_files.items()},
    }
    for name, data in files.items():
        (local / name).write_bytes(data)

    top = project / "golden_top.v"
    original_top = top.read_bytes()
    top.write_text(attach_splash(original_top.decode()))

    constraints = project / "golden_top.qsf"
    qsf_text = replace_once(
        constraints.read_text(),
        'set_global_assignment -name IP_SEARCH_PATHS "custom_ip/**/*;fes_mailbox"',
        'set_global_assignment -name IP_SEARCH_PATHS "custom_ip/**/*;fes_mailbox;fes_splash"',
    )
    if re.search(r"(?m)^\s*set_global_assignment\s+-name\s+HPS_INITIALIZATION\b", qsf_text):
        raise ValueError("ambiguous HPS initialization assignment")
    constraints.write_text(qsf_text)
    rtl = (
        "fes_de25_splash_board.v",
        "fes_splash_core.v",
        "fes_de25_scanout_hdmi_config.v",
        "fes_de25_scanout_i2c_controller.v",
    )
    with constraints.open("a") as qsf:
        qsf.write('\nset_global_assignment -name HPS_INITIALIZATION "HPS FIRST"\n')
        qsf.write(
            "\n# FES HPS-first pure-FPGA splash video; zero fabric-to-HPS initiators.\n"
            "set_global_assignment -name IP_FILE fes_splash/sys_pll.ip\n"
            "set_global_assignment -name SDC_FILE fes_splash/clocks.sdc\n"
        )
        for name in rtl:
            qsf.write("set_global_assignment -name VERILOG_FILE fes_splash/" + name + "\n")

    inputs = json.loads((hps_output / "inputs.json").read_text())
    inputs.pop("base_revision", None)
    inputs.update(selected)
    inputs["f2sdram_master_profile"] = "splash-pure-fpga"
    inputs["allowed_hps_parameter_changes"] = {HPS_IP: SPLASH_HPS_PARAMETERS}
    inputs["splash"] = {
        "policy": POLICY,
        "hps_initialization": "HPS FIRST",
        "source_sha256": {name: sha(data) for name, data in files.items()},
        "vendor_source_sha256": {name: sha(data) for name, data in vendor.items()},
        "reviewed_pll_device_repair": pll_repair,
        "reviewed_hdmi_inputs": hdmi_receipt,
        "reviewed_debug_constraints": debug_constraints,
        "pixel_pll_parameters": display.pll_parameters(pll),
        "pixel_clock_hz": 74250000,
        "prepared_top_before_sha256": sha(original_top),
        "prepared_top_after_sha256": sha(top.read_bytes()),
        "ddr_scanout": False,
        "fabric_to_hps": [],
    }
    inputs["functional_snapshot_sha256"] = {path: sha(data) for path, data in sources.items()}
    inputs["prepared_splash_qsf_sha256"] = sha(constraints.read_bytes())
    (hps_output / "inputs.json").write_text(json.dumps(inputs, indent=2, sort_keys=True) + "\n")
    (output / "snapshot.json").write_text(
        json.dumps(
            {
                **selected,
                "source_sha256": inputs["functional_snapshot_sha256"],
                "vendor_archive_sha256": sha(archive_bytes),
                "hps_output": "hps",
            },
            indent=2,
            sort_keys=True,
        )
        + "\n"
    )
    return output, hps, display


def verify_splash_fabric(project: Path, hps) -> dict:
    """Prove the generated splash fabric has zero fabric-to-HPS initiators and matching HPS params."""
    sopc = project / "qsys_top/qsys_top.sopcinfo"
    tree = ET.parse(sopc)
    modules = tree.findall("module")
    for module in modules:
        name, kind = module.get("path", ""), module.get("kind", "")
        if (
            any(name == prefix or name.startswith(prefix + ".") for prefix in REMOVED_INSTANCES)
            or kind in REMOVED_KINDS
        ):
            raise ValueError("splash fabric retains a removed memory/debug instance: " + name)

    routes = [c for c in tree.findall("connection") if c.get("kind") == "avalon"]
    masters = {c.get("start") for c in routes}
    ingress = [c for c in routes if c.get("end", "").startswith("subsys_hps_agilex_hps.")]
    if (
        masters != MASTERS
        or len(ingress) != 1
        or (ingress[0].get("start"), ingress[0].get("end"))
        != ("subsys_hps_f2sdram_idle.axi4_man", "subsys_hps_agilex_hps.f2sdram")
        or int(ingress[0].findtext("parameter[@name='baseAddress']/value") or "-1", 0) != 0
    ):
        raise ValueError("splash fabric initiator/ingress inventory differs")

    idle_mods = [m for m in modules if m.get("path") == "subsys_hps.f2sdram_idle"]
    if (
        len(idle_mods) != 1
        or idle_mods[0].get("kind") != "fes_de25_f2sdram_idle"
        or idle_mods[0].get("version") != "1.0"
    ):
        raise ValueError("splash idle f2sdram terminator instance differs")

    idle_rtl = (project / "fes_splash/fes_de25_f2sdram_idle.v").read_text()
    for tie in (
        "assign man_arvalid = 1'b0;",
        "assign man_awvalid = 1'b0;",
        "assign man_wvalid = 1'b0;",
    ):
        if tie not in idle_rtl:
            raise ValueError("splash idle f2sdram terminator missing zero tie-off: " + tie)

    actual = hps.module_parameters(project / HPS_IP)
    if (
        actual.get("f2sdram_data_width") != "256"
        or any(actual.get(name) != values["after"] for name, values in SPLASH_HPS_PARAMETERS.items())
    ):
        raise ValueError("splash generated HPS parameters differ")

    native = [m for m in modules if m.get("path") == "subsys_hps.agilex_hps"]
    if len(native) != 1:
        raise ValueError("splash native HPS instance differs")
    definition = ET.fromstring(native[0].findtext("parameter[@name='componentDefinition']/value"))
    interfaces = [n.findtext("name", "") for n in definition.findall("boundary/interfaces/interface")]
    required_interfaces = {"f2sdram", "f2sdram_axi_clock", "f2sdram_axi_reset", "h2f_warm_reset_handshake"}
    if (
        any(
            name.startswith(("fpga2hps", "hps2fpga"))
            and not name.startswith("fpga2hps_interrupt")
            for name in interfaces
        )
        or not required_interfaces.issubset(interfaces)
    ):
        raise ValueError("splash disabled native ports/warm-reset/f2sdram interfaces differ")

    connections = {(c.get("kind"), c.get("start"), c.get("end")): c for c in tree.findall("connection")}
    for kind, start, end in (
        ("clock", "clk_100.out_clk", "subsys_hps_agilex_hps.f2sdram_axi_clock"),
        ("reset", "rst_in.out_reset", "subsys_hps_agilex_hps.f2sdram_axi_reset"),
        ("clock", "clk_100.out_clk", "subsys_hps_f2sdram_idle.clock"),
        ("reset", "rst_in.out_reset", "subsys_hps_f2sdram_idle.reset"),
    ):
        connection = connections.get((kind, start, end))
        if connection is None or (
            kind == "clock"
            and connection.findtext("parameter[@name='clockRateSysInfo']/value") != "100000000"
        ):
            raise ValueError("splash missing idle f2sdram clock/reset connections")

    top = project / "qsys_top/synth/qsys_top.v"
    source = re.sub(r"/\*.*?\*/|//[^\n]*", "", top.read_text(), flags=re.S)
    instances = re.findall(r"(?ms)^\t\w+ subsys_hps \(\n(.*?)^\t\);", source)
    if len(instances) != 1:
        raise ValueError("splash generated HPS parent differs")
    parent_ports = re.findall(r"\.(\w+)\s*\(", instances[0])
    allowed_f2sdram_prefixes = ("f2sdram_clk", "f2sdram_rst", "f2sdram_idle_clk", "f2sdram_idle_rst")
    if (
        any(
            name.startswith(("fpga2hps", "hps2fpga", "f2sdram_adapter"))
            or (name.startswith("f2sdram") and not name.startswith(allowed_f2sdram_prefixes))
            for name in parent_ports
        )
        or any(
            not any(name.startswith(prefix) for name in parent_ports)
            for prefix in allowed_f2sdram_prefixes
        )
    ):
        raise ValueError("splash generated parent bridge ports differ")

    return {
        "policy": POLICY,
        "initiator_endpoints": sorted(masters),
        "fabric_to_hps": [],
        "idle_f2sdram_terminator": "subsys_hps.f2sdram_idle",
        "removed_instances": list(REMOVED_INSTANCES),
        "disabled_bridges": ["f2s", "h2f"],
        "idle_bridges": ["f2sdram"],
        "f2sdram_data_width": 256,
        "f2sdram_smmu": True,
        "warm_reset_handshake": "enabled, acknowledgement inactive",
        "sopcinfo_sha256": hps.digest(sopc),
        "generated_parent_sha256": hps.digest(top),
        "hps_ip_sha256": hps.digest(project / HPS_IP),
    }


def generate(output: Path, hps, display, tool: Path, version: str) -> dict:
    directory = output / "hps"
    project = directory / "project"
    install = tool.parents[2]
    qsys = install / "qsys/bin/qsys-script"
    if not qsys.is_file() or not os.access(qsys, os.X_OK):
        raise ValueError("configured Quartus installation has no qsys/bin/qsys-script")
    (directory / "quartus-version.txt").write_text(version + "\n")
    hps.run_logged(
        [
            qsys,
            "--quartus-project=golden_top",
            "--search-path=custom_ip/**/*,fes_mailbox,fes_splash,$",
            "--script=integrate-mailbox.tcl",
        ],
        project,
        directory / "integration.log",
        env=os.environ.copy(),
    )
    canonical = {"after_integration": hps.canonical_parent_slaves(project)}
    generator = tool.with_name("quartus_ipgenerate")
    hps.run_logged(
        [generator, "--clear_ip_generation_dirs", hps.PROJECT],
        project,
        directory / "clear-generation.log",
    )
    hps.run_logged(
        [generator, "--generate_project_ip_files", "--synthesis=verilog", hps.PROJECT],
        project,
        directory / "ip-generation.log",
    )
    canonical["after_ip_generation"] = hps.canonical_parent_slaves(project)
    canonical["sub_ip_order"] = hps.canonical_sub_ip_order(project)

    inputs = json.loads((directory / "inputs.json").read_text())
    changes = {}
    for name, expected in inputs["vendor_hps_emif_parameters"].items():
        actual = hps.module_parameters(project / name)
        delta = {
            key: {"before": value, "after": actual.get(key)}
            for key, value in expected.items()
            if actual.get(key) != value
        }
        if delta:
            changes[name] = delta
    allowed = {HPS_IP: SPLASH_HPS_PARAMETERS}
    (directory / "hps-emif-parameter-review.json").write_text(
        json.dumps(
            {
                "changed_original_module_parameters": changes,
                "expected_original_module_parameter_changes": allowed,
                "boot_firmware_compatibility": "not-qualified",
            },
            indent=2,
            sort_keys=True,
        )
        + "\n"
    )
    if changes != allowed:
        raise ValueError("generation changed original HPS/EMIF parameters; retained review report")

    vendor = json.loads((directory / "vendor-inputs.json").read_text())
    for name, expected in vendor["source_sha256"].items():
        if name.startswith("software/") and hps.digest(project / name) != expected:
            raise ValueError("generation changed vendor boot data: " + name)

    actual_pll = display.pll_parameters((project / "fes_splash/sys_pll.ip").read_bytes())
    if actual_pll != inputs["splash"]["pixel_pll_parameters"]:
        raise ValueError("generation changed selected pixel PLL parameters")

    handoff = hps.verify_mailbox_handoff(project)
    handoff["splash_fabric"] = verify_splash_fabric(project, hps)
    handoff["canonical_parent_slaves"] = canonical
    handoff["splash"] = {"pixel_pll_parameters_unchanged": True, "ddr_scanout": False}
    (directory / "generation.json").write_text(json.dumps(handoff, indent=2, sort_keys=True) + "\n")
    return handoff


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("project", "generate", "build"))
    parser.add_argument("--vendor-archive", type=Path, required=True)
    parser.add_argument("--output", type=Path)
    parser.add_argument("--quartus-root", default=os.environ.get("QUARTUS_ROOTDIR", ""))
    args = parser.parse_args(argv)
    try:
        selected = identity()
        revision = selected.get("fes_revision") if args.action != "project" else None
        if args.action != "project" and not revision:
            raise ValueError("splash generation/build requires clean committed source")
        output, hps, display = prepare(args.vendor_archive, args.output, revision)
        print("DE25 splash project: " + str(output), flush=True)
        if args.action != "project":
            if identity() != selected:
                raise ValueError("source identity changed before IP generation")
            tool, version = hps.BOARD_BUILD.locate_quartus(args.quartus_root)
            generate(output, hps, display, tool, version)
            if args.action == "build":
                directory = output / "hps"
                artifact = hps.compile_project(directory, tool)
                expected_pll = json.loads((directory / "inputs.json").read_text())["splash"][
                    "pixel_pll_parameters"
                ]
                if (
                    display.pll_parameters((directory / "project/fes_splash/sys_pll.ip").read_bytes())
                    != expected_pll
                ):
                    raise ValueError("compile changed selected pixel PLL parameters")
                phases = hps.linux_configuration_artifacts(
                    directory, tool, artifact, hps_initialization="HPS FIRST"
                )
                handoff_bin = directory / "project/output_files/hps_bootloader_handoff.bin"
                if handoff_bin.is_file() and not handoff_bin.is_symlink():
                    phases["hps_bootloader_handoff_sha256"] = hps.digest(handoff_bin)
                (directory / "phase-artifacts.json").write_text(
                    json.dumps(phases, indent=2, sort_keys=True) + "\n"
                )
                print("Splash SOF: " + str(artifact), flush=True)
                print("Splash core.rbf: " + str(directory / "linux-boot.core.rbf"), flush=True)
        return 0
    except (OSError, ValueError, KeyError, zipfile.BadZipFile, subprocess.CalledProcessError) as error:
        parser.exit(1, "de25-splash: " + str(error) + "\n")


if __name__ == "__main__":
    raise SystemExit(main())
