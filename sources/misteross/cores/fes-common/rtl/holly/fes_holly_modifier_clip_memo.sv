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
    output logic out_last, finishing, unsupported,
    output logic [2:0][25:0] out_x, out_y,
    output logic [2:0][31:0] out_q
);
    typedef enum logic [3:0] {IDLE, KEY_FIRST, KEY_CACHE_READ, KEY_CHECK, ENGINE_START,
                             ENGINE, WRITE_LOAD, WRITE_ENTRY, HIT_EMIT, FINISH, NEXT_SLOT} state_t;
    state_t state;
    // The Region supplies the low address bits. Fold five fraction bits
    // of each incoming word into a bank number. The first X starts a new
    // key. A collision still has to match all nine original words.
    logic [4:0] bank;
    always_ff @(posedge clk) begin
        if (raw_write)
            bank <= raw_write_data[20:16] ^
                    (raw_write_word == 0 ? 5'd0 : {bank[3:0],bank[4]});
    end
    wire [7:0] lookup_slot = {bank,cache_slot};
    // Search a group of 32 slots, starting at its hashed offset. Empty
    // slots end the search. If the group is full, replace the last slot
    // examined. A forced miss can affect performance, never the result.
    logic [7:0] slot;
    logic [4:0] probe;
    wire [7:0] following_slot = {slot[7:5],slot[4:0] + 5'd1};
    wire [7:0] read_slot = state == NEXT_SLOT ? following_slot : lookup_slot;
    logic [1:0] vertex, field;
    logic [1:0] emitted, cached;
    logic second, failed;
    logic [1:0] raw_coord,raw_vertex;
    logic [31:0] memory_q, live_key;
    logic child_feeding, child_store;
    logic child_ready, child_valid, child_last, child_done, child_failed;
    logic [2:0][25:0] child_x, child_y;
    logic [2:0][31:0] child_q;
    wire child_start = !reset && state == ENGINE_START;
    logic read_child, present_child;
    wire child_accept = state == ENGINE && present_child && out_ready;

    fes_holly_modifier_clip #(.TILES_X(TILES_X), .TILES_Y(TILES_Y), .CAPTURE_INPUTS(0)) child (
        .clk,.reset,.start(child_start),.ready(child_ready),.in_x('0),.in_y('0),.in_q('0),
        .out_valid(child_valid),.out_ready(child_accept),.out_last(child_last),.done(child_done),
        .unsupported(child_failed),.out_x(child_x),.out_y(child_y),.out_q(child_q),
        .raw_coord,.raw_vertex,.shared_raw(memory_q)
    );

    // Both counters remain 0..2. Each scratch field skips the fourth address.
    wire final_word = field == 2 && vertex == 2;
    wire [1:0] next_vertex = vertex == 2 ? 2'd0 : vertex+1'b1;
    wire [1:0] next_field = vertex == 2 ? field+1'b1 : field;
    wire key_match = memory_q == live_key;
    wire child_last_raw = raw_coord==2 && raw_vertex==2;
    wire [1:0] next_raw_coord = raw_coord==2 ? 2'd0 : raw_coord+1'b1;
    wire [1:0] next_raw_vertex = raw_coord==2 ? raw_vertex+1'b1 : raw_vertex;
    wire child_read = state==ENGINE_START ||
                      (state==ENGINE && child_feeding && child_store && !child_last_raw && !child_done);

    // The first nine banks of 256 words store committed XYZ keys.
    // The last 16 words are for the incoming record in its native order.
    // Field and vertex are each 0..2, so the dense bank is 3*field+vertex.
    wire [3:0] key_word = {field,vertex} - {2'b0,field};
    function automatic logic [11:0] scratch(input logic [3:0] word_index);
        return {8'h90,word_index};
    endfunction
    // Key checks alternate live and stored reads. The comparison edge
    // requests the next live word, so a warm compare adds only one edge
    // per word. Child conversion owns the port only after a miss.
    logic [11:0] memory_address;
    logic [31:0] memory_data;
    logic rd_en, wr_en;
    always_comb begin
        memory_address = 0;
        memory_data = 0;
        rd_en = 0;
        wr_en = 0;
        if (!reset) begin
            if (state==IDLE && raw_write) begin
                memory_address=scratch(raw_write_word);
                memory_data=raw_write_data;
                wr_en=1;
            end else if (state==KEY_FIRST || state==WRITE_LOAD) begin
                memory_address=scratch({field,vertex});
                rd_en=1;
            end else if (state==KEY_CACHE_READ || state==WRITE_ENTRY) begin
                memory_address={key_word,slot};
                memory_data=memory_q;
                rd_en=state==KEY_CACHE_READ;
                wr_en=state==WRITE_ENTRY;
            end else if (state==KEY_CHECK && key_match && !final_word) begin
                memory_address=scratch({next_field,next_vertex});
                rd_en=1;
            end else if (child_read) begin
                memory_address=state==ENGINE_START ? scratch(0) :
                              scratch({next_raw_coord,next_raw_vertex});
                rd_en=1;
            end
        end
    end
    (* ramstyle = "M20K, no_rw_check" *) logic [31:0] keys[2320];
    always_ff @(posedge clk) begin
        if(wr_en) keys[memory_address] <= memory_data;
        if(rd_en) memory_q <= keys[memory_address];
    end

    // The child checks the entire fan against the inclusive physical
    // viewport before asserting valid. Each stored coordinate is thus
    // nonnegative and no larger than TILES times 2^19. Include the
    // endpoint when a dimension is an exact power of two.
    localparam int XW = TILES_X >= 32 ? 25 : 19 + $clog2(TILES_X+1);
    localparam int YW = TILES_Y >= 32 ? 25 : 19 + $clog2(TILES_Y+1);
    typedef struct packed {logic [2:0][XW-1:0] x;
                           logic [2:0][YW-1:0] y;
                           logic [2:0][31:0] q;} payload_t;
    payload_t value_d;
    assign value_d.q=child_q;
    typedef struct packed {logic [1:0] count; payload_t data;} entry_t;
    (* ramstyle = "M20K, no_rw_check" *) entry_t values[512];
    payload_t value_q;
    // The slot is invalidated on ENGINE_START. Stage each new triangle
    // through that same RAM so hits and misses share one output path.
    // Longer fans reuse the slot without publishing any entry. The count
    // RAM encodes invalid, empty, single and pair as 0, 1, 2 and 3.
`ifdef VERILATOR
    // Keep an independent publication-time count for a hit-path check.
    logic [1:0] entries [256];
`endif
    logic [8:0] clear_index;
    wire clearing = !clear_index[8];
    wire publish = state == WRITE_ENTRY && final_word;
    always_ff @(posedge clk) begin
        if (reset) clear_index <= 0;
        else if (clearing) clear_index <= clear_index + 1'b1;
`ifdef VERILATOR
        if (!reset && (clearing || state == ENGINE_START || publish))
            entries[clearing ? clear_index[7:0] : slot] <= publish ? emitted+1'b1 : 0;
        if (!reset && (state==KEY_FIRST || (state==HIT_EMIT && !second)))
            assert(cached==entries[slot]);
`endif
    end

    // The child holds the whole triangle until the consumer accepts it.
    // Use separate write and read edges, even when the consumer is ready.
    wire value_wren = !reset && state == ENGINE && child_valid && !read_child && !present_child;
    always_ff @(posedge clk) begin
        if (reset) begin
            read_child <= 0;
            present_child <= 0;
        end else begin
            read_child <= value_wren;
            if (read_child || child_accept) present_child <= read_child;
        end
    end
    wire fetch_second = state == HIT_EMIT && out_ready && cached == 3 && !second;
    wire value_rden = !reset && ((state == KEY_CHECK && final_word && key_match && cached[1]) ||
                                fetch_second || read_child);
    wire value_offset = read_child ? emitted[0] : fetch_second;
    // Slot zero carries both the count and the first triangle. No lookup
    // can observe an in-progress fill. A nonfinal first triangle predicts
    // a pair. A longer fan overwrites slot zero with an invalid entry,
    // a failure invalidates it, and an empty fill publishes count one.
    // The second hit uses only the payload and its explicit second flag.
    wire count_read = !reset && (start || state == NEXT_SLOT);
    wire failed_fill = state == ENGINE && child_done && child_failed;
    wire empty_fill = !reset && publish && emitted==0;
    wire clear_entry = !reset && (clearing || state==ENGINE_START || failed_fill);
    wire [1:0] new_count = empty_fill ? 2'd1 :
                           value_wren && emitted==0 ? (child_last ? 2'd2 : 2'd3) : 2'd0;
    wire [8:0] write_index = {clearing ? clear_index[7:0] : slot, value_wren && emitted[0]};
    wire [8:0] read_index = count_read ? {read_slot,1'b0} : {slot,value_offset};
    wire packed_write = clear_entry || empty_fill || value_wren;
    wire packed_read = count_read || value_rden;
    logic [1:0] lookup_count, held_count;
    assign cached = state==KEY_FIRST ? lookup_count : held_count;
    always_ff @(posedge clk) begin
        if (packed_write) values[write_index] <= {new_count,value_d};
        if (packed_read) {lookup_count,value_q} <= values[read_index];
        if (state==KEY_FIRST) held_count <= lookup_count;
    end
`ifdef VERILATOR
    always_ff @(posedge clk) if (!reset) begin
        assert(!(packed_write && packed_read));
        assert(!(count_read && value_rden));
        assert(!(clear_entry && (empty_fill || value_wren)));
        if (value_wren && emitted==1) assert(values[{slot,1'b0}].count==2'd3);
        if (publish && emitted!=0)
            assert(values[{slot,1'b0}].count==emitted+1'b1);
    end
`endif

    wire memo_emit = !reset && state == HIT_EMIT;
    wire staged_emit = !reset && present_child;
    assign ready = !reset && !clearing && state == IDLE;
    assign out_valid = memo_emit || staged_emit;
    assign out_last = (memo_emit && (cached == 2 || second)) || (staged_emit && child_last);
    // The consumer samples the payload only on the valid/ready handshake.
    for (genvar i=0;i<3;i++) begin: coordinate
        assign value_d.x[i] = child_x[i][XW-1:0];
        assign value_d.y[i] = child_y[i][YW-1:0];
        assign out_x[i] = 26'(value_q.x[i]);
        assign out_y[i] = 26'(value_q.y[i]);
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff(reset) value_wren |->
            26'(value_d.x[i])==child_x[i] && 26'(value_d.y[i])==child_y[i]);
`endif
    end
    assign out_q = value_q.q;
    // FINISH describes the registered result. The region controller
    // discards it on cancellation before advancing to the next object.
    assign finishing = state == FINISH;
    assign unsupported = finishing && failed;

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
        end else case (state)
            IDLE: if (start && ready) begin
                slot <= lookup_slot;
                probe <= 0;
                failed <= 0;
                emitted <= 0;
                second <= 0;
                {field,vertex} <= 0;
                state <= KEY_FIRST;
            end
            KEY_FIRST: state <= cached != 0 ? KEY_CACHE_READ : ENGINE_START;
            KEY_CACHE_READ: begin
                live_key <= memory_q;
                state <= KEY_CHECK;
            end
            NEXT_SLOT: begin
                slot <= following_slot;
                probe <= probe + 1'b1;
                {field,vertex} <= 0;
                state <= KEY_FIRST;
            end
            KEY_CHECK: if (!key_match) state <= &probe ? ENGINE_START : NEXT_SLOT;
            else if (final_word) state <= cached[1] ? HIT_EMIT : FINISH;
            else begin
                {field,vertex} <= {next_field,next_vertex};
                state <= KEY_CACHE_READ;
            end
            ENGINE_START: if (child_ready) state <= ENGINE;
            ENGINE: begin
                if (child_valid && child_accept && emitted != 3)
                    emitted <= emitted + 1'b1;
                if (child_done) begin
                    failed <= child_failed;
                    if (emitted != 3 && !child_failed) begin
                        {field,vertex} <= 0;
                        state <= WRITE_LOAD;
                    end else state <= FINISH;
                end
            end
            WRITE_LOAD: state <= WRITE_ENTRY;
            WRITE_ENTRY: if (final_word) begin
                state <= FINISH;
            end else begin
                {field,vertex} <= {next_field,next_vertex};
                state <= WRITE_LOAD;
            end
            HIT_EMIT: if (out_ready) begin
                if (fetch_second) second <= 1;
                else state <= FINISH;
            end
            FINISH: state <= IDLE;
            default: state <= IDLE;
        endcase
    end

`ifdef VERILATOR
    // These are protocol checks only. The render Region always writes the
    // three XYZ triples in order with address zero first.
    logic [15:0] scratch_written;
    logic [11:0] memory_q_address;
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
        start |-> ready && scratch_written==16'h0777);
    assert property (@(posedge clk) disable iff (reset)
        state == ENGINE && child_feeding && !child_done |->
        memory_q_address==scratch({raw_coord,raw_vertex}));
    assert property (@(posedge clk) disable iff (reset)
        state == KEY_CACHE_READ || state == WRITE_ENTRY |->
        field < 3 && vertex < 3 && memory_address < 12'h900 && memory_address[7:0] == slot);
    assert property (@(posedge clk) disable iff (reset)
        (rd_en || wr_en) && state != KEY_CACHE_READ && state != WRITE_ENTRY |->
        memory_address[11:4] == 8'h90);
    assert property (@(posedge clk) disable iff (reset)
        state != IDLE |-> slot[7:5] == lookup_slot[7:5] &&
                          slot[4:0] == lookup_slot[4:0] + probe);
    assert property (@(posedge clk) disable iff (reset)
        state == NEXT_SLOT |-> !(&probe) && !wr_en && !publish);
    assert property (@(posedge clk) disable iff (reset)
        state == KEY_CHECK && !key_match && &probe |=> state == ENGINE_START);
    assert property (@(posedge clk) disable iff (reset)
        state == NEXT_SLOT |=> state == KEY_FIRST && field == 0 && vertex == 0);
    assert property (@(posedge clk) disable iff (reset) !(rd_en && wr_en));
    assert property (@(posedge clk) disable iff (reset) !(value_rden && value_wren));
    assert property (@(posedge clk) disable iff (reset)
        read_child || present_child |-> state == ENGINE && child_valid && !child_done && entries[slot] == 0);
    assert property (@(posedge clk) disable iff (reset)
        present_child |-> !read_child && {out_x,out_y,out_q} == {child_x,child_y,child_q});
    assert property (@(posedge clk) disable iff (reset)
        value_wren |=> read_child);
    assert property (@(posedge clk) disable iff (reset)
        read_child |=> present_child);
    assert property (@(posedge clk) disable iff (reset)
        child_accept == (staged_emit && out_ready));
    assert property (@(posedge clk) disable iff (reset) child_start |-> child_ready);
    assert property (@(posedge clk) disable iff (reset)
        out_valid && !out_ready |=> out_valid && $stable({out_x,out_y,out_q,out_last}));
`endif
endmodule
