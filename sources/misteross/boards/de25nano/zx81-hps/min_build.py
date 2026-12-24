#!/usr/bin/env python3
"""Stage, generate, verify, and compile the Option 2 minimal-scanout DE25 ZX81-family board."""
from __future__ import annotations

QUARTUS_NEEDS_VENDOR = "de25"
import importlib.util
import json
from pathlib import Path
import re
import subprocess
import types
import xml.etree.ElementTree as ET
import zipfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[4]
BOARD = "sources/misteross/boards/de25nano/"


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


legacy = load(HERE / "build.py", "de25_zx81_legacy_helpers")
machine_board = load(HERE.parent / "machine/board.py", "de25_zx81_machine_board")

sha = legacy.sha
identity = legacy.identity
replace_once = legacy.replace_once
MODEL_DEFINES = legacy.MODEL_DEFINES
model_macros = legacy.model_macros
standard_audio_paths = legacy.standard_audio_paths
standard_staged_sources = legacy.standard_staged_sources
retarget_ram = legacy.retarget_ram
retarget_tape = legacy.retarget_tape
core_source_path = legacy.core_source_path

COMPONENT_KIND = "fes_de25_zx81_min_standard"
WINDOW_MASTER = "subsys_periph_fes_scanout.win"
COMPONENT_SOURCES = (
    BOARD + "zx81-hps/fes_de25_zx81_min_standard.v",
    BOARD + "zx81-hps/fes_de25_zx81_min_standard_hw.tcl",
    BOARD + "zx81-hps/standard-min-clocks.sdc",
    BOARD + "zx81-hps/min_build.py",
    BOARD + "zx81-hps/fes_de25_computer.v",
    BOARD + "zx81-hps/tape_store.v",
    BOARD + "zx81-hps/generated/fes_de25_computer.vh",
    BOARD + "shared-rtl/fes_zx81_min_core.v",
    BOARD + "shared-rtl/fes_zx81_raw_capture.v",
    BOARD + "shared-rtl/fes_computer_mailbox.v",
    BOARD + "shared-rtl/fes_display_plane.v",
    BOARD + "shared-rtl/fes_menu_control.v",
    BOARD + "shared-rtl/fes_de25_raw_capture_dyn.v",
    "sources/misteross/cores/fes-zx81/rtl/zx81_machine.sv",
    BOARD + "shared-rtl/zx81_machine_clock.v",
    "sources/misteross/cores/fes-common/rtl/fes_display_cdc.v",
    "sources/misteross/cores/fes-common/generated/fes_computer.vh",
    "sources/misteross/cores/fes-common/generated/fes_application.vh",
    "sources/misteross/cores/fes-common/generated/fes_display_plane.vh",
    BOARD + "scanout/fes_de25_min_session_display.v",
    BOARD + "scanout/fes_de25_min_scanout.v",
    BOARD + "scanout/clocks_min.sdc",
    BOARD + "scanout/integrate_min.tcl",
    BOARD + "scanout/generated/fes_de25_scanout.vh",
    BOARD + "shared-rtl/fes_de25_hps_window_capture.v",
    BOARD + "shared-rtl/fes_de25_hps_window_control.v",
    "sources/misteross/cores/fes-common/rtl/fes_hps_ddr_guard.v",
    BOARD + "shared-rtl/generated/fes_de25_hps_window.vh",
    BOARD + "machine/board.py",
    BOARD + "zx81/build.py",
    BOARD + "zx81/firmware.py",
)


def _read_path(path, revision=None):
    return (ROOT / path).read_bytes() if revision is None else subprocess.check_output(
        ["git", "show", revision + ":" + path], cwd=ROOT)


def capture_standard(revision=None):
    """Source closure for the Option 2 ZX81-family component before board selection."""
    sources = legacy.capture(revision)
    paths = set(COMPONENT_SOURCES)
    paths |= {core_source_path(n) for n in (
        "zx81_keyboard.v", "zx81_tape_store.v", "zx81_dpram.v", "zx81_model.vh", "zx81_bus_pack.vh")}
    for path in sorted(paths):
        sources[path] = _read_path(path, revision)
    return sources


def capture_standard_board(revision=None):
    """Capture the complete Option 2 managed ZX81 machine, scanout, window, and audio closure."""
    source = _read_path(BOARD + "scanout/build.py", revision)
    scanout = types.ModuleType("standard_selected_scanout")
    scanout.__file__ = str(HERE.parent / "scanout/build.py")
    exec(compile(source, scanout.__file__, "exec"), scanout.__dict__)
    sources = scanout.capture(revision, minimal_scanout=True) | capture_standard(revision)
    for name in standard_audio_paths():
        sources[name] = _read_path(name, revision)
    return sources


