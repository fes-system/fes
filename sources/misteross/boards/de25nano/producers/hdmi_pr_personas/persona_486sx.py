"""DE25 HDMI+PR persona definition and source staging for 486SX (0xc0030003)."""
from __future__ import annotations

from fractions import Fraction
import importlib.util
import math
import os
from pathlib import Path
import shutil
import subprocess
import sys


def _load_common():
    path = Path(__file__).resolve().parent / "_common.py"
    spec = importlib.util.spec_from_file_location("de25_hdmi_pr_personas_common", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


_common = _load_common()
BOARD = _common.BOARD
SHELL_RTL = _common.SHELL_RTL
ROOT = _common.ROOT
load = _common.load

PERSONA_ID = "486sx"
SPEC = {
    "hardware_id": 0xc0030003,
    "core_id": "fes.pc386",
    "revision": "persona_486sx_b2",
    "entity": "hdmi_pr_realcore_slot_486sx",
}
SHELL_FILES = ("persona_486sx_wrapper.v", "persona_486sx_b2.sdc")


def source_roots() -> set[str]:
    _common.ensure_misteross_on_path()
    from boards.de25nano.pc386 import build as pc386_build
    from scripts import pc386_quartus

    roots = {
        "boards/de25nano/pc386",
        "cores/fes-pc386/rtl",
        "cores/fes-pc386/vendor/opl2_fpga",
        "cores/fes-pc386/firmware",
        "cores/fes-pc386/toolchain.lock",
        "cores/fes-common/rtl/i386",
        "cores/fes-common/vendor/kf8253",
        "cores/fes-common/vendor/kf8259",
        "cores/fes-common/rtl/fes_dma8237.sv",
        "cores/fes-common/rtl/fes_hps_ddr_guard.v",
        "cores/fes-common/generated/fes_application.vh",
        "scripts/pc386_quartus.py",
        "scripts/yosys_netlist.py",
        "scripts/fit_i386_device.py",
        "scripts/test_fes_i386_test386.py",
    }
    roots.update(pc386_quartus.MACHINE_SOURCES)
    roots.update(_common.repo_rel(path) for path in pc386_build.SOURCES)
    roots.update(_common.repo_rel(path) for path in pc386_build.fes_bios_sources())
    return roots


_PRESENTER_UPSTREAM_SHA256 = "aed6df2bcb71cf1d975d5591d20d3c35258a25839743f088f9a29bc028a251b3"
_LOADED_REARM_CYCLES = 8
_PRESENTER_LOADED = (
    (b"    input wire pixel_clk, pixel_reset, timing_reset,\n",
     b"    input wire pixel_clk, pixel_reset, timing_reset,\n"
     b"    input wire suppress_ddr,\n"),
    (b"            if (frame_setup) begin\n"
     b"                showing <= frame_ok;\n"
     b"                if (frame_ok) begin\n",
     b"            if (frame_setup) begin\n"
     b"                showing <= frame_ok && !suppress_ddr;\n"
     b"                if (frame_ok && !suppress_ddr) begin\n"),
    (b"            if (frame_setup) begin\n"
     b"                ry <= 0; sy <= 0;\n"
     b"                request_limit <= 10'd3;\n"
     b"                request_toggle <= !request_toggle;\n"
     b"            end else if (row_setup) begin\n",
     b"            if (frame_setup) begin\n"
     b"                ry <= 0; sy <= 0;\n"
     b"                if (frame_ok && !suppress_ddr) begin\n"
     b"                    request_limit <= 10'd3;\n"
     b"                    request_toggle <= !request_toggle;\n"
     b"                end\n"
     b"            end else if (row_setup) begin\n"),
    (b"    reg loaded_flag;",
     b"    reg loaded_flag;\n    reg [2:0] loaded_report_gap;"),
    (b"            loaded_flag <= 0;",
     b"            loaded_report_gap <= 3'd0;\n            loaded_flag <= 0;"),
    (b"            request_sync <= {request_sync[1:0], request_toggle};",
     b"            if (loaded_report_gap != 0) loaded_report_gap <= loaded_report_gap - 3'd1;\n"
     b"            request_sync <= {request_sync[1:0], request_toggle};"),
    (b"            if (f_busy && f_received == f_beats && f_issued == f_beats && !ddr_read) begin",
     b"            if (f_busy && f_received == f_beats && f_issued == f_beats && !ddr_read &&\n"
     b"                loaded_report_gap == 0) begin\n"
     + f"                loaded_report_gap <= 3'd{_LOADED_REARM_CYCLES - 1};".encode()),
)
_MACHINE_PRESENTER_SUPPRESS = (
    b"        .frame_sequence(frame_sequence), .present_buffer(present_buffer),\n"
    b"        .ddr_address(present_address),",
    b"        .frame_sequence(frame_sequence), .present_buffer(present_buffer),\n"
    b"        .suppress_ddr(suppress_presenter),\n"
    b"        .ddr_address(present_address),",
    1,
)


def _retarget_pr_machine(derive, source: bytes) -> bytes:
    """Apply PR-shell pc386_machine derivations while preserving pc386_presenter for 720p60 output."""
    result = source
    for start, end, pinned, after in derive.MACHINE:
        if result.count(start) != 1 or result.count(end) != 1:
            raise ValueError("pc386 machine boundary changed")
        first, last = result.index(start), result.index(end)
        removed = result[first:last]
        if first > last or derive.sha(removed) != pinned:
            raise ValueError("pc386 machine block changed")
        result = result[:first] + after + result[last:]
    for before, after, count in (*derive.MACHINE_PAGED, *derive.MACHINE_EXTRA, _MACHINE_PRESENTER_SUPPRESS):
        if result.count(before) != count:
            raise ValueError(f"pc386 machine anchor changed: {before!r}")
        result = result.replace(before, after)
    return result


def _retarget_presenter_loaded(derive, source: bytes) -> bytes:
    """Hold the completed presenter fetch until its LOADED report and allow DDR suppression."""
    if derive.sha(source) != _PRESENTER_UPSTREAM_SHA256:
        raise ValueError("pc386 presenter upstream changed; review the LOADED re-arm")
    result = source
    for before, after in _PRESENTER_LOADED:
        if result.count(before) != 1:
            raise ValueError(f"pc386 presenter LOADED completion anchor changed: {before!r}")
        result = result.replace(before, after)
    return result


def stage_sources(project: Path, output: Path) -> str:
    """Elaborate DE25 486SX pc386_system at 100 MHz via locked Yosys SEAL and stage into project/fes_486sx/."""
    misteross_root = _common.MISTEROSS
    _common.ensure_misteross_on_path()
    from scripts import pc386_quartus as sealer
    from scripts import yosys_netlist
    from scripts import fit_i386_device as fit

    pc386_bld = load(BOARD / "pc386/build.py", "explore_pc386_build")
    derive = load(BOARD / "pc386/derive.py", "explore_pc386_derive")

    fes_rom_hex = misteross_root / pc386_bld.FES_BIOS_OUTPUT / pc386_bld.FES_BIOS_IMAGES["rom_hex"]
    if not fes_rom_hex.is_file():
        subprocess.run([sys.executable, pc386_bld.FES_BIOS_SOURCE + "build.py", "--rom", "--download"],
                       cwd=misteross_root, check=True)
    rom_hex_bytes = pc386_bld.checked_fes_bios(misteross_root)

    cache_root = os.environ.get("FES_TOOLCHAIN_CACHE_ROOT")
    if not cache_root:
        raise RuntimeError("stage-b2 requires FES_TOOLCHAIN_CACHE_ROOT for locked pc386 Yosys")
    yosys = yosys_netlist.authenticate(
        misteross_root, cache_root=Path(cache_root), gpu_router="OFF", lock=sealer.LOCK
    )

    sources = {path: (ROOT / path).read_bytes() for path in pc386_bld.SOURCES}
    machine_files, _, _ = pc386_bld.elaboration(sources, model="486sx")
    machine_files["pc386_machine.sv"] = _retarget_pr_machine(
        derive, sources["sources/misteross/cores/fes-pc386/rtl/pc386_machine.sv"]
    )
    machine_files["pc386_presenter.sv"] = _retarget_presenter_loaded(
        derive, (misteross_root / "cores/fes-pc386/rtl/pc386_presenter.sv").read_bytes()
    )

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
    hex_file = work / pc386_bld.FES_BIOS_IMAGES["rom_hex"]
    hex_file.write_bytes(rom_hex_bytes)
    default = f'parameter ROM_HEX = "{sealer.ROM_HEX}"'.encode()
    for reader in sealer.ROM_HEX_READERS:
        name = Path(reader).name
        reader_source = machine_files.get(name, (misteross_root / reader).read_bytes())
        if reader_source.count(default) != 1:
            raise ValueError(f"{reader} is missing the expected ROM_HEX default")
        machine_files[name] = reader_source.replace(default, f'parameter ROM_HEX = "{hex_file.as_posix()}"'.encode())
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
        BOARD / "shared-rtl/generated/fes_de25_hps_window.vh",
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
