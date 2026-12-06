// SPDX-License-Identifier: MIT
`include "fes_computer.vh"
`include "fes_de25_ata_paged.vh"

// Bench top wiring the derived DE25 storage endpoint, ATA controller,
// demand-paged sector transport, and RTC together for Verilator verification
// of 2 GiB hard drives and CMOS 39h BIOS translation modes.
module ata_paged_tb (
    input wire clk,
    input wire reset,
    input wire exec_reset,
    // Mailbox storage endpoint
    input wire st_request,
    input wire [6:0] st_opcode,
    input wire [7:0] st_index,
    input wire [15:0] st_argument,
    output wire st_response_valid,
    output wire st_response_error,
    output wire [15:0] st_response_data,
    // ATA I/O port
    input wire ata_access,
    input wire ata_write,
    input wire ata_command_block,
    input wire [2:0] ata_register,
    input wire [15:0] ata_wdata,
    output wire [15:0] ata_rdata,
    output wire ata_irq14,
    // RTC I/O port
    input wire rtc_access,
    input wire rtc_write,
    input wire rtc_a0,
    input wire [7:0] rtc_wdata,
    output wire [7:0] rtc_rdata,
    output wire rtc_busy,
    // Port 2 aux bus
    output wire [28:0] aux_address,
    output wire [7:0] aux_burstcount,
    output wire aux_read,
    output wire aux_write,
    output wire [63:0] aux_writedata,
    output wire [7:0] aux_byteenable,
    input wire aux_waitrequest,
    input wire aux_readdatavalid,
    input wire [63:0] readdata,
    // Observability
    output wire [2:0] disk_state,
    output wire [1:0] disk_translation,
    output wire disk_writer_busy,
    output wire disk_fenced
);
    wire [31:0] disk_sectors, disk_crc;
    wire [15:0] disk_cylinders;
    wire [4:0] disk_heads;
    wire [5:0] disk_spt;
    wire disk_verify_done, disk_verify_match, disk_frozen, disk_written;
    wire disk_dirty_clear, disk_dirty_clearing;
    wire [6:0] dirty_index;
    wire [15:0] dirty_word;
    wire record_write, record_load;
    wire [6:0] record_index;
    wire [7:0] record_byte;
    wire [5:0] record_pair;
    wire [15:0] record_word, record_clock_pair;
    wire [2:0] record_clock_index;

    /* verilator lint_off PINCONNECTEMPTY */
    fes_computer_storage #(.ENABLE_ATA_DISK(1), .ENABLE_DATA(1), .ENABLE_WALL_CLOCK(1)) storage (
        .clk(clk), .request(st_request), .opcode(st_opcode), .index(st_index), .argument(st_argument),
        .response_valid(st_response_valid), .response_error(st_response_error), .response_data(st_response_data),
        .exec_reset(exec_reset), .execution_accepted(1'b0),
        .disk_state(disk_state), .disk_sectors(disk_sectors), .disk_cylinders(disk_cylinders),
        .disk_heads(disk_heads), .disk_spt(disk_spt), .disk_translation(disk_translation), .disk_crc(disk_crc),
        .disk_verify_done(disk_verify_done), .disk_verify_match(disk_verify_match),
        .disk_frozen(disk_frozen), .disk_fenced(disk_fenced), .disk_busy(disk_writer_busy),
        .disk_written(disk_written), .disk_clear(disk_dirty_clear), .disk_clearing(disk_dirty_clearing),
        .disk_dirty_index(dirty_index), .disk_dirty_word(dirty_word),
        .machine_settings(), .cmos_write(record_write), .cmos_byte_index(record_index), .cmos_byte(record_byte),
        .cmos_load(record_load), .cmos_load_pair(record_pair), .cmos_load_word(record_word),
        .cmos_clock_index(record_clock_index), .cmos_clock_pair(record_clock_pair),
        .wall_apply(), .wall_year(), .wall_month(), .wall_day(), .wall_hour(), .wall_minute(), .wall_second(), .wall_weekday()
    );
    /* verilator lint_on PINCONNECTEMPTY */

    wire verifying = disk_state == 3'(`FES_COMPUTER_DISK_STATE_VERIFYING);
    wire disk_present = disk_state == 3'(`FES_COMPUTER_MEDIA_STATE_READY);

    wire disk_valid, disk_write, disk_ready, disk_rvalid, disk_error;
    wire [33:0] disk_address;
    wire [63:0] disk_wdata, disk_rdata;

    pc386_ata #(.RESET_CLOCKS(8)) ata (
        .clk(clk), .reset(reset),
        .access(ata_access), .write(ata_write), .word(1'b1),
        .command_block(ata_command_block), .register(ata_register),
        .wdata(ata_wdata), .rdata(ata_rdata), .irq14(ata_irq14),
        .present(disk_present), .sectors(disk_sectors), .cylinders(disk_cylinders),
        .heads(disk_heads), .spt(disk_spt),
        .disk_valid(disk_valid), .disk_write(disk_write), .disk_address(disk_address),
        .disk_wdata(disk_wdata), .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_error(disk_error), .disk_rdata(disk_rdata),
        .dirty_index(dirty_index), .dirty_word(dirty_word),
        .frozen(disk_frozen), .dirty_clear(disk_dirty_clear), .dirty_clearing(disk_dirty_clearing),
        .writer_busy(disk_writer_busy), .fenced(disk_fenced), .written(disk_written)
    );

    pc386_de25_ata_paged #(.POLL_CLOCKS(8)) paged (
        .clk(clk), .reset(1'b0), .verify(verifying), .sectors(disk_sectors), .crc(disk_crc),
        .verify_done(disk_verify_done), .verify_match(disk_verify_match),
        .disk_valid(disk_valid), .disk_write(disk_write), .disk_address(disk_address),
        .disk_wdata(disk_wdata), .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_error(disk_error), .disk_rdata(disk_rdata),
        .aux_address(aux_address), .aux_burstcount(aux_burstcount), .aux_read(aux_read), .aux_write(aux_write),
        .aux_writedata(aux_writedata), .aux_byteenable(aux_byteenable),
        .aux_waitrequest(aux_waitrequest), .aux_readdatavalid(aux_readdatavalid), .readdata(readdata)
    );

    /* verilator lint_off PINCONNECTEMPTY */
    pc386_rtc #(.RTC_N(1), .RTC_D(10)) rtc (
        .clk(clk), .reset(reset), .access(rtc_access), .write(rtc_write), .a0(rtc_a0),
        .wdata(rtc_wdata), .rdata(rtc_rdata), .irq8(), .nmi_mask(), .busy(rtc_busy),
        .base_kib(16'd640), .extended_kib(16'd15360), .above16m_64k(16'd0),
        .disk_present(disk_present), .disk_cylinders(disk_cylinders),
        .disk_heads({3'b000, disk_heads}), .disk_spt({2'b00, disk_spt}),
        .disk_translation(disk_translation),
        .sb_base_high(8'h22), .sb_irq(8'd7), .sb_dma(8'd1), .ems_pages(8'd128),
        .floppy_type(6'd0), .boot_device(2'd0), .x87_present(1'b1),
        .wall_valid(1'b0), .wall_year(16'd2026), .wall_month(8'd12), .wall_day(8'd3),
        .wall_hour(8'd12), .wall_minute(8'd0), .wall_second(8'd0), .wall_weekday(8'd4),
        .record_write(record_write), .record_index(record_index), .record_byte(record_byte),
        .record_load(record_load), .record_pair(record_pair), .record_word(record_word),
        .record_clock_index(record_clock_index), .record_clock_pair(record_clock_pair)
    );
    /* verilator lint_on PINCONNECTEMPTY */
endmodule
