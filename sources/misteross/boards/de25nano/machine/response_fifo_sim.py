#!/usr/bin/env python3
"""Simulate a generated DE25 project's response FIFO in register and memory-block storage.

pc386's RegisteredBoard.generate sets USE_MEMORY_BLOCKS on two generated FIFOs. This runs
the project's own generated altera_avalon_sc_fifo at both shapes (274 bits by 193 with packets, and
295 bits by 16 without) under random traffic, four million clocks each:

  pair   register storage beside memory blocks, the same stimulus: ready, valid, data and the packet
         marks must agree on every clock, through random resets;
  model  each storage against a queue: what it hands back is what it accepted, in order, held while
         stalled, with the depth it was given and one clock from a write to an empty FIFO's output.

The stimulus holds writes off for --settle clocks after a reset (default 2). The FIFO registers
its reset, so a write in the first clock after release is outside its contract: register storage
loses it and stays wrong, which --settle 0 shows; it is not a difference this check accepts.

Example:
  python3 boards/de25nano/machine/response_fifo_sim.py --project OUT/combined/hps/project \\
      --verilator CACHE/tools/verilator/SLOT/install/bin/verilator
"""
from pathlib import Path
import argparse
import importlib.util
import re
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent


def load_model_shapes():
    build = HERE.parent / "pc386/build.py"
    spec = importlib.util.spec_from_file_location("de25_pc386_response_fifo_sim_shapes", build)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module.RESPONSE_FIFO_SIM_SHAPES


MODELED_SHAPES = load_model_shapes()