def prepare_standard_component(output, revision=None, *, model="zx81"):
    """Stage the Option 2 ZX81 Qsys component and assembled OpenROM MIF."""
    if model not in MODEL_DEFINES:
        raise ValueError("unknown standard ZX81-family model: " + str(model))
    sources = capture_standard(revision)
    observed = identity() if revision is None else {}
    selected = {"fes_revision": revision, "source_classification": "committed"} if revision else {
        "base_revision": observed.get("fes_revision", observed.get("base_revision")),
        "source_classification": "working-copy-diagnostic"}
    output = Path(output).resolve()
    output.mkdir(parents=True, exist_ok=False)
    snapshot = output / "functional-source"
    for name, data in sources.items():
        path = snapshot / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)
    retained = load(snapshot / BOARD / "zx81-hps/build.py", "standard_retained_computer")
    core = "sources/misteross/cores/fes-zx81/rtl/"
    common = "sources/misteross/cores/fes-common/"

    def core_data(name):
        return sources[core_source_path(name)]

    files = {name: sources[BOARD + "zx81-hps/" + name] for name in (
        "fes_de25_zx81_min_standard.v", "fes_de25_zx81_min_standard_hw.tcl", "fes_de25_computer.v")}
    files.update({name: core_data(name) for name in (
        "zx81_machine.sv", "zx81_machine_clock.v", "zx81_keyboard.v", "zx81_model.vh", "zx81_bus_pack.vh")})
    files.update({name: sources[BOARD + "shared-rtl/" + name] for name in (
        "fes_zx81_min_core.v", "fes_zx81_raw_capture.v", "fes_de25_hps_window_capture.v",
        "fes_computer_mailbox.v", "fes_display_plane.v", "fes_menu_control.v", "fes_de25_raw_capture_dyn.v")})
    files["fes_display_cdc.v"] = sources[common + "rtl/fes_display_cdc.v"]
    files["fes_hps_ddr_guard.v"] = sources[common + "rtl/fes_hps_ddr_guard.v"]
    for name in ("fes_z80_alu", "fes_z80_engine", "fes_z80_bus", "fes_z80_nmos"):
        files[name + ".sv"] = sources[common + "rtl/z80/" + name + ".sv"]
    for name in ("fes_computer.vh", "fes_application.vh", "fes_display_plane.vh"):
        files["generated/" + name] = sources[common + "generated/" + name]
    files["generated/fes_de25_computer.vh"] = sources[BOARD + "zx81-hps/generated/fes_de25_computer.vh"]
    for name in ("fes_de25_min_session_display.v", "fes_de25_min_scanout.v", "generated/fes_de25_scanout.vh"):
        files[name] = sources[BOARD + "scanout/" + name]
    for name in ("fes_de25_hps_window_control.v", "generated/fes_de25_hps_window.vh"):
        files[name] = sources[BOARD + "shared-rtl/" + name]

    repairs = {}
    if core_data("zx81_machine.sv").count(b".address_a({1'b0, rom_address}),") != 1:
        raise ValueError("standard ZX81 reachable firmware window changed")
    if core + "zx8x.mif" in sources:
        files["zx8x.mif"], repairs["zx8x.mif"] = retained.complete_standard_firmware(
            sources[core + "zx8x.mif"], core_data("zx81_machine.sv"))
    else:
        firmware = load(snapshot / BOARD / "zx81/firmware.py", "standard_selected_firmware")
        generated, repairs["zx8x.mif"] = firmware.generate(sources, output / "firmware", model)
        files.update(generated)
    files["zx81_dpram_de25.v"], repairs["zx81_dpram_de25.v"] = retained.retarget_ram(core_data("zx81_dpram.v"))
    files["zx81_tape_store_de25.v"], repairs["zx81_tape_store_de25.v"] = retained.retarget_tape(core_data("zx81_tape_store.v"))

    component = output / "component"
    for name, data in files.items():
        path = component / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)
    record = {**selected, "model": model, "scope": "standard-Qsys-component-only", "hardware_acceptance": False,
              "sources": {name: sha(data) for name, data in sorted(sources.items())},
              "files": {name: sha(data) for name, data in sorted(files.items())}, "derivations": repairs}
    (output / "component-inputs.json").write_text(json.dumps(record, indent=2, sort_keys=True) + "\n")
    return component


