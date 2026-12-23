// SPDX-License-Identifier: MIT

module native_at_bus_tb;
    logic clk;
    initial begin
        clk = 0;
        forever #5 clk = !clk;
    end
    logic reset;
    wire intr, a20m, halted, unsupported, cpu_tick;
    wire mem_valid, mem_write, io_valid, io_write, io_done, inta_valid, inta_done;
    wire [23:0] mem_address;
    wire [1:0] mem_lanes, io_size;
    wire [15:0] mem_wdata, io_port;
    wire [31:0] io_wdata, io_rdata;
    wire [7:0] inta_vector, debug_byte;
    wire debug_valid, speaker;
    wire key_event_accept;
    localparam int DOS_SECTORS = 720, KERNEL_BYTES = 43863;
    localparam int FIXED_SECTORS = 260 * 16 * 63, SMOKE_LBA = 'h31234;
    logic dos, fixed_disk, slow_ata, write_ata, timeout_ata;
    wire [31:0] sectors = dos && !fixed_disk ? DOS_SECTORS : FIXED_SECTORS;
    int disk_fd;
    logic [7:0] ram [0:(1 << 20)-1];
    logic [7:0] boot_sector [0:511];
    logic [7:0] vbr [0:511];
    logic [7:0] kernel [0:KERNEL_BYTES - 1];
    wire disk_valid, disk_write;
    wire [63:0] disk_wdata;
    // At 100 MHz this holds the first backing read for 500 ms, longer than
    // the original BIOS polling limit. Later beats run at normal speed.
    localparam int SLOW_ATA_CLOCKS = 50_000_000;
    int unsigned disk_wait_clocks;
    wire disk_ready = disk_valid && !timeout_ata && (!slow_ata || disk_wait_clocks >= SLOW_ATA_CLOCKS);
    wire [23:0] disk_address;
    logic disk_rvalid;
    logic [63:0] disk_rdata;
    wire [19:0] mem_offset = {dos ? mem_address[19:16] : 4'd0, mem_address[15:1], 1'b0};
    wire [15:0] mem_rdata = !dos && mem_address == 24'h100010 ? 16'h00a5 :
                            dos && mem_address >= 24'h100000 && mem_address[23:16] != 8'hff ? 16'hffff :
                            {ram[mem_offset + 20'd1], ram[mem_offset]};

    /* verilator lint_off PINCONNECTEMPTY */
    logic sweeping;
    wire board_hold, test_hold, hlda, ram_wait;
    wire hold = sweeping ? test_hold : board_hold;
    wire [1:0] rom_waits;
    pc286_at_bus
`ifdef PC286_CHECK_PROTECTED
        #(.PROTECTED_ENTRY(1))
`endif
        bus (
        .hold(hold), .hlda(hlda), .ram_wait(ram_wait), .rom_waits(rom_waits),
        .clk(clk), .reset(reset), .intr(intr), .a20m(a20m),
        .cpu_tick(cpu_tick), .halted(halted), .unsupported(unsupported),
        .mem_valid(mem_valid), .mem_write(mem_write), .mem_address(mem_address),
        .mem_lanes(mem_lanes), .mem_wdata(mem_wdata), .mem_done(mem_valid),
        .mem_rdata(mem_rdata), .io_valid(io_valid), .io_write(io_write),
        .io_port(io_port), .io_size(io_size), .io_wdata(io_wdata),
        .io_done(io_done), .io_rdata(io_rdata),
        .inta_valid(inta_valid), .inta_done(inta_done), .inta_vector(inta_vector)
    );

    // Read-only backing and a BIOS text console. VGA stays idle here.
    pc286_at at (
        .cpu_tick(cpu_tick), .hold(board_hold), .hlda(hlda), .ram_wait(ram_wait), .rom_waits(rom_waits),
        .clk(clk), .reset(reset), .a20m(a20m), .intr(intr), .speaker(speaker),
        .io_valid(io_valid), .io_write(io_write), .io_port(io_port),
        .io_size(io_size), .io_wdata(io_wdata), .io_done(io_done), .io_rdata(io_rdata),
        .inta_valid(inta_valid), .inta_done(inta_done), .inta_vector(inta_vector),
        .vga_valid(), .vga_write(), .vga_port(), .vga_wdata(), .vga_done(1'b0), .vga_rdata(16'd0),
        .debug_valid(debug_valid), .debug_byte(debug_byte),
        .key_event_valid(key_event_valid), .key_event_code(key_event_code), .key_event_press(key_event_press),
        .key_event_accept(key_event_accept), .extended_kib(dos ? 16'd0 : 16'd3072),
        .key_event_queued(), .key_event_status(),
        .dirty_index(7'd0), .dirty_word(), .frozen(1'b0), .dirty_clear(1'b0),
        .dirty_clearing(), .writer_busy(), .fenced(), .written(),
        .disk_sectors(sectors), .disk_cylinders(dos && !fixed_disk ? 16'd40 : 16'd260),
        .disk_heads(dos && !fixed_disk ? 5'd2 : 5'd16), .disk_spt(dos && !fixed_disk ? 6'd9 : 6'd63),
        .disk_valid(disk_valid), .disk_write(disk_write), .disk_address(disk_address), .disk_wdata(disk_wdata),
        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    localparam logic [7:0] EXPECTED [6] = '{8'h5a, 8'ha5, 8'h03, 8'ha3, 8'h7d, 8'h1d};
    int unsigned debug_count, irq_requests, irq_cycles, port_b_reads, port_b_writes, speaker_edges;
    int unsigned fabric_clocks, port_b_read_clock, port_b_spacing;
    int unsigned port_b_waits, port_b_direct;
    int unsigned disk_reads, disk_writes, pio_words, pio_write_words;
    logic saw_reset_alias, speaker_last;
    int unsigned slot_ticks, slot_length, memory_waits, refresh_ticks, refreshes;
    logic aligned_start, at_configured, saw_fast_ram, saw_wait_ram, saw_rom;
    logic refresh_last, refresh_bit;
    logic [1:0] hold_history;
    logic first_sector_checked, vbr_checked, kernel_checked, dos_file_seen, dos_done;
    int unsigned dos_prompt_reads, dos_timer_interrupts, dos_keyboard_interrupts, kbc_reads;
    logic [23:0] prompt_tail;
    string console;
    wire [31:0] dos_prompt = fixed_disk ? 32'h433a5c3e : 32'h413a5c3e; // C: or A:\>
    localparam string DOS_FILE_TEXT = "FES PC/XT DOS boot\r\n";
    localparam logic [7:0] TYPE_KEYS [15] = '{
        8'h17, 8'h1c, 8'h13, 8'h08, 8'h2c, // type + space
        8'h09, 8'h08, 8'h16, 8'h1b, 8'h17, 8'h37, // fesxt.
        8'h17, 8'h1b, 8'h17, 8'h28 // txt + Enter
    };
    localparam int KEY_EVENTS = 2 * $size(TYPE_KEYS);
    int unsigned key_events_sent;
    wire key_event_valid = dos && dos_prompt_reads != 0 && key_events_sent < KEY_EVENTS;
    wire key_event_press = !key_events_sent[0];
    wire [7:0] key_event_code = key_events_sent < KEY_EVENTS ? TYPE_KEYS[key_events_sent[4:1]] : 8'd0;

    always @(posedge clk) begin
        disk_rvalid <= !reset && disk_ready && !disk_write;
        if (reset) begin
            disk_wait_clocks <= 0;
            debug_count <= 0;
            irq_requests <= 0;
            irq_cycles <= 0;
            port_b_reads <= 0;
            port_b_writes <= 0;
            speaker_edges <= 0;
            fabric_clocks <= 0;
            port_b_read_clock <= 0;
            port_b_spacing <= 0;
            port_b_waits <= 0;
            port_b_direct <= 0;
            disk_reads <= 0;
            disk_writes <= 0;
            pio_words <= 0;
            pio_write_words <= 0;
            disk_rdata <= 0;
            saw_reset_alias <= 0;
            speaker_last <= 0;
            slot_ticks <= 0;
            slot_length <= 0;
            aligned_start <= 0;
            memory_waits <= 0;
            refresh_ticks <= 0;
            refreshes <= 0;
            refresh_last <= 0;
            refresh_bit <= 0;
            hold_history <= 0;
            at_configured <= 0;
            saw_fast_ram <= 0;
            saw_wait_ram <= 0;
            saw_rom <= 0;
            first_sector_checked <= 0;
            vbr_checked <= 0;
            kernel_checked <= 0;
            dos_file_seen <= 0;
            dos_done <= 0;
            dos_prompt_reads <= 0;
            dos_timer_interrupts <= 0;
            dos_keyboard_interrupts <= 0;
            key_events_sent <= 0;
            kbc_reads <= 0;
            prompt_tail <= 0;
            console <= "";
        end else begin
            if (slow_ata && disk_valid && disk_wait_clocks < SLOW_ATA_CLOCKS)
                disk_wait_clocks <= disk_wait_clocks + 1;
            fabric_clocks <= fabric_clocks + 1;
            if (key_event_valid && key_event_accept) key_events_sent <= key_events_sent + 1;
            assert (!unsupported) else $fatal(1, "unsupported guest instruction at %04h:%04h",
                                              bus.cpu.cpu.cs, bus.cpu.cpu.ip);
            if (cpu_tick && bus.target_valid && bus.memory && !mem_valid)
                memory_waits <= memory_waits + 1;
            // HLDA can remain asserted for two sampling edges after
            // HOLD falls. It cannot precede a sampled request.
            if (cpu_tick) hold_history <= {hold_history[0], hold};
            if (hlda) assert (hold_history[1] && !mem_valid && !io_valid && !inta_valid && !at.strobe)
                else $fatal(1, "unrequested grant or CPU transfer during HLDA");
            if (at.refresh_active) begin
                assert (hlda) else $fatal(1, "refresh without bus grant");
                if (cpu_tick) refresh_ticks <= refresh_ticks + 1;
            end
            refresh_last <= at.refresh_active;
            if (refresh_last && !at.refresh_active) begin
                assert (refresh_ticks == 8 && at.sysctl.refresh_toggle != refresh_bit)
                    else $fatal(1, "invalid refresh duration or port B toggle");
                refresh_ticks <= 0;
                refresh_bit <= !refresh_bit;
                refreshes <= refreshes + 1;
            end
            if (mem_valid) begin
                if (mem_address[23:16] == 8'hff || mem_address[23:18] == 6'h03) begin
                    assert (memory_waits == 3) else $fatal(1, "ROM waits %0d", memory_waits);
                    saw_rom <= 1;
                end else if (mem_address[23:17] != 7'h05) begin
                    assert (memory_waits == int'(ram_wait)) else $fatal(1, "RAM waits %0d", memory_waits);
                    if (ram_wait) saw_wait_ram <= 1;
                    else saw_fast_ram <= 1;
                end
                memory_waits <= 0;
                if (mem_address == 24'hfffff0) saw_reset_alias <= 1;
                if (mem_write && (!dos || mem_address < 24'h0f0000)) begin
                    if (mem_lanes[0]) ram[mem_offset] <= mem_wdata[7:0];
                    if (mem_lanes[1]) ram[mem_offset + 20'd1] <= mem_wdata[15:8];
                end
            end
            // Count CPU sampling edges independently of the controller's
            // counter. The decoder takes one slot for each converted byte.
            if (cpu_tick && (io_valid || inta_valid || io_done || inta_done)) begin
                if (slot_ticks == 0) begin
                    aligned_start <= at.sysclk;
                    slot_length <= (at_configured ? (at.cycle_word ? 6 : 12) : 14)
                                   + int'(!at.sysclk);
                    assert (!at.strobe) else $fatal(1, "early command");
                end else begin
                    assert (at.strobe == (slot_ticks >= 3 + int'(!aligned_start)))
                        else $fatal(1, "wrong command delay at tick %0d", slot_ticks);
                    assert (at.cycle_access == (slot_ticks + 1 == slot_length))
                        else $fatal(1, "wrong command end at tick %0d on %04h", slot_ticks, at.port);
                end
                slot_ticks <= at.cycle_access ? 0 : slot_ticks + 1;
            end
            if (at.access && at.cycle_write && at.port == 16'h23 && at.cycle_wdata[7:0] == 8'h18)
                at_configured <= 1;
            if (at.cycle_access)
                assert (cpu_tick && !at.sysclk && at.strobe) else $fatal(1, "asynchronous access");
            if (at.inta_strobe)
                assert (!at.io_cs && !at.read_strobe && !at.write_strobe && !at.access)
                    else $fatal(1, "INTA reached an I/O device");
            if (inta_done) begin
                assert (!io_done && at.inta_strobe && at.cycle_access && irq_cycles == irq_requests)
                    else $fatal(1, "wrong ISA slot for one INTA pulse");
                irq_requests <= irq_requests + 1;
                if (!dos && irq_requests == 1)
                    assert (inta_vector == 8) else $fatal(1, "wrong vector on second INTA");
                if (dos && irq_requests[0]) begin
                    assert (inta_vector == 8 || inta_vector == 9 || inta_vector == 15)
                        else $fatal(1, "unexpected DOS interrupt vector %02h", inta_vector);
                    if (inta_vector == 8) dos_timer_interrupts <= dos_timer_interrupts + 1;
                    if (inta_vector == 9) dos_keyboard_interrupts <= dos_keyboard_interrupts + 1;
                end
            end
            if (at.cycle_access && at.cycle_inta) irq_cycles <= irq_cycles + 1;
            // Count only CPU Tc samples with READY low. A word read at 60h
            // also reaches port B, but takes two ISA slots and is excluded.
            if (!dos && io_port == 16'h61) begin
                if (cpu_tick && io_valid) port_b_waits <= port_b_waits + 1;
                if (io_done) begin
                    assert (port_b_waits == 11 || port_b_waits == 12)
                        else $fatal(1, "port B waited %0d Tc clocks", port_b_waits);
                    port_b_waits <= 0;
                    port_b_direct <= port_b_direct + 1;
                end
            end
            if (at.access && at.select_port_b) begin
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
            if (disk_ready) begin
                if (disk_write) begin
                    assert (write_ata && disk_writes < 64 && disk_address == 24'(64 * SMOKE_LBA + disk_writes))
                        else $fatal(1, "wrong or unexpected disk write at %0d", disk_address);
                    for (int i = 0; i < 8; i++)
                        assert (disk_wdata[i * 8 +: 8] == boot_sector[{disk_address[5:0], 3'b000} + 9'(i)])
                            else $fatal(1, "wrong disk write data at %0d byte %0d", disk_address, i);
                    disk_writes <= disk_writes + 1;
                end else if (dos) begin
                    logic [7:0] beat [0:7];
                    assert (32'(disk_address) < sectors * 64 && disk_address[5:0] == 6'(disk_reads))
                        else $fatal(1, "out-of-range or misordered image read at %0d", disk_address);
                    if ($fseek(disk_fd, 8 * 32'(disk_address), 0) != 0 || $fread(beat, disk_fd) != 8)
                        $fatal(1, "failed to read disk beat %0d", disk_address);
                    for (int i = 0; i < 8; i++) disk_rdata[i * 8 +: 8] <= beat[i];
                end else begin
                    assert (disk_reads < 64 && disk_address == 24'(64 * SMOKE_LBA + disk_reads))
                        else $fatal(1, "wrong or repeated boot sector request at %0d", disk_address);
                    for (int i = 0; i < 8; i++)
                        disk_rdata[i * 8 +: 8] <= boot_sector[{disk_address[5:0], 3'b000} + 9'(i)];
                end
                if (!disk_write) disk_reads <= disk_reads + 1;
            end
            if (at.access && at.port == 16'h1f0) begin
                assert (at.cycle_word && (!at.cycle_write || write_ata))
                    else $fatal(1, "expected a supported 16-bit ATA transfer");
                if (at.cycle_write) pio_write_words <= pio_write_words + 1;
                else pio_words <= pio_words + 1;
            end
            if (dos) begin
                if (at.access && at.select_kbc && at.port == 16'h60 && !at.cycle_write)
                    kbc_reads <= kbc_reads + 1;
                if (!vbr_checked && bus.cpu.cpu.cs == 16'h0000 && bus.cpu.cpu.ip == 16'h7c00) begin
                    if (!first_sector_checked) begin
                        assert (a20m) else $fatal(1, "A20 must be masked on entry to the boot sector");
                        assert (disk_reads == 64 && pio_words == 256) else $fatal(1, "early boot sector entry");
                        for (int i = 0; i < 512; i++)
                            assert (ram[32'h7c00 + i] == boot_sector[i]) else $fatal(1, "wrong boot byte %0d", i);
                        first_sector_checked <= 1;
                        vbr_checked <= !fixed_disk;
                        if (fixed_disk) $display("PC286 AT FreeDOS: entered verified MBR from ATA");
                    end else if (disk_reads > 64) begin
                        for (int i = 0; i < 512; i++)
                            assert (ram[32'h7c00 + i] == vbr[i]) else $fatal(1, "wrong FAT16 VBR byte %0d", i);
                        vbr_checked <= 1;
                        $display("PC286 AT FreeDOS: entered verified FAT16 VBR from ATA LBA 63");
                    end
                end
                if (!kernel_checked && bus.cpu.cpu.cs == 16'h0060 && bus.cpu.cpu.ip == 0) begin
                    int min_sectors;
                    min_sectors = fixed_disk ? 2 + (KERNEL_BYTES + 511) / 512 : 96;
                    assert (vbr_checked && disk_reads >= min_sectors * 64 && pio_words >= min_sectors * 256)
                        else $fatal(1, "kernel entered before ATA load");
                    for (int i = 0; i < KERNEL_BYTES; i++)
                        assert (ram[32'h600 + i] == kernel[i]) else $fatal(1, "wrong FreeDOS kernel byte %0d", i);
                    kernel_checked <= 1;
                    $display("PC286 AT FreeDOS: verified the VBR and %0d kernel bytes loaded over ATA", KERNEL_BYTES);
                end
                if (debug_valid) begin
                    string updated_console;
                    updated_console = {console, $sformatf("%c", debug_byte)};
                    console <= updated_console;
                    if (dos_prompt_reads != 0 && updated_console.len() >= DOS_FILE_TEXT.len() &&
                            updated_console.substr(updated_console.len() - DOS_FILE_TEXT.len(),
                                                   updated_console.len() - 1) == DOS_FILE_TEXT)
                        dos_file_seen <= 1;
                    prompt_tail <= {prompt_tail[15:0], debug_byte};
                    if ({prompt_tail, debug_byte} == dos_prompt) begin
                        if (dos_prompt_reads == 0) begin
                            assert (kernel_checked && ram[20'h41a] == 8'h1e && ram[20'h41c] == 8'h1e)
                                else $fatal(1, "unexpected first DOS prompt state");
                            dos_prompt_reads <= disk_reads;
                        end else begin
                            assert (disk_reads > dos_prompt_reads && dos_file_seen)
                                else $fatal(1, "DOS file read did not return expected result: %s", updated_console);
                            dos_done <= 1;
                        end
                    end
                end
            end else if (debug_valid) begin
                assert (debug_count < 6 &&
                        ((timeout_ata && debug_count == 5) ? debug_byte == 8'hee :
                                                           debug_byte == EXPECTED[debug_count]))
                    else $fatal(1, "guest marker %0d was %02h", debug_count, debug_byte);
                debug_count <= debug_count + 1;
            end
        end
    end

    `include "native_refresh.svh"
    string rom, disk, kernel_path;
    int source_fd, bytes_read;
    logic [15:0] end_ip;
    logic measure;
    int unsigned guest_tick, first_tick, first_refresh;
    always @(posedge clk) begin
        if (reset) begin
            guest_tick <= 0;
            first_tick <= 0;
            first_refresh <= 0;
        end else if (cpu_tick) begin
            guest_tick <= guest_tick + 1;
            if (measure && bus.cpu.phase == 1 && bus.status == 13 && mem_address == 24'h1000) begin
                assert (first_tick == 0) else $fatal(1, "unexpected return to benchmark entry");
                first_tick <= guest_tick;
                first_refresh <= refreshes;
            end
        end
    end
    initial begin
        reset = 1;
        dos = $test$plusargs("freedos");
        fixed_disk = $test$plusargs("fixed");
        slow_ata = $test$plusargs("slowata");
        write_ata = $test$plusargs("writeata");
        timeout_ata = $test$plusargs("timeoutata");
        if (!$value$plusargs("rom=%s", rom)) $fatal(1, "missing boot ROM path");
        measure = $value$plusargs("endip=%h", end_ip);
        sweeping = $test$plusargs("refresh");
        if (!sweeping && !measure && !$value$plusargs("disk=%s", disk)) $fatal(1, "missing boot sector path");
        $readmemh(rom, ram);
        if (dos) begin
            disk_fd = $fopen(disk, "rb");
            if (disk_fd == 0) $fatal(1, "cannot open FreeDOS image");
            if ($fseek(disk_fd, 0, 2) != 0 || $ftell(disk_fd) != (fixed_disk ? FIXED_SECTORS : DOS_SECTORS) * 512)
                $fatal(1, "unexpected FreeDOS disk size");
            if ($fseek(disk_fd, 0, 0) != 0 || $fread(boot_sector, disk_fd) != 512)
                $fatal(1, "missing boot sector reference");
            if (fixed_disk) begin
                if ($fseek(disk_fd, 63 * 512, 0) != 0 || $fread(vbr, disk_fd) != 512)
                    $fatal(1, "missing FAT16 VBR reference");
            end
            if (!$value$plusargs("kernel=%s", kernel_path)) $fatal(1, "missing reference kernel");
            source_fd = $fopen(kernel_path, "rb");
            if (source_fd == 0) $fatal(1, "cannot open reference kernel");
            bytes_read = $fread(kernel, source_fd);
            assert (bytes_read == KERNEL_BYTES && $fgetc(source_fd) == -1)
                else $fatal(1, "wrong kernel size");
            $fclose(source_fd);
        end else if (!measure && !sweeping) begin
            $readmemh(disk, boot_sector);
        end
        repeat (8) @(negedge clk);
        reset = 0;
        if (sweeping) begin
            refresh_test();
            $finish;
        end else if (measure) begin
            for (int i = 0; i < 1_000_000 && !halted; i++) @(negedge clk);
            assert (halted && bus.cpu.cpu.ip == end_ip && first_tick != 0 && !unsupported)
                else $fatal(1, "benchmark did not reach expected HLT");
            $display("NEAT ticks=%0d refreshes=%0d", guest_tick - first_tick, refreshes - first_refresh);
            $finish;
        end else if (dos) begin
            for (int i = 0; i < 500_000_000 && !(dos_done && kbc_reads == KEY_EVENTS); i++) begin
                @(negedge clk);
                if (halted && !bus.cpu.cpu.flags[9]) break;
                if (i != 0 && i % 25_000_000 == 0) begin
                    int tail_start;
                    tail_start = console.len() > 160 ? console.len() - 160 : 0;
                    $display("PC286 AT FreeDOS: clock=%0d CS:IP=%04h:%04h disk beats=%0d IRQ0=%0d IRQ1=%0d BDA ticks=%08h console tail=%s",
                             i, bus.cpu.cpu.cs, bus.cpu.cpu.ip, disk_reads, dos_timer_interrupts, dos_keyboard_interrupts,
                             {ram[20'h46f], ram[20'h46e], ram[20'h46d], ram[20'h46c]},
                             console.substr(tail_start, console.len() - 1));
                    $fflush();
                end
            end
            assert (dos_done && refreshes > 1000 && dos_timer_interrupts > 0 && irq_cycles == irq_requests &&
                    key_events_sent == KEY_EVENTS && dos_keyboard_interrupts == KEY_EVENTS && kbc_reads == KEY_EVENTS)
                else $fatal(1, "AT FreeDOS stopped at %04h:%04h, disk beats=%0d, console=%s",
                            bus.cpu.cpu.cs, bus.cpu.cpu.ip, disk_reads, console);
            $display("PC286 AT FreeDOS: TYPE FESXT.TXT entered through the 8042 (%0d IRQ1s), read through ATA and returned to the prompt",
                     dos_keyboard_interrupts);
            $fclose(disk_fd);
            $finish;
        end else if (timeout_ata) begin
            for (int i = 0; i < 500_000_000 && !(debug_count == 6 && halted); i++) @(negedge clk);
            assert (debug_count == 6 && halted && disk_reads == 0 && pio_words == 0 && !unsupported)
                else $fatal(1, "unresponsive ATA disk did not produce the bounded BIOS error");
            $display("PC286 AT bus: unresponsive disk returned the BIOS error");
            $finish;
        end else begin
            for (int i = 0; i < (slow_ata ? 60_000_000 : 300_000) &&
                 !(debug_count == 6 && halted && (!write_ata || disk_writes == 64)); i++)
                @(negedge clk);
            assert (debug_count == 6 && halted && (!write_ata || disk_writes == 64))
                else $fatal(1, "AT boot stopped at marker %0d with %0d acknowledgements and %0d PIO words",
                            debug_count, irq_requests, pio_words);
            assert (saw_reset_alias && irq_requests == 2 && irq_cycles == 2 &&
                    port_b_writes == 2 && port_b_reads == 2 && port_b_direct == 3 && speaker_edges > 4 &&
                    disk_reads == 64 && pio_words == 256)
                else $fatal(1, "missing or repeated AT bus cycle");
            if (write_ata)
                assert (disk_writes == 64 && pio_write_words == 256)
                    else $fatal(1, "incomplete ATA write: %0d beats, %0d words", disk_writes, pio_write_words);
            assert (at_configured && saw_rom && saw_wait_ram && saw_fast_ram && refreshes > 16)
                else $fatal(1, "missing NEAT mode or refresh");
            // One RAM wait and SYSCLK alignment put 22 guest clocks between accesses.
            assert (port_b_spacing == 183 || port_b_spacing == 184)
                else $fatal(1, "port B IN/OR/OUT spacing %0d", port_b_spacing);
            for (int i = 0; i < 512; i++)
                assert (ram[32'h0600 + i] == boot_sector[i])
                    else $fatal(1, "boot sector byte %0d differs in guest RAM", i);
            $display("PC286 AT bus PASS: A20, byte lanes, PIT speaker, separate PIC INTA pulses and IRET");
            $display("PC286 AT bus port B IN/OR/OUT spacing: %0d fabric clocks at 100 MHz", port_b_spacing);
            $display("PC286 AT bus boot: executed verified 512-byte sector from ATA LBA %0d", SMOKE_LBA);
            if (write_ata) $display("PC286 AT bus write: verified 512 bytes and preserved BP");
            if (slow_ata) $display("PC286 AT bus boot: served the first disk read after 500 ms");
            $finish;
        end
    end
endmodule
