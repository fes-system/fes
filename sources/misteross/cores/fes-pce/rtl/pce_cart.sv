// SPDX-License-Identifier: GPL-2.0-or-later
// Halfword download and byte-wide cartridge reads on a 64-bit DDR port.
// A cache line is one beat. There is at most one outstanding read.
module pce_cart (
    input  logic clk, reset, download, load_wr,
    input  logic [26:0] load_addr,
    input  logic [15:0] load_word,
    output logic load_wait, loaded,
    output logic [21:0] size,
    input  logic [21:0] addr,
    input  logic req,
    output logic ready,
    output logic [7:0] data,
    input  logic busy, read_valid,
    input  logic [63:0] read_data,
    output logic rd, wr,
    output logic [28:0] ddr_addr,
    output logic [63:0] write_data,
    output logic [7:0] byte_en
);
    logic [73:0] cache [0:511];
    logic [511:0] present;
    logic [73:0] line;
    logic [18:0] lookup, miss;
    logic reading, writing, loading, bad;
    logic [21:1] dest;
    logic [15:0] word_in;

    assign load_wait = writing || reading || rd;
    assign ddr_addr = {10'h0c0, writing ? dest[21:3] : miss};
    assign write_data = {4{word_in}};
    assign byte_en = writing ? (8'h03 << {dest[2:1],1'b0}) : 8'hff;
    assign wr = writing;
    assign ready = !reset && loaded && !download && lookup == addr[21:3] &&
                   present[lookup[8:0]] && line[73:64] == lookup[18:9];
    assign data = line[{1'b0,addr[2:0],3'b0} +: 8];

    always_ff @(posedge clk) begin
        lookup <= addr[21:3];
        line <= reading && read_valid && miss == addr[21:3] ? {miss[18:9],read_data} : cache[addr[11:3]];
        if (reading && read_valid)
            cache[miss[8:0]] <= {miss[18:9], read_data};
        if (reset) begin
            reading <= 0;
            writing <= 0;
            loading <= 0;
            loaded <= 0;
            bad <= 0;
            size <= 0;
            present <= 0;
            rd <= 0;
        end else begin
            if (writing && !busy) writing <= 0;
            if (rd && !busy) begin
                rd <= 0;
                reading <= 1;
            end
            if (reading && read_valid) begin
                reading <= 0;
                if (!download && loaded) present[miss[8:0]] <= 1;
            end
            if (download) begin
                loaded <= 0;
                present <= 0;
                loading <= 1;
                if (!loading) begin
                    bad <= 0;
                    size <= 0;
                end
                if (load_wr) begin
                    if (load_addr != (loading ? {5'd0,size} : 27'd0) ||
                        load_addr >= 27'h280000 || writing || rd || reading)
                        bad <= 1;
                    else begin
                        writing <= 1;
                        dest <= load_addr[21:1];
                        word_in <= load_word;
                        size <= load_addr[21:0] + 22'd2;
                    end
                end
            end else if (loading && !writing && !reading && !rd) begin
                loading <= 0;
                loaded <= !bad && ((size >= 22'h2000 && size <= 22'h100000 &&
                          (size & (size - 1'b1)) == 0) || size == 22'h060000 ||
                          size == 22'h0c0000 || size == 22'h280000);
            end else if (req && loaded && !rd && !reading && !ready && lookup == addr[21:3]) begin
                rd <= 1;
                miss <= addr[21:3];
            end
        end
    end
endmodule