def prepare_standard_board(archive, output, revision=None, *, package_build_id=None,
                           expansion_socket=False, model="zx81"):
    """Select the Option 2 minimal-scanout ZX81 machine in the managed GHRD."""
    if type(expansion_socket) is not bool:
        raise ValueError("standard expansion selection must be boolean")
    if expansion_socket:
        raise ValueError("Option 2 minimal-scanout ZX81 does not support static expansion; use zx81-hps/build.py")
    if model not in MODEL_DEFINES:
        raise ValueError("unknown standard ZX81-family model: " + str(model))
    if package_build_id is not None and (not revision or not isinstance(package_build_id, str) or
            not re.fullmatch(r"[0-9a-f]{32}", package_build_id) or package_build_id == "0" * 32):
        raise ValueError("standard package identity requires committed source and a nonzero 128-bit ID")
    sources = capture_standard_board(revision)
    scanout = types.ModuleType("standard_selected_scanout")
    scanout.__file__ = str(HERE.parent / "scanout/build.py")
    exec(compile(sources[BOARD + "scanout/build.py"], scanout.__file__, "exec"), scanout.__dict__)
    paths = standard_audio_paths()
    build_id = package_build_id or sha(json.dumps(
        {"sources": {name: sha(data) for name, data in sorted(sources.items())},
         "minimal_scanout": True, "model": model}, sort_keys=True).encode())[:32]
    scanout.capture = lambda revision=None, *, minimal_scanout=False, dreamcast_minimal_sdc=False: sources.copy()
    observed = identity() if revision is None else {}
    selected_revision = revision or observed.get("base_revision", observed.get("fes_revision"))
    output, combined, hps, display = scanout.prepare(
        archive, output, selected_revision,
        hps_first=True, linux_dma=True, package_build_id=build_id,
        window=True, minimal_scanout=True)
    directory = output / "combined/hps"
    project = directory / "project"
    local = project / "fes_mailbox"
    inputs_path = directory / "inputs.json"
    inputs = json.loads(inputs_path.read_text())

    # Separate first-lock physical reset from protocol enable on fes_de25_scanout_board
    # so LNT-30010 is structurally avoided (identical to fes.menu and Dreamcast).
    out_reset_mod = load(HERE.parent / "scanout/output_reset.py", "zx81_min_output_reset")
    board_v = local / "fes_de25_scanout_board.v"
    board_v.write_text(out_reset_mod.separate_scanout_reset(board_v.read_text()))
    inputs["scanout"]["source_sha256"][board_v.name] = hps.digest(board_v)
    inputs["scanout"]["split_first_lock"] = True

    component = prepare_standard_component(output / "standard-component", revision, model=model)
    for path in component.rglob("*"):
        if path.is_file():
            target = local / path.relative_to(component)
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(path.read_bytes())
    (local / "standard-clocks.sdc").write_bytes(sources[BOARD + "zx81-hps/standard-min-clocks.sdc"])
    for stale_tcl in ("fes_de25_scanout_hw.tcl", "fes_de25_min_scanout_hw.tcl"):
        if (local / stale_tcl).exists():
            (local / stale_tcl).unlink()

    win_offset = machine_board.window_offset(sources)
    script_path = project / "integrate-mailbox.tcl"
    script = script_path.read_text()
    for before, after in (
        ("add_instance fes_scanout fes_de25_min_scanout 1.0",
         f"add_instance fes_scanout {COMPONENT_KIND} 1.0"),
        ("add_connection periph_clk.out_clk fes_scanout.clk_sys",
         "add_connection periph_clk.out_clk fes_scanout.clk_sys\n"
         "add_connection periph_rst_in.out_reset fes_scanout.system_reset\n"
         "add_connection pb_cpu_0.m0 fes_scanout.computer\n"
         "set_connection_parameter_value pb_cpu_0.m0/fes_scanout.computer baseAddress 0x10300\n"
         "add_connection pb_cpu_0.m0 fes_scanout.window\n"
         f"set_connection_parameter_value pb_cpu_0.m0/fes_scanout.window baseAddress {win_offset:#x}"),
    ):
        script = replace_once(script, before, after)

    periph_anchor = ("add_interface fes_scanout_mem avalon start\n"
                     "set_interface_property fes_scanout_mem EXPORT_OF fes_scanout.avm")
    periph_exports = (
        "add_interface fes_scanout_audio conduit end\n"
        "set_interface_property fes_scanout_audio EXPORT_OF fes_scanout.audio\n"
        "add_interface fes_win_mem avalon start\n"
        "set_interface_property fes_win_mem EXPORT_OF fes_scanout.win\n"
    )
    script = replace_once(script, periph_anchor, periph_exports + periph_anchor)

    top_anchor = ("add_interface fes_scanout_ready conduit end\n"
                  "set_interface_property fes_scanout_ready EXPORT_OF subsys_periph.fes_scanout_ready\n")
    top_exports = ("add_interface fes_scanout_audio conduit end\n"
                   "set_interface_property fes_scanout_audio EXPORT_OF subsys_periph.fes_scanout_audio\n")
    script = replace_once(script, top_anchor, top_anchor + top_exports)
    top_save = "save_system " + hps.tcl_word(project / "qsys_top.qsys") + "\n"
    script = replace_once(script, top_save, machine_board.WINDOW_TOP + top_save)
    script_path.write_text(script)

    top_path = project / "golden_top.v"
    top = machine_board.connect_window_reset(top_path.read_text())
    for pin in ("HDMI_MCLK", "HDMI_SCLK", "HDMI_LRCLK", "HDMI_I2S"):
        top = replace_once(top, f".{pin}({pin})", f".{pin}()")
    top = replace_once(top, "qsys_top soc_inst (", """wire [15:0] standard_audio_sample;
wire standard_exec_reset;
fes_de25_audio fes_audio_inst (
  .CLOCK1_50(CLOCK1_50), .source_clk(system_clk_100_internal),
  .reset_n(top_reset_n), .hold(standard_exec_reset || scanout_clock_fault),
  .left_sample(standard_audio_sample), .right_sample(standard_audio_sample), .locked(),
  .HDMI_MCLK(HDMI_MCLK), .HDMI_SCLK(HDMI_SCLK),
  .HDMI_LRCLK(HDMI_LRCLK), .HDMI_I2S(HDMI_I2S)
);
qsys_top soc_inst (
.fes_scanout_audio_sample(standard_audio_sample), .fes_scanout_audio_reset(standard_exec_reset),""")
    top_path.write_text(top)

    with zipfile.ZipFile(archive) as package:
        name = "Demonstration/FPGA/HDMI_ASx4/av_pll.ip"
        if package.namelist().count(name) != 1:
            raise ValueError("missing/duplicate stock audio PLL")
        original = package.read(name)
    parameters = display.pll_parameters(original)
    if any(parameters.get(key) != value for key, value in {
        "gui_reference_clock_frequency": "50.0", "gui_output_clock_frequency0": "12.288",
        "gui_number_of_clocks": "1", "gui_use_locked": "true", "gui_phase_shift0": "0.0",
        "gui_duty_cycle0": "50.0", "system_info_device_component": "A5EB013BB23BE4SR1"}.items()):
        raise ValueError("stock audio PLL contract changed")
    before_dev = b"<ipxact:value>A5EB013BB23BE4SR1</ipxact:value>"
    if original.count(before_dev) != 2:
        raise ValueError("stock audio PLL device metadata changed")
    audio_pll = original.replace(before_dev, b"<ipxact:value>A5EB013BB23BE4SCS</ipxact:value>")
    (local / "av_pll.ip").write_bytes(audio_pll)
    for name in paths:
        (local / Path(name).name).write_bytes(sources[name])

    qsf_path = project / "golden_top.qsf"
    qsf = replace_once(qsf_path.read_text(),
        "set_global_assignment -name SDC_FILE fes_mailbox/clocks.sdc\n",
        "set_global_assignment -name SDC_FILE fes_mailbox/standard-clocks.sdc\n")
    qsf += "\nset_global_assignment -name IP_FILE fes_mailbox/av_pll.ip\n"
    if re.search(r"(?m)^\s*set_global_assignment\s+-name\s+VERILOG_MACRO\s+.*QUARTUS", qsf):
        raise ValueError("upstream already selects the Quartus RAM branch; review before overriding")
    qsf += "set_global_assignment -name VERILOG_MACRO QUARTUS=1\n"
    if model_macros(qsf):
        raise ValueError("upstream already selects a ZX81-family model; review before overriding")
    if MODEL_DEFINES[model]:
        qsf += f"set_global_assignment -name VERILOG_MACRO {MODEL_DEFINES[model]}=1\n"
    (project / "zx8x.mif").write_bytes((component / "zx8x.mif").read_bytes())
    for name in paths:
        qsf += "set_global_assignment -name VERILOG_FILE fes_mailbox/" + Path(name).name + "\n"
    if (not re.search(r"set_location_assignment\s+PIN_V16\s+-to\s+CLOCK1_50\s*$", qsf, re.M) or
            not re.search(r'set_instance_assignment -name IO_STANDARD "3.3-V LVCMOS" -to CLOCK1_50\s*$', qsf, re.M)):
        raise ValueError("GHRD CLOCK1_50 does not match the stock audio reference")
    qsf_path.write_text(qsf)

    if revision is None:
        inputs.pop("fes_revision", None)
        inputs.update(base_revision=selected_revision, source_classification="working-copy-diagnostic")
    # The Option 2 window master runs on clk_sys (periph_clk), directly connecting
    # subsys_periph_fes_scanout.win to subsys_hps.f2sdram_adapter_axi4_sub without fes_win_cdc.
    inputs["scanout"]["linux_dma"]["window_master"] = WINDOW_MASTER
    inputs["scanout"]["window_bridge"] = "direct clk_sys subsys_periph_fes_scanout.win -> f2sdram_adapter"
    inputs["scanout"]["build_identity_scheme"] = (
        "canonical-standard-computer-v2" if package_build_id else "standard-board-integration-source-profile")
    inputs["standard_zx81"] = {
        "build_id": build_id,
        "expansion_socket": False,
        "minimal_scanout": True,
        "model": model,
        "computer_offset": 0x10300,
        "window_offset": win_offset,
        "max_additional_latency": machine_board.WINDOW_MAX_ADDITIONAL_LATENCY,
        "scope": "standard-core-board-integration",
        "runtime_admission": "not-qualified",
        "standard_sdc_sha256": sha((local / "standard-clocks.sdc").read_bytes()),
        "audio_pll": {
            "vendor_sha256": sha(original),
            "derived_sha256": sha(audio_pll),
            "parameters": display.pll_parameters(audio_pll),
        },
        "staged_source_sha256": standard_staged_sources(project),
        "firmware_sha256": sha((project / "zx8x.mif").read_bytes()),
    }
    inputs["scanout"]["compiled_top_sha256"] = sha(top_path.read_bytes())
    inputs["scanout"]["rendered_integration_sha256"] = sha(script_path.read_bytes())
    inputs_path.write_text(json.dumps(inputs, indent=2, sort_keys=True) + "\n")

    snapshot_path = output / "snapshot.json"
    snapshot_record = json.loads(snapshot_path.read_text())
    if revision is None:
        snapshot_record.pop("fes_revision", None)
        snapshot_record.update(base_revision=selected_revision, source_classification="working-copy-diagnostic")
    snapshot_record["standard_zx81"] = inputs["standard_zx81"]
    snapshot_path.write_text(json.dumps(snapshot_record, indent=2, sort_keys=True) + "\n")
    return output, scanout, combined, hps, display


