// Exact geometry memo. Separate narrow keys from atomic result memory so
// the normal child result does not pass through a second FF bank to cache.
module fes_holly_modifier_clip_memo #(
    parameter int TILES_X=20, TILES_Y=15
) (
    input logic clk, reset, start,
    output logic ready,
    input logic raw_write,
    input logic [3:0] raw_write_word,
    input logic [31:0] raw_write_data,
    input logic [2:0] cache_slot,
    output logic out_valid,
    input logic out_ready,
    output logic out_last, done, unsupported,
    output logic [2:0][25:0] out_x, out_y,
    output logic [2:0][31:0] out_q
);
    typedef enum logic [3:0] {IDLE, KEY_FIRST, KEY_CACHE_READ, KEY_CHECK, ENGINE_START,
                             ENGINE, WRITE_LOAD, WRITE_ENTRY, HIT_EMIT, FINISH} state_t;
    state_t state;
    logic [2:0] slot;
    logic [1:0] vertex, field;
    logic [7:0] valid_entries, triangle_entries;
    logic child_multiple, child_single, failed;
    logic [1:0] raw_coord,raw_vertex;
    logic [31:0] memory_q, live_key;
    logic child_feeding, child_store;
    logic child_ready, child_valid, child_last, child_done, child_failed;
    logic [2:0][25:0] child_x, child_y;
    logic [2:0][31:0] child_q;
    wire child_start = !reset && state == ENGINE_START;
    wire child_accept = state == ENGINE && out_ready;

    fes_holly_modifier_clip #(.TILES_X(TILES_X), .TILES_Y(TILES_Y), .CAPTURE_INPUTS(0)) child (
        .clk,.reset,.start(child_start),.ready(child_ready),.in_x('0),.in_y('0),.in_q('0),
        .out_valid(child_valid),.out_ready(child_accept),.out_last(child_last),.done(child_done),
        .unsupported(child_failed),.out_x(child_x),.out_y(child_y),.out_q(child_q),
        .raw_coord,.raw_vertex,.shared_raw(memory_q)
    );

    // Both counters remain 0..2. The fourth address in each field is unused.
    wire final_word = field == 2 && vertex == 2;
    wire [1:0] next_vertex = vertex == 2 ? 2'd0 : vertex+1'b1;
    wire [1:0] next_field = vertex == 2 ? field+1'b1 : field;
    wire key_match = memory_q == live_key;
    wire child_last_raw = raw_coord==2 && raw_vertex==2;
    wire [1:0] next_raw_coord = raw_coord==2 ? 2'd0 : raw_coord+1'b1;
    wire [1:0] next_raw_vertex = raw_coord==2 ? raw_vertex+1'b1 : raw_vertex;
    wire child_read = state==ENGINE_START ||
                      (state==ENGINE && child_feeding && child_store && !child_last_raw && !child_done);

    // One 32-bit synchronous port for both stored cache keys and the
    // nine live geometry words. The upper address bank is scratch,
    // leaving eight full, disjoint, exact cache keys in the lower bank.
    // Key checks alternate live and stored reads. The comparison edge
    // requests the next live word, so a warm compare adds only one edge
    // per word. Child conversion owns the port only after a miss.
    logic [7:0] memory_address;
    logic [31:0] memory_data;
    logic rd_en, wr_en;
    always_comb begin
        memory_address = 0;
        memory_data = 0;
        rd_en = 0;
        wr_en = 0;
        if (!reset) begin
            if (state==IDLE && raw_write) begin
                memory_address={4'b1000,raw_write_word};
                memory_data=raw_write_data;
                wr_en=1;
            end else if (state==KEY_FIRST || state==WRITE_LOAD) begin
                memory_address={4'b1000,field,vertex};
                rd_en=1;
            end else if (state==KEY_CACHE_READ || state==WRITE_ENTRY) begin
                memory_address={1'b0,slot,field,vertex};
                memory_data=memory_q;
                rd_en=state==KEY_CACHE_READ;
                wr_en=state==WRITE_ENTRY;
            end else if (state==KEY_CHECK && key_match && !final_word) begin
                memory_address={4'b1000,next_field,next_vertex};
                rd_en=1;
            end else if (child_read) begin
                memory_address=state==ENGINE_START ? 8'h80 :
                              {4'b1000,next_raw_coord,next_raw_vertex};
                rd_en=1;
            end
        end
    end
    (* ramstyle = "M20K, no_rw_check" *) logic [31:0] keys[256];
    always_ff @(posedge clk) begin
        if(wr_en) keys[memory_address] <= memory_data;
        if(rd_en) memory_q <= keys[memory_address];
    end

    typedef struct packed {logic [2:0][25:0] x,y; logic [2:0][31:0] q;} payload_t;
    (* ramstyle = "M20K, no_rw_check" *) payload_t values[8];
    payload_t value_q;
    wire value_wren = !reset && child_valid && child_accept && child_last && !child_multiple;
    wire value_rden = !reset && state == KEY_CHECK && final_word && key_match && triangle_entries[slot];
    always_ff @(posedge clk) begin
        if (value_wren) values[slot] <= {child_x,child_y,child_q};
        if (value_rden) value_q <= values[slot];
    end

    wire memo_emit = !reset && state == HIT_EMIT;
    wire bypass_emit = !reset && state == ENGINE && child_valid;
    assign ready = !reset && state == IDLE;
    assign out_valid = memo_emit || bypass_emit;
    assign out_last = memo_emit || (bypass_emit && child_last);
    // The consumer samples the payload only on the valid/ready handshake.
    assign out_x = state == HIT_EMIT ? value_q.x : child_x;
    assign out_y = state == HIT_EMIT ? value_q.y : child_y;
    assign out_q = state == HIT_EMIT ? value_q.q : child_q;
    assign done = !reset && state == FINISH;
    assign unsupported = done && failed;

    // The existing child spends two clocks on each raw word: CONVERT
    // then CONVERT_STORE, which still reads its sign. Read the next input
    // at the latter edge, never replacing the current word before use.
    always_ff @(posedge clk) begin
        if (reset) begin
            child_feeding<=0;
            child_store<=0;
        end else if (child_start) begin
            child_feeding<=1;
            child_store<=0;
        end else if (state==ENGINE && child_feeding) begin
            child_store<=!child_store;
            if (child_done || (child_store && child_last_raw))
                child_feeding<=0;
        end
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            valid_entries <= 0;
        end else case (state)
            IDLE: if (start) begin
                slot <= cache_slot;
                failed <= 0;
                child_multiple <= 0;
                child_single <= 0;
                {field,vertex} <= 0;
                state <= valid_entries[cache_slot] ? KEY_FIRST : ENGINE_START;
            end
            KEY_FIRST: state <= KEY_CACHE_READ;
            KEY_CACHE_READ: begin
                live_key <= memory_q;
                state <= KEY_CHECK;
            end
            KEY_CHECK: if (!key_match) state <= ENGINE_START;
            else if (final_word) state <= triangle_entries[slot] ? HIT_EMIT : FINISH;
            else begin
                {field,vertex} <= {next_field,next_vertex};
                state <= KEY_CACHE_READ;
            end
            ENGINE_START: if (child_ready) state <= ENGINE;
            ENGINE: begin
                if (child_valid && child_accept && !child_last) child_multiple <= 1;
                if (value_wren) begin
                    child_single <= 1;
                    valid_entries[slot] <= 0;
                end
                if (child_done) begin
                    failed <= child_failed;
                    if (!child_multiple && !child_failed) begin
                        {field,vertex} <= 0;
                        valid_entries[slot] <= 0;
                        state <= WRITE_LOAD;
                    end else state <= FINISH;
                end
            end
            WRITE_LOAD: state <= WRITE_ENTRY;
            WRITE_ENTRY: if (final_word) begin
                triangle_entries[slot] <= child_single;
                valid_entries[slot] <= 1;
                state <= FINISH;
            end else begin
                {field,vertex} <= {next_field,next_vertex};
                state <= WRITE_LOAD;
            end
            HIT_EMIT: if (out_ready) state <= FINISH;
            FINISH: state <= IDLE;
            default: state <= IDLE;
        endcase
    end

`ifdef VERILATOR
    // These are protocol checks only. The render Region always writes the
    // three XYZ triples in order with address zero first.
    logic [15:0] scratch_written;
    logic [7:0] memory_q_address;
    always_ff @(posedge clk) begin
        if (reset || start) scratch_written<=0;
        else if (raw_write) begin
            if (raw_write_word==0) scratch_written<=16'h0001;
            else scratch_written[raw_write_word]<=1;
        end
        if(rd_en) memory_q_address<=memory_address;
    end
    assert property (@(posedge clk) disable iff (reset)
        state != IDLE |-> !raw_write && $stable(cache_slot));
    assert property (@(posedge clk) disable iff (reset)
        raw_write |-> !start && raw_write_word[1:0]!=3 && raw_write_word[3:2]!=3);
    assert property (@(posedge clk) disable iff (reset)
        start |-> state==IDLE && scratch_written==16'h0777);
    assert property (@(posedge clk) disable iff (reset)
        state == ENGINE && child_feeding && !child_done |->
        memory_q_address=={4'b1000,raw_coord,raw_vertex});
    assert property (@(posedge clk) disable iff (reset) !(rd_en && wr_en));
    assert property (@(posedge clk) disable iff (reset) !(value_rden && value_wren));
    assert property (@(posedge clk) disable iff (reset) child_start |-> child_ready);
    assert property (@(posedge clk) disable iff (reset)
        out_valid && !out_ready |=> out_valid && $stable({out_x,out_y,out_q,out_last}));
`endif
endmodule