PAIR = r'''// Two copies of each generated FIFO, register storage against memory blocks, same stimulus.
module pair #(parameter int W = 8, B = 8, S = 1, D = 16, C = 0, E = 0, PK = 0, F = 0, L = 1, SF = 0, R = 1) (input logic clk, reset, in_valid, sop, eop, out_ready,
                                                              input logic [W-1:0] din, output logic bad);
    logic [1:0] in_ready, out_valid, osop, oeop;
    logic [1:0][W-1:0] dout;
    for (genvar m = 0; m < 2; m++) begin : g
        begin : p
        FIFO_MODULE #(.SYMBOLS_PER_BEAT(S), .BITS_PER_SYMBOL(B), .FIFO_DEPTH(D),
                .CHANNEL_WIDTH(C), .ERROR_WIDTH(E), .USE_PACKETS(PK), .USE_FILL_LEVEL(F), .EMPTY_LATENCY(L),
                .USE_MEMORY_BLOCKS(m), .USE_STORE_FORWARD(SF), .USE_ALMOST_FULL_IF(0), .USE_ALMOST_EMPTY_IF(0),
                .EMPTY_WIDTH(1), .MEM_TYPE("M20K"), .SYNC_RESET(R)) f (
                .clk, .reset, .in_data(din), .in_valid, .in_ready(in_ready[m]), .in_startofpacket(sop), .in_endofpacket(eop),
                .out_data(dout[m]), .out_valid(out_valid[m]), .out_ready, .out_startofpacket(osop[m]), .out_endofpacket(oeop[m]),
                .csr_address(2'b0), .csr_read(1'b0), .csr_write(1'b0), .csr_readdata(), .csr_writedata(32'b0),
                .almost_full_data(), .almost_empty_data(), .in_empty(1'b0), .out_empty(), .in_error(1'b0), .out_error(),
                .in_channel(1'b0), .out_channel());
        end
    end
    // Data and packet marks count only while valid; the handshake always.
    assign bad = in_ready[0] != in_ready[1] || out_valid[0] != out_valid[1]
              || (out_valid[0] && (dout[0] != dout[1] || (PK != 0 && (osop[0] != osop[1] || oeop[0] != oeop[1]))));
endmodule
module tb;
    logic clk = 0, reset = 1;
    logic in_valid, sop, eop, out_ready;
    logic [@MAX_WIDTH_MINUS_ONE@:0] din;
    logic [1:0] bad;
    pair #(.W(@PERIPH_WIDTH@), .B(@PERIPH_BITS@), .S(@PERIPH_SYMBOLS@), .D(@PERIPH_DEPTH@), .C(@PERIPH_CHANNEL@), .E(@PERIPH_ERROR@), .PK(@PERIPH_PACKETS@), .F(@PERIPH_FILL@), .L(@PERIPH_LATENCY@), .SF(@PERIPH_STORE_FORWARD@), .R(@PERIPH_SYNC_RESET@)) p
        (.clk, .reset, .in_valid, .sop, .eop, .out_ready, .din(din[@PERIPH_WIDTH_MINUS_ONE@:0]), .bad(bad[0]));
    pair #(.W(@AXI_WIDTH@), .B(@AXI_BITS@), .S(@AXI_SYMBOLS@), .D(@AXI_DEPTH@), .C(@AXI_CHANNEL@), .E(@AXI_ERROR@), .PK(@AXI_PACKETS@), .F(@AXI_FILL@), .L(@AXI_LATENCY@), .SF(@AXI_STORE_FORWARD@), .R(@AXI_SYNC_RESET@)) a
        (.clk, .reset, .in_valid, .sop, .eop, .out_ready, .din(din[@AXI_WIDTH_MINUS_ONE@:0]), .bad(bad[1]));
    int settle = 8; int S = 8; initial void'($value$plusargs("S=%d", S)); int errors = 0, phase = 0, wr = 0, rd = 0, fulls = 0;
    always #5 clk = !clk;
    always @(negedge clk) begin
        // Phases change the fill and drain rates so both FIFOs run full, empty and in between.
        if ($urandom_range(0, 4999) == 0) phase = $urandom_range(0, 5);
        in_valid = phase == 0 ? 1'b1 : phase == 1 ? ($urandom_range(0, 9) != 0) : phase == 2 ? ($urandom_range(0, 9) == 0) : $urandom_range(0, 1);
        out_ready = phase == 0 ? ($urandom_range(0, 9) == 0) : phase == 1 ? ($urandom_range(0, 3) == 0) : phase == 2 ? 1'b1 : phase == 5 ? 1'b1 : $urandom_range(0, 1);
        if (reset) settle = S; else if (settle != 0) settle--;
        if (settle != 0) in_valid = 1'b0;   // the FIFO registers its reset
        din = @MAX_WIDTH@'({$urandom, $urandom, $urandom, $urandom, $urandom, $urandom, $urandom, $urandom, $urandom, $urandom});
        sop = $urandom_range(0, 3) == 0; eop = $urandom_range(0, 3) == 0;
        if ($urandom_range(0, 199999) == 0) reset = 1; else if (reset && $urandom_range(0, 3) == 0) reset = 0;
    end
    always @(posedge clk) if (!reset) begin
        if (|bad) begin errors++; if (errors < 8) $display("mismatch %b at %0t", bad, $time); end
        if (in_valid && p.g[0].p.f.in_ready) wr++;
        if (!p.g[0].p.f.in_ready) fulls++;
        if (out_ready && p.g[0].p.f.out_valid) rd++;
    end
    initial begin
        #40 reset = 0;
        #40000000;
        $display("RESULT pair writes %0d reads %0d full %0d errors %0d", wr, rd, fulls, errors);
        $finish;
    end
endmodule
'''
MODEL = r'''// Each generated FIFO, in each storage mode, against a queue: it must hand back exactly what it accepted,
// in order, with the packet marks, and hold its output while valid and not taken.
module one #(parameter int W = 8, B = 8, S = 1, D = 16, C = 0, E = 0, PK = 0, F = 0, L = 1, SF = 0, R = 1, M = 0)
        (input logic clk, reset, in_valid, sop, eop, out_ready, input logic [W-1:0] din);
    logic in_ready, out_valid, osop, oeop; logic [W-1:0] dout;
    FIFO_MODULE #(.SYMBOLS_PER_BEAT(S), .BITS_PER_SYMBOL(B), .FIFO_DEPTH(D),
        .CHANNEL_WIDTH(C), .ERROR_WIDTH(E), .USE_PACKETS(PK), .USE_FILL_LEVEL(F), .EMPTY_LATENCY(L),
        .USE_MEMORY_BLOCKS(M), .USE_STORE_FORWARD(SF), .USE_ALMOST_FULL_IF(0), .USE_ALMOST_EMPTY_IF(0),
        .EMPTY_WIDTH(1), .MEM_TYPE("M20K"), .SYNC_RESET(R)) f (
        .clk, .reset, .in_data(din), .in_valid, .in_ready, .in_startofpacket(sop), .in_endofpacket(eop),
        .out_data(dout), .out_valid, .out_ready, .out_startofpacket(osop), .out_endofpacket(oeop),
        .csr_address(2'b0), .csr_read(1'b0), .csr_write(1'b0), .csr_readdata(), .csr_writedata(32'b0),
        .almost_full_data(), .almost_empty_data(), .in_empty(1'b0), .out_empty(), .in_error(1'b0), .out_error(),
        .in_channel(1'b0), .out_channel());
    logic [W+1:0] q[$]; logic [W+1:0] held; logic holding = 0;
    int errors = 0, wr = 0, rd = 0, maxfill = 0, lat1 = 0, latn = 0; longint t_empty_wr = -1; longint cyc = 0;
    always @(posedge clk) begin
        cyc++;
        if (reset) begin q.delete(); holding = 0; t_empty_wr = -1; end
        else begin
            logic [W+1:0] got; got = PK != 0 ? {osop, oeop, dout} : {2'b0, dout};
            if (out_valid) begin
                if (q.size() == 0 || q[0] != got) begin errors++; if (errors < 4) $display("%m: wrong data at %0d (queue %0d)", cyc, q.size()); end
                if (holding && held != got) begin errors++; if (errors < 4) $display("%m: output moved while held at %0d", cyc); end
                if (t_empty_wr >= 0) begin if (cyc - t_empty_wr == 1) lat1++; else latn++; t_empty_wr = -1; end
            end
            holding = out_valid && !out_ready; held = got;
            if (out_valid && out_ready) begin void'(q.pop_front()); rd++; end
            if (in_valid && in_ready) begin
                if (q.size() == 0 && !out_valid) t_empty_wr = cyc;
                q.push_back(PK != 0 ? {sop, eop, din} : {2'b0, din}); wr++;
            end
            if (q.size() > maxfill) maxfill = q.size();
        end
    end
    final $display("RESULT model W %0d B %0d S %0d D %0d C %0d E %0d PK %0d F %0d L %0d SF %0d R %0d M %0d writes %0d reads %0d held %0d latency1 %0d other %0d errors %0d",
        W, B, S, D, C, E, PK, F, L, SF, R, M, wr, rd, maxfill, lat1, latn, errors);
endmodule
module sb;
    logic clk = 0, reset = 1, in_valid, sop, eop, out_ready; logic [@MAX_WIDTH_MINUS_ONE@:0] din; int phase = 0, settle = 8; int S = 8; initial void'($value$plusargs("S=%d", S));
    always #5 clk = !clk;
    for (genvar m = 0; m < 2; m++) begin : mode
        one #(.W(@PERIPH_WIDTH@), .B(@PERIPH_BITS@), .S(@PERIPH_SYMBOLS@), .D(@PERIPH_DEPTH@), .C(@PERIPH_CHANNEL@), .E(@PERIPH_ERROR@), .PK(@PERIPH_PACKETS@), .F(@PERIPH_FILL@), .L(@PERIPH_LATENCY@), .SF(@PERIPH_STORE_FORWARD@), .R(@PERIPH_SYNC_RESET@), .M(m)) periph
            (.clk, .reset, .in_valid, .sop, .eop, .out_ready, .din(din[@PERIPH_WIDTH_MINUS_ONE@:0]));
        one #(.W(@AXI_WIDTH@), .B(@AXI_BITS@), .S(@AXI_SYMBOLS@), .D(@AXI_DEPTH@), .C(@AXI_CHANNEL@), .E(@AXI_ERROR@), .PK(@AXI_PACKETS@), .F(@AXI_FILL@), .L(@AXI_LATENCY@), .SF(@AXI_STORE_FORWARD@), .R(@AXI_SYNC_RESET@), .M(m)) axi
            (.clk, .reset, .in_valid, .sop, .eop, .out_ready, .din(din[@AXI_WIDTH_MINUS_ONE@:0]));
    end
    always @(negedge clk) begin
        if ($urandom_range(0, 4999) == 0) phase = $urandom_range(0, 5);
        in_valid = phase == 0 ? 1'b1 : phase == 1 ? ($urandom_range(0, 9) != 0) : phase == 2 ? ($urandom_range(0, 9) == 0) : $urandom_range(0, 1);
        out_ready = phase == 0 ? ($urandom_range(0, 9) == 0) : phase == 1 ? ($urandom_range(0, 3) == 0) : phase == 2 ? 1'b1 : phase == 5 ? 1'b1 : $urandom_range(0, 1);
        if (reset) settle = S; else if (settle != 0) settle--;
        if (settle != 0) in_valid = 1'b0;   // the FIFO registers its reset
        din = @MAX_WIDTH@'({$urandom, $urandom, $urandom, $urandom, $urandom, $urandom, $urandom, $urandom, $urandom, $urandom});
        sop = $urandom_range(0, 3) == 0; eop = $urandom_range(0, 3) == 0;

    end
    initial begin #40 reset = 0; #40000000 $finish; end
endmodule
'''