def generate_standard_board(output, scanout, combined, hps, display, tool, version):
    """Generate the Option 2 GHRD and verify scanout, computer, and direct window paths."""
    directory = output / "combined/hps"
    inputs = json.loads((directory / "inputs.json").read_text())
    if inputs.get("source_classification") != "committed" or not inputs.get("fes_revision"):
        raise ValueError("standard board generation requires committed source")
    qsf = (directory / "project/golden_top.qsf").read_text()
    if qsf.count("set_global_assignment -name VERILOG_MACRO QUARTUS=1\n") != 1:
        raise ValueError("standard board requires the selected Quartus/M20K memory branch")
    if (qsf.count("set_global_assignment -name SDC_FILE fes_mailbox/standard-clocks.sdc\n") != 1 or
            sha((directory / "project/fes_mailbox/standard-clocks.sdc").read_bytes()) !=
            inputs["standard_zx81"]["standard_sdc_sha256"]):
        raise ValueError("standard board timing source selection differs")
    combined.generate(output / "combined", hps, display, tool, version)
    scanout.repair_generated_reset_timing(directory)
    generation_path = directory / "generation.json"
    generation = json.loads(generation_path.read_text())
    generation["standard_zx81"] = verify_standard_board(output, scanout, hps, display)
    generation_path.write_text(json.dumps(generation, indent=2, sort_keys=True) + "\n")


