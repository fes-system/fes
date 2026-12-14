"""Build a managed DE25 MENU shell with the headless Dreamcast diagnostic."""
from argparse import ArgumentParser
import hashlib
import json
from pathlib import Path
import re
import shutil
import subprocess
from tempfile import TemporaryDirectory
import tomllib
import xml.etree.ElementTree as ET

import build as dreamcast

from boards.de25nano.package.core_package import encode_manifest  # noqa: E402
from boards.de25nano.dreamcast import signoff  # noqa: E402
from boards.de25nano.package.export_core_package import (  # noqa: E402
    build_identity, encode_build_record, export_package,
)
from boards.de25nano.producers import build_menu_package as menu  # noqa: E402
from boards.de25nano.scanout import output_reset  # noqa: E402
from boards.de25nano.scanout.shared_resets import instance_ports  # noqa: E402
from scripts.input_identity import with_identities  # noqa: E402

ROOT = dreamcast.MISTEROSS
BOARD = "boards/de25nano/"
QUARTUS_NEEDS_VENDOR = "de25"
RECIPE = BOARD + "dreamcast/managed.py"
OPTIMIZATION_MODE = "HIGH PERFORMANCE EFFORT WITH MAXIMUM PLACEMENT EFFORT"
RESET_SDCS = (
    "dreamcast/ip/EMIF_Qsys/EMIF_Qsys_emif_ddr4a_0/altera_reset_controller_1925/synth/altera_reset_controller.sdc",
    "dreamcast/ip/dreamcast_emif_b/dreamcast_emif_b_loader_jtag/altera_reset_controller_1925/synth/altera_reset_controller.sdc",
)


def build_record(scanout, repository, revision, tools, execution, seed, gdrom=False, live_video=False,
                 wip=False, *, native_aica=False, aica_sdram=False, minimal_scanout=False):
    captured = scanout.capture(revision, minimal_scanout=minimal_scanout)
    fields = json.loads(menu.create_build_record(ROOT, repository, revision, tools, execution, captured))
    for key in ("minimal_scanout", "minimal_scanout_cdc_review_policy", "menu_scanout_reset"):
        fields["parameters"].pop(key, None)
    if not minimal_scanout or gdrom:
        fields["parameters"]["fifo_reset_sharing"] = menu.SHARED_FIFO_RESETS
    sh4 = dreamcast.RTL / "sh4"
    core_qsf = sh4 / (dreamcast.CORE + ".qsf")
    rtl_files = re.findall(r"^set_global_assignment -name SYSTEMVERILOG_FILE (\S+)$", core_qsf.read_text(), re.M)
    rtl_paths = [dreamcast.RTL / ("holly" if name.startswith("fes_holly") else "sh4") / name for name in rtl_files]
    source_roots = [*menu.SOURCE_ROOTS, BOARD + "dreamcast", BOARD + "ramtest/build.py", BOARD + "ramtest/emif-b.tcl",
                    BOARD + "machine/machine_pll.ip",
                    *(str(path.relative_to(ROOT)) for path in (*rtl_paths, core_qsf, sh4 / "fes_sh4_fsca.hex"))]
    if native_aica:
        source_roots.extend(str((sh4 / (name + ".sv")).relative_to(ROOT)) for name in dreamcast.AICA_RTL)
    if aica_sdram:
        source_roots.extend("cores/fes-common/rtl/sdram/" + name for name in dreamcast.SDRAM_RTL)
    roots, closure = menu.captured_source_closure(ROOT, source_roots, captured, RECIPE, menu.REVIEW_INPUTS)
    fields.update(recipe=RECIPE, recipe_sha256=closure[RECIPE], source_roots=roots, source_inputs=closure)
    fields["parameters"].update(diagnostic="dreamcast-lpddr4-readback", cpu_clock_hz=200000000,
                                holly_clock_hz=100000000, seed=seed, optimization_mode=OPTIMIZATION_MODE)
    if gdrom:
        fields["parameters"].update(gdrom_transport="de25-hps-readonly-v1", rtc_power_on_seconds=dreamcast.GDROM_RTC)
    if live_video:
        fields["parameters"]["dreamcast_video"] = "bank-b-rgb565-xrgb8888-720p-v2"
    if wip:
        fields["parameters"].pop("diagnostic")
        fields["parameters"].update(core_id="fes.dreamcast", programming_profile="de25-linux-dreamcast-v1",
                                    firmware_transport="de25-hps-boot-v1")
    if native_aica:
        fields["parameters"]["dreamcast_aica"] = ("fabric-arm-boot-board-sdram-v1" if aica_sdram
                                                 else "fabric-arm-boot-bank-b-v1")
    if aica_sdram:
        fields["parameters"]["dreamcast_scanout_reset"] = output_reset.SPLIT_RELEASE
    if minimal_scanout:
        fields["parameters"]["minimal_scanout"] = True
        fields["parameters"]["minimal_scanout_cdc_review_policy"] = menu.min_scanout_findings.POLICY
    return encode_build_record(with_identities(fields, root=ROOT))


