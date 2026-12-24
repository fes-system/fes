// SPDX-License-Identifier: GPL-2.0-or-later
// ZX Spectrum RAM: 128 KiB in eight 16 KiB banks,
// addressed as {bank, 14-bit offset}. Port A is the CPU, port B the ULA screen
// fetch; both run on the system clock. Each bank is its own memory, so the
// ULA port reads the screen banks (5 and 7) at one offset in parallel. Each
// read has two registered stages, so data follows its address by two clocks.
// The 48K uses banks 5 at $4000, 2 at $8000 and 0 at $C000.
module spectrum_ram (
    input  wire        clk,
    input  wire        cpu_we,
    input  wire [2:0]  cpu_bank,
    input  wire [13:0] cpu_offset,
    input  wire [7:0]  cpu_wdata,
    output reg  [7:0]  cpu_rdata = 8'h00,
    input  wire [13:0] ula_offset,
    output reg  [7:0]  ula5_rdata = 8'h00,
    output reg  [7:0]  ula7_rdata = 8'h00
);
    wire [7:0] cpu_raw [0:7];
    reg [7:0] ula5_q = 8'h00, ula7_q = 8'h00;
    genvar b;
    generate for (b = 0; b < 8; b = b + 1) begin : bank
        (* ramstyle = "M10K" *) reg [7:0] mem [0:16383];
        reg [7:0] cpu_q = 8'h00;
`ifdef VERILATOR
        integer init_i;
        initial for (init_i = 0; init_i < 16384; init_i = init_i + 1) mem[init_i] = 8'h00;
`endif
        always @(posedge clk) begin
            if (cpu_we && cpu_bank == b)
                mem[cpu_offset] <= cpu_wdata;
            cpu_q <= mem[cpu_offset];
        end
        assign cpu_raw[b] = cpu_q;
        if (b == 5) begin : screen5
            always @(posedge clk) ula5_q <= mem[ula_offset];
        end else if (b == 7) begin : screen7
            always @(posedge clk) ula7_q <= mem[ula_offset];
        end
    end endgenerate

    reg [2:0] cpu_bank_q = 3'd0;
    always @(posedge clk) begin
        cpu_bank_q <= cpu_bank;
        cpu_rdata <= cpu_raw[cpu_bank_q];
        ula5_rdata <= ula5_q;
        ula7_rdata <= ula7_q;
    end
endmodule
