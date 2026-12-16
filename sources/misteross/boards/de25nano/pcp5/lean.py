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


def configure(files):
    files = files.copy()
    machine = "pc386_machine.sv"
    at = "pc386_at_core.sv"
    system = "pc386_system.sv"
    pages = b"localparam [7:0] EMS_PAGES = 8'd128;"
    # pc386's DE25 derivation keeps the AT floppy (A: 1.44M, B: 1.2M, boot A:
    # then C:). This shell still removes the controller, so the check is that
    # those ports arrived unchanged.
    for text in (pages, b".floppy_type(FLOPPY_TYPES), .boot_device(2'd1)",
                 b".floppy_present(floppy_present)",
                 b".ems_pages(EMS_PAGES)", b"EMS_PAGES != 8'd0 ? 2'd2 : 2'd0"):
        if files[system].count(text) != 1:
            raise ValueError("DE25 machine configuration changed: " + text.decode())
    files[system] = files[system].replace(pages, b"localparam [7:0] EMS_PAGES = 8'd0;")
    # The controller is gone, so CMOS boot order stays on the hard disk even
    # though the machine advertises the AT floppy drives.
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
