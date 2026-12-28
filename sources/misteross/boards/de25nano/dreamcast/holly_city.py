"""Source assembly for the compact City Escape renderer."""

import json
import re
import shutil
from hashlib import sha256
from pathlib import Path

from boards.de25nano.dreamcast.holly_gouraud import SAMPLER_SHA256 as GOURAUD_SHA256
from boards.de25nano.scanout.shared_resets import checked_file


HERE = Path(__file__).parent
KEY = "holly_city_renderer"
POLICY = "compact-city-escape-fp32-depth-wram-disc-v7"
DEPTH_SELECTOR = "FES_DE25_HOLLY_FP_DEPTH"
DEPTH_MACRO = f"set_global_assignment -name VERILOG_MACRO {DEPTH_SELECTOR}=1"
GATHER_SELECTOR = "FES_DC_WRAM_WRITE_GATHER"
GATHER_MACRO = f"set_global_assignment -name VERILOG_MACRO {GATHER_SELECTOR}=1"
CITY_MACROS = (DEPTH_MACRO, GATHER_MACRO)
TA_RESET_KEY = "holly_city_ta_reset"
TA_RESET_POLICY = "preserve-pvr-display-ta-reset-v1"
TA_RESET_TARGET = "dreamcast_guest|console|machine|pvr_display|soft_reset[0]"
TA_RESET_ASSIGNMENTS = tuple(
    f"set_instance_assignment -name {name} -to {{{TA_RESET_TARGET}}} {value}"
    for name, value in (("PRESERVE_REGISTER", "ON"), ("ALLOW_REGISTER_RETIMING", "OFF"))
)
SAMPLER_PATCH = "holly_city_sampler.patch"
SAMPLER_PATCH_SHA256 = "4bc21a9d9c6212f56bad4c124b8c42d583b05214d121fc16b3489b5bc9729473"
SAMPLER_SHA256 = "8f8524622ab5921e2d91b4088381f1134bb0a02602d72ac19d6aa35a0b3413f8"
PREVIOUS_BURST_SAMPLER_PATCH_SHA256 = "96a77af4bed21b086d6e1531b778823adf7f8d893f1cfbbfe7bc1b3898d6438a"
PREVIOUS_BURST_SAMPLER_SHA256 = "8e441afe3719acb23f3839a6b331de1613a9a3627af8ca8e31c0e41e2ceb8276"
BURST_SAMPLER_PATCH_SHA256 = "98706d4c0132dde42d454b3385adcf64712831ad8501189300bf9b80fc17377d"
BURST_SAMPLER_SHA256 = "f69c195abf9b953477b83141f3f9fa786df7b86bc9e8d01a2fc8ca4e9321a592"
BURST_FOOTPRINTS = "holly_footprints.sv"
BURST_KEY = "dreamcast_burst_placement"
BURST_POLICY = "cpu-hdmi-wram-ahead-sq-gather-pvr-burst-no-physical-synthesis-v1"
BURST_SETTINGS = (
    "set_global_assignment -name VERILOG_MACRO FES_DC_WRAM_AHEAD=1",
    "set_global_assignment -name VERILOG_MACRO FES_DC_WRAM_SQ_GATHER=1",
    "set_global_assignment -name VERILOG_MACRO FES_DC_PVR_BURST=1",
    f"set_global_assignment -name SYSTEMVERILOG_FILE dreamcast/{BURST_FOOTPRINTS}",
    "",
    "set_global_assignment -name PHYSICAL_SYNTHESIS OFF",
)
VIEWPORT = "holly-caption-viewport.hex"
VIEWPORT_SHA256 = "1b47cee259e61ce7e22f3fa3b35c6e8419b089290a2cc6073ee0d64253e1006e"
IP_INPUTS = {
    "caption_ip/dsp_add.ip": "62353256a6c833842358767374bbe85edd8918d49c5819dac1518b5933f30c45",
    "caption_ip/dsp_mul.ip": "c5f3831ef9b656d849e7530d462ab747b3416c8775bb79729656ffd3d7c13183",
}
# Quartus 26.3 native HDL and stable metadata. SOPCINFO has a generation date.
GENERATED_IP = {
    "caption_ip/dsp_add/agilex_native_floating_point_dsp_100/synth/dsp_add_agilex_native_floating_point_dsp_100_g564t5i.v":
        "fbbe60a539f60285c2b36be6af83bcf05ea2e52646f8a7128cc62253c8fb6d52",
    "caption_ip/dsp_add/dsp_add.cmp":
        "7d9ac9843c1ba8ee68d3bfb3856403ce5e2e8f4ebfd6979022526025252768f8",
    "caption_ip/dsp_add/dsp_add.qgsynthc":
        "2145b549ad4adb07d97f94fdf5ab3ccad4d7bc146ca2b0655dc1cf8243e1f126",
    "caption_ip/dsp_add/dsp_add.qip":
        "b3336cc88bf8057f1d6c5b27e33c09407075937be526887164d218154b51c280",
    "caption_ip/dsp_add/synth/dsp_add.v":
        "8504250d7a7d118f23b82959585d615de1216c61c1f207e537dbce8f12ccf9ee",
    "caption_ip/dsp_mul/agilex_native_floating_point_dsp_100/synth/dsp_mul_agilex_native_floating_point_dsp_100_yifiowy.v":
        "9f9f18db2f5cbd7edc19e36738cf6e967cd0278e7f8d51b59faa1ba2bdca6ad5",
    "caption_ip/dsp_mul/dsp_mul.cmp":
        "494e01cef5afa99b9b0bc752b5645766678794f8aa73016b7b95a5e330c76096",
    "caption_ip/dsp_mul/dsp_mul.qgsynthc":
        "2215fecaa58e1c14a04a14464cb276c50cac7682bd5e5334e3612f52dc7d0b93",
    "caption_ip/dsp_mul/dsp_mul.qip":
        "e177b9b063f3266b5c2318b1a55107756ba368bad001907365f4803dbe14ed2d",
    "caption_ip/dsp_mul/synth/dsp_mul.v":
        "93500763cf6847909e4ba51868fd3385652cee39bb0955945dfc036cd1beaea7",
}
RTL = (
    "fes_holly_gouraud_shared.sv",
    "fes_holly_quad_lod.sv",
    "fes_holly_modifier_clip.sv",
    "fes_holly_modifier_clip_memo.sv",
    "fes_holly_modifier_roster.sv",
    "fes_holly_shadow_bits.sv",
    "fes_holly_shadow_scale.sv",
    "holly_a5_fp32_binary_adapter.sv",
    "holly_caption_axis_fill.sv",
    "holly_caption_fill_owner.sv",
    "holly_caption_fp_agilex.sv",
    "holly_caption_integer_viewport.sv",
    "holly_caption_lazy_coeff.sv",
    "holly_depth_raster.sv",
    "holly_depth_sample_stream.sv",
    "holly_depth_setup.sv",
    "holly_caption_row_cache.sv",
    "holly_caption_visit.sv",
    "holly_dyadic_pixel_eval.sv",
    "holly_fp32_point_index.sv",
    "holly_fp32_repeat_index.sv",
    "holly_point_recip_normal.sv",
    "holly_point_scratch_geometry.sv",
    "holly_separable_coeff_sched_hard.sv",
    BURST_FOOTPRINTS,
)


def _require_digest(data, expected, role):
    if sha256(data).hexdigest() != expected:
        raise ValueError(f"{role} differs from the reviewed City Escape input")


def derive_sampler(gouraud):
    """Apply the exact City delta to the already derived Gouraud sampler."""
    _require_digest(gouraud, GOURAUD_SHA256, "Gouraud sampler")
    patch = (HERE / SAMPLER_PATCH).read_bytes()
    _require_digest(patch, BURST_SAMPLER_PATCH_SHA256, "City sampler patch")
    source = gouraud.splitlines(keepends=True)
    lines = patch.splitlines(keepends=True)
    expected_header = [
        b"diff --git a/fes_holly_texture.sv b/fes_holly_texture.sv\n",
        b"--- a/fes_holly_texture.sv\n", b"+++ b/fes_holly_texture.sv\n",
    ]
    if lines[:3] != expected_header:
        raise ValueError("unexpected City sampler path")
    parser = re.compile(rb"@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@[^\n]*\n")
    output = []
    position = 0
    i = 3
    while i < len(lines):
        match = parser.fullmatch(lines[i])
        if match is None:
            raise ValueError("invalid City sampler hunk header")
        old, old_count, new, new_count = (int(value or b"1") for value in match.groups())
        start = old - 1
        if not position <= start <= len(source):
            raise ValueError("unordered City sampler hunk")
        output.extend(source[position:start])
        if len(output) != new - 1:
            raise ValueError("invalid City sampler output offset")
        previous, revised = [], []
        i += 1
        while i < len(lines) and not lines[i].startswith(b"@@"):
            prefix, payload = lines[i][:1], lines[i][1:]
            if prefix not in (b" ", b"-", b"+"):
                raise ValueError("invalid City sampler hunk line")
            if prefix != b"+":
                previous.append(payload)
            if prefix != b"-":
                revised.append(payload)
            i += 1
        position = start + old_count
        if (len(previous) != old_count or len(revised) != new_count or
                previous != source[start:position]):
            raise ValueError("City sampler hunk does not match the reviewed input")
        output.extend(revised)
    output.extend(source[position:])
    sampler = b"".join(output)
    _require_digest(sampler, BURST_SAMPLER_SHA256, "compiled City sampler")
    return sampler


