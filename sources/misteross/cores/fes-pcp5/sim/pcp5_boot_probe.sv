// Test bench for the physical PC/AT CPU boundary and original keyboard
// controller; other mapped I/O devices and guest DDR are driven by the host.
module pcp5_boot_probe #(
    parameter integer ATA_RESET_CLOCKS=1000
`ifdef PCP5_DISK_BOOT
    , parameter integer RTC_N=256, RTC_D=781250
`endif
) (
    input wire clk,reset,pair_enable,
    output wire [31:0] fetch_addr, eflags, cr0,
    output wire [15:0] cs,
    output wire flat_active,stopped,mmio_valid,
    output wire mmio_write,mmio_ready,mmio_rvalid,
    output wire [17:0] mmio_addr,
    output wire [3:0] mmio_be,
    output wire [31:0] mmio_wdata,mmio_rdata,
    output wire [28:0] p1_address,
    output wire [7:0] p1_burstcount,p1_byteenable,
    output wire p1_read,p1_write,
    output wire [63:0] p1_writedata,
    input wire p1_waitrequest,p1_readdatavalid,
    input wire [63:0] p1_readdata,
    output wire [1:0] retire_count,stop_reason,
    input wire [2:0] debug_reg,
    output wire [31:0] debug_data,
    output wire av_read,av_write,
    output wire [27:0] av_address,
    output wire [15:0] av_be,
    output wire [7:0] av_burst,
    output wire [4:0] av_demand,            // the line of the block the requester asked for
    output wire [127:0] av_wdata,
    // store_event: a CPU store completes, on the bus or (write-back) in its
    // resident line, at physical line store_line.
    output wire store_event,
    output wire [27:0] store_line,
    output wire [15:0] store_be,
    output wire [127:0] store_wdata,
    input wire av_wait,av_rvalid,
    input wire [127:0] av_rdata,
    output wire io_valid,io_write,io_accepted,
    output wire [15:0] io_port,
    output wire [1:0] io_size,
    output wire [31:0] io_wdata,device_data,
    output wire device_access, device_write, device_word, disk_valid,
    output wire [15:0] device_port, device_wdata,
    input wire [31:0] disk_sectors,
    input wire [15:0] disk_cylinders,
    input wire [4:0] disk_heads,
    input wire [5:0] disk_spt,
    output wire disk_write,
    output wire [23:0] disk_address,
    input wire disk_ready,disk_rvalid,
    input wire [63:0] disk_rdata,
    input wire io_ready,
    input wire [7:0] io_rdata
);
    wire kbc=device_port==16'h60 || device_port==16'h64;
    wire a20, cpu_reset, fast_a20, fast_reset;
    wire [7:0] kbc_data, sys_data;
    wire [15:0] vga_data;
    wire port_a=device_port==16'h92, post=device_port==16'h80;
    wire ata_block=device_port[15:3]==13'h03e, ata_control=device_port==16'h3f6;
    wire [15:0] ata_data;
`ifdef PCP5_DISK_BOOT
    wire rtc_select=device_port[15:1]==15'h38;
    wire [7:0] rtc_data;
    pc386_rtc #(.RTC_N(RTC_N),.RTC_D(RTC_D)) rtc (
        .clk,.reset,.access(access && rtc_select),.write(device_write),.a0(device_port[0]),
        .wdata(device_wdata[7:0]),.rdata(rtc_data),.irq8(),.nmi_mask(),.busy(),
        .base_kib(16'd640),.extended_kib(16'd15360),.above16m_64k(16'd0),
        .disk_present(1'b1),.disk_cylinders,.disk_heads({3'b0,disk_heads}),.disk_spt({2'b0,disk_spt}),
        .sb_base_high(8'h22),.sb_irq(8'd5),.sb_dma(8'd1),.ems_pages(8'd0),.floppy_type(6'd0),
        .boot_device(2'd0),.x87_present(1'b1),.wall_valid(1'b0),.wall_year(16'd0),.wall_month(8'd0),
        .wall_day(8'd0),.wall_hour(8'd0),.wall_minute(8'd0),.wall_second(8'd0),.wall_weekday(8'd0),
        .record_write(),.record_index(),.record_byte(),.record_load(),.record_pair(),.record_word(16'd0),
        .record_clock_index(3'd0),.record_clock_pair()
    );
`else
    wire rtc_select=0;
    wire [7:0] rtc_data=0;
