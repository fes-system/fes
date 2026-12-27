// SPDX-License-Identifier: GPL-2.0-or-later
// PC Engine family. One clock domain. ce marks a 21.47727 MHz master tick.
// All external memory and disc handshakes run on clk, independently of ce.
module pce_console #(parameter bit SINGLE_READ_VRAM = 0) (
    input  logic clk, reset, ce, sgx, cd, usa,
    // Button order, MSB first: Left Down Right Up Run Select II I.
    input  logic [7:0] pad,
    input  logic [21:0] rom_size,
    output logic [21:0] rom_addr,
    output logic rom_req,
    input  logic [7:0] rom_data,
    input  logic rom_ready,
    // Load or inspect backup memory while reset is asserted.
    input  logic [10:0] save_addr,
    input  logic save_we,
    input  logic [7:0] save_in,
    output logic [7:0] save_out,
    output logic save_written,
    input  logic toc_we, toc_data,
    input  logic [6:0] toc_track,
    input  logic [20:0] toc_lba,
    output logic [20:0] lba,
    output logic request, audio_sector, sector_ready,
    input  logic sector_valid,
    input  logic [7:0] sector_data,
    output logic pixel_ce, hsync, vsync, de,
    output logic [8:0] grb,
    output logic signed [15:0] audio_l, audio_r
);
    logic [20:0] addr;
    logic [7:0] wdata, rdata;
    logic valid, we, fast, vdc_direct, block_read;
    wire [7:0] bank = addr[20:13];
    wire io = bank == 8'hff;
    wire [2:0] port_id = addr[12:10];
    wire internal_io = io && port_id >= 2 && port_id <= 5;
    wire wram_sel = bank[7:2] == 6'h3e;
    wire backup_sel = bank == 8'hf7 && addr[12:11] == 0;
    wire sysram_sel = cd && bank >= 8'h68 && bank < 8'h88;
    wire rom_sel = !bank[7] && !sysram_sel;
    assign rom_req = !reset && valid && !we && rom_sel;
    logic video_waited;
    wire video_cycle = valid && io && port_id < 2;
    wire ready = (!rom_req || rom_ready) && (!video_cycle || video_waited);
    wire step = ce;

    // CPU can select master/3 or master/12. The timer is always based on
    // master/3, and PSG samples step at master/6.
    logic [1:0] prescale, slow;
    wire cpu_base = prescale == 2;
    wire cpu_ce = step && cpu_base && (fast || slow == 3);
    wire transfer = cpu_ce && ready && valid && !reset;
    wire write = transfer && we;
    wire io_wr = write && io;

    // VDC and VCE accesses take one additional CPU cycle. Do not repeat
    // side-effecting reads or the immediate ST0/ST1/ST2 writes.
    always_ff @(posedge clk) begin
        if (reset) video_waited <= 0;
        else if (cpu_ce) video_waited <= video_cycle && !video_waited;
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            prescale <= 0;
            slow <= 0;
        end else if (step) begin
            prescale <= cpu_base ? 0 : prescale + 1'b1;
            if (cpu_base) slow <= slow + 1'b1;
        end
    end

    // A standard HuCard decodes the wired address lines. On two-chip
    // 384/768 KiB cards the upper half selects the smaller ROM.
    logic [1:0] page;
    always_ff @(posedge clk) begin
        if (reset) page <= 0;
        else if (write && addr[20:2] == 19'h7fc) page <= addr[1:0];
    end
    always_comb begin
        case (rom_size)
            22'h060000: rom_addr = addr[19] ? {5'd2,addr[16:0]} : {4'd0,addr[17:0]};
            22'h0c0000: rom_addr = addr[19] ? {4'd2,addr[17:0]} : {3'd0,addr[18:0]};
            22'h280000: rom_addr = addr[19] ? {1'b0,page,addr[18:0]} + 22'h80000 :
                                                {3'd0,addr[18:0]};
            default: rom_addr = {2'b0,addr[19:0]} & (rom_size - 1'b1);
        endcase
    end

    logic [7:0] ram [0:32767];
    logic [7:0] sysram [0:262143];
    logic [7:0] backup [0:2047];
    logic [7:0] ram_q, sysram_q;
    logic bram_enable;
    wire [14:0] ram_addr = {sgx ? addr[14:13] : 2'b0, addr[12:0]};
    // Banks 68-7f and 80-87 are contiguous, modulo 256 KiB.
    wire [10:0] backup_addr = reset ? save_addr : addr[10:0];
    wire backup_write = write && backup_sel && bram_enable;
    always_ff @(posedge clk) begin
        ram_q <= ram[ram_addr];
        sysram_q <= sysram[addr[17:0]];
        save_out <= backup[backup_addr];
        if (write && wram_sel) ram[ram_addr] <= wdata;
        if (write && sysram_sel) sysram[addr[17:0]] <= wdata;
        if ((reset && save_we) || backup_write)
            backup[backup_addr] <= reset ? save_in : wdata;
        save_written <= backup_write;
    end

    logic [1:0] joy;
    wire [3:0] keys = joy[1] ? 4'h0 : joy[0] ? ~pad[7:4] : ~pad[3:0];
    logic [6:0] reload, timer;
    logic [9:0] divider;
    logic timer_on, timer_pending;
    logic [2:0] irq_mask;
    logic video_irq, cd_irq;
    wire [2:0] pending = {timer_pending, video_irq, cd && cd_irq};
    wire [2:0] irq = pending & ~irq_mask;
    logic [7:0] latch;

    always_ff @(posedge clk) begin
        if (reset) begin
            joy <= 0;
            timer <= 0;
            timer_on <= 0;
            reload <= 0;
            divider <= 0;
            timer_pending <= 0;
            irq_mask <= 0;
            latch <= 0;
        end else begin
            if (timer_on && step && cpu_base) begin
                divider <= divider + 1'b1;
                if (&divider) begin
                    if (timer == 0) timer_pending <= 1;
                    timer <= timer == 0 ? reload : timer - 1'b1;
                end
            end
            // The on-chip I/O buffer follows both reads and writes. Block
            // source reads of these ports return zero and leave it alone.
            if (transfer && internal_io && !block_read)
                latch <= we ? wdata : rdata;
            if (io_wr) begin
                case (port_id)
                    3: if (!addr[0]) reload <= wdata[6:0];
                       else begin
                           timer_on <= wdata[0];
                           if (wdata[0] && !timer_on) begin
                               timer <= reload;
                               divider <= 0;
                           end
                       end
                    4: joy <= wdata[1:0];
                    5: case (addr[1:0])
                        2: irq_mask <= wdata[2:0];
                        3: timer_pending <= 0;
                        default: ;
                    endcase
                    default: ;
                endcase
            end
        end
    end

    logic [7:0] video_q, cd_q;
    always_comb begin
        rdata = 8'hff;
        if (rom_sel) rdata = rom_data;
        if (wram_sel) rdata = ram_q;
        if (backup_sel && bram_enable) rdata = save_out;
        if (sysram_sel) rdata = sysram_q;
        if (internal_io && block_read) rdata = 0;
        else if (io) case (port_id)
            0,1: rdata = video_q;
            2: rdata = latch;
            3: rdata = {latch[7], timer};
            4: rdata = {~cd, ~usa, 2'b11, keys};
            5: case (addr[1:0])
                2: rdata = {latch[7:3], irq_mask};
                3: rdata = {latch[7:3], pending};
                default: rdata = latch;
            endcase
            6: if (cd || addr[9:0] == 3 || addr[9:0] == 7) rdata = cd_q;
            default: ;
        endcase
    end

    pce_cpu cpu (
        .clk, .reset, .ce(cpu_ce), .ready(ready), .irq1(irq[1]), .irq2(irq[0]),
        .irq_timer(irq[2]), .nmi(1'b0), .addr, .rdata, .wdata, .we, .valid, .fast, .vdc_direct, .block_read
    );
    pce_video #(.SINGLE_READ_VRAM(SINGLE_READ_VRAM)) video (
        .clk, .reset, .ce(step), .sgx, .st_imm(vdc_direct),
        .sel(transfer && io && port_id < 2), .we, .addr(addr[10:0]), .wdata,
        .rdata(video_q), .irq(video_irq), .pixel_ce, .hsync, .vsync, .de, .grb
    );
    logic signed [15:0] psg_l, psg_r, cd_l, cd_r;
    pce_psg psg (
        .clk, .reset, .tick(step && cpu_base && slow[0]),
        .wr(io_wr && port_id == 2), .addr(addr[3:0]), .wdata,
        .left(psg_l), .right(psg_r)
    );
    pce_cd drive (
        .clk, .reset, .ce(step), .usa, .we, .addr(addr[9:0]), .wdata, .rdata(cd_q),
        .sel(transfer && io && port_id == 6 && (cd || addr[9:0] == 3 || addr[9:0] == 7)),
        .irq(cd_irq), .bram_enable, .toc_we(toc_we && cd), .toc_data, .toc_track, .toc_lba,
        .lba, .request, .audio_sector, .sector_ready, .sector_valid, .sector_data,
        .audio_l(cd_l), .audio_r(cd_r)
    );
    assign audio_l = cd ? (psg_l >>> 1) + (cd_l >>> 1) : psg_l;
    assign audio_r = cd ? (psg_r >>> 1) + (cd_r >>> 1) : psg_r;
endmodule
