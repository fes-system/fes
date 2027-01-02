#!/usr/bin/env python3
"""Integrate the DE25 fes.dreamcast-hybrid Format-6 core (Milestone 4: real Holly + HPS VRAM window)."""

QUARTUS_NEEDS_VENDOR = "de25"
from hashlib import sha256
from pathlib import Path
import importlib.util
import sys

HERE = Path(__file__).resolve().parent
MISTEROSS = HERE.parents[2]
if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))

from boards.de25nano.dreamcast import holly_city, holly_gouraud, holly_reciprocal  # noqa: E402

BOARD = "sources/misteross/boards/de25nano/"
ROOT = "sources/misteross/"
COMMON = ROOT + "cores/fes-common/"
SH4_RTL = COMMON + "rtl/sh4/"
HOLLY_DIR = COMMON + "rtl/holly/"
NAME = "Dreamcast Hybrid"
DIRECTORY = "dreamcast_hybrid"
CORE_ID = "fes.dreamcast-hybrid"
COMPONENT = "fes_de25_dreamcast_hybrid_standard"
SDC = BOARD + "dreamcast_hybrid/dreamcast-hybrid-clocks.sdc"
BOARD_SDRAM = False
WINDOW = True
WINDOW_ON_APPCORE_MMIO = True
MINIMAL_SCANOUT = True
COHERENT_ARENA = True
APPCORE_AUDIO = True
APPCORE_MMIO_COMPONENT = "fes_de25_sh4_hybrid_mmio"
MODELS = {"default": None}
ASSIGNMENTS = ()
IP_FILES = ("caption_ip/dsp_add.ip", "caption_ip/dsp_mul.ip")
VERILOG_MACROS = (
    "FES_DE25_HOLLY_STREAM_RECIPROCAL=1",
    "FES_DE25_HOLLY_GOURAUD_RECIPROCAL=1",
)
LOCAL = (
    "fes_de25_dreamcast_hybrid_standard.v",
    "fes_de25_dreamcast_hybrid_standard_hw.tcl",
    "fes_de25_sh4_hybrid_mmio.sv",
    "fes_de25_sh4_hybrid_mmio_hw.tcl",
    "dreamcast-hybrid-clocks.sdc",
    "build.py",
    "signoff_bases.py",
)
SH4_HYBRID_FILES = (
    "fes_dreamcast_wram_local.sv", "fes_sh7091_ubc.sv", "fes_sh7091_bsc.sv", "fes_sh7091_gpio.sv",
    "fes_sh7091_cpg.sv", "fes_sh7091_tmu.sv", "fes_sh7091_intc.sv", "fes_sh7091_wdt.sv", "fes_sh7091_rtc.sv",
    "fes_sh7091_serial_async.sv", "fes_sh7091_sci.sv", "fes_sh7091_scif.sv", "fes_sh7091_dmac.sv",
    "fes_sh7091_bus.sv", "fes_dreamcast_c2dma.sv", "fes_dreamcast_root_bus.sv", "fes_dreamcast_sort_dma.sv",
    "fes_dreamcast_maple.sv", "fes_dreamcast_g1.sv", "fes_dreamcast_g2.sv", "fes_dreamcast_peripheral_bus.sv",
    "fes_aica_rtc.sv", "fes_dreamcast_pvr_dma.sv", "fes_dreamcast_pvr_config.sv", "fes_dreamcast_pvr_display.sv",
    "fes_dreamcast_sq_stage.sv", "fes_sh4_bridge.sv", "fes_sh4_sq_dma.sv", "fes_holly_vram_window.sv",
    "fes_sh7091.sv", "fes_sh4_bram_system.sv", "stage_hybrid.py",
)
HOLLY_BASE_FILES = (
    "narrow_vote_pipe.sv", "fes_holly_tile.sv", "fes_holly_fog.sv", "fes_holly_mip_affine.sv",
    "fes_holly_triangle.sv", "fes_holly_opaque.sv", "fes_holly_texture.sv", "fes_holly_plod_setup.sv",
    "fes_holly_plod_qfifo.sv", "fes_holly_texture_cache.sv", "fes_holly_coords.sv", "fes_holly_bin.sv",
    "fes_holly_page_epoch_table.sv", "fes_holly_batch_epoch_watch.sv", "fes_holly_vertex_batch_payload.sv",
    "fes_holly_region.sv", "fes_holly_region_line.sv", "fes_holly_ta.sv", "fes_holly_frame.sv",
    "fes_holly_framebuffer.sv",
)
HOLLY_HEX_FILES = (
    "uv-reciprocal.hex",
    "color-seeds.hex",
)
VIEWPORT_HEX = BOARD + "dreamcast/" + holly_city.VIEWPORT
CAPTION_IP_FILES = (
    BOARD + "dreamcast/caption_ip/dsp_add.ip",
    BOARD + "dreamcast/caption_ip/dsp_mul.ip",
)
SOURCES = (
    {BOARD + "dreamcast_hybrid/" + name for name in LOCAL}
    | {SH4_RTL + name for name in SH4_HYBRID_FILES}
    | {HOLLY_DIR + name for name in HOLLY_BASE_FILES + holly_city.RTL + HOLLY_HEX_FILES}
    | {VIEWPORT_HEX}
    | set(CAPTION_IP_FILES)
    | {BOARD + "dreamcast/holly_city.py", BOARD + "dreamcast/holly_gouraud.py", BOARD + "dreamcast/holly_reciprocal.py",
       BOARD + "dreamcast/holly_city_sampler.patch"}
    | {COMMON + "rtl/fes_core_mailbox.v", COMMON + "generated/fes_core.vh"}
    | {BOARD + "appcore_bench/fes_de25_appcore_bench_video.v"}
    | {ROOT + "cores/fes-ramtest/rtl/ram_font.v"}
)


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


