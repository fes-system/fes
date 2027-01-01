// Authoritative on-chip WRAM sectors for the single, ordered Dreamcast
// memory port. Local words remain live through reset and calibration loss.
// A successful spill is the only event that may discard a displaced line.
module fes_dreamcast_wram_local #(
    parameter int BANKS = 2,
    parameter int LANES = 2
) (
    input logic clk, reset, memory_ready, allocate,
    // A proactive write has no guest bus token. Its failing BRESP goes
    // directly to the board memory fault latch, never to an unrelated store.
    output logic [1:0] clean_error,
    output logic cleaning,
    input logic [24:0] s_awaddr,
    input logic [7:0] s_awlen,
    input logic s_awvalid,
    output logic s_awready,
    input logic [255:0] s_wdata,
    input logic [255:0] wram_prefix,
    input logic [127:0] wram_pixels,
    input logic [1:0] wram_source,
    input logic [31:0] s_wstrb,
    input logic s_wvalid, s_wlast,
    output logic s_wready,
    output logic [1:0] s_bresp,
    output logic s_bvalid,
    input logic s_bready,
    input logic [24:0] s_araddr,
    input logic s_arvalid,
    output logic s_arready,
    input logic s_rready,
    output logic [255:0] wram_line,
    output logic [8:0] wram_overlay,
    output logic wram_row_ready,
    output logic [24:0] p_awaddr,
    output logic [7:0] p_awlen,
    output logic p_awvalid,
    input logic p_awready,
    output logic [255:0] p_wdata,
    output logic [31:0] p_wstrb,
    output logic p_wvalid, p_wlast,
    input logic p_wready,
    input logic [1:0] p_bresp,
    input logic p_bvalid,
    output logic p_bready,
    output logic p_arvalid,
    input logic p_arready,
    input logic p_rvalid, p_rlast,
    input logic [255:0] p_rdata
);
    localparam int S = 1 << BANKS;
    localparam int OFFSET = LANES + 5;
    localparam int WIDTH = BANKS + LANES;
    typedef logic [LANES-1:0] lane_t;
    typedef logic [BANKS-1:0] bank_t;
    typedef logic [23:OFFSET] page_t;
    typedef logic [WIDTH-1:0] slot_t;
    typedef enum logic [1:0] {IDLE, SEND, REPLY, RESP} state_t;
    state_t state;
    // Control bits start invalid at FPGA load. The initialized bits
    // are intentionally not cleared by the guest or bus reset.
    logic [S-1:0] live;
    initial live = '0;
    // A sector can only enter its hashed bucket. Recover the low
    // page bits by inverting that hash at the registered tag.
    logic [23:OFFSET+BANKS] upper [0:S-1];
    wire [23:OFFSET] tag [0:S-1];
    for (genvar n = 0; n < S; ++n) begin : fixed_tag
        assign tag[n] = {upper[n],bank_t'(n) ^ upper[n][OFFSET+6+:BANKS]};
    end
    lane_t lo [0:S-1];
    lane_t hi [0:S-1];
    // A verified full-line write can be reinstalled in the reader on
    // the clock after B. Retain the accepted data in the ordinary local
    // slot, or in one extra word for a non-allocating transfer. Only the
    // original slots have tags and only a live tag can override DDR.
    localparam logic [WIDTH:0] TRANSIT = {1'b1,{WIDTH{1'b0}}};
    // Each 32-bit lane has an independent enable. Give each memory
    // a single whole-word write port and a shared asynchronous read.
    function automatic bank_t bucket(input page_t unused_p);
        return unused_p[OFFSET+:BANKS] ^ unused_p[OFFSET+6+:BANKS];
    endfunction
    page_t page;
    bank_t bank, sweep, owner;
    logic interrupted;
    lane_t item, bottom, top;
    assign page = s_awaddr[23:OFFSET];
    assign item = s_awaddr[OFFSET-1:5];
    assign bank = cleaning && state == SEND ? owner : bucket(page);
    assign bottom = lo[bank];
    assign top = hi[bank];
    wire active = live[bank];
    wire equal = active && tag[bank] == page;
    wire match = equal && item >= bottom && item <= top;
    // A group holds one contiguous run, so spill strobes are never zero
    // and no untouched byte in the lower tier needs reconstruction.
    wire grow_down = |bottom && item == bottom - 1'b1;
    wire grow_up = !(&top) && item == top + 1'b1;
    // A masked run is a single 32-byte sector. A complete run may grow
    // without introducing a hole in the eight word-valid bits.
    logic [7:0] dirty [0:S-1];
    logic [5:0] delay_count [0:S-1];
    wire [7:0] byte_group, high_group;
    for (genvar n=0;n<8;n++) begin : groups
        assign byte_group[n] = |s_wstrb[4*n+:4];
        assign high_group[n] = &s_wstrb[4*n+:4];
    end
    wire complete_words = byte_group == high_group && (|byte_group);
    wire extend = equal && (&dirty[bank]) && (&s_wstrb) && (grow_down || grow_up);
    wire selected = s_awvalid && s_awaddr[24];
    wire retain = (&s_wstrb) || (complete_words && (match || byte_group == 8'h01));
    wire local_store = allocate && retain && clean_error == 0;
    wire compatible = !active || match || extend;
    wire direct = !local_store && !match;

    // Reads are never fabricated. Every physical R response, including
    // a failing one, retains its own response code and last marker.
    // A covered line substitutes its authoritative bytes on that beat.
    logic [1:0] reads, older;
    logic read_ram;
    // No writer may add or remove a tag in an outstanding WRAM
    // window. Hold the four ownership bits at AR instead of repeating
    // a full page lookup on each physical beat and each waiting store.
    logic [S-1:0] covered;
    wire read_covered = |covered;
    // The entire lower read burst fits one aligned 256-byte window.
    // If no live sector can own it, its replies do not use the payload
    // port even while an unrelated sector is being discharged.
    logic [S-1:0] covers;
    for (genvar i = 0; i < S; ++i) begin : coverage
        assign covers[i] = live[i] && tag[i][23:8] == s_araddr[23:8];
    end
    wire request_covered = |covers;
    logic [23:5] line;
    wire ar = s_arvalid && s_arready;
    wire r = p_rvalid && s_rready;
    wire pop = r && p_rlast;
    wire ar_ram = ar && s_araddr[24];
    wire held_ram = s_arvalid && s_araddr[24];
    wire current = read_ram && older == 0;
    always_ff @(posedge clk) begin
        if (reset) begin
            reads <= 0;
            older <= 0;
            read_ram <= 0;
            covered <= '0;
            line <= 0;
        end else begin
            reads <= reads + 2'(ar) - 2'(pop);
            if (ar_ram) begin
                older <= reads - 2'(pop);
                covered <= covers;
                line <= s_araddr[23:5];
                read_ram <= 1;
            end else if (read_ram && r) begin
                if (older != 0) begin
                    if (p_rlast)
                        older <= older - 1'b1;
                end else if (p_rlast)
                    read_ram <= 0;
                else
                    line[7:5] <= line[7:5] + 1'b1;
            end
        end
    end
    wire [BANKS-1:0] probe = bucket(line[23:OFFSET]);
    wire [LANES-1:0] offset_in_line = line[OFFSET-1:5];
    // The full address above bit 7 is compared at AR. The bucket
    // determines the low BANKS page bits. A group smaller than one
    // eight-beat window needs to compare any remaining page bits too.
    wire page_match;
    if (OFFSET+BANKS < 8) begin : small_group
        assign page_match = tag[probe][7:OFFSET+BANKS] == line[7:OFFSET+BANKS];
    end else begin : full_group
        assign page_match = 1'b1;
    end
    wire resident = current && covered[probe] && page_match &&
                    offset_in_line >= lo[probe] && offset_in_line <= hi[probe];

    // The guest presents exactly one complete address + data pair for
    // each WRAM write and holds those channels until both are taken.
    // VRAM may have older writes, independently stalled at their pins.
    logic [5:0] outstanding;
    logic [1:0] reply_code;
    logic clear_aw, clear_w;
    logic replacing, merging;
    lane_t send_index;
    wire sending = state == SEND;
    // Only *retained* local data can be evicted without a foreground
    // request. Start strictly idle, including the final sector. Rotating
    // the candidate keeps arbitration independent of the next address.
    wire clean_start = !reset && state == IDLE && memory_ready && allocate &&
                       !s_awvalid && !s_wvalid && outstanding == 0 &&
                       !held_ram && !read_ram && clean_error == 0 &&
                       live[sweep] && (delay_count[sweep] == 0);
    // Single AXI ID. An internal write starts free of older responses.
    // Once AW and every W are irrevocable, PVR may append writes. The
    // first B remains ours even when a younger PVR AW has been accepted.
    // The last W beat releases the local read port. A line in a
    // different bank can complete while the writeback waits for B.
    // Keep ownership of the old line until its own B is checked.
    logic local_reply;
    wire normal = !selected && !local_reply && (state == IDLE || (cleaning && state == REPLY));
    wire own_reply = state == REPLY && (cleaning || outstanding == 0);
    wire end_spill = own_reply && p_bvalid && !local_reply;
    wire stale_target = covers[cleaning ? owner : bank] ||
                        (!cleaning && s_araddr[23:8] == s_awaddr[23:8]);
    wire stale_read = covered[bank] || line[23:8] == s_awaddr[23:8];
    wire candidate_run = local_store ? !compatible : match;
    wire wait_ar = held_ram && (stale_target || (candidate_run && request_covered));
    wire wait_data = read_ram && (stale_read || (candidate_run && read_covered));
    wire new_write = !reset && state == IDLE && selected &&
                     s_wvalid && !wait_ar && !wait_data && memory_ready;
    wire parallel_write = !reset && cleaning && state == REPLY &&
                          !p_bvalid && !local_reply && !interrupted &&
                          selected && s_wvalid && memory_ready &&
                          !(held_ram && (covers[bank] || s_araddr[23:8] == page[23:8])) &&
                          !(read_ram && stale_read);
    wire take_local = (new_write || parallel_write) && local_store && compatible && outstanding == 0;
    wire start = new_write && (!local_store || !compatible);
    wire accept = take_local || (end_spill && !cleaning);
    wire forward_aw = normal && s_awvalid && p_awready;
    wire forward_b = !own_reply && p_bvalid && p_bready;
    wire update = take_local || (end_spill && replacing && p_bresp == 0);
    // A fault, interrupted calibration or controller reset keeps the
    // authoritative bytes intact. An accepted PVR never owns this response.
    wire clean_ok = cleaning && !interrupted && memory_ready;
    wire drop = end_spill && (merging || clean_ok) && p_bresp == 0;
    wire physical = sending || state == REPLY;
    // A held AR always keeps its place. An older response cannot
    // access either the incoming or the displaced sector. A future
    // one is admitted only after the last conflicting AW, W and B.
    wire run = replacing || merging || cleaning;
    wire blocked = s_araddr[24] && ((physical && stale_target) ||
                                    (sending && run && request_covered));
    assign p_arvalid = s_arvalid && !blocked;
    assign s_arready = p_arready && !blocked;
    // A valid RAM beat owns the read port, including while held.
    // In a free slot after an accepted B the reader can reuse the
    // same input to reinstall that write. No second RAM read port.
    logic after_reply;
    logic [WIDTH:0] accepted_index;
    wire [WIDTH:0] write_index = update ? {1'b0,bank,item} : TRANSIT;
    wire returning = after_reply && !(current && p_rvalid) && !selected;
    wire [WIDTH:0] read_index = sending && run ? {1'b0,bank,send_index} :
                               returning ? accepted_index : {1'b0,probe,offset_in_line};
    wire [255:0] local_data;
    // The ahead memory chooses one write port per word. Keep the
    // resident indication separate from the word enables so the
    // ownership and refill schedules do not depend on a reduction.
    assign wram_overlay = {dirty[probe],resident};
    assign wram_line = local_data;
    always_ff @(posedge clk) begin
        after_reply <= !reset && s_bready && (local_reply || (state == RESP && reply_code == 0));
        if (accept) accepted_index <= write_index;
    end

    // Uncovered scalar traffic retains the original byte strobes. A
    // covered scalar consumes a complete run with the selected bytes
    // merged into the corresponding outgoing line. All affected local
    // ownership stays in place if any part of the transfer fails.
    wire merge = merging && send_index == item;
    // Select four sources once rather than placing a per-byte spill
    // mux after the adapter's full width write mux. Each byte draws
    // from its own prefix lane, its physical pixel,
    // the replicated scalar lane or the older authoritative word.
    for (genvar n = 0; n < 32; ++n) begin : retained
        wire local_byte = sending && run && !(merge && s_wstrb[n]);
        wire [1:0] lane = {local_byte || wram_source[1],
                           local_byte || (!wram_source[1] && wram_source[0])};
        assign p_wdata[8*n+:8] =
            lane[1] ? (lane[0] ? local_data[8*n+:8] : wram_prefix[8*n+:8]) :
                      (lane[0] ? wram_pixels[32*(n/8)+8*(n%4)+:8] : wram_prefix[224+8*(n%4)+:8]);
    end
    wire last = !run || send_index == top;
    wire issuing_aw = sending && !clear_aw;
    wire issuing_w = sending && !clear_w;
    assign p_awaddr = sending && run ? {1'b1,tag[bank],bottom,5'b0} : s_awaddr;
    assign p_awlen = sending && run ? 8'(top - bottom) : s_awlen;
    assign p_awvalid = issuing_aw || (normal && s_awvalid);
    for (genvar w=0;w<8;w++) begin : mask_lanes
        assign p_wstrb[4*w+:4] = sending && run ?
            {4{dirty[bank][w]}} | (merge ? s_wstrb[4*w+:4] : 4'd0) : s_wstrb[4*w+:4];
    end
    assign p_wlast = sending ? last : s_wlast;
    assign p_wvalid = issuing_w || (normal && s_wvalid);
    assign s_awready = accept || (normal && p_awready);
    // A PVR row never uses a WRAM address. Export its forwarding
    // grant before merging in a local spill or a collected store.
    assign wram_row_ready = normal && p_wready;
    assign s_wready = accept || wram_row_ready;
    assign s_bresp = local_reply ? 2'b00 : state == RESP ? reply_code : p_bresp;
    assign s_bvalid = local_reply || state == RESP || (p_bvalid && !own_reply);
    assign p_bready = !local_reply && state != RESP && (own_reply || s_bready);

    wire [7:0] cover_after = (take_local && match ? dirty[bank] : 8'd0) | byte_group;
    // Keep these arrays at module scope. With this read mux Quartus
    // implements the identical generate-scoped memories as 4,352 FFs.
    (* ramstyle = "MLAB, no_rw_check" *) logic [31:0] words0 [0:(1<<WIDTH)];
    assign local_data[32*0+:32] = words0[read_index];
    always @(posedge clk)
        if (!reset && accept && (!update || byte_group[0]))
            words0[write_index] <= p_wdata[32*0+:32];

    (* ramstyle = "MLAB, no_rw_check" *) logic [31:0] words1 [0:(1<<WIDTH)];
    assign local_data[32*1+:32] = words1[read_index];
    always @(posedge clk)
        if (!reset && accept && (!update || byte_group[1]))
            words1[write_index] <= p_wdata[32*1+:32];

    (* ramstyle = "MLAB, no_rw_check" *) logic [31:0] words2 [0:(1<<WIDTH)];
    assign local_data[32*2+:32] = words2[read_index];
    always @(posedge clk)
        if (!reset && accept && (!update || byte_group[2]))
            words2[write_index] <= p_wdata[32*2+:32];

    (* ramstyle = "MLAB, no_rw_check" *) logic [31:0] words3 [0:(1<<WIDTH)];
    assign local_data[32*3+:32] = words3[read_index];
    always @(posedge clk)
        if (!reset && accept && (!update || byte_group[3]))
            words3[write_index] <= p_wdata[32*3+:32];

    (* ramstyle = "MLAB, no_rw_check" *) logic [31:0] words4 [0:(1<<WIDTH)];
    assign local_data[32*4+:32] = words4[read_index];
    always @(posedge clk)
        if (!reset && accept && (!update || byte_group[4]))
            words4[write_index] <= p_wdata[32*4+:32];

    (* ramstyle = "MLAB, no_rw_check" *) logic [31:0] words5 [0:(1<<WIDTH)];
    assign local_data[32*5+:32] = words5[read_index];
    always @(posedge clk)
        if (!reset && accept && (!update || byte_group[5]))
            words5[write_index] <= p_wdata[32*5+:32];

    (* ramstyle = "MLAB, no_rw_check" *) logic [31:0] words6 [0:(1<<WIDTH)];
    assign local_data[32*6+:32] = words6[read_index];
    always @(posedge clk)
        if (!reset && accept && (!update || byte_group[6]))
            words6[write_index] <= p_wdata[32*6+:32];

    (* ramstyle = "MLAB, no_rw_check" *) logic [31:0] words7 [0:(1<<WIDTH)];
    assign local_data[32*7+:32] = words7[read_index];
    always @(posedge clk)
        if (!reset && accept && (!update || byte_group[7]))
            words7[write_index] <= p_wdata[32*7+:32];
    always @(posedge clk) begin
        // Updates occur only at local acceptance or the spill reply.
        // Both events leave the write bus on the incoming payload.
        if (!reset && live[sweep] && delay_count[sweep] != 0)
            delay_count[sweep] <= delay_count[sweep] - 1'b1;
        if (!reset && update) begin
            dirty[bank] <= cover_after;
            delay_count[bank] <= &cover_after ? '0 : '1;
            upper[bank] <= page[23:OFFSET+BANKS];
            live[bank] <= 1'b1;
            lo[bank] <= take_local && active && item >= bottom ? bottom : item;
            hi[bank] <= take_local && active && item <= top ? top : item;
        end else if (!reset && drop)
            live[cleaning ? owner : bank] <= 1'b0;
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            sweep <= 0;
            local_reply <= 0;
            owner <= 0;
            cleaning <= 0;
            interrupted <= 0;
            clean_error <= 0;
            outstanding <= 0;
            clear_aw <= 0;
            clear_w <= 0;
            replacing <= 0;
            merging <= 0;
            send_index <= 0;
            reply_code <= 0;
        end else begin
            sweep <= sweep + 1'b1;
            if (local_reply && s_bready) local_reply <= 0;
            if (take_local && cleaning) local_reply <= 1;
            // Once the last beat is accepted the read port is free. If a
            // compatible store extends or revises the sector while its old
            // version waits for B, that response cannot evict this version.
            if (cleaning && (!memory_ready || (take_local && bank == owner)))
                interrupted <= 1;
            outstanding <= outstanding + 6'(forward_aw) - 6'(forward_b);
            case (state)
                IDLE: begin
                    if (clean_start) begin
                        state <= SEND;
                        cleaning <= 1;
                        owner <= sweep;
                        interrupted <= 0;
                        replacing <= 0;
                        merging <= 0;
                        send_index <= lo[sweep];
                        clear_aw <= 0;
                        clear_w <= 0;
                    end else if (take_local) begin
                        state <= RESP;
                        reply_code <= 0;
                    end else if (start) begin
                        state <= SEND;
                        replacing <= local_store;
                        merging <= !local_store && match;
                        send_index <= direct ? '0 : bottom;
                        clear_aw <= 0;
                        clear_w <= 0;
                    end
                end
                SEND: begin
                    if (p_awready) clear_aw <= 1;
                    if (p_wready) begin
                        if (last)
                            clear_w <= 1;
                        else
                            send_index <= send_index + 1'b1;
                    end
                    if ((clear_aw || p_awready) && (clear_w || (last && p_wready)))
                        state <= REPLY;
                end
                REPLY: if (end_spill) begin
                    if (cleaning) begin
                        state <= IDLE;
                        cleaning <= 0;
                        if (p_bresp != 0)
                            clean_error <= p_bresp;
                    end else begin
                        state <= RESP;
                        reply_code <= p_bresp;
                    end
                end
                RESP: if (s_bready) state <= IDLE;
            endcase
        end
    end

`ifdef VERILATOR
    // The logical response must stay stable even when the independent
    // local and physical data inputs are presented on different pins.
    wire [255:0] s_rdata;
    for (genvar w=0;w<8;w++) begin : read_lanes
        assign s_rdata[32*w+:32] = resident && dirty[probe][w] ?
            wram_line[32*w+:32] : p_rdata[32*w+:32];
    end
    logic [7:0] check_mask;
    logic [255:0] check_reply;
    always_ff @(posedge clk) if (!reset) begin
        if (accept) begin
            assert (!sending && !returning && p_wdata == s_wdata);
            check_reply <= s_wdata;
            check_mask <= update ? byte_group : 8'hff;
            if (update) assert (complete_words && (cover_after == 8'hff || !extend));
        end
        if (returning) begin
            assert (!sending && !accept);
            for (int j=0;j<8;j++) if (check_mask[j])
                assert (local_data[32*j+:32] == check_reply[32*j+:32]);
        end
        for (int j=0;j<S;j++) if (live[j]) begin
            assert (dirty[j] != 0);
            if (lo[j] != hi[j]) assert (&dirty[j]);
        end
        if (resident && p_rvalid) assert (read_index == {1'b0,probe,offset_in_line});
        assert (!update || accept);
        assert (!accept || write_index <= TRANSIT);
        assert (read_index <= TRANSIT);
    end
    // Keep both the collision edge and the following edge independent
    // of the RAM's read-during-write mode.
    assert property (@(posedge clk) disable iff (reset)
        update |-> !(resident || (sending && run)) || read_index != {1'b0,bank,item});
    assert property (@(posedge clk) disable iff (reset)
        update |=> !(resident || (sending && run)) || read_index != $past({1'b0,bank,item}));
    assert property (@(posedge clk) disable iff (reset)
        cleaning && !end_spill |=> cleaning && $stable(owner));
    assert property (@(posedge clk) disable iff (reset)
        cleaning && end_spill && p_bresp != 0 |=> clean_error == $past(p_bresp) && $stable(live));
    assert property (@(posedge clk) disable iff (reset)
        clean_error != 0 |=> $stable(clean_error));
    assert property (@(posedge clk) disable iff (reset)
        physical && !cleaning |-> selected && s_awlen == 0 && s_wlast && s_wvalid);
    assert property (@(posedge clk) disable iff (reset)
        selected |-> s_awlen == 0 && s_wlast && s_wvalid && s_awaddr[4:0] == 0);
    assert property (@(posedge clk) disable iff (reset)
        selected && !s_awready |=> selected && s_wvalid &&
                $stable({s_awaddr,s_wstrb,s_wdata}));
    assert property (@(posedge clk) disable iff (reset)
        p_wvalid && !p_wready |=> p_wvalid && $stable({p_wstrb,p_wdata,p_wlast}));
    assert property (@(posedge clk) disable iff (reset)
        p_awvalid && !p_awready |=> p_awvalid && $stable({p_awaddr,p_awlen}));
    assert property (@(posedge clk) disable iff (reset)
        p_arvalid && !p_arready |=> p_arvalid && $stable(s_araddr));
    assert property (@(posedge clk) disable iff (reset)
        p_rvalid && !s_rready |=> p_rvalid && $stable({p_rlast,s_rdata}));
    assert property (@(posedge clk) disable iff (reset)
        s_bvalid && !s_bready |=> s_bvalid && $stable(s_bresp));
    always_ff @(posedge clk) if (!reset) begin
        if (read_ram) begin
            for (int i=0; i<S; i++)
                assert (covered[i] == (live[i] && tag[i][23:8] == line[23:8]));
            assert (resident == (current && live[probe] && tag[probe] == line[23:OFFSET] &&
                     offset_in_line >= lo[probe] && offset_in_line <= hi[probe]));
        end
        assert (reads <= 2 && (!pop || reads != 0));
        assert (!(read_ram && ar_ram && !(p_rlast && r && current)));
        assert (!(sending && run && read_ram && read_covered));
        if (resident) begin
            assert (read_covered && !(sending && run));
            if (update) assert (read_index != {1'b0,bank,item});
        end
        if (ar_ram && physical) assert (!stale_target);
        if (interrupted && cleaning) assert (!drop && !take_local);
        if (state == RESP) assert (outstanding == 0);
        if (local_reply) assert (cleaning && outstanding == 0 && state == REPLY);
        if (clean_start) assert (!physical && !take_local && !start);
        if (cleaning) begin
            assert (physical && !replacing && !merging && live[owner]);
            assert (s_bvalid == local_reply && !forward_b);
            assert (accept == update && accept == take_local);
            if (accept && bank == owner) begin
                assert (active && equal && (match || extend) && !interrupted);
                assert (state == REPLY && clear_w && clear_aw);
            end
            if (accept) assert (parallel_write && !p_bvalid &&
                                !local_reply && !drop && !sending && !end_spill);
            if (local_reply) assert (!p_bready && !accept && !s_wready &&
                                    !s_awready && s_bresp == 0 && !end_spill);
            if (sending) assert (outstanding == 0);
            if (drop) assert (end_spill && p_bresp == 0 && !interrupted && memory_ready);
        end
        if (clean_error != 0) assert (!cleaning && !clean_start && !update);
        if (active) assert (bottom <= top && bank == bucket(tag[bank]));
        if (accept) assert (s_awready && s_awvalid && s_wready && s_wvalid && outstanding == 0);
        if (forward_b) assert (outstanding != 0);
        if (update) assert (!sending && p_wdata == s_wdata);
        for (int n=0; n<32; n++) begin
            assert (p_wdata[8*n+:8] == (sending && run && !(merge && s_wstrb[n]) ?
                        local_data[8*n+:8] : s_wdata[8*n+:8]));
        end
        if (update || drop) begin
            if (drop && cleaning) begin
                assert (!update && (!read_ram || line[23:8] != tag[owner][23:8]));
            end else begin
                assert (!read_ram || ((line[23:8] != page[23:8]) &&
                                      (!active || line[23:8] != tag[bank][23:8])));
            end
            assert ((accept || cleaning) && (take_local || (end_spill && p_bresp == 0)));
        end
        if (sending && run) begin
            assert (active && send_index >= bottom && send_index <= top);
            assert (p_awaddr[24] && p_awaddr[4:0] == 0);
            assert (p_awlen < (1 << LANES));
            assert (int'(p_awaddr[11:5])+int'(p_awlen) < 128);
        end
    end
`endif
endmodule
