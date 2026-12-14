"""Derive the exact reviewed e625 live trace leaf for managed wet diagnostics."""

from hashlib import sha256

KEY = "aica_live_trace_ram"
OUTPUT_KEY = "aica_live_trace_rtl_sha256"
RECORD_KEYS = frozenset((KEY, OUTPUT_KEY))
POLICY = "de25-aica-live-trace-7x32-m20k-v1"
RAW_SHA256 = "71edb7ef12265c19a1e17c0ac7980c737c0f829fe7842d1d5214c2732981fe2f"
OUTPUT_SHA256 = "e625c0e5d40306f822a07aa7afdb1378655fcf76e01676cb50969ad81d3f30f1"
WRAPPER_SHA256 = "8bbd348fb78746ae8ebdd8bfb0f697b11e9c7ab0c6e0538e153c3e630349fa19"
RTL = "fes_dreamcast_aica_trace.sv"
DERIVATION = "aica_live_trace.py"


def record_fields():
    return {KEY: POLICY, OUTPUT_KEY: OUTPUT_SHA256}


def derive(raw):
    if sha256(raw).hexdigest() != RAW_SHA256:
        raise ValueError("AICA live trace raw input differs from reviewed source")
    text = raw.decode()

    def replace(before, after):
        nonlocal text
        if text.count(before) != 1:
            raise ValueError("ambiguous AICA live trace derivation anchor")
        text = text.replace(before, after, 1)

    replace('    logic [255:0] saved_sample, live_sample;\n', '    logic [255:0] saved_sample, live_sample;\n' + """`ifdef FES_DE25_GDROM_SNAPSHOT_M20K
    // Selecting 0x80 publishes the live sample. Its word zero is already
    // visible to the very next read. Every other live word is selected
    // on a later bus edge, so its RAM output can use the registered row.
    logic live_slot = 0;
    logic [31:0] live_first_word;
    logic [7:1][31:0] live_words;
`endif
""")
    replace('    assign status = {triggers,', """`ifdef FES_DE25_GDROM_SNAPSHOT_M20K
    wire [255:0] live_input = {elapsed, sample};
    // Alternate row addresses so the native read and publication never
    // collide. This retains the last published sample across reset.
    always_ff @(posedge clk) begin
        if (capture_live) begin
            live_first_word <= live_input[31:0];
            live_slot <= !live_slot;
        end
    end
    for (genvar n = 1; n < 8; ++n) begin : live_snapshot_bank
        fes_dreamcast_profile_m20k word_ram (
            .clk, .write_enable(capture_live), .write_slot({3'b0, !live_slot}), .read_slot({3'b0, live_slot}),
            .write_data(live_input[n*32+:32]), .read_data(live_words[n])
        );
    end
    assign live_sample = {live_words, live_first_word};
`ifdef VERILATOR
    // The mailbox passes the just-selected index directly on the write.
    assert property (@(posedge clk) capture_live |-> index == 8'h80);
`endif
`endif

""" + '    assign status = {triggers,')
    replace('        if (capture_live)\n            live_sample <= {elapsed, sample};\n', '`ifndef FES_DE25_GDROM_SNAPSHOT_M20K\n' + '        if (capture_live)\n            live_sample <= {elapsed, sample};\n' + '`endif\n')
    result = text.encode()
    if sha256(result).hexdigest() != OUTPUT_SHA256:
        raise ValueError("AICA live trace derived output differs from e625")
    return result
