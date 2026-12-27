"""The DE25 derivation of the board SDRAM controller shared by the standard machines.

Machines that keep their memory in the board SDRAM build
cores/fes-ramtest/rtl/sdram_addon_port.v with only its forwarded clock changed.
"""
import hashlib

# The shared SDRAM controller forwards its clock through a Cyclone V DDR
# output cell: the pin rises on the fabric falling edge. The same relation
# here is the inverted clock itself, as the DE25 ramtest controller drives it.
CLOCK_BEGIN = b"    altddio_out #(\n"
CLOCK_END = (b"        .oe_out()\n"
             b"        /* verilator lint_on PINCONNECTEMPTY */\n"
             b"    );\n")
CLOCK_AFTER = b"    assign sdram_clk = ~clk_pin;\n"


def sha(data):
    return hashlib.sha256(data).hexdigest()


def retarget_sdram(source):
    """Replace only the forwarded-clock DDR cell of sdram_addon_port."""
    if source.count(CLOCK_BEGIN) != 1 or source.count(CLOCK_END) != 1:
        raise ValueError("SDRAM controller clock adaptation contract changed")
    begin = source.index(CLOCK_BEGIN)
    end = source.index(CLOCK_END) + len(CLOCK_END)
    removed = source[begin:end]
    if (end < begin or b'.intended_device_family("Cyclone V")' not in removed or
            b".outclock(clk_pin)" not in removed or b".dataout(sdram_clk)" not in removed or
            removed.count(b"altddio_out") != 1 or b"altddio" in source[:begin] + source[end:]):
        raise ValueError("SDRAM controller clock adaptation contract changed")
    result = source[:begin] + CLOCK_AFTER + source[end:]
    return result, {"source_sha256": sha(source), "derived_sha256": sha(result),
                    "removed_sha256": sha(removed), "after": CLOCK_AFTER.decode()}
