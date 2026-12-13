#!/usr/bin/env python3
"""Integrate the dual fractional-clock synthesis test into the managed DE25 GHRD."""

QUARTUS_NEEDS_VENDOR = "de25"
from pathlib import Path
import argparse
import hashlib
import importlib.util
import json
import os
import re
import subprocess
import sys
import types
import zipfile

HERE = Path(__file__).resolve().parent
BOARD_DIR = HERE.parent
ROOT = HERE.parents[4]
BOARD = "sources/misteross/boards/de25nano/"
COMMON = "sources/misteross/cores/fes-common/"
CLOCK_RTL = COMMON + "rtl/clock/"
NAME = "Clock Test"
DIRECTORY = "clktest"
CORE_ID = "fes.clktest"
COMPONENT = "fes_de25_clktest_standard"
ENDPOINT = "soc_inst|subsys_periph|fes_scanout|fes_scanout"
OFFSET = 0x10300
TELEMETRY_OFFSET = 0x10400
MACHINE_HZ = 51000000
AUDIO_HZ = 12289157
PARENT_SHA256 = "f6fc828b7f4bc439c9fa2e398dbc898b4d1fd72ac0dd0be049c967a716ddf1c7"

COMPONENT_VERILOG = (
    BOARD + "clktest/fes_de25_clktest_standard.v",
    BOARD + "clktest/fes_de25_clktest_video.v",
    CLOCK_RTL + "fes_clock_measure.v",
    COMMON + "rtl/fes_video_720p.v",
    "sources/misteross/cores/fes-ramtest/rtl/ram_font.v",
    COMMON + "rtl/fes_display_cdc.v",
    BOARD + "scanout/fes_de25_scanout.v",
    BOARD + "shared-rtl/fes_gp_crossing.v",
    BOARD + "shared-rtl/fes_menu_video.v",
)
COMPONENT_SV = (
    BOARD + "shared-rtl/fes_computer_mailbox.v",
    BOARD + "scanout/fes_de25_session_display.v",
    BOARD + "shared-rtl/fes_display_plane.v",
    BOARD + "shared-rtl/fes_menu_control.v",
)
COMPONENT_HEADERS = (
    COMMON + "generated/fes_computer.vh",
    COMMON + "generated/fes_application.vh",
    COMMON + "generated/fes_display_plane.vh",
    BOARD + "scanout/generated/fes_de25_scanout.vh",
    BOARD + "zx81-hps/generated/fes_de25_computer.vh",
)
TOP_WRAP_VERILOG = (
    BOARD + "clktest/fes_de25_clktest_pll_wrap.v",
    CLOCK_RTL + "fes_clock_cascade_ctrl.v",
    CLOCK_RTL + "fes_dps_frac_stepper.v",
    CLOCK_RTL + "fes_dps_hvio_avl.v",
    BOARD + "shared-rtl/fes_de25_machine_audio.v",
    COMMON + "rtl/fes_audio_output.v",
    COMMON + "rtl/fes_audio_i2s.v",
)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def replace_once(source, before, after):
    if source.count(before) != 1:
        raise ValueError("clktest preparation target changed: " + before[:100])
    return source.replace(before, after)


def identity():
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
    dirty = subprocess.check_output(["git", "status", "--porcelain", "--untracked-files=normal"], cwd=ROOT, text=True)
    return {"base_revision" if dirty else "fes_revision": revision,
            "source_classification": "working-copy-diagnostic" if dirty else "committed"}


def selected_scanout(source):
    scanout = types.ModuleType("clktest_selected_scanout")
    scanout.__file__ = str(BOARD_DIR / "scanout/build.py")
    exec(compile(source, scanout.__file__, "exec"), scanout.__dict__)
    return scanout


def module(sources, path, name):
    result = types.ModuleType(name)
    result.__file__ = str(ROOT / path)
    exec(compile(sources[path], result.__file__, "exec"), result.__dict__)
    return result


