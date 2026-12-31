// SPDX-License-Identifier: GPL-3.0-or-later
// One tag bit distinguishes local statistics from a posted 56-bit BAR
// write. A synchronous read port prefetches one entry. The read pointer
// can advance at prefetch because the output register owns that entry.
module fes_ia32_fifo (
    input wire cpu_clk, cpu_reset, push,
    input wire [56:0] data,
    output wire space,
    input wire clk, reset, ready,
    output logic valid,
    output logic [56:0] word
);
    localparam integer BITS = 10;
    (* ramstyle = "M20K, no_rw_check" *) logic [56:0] ram [1<<BITS];
    logic [BITS:0] wr, rd;
    (* preserve, dont_merge *) logic [BITS:0] wgray, rgray;
    (* preserve, dont_merge *) logic [BITS:0] wr_meta, wr_sync, rd_meta, rd_sync;
    wire [BITS:0] next_wr = wr + 1'b1;
    wire [BITS:0] next_rd = rd + 1'b1;
    assign space = wgray != {~rd_sync[BITS:BITS-1],rd_sync[BITS-2:0]};
    wire available = rgray != wr_sync;

    always_ff @(posedge cpu_clk) begin
        rd_meta <= rgray;
        rd_sync <= rd_meta;
        if (cpu_reset) begin
            wr <= 0;
            wgray <= 0;
        end else if (push && space) begin
            ram[wr[BITS-1:0]] <= data;
            wr <= next_wr;
            wgray <= next_wr ^ (next_wr >> 1);
        end
    end
    always_ff @(posedge clk) begin
        wr_meta <= wgray;
        wr_sync <= wr_meta;
        if (reset) begin
            rd <= 0;
            rgray <= 0;
            valid <= 0;
        end else if (!valid || ready) begin
            valid <= available;
            if (available) begin
                word <= ram[rd[BITS-1:0]];
                rd <= next_rd;
                rgray <= next_rd ^ (next_rd >> 1);
            end
        end
    end
endmodule
