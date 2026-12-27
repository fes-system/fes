"""The Atari ST's shell and raster part, for FES's factory video part evidence cases.

``tests/factory_video_evidence.py`` in the FES root runs this inside its
fixture process, with ``root`` and ``REPOSITORY`` set.
"""
from scripts import atari_st_video_parts, build_atari_st_video_part, build_fes_atari_st_oss


def configure(lane, enc, sha):
    lane.producer = build_atari_st_video_part
    lane.layout = atari_st_video_parts
    lane.inputs = build_atari_st_video_part.INPUTS
    lane.clocks = build_atari_st_video_part.slot_recipe
    lane.strict = True
    lane.inside, lane.outside = 3443, 3441
    lane.format_version = 3
    lane.shell_members = ("rom-map.json",)
    lane.recipe = {"placer_seed": 5}
    lane.record = lambda revision, tools, execution: build_fes_atari_st_oss.create_build_record(
        root, REPOSITORY, revision, tools, execution=execution)  # noqa: F821
    lane.manifest = lambda record, evidence, revision, tools: build_fes_atari_st_oss._manifest(
        record, evidence, REPOSITORY, revision, tools)  # noqa: F821
    lane.rom_source_size = 1024
    lane.rom_evidence = lambda data: {"rom": {
        "id": "fes.atari-st.firmware", "role": "firmware", "source_size": 1024,
        "file": "rom-map.json", "size": len(data), "sha256": sha(data)}}
    lane.timing_row = lambda name, mhz: mhz + 10
