// CPU-clock diagnostic leaf. Marker phase and CDC are the caller's job.
// A begin edge counts; an end edge does not. One held record, no backpressure.
module fes_dreamcast_gap_histogram #(
    parameter int MAX_CYCLES = 100_000_000,
    parameter int HOLD_EDGES = 16_777_216,
    parameter int BAND_CYCLES = 15_000_000
) (
    input  logic clk, reset, cancel,
    input  logic begin_gap, end_gap,
    input  logic release_record, clear_status,
    input  logic [2:0] bucket, cpu_bucket,
    input  logic read_word,
    input  logic [3:0] read_index,
    output logic word_valid,
    output logic [26:0] word_count,
    output logic counting, published,
    output logic [26:0] record_cycles, slot_number,
    output logic [31:0] record_sequence,
    output logic timed_out,
    // One window owns every bank, including both independent coarse counts.
    output logic kick, tick_count, write_count, read_ready,
    output logic [1:0] band,
    // bits 0/1/2/3/4/5: orphan end / overlap / length timeout /
    // canceled gap / marker dropped while held / hold expired
    output logic [5:0] status
);
    logic axi_valid, cpu_valid;
    logic [26:0] axi_word, cpu_word;
    fes_dreamcast_gap_bins axi_bins(.clk,.reset,.kick,.tick_count,.write_count,.read_ready,
        .band(2'b0),.bucket,.read_word(read_word && !read_index[3]),.read_index(read_index[2:0]),
        .word_valid(axi_valid),.word_count(axi_word));
    fes_dreamcast_gap_bins cpu_bins(.clk,.reset,.kick,.tick_count,.write_count,.read_ready,
        .band(2'b0),.bucket(cpu_bucket),.read_word(read_word && read_index[3]),.read_index(read_index[2:0]),
        .word_valid(cpu_valid),.word_count(cpu_word));
    assign word_valid = axi_valid || cpu_valid;
    assign word_count = cpu_valid ? cpu_word : axi_word;

    typedef enum logic [1:0] {IDLE, COUNT, HOLD} state_t;
    state_t state;
    assign counting = state==COUNT;
    assign published = state==HOLD;
    localparam int PROGRESS_BITS = 27;
    if (MAX_CYCLES<1 || MAX_CYCLES>=(1<<27) || HOLD_EDGES<1 || HOLD_EDGES>=(1<<27) ||
        BAND_CYCLES<1 || BAND_CYCLES>=(1<<26)) begin : invalid_window
        $error("GAPC window exceeds counter width");
    end
    // The active observation and outstanding record never coexist, so
    // their watchdogs share the same saturating-by-state increment path.
    logic [PROGRESS_BITS-1:0] progress;
    wire [PROGRESS_BITS-1:0] progress_next = progress + 1'b1;
    assign kick = state==IDLE && begin_gap && !end_gap && !cancel;
    wire watchdog = state==COUNT && progress==PROGRESS_BITS'(MAX_CYCLES) && !end_gap;
    assign timed_out = !reset && watchdog && !cancel && !begin_gap;
    wire abort_count = state==COUNT && (begin_gap || cancel || watchdog);
    assign tick_count = !reset && (kick || (state==COUNT && !end_gap && !abort_count));
    assign write_count = !reset && !abort_count && state==COUNT;
    wire expire = state==HOLD && progress==PROGRESS_BITS'(HOLD_EDGES-1);
    assign read_ready = !reset && state==HOLD && !release_record && !expire;
    logic [1:0] current_band;
    // progress is the number of already counted slots. Advance after
    // the last slot of a band. The opening tick always uses band zero.
    // DONE is slot one. Zero is reserved for absent events.
    assign slot_number=kick ? 27'd1 : progress_next;
    assign band=kick ? 2'b0 : current_band;
    always_ff @(posedge clk) begin
        if (reset) current_band<=0;
        else if (kick) current_band<=BAND_CYCLES==1 ? 2'd1 : 2'd0;
        else if (tick_count && (progress==PROGRESS_BITS'(BAND_CYCLES-1) ||
                                progress==PROGRESS_BITS'(2*BAND_CYCLES-1)))
            current_band<=current_band+1'b1;
    end
    always_ff @(posedge clk) begin
        if (clear_status) status <= 0;
        case (state)
            IDLE: begin
                if (begin_gap && end_gap) status[1] <= 1;
                else if (cancel && begin_gap) status[3] <= 1;
                else if (end_gap) status[0] <= 1;
                else if (kick) begin
                    state <= COUNT;
                    progress <= 1;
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
                    record_cycles <= 27'(progress);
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
            record_sequence <= 0;
            record_cycles <= 0;
            progress <= 0;
            status <= 0;
        end
    end
`ifdef VERILATOR
    // Each bank gets at most one increment per tick. The watchdog
    // rejects tick 2^27 before a counter could wrap.
    assert property (@(posedge clk) disable iff (reset)
        published && !expire && !release_record |=> $stable({record_cycles,record_sequence}));
    assert property (@(posedge clk) disable iff (reset) published |-> !write_count);
    assert property (@(posedge clk) disable iff (reset) write_count |-> $past(tick_count));
    assert property (@(posedge clk) disable iff (reset) tick_count |-> band < 3);
`endif
endmodule

// Each bank can count on every CPU edge, even when another bank is
// incrementing. Only the validity bits need clearing on the opening tick.
module fes_dreamcast_gap_bins #(
    parameter int BUCKET_BITS = 3,
    parameter bit BANDED = 0,
    localparam int INDEX_BITS = BUCKET_BITS + (BANDED ? 2 : 0),
    localparam int BINS = (BANDED ? 3 : 1) * (1 << BUCKET_BITS)
) (
    input  logic clk, reset, kick, tick_count, write_count, read_ready,
    input  logic [1:0] band,
    input  logic [BUCKET_BITS-1:0] bucket,
    input  logic read_word,
    input  logic [INDEX_BITS-1:0] read_index,
    output logic word_valid,
    output logic [26:0] word_count
);
    (* ramstyle="M20K, no_rw_check" *) logic [26:0] histogram [0:BINS-1];
    logic [BINS-1:0] valid;
    logic [INDEX_BITS-1:0] pending_index;
    logic [26:0] ram_q, forwarded;
    logic known, read_collision;
    wire [26:0] pending_value = read_collision ? forwarded : known ? ram_q : '0;
    wire [26:0] write_value = pending_value + 1'b1;
    wire host_read = read_ready && read_word;
    wire [INDEX_BITS-1:0] count_index = INDEX_BITS'({band,bucket});
    wire [INDEX_BITS-1:0] ram_index = host_read ? read_index : count_index;
    assign word_count = known ? ram_q : '0;

    // Always use one synchronous RAM read. Same-address collision data is
    // unspecified and never consumed. Forward the value just written.
    always_ff @(posedge clk) begin
        if (tick_count || host_read) ram_q <= histogram[ram_index];
        if (write_count) histogram[pending_index] <= write_value;
    end
    always_ff @(posedge clk) begin
        word_valid <= host_read;
        if (tick_count || host_read) known <= !kick && valid[ram_index];
        if (tick_count) begin
            pending_index <= count_index;
            read_collision <= write_count && pending_index==count_index;
            if (write_count && pending_index==count_index)
                forwarded <= write_value;
        end
        if (reset || kick) valid <= 0;
        else if (write_count) valid[pending_index] <= 1'b1;
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset)
        tick_count || host_read |-> int'(ram_index)<BINS);
    assert property (@(posedge clk) disable iff(reset) write_count |-> !(&pending_value));
`endif
endmodule
