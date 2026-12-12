"""Derive the wet-fit diagnostic sampler without changing reviewed stock RTL."""

from hashlib import sha256
from pathlib import Path


STOCK_SHA256 = "346a325f2b7481567afe51441bbe6dc84b18c7a20f7bcdba96f50da8cffd9f7b"
SAMPLER_SHA256 = "475084fa6a3d9a4dc2112d511c9a88ed16dc2936b61cef6450717253b64c3a83"
ROM_SHA256 = "609f2825110330bd88cf25f69f49fa292f388a24641fabe3a31c956c5bd9cb8e"
SOURCES = ("holly_reciprocal.py", "holly_uv_reciprocal.sv")

CAPTURE = """    logic reciprocal_valid, reciprocal_zero;
    logic [1:0][17:0] reciprocal_uv, held_uv;
    logic held_zero;
    uv_reciprocal_pipe reciprocal_pipe(
        .clk, .reset, .advance(stream_advance),
        .input_valid(stream_accept && setup_valid[6]),
        .denominator, .numerator({v_sum, u_sum}),
        .output_valid(reciprocal_valid), .output_zero(reciprocal_zero), .uv(reciprocal_uv)
    );
    // Reciprocal output is ready one advance before the stock consumer
    // needs it, and unqualified data can replace it on the next edge.
    // Hold each qualified token through both original tail samples.
    always_ff @(posedge clk) if (stream_advance && reciprocal_valid) begin
        held_uv <= reciprocal_uv;
        held_zero <= reciprocal_zero;
    end
`ifdef VERILATOR
    logic held_valid;
    always_ff @(posedge clk) begin
        if (reset) held_valid <= 0;
        else if (stream_advance) begin
            held_valid <= reciprocal_valid;
            if (point_tail_valid)
                assert (held_valid) else $fatal(1,"reciprocal token not ready for original Holly tail edge");
        end
    end
`endif
"""

TAIL = """    // Keep the original two bilinear transfer edges and repeat each token
    // on the interstitial advance exactly as the old divider tail did.
    logic [1:0][17:0] bilinear_uv_first;
    always_ff @(posedge clk) if (stream_advance && bilinear_stream) begin
        bilinear_uv_first <= held_uv;
        bilinear_uv <= bilinear_uv_first;
        bilinear_divisor_zero <= {bilinear_divisor_zero[0], held_zero};
    end
    for (genvar axis = 0; axis < 2; ++axis) begin : point_round
        // The signed upper bits are equivalent to the original 14-digit
        // result with the sticky from the four omitted quotient bits.
        always_ff @(posedge clk) if (point_advance)
            point_integer[axis] <= held_uv[axis][17:4];
    end
"""


def derive(stock):
    """Replace only the streaming divider data lane and verify the resulting bytes."""
    if sha256(stock).hexdigest() != STOCK_SHA256:
        raise ValueError("stock Holly sampler differs from reviewed reciprocal derivation input")
    text = stock.decode()

    def replace_once(old, new):
        nonlocal text
        if text.count(old) != 1:
            raise ValueError("ambiguous Holly reciprocal derivation anchor")
        text = text.replace(old, new)

    def replace_region(start, stop, new):
        first = text.index(start)
        last = text.index(stop, first + len(start))
        replace_once(text[first:last], new)

    replace_once("    logic [25:0] bilinear_divisor [2];", "    logic [1:0] bilinear_divisor_zero;")
    replace_once("    logic [25:0] point_divisor [5];\n    logic [1:0] point_negative [5];\n"
                 "    logic [1:0][43:0] point_partial [5];\n", "")
    replace_region("    always_ff @(posedge clk) if (stream_accept) begin\n        point_divisor[0]",
                   "    always_ff @(posedge clk) if (point_advance) begin", CAPTURE)
    replace_once("        point_integer_zero <= point_divisor[4] == 0;", "        point_integer_zero <= held_zero;")
    replace_region("    for (genvar step = 1; step <= 3; ++step) begin : point_pair",
                   "    wire signed [14:0] stream_x", TAIL)
    replace_once("bilinear_zero <= {bilinear_zero[1:0], bilinear_divisor[1] == 0};",
                 "bilinear_zero <= {bilinear_zero[1:0], bilinear_divisor_zero[1]};")
    replace_once("    // Only the reciprocal-profile derivation exposes an early quotient.\n    wire reciprocal_valid = 1'b0;\n    wire reciprocal_zero = 1'b0;\n    wire [1:0][17:0] reciprocal_uv = '0;\n", "")
    replace_once('{(bilinear_divisor[1] == 0),bilinear_uv}', '{bilinear_divisor_zero[1],bilinear_uv}')
    helper = Path(__file__).with_name(SOURCES[1]).read_bytes()
    sampler = text.encode() + b"\n" + helper
    if sha256(sampler).hexdigest() != SAMPLER_SHA256:
        raise ValueError("generated Holly reciprocal sampler differs from reviewed RTL")
    return sampler
