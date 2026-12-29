"""A made-up shell and raster part, so FES can test the video part resolver alone.

The cores that build video parts live in family repositories, and each runs
``factory_video_evidence.py`` on its own producers. Here the same cases run on
this module: it is the adapter in the source snapshot and it configures the lane.
It has the package profile of the Atari ST, the one core that has video parts.
"""
import json
from types import SimpleNamespace

from scripts import build_fes_pong as shell_recipe
from scripts.core_package import encode_manifest
from scripts.fes_build_common import _cell_counts

layout = SimpleNamespace(
    INTERFACE="fes.fabric.video.raster-rgb888", MAP="fes.atari-st-video.socket/1",
    CRAM=(1769, 3442, 2806, 5162), CLOCK="pixel_clk")
clock_producer = SimpleNamespace(
    REQUIRED_CLOCKS_MHZ={"pixel_clk": 74.25},
    cart_clock_constraints=lambda root: b"create_clock -name pixel_clk -period 13.468\n")
INPUTS = ("cores/fes-common/rtl/fes_video_part_cart.v", "scripts/coleco_expansion.py", shell_recipe.ABI_DEFINITION)


def _require(condition, message):
    if not condition:
        raise ValueError(message)


def validate_cart_timing(timing):
    measured = {}
    for name, mhz in clock_producer.REQUIRED_CLOCKS_MHZ.items():
        row = timing["fmax"][name]
        _require(row["constraint"] == mhz and row["achieved"] >= mhz, "video part misses its timing")
        measured[name] = row["achieved"]
    return measured


def validate_clocks(routed, *, layout=layout):
    top = routed["modules"]["top"]
    pins = [bits for name, cell in top["cells"].items() if name.startswith("fes_cart$")
            for bits in cell["connections"].values()]
    _require(all(bits == top["netnames"][layout.CLOCK]["bits"] for bits in pins),
             "video part is not on the pixel clock")
    return len(pins)


def package_profile(package):
    _require(package.fields["core"]["id"] == "fes.atari-st", "video part requires the fixture shell")
    return layout


def verify_companion(shell, package, read):
    _require(read(shell / "rom-map.json") == package.rom_map_bytes, "frozen firmware map differs")


def verify_part(cells):
    _require(not cells.get("MISTRAL_M10K", 0), "fixture part must not allocate RAM")


def manifest(record, evidence, repository, revision, tools):
    def interface(name, required):
        return {"id": name, "major": 1, "minor": 0, "required": required}
    return encode_manifest({
        "format": 3,
        "core": {"id": "fes.atari-st", "name": "Fixture ST", "description": "Video part fixture", "version": "0.1.0"},
        "target": {"platform": "de10_nano", "device": shell_recipe.TARGET, "programming_profile": "fes-gp-v1"},
        "payload": {"file": "core.rbf", **evidence["rbf"]},
        "abi": {"id": "fes.computer", "major": 1, "minor": 0},
        "interfaces": [interface("fes.video.fixed-720p60", True), interface("fes.keyboard.hid", True),
                       interface("fes.expansion.atari-st-bus", False), interface(layout.INTERFACE, False)],
        "build": {"id": evidence["build_id"], "repository": repository, "revision": revision,
                  "recipe_sha256": json.loads(record)["recipe_sha256"],
                  "toolchain": "; ".join(f"{name} {tools[name]}" for name in sorted(tools))},
        "rom": evidence["rom"]})


clock_producer.validate_cart_timing = validate_cart_timing
shell_producer = shell_recipe
producer = SimpleNamespace(INPUTS=INPUTS, FORBIDDEN_RESOURCES=shell_recipe.FORBIDDEN_RESOURCES,
                           package_profile=package_profile, validate_clocks=validate_clocks,
                           _cell_counts=_cell_counts)


def configure(lane, enc, sha):
    lane.producer, lane.layout, lane.inputs, lane.clocks = producer, layout, INPUTS, clock_producer
    lane.inside, lane.outside = 3443, 3441
    lane.format_version = 3
    lane.shell_members = ("rom-map.json",)
    lane.recipe = {"placer_seed": 5}
    lane.record = lambda revision, tools, execution: shell_recipe.create_build_record(
        root, REPOSITORY, revision, tools, execution=execution)  # noqa: F821
    lane.manifest = lambda record, evidence, revision, tools: manifest(
        record, evidence, REPOSITORY, revision, tools)  # noqa: F821
    lane.rom_source_size = 1024
    lane.rom_evidence = lambda data: {"rom": {
        "id": "fes.atari-st.firmware", "role": "firmware", "source_size": 1024,
        "file": "rom-map.json", "size": len(data), "sha256": sha(data)}}
    lane.timing_row = lambda name, mhz: mhz + 10
