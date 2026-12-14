"""Use the DE25 hard RAM for the target100 video-to-machine bundles."""
import re

RTL = "pcp5_status_snapshot.sv", "pcp5_cdc_ram.sv"
DISPLAY_CDC = "fes_display_cdc.v"


def once(source, old, new):
    if source.count(old) != 1:
        raise ValueError("P5 video crossing changed at " + old.splitlines()[0].decode())
    return source.replace(old, new)


def derive(files, rtl):
    files = files.copy()
    files["pc386_system.sv"] = once(
        files["pc386_system.sv"], b"pc386_snapshot #(.W(64)) pixel_counts (",
        b"pcp5_status_snapshot #(.W(64)) pixel_counts (")
    name = "pc386_presenter.sv"
    presenter = files[name]
    # Keep the existing named TimeQuest min/max/net/data/skew endpoints at the
    # receive side of the RAM. Rename the original *pixel* registers so no
    # obsolete pixel-to-machine fabric paths are silently covered by them.
    fields = rb"epoch|shown_buffer|width|height|request_limit"
    start = presenter.index(b"    // ===== System clock")
    pixel, machine = presenter[:start], presenter[start:]
    pixel = re.sub(rb"\b(" + fields + rb"|request_toggle)\b", rb"pixel_\1", pixel)
    if re.search(rb"\b(" + fields + rb"|request_toggle)\b", pixel):
        raise ValueError("original P5 fetch fields remain in the pixel logic")
    mailbox = b"""    // Publish a settled window one pixel edge after setup. Ordinary
    // updates are at least one raster line apart. Keep a reset publication
    // equally coherent if reset lands immediately after a window update:
    // don't recycle a slot until the three-stage receiver has read it.
    reg request_toggle = 0;
    reg [3:0] fetch_publish_gap = 0;
    wire fetch_write_addr = !pixel_reset && pixel_request_toggle;
    wire fetch_write = fetch_publish_gap == 0 && request_toggle != fetch_write_addr;
    wire [33:0] fetch_write_data = pixel_reset ? 34'd0 :
        {pixel_epoch, pixel_shown_buffer, pixel_width, pixel_height, pixel_request_limit};
    always @(posedge pixel_clk) begin
        if (fetch_write) begin
            request_toggle <= fetch_write_addr;
            fetch_publish_gap <= 4'd8;
        end else if (fetch_publish_gap != 0)
            fetch_publish_gap <= fetch_publish_gap - 4'd1;
    end
    wire [33:0] fetch_read_data;
    wire fetch_read = !reset && request_sync[2] != request_sync[1];
    pcp5_cdc_ram #(.W(34)) fetch_payload (
        .wr_clk(pixel_clk), .wr(fetch_write), .wr_addr(fetch_write_addr), .wr_data(fetch_write_data),
        .rd_clk(clk), .rd(fetch_read), .rd_addr(request_sync[1]), .rd_data(fetch_read_data)
    );
    reg [1:0] fetch_inflight;
    reg [1:0] epoch, shown_buffer;
    reg [9:0] width, height, request_limit;
    always @(posedge clk) begin
        if (reset) begin
            fetch_inflight <= 0;
            {epoch, shown_buffer, width, height, request_limit} <= 0;
        end else begin
            fetch_inflight <= {fetch_inflight[0], fetch_read};
            if (fetch_inflight[0])
                {epoch, shown_buffer, width, height, request_limit} <= fetch_read_data;
        end
    end
"""
    marker = b"    (* async_reg = \"true\" *) reg [2:0] request_sync;\n"
    machine = once(machine, marker, marker + mailbox)
    machine = once(machine, b"            if (request_sync[2] != request_sync[1]) begin\n"
                            b"                // Fields are stable: they change a row or more before the toggle.",
                            b"            if (fetch_inflight[1]) begin")
    files[name] = pixel + machine
    control, native = RTL
    module = b"module pcp5_cdc_ram #("
    header, separator, _ = rtl[native].partition(b"\n);")
    if header.count(module) != 1 or not separator:
        raise ValueError("P5 hard RAM declaration changed")
    files[control] = rtl[control]
    files["pcp5_cdc_ram_decl.sv"] = header.replace(module, b"(* blackbox *) " + module) + separator + b"\nendmodule\n"
    return files


def check_netlist(netlist):
    """Prove the flattened board still connects both ports to distinct clocks."""
    for instance, width in ((b"pixel_counts_payload", 64), (b"machine_presenter_fetch_payload", 34)):
        binding = re.findall(rb"pcp5_cdc_ram\s*#\(\s*\.W\(([^)]*)\)\s*\)\s+"
                             + instance + rb"\s*\(([^;]*)\);", netlist)
        if len(binding) != 1:
            raise ValueError("missing hardened P5 mailbox " + instance.decode())
        raw_width, ports = binding[0]
        parsed = re.fullmatch(rb"(?:\d+'s?d)?(\d+)", raw_width.strip())
        if (parsed is None or int(parsed[1]) != width or not re.search(rb"\.wr_clk\(pixel_clk\)", ports)
                or not re.search(rb"\.rd_clk\(clk\)", ports)):
            raise ValueError("P5 mailbox width or clocks changed at " + instance.decode())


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


def fit_evidence(report, display_reply=False):
    """Reject native compilation that didn't place the true dual-clock RAMs."""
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
    instances = {"system|pixel_counts_payload": 64, "system|machine_presenter_fetch_payload": 34}
    if display_reply:
        instances["display|crossing|reply_payload"] = 17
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
