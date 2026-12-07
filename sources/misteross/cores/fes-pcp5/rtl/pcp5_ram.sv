// SPDX-License-Identifier: MIT
// One synchronous lookup and one fill port. Only validity needs clearing.
// Keep the output invalid during a same-index read/write collision, including
// on parts configured to return the old RAM contents on that clock.
module pcp5_line_cache #(parameter int INDEX_BITS = 9, parameter bit UPDATE_STORES = 0) (
    input logic clk, reset,
    input logic [27:0] prefetch, lookup,
    output logic lookup_done, hit, prefetch_hit,
    output logic [127:0] data,
    input logic fill,
    input logic [27:0] fill_line,
    input logic [127:0] fill_data,
    input logic invalidate,
    input logic [27:0] invalid_line,
    input logic cpu_store,
    input logic [27:0] store_line,
    input logic [15:0] store_be,
    input logic [127:0] store_data
);
    localparam int SETS = 1 << INDEX_BITS;
    (* ramstyle = "M20K" *) logic [127:0] lines [SETS];
    (* ramstyle = "M20K" *) logic [27:INDEX_BITS] tags [SETS];
    logic [SETS-1:0] valid;
    logic [27:0] request_q;
    logic [27:INDEX_BITS] tag_q;
    logic collision;
    wire [INDEX_BITS-1:0] read_index = prefetch[INDEX_BITS-1:0];
    // Only the data port looks up the store tag. With a completed lookup,
    // a miss leaves the unrelated resident line at this index intact.
    wire store_lookup = UPDATE_STORES && lookup == store_line && lookup_done;
    wire update_store = cpu_store && store_lookup && hit;
    wire [INDEX_BITS-1:0] write_index = fill ? fill_line[INDEX_BITS-1:0] : store_line[INDEX_BITS-1:0];
    // A write-through miss does not allocate. On a hit the physical store
    // updates the resident bytes, avoiding an otherwise compulsory refill.
    for (genvar lane=0; lane<16; lane++) begin : byte_write
        always_ff @(posedge clk)
            if (fill || (update_store && store_be[lane]))
                lines[write_index][8*lane+:8] <= fill ? fill_data[8*lane+:8] : store_data[8*lane+:8];
    end
    always_ff @(posedge clk) begin
        tag_q <= tags[read_index];
        data <= lines[read_index];
        request_q <= prefetch;
        collision <= (fill || update_store) && write_index == read_index;
        if (fill) begin
            tags[fill_line[INDEX_BITS-1:0]] <= fill_line[27:INDEX_BITS];
        end
        if (reset) valid <= '0;
        else begin
            if (fill) valid[fill_line[INDEX_BITS-1:0]] <= 1;
            if (invalidate) valid[invalid_line[INDEX_BITS-1:0]] <= 0;
            if (cpu_store && !store_lookup) valid[store_line[INDEX_BITS-1:0]] <= 0;
        end
    end
    // Both ports may use the registered data only for its exact physical line.
    wire resident = tag_q == request_q[27:INDEX_BITS] && valid[request_q[INDEX_BITS-1:0]] &&
                    !(invalidate && invalid_line == request_q);
    assign lookup_done = !reset && request_q == lookup && !collision;
    assign hit = lookup_done && resident;
    assign prefetch_hit = !reset && !collision && request_q == prefetch && resident;
endmodule

