"""Use the DE25 hard RAM for the high-clock display reply crossing."""

RTL = ("pcp5_cdc_ram.sv",)
DISPLAY_CDC = "fes_display_cdc.v"


def once(source, old, new):
    if source.count(old) != 1:
        raise ValueError("P5 video crossing changed at " + old.splitlines()[0].decode())
    return source.replace(old, new)


def derive_display_reply(source):
    """Keep the request path and toggles. Put the acknowledged reply in RAM."""
    declaration = b"    reg [16:0] returned_payload = 17'd0;\n"
    # Quartus still times returned_payload -> response_error/response_data
    # with the unchanged named 17-bit min/max/net/data/skew SDC constraint.
    # The receiver doesn't read until the original acknowledgement crosses,
    # and keeps busy until its registered copy is published. There are no
    # execution resets in this transport, including while a reply is in flight.
    source = once(source, declaration, declaration + b"""    reg reply_read_done = 1'b0, reply_copy_done = 1'b0;
    wire [16:0] reply_read_data;
    wire reply_read;
    pcp5_cdc_ram #(.W(17)) reply_payload (
        .wr_clk(pixel_clk), .wr(pixel_request && pixel_response_valid),
        .wr_addr(request_sync[1]), .wr_data({pixel_response_error, pixel_response_data}),
        .rd_clk(clk_sys), .rd(reply_read), .rd_addr(request_tag), .rd_data(reply_read_data)
    );
""")
    sync = b'    (* async_reg = "true" *) reg [1:0] response_sync = 2\'d0;\n'
    source = once(source, sync, sync + b"""    assign reply_read = busy && response_sync[1] == request_tag && !reply_read_done && !reply_copy_done;
""")
    edge = b"        response_sync <= {response_sync[0], response_tag};\n"
    source = once(source, edge, edge + b"""        reply_read_done <= reply_read;
        reply_copy_done <= reply_read_done;
        if (reply_read_done) returned_payload <= reply_read_data;
""")
    source = once(source, b"end else if (busy && response_sync[1] == request_tag) begin",
                          b"end else if (reply_copy_done) begin")
    return once(source, b"            returned_payload <= {pixel_response_error, pixel_response_data};\n", b"")


def check_display_clocks(files):
    """Bind the native reply's clock pins through both board hierarchy levels."""
    bindings = (
        ("fes_de25_pc386_standard.v", b" display (\n        .machine_clk(machine_clk), .clk_sys(clk_sys), .reset_n(scanout_reset_n),"),
        ("fes_de25_min_session_display.v", b"fes_display_cdc crossing (\n        .clk_sys(machine_clk), .pixel_clk(clk_sys),"),
        (DISPLAY_CDC, b".wr_clk(pixel_clk), .wr(pixel_request && pixel_response_valid),"),
        (DISPLAY_CDC, b".rd_clk(clk_sys), .rd(reply_read), .rd_addr(request_tag),"),
    )
    for file, pins in bindings:
        if files[file].count(pins) != 1:
            raise ValueError("P5 display reply clock binding changed in " + file)


def fit_evidence(report):
    """Reject native compilation that didn't place the display reply as a true dual-clock RAM."""
    section = report.split("; Fitter RAM Summary ", 1)
    if len(section) != 2:
        raise ValueError("Quartus did not report fitted RAMs")
    rows = [[cell.strip() for cell in line.split(";")[1:-1]]
            for line in section[1].splitlines()[1:] if line.startswith(";")]
    required = ("Name", "Type", "Mode", "Clock Mode", "Port A Depth", "Port A Width",
                "Port B Depth", "Port B Width", "M20K blocks")
    if not rows or not set(required) <= set(rows[0]):
        raise ValueError("Quartus fitted RAM report changed")
    header = rows[0]
    evidence = {}
    instances = {"display|crossing|reply_payload": 17}
    for instance, width in instances.items():
        bank = [dict(zip(header, row)) for row in rows
                if row and "|" + instance + "|" in row[0]]
        if (len(bank) != 1 or any(bank[0][field] != expected for field, expected in
                (("Type", "M20K"), ("Mode", "Simple Dual Port"), ("Clock Mode", "Dual Clocks"),
                 ("Port A Depth", "2"), ("Port B Depth", "2"),
                 ("Port A Width", str(width)), ("Port B Width", str(width))))
                or float(bank[0]["M20K blocks"]) < 1):
            raise ValueError("Quartus did not place the intended dual-clock M20K: " + instance)
        evidence[instance.split("|")[-1]] = {field: bank[0][field] for field in required}
    return evidence
