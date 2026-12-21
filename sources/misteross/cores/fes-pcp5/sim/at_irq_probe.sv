// Byte-port and interrupt cycles use the AT board's ISA sequencer and its
// original cascaded PICs. The host drives IRQ0/IRQ1 edges, the port 60h
// keyboard byte and guest DDR.
module at_irq_probe (
    input wire clk, reset, cpu_reset, hold, irq0, irq1, manual, manual_intr, manual_a20m, manual_ack,
    input wire [7:0] kbd_data,
    // peek: the newest copy of a line the program has stored to that a
    // write-back data cache has not yet written to DDR (peek_hit), else 0.
    input wire [27:0] peek_line,
    // flush: write every modified line back; flushed: none is left outside DDR.
    input wire flush,
    output wire flushed,
    output logic peek_hit,
    output logic [127:0] peek_data,
    // store_event: a CPU store completes, on the bus or (write-back) in its
    // resident line, at physical line store_line; store_on_bus: one is on the bus.
    output wire store_event, store_on_bus, write_back,
    // early_load_event: the fast engine takes a load from the early channel;
    // commit_event: the memory unit takes a store committed with no reply.
    output wire early_load_event, commit_event,
    output wire [27:0] store_line,
    output wire [15:0] store_be,
    output wire [127:0] store_wdata,
    output wire inta_req, inta_ack, inta_strobe, pic_intr, x87_irq13,
    output wire [7:0] last_vector,
    output wire [7:0] pending_exception,
    output wire [31:0] cr2,
    output wire io_valid, io_done, io_write,
    output wire [1:0] io_size,
    output wire [31:0] io_rdata,
    input wire dma_valid, dma_write,
    input wire [23:0] dma_addr,
    input wire [7:0] dma_wdata,
    output wire operand_lock, operand_rmw_read, operand_store, bounded_fp_prepared, flat_packet_visible,
    output wire speculative_fp_candidate,
    output wire integer_busy,
    output logic [31:0] flat_issues,        // packets that have left the fast engine's decode
    output logic [31:0] split_pairs,        // of those, U alone of a head cut as a pair
    output wire high_clock,                 // built for the staged high-clock profile
    output wire string_busy,                // a REP MOVSD admission in the fast engine
    output wire mmio_valid, mmio_write,
    output wire [17:0] mmio_addr,
    output wire [31:0] mmio_wdata,
    output wire [3:0] mmio_be,
    input wire mmio_ready, mmio_rvalid,
    output wire dma_done,
    output wire [7:0] dma_rdata,
    input wire fixture_io,
    input wire [15:0] fixture_rdata,
    output wire device_access, device_write, device_word,
    output wire [15:0] device_port, device_wdata,
    output wire [15:0] io_port,
    output wire [31:0] io_wdata,
    output wire av_read, av_write,
    output wire [27:0] av_address,
    output wire [15:0] av_be,
    output wire [7:0] av_burst,
    output wire [2:0] av_demand,            // the line of the group the requester asked for
    output wire [127:0] av_wdata,
    input wire av_wait, av_rvalid,
    input wire [127:0] av_rdata,
    input wire [2:0] debug_reg,
    output wire [31:0] pc, cr0, eflags, debug_data,
    output wire tlb_flush,
    output wire [15:0] cs,
    output wire stopped, flat_active,
    output wire [1:0] stop_reason, retire_count
);
    wire busy, pic_ack;
    wire [7:0] pic_data, vector;
    wire [15:0] port, wdata;
    wire cycle_cs, strobe, write, inta;
    wire admit=!busy && !io_done && !pic_ack && !cpu_reset;
    assign device_port=port;
    assign device_wdata=wdata;
    assign device_write=write;
    assign inta_ack=manual ? manual_ack : pic_ack;
    assign inta_strobe=inta && strobe;
    pc386_io isa (
        .clk,.reset,.io_valid(admit && io_valid),.io_write,.io_port,.io_size,
        .io_wdata,.inta_valid(admit && !manual && inta_req && !io_valid),
        .busy,.io_done,.inta_done(pic_ack),.io_rdata,.inta_vector(vector),
        .cycle_port(port),.cycle_write(write),.cycle_word(device_word),.cycle_inta(inta),.cycle_wdata(wdata),
        .cycle_cs,.cycle_strobe(strobe),.cycle_access(device_access),.cycle_rdata(fixture_io ? fixture_rdata : port==16'h60 ? {8'hff,kbd_data} : {8'hff,pic_data}),
        .vga_valid(),.vga_done(1'b0),.vga_rdata(16'd0)
    );
    pc386_pic pic (
        .clk,.reset,.master_cs(cycle_cs && !inta && port[15:1]==15'h10),
        .slave_cs(cycle_cs && !inta && port[15:1]==15'h50),
        .read_strobe(strobe && !inta && !write),.write_strobe(strobe && !inta && write),
        .inta_strobe,.a0(port[0]),.wdata(wdata[7:0]),.rdata(pic_data),.irq({2'd0,x87_irq13,11'd0,irq1,irq0}),.intr(pic_intr)
    );
    assign av_demand = cpu.memory.ram.demand_beat;
    pcp5_at_cpu cpu (
        .clk,.reset,.cpu_reset,.hold,.flush,.pair_enable(1'b1),.a20m(manual_a20m),.intr(manual ? manual_intr : pic_intr),
        .idle(),.inta_req,.inta_ack,.inta_vector(manual ? 8'h08 : vector),.last_vector,.x87_irq13,
        .io_valid,.io_write,.io_port,.io_size,.io_wdata,.io_ready(io_done),.io_rdata,
        .dma_valid,.dma_write,.dma_addr,.dma_wdata,.dma_done,.dma_rdata,
        .mmio_valid,.mmio_write,.mmio_addr,.mmio_wdata,.mmio_be,
        .mmio_ready,.mmio_rvalid,.mmio_rdata(32'd0),
        .av_address,.av_read,.av_write,.av_be,.av_burst,.av_wdata,.av_wait,.av_rvalid,.av_rdata,
        .debug_reg,.debug_data,.pc,.eip(),.cr0,.eflags,.cs,.stopped,.flat_active,.stop_reason,.retire_count
    );
    assign bounded_fp_prepared=cpu.engine.fast.fp_prepared;
    assign flat_packet_visible=cpu.engine.front_visible;
    assign speculative_fp_candidate=cpu.engine.fast.fp_candidate;
    assign integer_busy=cpu.engine.integer_busy;
    always_ff @(posedge clk) flat_issues <= reset ? 32'd0 : flat_issues + 32'(cpu.engine.flat_active && cpu.engine.flat_finish);
    always_ff @(posedge clk) split_pairs <= reset ? 32'd0 : split_pairs +
        32'(cpu.engine.fast.uv_finish && cpu.engine.fast.uv_pair && !cpu.engine.fast.integer_pipes.paired);
`ifdef PCP5_HIGH_CLOCK
    assign high_clock=1'b1;
`else
    assign high_clock=1'b0;
`endif
    assign string_busy=cpu.engine.string_busy;
    assign operand_lock=cpu.mem_lock;
    assign operand_rmw_read=cpu.cpu_valid && !cpu.cpu_write && cpu.cpu_write_intent;
    assign operand_store=cpu.cpu_valid && cpu.cpu_write && cpu.cpu_ready;
    assign pending_exception=cpu.engine.scalar.processor_exception ? cpu.engine.scalar.int_vector : 8'd0;
    assign cr2=cpu.engine.scalar.cr2;
    assign tlb_flush=cpu.tlb_flush;
    assign flushed=!cpu.memory.ram.WRITE_BACK || (cpu.memory.ram.flushed && cpu.memory.ram.victim_count==0 &&
                                                 cpu.memory.ram.state==0);
    assign write_back=cpu.memory.ram.WRITE_BACK;
    assign store_event=cpu.memory.ram.store_pulse;
    assign early_load_event=cpu.engine.fast.integer_pipes.early_good;
    assign commit_event=cpu.memory.commit_done;
    assign store_on_bus=cpu.memory.ram.store_write;
    assign store_line=28'(cpu.memory.ram.bus_line);
    assign store_be=cpu.memory.ram.bus_be;
    assign store_wdata=cpu.memory.ram.bus_wdata;
    // Write-through caches mark no line modified and hold no victims, so peek_hit stays 0.
    begin : write_back_peek
        localparam int SET_BITS = 13;           // the data cache's sets: 2^14 lines over two ways
        localparam int RAM_LINE_BITS = 21;      // matches pcp5_at_memory.RAM_LINE_BITS
        localparam int TAG = RAM_LINE_BITS - SET_BITS;
        initial assert (RAM_LINE_BITS == cpu.memory.ram.LINE_BITS);
        wire [SET_BITS-1:0] peek_set = peek_line[SET_BITS-1:0];
        wire [TAG:0] peek_tag = {1'b1, peek_line[RAM_LINE_BITS-1:SET_BITS]};
        always_comb begin
            peek_hit = 0; peek_data = '0;
            if (peek_line[27:RAM_LINE_BITS] == '0) begin
                for (int n = 0; n < cpu.memory.ram.VICTIMS; n++)
                    if (n < 32'(cpu.memory.ram.victim_count) &&
                        cpu.memory.ram.victim_lines[3'(cpu.memory.ram.victim_head + 3'(n))] == peek_line[RAM_LINE_BITS-1:0]) begin
                        peek_hit = 1; peek_data = cpu.memory.ram.victim_datas[3'(cpu.memory.ram.victim_head + 3'(n))];
                    end
                if (cpu.memory.ram.d_victim_valid && cpu.memory.ram.d_victim_line == peek_line[RAM_LINE_BITS-1:0]) begin
                    peek_hit = 1; peek_data = cpu.memory.ram.d_victim_data;
                end
                // A tag word is {modified, valid, tag}.
                if (cpu.memory.ram.two_way.dcache.tags0[peek_set][TAG+1:0] == {1'b1, peek_tag}) begin
                    peek_hit = 1; peek_data = cpu.memory.ram.two_way.dcache.lines0[peek_set];
                end
                if (cpu.memory.ram.two_way.dcache.tags1[peek_set][TAG+1:0] == {1'b1, peek_tag}) begin
                    peek_hit = 1; peek_data = cpu.memory.ram.two_way.dcache.lines1[peek_set];
                end
            end
        end
    end
endmodule
