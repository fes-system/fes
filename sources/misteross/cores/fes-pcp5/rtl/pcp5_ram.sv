// SPDX-License-Identifier: MIT
// One synchronous lookup and one fill port. The valid bit lives beside the
// tag, so a cache of any depth costs block RAM alone. Configuration clears
// the tags; a later reset sweeps them only if a line was ever filled.
// Keep the output invalid during a same-index read/write collision, including
// on parts configured to return the old RAM contents on that clock.
module pcp5_line_cache #(parameter int INDEX_BITS = 9, parameter bit UPDATE_STORES = 0) (
    input logic clk, reset,
    output logic ready,                     // clear while a reset sweep owns the tags
    input logic [27:0] prefetch, lookup, early_line,
    output logic lookup_done, hit, early_match,
    output logic [127:0] data,
    input logic fill,
    input logic [27:0] fill_line,
    input logic [127:0] fill_data,
    input logic invalidate,                 // never on the clock of a fill
    input logic [27:0] invalid_line,
    // A store looks its own line up in a second copy of the tags, read
    // at probe_line from the clock before cpu_store.
    input logic [27:0] probe_line,
    input logic cpu_store,
    input logic [27:0] store_line,
    input logic [15:0] store_be,
    input logic [127:0] store_data
);
    localparam int SETS = 1 << INDEX_BITS;
    localparam int TAG = 28 - INDEX_BITS;
    (* ramstyle = "M20K" *) logic [127:0] lines [SETS];
    (* ramstyle = "M20K" *) logic [TAG:0] tags [SETS];      // {valid, physical tag}
    (* ramstyle = "M20K" *) logic [TAG:0] store_tags [SETS];
    // Quartus stops a loop at 5,000 iterations, so clear the tags in blocks.
    localparam int CLEAR_BLOCK = 1 << (INDEX_BITS > 10 ? 10 : INDEX_BITS);
    initial for (int part=0; part<SETS/CLEAR_BLOCK; part++)
        for (int n=0; n<CLEAR_BLOCK; n++) begin
            tags[part*CLEAR_BLOCK+n] = '0; store_tags[part*CLEAR_BLOCK+n] = '0;
        end
    logic [TAG:0] probe_q;
    logic [27:0] probe_line_q;
    logic probe_collision;
    logic [27:0] request_q;
    logic [TAG:0] tag_q;
    logic collision;
    logic sweeping = 0, dirty = 0, drop_pending = 0;
    logic [INDEX_BITS-1:0] sweep_index;
    logic [27:0] drop_line;
    assign ready = !sweeping;
    wire [INDEX_BITS-1:0] read_index = prefetch[INDEX_BITS-1:0];
    // The data cache takes a store into its resident line; the instruction
    // cache drops that line. A store to a line that is not resident leaves
    // the line sharing its index alone. Only a probe that could not be read
    // drops that line unseen.
    wire probe_known = probe_line_q == store_line && !probe_collision;
    wire probe_hit = probe_known && probe_q == {1'b1,store_line[27:INDEX_BITS]};
    wire update_store = cpu_store && UPDATE_STORES && probe_hit;
    wire kill = cpu_store && (!probe_known || (!UPDATE_STORES && probe_hit));
    wire [INDEX_BITS-1:0] write_index = fill ? fill_line[INDEX_BITS-1:0] : store_line[INDEX_BITS-1:0];
    // A write-through miss does not allocate. On a hit the physical store
    // updates the resident bytes, avoiding an otherwise compulsory refill.
    for (genvar lane=0; lane<16; lane++) begin : byte_write
        always_ff @(posedge clk)
            if (fill || (update_store && store_be[lane]))
                lines[write_index][8*lane+:8] <= fill ? fill_data[8*lane+:8] : store_data[8*lane+:8];
    end
    // The tags have one write port. A fill or a store's own invalidation
    // takes it first; an external invalidation waits one clock in drop_line,
    // which masks every lookup of that line until it is written.
    wire tag_busy = sweeping || fill || kill;
    wire drop_now = !tag_busy && (drop_pending || invalidate);
    wire [27:0] dropped = drop_pending ? drop_line : invalid_line;
    wire tag_write = sweeping || fill || kill || drop_now;
    wire [INDEX_BITS-1:0] tag_index = sweeping ? sweep_index : fill || kill ? write_index : dropped[INDEX_BITS-1:0];
    // Two invalidations cannot both wait. Sweep rather than lose one.
    wire drop_overflow = invalidate && drop_pending && tag_busy;
    always_ff @(posedge clk) begin
        tag_q <= tags[read_index];
        data <= lines[read_index];
        request_q <= prefetch;
        collision <= (tag_write && tag_index == read_index) || (update_store && write_index == read_index);
        if (tag_write) begin
            tags[tag_index] <= {fill && !sweeping, fill_line[27:INDEX_BITS]};
            store_tags[tag_index] <= {fill && !sweeping, fill_line[27:INDEX_BITS]};
        end
        probe_q <= store_tags[probe_line[INDEX_BITS-1:0]];
        probe_line_q <= probe_line;
        probe_collision <= tag_write && tag_index == probe_line[INDEX_BITS-1:0];
        if (fill) dirty <= 1;
        if (drop_now) begin
            drop_pending <= drop_pending && invalidate;
            drop_line <= invalid_line;
        end else if (invalidate) begin
            drop_pending <= 1;
            drop_line <= invalid_line;
        end
        if ((reset && (dirty || fill)) || drop_overflow) begin
            sweeping <= 1;
            sweep_index <= 0;
            drop_pending <= 0;
        end else if (sweeping) begin
            sweep_index <= sweep_index + 1'b1;
            if (&sweep_index) begin
                sweeping <= 0;
                dirty <= 0;
            end
        end
`ifndef SYNTHESIS
        assert (reset || !(fill && kill));
        assert (reset || !(fill && invalidate));
`endif
    end
    wire dropping = (invalidate && invalid_line == request_q) || (drop_pending && drop_line == request_q);
    // Both ports may use the registered data only for its exact physical line.
    wire resident = tag_q == {1'b1,request_q[27:INDEX_BITS]} && !dropping;
    assign lookup_done = !reset && !sweeping && request_q == lookup && !collision;
    assign hit = lookup_done && resident;
    // The synchronous read may predict a set. Validate its registered set,
    // tag and snoop against the physical line of the admitted early load.
    assign early_match = !reset && !sweeping && !collision &&
                          request_q[INDEX_BITS-1:0] == early_line[INDEX_BITS-1:0] &&
                          tag_q == {1'b1,early_line[27:INDEX_BITS]} &&
                          !(invalidate && invalid_line == early_line) && !(drop_pending && drop_line == early_line);
endmodule

// Physical RAM transport. Both pages of a split data write must already be
// admitted RAM. MMIO and translation faults are handled before this port.
// The memory owner quiesces outstanding Avalon reads before resetting it.
// A refill reads its whole aligned group of lines in one burst. Every ROM,
// VGA, page and RAM-top boundary is a group boundary, so no burst crosses one.
module pcp5_ram #(
    parameter int I_INDEX_BITS = 12, D_INDEX_BITS = 14, GROUP_BITS = 3
) (
    input logic clk, reset,
    output logic idle,
    input logic if_valid,
    // if_lookup_line is the line read on this clock. An answer is given
    // only for if_line, on the clock after that was the line read.
    input logic [27:0] if_line, if_lookup_line,
    output logic if_ready,
    output logic [127:0] if_data,
    // The answer as it is known before the line asked for is: a refill beat
    // if one is here, else the line read. if_beat_exact: it is if_data.
    output logic [127:0] if_beat_data,
    output logic if_beat_exact,
    input logic d_valid, d_write,
    input logic [31:0] d_addr, d_wdata,
    // The line read on this clock for a later one to use. The second half
    // of a transfer that crosses a line reads its own line instead.
    input logic [27:0] d_prefetch_line,
    input logic d_early_read,               // an admitted in-line load at d_early_line
    input logic [27:0] d_early_line,
    input logic [3:0] d_early_offset,
    // An early load from the integer pipes is answered on its own clock,
    // straight from the line read; any other waits for d_ready.
    input logic d_early_fast,
    output logic d_early_done,
    output logic [31:0] d_early_rdata,
    // The same line read at a second offset, for a pair of loads.
    input logic [3:0] d_early_second,
    output logic [31:0] d_early_second_rdata,
    // The single-line store taken on this edge carries a second dword,
    // d_second_wdata at offset d_early_second of the same line.
    input logic d_store_pair,
    input logic [31:0] d_second_wdata,
    input logic [3:0] d_be,
    output logic d_ready, d_read_done,       // d_read_done: this clock returns registered read data
    // The write holding register takes a single-line store on this edge,
    // and still holds one the bus has not accepted.
    output logic d_store_taken, store_pending,
    // The owner acknowledges this store itself when it is taken, so its
    // bus write completes no later request.
    input logic d_detach,
    output logic [31:0] d_rdata,
    input logic snoop,
    input logic [27:0] snoop_line,
    output logic store_pulse,
    output logic [27:0] store_line,
    output logic [27:0] av_address,
    output logic av_read, av_write,
    output logic [15:0] av_be,
    output logic [7:0] av_burst,
    output logic [127:0] av_wdata,
    input logic av_wait, av_rvalid,
    input logic [127:0] av_rdata
);
    typedef enum logic [1:0] {IDLE, SEND_READ, WAIT_DATA, SEND_WRITE} state_t;
    state_t state;
    logic second, read_data_port, discard;
    logic refill_single, data_response;
    logic [3:0] refill_offset;
    logic [31:0] low_part;
    // bus_line is the store's line, or the line of the next refill beat.
    logic [27:0] bus_line;
    logic [GROUP_BITS-1:0] demand_beat, beats_left;
    logic [15:0] bus_be;
    logic [127:0] bus_wdata;
    logic d_hit, d_lookup_done, d_early_match, i_lookup_done, i_cache_ready, d_cache_ready;
    wire caches_ready = i_cache_ready && d_cache_ready;
    logic [127:0] d_line_data;
    wire [19:0] mask = {16'b0,d_be} << d_addr[3:0];
    wire split = |mask[19:16];
    wire [27:0] d_line = d_addr[31:4] + 28'(second);
    wire [4:0] offset = {1'b0,d_addr[3:0]};
    wire [31:0] low_read = 32'(d_line_data >> {offset[3:0],3'b000});
    wire [31:0] high_read = d_line_data[31:0] << ((5'd16-offset)*8);
    wire [159:0] shifted_write = {128'b0,d_wdata} << {offset[3:0],3'b000};
    wire [15:0] second_mask = d_store_pair ? 16'hf << d_early_second : 16'd0;
    wire [127:0] second_write = {96'b0,d_second_wdata} << {d_early_second,3'b000};

    assign idle = state == IDLE && !second && !data_response && caches_ready;
    assign av_address = bus_line;
    assign av_read = state == SEND_READ && !reset;
    assign av_write = state == SEND_WRITE && !reset;
    assign av_be = av_write ? bus_be : 16'hffff;
    assign av_burst = state == SEND_READ ? 8'(1 << GROUP_BITS) : 8'd1;
    assign av_wdata = bus_wdata;
    assign store_pulse = av_write && !av_wait;
    assign store_line = bus_line;
    wire read_response = av_rvalid && (state == WAIT_DATA || (av_read && !av_wait));
    // A snoop owns the tag write port on its clock, so the beat is dropped.
    // A requester whose own beat is dropped asks again.
    wire fill = read_response && !discard && !snoop;
    wire demanded = bus_line[GROUP_BITS-1:0] == demand_beat;
    // A single-line operand can use its beat on the same edge that fills
    // L1. Split operands still assemble through the cache.
    wire return_refill = fill && read_data_port && refill_single && demanded;
    // Hits never use Avalon, so loads from resident lines go on while a
    // refill of either cache is outstanding.
    wire d_lookup_available = state != SEND_WRITE;
    // A store waiting on the bus changes only its own line. A load from
    // any other resident line need not wait for it.
    wire beside_store = state == SEND_WRITE && !second;
    wire read_hit = (d_lookup_available || (beside_store && d_line != bus_line)) &&
                    !data_response && d_valid && !d_write && d_hit;
    wire early_hit = (d_lookup_available || (beside_store && d_early_line != bus_line)) && !second &&
                     !data_response && d_early_read && !d_valid && d_early_match;
    // The placed scalar design's worst path traversed instruction alignment,
    // the effective address, cached data shift and x87 operand conversion
    // inside one edge. A registered response ends the data path here.
    logic bus_detached;
    assign d_early_done = early_hit && d_early_fast;
    assign d_early_rdata = 32'(d_line_data >> {d_early_offset,3'b0});
    assign d_early_second_rdata = 32'(d_line_data >> {d_early_second,3'b0});
    assign d_ready = !reset && (data_response || (store_pulse && !bus_detached && (!split || second)));
    assign d_read_done = data_response;
    assign d_store_taken = !reset && state == IDLE && caches_ready && !data_response && d_valid && d_write && !split && !second;
    assign store_pending = state == SEND_WRITE;

    // The fetch window captures the accepted beat only for the current physical
    // request. An intervening invalidation still forces the usual refetch.
    // Read both tag copies at the store's line from the clock it is taken
    // until the bus accepts it. No refill can start in between.
    wire [27:0] store_probe = state == SEND_WRITE ? bus_line : d_line;
    wire icache_hit;
    wire [127:0] icache_data;
    wire fetch_beat = !reset && fill && !read_data_port;
    wire fetch_refill = fetch_beat && if_line == bus_line;
    assign if_ready = icache_hit || fetch_refill;
    assign if_data = fetch_refill ? av_rdata : icache_data;
    assign if_beat_data = fetch_beat ? av_rdata : icache_data;
    assign if_beat_exact = fetch_refill || !fetch_beat;
    pcp5_line_cache #(.INDEX_BITS(I_INDEX_BITS)) icache (
        .clk,.reset,.ready(i_cache_ready),.prefetch(if_lookup_line),.lookup(if_line),.early_line(28'd0),.lookup_done(i_lookup_done),.hit(icache_hit),.early_match(),.data(icache_data),
        .fill(fill && !read_data_port),.fill_line(bus_line),.fill_data(av_rdata),
        .invalidate(snoop),.invalid_line(snoop_line),.probe_line(store_probe),.cpu_store(store_pulse),.store_line,
        .store_be(16'd0),.store_data(128'd0)
    );
    pcp5_line_cache #(.INDEX_BITS(D_INDEX_BITS),.UPDATE_STORES(1)) dcache (
        .clk,.reset,.ready(d_cache_ready),.prefetch(second ? d_line : d_prefetch_line),.lookup(d_line),
        .early_line(d_early_line),.lookup_done(d_lookup_done),
        .hit(d_hit),.early_match(d_early_match),.data(d_line_data),
        .fill(fill && read_data_port),.fill_line(bus_line),.fill_data(av_rdata),
        .invalidate(snoop),.invalid_line(snoop_line),.probe_line(store_probe),.cpu_store(store_pulse),.store_line,
        .store_be(bus_be),.store_data(bus_wdata)
    );

    wire need_d_fill = !data_response && d_valid && !d_write && d_lookup_done && !d_hit;
    wire need_i_fill = if_valid && i_lookup_done && !if_ready;
    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            data_response <= 0;
            second <= 0;
            discard <= 0;
        end else begin
            data_response <= (early_hit && !d_early_fast) || (read_hit && (!split || second)) || return_refill;
            if (snoop && snoop_line[27:GROUP_BITS] == bus_line[27:GROUP_BITS] && state != IDLE) discard <= 1;
            // A detached store is a single line and no longer the request on
            // the port, so its bus write advances no half of the one that is.
            if (read_hit || (store_pulse && !bus_detached)) begin
                second <= split && !second;
                if (read_hit) begin
                    if (!split || second) d_rdata <= second ? low_part | high_read : low_read;
                    else low_part <= low_read;
                end
            end
            // Return through the registered data response. If
            // prefetch missed, no transaction starts until ordinary d_valid.
            if (early_hit) d_rdata <= d_early_rdata;
            if (return_refill) d_rdata <= 32'(av_rdata >> {refill_offset,3'b000});
            case (state)
                IDLE: begin
                    discard <= 0;
                    if (!caches_ready) begin
                        // A reset sweep owns both tag stores.
                    end else if (!data_response && d_valid && d_write) begin
                        state <= SEND_WRITE;
                        bus_detached <= d_detach;
                        bus_line <= d_line;
                        bus_be <= second ? {12'b0,mask[19:16]} : mask[15:0] | second_mask;
                        bus_wdata <= second ? {96'b0,shifted_write[159:128]} : shifted_write[127:0];
                        for (int lane=0; lane<16; lane++)
                            if (second_mask[lane]) bus_wdata[8*lane+:8] <= second_write[8*lane+:8];
                    end else if (need_d_fill || need_i_fill) begin
                        state <= SEND_READ;
                        read_data_port <= need_d_fill;
                        refill_single <= !split;
                        refill_offset <= d_addr[3:0];
                        bus_line <= {need_d_fill ? d_line[27:GROUP_BITS] : if_line[27:GROUP_BITS],GROUP_BITS'(0)};
                        demand_beat <= need_d_fill ? d_line[GROUP_BITS-1:0] : if_line[GROUP_BITS-1:0];
                        beats_left <= '1;
                    end
                end
                // No store is taken until the last beat has filled.
                SEND_READ, WAIT_DATA: begin
                    if (av_read && !av_wait) state <= WAIT_DATA;
                    if (read_response) begin
                        bus_line[GROUP_BITS-1:0] <= bus_line[GROUP_BITS-1:0] + 1'b1;
                        beats_left <= beats_left - 1'b1;
                        if (beats_left == 0) state <= IDLE;
                    end
                end
                SEND_WRITE: if (!av_wait) state <= IDLE;
                default: state <= IDLE;
            endcase
        end
    end
endmodule