def integrate_gdrom(scanout, hps, project, top, media):
    path = project / "integrate-mailbox.tcl"
    for name in ("fes_dreamcast_gdrom_port.v", "fes_dreamcast_gdrom_port_hw.tcl"):
        shutil.copyfile(dreamcast.HERE / name, project / "fes_mailbox" / name)
    child = (dreamcast.HERE / "gdrom-integrate.tcl").read_text()
    script = scanout.replace_once(path.read_text(), "save_system $peripheral_system\n\n# Refresh",
                                  child + "\nsave_system $peripheral_system\n\n# Refresh")
    parent = """
add_instance fes_gdrom_top_clock altera_clock_bridge 19.2.0
set_instance_parameter_value fes_gdrom_top_clock EXPLICIT_CLOCK_RATE 100000000
add_instance fes_gdrom_top_reset altera_reset_bridge 19.2.0
set_instance_parameter_value fes_gdrom_top_reset ACTIVE_LOW_RESET 1
# The sidecar fabric_reset output already releases on its Holly clock.
set_instance_parameter_value fes_gdrom_top_reset SYNCHRONOUS_EDGES deassert
set_instance_parameter_value fes_gdrom_top_reset O_SYNCHRONOUS_EDGES deassert
set_instance_parameter_value fes_gdrom_top_reset NUM_RESET_OUTPUTS 1
set_instance_parameter_value fes_gdrom_top_reset USE_RESET_REQUEST 0
add_connection fes_gdrom_top_clock.out_clk fes_gdrom_top_reset.clk
add_connection fes_gdrom_top_clock.out_clk subsys_periph.fes_gdrom_clk
add_connection fes_gdrom_top_reset.out_reset subsys_periph.fes_gdrom_reset
add_interface fes_gdrom_clk clock sink
set_interface_property fes_gdrom_clk EXPORT_OF fes_gdrom_top_clock.in_clk
add_interface fes_gdrom_reset reset sink
set_interface_property fes_gdrom_reset EXPORT_OF fes_gdrom_top_reset.in_reset
add_interface fes_gdrom_media conduit end
set_interface_property fes_gdrom_media EXPORT_OF subsys_periph.fes_gdrom_media
"""
    anchor = "save_system " + hps.tcl_word(project / "qsys_top.qsys") + "\n"
    path.write_text(scanout.replace_once(script, anchor, parent + anchor))

    nets = "".join(dreamcast.wire(name, spec) for name, spec in media.items())
    ports = {f"fes_gdrom_media_{name.removeprefix('gdrom_')}": name
             for name in media if name not in ("gdrom_clk", "gdrom_reset_n")}
    ports.update(fes_gdrom_clk_clk="gdrom_clk", fes_gdrom_reset_reset_n="gdrom_reset_n")
    connection = "".join(f"    .{port}({net}),\n" for port, net in ports.items())
    return scanout.replace_once(top, "qsys_top soc_inst (\n", nets + "qsys_top soc_inst (\n" + connection)


