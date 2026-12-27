"""How the factory video resolver checks the Atari ST's shell and raster parts.

``fes/core.toml`` names this module as the recipe's ``video_part.adapter``.
``scripts/factory_video_parts.py`` in the FES root imports it inside its
isolated inspector, which owns every check that is the same for all cores.
"""
import json

from scripts import build_atari_st_video_part as producer, build_fes_atari_st_oss as shell_producer, rom_map

clock_producer = producer.slot_recipe
authenticate = shell_producer._authenticate_atari_st_tools


def _require(condition, message):
    if not condition:
        raise ValueError(message)


def verify_companion(shell, package, read):
    _require(read(shell / "rom-map.json") == package.rom_map_bytes,
             "frozen firmware map differs from resolved package")


def create_build_record(root, repository, revision, tools, execution):
    return shell_producer.create_build_record(root, repository, revision, tools, execution=execution)


def shell_manifest(root, shell, package, record, summary, *, cache_root, gpu_router, gpu_backend, read):
    """Check the frozen shell's evidence and return the manifest it implies."""
    fields = json.loads(record)
    tools = authenticate(root, cache_root, gpu_router=gpu_router)
    database = rom_map.read_database(rom_map.database_root(tools["mistral"].path), shell_producer.ROM_DATABASE_SHA256)
    evidence = shell_producer.validate_build_evidence(shell, ram_database=database, gpu_backend=gpu_backend)
    mapping, map_evidence = rom_map.build_rom_map(
        database, package.payload_bytes, routed=json.loads(read(shell / "routed.json")),
        lane_rows=shell_producer.FIRMWARE_LANE_ROWS, expected_async_read=0)
    shell_producer.check_firmware_outside_sockets(mapping)
    encoded = json.dumps(mapping, sort_keys=True, separators=(",", ":"), ensure_ascii=False,
                         allow_nan=False).encode() + b"\n"
    _require(encoded == package.rom_map_bytes and summary["rom_map"] == map_evidence,
             "frozen firmware map differs from producer evidence")
    _require(read(shell / "socket.qsf") == shell_producer.socket_qsf((root / shell_producer.QSF).read_text()).encode(),
             "frozen shell constraints differ from current recipe")
    for key, value in evidence.items():
        _require(summary[key] == value if key != "route" else
                 all(summary[key].get(name) == item for name, item in value.items()),
                 "frozen shell " + key + " evidence differs")
    _require(summary["rom"] == package.fields["rom"], "frozen shell firmware receipt differs")
    return shell_producer._manifest(record, summary, fields["repository"], fields["revision"], fields["tools"])


def verify_part(cells):
    _require(not any(cells.get(name, 0) for name in ("MISTRAL_M10K", "MISTRAL_M10K_TDP")),
             "ST raster part must not allocate RAM")
