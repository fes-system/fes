// Small optional consumer-side guard. Buckets are canonical table hashes.
// Snapshot/refill sequencing and full batch tag equality stay outside.
module fes_holly_batch_epoch_watch #(parameter int HASH_BITS=8) (
    input logic clk, flush,
    input logic arm, finish,
    input logic [HASH_BITS-1:0] bucket0, bucket1,
    input logic second,
    input logic snoop_tracked,
    input logic [HASH_BITS-1:0] snoop_bucket,
    output logic active, clean_now
);
    logic watch_second, dirty;
    logic [HASH_BITS-1:0] watch0, watch1;
    wire hit_new = snoop_tracked && (snoop_bucket == bucket0 || (second && snoop_bucket == bucket1));
    wire hit_old = snoop_tracked && (snoop_bucket == watch0 || (watch_second && snoop_bucket == watch1));
    assign clean_now = !flush && active && !dirty && !hit_old;
    always_ff @(posedge clk) begin
        if (flush) begin
            active <= 0;
            dirty <= 0;
        end else if (arm) begin
            active <= 1;
            {watch0, watch1, watch_second} <= {bucket0, bucket1, second};
            dirty <= hit_new;
        end else if (finish) begin
            active <= 0;
            dirty <= 0;
        end else if (hit_old) dirty <= 1;
    end
`ifdef VERILATOR
    // A caller can replace a watcher atomically only on retirement.
    assert property (@(posedge clk) disable iff (flush) arm |-> !active || finish);
`endif
endmodule
