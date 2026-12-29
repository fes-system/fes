"""The board's FPGA-only LPDDR4 (bank B) as a Platform Designer system, made by lpddr4b.tcl."""
import hashlib
from pathlib import Path

SCRIPT = "lpddr4b.tcl"
CONTROLLER = "ip/EMIF_Qsys/EMIF_Qsys_emif_ddr4a_0.ip"
RESET = "ip/EMIF_Qsys/EMIF_Qsys_reset_in.ip"
# The controller with the board's reviewed memory settings, as Quartus Pro 26.3
# writes it. It doesn't depend on the system's name or its clock rate, and IP
# generation doesn't touch it.
CONTROLLER_SHA256 = "3dbad72fa9a09ce916ab028b199c54ce087ce305f8a1c99cae807a5c17dac259"


def ip_files(system):
    """The system's IP files, which a project has to name itself."""
    return CONTROLLER, RESET, *(f"ip/{system}/{system}_{name}.ip" for name in ("fabric100", "control50"))


def command(qsys, folder, system, hz):
    """Make folder/SYSTEM.qsys, with the memory's data port at `hz`, from the script beside it."""
    folder = Path(folder).resolve()
    return [qsys, "--quartus-project=none", "--cmd=set folder {%s}; set system %s; set hz %d" % (folder, system, hz),
            "--script=" + str(folder / SCRIPT)]


def check(folder, system):
    """The system is complete, and its controller is the reviewed one."""
    folder = Path(folder)
    made = {path.relative_to(folder).as_posix() for path in folder.glob("ip/*/*.ip")}
    if not (folder / (system + ".qsys")).is_file() or made != set(ip_files(system)):
        raise ValueError("Platform Designer made no LPDDR4 system, or other IP files than its four")
    if hashlib.sha256((folder / CONTROLLER).read_bytes()).hexdigest() != CONTROLLER_SHA256:
        raise ValueError("the LPDDR4 controller differs from its reviewed settings")