def _verify_direct_window_managed_fabric_and_dma(directory, hps, inputs):
    project = directory / "project"
    dma = load(directory / "project/fes_mailbox/linux_dma.py", "zx81_min_linux_dma")
    tree = ET.parse(project / "qsys_top/qsys_top.sopcinfo")
    modules = {m.get("path"): m for m in tree.findall("module")}
    for module in modules.values():
        name, kind = module.get("path") or "", module.get("kind") or ""
        if (any(name == prefix or name.startswith(prefix + ".") for prefix in dma.REMOVED_INSTANCES) or
                kind in ("altera_jtag_avalon_master", "altera_ace5lite_cache_coherency_translator",
                         "intel_onchip_memory", "mm_ccb")):
            raise ValueError("Option 2 managed fabric retains forbidden instance or CDC bridge: " + name)
    routes = [c for c in tree.findall("connection") if c.get("kind") == "avalon"]
    masters = {c.get("start") for c in routes}
    expected_masters = set(dma.MANAGED_MASTERS_MINIMAL) | {WINDOW_MASTER}
    if masters != expected_masters:
        raise ValueError("Option 2 managed fabric initiator inventory differs: " + repr(sorted(masters)))
    ingress = [(c.get("start"), c.get("end")) for c in routes
               if (c.get("end") or "").startswith("subsys_hps_agilex_hps.")]
    if ingress != [("subsys_hps_f2sdram_adapter.axi4_man", "subsys_hps_agilex_hps.f2sdram")]:
        raise ValueError("Option 2 managed fabric has an unexpected path into HPS")
    qsys_top = project / "qsys_top/synth/qsys_top.v"
    if dma._managed_parent(qsys_top.read_bytes()):
        raise ValueError("Option 2 generated parent retains unused F2H/H2F ports")
    win_offset = inputs["standard_zx81"]["window_offset"]
    scan_offset = inputs["scanout"]["peripheral_offset"]
    for start, end, addr in (
        ("subsys_hps_agilex_hps.lwhps2fpga", "subsys_periph_pb_cpu_0.s0", 0),
        ("subsys_periph_pb_cpu_0.m0", "subsys_periph_fes_scanout_guard.avs", scan_offset),
        ("subsys_periph_fes_scanout_guard.avm", "subsys_periph_fes_scanout.avs", 0),
        ("subsys_periph_pb_cpu_0.m0", "subsys_periph_fes_scanout.computer", 0x10300),
        ("subsys_periph_pb_cpu_0.m0", "subsys_periph_fes_scanout.window", win_offset),
    ):
        matches = [c for c in routes if c.get("end") == end]
        if (len(matches) != 1 or matches[0].get("start") != start or
                int(matches[0].findtext("parameter[@name='baseAddress']/value") or "-1", 0) != addr):
            raise ValueError("Option 2 control route differs: " + end)
    _, probe = hps.verify_memory_handoff(project, inputs)
    profile = inputs["scanout"]["linux_dma"]
    if (profile.get("master_ownership") != "scanout+window" or profile.get("window_master") != WINDOW_MASTER or
            hps.digest(project / dma.ADAPTER) != profile.get("derived_sha256")):
        raise ValueError("Option 2 linux_dma window profile or derived adapter mismatch")
    hps_params = hps.module_parameters(project / dma.HPS_IP)
    if (hps_params.get("f2sdram_SMMU") != "true" or hps_params.get("f2sdram_data_width") != "128" or
            any(hps_params.get(name) != "0" for name in dma.DISABLED_HPS_PARAMETERS) or
            hps.module_parameters(project / dma.ADAPTER_IP).get("DATA_WIDTH") != "128"):
        raise ValueError("Option 2 generated F2SDRAM hard bridge/adapter configuration differs")
    for mod_path, iface, fields in (
        ("subsys_hps.f2sdram_adapter", "axi4_man",
         {"readIssuingCapability": "16", "combinedIssuingCapability": "16", "writeIssuingCapability": "16"}),
        ("subsys_hps.f2sdram_adapter", "axi4_sub",
         {"readAcceptanceCapability": "16", "combinedAcceptanceCapability": "16", "writeAcceptanceCapability": "16"}),
        ("subsys_hps.agilex_hps", "f2sdram",
         {"readAcceptanceCapability": "16", "combinedAcceptanceCapability": "16", "writeAcceptanceCapability": "16"}),
    ):
        selected = modules[mod_path].find("interface[@name='" + iface + "']")
        if selected is None or any(
            len(selected.findall("parameter[@name='" + k + "']/value")) != 1 or
            selected.findtext("parameter[@name='" + k + "']/value") != v
            for k, v in fields.items()
        ):
            raise ValueError("Option 2 AXI transaction capability differs: " + mod_path + "." + iface)
    definition = (project / "fes_mailbox/generated/fes_de25_scanout.vh").read_text()
    word = (dma.constant(definition, "SMMU_STREAM_ID") << dma.constant(definition, "SMMU_SID_SHIFT")) | 0xe0
    qip_dir = project / "hps_subsys/ip/hps_subsys/f2sdram_adapter"
    refs = re.findall(r'-name (?:VERILOG_FILE|SYSTEMVERILOG_FILE) \[file join \$::quartus\(qip_path\) "([^"\n]+)"\]',
                      (qip_dir / "f2sdram_adapter.qip").read_text())
    matched_hdl = [qip_dir / r for r in refs if (qip_dir / r).is_file() and all(
        re.search(rf"assign man_{ch}user\s*=\s*25'h{word:07x}\s*;", (qip_dir / r).read_text()) for ch in ("ar", "aw"))]
    if len(matched_hdl) != 1 or not (
        re.search(r"assign man_arid\s*=\s*5'd0\s*;", matched_hdl[0].read_text()) and
        re.search(r"assign sub_rid\s*=\s*read_id_fifo\[read_head\]\s*;", matched_hdl[0].read_text())
    ):
        raise ValueError("Option 2 generated adapter missing nonsecure SMMU SID or ordered read IDs")
    return {
        "policy": dma.MANAGED_FABRIC,
        "initiator_endpoints": sorted(masters),
        "peripheral_slave_map": probe["peripheral_slave_map"],
        "retired_debug_constraints": dma.verify_managed_debug_constraints(project),
        "address_user_word": word,
        "scope": "direct-clk_sys-scanout+window",
    }


