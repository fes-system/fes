// The EDID reader and the guard that receives it, on unrelated clocks and with
// short waits. `setup_ready` and `irq_n` stand in for the HDMI setup block.
module fes_de25_edid_tb(
    input wire clk_ref, clk_sys, reset_n, guard_reset_n, setup_ready, irq_n, slave_low,
    output wire scl, sda, busy, serial,
    input wire [7:0] address, input wire read, write, input wire [31:0] writedata,
    output wire [31:0] readdata, output wire readdatavalid, writeresponsevalid,
    output wire [6:0] avm_address, output wire avm_read, avm_write,
    input wire [31:0] avm_readdata, input wire avm_readdatavalid
);
    wire master_low;
    assign sda = !(master_low || slave_low);
    reg [1:0] sda_sync, irq_sync;
    initial begin sda_sync = 2'b11; irq_sync = 2'b11; end
    always @(posedge clk_ref) begin
        sda_sync <= {sda_sync[0], sda};
        irq_sync <= {irq_sync[0], irq_n};
    end
    fes_de25_edid_reader #(.QUARTER(16'd20), .WAIT(23'd2000), .CHECKS(4'd3), .PASSES(2'd2)) reader (
        .clk(clk_ref), .reset_n(reset_n), .ready(setup_ready), .irq_n(irq_sync[1]), .sda_in(sda_sync[1]),
        .scl(scl), .sda_low(master_low), .busy(busy), .serial(serial));
    fes_de25_scanout_guard #(.TIMEOUT_CYCLES(16), .EDID(1'b1)) guard (
        .clk(clk_sys), .reset_n(guard_reset_n), .address(address), .read(read), .write(write),
        .byteenable(4'hf), .writedata(writedata), .readdata(readdata), .readdatavalid(readdatavalid),
        .writeresponsevalid(writeresponsevalid), .waitrequest(), .response(),
        .avm_address(avm_address), .avm_read(avm_read), .avm_write(avm_write), .avm_byteenable(),
        .avm_writedata(), .avm_waitrequest(1'b0), .avm_readdata(avm_readdata),
        .avm_readdatavalid(avm_readdatavalid), .avm_writeresponsevalid(1'b0), .avm_response(2'b00),
        .edid_serial(serial));
endmodule
