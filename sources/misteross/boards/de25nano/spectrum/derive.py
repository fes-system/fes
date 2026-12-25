"""DE25 derivations of the unchanged DE10 ZX Spectrum machine sources."""
import hashlib

ROM_BEFORE = (b"    spectrum_rom #(.ROM_FILE(ROM_FILE)) rom (\n"
              b"        .clk(clk_sys), .address({rom_page, cpu_a[13:0]}), .data(rom_data)\n"
              b"    );\n")
ROM_AFTER = (b"    fes_spectrum_firmware_rom #(.KIB(FIRMWARE_KIB)) rom (\n"
             b"        .clk(clk_sys), .address({rom_page, cpu_a[13:0]}), .data(rom_data),\n"
             b"        .write_addr(firmware_write_addr), .write_data(firmware_write_data),\n"
             b"        .write_enable(firmware_write_enable)\n"
             b"    );\n")
PORTS_BEFORE = b"    output wire [15:0] cpu_pc\n);\n"
PORTS_AFTER = (b"    output wire [15:0] cpu_pc,\n"
               b"    // Launch-time firmware (fes.fabric.firmware-upload), written while held.\n"
               b"    input  wire [17:0] firmware_write_addr,\n"
               b"    input  wire [15:0] firmware_write_data,\n"
               b"    input  wire [1:0]  firmware_write_enable\n);\n")
PARAMETER_BEFORE = (b"module spectrum_machine #(\n"
                    b'    parameter ROM_FILE = "build/diagnostics/fes-spectrum/firmware.hex"\n'
                    b") (\n")
PARAMETER_AFTER = (b"module spectrum_machine #(\n"
                   b"    parameter integer FIRMWARE_KIB = 160\n"
                   b") (\n")
# The DE10 machine's reset is one combinational term that reaches some 4,500
# registers; Quartus signoff refuses the register behind it for endpoint tension
# (TMC-20602). Here the term is registered, with a preserved copy for the CPU and
# one for each disk controller. Every copy asserts and releases on the same clock,
# one clock after the DE10's term, and the paging registers see the snapshot's
# reset delayed with it. The snapshot's and the disk's resets last 64 clocks.
RESET_GROUPS = ("machine_reset", "reset_cpu", "reset_beta", "reset_upd765")
RESET_BEFORE = b"    wire machine_reset = reset | restore_reset | disk_boot;\n"
RESET_AFTER = (b"    // DE25: the machine reset is registered, in copies; see derive.py.\n"
               b"    wire machine_reset_next = reset | restore_reset | disk_boot;\n"
               b"    reg restore_reset_q = 1'b0;\n" +
               b"".join(b"    (* preserve, dont_merge *) reg " + g.encode() + b" = 1'b1;\n" for g in RESET_GROUPS) +
               b"    always @(posedge clk_sys) begin\n"
               b"        restore_reset_q <= restore_reset;\n" +
               b"".join(b"        " + g.encode() + b" <= machine_reset_next;\n" for g in RESET_GROUPS) +
               b"    end\n")
RESET_USES = (
    (b".clk(clk_sys), .reset(machine_reset), .ce_p(cpu_ce_p)", b".clk(clk_sys), .reset(reset_cpu), .ce_p(cpu_ce_p)", 1),
    (b".reset(machine_reset | ~pentagon)", b".reset(reset_beta | ~pentagon)", 1),
    (b".reset(machine_reset | ~amstrad)", b".reset(reset_upd765 | ~amstrad)", 1),
    (b"pentagon && disk_ready && !restore_reset", b"pentagon && disk_ready && !restore_reset_q", 2),
)
# Inferred memories whose Cyclone V block hint is the only family dependence.
RAM_FILES = {"spectrum_ram.v": 1, "spectrum_tape.v": 1}


def sha(data):
    return hashlib.sha256(data).hexdigest()


def _derive(source, replacements, label):
    result = source
    for before, after, count in replacements:
        if result.count(before) != count:
            raise ValueError(label + " adaptation contract changed")
        result = result.replace(before, after)
    return result, {"source_sha256": sha(source), "derived_sha256": sha(result),
                    "changes": [{"before": a.decode(), "after": b.decode(), "count": n}
                                for a, b, n in replacements]}


def retarget_machine(source):
    """Swap the linked ROM lanes for the uploaded firmware RAM and register the machine reset."""
    return _derive(source, ((PARAMETER_BEFORE, PARAMETER_AFTER, 1), (ROM_BEFORE, ROM_AFTER, 1),
                            (PORTS_BEFORE, PORTS_AFTER, 1), (RESET_BEFORE, RESET_AFTER, 1), *RESET_USES),
                   "Spectrum machine")


def retarget_ram(name, source):
    """Block RAM hints for this family."""
    return _derive(source, ((b'ramstyle = "M10K"', b'ramstyle = "M20K"', RAM_FILES[name]),),
                   "Spectrum " + name)


TRANSPORT_MARKER = b"// Atomic register transport shared by the bring-up and standard-core wrappers.\n"


def transport(source):
    """Atomic register transport slice from the ZX81 computer file."""
    if source.count(TRANSPORT_MARKER) != 1:
        raise ValueError("DE25 computer transport boundary changed")
    body = source[source.index(TRANSPORT_MARKER):]
    result = b'`include "fes_computer.vh"\n`include "generated/fes_de25_computer.vh"\n' + body
    return result, {"source_sha256": sha(source), "derived_sha256": sha(result),
                    "selection": "fes_de25_computer_transport and its two includes"}