def _verify_option2_window_reset(project, modules, connections):
    for module in ("subsys_hps", "subsys_hps.agilex_hps"):
        interfaces = modules[module].findall("interface[@name='h2f_reset'][@kind='reset_source']")
        if len(interfaces) != 1 or [
            (p.findtext("role"), p.findtext("direction"), p.findtext("width"))
            for p in interfaces[0].findall("port")
        ] != [("reset", "Output", "1")]:
            raise ValueError("generated HPS reset output differs: " + module)
    generated = (project / "qsys_top/synth/qsys_top.v").read_text()
    if len(re.findall(r"\.h2f_reset_reset\s*\(h2f_reset_reset\)", generated)) != 1:
        raise ValueError("generated parent does not pass the HPS reset through")
    top = (project / "golden_top.v").read_text()
    if any(top.count(fragment) != 1 for fragment in (
        machine_board.WINDOW_RESET_SOURCE,
        ".h2f_reset_reset                           (hps_reset),",
        ".ninit_done (fabric_reset_requested)",
        ".reset_reset_n                             (top_reset_n),",
        ".fes_scanout_reset_reset_n (scanout_reset_n)",
        ".system_clk(system_clk_100_internal), .top_reset_n(top_reset_n)",
        ".pixel_clk(scanout_pixel_clk), .scanout_reset_n(scanout_reset_n)",
    )):
        raise ValueError("window reset is disconnected from the generated board top")
    scanout_board = (project / "fes_mailbox/fes_de25_scanout_board.v").read_text()
    if ("always @(posedge system_clk or negedge top_reset_n)" not in scanout_board or
            "assign scanout_reset_n = scanout_release;" not in scanout_board):
        raise ValueError("split first-lock scanout release missing on fes_de25_scanout_board.v")
    for start, end in (
        ("rst_in.out_reset", "subsys_periph_periph_rst_in.in_reset"),
        ("subsys_periph_periph_rst_in.out_reset", "subsys_periph_fes_scanout.system_reset"),
        ("rst_in.out_reset", "subsys_hps_f2sdram_adapter.reset"),
        ("rst_in.out_reset", "subsys_hps_agilex_hps.f2sdram_axi_reset"),
        ("fes_scanout_top_reset.out_reset", "subsys_periph_fes_scanout_system_reset.in_reset"),
        ("subsys_periph_fes_scanout_system_reset.out_reset", "subsys_periph_fes_scanout.reset"),
        ("fes_scanout_top_reset.out_reset", "subsys_periph_fes_scanout_pixel_reset.in_reset"),
        ("subsys_periph_fes_scanout_pixel_reset.out_reset", "subsys_periph_fes_scanout.pixel_reset"),
    ):
        if ("reset", start, end) not in connections:
            raise ValueError("generated Option 2 reset path differs: " + end)
    return "HPS Reset Manager -> top_reset_n -> single clk_sys system_reset; split scanout_release -> synchronous scanout_reset_n"


