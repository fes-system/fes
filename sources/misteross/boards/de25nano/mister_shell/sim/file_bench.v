// SPDX-License-Identifier: GPL-3.0-or-later
// Bench top for the shell's file and key paths (sim.py --file, sim/file_tb.cpp): the
// MMIO transport, the GP crossing, the file burst and the HPS link as
// fes_de25_mister_shell connects them, in front of the shell's own hps_io
// with the core's ioctl_* and PS/2 keyboard brought out to the bench.
module file_bench #(
    parameter WIDE = 1
) (
    input  wire        clk_sys,
    input  wire        core_clk,
    input  wire        reset_n,
    input  wire [5:0]  address,
    input  wire        read,
    input  wire        write,
    input  wire [3:0]  byteenable,
    input  wire [31:0] writedata,
    output wire [31:0] readdata,
    output wire        readdatavalid,
    input  wire        ioctl_wait,
    output wire        ioctl_download,
    output wire [15:0] ioctl_index,
    output wire        ioctl_wr,
    output wire [26:0] ioctl_addr,
    output wire [15:0] ioctl_dout,
    // SD slot 1 of two, a disc's: its request and the words of a sector.
    input  wire        sd_rd,
    input  wire [31:0] sd_lba,
    output wire        sd_ack,
    output wire [13:0] sd_buff_addr,
    output wire [15:0] sd_buff_dout,
    output wire        sd_buff_wr,
    output wire [10:0] ps2_key,
    output wire        ps2_kbd_clk,
    output wire        ps2_kbd_data
);
    wire run, gpo_write, gpo_busy, file_data_write, file_commit_write, file_ready, file_busy, file_fault;
    wire [31:0] gpo_data, gpi;
    wire waitrequest, writeresponsevalid;
    wire [1:0] response;
    wire display_request;
    wire [6:0] display_opcode;
    wire [7:0] display_index;
    wire [15:0] display_argument;
    /* verilator lint_off PINCONNECTEMPTY */
    fes_mister_transport transport (
        .clk(clk_sys), .reset_n(reset_n),
        .address(address), .read(read), .write(write), .byteenable(byteenable), .writedata(writedata),
        .readdata(readdata), .readdatavalid(readdatavalid), .waitrequest(waitrequest),
        .writeresponsevalid(writeresponsevalid), .response(response), .run(run),
        .gpo_write(gpo_write), .gpo_data(gpo_data), .gpo_busy(gpo_busy), .gpi(gpi),
        .display_request(display_request), .display_opcode(display_opcode),
        .display_index(display_index), .display_argument(display_argument),
        .display_response_valid(1'b0), .display_response_error(1'b0), .display_response_data(16'd0),
        .video_ready(1'b1), .picture_valid(1'b0), .picture_width(12'd0), .picture_height(12'd0),
        .uart_valid(1'b0), .uart_overflow(1'b0), .uart_data(8'd0), .uart_pop(),
        .file_data_write(file_data_write), .file_commit_write(file_commit_write),
        .file_ready(file_ready), .file_busy(file_busy), .file_fault(file_fault),
        .sdram_two_chips(1'b0)
    );
    wire [31:0] core_gpo, core_gpi;
    fes_mister_gp_crossing gp_crossing (
        .transport_clk(clk_sys), .core_clk(core_clk),
        .gpo_write(gpo_write), .gpo_data(gpo_data), .gpo_busy(gpo_busy), .gpi(gpi),
        .core_gpo(core_gpo), .core_gpi(core_gpi)
    );
    wire file_active, file_clk, data_selected, io_ack;
    wire [15:0] file_din;
    fes_mister_file_burst file_burst (
        .transport_clk(clk_sys), .data_write(file_data_write), .commit_write(file_commit_write),
        .writedata(writedata), .ready(file_ready), .busy(file_busy), .fault(file_fault),
        .core_clk(core_clk), .data_selected(data_selected), .io_ack(io_ack),
        .active(file_active), .file_clk(file_clk), .file_din(file_din)
    );
    wire [45:0] hps_bus;
    wire [15:0] io_din;
    wire io_strobe, io_uio, io_fpga;
    fes_mister_hps_link link (
        .clk(core_clk), .gp_out(core_gpo), .gp_in(core_gpi),
        .file_active(file_active), .file_clk(file_clk), .file_din(file_din),
        .data_selected(data_selected), .io_ack_out(io_ack),
        .io_din(io_din), .io_strobe(io_strobe), .io_uio(io_uio), .io_fpga(io_fpga),
        .io_dout(hps_bus[15:0]), .io_wide(hps_bus[32]), .io_wait(hps_bus[37]),
        .out_vs(1'b0), .core_vs(1'b0)
    );
    assign hps_bus[45:38] = 8'd0;
    assign hps_bus[35:33] = {io_fpga, io_uio, io_strobe};
    assign hps_bus[31:16] = io_din;

    wire [15:0] dout, sector_dout;
    wire [1:0] ack;
    wire [31:0] lba [2];
    wire [5:0] blocks [2];
    wire [WIDE ? 15 : 7:0] sector_din [2];
    assign lba[0] = 32'd0, lba[1] = sd_lba;
    assign blocks[0] = 6'd0, blocks[1] = 6'd0;
    assign sector_din[0] = '0, sector_din[1] = '0;
    assign sd_ack = ack[1];
    assign sd_buff_dout = sector_dout;
    localparam CONF_STR = {"FILE;;", "F0,BIN,Load;"};
    hps_io #(.CONF_STR(CONF_STR), .WIDE(WIDE), .VDNUM(2), .BLKSZ(3), .PS2DIV(20)) hps_io (
        .clk_sys(core_clk), .HPS_BUS(hps_bus), .EXT_BUS(),
        .ioctl_download(ioctl_download), .ioctl_index(ioctl_index), .ioctl_wr(ioctl_wr),
        .ioctl_addr(ioctl_addr), .ioctl_dout(dout[WIDE ? 15 : 7:0]), .ioctl_wait(ioctl_wait),
        .ps2_key(ps2_key), .ps2_kbd_clk_out(ps2_kbd_clk), .ps2_kbd_data_out(ps2_kbd_data),
        .ps2_kbd_clk_in(1'b1), .ps2_kbd_data_in(1'b1), .ps2_mouse_clk_in(1'b1), .ps2_mouse_data_in(1'b1),
        .ioctl_upload_req(1'b0), .ioctl_upload_index(8'd0), .ioctl_din({(WIDE ? 16 : 8){1'b0}}),
        .sd_lba(lba), .sd_blk_cnt(blocks), .sd_rd({sd_rd, 1'b0}), .sd_wr(2'b00), .sd_ack(ack),
        .sd_buff_addr(sd_buff_addr[WIDE ? 12 : 13:0]), .sd_buff_dout(sector_dout[WIDE ? 15 : 7:0]),
        .sd_buff_din(sector_din), .sd_buff_wr(sd_buff_wr)
    );
    generate if (!WIDE) begin : narrow
        assign dout[15:8] = 8'd0;
        assign sector_dout[15:8] = 8'd0;
    end else begin : words
        assign sd_buff_addr[13] = 1'b0;
    end endgenerate
    assign ioctl_dout = dout;
    /* verilator lint_on PINCONNECTEMPTY */
endmodule
