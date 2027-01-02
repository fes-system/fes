// SPDX-License-Identifier: GPL-3.0-or-later
// One cache transaction at a time. Bundles remain stationary through a
// toggle handshake and the separate registered destination capture.
// BAR status reads use the same return path as guest memory reads.
// A stopped CPU releases any offer it has not yet made to the arbiter.
// Once offered, command stays stable while the arbiter drains the port.
module fes_ia32_link (
    input wire clk, run, reset,
    output wire idle,
    input wire [31:0] status,
    input wire delivered, delivered_swap,
    output wire cpu_request, cpu_store,
    output wire [20:0] cpu_line,
    output wire [255:0] cpu_payload,
    input wire cpu_ack,
    input wire [255:0] cpu_reply,

    input wire cpu_clk,
    output wire cpu_reset,
    input wire request, store, bar_read,
    input wire [20:0] address,
    input wire [255:0] data,
    output logic done,
    output logic [255:0] result
);
    (* preserve, dont_merge *) logic active = 0;
    (* preserve, dont_merge *) logic [1:0] active_sync = 0, return_sync = 0;
    (* preserve, dont_merge *) logic tag, answer;
    (* preserve, dont_merge *) logic [1:0] tag_sync, answer_sync;
    (* preserve, dont_merge *) logic [278:0] payload, command;
    (* preserve, dont_merge *) logic [255:0] reply;
    logic waiting, pending;
    logic [2:0] quiet;
    wire reading_status;
    assign {reading_status,cpu_store,cpu_line,cpu_payload} = command;
    assign cpu_request = run && pending && !reading_status;
    assign idle = &quiet && !return_sync[1];
    assign cpu_reset = !active_sync[1];

    // Register reads bypass the posted stream. Take one snapshot
    // before this clock's card acceptance. A write moves from these
    // counts into the card status on the same edge, never both.
    // 19 bits cover the 262144-entry DDR ring plus all local queues.
    // A session posts at most 4096 swaps. Saturate guest fields so
    // neither a long backlog nor a counter wrap can look empty.
    logic [18:0] received;
    logic [12:0] received_swaps;
    wire [18:0] queued = cpu_payload[18:0] - received;
    wire [12:0] swaps = cpu_payload[31:19] - received_swaps + {10'd0,status[30:28]};
    wire [15:0] free_words = |queued[18:16] ? 16'd0 : ~queued[15:0];
    wire [31:0] snapshot = {status[31], |swaps[12:3] ? 3'd7 : swaps[2:0],
                            free_words,status[11:10],status[9] || |queued,status[8:0]};

    always_ff @(posedge clk) begin
        if (!run || reset) begin
            received <= 0;
            received_swaps <= 0;
        end else begin
            if (delivered) received <= received + 1'b1;
            if (delivered_swap) received_swaps <= received_swaps + 1'b1;
        end
        active <= !reset && run;
        return_sync <= {return_sync[0],active_sync[1]};
        tag_sync <= {tag_sync[0],tag};
        if (reset || run || return_sync[1]) quiet <= 0;
        else quiet <= {quiet[1:0],1'b1};
        if (!run || reset) begin
            pending <= 0;
            answer <= 0;
        end else if (!pending) begin
            if (tag_sync[1] != answer) begin
                command <= payload;
                pending <= 1;
            end
        end else if (reading_status || cpu_ack) begin
            reply <= reading_status ? {224'd0,snapshot} : cpu_reply;
            answer <= tag_sync[1];
            pending <= 0;
        end
    end

    always_ff @(posedge cpu_clk) begin
        active_sync <= {active_sync[0],active};
        answer_sync <= {answer_sync[0],answer};
        done <= 0;
        if (cpu_reset) begin
            waiting <= 0;
            tag <= 0;
        end else if (waiting) begin
            if (answer_sync[1] == tag) begin
                waiting <= 0;
                done <= 1;
                result <= reply;
            end
        end else if ((request || bar_read) && !done) begin
            payload <= {bar_read,store,address,data};
            tag <= !tag;
            waiting <= 1;
        end
    end
endmodule