def fifo_source(project):
    found = sorted(Path(project).glob("peripheral_subsys/peripheral_subsys/altera_avalon_sc_fifo_*/synth/*.v"))
    if len(found) != 1:
        raise ValueError("generated altera_avalon_sc_fifo not found exactly once")
    text = found[0].read_text()
    names = re.findall(r"^module\s+(\w+)", text, re.M)
    if len(names) != 1:
        raise ValueError("generated FIFO source holds more than one module")
    return found[0], text, names[0]


def ram_stub(text):
    """altera_syncram's interface as the FIFO instantiates it; EMPTY_LATENCY 1 does not elaborate it."""
    start = text.index("altera_syncram # (")
    block = text[start:text.index(");", start)]
    name = re.search(r"\)\s*(\w+)\s*\(", block)
    parameters = re.findall(r"\.(\w+)\s*\(", block[:name.start()])
    ports = re.findall(r"\.(\w+)\s*\(", block[name.start():])
    return ("module altera_syncram #(" + ", ".join(f"parameter {p} = 0" for p in parameters) + ") (" +
            ", ".join(("output" if p in ("q_a", "q_b", "eccstatus") else "input") + f" wire [1023:0] {p}" for p in ports) +
            ");\n  assign q_a = 0; assign q_b = 0; assign eccstatus = 0;\nendmodule\n")


