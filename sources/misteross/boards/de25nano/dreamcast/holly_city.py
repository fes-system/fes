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
)


def _require_digest(data, expected, role):
    if sha256(data).hexdigest() != expected:
        raise ValueError(f"{role} differs from the reviewed City Escape input")


def derive_sampler(gouraud):
    """Apply the exact City delta to the already derived Gouraud sampler."""
    _require_digest(gouraud, GOURAUD_SHA256, "Gouraud sampler")
    patch = (HERE / SAMPLER_PATCH).read_bytes()
    _require_digest(patch, SAMPLER_PATCH_SHA256, "City sampler patch")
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
    _require_digest(sampler, SAMPLER_SHA256, "compiled City sampler")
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
MMU_SERIAL_SOURCE_VARIANTS = (MAIN_CPU_HDMI_SOURCES, CPU_HDMI_TIMING_SOURCES, MMU_SERIAL_COMPARISON_SOURCES)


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
)
SIDECAR_SOURCES = {
    "dreamcast/" + SYSTEM_RTL: SYSTEM_SHA256,
    "dreamcast/" + SAMPLER_RTL: SAMPLER_SHA256,
    "dreamcast/fes_holly_texture_cache.sv": SOUL_REGION_SERVICE_SOURCES[HOLLY + "fes_holly_texture_cache.sv"],
}
OPT_INPUTS = {VIEWPORT: VIEWPORT_SHA256, **IP_INPUTS}
COMPILED_SOURCES = {
    **{name: HOLLY + name for name in (
        *RTL, "fes_holly_bin.sv", "fes_holly_coords.sv", "fes_holly_frame.sv", "fes_holly_framebuffer.sv",
        "fes_holly_opaque.sv", "fes_holly_plod_qfifo.sv", "fes_holly_plod_setup.sv", "fes_holly_texture_cache.sv",
        "fes_holly_region.sv", "fes_holly_ta.sv", "fes_holly_tile.sv",
        "fes_holly_triangle.sv", "narrow_vote_pipe.sv",
    )},
    "fes_dreamcast_vram_axi.sv": BOARD + "fes_dreamcast_vram_axi.sv",
    "fes_sh4_bram_system.sv": "cores/fes-common/rtl/sh4/fes_sh4_bram_system.sv",
    **{name: BOARD + name for name in OPT_INPUTS},
}
ROOTS = (*COMPILED_SOURCES.values(), BOARD + SAMPLER_PATCH, BOARD + "holly_city.py")


def record_fields(sources, *, preserve_ta_reset=False):
    if (not set(ROOTS) <= sources.keys() or
            sources.get(BOARD + SAMPLER_PATCH) != SAMPLER_PATCH_SHA256 or
            any(sources.get(BOARD + name) != digest for name, digest in OPT_INPUTS.items())):
        raise ValueError("City Escape source record is incomplete or changed")
    return {KEY: POLICY, "holly_city_sampler_sha256": SAMPLER_SHA256,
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
                                    SOUL_REGION_SERVICE_SOURCES, MMU_SERIAL_COMPARISON_SOURCES, MAIN_CPU_HDMI_SOURCES):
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
        original = cpu_capture.original_system(system, cpu_capture.replace_once)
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
