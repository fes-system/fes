"""Wrap the single pinned upstream binary as a format-2 FES package."""
import argparse
import hashlib
from pathlib import Path

from core_package import encode_manifest, read_package
from export_core_package import _archive_bytes


REVISION = "93d359e6f23c734ae3928984e88bed1d9b53cbac"
DIGEST = "0c13347c0939f597ead5f1f835532d4508b10613e82e7316e902eabe712a9c83"


def package(rbf: Path, output: Path) -> str:
    payload = rbf.read_bytes()
    if len(payload) != 4446024 or hashlib.sha256(payload).hexdigest() != DIGEST:
        raise ValueError("expected the upstream SNES_20260823.rbf")
    fields = {
        "format": 2,
        "core": {"id": "mister.snes", "name": "MiSTer SNES",
                 "description": "DE10-Nano upstream cartridge compatibility trial",
                 "version": "2026.8.23"},
        "target": {"platform": "de10_nano", "device": "5CSEBA6U23I7",
                   "programming_profile": "mister-snes-v1"},
        "payload": {"file": "core.rbf", "size": len(payload), "sha256": DIGEST},
        "abi": {"id": "fes.application", "major": 1, "minor": 0},
        "interfaces": [{"id": interface, "major": 1, "minor": 0, "required": True}
                       for interface in ("fes.audio.pcm-s16-stereo-48k", "fes.gamepad",
                                         "fes.media.blob", "fes.media.blob-stream", "fes.video.fixed-720p60")],
        "build": {"id": DIGEST[:32], "repository": "https://github.com/MiSTer-devel/SNES_MiSTer",
                  "revision": REVISION, "recipe_sha256": hashlib.sha256(Path(__file__).read_bytes()).hexdigest(),
                  "toolchain": "upstream published RBF 2026.8.23"},
    }
    manifest = encode_manifest(fields)
    with output.open("xb") as archive:
        archive.write(_archive_bytes(manifest, payload))
    return read_package(output).package_id


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("rbf", type=Path)
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    print(package(args.rbf, args.output))
