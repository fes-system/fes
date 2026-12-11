// SPDX-License-Identifier: MIT

module native_at_bus_tb;
    logic clk;
    initial begin
        clk = 0;
        forever #5 clk = !clk;
    end
    logic reset;
    wire intr, a20m, halted, unsupported;
    wire mem_valid, mem_write, io_valid, io_write, io_done, inta_valid, inta_done;
    wire [23:0] mem_address;
    wire [1:0] mem_lanes, io_size;
    wire [15:0] mem_wdata, io_port;
    wire [31:0] io_wdata, io_rdata;
    wire [7:0] inta_vector, debug_byte;
    wire [15:0] debug_port;
    wire debug_valid, speaker;
    logic [7:0] ram [0:65535];
    logic [7:0] boot_sector [0:511];
    wire disk_valid, disk_write;
    wire [23:0] disk_address;
    logic disk_rvalid;
    logic [63:0] disk_rdata;
    wire [15:0] mem_offset = {mem_address[15:1], 1'b0};
    wire [15:0] mem_rdata = mem_address == 24'h100010 ? 16'h00a5 :
                            {ram[mem_offset + 16'd1], ram[mem_offset]};

    /* verilator lint_off PINCONNECTEMPTY */
    pc286_at_bus bus (
        .clk(clk), .reset(reset), .intr(intr), .a20m(a20m),
        .cpu_tick(), .halted(halted), .unsupported(unsupported),
        .mem_valid(mem_valid), .mem_write(mem_write), .mem_address(mem_address),
        .mem_lanes(mem_lanes), .mem_wdata(mem_wdata), .mem_done(mem_valid),
        .mem_rdata(mem_rdata), .io_valid(io_valid), .io_write(io_write),
        .io_port(io_port), .io_size(io_size), .io_wdata(io_wdata),
        .io_done(io_done), .io_rdata(io_rdata),
        .inta_valid(inta_valid), .inta_done(inta_done), .inta_vector(inta_vector)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    // The disk endpoint serves one synthetic boot sector. Video, audio card
    // and DMA endpoints are idle in this bus test.
    /* verilator lint_off PINMISSING */
    pc386_at_core #(.SINGLE_INTA(1)) at (
        .clk(clk), .reset(reset), .a20m(a20m), .intr(intr), .speaker(speaker),
        .io_valid(io_valid), .io_write(io_write), .io_port(io_port),
        .io_size(io_size), .io_wdata(io_wdata), .io_done(io_done), .io_rdata(io_rdata),
        .inta_valid(inta_valid), .inta_done(inta_done), .inta_vector(inta_vector),
        .cpu_shutdown(1'b0), .flush_done(1'b0),
        .dma_done(1'b0), .dma_rdata(8'd0), .dma_drq(3'd0),
        .dma_ack_done(1'b0), .dma_ack_rdata(8'd0), .device_irq(16'd0),
        .vga_done(1'b0), .vga_rdata(16'd0), .sound_rdata(8'd0),
        .debug_valid(debug_valid), .debug_port(debug_port), .debug_byte(debug_byte),
        .key_event_valid(1'b0), .key_event_code(8'd0), .key_event_press(1'b0),
        .mouse_valid(1'b0), .mouse_dx(8'sd0), .mouse_dy(8'sd0), .mouse_buttons(2'd0),
        .base_kib(16'd640), .extended_kib(16'd3072), .above16m_64k(16'd0),
        .sb_base_high(8'd0), .sb_irq(8'd0), .sb_dma(8'd0), .ems_pages(8'd0),
        .wall_valid(1'b0), .wall_year(16'd0), .wall_month(8'd0), .wall_day(8'd0),
        .wall_hour(8'd0), .wall_minute(8'd0), .wall_second(8'd0), .wall_weekday(8'd0),
        .x87_present(1'b0), .disk_present(1'b1), .disk_sectors(32'd63),
        .disk_cylinders(16'd1), .disk_heads(5'd1), .disk_spt(6'd63),
        .disk_valid(disk_valid), .disk_write(disk_write), .disk_address(disk_address),
        .disk_ready(disk_valid), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata), .dirty_index(7'd0),
        .floppy_type(6'd0), .boot_device(2'd0), .floppy_present(2'd0),
        .floppy_write_protect(2'd0), .floppy_two_sided(2'd0), .floppy_cylinders(14'd0),
        .floppy_spt(12'd0), .fdc_waitrequest(1'b0), .fdc_readdatavalid(1'b0),
        .fdc_readdata(64'd0), .fdc_frozen(1'b0), .disk_frozen(1'b0),
        .disk_dirty_clear(1'b0), .record_word(16'd0), .record_clock_index(3'd0)
    );
    /* verilator lint_on PINMISSING */

    localparam logic [7:0] EXPECTED [6] = '{8'h5a, 8'ha5, 8'h03, 8'ha3, 8'h7d, 8'h1d};
    int unsigned debug_count, irq_requests, irq_cycles, port_b_reads, port_b_writes, speaker_edges;
    int unsigned fabric_clocks, port_b_read_clock, port_b_spacing;
    int unsigned disk_reads, pio_words;
    logic saw_reset_alias, speaker_last;
    always @(posedge clk) begin
        disk_rvalid <= !reset && disk_valid;
        if (reset) begin
            debug_count <= 0;
            irq_requests <= 0;
            irq_cycles <= 0;
            port_b_reads <= 0;
            port_b_writes <= 0;
            speaker_edges <= 0;
            fabric_clocks <= 0;
            port_b_read_clock <= 0;
            port_b_spacing <= 0;
            disk_reads <= 0;
            pio_words <= 0;
            disk_rdata <= 0;
            saw_reset_alias <= 0;
            speaker_last <= 0;
        end else begin
            fabric_clocks <= fabric_clocks + 1;
            assert (!unsupported) else $fatal(1, "unsupported guest instruction");
            if (mem_valid) begin
                if (mem_address == 24'hfffff0) saw_reset_alias <= 1;
                if (mem_write) begin
                    if (mem_lanes[0]) ram[mem_offset] <= mem_wdata[7:0];
                    if (mem_lanes[1]) ram[mem_offset + 16'd1] <= mem_wdata[15:8];
                end
            end
            if (inta_done) begin
                irq_requests <= irq_requests + 1;
                if (irq_requests == 1)
                    assert (inta_vector == 8) else $fatal(1, "wrong vector on second INTA");
            end
            if (at.cycle_access && at.cycle_inta) irq_cycles <= irq_cycles + 1;
            if (at.cycle_access && at.select_port_b) begin
                if (at.cycle_write) begin
                    port_b_writes <= port_b_writes + 1;
                    if (port_b_reads == 2) port_b_spacing <= fabric_clocks - port_b_read_clock;
                end else begin
                    port_b_reads <= port_b_reads + 1;
                    port_b_read_clock <= fabric_clocks;
                end
            end
            if (speaker != speaker_last) speaker_edges <= speaker_edges + 1;
            speaker_last <= speaker;
            if (disk_valid) begin
                assert (!disk_write && disk_reads < 64 && disk_address == 24'(64 + disk_reads))
                    else $fatal(1, "wrong or repeated boot sector request at %0d", disk_address);
                disk_reads <= disk_reads + 1;
                for (int i = 0; i < 8; i++)
                    disk_rdata[i * 8 +: 8] <= boot_sector[{disk_address[5:0], 3'b000} + 9'(i)];
            end
            if (at.cycle_access && at.port == 16'h1f0 && !at.cycle_inta) begin
                assert (at.cycle_word && !at.cycle_write)
                    else $fatal(1, "expected a 16-bit ATA read");
                pio_words <= pio_words + 1;
            end
            if (debug_valid) begin
                assert (debug_port == 16'he9 && debug_count < 6 && debug_byte == EXPECTED[debug_count])
                    else $fatal(1, "guest marker %0d was %02h", debug_count, debug_byte);
                debug_count <= debug_count + 1;
            end
        end
    end

    string rom, disk;
    initial begin
        reset = 1;
        if (!$value$plusargs("rom=%s", rom)) $fatal(1, "missing boot ROM path");
        if (!$value$plusargs("disk=%s", disk)) $fatal(1, "missing boot sector path");
        $readmemh(rom, ram);
        $readmemh(disk, boot_sector);
        repeat (8) @(negedge clk);
        reset = 0;
        for (int i = 0; i < 300_000 && !(debug_count == 6 && halted); i++)
            @(negedge clk);
        assert (debug_count == 6 && halted)
            else $fatal(1, "AT boot stopped at marker %0d with %0d acknowledgements and %0d PIO words",
                        debug_count, irq_requests, pio_words);
        assert (saw_reset_alias && irq_requests == 2 && irq_cycles == 2 &&
                port_b_writes == 2 && port_b_reads == 2 && port_b_spacing > 0 && speaker_edges > 4 &&
                disk_reads == 64 && pio_words == 256)
            else $fatal(1, "missing or repeated AT bus cycle");
        for (int i = 0; i < 512; i++)
            assert (ram[16'h0600 + 16'(i)] == boot_sector[i])
                else $fatal(1, "boot sector byte %0d differs in guest RAM", i);
        $display("PC286 AT bus PASS: A20, byte lanes, PIT speaker, separate PIC INTA pulses and IRET");
        $display("PC286 AT bus port B IN/OR/OUT spacing: %0d fabric clocks at 100 MHz", port_b_spacing);
        $display("PC286 AT bus boot: executed verified 512-byte sector from ATA LBA 1");
        $finish;
    end
endmodule
