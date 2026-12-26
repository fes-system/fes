// SPDX-License-Identifier: GPL-3.0-or-later
// The CD path for its bench: the slave, the drive stand-in on its channel D
// and the MCD221 the drive's frames go to, with both host sides, the DMA
// handshake and the disc brought out.
module cdi_cd_top (
    input  logic        clk, reset,
    input  logic        s_cs, s_we,
    input  logic [3:0]  s_rs,
    input  logic [7:0]  s_wdata,
    output logic        s_ack,
    output logic [7:0]  s_rdata,
    output logic        s_irq,
    input  logic        c_cs, c_we,
    input  logic [13:1] c_addr,
    input  logic [15:0] c_wdata,
    output logic        c_ack,
    output logic [15:0] c_rdata,
    output logic        c_irq,
    output logic        dma_req,
    input  logic        dma_ack, dma_dtc, dma_done,
    output logic [15:0] dma_wdata,
    input  logic [15:0] dma_rdata,
    input  logic        disc_present,
    input  logic [19:0] disc_frames,
    input  logic [23:0] disc_leadout,
    output logic        media_req,
    output logic [19:0] media_frame,
    input  logic        media_valid,
    input  logic [7:0]  media_data,
    output logic        tray_open,
    output logic        audio_ce,
    output logic signed [15:0] audio_left, audio_right
);
    logic       send, sent, ready, take, rx_valid, rx_q, rx_end;
    logic [7:0] to_host, from_host, rx_data;
    // verilator lint_off PINCONNECTEMPTY
    cdi_slave slave (
        .clk, .reset, .cs(s_cs), .we(s_we), .rs(s_rs), .wdata(s_wdata), .ack(s_ack), .rdata(s_rdata), .irq(s_irq),
        .pal(1'b1), .pointer_x(32'd0), .pointer_y(32'd0), .pointer_buttons(4'd0), .pointer_offscreen(2'b11),
        .pointer_relative(2'b00), .pointer_move(2'b00), .pointer_dx(32'd0), .pointer_dy(32'd0),
        .drive_send(send), .drive_wdata(to_host), .drive_sent(sent), .drive_ready(ready), .drive_rdata(from_host),
        .drive_take(take), .reset_request()
    );
    // verilator lint_on PINCONNECTEMPTY
    cdi_drive #(.FRAME_CLOCKS(12000), .SEEK_FRAMES(3)) drive (
        .clk, .reset, .send, .wdata(to_host), .sent, .ready, .rdata(from_host), .take,
        .rx_valid, .rx_q, .rx_data, .rx_end,
        .disc_present, .disc_frames, .disc_leadout, .media_req, .media_frame, .media_valid, .media_data, .tray_open
    );
    cdi_mcd221 #(.FRAME_CLOCKS(12000)) ciap (
        .clk, .reset, .cs(c_cs), .we(c_we), .addr(c_addr), .wdata(c_wdata), .ack(c_ack), .rdata(c_rdata), .irq(c_irq),
        .dma_req, .dma_ack, .dma_dtc, .dma_done, .dma_wdata, .dma_rdata, .rx_valid, .rx_q, .rx_data, .rx_end, .audio_ce, .audio_left, .audio_right
    );
endmodule
