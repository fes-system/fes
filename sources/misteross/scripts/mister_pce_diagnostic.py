"""Build the original PC Engine HuCard video, audio and input diagnostic."""
import argparse
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory


def build(output: Path, backup: bool) -> None:
    source = Path(__file__).resolve().parents[1] / "diagnostics/mister-pce"
    with TemporaryDirectory() as temporary:
        obj = Path(temporary) / "hucard.o"
        defines = ["-D", "TEST_BRAM=1"] if backup else []
        subprocess.run(["ca65", *defines, str(source / "hucard.s"), "-o", str(obj)], check=True)
        subprocess.run(["ld65", "-C", str(source / "hucard.cfg"), "-o", str(output), str(obj)], check=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path)
    parser.add_argument("--backup", action="store_true")
    args = parser.parse_args()
    build(args.output, args.backup)