def stage_assets(directory, holly_rtl):
    """Select authored RTL, ROM and Quartus IP recipes, never generated FP HDL."""
    for name in RTL:
        shutil.copyfile(holly_rtl / name, directory / name)
    for name, digest in {VIEWPORT: VIEWPORT_SHA256, **IP_INPUTS}.items():
        data = (HERE / name).read_bytes()
        _require_digest(data, digest, name)
        target = directory / name
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(data)

BOARD = "boards/de25nano/dreamcast/"
HOLLY = "cores/fes-common/rtl/holly/"
SH4 = "cores/fes-common/rtl/sh4/"
SAMPLER_RTL = "fes_holly_texture.sv"
# The wet system wrapper carries the 128-bit framebuffer row beat and its
# read strobe and beat index between the machine and the VRAM adapter.
SYSTEM_RTL = "fes_de25_dreamcast_system.sv"
SYSTEM_SHA256 = "bb9df0eb7b71efaefe6cb52086ce5574a1795908fc15f78c09fa0b01002d6487"
# The same wrapper when the HPS boot stager is the loader's only host.
HPS_ONLY_SYSTEM_SHA256 = "2f6ed5438533204e3b18528f6515f0a5a37910443241026a416d261577ef7f98"
MVC2_SYSTEM_SHA256 = "c05739819224248f5969411f09bea5872ef93fc945d4fadf08a1c8f38a015b49"
MVC2_SOURCES = {
    "boards/de25nano/dreamcast/build.py": "34de20ab09724c791fb9c3b7acadeeecaf1ffcc172f1b0c9b7b385ef3e8e0e0a",
    "boards/de25nano/dreamcast/fes_dreamcast_gdrom.sv": "b79e18c8482d0ea79b9e0f52297fbf9a80cad26bfce843b1b9bc800929d9c3b5",
    "boards/de25nano/dreamcast/fes_dreamcast_vram_axi.sv": "93bb7e496fc1eddd098d4520e02c2f636ada5a081624ef446e6bbfe78c17148b",
    "cores/fes-common/rtl/sh4/fes_sh4.sv": "0b1d87cb10dc4764169962c984baa0a3349efd9652ab51e7c4ea2c889714ff51",
    "cores/fes-common/rtl/sh4/fes_sh4_bram_system.sv": "9b5ac917ef4e3b7a22ed2520dd7eb4911d587a692a25fd362c3d2c226a2decab",
    "cores/fes-common/rtl/sh4/fes_sh7091.sv": "c6d682c27a656b7e08103703dde54131bb295c0f82e05e973f247eddca8338ec"
}
MVC2_POLYGON_READ_SOURCES = {
    **MVC2_SOURCES,
    BOARD + "build.py": "18da6f2a4a4496f6ae0dcc44b82d6d6449e262f3620382628f01dc3744a60389",
}
# Only the lean diagnostic wires the MVC trace and polygon compatibility
# path in this generator. Older fitted source bindings remain separate.
MVC2_LOADER_SCOPE_SOURCES = {
    **MVC2_POLYGON_READ_SOURCES,
    BOARD + "build.py": "5529b788c8ac8a753867a19d74b46dbc22dc7ec94d08be1064047dc5e6c37cf1",
}
# The current generator still emits that wrapper. fes_sh7091.sv gained the
# serial-stub branch and fes_sh4.sv gained the user-break branch; each
# default text is the previous controller. The worker-cap edit changed only
# this file's digest; the wrapper bytes stay on the same variant.
MVC2_SCOPED_WRAPPER_PRIOR_SOURCES = {
    **MVC2_LOADER_SCOPE_SOURCES,
    BOARD + "build.py": "ae86628c1526a20f5e004926233641a17c0e4cc557b7448b4f74871afbf10abe",
    "cores/fes-common/rtl/sh4/fes_sh4.sv": "1d3b9038f43d85f2e593e682648287be18d177cbda617e3db99c82efd32b2e49",
    "cores/fes-common/rtl/sh4/fes_sh7091.sv": "18a9d76fcb7df7db7a58a3b6622399a86c956af84f1f5ef6f269a8ce83dc97ab",
}
MVC2_SCOPED_WRAPPER_SOURCES = {
    **MVC2_SCOPED_WRAPPER_PRIOR_SOURCES,
    BOARD + "build.py": "50dc51cdd032e09a0da4c11fda4efeba634bfdc8e4fe5e918261df66d0ce47d7",
}

SOUL_COMBAT_ROUTE_KEY = "dreamcast_soul_combat_routability"
SOUL_COMBAT_ROUTE_VALUE = "ALWAYS"
SOUL_COMBAT_ROUTE_SETTING = "FITTER_AGGRESSIVE_ROUTABILITY_OPTIMIZATION"
SOUL_COMBAT_GDROM = BOARD + "fes_dreamcast_gdrom.sv"
SOUL_COMBAT_SCOPED_WRAPPER_SOURCES = {
    **MVC2_LOADER_SCOPE_SOURCES,
    SOUL_COMBAT_GDROM: "cedec936415f3f791db6cd24800606755e5a3d4007eabe2eeaef920561ac2cde",
    HOLLY + "fes_holly_frame.sv": "b18eb98188045eb84b0769b22a9148308ae493427ae111afacac5c3c17f9149b",
    HOLLY + "fes_holly_ta.sv": "b21089895b893e7f5336fab046539c261c4c7bd3c8fc3baccf21b9b18f259a59",
    "cores/fes-common/rtl/sh4/fes_sh4_bram_system.sv": "81f953b96c546d9b2c56ee895ed10d0e46f33083e511620044535bb4415c327f",
    "cores/fes-common/rtl/sh4/fes_dreamcast_c2dma.sv": "51009ef43b442baf477ca7b2bcb5e5d4b6c822621eaf1f89422ec9e0d37988cb",
}

SOUL_WAIT_SCOPED_WRAPPER_SOURCES = {
    **SOUL_COMBAT_SCOPED_WRAPPER_SOURCES,
    SOUL_COMBAT_GDROM: "9e8ba9ec5b7cd207d54172ec98577daccb1e3c13f89e2f7e5b103260f0e829b6",
    'cores/fes-common/rtl/sh4/fes_sh4.sv': "b28b46443064f0ee693513a25c339c396218af6f19aa454f86ee3067c0e09dea",
    'cores/fes-common/rtl/sh4/fes_sh4_bram_system.sv': "ef39cff290936e8e794bc1720d84fdbbe04e1383392d94896d9d9dbe5ad578c4",
    'cores/fes-common/rtl/sh4/fes_sh7091.sv': "bc83817ace65926f6be8bc84273d06331707cbe0d6ce13730a6ab348dace1975",
}


SOUL_SQ_SCOPED_WRAPPER_SOURCES = {
    **SOUL_WAIT_SCOPED_WRAPPER_SOURCES,
    SOUL_COMBAT_GDROM: "b00f770023d8cc47081e7833c282a459eca0dfbe0f08b51ba3f53a3d078b89f1",
    HOLLY + "fes_holly_frame.sv": "05c417cb954ec671deaf2673627935c6faf504de390cc814e712c7a52ea72f2f",
    SH4 + "fes_dreamcast_sq_stage.sv": "96137657296484affdafaa8df701d26cf149fee8fa7fdf1fc53e56e241da7749",
    SH4 + "fes_sh4_bram_system.sv": "92a0c2730a3b271e91eb098b90138560c617f582ad5dc4e022108ce59b58c3b7",
    SH4 + "fes_sh7091.sv": "d0a50954fa67feff50c174bcf71775508fd0fb37922e61c4ebbc7cd202347177",
}


SOUL_BIN_SCOPED_WRAPPER_SOURCES = {
    **SOUL_SQ_SCOPED_WRAPPER_SOURCES,
    SOUL_COMBAT_GDROM: "d828579b00460e220f4c967d1c8779eb754cfad2be89988b45ef041aba1f8af8",
    HOLLY + "fes_holly_frame.sv": "c580b7a75ce15b8647bc6361281570959f602848fd3933417b9961568049e3fc",
    HOLLY + "fes_holly_bin.sv": "f772d5157413cb26c31741762a6299a6d18b33559b109b5343131b42a62d834f",
    SH4 + "fes_sh4_bram_system.sv": "0e1857f06733595bac910bd7d1db33efffd35a06ece029a9633d78c37372eab9",
    SH4 + "fes_dreamcast_sq_stage.sv": "bb35ee2ef31668a5d80fbe79d97dd48cd10df8d5c38654bff31d15bd0440fc27",
}


