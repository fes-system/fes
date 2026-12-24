// SPDX-License-Identifier: GPL-3.0-or-later
// Bench top for the shell's file, key and disk paths (sim.py --file, sim/file_tb.cpp): the
// MMIO transport, the GP crossing, the file burst and the HPS link as
// fes_de25_mister_shell connects them, in front of the shell's own hps_io
// with the core's ioctl_*, PS/2 keyboard and SD slot 2 brought out to the bench.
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
    output wire [10:0] ps2_key,
    output wire        ps2_kbd_clk,
    output wire        ps2_kbd_data,
    output wire [2:0]  img_mounted,
    output wire        img_readonly,
    output wire [63:0] img_size,
    input  wire [31:0] sd_lba,
    input  wire [5:0]  sd_blk_cnt,
    input  wire        sd_rd,
    input  wire        sd_wr,
    output wire [2:0]  sd_ack,
    output wire [13:0] sd_buff_addr,
    output wire [15:0] sd_buff_dout,
    input  wire [15:0] sd_buff_din,
    output wire        sd_buff_wr,
    output wire        osd_status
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
        .aspect_x(13'd4), .aspect_y(13'd3), .aspect_rotation(2'd0),
        .uart_valid(1'b0), .uart_overflow(1'b0), .uart_data(8'd0), .uart_pop(),
        .file_data_write(file_data_write), .file_commit_write(file_commit_write),
        .file_ready(file_ready), .file_busy(file_busy), .file_fault(file_fault),
        .sdram_two_chips(1'b0),
        .audio_cap_csr(32'd0), .audio_cap_pop_data(32'd0),
        .audio_cap_clear(), .audio_cap_pop()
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
        .osd_status(osd_status),
        .out_vs(1'b0), .core_vs(1'b0)
    );
    assign hps_bus[45:38] = 8'd0;
    assign hps_bus[35:33] = {io_fpga, io_uio, io_strobe};
    assign hps_bus[31:16] = io_din;

    wire [15:0] dout;
    wire [15:0] sd_dout;
    wire [31:0] slot_lba [3];
    wire [5:0] slot_blk_cnt [3];
    wire [WIDE ? 15 : 7:0] slot_din [3];
    assign slot_lba[0] = ~sd_lba, slot_lba[1] = ~sd_lba, slot_lba[2] = sd_lba;
    assign slot_blk_cnt[0] = 6'd0, slot_blk_cnt[1] = 6'd0, slot_blk_cnt[2] = sd_blk_cnt;
    assign slot_din[0] = '1, slot_din[1] = '1, slot_din[2] = sd_buff_din[WIDE ? 15 : 7:0];
    localparam CONF_STR = {"FILE;;", "F0,BIN,Load;"};
    hps_io #(.CONF_STR(CONF_STR), .WIDE(WIDE), .PS2DIV(20), .VDNUM(3)) hps_io (
        .clk_sys(core_clk), .HPS_BUS(hps_bus), .EXT_BUS(),
        .ioctl_download(ioctl_download), .ioctl_index(ioctl_index), .ioctl_wr(ioctl_wr),
        .ioctl_addr(ioctl_addr), .ioctl_dout(dout[WIDE ? 15 : 7:0]), .ioctl_wait(ioctl_wait),
        .img_mounted(img_mounted), .img_readonly(img_readonly), .img_size(img_size),
        .sd_lba(slot_lba), .sd_blk_cnt(slot_blk_cnt), .sd_rd({sd_rd, 2'b00}), .sd_wr({sd_wr, 2'b00}),
        .sd_ack(sd_ack), .sd_buff_addr(sd_buff_addr[WIDE ? 12 : 13:0]), .sd_buff_dout(sd_dout[WIDE ? 15 : 7:0]),
        .sd_buff_din(slot_din), .sd_buff_wr(sd_buff_wr),
        .ps2_key(ps2_key), .ps2_kbd_clk_out(ps2_kbd_clk), .ps2_kbd_data_out(ps2_kbd_data),
        .ps2_kbd_clk_in(1'b1), .ps2_kbd_data_in(1'b1), .ps2_mouse_clk_in(1'b1), .ps2_mouse_data_in(1'b1),
        .ioctl_upload_req(1'b0), .ioctl_upload_index(8'd0), .ioctl_din({(WIDE ? 16 : 8){1'b0}})
    );
    generate if (!WIDE) begin : narrow
        assign dout[15:8] = 8'd0;
        assign sd_dout[15:8] = 8'd0;
    end else begin : words
        assign sd_buff_addr[13] = 1'b0;
    end endgenerate
    assign sd_buff_dout = sd_dout;
    assign ioctl_dout = dout;
    /* verilator lint_on PINCONNECTEMPTY */
endmodule