def verify_gdrom_route(project, hps, *, minimal_scanout=False):
    sopc = ET.parse(project / "qsys_top/qsys_top.sopcinfo")
    for master, slave, offset in (
            ("subsys_periph_pb_cpu_0.m0", "subsys_periph_fes_gdrom_cdc.s0", 0x10400),
            ("subsys_periph_fes_gdrom_cdc.m0", "subsys_periph_fes_gdrom_port.avs", 0)):
        routes = [c for c in sopc.findall("connection") if c.get("end") == slave]
        if (len(routes) != 1 or routes[0].get("kind") != "avalon" or routes[0].get("start") != master or
                int(routes[0].findtext("parameter[@name='baseAddress']/value") or "-1", 0) != offset):
            raise ValueError("Dreamcast GD-ROM LW bridge route differs")
    scanout_master = "subsys_periph_fes_scanout.avm" if minimal_scanout else "subsys_periph_fes_mem_cdc.m0"
    handoff = hps.verify_scanout_memory_handoff(project, scanout_master=scanout_master)
    regions = [r for r in handoff["peripheral_slave_map"] if r["base"] == 0x10400]
    if (len(regions) != 1 or regions[0]["name"] != "subsys_periph.fes_gdrom_port.avs" or
            regions[0]["span"] != 64):
        raise ValueError("Dreamcast GD-ROM HPS-visible range differs")
    top = (project / "qsys_top/synth/qsys_top.v").read_text()
    periph = instance_ports(top, "subsys_periph")
    if (periph.get("fes_scanout_pixel_reset_reset_n") != "~rst_controller_001_reset_out_reset" or
            periph.get("fes_scanout_system_reset_reset_n") != "~rst_controller_002_reset_out_reset" or
            periph.get("fes_gdrom_reset_reset_n") != "fes_gdrom_top_reset_out_reset_reset"):
        raise ValueError("Dreamcast GD-ROM changed the generated reset controller bindings")
    child = (project / "peripheral_subsys/peripheral_subsys/synth/peripheral_subsys.v").read_text()
    bridge = instance_ports(child, "fes_gdrom_cdc")
    port = instance_ports(child, "fes_gdrom_port")
    signals = ("address", "read", "write", "byteenable", "writedata", "readdata", "readdatavalid",
               "writeresponsevalid", "waitrequest", "response", "burstcount", "debugaccess")
    if any(not port.get(name) or port[name] != bridge.get("m0_" + name) for name in signals):
        raise ValueError("Dreamcast GD-ROM endpoint must attach directly to the clock bridge")


