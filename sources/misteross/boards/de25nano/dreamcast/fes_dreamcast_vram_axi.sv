// Shared Dreamcast memory in FPGA-side LPDDR4. Drain queued framebuffer tile rows
// into AXI bursts of up to four physically interleaved 256-bit beats.
module fes_dreamcast_vram_axi (
    output logic [3:0] mvc_bus,
    input  logic clk, reset, memory_ready,
    input  logic valid, write, framebuffer_write,
    output logic framebuffer_read,
    output logic [1:0] framebuffer_read_beat,
    input  logic [127:0] framebuffer_row_beat,
    input  logic [4:0] framebuffer_last_lane,
    input  logic [28:0] address,
    input  logic [3:0] mask,
    input  logic [31:0] wdata,
    input  logic [127:0] pvr_mem_pack_data,
    input  logic [3:0] pvr_mem_pack_mask,
    output logic ready, fault,
    output logic [31:0] rdata,
    output logic [255:0] read_line,
    output logic region_snoop,
    output logic [17:0] region_snoop_line,
    input  logic sys_valid, sys_ram, sys_flash,
`ifdef FES_DC_GAPC_DIAGNOSTIC
    input  logic sys_cpu_owner,
    output logic [2:0] trace_wram_phase,
    output logic [6:0] trace_wram_events,
    output logic trace_wram_write,
`ifdef FES_DC_WRAM_WRITE_GATHER
    output logic [1:0] trace_gather_b,
`endif
`endif
    input  logic sys_read_line,
    input  logic [23:0] sys_address,
    input  logic [3:0] sys_mask,
    input  logic [31:0] sys_wdata,
    output logic sys_ready, sys_rvalid, sys_r_last,
    output logic [31:0] sys_rdata,
    input  logic wave_valid, wave_write,
    input  logic [20:2] wave_word,
    input  logic [3:0] wave_mask,
    input  logic [31:0] wave_wdata,
    output logic wave_ready,
    output logic [31:0] wave_rdata,
    input  logic loader_valid, loader_write,
    input  logic [24:2] loader_word,
    input  logic [3:0] loader_mask,
    input  logic [31:0] loader_wdata,
    output logic loader_started, loader_ready, idle,
`ifdef FES_DC_LEAN_TELEMETRY
    output logic [1:0] trace_vram_read,
`endif
    output logic [24:0] axi_awaddr, axi_araddr,
    output logic axi_awvalid, axi_arvalid, axi_wvalid,
    input  logic axi_awready, axi_arready, axi_wready,
    output logic [7:0] axi_awlen,
    output logic axi_wlast,
    output logic [255:0] axi_wdata,
    output logic [31:0] axi_wstrb,
    input  logic axi_bvalid, axi_rvalid, axi_rlast,
    input  logic [1:0] axi_bresp, axi_rresp,
    input  logic [255:0] axi_rdata,
    output logic axi_bready, axi_rready
);
    typedef enum logic [2:0] {IDLE, WRITE_BEAT, WRITE_REPLY, READ_ADDR, READ_REPLY, READ_WORD, DONE, ROW_START} state_t;
    state_t state;
    logic [22:2] vram_word;
    logic [24:2] word_address, captured_address;
    logic system_owner, vram_owner, loader_owner, wave_owner, grant_wave, grant_system, selected_write;
    logic last_system, last_wave;
    logic wave_request, wave_cache_hit, wave_fast_ready, wave_bus_ready;
    logic [3:0] selected_mask;
    logic [31:0] selected_data;
    logic aw_pending, w_pending;
    logic video_hit;
    logic gather_word, gather_pending, drain_prefix, gather_failed;
    wire system_request = sys_valid && !gather_failed;
    wire port_grant = state == IDLE && memory_ready && !drain_prefix;

    // Each queued row spans up to 64 linear bytes. Physical VRAM interleaves
    // the two banks by 32-bit word: a beat carries 16 bytes of this bank.
    // Holly retains the queued row slot until the final response retires.
    // Beat indices are physical quarters in that slot, not burst-relative.
    logic [22:6] row_group;
    logic [4:0] first_lane, last_lane;
    wire [1:0] first_beat = first_lane[4:3], last_beat = last_lane[4:3];
    logic [1:0] send_beat;
    logic burst, split_row;
    // In framebuffer mode the low two mask bits suppress the first
    // and last byte respectively, for odd RGB888 clip boundaries.
    logic trim_start, trim_end;

    // WSTRB protects the opposite bank and clipped pixels. Replicating the
    // payload into both bank lanes keeps the data path independent of bank.
    function automatic logic [255:0] beat_data(input logic [127:0] pixels);
        for (int i=0; i<4; i++)
            beat_data[i*64+:64] = {2{pixels[i*32+:32]}};
    endfunction
    function automatic logic [31:0] beat_mask(input logic [1:0] index);
        for (int i=0; i<4; i++) begin
            logic [3:0] bytes_enabled;
            logic [4:0] even_lane, odd_lane;
            even_lane = {index, 3'(2*i)};
            odd_lane = even_lane + 1'b1;
            bytes_enabled = {{2{odd_lane >= first_lane && odd_lane <= last_lane}},
                             {2{even_lane >= first_lane && even_lane <= last_lane}}};
            if (trim_start && even_lane == first_lane) bytes_enabled[0] = 0;
            if (trim_start && odd_lane == first_lane) bytes_enabled[2] = 0;
            if (trim_end && !split_row && even_lane == last_lane) bytes_enabled[1] = 0;
            if (trim_end && !split_row && odd_lane == last_lane) bytes_enabled[3] = 0;
            beat_mask[i*8+:8] = row_group[22] ? {bytes_enabled, 4'b0} : {4'b0, bytes_enabled};
        end
    endfunction

    logic flash_program, flash_erase, flash_id, programming, erasing;
    logic [11:0] first_line, last_line, erase_end;
    logic [31:0] program_data;
    fes_dreamcast_flash flash (
        .clk, .reset,
        .command_valid(port_grant && !loader_valid && grant_system && sys_flash && selected_write),
        .word_address(sys_address[16:2]), .byte_enable(sys_mask), .data(sys_wdata),
        .id_mode(flash_id), .program_byte(flash_program), .erase(flash_erase), .first_line, .last_line
    );

    // The linear aperture places the two 4 MiB banks end to end.
    // In the interleaved aperture each bank contributes a four-byte word.
    assign vram_word = address[24] ? {address[21:2], address[22]} : address[22:2];
    // Arbitration history survives loader/wave traffic. Keep it separate
    // from the active reply's one-hot route so that the reply and RAM-refill
    // controls do not also drive the next AXI request's wide select tree.
    assign grant_wave = wave_request && ((!system_request && !valid) || !last_wave);
    assign grant_system = !grant_wave && system_request && (!valid || !last_system);
    wire row_grant = valid && framebuffer_write && !grant_system && !grant_wave && !loader_valid;
    wire pack_grant = valid && write && !loader_valid && !grant_wave && !grant_system &&
                      |pvr_mem_pack_mask;
    logic [31:0] pack_strobes;
    always_comb begin
        for (int i=0; i<4; i++)
            pack_strobes[8*i +: 8] = { {4{pvr_mem_pack_mask[i] && address[22]}},
                                       {4{pvr_mem_pack_mask[i] && !address[22]}} };
    end
    // The enabled synchronous RAM read lands on the same edge that the
    // bus consumes the already prefetched word. Never issue on W stalls.
    wire [2:0] row_lookahead = {1'b0, send_beat} + 3'd2;
    always_comb begin
        framebuffer_read = 0;
        framebuffer_read_beat = 0;
        if (!reset) case (state)
            IDLE: if (port_grant && row_grant) begin
                framebuffer_read = 1;
                framebuffer_read_beat = address[5:4];
            end
            ROW_START: if (first_beat < last_beat) begin
                framebuffer_read = 1;
                framebuffer_read_beat = first_beat + 1'b1;
            end
            WRITE_BEAT: if (burst && w_pending && axi_wready &&
                           row_lookahead <= {1'b0, last_beat}) begin
                framebuffer_read = 1;
                framebuffer_read_beat = row_lookahead[1:0];
            end
            // A split advances the linear address group, not the queued
            // RAM slot. The next local AXI burst restarts at quarter zero.
            WRITE_REPLY: if (axi_bvalid && burst && split_row) begin
                framebuffer_read = 1;
                framebuffer_read_beat = 2'd0;
            end
            default: ;
        endcase
    end
    assign word_address = loader_valid ? loader_word :
                          grant_wave ? {4'b0110, wave_word} : // 0x00c00000–0x00dfffff.
                          !grant_system ? {2'b0, vram_word} :
                          sys_ram ? {1'b1, sys_address[23:2]} :
                                    {3'b010, sys_address[21:2]};
    assign selected_write = loader_valid ? loader_write : grant_wave ? wave_write : grant_system ? |sys_mask : write;
    assign selected_mask = loader_valid ? loader_mask : grant_wave ? wave_mask : grant_system ? sys_mask : mask;
    assign selected_data = loader_valid ? loader_wdata : grant_wave ? wave_wdata : grant_system ? sys_wdata : wdata;
    // Keep arbitrating at every scalar-word boundary. Any competing grant
    // drains the accepted prefix before that requester starts, including
    // physical aliases, DMA and the loader. An abandoned prefix also drains.
`ifdef FES_DC_WRAM_WRITE_GATHER
    logic [2:0] next_victim_word;
    logic [3:0] prefix_age;
    logic victim_transfer;
    wire victim_offer = !loader_valid && grant_system && sys_ram && sys_read_line &&
                        sys_mask == 4'hf && sys_address[1:0] == 0;
    wire victim_error = axi_bvalid && axi_bready && axi_bresp != 0 && victim_transfer;
`ifdef FES_DC_GAPC_DIAGNOSTIC
    logic gathered_transfer;
    always_ff @(posedge clk) begin
        if (reset) gathered_transfer <= 0;
        else if (state == IDLE && memory_ready) gathered_transfer <= drain_prefix || gather_word;
    end
    wire committed_gather = axi_bvalid && axi_bready && axi_bresp == 0 && gathered_transfer;
    // A group starts in lane zero. Lane seven is enabled only on a full line.
    assign trace_gather_b = {committed_gather && axi_wstrb[31],
                             committed_gather && !axi_wstrb[31]};
`endif
    // Latch the owner at issue. A prefix can have a different requester
    // waiting at B, and after a drain the same victim continues one word at
    // a time. Hold the dirty line on ANY failed part, without retrying bytes
    // of unknown disposition. Only actual groups count towards the profile.
    always_ff @(posedge clk) begin
        if (reset) begin
            victim_transfer <= 0;
            gather_failed <= 0;
        end else if (state == IDLE && memory_ready) begin
            victim_transfer <= drain_prefix || victim_offer;
        end else if (victim_error)
            gather_failed <= 1;
    end
    assign gather_pending = next_victim_word != 0;
    assign gather_word = !fault && victim_offer && sys_address[4:2] == next_victim_word &&
                         (!gather_pending || sys_address[23:5] == captured_address[23:5]);
    assign drain_prefix = gather_pending && !gather_word &&
                          (loader_valid || valid || sys_valid || wave_request || &prefix_age);
    always_ff @(posedge clk) begin
        if (reset || (state == IDLE && memory_ready && drain_prefix))
            next_victim_word <= 0;
        else if (port_grant && gather_word)
            next_victim_word <= next_victim_word + 3'd1;
        if (reset || !gather_pending || (port_grant && gather_word))
            prefix_age <= 0;
        else if (!(&prefix_age))
            prefix_age <= prefix_age + 4'd1;
    end
`else
    assign {gather_word, gather_pending, drain_prefix, gather_failed} = '0;
`endif
    assign axi_awaddr = {captured_address[24:5], 5'b0};
    assign axi_araddr = axi_awaddr;
    assign axi_awlen = burst ? {6'b0, (last_beat - first_beat)} : 8'b0;
    assign axi_wlast = !burst || send_beat == last_beat;
    assign axi_awvalid = !reset && state == WRITE_BEAT && aw_pending;
    assign axi_wvalid = !reset && state == WRITE_BEAT && w_pending;
`ifdef FES_DC_LEAN_TELEMETRY
    // 0: awaiting adapter ownership, 1: local service, 2: AXI address,
    // 3: AXI read response. The PVR qualifies this with its held region grant.
    assign trace_vram_read = !vram_owner || state == IDLE ? 2'd0 :
                             axi_arvalid ? 2'd2 : axi_rready ? 2'd3 : 2'd1;
`endif
    assign mvc_bus = {state == WRITE_REPLY, burst, axi_bready, axi_bvalid};
    assign axi_bready = !reset && state == WRITE_REPLY;
    assign axi_arvalid = !reset && state == READ_ADDR && !video_hit;
    assign axi_rready = !reset && state == READ_REPLY;
    assign idle = !reset && state == IDLE && !gather_pending;
    assign loader_started = idle && memory_ready && loader_valid;
    assign loader_ready = !reset && state == DONE && loader_owner;
    assign ready = !reset && state == DONE && vram_owner;
    logic stream_line, stream_taken, single_rvalid;
    logic [2:0] stream_lane;
    wire stream_reply = !reset && state == DONE && stream_taken;
    assign sys_ready = !reset && state == DONE && system_owner && !stream_taken && !gather_failed;
    assign wave_bus_ready = !reset && state == DONE && wave_owner;
    assign wave_ready = wave_fast_ready || wave_bus_ready;
    assign sys_rdata = rdata;
    assign sys_rvalid = single_rvalid || stream_reply;
    assign sys_r_last = !stream_reply || stream_lane == 3'd7;
    always_ff @(posedge clk) begin
        single_rvalid <= !reset && sys_ready && sys_mask == 0 && !stream_line;
        if (reset || state == IDLE) begin
            stream_line <= !reset && port_grant && !loader_valid && grant_system &&
                           sys_ram && sys_read_line && sys_mask == 0 && sys_address[4:0] == 0;
            stream_taken <= 0;
            stream_lane <= 0;
        end else if (state == READ_REPLY && stream_line && axi_rvalid && !reply_good) begin
            // Preserve the scalar error behavior: return the ordinary
            // terminal word (all ones for a failed response) and let the
            // cache request subsequent words separately.
            stream_line <= 0;
        end else if (state == DONE && stream_line) begin
            stream_taken <= 1;
            if (stream_taken) stream_lane <= stream_lane + 3'd1;
        end
    end

    // System readers (CPU and DMA) share the same physical main RAM. Keep
    // the full beat across unrelated texture, scanout and loader traffic.
    logic ram_line_valid;
    logic [23:5] ram_line_tag;
    logic [7:0][31:0] ram_line;
    wire ram_line_hit = ram_line_valid && ram_line_tag == sys_address[23:5];
    always_ff @(posedge clk) begin
        if (reset)
            ram_line_valid <= 0;
        else if (port_grant && selected_write && word_address[24] &&
                 (loader_valid || grant_system) && word_address[23:5] == ram_line_tag)
            ram_line_valid <= 0;
        else if (state == READ_REPLY && axi_rvalid && axi_rlast && axi_rresp == 0 &&
                 !fault && captured_address[24] && system_owner) begin
            ram_line <= axi_rdata;
            ram_line_tag <= captured_address[23:5];
            ram_line_valid <= 1;
        end
    end

    // One physical port serves one operation per clock. The 256 indexed
    // entries hold VRAM; row 256 holds uncached AXI replies. The read port
    // provides the full texture line and the selected word from the same RAM.
    (* ramstyle = "M20K" *) logic [266:0] video_lines [0:511];
    // Read errors return all ones. This initialized row is never written,
    // including during the post-reset tag scrub. Keeping the pattern in RAM
    // avoids steering 256 write-data bits on every successful read reply.
    initial video_lines[257] = '1;
    logic [266:0] video_q;
    logic [7:0] scrub_index;
    logic cache_ready, lookup_issued, reply_fetch, reply_cached, reply_error, return_line;
    logic [2:0] return_lane;
    logic [31:0] direct_rdata;
    wire line_lookup = port_grant && cache_ready && !loader_valid &&
                       !grant_wave && !grant_system && valid && !write && !framebuffer_write;
    wire reply_store = state == READ_REPLY && axi_rvalid;
    wire reply_good = axi_rlast && axi_rresp == 0;
    wire cache_fill = vram_owner && cache_ready && memory_ready && !fault && axi_rlast && axi_rresp == 0;
    wire word_invalidate = port_grant && selected_write &&
                           word_address[24:23] == 0 &&
                           (loader_valid || (!grant_wave && !grant_system && valid && !framebuffer_write));
    wire row_invalidate = state == WRITE_BEAT && burst && w_pending && axi_wready;
    // Ordinary writes (including loader aliases) are observed before AXI
    // launch; framebuffer rows report each accepted physical beat.
    always_ff @(posedge clk) begin
        region_snoop <= !reset && (word_invalidate || row_invalidate);
        if (word_invalidate)
            region_snoop_line <= word_address[22:5];
        else if (row_invalidate)
            region_snoop_line <= {row_group[21:6], send_beat};
    end
    wire scrub_write = !reset && memory_ready && !cache_ready && !reply_store && !reply_fetch;
    wire line_store = (reply_store && reply_good) || scrub_write || (cache_ready && (word_invalidate || row_invalidate));

    // Clear tags one entry per available memory cycle. Reads continue via the
    // reply row. Incoming stores and rows may complete while all hits are disabled.
    always_ff @(posedge clk) begin
        if (reset || !memory_ready) begin
            cache_ready <= 0;
            scrub_index <= 0;
        end else if (scrub_write) begin
            scrub_index <= scrub_index + 1'b1;
            if (&scrub_index) cache_ready <= 1;
        end
    end

    wire [8:0] line_address = reply_store ? (cache_fill ? {1'b0, captured_address[12:5]} : 9'd256) :
                              reply_fetch ? (reply_cached ? {1'b0, captured_address[12:5]} : {8'd128,reply_error}) :
                              scrub_write ? {1'b0, scrub_index} :
                              word_invalidate ? {1'b0, word_address[12:5]} :
                              row_invalidate ? {1'b0, row_group[11:6], send_beat} :
                                               {1'b0, vram_word[12:5]};
    always_ff @(posedge clk) begin
        if (line_store)
            video_lines[line_address] <= {reply_store && cache_fill, captured_address[22:13], axi_rdata};
        else if (line_lookup || reply_fetch)
            video_q <= video_lines[line_address];
    end
    assign read_line = video_q[255:0];
    // The existing LPDDR4 reply row and authoritative RAM line stay held
    // while DONE streams. No other owner can change either cached payload.
    wire [2:0] reply_lane = stream_reply ? stream_lane : return_lane;
    assign rdata = return_line ? read_line[{reply_lane, 5'b0}+:32] :
                   stream_reply ? ram_line[stream_lane] : direct_rdata;
    assign video_hit = vram_owner && lookup_issued && cache_ready && memory_ready &&
                       video_q[266] && video_q[265:256] == captured_address[22:13];

    always_ff @(posedge clk) begin
        if (reset) begin
            lookup_issued <= 0;
            reply_fetch <= 0;
        end else begin
            if (state == IDLE)
                lookup_issued <= line_lookup;
            if (reply_store && axi_rlast) begin
                reply_fetch <= 1;
                reply_cached <= cache_fill;
                reply_error <= !reply_good;
            end else if (reply_fetch)
                reply_fetch <= 0;
        end
    end

    // Keep hot ARM code and its command/data lines resident together. A read
    // hit retires on a separate path without taking a shared AXI owner slot.
    // The AICA port holds its address until ready, and writes stay ordered
    // through the shared arbiter rather than updating the cache speculatively.
    (* ramstyle = "M20K" *) logic [267:0] wave_lines [0:15];
    logic [267:0] wave_line_q;
    logic [15:0] wave_valid_lines;
    logic wave_looked_up, wave_line_valid_q;
    wire [3:0] wave_index = wave_word[8:5];
    wire [3:0] fill_index = captured_address[8:5];
    wire loader_writes_wave = loader_started && loader_write && loader_word[24:21] == 4'b0110;
    wire wave_lookup = wave_valid && !wave_write && !wave_looked_up && !loader_valid;
    wire wave_refill = state == READ_REPLY && axi_rvalid && axi_rlast && axi_rresp == 0 &&
                       !fault && wave_owner;
    assign wave_cache_hit = wave_line_valid_q && wave_line_q[267:256] == wave_word[20:9];
    assign wave_request = wave_valid && (wave_write || (wave_looked_up && !wave_cache_hit));
    assign wave_fast_ready = !reset && memory_ready && wave_valid && !wave_write && wave_looked_up &&
                             wave_cache_hit && !loader_valid;
    assign wave_rdata = wave_fast_ready ? wave_line_q[{1'b0, wave_word[4:2], 5'b0}+:32] : rdata;

    always_ff @(posedge clk) begin
        if (wave_lookup) begin
            wave_line_q <= wave_lines[wave_index];
            wave_line_valid_q <= wave_valid_lines[wave_index];
        end
        if (wave_refill)
            wave_lines[fill_index] <= {captured_address[20:9], axi_rdata};
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            wave_valid_lines <= 0;
            wave_looked_up <= 0;
        end else begin
            if (!wave_valid || wave_ready || loader_writes_wave)
                wave_looked_up <= 0;
            else if (wave_lookup)
                wave_looked_up <= 1;
            if (loader_writes_wave)
                wave_valid_lines[loader_word[8:5]] <= 0;
            else if (port_grant && !loader_valid && grant_wave && wave_write)
                wave_valid_lines[wave_index] <= 0;
            else if (wave_refill)
                wave_valid_lines[fill_index] <= 1;
        end
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            system_owner <= 0;
            vram_owner <= 0;
            loader_owner <= 0;
            wave_owner <= 0;
            last_system <= 0;
            last_wave <= 0;
            fault <= 0;
            burst <= 0;
            split_row <= 0;
            return_line <= 0;
        end else begin
            case (state)
                IDLE: if (memory_ready && drain_prefix) begin
                    // The preceding word already received its local handshake.
                    // The pending external requester receives no ready until
                    // its own grant after this masked write response.
                    system_owner <= 0;
                    vram_owner <= 0;
                    loader_owner <= 0;
                    wave_owner <= 0;
                    aw_pending <= 1;
                    w_pending <= 1;
                    state <= WRITE_BEAT;
                end else if ((valid || system_request || wave_request || loader_valid) && memory_ready) begin
                    if (!loader_valid && !grant_wave) last_system <= grant_system;
                    if (!loader_valid) last_wave <= grant_wave;
                    system_owner <= !loader_valid && grant_system;
                    vram_owner <= !loader_valid && !grant_wave && !grant_system;
                    loader_owner <= loader_valid;
                    wave_owner <= !loader_valid && grant_wave;
                    programming <= 0;
                    erasing <= 0;
                    if (row_grant) begin
                        {trim_end,trim_start} <= mask[1:0];
                        row_group <= address[22:6];
                        first_lane <= address[5:1];
                        split_row <= framebuffer_last_lane < address[5:1];
                        last_lane <= framebuffer_last_lane < address[5:1] ? 5'd31 : framebuffer_last_lane;
                        state <= ROW_START;
                    end else if (!loader_valid && grant_system && sys_flash && selected_write) begin
                        captured_address <= word_address;
                        state <= DONE;
                        if (flash_program) begin
                            programming <= 1;
                            program_data <= sys_wdata;
                            axi_wstrb <= {28'b0, sys_mask} << {word_address[4:2], 2'b0};
                            state <= READ_ADDR;
                        end else if (flash_erase) begin
                            erasing <= 1;
                            erase_end <= last_line;
                            captured_address <= {word_address[24:17], first_line, 3'b0};
                            axi_wstrb <= '1;
                            axi_wdata <= '1;
                            aw_pending <= 1;
                            w_pending <= 1;
                            state <= WRITE_BEAT;
                        end
                    end else if (!loader_valid && grant_system && sys_flash && flash_id) begin
                        return_line <= 0;
                        direct_rdata <= {8'h00, 7'b0, sys_address[16:13] == 4'hd, 16'hb004};
                        state <= DONE;
                    end else if (!loader_valid && !grant_wave &&
                                 ((!grant_system && (address[23] || !(address[28:24] inside {5'h04, 5'h05}) || address[1:0] != 0)) ||
                                  (grant_system && (sys_address[1:0] != 0 || (selected_write && !sys_ram))))) begin
                        return_line <= 0;
                        direct_rdata <= '1;
                        state <= DONE;
                    end else begin
                        captured_address <= word_address;
                        if (gather_word) begin
                            // Reuse the outgoing AXI payload registers. Neither
                            // address nor data may change once VALID is visible.
                            axi_wdata[sys_address[4:2] * 32 +: 32] <= sys_wdata;
                            axi_wstrb <= gather_pending ? {axi_wstrb[27:0], 4'hf} : 32'hf;
                            if (sys_address[4:2] == 3'd7) begin
                                aw_pending <= 1;
                                w_pending <= 1;
                                state <= WRITE_BEAT;
                            end else state <= DONE;
                        end else if (selected_write) begin
                            axi_wdata <= pack_grant ? beat_data(pvr_mem_pack_data) : {8{selected_data}};
                            axi_wstrb <= pack_grant ? pack_strobes :
                                         ({28'b0, selected_mask} << {word_address[4:2], 2'b0});
                            aw_pending <= 1;
                            w_pending <= 1;
                            state <= WRITE_BEAT;
                        end else if (!loader_valid && grant_system && sys_ram && ram_line_hit) begin
                            return_line <= 0;
                            direct_rdata <= ram_line[sys_address[4:2]];
                            state <= DONE;
                        end else begin
                            state <= READ_ADDR;
                        end
                    end
                end
                ROW_START: begin
                    captured_address <= {2'b0, row_group[21:6], first_beat, 3'b0};
                    burst <= 1;
                    send_beat <= first_beat;
                    axi_wdata <= beat_data(framebuffer_row_beat);
                    axi_wstrb <= beat_mask(first_beat);
                    aw_pending <= 1;
                    w_pending <= 1;
                    state <= WRITE_BEAT;
                end
                WRITE_BEAT: begin
                    if (axi_awready)
                        aw_pending <= 0;
                    if (axi_wready && w_pending) begin
                        if (axi_wlast)
                            w_pending <= 0;
                        else begin
                            send_beat <= send_beat + 1'b1;
                            axi_wdata <= beat_data(framebuffer_row_beat);
                            axi_wstrb <= beat_mask(send_beat + 1'b1);
                        end
                    end
                    if ((!aw_pending || axi_awready) && (!w_pending || (axi_wready && axi_wlast)))
                        state <= WRITE_REPLY;
                end
                WRITE_REPLY: if (axi_bvalid) begin
                    fault <= fault || axi_bresp != 0;
                    if (burst) begin
                        burst <= 0;
                        if (split_row) begin
                            row_group <= row_group + 1'b1;
                            first_lane <= 0;
                            trim_start <= 0;
                            last_lane <= framebuffer_last_lane;
                            split_row <= 0;
                            state <= ROW_START;
                        end else state <= DONE;
                    end else if (erasing && captured_address[16:5] != erase_end && axi_bresp == 0) begin
                        // Chip erase skips the factory-protected 8 KiB sector.
                        captured_address[16:5] <= captured_address[16:5] == 12'hcff ?
                                                  12'he00 : captured_address[16:5] + 1'b1;
                        aw_pending <= 1;
                        w_pending <= 1;
                        state <= WRITE_BEAT;
                    end else state <= DONE;
                end
                READ_ADDR: if (video_hit)
                    state <= READ_WORD;
                else if (axi_arready)
                    state <= READ_REPLY;
                READ_REPLY: if (axi_rvalid) begin
                    if (axi_rresp != 0 || !axi_rlast)
                        fault <= 1;
                    if (axi_rlast)
                        state <= READ_WORD;
                end
                READ_WORD: begin
                    if (programming) begin
                        if (fault)
                            state <= DONE;
                        else if (!reply_fetch) begin
                            axi_wdata <= {8{program_data & read_line[{captured_address[4:2], 5'b0}+:32]}};
                            aw_pending <= 1;
                            w_pending <= 1;
                            state <= WRITE_BEAT;
                        end
                    end else begin
                        return_lane <= captured_address[4:2];
                        return_line <= 1;
                        state <= DONE;
                    end
                end
                DONE: if (!stream_line || (stream_taken && stream_lane == 3'd7))
                    state <= IDLE;
                default: state <= IDLE;
            endcase
        end
    end
`ifdef FES_DC_GAPC_DIAGNOSTIC
    // Diagnostic only. Owner comes from the registered SH7091 SEND mux,
    // never from live AXI traffic/address alone. Refill observations share clk.
    localparam logic [2:0] WM_IDLE=0, WM_GRANT=1, WM_ADDR=2, WM_WDATA=3,
                           WM_FIRST=4, WM_WIDE_TAIL=5, WM_FIRST_WORD=6, WM_TAIL=7;
    logic wm_active, wm_write, wm_addr_seen, wm_last_w_seen;
    logic wm_first_seen, wm_wide_done, wm_word_seen, wm_poison;
    wire wm_offer = sys_valid && sys_ram && sys_cpu_owner;
    wire wm_grant = !reset && port_grant && !loader_valid && grant_system && wm_offer;
    wire wm_aw = wm_active && axi_awvalid && axi_awready;
    wire wm_ar = wm_active && axi_arvalid && axi_arready;
    wire wm_last_w = wm_active && axi_wready && axi_wvalid && axi_wlast;
    // A drained prefix has already completed its last local word. Retain
    // that word's tag for an error even if DMA now owns the waiting offer.
`ifdef FES_DC_WRAM_WRITE_GATHER
    wire wm_owner = wm_active || victim_error;
`else
    wire wm_owner = wm_active;
`endif
    wire wm_b = wm_owner && axi_bvalid && axi_bready;
    wire wm_r = wm_active && axi_rvalid && axi_rready;
    wire wm_read_word = wm_active && !wm_write && sys_rvalid;
    wire wm_done = (wm_read_word && sys_r_last) || (wm_active && wm_write && sys_ready);
    wire wm_bad = (wm_active && (wm_poison || !memory_ready)) ||
                  (wm_grant && sys_address[1:0]!=0) ||
                  (wm_r && (axi_rresp!=0 || !axi_rlast)) || (wm_b && axi_bresp!=0);
    // In the normal WRAM adapter a read is one physical AXI beat, then
    // either one or eight logical words. Non-last wide R is already a
    // functional error in this adapter. Preserve it as a trace invalidation.
    // The direction qualifies accepted AR/AW and first R/B record bits.
    assign trace_wram_write = !reset && (wm_owner ? wm_write : wm_offer && |sys_mask);
    assign trace_wram_events = reset ? 7'd0 :
          {wm_bad, wm_done, wm_read_word, wm_b || (wm_r && !wm_first_seen),
           wm_last_w, wm_aw || wm_ar, wm_grant};
    always_comb begin
        trace_wram_phase = WM_IDLE;
        if (!reset && !wm_bad) begin
            if (wm_grant)
                trace_wram_phase = !selected_write && ram_line_hit ? WM_FIRST_WORD : WM_ADDR;
            else if (!wm_active && wm_offer)
                trace_wram_phase = WM_GRANT;
            else if (wm_active && !wm_done) begin
                if (wm_write) begin
                    if (!(wm_addr_seen || wm_aw)) trace_wram_phase = WM_ADDR;
                    else if (!(wm_last_w_seen || wm_last_w)) trace_wram_phase = WM_WDATA;
                    else if (!(wm_first_seen || wm_b)) trace_wram_phase = WM_FIRST;
                    else trace_wram_phase = WM_FIRST_WORD;
                end else if (wm_word_seen || wm_read_word) trace_wram_phase = WM_TAIL;
                else if (wm_wide_done || (wm_r && axi_rlast)) trace_wram_phase = WM_FIRST_WORD;
                else if (!(wm_addr_seen || wm_ar)) trace_wram_phase = WM_ADDR;
                else if (wm_first_seen || wm_r) trace_wram_phase = WM_WIDE_TAIL;
                else trace_wram_phase = WM_FIRST;
            end
        end
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            {wm_active,wm_write,wm_addr_seen,wm_last_w_seen,wm_first_seen,wm_wide_done,wm_word_seen,wm_poison} <= '0;
        end else if (wm_grant) begin
            wm_active <= 1;
            wm_poison <= wm_bad;
            wm_write <= selected_write;
            wm_wide_done <= !selected_write && ram_line_hit;
            {wm_addr_seen,wm_last_w_seen,wm_first_seen,wm_word_seen} <= '0;
        end else if (wm_active) begin
            wm_poison <= wm_bad;
            if (wm_done) wm_active <= 0;
            if (wm_ar || wm_aw) wm_addr_seen <= 1;
            if (wm_last_w) wm_last_w_seen <= 1;
            if (wm_r || wm_b) wm_first_seen <= 1;
            if (wm_r && axi_rlast) wm_wide_done <= 1;
            if (wm_read_word) wm_word_seen <= 1;
        end
    end
`endif
endmodule
