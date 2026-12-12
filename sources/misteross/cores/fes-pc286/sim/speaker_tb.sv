// SPDX-License-Identifier: MIT
`timescale 1ns/1ps

module speaker_tb;
    // 100 MHz fabric, 12 MHz guest, and a separate 14.31818 MHz / 12 PIT.
    bit clk;
    always #5 clk = !clk;
    logic reset = 1'b1;
    wire cpu_tick, cycle_start, cycle_complete, retired, halted, shutdown, error;
    wire target_valid, target_done;
    wire [23:0] address;
    wire [3:0] bus_status;
    wire [1:0] byte_enable;
    wire [15:0] wdata, rdata, instruction_ip;

    /* verilator lint_off PINCONNECTEMPTY */
    pc286_cpu dut (
        .clk(clk), .reset(reset), .intr(1'b0), .nmi(1'b0), .hold_request(1'b0),
        .hlda(), .bus_lock(), .target_valid(target_valid), .target_done(target_done),
        .address(address), .bus_status(bus_status), .byte_enable(byte_enable),
        .wdata(wdata), .rdata(rdata), .halted(halted), .shutdown(shutdown), .error(error),
        .cpu_tick(cpu_tick), .cycle_start(cycle_start), .cycle_complete(cycle_complete),
        .retired(retired), .instruction_ip(instruction_ip)
    );

    logic [7:0] rom [0:65535];
    initial $readmemh("speaker.hex", rom);
    wire [15:0] rom_offset = {address[15:1], 1'b0};
    wire is_rom = address[23:16] == 8'hff || address[23:16] == 8'h0f;
    wire is_io = bus_status inside {4'h9, 4'ha};
    wire [15:0] mem_data = is_rom ? {rom[rom_offset + 16'd1], rom[rom_offset]} :
        (address[1] ? 16'hff12 : 16'h34ff);
    // Deliberately miss two READY boundaries on reset fetch and on the high
    // byte of the odd word. Other memory transfers can complete in one fabric edge.
    int age;
    wire slow = address inside {24'hfffff0, 24'h000101};
    always @(posedge clk)
        if (!target_valid || target_done) age <= 0;
        else age <= age + 1;

    wire io_done;
    wire [31:0] io_rdata;
    assign target_done = target_valid && (is_io ? io_done : (!slow || age >= 18));
    assign rdata = !is_io ? mem_data :
                   address[0] ? {io_rdata[7:0], 8'hff} : {8'hff, io_rdata[7:0]};

    // Reuse the AT ISA strobes, PIT and port B, without a BIOS, disk or VGA.
    // 286 INTA is already a per-cycle interface; this fixture masks interrupts
    // and does not connect it to pc386_io's paired-INTA protocol.
    wire [15:0] port, cycle_wdata;
    wire cycle_cs, strobe, access, write;
    wire [7:0] pit_data, sysctl_data;
    wire [7:0] io_wdata = address[0] ? wdata[15:8] : wdata[7:0];
    wire select_pit = port[15:2] == 14'h10;
    wire select_b = port == 16'h61;
    pc386_io io (
        .clk(clk), .reset(reset), .io_valid(target_valid && is_io && !io_done),
        .io_write(bus_status == 4'ha), .io_port(address[15:0]), .io_size(2'd0),
        .io_wdata({24'd0, io_wdata}), .inta_valid(1'b0),
        .busy(), .io_done(io_done), .inta_done(), .io_rdata(io_rdata), .inta_vector(),
        .cycle_port(port), .cycle_write(write), .cycle_word(), .cycle_inta(),
        .cycle_wdata(cycle_wdata), .cycle_cs(cycle_cs), .cycle_strobe(strobe),
        .cycle_access(access), .cycle_rdata({8'hff, select_pit ? pit_data : sysctl_data}),
        .vga_valid(), .vga_done(1'b0), .vga_rdata(16'd0)
    );

    wire pit_tick, pit_out1, pit_out2, gate, enabled;
    logic pit_clock;
    pc386_rate #(.N(21), .D(880)) pit_rate (
        .clk(clk), .reset(reset), .tick(pit_tick)
    );
    always @(posedge clk)
        if (reset) pit_clock <= 0;
        else if (pit_tick) pit_clock <= !pit_clock;
    KF8253 #(.READ_BACK(1)) pit (
        .clock(clk), .reset(reset),
        .chip_select_n(!(cycle_cs && select_pit)),
        .read_enable_n(!(strobe && !write)), .write_enable_n(!(strobe && write)),
        .address(port[1:0]), .data_bus_in(cycle_wdata[7:0]), .data_bus_out(pit_data),
        .counter_0_clock(pit_clock), .counter_0_gate(1'b1), .counter_0_out(),
        .counter_1_clock(pit_clock), .counter_1_gate(1'b1), .counter_1_out(pit_out1),
        .counter_2_clock(pit_clock), .counter_2_gate(gate), .counter_2_out(pit_out2)
    );
    pc386_sysctl sysctl (
        .clk(clk), .reset(reset), .access(access), .write(write),
        .select_b(select_b), .select_a(1'b0), .select_post(1'b0),
        .wdata(cycle_wdata[7:0]), .rdata(sysctl_data), .pit_out1(pit_out1), .pit_out2(pit_out2),
        .pit_gate2(gate), .speaker_enable(enabled), .port_a_a20(),
        .fast_reset(), .post_valid(), .post_code()
    );
    /* verilator lint_on PINCONNECTEMPTY */
    wire speaker = enabled && pit_out2;

    int trace_file;
    int fabric_cycle, ticks, began, completed, mem_reads, io_cycles, rises, last_rise, periods;
    logic [23:0] pending_address;
    logic [3:0] pending_status;
    logic [1:0] pending_lanes;
    logic speaker_before;
    int launch_tick, loop_count, previous_loop_tick;
    int direct_strobes, direct_edges, expected_edge_cycle;
    always @(posedge clk) begin
        if (!reset) begin
            fabric_cycle = fabric_cycle + 1;
            if (cpu_tick) ticks = ticks + 1;
            assert (!shutdown && !error) else $fatal(1, "CPU fault");
            // Registered accumulator may delay the first sampled tick by one edge.
            assert (ticks == ((fabric_cycle - 1) * 3) / 25) else
                $fatal(1, "12 MHz tick drift at %0d fabric clocks", fabric_cycle);
            if (cycle_start) begin
                assert (began == completed) else $fatal(1, "overlapping cycles");
                if (began == 0)
                    assert (address == 24'hfffff0 && bus_status == 4'hd && byte_enable == 2'b11)
                        else $fatal(1, "wrong 286 reset fetch");
                began = began + 1;
                pending_address = address;
                pending_status = bus_status;
                pending_lanes = byte_enable;
                launch_tick = ticks;
            end
            if (began != completed) begin
                assert ({address, bus_status, byte_enable} ==
                        {pending_address, pending_status, pending_lanes})
                    else $fatal(1, "bus changed before READY");
            end
            if (cycle_complete) begin
                assert (began == completed + 1) else $fatal(1, "completion without a cycle");
                if (bus_status inside {4'h5, 4'hd})
                    assert (ticks - launch_tick == (slow ? 4 : 2))
                        else $fatal(1, "wrong Ts/Tc length address %06x ticks %0d", address, ticks - launch_tick);
                if (bus_status == 4'h5) begin
                    assert ((mem_reads == 0 && address == 24'h101 && byte_enable == 2'b10) ||
                            (mem_reads == 1 && address == 24'h102 && byte_enable == 2'b01))
                        else $fatal(1, "wrong odd word read lane or order");
                    mem_reads = mem_reads + 1;
                end
                if (bus_status != 4'hd || completed == 0)
                    $fdisplay(trace_file, "%0d,%0d,bus,%06x,%x,%x,%04x",
                              fabric_cycle, ticks, address, bus_status, byte_enable,
                              bus_status == 4'ha ? wdata : rdata);
                completed = completed + 1;
            end
            if (io_done) assert (io_rdata[31:8] == 24'hff_ffff) else $fatal;
            if (access) begin
                assert (cycle_wdata[15:8] == 8'd0) else $fatal;
                case (io_cycles)
                    0: assert (write && port == 16'h43 && cycle_wdata[7:0] == 8'hb6) else $fatal;
                    1: assert (write && port == 16'h42 && cycle_wdata[7:0] == 8'ha9) else $fatal;
                    2: assert (write && port == 16'h42 && cycle_wdata[7:0] == 8'h04) else $fatal;
                    3: assert (write && port == 16'h61 && cycle_wdata[7:0] == 8'h03) else $fatal;
                    4: assert (!write && port == 16'h61 && sysctl_data[1:0] == 2'b11) else $fatal;
                    5: assert (write && port == 16'h61 && cycle_wdata[7:0] == 8'h00) else $fatal;
                    default: begin
                        assert (port == 16'h61 && io_cycles < 18 && !gate)
                            else $fatal(1, "unexpected direct speaker I/O %04x", port);
                        if (io_cycles[0]) begin
                            assert (write && cycle_wdata[7:0] == (direct_strobes[0] ? 8'd0 : 8'd2))
                                else $fatal(1, "wrong software speaker level");
                            direct_strobes = direct_strobes + 1;
                            expected_edge_cycle = fabric_cycle + 1;
                        end else assert (!write) else $fatal(1, "expected port B read");
                    end
                endcase
                $fdisplay(trace_file, "%0d,%0d,isa,%04x,%x,,%02x", fabric_cycle, ticks, port,
                          write, write ? cycle_wdata[7:0] : sysctl_data);
                io_cycles = io_cycles + 1;
            end
            if (retired) begin
                $fdisplay(trace_file, "%0d,%0d,retire,%04x,,,", fabric_cycle, ticks, instruction_ip);
                if (io_cycles < 6 && rom[instruction_ip] == 8'he2) begin
                    loop_count = loop_count + 1;
                    if (loop_count > 1)
                        assert (ticks - previous_loop_tick == (loop_count == 6000 ? 4 : 8))
                            else $fatal(1, "LOOP interval %0d: %0d guest ticks", loop_count,
                                        ticks - previous_loop_tick);
                    previous_loop_tick = ticks;
                end
            end
            if (speaker != speaker_before) begin
                $fdisplay(trace_file, "%0d,%0d,speaker,,,,%x", fabric_cycle, ticks, speaker);
                if (direct_strobes > 0) begin
                    assert (fabric_cycle == expected_edge_cycle && speaker == direct_strobes[0])
                        else $fatal(1, "speaker edge did not follow port B write");
                    direct_edges = direct_edges + 1;
                end else if (speaker) begin
                    // Ignore the first enable-to-period transition. Subsequent
                    // complete periods are 1193 PIT clocks, within one PIT half-edge
                    // of the rational 99,984.76 fabric-clock period.
                    if (rises > 1) begin
                        assert ((fabric_cycle - last_rise) inside {[99_942:100_028]})
                            else $fatal(1, "wrong PIT speaker period: %0d", fabric_cycle - last_rise);
                        periods = periods + 1;
                    end
                    rises = rises + 1;
                    last_rise = fabric_cycle;
                end
            end
            speaker_before = speaker;
        end
    end

    initial begin
        trace_file = $fopen("speaker.csv", "w");
        if (trace_file == 0) $fatal(1, "cannot create speaker.csv");
        $fdisplay(trace_file, "fabric_cycle,cpu_tick,event,address,status,lanes,data");
        repeat (8) @(negedge clk);
        reset = 1'b0;
        repeat (1_500_000) begin
            @(negedge clk);
            if (halted && began == completed) break;
        end
        assert (halted && began == completed) else $fatal(1, "286 speaker probe timed out");
        assert (mem_reads == 2 && io_cycles == 18 && loop_count == 6000 && periods >= 2 &&
                direct_edges == 6 && !enabled && !speaker)
            else $fatal(1, "incomplete probe: reads=%0d io=%0d loops=%0d periods=%0d direct edges=%0d",
                        mem_reads, io_cycles, loop_count, periods, direct_edges);
        $fclose(trace_file);
        $display("PC286: 12 MHz, reset fetch, Ts/Tc waits, odd word, 6000 LOOPs, %0d PIT periods, 6 direct speaker edges PASS",
                 periods);
        $finish;
    end
endmodule
