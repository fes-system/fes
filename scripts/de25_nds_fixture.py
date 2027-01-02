"""Prepare original hardware test cards from a sealed DS package's family revision."""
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
# The smoke checks the exact pictures produced by these programs.
# Verify all sources before passing anything to a tool. Never run a
# downloaded Makefile or allow an unreviewed assembler include or packer.
SOURCES = {
    "arm7.S": "280e569046a690b33fa1efcae3512b843f817b3459ef7f86adf64e1e3298ca25",
    "capacity9.S": "7d8395e9704fcf22b58eb939225576a6e2fa22d41ea5fd9e1b469206fb5d2ca8",
    "clock9.S": "836d35884795d5b54e31e708540f551eed58f39d3d23131a7dc2c20cfe4bf458",
    "flash7.S": "5d3f1d946264816642f189cc45059a88fdf5416fd843b7a519e75ae383dc495b",
    "kites9.S": "b159de1a7a1fa76d4c2aea2f10a71179d6ae4a26304fd1bb6f4b97e3c06ce656",
    "loopback7.S": "fe9c171f7ce3a33c9feed46ba67898d04d8095140da089a50eb6eae48658badb",
    "loopback9.S": "ba7e25f9d12e9a5e44690fdf1a46908267b4db80198f09bb31519f87ea7c6ee7",
    "parquet9.S": "f0c35313e4723118499cc7fb1d22e344d5631d3df6b114fa2aa23fe4ee0000ef",
    "regatta9.S": "f77fb267f76cb10e56cc6f3703887a7a357386e8563a3b4b302eaf334bf96555",
    "ribbons9.S": "60dccf7bbf8f7d5aa945550c79e01fe40b0d6dce0ded971cb0886a0ba3eca533",
    "save7.S": "f73504a1d712c351ebb7ca1e30e9ac9d20966d1eb844ebc6674bfe01fc04db69",
    "save9.S": "49515fbe89b16785507d9f588793efa55b517967035a8a8b516969da839bd764",
    "touch7.S": "e3c705780299202ab5eca0d218a524c59e44556389f78f5844a7ce13ef4b2b6e",
    "touch9.S": "a671ce6cde3fded1b17fb9b648cc7a8ef6436bc5103698ba4c0e3294936cc667",
    "wdepth9.S": "d1fbb4ebb3a776e7120fa78fc65c5d9d11b45166c16d50a1fd0bd504ead20243",
    "image.py": "7a825a245c54c06980b651eb7e0248eb4d85ae594e545e63f3c1406679587508",
}
# This packer adds opt-in DSi headers. Both revisions produce the same DS cards.
DSI_PACKER_SHA256 = "d1fab6fbc4c07c1b30f6d66b95f40b9fbb9d35f2c91e1972e3be5452a8573bf7"
BUTTONS = Path(__file__).parent / "powerboat/de25_nds_smoke/buttons.S"
BUTTONS_SHA256 = "be28ad59d044a7ff621055a25b109bd0a686dff0ed84839c8c353b5c7c2402ba"
CARDS = {
    "buttons": "e596527531fb2cd7bdf84bacb4536ec2bd8c66b3783f7bea1998efffbb0b24f7",
    "touch": "59d503177d3a5fe1a9c61940927fe9c6aa6dab5a0db288a9134fd4e2e45c6e1a",
    "save": "22b20e0bd63556a4f2dbd2f7764e831154d14fda91abcb4f67951564c5c37bdb",
    "capacity": "aa75916c8af32856fd4117e3fc39667a31170dfec122a4fd5675b24171e91bad",
    "clock": "5d7dcf6ec4c04abafaa50f0dd86b0eaa391563d91c4944f6742ddb8ea9eec42c",
    "flash": "68d9a7af7395df7883005fe4cea416420c829c43c251f5d6ff7ef3ad98123835",
    "kites": "2650f74f9343847f74de85520cd7a093307937177cc86eca20b451fe16ba6693",
    "parquet": "49d9b8ad76e77dafed6c9844921730feb181cbd40b5018c762ee6372dabd28e9",
    "regatta": "d1bebb6dbffc01ffc76c42222bfe3147658f4f20b072ef1e852d89e50dd01886",
    "ribbons": "7257235797a1017fb98146ff1363f3e8bd2b7536a579858a75aa5f52bfde6b11",
    "loopback": "00d8e96f41733b94ba7a9bb2063ce1820f365e48f1c866a25bcb8ef86ab15d45",
    "wdepth": "26807d01753605f6e684ba95fdbbdb645896e63de6db3733e0f5a632c27022ce",
}


