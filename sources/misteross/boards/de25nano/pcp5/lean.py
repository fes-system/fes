"""Board-only derivation of the PCP5 motherboard: the DE25 pc386 board without its EMS board or CD-ROM."""
import hashlib


def replace_instance(source, declaration, expected, assignments):
    if source.count(declaration) != 1:
        raise ValueError("missing or duplicate instance: " + declaration.decode())
    start = source.index(declaration)
    end = source.index(b"\n    );", start) + len(b"\n    );")
    if hashlib.sha256(source[start:end]).hexdigest() != expected:
        raise ValueError("instance ports changed: " + declaration.decode())
    return source[:start] + assignments + source[end:]


def configure(files):
    files = files.copy()
    machine = "pc386_machine.sv"
    system = "pc386_system.sv"
    pages = b"localparam [7:0] EMS_PAGES = 8'd128;"
    for text in (pages, b".ems_pages(EMS_PAGES)", b"EMS_PAGES != 8'd0 ? 2'd2 : 2'd0"):
        if files[system].count(text) != 1:
            raise ValueError("DE25 machine configuration changed: " + text.decode())
    files[system] = files[system].replace(pages, b"localparam [7:0] EMS_PAGES = 8'd0;")
    # The machine's attributes now route E0000-EFFFF to physical RAM.
    # Complete a stray MMIO read of the missing frame with open-bus data.
    files[machine] = replace_instance(
        files[machine], b"    pc386_ems ems (",
        "b1f9d64ac3a39230e7ff67024c7ee872971adf8c3dfa064f92c66a42b2947768", b"""    reg missing_frame_read;
    always @(posedge clk)
        missing_frame_read <= !reset && mem_valid && ems_select && !mem_write;
    assign ems_ready = 1'b1;
    assign ems_rvalid = missing_frame_read;
    assign ems_rdata = 32'hffffffff;
    assign ems_dma_done = 1'b0;
    assign ems_dma_rdata = 8'hff;
    assign ems_address = 29'd0;
    assign ems_read = 1'b0;
    assign ems_write = 1'b0;
    assign ems_writedata = 64'd0;
    assign ems_byteenable = 8'd0;""")
    # No CD-ROM on the secondary IDE channel. The DE25 system has no CD
    # media yet (cd_present is 0), and the controller does not fit beside
    # the P5. 170h-177h and 376h read the open bus and IRQ 15 stays low,
    # as before the drive was added.
    at_core = "pc386_at_core.sv"
    files[at_core] = replace_instance(
        files[at_core],
        b"    pc386_atapi #(.RESET_CLOCKS(ATA_RESET_CLOCKS), .RATE_N(CD_RATE_N), .RATE_D(CD_RATE_D)) atapi (",
        "ab2a27a3271022a06ca95ea1f2def604bbd3142654560ca3a03aec17b8a554eb", b"""    wire [31:0] unused_cd = CD_RATE_N ^ CD_RATE_D ^ {31'd0, cd_present ^ cd_hold ^ atapi_waitrequest ^ atapi_readdatavalid};
    assign atapi_data = 16'hffff;
    assign irq15 = 1'b0;
    assign cd_busy = 1'b0;
    assign atapi_address = 29'd0;
    assign atapi_burstcount = 8'd0;
    assign atapi_read = 1'b0;
    assign atapi_write = 1'b0;
    assign atapi_writedata = 64'd0;
    assign atapi_byteenable = 8'd0;""")
    return files
