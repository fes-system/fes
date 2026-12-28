"""Prepare the original Beacon and EEPROM cards from a sealed DS package's family revision."""
import argparse
import hashlib
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import tempfile
import tomllib

if __package__:
    from . import native_core
else:
    import native_core


REPOSITORY = "https://github.com/fes-system/fes-nds"
# The smoke checks this specific guest's score bar, target order and controls.
# Verify all five blobs before passing anything to a tool. Never run a
# downloaded Makefile or allow an unreviewed assembler include or packer.
SOURCES = {
    "touch9.S": "a671ce6cde3fded1b17fb9b648cc7a8ef6436bc5103698ba4c0e3294936cc667",
    "touch7.S": "e3c705780299202ab5eca0d218a524c59e44556389f78f5844a7ce13ef4b2b6e",
    "save9.S": "49515fbe89b16785507d9f588793efa55b517967035a8a8b516969da839bd764",
    "save7.S": "f73504a1d712c351ebb7ca1e30e9ac9d20966d1eb844ebc6674bfe01fc04db69",
    "image.py": "7a825a245c54c06980b651eb7e0248eb4d85ae594e545e63f3c1406679587508",
}
BEACON = "59d503177d3a5fe1a9c61940927fe9c6aa6dab5a0db288a9134fd4e2e45c6e1a"
SAVE = "22b20e0bd63556a4f2dbd2f7764e831154d14fda91abcb4f67951564c5c37bdb"


def build(work, guest):
    def run(*cmd):
        subprocess.run(cmd, cwd=work, check=True, timeout=30)

    for cpu, address in ((guest + "9", "0x02000000"), (guest + "7", "0x03800000")):
        run("arm-none-eabi-as", "-o", cpu + ".o", cpu + ".S")
        run("arm-none-eabi-ld", "-Ttext=" + address, "-o", cpu + ".elf", cpu + ".o")
        run("arm-none-eabi-objcopy", "-O", "binary", "-j", ".text", cpu + ".elf", cpu + ".bin")
    run(sys.executable, "-I", "-S", "image.py", guest + "9.bin", guest + "7.bin", guest + ".nds")
    return (work / (guest + ".nds")).read_bytes()


def prepare(package, output, save_output, prebuilt=None, save_prebuilt=None):
    with tarfile.open(package, "r:") as archive:
        manifest = tomllib.loads(archive.extractfile("manifest.toml").read(65536).decode())
    source = manifest.get("source", {})
    revision = source.get("revision", "")
    if (manifest["core"]["id"] != "fes.nds" or source.get("repository") != REPOSITORY or
            not re.fullmatch("[a-f0-9]{40}", revision)):
        raise ValueError("expected the sealed DS family and a full revision")
    with tempfile.TemporaryDirectory(prefix="de25-beacon-") as tmp:
        work = Path(tmp)
        (work / "OWNER").write_text("owner: FES DE25 smoke\npurpose: DS diagnostic build\nwhen: after preflight\n")
        tree, family = native_core.read_family(REPOSITORY, revision, work / "family")
        if family["family"] != "nds" or "fes.nds" not in family["cores"]:
            raise ValueError("family does not supply fes.nds")
        for name, digest in SOURCES.items():
            path = "cores/fes-nds/diagnostic/" + name
            if path not in tree:
                raise ValueError(f"missing DS diagnostic source {path}")
            data = native_core.blob(work / "family", revision, path)
            if hashlib.sha256(data).hexdigest() != digest:
                raise ValueError(f"review changed DS diagnostic source {path} before running its checks")
            (work / name).write_bytes(data)

        def checked_image(guest, candidate, expected):
            data = candidate.read_bytes() if candidate else build(work, guest)
            if hashlib.sha256(data).hexdigest() != expected:
                raise ValueError(f"{guest} card digest mismatch")
            return data

        beacon = checked_image("touch", prebuilt, BEACON)
        save = checked_image("save", save_prebuilt, SAVE)
    for path, data in ((output, beacon), (save_output, save)):
        with path.open("xb") as dst:
            dst.write(data)
    print(f"DS family={revision} fes_ref={family['fes_ref']} beacon_sha256={BEACON} save_sha256={SAVE}")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--package", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--prebuilt", type=Path, help="already-built touch.nds on a host without ARM binutils")
    parser.add_argument("--save-output", type=Path, required=True)
    parser.add_argument("--save-prebuilt", type=Path, help="already-built save.nds on a host without ARM binutils")
    args = parser.parse_args()
    prepare(args.package, args.output, args.save_output, args.prebuilt, args.save_prebuilt)