def capture(revision=None):
    def read(path):
        return (ROOT / path).read_bytes() if revision is None else subprocess.check_output(
            ["git", "show", revision + ":" + path], cwd=ROOT)
    sources = selected_scanout(read(BOARD + "scanout/build.py")).capture(revision)
    paths = (set(COMPONENT_VERILOG) | set(COMPONENT_SV) | set(COMPONENT_HEADERS) | set(TOP_WRAP_VERILOG) | {
        BOARD + "clktest/build.py",
        BOARD + "clktest/fes_de25_clktest_standard_hw.tcl",
        BOARD + "clktest/clktest-clocks.sdc",
        BOARD + "clktest/clktest_pll1.ip",
        BOARD + "clktest/clktest_pll_casc1.ip",
        BOARD + "clktest/clktest_pll2.ip",
        BOARD + "shared-rtl/fes_menu_reader.v",
        BOARD + "display/build.py",
        BOARD + "ramtest_managed/build.py",
        BOARD + "spectrum/derive.py",
        BOARD + "zx81-hps/fes_de25_computer.v",
        BOARD + "zx81-hps/build.py",
        BOARD + "zx81/build.py",
    })
    for path in sorted(paths):
        sources.setdefault(path, read(path))
    return sources


def component_files(sources):
    display = module(sources, BOARD + "display/build.py", "clktest_selected_display")
    derive = module(sources, BOARD + "spectrum/derive.py", "clktest_selected_derive")
    files, derived = {}, {}
    for path in COMPONENT_VERILOG + COMPONENT_SV:
        files[Path(path).name] = sources[path]
    for path in COMPONENT_HEADERS:
        files["generated/" + Path(path).name] = sources[path]
    files["fes_de25_clktest_standard_hw.tcl"] = sources[BOARD + "clktest/fes_de25_clktest_standard_hw.tcl"]
    files["fes_menu_reader_de25.v"], derived["fes_menu_reader_de25.v"] = display.retarget_menu_ram(
        sources[BOARD + "shared-rtl/fes_menu_reader.v"])
    files["fes_de25_computer_transport.v"], derived["fes_de25_computer_transport.v"] = derive.transport(
        sources[BOARD + "zx81-hps/fes_de25_computer.v"])
    return files, derived, display


def verify_pll_ips(display, pll1_data, pll_casc1_data, pll2_data):
    p1 = display.pll_parameters(pll1_data)
    pc1 = display.pll_parameters(pll_casc1_data)
    p2 = display.pll_parameters(pll2_data)
    exp1 = {
        "system_info_device_component": "A5EB013BB23BE4SCS",
        "gui_reference_clock_frequency": "50.0",
        "gui_use_locked": "true",
        "gui_en_hvio_reconf": "true",
        "gui_enable_upstream_out_clk": "false",
        "gui_number_of_clocks": "4",
        "gui_divide_factor_n": "5",
        "gui_multiply_factor": "102",
        "gui_divide_factor_c0": "20",
        "gui_divide_factor_c1": "83",
        "gui_divide_factor_c2": "5",
        "gui_divide_factor_c3": "83",
    }
    exp_casc1 = {
        "system_info_device_component": "A5EB013BB23BE4SCS",
        "gui_reference_clock_frequency": "50.0",
        "gui_use_locked": "true",
        "gui_en_hvio_reconf": "false",
        "gui_enable_upstream_out_clk": "true",
        "gui_number_of_clocks": "1",
        "gui_divide_factor_n": "5",
        "gui_multiply_factor": "102",
        "gui_divide_factor_c0": "5",
    }
    exp2 = {
        "system_info_device_component": "A5EB013BB23BE4SCS",
        "gui_reference_clock_frequency": "204.0",
        "gui_use_locked": "true",
        "gui_enable_permit_cal": "true",
        "gui_number_of_clocks": "1",
        "gui_divide_factor_n": "17",
        "gui_multiply_factor": "128",
        "gui_divide_factor_c0": "125",
    }
    if any(p1.get(k) != v for k, v in exp1.items()):
        raise ValueError("clktest_pll1 IP contract changed")
    if any(pc1.get(k) != v for k, v in exp_casc1.items()):
        raise ValueError("clktest_pll_casc1 IP contract changed")
    if any(p2.get(k) != v for k, v in exp2.items()):
        raise ValueError("clktest_pll2 IP contract changed")
    return {"pll1": p1, "pll_casc1": pc1, "pll2": p2}


