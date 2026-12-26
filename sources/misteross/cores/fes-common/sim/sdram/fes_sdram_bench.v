// SPDX-License-Identifier: GPL-2.0-or-later
// fes_sdram against one or two timing-checking chips, for simulation only.
// OUT_REGS and IN_REGS stand for a PHY's output and input register stages;
// the controller is told their sum through PHY_READ_EXTRA. ENCODED_CS models
// the MiSTer addon: one chip-select pin selects chip 0 when low and the
// inverted pin selects chip 1. The chip models get the datasheet timing
// (M_*), the controller may be given different numbers to check the checker.
// DE25_PHY=1 puts the real DE25 board PHY (fes_sdram_de25) in place of the
// controller and the modelled stages: the chips are clocked by its forwarded
// clock, the inverted controller clock, and it captures read data itself on
// cap_clk, which the driver places CAPTURE_PS after clk on a grid of STEPS
// steps per clock. The word the PHY captures is the chip's, delayed on
// step_clk (an edge every step) so that it holds one clock centred on
// READ_SAMPLE_PS after the chip edge that launches it, to the step at or
// before it: the bench checks that the PHY's capture edge and read depth meet
// the word. The delay stands for the clock's path out and the word's path
// back; who drives the bus is checked at the chip, undelayed.
module fes_sdram_bench #(
    parameter integer CLK_PS = 10000,
    parameter integer CAS = 2,
    parameter integer BURST = 1,
    parameter integer OPEN_ROW = 1,
    parameter integer BANK_LOW = 0,
    parameter integer ROW_W = 13,
    parameter integer COL_W = 10,
    parameter integer BANK_W = 2,
    parameter integer CS_COUNT = 1,
    parameter integer CS_BROADCAST = 1,
    parameter integer ENCODED_CS = 0,
    // The chips' DQM pins are A11/A12 (MiSTer addon). DQM_ON_ADDR tells the
    // controller; SHARED_DQM wires the models that way.
    parameter integer DQM_ON_ADDR = 0,
    parameter integer SHARED_DQM = 0,
    parameter integer DE25_PHY = 0,
    parameter integer REFRESH_POSTPONE = 4,
    parameter integer REFRESH_WINDOW = 0,
    // DE25_PHY=2: fes_sdram_de25_sweep, sampling SWEEP_CLOCK clocks plus
    // SWEEP_PHASE steps (of STEPS) after the clk edge that registers a READ.
    // Benches without the sweep PHY leave both unused.
    /* verilator lint_off UNUSEDPARAM */
    parameter integer SWEEP_PHASE = 0,
    parameter integer SWEEP_CLOCK = 3,
    /* verilator lint_on UNUSEDPARAM */
    parameter integer READ_SAMPLE_PS = CLK_PS,
    parameter integer CAPTURE_PS = CLK_PS / 2,
    parameter integer STEPS = 2,
    parameter integer OUT_REGS = 0,
    parameter integer IN_REGS = 0,
    // Tells the controller a wrong PHY depth, for checking the bench.
    parameter integer PHY_ERR = 0,
    parameter integer T_RCD_PS = 18000,
    parameter integer T_RP_PS = 18000,
    parameter integer T_RAS_PS = 42000,
    parameter integer T_RC_PS = 60000,
    parameter integer T_RRD_PS = 12000,
    parameter integer T_WR_PS = 15000,
    parameter integer T_RFC_PS = 80000,
    parameter integer T_MRD_PS = 0,
    parameter integer T_MRD_CK = 2,
    parameter integer T_REFI_PS = 7800000,
    parameter integer T_INIT_PS = 200000000,
    parameter integer INIT_CKE_LOW = 1,
    parameter integer EMRS = 0,
    parameter integer EMRS_BA = 2,
    parameter integer EMRS_VALUE = 0,
    parameter integer M_T_RCD_PS = 18000,
    parameter integer M_T_RP_PS = 18000,
    parameter integer M_T_RAS_PS = 42000,
    parameter integer M_T_RAS_MAX_PS = 100000000,
    parameter integer M_T_RC_PS = 60000,
    parameter integer M_T_RRD_PS = 12000,
    parameter integer M_T_WR_PS = 15000,
    parameter integer M_T_RFC_PS = 80000,
    parameter integer M_T_MRD_PS = 0,
    parameter integer M_T_MRD_CK = 2,
    parameter integer M_T_INIT_PS = 200000000,
    parameter integer M_T_REFI_PS = 7812500,
    parameter integer M_INIT_ORDER = 0,
    parameter integer ADDR_W = (CS_COUNT > 1 ? 1 : 0) + ROW_W + BANK_W + COL_W -
                               (BURST == 8 ? 3 : BURST == 4 ? 2 : BURST == 2 ? 1 : 0)
) (
    input  wire              clk,
    input  wire              cap_clk,
    input  wire              step_clk,
    input  wire              reset,
    output wire              ready,
    input  wire              req_valid,
    output wire              req_ready,
    input  wire              req_write,
    input  wire [31:0]       req_addr,
    input  wire [127:0]      req_wdata,
    input  wire [15:0]       req_be,
    output wire              rd_valid,
    output wire [127:0]      rd_data,
    output wire              wr_ack,
    input  wire              stop,
    input  wire              refresh_allow,
    // Refreshes the controller started on a clock with refresh_allow low and
    // fewer than REFRESH_POSTPONE owed.
    output reg  [31:0]       refresh_outside,
    output wire              busy,
    input  wire [3:0]        fault,
    input  wire [1:0]        fault_chip,
    output wire [31:0]       violations,
    output wire [31:0]       refreshes,
    output wire [31:0]       activates,
    output wire [31:0]       columns,
    output wire [CS_COUNT-1:0] pin_cs_n,
    output wire              pin_ras_n,
    output wire              pin_cas_n,
    output wire              pin_we_n,
    output wire              pin_dq_oe,
    output wire [1:0]        pin_dqm
);
    localparam integer DATA_W = 16 * BURST;

    wire cke, ras_n, cas_n, we_n, dq_oe;
    wire [CS_COUNT-1:0] cs_n;
    wire [BANK_W-1:0] ba;
    wire [ROW_W-1:0] a;
    wire [1:0] dqm;
    wire [15:0] dq_out, dq_in;
    wire [DATA_W-1:0] rdata;
    assign rd_data = {{(128 - DATA_W){1'b0}}, rdata};

    wire chip_clk;
    wire ref_active;          // the controller's, for refresh_outside below
    wire [3:0] owed;
    wire [15:0] bus, board_dq;
    generate
        if (DE25_PHY == 2) begin : de25_sweep
            wire [1:0] phy_cs_n;
            fes_sdram_de25_sweep #(
                .CLK_PS(CLK_PS), .CAS(CAS), .BURST(BURST), .OPEN_ROW(OPEN_ROW), .BANK_LOW(BANK_LOW),
                .T_RCD_PS(T_RCD_PS), .T_RP_PS(T_RP_PS), .T_RAS_PS(T_RAS_PS), .T_RC_PS(T_RC_PS),
                .T_RRD_PS(T_RRD_PS), .T_WR_PS(T_WR_PS), .T_RFC_PS(T_RFC_PS),
                .T_MRD_PS(T_MRD_PS), .T_MRD_CK(T_MRD_CK), .T_REFI_PS(T_REFI_PS),
                .T_INIT_PS(T_INIT_PS), .PHASE_STEPS(STEPS), .CLOCK_MIN(2), .CLOCK_MAX(3)
            ) phy (
                .clk(clk), .cap_clk(cap_clk), .reset(reset),
                .cap_phase(SWEEP_PHASE[7:0]), .cap_clock(SWEEP_CLOCK[3:0]), .ready(ready),
                .req_valid(req_valid), .req_ready(req_ready), .req_write(req_write),
                .req_addr(req_addr[ADDR_W-1:0]), .req_wdata(req_wdata[DATA_W-1:0]),
                .req_be(req_be[2*BURST-1:0]),
                .rd_valid(rd_valid), .rd_data(rdata), .wr_ack(wr_ack),
                .stop(stop), .busy(busy),
                .dram_clk(chip_clk), .dram_cke(cke), .dram_addr(a), .dram_ba(ba),
                .dram_cs_n(phy_cs_n), .dram_dqm(dqm), .dram_ras_n(ras_n), .dram_cas_n(cas_n),
                .dram_we_n(we_n), .dq_i(board_dq), .dq_o(dq_out), .dq_oe(dq_oe)
            );
            assign cs_n = phy_cs_n[CS_COUNT-1:0];
            // No refresh window on the sweep PHY: nothing to check.
            assign ref_active = 1'b0;
            assign owed = 4'd0;
        end else if (DE25_PHY) begin : de25
            wire [1:0] phy_cs_n;
            fes_sdram_de25 #(
                .CLK_PS(CLK_PS), .CAS(CAS), .BURST(BURST), .OPEN_ROW(OPEN_ROW), .BANK_LOW(BANK_LOW),
                .T_RCD_PS(T_RCD_PS), .T_RP_PS(T_RP_PS), .T_RAS_PS(T_RAS_PS), .T_RC_PS(T_RC_PS),
                .T_RRD_PS(T_RRD_PS), .T_WR_PS(T_WR_PS), .T_RFC_PS(T_RFC_PS),
                .T_MRD_PS(T_MRD_PS), .T_MRD_CK(T_MRD_CK), .T_REFI_PS(T_REFI_PS),
                .T_INIT_PS(T_INIT_PS), .READ_SAMPLE_PS(READ_SAMPLE_PS), .CAPTURE_PS(CAPTURE_PS),
                .REFRESH_POSTPONE(REFRESH_POSTPONE), .REFRESH_WINDOW(REFRESH_WINDOW)
            ) phy (
                .clk(clk), .cap_clk(cap_clk), .reset(reset), .ready(ready),
                .req_valid(req_valid), .req_ready(req_ready), .req_write(req_write),
                .req_addr(req_addr[ADDR_W-1:0]), .req_wdata(req_wdata[DATA_W-1:0]),
                .req_be(req_be[2*BURST-1:0]),
                .rd_valid(rd_valid), .rd_data(rdata), .wr_ack(wr_ack),
                .stop(stop), .refresh_allow(refresh_allow), .refresh_owed(owed), .busy(busy),
                .dram_clk(chip_clk), .dram_cke(cke), .dram_addr(a), .dram_ba(ba),
                .dram_cs_n(phy_cs_n), .dram_dqm(dqm), .dram_ras_n(ras_n), .dram_cas_n(cas_n),
                .dram_we_n(we_n), .dq_i(board_dq), .dq_o(dq_out), .dq_oe(dq_oe)
            );
            assign cs_n = phy_cs_n[CS_COUNT-1:0];
            assign ref_active = phy.controller.ref_active;
        end else begin : direct
            assign chip_clk = clk;
            fes_sdram #(
                .CLK_PS(CLK_PS), .CAS(CAS), .BURST(BURST), .OPEN_ROW(OPEN_ROW), .BANK_LOW(BANK_LOW), .DQM_ON_ADDR(DQM_ON_ADDR),
                .ROW_W(ROW_W), .COL_W(COL_W), .BANK_W(BANK_W), .CS_COUNT(CS_COUNT),
                .CS_BROADCAST(CS_BROADCAST), .PHY_READ_EXTRA(OUT_REGS + IN_REGS - PHY_ERR),
                .T_RCD_PS(T_RCD_PS), .T_RP_PS(T_RP_PS), .T_RAS_PS(T_RAS_PS), .T_RC_PS(T_RC_PS),
                .T_RRD_PS(T_RRD_PS), .T_WR_PS(T_WR_PS), .T_RFC_PS(T_RFC_PS),
                .T_MRD_PS(T_MRD_PS), .T_MRD_CK(T_MRD_CK), .T_REFI_PS(T_REFI_PS),
                .T_INIT_PS(T_INIT_PS), .INIT_CKE_LOW(INIT_CKE_LOW),
                .EMRS(EMRS), .EMRS_BA(EMRS_BA[1:0]), .EMRS_VALUE(EMRS_VALUE[12:0]),
                .REFRESH_POSTPONE(REFRESH_POSTPONE), .REFRESH_WINDOW(REFRESH_WINDOW)
            ) dut (
                .clk(clk), .reset(reset), .ready(ready),
                .req_valid(req_valid), .req_ready(req_ready), .req_write(req_write),
                .req_addr(req_addr[ADDR_W-1:0]), .req_wdata(req_wdata[DATA_W-1:0]),
                .req_be(req_be[2*BURST-1:0]),
                .rd_valid(rd_valid), .rd_data(rdata), .wr_ack(wr_ack),
                .stop(stop), .refresh_allow(refresh_allow), .refresh_owed(owed), .busy(busy),
                .sd_cke(cke), .sd_cs_n(cs_n), .sd_ras_n(ras_n), .sd_cas_n(cas_n), .sd_we_n(we_n),
                .sd_ba(ba), .sd_a(a), .sd_dqm(dqm), .sd_dq_out(dq_out), .sd_dq_oe(dq_oe),
                .sd_dq_in(dq_in)
            );
            assign ref_active = dut.ref_active;
        end
    endgenerate

    // A refresh starts on the edge after the clock that decided it: compare
    // its first clock with refresh_allow and the count owed on that clock.
    reg ref_active_q = 1'b0, allow_q = 1'b0;
    reg [3:0] owed_q = 4'd0;
    initial refresh_outside = 32'd0;
    always @(posedge clk) begin
        ref_active_q <= ref_active;
        allow_q <= refresh_allow;
        owed_q <= owed;
        if (ref_active && !ref_active_q && !allow_q && owed_q < REFRESH_POSTPONE)
            refresh_outside <= refresh_outside + 1'b1;
    end

    // PHY output stages: every pin is delayed alike.
    localparam integer OW = 1 + CS_COUNT + 3 + BANK_W + ROW_W + 2 + 16 + 1;
    wire [OW-1:0] out_c = {cke, cs_n, ras_n, cas_n, we_n, ba, a, dqm, dq_out, dq_oe};
    reg [OW-1:0] out_q [0:2];
    // Pins idle (deselected, CKE low) before the first edge loads the stages.
    initial begin
        out_q[0] = {1'b0, {(OW-1){1'b1}}} & ~{{(OW-1){1'b0}}, 1'b1};
        out_q[1] = out_q[0];
        out_q[2] = out_q[0];
    end
    wire [OW-1:0] out_p = OUT_REGS == 0 || DE25_PHY ? out_c : out_q[OUT_REGS - 1];
    always @(posedge clk) begin
        out_q[0] <= out_c;
        out_q[1] <= out_q[0];
        out_q[2] <= out_q[1];
    end
    wire p_cke, p_ras_n, p_cas_n, p_we_n, p_dq_oe;
    wire [CS_COUNT-1:0] p_cs_n;
    wire [BANK_W-1:0] p_ba;
    wire [ROW_W-1:0] p_a;
    wire [1:0] p_dqm;
    wire [15:0] p_dq;
    assign {p_cke, p_cs_n, p_ras_n, p_cas_n, p_we_n, p_ba, p_a, p_dqm, p_dq, p_dq_oe} = out_p;
    assign pin_cs_n = p_cs_n;
    assign pin_ras_n = p_ras_n;
    assign pin_cas_n = p_cas_n;
    assign pin_we_n = p_we_n;
    assign pin_dq_oe = p_dq_oe;
    assign pin_dqm = p_dqm;

    wire [1:0] chip_cs_n;
    generate
        if (CS_COUNT == 1) begin : one
            assign chip_cs_n = {1'b1, p_cs_n[0]};
        end else if (ENCODED_CS) begin : encoded
            // The pin follows chip 0's select; chip 1 sees it inverted.
            assign chip_cs_n = {~p_cs_n[0], p_cs_n[0]};
        end else begin : separate
            assign chip_cs_n = p_cs_n;
        end
    endgenerate

    wire [15:0] chip_dq [0:1];
    wire [1:0] chip_drive;
    wire [31:0] chip_violations [0:1];
    wire [31:0] chip_refreshes [0:1];
    wire [31:0] chip_activates [0:1];
    wire [31:0] chip_columns [0:1];
    genvar c;
    generate
        for (c = 0; c < CS_COUNT; c = c + 1) begin : chip
            fes_sdram_chip #(
                .CHIP(c), .ROW_W(ROW_W), .COL_W(COL_W), .BANK_W(BANK_W), .CLK_PS(CLK_PS),
                .T_RCD_PS(M_T_RCD_PS), .T_RP_PS(M_T_RP_PS), .T_RAS_PS(M_T_RAS_PS),
                .T_RAS_MAX_PS(M_T_RAS_MAX_PS), .T_RC_PS(M_T_RC_PS), .T_RRD_PS(M_T_RRD_PS),
                .T_WR_PS(M_T_WR_PS), .T_RFC_PS(M_T_RFC_PS), .T_MRD_PS(M_T_MRD_PS),
                .T_MRD_CK(M_T_MRD_CK), .T_INIT_PS(M_T_INIT_PS), .T_REFI_PS(M_T_REFI_PS),
                .INIT_ORDER(M_INIT_ORDER), .EXPECT_EMRS(EMRS)
            ) model (
                .clk(chip_clk), .cke(p_cke), .cs_n(chip_cs_n[c]), .ras_n(p_ras_n),
                .cas_n(p_cas_n), .we_n(p_we_n), .ba(p_ba), .a(p_a),
                .dqm(SHARED_DQM ? p_a[12:11] : p_dqm),
                .dq_in(p_dq), .dq_in_oe(p_dq_oe),
                .fault(fault_chip == c ? fault : 4'd0),
                .dq_out(chip_dq[c]), .drive(chip_drive[c]),
                .violations(chip_violations[c]), .refreshes(chip_refreshes[c]),
                .activates(chip_activates[c]), .columns(chip_columns[c])
            );
        end
        for (c = CS_COUNT; c < 2; c = c + 1) begin : absent
            assign chip_dq[c] = 16'h0000;
            assign chip_drive[c] = 1'b0;
            assign chip_violations[c] = 0;
            assign chip_refreshes[c] = 0;
            assign chip_activates[c] = 0;
            assign chip_columns[c] = 0;
        end
    endgenerate

    // Two chips driving at once is a fault of the controller too. So is write
    // data still at the pins, for the chip to sample, once busy has fallen:
    // a client draining on busy would cut it off.
    reg [31:0] bus_violations = 0;
    always @(posedge clk)
        if (&chip_drive) begin
            $display("SDRAM VIOLATION both chips drive DQ");
            bus_violations <= bus_violations + 1;
        end else if (p_dq_oe && !busy) begin
            $display("SDRAM VIOLATION write data in flight after busy fell");
            bus_violations <= bus_violations + 1;
        end
    assign bus = chip_drive[0] ? chip_dq[0] : chip_drive[1] ? chip_dq[1] : chip_dq[0];

    // The DE25 PHY's read path: the chip's word as the capture register sees it.
    localparam integer RETURN_STEPS = DE25_PHY ? ((2 * READ_SAMPLE_PS - CLK_PS) * STEPS) / (2 * CLK_PS) : 0;
    generate
        if (DE25_PHY && RETURN_STEPS > 0) begin : de25_return
            if (2 * READ_SAMPLE_PS < CLK_PS) begin : sample_too_early
                fes_sdram_bench_read_sample_before_half_clock mismatch ();
            end
            // One stage per step; each edge takes the value from before it.
            reg [15:0] stage [0:RETURN_STEPS-1];
            integer index;
            initial for (index = 0; index < RETURN_STEPS; index = index + 1) stage[index] = 16'd0;
            always @(posedge step_clk or negedge step_clk) begin
                stage[0] <= bus;
                for (index = 1; index < RETURN_STEPS; index = index + 1)
                    stage[index] <= stage[index - 1];
            end
            assign board_dq = stage[RETURN_STEPS - 1];
        end else begin : no_return
            assign board_dq = bus;
        end
    endgenerate

    // PHY input stages.
    reg [15:0] in_q [0:2];
    always @(posedge clk) begin
        in_q[0] <= bus;
        in_q[1] <= in_q[0];
        in_q[2] <= in_q[1];
    end
    assign dq_in = IN_REGS == 0 ? bus : in_q[IN_REGS - 1];

    assign violations = chip_violations[0] + chip_violations[1] + bus_violations;
    assign refreshes = chip_refreshes[0];
    assign activates = chip_activates[0] + chip_activates[1];
    assign columns = chip_columns[0] + chip_columns[1];
endmodule