SOUL_BIN_AICA_SCOPED_WRAPPER_SOURCES = {
    **SOUL_BIN_SCOPED_WRAPPER_SOURCES,
    SH4 + "wet_voice_mixer.sv": "4943e9c78774854c0903d7a1b9568089a064578d8c36c1399ffad8dfdd16e55e",
}

SOUL_SCENE_SNOOP_SCOPED_WRAPPER_SOURCES = {
    **SOUL_BIN_AICA_SCOPED_WRAPPER_SOURCES,
    SH4 + "fes_sh4_bram_system.sv": "24f8940b74d30b1ce7bdaec32f84f2355adc1e1fe2f7646219d035b83caf7fe6",
}

SOUL_ISP_PACK_SOURCES = {
    **SOUL_SCENE_SNOOP_SCOPED_WRAPPER_SOURCES,
    BOARD + "build.py": "3562a16e7a2a2908d9fda88c4a03ed8a729c76e103b5373cb88430b983200631",
    BOARD + "fes_dreamcast_vram_axi.sv": "8e190c1aa6e0481e1e9b14c5e1634e2d4c1ddf70aff39c03e3fdfb8d55487f59",
    HOLLY + "fes_holly_frame.sv": "ec5ecb490026c21a3617686a77f2bb5b945815417db5e720021bcd4ab33d6d6c",
    HOLLY + "fes_holly_bin.sv": "7a9ae8c021c4d3bbf8d73c2ebe8ae130cee939e5d42c0e9b4c1fc615160017e0",
    SH4 + "fes_sh4_bram_system.sv": "fe9a6f6861cbc9b0c16f7c5935087c3bf99dc2e6a206bf2273a0f3c9aa3242b4",
}
SOUL_ISP_PACK_SYSTEM_SHA256 = "9bde6450734fca9823ecd4d6b58845d0eb1f9c68ea50329774797ed8a267b1e4"


SOUL_PERSPECTIVE_SOURCES = {
    **SOUL_ISP_PACK_SOURCES,
    HOLLY + "fes_holly_region.sv": "bf85ac36fd429b183107a8ef7e4a0e0ade8aa5fa4da1bb0f09b03d1f0fd83257",
    HOLLY + "fes_holly_triangle.sv": "190d36c755f843da738bdd4550a7f77f2af7f80f0355f12ea9fc98d7b2f1d9c6",
    SOUL_COMBAT_GDROM: "439b8bdf5f6b45fac8efe929fd76d570ddc07e0c33f81bfc3b2c5de66f243e79",
    BOARD + SAMPLER_PATCH: "cd3e755781320441073cbbeb3b7ac8800367a8e10db32366241869a0aff21705",
    HOLLY + "fes_holly_gouraud_shared.sv": "c165ba3d08d8b78063bc0fa2e8adaff8b4464126b1c3402a8a11a2be79a4108d",
    SH4 + "fes_sh4.sv": "4033faae4daa6aba32a403ba54e8d5a6910e1a8b360fd1908a3fd03f39e82541",
    SH4 + "fes_sh4_bram_system.sv": "9ef1761ce22a2b2548b7f505e00eea62d29ef64a214e5986658539b458010dc0",
    SH4 + "fes_sh7091.sv": "dbb7904ad8ca8bb38608dd71b1f167621802c3ebb6c601e76eec3b2aad413ed0",
}

SOUL_REGION_SERVICE_SYSTEM_SHA256 = "68be017b5a0ba036b341d9adabeb0fe9ecd161f3cf77017654c6de2cfb1bf6b0"
SOUL_REGION_SERVICE_SOURCES = {
    **SOUL_PERSPECTIVE_SOURCES,
    BOARD + SAMPLER_PATCH: "2cdf86a4f13549dc8e77ea4718c9a5b63775e1442c68e53f616746310f2cb396",
    HOLLY + "fes_holly_opaque.sv": "72e9e6744a29cd77e6d552dd7de7ca85916083540040dacd0e80331c82792a1d",
    HOLLY + "fes_holly_gouraud_shared.sv": "0c88d87f311cb136fb01c925bfa492e6cbf89a42dd6de23d3e7a728f9d6be935",
    HOLLY + "holly_depth_raster.sv": "797fd43fd355d0db062cbde40d7cd12e8092f6e0b3a4c6884a3837c239c3811e",
    HOLLY + "fes_holly_texture_cache.sv": "8989d83ca006b62b1aae181ba3298b77bfa776681c9b89b5c421062860ebd17b",
    BOARD + "build.py": "21a09aebd458ed76ba2d49d7fa9c587812dfc3f07a50d3eccae792a65bd5012f",
    SOUL_COMBAT_GDROM: "e9658ae8114f6235bbaa8956994d1f86b6ec1e494decef48d018181215e99124",
    BOARD + "fes_aica_wave_lookahead.sv": "cf37acd1d54f716d48e7633ca9e99b91b7747eac1fcfd87f409bf62281409a22",
    BOARD + "fes_dreamcast_aica_wave_service.sv": "5746e76af05aa4e59cc3f9fdc6ce8af70f2b156194cd7fcbcf057f1ee6daf29d",
    BOARD + "fes_dreamcast_vram_axi.sv": "a3208157ac94f03a7340f0a627ff6c8a3c2522461e25393381f3aafd55531ea0",
    HOLLY + "fes_holly_frame.sv": "650d33a664140ae401bf93489d3ed7519ca076608408896ab5fb2845c38e2d81",
    SH4 + "fes_sh4_bram_system.sv": "e84d07bc058705184e86376e6841d4b7253cf8a224b5543617fb5ed725926c61",
}

SOUL_LEAN_AICA_RTL = {
    BOARD + "fes_aica_wave_lookahead.sv": "c20cb2d7471e52f16d5b3922835e8cdac40b3efffcb42af97368bfba06425b0c",
    BOARD + "fes_dreamcast_aica_wave_service.sv": "633390217ec8a56f59c851f3901742dc6408e17630f27439097597f18783a15e",
}
SOUL_LEAN_AICA_SOURCES = {**SOUL_REGION_SERVICE_SOURCES, **SOUL_LEAN_AICA_RTL}
SOUL_MMU_PROTOTYPE_RTL = {
    SH4 + "fes_sh4.sv": "be256c319bde72014b3319e67708385659cf8121cc0b09a83feaa64a9a1a4341",
    SH4 + "fes_sh4_mmu.sv": "99ef0d87a0c4b2499c8ec0889dd09967c61fa483a71f8c01b368afda2a4bf35c",
}
SOUL_MMU_PROTOTYPE_SOURCES = {
    **SOUL_LEAN_AICA_SOURCES,
    **SOUL_MMU_PROTOTYPE_RTL,
    BOARD + "build.py": "fd245336fa2370d3d8c0f9b5790c0a46df819de8637e6595046ad3863728d706",
}


