// SPDX-License-Identifier: GPL-2.0-or-later
// FES Commodore 64 motherboard in the 52.224 MHz system domain.
// The 6510 is the shared NMOS 6502 plus the processor port. Phi2 is a
// fractional enable at the region's rate. Video is scanned in the HDMI domain.
`include "c64_bus.vh"

`include "c64_timing.vh"

module c64_machine #(
    parameter integer SYSTEM_CLOCK_HZ = 52_224_000,
    // Simulations may fix the CPU clock; 0 follows the region.
    parameter integer CPU_CLOCK_HZ = 0
) (
`ifdef FES_C64_EXTERNAL_MEDIUM_SIM
    // Explicit simulation oracle; normal builds use the internal RTL medium.
    input wire drive_flux,
`endif
    input  wire        clk_sys,
    input  wire        reset,
    // C64_REGION_* (c64_timing.vh); changes only while reset is held.
    input  wire [1:0]  region,
    // 0 fits the MOS6581 and 1 the MOS8580; changes only while reset is held.
    input  wire        sid_8580,
    input  wire [143:0] keyboard_rows,
    input  wire [15:0] controller_buttons,
    input  wire [17:0] media_write_addr,
    input  wire [15:0] media_write_data,
    input  wire [1:0]  media_write_enable,
    input  wire        snapshot_req,
    output wire        snapshot_ready,
    input  wire [17:0] snapshot_addr,
    output wire [7:0]  snapshot_data,
    input  wire        media_frozen,
    output wire        media_write_busy, media_changed,
    input  wire        tape_ready,
    input  wire [24:0] tape_size,
    output wire        tape_fetch,
    output wire [23:0] tape_addr,
    input  wire        tape_fetch_ready,
    input  wire [7:0]  tape_byte,
    input  wire        disk_ready,
    output wire [`C64_BUS_REQ-1:0] slot1_request,
    output wire [`C64_BUS_REQ-1:0] slot2_request,
    input  wire [`C64_BUS_RSP-1:0] slot1_response,
    input  wire [`C64_BUS_RSP-1:0] slot2_response,
    input  wire        video_clk,
    output wire [7:0]  red,
    output wire [7:0]  green,
    output wire [7:0]  blue,
    output wire        de,
    output wire        hsync,
    output wire        vsync,
    output wire signed [15:0] audio_sample,
    output reg  [7:0]  debug_stage,
    output reg  [7:0]  debug_error,
    output wire [7:0]  debug_iec,
    output wire [15:0] debug_pc
);
    // The fastest Phi2 the clock ratios below must allow for.
    localparam integer MAX_CPU_HZ = CPU_CLOCK_HZ != 0 ? CPU_CLOCK_HZ : `C64_PALN_CPU_HZ;
    localparam integer PHASE_BITS = 27;
    // The region's rates, registered so that no path starts at the setting.
    function automatic integer region_cpu_hz(input [1:0] value);
        region_cpu_hz = CPU_CLOCK_HZ != 0 ? CPU_CLOCK_HZ :
            value == `C64_REGION_PAL ? `C64_PAL_CPU_HZ :
            value == `C64_REGION_PALN ? `C64_PALN_CPU_HZ : `C64_NTSC_CPU_HZ;
    endfunction
    reg [PHASE_BITS-1:0] cpu_step = PHASE_BITS'(region_cpu_hz(`C64_REGION_PAL));
    reg [PHASE_BITS-1:0] cpu_enable_at = PHASE_BITS'(SYSTEM_CLOCK_HZ - 2 * region_cpu_hz(`C64_REGION_PAL));
    reg sid_8580_q = 1'b0;
    always @(posedge clk_sys) begin
        sid_8580_q <= sid_8580;
        cpu_step <= PHASE_BITS'(region_cpu_hz(region));
        cpu_enable_at <= PHASE_BITS'(SYSTEM_CLOCK_HZ - 2 * region_cpu_hz(region));
    end
    reg [PHASE_BITS-1:0] cpu_phase = 0;
    wire [PHASE_BITS:0] cpu_phase_next = {1'b0, cpu_phase} + cpu_step;
    wire cpu_ce;
    generate if (SYSTEM_CLOCK_HZ > 2 * MAX_CPU_HZ) begin : registered_enable
        // Predict the next tick before updating phase. This keeps the original
        // pulse sequence and removes the phase adder from CPU RDY.
        reg enable = 0;
        always @(posedge clk_sys)
            enable <= !enable && cpu_phase >= cpu_enable_at;
        assign cpu_ce = enable;
    end else begin : direct_enable
        // Retain the original parameter behavior when enables may be adjacent.
        assign cpu_ce = cpu_phase_next >= SYSTEM_CLOCK_HZ;
    end endgenerate
    always @(posedge clk_sys)
        cpu_phase <= cpu_ce ? PHASE_BITS'(cpu_phase_next - SYSTEM_CLOCK_HZ)
                            : cpu_phase_next[PHASE_BITS-1:0];
    reg [5:0] cycle_clock = 0;
    always @(posedge clk_sys)
        if (cpu_ce) cycle_clock <= 6'd0;
        else if (cycle_clock != 6'd63) cycle_clock <= cycle_clock + 6'd1;
    // The bus strobe (cycle 26) and read sample (cycle 43) pulses are
    // predicted one edge ahead into registers, like the Phi enable: the same
    // pulses, without the cycle counter compare in the device write, read
    // and interrupt paths. A Phi enable never follows cycles 25 or 42.
    reg bus_strobe = 1'b0;
    reg bus_sample = 1'b0;
    always @(posedge clk_sys) begin
        bus_strobe <= cycle_clock == 6'd25 && !cpu_ce;
        bus_sample <= cycle_clock == 6'd42 && !cpu_ce;
    end
    // Each CIA gets its own predicted write strobe: the same edge-26 pulse,
    // already qualified by direction and chip select, so the register sits
    // beside the CIA instead of at the end of the shared strobe's fanout.
    wire bus_we;
    reg cia1_we = 1'b0;
    reg cia2_we = 1'b0;
    wire sel_cia1_q, sel_cia2_q;
    // The register select and write data are also copied beside each CIA:
    // they change at the CPU enable and are consumed at edge 26 or 43.
    reg [3:0] cia1_rs = 4'd0;
    reg [3:0] cia2_rs = 4'd0;
    reg [7:0] cia1_din = 8'd0;
    reg [7:0] cia2_din = 8'd0;
    always @(posedge clk_sys) begin
        cia1_we <= cycle_clock == 6'd25 && !cpu_ce && bus_we && sel_cia1_q;
        cia2_we <= cycle_clock == 6'd25 && !cpu_ce && bus_we && sel_cia2_q;
        cia1_rs <= bus_addr[3:0];
        cia2_rs <= bus_addr[3:0];
        cia1_din <= bus_wdata;
        cia2_din <= bus_wdata;
    end

    reg [3:0] reset_hold = 4'hf;
    always @(posedge clk_sys)
        if (reset) reset_hold <= 4'hf;
        else if (cpu_ce && reset_hold != 4'd0) reset_hold <= reset_hold - 4'd1;
    wire system_reset = reset || reset_hold != 4'd0;
    reg [1:0] reset_writes = 2'd3;
    always @(posedge clk_sys)
        if (system_reset) reset_writes <= 2'd3;
        else if (cpu_ce && reset_writes != 2'd0) reset_writes <= reset_writes - 2'd1;

    wire [15:0] cpu_ab;
    wire [7:0] cpu_do;
    wire cpu_we;
    reg bus_we_q = 1'b0;
    assign bus_we = bus_we_q;
    wire vic_ba_n;
    // The synchronous CPU prepares the following bus cycle. Only a write
    // already on the bus can finish under BA; a prepared write must not
    // retire its preceding operand read while that read is stalled.
    // Phase26 guest writes commit27 SYS edges after the previous CPU enable.
    // BA can be captured on edge28 and consumed on edge29. Shorter periods
    // retain the direct path, including adjacent-enable parameter modes.
    wire cpu_ba_n;
    generate if (SYSTEM_CLOCK_HZ / MAX_CPU_HZ >= 29) begin : prepared_cpu_ba
        reg value = 1'b1;
        always @(posedge clk_sys) value <= vic_ba_n;
        assign cpu_ba_n = value;
    end else begin : direct_cpu_ba
        assign cpu_ba_n = vic_ba_n;
    end endgenerate
    wire cpu_run_ce=cpu_ce&&(cpu_ba_n||bus_we);
    reg [7:0] cpu_di = 8'hff;
    wire irq_n, nmi_n;
    cpu6502 cpu (
        .clk(clk_sys), .reset(system_reset), .AB(cpu_ab), .DI(cpu_di),
        .DO(cpu_do), .WE(cpu_we), .IRQ(irq_n), .NMI(nmi_n), .RDY(cpu_run_ce), .SO(1'b1)
    );
    assign debug_pc = cpu_ab;

    reg [15:0] bus_addr = 16'h0000;
    reg [7:0] bus_wdata = 8'h00;
    always @(posedge clk_sys)
        if (cpu_run_ce) begin
            bus_addr <= cpu_ab;
            bus_wdata <= cpu_do;
            bus_we_q <= cpu_we && reset_writes == 2'd0 && !system_reset;
        end else if(cpu_ce) bus_we_q <= 0;

    reg [7:0] ddr = 8'h00;
    reg [7:0] pr = 8'h00;
    wire tape_sense_n, tape_flag;
    wire [7:0] port_eff = {
        ddr[7] ? pr[7] : 1'b1, ddr[6] ? pr[6] : 1'b1,
        ddr[5] ? pr[5] : 1'b1, ddr[4] ? pr[4] : tape_sense_n,
        ddr[3] ? pr[3] : 1'b1, ddr[2] ? pr[2] : 1'b1,
        ddr[1] ? pr[1] : 1'b1, ddr[0] ? pr[0] : 1'b1
    };
    wire loram = port_eff[0];
    wire hiram = port_eff[1];
    wire charen = port_eff[2];

    // The sockets are frozen in reserved rectangles far from the machine, so
    // their registered responses are sampled once more here, beside the
    // consumers. One extra SYS edge is invisible at the bus level: a response
    // to the strobe at edge 26 is read at edge 43, and the cartridge control
    // and interrupt lines only change in reply to a strobe.
    reg [`C64_BUS_RSP-1:0] slot1_rsp = 0;
    reg [`C64_BUS_RSP-1:0] slot2_rsp = 0;
    always @(posedge clk_sys) begin
        slot1_rsp <= slot1_response;
        slot2_rsp <= slot2_response;
    end
    wire exrom = slot1_rsp[`C64_BUS_EXROM] | slot2_rsp[`C64_BUS_EXROM];
    wire game = slot1_rsp[`C64_BUS_GAME] | slot2_rsp[`C64_BUS_GAME];
    wire ultimax = game && !exrom;
    wire cart16 = game && exrom;
    wire cart8 = !game && exrom;
    wire cart_irq = slot1_rsp[`C64_BUS_IRQ] | slot2_rsp[`C64_BUS_IRQ];
    wire cart_nmi = slot1_rsp[`C64_BUS_NMI] | slot2_rsp[`C64_BUS_NMI];
    wire [7:0] cart_data = slot1_rsp[`C64_BUS_DRIVE] ? slot1_rsp[`C64_BUS_RD]
                                                     : slot2_rsp[`C64_BUS_RD];
    wire cart_hit = slot1_rsp[`C64_BUS_DRIVE] | slot2_rsp[`C64_BUS_DRIVE];

    // The address decode is registered one system edge after the bus address
    // changes at the CPU enable. Every consumer samples it at edge 26 or
    // later, or reads data that is itself sampled at edge 27 or later, so the
    // registered decode is invisible at the bus level and keeps the port,
    // cartridge-map and address compare out of the device read mux path.
    wire a000_c = bus_addr[15:13] == 3'b101;
    wire e000_c = bus_addr[15:13] == 3'b111;
    wire roml_c = bus_addr[15:13] == 3'b100;
    wire d000_c = bus_addr[15:12] == 4'hD;
    wire show_io_c = d000_c && (ultimax || (!ultimax && charen && (loram || hiram)));
    wire show_char_c = d000_c && !ultimax && !show_io_c && (loram || hiram);
    wire show_basic_c = a000_c && hiram && loram && !cart16 && !ultimax;
    wire show_kernal_c = e000_c && hiram && !ultimax;
    reg a000 = 1'b0, e000 = 1'b0, roml = 1'b0, d000 = 1'b0;
    reg show_io = 1'b0, show_char = 1'b0, show_basic = 1'b0, show_kernal = 1'b0;
    reg sel_vic = 1'b0, sel_sid = 1'b0, sel_color = 1'b0, sel_cia1 = 1'b0, sel_cia2 = 1'b0;
    assign sel_cia1_q = sel_cia1;
    assign sel_cia2_q = sel_cia2;
    reg sel_port = 1'b0, basic_window = 1'b0, ultimax_open = 1'b0;
    always @(posedge clk_sys) begin
        a000 <= a000_c;
        e000 <= e000_c;
        roml <= roml_c;
        d000 <= d000_c;
        show_io <= show_io_c;
        show_char <= show_char_c;
        show_basic <= show_basic_c;
        show_kernal <= show_kernal_c;
        sel_vic <= show_io_c && bus_addr[11:10] == 2'b00;
        sel_sid <= show_io_c && bus_addr[11:10] == 2'b01;
        sel_color <= show_io_c && bus_addr[11:10] == 2'b10;
        sel_cia1 <= show_io_c && bus_addr[15:8] == 8'hDC;
        sel_cia2 <= show_io_c && bus_addr[15:8] == 8'hDD;
        sel_port <= bus_addr[15:1] == 15'h0000;
        basic_window <= a000_c;
        ultimax_open <= ultimax && !roml_c && !e000_c && !d000_c && bus_addr >= 16'h1000;
    end
    wire ram_we = bus_strobe && bus_we && !show_io && !sel_port;

    reg [`C64_BUS_REQ-1:0] request = 0;
    always @(posedge clk_sys) begin
        if (bus_strobe) begin
            request[`C64_BUS_A] <= bus_addr;
            request[`C64_BUS_D] <= bus_wdata;
            request[`C64_BUS_READ] <= ~bus_we;
            request[`C64_BUS_STROBE] <= 1'b1;
            request[`C64_BUS_RESET] <= system_reset;
            request[`C64_BUS_ROML] <= roml && (cart8 || cart16 || ultimax);
            request[`C64_BUS_ROMH] <= (cart16 && a000) || (ultimax && e000);
            request[`C64_BUS_IO1] <= show_io && bus_addr[15:8] == 8'hDE;
            request[`C64_BUS_IO2] <= show_io && bus_addr[15:8] == 8'hDF;
            request[`C64_BUS_BA] <= vic_ba_n;
        end else
            request[`C64_BUS_STROBE] <= 1'b0;
        if (bus_strobe && bus_we && bus_addr == 16'h0000) ddr <= bus_wdata;
        if (bus_strobe && bus_we && bus_addr == 16'h0001) pr <= bus_wdata;
        if (reset) begin
            ddr <= 8'h00;
            pr <= 8'h00;
            debug_stage <= 8'h00;
            debug_error <= 8'h00;
        end else if (bus_strobe && bus_we && bus_addr == 16'hC000) begin
            debug_stage <= bus_wdata;
        end else if (bus_strobe && bus_we && bus_addr == 16'hC001)
            debug_error <= bus_wdata;
    end

    function automatic [`C64_BUS_REQ-1:0] rom_socket;
        input [`C64_BUS_REQ-1:0] req;
        begin
            rom_socket = req;
            rom_socket[`C64_BUS_IO1] = 1'b0;
            rom_socket[`C64_BUS_IO2] = 1'b0;
        end
    endfunction
    function automatic [`C64_BUS_REQ-1:0] io_socket;
        input [`C64_BUS_REQ-1:0] req;
        begin
            io_socket = req;
            io_socket[`C64_BUS_ROML] = 1'b0;
            io_socket[`C64_BUS_ROMH] = 1'b0;
        end
    endfunction
    assign slot1_request = rom_socket(request);
    assign slot2_request = io_socket(request);

    wire [7:0] ram_q, rom_q;
    wire [13:0] drive_rom_address;
    wire [7:0] drive_rom_data;
    wire [15:0] video_ram_addr;
    wire [7:0] video_ram_q, video_char_q;
    reg video_char_selected;
    always @(posedge clk_sys)
        video_char_selected <= !video_ram_addr[14] && video_ram_addr[13:12]==2'b01;
    c64_ram main_ram (
        .clk_a(clk_sys), .addr_a(bus_addr), .wdata_a(bus_wdata), .we_a(ram_we), .q_a(ram_q),
        .clk_b(clk_sys), .addr_b(video_ram_addr), .q_b(video_ram_q)
    );
    wire [14:0] rom_address = show_char ? {3'b100,bus_addr[11:0]} :
        basic_window ? {2'b00,bus_addr[12:0]} : {2'b01,bus_addr[12:0]};
    c64_rom rom (
        .clk(clk_sys), .address(rom_address), .data(rom_q),
        .video_clk(clk_sys), .video_address(video_ram_addr[11:0]), .video_data(video_char_q),
        .drive_address(drive_rom_address), .drive_data(drive_rom_data)
    );

    wire [7:0] cia1_pa, cia1_pb, cia1_ddra, cia1_ddrb, cia1_dout;
    wire [7:0] cia2_pa, cia2_pb, cia2_ddra, cia2_ddrb, cia2_dout;
    wire cia1_irq, cia2_irq;
    wire [4:0] joy2 = {controller_buttons[4], controller_buttons[3], controller_buttons[2],
                       controller_buttons[1], controller_buttons[0]};
    wire [4:0] joy1 = {controller_buttons[12], controller_buttons[11], controller_buttons[10],
                       controller_buttons[9], controller_buttons[8]};
    // Joystick switches short CIA1 port pins to ground. The pins are
    // wired-AND, so a closed switch reads low even where the DDR drives the
    // pin high, as the KERNAL leaves DDRA at $FF.
    wire [7:0] pa1_low = (cia1_ddra & ~cia1_pa) | {3'b000, joy2};
    wire [7:0] key_rows;
    c64_keyboard keyboard (
        .rows(keyboard_rows), .columns_low(pa1_low), .rows_low(key_rows)
    );
    wire [7:0] pb1_low = (cia1_ddrb & ~cia1_pb) | (~cia1_ddrb & key_rows) | {3'b000, joy1};
    // The power-supply TOD input is 50 Hz (PAL) or 60 Hz (NTSC), independent of raster timing
    // and CPU RDY stalls. Accumulating on the free-running Phi enable retains
    // fractional periods at non-integral CPU clock rates.
    function automatic integer region_tod_hz(input [1:0] value);
        region_tod_hz = value == `C64_REGION_PAL ? `C64_PAL_TOD_HZ :
            value == `C64_REGION_PALN ? `C64_PALN_TOD_HZ : `C64_NTSC_TOD_HZ;
    endfunction
    localparam integer TOD_PHASE_BITS = $clog2(MAX_CPU_HZ + `C64_NTSC_TOD_HZ);
    reg signed [31:0] tod_due_at = region_cpu_hz(`C64_REGION_PAL) - `C64_PAL_TOD_HZ;
    reg [5:0] tod_step = `C64_PAL_TOD_HZ;
    always @(posedge clk_sys) begin
        tod_due_at <= region_cpu_hz(region) - region_tod_hz(region);
        tod_step <= 6'(region_tod_hz(region));
    end
    reg [TOD_PHASE_BITS-1:0] tod_phase;
    // The accumulator only moves on Phi. When an idle SYS edge always follows
    // Phi, the compare is registered between enables and the tick stays the
    // same pulse without the compare in the CIA alarm/interrupt paths.
    // Adjacent enables have no such edge: a wrap would leave the registered
    // compare high and the next Phi would emit a second tick.
    wire tod_compare = tod_phase >= tod_due_at;
    wire tod_tick;
    generate if (SYSTEM_CLOCK_HZ > 2 * MAX_CPU_HZ) begin : registered_tod
        reg tod_due = 1'b0;
        always @(posedge clk_sys)
            tod_due <= tod_compare;
        assign tod_tick = cpu_ce && tod_due;
    end else begin : direct_tod
        assign tod_tick = cpu_ce && tod_compare;
    end endgenerate
    always @(posedge clk_sys) begin
        if (system_reset) tod_phase <= 0;
        else if (cpu_ce)
            tod_phase <= tod_tick ? TOD_PHASE_BITS'(tod_phase - tod_due_at)
                                 : TOD_PHASE_BITS'(tod_phase + tod_step);
    end

    c64_tape tape (
        .clk(clk_sys), .reset(system_reset), .phi(cpu_ce), .motor(!port_eff[5]),
        .mounted(tape_ready), .size(tape_size), .sense_n(tape_sense_n), .flag(tape_flag),
        .fetch(tape_fetch), .address(tape_addr), .accepted(tape_fetch_ready), .data(tape_byte)
    );
    c64_cia cia1 (
        .flag_fall(tape_flag),
        .clk(clk_sys), .phi(cpu_ce), .tod_tick(tod_tick), .reset(system_reset), .cs(sel_cia1),
        .we(cia1_we), .reading(!bus_we), .read_sample(bus_sample),
        .rs(cia1_rs), .din(cia1_din),
        .dout(cia1_dout), .pa_pin(~pa1_low), .pb_pin(~pb1_low),
        .pa_reg(cia1_pa), .pb_reg(cia1_pb), .pa_ddr(cia1_ddra), .pb_ddr(cia1_ddrb),
        .irq(cia1_irq)
    );

    wire dev_clk_low, dev_data_low;
    wire cpu_clk_low = cia2_ddra[4] & cia2_pa[4];
    wire cpu_data_low = cia2_ddra[5] & cia2_pa[5];
    wire drive_ref_ce;
    wire [7:0] drive_pins, drive_ddr;
    wire [15:0] drive_pc;
    wire [7:0] drive_data, drive_pa, drive_pa_ddr;
    wire read_ready_n, writable;
    wire drive_sync, drive_ready_n, drive_reading, drive_enabled;
    c64_drive1541 drive (
        .clk(clk_sys), .reset(system_reset),
        .atn_low(cia2_ddra[3] & cia2_pa[3]),
        .host_clock_low(cpu_clk_low), .host_data_low(cpu_data_low),
        .drive_clock_low(dev_clk_low), .drive_data_low(dev_data_low),
        .disk_data(drive_data), .disk_pb({!drive_sync,2'b11,writable,4'b1111}),
        .byte_ready_n(drive_ready_n), .disk_pa_out(drive_pa), .disk_pa_ddr(drive_pa_ddr),
        .disk_pb_out(drive_pins), .disk_pb_ddr(drive_ddr),
        .byte_ready_enable(drive_enabled), .read_mode(drive_reading),
        .debug_pc(drive_pc), .phi(), .ref_ce(drive_ref_ce),
        .rom_address(drive_rom_address), .rom_data(drive_rom_data)
    );
    c64_gcr_read reader (
        .clk(clk_sys), .reset(system_reset), .ref_ce(drive_ref_ce), .flux(drive_flux),
        .motor(drive_pins[2]), .reading(drive_reading), .ready_enable(drive_enabled),
        .density(drive_pins[6:5]), .data(drive_data), .sync_found(drive_sync),
        .byte_ready_n(read_ready_n), .bit_sample()
    );
    assign debug_iec = {drive_sync, drive_ready_n, 4'b0, dev_clk_low, dev_data_low};
`ifndef FES_C64_EXTERNAL_MEDIUM_SIM
    wire drive_flux;
    wire [17:0] disk_addr;
    wire [7:0] disk_byte;
    wire medium_cache_ready;
    wire [6:0] medium_halftrack;
    wire [21:0] medium_rotation;
    wire [12:0] medium_byte_addr;
    wire [7:0] medium_byte;
    wire [17:0] guest_addr;
    wire [7:0] guest_data;
    wire guest_write;
    wire guest_accepted = 1'b1;
    wire drive_read;
    c64_disk_store disk (
        .clk(clk_sys), .write_addr(guest_write ? guest_addr : media_write_addr),
        .write_data(guest_write ? {8'd0,guest_data} : media_write_data),
        .write_enable(guest_write ? 2'b01 : media_write_enable),
        .snapshot_req(snapshot_req), .snapshot_ready(snapshot_ready),
        .snapshot_addr(snapshot_addr), .snapshot_data(snapshot_data),
        .drive_read(drive_read), .read_addr(disk_addr), .read_data(disk_byte)
    );
    wire [9:0] write_block;
    wire [1:0] track_zone;
    wire flushing, write_ready_n;
    c64_gcr_write writer (
        .clk(clk_sys), .reset(system_reset), .ref_ce(drive_ref_ce),
        .motor(drive_pins[2]), .reading(drive_reading), .ready_enable(drive_enabled),
        .density(drive_pins[6:5]), .pa(drive_pa), .pa_ddr(drive_pa_ddr),
        .ready_n(write_ready_n), .mounted(disk_ready), .frozen(media_frozen),
        .cache_ready(medium_cache_ready), .write_block(write_block), .track_zone(track_zone),
        .writable(writable), .busy(media_write_busy), .flushing(flushing), .changed(media_changed),
        .address(guest_addr), .data(guest_data), .request(guest_write), .accepted(guest_accepted)
    );
    assign drive_ready_n = drive_reading ? read_ready_n : write_ready_n;
    c64_d64_medium disk_medium (
        .clk(clk_sys), .reset(reset), .ref_ce(drive_ref_ce), .disk_ready(disk_ready && !flushing),
        .drive_pins(drive_pins), .drive_ddr(drive_ddr),
        .disk_addr(disk_addr), .disk_data(disk_byte), .drive_read(drive_read), .flux(drive_flux),
        .cache_ready(medium_cache_ready), .halftrack(medium_halftrack),
        .rotation(medium_rotation), .debug_byte_addr(medium_byte_addr), .debug_byte(medium_byte),
        .write_block(write_block), .track_zone(track_zone)
    );
`else
    assign writable = 0;
    assign drive_ready_n = read_ready_n;
    assign media_changed = 0;
    assign media_write_busy = 0;
    assign snapshot_ready = 0;
    assign snapshot_data = 0;
`endif
    wire [7:0] pa2_pin = {~(cpu_data_low | dev_data_low), ~(cpu_clk_low | dev_clk_low),
                          (cia2_ddra[5:0] & cia2_pa[5:0]) | (~cia2_ddra[5:0] & 6'h3F)};
    c64_cia cia2 (
        .flag_fall(1'b0),
        .clk(clk_sys), .phi(cpu_ce), .tod_tick(tod_tick), .reset(system_reset), .cs(sel_cia2),
        .we(cia2_we), .reading(!bus_we), .read_sample(bus_sample),
        .rs(cia2_rs), .din(cia2_din),
        .dout(cia2_dout), .pa_pin(pa2_pin), .pb_pin(8'hFF),
        .pa_reg(cia2_pa), .pb_reg(cia2_pb), .pa_ddr(cia2_ddra), .pb_ddr(cia2_ddrb),
        .irq(cia2_irq)
    );

    wire [7:0] vic_dout, color_dout;
    wire vic_irq;
    wire signed [15:0] sid_sample;
    wire [7:0] sid_dout;
    c64_vic vic (
        .clk_sys(clk_sys), .region(region), .phi(cpu_ce), .pixel_clk(video_clk), .reset(system_reset),
        .cs(sel_vic), .we(bus_strobe && bus_we && sel_vic),
        .reading(!bus_we), .read_sample(bus_sample), .addr(bus_addr[5:0]),
        .din(bus_wdata), .dout(vic_dout),
        .color_cs(sel_color), .color_addr(bus_addr[9:0]), .color_din(bus_wdata),
        .color_we(bus_strobe && bus_we && sel_color), .color_dout(color_dout),
        .cycle_clock(cycle_clock),.cpu_bus_data(bus_we?bus_wdata:read_data),.ba_n(vic_ba_n),
        .bank(~pa2_pin[1:0]), .ram_addr(video_ram_addr), .ram_data(video_char_selected?video_char_q:video_ram_q),
        .red(red), .green(green), .blue(blue), .de(de), .hsync(hsync), .vsync(vsync),
        .raster(), .irq(vic_irq)
    );
    // One idle SYS edge prepares oscillator phase and the first envelope
    // state transition before Phi. Shorter ratios retain both direct paths.
    // The three voice waveform lookup/finish stages run on Phi+1..Phi+9.
    // The motherboard samples a SID write at edge 27. A sequenced CONTROL
    // write finishes two edges later (edge 29) and needs one idle edge
    // (edge 30) to refresh the prepared phase before the next Phi, so
    // sequencing requires a minimum interval of 31. A 30-edge gap consumes
    // the pre-feedback sum and can false-sync another voice. Audio captures
    // at Phi+10 and starts at Phi+11: the reSID chain completes 39 edges
    // later and the default filter sooner, so require at least 51 edges
    // between Phi edges so that result and idle state precede the next
    // transaction. Native PAL cadence is 53/54 SYS edges. The NTSC 51/52-edge
    // cadence also accommodates the default SVF, which finishes 28 edges
    // after start (Phi+39). Keep the fallback for faster diagnostic clocks.
    c64_sid #(
        .PREPARE_PHASE(SYSTEM_CLOCK_HZ / MAX_CPU_HZ >= 2),
        .PREPARE_ENVELOPE(SYSTEM_CLOCK_HZ / MAX_CPU_HZ >= 2),
        .SEQUENCE_VOICES(SYSTEM_CLOCK_HZ / MAX_CPU_HZ >= 31),
        .FILTER_AUDIO(SYSTEM_CLOCK_HZ / MAX_CPU_HZ >= 51),
        .RESID_FILTER(1'b0)
    ) sid (
        .clk(clk_sys), .sid_8580(sid_8580_q), .phi(cpu_ce), .reset(system_reset), .cs(sel_sid),
        .we(bus_strobe && bus_we && sel_sid), .addr(bus_addr[4:0]), .din(bus_wdata),
        .dout(sid_dout), .sample(sid_sample)
    );
    assign audio_sample = sid_sample;
    assign irq_n = cart_irq | cia1_irq | vic_irq;
    assign nmi_n = cart_nmi | cia2_irq;

    wire [7:0] read_data =
        bus_addr == 16'h0000 ? ddr :
        bus_addr == 16'h0001 ? port_eff :
        sel_vic ? vic_dout :
        sel_sid ? sid_dout :
        sel_color ? color_dout :
        sel_cia1 ? cia1_dout :
        sel_cia2 ? cia2_dout :
        cart_hit ? cart_data :
        show_char ? rom_q :
        (show_basic || show_kernal) ? rom_q :
        ultimax_open ? 8'hFF :
        ram_q;

    always @(posedge clk_sys)
        if (bus_sample) cpu_di <= read_data;
endmodule
