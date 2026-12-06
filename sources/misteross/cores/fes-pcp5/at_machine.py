"""Connect the DE25 P5 to the AT motherboard for simulation and diagnostic fit."""
from pathlib import Path

CONNECTION = Path(__file__).parent / 'rtl/pcp5_at_bus.svh'


def connect(system: bytes, connection: bytes) -> bytes:
    declaration = b'    fes_i386_cpu #('
    counter = b"if (cpu_retire) retired <= retired + 32'd1;"
    if system.count(declaration) != 1 or system.count(counter) != 1:
        raise ValueError('expected one CPU and one instruction counter on the AT motherboard')
    start = system.index(declaration)
    end = system.index(b'\n    );', start) + len(b'\n    );')
    return (system[:start] + connection + system[end:]).replace(
        counter, b"if (cpu_retire) retired <= retired + {30'd0,p5_retired};")