def verify_standard_board(output, scanout, hps, display, *, expected_expansion_socket=False):
    directory = output / "combined/hps"
    inputs = json.loads((directory / "inputs.json").read_text())
    project = directory / "project"
    selected = inputs["standard_zx81"]
    if (type(expected_expansion_socket) is not bool or expected_expansion_socket or
            selected.get("expansion_socket") is not False or selected.get("minimal_scanout") is not True):
        raise ValueError("Option 2 ZX81 standard core recipe selection mismatch")
    define = MODEL_DEFINES.get(selected.get("model"), False)
    if define is False or model_macros((project / "golden_top.qsf").read_text()) != ([define] if define else []):
        raise ValueError("standard core model selection differs from the selected recipe")
    if (inputs["scanout"]["build_id"] != selected["build_id"] or
            sha((project / "golden_top.v").read_bytes()) != inputs["scanout"]["compiled_top_sha256"] or
            sha((project / "integrate-mailbox.tcl").read_bytes()) != inputs["scanout"]["rendered_integration_sha256"] or
            sha((project / "zx8x.mif").read_bytes()) != selected["firmware_sha256"]):
        raise ValueError("standard compiled top, integration, identity or firmware changed")
    if standard_staged_sources(project) != selected["staged_source_sha256"]:
        raise ValueError("standard staged source inventory/content changed")
    if display.pll_parameters((project / "fes_combined/sys_pll.ip").read_bytes()) != inputs["combined_display"]["pixel_pll_parameters"]:
        raise ValueError("standard pixel PLL parameters changed")

    tree = ET.parse(project / "qsys_top/qsys_top.sopcinfo")
    modules = {m.get("path"): m for m in tree.findall("module")}
    endpoint = modules.get("subsys_periph.fes_scanout")
    if endpoint is None or endpoint.get("kind") != COMPONENT_KIND or endpoint.get("version") != "1.0":
        raise ValueError("generated Option 2 ZX81 component differs")
    if hps.component_ports(endpoint, "ready") != {"export": ("Input", 1), "stream_ready": ("Input", 1)}:
        raise ValueError("generated standard transport/presentation readiness differs")
    build_identity = scanout.endpoint_build_identity(project, endpoint, hps, selected["build_id"])

    for interface, bits in (("computer", 5), ("window", 6), ("avs", 7)):
        expected = {"address": ("Input", bits), "read": ("Input", 1), "write": ("Input", 1),
                    "byteenable": ("Input", 4), "writedata": ("Input", 32), "waitrequest": ("Output", 1),
                    "readdata": ("Output", 32), "readdatavalid": ("Output", 1),
                    "writeresponsevalid": ("Output", 1), "response": ("Output", 2)}
        if hps.component_ports(endpoint, interface) != expected:
            raise ValueError("generated standard core slave differs: " + interface)

    expected_avm = {"address": ("Output", 32), "burstcount": ("Output", 7), "read": ("Output", 1),
                    "byteenable": ("Output", 16), "waitrequest": ("Input", 1), "readdata": ("Input", 128),
                    "readdatavalid": ("Input", 1), "response": ("Input", 2)}
    if hps.component_ports(endpoint, "avm") != expected_avm:
        raise ValueError("generated standard read-only master differs")

    expected_win = {"address": ("Output", 32), "burstcount": ("Output", 8), "read": ("Output", 1),
                    "write": ("Output", 1), "writedata": ("Output", 128), "byteenable": ("Output", 16),
                    "waitrequest": ("Input", 1), "readdata": ("Input", 128), "readdatavalid": ("Input", 1),
                    "writeresponsevalid": ("Input", 1), "response": ("Input", 2)}
    if hps.component_ports(endpoint, "win") != expected_win:
        raise ValueError("generated Option 2 window master differs")

    connections = {(c.get("kind"), c.get("start"), c.get("end")): c for c in tree.findall("connection")}
    for kind, start, end, value in (
        ("clock", "subsys_periph_periph_clk.out_clk", "subsys_periph_fes_scanout.clk_sys", 100000000),
        ("clock", "subsys_periph_fes_pixel_clk.out_clk", "subsys_periph_fes_scanout.pixel_clk", 74250000),
        ("avalon", "subsys_periph_pb_cpu_0.m0", "subsys_periph_fes_scanout.computer", 0x10300),
        ("avalon", "subsys_periph_pb_cpu_0.m0", "subsys_periph_fes_scanout.window", selected["window_offset"]),
    ):
        connection = connections.get((kind, start, end))
        parameter = "clockRateSysInfo" if kind == "clock" else "baseAddress"
        if connection is None or int(connection.findtext("parameter[@name='" + parameter + "']/value"), 0) != value:
            raise ValueError("generated standard core route differs: " + end)

    endpoint_parameters, _ = scanout.referenced_parameters(project, endpoint, hps)
    scanout.require_parameters(endpoint_parameters, {"FIRMWARE_INIT": "zx8x.mif"}, "standard core")
    actual_audio = display.pll_parameters((project / "fes_mailbox/av_pll.ip").read_bytes())
    if actual_audio != selected["audio_pll"]["parameters"]:
        raise ValueError("generation changed the selected stock audio PLL")

    return {
        "build_identity": build_identity,
        "standard_sdc_sha256": selected["standard_sdc_sha256"],
        "computer_offset": 0x10300,
        "window_offset": selected["window_offset"],
        "minimal_scanout": True,
        "managed_fabric": _verify_direct_window_managed_fabric_and_dma(directory, hps, inputs),
        "window_latency": machine_board.verify_window_latency(project),
        "window_reset": _verify_option2_window_reset(project, modules, connections),
        "reset_timing": scanout.verify_generated_reset_timing(directory),
        "hdmi_inputs": scanout.verify_hdmi_inputs(project, inputs, hps),
        "audio_pll_parameters_unchanged": True,
        "scope": "whole-GHRD-IP-generation",
        "fit_and_timing": "not-run",
        "hardware_acceptance": "not-run",
    }


def compile_standard_board(output, scanout, hps, display, tool):
    """Compile the Option 2 ZX81 design and retain Linux phase artifacts."""
    directory = output / "combined/hps"
    expected = json.loads((directory / "generation.json").read_text())["standard_zx81"]

    def verify():
        if verify_standard_board(output, scanout, hps, display) != expected:
            raise ValueError("standard source/topology changed after generation")

    verify()
    artifact = hps.compile_project(directory, tool)
    verify()
    artifacts = hps.linux_configuration_artifacts(directory, tool, artifact, hps_initialization="HPS FIRST")
    record = {
        "format": 1,
        "classification": "unadmitted-HPS-first-standard-computer",
        "inputs_sha256": hps.digest(directory / "inputs.json"),
        "generation_sha256": hps.digest(directory / "generation.json"),
        "build_id": json.loads((directory / "inputs.json").read_text())["standard_zx81"]["build_id"],
        **artifacts,
        "production_admission": False,
        "hardware_acceptance": False,
    }
    (directory / "linux-programming.json").write_text(json.dumps(record, indent=2, sort_keys=True) + "\n")
    verify()
    return artifact
