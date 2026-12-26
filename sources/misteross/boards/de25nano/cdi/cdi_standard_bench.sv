// SPDX-License-Identifier: GPL-3.0-or-later
// Simulation only: fes_de25_cdi_standard on the DE25's board SDRAM, two
// timing-checking chip models (fes_sdram_chip) on its pins. The chips run on
// DRAM_CLK; a read word reaches the capture register RETURN_STEPS steps of
// step_clk (STEPS to a memory clock, counting both its edges) after the chip
// launches it, READ_SAMPLE_PS rounded down to the step grid, as
// fes_sdram_bench's DE25 PHY has it. Every other port is the component's.
module cdi_standard_bench #(
    parameter [127:0] BUILD_ID = 128'd0,
    parameter integer CLK_PS = 11111,
    parameter integer READ_SAMPLE_PS = 15564,
    parameter integer STEPS = 8,
    parameter integer M_T_RCD_PS = 22500, M_T_RP_PS = 22500, M_T_RAS_PS = 45000,
    parameter integer M_T_RAS_MAX_PS = 100000000, M_T_RC_PS = 67500, M_T_RRD_PS = 15000,
    parameter integer M_T_WR_PS = 15000, M_T_RFC_PS = 80000, M_T_MRD_PS = 0, M_T_MRD_CK = 2,
    parameter integer M_T_INIT_PS = 100000000, M_T_REFI_PS = 7812500, M_INIT_ORDER = 0
) (
    input wire step_clk,
    input wire clk_sys, machine_clk, mem_clk, cap_clk, pixel_clk, reset_n, scanout_reset_n, pixel_reset_n, machine_reset_n,
    input wire video_ready, stream_ready, clock_fault,
    input wire [4:0] computer_address,
    input wire computer_read, computer_write,
    input wire [3:0] computer_byteenable,
    input wire [31:0] computer_writedata,
    output wire [31:0] computer_readdata,
    output wire computer_readdatavalid, computer_writeresponsevalid, computer_waitrequest,
    output wire [1:0] computer_response,
    input wire [6:0] scanout_address,
    input wire scanout_read, scanout_write,
    input wire [3:0] scanout_byteenable,
    input wire [31:0] scanout_writedata,
    output wire [31:0] scanout_readdata,
    output wire scanout_readdatavalid, scanout_writeresponsevalid, scanout_waitrequest,
    output wire [1:0] scanout_response,
    output wire [31:0] avm_address,
    output wire [6:0] avm_burstcount,
    output wire avm_read,
    output wire [15:0] avm_byteenable,
    input wire avm_waitrequest,
    input wire [127:0] avm_readdata,
    input wire avm_readdatavalid,
    input wire [1:0] avm_response,
    // fes.fabric.de25-hps-window control block, in clk_sys.
    input wire [5:0] window_address,
    input wire window_read, window_write,
    input wire [3:0] window_byteenable,
    input wire [31:0] window_writedata,
    output wire [31:0] window_readdata,
    output wire window_readdatavalid, window_writeresponsevalid, window_waitrequest,
    output wire [1:0] window_response,
    // Single write-only capture window master in machine_clk (128-bit F2SDRAM).
    output wire [31:0] win_address,
    output wire [7:0] win_burstcount,
    output wire win_read, win_write,
    output wire [127:0] win_writedata,
    output wire [15:0] win_byteenable,
    input wire win_waitrequest,
    input wire [127:0] win_readdata,
    input wire win_readdatavalid,
    input wire win_writeresponsevalid,
    input wire [1:0] win_response,
    output wire [27:0] video,
    output wire [23:0] video_rgb,
    output wire video_de, video_hs, video_vs,
    output wire signed [15:0] audio_left, audio_right,
    // Mute level for the audio serializer: any machine hold.
    output wire exec_reset,
    output wire ui_active, display_faulted, display_quiesced,
    output wire [31:0] violations, refreshes,
    // The disc as the player sees it, and the window master's unanswered
    // write bursts, for the bench to check.
    // The movement given to the player's two pointing devices since the start, and their buttons.
    output reg  [31:0] moved_x = 32'd0, moved_y = 32'd0,
    output wire [3:0]  pointer_buttons,
    output wire        disc_present,
    output wire [19:0] disc_frames,
    output wire [23:0] disc_leadout,
    output wire [4:0]  writes_owed
);
    // This player makes no sound of its own here. In its place, two ramps
    // that tell the machine clock and left from right: the record's blocks
    // carry that clock too, so every sample in them can be checked.
    wire [14:0] tone = component.machine_clocks[14:0];
    always @(negedge machine_clk) begin
        force component.audio_left = 16'sd16384 - $signed({1'b0, tone});
        force component.audio_right = $signed({3'b000, tone[14:2]}) - 16'sd12000;
    end
    wire dram_clk, dram_cke, dram_ras_n, dram_cas_n, dram_we_n, dram_dq_oe;
    wire [12:0] dram_addr;
    wire [1:0] dram_ba, dram_cs_n, dram_dqm;
    wire [15:0] dram_dq_i, dram_dq_o;
    fes_de25_cdi_standard #(.BUILD_ID(BUILD_ID)) component (.*);

    wire [15:0] chip_dq [0:1];
    wire [1:0] chip_drive;
    wire [31:0] chip_violations [0:1];
    wire [31:0] chip_refreshes [0:1];
    genvar c;
    generate
        for (c = 0; c < 2; c = c + 1) begin : chip
            /* verilator lint_off PINCONNECTEMPTY */
            fes_sdram_chip #(
                .CHIP(c), .ROW_W(13), .COL_W(10), .BANK_W(2), .CLK_PS(CLK_PS),
                .T_RCD_PS(M_T_RCD_PS), .T_RP_PS(M_T_RP_PS), .T_RAS_PS(M_T_RAS_PS),
                .T_RAS_MAX_PS(M_T_RAS_MAX_PS), .T_RC_PS(M_T_RC_PS), .T_RRD_PS(M_T_RRD_PS),
                .T_WR_PS(M_T_WR_PS), .T_RFC_PS(M_T_RFC_PS), .T_MRD_PS(M_T_MRD_PS),
                .T_MRD_CK(M_T_MRD_CK), .T_INIT_PS(M_T_INIT_PS), .T_REFI_PS(M_T_REFI_PS),
                .INIT_ORDER(M_INIT_ORDER), .EXPECT_EMRS(1)
            ) model (
                .clk(dram_clk), .cke(dram_cke), .cs_n(dram_cs_n[c]), .ras_n(dram_ras_n),
                .cas_n(dram_cas_n), .we_n(dram_we_n), .ba(dram_ba), .a(dram_addr), .dqm(dram_dqm),
                .dq_in(dram_dq_o), .dq_in_oe(dram_dq_oe), .fault(4'd0),
                .dq_out(chip_dq[c]), .drive(chip_drive[c]),
                .violations(chip_violations[c]), .refreshes(chip_refreshes[c]),
                .activates(), .columns()
            );
            /* verilator lint_on PINCONNECTEMPTY */
        end
    endgenerate
    reg [31:0] bus_violations = 0;
    always @(posedge dram_clk)
        if (&chip_drive || (|chip_drive && dram_dq_oe)) begin
            $display("SDRAM VIOLATION two drivers on DQ");
            bus_violations <= bus_violations + 1;
        end
    wire [15:0] bus = chip_drive[0] ? chip_dq[0] : chip_drive[1] ? chip_dq[1] : chip_dq[0];

    // The read path: the chip's word as the capture register sees it.
    localparam integer RETURN_STEPS = ((2 * READ_SAMPLE_PS - CLK_PS) * STEPS) / (2 * CLK_PS);
    reg [15:0] stage [0:RETURN_STEPS-1];
    integer index;
    initial for (index = 0; index < RETURN_STEPS; index = index + 1) stage[index] = 16'd0;
    always @(posedge step_clk or negedge step_clk) begin
        stage[0] <= bus;
        for (index = 1; index < RETURN_STEPS; index = index + 1)
            stage[index] <= stage[index - 1];
    end
    assign dram_dq_i = stage[RETURN_STEPS - 1];
    assign violations = chip_violations[0] + chip_violations[1] + bus_violations;
    assign refreshes = chip_refreshes[0];
    for (genvar n = 0; n < 2; n = n + 1) begin : moved
        always @(posedge component.core.clk) if (component.core.player.core.machine.pointer_move[n]) begin
            moved_x[16 * n +: 16] <= moved_x[16 * n +: 16] + component.core.player.core.machine.pointer_dx[16 * n +: 16];
            moved_y[16 * n +: 16] <= moved_y[16 * n +: 16] + component.core.player.core.machine.pointer_dy[16 * n +: 16];
        end
    end
    assign pointer_buttons = component.core.player.core.machine.pointer_buttons;
    assign disc_present = component.core.disc.disc_present;
    assign disc_frames = component.core.disc.disc_frames;
    assign disc_leadout = component.core.disc.disc_leadout;
    assign writes_owed = component.writes_owed;
endmodule