def _shape_tokens(shapes):
    substitutions = {}
    widths = {}
    for label, name in (("AXI", "f2sdram_write"), ("PERIPH", "memory_cdc_read")):
        shape = shapes[name]
        width = int(shape["SYMBOLS_PER_BEAT"]) * int(shape["BITS_PER_SYMBOL"])
        widths[label] = width
        for key, token in (("BITS_PER_SYMBOL", "BITS"), ("SYMBOLS_PER_BEAT", "SYMBOLS"),
                           ("FIFO_DEPTH", "DEPTH"), ("CHANNEL_WIDTH", "CHANNEL"),
                           ("ERROR_WIDTH", "ERROR"), ("USE_PACKETS", "PACKETS"),
                           ("USE_FILL_LEVEL", "FILL"), ("EMPTY_LATENCY", "LATENCY"),
                           ("USE_STORE_FORWARD", "STORE_FORWARD"), ("SYNC_RESET", "SYNC_RESET")):
            substitutions[f"@{label}_{token}@"] = shape[key]
        substitutions[f"@{label}_WIDTH@"] = str(width)
        substitutions[f"@{label}_WIDTH_MINUS_ONE@"] = str(width - 1)
    max_width = max(widths.values())
    substitutions["@MAX_WIDTH@"] = str(max_width)
    substitutions["@MAX_WIDTH_MINUS_ONE@"] = str(max_width - 1)
    return substitutions


