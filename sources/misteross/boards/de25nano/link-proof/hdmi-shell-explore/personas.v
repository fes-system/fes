// SPDX-License-Identifier: GPL-2.0-or-later
// PR slot personas sharing the exact frozen port contract for Stage A1/A2
// floorplan and capacity exploration on DE25 (A5EB013BB23BE4SCS).
module hdmi_pr_persona_idle (
    input  wire         clk,
    input  wire         reset,
    input  wire         req,
    input  wire [7:0]   address,
    input  wire [127:0] core_req,
    output reg          rsp_valid,
    output reg  [31:0]  rsp_data,
    output reg  [127:0] core_rsp
);
    localparam [31:0] PERSONA_ID = 32'hc001d001;

    (* ramstyle = "M20K" *) reg [31:0] scratch [0:255];
    (* preserve, dont_merge *) reg         req_q;
    (* preserve, dont_merge *) reg         reset_q;
    (* preserve, dont_merge *) reg [7:0]   addr_q;
    (* preserve, dont_merge *) reg [127:0] core_req_q;

    reg        pipe1_valid;
    reg        pipe1_id;
    reg [31:0] mem_q;
    reg [31:0] counter;

    always @(posedge clk) begin
        req_q      <= req;
        reset_q    <= reset;
        addr_q     <= address;
        core_req_q <= core_req;

        if (req_q) begin
            mem_q <= scratch[addr_q];
        end

        if (reset_q) begin
            counter     <= 32'd0;
            pipe1_valid <= 1'b0;
            pipe1_id    <= 1'b0;
            rsp_valid   <= 1'b0;
            rsp_data    <= 32'd0;
            core_rsp    <= 128'd0;
        end else begin
            pipe1_valid <= req_q;
            pipe1_id    <= (addr_q == 8'd0);
            rsp_valid   <= pipe1_valid;
            if (req_q) begin
                counter <= counter + 32'd1;
                scratch[addr_q] <= core_req_q[31:0] ^ counter;
            end
            if (pipe1_valid) begin
                rsp_data <= pipe1_id ? PERSONA_ID : (mem_q ^ counter ^ PERSONA_ID);
            end
            core_rsp <= core_req_q ^ {4{counter}};
        end
    end
endmodule

`ifndef BIG_NUM_M20K_BANKS
`define BIG_NUM_M20K_BANKS 200
`endif
`ifndef BIG_NUM_DSPS
`define BIG_NUM_DSPS 24
`endif
`ifndef BIG_NUM_STAGES
`define BIG_NUM_STAGES 180
`endif

module hdmi_pr_persona_big #(
    parameter integer NUM_M20K_BANKS = `BIG_NUM_M20K_BANKS,
    parameter integer NUM_DSPS       = `BIG_NUM_DSPS,
    parameter integer NUM_STAGES     = `BIG_NUM_STAGES
) (
    input  wire         clk,
    input  wire         reset,
    input  wire         req,
    input  wire [7:0]   address,
    input  wire [127:0] core_req,
    output reg          rsp_valid,
    output reg  [31:0]  rsp_data,
    output reg  [127:0] core_rsp
);
    localparam [31:0] PERSONA_ID = 32'hc001d002;
    localparam integer NUM_BANK_GRPS = (NUM_M20K_BANKS + 15) / 16;
    localparam integer NUM_DSP_GRPS  = (NUM_DSPS + 15) / 16;

    (* preserve, dont_merge *) reg         req_q;
    (* preserve, dont_merge *) reg         reset_q;
    (* preserve, dont_merge *) reg [7:0]   addr_q;
    (* preserve, dont_merge *) reg [127:0] core_req_q;

    reg        pipe1_valid;
    reg        pipe1_id;
    reg [31:0] counter;

    wire [127:0] stage_out;

    // Configurable M20K storage banks inside PR partition.
    wire [31:0] bank_rdata [0:NUM_M20K_BANKS-1];
    genvar b;
    generate
        for (b = 0; b < NUM_M20K_BANKS; b = b + 1) begin : g_mem
            (* ramstyle = "M20K" *) reg [31:0] mem [0:511];
            reg [31:0] rdata;
            always @(posedge clk) begin
                if (!reset_q) begin
                    mem[{counter[0], addr_q}] <= core_req_q[(b % 4)*32 +: 32] ^ b[31:0] ^ counter;
                end
                rdata <= mem[{addr_q[0], addr_q}];
            end
            assign bank_rdata[b] = rdata;
        end
    endgenerate

    // Configurable registered arithmetic/logic stages (4 independent 32-bit lanes)
    // to exercise LAB/ALM capacity cleanly at 100 MHz without 128-bit carry chains.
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
                        pipe_stage[s][k*32 +: 32] <= core_req_q[k*32 +: 32] + (counter ^ k[31:0]);
                    end else begin
                        pipe_stage[s][k*32 +: 32] <= pipe_stage[s-1][k*32 +: 32] ^
                            (pipe_stage[s-1][NEXT_K*32 +: 32] + (s[31:0] + k[31:0]));
                    end
                end
            end
        end
    endgenerate
    assign stage_out = pipe_stage[NUM_STAGES-1];

    // Configurable DSP multiply-accumulate slices inside PR partition.
    wire [31:0] dsp_lanes [0:NUM_DSPS-1];
    genvar d;
    generate
        for (d = 0; d < NUM_DSPS; d = d + 1) begin : g_dsp
            (* multstyle = "dsp" *) reg [17:0] a_q, b_q;
            reg [35:0] p_q;
            always @(posedge clk) begin
                if (reset_q) begin
                    a_q <= 18'd0;
                    b_q <= 18'd0;
                    p_q <= 36'd0;
                end else begin
                    a_q <= stage_out[(d % 4)*32 +: 18] ^ d[17:0];
                    b_q <= core_req_q[((d + 1) % 4)*32 +: 18];
                    p_q <= a_q * b_q;
                end
            end
            assign dsp_lanes[d] = p_q[35:4] ^ {28'd0, p_q[3:0]};
        end
    endgenerate

    // Two-stage registered M20K + DSP reduction so large multi-column floorplans
    // close 100 MHz cleanly.
    reg [31:0] bank_grp_q [0:NUM_BANK_GRPS-1];
    reg [31:0] dsp_grp_q  [0:NUM_DSP_GRPS-1];
    reg [31:0] m20k_fold_q;
    reg [31:0] dsp_fold_q;

    genvar g;
    generate
        for (g = 0; g < NUM_BANK_GRPS; g = g + 1) begin : g_bank_grp
            integer j;
            reg [31:0] grp_xor;
            always @(*) begin
                grp_xor = 32'd0;
                for (j = g * 16; j < (g + 1) * 16; j = j + 1) begin
                    if (j < NUM_M20K_BANKS) begin
                        grp_xor = grp_xor ^ bank_rdata[j];
                    end
                end
            end
            always @(posedge clk) begin
                if (reset_q) begin
                    bank_grp_q[g] <= 32'd0;
                end else begin
                    bank_grp_q[g] <= grp_xor;
                end
            end
        end
        for (g = 0; g < NUM_DSP_GRPS; g = g + 1) begin : g_dsp_grp
            integer dj;
            reg [31:0] dsp_grp_xor;
            always @(*) begin
                dsp_grp_xor = 32'd0;
                for (dj = g * 16; dj < (g + 1) * 16; dj = dj + 1) begin
                    if (dj < NUM_DSPS) begin
                        dsp_grp_xor = dsp_grp_xor ^ dsp_lanes[dj];
                    end
                end
            end
            always @(posedge clk) begin
                if (reset_q) begin
                    dsp_grp_q[g] <= 32'd0;
                end else begin
                    dsp_grp_q[g] <= dsp_grp_xor;
                end
            end
        end
    endgenerate

    integer idx;
    reg [31:0] m20k_fold_next;
    reg [31:0] dsp_fold_next;
    always @(*) begin
        m20k_fold_next = 32'd0;
        for (idx = 0; idx < NUM_BANK_GRPS; idx = idx + 1) begin
            m20k_fold_next = m20k_fold_next ^ bank_grp_q[idx];
        end
        dsp_fold_next = 32'd0;
        for (idx = 0; idx < NUM_DSP_GRPS; idx = idx + 1) begin
            dsp_fold_next = dsp_fold_next ^ dsp_grp_q[idx];
        end
    end

    always @(posedge clk) begin
        req_q      <= req;
        reset_q    <= reset;
        addr_q     <= address;
        core_req_q <= core_req;

        if (reset_q) begin
            counter     <= 32'd0;
            pipe1_valid <= 1'b0;
            pipe1_id    <= 1'b0;
            m20k_fold_q <= 32'd0;
            dsp_fold_q  <= 32'd0;
            rsp_valid   <= 1'b0;
            rsp_data    <= 32'd0;
            core_rsp    <= 128'd0;
        end else begin
            pipe1_valid <= req_q;
            pipe1_id    <= (addr_q == 8'd0);
            m20k_fold_q <= m20k_fold_next;
            dsp_fold_q  <= dsp_fold_next;
            rsp_valid   <= pipe1_valid;
            if (req_q) counter <= counter + 32'd1;
            if (pipe1_valid) begin
                rsp_data <= pipe1_id ? PERSONA_ID : (m20k_fold_q ^ dsp_fold_q ^ stage_out[31:0] ^ PERSONA_ID);
            end
            core_rsp <= stage_out ^ {4{m20k_fold_q ^ dsp_fold_q}};
        end
    end
endmodule