board = load(HERE.parent / "machine/board.py", "de25_dreamcast_hybrid_machine_board")


def record_parameters(root):
    return {"signoff_findings_review_policy": "de25-pc386-reviewed-signoff-findings-v1"}


def _stage_hybrid_module(sources):
    mod = importlib.util.module_from_spec(importlib.util.spec_from_loader("stage_hybrid", loader=None))
    mod.__file__ = str(MISTEROSS / "cores/fes-common/rtl/sh4/stage_hybrid.py")
    exec(compile(sources[SH4_RTL + "stage_hybrid.py"].decode("utf-8"), mod.__file__, "exec"), mod.__dict__)
    return mod


def component_files(sources):
    files, derived = {}, {}
    for name in (
        "fes_de25_dreamcast_hybrid_standard.v",
        "fes_de25_dreamcast_hybrid_standard_hw.tcl",
        "fes_de25_sh4_hybrid_mmio.sv",
        "fes_de25_sh4_hybrid_mmio_hw.tcl",
    ):
        files[name] = sources[BOARD + "dreamcast_hybrid/" + name]

    sh = _stage_hybrid_module(sources)
    for name in SH4_HYBRID_FILES:
        if name == "stage_hybrid.py":
            continue
        if name == "fes_sh7091.sv":
            files[name] = sh.stage_sh7091(sources[SH4_RTL + name].decode("utf-8")).encode("utf-8")
            derived[name] = sha256(files[name]).hexdigest()
        elif name == "fes_sh4_bram_system.sv":
            files[name] = sh.stage_bram_system(sources[SH4_RTL + name].decode("utf-8")).encode("utf-8")
            derived[name] = sha256(files[name]).hexdigest()
        else:
            files[name] = sources[SH4_RTL + name]

    for name in HOLLY_BASE_FILES + holly_city.RTL:
        if name == "fes_holly_texture.sv":
            stock = sources[HOLLY_DIR + name]
            sampler = holly_city.derive_sampler(holly_gouraud.derive(holly_reciprocal.derive(stock)))
            files[name] = sampler
            derived[name] = sha256(sampler).hexdigest()
        else:
            files[name] = sources[HOLLY_DIR + name]

    files["fes_de25_hps_window_control.v"] = sources[BOARD + "shared-rtl/fes_de25_hps_window_control.v"]
    files["generated/fes_de25_hps_window.vh"] = sources[BOARD + "shared-rtl/generated/fes_de25_hps_window.vh"]
    files["fes_de25_appcore_bench_video.v"] = sources[BOARD + "appcore_bench/fes_de25_appcore_bench_video.v"]
    files["fes_core_mailbox.v"] = sources[COMMON + "rtl/fes_core_mailbox.v"]
    files["generated/fes_core.vh"] = sources[COMMON + "generated/fes_core.vh"]
    files["ram_font.v"] = sources[ROOT + "cores/fes-ramtest/rtl/ram_font.v"]
    return files, derived


def project_files(sources):
    out = {
        "caption_ip/dsp_add.ip": sources[BOARD + "dreamcast/caption_ip/dsp_add.ip"],
        "caption_ip/dsp_mul.ip": sources[BOARD + "dreamcast/caption_ip/dsp_mul.ip"],
    }
    for name in HOLLY_HEX_FILES:
        out[name] = sources[HOLLY_DIR + name]
    out[holly_city.VIEWPORT] = sources[VIEWPORT_HEX]
    return out


if __name__ == "__main__":
    board.main(sys.modules[__name__])