MMU_SERIAL_COMPARISON_RTL = {
    SH4 + "fes_sh7091.sv": "6fba909b481834def36fb79be01c62a8d110e8a20eeb4e8dd39fed13eec4bcab",
    SH4 + "fes_sh7091_sci.sv": "383c8346a9456b833af479e89ccb86caf90640a6d97a212f80b27250e50bd63b",
    SH4 + "fes_sh7091_scif.sv": "a66a0c395d7fbd135fd3c7416df449f21796d41503ec1b4d8d99f968d4330547",
    SH4 + "fes_sh7091_serial_async.sv": "f7bb37dd1abc79e55b4523b89f31ed06ca699185c4e7f7aff974d88b90e43c30",
}
MMU_SERIAL_COMPARISON_SOURCES = {
    **SOUL_MMU_PROTOTYPE_SOURCES,
    **MMU_SERIAL_COMPARISON_RTL,
    HOLLY + "fes_holly_modifier_roster.sv": "1e8dfbf15538e4e46e95a330246c3295f2a14cac29f442980ea2d9aa0057180a",
    BOARD + "build.py": "dcf1f6b229515a35be7e6437a17a70efa09fc64eccd79168f42cb35d780f5651",
}
CPU_HDMI_TIMING_SOURCES = {
    **MMU_SERIAL_COMPARISON_SOURCES,
    HOLLY + "fes_holly_gouraud_shared.sv": "916724ce421fb3b698ca7f51739b76ef9564fc6ed79893b6de91d55feb81e053",
    HOLLY + "fes_holly_modifier_roster.sv": "e2436a1bd9aaf89bb69d94fff073986c05b4b199fd50de826f70b9f0b2001a4d",
}
MAIN_CPU_HDMI_SOURCES = {
    **CPU_HDMI_TIMING_SOURCES,
    BOARD + SAMPLER_PATCH: SAMPLER_PATCH_SHA256,
    BOARD + "build.py": "a6e6751d8e59e492b60e2d19ab6b044d210f86d87307c792f9f496338aab64d7",
    SH4 + "fes_sh4.sv": "18d729930aed9153332fd768745eea75dc3e6f8f197faedfa3ca85228a34822e",
}
PREVIOUS_BURST_RTL = {
    SOUL_COMBAT_GDROM: "2a1bf94253a960191648ecd7a4b3e0caa5c1173067a9132437d9585c4cef7f42",
    BOARD + "fes_aica_wave_lookahead.sv": "f83345187128fdef9cc1f4b27698cf6b83c31d10835f6db3002f21109d5aab70",
    BOARD + "fes_aica_wave_store_queue.sv": "0af6156153713b7abdf55239a56f7cfcc0782fe3f00e3a7d0e8802e7695bf0dc",
    BOARD + "fes_dreamcast_aica_wave_service.sv": "1413522c52b69ba8371056342d5fe3dd409305b351d358ef5b68a8c466b4a389",
    BOARD + "fes_dreamcast_video_read.sv": "97a84ab5316c5f96c749c1fc0192fd0ac3f37462fca41ac305e69cdcf36401db",
    BOARD + "fes_dreamcast_vram_axi.sv": "ac24558c89b17bb5d08192af587929e425d42c515b9c873216d3fb01b75cbf3f",
    BOARD + "fes_dreamcast_wave_service_bridge.sv": "6c236cec222f05ba1b5d23264707633f277d48d1cd25790ed2077531ce2af749",
    HOLLY + "fes_holly_bin.sv": "d9fe30c5bc07562cd6433b6a1cc881ad15ee6eb2f5e921d9788a7116750fd227",
    HOLLY + "fes_holly_fog.sv": "7c9f42a13d3ece00d02381fe95b31362f223f341a24b6c6dfe18a79aa717301d",
    HOLLY + "fes_holly_frame.sv": "0228671cc1e5e0ff45641927ed73352d681c03fd79364c003ae767f317dd42be",
    HOLLY + "fes_holly_mip_affine.sv": "382b22f30d85de6c1fe1ac936d16a4d30464d37526e4b9e7f35a1e7e8dec4e1d",
    HOLLY + "fes_holly_modifier_roster.sv": "a5e5f96b66b1385a2064c720789ca18c1442576933561ca7f029fe70b094993c",
    HOLLY + "fes_holly_opaque.sv": "f711a8f20abfb134c3218a3921247a29ab57d85538abaed0f84a3afc03b5bb6d",
    HOLLY + "fes_holly_plod_qfifo.sv": "78dfc0f758822c880c8850a7a7c2aea4d2ba0d211b225ae66819495c102ab1db",
    HOLLY + "fes_holly_quad_lod.sv": "0c0c1506c7f45869a852ef5d81af66bfde14e0d18cafacf9e4014355fe8ff7af",
    HOLLY + "fes_holly_region.sv": "ef5224468f957e7cf215bf93f22743b66258786b5dcd20af052012d70aa19c58",
    HOLLY + "fes_holly_region_line.sv": "476c4883b0e00f744a1eb33933f44007ba7ebed5d0695379f5742b733162e8bf",
    HOLLY + "fes_holly_shadow_bits.sv": "0205d75a4bc5620a35482215f4e375d9e7946842d9f91eb6ee294fed7a48734e",
    HOLLY + "fes_holly_ta.sv": "8c7424f17edaaf9ff7e7b244e8463526c5b8afa3a379fffe54be484d1d66de07",
    HOLLY + "fes_holly_texture_cache.sv": "b5d12187d75fd14a83bcbc183f3e93e0f0b70293269c5d31380812496aacedea",
    HOLLY + "fes_holly_tile.sv": "8f6cd2298c65c2c3c0f220935c5214b3499e7e0cb13e19ab9c564696abbbbeef",
    HOLLY + "fes_holly_triangle.sv": "301e6605239cc95e82582551d35fc757016672dc215bc138a6aa57b94a075264",
    HOLLY + "holly_caption_row_cache.sv": "1ddd8f0163e6485a13e6fedef6a57231476390a69c0811cc4c48406266d7e392",
    HOLLY + "holly_caption_visit.sv": "3b8836c4e9473320e63712c7e742155329f31bcdb7a29ec135543f0710bd3c28",
    HOLLY + "holly_depth_raster.sv": "f288776a0c01aee26b70dd295c51401b2316adee807c5cd1c596d3bf1352af58",
    HOLLY + "holly_depth_setup.sv": "ef32a13f784d7372e192b7e8d78b2f11d1c286316f4b2359dacdc2cf8b0cf64a",
    HOLLY + "holly_footprints.sv": "bc7030d7a97fdcddc909c2c2f8e41ca44cd8cdc37c83efc36988e4ed661b6af2",
    HOLLY + "holly_point_recip_normal.sv": "8d701e919c5c33ce172af43b9888f5416982ae19998c5532d8ea40806cd534cb",
    HOLLY + "holly_point_scratch_geometry.sv": "f124c838b91199e7faa94c62a511d7c81848f256a24b12be5e37dbf5263feb97",
    HOLLY + "narrow_vote_pipe.sv": "9c6121f4a8bd7d95df6bc851ace27f7651720681f0be157cd899e689f79d68fe",
    SH4 + "fes_aica_arm_boot.sv": "9eff1749a015c9c24ac754b0ebab583dc8d6e66b919b6e3e57d49da89869bd98",
    SH4 + "fes_dreamcast_g2.sv": "bd2e28d858d5af7b6756bcd3226ae8383410f357187013112ff15f824c126105",
    SH4 + "fes_dreamcast_sq_stage.sv": "b63b6bef79ff11d947a345c811318b033ae5160c320f39e36f74542b8f282562",
    SH4 + "fes_sh4.sv": "27dd88de05315db1822b10879fa6f8653494fe767948535a4c51119566c90370",
    SH4 + "fes_sh4_bram_system.sv": "9733932de653d76c5b1dbf8b73d8bf7072de1d90ff2a2ef3eef2cdd0b25b6a7b",
    SH4 + "fes_sh4_dcache.sv": "955d892a95f07d7facad737b82d657ab785f33b4722324d81c962a5916df1aae",
    SH4 + "fes_sh4_fp_arithmetic.sv": "e6ed708a944a8e22bbca14b2524f293a35ede9397e2cfce3dc685bf0065eaf7d",
    SH4 + "fes_sh4_fp_dot.sv": "61a356f25fe0c14f58e4c5bf0063d53ab94ed554b39f4c2a564eecc253252b7d",
    SH4 + "fes_sh4_icache.sv": "fc1f54b916a3f12ee086ef049ba74e5390e6e04cbcf10621cef011390ea3a483",
    SH4 + "fes_sh4_integer.sv": "94cd46f715396d5bd9a1d7737c1b4eed84ab237e9688ec88e77fd5dc78a58cc0",
    SH4 + "fes_sh7091.sv": "66851a01e8b73a9bd4a11ed8405cd8e197a2d1f6aefd90e3020eb7b9f766e5c0",
    SH4 + "fes_sh7091_bus.sv": "fc7e72c104ef429fe53c1479de87e6ad0c1424463c8a67a294f945f292386af5",
    SH4 + "fes_sh7091_dmac.sv": "eebf3119d515d0b0fc2cd2a578b88811d94f2d9df4fa7f5a728e4964146d68e5",
    SH4 + "fes_sh7091_scif.sv": "4884b5628725b01c38f668b408d030ec7535deed6cd7aa46c8fd26a47db69b73",
}
BURST_PRIOR_CPU_HDMI_SOURCES = {
    **MAIN_CPU_HDMI_SOURCES,
    **PREVIOUS_BURST_RTL,
    HOLLY + "fes_holly_bin.sv": "ada534d458819f1ccabcd8fa912555a630b1d91896d58b9874e9de318479951c",
    HOLLY + "fes_holly_frame.sv": "63ff02403382d0789b36b48aebec2d57c2118d5ce60507e13415e86cc5ccf7cd",
    HOLLY + "fes_holly_opaque.sv": "f49ed75cb3d6fc6ed21a27e393f6811285f41f353063d2cecb2d7b0a2703a5ef",
    HOLLY + "fes_holly_region.sv": "40cc99438e160b099619dfda984ae7cbdbdd82d38b37752a7c090e99fc61992e",
    HOLLY + "fes_holly_ta.sv": "ac46d378ca8c990652b0c5e8182b32b00f3b597ae4568b66e22ea642fb512eca",
    BOARD + SAMPLER_PATCH: PREVIOUS_BURST_SAMPLER_PATCH_SHA256,
    BOARD + "build.py": "202ce25ad401d837f7f6c6d78790304b14a461b96c41a3cac89904839c743bce",
}
BURST_SPRITE_CPU_HDMI_SOURCES = {
    **BURST_PRIOR_CPU_HDMI_SOURCES,
    HOLLY + "fes_holly_ta.sv": "6b256cf1ec5e3195720a6b967f4d5baddd0bf5b89bc2a964aa8cb02dae5120ca",
}
BURST_PUZZLE_CPU_HDMI_SOURCES = {
    **BURST_PRIOR_CPU_HDMI_SOURCES,
    HOLLY + "fes_holly_bin.sv": "d9fe30c5bc07562cd6433b6a1cc881ad15ee6eb2f5e921d9788a7116750fd227",
    HOLLY + "fes_holly_region.sv": "fe47760fb5adc62272e44ff6ce632e5b3cddbb32d922160c29477503920f586a",
    HOLLY + "fes_holly_ta.sv": "532b05d745505c82ead23084a486b65a9f7cd4b002643086470edd557b5bf010",
}
BURST_CLAMP_CPU_HDMI_SOURCES = {
    **BURST_PRIOR_CPU_HDMI_SOURCES,
    HOLLY + "fes_holly_frame.sv": "b6162277ee8bff8087f0a62110f4799d7547334d986d3afff4dbae35abdf10d1",
    HOLLY + "fes_holly_opaque.sv": "081d544114e470279fc3e40d896a402d218dbb454bd624cc481af9316596216d",
    HOLLY + "fes_holly_region.sv": "c472da5120a406648cf7dcf44a43e1afe5aa490b3d9dbf4b2fced4dcf1b1c6bd",
}
BURST_CLAMP_MINIMA_CPU_HDMI_SOURCES = {
    **BURST_CLAMP_CPU_HDMI_SOURCES,
    HOLLY + "fes_holly_frame.sv": "0228671cc1e5e0ff45641927ed73352d681c03fd79364c003ae767f317dd42be",
    HOLLY + "fes_holly_opaque.sv": "f711a8f20abfb134c3218a3921247a29ab57d85538abaed0f84a3afc03b5bb6d",
}
BURST_CLAMP_PUZZLE_CPU_HDMI_SOURCES = {
    **BURST_PUZZLE_CPU_HDMI_SOURCES,
    HOLLY + "fes_holly_frame.sv": "0228671cc1e5e0ff45641927ed73352d681c03fd79364c003ae767f317dd42be",
    HOLLY + "fes_holly_opaque.sv": "f711a8f20abfb134c3218a3921247a29ab57d85538abaed0f84a3afc03b5bb6d",
    HOLLY + "fes_holly_region.sv": "a37b5af331cdecb40c882daca0a01678189e956f5208d29c1092166a9e2f862f",
}
BURST_TRILINEAR_CPU_HDMI_SOURCES = {
    **BURST_PRIOR_CPU_HDMI_SOURCES,
    **PREVIOUS_BURST_RTL,
}
BURST_FLAT_OFFSET_CPU_HDMI_SOURCES = {
    **BURST_TRILINEAR_CPU_HDMI_SOURCES,
    HOLLY + "fes_holly_ta.sv": "706b98e4094a1e55de97c82a8c0456cf9e1c351b996274566d37ecf28f6919ef",
    HOLLY + "fes_holly_region.sv": "8f982d3083e363c093e95d9ca4e3a696d648fc685713290a6e4d941389ffa397",
}
BURST_RGB555_CPU_HDMI_SOURCES = {
    **BURST_TRILINEAR_CPU_HDMI_SOURCES,
    HOLLY + "fes_holly_frame.sv": "dfaa2367da13bc7d4dd33865626cb97c4e3f1030f41123ab757682516fd5328e",
    HOLLY + "fes_holly_opaque.sv": "94a68dc1b9cc40cc8a74a636ea15ec95013dc1319d9e82fd8f25bfdc8857de58",
    HOLLY + "fes_holly_tile.sv": "ea89b3cc5268182501c547085a418660f00c797d71486a8718fc3d3fb9940d63",
}
BURST_YUV_CPU_HDMI_SOURCES = {
    **BURST_RGB555_CPU_HDMI_SOURCES,
    SH4 + "fes_sh4_bram_system.sv": "00291a6ea0eb2cd24ea3516759e88bdee83c4c8412e0650438e775d5ce925f62",
}
BURST_TENNIS_CPU_HDMI_SOURCES = {
    **BURST_YUV_CPU_HDMI_SOURCES,
    HOLLY + "fes_holly_ta.sv": "a5d30930c0dce874650790696fd1a957b7ab611607bb812ae48a24c06c3d3a7b",
}
BURST_BLENDS_CPU_HDMI_SOURCES = {
    **BURST_TENNIS_CPU_HDMI_SOURCES,
    HOLLY + "fes_holly_frame.sv": "f4ccc24e0be9e8588306633b038aceea3ca59b2a92af36c94f7783278764bdfd",
    HOLLY + "fes_holly_opaque.sv": "d0594f140e52172ec97e29b273b0eaf0f575bc83f0029a7263d6335370ac3a0f",
    HOLLY + "fes_holly_region.sv": "ca487f3444ca9a08d348e337793c3d4f1dc29a2b1aba5c9957e9c69a5c3932fc",
    HOLLY + "fes_holly_ta.sv": "7c0c60ffa8d1c579d861a6292cd0e5dbbc1bf4673f2487e0c28b728bc0767761",
    HOLLY + "fes_holly_tile.sv": "76654553775f7fb440394880132b5b084de09192abe447499aa793005a388e8d",
}
BURST_DIRECT_PITCH_CPU_HDMI_SOURCES = {
    **BURST_BLENDS_CPU_HDMI_SOURCES,
    HOLLY + "fes_holly_ta.sv": "bdd38eece7dd330af1ce4a96fc272273298089eadd4f141c30e001037af55c9f",
}
BURST_PROJECTED_RANGE_CPU_HDMI_SOURCES = {
    **BURST_BLENDS_CPU_HDMI_SOURCES,
    HOLLY + "fes_holly_frame.sv": "5f11e6bc9cf5d1e43b99197cc4a7713f71632f5129a8a4366d6a38cc063510a6",
    HOLLY + "fes_holly_region.sv": "959fe0877e8095e1fe8c1fd96ee4b3f598d4e065c82e541e7ff9c7d390c92cd8",
    HOLLY + "fes_holly_triangle.sv": "72253035b3ef0e94b6c74c6997ac4da125e1e62e13cd5570e87be1375fb9f7ed",
}
BURST_DIRECT_RANGE_CPU_HDMI_SOURCES = {
    **BURST_DIRECT_PITCH_CPU_HDMI_SOURCES,
    HOLLY + "fes_holly_frame.sv": "5f11e6bc9cf5d1e43b99197cc4a7713f71632f5129a8a4366d6a38cc063510a6",
    HOLLY + "fes_holly_region.sv": "959fe0877e8095e1fe8c1fd96ee4b3f598d4e065c82e541e7ff9c7d390c92cd8",
    HOLLY + "fes_holly_triangle.sv": "72253035b3ef0e94b6c74c6997ac4da125e1e62e13cd5570e87be1375fb9f7ed",
}
BURST_STRIP_LENGTH_CPU_HDMI_SOURCES = {
    **BURST_DIRECT_RANGE_CPU_HDMI_SOURCES,
    HOLLY + "fes_holly_ta.sv": "f8f9a15135a0f10042badced687cab4267fc1a16dbec50c9c48001730809e987",
}
BURST_TILE_SORT_CPU_HDMI_SOURCES = {
    **BURST_STRIP_LENGTH_CPU_HDMI_SOURCES,
    HOLLY + "fes_holly_region.sv": "a521c54ec2dde8dd6a7c9631492fd14e34d1fef19c0c38550efe1542b545b4e9",
    HOLLY + "fes_holly_ta.sv": "d39622f60c090e602384e603aba843d26db514a53f49933eace592a0bb975408",
}
PREVIOUS_BURST_SOURCE_VARIANTS = (
    BURST_TILE_SORT_CPU_HDMI_SOURCES,
    BURST_STRIP_LENGTH_CPU_HDMI_SOURCES,
    BURST_DIRECT_RANGE_CPU_HDMI_SOURCES,
    BURST_PROJECTED_RANGE_CPU_HDMI_SOURCES,
    BURST_DIRECT_PITCH_CPU_HDMI_SOURCES,
    BURST_BLENDS_CPU_HDMI_SOURCES,
    BURST_TENNIS_CPU_HDMI_SOURCES,
    BURST_YUV_CPU_HDMI_SOURCES,
    BURST_RGB555_CPU_HDMI_SOURCES,
    BURST_TRILINEAR_CPU_HDMI_SOURCES,
    BURST_FLAT_OFFSET_CPU_HDMI_SOURCES,
    BURST_CLAMP_PUZZLE_CPU_HDMI_SOURCES,
    BURST_CLAMP_MINIMA_CPU_HDMI_SOURCES,
    BURST_CLAMP_CPU_HDMI_SOURCES,
    BURST_PUZZLE_CPU_HDMI_SOURCES,
    BURST_SPRITE_CPU_HDMI_SOURCES,
    BURST_PRIOR_CPU_HDMI_SOURCES,
)
PREVIOUS_BURST_SYSTEM_SHA256 = "78adb0cce9655507e3098a84c18b055027d0725ab770d15643464ac1f7a7367d"