TOP_BEFORE = "qsys_top soc_inst ("
TOP_AFTER = """wire [15:0] standard_audio_sample;
wire standard_exec_reset;
wire machine_clk, machine_audio_clk, machine_pll_locked;
wire clktest_base_clk, clktest_cascade_clk, clktest_dps_clk;
wire clktest_cascade_locked, clktest_hvio_init_done, clktest_dps_overrun;
wire clktest_dps_step_toggle, clktest_dps_enable;
wire [2:0] clktest_dps_mode;
wire [31:0] clktest_hvio_init_shadow;
wire [79:0] clktest_hvio_init_rd_raw;
fes_de25_clktest_pll_wrap fes_clktest_pll (
  .refclk(CLOCK1_50), .casc_refclk(CLOCK0_50), .rst_n(top_reset_n), .dps_enable(clktest_dps_enable),
  .dps_mode(clktest_dps_mode),
  .machine_clk(machine_clk), .machine_audio_clk(machine_audio_clk),
  .machine_pll_locked(machine_pll_locked),
  .base_clk(clktest_base_clk), .cascade_clk(clktest_cascade_clk), .dps_clk(clktest_dps_clk),
  .cascade_locked_reg(clktest_cascade_locked),
  .hvio_init_done_reg(clktest_hvio_init_done),
  .dps_overrun_reg(clktest_dps_overrun),
  .dps_step_toggle(clktest_dps_step_toggle),
  .hvio_init_shadow(clktest_hvio_init_shadow),
  .hvio_init_rd_raw(clktest_hvio_init_rd_raw)
);
fes_de25_machine_audio fes_audio_inst (
  .source_clk(machine_clk), .audio_clk(machine_audio_clk), .locked(machine_pll_locked),
  .hold(standard_exec_reset), .fault(scanout_clock_fault),
  .left_sample(standard_audio_sample), .right_sample(standard_audio_sample),
  .HDMI_MCLK(HDMI_MCLK), .HDMI_SCLK(HDMI_SCLK),
  .HDMI_LRCLK(HDMI_LRCLK), .HDMI_I2S(HDMI_I2S)
);
qsys_top soc_inst (
.fes_scanout_audio_sample(standard_audio_sample), .fes_scanout_audio_reset(standard_exec_reset),
.fes_scanout_machine_clk_clk(machine_clk),
.fes_scanout_clktest_base_clk(clktest_base_clk),
.fes_scanout_clktest_cascade_clk(clktest_cascade_clk),
.fes_scanout_clktest_dps_clk(clktest_dps_clk),
.fes_scanout_clktest_pll1_locked(machine_pll_locked),
.fes_scanout_clktest_cascade_locked(clktest_cascade_locked),
.fes_scanout_clktest_hvio_init_done(clktest_hvio_init_done),
.fes_scanout_clktest_dps_overrun(clktest_dps_overrun),
.fes_scanout_clktest_dps_step_toggle(clktest_dps_step_toggle),
.fes_scanout_clktest_hvio_init_shadow(clktest_hvio_init_shadow),
.fes_scanout_clktest_hvio_init_rd_raw(clktest_hvio_init_rd_raw),
.fes_scanout_clktest_dps_enable(clktest_dps_enable),
.fes_scanout_clktest_dps_mode(clktest_dps_mode),"""


