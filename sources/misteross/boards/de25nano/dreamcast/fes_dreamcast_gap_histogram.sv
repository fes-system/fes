// CPU-clock diagnostic leaf. Marker phase and CDC are the caller's job.
// A begin edge counts; an end edge does not. One held record, no backpressure.
module fes_dreamcast_gap_histogram #(
    parameter int COUNT_BITS = 27,
    parameter int LENGTH_BITS = 27,
    parameter int MAX_CYCLES = 100_000_000,
    parameter int HOLD_EDGES = 16_777_216,
    parameter int RELEASE_BITS = $clog2(HOLD_EDGES+1),
    parameter int BUCKET_BITS = 3,
    parameter int BAND_CYCLES = 0,
    localparam int INDEX_BITS = BUCKET_BITS + (BAND_CYCLES == 0 ? 0 : 2),
    localparam int BINS = (BAND_CYCLES == 0 ? 1 : 3) * (1 << BUCKET_BITS)
) (
    input  logic clk, reset, cancel,
    input  logic begin_gap, end_gap,
    input  logic [BUCKET_BITS-1:0] bucket,
    input  logic release_record, clear_status,
    input  logic read_word,
    input  logic [INDEX_BITS-1:0] read_index,
    output logic counting, published,
    output logic [LENGTH_BITS-1:0] record_cycles,
    output logic record_saturated,
    output logic [31:0] record_sequence,
    output logic word_valid,
    output logic [COUNT_BITS-1:0] word_count,
    output logic timed_out,
    // bits 0/1/2/3/4/5: orphan end / overlap / length timeout /
    // canceled gap / marker dropped while held / hold expired
    output logic [5:0] status
);
    typedef enum logic [1:0] {IDLE, COUNT, HOLD} state_t;
    state_t state;
    assign counting = state==COUNT;
    assign published = state==HOLD;
    localparam logic [LENGTH_BITS-1:0] LIMIT = LENGTH_BITS'(MAX_CYCLES);

    logic [COUNT_BITS-1:0] histogram [0:BINS-1];
    logic [BINS-1:0] valid;
    localparam int PROGRESS_BITS = LENGTH_BITS > RELEASE_BITS ? LENGTH_BITS : RELEASE_BITS;
    // The active observation and outstanding record never coexist, so
    // their watchdogs share the same saturating-by-state increment path.
    logic [PROGRESS_BITS-1:0] progress;
    wire [PROGRESS_BITS-1:0] progress_next = progress + 1'b1;
    logic overflow;

    logic pending, read_known, read_collision;
    logic [INDEX_BITS-1:0] pending_index;
    logic [COUNT_BITS-1:0] ram_q, forwarded;
    wire [COUNT_BITS-1:0] pending_value = read_collision ? forwarded :
                                          read_known ? ram_q : '0;
    wire pending_saturated = pending && (&pending_value);
    wire [COUNT_BITS-1:0] write_value = pending_saturated ? pending_value : pending_value + 1'b1;

    wire kick = state==IDLE && begin_gap && !end_gap && !cancel;
    wire watchdog = state==COUNT && progress==PROGRESS_BITS'(LIMIT) && !end_gap;
    assign timed_out = !reset && watchdog && !cancel && !begin_gap;
    wire abort_count = state==COUNT && (begin_gap || cancel || watchdog);
    wire tick_count = !reset && (kick || (state==COUNT && !end_gap && !abort_count));
    wire write_count = !reset && pending && !abort_count && state==COUNT;
    wire expire = state==HOLD && progress==PROGRESS_BITS'(HOLD_EDGES-1);
    wire host_read = !reset && state==HOLD && !release_record && !expire && read_word;
    logic [INDEX_BITS-1:0] count_index;
    if (BAND_CYCLES!=0) begin : phased
        logic [1:0] band;
        always_ff @(posedge clk) begin
            if (reset) band<=0;
            else if (kick) band<=BAND_CYCLES==1 ? 2'd1 : 2'd0;
            else if (tick_count && (progress==PROGRESS_BITS'(BAND_CYCLES-1) ||
                                    progress==PROGRESS_BITS'(2*BAND_CYCLES-1)))
                band<=band+1'b1;
        end
        // Progress is the number of already counted CPU slots. Advance
        // after the last slot of a band, leaving the first tick in band 0.
        assign count_index={kick ? 2'b0 : band,bucket};
    end else begin : single_band
        assign count_index=bucket;
    end
    wire [INDEX_BITS-1:0] ram_index = host_read ? read_index : count_index;

    // Always use one synchronous RAM read. Same-address collision data is
    // unspecified and never consumed; use forwarded, the value just written.
    always_ff @(posedge clk) begin
        if (tick_count || (host_read && int'(read_index)<BINS)) ram_q <= histogram[ram_index];
        if (write_count) histogram[pending_index] <= write_value;
    end
    wire readout_known = int'(read_index)<BINS && valid[read_index];
    logic result_known;
    assign word_count = result_known ? ram_q : '0;

    always_ff @(posedge clk) begin
        pending <= tick_count;
        word_valid <= host_read;
        if (host_read) result_known <= readout_known;
        if (tick_count) begin
            pending_index <= count_index;
            read_known <= !kick && valid[count_index];
            read_collision <= write_count && pending_index==count_index;
            if (write_count && pending_index==count_index)
                forwarded <= write_value;
        end
        if (write_count) begin
            valid[pending_index] <= 1'b1;
            if (pending_saturated) overflow <= 1'b1;
        end
        if (clear_status) status <= 0;
        case (state)
            IDLE: begin
                if (begin_gap && end_gap) status[1] <= 1;
                else if (cancel && begin_gap) status[3] <= 1;
                else if (end_gap) status[0] <= 1;
                else if (kick) begin
                    state <= COUNT;
                    progress <= 1;
                    valid <= 0;
                    overflow <= 0;
                end
            end
            COUNT: begin
                if (abort_count) begin
                    state <= IDLE;
                    if (begin_gap) status[1] <= 1;
                    if (timed_out) status[2] <= 1;
                    if (cancel) status[3] <= 1;
                end else if (end_gap) begin
                    state <= HOLD;
                    record_cycles <= progress[LENGTH_BITS-1:0];
                    record_saturated <= overflow || pending_saturated;
                    record_sequence <= record_sequence + 1'b1;
                    progress <= 0;
                end else progress <= progress_next;
            end
            HOLD: begin
                if (begin_gap || end_gap) status[4] <= 1;
                if (release_record || expire) begin
                    state <= IDLE;
                    if (expire && !release_record) status[5] <= 1;
                end else
                    progress <= progress_next;
            end
            default: state <= IDLE;
        endcase
        if (reset) begin
            state <= IDLE;
            pending <= 0;
            word_valid <= 0;
            result_known <= 0;
            record_sequence <= 0;
            record_cycles <= 0;
            record_saturated <= 0;
            progress <= 0;
            valid <= 0;
            overflow <= 0;
            status <= 0;
        end
    end
`ifdef VERILATOR
    initial begin
        assert (COUNT_BITS>=1 && LENGTH_BITS>=1);
        assert (MAX_CYCLES>=1 && 64'(MAX_CYCLES)<(64'b1<<LENGTH_BITS));
        assert (HOLD_EDGES>=1 && 64'(HOLD_EDGES)<(64'b1<<RELEASE_BITS));
    end
    assert property (@(posedge clk) disable iff (reset)
        published && !expire && !release_record |=> $stable({record_cycles,record_saturated,record_sequence}));
    assert property (@(posedge clk) disable iff (reset) published |-> !write_count);
`endif
endmodule
