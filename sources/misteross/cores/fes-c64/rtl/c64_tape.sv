// SPDX-License-Identifier: MIT
// C64-TAPE-RAW v0/v1 playback. A mounted TAP has PLAY depressed.
// Count cycles of the region's Phi clock, including VIC bus steals.
// The next pulse is read ahead so normal memory latency adds no time.
module c64_tape (
    input wire clk, reset, phi, motor, mounted,
    input wire [24:0] size,
    output wire sense_n, flag,
    output wire fetch,
    output wire [23:0] address,
    input wire accepted,
    input wire [7:0] data
);
    // The host checks the magic, machine, version and full payload length
    // before insertion. Byte 12 gives the version, pulses start at byte 20.
    reg [24:0] cursor;
    reg extended, stopped, pending;
    reg [1:0] part;
    reg [23:0] remaining, duration;
    wire active = mounted && !reset && !stopped && size > 20;
    assign fetch = active && !pending && cursor < size;
    assign address = cursor[23:0];
    assign sense_n = !active;
    assign flag = active && phi && motor && remaining == 1;
    wire reload = remaining == 0 || flag;

    always @(posedge clk) begin
        if (reset || !mounted) begin
            cursor <= 12;
            remaining <= 0;
            part <= 0;
            pending <= 0;
            stopped <= 0;
            extended <= 0;
        end else if (active) begin
            if (fetch && accepted) begin
                cursor <= cursor + 1'b1;
                if (cursor == 12) begin
                    cursor <= 20;
                    extended <= data == 1;
                    if (data > 1) stopped <= 1;
                end else case (part)
                    0: if (data == 0 && extended) part <= 1;
                       else begin
                           duration <= data == 0 ? 24'd2048 : {13'd0,data,3'd0};
                           pending <= 1;
                       end
                    1: begin duration[7:0] <= data; part <= 2; end
                    2: begin duration[15:8] <= data; part <= 3; end
                    3: begin
                        duration[23:16] <= data;
                        pending <= 1;
                        part <= 0;
                    end
                endcase
            end
            if (reload && pending) begin
                remaining <= duration;
                pending <= 0;
                if (duration == 0) stopped <= 1;
            end else if (phi && motor && remaining != 0)
                remaining <= remaining - 1'b1;
            // Do not turn a stalled transport into a differently timed
            // signal. Never fetch past the declared end, even on a bad TAP.
            if (reload && !pending && (cursor >= size || flag)) stopped <= 1;
        end
    end
endmodule