def build(work, guest):
    def run(*cmd):
        subprocess.run(cmd, cwd=work, check=True, timeout=30)

    arm9 = "save9" if guest == "flash" else guest + "9"
    arm7 = "arm7" if guest in ("kites", "parquet", "ribbons", "capacity", "regatta", "wdepth") else guest + "7"
    for cpu, address in ((arm9, "0x02000000"), (arm7, "0x03800000")):
        if guest == "buttons":
            binary = cpu + ".o"
            flags = ("--defsym", "ARM7=1") if cpu == "buttons7" else ()
            run("arm-none-eabi-as", *flags, "-o", binary, "buttons.S")
        elif cpu == "clock7":
            # Clock shares one source. Its ARM7 entry is position-independent.
            binary = "clock7.o"
            run("arm-none-eabi-as", "--defsym", "ARM7=1", "-o", binary, "clock9.S")
        else:
            binary = cpu + ".elf"
            run("arm-none-eabi-as", "-o", cpu + ".o", cpu + ".S")
            run("arm-none-eabi-ld", "-Ttext=" + address, "-o", binary, cpu + ".o")
        run("arm-none-eabi-objcopy", "-O", "binary", "-j", ".text", binary, cpu + ".bin")
    run(sys.executable, "-I", "-S", "image.py", arm9 + ".bin", arm7 + ".bin", guest + ".nds")
    data = (work / (guest + ".nds")).read_bytes()
    if guest == "capacity":
        # A trimmed 64 MiB image. Both the 32 MiB constant and a
        # capacity computed solely from the upload length must fail.
        # Match the guest's aligned and unaligned reads across the
        # last complete word, ending three bytes into the next word.
        image = data[:0x14] + bytes([9]) + data[0x15:]
        return image.ljust(0x4001f8, b"\0") + b"NDS-FES"
    return data


def prepare(package, output, prebuilt=None):
    with tarfile.open(package, "r:") as archive:
        manifest = tomllib.loads(archive.extractfile("manifest.toml").read(65536).decode())
    source = manifest.get("source", {})
    revision = source.get("revision", "")
    if (manifest["core"]["id"] != "fes.nds" or source.get("repository") != REPOSITORY or
            not re.fullmatch("[a-f0-9]{40}", revision)):
        raise ValueError("expected the sealed DS family and a full revision")
    with tempfile.TemporaryDirectory(prefix="de25-nds-") as tmp:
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
            allowed = (digest, DSI_PACKER_SHA256) if name == "image.py" else (digest,)
            if hashlib.sha256(data).hexdigest() not in allowed:
                raise ValueError(f"review changed DS diagnostic source {path} before running its checks")
            (work / name).write_bytes(data)

        # This controller probe belongs to the FES input path. It also
        # runs on previously sealed family packages with the same loader.
        buttons = BUTTONS.read_bytes()
        if hashlib.sha256(buttons).hexdigest() != BUTTONS_SHA256:
            raise ValueError("review changed DS controller probe before running its checks")
        (work / "buttons.S").write_bytes(buttons)

        cards = {}
        for guest, expected in CARDS.items():
            name = guest + ".nds"
            data = (prebuilt / name).read_bytes() if prebuilt else build(work, guest)
            if hashlib.sha256(data).hexdigest() != expected:
                raise ValueError(f"{guest} card digest mismatch")
            cards[name] = data
    # No output until every card has passed. Never reuse a previous run.
    output.mkdir(mode=0o700)
    (output / "OWNER").write_text("owner: FES DE25 smoke\npurpose: DS test cards\nwhen: after kit run\n")
    for name, data in cards.items():
        (output / name).write_bytes(data)
    print(f"DS family={revision} fes_ref={family['fes_ref']}")
    for guest, digest in CARDS.items():
        print(f"{guest}.nds sha256={digest}")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--package", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True, help="new directory for verified cards")
    parser.add_argument("--prebuilt", type=Path, help="directory with all diagnostic cards on hosts without ARM binutils")
    args = parser.parse_args()
    prepare(args.package, args.output, args.prebuilt)
