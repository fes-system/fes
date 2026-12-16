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
SAMPLER_PATCH_SHA256 = "2cdce958cfd715348308eb1abc46dc6209bfa8865ecf4f8401eac951d628b8ae"
SAMPLER_SHA256 = "5ae7dd0c72faeaf7886ddc3eb307abf3408b33588a6e4ea3955b9930eab1f470"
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
MVC2_SYSTEM_VARIANTS = (
    (MVC2_SOURCES, MVC2_SYSTEM_SHA256),
    (MVC2_POLYGON_READ_SOURCES, "2759dab2d14fcbd3fecaf01ac93225a46fa589f8258c441bdf89ead1f44b8432"),
    (MVC2_LOADER_SCOPE_SOURCES, "2759dab2d14fcbd3fecaf01ac93225a46fa589f8258c441bdf89ead1f44b8432"),
    (MVC2_SCOPED_WRAPPER_PRIOR_SOURCES, "2759dab2d14fcbd3fecaf01ac93225a46fa589f8258c441bdf89ead1f44b8432"),
    (MVC2_SCOPED_WRAPPER_SOURCES, "2759dab2d14fcbd3fecaf01ac93225a46fa589f8258c441bdf89ead1f44b8432"),
)
SIDECAR_SOURCES = {"dreamcast/" + SYSTEM_RTL: SYSTEM_SHA256, "dreamcast/" + SAMPLER_RTL: SAMPLER_SHA256}
OPT_INPUTS = {VIEWPORT: VIEWPORT_SHA256, **IP_INPUTS}
COMPILED_SOURCES = {
    **{name: HOLLY + name for name in (
        *RTL, "fes_holly_bin.sv", "fes_holly_coords.sv", "fes_holly_frame.sv", "fes_holly_framebuffer.sv",
        "fes_holly_opaque.sv", "fes_holly_plod_qfifo.sv", "fes_holly_plod_setup.sv",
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
    return {**{name: sources[path] for name, path in COMPILED_SOURCES.items()},
            SYSTEM_RTL: HPS_ONLY_SYSTEM_SHA256 if hps_only_loader else SYSTEM_SHA256, SAMPLER_RTL: SAMPLER_SHA256}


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
                                     MVC2_SCOPED_WRAPPER_SOURCES)
                    and "dreamcast_lean_telemetry" not in parameters):
                continue
            if (not hps_only_loader or parameters.get("minimal_scanout") is not True
                    or parameters.get("dreamcast_lean_telemetry") != "de25-gdrom-live-counters-v1"
                    or any(sources.get(path) != digest for path, digest in expected_sources.items())):
                raise ValueError("MVC2 requires the exact lean diagnostic sources")
            source_hashes[SYSTEM_RTL] = wrapper_sha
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