def prepare(archive, output, revision=None):
    sources = capture(revision)
    scanout = selected_scanout(sources[BOARD + "scanout/build.py"])
    files, derived, display = component_files(sources)
    pll_info = verify_pll_ips(
        display,
        sources[BOARD + "clktest/clktest_pll1.ip"],
        sources[BOARD + "clktest/clktest_pll_casc1.ip"],
        sources[BOARD + "clktest/clktest_pll2.ip"],
    )
    build_id = sha(json.dumps(
        {"sources": {name: sha(data) for name, data in sorted(sources.items())}},
        sort_keys=True,
    ).encode())[:32]
    scanout.capture = lambda revision=None: sources.copy()
    selected_revision = revision or identity().get("base_revision", identity().get("fes_revision"))
    output, combined, hps, _ = scanout.prepare(
        archive, output, selected_revision,
        hps_first=True, linux_dma=True, package_build_id=build_id, window=False,
    )
    directory = output / "combined/hps"
    project = directory / "project"
    local = project / "fes_mailbox"
    for name, data in files.items():
        path = local / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)
    for path in TOP_WRAP_VERILOG:
        (local / Path(path).name).write_bytes(sources[path])
    (local / "clktest_pll1.ip").write_bytes(sources[BOARD + "clktest/clktest_pll1.ip"])
    (local / "clktest_pll_casc1.ip").write_bytes(sources[BOARD + "clktest/clktest_pll_casc1.ip"])
    (local / "clktest_pll2.ip").write_bytes(sources[BOARD + "clktest/clktest_pll2.ip"])
    (local / "clktest-clocks.sdc").write_bytes(sources[BOARD + "clktest/clktest-clocks.sdc"])
    (local / "fes_de25_scanout_hw.tcl").unlink()

    script_path = project / "integrate-mailbox.tcl"
    script = script_path.read_text()
    for before, after in (
        ("add_instance fes_scanout fes_de25_scanout 1.0", "add_instance fes_scanout " + COMPONENT + " 1.0"),
        ("add_connection fes_pixel_clk.out_clk fes_scanout.clk",
         "add_connection fes_pixel_clk.out_clk fes_scanout.clk\n"
         "add_connection periph_clk.out_clk fes_scanout.clk_sys\n"
         "add_connection periph_rst_in.out_reset fes_scanout.system_reset\n"
         "add_connection pb_cpu_0.m0 fes_scanout.computer\n"
         f"set_connection_parameter_value pb_cpu_0.m0/fes_scanout.computer baseAddress {OFFSET:#x}\n"
         "add_connection pb_cpu_0.m0 fes_scanout.telemetry\n"
         f"set_connection_parameter_value pb_cpu_0.m0/fes_scanout.telemetry baseAddress {TELEMETRY_OFFSET:#x}\n"
         "add_instance fes_machine_clk altera_clock_bridge 19.2.0\n"
         f"set_instance_parameter_value fes_machine_clk EXPLICIT_CLOCK_RATE {MACHINE_HZ}\n"
         "add_interface fes_scanout_machine_clk clock sink\n"
         "set_interface_property fes_scanout_machine_clk EXPORT_OF fes_machine_clk.in_clk\n"
         "add_connection fes_machine_clk.out_clk fes_scanout.machine_clk"),
    ):
        script = replace_once(script, before, after)
    anchor_periph = "add_interface fes_scanout_mem avalon start\n"
    exports_periph = (
        "add_interface fes_scanout_audio conduit end\n"
        "set_interface_property fes_scanout_audio EXPORT_OF fes_scanout.audio\n"
        "add_interface fes_scanout_clktest conduit end\n"
        "set_interface_property fes_scanout_clktest EXPORT_OF fes_scanout.clktest\n"
    )
    script = replace_once(script, anchor_periph, exports_periph + anchor_periph)
    anchor_top = (
        "add_interface fes_scanout_video conduit end\n"
        "set_interface_property fes_scanout_video EXPORT_OF subsys_periph.fes_scanout_video\n"
    )
    exports_top = (
        "add_interface fes_scanout_audio conduit end\n"
        "set_interface_property fes_scanout_audio EXPORT_OF subsys_periph.fes_scanout_audio\n"
        "add_interface fes_scanout_clktest conduit end\n"
        "set_interface_property fes_scanout_clktest EXPORT_OF subsys_periph.fes_scanout_clktest\n"
        "add_instance fes_scanout_machine_clock altera_clock_bridge 19.2.0\n"
        f"set_instance_parameter_value fes_scanout_machine_clock EXPLICIT_CLOCK_RATE {MACHINE_HZ}\n"
        "add_connection fes_scanout_machine_clock.out_clk subsys_periph.fes_scanout_machine_clk\n"
        "add_interface fes_scanout_machine_clk clock sink\n"
        "set_interface_property fes_scanout_machine_clk EXPORT_OF fes_scanout_machine_clock.in_clk\n"
    )
    script_path.write_text(replace_once(script, anchor_top, anchor_top + exports_top))

    top_path = project / "golden_top.v"
    top = top_path.read_text()
    for pin in ("HDMI_MCLK", "HDMI_SCLK", "HDMI_LRCLK", "HDMI_I2S"):
        top = replace_once(top, f".{pin}({pin})", f".{pin}()")
    top_path.write_text(replace_once(top, TOP_BEFORE, TOP_AFTER))

    qsf_path = project / "golden_top.qsf"
    qsf = replace_once(
        qsf_path.read_text(),
        "set_global_assignment -name SDC_FILE fes_mailbox/clocks.sdc\n",
        "set_global_assignment -name IP_FILE fes_mailbox/clktest_pll1.ip\n"
        "set_global_assignment -name IP_FILE fes_mailbox/clktest_pll_casc1.ip\n"
        "set_global_assignment -name IP_FILE fes_mailbox/clktest_pll2.ip\n"
        "set_global_assignment -name SDC_FILE fes_mailbox/clktest-clocks.sdc\n",
    )
    qsf += "\nset_global_assignment -name VERILOG_MACRO QUARTUS=1\n"
    for path in TOP_WRAP_VERILOG:
        qsf += "set_global_assignment -name VERILOG_FILE fes_mailbox/" + Path(path).name + "\n"
    if not re.search(r"set_location_assignment\s+PIN_V16\s+-to\s+CLOCK1_50\s*$", qsf, re.M):
        raise ValueError("GHRD CLOCK1_50 pin assignment missing")
    qsf_path.write_text(qsf)

    inputs_path = directory / "inputs.json"
    inputs = json.loads(inputs_path.read_text())
    if revision is None:
        inputs.pop("fes_revision", None)
        inputs.update(base_revision=selected_revision, source_classification="working-copy-diagnostic")
    inputs["clktest"] = {
        "core": CORE_ID,
        "build_id": build_id,
        "telemetry_offset": TELEMETRY_OFFSET,
        "machine_clock_hz": MACHINE_HZ,
        "audio_clock_hz": AUDIO_HZ,
        "target_hz": 12288000,
        "dps_step_fraction": "5/332",
        "derivations": derived,
        "plls": pll_info,
    }
    inputs["scanout"]["compiled_top_sha256"] = sha(top_path.read_bytes())
    inputs["scanout"]["rendered_integration_sha256"] = sha(script_path.read_bytes())
    inputs_path.write_text(json.dumps(inputs, indent=2, sort_keys=True) + "\n")
    return output, scanout, combined, hps, display


