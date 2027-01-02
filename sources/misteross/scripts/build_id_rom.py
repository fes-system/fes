"""The build ID outside the fit: cores/fes-common/rtl/fes_build_id_rom.v's contents.

Quartus fits a design with PLACEHOLDER in fes-build-id.mif. The producer then
writes the package's build ID there, and `quartus_cdb --update_mif` and
`quartus_asm` put it in the programming file without another fit. So the same
design has the same placement and timing whatever its build ID is (#1228).
"""
from __future__ import annotations

from pathlib import Path
import re

from scripts import quartus_tools  # noqa: F401  (its import makes every Quartus launch hold the lease)

RTL = "cores/fes-common/rtl/fes_build_id_rom.v"
MIF = "fes-build-id.mif"
# Every column of its four words holds both a 0 and a 1, so synthesis can trim
# no output of the RAM as a constant.
PLACEHOLDER = "5aa53cc396690ff0a55ac33c6996f00f"


def mif(build_id: str) -> str:
    """The memory file for a build ID of 32 lowercase hexadecimal digits, its lowest word first."""
    if not isinstance(build_id, str) or re.fullmatch(r"[0-9a-f]{32}", build_id) is None:
        raise ValueError("build ID must be 32 lowercase hexadecimal characters")
    words = "".join(f"{n} : {build_id[24 - 8 * n:32 - 8 * n]};\n" for n in range(4))
    return f"DEPTH = 4;\nWIDTH = 32;\nADDRESS_RADIX = DEC;\nDATA_RADIX = HEX;\nCONTENT BEGIN\n{words}END;\n"


def write(project: Path, build_id: str) -> None:
    (Path(project) / MIF).write_text(mif(build_id), encoding="utf-8")


def update_commands(quartus_sh: Path, revision: str) -> list[list[str]]:
    """The commands, run in the project, that put its memory files in the programming file."""
    quartus_sh = Path(quartus_sh)
    return [[str(quartus_sh.with_name("quartus_cdb")), revision, "-c", revision, "--update_mif"],
            [str(quartus_sh.with_name("quartus_asm")), revision, "-c", revision]]


def check_fit(report: str, count: int) -> None:
    """Require the fit report to place exactly count build ID memories in block RAM.

    Another number means an ID was trimmed away, or that the ID update would
    not reach the memory the design reads."""
    table = report.split("; Fitter RAM Summary ", 1)
    if len(table) != 2:
        raise ValueError("the fit report has no RAM summary")
    memories = 0
    for line in table[1].splitlines()[1:]:
        if not line.startswith((";", "+")):
            break
        cells = [cell.strip() for cell in line.split(";")]
        if MIF in cells:
            if not cells[2].startswith(("M10K", "M20K")):
                raise ValueError(f"the build ID is in {cells[2]}, not block RAM")
            memories += 1
    if memories != count:
        raise ValueError(f"the fit has {memories} build ID memories, not {count}")
