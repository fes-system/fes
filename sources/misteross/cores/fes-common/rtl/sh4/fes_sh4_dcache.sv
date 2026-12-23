// 16 KiB direct-mapped operand cache with serialized refills and write-backs.
module fes_sh4_dcache #(parameter bit STREAM_WRAM_REFILL = 0) (
    input  logic        clk,
    input  logic        reset,
    input  logic        invalidate_all,
    input  logic        prepare,
    input  logic        allow_early_load,
    output logic        early_load,
    output logic [31:0] prepared_word,
    input  logic        request,
    output logic        ready,
    input  logic [31:2] address,
    input  logic [13:2] index,
    input  logic        array_access,
    input  logic        array_data,
    input  logic        array_assoc,
    input  logic        address_cacheable,
    input  logic        address_copyback,
    input  logic        purge_before_read,
    input  logic [1:0]  maintenance,
    input  logic        allocate_without_read,
    input  logic [3:0]  wstrb,
    input  logic [31:0] wdata,
    output logic        complete,
    output logic [31:0] rdata,
    output logic        bus_request,
    output logic        bus_writeback, bus_read_line,
    input  logic        bus_ready,
    output logic [31:0] bus_address,
    output logic [3:0]  bus_wstrb,
    output logic [31:0] bus_wdata,
    input  logic        bus_response, bus_r_last,
    input  logic [31:0] bus_rdata
);
    typedef enum logic [3:0] {IDLE, CHECK, WB_READ, WB_SEND, REQUEST, REPLY, UPDATE, ALLOCATE, ARRAY_WRITE, DONE} state_t;

    state_t state;
    (* ramstyle = "M20K" *) logic [31:0] words [0:4095];
    (* ramstyle = "M20K" *) logic [21:0] tags [0:511];
    // Only the coarse mask is reset. A first update of an unseen group
    // starts from a zero word, so stale RAM cannot revive other lines.
    (* ramstyle = "MLAB, no_rw_check" *) logic [15:0] metadata_groups [0:31];
    logic [31:0] metadata_group_live;
    logic metadata_group_live_q, metadata_saved_written;
    logic [15:0] metadata_group_q, metadata_group_next;
    logic metadata_write;
    assign metadata_write = !reset && !invalidate_all && (write_valid || write_dirty);
    assign metadata_group_next = (metadata_group_live_q ? metadata_group_q : '0) |
                                 (16'b1 << saved_index[8:5]);
    assign metadata_present_q = metadata_group_live_q && metadata_group_q[saved_index[8:5]];
    (* ramstyle = "M20K, no_rw_check" *) logic valid_lines [0:511];
    (* ramstyle = "M20K, no_rw_check" *) logic dirty_lines [0:511];
    logic metadata_present_q, line_valid_raw, line_dirty_raw;
    logic write_valid, write_dirty, valid_value, dirty_value;
    logic [31:2] saved_addr;
    logic [13:2] saved_index;
    logic saved_array, saved_data_array, saved_assoc, array_tag_write;
    logic [3:0] saved_wstrb;
    logic [31:0] saved_wdata, word_q;
    logic [21:0] tag_q;
    logic [2:0] line_word;
    logic [7:0] allocation_payload_word;
    logic lookup, prepared, line_valid_q, line_dirty_q, use_cache, copyback, purge, hit, alias_hit, store_hit;
    logic write_access, fills_line, discard_line, write_back;
    logic [1:0] line_maintenance;
    logic allocate, maintenance_hit, allocate_word, last_allocate;
    logic refill, last_refill, store_complete, line_streaming;
    logic [11:0] ram_read_addr, ram_write_addr;
    logic [31:0] ram_write_data;
    logic [3:0] ram_write_mask;

    assign line_valid_q = metadata_present_q && line_valid_raw;
    assign line_dirty_q = metadata_present_q && line_dirty_raw;
    assign ready = state == IDLE;
    assign complete = state == DONE;
    // prepare reads only the index. The following request uses that
    // same index, with the physical tag and permissions checked then.
    // An unused lookup expires after one clock.
    assign lookup = ready && (prepare || (request && !prepared));
    // Only the request following a live preparation may consume the RAM
    // output. Check physical tag and permissions here, after translation.
    wire prepared_hit = prepared && address_cacheable && !array_access &&
                        maintenance == 0 && line_valid_q && tag_q == address[31:10];
    assign early_load = request && ready && allow_early_load && prepared_hit && wstrb == 0;
    assign prepared_word = word_q;
    assign hit = line_valid_q && tag_q == saved_addr[31:10];
    // Direct P1/P2 aliases and translated physical addresses can name the same
    // external memory. P4 device addresses retain their full tags.
    assign alias_hit = hit || (line_valid_q && tag_q[21:19] != 3'b111 &&
                               saved_addr[31:29] != 3'b111 && tag_q[18:0] == saved_addr[28:10]);
    assign write_access = saved_wstrb != 0;
    assign fills_line = use_cache && (!write_access || copyback);
    assign discard_line = !hit && fills_line ||
                          (!use_cache && (write_access || (alias_hit && purge))) ||
                          (use_cache && !hit && alias_hit);
    assign write_back = line_valid_q && line_dirty_q &&
                        ((!use_cache && alias_hit) || discard_line);

    assign maintenance_hit = use_cache && alias_hit;
    assign allocate_word = state == ALLOCATE;
    assign last_allocate = allocate_word && line_word == 3'd7;

    // The target already has a whole 32-byte physical WRAM beat. Opt in
    // only for a cacheable external work-RAM refill at its aligned start.
    wire refill_request = STREAM_WRAM_REFILL && state == REQUEST && fills_line &&
                          saved_addr[28:26] == 3'b011 && line_word == 0;
`ifdef FES_DC_WRAM_WRITE_GATHER
    // Qualify the original victim tag. Maintenance, aliases, array writes and
    // TAS still publish individual ordered stores.
    logic capacity_victim;
    always_ff @(posedge clk)
        if (state == CHECK)
            capacity_victim <= !saved_array && line_maintenance == 0 && !purge &&
                               fills_line && !alias_hit && tag_q[21:19] != 3'b111 &&
                               tag_q[18:16] == 3'b011;
    assign bus_read_line = refill_request || (STREAM_WRAM_REFILL && bus_writeback && capacity_victim);
`else
    assign bus_read_line = refill_request;
`endif
    // WB_READ fixes the victim beat and its destination before WB_SEND.
    // Hold that decision through stalls. The final grant still owns the
    // counter, tag updates and transition into MOVCA allocation.
    logic wb_allocate, wb_invalidate;
    always_ff @(posedge clk)
        if (state == WB_READ) begin
            wb_allocate <= line_word == 3'd7 && !saved_array &&
                           line_maintenance == 0 && allocate;
            wb_invalidate <= line_word == 3'd7 &&
                             (line_maintenance == 0 || line_maintenance[0]);
        end

    assign bus_writeback = state == WB_SEND;
    assign bus_request = state == REQUEST || bus_writeback;
    assign bus_address = bus_writeback ? {tag_q, saved_addr[9:5], line_word, 2'b00} :
                         fills_line ? {saved_addr[31:5], line_word, 2'b00} : {saved_addr, 2'b00};
    assign bus_wstrb = bus_writeback ? 4'b1111 : fills_line ? 4'b0 : saved_wstrb;
    assign bus_wdata = bus_writeback ? word_q : saved_wdata;

    assign refill = state == REPLY && bus_response && fills_line;
    assign last_refill = refill && line_word == 3'd7;
    assign store_complete = state == REQUEST && bus_ready && write_access && !fills_line;
    // Mirror an accepted write-through hit during DONE. No lookup can
    // use the data port until IDLE, and saved_index, saved_wstrb and
    // saved_wdata stay fixed through completion. Keep bus_ready off M20K WE.
    logic mirror_store;
    always_ff @(posedge clk)
        mirror_store <= store_complete && store_hit;

    assign array_tag_write = state == ARRAY_WRITE && !saved_data_array && !saved_assoc;
    assign ram_read_addr = state == WB_READ ? {saved_index[13:5], line_word} : index;
    assign ram_write_addr = refill || allocate_word ? {saved_index[13:5], line_word} : saved_index;
    // Initialize undefined words on MOVCA allocation so a dirty line never
    // writes words left over from an unrelated physical address.
    assign ram_write_data = refill ? bus_rdata :
                            allocate_word && !allocation_payload_word[0] ? 32'b0 : saved_wdata;
    assign ram_write_mask = refill || allocate_word ? 4'b1111 :
                            (state == UPDATE || (state == DONE && mirror_store) ||
                             (state == ARRAY_WRITE && saved_data_array)) ? saved_wstrb : 4'b0000;

    // Both allocation entries start at word zero. Keep the requested word
    // as a local shift token instead of comparing the counter at the RAM.
    always_ff @(posedge clk) begin
        if (state == CHECK || state == WB_SEND)
            allocation_payload_word <= 8'b1 << saved_addr[4:2];
        else if (allocate_word)
            allocation_payload_word <= {1'b0, allocation_payload_word[7:1]};
    end

    // This value is consumed only by a write-through store in REQUEST.
    // A cached hit on that path never needs a victim writeback. Other
    // CHECK paths can capture a candidate without enabling a RAM write.
    always_ff @(posedge clk)
        if (state == CHECK)
            store_hit <= use_cache && hit;

    always_ff @(posedge clk) begin
        prepared <= !reset && !invalidate_all && ready && prepare;
        if (lookup || state == WB_READ)
            word_q <= words[ram_read_addr];
        if (lookup) begin
            saved_index <= index;
            tag_q <= tags[index[13:5]];
            metadata_group_q <= metadata_groups[index[13:9]];
            metadata_group_live_q <= metadata_group_live[index[13:9]];
            line_valid_raw <= valid_lines[index[13:5]];
            line_dirty_raw <= dirty_lines[index[13:5]];
        end

        for (int lane = 0; lane < 4; lane++) begin
            if (ram_write_mask[lane])
                words[ram_write_addr][8*lane +: 8] <= ram_write_data[8*lane +: 8];
        end
        if (last_refill || last_allocate || array_tag_write)
            tags[saved_index[13:5]] <= array_tag_write ? {3'b0, saved_wdata[28:10]} : saved_addr[31:10];
    end

    // A first update after reset initializes the other bit to zero. This
    // preserves indexed reads of dirty even when valid is clear.
    always_ff @(posedge clk) begin
        if (!reset && !invalidate_all) begin
            if (write_valid || (write_dirty && !(metadata_present_q || metadata_saved_written)))
                valid_lines[saved_index[13:5]] <= write_valid && valid_value;
            if (write_dirty || (write_valid && !(metadata_present_q || metadata_saved_written)))
                dirty_lines[saved_index[13:5]] <= write_dirty && dirty_value;
        end
        if (metadata_write)
            metadata_groups[saved_index[13:9]] <= metadata_group_next;
        if (reset || invalidate_all)
            metadata_group_live <= '0;
        else if (metadata_write)
            metadata_group_live[saved_index[13:9]] <= 1'b1;

        // Only one line is active until DONE. The original bitmap read
        // changes after the first write, but the lookup snapshot does not.
        if (lookup)
            metadata_saved_written <= 1'b0;
        else if (metadata_write)
            metadata_saved_written <= 1'b1;
    end

    always_ff @(posedge clk) begin
        write_valid <= 1'b0;
        write_dirty <= 1'b0;
        if (reset || invalidate_all) begin
            state <= IDLE;
        end else begin
            case (state)
                IDLE: if (request) begin
                    saved_addr <= address;
                    saved_array <= array_access;
                    saved_data_array <= array_data;
                    saved_assoc <= array_assoc;
                    saved_wstrb <= wstrb;
                    saved_wdata <= wdata;
                    use_cache <= address_cacheable;
                    copyback <= address_copyback;
                    purge <= purge_before_read;
                    line_maintenance <= maintenance;
                    allocate <= allocate_without_read && address_cacheable && address_copyback;
                    line_word <= 3'd0;
                    // Capture the candidate independently of the tag compare.
                    // All other reads replace it before signalling DONE.
                    rdata <= word_q;
                    if (prepared_hit && wstrb == 0)
                        state <= early_load ? IDLE : DONE;
                    else if (prepared_hit && address_copyback)
                        state <= UPDATE;
                    else
                        state <= CHECK;
                end
                CHECK: begin
                    if (saved_array) begin
                        if (!write_access) begin
                            rdata <= saved_data_array ? word_q : {3'b0, tag_q[18:0], 8'b0,
                                                                 line_dirty_q, line_valid_q};
                            state <= DONE;
                        end else if (saved_data_array)
                            state <= ARRAY_WRITE;
                        else if (saved_assoc && (!line_valid_q || tag_q[18:0] != saved_wdata[28:10]))
                            state <= DONE;
                        else if (line_valid_q && line_dirty_q && (!saved_assoc || saved_wdata[1:0] != 2'b11))
                            state <= WB_READ;
                        else
                            state <= ARRAY_WRITE;
                    end else if (line_maintenance != 0) begin
                        if (maintenance_hit && line_maintenance[1] && line_dirty_q)
                            state <= WB_READ;
                        else begin
                            if (maintenance_hit && line_maintenance[0]) begin
                                {write_valid, valid_value} <= {1'b1, 1'b0};
                                {write_dirty, dirty_value} <= {1'b1, 1'b0};
                            end
                            state <= DONE;
                        end
                    end else if (use_cache && hit && !write_access) begin
                        rdata <= word_q;
                        state <= DONE;
                    end else if (use_cache && hit && copyback) begin
                        state <= UPDATE;
                    end else if (write_back)
                        state <= WB_READ;
                    else begin
                        if (discard_line) begin
                            {write_valid, valid_value} <= {1'b1, 1'b0};
                            {write_dirty, dirty_value} <= {1'b1, 1'b0};
                        end
                        state <= allocate ? ALLOCATE : REQUEST;
                    end
                end
                WB_READ: state <= WB_SEND;
                WB_SEND: if (bus_ready) begin
                    line_word <= line_word + 3'd1;
                    if (line_word == 3'd7)
                        {write_dirty, dirty_value} <= {1'b1, 1'b0};
                    if (wb_invalidate)
                        {write_valid, valid_value} <= {1'b1, 1'b0};
                    if (wb_allocate)
                        state <= ALLOCATE;
                    else if (line_word != 3'd7)
                        state <= WB_READ;
                    else if (saved_array)
                        state <= ARRAY_WRITE;
                    else if (line_maintenance != 0)
                        state <= DONE;
                    else
                        state <= REQUEST;
                end
                REQUEST: if (bus_ready) begin
                    line_streaming <= bus_read_line;
                    state <= bus_wstrb == 0 ? REPLY : DONE;
                end
                REPLY: if (bus_response) begin
                    if (!fills_line || line_word == saved_addr[4:2])
                        rdata <= bus_rdata;
                    if (!fills_line || last_refill) begin
                        if (last_refill)
                            {write_valid, valid_value} <= {1'b1, 1'b1};
                        state <= write_access ? UPDATE : DONE;
                    end else begin
                        line_word <= line_word + 3'd1;
                        // An early terminal reply declines streaming, e.g.
                        // after a failed first AXI word. Retry the remaining
                        // words through the original scalar request path.
                        if (!line_streaming || bus_r_last) state <= REQUEST;
                    end
                end
                UPDATE: begin
                    {write_dirty, dirty_value} <= {1'b1, 1'b1};
                    state <= DONE;
                end
                ALLOCATE: begin
                    line_word <= line_word + 3'd1;
                    if (last_allocate) begin
                        {write_valid, valid_value} <= {1'b1, 1'b1};
                        {write_dirty, dirty_value} <= {1'b1, 1'b1};
                        state <= DONE;
                    end
                end
                ARRAY_WRITE: begin
                    if (!saved_data_array) begin
                        {write_valid, valid_value} <= {1'b1, saved_wdata[0]};
                        {write_dirty, dirty_value} <= {1'b1, saved_wdata[1]};
                    end
                    state <= DONE;
                end
                DONE: state <= IDLE;
                default: state <= IDLE;
            endcase
        end
    end
endmodule