def prepare(scanout, output, archive, revision, seed, package_build_id=None, gdrom=False, live_video=False,
            wip=False, *, native_aica=False, aica_sdram=False, minimal_scanout=False):
    output.mkdir(parents=True, exist_ok=False)
    staging = output / "board-inputs"
    staging.mkdir()
    _, ports, media = dreamcast.prepare(staging, archive, managed=True, board_gdrom=gdrom, live_video=live_video,
                                       hps_boot=wip, native_aica=native_aica, aica_sdram=aica_sdram)
    inputs = (staging / "inputs.json").read_bytes()
    build_id = package_build_id or hashlib.sha256(revision.encode() + inputs + str(seed).encode()).hexdigest()[:32]
    selected, combined, hps, display = scanout.prepare(
        archive, output / "managed", revision, hps_first=True, linux_dma=True,
        package_build_id=build_id, minimal_scanout=minimal_scanout)
    directory = selected / "combined/hps"
    project = directory / "project"
    local = project / "dreamcast"
    staging.rename(local)
    emif_script = local / "prepare-emif.tcl"
    script = emif_script.read_text()
    for filename in ("EMIF_Qsys.qsys", "loader-jtag.tcl", "dreamcast_emif_b.qsys"):
        script = scanout.replace_once(script, filename, hps.tcl_word(local / filename))
    emif_script.write_text(script)

    # Both top-level designs use the pinned board clock and bank B pins. Use
    # the managed shell's assignments and connect its existing reset-release IP.
    top_path = project / "golden_top.v"
    top = scanout.replace_once(top_path.read_text(), "//`define ENABLE_LPDDR4B", "`define ENABLE_LPDDR4B")
    if gdrom:
        top = integrate_gdrom(scanout, hps, project, top, media)
    video = {}
    if live_video:
        video = {
            "video_pixel_clk": "scanout_pixel_clk", "video_vs": "scanout_vs",
            "video_stream_ready": "scanout_stream_ready",
        }
        for name, spec in dreamcast.LIVE_VIDEO.items():
            if spec[0] == "output":
                video[name] = name
        top = scanout.replace_once(top, "wire scanout_de, scanout_hs, scanout_vs;",
                                  "wire scanout_de, scanout_hs, scanout_vs;\n" +
                                  "".join(dreamcast.wire(name, dreamcast.LIVE_VIDEO[name])
                                          for name in video if video[name] == name))
        top = scanout.replace_once(top, ".video_rgb(scanout_rgb), .video_de(scanout_de),",
                                  ".video_rgb(guest_video_select ? guest_video_rgb : scanout_rgb), "
                                  ".video_de(guest_video_select ? guest_video_de : scanout_de),")
    sidecar = dreamcast.instance(dreamcast.PROJECT, "dreamcast_guest",
                                  {**{name: name for name in ports | media}, **video})
    top_path.write_text(scanout.replace_once(top, "\nendmodule", "\n" + sidecar + "\nendmodule"))
    qsf_path = project / "golden_top.qsf"
    qsf = scanout.replace_once(qsf_path.read_text(), "set_global_assignment -name SEED 1\n",
                               f"set_global_assignment -name SEED {seed}\n")
    for name in ports:
        if name != "ninit_done" and not re.search(rf"-name.* -to {name}(?:\[|\s|$)", qsf, re.M):
            raise ValueError("managed board shell lacks a Dreamcast pin assignment: " + name)
    local_qsf = (local / (dreamcast.PROJECT + ".qsf")).read_text()
    files = re.findall(r"^set_global_assignment -name (IP_FILE|QSYS_FILE|SYSTEMVERILOG_FILE|VERILOG_FILE) (\S+)$",
                       local_qsf, re.M)
    assignments = [f"set_global_assignment -name {kind} dreamcast/{name}" for kind, name in files
                   if name not in {"agilex_reset_release.ip", "fes_de25_top_reset.v"}]
    clocks = (local / "clocks.sdc").read_text()
    clocks = scanout.replace_once(clocks, "create_clock -name board_ref50 -period 20.000 [get_ports CLOCK0_50]\n", "")
    clocks = scanout.replace_once(clocks, "foreach dc_reset_chain {fabric_reset calibration_reset}",
                                  "foreach dc_reset_chain {dreamcast_guest|fabric_reset dreamcast_guest|calibration_reset}")
    (local / "clocks.sdc").write_text(clocks)
    assignments.append(f'set_global_assignment -name OPTIMIZATION_MODE "{OPTIMIZATION_MODE}"')
    assignments.append("set_global_assignment -name SDC_FILE dreamcast/clocks.sdc")
    if gdrom:
        shutil.copyfile(dreamcast.HERE / "gdrom-resets.sdc", local / "gdrom-resets.sdc")
        assignments.append("set_global_assignment -name SDC_FILE dreamcast/gdrom-resets.sdc")
    if live_video:
        shutil.copyfile(dreamcast.HERE / "live-video.sdc", local / "live-video.sdc")
        assignments.append("set_global_assignment -name SDC_FILE dreamcast/live-video.sdc")
    if aica_sdram:
        shutil.copyfile(dreamcast.HERE / "aica-sdram.sdc", local / "aica-sdram.sdc")
        assignments.append("set_global_assignment -name SDC_FILE dreamcast/aica-sdram.sdc")
    assignments.append("set_global_assignment -name SDC_FILE jtag.sdc")
    qsf_path.write_text(qsf + "\n" + "\n".join(assignments) + "\n")
    shutil.copyfile(local / "fes_sh4_fsca.hex", project / "fes_sh4_fsca.hex")

    receipt_path = directory / "inputs.json"
    receipt = json.loads(receipt_path.read_text())
    receipt["scanout"]["compiled_top_sha256"] = hps.digest(top_path)
    receipt["dreamcast"] = {"board_inputs": json.loads(inputs), "clock_constraints_sha256": hps.digest(local / "clocks.sdc"),
                            "emif_script_sha256": hps.digest(emif_script),
                            "qsf_sha256": hps.digest(qsf_path), "memory": "dedicated FPGA LPDDR4 B",
                            "host_access": "separate JTAG loader; managed HPS initiators unchanged"}
    if gdrom:
        receipt["dreamcast"]["gdrom_integration_sha256"] = hps.digest(project / "integrate-mailbox.tcl")
        if minimal_scanout:
            receipt["scanout"]["shared_fifo_resets"] = scanout.SHARED_FIFO_RESETS
    if aica_sdram:
        receipt["dreamcast"]["aica_wave_memory"] = "2 MiB board SDRAM, 50 MHz, shared DE25 PHY"
        board = project / "fes_mailbox/fes_de25_scanout_board.v"
        board.write_text(output_reset.separate_scanout_reset(board.read_text()))
        receipt["scanout"]["source_sha256"][board.name] = hps.digest(board)
        receipt["scanout"]["split_first_lock"] = True
    receipt_path.write_text(json.dumps(receipt, indent=2, sort_keys=True) + "\n")
    return scanout, selected, combined, hps, display, local


