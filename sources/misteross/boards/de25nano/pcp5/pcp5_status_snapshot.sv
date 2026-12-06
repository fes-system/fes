// SPDX-License-Identifier: MIT
// The target100 board's video counters. The toggles transfer ownership of a
// stable RAM word instead of relying on a fabric data bus between the PLLs.
module pcp5_status_snapshot #(
    parameter integer W = 64
) (
    input wire source_clk,
    input wire [W-1:0] value,
    input wire clk,
    output reg [W-1:0] snapshot
);
    reg ask = 1'b0, answer = 1'b0;
    (* async_reg = "true" *) reg [1:0] ask_sync = 2'b00;
    (* async_reg = "true" *) reg [1:0] answer_sync = 2'b00;
    reg [W-1:0] copy = {W{1'b0}};
    initial snapshot = {W{1'b0}};

    reg pending = 1'b0, read_valid = 1'b0, copy_valid = 1'b0;
    wire wr = ask_sync[1] != answer;
    wire [W-1:0] ram_data;
    // The RAM registers the accepted read on clk. The answer means the
    // writer is finished and won't touch the word before the next request.
    wire rd = pending && answer_sync[1] == ask && !read_valid && !copy_valid;
    pcp5_cdc_ram #(.W(W)) payload (
        .wr_clk(source_clk), .wr(wr), .wr_addr(ask_sync[1]), .wr_data(value),
        .rd_clk(clk), .rd(rd), .rd_addr(ask), .rd_data(ram_data)
    );

    always @(posedge source_clk) begin
        ask_sync <= {ask_sync[0], ask};
        if (wr)
            answer <= ask_sync[1];
    end

    always @(posedge clk) begin
        answer_sync <= {answer_sync[0], answer};
        if (!pending) begin
            ask <= !ask;
            pending <= 1'b1;
        end
        read_valid <= rd;
        copy_valid <= read_valid;
        if (read_valid)
            copy <= ram_data;
        if (copy_valid) begin
            snapshot <= copy;
            pending <= 1'b0;
        end
    end
endmodule
