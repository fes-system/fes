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

// The same lookup, fill and store ports over two ways of half as many sets.
// Each way is its own tag, store-probe tag and data RAM, so a later second
// read port can read both ways at a second set. Lookup reads both ways of
// the predicted set; the way whose tag matches supplies data, for the
// lookup line and, separately, for the early line. A refill writes each
// beat into the way that already holds its line, else an invalid way, else
// the less recently used one: the store-probe tags and the use bit of the
// beat's set are read the clock before it (fill_probe_line) while a data
// refill runs, since no store is taken until its last beat. Stores update
// the way that holds their line; a store that could not be probed and every
// invalidation clear both ways of the set.
module pcp5_line_cache2 #(parameter int INDEX_BITS = 14, parameter bit WRITE_BACK = 0) (
    input logic clk, reset,
    output logic ready,
    input logic [27:0] prefetch, lookup, early_line,
    output logic lookup_done, hit, early_match,
    // The early line's set was read and holds the line in neither way.
    output logic early_absent,
    output logic [127:0] data, early_data,
    input logic refilling,                  // a data refill owns the probe read
    input logic took_lookup, took_early,    // the owner used this clock's hit or early match
    input logic [27:0] fill_probe_line,     // the line of the next beat to fill
    input logic fill_in,
    input logic [27:0] fill_line,
    input logic [127:0] fill_data,
    input logic invalidate,
    input logic [27:0] invalid_line,
    input logic [27:0] probe_line,
    input logic cpu_store,
    input logic [27:0] store_line,
    input logic [15:0] store_be,
    input logic [127:0] store_data,
    // Write-back (WRITE_BACK): store_dirty marks the line cpu_store updates
    // modified. store_known and store_resident tell the owner, before it
    // presents a store, whether the probe has read the store's set and
    // whether the line is there.
    input logic store_dirty,
    output logic store_known, store_resident,
    // A modified line that a refill beat replaced, or that a scan found,
    // with its data. It is valid for one clock; after it the line is gone
    // or clean.
    output logic victim_valid,
    output logic [27:0] victim_line,
    output logic [127:0] victim_data,
    // A scan reads scan_line's set through the lookup port. Without
    // scan_all it looks for scan_line itself; with it, for a valid modified
    // line in way scan_way. The answer is victim_* a clock later.
    input logic scan, scan_all, scan_way,
    input logic [27:0] scan_line
);
    localparam int SET_BITS = INDEX_BITS - 1;
    localparam int SETS = 1 << SET_BITS;
    localparam int TAG = 28 - SET_BITS;
    (* ramstyle = "M20K" *) logic [127:0] lines0 [SETS];
    (* ramstyle = "M20K" *) logic [127:0] lines1 [SETS];
    // Each tag word is {use, modified, valid, physical tag}: tags* read with
    // the lookup, store_tags* with the probe. The modified and use bits ride
    // in the tag RAM's spare width (an M20K is at most 2K x 10, so a separate
    // 8K x 1 array would take four blocks of its own).
    (* ramstyle = "M20K" *) logic [TAG+2:0] tags0 [SETS];
    (* ramstyle = "M20K" *) logic [TAG+2:0] tags1 [SETS];
    (* ramstyle = "M20K" *) logic [TAG+2:0] store_tags0 [SETS];
    (* ramstyle = "M20K" *) logic [TAG+2:0] store_tags1 [SETS];
    localparam int CLEAR_BLOCK = 1 << (SET_BITS > 10 ? 10 : SET_BITS);
    initial for (int part=0; part<SETS/CLEAR_BLOCK; part++)
        for (int n=0; n<CLEAR_BLOCK; n++) begin
            tags0[part*CLEAR_BLOCK+n] = '0; tags1[part*CLEAR_BLOCK+n] = '0;
            store_tags0[part*CLEAR_BLOCK+n] = '0; store_tags1[part*CLEAR_BLOCK+n] = '0;
        end
    function automatic logic [SET_BITS-1:0] set_of(input logic [27:0] line);
        return line[SET_BITS-1:0];
    endfunction
    function automatic logic [TAG:0] valid_tag(input logic [27:0] line);
        return {1'b1, line[27:SET_BITS]};
    endfunction
    logic [TAG:0] tag0_q, tag1_q, probe0_q, probe1_q;
    logic [127:0] data0_q, data1_q;
    logic replace1_q;   // the way a refill replaces: 1 when way 0 was used last
    logic [27:0] probe_line_q, request_q;
    logic probe_collision, collision;
    logic sweeping = 0, dirty = 0, drop_pending = 0;
    logic [SET_BITS-1:0] sweep_index;
    logic [27:0] drop_line;
    logic used_valid = 0, used_way, use_pending = 0, pending_way;
    logic [SET_BITS-1:0] used_set, pending_set;
    wire use_valid = used_valid || use_pending;
    wire use_way = used_valid ? used_way : pending_way;
    wire [SET_BITS-1:0] use_set = used_valid ? used_set : pending_set;
    assign ready = !sweeping;
    logic [0:0] modp0_q, modp1_q, modl0_q, modl1_q;
    logic usep0_q, usep1_q, usel0_q, usel1_q;
    // Write-back borrows the lookup read: for the old contents of a modified
    // line that a refill beat replaces on this clock (the RAM returns old
    // data), or for a scan. Either makes this clock's lookup collide.
    wire steal_victim;
    wire [SET_BITS-1:0] read_index = steal_victim ? set_of(probe_line_q) : scan ? set_of(scan_line) : set_of(prefetch);
    wire [27:0] probe_address = refilling ? fill_probe_line : probe_line;

    // The store probe: both ways of the store's set, read the clock before.
    wire probe_known = probe_line_q == store_line && !probe_collision;
    assign store_known = probe_known;
    wire probe_hit0 = probe_known && probe0_q == valid_tag(store_line);
    wire probe_hit1 = probe_known && probe1_q == valid_tag(store_line);
    wire update0 = cpu_store && probe_hit0;
    wire update1 = cpu_store && probe_hit1;
    assign store_resident = probe_hit0 || probe_hit1;
    wire kill = cpu_store && !probe_known;
    wire [SET_BITS-1:0] store_set = set_of(store_line);

    // A refill beat: its line's way if resident, else an invalid way, else
    // the replacement bit. The probe was read at this beat's line.
    wire fill_probed = probe_line_q == fill_line && !probe_collision;
    // Write-back keeps a resident line, which may be newer than the beat, and
    // drops a beat whose probe was lost, since its victim is unknown.
    wire fill_resident = probe0_q == valid_tag(fill_line) || probe1_q == valid_tag(fill_line);
    wire fill = fill_in && (!WRITE_BACK || (fill_probed && !fill_resident));
    wire fill_way1 = fill_probed ? (probe0_q == valid_tag(fill_line) ? 1'b0 :
                                    probe1_q == valid_tag(fill_line) ? 1'b1 :
                                    !probe0_q[TAG] ? 1'b0 : !probe1_q[TAG] ? 1'b1 : replace1_q) : 1'b0;
    wire [SET_BITS-1:0] fill_set = set_of(fill_line);
    wire probe_resident = probe0_q == valid_tag(probe_line_q) || probe1_q == valid_tag(probe_line_q);
    wire probe_way1 = !probe0_q[TAG] ? 1'b0 : !probe1_q[TAG] ? 1'b1 : replace1_q;
    assign steal_victim = WRITE_BACK && refilling && !probe_collision && !probe_resident &&
                          (probe_way1 ? probe1_q[TAG] && modp1_q[0] : probe0_q[TAG] && modp0_q[0]);
    wire fill0 = fill && !fill_way1;
    wire fill1 = fill && fill_way1;
    wire [SET_BITS-1:0] data_set = fill ? fill_set : store_set;
    for (genvar lane=0; lane<16; lane++) begin : byte_write
        always_ff @(posedge clk) begin
            if (fill0 || (update0 && store_be[lane]))
                lines0[data_set][8*lane+:8] <= fill ? fill_data[8*lane+:8] : store_data[8*lane+:8];
            if (fill1 || (update1 && store_be[lane]))
                lines1[data_set][8*lane+:8] <= fill ? fill_data[8*lane+:8] : store_data[8*lane+:8];
        end
    end
    // Each way has one tag write port. A fill writes its own way; a sweep,
    // an unprobed store and an invalidation clear both. A beat whose probe
    // was lost to a tag write fills way 0 and clears way 1, so its line is
    // never held twice.
    wire tag_busy = sweeping || fill || kill;
    wire drop_now = !tag_busy && (drop_pending || invalidate);
    wire [27:0] dropped = drop_pending ? drop_line : invalid_line;
    wire clear_both = sweeping || kill || drop_now;
    wire tag_write0 = clear_both || fill0;
    wire tag_write1 = clear_both || fill1 || (fill && !fill_probed);
    wire [SET_BITS-1:0] tag_set = sweeping ? sweep_index : fill ? fill_set : kill ? store_set : set_of(dropped);
    wire [TAG:0] tag_value0 = fill0 && !sweeping ? valid_tag(fill_line) : '0;
    wire [TAG:0] tag_value1 = fill1 && !sweeping ? valid_tag(fill_line) : '0;
    // The use bit: a fill makes the other way the next to go. A hit's
    // update, a clock later, waits in use_pending while fills hold the
    // single write port; a newer hit replaces it.
    wire use_write = fill || use_valid;
    wire [SET_BITS-1:0] use_write_set = fill ? fill_set : use_set;
    wire use_write_value = fill ? !fill_way1 : !use_way;
    // Write-back keeps the replacement bit in the tag words, as the XOR of
    // its ways' use bits. Write-through keeps an array of its own: its
    // invalidations clear both ways' words on clocks a hit's update is due.
    if (WRITE_BACK) begin : use_in_tags
        assign replace1_q = usep0_q ^ usep1_q;
    end else begin : use_array
        (* ramstyle = "M20K" *) logic [0:0] replace1 [SETS];
        initial for (int part=0; part<SETS/CLEAR_BLOCK; part++)
            for (int n=0; n<CLEAR_BLOCK; n++) replace1[part*CLEAR_BLOCK+n] = 1'b0;
        logic replace_q;
        always_ff @(posedge clk) begin
            if (use_write) replace1[use_write_set] <= use_write_value;
            replace_q <= replace1[set_of(probe_address)];
        end
        assign replace1_q = replace_q;
    end
    wire drop_overflow = invalidate && drop_pending && tag_busy;
    logic scan_q, scan_all_q, scan_way_q, victim_fill_q, victim_way_q;
    logic [27:0] scan_line_q, victim_fill_line_q;
    wire scan_hit0 = scan_all_q ? !scan_way_q && tag0_q[TAG] && modl0_q[0] : tag0_q == valid_tag(scan_line_q) && modl0_q[0];
    wire scan_hit1 = scan_all_q ? scan_way_q && tag1_q[TAG] && modl1_q[0] : tag1_q == valid_tag(scan_line_q) && modl1_q[0];
    wire clean0 = WRITE_BACK && scan_q && scan_hit0;
    wire clean1 = WRITE_BACK && scan_q && scan_hit1;
    wire [SET_BITS-1:0] clean_set = set_of(scan_line_q);
    wire mark0 = WRITE_BACK && update0 && store_dirty;
    wire mark1 = WRITE_BACK && update1 && store_dirty;
    wire mod_write0 = WRITE_BACK && (tag_write0 || mark0 || clean0);
    wire mod_write1 = WRITE_BACK && (tag_write1 || mark1 || clean1);
    wire [SET_BITS-1:0] mod_set0 = tag_write0 ? tag_set : clean0 ? clean_set : store_set;
    wire [SET_BITS-1:0] mod_set1 = tag_write1 ? tag_set : clean1 ? clean_set : store_set;
    wire mod_value0 = !tag_write0 && mark0;
    wire mod_value1 = !tag_write1 && mark1;
    // Each port's word write of the last clock, for a read on that clock,
    // which returned the old word.
    logic wrote0_q, wrote1_q;
    logic [SET_BITS-1:0] wrote_set0_q, wrote_set1_q, lookup_set_q;
    logic [TAG+2:0] wrote_word0_q, wrote_word1_q;
    // The lookup's words as they now are.
    wire [TAG+2:0] looked0 = wrote0_q && wrote_set0_q == lookup_set_q ? wrote_word0_q : {usel0_q, modl0_q, tag0_q};
    wire [TAG+2:0] looked1 = wrote1_q && wrote_set1_q == lookup_set_q ? wrote_word1_q : {usel1_q, modl1_q, tag1_q};
    // The probed set's use bits as they now are. A use write, which the
    // probe does not collide with, is the only write it can have missed.
    wire probed_use0 = wrote0_q && wrote_set0_q == set_of(probe_line_q) ? wrote_word0_q[TAG+2] : usep0_q;
    wire probed_use1 = wrote1_q && wrote_set1_q == set_of(probe_line_q) ? wrote_word1_q[TAG+2] : usep1_q;
    // A mark or clean rewrites its set's tag word. A mark's tag is the
    // store's line, which the probe found in that way. A clean's is the tag
    // the scan read, unless a write to that set on the scan's clock (which
    // the read did not see) replaced it.
    wire [TAG+1:0] tag_word0 = tag_write0 ? {1'b0, tag_value0} : {mod_value0, clean0 ? looked0[TAG:0] : valid_tag(store_line)};
    wire [TAG+1:0] tag_word1 = tag_write1 ? {1'b0, tag_value1} : {mod_value1, clean1 ? looked1[TAG:0] : valid_tag(store_line)};
    wire tag_word_write0 = tag_write0 || mod_write0;
    wire tag_word_write1 = tag_write1 || mod_write1;
    // Write-back's replacement bit. A refill beat sets it through the use
    // bit of the way it fills. A mark or clean keeps its way's use bit, and
    // a clear zeroes both: a set with an invalid way never reads the bit, and
    // its ways become valid together only by a beat, which sets it.
    //
    // A hit's update takes the clock replace1 took it on (deferred only by a
    // beat, as before). It rewrites a word of its set as the lookup read it
    // and every write since has left it: the word a mark or clean of that
    // set writes on that clock, else a word whose port is free. Write-back
    // marks on SEND_WRITE clocks, cleans the clock after a SCAN read (still
    // in SCAN), and fills on neither, so only a reset sweep holds both ports.
    logic [TAG+2:0] used_word0, used_word1, pending_word0, pending_word1;
    wire [TAG+2:0] use_now0 = wrote0_q && wrote_set0_q == use_set ? wrote_word0_q : used_valid ? used_word0 : pending_word0;
    wire [TAG+2:0] use_now1 = wrote1_q && wrote_set1_q == use_set ? wrote_word1_q : used_valid ? used_word1 : pending_word1;
    wire use_update = WRITE_BACK && use_valid && !fill;
    wire use_value = !use_way;
    wire use_port0 = use_update && (tag_word_write0 ? mod_set0 == use_set : !(tag_word_write1 && mod_set1 == use_set));
    wire use_port1 = use_update && !use_port0 && (!tag_word_write1 || mod_set1 == use_set);
    wire use_bit0 = WRITE_BACK && (tag_write0 ? (fill0 ? !probed_use1 : use_port0 && use_value) :
                                   use_port0 ? use_value ^ use_now1[TAG+2] : clean0 ? looked0[TAG+2] : probed_use0);
    wire use_bit1 = WRITE_BACK && (tag_write1 ? fill1 && probed_use0 :
                                   use_port1 ? use_value ^ use_now0[TAG+2] : clean1 ? looked1[TAG+2] : probed_use1);
    wire word_write0 = tag_word_write0 || use_port0;
    wire word_write1 = tag_word_write1 || use_port1;
    wire [SET_BITS-1:0] word_set0 = tag_word_write0 ? mod_set0 : use_set;
    wire [SET_BITS-1:0] word_set1 = tag_word_write1 ? mod_set1 : use_set;
    wire [TAG+2:0] word0 = {use_bit0, tag_word_write0 ? tag_word0 : use_now0[TAG+1:0]};
    wire [TAG+2:0] word1 = {use_bit1, tag_word_write1 ? tag_word1 : use_now1[TAG+1:0]};
    assign victim_valid = WRITE_BACK && (victim_fill_q || clean0 || clean1);
    assign victim_line = victim_fill_q ? victim_fill_line_q : scan_hit1 ? {tag1_q[TAG-1:0], clean_set} :
                                                                          {tag0_q[TAG-1:0], clean_set};
    assign victim_data = (victim_fill_q ? victim_way_q : scan_hit1) ? data1_q : data0_q;
    always_ff @(posedge clk) begin
        wrote0_q <= word_write0; wrote1_q <= word_write1;
        wrote_set0_q <= word_set0; wrote_set1_q <= word_set1;
        wrote_word0_q <= word0; wrote_word1_q <= word1;
        lookup_set_q <= read_index;
        used_word0 <= looked0; used_word1 <= looked1;
        pending_word0 <= use_now0; pending_word1 <= use_now1;
        scan_q <= WRITE_BACK && scan && !reset;
        scan_all_q <= scan_all; scan_way_q <= scan_way; scan_line_q <= scan_line;
        victim_fill_q <= WRITE_BACK && fill && steal_victim && !reset;
        victim_way_q <= fill_way1;
        victim_fill_line_q <= {(fill_way1 ? probe1_q[TAG-1:0] : probe0_q[TAG-1:0]), fill_set};
    end
    always_ff @(posedge clk) begin
        {usel0_q, modl0_q, tag0_q} <= tags0[read_index];
        {usel1_q, modl1_q, tag1_q} <= tags1[read_index];
        data0_q <= lines0[read_index];
        data1_q <= lines1[read_index];
        request_q <= prefetch;
        collision <= ((tag_write0 || tag_write1) && tag_set == read_index) ||
                     ((update0 || update1) && store_set == read_index) ||
                     (WRITE_BACK && (steal_victim || scan || ((clean0 || clean1) && clean_set == read_index)));
        if (word_write0) begin tags0[word_set0] <= word0; store_tags0[word_set0] <= word0; end
        if (word_write1) begin tags1[word_set1] <= word1; store_tags1[word_set1] <= word1; end
        {usep0_q, modp0_q, probe0_q} <= store_tags0[set_of(probe_address)];
        {usep1_q, modp1_q, probe1_q} <= store_tags1[set_of(probe_address)];
        probe_line_q <= probe_address;
        probe_collision <= ((tag_write0 || tag_write1) && tag_set == set_of(probe_address)) ||
                           (mod_write0 && mod_set0 == set_of(probe_address)) ||
                           (mod_write1 && mod_set1 == set_of(probe_address));
        use_pending <= fill && use_valid;
        if (used_valid) begin pending_set <= used_set; pending_way <= used_way; end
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
        // A modified line leaves only as a victim: never by a clear, a blind fill or a kill.
        assert (reset || !WRITE_BACK || !kill);
        assert (reset || !WRITE_BACK || !(fill && !fill_probed));
        assert (reset || !WRITE_BACK || !(scan && (fill || cpu_store)));
        assert (reset || !WRITE_BACK || !(fill && fill_resident));
        assert (reset || !WRITE_BACK || !(drop_now || drop_overflow));
        assert (reset || !(fill && invalidate));
        assert (reset || sweeping || !(tag0_q[TAG] && tag0_q == tag1_q));
        // A hit's update is never lost outside a sweep.
        assert (reset || sweeping || !use_update || use_port0 || use_port1);
`endif
    end
`ifndef QUARTUS
    // Simulation only: these read the tag RAMs asynchronously, and keep
    // replace1 as its own array to check the folded bit against.
    logic shadow_replace [SETS];
    logic shadow_q;
    initial for (int part=0; part<SETS/CLEAR_BLOCK; part++)
        for (int n=0; n<CLEAR_BLOCK; n++) shadow_replace[part*CLEAR_BLOCK+n] = 1'b0;
    always_ff @(posedge clk) begin
        if (use_write) shadow_replace[use_write_set] <= use_write_value;
        shadow_q <= shadow_replace[set_of(probe_address)];
        // Every word write keeps what it does not change.
        assert (reset || !use_update || (use_now0 == tags0[use_set] && use_now1 == tags1[use_set]));
        assert (reset || !(mod_write0 && !tag_write0 && !use_port0) || use_bit0 == tags0[mod_set0][TAG+2]);
        assert (reset || !(mod_write1 && !tag_write1 && !use_port1) || use_bit1 == tags1[mod_set1][TAG+2]);
        assert (reset || !WRITE_BACK || !fill0 || probed_use1 == tags1[fill_set][TAG+2]);
        assert (reset || !WRITE_BACK || !fill1 || probed_use0 == tags0[fill_set][TAG+2]);
        // Write-back's folded bit reads as replace1 would have wherever a refill could use it.
        assert (reset || !WRITE_BACK || !(probe0_q[TAG] && probe1_q[TAG]) || replace1_q == shadow_q);
    end
`endif
    wire dropping = (invalidate && invalid_line == request_q) || (drop_pending && drop_line == request_q);
    wire request_hit0 = tag0_q == valid_tag(request_q);
    wire request_hit1 = tag1_q == valid_tag(request_q);
    assign data = request_hit1 ? data1_q : data0_q;
    assign lookup_done = !reset && !sweeping && request_q == lookup && !collision;
    assign hit = lookup_done && (request_hit0 || request_hit1) && !dropping;
    wire early_set = request_q[SET_BITS-1:0] == early_line[SET_BITS-1:0];
    wire early_hit1 = tag1_q == valid_tag(early_line);
    wire early_hit0 = tag0_q == valid_tag(early_line);
    assign early_data = early_hit1 ? data1_q : data0_q;
    assign early_absent = !reset && !sweeping && !collision && early_set && !early_hit0 && !early_hit1;
    assign early_match = !reset && !sweeping && !collision && early_set && (early_hit0 || early_hit1) &&
                         !(invalidate && invalid_line == early_line) && !(drop_pending && drop_line == early_line);
    // Remember which way served a hit the owner used; the use bit is
    // written a clock later.
    always_ff @(posedge clk) begin
        used_valid <= !reset && !sweeping && ((took_lookup && hit) || (took_early && early_match));
        used_set <= took_lookup ? set_of(request_q) : set_of(early_line);
        used_way <= took_lookup ? request_hit1 : early_hit1;
    end
endmodule

// Physical RAM transport. Both pages of a split data write must already be
// admitted RAM. MMIO and translation faults are handled before this port.
// The memory owner quiesces outstanding Avalon reads before resetting it.
// A refill reads its whole aligned group of lines in one burst. Every ROM,
// VGA, page and RAM-top boundary is a group boundary, so no burst crosses one.
module pcp5_ram #(
    // D_INDEX_BITS: log2 of the data cache's lines, over D_WAYS ways.
    parameter int I_INDEX_BITS = 12, D_INDEX_BITS = 14, GROUP_BITS = 3, D_WAYS = 2,
    // WB_CAP: stores the write buffer holds, counting the one on the bus. WB_COMBINE: a
    // store to the youngest waiting store's line merges into it.
    parameter int WB_CAP = 2, parameter bit WB_COMBINE = 0,
    // WRITE_BACK: the two-way data cache is write-back with no write
    // allocation, as the P5's: a store to a resident line completes in the
    // cache and marks it modified; a modified line reaches DDR when a refill
    // replaces it, before an instruction refill of its group, and in the
    // flush that holds idle low while flush is asserted.
    parameter bit WRITE_BACK = 0
) (
    input logic clk, reset,
    // While flush is asserted, idle waits until no modified line is left.
    input logic flush,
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
    // The early load was translated by a TLB hit into RAM, with nothing
    // voiding it: if its line is absent, its group may be refilled for it.
    input logic d_early_fill,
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
    // d_second_wdata at offset d_store_second of the same line.
    input logic d_store_pair,
    input logic [3:0] d_store_second,
    input logic [31:0] d_second_wdata,
    input logic [3:0] d_be,
    output logic d_ready, d_read_done,       // d_read_done: this clock returns registered read data
    // The write buffer takes a single-line store on this edge, and still
    // holds one the bus has not accepted.
    output logic d_store_taken, store_pending,
    // The buffer will take a detached store offered two clocks from now,
    // and one more that may come on the clock between.
    output logic store_room,
    // The lines of the acknowledged stores still in the write buffer: the
    // one on the bus, if acknowledged, and those waiting behind it.
    output logic [WB_CAP:0] acked_pending,
    output logic [WB_CAP:0][27:0] acked_line,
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
    typedef enum logic [2:0] {IDLE, SEND_READ, WAIT_DATA, SEND_WRITE, SEND_VICTIM, SCAN} state_t;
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
    logic d_hit, d_lookup_done, d_early_match, d_early_absent, i_lookup_done, i_cache_ready, d_cache_ready;
    // A data refill started for an early load's absent line, not for a
    // request: it answers no one, and a request for the line waits for it
    // and then reads the line. One waits for an idle bus, behind every
    // request, and any refill that starts first replaces it.
    logic pf_valid, refill_demand;
    logic [27:0] pf_line;
    wire caches_ready = i_cache_ready && d_cache_ready;
    logic [127:0] d_line_data, d_early_data;
    wire [19:0] mask = {16'b0,d_be} << d_addr[3:0];
    wire split = |mask[19:16];
    wire [27:0] d_line = d_addr[31:4] + 28'(second);
    wire [4:0] offset = {1'b0,d_addr[3:0]};
    wire [31:0] low_read = 32'(d_line_data >> {offset[3:0],3'b000});
    wire [31:0] high_read = d_line_data[31:0] << ((5'd16-offset)*8);
    wire [15:0] second_mask = d_store_pair ? 16'hf << d_store_second : 16'd0;
    wire [15:0] store_be = second ? {12'b0,mask[19:16]} : mask[15:0] | second_mask;
    // Every consumer of store_data writes only the lanes of store_be, and a
    // dword written at a byte offset puts each of its bytes in the lanes
    // congruent to that byte's place modulo four, in this line and in the
    // next. So each store's dword is turned by its offset within a dword and
    // repeated across the line, rather than shifted by its offset in it.
    wire [31:0] turned_write = 32'({d_wdata,d_wdata} >> {3'd4-{1'b0,offset[1:0]},3'b000});
    wire [31:0] turned_second = 32'({d_second_wdata,d_second_wdata} >> {3'd4-{1'b0,d_store_second[1:0]},3'b000});
    logic [127:0] store_data;
    always_comb
        for (int lane=0; lane<16; lane++)
            store_data[8*lane+:8] = second_mask[lane] ? turned_second[8*(lane%4)+:8] : turned_write[8*(lane%4)+:8];
`ifndef SYNTHESIS
    // The enabled lanes hold what the line-wide shifts would put there.
    wire [159:0] shifted_write = {128'b0,d_wdata} << {offset[3:0],3'b000};
    wire [127:0] second_write = {96'b0,d_second_wdata} << {d_store_second,3'b000};
    always_comb
        for (int lane=0; lane<16; lane++)
            if (store_be[lane])
                assert (store_data[8*lane+:8] == (second_mask[lane] ? second_write[8*lane+:8] :
                                                  second ? shifted_write[128+8*(lane%4)+:8] : shifted_write[8*lane+:8]) ||
                        (second && lane >= 4));
`endif

    // The write buffer: at most WB_CAP stores, counting the one on the bus,
    // leave in the order taken (the P5 has two; PCP5 may run faster). With
    // WB_COMBINE a store to the youngest waiting store's line merges into it. Only acknowledged single-line
    // stores wait in it; any other store, and any refill, starts only when it
    // is empty, so no read passes a buffered write. Each store still changes
    // a resident line when the bus accepts it, so a load from a dword of a
    // line with a store pending to that dword waits for that store. The
    // line's other dwords are current and may be read; a store landing on
    // the index read makes that read collide and retry.
    // Write-back: victims wait here for the bus, oldest first, ahead of any
    // buffered store, and no refill starts until it is empty.
    localparam int VICTIMS = 8;
    logic [27:0] victim_lines [VICTIMS];
    logic [127:0] victim_datas [VICTIMS];
    logic [2:0] victim_head, victim_tail;
    logic [3:0] victim_count;
    logic store_known, store_resident, d_victim_valid, bus_presented;
    logic [27:0] d_victim_line;
    logic [127:0] d_victim_data;
    // A scan: of an instruction refill's group (!scan_all) or of every line
    // (scan_all, the flush). scan_active stays set while it waits for room.
    logic scan_active, scan_all, scan_issue;
    logic [GROUP_BITS+0:0] scan_step;
    logic [D_INDEX_BITS-1:0] flush_step;
    logic [27:0] scan_group;
    // absorbed: a store completed in the cache while a scan was under way, perhaps
    // in a set the scan had passed, so the scan cleans nothing when it ends.
    logic i_clean, flushed, any_modified, absorbed;
    logic [27:0] i_clean_group;
    // An instruction refill does not wait for its group scan: the burst is
    // sent at once and the scan runs beside it, a set a clock, ahead of the
    // beats. A beat fills only once the scan has found its line, and every
    // line before it, unmodified; after a modified one, no later beat fills,
    // and the fetch misses again once the victims have left.
    logic i_overlap, i_dirty, scan_result;
    logic [GROUP_BITS:0] i_clear;
    wire i_fill_ok = !i_overlap || (!i_dirty && {1'b0,bus_line[GROUP_BITS-1:0]} < i_clear);
    logic [WB_CAP-1:0] waiting;
    logic [WB_CAP-1:0][27:0] waiting_line;
    logic [WB_CAP-1:0][15:0] waiting_be;
    logic [WB_CAP-1:0][127:0] waiting_data;
    logic [$clog2(WB_CAP+1)-1:0] waiting_count;
    always_comb begin
        waiting_count = '0;
        for (int n = 0; n < WB_CAP; n++) waiting_count += $bits(waiting_count)'(waiting[n]);
    end
    function automatic logic [3:0] dwords_of(input logic [15:0] be);
        return {|be[15:12], |be[11:8], |be[7:4], |be[3:0]};
    endfunction
    // The dword at a load's offset, and the next one when it is misaligned.
    function automatic logic [3:0] load_dwords(input logic [3:0] at);
        return (4'b0001 << at[3:2]) | (at[1:0] != 0 ? 4'b0010 << at[3:2] : 4'b0000);
    endfunction
    function automatic logic pending_at(input logic [27:0] line, input logic [3:0] dwords);
        logic at = state == SEND_WRITE && bus_line == line && |(dwords_of(bus_be) & dwords);
        for (int n = 0; n < WB_CAP; n++) at |= waiting[n] && waiting_line[n] == line && |(dwords_of(waiting_be[n]) & dwords);
        return at;
    endfunction
    assign idle = state == IDLE && !waiting[0] && !second && !data_response && caches_ready &&
                  (!WRITE_BACK || (victim_count == 0 && !scan_active && (!flush || flushed)));
    assign av_address = bus_line;
    assign av_read = state == SEND_READ && !reset;
    // Write-back: a store to a resident line completes in the cache. A store
    // is presented only once its probe is known, so it never kills a line.
    wire wb_absorb = WRITE_BACK && !reset && state == SEND_WRITE && store_known && store_resident && !bus_presented;
    wire store_write = state == SEND_WRITE && !reset && !wb_absorb && (!WRITE_BACK || store_known || bus_presented);
    assign av_write = store_write || (state == SEND_VICTIM && !reset);
    assign av_be = av_write ? bus_be : 16'hffff;
    assign av_burst = state == SEND_READ ? 8'(1 << GROUP_BITS) : 8'd1;
    assign av_wdata = bus_wdata;
    assign store_pulse = (store_write && !av_wait) || wb_absorb;
    assign store_line = bus_line;
    wire read_response = av_rvalid && (state == WAIT_DATA || (av_read && !av_wait));
    // A snoop owns the tag write port on its clock, so the beat is dropped.
    // A requester whose own beat is dropped asks again.
    wire fill = read_response && !discard && !snoop;
    wire demanded = bus_line[GROUP_BITS-1:0] == demand_beat;
    // A single-line operand can use its beat on the same edge that fills
    // L1. Split operands still assemble through the cache.
    wire return_refill = fill && read_data_port && refill_single && demanded && refill_demand;
    // Hits never use Avalon, so loads from resident lines go on while a
    // refill of either cache is outstanding. A pending store changes only
    // its own line. A load from any other resident line need not wait for
    // it; a split store's second half holds every load.
    wire split_store = state == SEND_WRITE && second;
    wire [3:0] late_dwords = second ? 4'b0001 : load_dwords(d_addr[3:0]);
    // A pair's second load is counted whether or not this one is a pair.
    wire [3:0] early_dwords = load_dwords(d_early_offset) | load_dwords(d_early_second);
    wire read_hit = !split_store && !pending_at(d_line, late_dwords) &&
                    !data_response && d_valid && !d_write && d_hit;
    // A store offered on this clock reads nothing, and is not yet in the
    // line: whoever reads beside it orders the two.
    wire early_hit = !pending_at(d_early_line, early_dwords) && !second &&
                     !data_response && d_early_read && !(d_valid && !d_write) && d_early_match;
    // The placed scalar design's worst path traversed instruction alignment,
    // the effective address, cached data shift and x87 operand conversion
    // inside one edge. A registered response ends the data path here.
    logic bus_detached;
    assign d_early_done = early_hit && d_early_fast;
    assign d_early_rdata = 32'(d_early_data >> {d_early_offset,3'b0});
    assign d_early_second_rdata = 32'(d_early_data >> {d_early_second,3'b0});
    assign d_ready = !reset && (data_response || (store_pulse && !bus_detached && (!split || second)));
    assign d_read_done = data_response;
    // A store is taken straight onto the bus when nothing is pending; an
    // acknowledged one also into a free waiting place, the store on the bus
    // counting as one of the two. Registered state alone decides.
    wire store_offered = !reset && caches_ready && !data_response && d_valid && d_write && !split && !second;
    wire victims_first = WRITE_BACK && victim_count != 0;
    wire direct_store = state == IDLE && !waiting[0] && !victims_first;
    wire buffer_store = d_detach && (state == IDLE ? (waiting[0] || victims_first) && 32'(waiting_count) < WB_CAP :
                                     state == SEND_WRITE ? 32'(waiting_count) < WB_CAP - 1 : 32'(waiting_count) < WB_CAP);
    wire buffer_drain = state == IDLE && caches_ready && waiting[0] && !victims_first;
    // The youngest waiting store, unless it leaves for the bus on this edge.
    wire [$clog2(WB_CAP+1)-1:0] youngest = waiting_count - 1'b1;
    wire merge_store = WB_COMBINE && d_detach && waiting_count != 0 && !(buffer_drain && waiting_count == 1) &&
                       waiting_line[youngest] == d_line;
    assign d_store_taken = store_offered && (direct_store || merge_store || buffer_store);
    wire merge_take = store_offered && !direct_store && merge_store;
    wire buffer_take = store_offered && !direct_store && !merge_store && buffer_store;
    assign store_pending = state == SEND_WRITE || waiting[0];
    assign store_room = 32'(waiting_count) + 2 < WB_CAP;
    assign acked_pending = {waiting, state == SEND_WRITE && bus_detached};
    assign acked_line = {waiting_line, bus_line};

    // The fetch window captures the accepted beat only for the current physical
    // request. An intervening invalidation still forces the usual refetch.
    // Read both tag copies at the store's line from the clock before it
    // reaches the bus until the bus accepts it. No refill can start in
    // between: a waiting store is probed on the clock it leaves.
    wire [27:0] store_probe = state == SEND_WRITE ? bus_line : waiting[0] ? waiting_line[0] : d_line;
    wire icache_hit;
    wire [127:0] icache_data;
    wire fetch_beat = !reset && fill && !read_data_port && i_fill_ok;
    wire fetch_refill = fetch_beat && if_line == bus_line;
    assign if_ready = icache_hit || fetch_refill;
    assign if_data = fetch_refill ? av_rdata : icache_data;
    assign if_beat_data = fetch_beat ? av_rdata : icache_data;
    assign if_beat_exact = fetch_refill || !fetch_beat;
    pcp5_line_cache #(.INDEX_BITS(I_INDEX_BITS)) icache (
        .clk,.reset,.ready(i_cache_ready),.prefetch(if_lookup_line),.lookup(if_line),.early_line(28'd0),.lookup_done(i_lookup_done),.hit(icache_hit),.early_match(),.data(icache_data),
        .fill(fetch_beat),.fill_line(bus_line),.fill_data(av_rdata),
        .invalidate(snoop),.invalid_line(snoop_line),.probe_line(store_probe),.cpu_store(store_pulse),.store_line,
        .store_be(16'd0),.store_data(128'd0)
    );
    if (D_WAYS == 1) begin : direct
        pcp5_line_cache #(.INDEX_BITS(D_INDEX_BITS),.UPDATE_STORES(1)) dcache (
            .clk,.reset,.ready(d_cache_ready),.prefetch(second ? d_line : d_prefetch_line),.lookup(d_line),
            .early_line(d_early_line),.lookup_done(d_lookup_done),
            .hit(d_hit),.early_match(d_early_match),.data(d_line_data),
            .fill(fill && read_data_port),.fill_line(bus_line),.fill_data(av_rdata),
            .invalidate(snoop),.invalid_line(snoop_line),.probe_line(store_probe),.cpu_store(store_pulse),.store_line,
            .store_be(bus_be),.store_data(bus_wdata)
        );
        assign d_early_data = d_line_data;
        assign d_early_absent = 0;
        assign store_known = 1; assign store_resident = 0;
        assign d_victim_valid = 0; assign d_victim_line = '0; assign d_victim_data = '0;
    end else begin : two_way
        // The probe reads the set of the beat a data refill fills next: the
        // line after this beat's when one arrives on this clock.
        wire refilling = (state == SEND_READ || state == WAIT_DATA) && read_data_port;
        wire [27:0] next_beat = {bus_line[27:GROUP_BITS], bus_line[GROUP_BITS-1:0] + GROUP_BITS'(read_response)};
        pcp5_line_cache2 #(.INDEX_BITS(D_INDEX_BITS),.WRITE_BACK(WRITE_BACK)) dcache (
            .clk,.reset,.ready(d_cache_ready),.prefetch(second ? d_line : d_prefetch_line),.lookup(d_line),
            .early_line(d_early_line),.lookup_done(d_lookup_done),
            .hit(d_hit),.early_match(d_early_match),.early_absent(d_early_absent),.data(d_line_data),.early_data(d_early_data),
            .refilling,.fill_probe_line(next_beat),.took_lookup(read_hit),.took_early(early_hit),
            .fill_in(fill && read_data_port),.fill_line(bus_line),.fill_data(av_rdata),
            .invalidate(snoop),.invalid_line(snoop_line),.probe_line(store_probe),.cpu_store(store_pulse),.store_line,
            .store_be(bus_be),.store_data(bus_wdata),
            .store_dirty(wb_absorb),.store_known,.store_resident,
            .victim_valid(d_victim_valid),.victim_line(d_victim_line),.victim_data(d_victim_data),
            .scan(scan_issue),.scan_all,.scan_way(flush_step[0]),
            .scan_line(scan_all ? 28'(flush_step[D_INDEX_BITS-1:1]) : {scan_group[27:GROUP_BITS], scan_step[GROUP_BITS-1:0]})
        );
    end

    wire need_d_fill = !data_response && d_valid && !d_write && d_lookup_done && !d_hit;
    // The next beat filled is bus_line's, or the one after it if one is
    // filling on this clock.
    wire [GROUP_BITS:0] next_fill = {1'b0,bus_line[GROUP_BITS-1:0]} + (GROUP_BITS+1)'(read_response);
    // Only a line the lookup found absent, as a demand refill's (a resident
    // one may be newer than DDR), and only with no store to the load's
    // dwords waiting in the buffer, which takes stores during a refill.
    wire pf_adopt = d_valid && !d_write && !split && !second && !data_response && d_lookup_done && !d_hit &&
                    !pending_at(d_line, late_dwords) &&
                    d_line[27:GROUP_BITS] == bus_line[27:GROUP_BITS] &&
                    {1'b0,d_line[GROUP_BITS-1:0]} > next_fill;
    wire need_i_fill = if_valid && i_lookup_done && !if_ready;
    // A scan reads a set while the buffer has room for this one's victim and
    // the one before; the flush wraps flush_step back to 0 when done, and
    // scan_step's top bit ends a group scan.
    wire i_scanning = i_overlap && scan_active && (state == SEND_READ || state == WAIT_DATA);
    assign scan_issue = WRITE_BACK && (state == SCAN || i_scanning) && victim_count < 4'(VICTIMS - 1) &&
                        !scan_step[GROUP_BITS];
    // The clock a scan ends: its last set was read on the clock before.
    wire scan_end = WRITE_BACK && (state == SCAN || i_scanning) && !scan_issue && scan_step[GROUP_BITS];
    always_ff @(posedge clk) bus_presented <= !reset && store_write && av_wait;
    always_ff @(posedge clk) begin
        if (reset || !WRITE_BACK) begin
            victim_head <= 0; victim_tail <= 0; victim_count <= 0;
            i_clean <= 0; flushed <= 0; any_modified <= 0; absorbed <= 0;
        end else begin
            if (d_victim_valid) begin
                victim_lines[victim_tail] <= d_victim_line;
                victim_datas[victim_tail] <= d_victim_data;
                victim_tail <= victim_tail + 1'b1;
            end
            victim_count <= victim_count + 4'(d_victim_valid) - 4'(state == SEND_VICTIM && !av_wait);
            if (state == SEND_VICTIM && !av_wait) victim_head <= victim_head + 1'b1;
            // A group scan finishing leaves its group clean for the refill.
            if (scan_end && !scan_all && !absorbed) begin i_clean <= 1; i_clean_group <= scan_group; end
            // The flush ends when every set and way has been read.
            if (scan_end && scan_all && !absorbed) begin flushed <= 1; any_modified <= 0; end
            if (scan_end) absorbed <= 0;
            if (!flush) flushed <= 0;
            else if (state == IDLE && !scan_active && !any_modified && !wb_absorb) flushed <= 1;
            // (SEND_WRITE and SCAN exclude each other, so no scan ends as a store is absorbed.)
            if (wb_absorb) begin any_modified <= 1; i_clean <= 0; flushed <= 0; absorbed <= scan_active; end
        end
`ifndef SYNTHESIS
        assert (reset || !WRITE_BACK || !(d_victim_valid && victim_count == 4'(VICTIMS)));
        assert (reset || !WRITE_BACK || D_WAYS == 2);
`endif
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            data_response <= 0;
            second <= 0;
            discard <= 0;
            scan_active <= 0; scan_step <= 0; scan_all <= 0; flush_step <= 0;
            i_overlap <= 0; i_dirty <= 0; scan_result <= 0;
            pf_valid <= 0;
        end else begin
            // Not for the group a refill is already reading.
            if (d_early_fill && d_early_read && d_early_absent &&
                !((state == SEND_READ || state == WAIT_DATA) && d_early_line[27:GROUP_BITS] == bus_line[27:GROUP_BITS])) begin
                pf_valid <= 1;
                pf_line <= d_early_line;
            end
            // An overlapped scan's results, one a clock after each set read.
            scan_result <= scan_issue;
            if (i_overlap && scan_result) begin
                if (d_victim_valid) i_dirty <= 1;
                else i_clear <= i_clear + 1'b1;
            end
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
                    end else if (victims_first) begin
                        state <= SEND_VICTIM;
                        bus_line <= victim_lines[victim_head];
                        bus_be <= 16'hffff;
                        bus_wdata <= victim_datas[victim_head];
                    end else if (waiting[0]) begin
                        state <= SEND_WRITE;
                        bus_detached <= 1;
                        bus_line <= waiting_line[0];
                        bus_be <= waiting_be[0];
                        bus_wdata <= waiting_data[0];
                    end else if (!data_response && d_valid && d_write) begin
                        state <= SEND_WRITE;
                        bus_detached <= d_detach;
                        bus_line <= d_line;
                        bus_be <= store_be;
                        bus_wdata <= store_data;
                    end else if (WRITE_BACK && (scan_active || (flush && !flushed && any_modified))) begin
                        // The flush, or a scan resumed when the victims it found have left.
                        state <= SCAN;
                        if (!scan_active) begin scan_active <= 1; scan_all <= 1; flush_step <= 0; end
                    end else if (need_d_fill || need_i_fill) begin
                        // An instruction refill writes back its group's modified data
                        // lines: the scan runs beside the burst, unless the group is
                        // known clean.
                        pf_valid <= 0;
                        refill_demand <= 1;
                        i_overlap <= WRITE_BACK && !need_d_fill &&
                                     !(i_clean && i_clean_group[27:GROUP_BITS] == if_line[27:GROUP_BITS]);
                        i_dirty <= 0; i_clear <= 0;
                        if (WRITE_BACK && !need_d_fill &&
                            !(i_clean && i_clean_group[27:GROUP_BITS] == if_line[27:GROUP_BITS])) begin
                            scan_active <= 1; scan_all <= 0; scan_step <= 0; scan_group <= if_line;
                        end
                        state <= SEND_READ;
                        read_data_port <= need_d_fill;
                        refill_single <= !split;
                        refill_offset <= d_addr[3:0];
                        bus_line <= {need_d_fill ? d_line[27:GROUP_BITS] : if_line[27:GROUP_BITS],GROUP_BITS'(0)};
                        demand_beat <= need_d_fill ? d_line[GROUP_BITS-1:0] : if_line[GROUP_BITS-1:0];
                        beats_left <= '1;
                    end else if (pf_valid && !flush) begin
                        state <= SEND_READ;
                        read_data_port <= 1;
                        refill_demand <= 0;
                        i_overlap <= 0;
                        pf_valid <= 0;
                        bus_line <= {pf_line[27:GROUP_BITS],GROUP_BITS'(0)};
                        demand_beat <= pf_line[GROUP_BITS-1:0];
                        beats_left <= '1;
                    end
                end
                // No store is taken until the last beat has filled.
                SEND_READ, WAIT_DATA: begin
                    // A load of a line still to come in a refill nobody
                    // asked for takes it as its own, and its beat as it fills.
                    if (read_data_port && !refill_demand && pf_adopt) begin
                        refill_demand <= 1;
                        refill_single <= 1;
                        refill_offset <= d_addr[3:0];
                        demand_beat <= d_line[GROUP_BITS-1:0];
                    end
                    if (scan_issue) scan_step <= scan_step + 1'b1;
                    // A scan that ends with the burst leaves no scan to resume.
                    if (scan_end) begin scan_active <= 0; scan_step <= 0; end
                    if (av_read && !av_wait) state <= WAIT_DATA;
                    if (read_response) begin
                        bus_line[GROUP_BITS-1:0] <= bus_line[GROUP_BITS-1:0] + 1'b1;
                        beats_left <= beats_left - 1'b1;
                        if (beats_left == 0) begin state <= IDLE; i_overlap <= 0; end
                    end
                end
                SEND_WRITE: if (!av_wait || wb_absorb) state <= IDLE;
                SEND_VICTIM: if (!av_wait) state <= IDLE;
                // One set a clock; back to IDLE when done, or to let the
                // victims out when the buffer could not take another.
                SCAN: begin
                    if (scan_issue) begin
                        if (!scan_all) scan_step <= scan_step + 1'b1;
                        else begin
                            flush_step <= flush_step + 1'b1;
                            if (&flush_step) scan_step[GROUP_BITS] <= 1;
                        end
                    end else begin
                        state <= IDLE;
                        if (scan_step[GROUP_BITS]) begin scan_active <= 0; scan_step <= 0; end
                    end
                end
                default: state <= IDLE;
            endcase
        end
    end
    // Waiting stores move up as the first leaves for the bus; a store taken
    // on the same edge goes behind those that remain, or merges into the
    // youngest of them.
    always_ff @(posedge clk) begin
        if (reset) waiting <= 0;
        else begin
            automatic logic [WB_CAP-1:0] w = waiting;
            automatic logic [WB_CAP-1:0][27:0] wl = waiting_line;
            automatic logic [WB_CAP-1:0][15:0] wb = waiting_be;
            automatic logic [WB_CAP-1:0][127:0] wd = waiting_data;
            automatic int c = int'(waiting_count);
            if (buffer_drain) begin
                for (int n = 0; n < WB_CAP - 1; n++) begin
                    w[n] = w[n+1]; wl[n] = wl[n+1]; wb[n] = wb[n+1]; wd[n] = wd[n+1];
                end
                w[WB_CAP-1] = 0;
                c = c - 1;
            end
            if (merge_take) begin
                wb[c-1] = wb[c-1] | store_be;
                for (int lane = 0; lane < 16; lane++)
                    if (store_be[lane]) wd[c-1][8*lane+:8] = store_data[8*lane+:8];
            end
            if (buffer_take) begin
                w[c] = 1; wl[c] = d_line; wb[c] = store_be; wd[c] = store_data;
            end
            waiting <= w; waiting_line <= wl; waiting_be <= wb; waiting_data <= wd;
        end
`ifndef SYNTHESIS
        // Waiting stores are contiguous from 0 and, with the one on the bus, at most WB_CAP.
        assert (reset || waiting == WB_CAP'((1 << waiting_count) - 1));
        assert (reset || 32'(waiting_count) + (state == SEND_WRITE ? 1 : 0) <= WB_CAP);
`endif
    end
endmodule