// Physical RAM transport. Both pages of a split data write must already be
// admitted RAM. MMIO and translation faults are handled before this port.
// The memory owner quiesces outstanding Avalon reads before resetting it.
module pcp5_ram #(
    parameter int I_INDEX_BITS = 9, D_INDEX_BITS = 10
) (
    input logic clk, reset,
    output logic idle,
    input logic if_valid,
    input logic [27:0] if_line,
    output logic if_ready,
    output logic [127:0] if_data,
    input logic d_valid, d_write,
    input logic [31:0] d_addr, d_wdata,
    input logic [27:0] d_prefetch_line,
    input logic d_early_read,               // an admitted aligned dword at d_prefetch_line
    input logic [1:0] d_early_word,
    input logic [3:0] d_be,
    output logic d_ready,
    output logic [31:0] d_rdata,
    input logic snoop,
    input logic [27:0] snoop_line,
    output logic store_pulse,
    output logic [27:0] store_line,
    output logic [27:0] av_address,
    output logic av_read, av_write,
    output logic [15:0] av_be,
    output logic [127:0] av_wdata,
    input logic av_wait, av_rvalid,
    input logic [127:0] av_rdata
);
    typedef enum logic [2:0] {IDLE, SEND_READ, WAIT_DATA, SEND_WRITE, READ_DONE} state_t;
    state_t state;
    logic second, read_data_port, discard;
    logic refill_single;
    logic [3:0] refill_offset;
    logic [31:0] low_part;
    logic [27:0] bus_line;
    logic [15:0] bus_be;
    logic [127:0] bus_wdata;
    logic d_hit, d_lookup_done, d_prefetch_hit, i_lookup_done;
    logic [127:0] d_line_data;
    wire [19:0] mask = {16'b0,d_be} << d_addr[3:0];
    wire split = |mask[19:16];
    wire [27:0] d_line = d_addr[31:4] + 28'(second);
    wire [4:0] offset = {1'b0,d_addr[3:0]};
    wire [31:0] low_read = 32'(d_line_data >> {offset[3:0],3'b000});
    wire [31:0] high_read = d_line_data[31:0] << ((5'd16-offset)*8);
    wire [159:0] shifted_write = {128'b0,d_wdata} << {offset[3:0],3'b000};

    assign idle = state == IDLE && !second;
    assign av_address = bus_line;
    assign av_read = state == SEND_READ && !reset;
    assign av_write = state == SEND_WRITE && !reset;
    assign av_be = av_write ? bus_be : 16'hffff;
    assign av_wdata = bus_wdata;
    assign store_pulse = av_write && !av_wait;
    assign store_line = bus_line;
    wire read_response = av_rvalid && (state == WAIT_DATA || (av_read && !av_wait));
    wire fill = read_response && !discard && !(snoop && snoop_line == bus_line);
    // A single-line operand can use the accepted beat on the same edge
    // that fills L1. Split operands still assemble through the cache.
    wire return_refill = fill && read_data_port && refill_single;
    wire read_hit = state == IDLE && d_valid && !d_write && d_hit;
    wire early_hit = idle && d_early_read && !d_valid && d_prefetch_hit;
    // The placed scalar design's worst path traversed instruction alignment,
    // the effective address, cached data shift and x87 operand conversion
    // inside one edge. A registered response ends the data path here.
    assign d_ready = !reset && (state == READ_DONE || (store_pulse && (!split || second)));

    pcp5_line_cache #(.INDEX_BITS(I_INDEX_BITS)) icache (
        .clk,.reset,.prefetch(if_line),.lookup(if_line),.lookup_done(i_lookup_done),.hit(if_ready),.prefetch_hit(),.data(if_data),
        .fill(fill && !read_data_port),.fill_line(bus_line),.fill_data(av_rdata),
        .invalidate(snoop),.invalid_line(snoop_line),.cpu_store(store_pulse),.store_line,.store_be(16'd0),.store_data(128'd0)
    );
    pcp5_line_cache #(.INDEX_BITS(D_INDEX_BITS),.UPDATE_STORES(1)) dcache (
        .clk,.reset,.prefetch(d_prefetch_line + 28'(second)),.lookup(d_line),.lookup_done(d_lookup_done),
        .hit(d_hit),.prefetch_hit(d_prefetch_hit),.data(d_line_data),
        .fill(fill && read_data_port),.fill_line(bus_line),.fill_data(av_rdata),
        .invalidate(snoop),.invalid_line(snoop_line),.cpu_store(store_pulse),.store_line,.store_be(bus_be),.store_data(bus_wdata)
    );

    wire need_d_fill = d_valid && !d_write && d_lookup_done && !d_hit;
    wire need_i_fill = if_valid && i_lookup_done && !if_ready;
    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            second <= 0;
            discard <= 0;
        end else begin
            if (snoop && snoop_line == bus_line && state != IDLE) discard <= 1;
            if (read_hit || store_pulse) begin
                second <= split && !second;
                if (read_hit) begin
                    if (!split || second) d_rdata <= second ? low_part | high_read : low_read;
                    else low_part <= low_read;
                end
            end
            // Return through the existing registered READ_DONE state. If
            // prefetch missed, no transaction starts until ordinary d_valid.
            if (early_hit) d_rdata <= d_line_data[{d_early_word,5'd0} +: 32];
            if (return_refill) d_rdata <= 32'(av_rdata >> {refill_offset,3'b000});
            case (state)
                IDLE: begin
                    discard <= 0;
                    if (d_valid && d_write) begin
                        state <= SEND_WRITE;
                        bus_line <= d_line;
                        bus_be <= second ? {12'b0,mask[19:16]} : mask[15:0];
                        bus_wdata <= second ? {96'b0,shifted_write[159:128]} : shifted_write[127:0];
                    end else if (early_hit || (read_hit && (!split || second))) begin
                        state <= READ_DONE;
                    end else if (need_d_fill || need_i_fill) begin
                        state <= SEND_READ;
                        read_data_port <= need_d_fill;
                        refill_single <= !split;
                        refill_offset <= d_addr[3:0];
                        bus_line <= need_d_fill ? d_line : if_line;
                    end
                end
                SEND_READ, WAIT_DATA: begin
                    if (read_response) state <= return_refill ? READ_DONE : IDLE;
                    else if (av_read && !av_wait) state <= WAIT_DATA;
                end
                READ_DONE: state <= IDLE;
                SEND_WRITE: if (!av_wait) state <= IDLE;
                default: state <= IDLE;
            endcase
        end
    end
endmodule