# Keep earlier reports bound to their own sampler, system wrapper and source
# inventory. The buffered machine also binds the new cache and bus sources.
BURST_RTL = {
    **PREVIOUS_BURST_RTL,
    HOLLY + "narrow_vote_pipe.sv": "ca7545815d62b183f4fde654ce5303dc43171b3a71c91a54703e9e2f897d677b",
    HOLLY + "fes_holly_ta.sv": BURST_TILE_SORT_CPU_HDMI_SOURCES[HOLLY + "fes_holly_ta.sv"],
    HOLLY + "fes_holly_framebuffer.sv": "d8847d655b4c241fd6ff1856778e4bb9babe654721cd9dc47bdc54cfd0a2335e",
    BOARD + "fes_dreamcast_frame_export.sv": "6209d960cb9369f30a81bdc2063a8b4b37e254319792421fff4613725ed29497",
    BOARD + "fes_dreamcast_frame_capture_window.sv": "397412e9a812139c23af398f62d79636df24233f3de176db492428d7c554db5f",
    SH4 + "fes_dreamcast_pvr_dma.sv": "33aa92015b6dc888e0106093d5019edf9eaa3a819e75bc1a499188996e855049",
    SH4 + "wet_voice_mixer.sv": "e49458e94d7f7f37590c144ccabf0f7672140b76320e5043fcfe09a95d8c5ae0",
    BOARD + "fes_aica_wave_lookahead.sv": "a07f4ddbebf8640e336d0e8ec77fe3d76ca264eff58f9a3cbf28528ba1c44013",
    BOARD + "fes_aica_wave_store_queue.sv": "7ef7a104538771e8bc5273104f06eef40cb65eda333631a044f33bdfefe8285a",
    BOARD + "fes_dreamcast_aica_wave_service.sv": "69898e3bac806afdd042ca598e3b87d7f509290156391c1be26f5b9775879f8e",
    BOARD + "fes_wave_dc_fifo.sv": "f63871c55a7f8caf49c7e61a2e89366e18f62c535b4d5c3f330bda9b92ad6a86",
    BOARD + "fes_dreamcast_video_read.sv": "b7521e26878b04edff75bf9f917e5fcf236a2ab2fcc4ee3ba6e802b7453bdb58",
    BOARD + "fes_dreamcast_vram_axi.sv": "f13bb7d48a7ffdf39f923d08fcb3e518037dd9733210e6a6f0c96a2d33f07a43",
    HOLLY + "fes_holly_frame.sv": "c893c45af0eb7bcf6a506c49c10977254acdfd0da1678b88afb00656e1db2dfa",
    HOLLY + "fes_holly_mip_affine.sv": "7c7bb9a3e76b7f1ff8f6c9e0af12a1e0f4d2b97042e3e4efbd9fab44fea7c26d",
    HOLLY + "fes_holly_plod_setup.sv": "1d7877d0defa56b27e74ef34fe0e045a7052b9a5ebfc5b9dd96353d0b0a9f9f0",
    HOLLY + "fes_holly_modifier_roster.sv": "c5556ff24db40fb3e8e7a5ebbce082ba01d8a5a7690323be171db9621e20077a",
    HOLLY + "fes_holly_opaque.sv": "d93d40ad0d14d080bab4e4dfaece656a092cfda062adbb6b7ef13c3e4a40b11b",
    HOLLY + "fes_holly_quad_lod.sv": "7b026f4ee6de1a71e528c4d3fcf03f43806293a92e50e1f6cae037ea8f7fd5d1",
    HOLLY + "fes_holly_gouraud_shared.sv": "50ea847daf3fcf2a9455327db6e81e2b452f850d6a312e1af6c60108d246a5bb",
    HOLLY + "fes_holly_modifier_clip.sv": "c21548535139b42a9e0bcdc86b93ec50d79615eb12c775b3397760d20e3dd7fc",
    HOLLY + "fes_holly_modifier_clip_memo.sv": "6212aa62f3088206eb5e36e669e22e3b296f326f34f83186106356ac6dc3d224",
    HOLLY + "fes_holly_region.sv": "d911ba8d88973c4674e2e3b637ecd6b86f0feb6739686f2e4cfd3511abcb25b1",
    HOLLY + "fes_holly_region_line.sv": "ab116f46af329d5f291eeb9e23b5839581efb644c512328a99ce3f0e3f77756b",
    HOLLY + "fes_holly_texture_cache.sv": "32b0f843f41b59a2b8457bd9bf5d11c67b64fcf7dfd45a2294e240fe3f2567c2",
    HOLLY + "fes_holly_shadow_bits.sv": "828ebc9641cf97da2c9d41c2779c3fa4f7cd7f99d02659a28ec87cf132f3f8ec",
    HOLLY + "fes_holly_tile.sv": "94fdf04c2bfe45770e1d7e4897b7c5cab7282d61477a3b4fe08058f174d11751",
    HOLLY + "fes_holly_triangle.sv": "d342b198391bc6a2a8dc2fa3d2c6ef0f70c9c54de00e15c44157496bd469f069",
    HOLLY + "holly_depth_raster.sv": "3d4573367f606c950620025d281e0c5239fbc4df0ff25a0933aa9f349ddc82c1",
    HOLLY + "holly_footprints.sv": "672e60b91fc71c05fb7fa8d5b8f1f6b154f358750f4fffbffdff52929c122605",
    SH4 + "fes_aica_boot_wet.sv": "622a74edcf37dfaa06f3006f7b575875e3eae6097482354280fd7de707217a7e",
    SH4 + "fes_dreamcast_g1.sv": "5aaccdc43c4d5b0fec12fcca8480c96b63994b229e1e0af5a9f4981482b48d00",
    SH4 + "fes_dreamcast_sort_dma.sv": "586a5142e432a9dd370cebc737ff2d0da8eec2f81adddd820538ec40de8cf184",
    SH4 + "fes_dreamcast_sq_stage.sv": "a3c5641bd6a0ee141770febb41b874054f3a0a43799d2cf4722adcdcf29e5936",
    SH4 + "fes_sh4.sv": "e6447e410562543da5aec734e6ace4c8e6db57c3c0e55f99e2a80fc34eaced1f",
    SH4 + "fes_sh4_bram_system.sv": "304b64ae9f5c81c6097f1ef033617b30fc67d8d59e23405eba03ed5cee2e4649",
    SH4 + "fes_sh4_dcache.sv": "22b7fa1170c4190e533b11925b17374e1715a50e58ab751f021e13a547d617ec",
    SH4 + "fes_sh4_fp_arithmetic.sv": "18661338c9badc5a43948da08e8378e9fe6f6929a57404752bb2ca794ac0fcda",
    SH4 + "fes_sh4_fp_dot.sv": "039a00e81342350f95ee37f0b1b27727df15d28dd8aeb0cbd5bcd26cd489923b",
    SH4 + "fes_sh4_fpu_regs.sv": "e245cd8b12ee9710a0fdb203e40b888eefde3c0c6870048a6d3590dce29b91c6",
    SH4 + "fes_sh4_icache.sv": "e1bc8057dcb857f276fac0802ebb68f64b0f0c1d007d7240fede9cd2d4050382",
    SH4 + "fes_sh4_integer.sv": "3ee5f04fe680e3058167e527b28f888f5936865ca5780fc6df07deb288ce6ec3",
    SH4 + "fes_sh4_mmu.sv": "0ffb3a4cc2cb8dd16ea551db348a3f9bd2808c8d2b3d455c726406c461c45003",
    SH4 + "fes_sh7091.sv": "5c0b7352ccf78076024c48600d76be02bc45840cb83438bc7287058d3e59782b",
    SH4 + "fes_sh7091_bus.sv": "36f03d1841e8e7f4234f9d5b6ccfda885aa59bfda53aa1507c604c6770220b76",
    SH4 + "fes_sh7091_dmac.sv": "a9a55aa89ea2d61616849d24a165f1f948728d082f71874acb0677eb833c26e7",
    SH4 + "fes_sh7091_intc.sv": "d7200bee596c61f54fe8121b8c96909acdd34a24923c12e4dde4a2d2f163a6ea",
}
BURST_CPU_HDMI_SOURCES = {
    **MAIN_CPU_HDMI_SOURCES,
    **BURST_RTL,
    BOARD + "cpu_capture.py": "93110d72a58754737129483889e784cf94c12e266da467f18b68f796bdf9b45f",
    BOARD + SAMPLER_PATCH: BURST_SAMPLER_PATCH_SHA256,
    BOARD + "build.py": "d86497c6c8123d66d6d52ba9759e071d9d511eee3634fcafb40781b61c13778b",
}
BURST_SYSTEM_SHA256 = "511775cba1dc67ee2af52ad6351f5619bc7c5fcdcb063431920980e9170a132a"
BURST_SOURCE_VARIANTS = (BURST_CPU_HDMI_SOURCES, *PREVIOUS_BURST_SOURCE_VARIANTS)
MMU_SERIAL_SOURCE_VARIANTS = (*BURST_SOURCE_VARIANTS, MAIN_CPU_HDMI_SOURCES, CPU_HDMI_TIMING_SOURCES, MMU_SERIAL_COMPARISON_SOURCES)


