// SPDX-License-Identifier: GPL-2.0-or-later
// Reduced Master System machine for the FES simple-computer Quartus bring-up.
//
// Package id is fes.sms (FogCast protocol.SystemSMS = "sms"). This is a Coleco
// / SG-1000 sibling, not a second console stack: fes_z80_nmos, the bounded
// TMS9918-style VDP fallback, dual-port RAM wrappers and the mailbox blob are the
// Coleco modules. The SMS first slice maps a 32 KiB fixed cartridge at
// 0x0000-0x7fff (legacy blob 1.0 still 1-16 KiB), 8 KiB RAM at c000 mirrored
// at e000, and wires the VDP interrupt to Z80 INT rather than NMI. There is
// no BIOS shim; the cartridge occupies 0x0000. The SMS-owned VDP adds Mode 4
// while retaining the legacy modes. The SN76489 is write-only on ports
// 0x7E/0x7F. Mappers, banked 48 KiB images and pause-NMI remain outside this
// slice.

`ifdef FES_SMS_OSS
`define FES_SMS_REGISTERED_MEDIA
`elsif QUARTUS
`define FES_SMS_REGISTERED_MEDIA
`endif

module sms_machine (
    input  wire        clk_sys,
    input  wire        reset,
    input  wire [39:0] keyboard,
    input  wire        media_ready,
    input  wire [15:0] media_size,
    input  wire [7:0]  media_data,
    output reg  [14:0] media_addr,
    input  wire [15:0] peek_addr,
    output reg  [7:0]  peek_data,
    output wire [7:0]  controller1_value,
    output wire [7:0]  controller2_value,
    output wire [7:0]  port_dc,
    output wire [7:0]  port_dd,
    output wire [7:0]  logical_x,
    output wire [7:0]  logical_y,
    output wire [5:0]  logical_pixel,
    output wire        logical_blank,
    output wire [7:0]  vdp_status,
    output wire [15:0] cpu_addr_debug,
    output wire        cpu_halt_n,
    output wire [9:0]  psg_tone0_period,
    output wire [3:0]  psg_tone0_atten,
    output wire [3:0]  psg_tone1_atten,
    output wire [3:0]  psg_tone2_atten,
    output wire [3:0]  psg_noise_atten,
    output wire        psg_tone0,
    output wire signed [15:0] psg_sample
);
    localparam [14:0] CARTRIDGE_LAST = 15'h7fff;

    reg       media_loaded;
    reg       reset_d;
    // MEDIA_COMMIT acknowledges the mailbox, not the subsequent cartridge
    // copy. An immediate host RELEASE must not let the CPU fetch partly
    // copied code or let the VDP run until the final write.
`ifdef FES_SMS_ROM_LINK
    wire      machine_reset = reset;
