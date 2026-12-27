// SPDX-License-Identifier: MIT
// 1541 write channel for a sector-addressed D64. The VIA shifts a byte
// at each BYTE READY. Only a complete standard data field has a lossless
// D64 representation. Hold the decoded sector locally until the gate closes.
module c64_gcr_write (
    input wire clk, reset, ref_ce,
    input wire motor, reading, ready_enable,
    input wire [1:0] density,
    input wire [7:0] pa, pa_ddr,
    output wire ready_n,
    input wire mounted, frozen, cache_ready,
    input wire [9:0] write_block, // 0..682 in the header gap, otherwise invalid
    input wire [1:0] track_zone,
    output wire writable, busy, flushing, changed,
    output wire [17:0] address,
    output reg [7:0] data,
    output reg request,
    input wire accepted
);
    // Eight bit cells at 52, 56, 60 or 64 reference clocks per cell.
    // The strobe stays low for one cell, as on the read channel. Keep
    // clocking the VIA even when no writable medium is present.
    reg [8:0] ticks;
    wire [8:0] terminal = 9'd511 - {2'b0,density,5'd0};
    wire [8:0] low_ticks = 9'd64 - {4'd0,density,3'd0};
    wire gate = motor && !reading && !reset;
    wire strobe = gate && ref_ce && ticks == terminal;
    reg pulse;
    assign ready_n = !(gate && ready_enable && pulse);
    always @(posedge clk) begin
        if (!gate) begin
            ticks <= 0;
            pulse <= 0;
        end else if (ref_ce) begin
            ticks <= strobe ? 0 : ticks + 1'b1;
            if (strobe) pulse <= 1;
            else if (ticks == low_ticks - 1'b1) pulse <= 0;
        end
    end

    // High bit marks illegal symbols. GCR bytes arrive MSB first.
    function automatic [4:0] decode(input [4:0] symbol);
        case (symbol)
            10: decode=0; 11: decode=1; 18: decode=2; 19: decode=3;
            14: decode=4; 15: decode=5; 22: decode=6; 23: decode=7;
             9: decode=8; 25: decode=9; 26: decode=10; 27: decode=11;
            13: decode=12; 29: decode=13; 30: decode=14; 21: decode=15;
            default: decode=16;
        endcase
    endfunction
    reg [7:0] sector [0:255];
    reg [9:0] block;
    reg [1:0] speed;
    reg writing, capture, body, second;
    reg [2:0] sync_bytes;
    reg [7:0] serial, checksum;
    reg [3:0] bits_left, symbol, high;
    reg [2:0] bit_count;
    reg [8:0] position;
    wire [4:0] digit = decode({symbol,serial[7]});
    wire [7:0] value = {high,digit[3:0]};
    wire complete = position == 260;
    reg commit;
    initial commit = 0;
    reg [7:0] offset;
    assign writable = mounted && !frozen && !commit;
    assign flushing = commit;
    // Freeze refuses new splices. A splice admitted before freeze finishes
    // normally, and the mailbox waits for busy to fall before acknowledging.
    assign busy = capture || commit || (gate && !writing && writable);
    assign address = {block, offset};
    assign changed = commit && request && accepted && &offset;

    always @(posedge clk) begin
        writing <= gate;
        if (!gate) begin
            capture <= 0;
        end else if (!writing) begin
            capture <= writable && cache_ready && write_block < 683 &&
                       track_zone == density && &pa_ddr;
            if (!commit) block <= write_block;
            speed <= density;
            body <= 0;
            sync_bytes <= 0;
            bits_left <= 0;
            bit_count <= 0;
            second <= 0;
            checksum <= 0;
            position <= 0;
        end else if (capture) begin
            if (!mounted || !cache_ready || speed != density || !(&pa_ddr))
                capture <= 0;
            else if (strobe) begin
                if (!body && pa == 8'hff) begin
                    if (sync_bytes != 7) sync_bytes <= sync_bytes + 1'b1;
                    else capture <= 0;
                end else if (complete) begin
                    if (pa != 8'h55) capture <= 0;
                end else if (sync_bytes < 3) begin
                    capture <= 0;
                end else begin
                    body <= 1;
                    serial <= pa;
                    bits_left <= 8;
                end
            end else if (bits_left != 0) begin
                serial <= {serial[6:0],1'b0};
                bits_left <= bits_left - 1'b1;
                symbol <= {symbol[2:0],serial[7]};
                bit_count <= bit_count + 1'b1;
                if (bit_count == 4) begin
                    bit_count <= 0;
                    second <= !second;
                    if (digit[4]) capture <= 0;
                    else if (!second) high <= digit[3:0];
                    else begin
                        position <= position + 1'b1;
                        case (position)
                            0: if (value != 7) capture <= 0;
                            257: if (value != checksum) capture <= 0;
                            258,259: if (value != 0) capture <= 0;
                            default: begin
                                sector[position[7:0] - 1'b1] <= value;
                                checksum <= checksum ^ value;
                            end
                        endcase
                    end
                end
            end
        end
    end

    // Once admitted, the transfer survives a CPU reset. Eject/replacement
    // cannot be accepted by the mailbox until all 256 stores have retired.
    // Leave one idle cycle between requests to rearm the SDRAM client.
    always @(posedge clk) begin
        if (!commit) begin
            request <= 0;
            offset <= 0;
            if (capture && complete && reading && motor && !reset && mounted && cache_ready)
                commit <= 1;
        end else if (!request) begin
            data <= sector[offset];
            request <= 1;
        end else if (accepted) begin
            request <= 0;
            offset <= offset + 1'b1;
            if (&offset) commit <= 0;
        end
    end
endmodule
