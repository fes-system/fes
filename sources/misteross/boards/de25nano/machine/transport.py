"""The DE25 computer's atomic register transport, sliced from the shared computer file.

Standard machines and diagnostics that talk fes.computer through the HPS GP
registers build this slice from zx81-hps/fes_de25_computer.v unchanged.
"""
import hashlib

TRANSPORT_MARKER = b"// Atomic register transport shared by the bring-up and standard-core wrappers.\n"


def sha(data):
    return hashlib.sha256(data).hexdigest()


def transport(source):
    """Atomic register transport slice from the ZX81 computer file."""
    if source.count(TRANSPORT_MARKER) != 1:
        raise ValueError("DE25 computer transport boundary changed")
    body = source[source.index(TRANSPORT_MARKER):]
    result = b'`include "fes_computer.vh"\n`include "generated/fes_de25_computer.vh"\n' + body
    return result, {"source_sha256": sha(source), "derived_sha256": sha(result),
                    "selection": "fes_de25_computer_transport and its two includes"}
