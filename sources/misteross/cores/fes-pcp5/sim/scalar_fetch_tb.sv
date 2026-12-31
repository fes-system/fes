// SPDX-License-Identifier: MIT
// Exercise the registered scalar packet with the production two-line fetch
// window. Choose refill timing explicitly so the linear PC stays unchanged
// as a DMA write or A20 transition makes old physical bytes unavailable.
module scalar_fetch_tb;
    logic clk, reset, a20m, store_pulse, snoop, if_ready, mem_ready, io_ready, front_block;
    logic [27:0] store_line, snoop_line, requested;
    logic [127:0] if_data, bytes;
`ifdef PCP5_HIGH_CLOCK
    logic [4:0] scalar_fetch_low;
    logic [71:0] scalar_meta_bytes;
`endif
    logic [4:0] count;
    logic [127:0] insn_head_line, insn_ahead_line;
    logic [5:0] insn_extent;
    logic insn_arriving_head, insn_arriving_ahead, insn_ahead_held;
    logic [127:0] insn_arriving_line;
    logic insn_any, insn_full, insn_locked;
    logic insn_head_match, insn_ahead_match;
    logic [4:0] insn_held_count;
    logic [31:0] pc, eip, eax, mem_addr;
    logic [15:0] port;
    logic [1:0] retired;
    logic if_valid, mem_valid, mem_fetch_hold, io_valid, io_write, stopped;
    localparam logic [31:0] TARGET = 32'h0010001e;
    localparam logic [27:0] HEAD = TARGET[31:4];
    localparam logic [27:0] AHEAD = HEAD + 1'b1;

    // Same physical translation as the AT memory boundary for the reset
    // vector and the FFFF:002E high-memory alias exercised here.
    function automatic logic [27:0] translate(input logic [27:0] line);
        if (&line[27:12]) return {16'h000f,line[11:0]};
        return {line[27:17],line[16] && !a20m,line[15:0]};
    endfunction
    wire [27:0] head_line = translate(pc[31:4]);
    wire [27:0] ahead_line = translate(pc[31:4]+28'd1);
    pcp5_fetch_window fetch (
`ifdef PCP5_HIGH_CLOCK
        .scalar_fetch_low,.scalar_meta_bytes,
`endif
        .target_valid(1'b0),.target(8'd0),
        .clk,.reset,.pc,.head(head_line),.ahead(ahead_line),.head_valid(1'b1),.ahead_valid(1'b1),
        .page_choice({ahead_line[27:8],head_line[27:8]}),.head_first(1'b1),.ahead_first(1'b0),
        .snoop,.snoop_line,.store_pulse,.store_line,.data_valid(mem_fetch_hold),.data_ready(mem_ready && mem_valid),
        .if_valid,.requested_line(requested),.lookup_line(),.if_ready,.if_data,.if_early_data(if_data),.if_early_exact(1'b1),.insn_bytes(bytes),.insn_count(count),.insn_head_line,.insn_ahead_line,.insn_extent,
        .insn_any,.insn_head_match,.insn_ahead_match,.insn_full,.insn_locked,.insn_held_count,
        .arriving_head(insn_arriving_head),.arriving_ahead(insn_arriving_ahead),
        .arriving_line(insn_arriving_line),.ahead_held(insn_ahead_held),.held_lines()
    );
    pcp5_system_exec cpu (
`ifdef PCP5_HIGH_CLOCK
        .scalar_fetch_low,.scalar_meta_bytes,
`endif
        .mem_lock(),.mem_user(),.mem_write_intent(),.mem_probe(),.mem_fetch_hold,.speculative(),
        .irq_enter(1'b0),.irq_vector(8'd0),.irq_shadow(),.x87_irq13(),.last_vector(),
        .clk,.protected_irq_enable(),.fetch_required(),.fetch_target_valid(),.fetch_target(),.reset,.pair_enable(1'b0),.fetch_addr(pc),.eip,.commit_eip(),.fetch_base(),.insn_bytes(bytes),.insn_count(count),
        .insn_head_line,.insn_ahead_line,.insn_extent,.insn_any,.insn_head_match,.insn_ahead_match,.insn_full,.insn_locked,.insn_held_count,
        .insn_arriving_head,.insn_arriving_ahead,.insn_arriving_line,.insn_ahead_held,
        .front_block,.fetch_invalidate(store_pulse || snoop),
        .mem_valid,.mem_write(),.mem_addr,.mem_wdata(),.mem_be(),.mem_span(),.mem_announce(),.mem_announce_void(),.mem_announce_write(),.mem_announce_write_intent(),.mem_announce_addr(),.mem_announce_be(),.mem_announce_pair(),.mem_announce_second(),.mem_second_wdata(),.mem_pair_done(1'b0),.mem_second_rdata(32'd0),.mem_commit(),.mem_store_busy(1'b0),.mem_store_room(1'b0),.mem_early_write(),.mem_early_intent(),.mem_early(),.mem_early_dual(),.mem_early_addr(),.mem_early_be(),.mem_early_second(),.mem_early_hit(1'b0),.mem_early_pair(1'b0),.mem_early_void(1'b0),.mem_ready,.mem_late_ready(mem_ready),.mem_fault(1'b0),
        .fetch_exception(1'b0),.fault_linear(32'd0),.fault_code(4'd0),
        .mem_rdata(32'h5678),.mem_late_rdata(32'h5678),.io_valid,.io_write,.io_port(port),.io_size(),.io_wdata(),.io_ready,.io_rdata(32'd0),
        .stopped,.flat_active(),.boundary(),.stop_reason(),.retire_count(retired),
        .debug_reg(3'd0),.debug_data(eax),.eflags(),.cs(),.cr0(),.cr3(),.cr4(),.tlb_flush()
    );

    task automatic tick;
        #2; clk=1; #2; clk=0; #1;
        if (insn_locked ? insn_held_count != count :
            (insn_any != (count != 0) || insn_full != (count == 16)))
            $fatal(1,"window extent predicates disagree with its count");
        if (cpu.matching_packet &&
            (cpu.boot_extent_enough != (cpu.boot_live_count >= cpu.boot_count) ||
             cpu.boot_extent_changed != (cpu.boot_live_count != cpu.boot_count)))
            $fatal(1,"scalar extent predicates disagree with the previous admission");
    endtask

    task automatic fill(input logic [27:0] line, input logic [127:0] data);
        for (int n=0; n<12 && (!if_valid || requested != line); n++) tick();
        if (!if_valid || requested != line) $fatal(1,"expected refill %h at %h, got %h",line,pc,requested);
        if_ready=1; if_data=data; tick(); if_ready=0; #1;
    endtask

    // A store completes on the clock its line reaches the window. The
    // window does not keep that line and does not offer it to the packet.
    task automatic written_on_arrival(input logic [27:0] line, input logic [4:0] held);
        for (int n=0; n<12 && (!if_valid || requested != line); n++) tick();
        if_ready=1; if_data='1; store_line=line; store_pulse=1; #1;
        if (!if_valid || requested != line || insn_arriving_head || insn_arriving_ahead)
            $fatal(1,"line %h written as it arrived was offered to the packet",line);
        tick(); if_ready=0; store_pulse=0; #1;
        if (count != held || pc != TARGET || retired != 0) $fatal(1,"line %h written as it arrived was kept",line);
    endtask

    task automatic start_at_boundary;
        if_ready=0; io_ready=0; mem_ready=0; a20m=0; snoop=0; store_pulse=0; front_block=0;
        reset=1; tick(); reset=0; #1;
        // Reset alias at FFFF:FFF0, far jump to FFFF:002E.
        fill(28'hffff,128'hffff002eea);
        for (int n=0; n<12 && pc!=TARGET; n++) tick();
        if (pc != TARGET || count != 0) $fatal(1,"far jump did not reach line boundary");
    endtask

    task automatic expect_result(input logic [15:0] expected, input logic [31:0] next_eip);
        for (int n=0; n<10 && pc==TARGET && !stopped; n++) tick();
        if (stopped || retired!=1 || eax[15:0]!=expected || eip!=next_eip)
            $fatal(1,"stale scalar fetch: EIP %h AX %h (expected %h and %h)",eip,eax,next_eip,expected);
    endtask

    string scenario;
    initial begin
        if (!$value$plusargs("case=%s",scenario)) $fatal(1,"select a scalar fetch case");
        start_at_boundary();
        if (scenario=="a20") begin
            fill(HEAD,128'haab8 << 112); // MOV AX,AAAAh starts in the final two head bytes
            fill(AHEAD,128'haa);
            tick();  // scalar receives all three bytes; no retirement yet
            a20m=1; #1;
            if (count!=0 || pc!=TARGET) $fatal(1,"A20 did not remove the old head");
            tick();
            fill(28'h1,128'h34b8 << 112);
            fill(28'h2,128'h12);
            expect_result(16'h1234,32'h31);
        end else if (scenario=="tail") begin
            written_on_arrival(HEAD,5'd0);
            fill(HEAD,128'haab8 << 112);
            written_on_arrival(AHEAD,5'd2);
            fill(AHEAD,128'haa);
            // pc386 DMA and CPU writes enter this fetch window as store_pulse.
            // Retire neither the old high immediate byte nor an incomplete MOV.
            store_line=AHEAD; store_pulse=1; tick(); store_pulse=0; #1;
            if (pc!=TARGET || count!=2) $fatal(1,"tail write did not shorten the fetch");
            tick();
            if (pc!=TARGET || retired!=0) $fatal(1,"retired a stale tail during partial fetch");
            fill(AHEAD,128'hbb);
            expect_result(16'hbbaa,32'h31);
        end else if (scenario=="growth") begin
            fill(HEAD,128'h5cb0 << 112); // entire register write fits in the head
            fill(AHEAD,128'h90);
            // The registered prefix is valid on the first cycle with a longer
            // live window, even if repeated tail replacement follows it.
            tick();
            if (retired!=1 || eax[15:0]!=16'h5c || eip!=32'h30)
                $fatal(1,"valid prefix stalled on lookahead growth");
        end else if (scenario=="partial") begin
            fill(HEAD,128'haab8 << 112);
            tick(); // incomplete MOV AX saved, two bytes available
            snoop=1; snoop_line=HEAD; tick(); snoop=0; #1;
            fill(HEAD,128'h5cb0 << 112); // MOV AL,5Ch fits before the next line
            if (count!=2 || pc!=TARGET) $fatal(1,"partial refill moved the PC");
            expect_result(16'h005c,32'h30);
        end else if (scenario=="io") begin
            fill(HEAD,128'h42e6 << 112); // OUT 42h,AL while the device holds ready low
            for (int n=0;n<8 && !io_valid;n++) tick();
            if (!io_valid || !io_write || port!=16'h42) $fatal(1,"missing OUT");
            tick();
            a20m=1; front_block=1; #1;
            repeat (3) begin
                if (!io_valid || port!=16'h42 || retired!=0 || count!=0) $fatal(1,"changed outstanding OUT");
                tick();
            end
            io_ready=1; tick(); front_block=0;
            expect_result(16'd0,32'h30);
        end else if (scenario=="memory") begin
            fill(HEAD,128'h00a1 << 112); // MOV AX,[4000h], then an unrelated fetch invalidation
            fill(AHEAD,128'h40);
            for (int n=0;n<8 && !mem_valid;n++) tick();
            if (!mem_valid || mem_addr!=32'h4000) $fatal(1,"missing memory read");
            tick();
            store_line=AHEAD; store_pulse=1; tick(); store_pulse=0;
            repeat (3) begin
                if (!mem_valid || mem_addr!=32'h4000 || retired!=0) $fatal(1,"changed outstanding memory read");
                tick();
            end
            mem_ready=1; tick();
            expect_result(16'h5678,32'h31);
        end else $fatal(1,"unknown case %s",scenario);
        $display("PASS scalar fetch %s",scenario);
        $finish;
    end
endmodule