def build(args, scanout, archive, output):
    repository, revision = menu.require_clean_source(ROOT, pinned_inputs=(RECIPE, menu.ABI))
    if args.package and not output.is_relative_to(ROOT):
        raise ValueError("a managed package build must remain inside misteross")
    with dreamcast.quartus_lease("pro", label="de25-dreamcast-managed"), TemporaryDirectory(
            prefix="dreamcast-build-home-", dir=output.parent) as home:
        tools, identities = menu.authenticate_tools(scanout, args.quartus_root)
        env = menu.execution_environment(Path(home), tools, license_file=args.license_file)
        execution = menu.execution_inputs(tools, env)
        record = build_record(scanout, repository, revision, identities, execution, args.seed, args.gdrom, args.live_video,
                              args.wip, native_aica=args.native_aica, aica_sdram=args.aica_sdram,
                              minimal_scanout=args.minimal_scanout)
        with menu.controlled_environment(env):
            scanout, selected, combined, hps, display, local = prepare(
                scanout, output, archive, revision, args.seed, package_build_id=build_identity(record),
                gdrom=args.gdrom, live_video=args.live_video, wip=args.wip,
                native_aica=args.native_aica, aica_sdram=args.aica_sdram,
                minimal_scanout=args.minimal_scanout)
            if args.package:
                # Reject stale exact wrapper bindings before spending a Pro slot
                # on fitting. The fitted database is still checked at signoff.
                signoff.verify_wrappers(local.parent, gdrom=args.gdrom, live_video=args.live_video, wip=args.wip,
                                        native_aica=args.native_aica, aica_sdram=args.aica_sdram)
            (output / "build-inputs.json").write_bytes(record)
            (output / "execution.json").write_text(json.dumps(execution, indent=2, sort_keys=True) + "\n")
            version = identities["quartus"].split(" sha256:")[0]
            hps.run_logged([tools["qsys"], "--quartus-project=golden_top", "--script=dreamcast/prepare-emif.tcl"],
                           local.parent, output / "emif-generation.log")
            scanout.generate(selected, combined, hps, display, tools["quartus"], version, extra_reset_sdcs=RESET_SDCS)
            if args.gdrom:
                verify_gdrom_route(local.parent, hps, minimal_scanout=args.minimal_scanout)
            scanout.compile_project(selected, hps, display, tools["quartus"], extra_reset_sdcs=RESET_SDCS)
            if args.gdrom:
                verify_gdrom_route(local.parent, hps, minimal_scanout=args.minimal_scanout)
            timing_path = output / "timing.json"
            timing = menu.timing_evidence(selected)
            timing_path.write_text(json.dumps(timing, indent=2, sort_keys=True) + "\n")
            dreamcast_clocks = {f"dreamcast_guest|fabric_pll|machine_pll_outclk{index}" for index in (0, 1)}
            if args.aica_sdram:
                dreamcast_clocks.add("DRAM_CLK")
            measured = {(check["clock"], check["type"]) for check in timing["timing_checks"]}
            if not {(clock, kind) for clock in dreamcast_clocks for kind in ("Setup", "Hold")} <= measured:
                raise ValueError("missing setup or hold for a Dreamcast clock; retained timing.json")
            if args.package and not timing["all_reported_timing_pass"]:
                raise ValueError("managed Dreamcast timing did not meet the clock targets; retained timing.json")
            if not args.package:
                return
            review = menu.async_inputs.collect(selected, tools["quartus"].with_name("quartus_sta"), vendor_archive=archive)
            signoff.collect(selected, review, tools["quartus"].with_name("quartus_sta"))
            timing = menu.timing_evidence(selected, async_review=review)
            timing_path.write_text(json.dumps(timing, indent=2, sort_keys=True) + "\n")
        if not timing["package_timing_admission"]:
            raise ValueError("managed Dreamcast timing/signoff did not admit a package; retained timing.json")
        if (menu.require_clean_source(ROOT, pinned_inputs=(RECIPE, menu.ABI)) != (repository, revision) or
                build_record(scanout, repository, revision, identities, execution, args.seed, args.gdrom, args.live_video,
                             args.wip, native_aica=args.native_aica, aica_sdram=args.aica_sdram,
                             minimal_scanout=args.minimal_scanout) != record):
            raise ValueError("Dreamcast build source changed during fitting")
        payload = output / "core.rbf"
        shutil.copyfile(selected / "combined/hps/linux-boot.core.rbf", payload)
        print(export_package(package_manifest(record, payload, wip=args.wip, live_video=args.live_video),
                             payload, output / "packages"), flush=True)


