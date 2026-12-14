// Cache repeated raw vertex batches in aperture order. Misses and conflicts
// keep the existing VRAM request, ownership, and response paths.
module fes_holly_vertex_batch_payload #(
    parameter int SET_BITS=6,
    parameter int HASH_BITS=8,
    parameter int STAMP_BITS=24
) (
    input logic clk, reset, flush_request, abort_batch,
    input logic snoop_valid, snoop_global,
    input logic [10:0] snoop_page,
    input logic start,
    input logic [22:0] base,
    input logic [2:0] skip,
    input logic depth_only,
    output logic active, use_uncached,
    input logic raw_accepted,
    input logic [31:0] raw_data,
    output logic data_valid,
    output logic [31:0] data,
    input logic data_accepted
);
    localparam int SET_COUNT=2**SET_BITS;
    typedef enum logic [2:0] {IDLE, PROBE, CACHE, REFILL, RAW} state_t;
    typedef struct packed {
        logic [22:0] base;
        logic [2:0] skip;
        logic depth;
        logic [STAMP_BITS-1:0] stamp;
    } tag_t;
    state_t state;
    logic [SET_BITS-1:0] current_set;
    logic [22:0] current_base;
    logic [2:0] current_skip;
    logic current_depth, chosen;
    logic [STAMP_BITS-1:0] fill_stamp;
    logic [4:0] last_index, index;
    logic [SET_COUNT-1:0] valid0, valid1, next_victim;
    (* ramstyle="M20K, no_rw_check" *) tag_t tags0 [SET_COUNT], tags1 [SET_COUNT];
    (* ramstyle="M20K, no_rw_check" *) logic [31:0] words0 [SET_COUNT*32], words1 [SET_COUNT*32];
    tag_t tag0, tag1;
    logic tracked, live, flush, looked, reply_valid, retry;
    logic [STAMP_BITS-1:0] stamp;
    logic [HASH_BITS-1:0] snoop_bucket, lookup_bucket, reply_bucket;
    logic watcher_active, clean;
    wire start_edge = start && state==IDLE && !reset && !abort_batch;
    wire [4:0] stride_words = 5'(skip)+5'd3;
    wire [4:0] last_word_offset = (stride_words<<1) + (depth_only ? 5'd2 : 5'(skip)+5'd2);
    wire [4:0] last_word_ordinal = depth_only ? 5'd8 : (stride_words + (stride_words<<1))-5'd1;
    wire [11:0] end_into_page = {1'b0,base[10:0]} + {5'b0,last_word_offset,2'b00};
    wire [20:0] linear = base[22:2];
    wire [SET_BITS-1:0] in_set = SET_BITS'(linear^(linear>>5)^(linear>>11)^(21'(skip)<<1)^21'(depth_only));
    wire eligible = live && base[1:0]==0 && skip inside {3'd1,3'd3,3'd4} && end_into_page < 12'd2048;
    fes_holly_page_epoch_table #(.HASH_BITS(HASH_BITS),.STAMP_BITS(STAMP_BITS)) epochs (
        .clk,.reset,.snoop_valid,.snoop_page,.flush_request,.snoop_global,
        .consumers_empty(state==IDLE || state==RAW),
        .live,.flush,.snoop_tracked(tracked),.snoop_bucket,
        .lookup_valid(start_edge && eligible),.lookup_page(base[21:11]),.lookup_bucket,
        .lookup_accepted(looked),.reply_valid,.reply_retry(retry),.reply_bucket,.reply_stamp(stamp)
    );
    wire last = index==last_index;
    assign active = state!=IDLE;
    assign data_valid = state==CACHE && clean && !abort_batch;
    assign use_uncached = (state==REFILL || state==RAW) && !abort_batch;
    wire hit_consume = data_valid && data_accepted;
    wire raw_consume = use_uncached && raw_accepted;
    fes_holly_batch_epoch_watch #(.HASH_BITS(HASH_BITS)) watcher (
        .clk,.flush,
        .arm(looked),.finish(abort_batch || ((hit_consume || raw_consume) && last)),
        .bucket0(lookup_bucket),.bucket1('0),.second(1'b0),
        .snoop_tracked(tracked),.snoop_bucket,.active(watcher_active),.clean_now(clean)
    );
    wire [26:0] key = {current_base,current_skip,current_depth};
    wire hit0 = valid0[current_set] && tag0=={key,stamp};
    wire hit1 = valid1[current_set] && tag1=={key,stamp};
    wire [10:0] current_page = current_base[21:11];
    wire [HASH_BITS-1:0] lookup_for_current = HASH_BITS'(current_page^(current_page>>5)^(current_page>>9));
    wire verified_probe = state==PROBE && reply_valid && !retry && clean &&
                          reply_bucket==lookup_for_current && !abort_batch;
    wire hit_probe = verified_probe && (hit0 || hit1);
    wire victim = !valid0[current_set] ? 1'b0 :
                  !valid1[current_set] ? 1'b1 : next_victim[current_set];
    wire [4:0] read_index = hit_probe ? 5'd0 : index+5'd1;
    wire read_way = hit_probe ? hit1 : chosen;
    logic [31:0] data0_q, data1_q;
    wire memory_read = hit_probe || (hit_consume && !last);
    wire fill_write = state==REFILL && raw_consume && clean;
    wire publish = fill_write && last;
    wire fill_choose = verified_probe && !(hit0 || hit1);
    wire [SET_BITS+4:0] wa = {current_set,index};
    wire [SET_BITS+4:0] ra = {current_set,read_index};
    assign data = chosen ? data1_q : data0_q;
    always_ff @(posedge clk) begin
        if (looked) begin
            tag0 <= tags0[in_set];
            tag1 <= tags1[in_set];
        end
        if (memory_read && !read_way) data0_q <= words0[ra];
        if (memory_read && read_way) data1_q <= words1[ra];
        if (fill_write && !chosen) words0[wa] <= raw_data;
        if (fill_write && chosen) words1[wa] <= raw_data;
        if (publish && !chosen) tags0[current_set] <= {key,fill_stamp};
        if (publish && chosen) tags1[current_set] <= {key,fill_stamp};
    end
    always_ff @(posedge clk) begin
        if (flush) begin
            valid0 <= 0;
            valid1 <= 0;
            next_victim <= 0;
        end else begin
            if (fill_choose) begin
                if (victim) valid1[current_set] <= 0;
                else valid0[current_set] <= 0;
            end
            if (publish) begin
                if (chosen) valid1[current_set] <= 1;
                else valid0[current_set] <= 1;
                next_victim[current_set] <= !chosen;
            end else if (hit_probe)
                next_victim[current_set] <= hit0;
        end
        if (reset || abort_batch) begin
            state <= IDLE;
            index <= 0;
        end else case (state)
            IDLE: if (start_edge) begin
                current_set <= in_set;
                current_base <= base;
                current_skip <= skip;
                current_depth <= depth_only;
                last_index <= last_word_ordinal;
                index <= 0;
                state <= looked ? PROBE : RAW;
            end
            PROBE: begin
                if (hit_probe) begin
                    chosen <= hit1;
                    state <= CACHE;
                end else if (fill_choose) begin
                    chosen <= victim;
                    fill_stamp <= stamp;
                    state <= REFILL;
                end else state <= RAW;
            end
            CACHE: if (!clean)
                state <= RAW;
            else if (hit_consume) begin
                index <= index+1'b1;
                if (last) state <= IDLE;
            end
            REFILL, RAW: if (raw_consume) begin
                index <= index+1'b1;
                if (last) state <= IDLE;
            end else if (state==REFILL && !clean)
                state <= RAW;
            default: state <= IDLE;
        endcase
    end
`ifdef VERILATOR
    assert property (@(posedge clk) !(hit_probe && hit0 && hit1));
    assert property (@(posedge clk) disable iff (reset) data_valid |-> watcher_active && !use_uncached);
    assert property (@(posedge clk) disable iff (reset) raw_accepted |-> use_uncached);
    assert property (@(posedge clk) disable iff (reset) data_accepted |-> data_valid);
`endif
endmodule
