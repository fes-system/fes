// SPDX-License-Identifier: GPL-2.0-or-later
// 174,848-byte dual-bank M20K D64 disk store for the DE25 HDMI+PR C64 persona.
// Replaces fes_media_sdram on the PR slot, which does not own external SDRAM.
// Adjacent byte writes from fes_computer_mailbox_core target opposite banks.
module c64_pr_disk_store (
    input  wire        clk,
    input  wire        reset,
    input  wire [17:0] write_addr,
    input  wire [15:0] write_data,
    input  wire [1:0]  write_enable,
    output wire        write_ready,
    input  wire        fetch,
    input  wire [17:0] fetch_addr,
    output reg         fetch_ready,
    output reg  [7:0]  fetch_data
);
    localparam [17:0] DISK_BYTES = 18'd174848;
    localparam integer BANK_DEPTH = 87424;

    assign write_ready = 1'b1;

    wire [17:0] next_write_addr = write_addr + 18'd1;
    wire low_write  = write_enable[0] && write_addr < DISK_BYTES;
    wire high_write = write_enable[1] && next_write_addr < DISK_BYTES;
    wire even_we = (low_write && !write_addr[0]) || (high_write && !next_write_addr[0]);
    wire odd_we  = (low_write && write_addr[0])  || (high_write && next_write_addr[0]);
    wire [16:0] even_waddr = (low_write && !write_addr[0]) ? write_addr[17:1] : next_write_addr[17:1];
    wire [16:0] odd_waddr  = (low_write && write_addr[0])  ? write_addr[17:1] : next_write_addr[17:1];
    wire [7:0]  even_wdata = (low_write && !write_addr[0]) ? write_data[7:0]  : write_data[15:8];
    wire [7:0]  odd_wdata  = (low_write && write_addr[0])  ? write_data[7:0]  : write_data[15:8];
    wire writing = even_we || odd_we;

    wire [16:0] read_index = (fetch_addr < DISK_BYTES) ? fetch_addr[17:1] : 17'd0;
    wire [16:0] even_addr = even_we ? even_waddr : read_index;
    wire [16:0] odd_addr  = odd_we  ? odd_waddr  : read_index;

    (* ramstyle = "M20K" *) reg [7:0] even_bank [0:BANK_DEPTH-1];
    (* ramstyle = "M20K" *) reg [7:0] odd_bank  [0:BANK_DEPTH-1];
    reg [7:0] even_q = 8'd0;
    reg [7:0] odd_q  = 8'd0;

    always @(posedge clk) begin
        if (even_we) even_bank[even_addr] <= even_wdata;
        even_q <= even_bank[even_addr];
        if (odd_we) odd_bank[odd_addr] <= odd_wdata;
        odd_q <= odd_bank[odd_addr];
    end

    reg rd_pending = 1'b0;
    reg rd_odd     = 1'b0;

    always @(posedge clk) begin
        if (reset) begin
            rd_pending  <= 1'b0;
            rd_odd      <= 1'b0;
            fetch_ready <= 1'b0;
            fetch_data  <= 8'd0;
        end else if (fetch_ready) begin
            fetch_ready <= 1'b0;
        end else if (rd_pending) begin
            fetch_data  <= rd_odd ? odd_q : even_q;
            fetch_ready <= 1'b1;
            rd_pending  <= 1'b0;
        end else if (fetch && !writing) begin
            rd_odd     <= fetch_addr[0];
            rd_pending <= 1'b1;
        end
    end
endmodule
