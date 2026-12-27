// SPDX-License-Identifier: GPL-3.0-or-later
// An older 68EC020 (its modules renamed ref68k*) beside the current one, on the same
// inputs. `bad` rises when a pin, the program counter or the opcode differs, or, as an
// instruction starts, a register or the flags.
module lockstep (
    input  logic        clk, rst, clk_en_p, clk_en_n,
    input  logic        init,           // load both register files from seed
    input  logic [31:0] seed,
    input  logic [31:0] data_in,
    input  logic [1:0]  dsack_n,
    input  logic        berr_n, avec_n, br_n, cdis_n, reset_in_n, halt_in_n,
    input  logic [2:0]  ipl_n,
    output logic        as_n, rw, halt_out,
    output logic [2:0]  fc,
    output logic        bad, insn,
    output logic        fault,          // a bus or address error, or RTE from one
    output logic [15:0] ir
);
    typedef struct packed {
        logic [31:0] addr, data;
        logic [2:0]  fc;
        logic [1:0]  siz;
        logic        as_n, ds_n, rw, rmc_n, data_oe, bg_n, bus_oe, reset_out, halt_out;
    } pins_t;
    pins_t a, b;
`define PINS(x) .addr(x.addr), .data_out(x.data), .fc(x.fc), .siz(x.siz), .as_n(x.as_n), .ds_n(x.ds_n), .rw(x.rw), \
        .rmc_n(x.rmc_n), .data_oe(x.data_oe), .bg_n(x.bg_n), .bus_oe(x.bus_oe), .reset_out(x.reset_out), .halt_out(x.halt_out)
`define INPUTS .clk, .rst, .clk_en_p, .clk_en_n, .data_in, .dsack_n, .berr_n, .avec_n, .ipl_n, .br_n, .cdis_n, \
        .reset_in_n, .halt_in_n
    ref68k old  (`INPUTS, `PINS(a));
    m68020 dut  (`INPUTS, `PINS(b));
    assign {as_n, rw, halt_out, fc} = {a.as_n, a.rw, a.halt_out, a.fc};
    assign ir = `OLD.r.ir;

    logic regs, pins, state, start;
    always_comb begin
        start = `OLD.r.st == 0;                              // S_START
        regs = `OLD.r.ccr != dut.cpu.r.ccr;
        for (int i = 0; i < 18; i++) if (`OLD.rf[i] != dut.cpu.rf[i]) regs = 1'b1;
        pins = {a.fc, a.siz, a.as_n, a.ds_n, a.rw, a.rmc_n, a.data_oe, a.bg_n, a.bus_oe, a.reset_out, a.halt_out} !=
               {b.fc, b.siz, b.as_n, b.ds_n, b.rw, b.rmc_n, b.data_oe, b.bg_n, b.bus_oe, b.reset_out, b.halt_out} ||
               (!a.as_n && a.addr != b.addr) || (a.data_oe && a.data != b.data);
        state = {`OLD.r.ir, `OLD.r.t1, `OLD.r.t0, `OLD.r.s, `OLD.r.ms, `OLD.r.im} !=
                {dut.cpu.r.ir, dut.cpu.r.t1, dut.cpu.r.t0, dut.cpu.r.s, dut.cpu.r.ms, dut.cpu.r.im} || `OLD.pcq != dut.cpu.pcq;
    end
    always_ff @(posedge clk) begin
        bad  <= !init && !rst && (pins || state || (start && regs));
        insn <= clk_en_p && start;
        fault <= `OLD.flt || dut.cpu.flt || `OLD.r.fmt == 4'hB;
        if (init) for (int i = 0; i < 18; i++) begin
            `OLD.rf[i] <= seed * (2 * i + 3);
            dut.cpu.rf[i] <= seed * (2 * i + 3);
        end
    end
endmodule
