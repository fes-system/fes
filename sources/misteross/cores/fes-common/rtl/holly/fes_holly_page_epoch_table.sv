// Store a write serial, not a bucket counter: no read-modify-write.
module fes_holly_page_epoch_table #(
    parameter int PAGE_BITS = 11,
    parameter int HASH_BITS = 8,
    parameter int STAMP_BITS = 24
) (
    input  logic clk, reset,
    // Source emits an irrevocable physical-write reservation; never backpressure it.
    input  logic snoop_valid,
    input  logic [PAGE_BITS-1:0] snoop_page,
    // A flush also covers a multi-page snoop when its two buckets cannot
    // be represented by one table write. Flush wins on the current edge.
    input  logic flush_request, snoop_global,
    input  logic consumers_empty,
    output logic live, flush,
    output logic snoop_tracked,
    output logic [HASH_BITS-1:0] snoop_bucket,
    input  logic lookup_valid,
    input  logic [PAGE_BITS-1:0] lookup_page,
    output logic [HASH_BITS-1:0] lookup_bucket,
    output logic lookup_accepted,
    output logic reply_valid, reply_retry,
    output logic [HASH_BITS-1:0] reply_bucket,
    output logic [STAMP_BITS-1:0] reply_stamp
);
    localparam int BUCKETS = 2 ** HASH_BITS;
    (* ramstyle = "M20K, no_rw_check" *) logic [STAMP_BITS-1:0] stamps [BUCKETS];

    function automatic logic [HASH_BITS-1:0] bucket(input logic [PAGE_BITS-1:0] page);
        return HASH_BITS'(page ^ (page >> 5) ^ (page >> 9));
    endfunction
    assign snoop_bucket = bucket(snoop_page);
    assign lookup_bucket = bucket(lookup_page);

    logic [STAMP_BITS-1:0] serial;
    logic clearing, scrub_done;
    logic [HASH_BITS-1:0] scrub_index;
    wire saturating = snoop_valid && (&serial);
    wire need_clear = flush_request || (snoop_valid && snoop_global) || saturating;
    assign flush = reset || clearing || need_clear;
    assign live = !flush;
    assign snoop_tracked = live && snoop_valid;

    wire scrub_write = !reset && clearing && !scrub_done;
    wire mem_write = scrub_write || snoop_tracked;
    wire [HASH_BITS-1:0] mem_waddr = scrub_write ? scrub_index : snoop_bucket;
    wire [STAMP_BITS-1:0] mem_wdata = scrub_write ? '0 : serial + 1'b1;

    assign lookup_accepted = live && lookup_valid;
    wire launch_conflict = snoop_tracked && snoop_bucket == lookup_bucket;
    logic reply_pending, launch_conflict_q;
    assign reply_valid = live && reply_pending;
    assign reply_retry = reply_valid &&
                         (launch_conflict_q || (snoop_tracked && snoop_bucket == reply_bucket));

    // Plain synchronous one-write/one-read RAM. Same-bucket concurrent reads
    // are not consumed and do not depend on inferred read-during-write mode.
    always_ff @(posedge clk) begin
        if (mem_write) stamps[mem_waddr] <= mem_wdata;
        if (lookup_accepted && !launch_conflict) reply_stamp <= stamps[lookup_bucket];
    end

    always_ff @(posedge clk) begin
        reply_pending <= lookup_accepted;
        if (lookup_accepted) begin
            reply_bucket <= lookup_bucket;
            launch_conflict_q <= launch_conflict;
        end
        if (reset) begin
            clearing <= 1;
            scrub_done <= 0;
            scrub_index <= 0;
            serial <= 0;
        end else if (clearing) begin
            if (!scrub_done) begin
                if (&scrub_index) scrub_done <= 1;
                else scrub_index <= scrub_index + 1'b1;
            end
            // The outside cache and all consumers retire or discard old
            // tokens before acknowledging. Never issue epoch 0 early.
            if (scrub_done && consumers_empty && !flush_request &&
                !(snoop_valid && snoop_global))
                clearing <= 0;
        end else if (need_clear) begin
            clearing <= 1;
            scrub_done <= 0;
            scrub_index <= 0;
            serial <= 0;
        end else if (snoop_tracked) begin
            serial <= mem_wdata;
        end
    end
endmodule
