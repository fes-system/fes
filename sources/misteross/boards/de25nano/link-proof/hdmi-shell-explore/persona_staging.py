"""Source staging for non-idle HDMI PR personas."""
from __future__ import annotations

import importlib.util
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys

HERE = Path(__file__).resolve().parent
BOARD = HERE.parent.parent
SHELL_RTL = BOARD / "hdmi_pr_shell"
MISTEROSS = BOARD.parents[1]
ROOT = BOARD.parents[3]

def load(path: Path, name: str):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module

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


def retarget_apple2_machine(source: bytes) -> bytes:
    """Replace apple2_rom with uploaded PR firmware RAM and add write ports."""
    replacements = (
        (b"    output wire        debug_bus_write\n);\n",
         b"    output wire        debug_bus_write,\n"
         b"    // Launch-time firmware (fes.fabric.firmware-upload), written while held.\n"
         b"    input  wire [15:0] firmware_write_addr,\n"
         b"    input  wire [15:0] firmware_write_data,\n"
         b"    input  wire [1:0]  firmware_write_enable\n);\n",
         1),
        (b"    apple2_rom rom (.clk(clk_sys), .address(rom_addr), .data(rom_q));\n",
         b"    apple2_pr_firmware_rom rom (\n"
         b"        .clk(clk_sys), .address(rom_addr), .data(rom_q),\n"
         b"        .write_addr(firmware_write_addr), .write_data(firmware_write_data),\n"
         b"        .write_enable(firmware_write_enable)\n"
         b"    );\n",
         1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"Apple II machine adaptation contract changed: {before!r}")
        out = out.replace(before, after)
    return out


def retarget_apple2_ram(source: bytes) -> bytes:
    """Retarget apple2_ram Cyclone V M10K hint to Agilex 5 M20K."""
    before = b'(* ramstyle = "M10K" *)'
    after = b'(* ramstyle = "M20K" *)'
    if source.count(before) != 1:
        raise ValueError("Apple II RAM adaptation contract changed")
    return source.replace(before, after)


def retarget_apple2_video(source: bytes) -> bytes:
    """Replace Cyclone V MISTRAL_M10K character ROM with portable 2-stage logic LUT."""
    before = (
        b"`ifdef VERILATOR\n"
        b"    reg [7:0] font_stage = 8'd0;\n"
        b"    always @(posedge pixel_clk) begin\n"
        b"        font_stage <= APPLE2_FONT[{font_addr, 3'b000} +: 8];\n"
        b"        font_q <= font_stage;\n"
        b"    end\n"
        b"`else\n"
        b"    wire [9:0] font_lane;\n"
        b"    // Legacy 10-bit M10K write enable is active low: A1EN=1 disables writes.\n"
        b"    MISTRAL_M10K #(.CFG_ABITS(10), .CFG_DBITS(10), .CFG_ASYNC_READ(0), .INIT(APPLE2_FONT_INIT)) font_rom (\n"
        b"        .CLK1(pixel_clk), .A1ADDR(10'd0), .A1DATA(10'd0), .A1EN(1'b1),\n"
        b"        .B1EN(1'b1), .B1ADDR({1'b0, font_addr}), .B1DATA(font_lane),\n"
        b"        .ACLR0(1'b0), .ACLR1(1'b0)\n"
        b"    );\n"
        b"    always @(posedge pixel_clk)\n"
        b"        font_q <= font_lane[7:0];\n"
        b"`endif\n"
    )
    after = (
        b"    reg [7:0] font_stage = 8'd0;\n"
        b"    always @(posedge pixel_clk) begin\n"
        b"        font_stage <= APPLE2_FONT[{font_addr, 3'b000} +: 8];\n"
        b"        font_q <= font_stage;\n"
        b"    end\n"
    )
    if source.count(before) != 1:
        raise ValueError("Apple II video font ROM adaptation contract changed")
    return source.replace(before, after)


def retarget_apple2_keyboard(source: bytes) -> bytes:
    """Widen apple2_keyboard repeat_timer from 25 to 26 bits for 100 MHz REPEAT_DELAY_CLOCKS."""
    replacements = (
        (b"    reg [24:0] repeat_timer = 25'd0;\n",
         b"    reg [25:0] repeat_timer = 26'd0;\n", 1),
        (b"            repeat_timer <= 25'd0;\n",
         b"            repeat_timer <= 26'd0;\n", 1),
        (b"                repeat_timer <= 25'(REPEAT_DELAY_CLOCKS);\n",
         b"                repeat_timer <= 26'(REPEAT_DELAY_CLOCKS);\n", 1),
        (b"                if (repeat_timer == 25'd0) begin\n",
         b"                if (repeat_timer == 26'd0) begin\n", 1),
        (b"                    repeat_timer <= 25'(REPEAT_RATE_CLOCKS);\n",
         b"                    repeat_timer <= 26'(REPEAT_RATE_CLOCKS);\n", 1),
        (b"                    repeat_timer <= repeat_timer - 25'd1;\n",
         b"                    repeat_timer <= repeat_timer - 26'd1;\n", 1),
    )
    out = source
    for before, after, count in replacements:
        if out.count(before) != count:
            raise ValueError(f"Apple II keyboard adaptation contract changed: {before!r}")
        out = out.replace(before, after)
    return out


def stage_apple2_sources(project: Path, output: Path) -> str:
    """Stage derived Apple II+ RTL (100 MHz machine + M20K Disk II store) into project/fes_apple2/."""
    del output
    dst = project / "fes_apple2"
    dst.mkdir(parents=True, exist_ok=True)
    a2_rtl = ROOT / "sources/misteross/cores/fes-apple2/rtl"
    cpu_dir = ROOT / "sources/misteross/cores/fes-common/rtl/cpu6502"

    (dst / "apple2_machine.sv").write_bytes(retarget_apple2_machine((a2_rtl / "apple2_machine.sv").read_bytes()))
    (dst / "apple2_ram.v").write_bytes(retarget_apple2_ram((a2_rtl / "apple2_ram.v").read_bytes()))
    (dst / "apple2_video.v").write_bytes(retarget_apple2_video((a2_rtl / "apple2_video.v").read_bytes()))
    (dst / "apple2_keyboard.v").write_bytes(retarget_apple2_keyboard((a2_rtl / "apple2_keyboard.v").read_bytes()))

    for rel in (
        ROOT / "sources/misteross/cores/fes-common/generated/fes_computer.vh",
        BOARD / "shared-rtl/generated/fes_firmware_upload.vh",
        cpu_dir / "cpu6502.v",
        cpu_dir / "cpu6502_alu.v",
        BOARD / "shared-rtl/fes_computer_mailbox.v",
        BOARD / "shared-rtl/fes_firmware_upload.v",
        a2_rtl / "apple2_bus.vh",
        a2_rtl / "apple2_font.vh",
        a2_rtl / "apple2_audio.v",
        a2_rtl / "apple2_disk2_card.v",
        a2_rtl / "apple2_disk2_drive.v",
        SHELL_RTL / "fes_pr_computer_mailbox.v",
        SHELL_RTL / "fes_pr_firmware_upload.v",
        SHELL_RTL / "apple2_pr_firmware_rom.v",
        SHELL_RTL / "apple2_pr_disk_store.v",
        SHELL_RTL / "persona_apple2_wrapper.v",
        SHELL_RTL / "persona_apple2_b2.sdc",
    ):
        shutil.copyfile(rel, dst / rel.name)

    qsf_lines = [
        'set_global_assignment -name SEARCH_PATH fes_apple2',
        'set_global_assignment -name VERILOG_MACRO QUARTUS=1',
        'set_instance_assignment -name MAX_FANOUT 256 -to "slot_inst|machine_reset"',
    ]
    for sv in (
        "cpu6502_alu.v",
        "cpu6502.v",
        "apple2_keyboard.v",
        "apple2_audio.v",
        "apple2_disk2_card.v",
        "apple2_disk2_drive.v",
        "apple2_pr_firmware_rom.v",
        "apple2_pr_disk_store.v",
        "apple2_ram.v",
        "apple2_video.v",
        "apple2_machine.sv",
        "fes_pr_computer_mailbox.v",
        "fes_pr_firmware_upload.v",
        "persona_apple2_wrapper.v",
    ):
        qsf_lines.append(f'set_global_assignment -name SYSTEMVERILOG_FILE fes_apple2/{sv}')
    qsf_lines.append('set_global_assignment -name SDC_FILE fes_apple2/persona_apple2_b2.sdc')
    return "\n".join(qsf_lines) + "\n"