def soul_combat_sources(sources):
    if sources.get(BOARD + "build.py") in {expected[BOARD + "build.py"] for expected in MMU_SERIAL_SOURCE_VARIANTS}:
        return next((expected for expected in MMU_SERIAL_SOURCE_VARIANTS
                     if all(sources.get(path) == digest for path, digest in expected.items())), None)
    if sources.get(BOARD + "build.py") == SOUL_MMU_PROTOTYPE_SOURCES[BOARD + "build.py"]:
        return (SOUL_MMU_PROTOTYPE_SOURCES if all(sources.get(path) == digest
                for path, digest in SOUL_MMU_PROTOTYPE_SOURCES.items()) else None)
    if sources.get(BOARD + "build.py") == SOUL_REGION_SERVICE_SOURCES[BOARD + "build.py"]:
        return next((expected for expected in (SOUL_LEAN_AICA_SOURCES, SOUL_REGION_SERVICE_SOURCES)
                     if all(sources.get(path) == digest for path, digest in expected.items())), None)
    if sources.get(BOARD + "build.py") == SOUL_ISP_PACK_SOURCES[BOARD + "build.py"]:
        return next((expected for expected in (SOUL_PERSPECTIVE_SOURCES, SOUL_ISP_PACK_SOURCES)
                     if all(sources.get(path) == digest for path, digest in expected.items())), None)
    gdrom = sources.get(SOUL_COMBAT_GDROM)
    binner_aica = SOUL_BIN_AICA_SCOPED_WRAPPER_SOURCES
    mixer = SH4 + "wet_voice_mixer.sv"
    if gdrom == binner_aica[SOUL_COMBAT_GDROM] and sources.get(mixer) == binner_aica[mixer]:
        scene_snoop = SOUL_SCENE_SNOOP_SCOPED_WRAPPER_SOURCES
        machine = SH4 + "fes_sh4_bram_system.sv"
        return scene_snoop if sources.get(machine) == scene_snoop[machine] else binner_aica
    return next((expected for expected in (
        SOUL_COMBAT_SCOPED_WRAPPER_SOURCES, SOUL_WAIT_SCOPED_WRAPPER_SOURCES,
        SOUL_SQ_SCOPED_WRAPPER_SOURCES, SOUL_BIN_SCOPED_WRAPPER_SOURCES,
    ) if expected[SOUL_COMBAT_GDROM] == gdrom), None)


