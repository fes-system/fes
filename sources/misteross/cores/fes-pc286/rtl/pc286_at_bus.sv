// SPDX-License-Identifier: MIT

// Connect native 286 local bus cycles to the AT memory and ISA endpoints.
// The ISA endpoint acknowledges one INTA pulse per request.
module pc286_at_bus #(
    parameter integer FABRIC_HZ = 100_000_000,
    parameter bit PROTECTED_ENTRY = 0
) (
    input wire clk, reset, intr, a20m, hold, ram_wait,
    input wire [1:0] rom_waits,
    output wire hlda,
    output wire cpu_tick, halted, unsupported,
    // Keep the address and lanes stable until the memory endpoint responds.
    output wire mem_valid, mem_write,
    output wire [23:0] mem_address,
    output wire [1:0] mem_lanes,
    output wire [15:0] mem_wdata,
    input wire mem_done,
    input wire [15:0] mem_rdata,
    // The AT decoder takes a byte or word right-aligned on the request.
    output wire io_valid, io_write,
    output wire [15:0] io_port,
    output wire [1:0] io_size,
    output wire [31:0] io_wdata,
    input wire io_done,
    input wire [31:0] io_rdata,
    output wire inta_valid,
    input wire inta_done,
    input wire [7:0] inta_vector
);
    localparam logic [3:0] INTA = 0, MEM_READ = 5, MEM_WRITE = 6,
                           IO_READ = 9, IO_WRITE = 10, CODE = 13;
    wire [3:0] status;
    wire [23:0] address;
    wire [1:0] lanes;
    wire [15:0] wdata;
    wire target_valid;

    wire is_io = status == IO_READ || status == IO_WRITE;
    wire is_inta = status == INTA;
    wire irq_response = is_inta && inta_done;
    wire io_response = is_io && io_done;
    wire ready = irq_response || io_response || (mem_valid && mem_done);
    wire [15:0] bus_rdata = is_inta ? {8'hff, lanes[0] ? inta_vector : 8'hff} :
                            is_io ? (lanes == 2'b10 ? {io_rdata[7:0], 8'hff} : io_rdata[15:0]) :
                            mem_rdata;

    // 82C212 RB7, normal DRAM and unshadowed firmware. The VGA
    // aperture supplies its own READY. Delay the request, so even an
    // immediate memory endpoint sees a single write per aligned beat.
    wire memory = status == CODE || status == MEM_READ || status == MEM_WRITE;
    wire vga = mem_address[23:17] == 7'h05;
    wire rom = mem_address[23:16] == 8'hff ||
               mem_address[23:18] == 6'h03;
    wire [1:0] waits = vga ? 2'd0 : rom ? rom_waits : {1'b0, ram_wait};
    logic [1:0] elapsed;
    always_ff @(posedge clk) begin
        if (reset || !target_valid) elapsed <= 0;
        else if (memory && cpu_tick && elapsed < waits) elapsed <= elapsed + 1'd1;
    end
    assign mem_valid = target_valid && memory && elapsed == waits;
    assign mem_write = status == MEM_WRITE;
    // The board decodes the top ROM alias ahead of the A20 gate for reset.
    assign mem_address = a20m && address[23:16] != 8'hff ?
                         address & 24'hefffff : address;
    assign mem_lanes = lanes;
    assign mem_wdata = wdata;

    // The decoder can accept a new request on the fabric edge that returns
    // its reply. Suppress the old request while the CPU captures that reply.
    assign io_valid = target_valid && is_io && !io_done;
    assign inta_valid = target_valid && is_inta && !inta_done;
    assign io_write = status == IO_WRITE;
    assign io_port = address[15:0];
    assign io_size = lanes == 2'b11 ? 2'd1 : 2'd0;
    assign io_wdata = lanes == 2'b10 ? {24'd0, wdata[15:8]} : {16'd0, wdata};

    /* verilator lint_off PINCONNECTEMPTY */
    pc286_native_cpu #(.FABRIC_HZ(FABRIC_HZ), .PROTECTED_ENTRY(PROTECTED_ENTRY)) cpu (
        .clk(clk), .reset(reset), .intr(intr), .hold(hold), .hlda(hlda),
        .cpu_tick(cpu_tick), .phase(), .status(status), .address(address),
        .lanes(lanes), .wdata(wdata), .target_valid(target_valid),
        .target_done(ready), .target_rdata(bus_rdata), .cycle_complete(),
        .halted(halted), .unsupported(unsupported)
    );
    /* verilator lint_on PINCONNECTEMPTY */
    wire unused = ^io_rdata[31:16];
endmodule
