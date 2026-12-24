// SPDX-License-Identifier: MIT
// Run the assembled BIOS on the AT wrapper. Resetting the CPU must not
// reset the external CMOS byte, saved stack, or the test's counters.
module native_shutdown_tb;
    reg clk, reset;
    initial begin
        clk = 0;
        forever #5 clk = !clk;
    end
    wire tick, halted, unsupported, valid, write, io, out_port, inta;
    wire [23:0] addr;
    wire [15:0] data, port;
    wire [1:0] lanes;
    wire [31:0] io_data;
    logic [7:0] rom [0:65535], ram [0:8191];
    logic [6:0] index_reg;
    logic [7:0] shutdown_code;
    logic success;
    int unsigned vectors, returns;
    wire [15:0] fetched = addr[23:16] == 8'hff || addr[23:16] == 8'h0f ?
        {rom[{addr[15:1],1'b1}],rom[{addr[15:1],1'b0}]} :
        {ram[{addr[12:1],1'b1}],ram[{addr[12:1],1'b0}]};
    /* verilator lint_off PINCONNECTEMPTY */
    pc286_at_bus #(.PROTECTED_ENTRY(1)) dut (
        .clk(clk), .reset(reset), .intr(1'b0), .a20m(1'b1), .hold(1'b0), .ram_wait(1'b1),
        .rom_waits(2), .hlda(), .cpu_tick(tick), .halted(halted), .unsupported(unsupported),
        .mem_valid(valid), .mem_write(write), .mem_address(addr), .mem_lanes(lanes),
        .mem_wdata(data), .mem_done(1'b1), .mem_rdata(fetched),
        .io_valid(io), .io_write(out_port), .io_port(port), .io_size(),
        .io_wdata(io_data), .io_done(io_ack), .io_rdata({24'd0,shutdown_code}),
        .inta_valid(inta), .inta_done(1'b0), .inta_vector(8'd0)
    );
    /* verilator lint_on PINCONNECTEMPTY */
    logic io_ack;
    always @(posedge clk) begin
        io_ack <= io;
        if (reset) begin
            vectors <= 0;
            returns <= 0;
            index_reg <= 0;
            shutdown_code <= 9;
            success <= 0;
        end else begin
            assert (!unsupported && !inta);
            if (valid && addr == 24'hfffff0) vectors <= vectors + 1;
            if (valid && write) begin
                assert (addr < 8192);
                if (lanes[0]) ram[{addr[12:1],1'b0}] <= data[7:0];
                if (lanes[1]) ram[{addr[12:1],1'b1}] <= data[15:8];
            end
            if (io) case (port)
                16'h70: begin
                    assert (out_port);
                    index_reg <= io_data[6:0];
                end
                16'h71: begin
                    assert (index_reg[6:0] == 15);
                    if (out_port) begin
                        assert ((shutdown_code == 9 && io_data == 0) || (shutdown_code == 0 && io_data == 9));
                        shutdown_code <= io_data[7:0];
                        if (io_data == 0) returns <= returns + 1;
                    end else assert (shutdown_code == 9);
                end
                16'h80: begin
                    assert (out_port && io_data == 32'h28);
                    success <= 1;
                end
                default: $fatal(1, "unexpected port %h", port);
            endcase
        end
    end
    initial begin
        $readmemh("bios.hex", rom);
        $readmemh("guest.hex", ram);
        reset = 1;
        repeat (4) @(negedge clk);
        reset = 0;
        repeat (30000) begin
            @(negedge clk);
            if (tick && halted && success) begin
                assert (vectors == 3 && returns == 3 && shutdown_code == 0);
                $display("PASS PC286 AT shutdown, CPU reset and repeated CMOS 09h BIOS return");
                $finish;
            end
        end
        $fatal(1, "AT reset stalled after %0d reset vectors and %0d returns", vectors, returns);
    end
endmodule