def soul_combat_source(sources):
    return soul_combat_sources(sources) is not None


MVC2_SYSTEM_VARIANTS = (
    (MVC2_SOURCES, MVC2_SYSTEM_SHA256),
    (MVC2_POLYGON_READ_SOURCES, "2759dab2d14fcbd3fecaf01ac93225a46fa589f8258c441bdf89ead1f44b8432"),
    (MVC2_LOADER_SCOPE_SOURCES, "2759dab2d14fcbd3fecaf01ac93225a46fa589f8258c441bdf89ead1f44b8432"),
    (MVC2_SCOPED_WRAPPER_PRIOR_SOURCES, "2759dab2d14fcbd3fecaf01ac93225a46fa589f8258c441bdf89ead1f44b8432"),
    (MVC2_SCOPED_WRAPPER_SOURCES, "2759dab2d14fcbd3fecaf01ac93225a46fa589f8258c441bdf89ead1f44b8432"),
    (SOUL_ISP_PACK_SOURCES, SOUL_ISP_PACK_SYSTEM_SHA256),
    (SOUL_REGION_SERVICE_SOURCES, SOUL_REGION_SERVICE_SYSTEM_SHA256),
    (SOUL_MMU_PROTOTYPE_SOURCES, SOUL_REGION_SERVICE_SYSTEM_SHA256),
    (MMU_SERIAL_COMPARISON_SOURCES, SOUL_REGION_SERVICE_SYSTEM_SHA256),
    (MAIN_CPU_HDMI_SOURCES, SOUL_REGION_SERVICE_SYSTEM_SHA256),
    (BURST_YUV_CPU_HDMI_SOURCES, PREVIOUS_BURST_SYSTEM_SHA256),
    (BURST_CPU_HDMI_SOURCES, BURST_SYSTEM_SHA256),
)
SIDECAR_SOURCES = {
    "dreamcast/" + SYSTEM_RTL: SYSTEM_SHA256,
    "dreamcast/" + SAMPLER_RTL: SAMPLER_SHA256,
    "dreamcast/fes_holly_texture_cache.sv": SOUL_REGION_SERVICE_SOURCES[HOLLY + "fes_holly_texture_cache.sv"],
}
OPT_INPUTS = {VIEWPORT: VIEWPORT_SHA256, **IP_INPUTS}
COMPILED_SOURCES = {
    **{name: HOLLY + name for name in (
        *(name for name in RTL if name != BURST_FOOTPRINTS), "fes_holly_bin.sv", "fes_holly_coords.sv", "fes_holly_frame.sv", "fes_holly_framebuffer.sv",
        "fes_holly_opaque.sv", "fes_holly_plod_qfifo.sv", "fes_holly_plod_setup.sv", "fes_holly_texture_cache.sv",
        "fes_holly_region.sv", "fes_holly_ta.sv", "fes_holly_tile.sv",
        "fes_holly_triangle.sv", "narrow_vote_pipe.sv",
    )},
    "fes_dreamcast_vram_axi.sv": BOARD + "fes_dreamcast_vram_axi.sv",
    "fes_sh4_bram_system.sv": "cores/fes-common/rtl/sh4/fes_sh4_bram_system.sv",
    **{name: BOARD + name for name in OPT_INPUTS},
}
ROOTS = (*COMPILED_SOURCES.values(), BOARD + SAMPLER_PATCH, BOARD + "holly_city.py")


def burst_sampler(sources):
    selected = soul_combat_sources(sources)
    if selected is BURST_CPU_HDMI_SOURCES:
        return BURST_SAMPLER_PATCH_SHA256, BURST_SAMPLER_SHA256
    if selected in PREVIOUS_BURST_SOURCE_VARIANTS:
        return PREVIOUS_BURST_SAMPLER_PATCH_SHA256, PREVIOUS_BURST_SAMPLER_SHA256
    raise ValueError("unexpected burst renderer source set")


def record_fields(sources, *, preserve_ta_reset=False):
    builder = BOARD + "build.py"
    burst = sources.get(builder) in (BURST_CPU_HDMI_SOURCES[builder], BURST_YUV_CPU_HDMI_SOURCES[builder])
    if burst and not preserve_ta_reset:
        raise ValueError("unexpected burst renderer source set or TA reset")
    patch, sampler = burst_sampler(sources) if burst else (SAMPLER_PATCH_SHA256, SAMPLER_SHA256)
    if (not set(ROOTS) <= sources.keys() or
            sources.get(BOARD + SAMPLER_PATCH) != patch or
            any(sources.get(BOARD + name) != digest for name, digest in OPT_INPUTS.items())):
        raise ValueError("City Escape source record is incomplete or changed")
    return {KEY: POLICY, "holly_city_sampler_sha256": sampler,
            **({BURST_KEY: BURST_POLICY} if burst else {}),
            **({TA_RESET_KEY: TA_RESET_POLICY} if preserve_ta_reset else {})}


def city_assignments(local_qsf, shell_qsf, *, selected):
    for selector, macro in ((DEPTH_SELECTOR, DEPTH_MACRO), (GATHER_SELECTOR, GATHER_MACRO)):
        local = [line for line in local_qsf.splitlines() if selector in line]
        if local != ([macro] if selected else []) or selector in shell_qsf:
            raise ValueError(f"unexpected City Escape selector {selector}")
    return list(CITY_MACROS) if selected else []


def verify_reset_assignments(qsf, *, selected):
    settings = [line for line in qsf.splitlines()
                if TA_RESET_TARGET in line and
                any(name in line for name in ("PRESERVE_REGISTER", "ALLOW_REGISTER_RETIMING"))]
    if settings != (list(TA_RESET_ASSIGNMENTS) if selected else []):
        raise ValueError("unexpected City Escape PVR TA RESET preservation assignments")