`endif
    wire busy, io_done, access, vga_valid, vga_done;
    wire [15:0] cycle_rdata=kbc ? {8'hff,kbc_data} : (port_a || post) ? {8'hff,sys_data} :
                           (ata_block || ata_control) ? ata_data : rtc_select ? {8'hff,rtc_data} : {8'hff,io_rdata};
    assign io_accepted=io_valid && io_done;
    assign device_access=access || (vga_valid && vga_done);
    pc386_io decoder (
        .clk,.reset,.io_valid(io_valid && io_ready && !busy && !io_done),.io_write,.io_port,.io_size,.io_wdata,
        .inta_valid(1'b0),.busy,.io_done,.inta_done(),.io_rdata(device_data),.inta_vector(),
        .cycle_port(device_port),.cycle_write(device_write),.cycle_word(device_word),.cycle_inta(),
        .cycle_wdata(device_wdata),.cycle_cs(),.cycle_strobe(),.cycle_access(access),.cycle_rdata,
        .vga_valid,.vga_done,.vga_rdata(vga_data)
    );
    // A primary master supplies task-file and IDENTIFY transactions. Image
    // requests are observable so the host cannot silently serve fixture data.
    pc386_ata #(.RESET_CLOCKS(ATA_RESET_CLOCKS)) ata (
        .clk,.reset,.access(access && (ata_block || ata_control)),.write(device_write),.word(device_word),
        .command_block(ata_block),.register(device_port[2:0]),.wdata(device_wdata),.rdata(ata_data),.irq14(),
        .present(1'b1),.sectors(disk_sectors),.cylinders(disk_cylinders),.heads(disk_heads),.spt(disk_spt),
        .disk_valid,.disk_write,.disk_address,.disk_wdata(),.disk_ready,.disk_rvalid,.disk_rdata,
        .dirty_index(7'd0),.dirty_word(),.frozen(1'b0),.dirty_clear(1'b0),.dirty_clearing(),.writer_busy(),.fenced(),.written()
    );
    // CPU memory and indexed I/O use the same VGA registers and VRAM as the board.
    // This probe does not use native capture timestamps.
    pc386_vga #(.NATIVE_CAPTURE(1'b0)) graphics (
        .clk,.reset,.system_clocks(64'd0),.io_valid(vga_valid),.io_write(device_write),
        .io_word(device_word),.io_port(device_port),.io_wdata(device_wdata),
        .io_done(vga_done),.io_rdata(vga_data),
        .mem_valid(mmio_valid),.mem_write(mmio_write),.mem_lfb(1'b0),.mem_address({4'd0,mmio_addr[14:0]}),
        .mem_byteenable(mmio_be),.mem_wdata(mmio_wdata),.mem_ready(mmio_ready),.mem_rvalid(mmio_rvalid),.mem_rdata(mmio_rdata),
        .p1_address,.p1_burstcount,.p1_read,.p1_write,.p1_writedata,.p1_byteenable,
        .p1_waitrequest,.p1_readdata,.p1_readdatavalid,
        .cap_address(),.cap_burstcount(),.cap_write(),.cap_writedata(),.cap_waitrequest(1'b1),
        .frame_buffer(),.frame_width(),.frame_height(),.frame_sequence(),.present_buffer(2'd0),
        .frame_start(),.frame_done(),.start_latched(),.frame_count(),.scanout_underflows(),.capture_drops()
    );
    pc386_sysctl sysctl (
        .clk,.reset,.access(access),.write(device_write),.select_b(1'b0),
        .select_a(port_a),.select_post(post),.wdata(device_wdata[7:0]),.rdata(sys_data),
        .pit_out1(1'b0),.pit_out2(1'b0),.pit_gate2(),.speaker_enable(),.port_a_a20(fast_a20),
        .fast_reset,.post_valid(),.post_code()
    );
    pc386_kbc keyboard (
        .clk,.reset,.access(kbc && access),.write(device_write),.a2(device_port[2]),
        .wdata(device_wdata[7:0]),.rdata(kbc_data),.irq1(),.irq12(),.a20,.cpu_reset,
        .key_event_valid(1'b0),.key_event_code(8'd0),.key_event_press(1'b0),
        .key_event_accept(),.key_event_queued(),.key_event_status(),.mouse_valid(1'b0),.mouse_dx(8'd0),.mouse_dy(8'd0),
        .mouse_buttons(2'd0),.mouse_ready()
    );
    assign av_demand = cpu.memory.ram.demand_beat;
    assign store_event = cpu.memory.ram.store_pulse;
    assign store_line = 28'(cpu.memory.ram.bus_line);
    assign store_be = cpu.memory.ram.bus_be;
    assign store_wdata = cpu.memory.ram.bus_wdata;
    pcp5_at_cpu cpu (
        .clk,.reset,.cpu_reset(cpu_reset || fast_reset),.intr(1'b0),.hold(1'b0),.flush(1'b0),.pair_enable,.a20m(!a20 && !fast_a20),.idle(),
        .inta_req(),.inta_ack(1'b0),.inta_vector(8'd0),.last_vector(),.x87_irq13(),
        .io_valid,.io_write,.io_port,.io_size,.io_wdata,.io_ready(io_done),.io_rdata(device_data),
        .dma_valid(1'b0),.dma_write(1'b0),.dma_addr(24'd0),.dma_wdata(8'd0),.dma_done(),.dma_rdata(),
        .mmio_valid,.mmio_write,.mmio_addr,.mmio_wdata,.mmio_be,.mmio_ready,.mmio_rvalid,.mmio_rdata,
        .av_address,.av_read,.av_write,.av_be,.av_burst,.av_wdata,.av_wait,.av_rvalid,.av_rdata,
        .pc(fetch_addr),.eip(),.cr0,.eflags,.cs,.debug_reg,.debug_data,.stopped,.flat_active,.stop_reason,.retire_count
    );
endmodule