def quartus_lease():
    root = str(ROOT / "sources/misteross")
    if root not in sys.path:
        sys.path.insert(0, root)
    from scripts.quartus_tools import quartus_lease as lease
    return lease("pro", label="DE25 clktest diagnostic")


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("project", "generate", "build"))
    parser.add_argument("--vendor-archive", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--quartus-root", default=os.environ.get("QUARTUS_ROOTDIR", ""))
    args = parser.parse_args(argv)
    selected = identity()
    revision = selected.get("fes_revision") if args.action != "project" else None
    if args.action != "project" and not revision:
        raise ValueError("generate and build require clean committed source")
    output, scanout, combined, hps, display = prepare(args.vendor_archive, args.output, revision)
    print("DE25 clktest project:", output, flush=True)
    if args.action != "project":
        directory = output / "combined/hps"
        tool, version = hps.BOARD_BUILD.locate_quartus(args.quartus_root)
        with quartus_lease():
            combined.generate(output / "combined", hps, display, tool, version)
            scanout.repair_generated_reset_timing(directory)
            helper = scanout.shared_reset_helper(directory)
            helper.ORIGINAL_SHA256 = {**helper.ORIGINAL_SHA256, helper.PARENT: PARENT_SHA256}
            helper.apply(directory)
            if args.action == "build":
                artifact = hps.compile_project(directory, tool)
                hps.linux_configuration_artifacts(directory, tool, artifact, hps_initialization="HPS FIRST")
                print("DE25 clktest SOF:", artifact, flush=True)
                print("DE25 clktest RBF:", directory / "linux-boot.core.rbf", flush=True)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
