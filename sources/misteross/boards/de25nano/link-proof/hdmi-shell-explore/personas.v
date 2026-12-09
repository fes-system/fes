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

module hdmi_pr_persona_big #(
    parameter integer NUM_M20K_BANKS = 180,
    parameter integer NUM_DSPS       = 24,
    parameter integer NUM_STAGES     = 48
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

    (* preserve, dont_merge *) reg         req_q;
    (* preserve, dont_merge *) reg         reset_q;
    (* preserve, dont_merge *) reg [7:0]   addr_q;
    (* preserve, dont_merge *) reg [127:0] core_req_q;

    reg        pipe1_valid;
    reg        pipe1_id;
    reg [31:0] counter;

    wire [31:0] m20k_fold;
    wire [127:0] stage_out;
    wire [31:0] dsp_fold;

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

    // Configurable registered arithmetic/logic stages to exercise LAB/ALM capacity cleanly at 100 MHz.
    (* preserve *) reg [127:0] pipe_stage [0:NUM_STAGES-1];
    genvar s;
    generate
        for (s = 0; s < NUM_STAGES; s = s + 1) begin : g_alm
            always @(posedge clk) begin
                if (reset_q) begin
                    pipe_stage[s] <= {4{s[31:0]}};
                end else if (s == 0) begin
                    pipe_stage[s] <= core_req_q + {4{counter}};
                end else begin
                    pipe_stage[s] <= pipe_stage[s-1] ^ ({pipe_stage[s-1][95:0], pipe_stage[s-1][127:96]} + {96'd0, s[31:0]});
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

    reg [31:0] mem_reduce;
    reg [31:0] dsp_reduce;
    integer idx;
    always @(*) begin
        mem_reduce = 32'd0;
        for (idx = 0; idx < NUM_M20K_BANKS; idx = idx + 1) begin
            mem_reduce = mem_reduce ^ bank_rdata[idx];
        end
        dsp_reduce = 32'd0;
        for (idx = 0; idx < NUM_DSPS; idx = idx + 1) begin
            dsp_reduce = dsp_reduce ^ dsp_lanes[idx];
        end
    end
    assign m20k_fold = mem_reduce;
    assign dsp_fold  = dsp_reduce;

    always @(posedge clk) begin
        req_q      <= req;
        reset_q    <= reset;
        addr_q     <= address;
        core_req_q <= core_req;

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
            if (req_q) counter <= counter + 32'd1;
            if (pipe1_valid) begin
                rsp_data <= pipe1_id ? PERSONA_ID : (m20k_fold ^ dsp_fold ^ stage_out[31:0] ^ PERSONA_ID);
            end
            core_rsp <= stage_out ^ {4{m20k_fold ^ dsp_fold}};
        end
    end
endmodule
