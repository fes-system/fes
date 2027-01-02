// SPDX-License-Identifier: GPL-3.0-or-later
// Boot a flat protected-mode guest after the final setup swap. The host
// supplies RAM and a register checkpoint once. There is no instruction,
// branch, MMIO or timing trace input to this block.
module fes_ia32_host #(
    parameter integer HZ = 125000000
) (
    input wire clk, cpu_clk, reset, run,
    output wire idle,
    input wire [31:0] status,
    input wire delivered, delivered_swap,
    output wire cpu_request, cpu_store,
    output wire [20:0] cpu_line,
    output wire [255:0] cpu_payload,
    input wire cpu_ack,
    input wire [255:0] cpu_reply,
    output wire valid,
    output wire [56:0] word,
    input wire ready
);
    typedef enum logic [2:0] {HEADER, CHECK, START, EXECUTE, TRAP, STOP} stage_t;
    stage_t stage;
    logic [1:0] index;
    logic [31:0][31:0] header;
    wire booting = stage == HEADER;
    wire cpu_reset, ack, store, request, bar_read;
    wire [19:0] block;
    wire [255:0] payload, reply;
    // A BAR read is mutually exclusive with cache writeback. Send
    // the posting position in its unused data field, through the same
    // held request bundle. Neither counter advances during the read.
    wire [31:0] position;
    fes_ia32_link link (
        .clk,.cpu_clk,.reset,.run,.idle,.status,.delivered,.delivered_swap,
        .cpu_request,.cpu_store,.cpu_line,.cpu_payload,.cpu_ack,.cpu_reply,
        .cpu_reset,.request(booting || request),.store(!booting && store),.bar_read,
        .address(booting ? {1'b0,18'h3ffff,index} : {1'b1,block}),
        .data({payload[255:32],bar_read ? position : payload[31:0]}),.done(ack),.result(reply)
    );

    wire [31:0] pc, bar_data;
    wire [23:0] bar_addr;
    wire [7:0] fault;
    wire posted, bar_ready, stop_after_post, retire, retire_pair, fetched, memory_miss, waiting_fp, waiting_bus;
    wire [24:0] text_lo = header[13][24:0], text_hi = header[14][24:0];
    wire [24:0] clock_addr = header[15][24:0];
    wire [12:0] frames = header[17][12:0];
    wire unlocked = header[18][0];
    wire bad_header = header[0] != 32'h32335846 || header[3][31:16] != 0 ||
        |header[13][31:25] || |header[14][31:25] || |header[15][31:25] ||
        header[1] < header[13] || header[1] >= header[14] || text_hi > 25'h1ffffe0 ||
        clock_addr[1:0] != 0 || (clock_addr < text_hi && clock_addr+25'd3 >= text_lo) ||
        header[17] == 0 || header[17] > 4096 || header[18] > 1 || |header[31:19];
    logic [31:0] ticks, phase;
    fes_ia32 processor (
        .clk(cpu_clk),.reset(cpu_reset),.start(stage == START),
        .entry(header[1]),.initial_flags(header[2]),.initial_regs(header[11:4]),
        .initial_control(header[12][15:0]),.initial_status(header[12][31:16]),
        .data_selector(header[3][15:0]),.text_lo,.text_hi,.clock_addr,.clock_value(ticks),
        .stop_after_post,.request,.store,.block,.payload,
        .ack(ack && !booting && !bar_read),.reply,
        .posted,.bar_addr,.bar_data,.bar_ready,.bar_read,.bar_done(ack && bar_read),
        .bar_status(reply[31:0]),.pc,.fault,.running(),.retire,.retire_pair,.fetched,.memory_miss,
        .waiting_fp,.waiting_bus,.debug_regs(),.debug_flags()
    );

    // A swap travels behind its snapshot, in the same FIFO. The tag and
    // snapshot are stripped before the SST-1 parser. A stopped processor
    // still drains its final packet. No host acknowledgement paces a frame.
    logic [31:0] elapsed, instructions, decodes, misses, fp, bus, blocked, writes;
    logic [31:0] hash_a, hash_b;
    logic [12:0] number;
    assign position = {number,writes[18:0]};
    logic [3:0] packet;
    logic [383:0] sample;
    logic [55:0] saved;
    wire space;
    wire swap = bar_addr[23:22] == 0 && (bar_addr[13:10] == 0 || bar_addr[10]) &&
                bar_addr[9:0] == 10'h128;
    assign bar_ready = stage == EXECUTE && packet == 0 && space;
    wire accepted = posted && bar_ready;
    wire completed = accepted && swap;
    assign stop_after_post = swap && number + 13'd1 == frames;
    wire last = number == frames;
    wire [31:0] next_a = {hash_a[26:0],hash_a[31:27]} ^ bar_data ^ {8'b0,bar_addr};
    wire [31:0] next_b = {hash_b[20:0],hash_b[31:21]} +
                         (bar_data ^ {bar_addr[15:0],8'b0,bar_addr[23:16]});
    wire send_error = stage == TRAP && packet == 0;
    wire push = packet != 0 || send_error || (accepted && !swap);
    // Keep short draws close to the display. Notify the downstream
    // queue when the processor used over the configured service budget.
    // Backpressure on a post cannot by itself trigger more buffering.
    localparam integer BUDGET = (HZ / 60) * 9 / 16;
    // A saturating service count excludes backpressure, just like
    // the measured CPU time minus blocked posts. Latch its class at
    // acceptance, then carry it on all twelve words of the snapshot.
    localparam integer SERVICE_BITS = $clog2(HZ/60+1);
    logic [SERVICE_BITS-1:0] service;
    logic expensive;
    always_ff @(posedge cpu_clk) begin
        if (stage == START || completed) begin
            service <= 0;
            expensive <= completed && service >= SERVICE_BITS'(BUDGET);
        end else if (stage == EXECUTE && (!posted || bar_ready) && !(&service))
            service <= service + 1'b1;
    end
    wire [56:0] data = packet > 1 ? {2'b10,expensive,21'b0,last,sample[31:0]} :
                       packet == 1 ? {1'b0,saved} :
                       send_error ? {2'b11,15'b0,fault == 0 ? 8'd10 : fault,
                                     fault == 0 ? header[1] : pc} :
                       {1'b0,bar_addr,bar_data};
    fes_ia32_fifo fifo (
        .cpu_clk,.cpu_reset,.push,.data,.space,
        .clk,.reset(!run || reset),.ready,.valid,.word
    );

    always_ff @(posedge cpu_clk) begin
        if (cpu_reset) begin
            stage <= HEADER;
            index <= 0;
            packet <= 0;
        end else begin
            case (stage)
                HEADER: if (ack) begin
                    header[8*index +: 8] <= reply;
                    if (&index) stage <= CHECK;
                    index <= index + 1'b1;
                end
                CHECK: stage <= bad_header ? TRAP : START;
                START: stage <= EXECUTE;
                EXECUTE: begin
                    if (fault != 0) stage <= TRAP;
                    if (accepted && stop_after_post) stage <= STOP;
                end
                TRAP: if (send_error && space) stage <= STOP;
                default: ;
            endcase
            if (packet != 0 && space) begin
                sample <= sample >> 32;
                packet <= packet - 1'b1;
            end
            if (completed) begin
                packet <= 13;
                saved <= {bar_addr,bar_data};
                sample <= {pc,next_b,next_a,writes+32'd1,blocked,bus,fp,misses,decodes,
                           instructions+(retire_pair ? 32'd2 : 32'd1),elapsed+32'd1,19'd0,number+13'd1};
            end
        end
        if (stage == START) begin
            elapsed <= 0;
            instructions <= 0;
            decodes <= 0;
            misses <= 0;
            fp <= 0;
            bus <= 0;
            blocked <= 0;
            writes <= 0;
            number <= 0;
            hash_a <= 0;
            hash_b <= 0;
            phase <= 0;
            ticks <= header[16] + (unlocked ? 32'd2 : 32'd0);
        end else if (stage == EXECUTE) begin
            elapsed <= elapsed + 1'b1;
            if (retire) instructions <= instructions + (retire_pair ? 32'd2 : 32'd1);
            if (fetched) decodes <= decodes + 1'b1;
            if (memory_miss) misses <= misses + 1'b1;
            if (waiting_fp) fp <= fp + 1'b1;
            if (waiting_bus) bus <= bus + 1'b1;
            if (posted && !bar_ready) blocked <= blocked + 1'b1;
            if (completed) number <= number + 1'b1;
            if (accepted) begin
                writes <= writes + 1'b1;
                hash_a <= swap ? 0 : next_a;
                hash_b <= swap ? 0 : next_b;
            end
            // Normal speed supplies 60 ticks per wall-clock second. The
            // throughput test advances two ticks at each guest swap.
            if (unlocked) begin
                if (completed) ticks <= ticks + 2;
            end else if (phase >= HZ-60) begin
                phase <= phase - (HZ-60);
                ticks <= ticks + 1'b1;
            end else phase <= phase + 60;
        end
    end
endmodule
