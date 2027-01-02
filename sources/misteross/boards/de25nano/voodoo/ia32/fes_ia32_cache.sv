// SPDX-License-Identifier: GPL-3.0-or-later
// Private write-back L1 for the flat 32 MiB address space. A request
// starts with a single-cycle pulse. The client owns the port up to done.
// A miss transfers a whole aligned 32-byte line across the clock boundary.
module fes_ia32_cache (
    input logic clk, reset, sweep,
    input logic [11:0] sweep_index,
    input logic start, write, cancel,
    input logic [24:0] preview,
    input fes_ia32_pkg::width_t preview_width,
    input logic consume, quick_write, fp_word,
    input logic [31:0] issue_word,
    output logic preview_hit, real_word,
    input fes_ia32_pkg::width_t width,
    input logic [24:0] address,
    input logic [63:0] wdata,
    output logic done, missed, draining,
    output logic [4:0] offset,
    output logic [31:0] lane_data,
    output logic [63:0] rdata,
    output logic [255:0] line,
    output logic request, store,
    output logic [19:0] block,
    output logic [255:0] payload,
    input logic ack,
    input logic [255:0] reply
);
    import fes_ia32_pkg::*;
    typedef enum logic [2:0] {IDLE, LOOK, DRAIN, REFILL, RETRY} state_t;
    state_t state;
    // Two 32 KiB ways. Split the high address into 1 MiB and 32 KiB
    // strides and fold them into separate halves of the set number.
    // Eight spare bits per 20-bit tag store the exponent class of
    // each aligned single. Classify merged data at the write port,
    // keeping the byte shifter out of the decision to issue an x87 op.
    typedef struct packed {logic valid, dirty; logic [9:0] tag; logic [7:0] normal;} tag_t;
    tag_t tag [2];
    logic [255:0] lines [2];
    function automatic logic [9:0] fold(input logic [9:0] upper);
        return {upper[4:0],upper[9:5]};
    endfunction
    function automatic logic [9:0] set_of(input logic [19:0] a);
        return a[9:0] ^ fold(a[19:10]);
    endfunction
    function automatic logic [7:0] lanes(input width_t size);
        case (size)
            BYTE: return 8'h01; WORD: return 8'h03;
            DWORD: return 8'h0f; QWORD: return 8'hff;
        endcase
    endfunction
    logic [19:0] current;
    logic writing, second;
    logic [39:0] strobe;
    logic [63:0] unaligned;
    wire [63:0] rotated = 64'({unaligned,unaligned} >> {~offset[2:0]+3'd1,3'b0});
    logic [63:0] lower;
    wire [1:0] tag_hit, match_way;
    wire match = |match_way;
    wire lookup = start || state == RETRY;
    logic previewed, bypass;
    logic [1:0] bypass_way;
    logic [255:0] bypass_line;
    logic lru;
    wire victim = tag[0].valid && (!tag[1].valid || lru);
    wire dirty = tag[victim].valid && tag[victim].dirty;
    assign line = bypass ? bypass_line : lines[tag_hit[1]];
    wire cross_line = |strobe[39:32] && !second;
    // Forwarding only applies to an idle preview. Keep its select
    // out of the checked completion path back to instruction issue.
    wire hit = state == LOOK && !cancel && |tag_hit;
    assign missed = state == LOOK && !cancel && !(|tag_hit);
    assign done = hit && !cross_line;
    // A speculative read never starts an external transaction. Use
    // the otherwise idle port. Forward a write to the same line and
    // reject a different tag in the set while either way is written.
    wire peek = !sweep && ((state == IDLE && !start) || done);
    assign preview_hit = previewed && (bypass || |tag_hit);
    // Read the requested line first. Hold a dirty victim in one
    // write-back slot as the refill replaces it. Local hits can
    // continue while that slot owns the bus. A later miss waits for
    // the write response, even if it would replace a clean line.
    wire [9:0] set_number = set_of(current);
    wire [19:0] evicted = {tag[victim].tag,set_number ^ fold(tag[victim].tag)};
    logic [19:0] saved_block;
    wire fill = state == REFILL && ack;
    assign request = store || state == REFILL;
    assign draining = state == DRAIN;
    assign block = store ? saved_block : current;
    always_ff @(posedge clk) begin
        if (reset) store <= 0;
        else if (ack) store <= state == REFILL && dirty;
        if (fill) begin
            saved_block <= evicted;
            payload <= lines[victim];
        end
    end
    wire update = (hit && writing) || quick_write;
    wire [9:0] ram_index = sweep ? sweep_index[9:0] : set_number;
    wire [31:0] mask = second ? {24'b0,strobe[39:32]} : strobe[31:0];
    wire [19:0] read_block = state == RETRY ? current : start ? address[24:5] : preview[24:5];
    wire [9:0] read_index = set_of(read_block);
    (* ramstyle = "M20K, no_rw_check" *) logic replace_way [1024];
    always_ff @(posedge clk) begin
        if (hit || consume || quick_write) replace_way[set_number] <= match_way[0];
        if (lookup) lru <= replace_way[read_index];
    end
    // LOOK already holds the addressed line. Merge byte strobes into
    // that copy so each way needs one full-width RAM write enable.
    // Separate byte memories waste half a block at this set depth.
    // A quick store is an aligned operand at the current issue stage.
    // Its data may have changed since the tag and byte enables were
    // read. Aligned x87 singles use the same path one cycle later,
    // with an explicit lookup and a value held through any refill.
    // Share the store alignment mux across all four 64-bit slices.
    (* keep *) wire [63:0] bytes;
    assign bytes = state == IDLE || fp_word ? {2{issue_word}} : rotated;
    wire [255:0] merged;
    for (genvar n=0; n<32; n++) begin : g_byte
        assign merged[8*n +: 8] = mask[n] ? bytes[8*(n%8) +: 8] : line[8*n +: 8];
    end
    wire [255:0] write_line = fill ? reply : merged;
    wire [7:0] normal;
    logic [7:0] bypass_type;
    for (genvar n=0; n<8; n++) begin : g_type
        wire [7:0] exponent = write_line[32*n+23 +: 8];
        assign normal[n] = |exponent && !(&exponent);
    end
    wire [2:0] lane = offset[4:2];
    // Select the addressed word from each way while the tags compare.
    // Forwarding and hit arithmetic only need the final three-way mux.
    wire [31:0] word0 = lines[0][32*lane +: 32];
    wire [31:0] word1 = lines[1][32*lane +: 32];
    assign lane_data = bypass ? bypass_line[32*lane +: 32] :
                       tag_hit[1] ? word1 : word0;
    assign real_word = offset[1:0] == 0 && !second &&
                       (bypass ? bypass_type[lane] : tag_hit[1] ? tag[1].normal[lane] : tag[0].normal[lane]);
    for (genvar way=0; way<2; way++) begin : g_way
        (* ramstyle = "M20K, no_rw_check" *) tag_t tags [1024];
        (* ramstyle = "M20K, no_rw_check" *) logic [255:0] data [1024];
        assign tag_hit[way] = tag[way].valid && tag[way].tag == current[19:10];
        assign match_way[way] = bypass ? bypass_way[way] : tag_hit[way];
        wire allocate = fill && victim == way[0];
        wire modify = update && match_way[way];
        always_ff @(posedge clk) begin
            if (sweep || allocate || modify)
                tags[ram_index] <= {!sweep,modify,current[19:10],normal};
            if (allocate || modify) data[ram_index] <= write_line;
            if (lookup || peek) begin
                tag[way] <= tags[read_index];
                lines[way] <= data[read_index];
            end
        end
    end
    wire [1:0] following = offset[4:3] + 2'd1;
    wire [127:0] pair = second ? {line[63:0],lower} :
        {line[64*following +: 64],line[64*offset[4:3] +: 64]};
    assign rdata = 64'(pair >> {offset[2:0],3'b0});
    always_ff @(posedge clk) begin
        previewed <= !reset && peek && (!update || current == preview[24:5] ||
                                         set_number != set_of(preview[24:5]));
        bypass <= !reset && peek && update && current == preview[24:5];
        bypass_way <= match_way;
        bypass_line <= merged;
        bypass_type <= normal;
        if (peek) begin
            current <= preview[24:5];
            offset <= preview[4:0];
            strobe <= {32'd0,lanes(preview_width)} << preview[4:0];
            second <= 0;
        end
        if (reset) state <= IDLE;
        else case (state)
            IDLE: if (start) begin
                current <= address[24:5];
                offset <= address[4:0];
                writing <= write;
                second <= 0;
                unaligned <= wdata;
                strobe <= {32'd0,lanes(width)} << address[4:0];
                state <= LOOK;
            end
            LOOK: if (cancel) state <= IDLE;
                else if (!match) state <= store && !ack ? DRAIN : REFILL;
                else if (cross_line) begin
                    second <= 1;
                    current <= current + 1'b1;
                    lower <= line[255:192];
                    state <= RETRY;
                end else state <= IDLE;
            DRAIN: if (ack) state <= REFILL;
            REFILL: if (ack) state <= RETRY;
            RETRY: state <= LOOK;
            default: state <= IDLE;
        endcase
    end
    // synthesis translate_off
    always_ff @(posedge clk) if (!reset) begin
        if (consume || quick_write) assert (state == IDLE && preview_hit && !start && !second && !(&match_way));
        if (bypass) assert (state == IDLE && previewed && $onehot(bypass_way));
        if (start) assert (state == IDLE && !sweep);
        if (state == LOOK) assert (!bypass && !(&match_way));
        assert (preview_hit == (previewed && match));
        if (fill && dirty) assert (evicted != current);
        if (store) assert (state != REFILL);
        if (draining) assert (store);
        if (ack) assert (request);
        if (update) assert (|mask);
        if (update && fp_word) assert (writing && offset[1:0] == 0 && !second && !quick_write);
        if (done || preview_hit) assert (lane_data == line[32*lane +: 32]);
        if ((done || preview_hit) && offset[1:0] == 0 && !second)
            assert (real_word == (|rdata[30:23] && !(&rdata[30:23])));
    end
    // synthesis translate_on
endmodule