def rendered_benchmarks(shapes=MODELED_SHAPES):
    substitutions = _shape_tokens(shapes)
    rendered = []
    for bench in (PAIR, MODEL):
        for token, value in substitutions.items():
            bench = bench.replace(token, value)
        rendered.append(bench)
    return rendered


def run(project, verilator, settle, work):
    source, text, module = fifo_source(project)
    (work / "stub.sv").write_text(ram_stub(text))
    results = []
    for (name, bench, top) in zip(("pair", "model"), rendered_benchmarks(), ("tb", "sb")):
        (work / f"{name}.sv").write_text(bench.replace("FIFO_MODULE", module))
        subprocess.run([str(verilator), "--binary", "--timing", "-Wno-fatal", "-Wno-WIDTH", "-Wno-UNOPTFLAT",
                        "-Wno-PINMISSING", "--top-module", top, "-Mdir", str(work / name), "-j", "8",
                        str(work / f"{name}.sv"), str(work / "stub.sv"), str(source)],
                       check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        output = subprocess.run([str(work / name / ("V" + top)), f"+S={settle}"], check=True,
                                capture_output=True, text=True).stdout
        results += [line for line in output.splitlines() if line.startswith("RESULT ")]
    return results


def check(results, shapes=MODELED_SHAPES):
    """One pair line and four model lines, traffic in each, no error, and the depth each was given."""
    pair = [dict(zip(line.split()[2::2], map(int, line.split()[3::2]))) for line in results if " pair " in line]
    model = [dict(zip(("W", "B", "S", "D", "C", "E", "PK", "F", "L", "SF", "R", "M"),
                      map(int, line.split()[3:27:2])),
                  **dict(zip(line.split()[26::2], map(int, line.split()[27::2]))))
             for line in results if " model " in line]
    if len(pair) != 1 or len(model) != 4:
        raise ValueError("response FIFO simulation printed an unexpected summary")
    if pair[0]["errors"] or pair[0]["writes"] < 1000000 or pair[0]["full"] < 100000:
        raise ValueError("register and memory-block storage differ, or the run was not exercised")
    for row in model:
        if row["errors"] or row["other"] or row["held"] != row["D"] or row["writes"] < 1000000 or not row["latency1"]:
            raise ValueError(f"response FIFO storage {row['M']} at depth {row['D']} differs from a queue")
    expected = set()
    for shape in shapes.values():
        width = int(shape["SYMBOLS_PER_BEAT"]) * int(shape["BITS_PER_SYMBOL"])
        expected.update((width, int(shape["BITS_PER_SYMBOL"]), int(shape["SYMBOLS_PER_BEAT"]),
                         int(shape["FIFO_DEPTH"]), int(shape["CHANNEL_WIDTH"]), int(shape["ERROR_WIDTH"]),
                         int(shape["USE_PACKETS"]), int(shape["USE_FILL_LEVEL"]), int(shape["EMPTY_LATENCY"]),
                         int(shape["USE_STORE_FORWARD"]), int(shape["SYNC_RESET"]), mode)
                        for mode in (0, 1))
    actual = {(row["W"], row["B"], row["S"], row["D"], row["C"], row["E"], row["PK"], row["F"],
               row["L"], row["SF"], row["R"], row["M"]) for row in model}
    if actual != expected:
        raise ValueError("response FIFO simulation did not run both storages at the generated model shapes")


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--project", type=Path, required=True, help="a generated combined/hps/project")
    parser.add_argument("--verilator", type=Path, required=True)
    parser.add_argument("--settle", type=int, default=2, help="clocks without a write after a reset")
    args = parser.parse_args(argv)
    with tempfile.TemporaryDirectory() as work:
        results = run(args.project, args.verilator, args.settle, Path(work))
    print("\n".join(results))
    try:
        check(results)
    except ValueError as error:
        print("response FIFO storage: " + str(error), file=sys.stderr)
        return 1
    print("response FIFO storage: register and memory-block storage agree (host simulation only)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
