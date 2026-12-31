// SPDX-License-Identifier: GPL-3.0-or-later
//
// fes_appcore_mmio_page: reference Tier A + Tier B 64 KiB core-private MMIO
// endpoint mapped at 0x2002_0000..0x2002_FFFF for fes.appcore.v1 DE25 App Cores
// (ADR 0020).
//
// Words 0..9 (Phase 2/3, unchanged):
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
// Words 16..39 (Phase 4 coherent-arena doorbell/data engine, optional):
//   0x40 (word 16): COH_CMD (WO trigger when idle):
//                     1 = 64B coherent read from COH_OFFSET into COH_BUF[0..15]
//                     2 = 64B coherent write of COH_BUF[0..15] to COH_OFFSET
//                     3 = delayed 64B coherent doorbell write after COH_DELAY_CYCLES
//                         payload: words 0..1={CYC_LO,CYC_HI}, words 14..15={COH_ARG,0x4442454c ("DBEL")}
//                     4 = in-place XOR transform: read 64B -> XOR words with COH_ARG -> write 64B
//   0x44 (word 17): COH_STATUS (RO: bit 0=busy, bit 1=done, bit 2=last_fault, [31:16]=ops)
//   0x48 (word 18): COH_OFFSET (RW: byte offset in coherent arena)
//   0x4C (word 19): COH_DELAY_CYCLES (RW: delay cycles before issuing cmd 3)
//   0x50 (word 20): COH_ARG (RW: doorbell sequence for cmd 3 / XOR mask for cmd 4)
//   0x54 (word 21): COH_ISSUE_CYC_LO (RO: cycle_cnt[31:0] at ACE5-Lite AW handshake)
//   0x60..0x9C (words 24..39): COH_BUF[0..15] (RW 64-byte staging buffer)
//
// Uses a single 16x32 MLAB staging buffer and a 32-bit word-streaming command
// conduit to fes_de25_coherent_arena so the static shell avoids wide 512-bit
// register duplication and routing congestion.
//
module fes_appcore_mmio_page (
    input  wire         clk,
    input  wire         rst_n,
    input  wire [13:0]  addr_word,
    input  wire         rd_en,
    input  wire         wr_en,
    input  wire [31:0]  wr_data,
    output reg  [31:0]  rd_data,
    output wire         irq_out,

    // Optional Phase 4 coherent-arena command port (tie coh_req_ready=0, coh_rsp_valid=0 if unused).
    output reg          coh_req_valid,
    output reg          coh_req_write,
    output reg          coh_req_doorbell,
    output reg  [31:0]  coh_req_offset,
    input  wire         coh_req_ready,
    input  wire         coh_rsp_valid,
    input  wire         coh_rsp_fault,
    input  wire [3:0]   coh_buf_addr,
    output reg  [31:0]  coh_buf_rdata,
    input  wire         coh_buf_we,
    input  wire [31:0]  coh_buf_wdata,
    input  wire         coh_aw_handshake_pulse
);
    localparam [31:0] MAGIC_FAP1 = 32'h46415031;
    localparam [31:0] MAGIC_DBEL = 32'h4442454c;
    localparam [31:0] VERSION    = 32'h00000001;

    localparam [2:0] CST_IDLE       = 3'd0;
    localparam [2:0] CST_DELAY      = 3'd1;
    localparam [2:0] CST_WAIT_RD    = 3'd2;
    localparam [2:0] CST_WAIT_WR    = 3'd3;
    localparam [2:0] CST_ISSUE_RD   = 3'd4;
    localparam [2:0] CST_ISSUE_WR   = 3'd5;

    reg [63:0] cycle_cnt;
    reg [31:0] cycle_hi_latch;
    reg [31:0] reg0;
    reg [31:0] reg1;
    reg [31:0] reg2;
    reg [31:0] reg3;
    reg        irq_enable;
    reg        irq_pending;

    reg [2:0]  coh_state;
    reg [2:0]  coh_cmd_active;
    reg        coh_done;
    reg        coh_last_fault;
    reg [15:0] coh_ops;
    reg [31:0] coh_offset;
    reg [31:0] coh_delay_cfg;
    reg [31:0] coh_delay_cnt;
    reg [31:0] coh_arg;
    reg [31:0] coh_issue_cyc_lo;
    reg [63:0] coh_db_cyc;

    // Single-port-write, single-port-read 16x32 staging RAM (no async reset so
    // Quartus maps it to a single MLAB instead of 512 FFs + wide muxes).
    (* ramstyle = "MLAB" *) reg [31:0] coh_buf [0:15];

    wire [31:0] accum_out = (reg0 ^ reg1) + reg2 + reg3;
    wire        coh_busy  = (coh_state != CST_IDLE);
    assign irq_out = irq_enable & irq_pending;

    wire [13:0] coh_buf_off = addr_word - 14'd24;
    wire [3:0]  coh_buf_idx = coh_buf_off[3:0];
    wire [3:0]  buf_rd_idx  = coh_busy ? coh_buf_addr : coh_buf_idx;
    wire [31:0] buf_rd_val  = coh_buf[buf_rd_idx];

    always @(posedge clk) begin
        if (coh_buf_we) begin
            coh_buf[coh_buf_addr] <= (coh_cmd_active == 3'd4) ? (coh_buf_wdata ^ coh_arg) : coh_buf_wdata;
        end else if (wr_en && addr_word >= 14'd24 && addr_word < 14'd40) begin
            coh_buf[coh_buf_idx] <= wr_data;
        end
    end

    always @(posedge clk or negedge rst_n) begin
        if (!rst_n) begin
            cycle_cnt        <= 64'd0;
            cycle_hi_latch   <= 32'd0;
            reg0             <= 32'd0;
            reg1             <= 32'd0;
            reg2             <= 32'd0;
            reg3             <= 32'd0;
            irq_enable       <= 1'b0;
            irq_pending      <= 1'b0;
            coh_state        <= CST_IDLE;
            coh_cmd_active   <= 3'd0;
            coh_done         <= 1'b0;
            coh_last_fault   <= 1'b0;
            coh_ops          <= 16'd0;
            coh_offset       <= 32'd0;
            coh_delay_cfg    <= 32'd0;
            coh_delay_cnt    <= 32'd0;
            coh_arg          <= 32'd0;
            coh_issue_cyc_lo <= 32'd0;
            coh_db_cyc       <= 64'd0;
            coh_req_valid    <= 1'b0;
            coh_req_write    <= 1'b0;
            coh_req_doorbell <= 1'b0;
            coh_req_offset   <= 32'd0;
        end else begin
            cycle_cnt <= cycle_cnt + 64'd1;

            if (coh_aw_handshake_pulse) begin
                coh_issue_cyc_lo <= cycle_cnt[31:0];
            end

            if (rd_en && addr_word == 14'd2) begin
                cycle_hi_latch <= cycle_cnt[63:32];
            end

            if (wr_en && !(addr_word >= 14'd24 && addr_word < 14'd40)) begin
                case (addr_word)
                    14'd4:  reg0 <= wr_data;
                    14'd5:  reg1 <= wr_data;
                    14'd6:  reg2 <= wr_data;
                    14'd7:  reg3 <= wr_data;
                    14'd9: begin
                        irq_enable <= wr_data[0];
                        if (wr_data[1]) irq_pending <= 1'b0;
                        if (wr_data[2]) irq_pending <= 1'b1;
                    end
                    14'd16: begin
                        if (coh_state == CST_IDLE && wr_data >= 32'd1 && wr_data <= 32'd4) begin
                            coh_cmd_active <= wr_data[2:0];
                            coh_done       <= 1'b0;
                            coh_last_fault <= 1'b0;
                            coh_req_offset <= coh_offset;
                            if (wr_data == 32'd3) begin
                                coh_delay_cnt <= coh_delay_cfg;
                                if (coh_delay_cfg == 32'd0) begin
                                    coh_db_cyc <= cycle_cnt;
                                    coh_state  <= CST_ISSUE_WR;
                                end else begin
                                    coh_state  <= CST_DELAY;
                                end
                            end else if (wr_data == 32'd2) begin
                                coh_state <= CST_ISSUE_WR;
                            end else begin
                                coh_state <= CST_ISSUE_RD;
                            end
                        end
                    end
                    14'd18: coh_offset    <= wr_data;
                    14'd19: coh_delay_cfg <= wr_data;
                    14'd20: coh_arg       <= wr_data;
                    default: ;
                endcase
            end

            case (coh_state)
                CST_DELAY: begin
                    if (coh_delay_cnt <= 32'd1) begin
                        coh_delay_cnt <= 32'd0;
                        coh_db_cyc    <= cycle_cnt;
                        coh_state     <= CST_ISSUE_WR;
                    end else begin
                        coh_delay_cnt <= coh_delay_cnt - 32'd1;
                    end
                end

                CST_ISSUE_RD: begin
                    coh_req_valid    <= 1'b1;
                    coh_req_write    <= 1'b0;
                    coh_req_doorbell <= 1'b0;
                    coh_req_offset   <= coh_offset;
                    if (coh_req_valid && coh_req_ready) begin
                        coh_req_valid <= 1'b0;
                        coh_state     <= CST_WAIT_RD;
                    end
                end

                CST_WAIT_RD: begin
                    if (coh_rsp_valid) begin
                        if (coh_rsp_fault) begin
                            coh_last_fault <= 1'b1;
                            coh_done       <= 1'b1;
                            coh_ops        <= coh_ops + 16'd1;
                            coh_state      <= CST_IDLE;
                        end else if (coh_cmd_active == 3'd4) begin
                            coh_state <= CST_ISSUE_WR;
                        end else begin
                            coh_done  <= 1'b1;
                            coh_ops   <= coh_ops + 16'd1;
                            coh_state <= CST_IDLE;
                        end
                    end
                end

                CST_ISSUE_WR: begin
                    coh_req_valid    <= 1'b1;
                    coh_req_write    <= 1'b1;
                    coh_req_doorbell <= (coh_cmd_active == 3'd3);
                    coh_req_offset   <= coh_offset;
                    if (coh_req_valid && coh_req_ready) begin
                        coh_req_valid <= 1'b0;
                        coh_state     <= CST_WAIT_WR;
                    end
                end

                CST_WAIT_WR: begin
                    if (coh_rsp_valid) begin
                        coh_last_fault <= coh_rsp_fault;
                        coh_done       <= 1'b1;
                        coh_ops        <= coh_ops + 16'd1;
                        coh_state      <= CST_IDLE;
                    end
                end

                default: begin
                    coh_req_valid <= 1'b0;
                end
            endcase
        end
    end

    always @(*) begin
        if (coh_cmd_active == 3'd3) begin
            // Place {MAGIC_DBEL, coh_arg} in beat 1 (words 15:14) so every
            // byte of the 64-byte cache line has arrived when MAGIC_DBEL appears.
            case (coh_buf_addr)
                4'd0:    coh_buf_rdata = coh_db_cyc[31:0];
                4'd1:    coh_buf_rdata = coh_db_cyc[63:32];
                4'd14:   coh_buf_rdata = coh_arg;
                4'd15:   coh_buf_rdata = MAGIC_DBEL;
                default: coh_buf_rdata = 32'd0;
            endcase
        end else begin
            coh_buf_rdata = buf_rd_val;
        end
    end

    always @(*) begin
        if (addr_word >= 14'd24 && addr_word < 14'd40) begin
            rd_data = buf_rd_val;
        end else begin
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
                14'd17:  rd_data = {coh_ops, 13'd0, coh_last_fault, coh_done, coh_busy};
                14'd18:  rd_data = coh_offset;
                14'd19:  rd_data = coh_delay_cfg;
                14'd20:  rd_data = coh_arg;
                14'd21:  rd_data = coh_issue_cyc_lo;
                default: rd_data = 32'd0;
            endcase
        end
    end
endmodule