def package_manifest(record, payload, *, wip, live_video):
    manifest = tomllib.loads(menu.manifest(record, payload).decode())
    if wip:
        manifest["core"].update(id="fes.dreamcast", system="dc", name="Dreamcast (DE25 WIP)", version="0.1.0",
                                description="Experimental opt-in DE25 Dreamcast with user BIOS and read-only GDI")
        manifest["target"]["programming_profile"] = "de25-linux-dreamcast-v1"
        manifest["interfaces"] = [i for i in manifest["interfaces"] if i["id"] != "fes.video.menu-display"]
        manifest["interfaces"].append(dict(id="fes.gamepad.ports", major=1, minor=0, required=True))
    else:
        manifest["core"].update(name="FES Menu Display with Dreamcast Diagnostic",
                                description=("Managed DE25 MENU with live Dreamcast framebuffer scanout" if live_video else
                                             "Managed DE25 MENU with a headless Dreamcast LPDDR4 readback diagnostic"))
    return encode_manifest(manifest)


def main():
    parser = ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("project", "build"))
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--vendor-archive", required=True, type=Path)
    parser.add_argument("--quartus-root", default="/data/altera_pro/26.3/quartus")
    parser.add_argument("--seed", type=int, default=1)
    parser.add_argument("--license-file", type=Path)
    parser.add_argument("--package", action="store_true", help="Export a private volatile-load package after signoff")
    parser.add_argument("--gdrom", action="store_true", help="Add the private HPS read-only GD-ROM transport")
    parser.add_argument("--native-aica", action="store_true", help="Enable the fabric ARM/AICA boot endpoint")
    parser.add_argument("--aica-sdram", action="store_true", help="Route the fabric AICA wave memory to board SDRAM")
    parser.add_argument("--live-video", action="store_true", help="Enable Bank B RGB565 live HDMI scanout")
    parser.add_argument("--wip", action="store_true", help="Build the opt-in fes.dreamcast WIP profile")
    parser.add_argument("--minimal-scanout", action="store_true",
                        help="Use the clk_sys minimal scanout IP (fes_de25_min_scanout) without Qsys scanout CDC bridges")
    args = parser.parse_args()
    if args.wip:
        args.package = args.gdrom = args.live_video = True
    if args.live_video and not args.gdrom:
        parser.error("--live-video requires --gdrom for the guest display timing")
    if args.native_aica and not args.gdrom:
        parser.error("--native-aica requires --gdrom for the remaining G2 host devices")
    if args.aica_sdram and not args.native_aica:
        parser.error("--aica-sdram requires --native-aica")
    if not 1 <= args.seed < 2**31:
        parser.error("the fitter seed must be a positive 32-bit signed integer")
    scanout = menu.scanout(ROOT)
    output, archive = args.output.resolve(), args.vendor_archive.resolve()
    if args.action == "build":
        build(args, scanout, archive, output)
    else:
        revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=dreamcast.HERE, text=True).strip()
        prepare(scanout, output, archive, revision, args.seed, gdrom=args.gdrom, live_video=args.live_video, wip=args.wip,
                native_aica=args.native_aica, aica_sdram=args.aica_sdram, minimal_scanout=args.minimal_scanout)


if __name__ == "__main__":
    main()
