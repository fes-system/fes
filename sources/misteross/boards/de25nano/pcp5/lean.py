"""Board-only derivation of the no-EMS, no-floppy shell diagnostic."""
import hashlib


def replace_instance(source, declaration, expected, assignments):
    if source.count(declaration) != 1:
        raise ValueError("missing or duplicate instance: " + declaration.decode())
    start = source.index(declaration)
    end = source.index(b"\n    );", start) + len(b"\n    );")
    if hashlib.sha256(source[start:end]).hexdigest() != expected:
        raise ValueError("instance ports changed: " + declaration.decode())
    return source[:start] + assignments + source[end:]


# The DE25 pc386 derivation now fits the AT floppy drives. This configuration
# has only ATA storage: put back the ATA-only storage endpoint and machine
# ports the derivation produced before the floppy drives (#384).
FLOPPY_CAPABILITY = (b".ENABLE_WALL_CLOCK(1),\n"
                     b"        .ENABLE_PC_FLOPPY(1)\n")
FLOPPY_TYPES = (b"    // The floppy drives (docs/design/pc386-removable-media.md, slice F3, as\n"
                b'    // decided on #1694): A: is a 3.5" 1.44M drive and B: a 5.25" 1.2M one\n'
                b"    // (CMOS types 4 and 2), and the machine boots like an AT, A: then C:\n"
                b"    // (boot device 1: CMOS 3Dh=21h, 38h=30h, 2Dh bit 5).\n"
                b"    localparam [5:0] FLOPPY_TYPES = {3'd2, 3'd4};   // {B:, A:}\n")
FLOPPY_PORTS = (b"        .floppy_type(FLOPPY_TYPES), .boot_device(2'd1),\n"
                b"        .floppy_present(floppy_present), .floppy_write_protect(floppy_write_protect),\n"
                b"        .floppy_two_sided(floppy_two_sided), .floppy_cylinders(floppy_cylinders), .floppy_spt(floppy_spt),\n"
                b"        .fdc_frozen(fdc_frozen), .fdc_busy(fdc_busy), .fdc_fenced(fdc_fenced), .fdc_written(fdc_written),\n"
                b"        .floppy_verify(floppy_verify), .floppy_sectors(floppy_sectors), .floppy_crc(floppy_crc),\n"
                b"        .floppy_verify_done(floppy_verify_done), .floppy_verify_match(floppy_verify_match),\n")
ATA_ONLY_PORTS = (b"        .floppy_type(6'd0), .boot_device(2'd0),\n"
                  b"        .floppy_present(2'd0), .floppy_write_protect(2'd0),\n"
                  b"        .floppy_two_sided(2'd0), .floppy_cylinders(14'd0), .floppy_spt(12'd0),\n"
                  b"        /* verilator lint_off PINCONNECTEMPTY */\n"
                  b"        .fdc_frozen(1'b0), .fdc_busy(fdc_busy), .fdc_fenced(fdc_fenced), .fdc_written(),\n"
                  b"        .floppy_verify(2'd0), .floppy_sectors(26'd0), .floppy_crc(64'd0),\n"
                  b"        .floppy_verify_done(), .floppy_verify_match(),\n"
                  b"        /* verilator lint_on PINCONNECTEMPTY */\n")
FLOPPY_HOLD = b"        ddr_hold <= drained && !verifying && !(|floppy_verify);\n"
STORAGE_START = b"    // The floppy drives A: and B: (fes.media.pc-floppy, units 1 and 2) take\n"
STORAGE_END = (b"        .exec_reset(exec_reset), .execution_accepted(execution_accepted),\n"
               b"        .disk_state")
STORAGE_SHA256 = "c83af7ac25b76ee8f26c56d328f87fa665256b555814dab0b33734bd6e718051"
STORAGE_AFTER = (b"    fes_computer_storage #(.ENABLE_ATA_DISK(1), .ENABLE_DATA(1), .ENABLE_WALL_CLOCK(1)) storage (\n"
                 b"        .clk(clk), .request(storage_request), .opcode(storage_opcode), .index(storage_index),\n"
                 b"        .argument(storage_argument), .response_valid(storage_response_valid),\n"
                 b"        .response_error(storage_response_error), .response_data(storage_response_data),\n")