def board_source_hashes(sources, *, hps_only_loader=False):
    wrapper = HPS_ONLY_SYSTEM_SHA256 if hps_only_loader else SYSTEM_SHA256
    selected = soul_combat_sources(sources)
    if selected in (SOUL_ISP_PACK_SOURCES, SOUL_PERSPECTIVE_SOURCES,
                    SOUL_REGION_SERVICE_SOURCES, SOUL_LEAN_AICA_SOURCES, SOUL_MMU_PROTOTYPE_SOURCES,
                    *MMU_SERIAL_SOURCE_VARIANTS):
        wrapper = ("9ff948b945553e27a65eecebe70f77487e2f4c94839557cd345681fe084e8d22"
                   if hps_only_loader else
                   "d55f7c8b622d5ba0fedbe80830d15a53f4802c90132171fc25bdeabea6832730")
    compiled = {name: sources[path] for name, path in COMPILED_SOURCES.items()}
    if selected in (SOUL_LEAN_AICA_SOURCES, SOUL_MMU_PROTOTYPE_SOURCES, *MMU_SERIAL_SOURCE_VARIANTS):
        compiled.update({path.removeprefix(BOARD): digest for path, digest in SOUL_LEAN_AICA_RTL.items()})
    if selected in (SOUL_MMU_PROTOTYPE_SOURCES, *MMU_SERIAL_SOURCE_VARIANTS):
        compiled.update({path.removeprefix(SH4): selected[path] for path in SOUL_MMU_PROTOTYPE_RTL})
    if selected in MMU_SERIAL_SOURCE_VARIANTS:
        compiled.update({path.removeprefix(SH4): digest for path, digest in MMU_SERIAL_COMPARISON_RTL.items()})
    if selected in PREVIOUS_BURST_SOURCE_VARIANTS:
        compiled.update({Path(path).name: selected[path] for path in PREVIOUS_BURST_RTL})
        return {**compiled, SYSTEM_RTL: PREVIOUS_BURST_SYSTEM_SHA256, SAMPLER_RTL: PREVIOUS_BURST_SAMPLER_SHA256}
    if selected is BURST_CPU_HDMI_SOURCES:
        compiled.update({Path(path).name: selected[path] for path in BURST_RTL})
        return {**compiled, SYSTEM_RTL: BURST_SYSTEM_SHA256, SAMPLER_RTL: BURST_SAMPLER_SHA256}
    return {**compiled, SYSTEM_RTL: wrapper, SAMPLER_RTL: SAMPLER_SHA256}


def fitted_source_hashes(sources):
    compiled = board_source_hashes(sources) | GENERATED_IP
    return {**{"dreamcast/" + name: digest for name, digest in compiled.items()}, VIEWPORT: VIEWPORT_SHA256}


def verify_stage(project, fields, receipt, *, hps_only_loader=False):
    local = project / "dreamcast"
    board = receipt["board_inputs"]
    parameters = fields["parameters"]
    if any(data.get(KEY) != POLICY for data in (parameters, receipt, board)):
        raise ValueError("mismatched City Escape source selection")
    preserve = TA_RESET_KEY in parameters
    if any((TA_RESET_KEY in data) != preserve or
           data.get(TA_RESET_KEY) != (TA_RESET_POLICY if preserve else None)
           for data in (parameters, receipt, board)):
        raise ValueError("mismatched City Escape TA reset preservation selection")
    verify_reset_assignments(checked_file(project, "golden_top.qsf").read_text(), selected=preserve)
    sources = fields["source_inputs"]
    expected = record_fields(sources, preserve_ta_reset=preserve)
    if BURST_KEY in expected:
        if not (parameters.get("dreamcast_cpu_capture") and hps_only_loader and preserve
                and parameters.get("sh4_mmu_translation") == "direct-addressing-v1"):
            raise ValueError("burst renderer requires the CPU HDMI MMU-off profile")
        settings = checked_file(project, "golden_top.qsf").read_text().splitlines()
        if (tuple(settings[-len(BURST_SETTINGS):]) != BURST_SETTINGS or
                any(settings.count(line) != 1 for line in BURST_SETTINGS if line)):
            raise ValueError("unexpected burst settings")
    if any(parameters.get(key) != value for key, value in expected.items()):
        raise ValueError("mismatched City Escape source record")
    source_hashes = board_source_hashes(sources, hps_only_loader=hps_only_loader)
    # Private MVC2 diagnostic adds one four-bit AXI tap and its two connections.
    for expected_sources, wrapper_sha in MVC2_SYSTEM_VARIANTS:
        if sources.get(BOARD + "build.py") == expected_sources[BOARD + "build.py"]:
            if (expected_sources in (MVC2_LOADER_SCOPE_SOURCES, MVC2_SCOPED_WRAPPER_PRIOR_SOURCES,
                                     MVC2_SCOPED_WRAPPER_SOURCES, SOUL_ISP_PACK_SOURCES,
                                     SOUL_REGION_SERVICE_SOURCES, MAIN_CPU_HDMI_SOURCES)
                    and "dreamcast_lean_telemetry" not in parameters):
                continue
            if expected_sources in (MVC2_LOADER_SCOPE_SOURCES, MVC2_SCOPED_WRAPPER_SOURCES, SOUL_ISP_PACK_SOURCES,
                                    SOUL_REGION_SERVICE_SOURCES, MMU_SERIAL_COMPARISON_SOURCES, MAIN_CPU_HDMI_SOURCES,
                                    BURST_YUV_CPU_HDMI_SOURCES, BURST_CPU_HDMI_SOURCES):
                expected_sources = soul_combat_sources(sources) or expected_sources
            if expected_sources is CPU_HDMI_TIMING_SOURCES and "dreamcast_cpu_capture" not in parameters:
                raise ValueError("the CPU HDMI timing sources require fixed-slot capture")
            if (not hps_only_loader or parameters.get("minimal_scanout") is not True
                    or parameters.get("dreamcast_lean_telemetry") != "de25-gdrom-live-counters-v1"
                    or any(sources.get(path) != digest for path, digest in expected_sources.items())):
                raise ValueError("MVC2 requires the exact lean diagnostic sources")
            source_hashes[SYSTEM_RTL] = wrapper_sha
    if "dreamcast_cpu_capture" in parameters:
        from boards.de25nano.dreamcast import cpu_capture
        if not hps_only_loader or any(data.get(cpu_capture.KEY) != cpu_capture.POLICY
                                      for data in (parameters, receipt, board)):
            raise ValueError("unexpected fixed-slot capture selection")
        system = checked_file(local, SYSTEM_RTL).read_text()
        # The preceding fitted wrapper hash still binds every original byte.
        if soul_combat_sources(sources) is BURST_CPU_HDMI_SOURCES:
            original = cpu_capture.original_system(system, cpu_capture.replace_once)
        else:
            original = cpu_capture.replace_once(system, ",\n    output wire capture_running\n);", "\n);")
            original = cpu_capture.replace_once(original, "    assign capture_running = running;\n", "")
        _require_digest(original.encode(), source_hashes[SYSTEM_RTL], SYSTEM_RTL)
        source_hashes[SYSTEM_RTL] = sha256(system.encode()).hexdigest()
    for name, digest in source_hashes.items():
        if board["source_sha256"].get(name) != digest:
            raise ValueError("City Escape staged digest changed: " + name)
        _require_digest(checked_file(local, name).read_bytes(), digest, name)
    _require_digest(checked_file(project, VIEWPORT).read_bytes(), VIEWPORT_SHA256, VIEWPORT)
    if receipt.get("city_viewport_sha256") != VIEWPORT_SHA256:
        raise ValueError("City Escape viewport copy is not bound to the project")
    for root, target, prefix in ((local, "de25nano_dreamcast.qsf", ""),
                                  (project, "golden_top.qsf", "dreamcast/")):
        text = checked_file(root, target).read_text()
        city_assignments(text, "", selected=True)
        qsf = text.splitlines()
        for kind, names in (("SYSTEMVERILOG_FILE", (name for name in source_hashes if name.endswith(".sv"))),
                            ("IP_FILE", IP_INPUTS)):
            for name in names:
                expected = f"set_global_assignment -name {kind} {prefix}{name}"
                if [line for line in qsf if name in line] != [expected]:
                    raise ValueError("unexpected City Escape QSF assignment for " + name)
        if any("caption_ip/" in line and "QIP_FILE" in line for line in qsf):
            raise ValueError("City Escape QSF must select authored IP, not generated QIP")
    return {**{f"dreamcast/{name}": sha for name, sha in source_hashes.items()},
            VIEWPORT: VIEWPORT_SHA256}


def verify_generated_ip(project):
    local = project / "dreamcast"
    for name, digest in GENERATED_IP.items():
        _require_digest(checked_file(local, name).read_bytes(), digest, name)
    return {f"dreamcast/{name}": digest for name, digest in GENERATED_IP.items()}


def verify_fitted_sources(project, fields):
    receipt = json.loads(checked_file(project.parent, "inputs.json").read_bytes())["dreamcast"]
    return verify_stage(project, fields, receipt) | verify_generated_ip(project)
