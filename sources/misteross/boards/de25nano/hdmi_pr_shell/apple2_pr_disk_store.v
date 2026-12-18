// SPDX-License-Identifier: GPL-2.0-or-later
// 143,360-byte DOS 3.3 Disk II image store for the DE25 HDMI+PR Apple II persona.
// Splits adjacent mailbox byte writes (write_addr, write_addr+1) across even and
// odd single-write M20K banks so Agilex 5 M20K inference avoids multi-write ports
// while preserving two-clock synchronous read latency inside apple2_disk2_drive's
// three-clock G_WAIT window.
module apple2_pr_disk_store (
    input  wire        clk,
    input  wire [17:0] write_addr,
    input  wire [15:0] write_data,
    input  wire [1:0]  write_enable,
    input  wire [17:0] read_addr,
    output reg  [7:0]  read_data
);
    localparam [17:0] DISK_BYTES = 18'd143360;
    localparam integer BANK_DEPTH = 71680;

    wire [17:0] next_write_addr = write_addr + 18'd1;
    wire low_write  = write_enable[0] && write_addr < DISK_BYTES;
    wire high_write = write_enable[1] && next_write_addr < DISK_BYTES;

    wire even_we = (low_write && !write_addr[0]) || (high_write && !next_write_addr[0]);
    wire odd_we  = (low_write && write_addr[0])  || (high_write && next_write_addr[0]);
    wire [16:0] even_waddr = (low_write && !write_addr[0]) ? write_addr[17:1] : next_write_addr[17:1];
    wire [16:0] odd_waddr  = (low_write && write_addr[0])  ? write_addr[17:1] : next_write_addr[17:1];
    wire [7:0]  even_wdata = (low_write && !write_addr[0]) ? write_data[7:0]  : write_data[15:8];
    wire [7:0]  odd_wdata  = (low_write && write_addr[0])  ? write_data[7:0]  : write_data[15:8];

    wire [16:0] read_index = (read_addr < DISK_BYTES) ? read_addr[17:1] : 17'd0;
    wire [16:0] even_addr = even_we ? even_waddr : read_index;
    wire [16:0] odd_addr  = odd_we  ? odd_waddr  : read_index;

    (* ramstyle = "M20K" *) reg [7:0] even_bank [0:BANK_DEPTH-1];
    (* ramstyle = "M20K" *) reg [7:0] odd_bank  [0:BANK_DEPTH-1];
    reg [7:0] even_q = 8'h00;
    reg [7:0] odd_q  = 8'h00;
    reg       rd_odd = 1'b0;

    always @(posedge clk) begin
        if (even_we) even_bank[even_addr] <= even_wdata;
        even_q <= even_bank[even_addr];
        if (odd_we)  odd_bank[odd_addr] <= odd_wdata;
        odd_q <= odd_bank[odd_addr];
        rd_odd <= read_addr[0];
        read_data <= rd_odd ? odd_q : even_q;
    end
endmodule
