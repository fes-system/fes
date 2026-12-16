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
