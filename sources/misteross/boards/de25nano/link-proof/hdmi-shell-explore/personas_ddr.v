// SPDX-License-Identifier: GPL-2.0-or-later
// Interchangeable dynamic PR core personas sharing the real DE25 Tier-1 Core Slot ABI
// (PR freeze/probe + GP mailbox + 128-bit HPS DDR window master).
// Note: no inline reg initializers inside PR partitions (Critical Warning 19854),
// and all PR boundary ports connect through real registers so PR_BASE preserves every port.
module hdmi_pr_ddr_persona_idle (
    input  wire         clk,
    input  wire         reset,
    input  wire         pr_req,
    input  wire [7:0]   pr_address,
    output reg          pr_rsp_valid,
    output reg  [31:0]  pr_rsp_data,
    input  wire [31:0]  gpo,
    output reg  [31:0]  gpi,
    output reg  [27:0]  win_address,
    output reg  [7:0]   win_burstcount,
    output reg          win_read,
    output reg          win_write,
    output reg  [127:0] win_writedata,
    output reg  [15:0]  win_byteenable,
    input  wire         win_waitrequest,
    input  wire [127:0] win_readdata,
    input  wire         win_readdatavalid,
    input  wire         win_writeresponsevalid
);
    localparam [31:0] PERSONA_ID = 32'hc002d001;

    (* ramstyle = "M20K" *) reg [31:0] scratch [0:255];
    (* preserve, dont_merge *) reg         req_q, reset_q;
    (* preserve, dont_merge *) reg [7:0]   addr_q;
    (* preserve, dont_merge *) reg [31:0]  gpo_q;
    (* preserve, dont_merge *) reg         win_wait_q, win_rvalid_q, win_wresp_q;
    (* preserve, dont_merge *) reg [127:0] win_rdata_q;
    reg        pipe1_valid;
    reg [7:0]  pipe1_addr;
    reg [31:0] mem_q, counter;

    wire [31:0] win_rdata_fold = win_rdata_q[31:0] ^ win_rdata_q[63:32] ^
                                 win_rdata_q[95:64] ^ win_rdata_q[127:96];

    always @(posedge clk) begin
        req_q        <= pr_req;
        reset_q      <= reset;
        addr_q       <= pr_address;
        gpo_q        <= gpo;
        win_wait_q   <= win_waitrequest;
        win_rvalid_q <= win_readdatavalid;
        win_wresp_q  <= win_writeresponsevalid;
        win_rdata_q  <= win_readdata;

        if (req_q) mem_q <= scratch[addr_q];

        if (reset_q) begin
            counter        <= 32'd0;
            pipe1_valid    <= 1'b0;
            pipe1_addr     <= 8'd0;
            pr_rsp_valid   <= 1'b0;
            pr_rsp_data    <= 32'd0;
            gpi            <= 32'd0;
            win_address    <= 28'd0;
            win_burstcount <= 8'd0;
            win_read       <= 1'b0;
            win_write      <= 1'b0;
            win_writedata  <= 128'd0;
            win_byteenable <= 16'd0;
        end else begin
            pipe1_valid  <= req_q;
            pipe1_addr   <= addr_q;
            pr_rsp_valid <= pipe1_valid;
            if (req_q) begin
                counter         <= counter + 32'd1;
                scratch[addr_q] <= gpo_q ^ counter;
            end
            if (pipe1_valid) begin
                if (pipe1_addr == 8'd0) begin
                    pr_rsp_data <= PERSONA_ID;
                end else if (pipe1_addr == 8'hfe) begin
                    pr_rsp_data <= win_rdata_fold ^ {29'd0, win_wait_q, win_rvalid_q, win_wresp_q};
                end else begin
                    pr_rsp_data <= mem_q ^ gpo_q ^ PERSONA_ID;
                end
            end
            gpi <= gpo_q ^ counter ^ PERSONA_ID ^ {29'd0, win_wait_q, win_rvalid_q, win_wresp_q} ^ win_rdata_fold;

            // Keep every master output dynamic on an unused diagnostic opcode (addr 0xff)
            // while remaining silent during normal idle operation.
            if (req_q && addr_q == 8'hff) begin
                win_address    <= gpo_q[27:0] ^ counter[27:0];
                win_burstcount <= addr_q;
                win_read       <= gpo_q[0];
                win_write      <= gpo_q[1];
                win_writedata  <= {win_rdata_q[95:0], gpo_q};
                win_byteenable <= gpo_q[15:0] ^ counter[15:0];
            end else begin
                win_read  <= 1'b0;
                win_write <= 1'b0;
            end
        end
    end
endmodule

`ifndef DDR_NUM_M20K_BANKS
`define DDR_NUM_M20K_BANKS 200
`endif
`ifndef DDR_NUM_DSPS
`define DDR_NUM_DSPS 48
`endif
`ifndef DDR_NUM_STAGES
`define DDR_NUM_STAGES 225
`endif

module hdmi_pr_ddr_persona_486sx #(
    parameter integer NUM_M20K_BANKS = `DDR_NUM_M20K_BANKS,
    parameter integer NUM_DSPS       = `DDR_NUM_DSPS,
    parameter integer NUM_STAGES     = `DDR_NUM_STAGES
) (
    input  wire         clk,
    input  wire         reset,
    input  wire         pr_req,
    input  wire [7:0]   pr_address,
    output reg          pr_rsp_valid,
    output reg  [31:0]  pr_rsp_data,
    input  wire [31:0]  gpo,
    output reg  [31:0]  gpi,
    output reg  [27:0]  win_address,
    output reg  [7:0]   win_burstcount,
    output reg          win_read,
    output reg          win_write,
    output reg  [127:0] win_writedata,
    output reg  [15:0]  win_byteenable,
    input  wire         win_waitrequest,
    input  wire [127:0] win_readdata,
    input  wire         win_readdatavalid,
    input  wire         win_writeresponsevalid
);
    localparam [31:0] PERSONA_ID = 32'hc002d002;
    localparam integer NUM_BANK_GRPS = (NUM_M20K_BANKS + 15) / 16;
    localparam integer NUM_DSP_GRPS  = (NUM_DSPS + 15) / 16;

    localparam [2:0] ST_IDLE        = 3'd0;
    localparam [2:0] ST_WRITE_BURST = 3'd1;
    localparam [2:0] ST_WAIT_WRESP  = 3'd2;
    localparam [2:0] ST_READ_CMD    = 3'd3;
    localparam [2:0] ST_WAIT_RDATA  = 3'd4;

    (* preserve, dont_merge *) reg         req_q, reset_q;
    (* preserve, dont_merge *) reg [7:0]   addr_q;
    (* preserve, dont_merge *) reg [31:0]  gpo_q;
    reg         gpo_toggle_q;
    reg [2:0]   ddr_state;
    reg [1:0]   burst_beat;
    reg [2:0]   rdata_left;
    reg [127:0] ddr_seed_q;
    reg [31:0]  ddr_checksum_q;
    reg         pipe1_valid, pipe1_id;
    reg [31:0]  counter;

    wire [127:0] stage_out;
    wire [31:0]  bank_rdata [0:NUM_M20K_BANKS-1];
    genvar b;
    generate
        for (b = 0; b < NUM_M20K_BANKS; b = b + 1) begin : g_mem
            (* ramstyle = "M20K" *) reg [31:0] mem [0:511];
            reg [31:0] rdata;
            always @(posedge clk) begin
                if (!reset_q) begin
                    mem[{counter[0], addr_q}] <= ddr_seed_q[(b % 4)*32 +: 32] ^ b[31:0] ^ counter;
                end
                rdata <= mem[{addr_q[0], addr_q}];
            end
            assign bank_rdata[b] = rdata;
        end
    endgenerate

    (* preserve *) reg [127:0] pipe_stage [0:NUM_STAGES-1];
    genvar s, k;
    generate
        for (s = 0; s < NUM_STAGES; s = s + 1) begin : g_alm
            for (k = 0; k < 4; k = k + 1) begin : g_lane
                localparam integer NEXT_K = (k + 1) % 4;
                always @(posedge clk) begin
                    if (reset_q) begin
                        pipe_stage[s][k*32 +: 32] <= s[31:0] ^ k[31:0];
                    end else if (s == 0) begin
                        pipe_stage[s][k*32 +: 32] <= ddr_seed_q[k*32 +: 32] + (counter ^ k[31:0]);
                    end else begin
                        pipe_stage[s][k*32 +: 32] <= pipe_stage[s-1][k*32 +: 32] ^
                            (pipe_stage[s-1][NEXT_K*32 +: 32] + (s[31:0] + k[31:0]));
                    end
                end
            end
        end
    endgenerate
    assign stage_out = pipe_stage[NUM_STAGES-1];

    wire [31:0] dsp_lanes [0:NUM_DSPS-1];
    genvar d;
    generate
        for (d = 0; d < NUM_DSPS; d = d + 1) begin : g_dsp
            (* multstyle = "dsp" *) reg [17:0] a_q, b_q;
            reg [35:0] p_q;
            always @(posedge clk) begin
                if (reset_q) begin
                    a_q <= 18'd0; b_q <= 18'd0; p_q <= 36'd0;
                end else begin
                    a_q <= stage_out[(d % 4)*32 +: 18] ^ d[17:0];
                    b_q <= ddr_seed_q[((d + 1) % 4)*32 +: 18];
                    p_q <= a_q * b_q;
                end
            end
            assign dsp_lanes[d] = p_q[35:4] ^ {28'd0, p_q[3:0]};
        end
    endgenerate

    reg [31:0] bank_grp_q [0:NUM_BANK_GRPS-1];
    reg [31:0] dsp_grp_q  [0:NUM_DSP_GRPS-1];
    reg [31:0] m20k_fold_q, dsp_fold_q;

    genvar g;
    generate
        for (g = 0; g < NUM_BANK_GRPS; g = g + 1) begin : g_bank_grp
            integer j;
            reg [31:0] grp_xor;
            always @(*) begin
                grp_xor = 32'd0;
                for (j = g * 16; j < (g + 1) * 16; j = j + 1)
                    if (j < NUM_M20K_BANKS) grp_xor = grp_xor ^ bank_rdata[j];
            end
            always @(posedge clk) bank_grp_q[g] <= reset_q ? 32'd0 : grp_xor;
        end
        for (g = 0; g < NUM_DSP_GRPS; g = g + 1) begin : g_dsp_grp
            integer dj;
            reg [31:0] dgrp_xor;
            always @(*) begin
                dgrp_xor = 32'd0;
                for (dj = g * 16; dj < (g + 1) * 16; dj = dj + 1)
                    if (dj < NUM_DSPS) dgrp_xor = dgrp_xor ^ dsp_lanes[dj];
            end
            always @(posedge clk) dsp_grp_q[g] <= reset_q ? 32'd0 : dgrp_xor;
        end
    endgenerate

    integer idx;
    reg [31:0] m20k_fold_next, dsp_fold_next;
    always @(*) begin
        m20k_fold_next = 32'd0;
        for (idx = 0; idx < NUM_BANK_GRPS; idx = idx + 1) m20k_fold_next = m20k_fold_next ^ bank_grp_q[idx];
        dsp_fold_next = 32'd0;
        for (idx = 0; idx < NUM_DSP_GRPS; idx = idx + 1) dsp_fold_next = dsp_fold_next ^ dsp_grp_q[idx];
    end

    wire [31:0] ddr_fold = win_readdata[31:0] ^ win_readdata[63:32] ^ win_readdata[95:64] ^ win_readdata[127:96];

    always @(posedge clk) begin
        req_q        <= pr_req;
        reset_q      <= reset;
        addr_q       <= pr_address;
        gpo_q        <= gpo;
        gpo_toggle_q <= gpo_q[31];

        if (reset_q) begin
            counter        <= 32'd0;
            pipe1_valid    <= 1'b0;
            pipe1_id       <= 1'b0;
            m20k_fold_q    <= 32'd0;
            dsp_fold_q     <= 32'd0;
            pr_rsp_valid   <= 1'b0;
            pr_rsp_data    <= 32'd0;
            ddr_state      <= ST_IDLE;
            burst_beat     <= 2'd0;
            rdata_left     <= 3'd0;
            ddr_seed_q     <= 128'd0;
            ddr_checksum_q <= PERSONA_ID;
            win_address    <= 28'd0;
            win_burstcount <= 8'd0;
            win_read       <= 1'b0;
            win_write      <= 1'b0;
            win_writedata  <= 128'd0;
            win_byteenable <= 16'd0;
            gpi            <= PERSONA_ID;
        end else begin
            pipe1_valid  <= req_q;
            pipe1_id     <= (addr_q == 8'd0);
            m20k_fold_q  <= m20k_fold_next;
            dsp_fold_q   <= dsp_fold_next;
            pr_rsp_valid <= pipe1_valid;
            if (req_q) counter <= counter + 32'd1;
            if (pipe1_valid) begin
                pr_rsp_data <= pipe1_id ? PERSONA_ID : (m20k_fold_q ^ dsp_fold_q ^ stage_out[31:0] ^ ddr_checksum_q);
            end
            gpi <= m20k_fold_q ^ dsp_fold_q ^ stage_out[31:0] ^ ddr_checksum_q;

            case (ddr_state)
                ST_IDLE: begin
                    win_read  <= 1'b0;
                    win_write <= 1'b0;
                    if (gpo_q[31] != gpo_toggle_q) begin
                        win_address    <= {gpo_q[23:0], 4'd0};
                        win_burstcount <= gpo_q[30] ? {6'd0, gpo_q[25:24]} : 8'd4;
                        win_write      <= 1'b1;
                        win_writedata  <= stage_out ^ {4{gpo_q}};
                        win_byteenable <= 16'hffff;
                        burst_beat     <= 2'd0;
                        ddr_state      <= ST_WRITE_BURST;
                    end
                end
                ST_WRITE_BURST: begin
                    if (!win_waitrequest) begin
                        if (burst_beat == 2'd3) begin
                            win_write <= 1'b0;
                            ddr_state <= ST_WAIT_WRESP;
                        end else begin
                            burst_beat    <= burst_beat + 2'd1;
                            win_writedata <= {stage_out[95:0], stage_out[127:96]} ^ {4{gpo_q + {30'd0, burst_beat}}};
                        end
                    end
                end
                ST_WAIT_WRESP: begin
                    if (win_writeresponsevalid) begin
                        win_burstcount <= 8'd4;
                        win_read       <= 1'b1;
                        rdata_left     <= 3'd4;
                        ddr_state      <= ST_READ_CMD;
                    end
                end
                ST_READ_CMD: begin
                    if (!win_waitrequest) begin
                        win_read  <= 1'b0;
                        ddr_state <= ST_WAIT_RDATA;
                    end
                end
                ST_WAIT_RDATA: begin
                    if (win_readdatavalid) begin
                        ddr_seed_q     <= win_readdata;
                        ddr_checksum_q <= ddr_checksum_q ^ ddr_fold;
                        if (rdata_left <= 3'd1) begin
                            ddr_state <= ST_IDLE;
                        end else begin
                            rdata_left <= rdata_left - 3'd1;
                        end
                    end
                end
                default: ddr_state <= ST_IDLE;
            endcase
        end
    end
endmodule