def ata_only(source):
    """pc386_system with the floppy media split and its machine ports removed."""
    for before, after in ((FLOPPY_CAPABILITY, b".ENABLE_WALL_CLOCK(1)\n"),
                          (FLOPPY_TYPES, b"    wire fdc_busy, fdc_fenced;\n"),
                          (FLOPPY_PORTS, ATA_ONLY_PORTS),
                          (FLOPPY_HOLD, b"        ddr_hold <= drained && !verifying;\n")):
        if source.count(before) != 1:
            raise ValueError("DE25 floppy configuration changed: " + before.decode().strip().splitlines()[0])
        source = source.replace(before, after)
    if source.count(STORAGE_START) != 1 or source.count(STORAGE_END) != 1:
        raise ValueError("DE25 floppy storage boundary changed")
    first, last = source.index(STORAGE_START), source.index(STORAGE_END)
    if first >= last or hashlib.sha256(source[first:last]).hexdigest() != STORAGE_SHA256:
        raise ValueError("DE25 floppy storage block changed")
    return source[:first] + STORAGE_AFTER + source[last:]


def configure(files):
    files = files.copy()
    machine = "pc386_machine.sv"
    at = "pc386_at_core.sv"
    system = "pc386_system.sv"
    files[system] = ata_only(files[system])
    pages = b"localparam [7:0] EMS_PAGES = 8'd128;"
    for text in (pages, b".floppy_type(6'd0), .boot_device(2'd0)", b".floppy_present(2'd0)",
                 b".ems_pages(EMS_PAGES)", b"EMS_PAGES != 8'd0 ? 2'd2 : 2'd0"):
        if files[system].count(text) != 1:
            raise ValueError("DE25 machine configuration changed: " + text.decode())
    files[system] = files[system].replace(pages, b"localparam [7:0] EMS_PAGES = 8'd0;")
    # The standard firmware can try a floppy as its second boot device even
    # when the drive type is zero. This configuration has only ATA storage.
    rtc = "pc386_rtc.sv"
    for expr, selected in (
        (b"config_value = {boot_device == 2'd2 ? 4'h1 : 4'h3, 4'h0};", b"config_value = 8'h00;"),
        (b"config_value = boot_device == 2'd1 ? 8'h21 : boot_device == 2'd2 ? 8'h23 : 8'h12;",
         b"config_value = 8'h02;"),
    ):
        if files[rtc].count(expr) != 1:
            raise ValueError("DE25 BIOS boot-order configuration changed")
        files[rtc] = files[rtc].replace(expr, selected)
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
    files[machine] = replace_instance(
        files[machine], b"    pc386_floppy_verify floppy_verify_pass (",
        "82fcde596981f6f11d1d9868b35c8ac0cbdb3a50292c97b83cc4565f1f1f2c91", b"""    assign floppy_verify_done = 2'd0;
    assign floppy_verify_match = 1'b0;
    assign fdc_waitrequest = 1'b0;
    assign fdc_readdatavalid = 1'b0;
    assign fv_address = 29'd0;
    assign fv_burstcount = 8'd0;
    assign fv_read = 1'b0;
    assign fv_write = 1'b0;
    assign fv_writedata = 64'd0;
    assign fv_byteenable = 8'd0;""")
    files[at] = replace_instance(
        files[at], b"    pc386_fdc #(.US_N(US_N), .US_D(US_D)) fdc (",
        "21b66f2f39ff39bec889f271e47392df50e76529351851de5a017723ca6e7923", b"""    assign fdc_data = 8'hff;
    assign irq6 = 1'b0;
    assign fdc_drq = 1'b0;
    assign fdc_dack_done = fdc_dack_valid;
    assign fdc_dack_rdata = 8'hff;
    assign fdc_address = 29'd0;
    assign fdc_burstcount = 8'd0;
    assign fdc_read = 1'b0;
    assign fdc_write = 1'b0;
    assign fdc_writedata = 64'd0;
    assign fdc_byteenable = 8'd0;
    assign fdc_busy = 1'b0;
    assign fdc_fenced = 1'b1;
    assign fdc_written = 2'd0;""")
    return files