`else
    wire      machine_reset = reset || !media_ready || !media_loaded;
`endif
`ifdef FES_SMS_REGISTERED_MEDIA
    reg       media_data_valid;
    reg       media_request_done;
    reg [14:0] media_write_addr;
`endif

    wire [15:0] cpu_addr;
    wire [7:0] cpu_dout;
    reg  [7:0] cpu_din;
    wire nM1;
    wire nMREQ;
    wire nIORQ;
    wire nRD;
    wire nWR;
    wire nRFSH;
    wire nHALT;

    wire ce_cpu_p;
    wire ce_cpu_n;
    reg ce_vdp;
    reg [4:0] ce_counter;
    wire ce_raster;

    tms9918_raster_ce #(
        .SYSTEM_CLOCK_HZ(52_224_000)
    ) raster_timing (
        .clk(clk_sys),
        .reset(machine_reset),
        .raster_ce(ce_raster)
    );

    wire [7:0] vdp_cpu_dout;
    wire [8:0] vdp_raster_y;
    wire [7:0] vdp_raster_x;
    wire [5:0] vdp_raster_color;
    wire       vdp_raster_blank;
    wire       vdp_status_collision;
    wire       vdp_status_overflow;
    wire [4:0] vdp_status_fifth_index;
    wire       vdp_irq_n;
    reg        vdp_write_seen;
    wire       vdp_bus_ce = ce_cpu_n && (nWR || !vdp_write_seen);

    // The Z80 holds an OUT bus cycle across more than one negative CPU enable.
    // The VDP consumes a byte per strobe, so acknowledge a held write once.
    always @(posedge clk_sys) begin
        if (machine_reset || nIORQ || nWR)
            vdp_write_seen <= 1'b0;
        else if (vdp_bus_ce)
            vdp_write_seen <= 1'b1;
    end

    assign cpu_addr_debug = cpu_addr;
    assign cpu_halt_n = nHALT;
    assign logical_x = vdp_raster_x;
    assign logical_y = vdp_raster_y[7:0];
    assign logical_pixel = vdp_raster_color;
    assign logical_blank = vdp_raster_blank;
    assign vdp_status = {vdp_raster_blank, vdp_status_overflow,
                         vdp_status_collision, vdp_status_fifth_index};

    // SMS 8255 Port A/B. Keyboard bits 0..9 keep the Coleco first-slice
    // matrix: P1 Up/Right/Down/Left/Fire1, P2 the same. Active-low.
    assign port_dc = {keyboard[8], keyboard[7], keyboard[5], keyboard[4],
                      keyboard[1], keyboard[3], keyboard[2], keyboard[0]};
    assign port_dd = {6'b111111, keyboard[9], keyboard[6]};
    assign controller1_value = {3'b111, keyboard[4], keyboard[1],
                                keyboard[3], keyboard[2], keyboard[0]};
    assign controller2_value = {3'b111, keyboard[9], keyboard[6],
                                keyboard[8], keyboard[7], keyboard[5]};

    initial begin
`ifndef FES_SMS_ROM_LINK
        media_addr = 15'h0000;
        media_loaded = 1'b0;
        reset_d = 1'b0;
`endif
        vdp_write_seen = 1'b0;
`ifdef FES_SMS_REGISTERED_MEDIA
        media_data_valid = 1'b0;
        media_request_done = 1'b0;
        media_write_addr = 15'h0000;
`endif
        ce_vdp = 1'b0;
        ce_counter = 5'h00;
    end

    fes_z80_ce cpu_timing (
        .clk(clk_sys), .positive(ce_cpu_p), .negative(ce_cpu_n)
    );

    // Mode 4 retains the serial renderer's existing scanline budget.
    always @(negedge clk_sys) begin
        ce_counter <= ce_counter + 1'b1;
        ce_vdp <= !ce_counter[3:0];
    end

    fes_z80_nmos cpu (
        .reset(machine_reset), .clk(clk_sys),
        .ce_p(ce_cpu_p), .ce_n(ce_cpu_n),
        .wait_n(1'b1), .int_n(vdp_irq_n),
        .nmi_n(1'b1), .busrq_n(1'b1),
        .m1_n(nM1), .mreq_n(nMREQ), .iorq_n(nIORQ),
        .rd_n(nRD), .wr_n(nWR), .rfsh_n(nRFSH),
        .halt_n(nHALT), .busak_n(),
        .a(cpu_addr), .dout(cpu_dout), .din(cpu_din),
        .illegal(), .retired(), .retire_pc(),
        .debug_pc(), .debug_sp(), .debug_af(), .debug_bc(),
        .debug_de(), .debug_hl(), .debug_ix(), .debug_iy(),
        .debug_ir(), .debug_iff(),
        .cycle_present(), .cycle_kind(), .cycle_t()
    );

    sms_vdp vdp (
        .clk(clk_sys),
        .reset(machine_reset),
        .cpu_ce(vdp_bus_ce),
        .cpu_iorq_n(nIORQ),
        .cpu_rd_n(nRD),
        .cpu_wr_n(nWR),
        .cpu_a(cpu_addr[7:0]),
        .cpu_din(cpu_dout),
        .cpu_dout(vdp_cpu_dout),
        .mode4_raster_ce(ce_vdp),
        .tms_raster_ce(ce_raster),
        .raster_x(vdp_raster_x),
        .raster_y(vdp_raster_y),
        .raster_color(vdp_raster_color),
        .raster_blank(vdp_raster_blank),
        .status_collision(vdp_status_collision),
        .status_overflow(vdp_status_overflow),
        .status_fifth_index(vdp_status_fifth_index),
        .irq_n(vdp_irq_n)
    );

    sms_psg psg (
        .clk(clk_sys),
        .reset(machine_reset),
        .ce(ce_cpu_p),
        .cpu_ce(vdp_bus_ce),
        .cpu_iorq_n(nIORQ),
        .cpu_wr_n(nWR),
        .cpu_a(cpu_addr[7:0]),
        .cpu_din(cpu_dout),
        .tone0_period(psg_tone0_period),
        .tone0_atten(psg_tone0_atten),
        .tone1_atten(psg_tone1_atten),
        .tone2_atten(psg_tone2_atten),
        .noise_atten(psg_noise_atten),
        .tone0(psg_tone0),
        .sample(psg_sample)
    );

    wire cpu_mem_read = !nMREQ && !nRD;
    wire cpu_io_read = !nIORQ && !nRD;
    wire cpu_mem_write = !nMREQ && !nWR;
    wire cpu_ram_select = cpu_addr[15:14] == 2'b11;
    wire cpu_cartridge_select = !cpu_addr[15];
    wire peek_ram_select = peek_addr[15:14] == 2'b11;
    wire peek_cartridge_select = !peek_addr[15];
`ifdef FES_SMS_ROM_LINK
    wire cpu_cartridge_mapped = cpu_cartridge_select;
    wire peek_cartridge_mapped = peek_cartridge_select;
`else
    wire cpu_cartridge_mapped = cpu_cartridge_select &&
        (media_size[15] || (cpu_addr[14:0] < media_size[14:0]));
    wire peek_cartridge_mapped = peek_cartridge_select &&
        (media_size[15] || (peek_addr[14:0] < media_size[14:0]));
`endif
    wire ppi_select = cpu_addr[7:2] == 6'b110111;

    wire [7:0] cartridge_read;
    wire [7:0] cartridge_peek;
    wire [7:0] ram_read;
    wire [7:0] ram_peek;
`ifdef FES_SMS_ROM_LINK
    always @* media_addr = 15'd0;
    sms_rom_link rom (
        .clk(clk_sys),
        .address(cpu_addr[14:0]), .data(cartridge_read),
        .peek_address(peek_addr[14:0]), .peek_data(cartridge_peek)
    );
`else
`ifdef FES_SMS_REGISTERED_MEDIA
    wire media_load_write = !media_loaded && media_ready && media_data_valid;
    wire [14:0] cartridge_address_a = media_load_write ? media_write_addr :
                                      cpu_addr[14:0];
    wire cartridge_wren_a = media_load_write;
`else
    wire media_load_active = !media_loaded && media_ready && media_size != 16'd0;
    wire [14:0] cartridge_address_a = media_load_active ? media_addr :
                                      cpu_addr[14:0];
    wire cartridge_wren_a = media_load_active;
`endif
    coleco_dpram #(
        .ADDRWIDTH(15),
        .NUMWORDS(32768)
    ) cartridge_ram (
        .clock(clk_sys),
        .address_a(cartridge_address_a),
        .data_a(media_data),
        .wren_a(cartridge_wren_a),
        .q_a(cartridge_read),
        .address_b(peek_addr[14:0]),
        .data_b(8'h00),
        .wren_b(1'b0),
        .q_b(cartridge_peek)
    );
`endif

    coleco_dpram #(
        .ADDRWIDTH(13),
        .NUMWORDS(8192)
    ) cpu_ram_block (
        .clock(clk_sys),
        .address_a(cpu_addr[12:0]),
        .data_a(cpu_dout),
        .wren_a(cpu_mem_write && cpu_ram_select),
        .q_a(ram_read),
        .address_b(peek_addr[12:0]),
        .data_b(8'h00),
        .wren_b(1'b0),
        .q_b(ram_peek)
    );

    reg [7:0] io_read_data;
    always @* begin
        io_read_data = 8'hff;
        if (cpu_addr[7:0] == 8'hbe || cpu_addr[7:0] == 8'hbf)
            io_read_data = vdp_cpu_dout;
        else if (ppi_select)
            io_read_data = cpu_addr[0] ? port_dd : port_dc;
    end

    always @* begin
        cpu_din = 8'hff;
        if (cpu_mem_read) begin
            if (cpu_cartridge_mapped)
                cpu_din = cartridge_read;
            else if (cpu_ram_select)
                cpu_din = ram_read;
        end else if (cpu_io_read) begin
            cpu_din = io_read_data;
        end
    end

`ifndef FES_SMS_ROM_LINK
    always @(posedge clk_sys) begin
        reset_d <= reset;
        if (!media_ready || (reset && !reset_d)) begin
            media_addr <= 15'h0000;
            media_loaded <= 1'b0;
`ifdef FES_SMS_REGISTERED_MEDIA
            media_data_valid <= 1'b0;
            media_request_done <= 1'b0;
            media_write_addr <= 15'h0000;
`endif
        end else if (!media_loaded && media_size != 16'd0) begin
`ifdef FES_SMS_REGISTERED_MEDIA
            if (!media_data_valid) begin
                media_data_valid <= 1'b1;
                media_write_addr <= 15'h0000;
                if (media_size == 16'd1)
                    media_request_done <= 1'b1;
                else
                    media_addr <= 15'h0001;
            end else if (media_request_done) begin
                media_loaded <= 1'b1;
                media_data_valid <= 1'b0;
            end else begin
                media_write_addr <= media_write_addr + 1'b1;
                if (media_addr == CARTRIDGE_LAST ||
                    ({1'b0, media_addr} + 16'd1 >= media_size)) begin
                    media_request_done <= 1'b1;
                end else begin
                    media_addr <= media_addr + 1'b1;
                end
            end
`else
            if (media_addr == CARTRIDGE_LAST ||
                ({1'b0, media_addr} + 16'd1 >= media_size)) begin
                media_loaded <= 1'b1;
            end else begin
                media_addr <= media_addr + 1'b1;
            end
`endif
        end
    end
`endif

    always @* begin
        peek_data = 8'hff;
        if (peek_cartridge_mapped)
            peek_data = cartridge_peek;
        else if (peek_ram_select)
            peek_data = ram_peek;
    end
endmodule

`ifdef FES_SMS_REGISTERED_MEDIA
`undef FES_SMS_REGISTERED_MEDIA
`endif
