// SPDX-License-Identifier: GPL-3.0-or-later
// Extend the clock-crossing FIFO in the machine domain. Short queues
// forward locally. Only a full block goes to the HPS window. Sideband
// packets, faults and swaps follow exactly the same path as BAR writes.
module fes_ia32_ring (
    input wire clk, reset, run,
    input wire in_valid,
    input wire [56:0] in_word,
    output wire in_ready,
    output logic out_valid,
    output logic [56:0] out_word,
    input wire out_ready,

    output wire want_read, want_write,
    output wire [11:0] block,
    input wire [4:0] beat,
    input wire writing, written, received,
    output wire [113:0] payload,
    input wire [113:0] reply
);
    // 4,096 blocks of 64 records, 2 MiB total. Neither pointer changes
    // before the entire response, so a failed block is never forwarded.
    logic [12:0] head, tail;
    wire empty = head == tail;
    wire full = head == {~tail[12],tail[11:0]};
    logic [6:0] put, get;
    wire packed_block = put == {~get[6],get[5:0]};
    logic reading;
    logic [5:0] position;
    assign want_read = run && !empty && !reading;
    assign want_write = run && packed_block && !full;
    assign block = want_read ? head[11:0] : tail[11:0];

    // Start with a single swap credit. Add one after a CPU-heavy
    // draw, up to MAX_CREDITS. Remove one after 2 consecutive light
    // draws. Credits cover ingress through the output register. The
    // stream and clock-crossing FIFO have separate limits.
    localparam logic [3:0] MAX_CREDITS = 4'd6;
    logic [3:0] credits;
    logic [1:0] hint;
    logic [1-1:0] quiet;
    function automatic logic swap(input logic [2:0] kind, input logic [13:0] addr);
        return kind == 0 && (addr[13:10] == 0 || addr[10]) && addr[9:0] == 10'h128;
    endfunction
    logic [3:0] pending;
    // A snapshot marked 101 opens the DDR window for the next eight
    // draws. Otherwise stop one slot before a spill. A block already
    // offered to the bus always completes, even after the window shuts.
    logic [3:0] window;
    wire last_slot = put[5:0] + 6'd1 == get[5:0];
    assign in_ready = run && !packed_block && pending < credits && (window != 0 || !last_slot);
    wire push = in_ready && in_valid;
    wire add_frame = push && swap(in_word[56:54],in_word[45:32]);
    wire drop_frame = out_valid && out_ready && swap(out_word[56:54],out_word[45:32]);
    wire take = !out_valid || out_ready;
    wire forward = take && !reading && empty && !packed_block && put != get;

    // Two banks allow a 128-bit burst to start at either record parity.
    // Freeze get and both banks throughout a stalled write, even on a
    // soft hold. A hold can discard the block but cannot cancel its bus
    // transaction or change the remaining beats.
    // Forwarding reads an occupied record while a push fills a free
    // one. Burst reads and writes never consume the bank being filled.
    (* ramstyle = "MLAB, no_rw_check" *) logic [56:0] even [32], odd [32];
    wire [5:0] at = get[5:0] + (writing ? {beat,1'b0} : 6'd0);
    wire [56:0] a = even[at[5:1] + {4'd0,at[0]}];
    wire [56:0] b = odd[at[5:1]];
    wire [56:0] first = at[0] ? b : a;
    assign payload = {at[0] ? a : b,first};
    (* ramstyle = "MLAB, no_rw_check" *) logic [113:0] fetched [32];
    wire [113:0] pair = fetched[position[5:1]];
    always_ff @(posedge clk) begin
        if (push && !put[0]) even[put[5:1]] <= in_word;
        if (push && put[0]) odd[put[5:1]] <= in_word;
        if (received) fetched[beat] <= reply;
        if (reset || !run) begin
            head <= 0;
            tail <= 0;
            if (reset) get <= 0;
            put <= reset ? 0 : get;
            reading <= 0;
            out_valid <= 0;
            pending <= 0;
            window <= 0;
            credits <= 1;
            hint <= 0;
            quiet <= 0;
        end else begin
            if (push) put <= put + 1'b1;
            // Each snapshot precedes its own swap. Count down from
            // nine to include the triggering swap and eight more.
            if (push && in_word[56:54] == 3'b101) window <= 9;
            else if (add_frame && window != 0) window <= window - 1'b1;
            // Latch the class as the snapshot arrives. Change the
            // limit once at the swap, even if a marker stalled. A
            // smaller limit blocks admission until older packets drain.
            if (push && in_word[56:55] == 2'b10) hint <= in_word[53:52];
            if (add_frame) begin
                hint <= 0;
                quiet <= hint[0] ? quiet + 1'b1 : '0;
                if (hint[1] && credits < MAX_CREDITS) credits <= credits + 1'b1;
                else if (hint[0] && &quiet && credits > 1) credits <= credits - 1'b1;
            end
            if (forward) get <= get + 1'b1;
            if (add_frame != drop_frame) pending <= add_frame ? pending + 1'b1 : pending - 1'b1;
            if (written) begin
                get <= put;
                tail <= tail + 1'b1;
            end
            if (received && &beat) begin
                head <= head + 1'b1;
                reading <= 1;
                position <= 0;
            end
            if (take) begin
                out_valid <= reading || forward;
                out_word <= !reading ? first : position[0] ? pair[113:57] : pair[56:0];
                if (reading) begin
                    position <= position + 1'b1;
                    if (&position) reading <= 0;
                end
            end
        end
    end
    // synthesis translate_off
    always_ff @(posedge clk) if (!reset && run) begin
        assert (pending <= MAX_CREDITS && (!drop_frame || pending != 0));
        assert (credits > 0 && credits <= MAX_CREDITS);
        if (push) assert (pending < credits);
        if (add_frame) assert (hint != 3);
        if (writing || written) assert (packed_block && !full && !forward && !push);
        if (push && forward) assert (put[5:0] != at);
        if (push && last_slot) assert (window != 0);
        assert (window <= 9);
        if (received) assert (!empty && !reading && !forward);
    end
    // synthesis translate_on
endmodule
