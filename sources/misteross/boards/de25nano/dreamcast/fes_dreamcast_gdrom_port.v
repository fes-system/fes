// Materialize the private HPS window as a terminal Avalon slave in Platform
// Designer. The command registers live in the separate Dreamcast board top.
module fes_dreamcast_gdrom_port (
    input wire clk, reset_n,
    input wire [5:0] address,
    input wire read, write,
    input wire burstcount, debugaccess,
    input wire [3:0] byteenable,
    input wire [31:0] writedata,
    output wire [31:0] readdata,
    output wire readdatavalid, writeresponsevalid, waitrequest,
    output wire [1:0] response,
    output wire [5:0] host_address,
    output wire host_read, host_write,
    output wire [3:0] host_byteenable,
    output wire [31:0] host_writedata,
    input wire [31:0] host_readdata,
    input wire host_readdatavalid, host_writeresponsevalid
);
    assign host_address = address;
    assign host_read = reset_n && read;
    assign host_write = reset_n && write;
    assign host_byteenable = byteenable;
    assign host_writedata = writedata;
    assign readdata = host_readdata;
    assign readdatavalid = host_readdatavalid;
    assign writeresponsevalid = host_writeresponsevalid;
    assign waitrequest = !reset_n;
    assign response = 2'b00;
endmodule
