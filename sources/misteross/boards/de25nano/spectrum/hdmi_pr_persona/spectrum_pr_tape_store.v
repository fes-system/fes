// SPDX-License-Identifier: GPL-2.0-or-later
// 128 KiB dual-bank M20K tape and snapshot store for the DE25 HDMI+PR Spectrum persona.
// Replaces fes_media_sdram on the PR slot, which does not own external SDRAM.
// Adjacent byte writes from fes_computer_mailbox_core target opposite banks.
module spectrum_pr_tape_store (
    input  wire        clk,
    input  wire        reset,
    input  wire [16:0] write_addr,
    input  wire [15:0] write_data,
    input  wire [1:0]  write_enable,
    output wire        write_ready,
    input  wire        stream_enable,
    input  wire [17:0] stream_bytes,
    output wire        stream_valid,
    output wire [7:0]  stream_data,
    input  wire        stream_take
);
    assign write_ready = 1'b1;

    wire [16:0] next_write_addr = write_addr + 17'd1;
    wire high_write = write_enable[1] && write_addr != 17'h1ffff;
    wire even_we = (write_enable[0] && !write_addr[0]) || (high_write && !next_write_addr[0]);
    wire odd_we  = (write_enable[0] && write_addr[0])  || (high_write && next_write_addr[0]);
    wire [15:0] even_waddr = (write_enable[0] && !write_addr[0]) ? write_addr[16:1] : next_write_addr[16:1];
    wire [15:0] odd_waddr  = (write_enable[0] && write_addr[0])  ? write_addr[16:1] : next_write_addr[16:1];
    wire [7:0]  even_wdata = (write_enable[0] && !write_addr[0]) ? write_data[7:0]  : write_data[15:8];
    wire [7:0]  odd_wdata  = (write_enable[0] && write_addr[0])  ? write_data[7:0]  : write_data[15:8];

    reg [17:0] pos = 18'd0;
    reg [7:0]  buf_data = 8'd0;
    reg        buf_valid = 1'b0;
    reg        rd_pending = 1'b0;
    reg        rd_odd = 1'b0;

    wire [15:0] read_index = pos[16:1];
    wire [15:0] even_addr = even_we ? even_waddr : read_index;
    wire [15:0] odd_addr  = odd_we  ? odd_waddr  : read_index;

    (* ramstyle = "M20K" *) reg [7:0] even_bank [0:65535];
    (* ramstyle = "M20K" *) reg [7:0] odd_bank  [0:65535];
    reg [7:0] even_q = 8'd0;
    reg [7:0] odd_q  = 8'd0;

    always @(posedge clk) begin
        if (even_we) even_bank[even_addr] <= even_wdata;
        even_q <= even_bank[even_addr];
        if (odd_we) odd_bank[odd_addr] <= odd_wdata;
        odd_q <= odd_bank[odd_addr];
    end

    assign stream_valid = stream_enable && buf_valid;
    assign stream_data  = buf_data;

    always @(posedge clk) begin
        if (reset || !stream_enable) begin
            pos        <= 18'd0;
            buf_data   <= 8'd0;
            buf_valid  <= 1'b0;
            rd_pending <= 1'b0;
            rd_odd     <= 1'b0;
        end else begin
            if (stream_valid && stream_take) begin
                buf_valid <= 1'b0;
            end
            if (rd_pending) begin
                buf_data   <= rd_odd ? odd_q : even_q;
                buf_valid  <= 1'b1;
                rd_pending <= 1'b0;
            end else if ((!buf_valid || stream_take) && pos < stream_bytes) begin
                rd_odd     <= pos[0];
                rd_pending <= 1'b1;
                pos        <= pos + 18'd1;
            end
        end
    end
endmodule
