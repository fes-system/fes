// SPDX-License-Identifier: GPL-3.0-or-later
// Thin Avalon-MM slave wrapper around fes_appcore_mmio_page (64 KiB @ 0x2002_0000).
module fes_appcore_mmio_avalon (
    input  wire        clk,
    input  wire        rst_n,
    input  wire [15:0] avs_address,
    input  wire        avs_read,
    input  wire        avs_write,
    input  wire [31:0] avs_writedata,
    output reg  [31:0] avs_readdata,
    output wire        avs_waitrequest,
    input  wire        ext_hold,
    output wire        core_hold,
    output wire        coh_req_valid,
    output wire        coh_req_write,
    output wire        coh_req_doorbell,
    output wire [31:0] coh_req_offset,
    input  wire        coh_req_ready,
    input  wire        coh_rsp_valid,
    input  wire        coh_rsp_fault,
    input  wire [3:0]  coh_buf_addr,
    output wire [31:0] coh_buf_rdata,
    input  wire        coh_buf_we,
    input  wire [31:0] coh_buf_wdata,
    input  wire        coh_aw_handshake_pulse,
    output wire        irq_out
);
    assign avs_waitrequest = 1'b0;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] ext_hold_sync = 2'b11;
    always @(posedge clk or negedge rst_n) begin
        if (!rst_n) ext_hold_sync <= 2'b11;
        else        ext_hold_sync <= {ext_hold_sync[0], ext_hold};
    end
    assign core_hold = ext_hold_sync[1];

    wire [31:0] rd_comb;
    always @(posedge clk or negedge rst_n) begin
        if (!rst_n) avs_readdata <= 32'd0;
        else if (avs_read) avs_readdata <= rd_comb;
    end

    fes_appcore_mmio_page u_page (
        .clk                    (clk),
        .rst_n                  (rst_n),
        .addr_word              (avs_address[15:2]),
        .rd_en                  (avs_read),
        .wr_en                  (avs_write),
        .wr_data                (avs_writedata),
        .rd_data                (rd_comb),
        .irq_out                (irq_out),
        .coh_req_valid          (coh_req_valid),
        .coh_req_write          (coh_req_write),
        .coh_req_doorbell       (coh_req_doorbell),
        .coh_req_offset         (coh_req_offset),
        .coh_req_ready          (coh_req_ready),
        .coh_rsp_valid          (coh_rsp_valid),
        .coh_rsp_fault          (coh_rsp_fault),
        .coh_buf_addr           (coh_buf_addr),
        .coh_buf_rdata          (coh_buf_rdata),
        .coh_buf_we             (coh_buf_we),
        .coh_buf_wdata          (coh_buf_wdata),
        .coh_aw_handshake_pulse (coh_aw_handshake_pulse)
    );
endmodule
