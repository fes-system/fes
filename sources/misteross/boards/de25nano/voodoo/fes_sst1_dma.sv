// SPDX-License-Identifier: GPL-2.0-or-later
// The command store occupies bytes [64 MiB,128 MiB) of the granted 256 MiB
// HPS window. In application mode the setup stream ends before a fixed
// 128-byte header at 96 MiB - 128, followed by 32 MiB of guest RAM.
// After setup only the posting FIFO can reach [128 MiB,130 MiB).
// Guest addresses remain confined to the command store.
module fes_sst1_dma (
    input  wire clk, reset, grant_valid,
    input  wire [31:0] grant_base,
    input  wire enable, start,
    input  wire [23:0] records,
    output wire idle, fault, valid,
    output wire [63:0] word,
    input  wire ready,

    input wire cpu_request, cpu_store,
    input wire [20:0] cpu_line,
    input wire [255:0] cpu_payload,
    output wire cpu_ack,
    output wire [255:0] cpu_reply,

    input wire app_run, posted_valid,
    input wire [56:0] posted_word,
    output wire posted_ready, app_valid,
    output wire [56:0] app_word,
    input wire app_ready,

    // The existing guarded capture writer has priority between bursts.
    input  wire [31:0] capture_address,
    input  wire [7:0] capture_burstcount,
    input  wire [15:0] capture_byteenable,
    input  wire [127:0] capture_writedata,
    input  wire capture_write,
    output wire capture_waitrequest, capture_response,

    output wire [31:0] win_address,
    output wire [7:0] win_burstcount,
    output wire [15:0] win_byteenable,
    output wire [127:0] win_writedata,
    output wire win_read, win_write,
    input  wire win_waitrequest, win_readdatavalid, win_writeresponsevalid,
    input  wire [127:0] win_readdata,
    input  wire [1:0] win_response
);
    typedef enum logic [3:0] {IDLE, SEEK, OFFER, RECEIVE, SEND, PRIME, CPU_HIT, CPU_OFFER, CPU_READ,
                              CPU_WRITE, CPU_RESPONSE, RING_OFFER, RING_READ, RING_WRITE,
                              RING_RESPONSE} state_t;
    state_t state;
    logic [7:0] write_left;
    logic [23:0] remaining;
    logic [16:0] block_index;
    logic [31:0] address;
    logic [5:0] beats;
    logic [4:0] put;
    logic [5:0] get;
    logic cancelled;
    logic second;
    logic [127:0] lower;
    logic [4:0] outstanding, older;
    // The setup DMA has drained before the first CPU request. Reuse
    // its 512 bytes as a read-ahead buffer for the 32 MiB guest only.
    // Header reads and dirty evictions remain single 32-byte lines.
    logic [15:0] present;
    (* ramstyle = "MLAB, no_rw_check" *) logic [15:0] tags [16];
    logic [19:0] fetch_line;
    logic [2:0] lines_left;
    logic demand, keep;

    wire ring_read = state == RING_OFFER;
    wire ring_write = state == RING_WRITE;
    wire ring_want_read, ring_want_write;
    wire [11:0] ring_block;
    logic [4:0] ring_beat;
    wire [113:0] ring_payload;
    wire ring_sent = ring_write && !win_waitrequest && &ring_beat;
    wire ring_reply = win_writeresponsevalid && older == 0 &&
                      (state == RING_RESPONSE || ring_sent);
    wire ring_data = win_readdatavalid &&
                     (state == RING_READ || (ring_read && !win_waitrequest));

    // Never preempt a stalled writer, or a gap inside a write burst.
    // Once offered, a read must survive waitrequest even across hold.
    wire cpu_write = state == CPU_WRITE;
    assign win_read = state == OFFER || state == CPU_OFFER || ring_read;
    wire owned = win_read || cpu_write || ring_write;
    assign win_write = cpu_write || ring_write || (capture_write && !win_read);
    assign capture_waitrequest = win_waitrequest || owned;
    assign win_address = owned ? address : capture_address;
    assign win_burstcount = ring_read || ring_write ? 8'd32 :
                            state == OFFER ? {2'd0,beats} :
                            state == CPU_OFFER ? {4'd0,lines_left,1'b0} :
                            cpu_write ? 8'd2 : capture_burstcount;
    assign win_byteenable = owned ? 16'hffff : capture_byteenable;
    assign win_writedata = ring_write ? {14'b0,ring_payload} :
                           cpu_write ? (second ? cpu_payload[255:128] : cpu_payload[127:0]) :
                                      capture_writedata;
    // At most one eviction or queue burst in addition to the 12
    // capture writes. Route responses in order, even when capture
    // resumes immediately after the last beat.
    wire capture_beat = capture_write && !capture_waitrequest;
    wire [7:0] left = write_left == 0 ? capture_burstcount : write_left;
    wire evicted = cpu_write && second && !win_waitrequest;
    wire write_reply = win_writeresponsevalid && older == 0 &&
                       (state == CPU_RESPONSE || evicted);
    assign capture_response = win_writeresponsevalid && !write_reply && !ring_reply;
    always_ff @(posedge clk) begin
        if (reset) begin
            write_left <= 0;
            outstanding <= 0;
        end else begin
            if (capture_beat) write_left <= left - 1'b1;
            outstanding <= outstanding + {4'd0,capture_beat && left == 1} - {4'd0,capture_response};
        end
        if (state == IDLE) older <= outstanding - {4'd0,capture_response};
        else if (capture_response && older != 0) older <= older - 1'b1;
    end

    // The control block only grants whole 4 KiB pages. Like capture,
    // consume just the 20 page bits of its synchronized base. The low
    // bits of the bus address belong entirely to the local block index.
    wire [19:0] page = grant_base[31:12] + {6'd1,block_index[16:3]};
    wire unused_base = ^grant_base[11:0];
    wire live = grant_valid && enable;
    // Separate page addition keeps the whole 512-byte block within
    // the grant, including when its base is only 4 KiB aligned.
    wire [19:0] ring_page = grant_base[31:12] + {11'd64,ring_block[11:3]};
    wire ring_start = app_run && live && !start && !reset && !cpu_request &&
                      !capture_write && write_left == 0 && (ring_want_read || ring_want_write);
    fes_ia32_ring ring (
        .clk,.reset,.run(app_run && live && !fault),
        .in_valid(posted_valid),.in_word(posted_word),.in_ready(posted_ready),
        .out_valid(app_valid),.out_word(app_word),.out_ready(app_ready),
        .want_read(ring_want_read),.want_write(ring_want_write),.block(ring_block),
        .beat(ring_beat),.writing(ring_write),.written(ring_reply),
        .received(ring_data),.payload(ring_payload),.reply(win_readdata[113:0])
    );
    wire accept = state == OFFER && !win_waitrequest;
    wire returning = win_readdatavalid && (state == RECEIVE || accept);
    wire receiving = win_readdatavalid &&
                     (state == CPU_READ || (state == CPU_OFFER && !win_waitrequest));
    wire [19:0] cpu_page = grant_base[31:12] + {6'd1,cpu_line[20:7]};
    wire bad_line = !cpu_line[20] && (cpu_store || !(&cpu_line[19:2]));
    wire serve = state == IDLE && cpu_request && live && !start && !reset &&
                 !bad_line && !capture_write && write_left == 0;
    wire [3:0] slot = cpu_line[3:0];
    wire match = present[slot] && tags[slot] == cpu_line[19:4];
    wire hit = serve && cpu_line[20] && !cpu_store && match;
    // Stop at the page boundary, including the final guest page.
    wire [2:0] lines = !cpu_line[20] ? 3'd1 : &cpu_line[6:2] ?
                       3'd4 - {1'b0,cpu_line[1:0]} : 3'd4;
    wire cached = state == CPU_HIT && cpu_request && live && !start && !reset;
    assign cpu_ack = cached || write_reply || (receiving && demand && second);
    assign idle = state == IDLE;
    assign fault = ((returning || receiving || write_reply || ring_reply || ring_data) && win_response != 0) ||
                   (!idle && !grant_valid) || (cpu_request && live && bad_line);
    assign valid = state == SEND && live;
    wire save = receiving && keep && live && !fault;
    wire [3:0] fill_slot = returning ? put[4:1] : fetch_line[3:0];
    wire upper = returning ? put[0] : second;
    // PRIME reads word zero after the final beat, including a one-beat
    // block. On a stall keep reading the current line. Only a handshake
    // at its fourth word requests the next line.
    wire advance = state == SEND && ready && &get[1:0];
    wire [3:0] next_line = get[5:2] + {3'd0,advance};
    wire [3:0] read_slot = state == IDLE ? slot : next_line;
    // A four-bit address register serves both halves of a 256-bit line.
    (* preserve, dont_merge *) logic [3:0] delayed;
    always_ff @(posedge clk) delayed <= read_slot;
    wire [127:0] halves [2];
    // Only PRIME, SEND and an IDLE hit request data that will be
    // consumed. None of those cycles writes the array.
    for (genvar n=0; n<2; n++) begin : g_half
        (* ramstyle = "MLAB, no_rw_check" *) logic [127:0] buffer [16];
        always_ff @(posedge clk)
            if ((returning || save) && upper == n[0]) buffer[fill_slot] <= win_readdata;
        assign halves[n] = buffer[delayed];
    end
    wire [127:0] pair = halves[get[1]];
    assign cpu_reply = cached ? {halves[1],halves[0]} : {win_readdata,lower};
    always_ff @(posedge clk) begin
        if (reset || !live || start || fault) begin
            present <= 0;
            keep <= 0;
        end else begin
            if (serve) begin
                keep <= cpu_line[20] && !cpu_store;
                if (cpu_store && match) present[slot] <= 0;
            end
            // No other owner can probe while a burst is draining.
            if (save && second) present[fill_slot] <= 1;
        end
        if (save && second) tags[fill_slot] <= fetch_line[19:4];
    end
    assign word = get[0] ? pair[127:64] : pair[63:0];

    // Each block starts on a 512-byte boundary, so even the last rounded
    // pair fits in the same 4 KiB page. Never deliver its padding record.
    always_ff @(posedge clk) begin
        case (state)
            IDLE: if (start && live && records != 0 && records <= 24'h800000) begin
                remaining <= records;
                block_index <= 0;
                state <= SEEK;
            end else if (hit) state <= CPU_HIT;
            else if (serve) begin
                lines_left <= lines;
                fetch_line <= cpu_line[19:0];
                demand <= 1;
                address <= {cpu_page,cpu_line[6:0],5'd0};
                second <= 0;
                state <= cpu_store ? CPU_WRITE : CPU_OFFER;
            end else if (ring_start) begin
                ring_beat <= 0;
                address <= {ring_page,ring_block[2:0],9'b0};
                state <= ring_want_read ? RING_OFFER : RING_WRITE;
            end
            RING_OFFER,RING_READ: begin
                if (!win_waitrequest) state <= RING_READ;
                if (ring_data) begin
                    ring_beat <= ring_beat + 1'b1;
                    if (&ring_beat) state <= IDLE;
                end
            end
            RING_WRITE: if (!win_waitrequest) begin
                ring_beat <= ring_beat + 1'b1;
                if (&ring_beat) state <= ring_reply ? IDLE : RING_RESPONSE;
            end
            RING_RESPONSE: if (ring_reply) state <= IDLE;
            CPU_HIT: state <= IDLE;
            PRIME: state <= live ? SEND : IDLE;
            CPU_OFFER,CPU_READ: begin
                if (!win_waitrequest) state <= CPU_READ;
                if (receiving) begin
                    // Acknowledge the first line as soon as both halves
                    // arrive. The tail uses only registered request state.
                    second <= !second;
                    if (second) begin
                        demand <= 0;
                        fetch_line <= fetch_line + 1'b1;
                        lines_left <= lines_left - 1'b1;
                        if (lines_left == 1) state <= IDLE;
                    end else lower <= win_readdata;
                end
            end
            CPU_WRITE: if (!win_waitrequest) begin
                if (second) state <= write_reply ? IDLE : CPU_RESPONSE;
                else second <= 1;
            end
            CPU_RESPONSE: if (write_reply) state <= IDLE;
            SEEK: begin
                if (!live) state <= IDLE;
                else if (!capture_write && write_left == 0) begin
                    address <= {page,block_index[2:0],9'd0};
                    beats <= remaining >= 64 ? 6'd32 : remaining[6:1] + {5'd0,remaining[0]};
                    put <= 0;
                    get <= 0;
                    cancelled <= 0;
                    state <= OFFER;
                end
            end
            OFFER, RECEIVE: begin
                if (!live || fault) cancelled <= 1;
                if (accept) state <= RECEIVE;
                if (returning) begin
                    put <= put + 1'b1;
                    if ({1'b0,put} + 1'b1 == beats)
                        state <= cancelled || !live || fault ? IDLE : PRIME;
                end
            end
            SEND: begin
                if (!live) state <= IDLE;
                else if (ready) begin
                    remaining <= remaining - 1'b1;
                    get <= get + 1'b1;
                    if (remaining == 1) state <= IDLE;
                    else if (&get) begin
                        block_index <= block_index + 1'b1;
                        state <= SEEK;
                    end
                end
            end
            default: state <= IDLE;
        endcase
        // Reset only the FSM. The indices are initialized at each offer,
        // before any response or FIFO push. Do not gate their enables
        // with board reset. A soft hold still drains through RECEIVE.
        if (reset) state <= IDLE;
    end
    // synthesis translate_off
    always_ff @(posedge clk) if (!reset) begin
        if (ring_read || ring_write) begin
            assert (!cpu_ack && !capture_beat);
            assert (address[8:0] == 0 && win_burstcount == 32);
            assert (address >= grant_base+32'h08000000 && address-grant_base < 32'h08200000);
        end
        if (receiving) assert (lines_left >= 1 && lines_left <= 4);
        if (valid) assert (delayed == get[5:2]);
        if (cached) assert (delayed == slot && match && !cpu_store);
        if (valid || hit || state == PRIME) assert (!returning && !save);
        if (save) assert (fetch_line[19:7] == address[24:12] - grant_base[24:12]);
        if (hit) assert (!owned && !receiving && !returning && !bad_line);
        if (state == CPU_OFFER)
            assert ({1'b0,address[11:0]} + {5'b0,lines_left,5'b0} <= 4096);
    end
    // synthesis translate_on
endmodule
