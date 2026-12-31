// SPDX-License-Identifier: GPL-3.0-or-later
//
// fes_appcore_mmio_page: reference Tier A 64 KiB core-private MMIO endpoint
// mapped at 0x2002_0000..0x2002_FFFF for fes.appcore.v1 DE25 App Cores (ADR 0020).
//
// Word offsets (32-bit registers):
//   0x00 (word 0): Magic "FAP1" (0x46415031), read-only
//   0x04 (word 1): Version (0x00000001), read-only
//   0x08 (word 2): Cycle counter low 32 bits (latches high 32 bits on read)
//   0x0C (word 3): Latched cycle counter high 32 bits
//   0x10 (word 4): Scratch/command register 0 (RW)
//   0x14 (word 5): Scratch/command register 1 (RW)
//   0x18 (word 6): Scratch/command register 2 (RW)
//   0x1C (word 7): Scratch/command register 3 (RW)
//   0x20 (word 8): Live accumulator ((reg0 ^ reg1) + reg2 + reg3), read-only
//   0x24 (word 9): IRQ control/status:
//                    bit 0: irq_enable (RW)
//                    bit 1: irq_pending (RO readback, write-1-to-clear)
//                    bit 2: write-1 sets irq_pending (software/FPGA pulse trigger)
//
module fes_appcore_mmio_page (
    input  wire        clk,
    input  wire        rst_n,
    input  wire [13:0] addr_word,
    input  wire        rd_en,
    input  wire        wr_en,
    input  wire [31:0] wr_data,
    output reg  [31:0] rd_data,
    output wire        irq_out
);
    localparam [31:0] MAGIC_FAP1 = 32'h46415031;
    localparam [31:0] VERSION    = 32'h00000001;

    reg [63:0] cycle_cnt;
    reg [31:0] cycle_hi_latch;
    reg [31:0] reg0;
    reg [31:0] reg1;
    reg [31:0] reg2;
    reg [31:0] reg3;
    reg        irq_enable;
    reg        irq_pending;

    wire [31:0] accum_out = (reg0 ^ reg1) + reg2 + reg3;
    assign irq_out = irq_enable & irq_pending;

    always @(posedge clk or negedge rst_n) begin
        if (!rst_n) begin
            cycle_cnt      <= 64'd0;
            cycle_hi_latch <= 32'd0;
            reg0           <= 32'd0;
            reg1           <= 32'd0;
            reg2           <= 32'd0;
            reg3           <= 32'd0;
            irq_enable     <= 1'b0;
            irq_pending    <= 1'b0;
        end else begin
            cycle_cnt <= cycle_cnt + 64'd1;

            if (rd_en && addr_word == 14'd2) begin
                cycle_hi_latch <= cycle_cnt[63:32];
            end

            if (wr_en) begin
                case (addr_word)
                    14'd4: reg0 <= wr_data;
                    14'd5: reg1 <= wr_data;
                    14'd6: reg2 <= wr_data;
                    14'd7: reg3 <= wr_data;
                    14'd9: begin
                        irq_enable <= wr_data[0];
                        if (wr_data[1]) begin
                            irq_pending <= 1'b0;
                        end
                        if (wr_data[2]) begin
                            irq_pending <= 1'b1;
                        end
                    end
                    default: ;
                endcase
            end
        end
    end

    always @(*) begin
        case (addr_word)
            14'd0:   rd_data = MAGIC_FAP1;
            14'd1:   rd_data = VERSION;
            14'd2:   rd_data = cycle_cnt[31:0];
            14'd3:   rd_data = cycle_hi_latch;
            14'd4:   rd_data = reg0;
            14'd5:   rd_data = reg1;
            14'd6:   rd_data = reg2;
            14'd7:   rd_data = reg3;
            14'd8:   rd_data = accum_out;
            14'd9:   rd_data = {30'd0, irq_pending, irq_enable};
            default: rd_data = 32'd0;
        endcase
    end
endmodule
