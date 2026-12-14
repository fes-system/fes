"""Prepare the DE25 City sampler and ROMs for Holly's Verilator targets."""

from hashlib import sha256
from pathlib import Path
import sys

from boards.de25nano.dreamcast import build, holly_city, holly_gouraud, holly_reciprocal


def stage(directory):
    rtl = build.RTL / "holly"
    stock = (rtl / build.HOLLY_SAMPLER_RTL).read_bytes()
    sampler = holly_city.derive_sampler(holly_gouraud.derive(holly_reciprocal.derive(stock)))
    directory.mkdir(parents=True, exist_ok=True)
    (directory / build.HOLLY_SAMPLER_RTL).write_bytes(sampler)
    holly_city.stage_assets(directory, rtl)
    for name, digest in ((build.HOLLY_RECIPROCAL_ROM, holly_reciprocal.ROM_SHA256),
                         (build.HOLLY_GOURAUD_ROM, holly_gouraud.ROM_SHA256)):
        data = (rtl / name).read_bytes()
        if sha256(data).hexdigest() != digest:
            raise ValueError(f"{name} differs from the reviewed City ROM")
        (directory / name).write_bytes(data)
    # Verilator -F resolves these names relative to the generated file.
    (directory / "city.f").write_text("\n".join((build.HOLLY_SAMPLER_RTL, *holly_city.RTL)) + "\n")


if __name__ == "__main__":
    stage(Path(sys.argv[1]))
